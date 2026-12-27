package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// scripted は、決めた応答を順に返し、要求を記録するサーバーと API を作る。
type scripted struct {
	status int
	body   string
}

func newScriptedAPI(t *testing.T, replies ...scripted) (*API, func() []recorded) {
	t.Helper()
	var mu sync.Mutex
	var reqs []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			body.Write(buf[:n])
			if err != nil {
				break
			}
		}
		mu.Lock()
		reqs = append(reqs, recorded{r.Method, r.URL.Path, r.URL.RawQuery, body.String(), r.Header.Get("Authorization")})
		n := len(reqs) - 1
		mu.Unlock()
		if n >= len(replies) {
			n = len(replies) - 1
		}
		w.WriteHeader(replies[n].status)
		_, _ = w.Write([]byte(replies[n].body))
	}))
	t.Cleanup(srv.Close)
	cfg := newEnv(t).cfg
	cfg.APIBase = srv.URL + "/api"
	return newAPI(cfg), func() []recorded {
		mu.Lock()
		defer mu.Unlock()
		return append([]recorded(nil), reqs...)
	}
}

func oneRequest(t *testing.T, reqs []recorded, method, path string) recorded {
	t.Helper()
	if len(reqs) != 1 {
		t.Fatalf("要求の数 = %d, want 1", len(reqs))
	}
	r := reqs[0]
	if r.Method != method || r.Path != path {
		t.Errorf("要求 = %s %s, want %s %s", r.Method, r.Path, method, path)
	}
	if r.Auth != "Bearer "+testKey {
		t.Errorf("Authorization = %q", r.Auth)
	}
	return r
}

func wantJSON(t *testing.T, got, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("ボディが JSON ではありません: %v: %s", err, got)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("ボディが違います\n got: %s\nwant: %s", got, want)
	}
}

// 記録した一覧の応答を読め、要求の形が合っていること。
func TestAPIListRecorded(t *testing.T) {
	a, reqs := newScriptedAPI(t, scripted{200, string(readTestdata(t, "instances_list_v1_stopped.json"))})
	list, err := a.ListInstances(context.Background(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("台数 = %d", len(list))
	}
	i := list[0]
	if i.ID != "30000002" || i.Label != "katago" || !i.stopped() || i.sshPort() != 0 || i.DiskSpace != 10 {
		t.Errorf("読み取り結果が違います: %+v", i)
	}
	if got := formatMoney(i.monthlyDisk()); got != "1.33" {
		t.Errorf("月額ディスク料金 = %s", got)
	}
	r := oneRequest(t, reqs(), "GET", "/api/v1/instances/")
	q, err := url.ParseQuery(r.Query)
	if err != nil {
		t.Fatal(err)
	}
	want := url.Values{"select_filters": {"{}"}, "order_by": {`[{"col": "id", "dir": "asc"}]`}, "limit": {"25"}}
	if !reflect.DeepEqual(q, want) {
		t.Errorf("クエリ = %v", q)
	}
}

// 記録した動作中の応答から、状態と SSH の接続先を読めること。
func TestAPIRunningRecorded(t *testing.T) {
	a, _ := newScriptedAPI(t, scripted{200, string(readTestdata(t, "instances_list_v1_running.json"))})
	list, err := a.ListInstances(context.Background(), 5*time.Second)
	if err != nil || len(list) != 1 {
		t.Fatalf("一覧 = %+v, %v", list, err)
	}
	a, _ = newScriptedAPI(t, scripted{200, string(readTestdata(t, "instance_show_running.json"))})
	shown, err := a.ShowInstance(context.Background(), 5*time.Second, "30000001")
	if err != nil || shown == nil {
		t.Fatalf("個別 = %+v, %v", shown, err)
	}
	for _, i := range []Instance{list[0], *shown} {
		if i.ID != "30000001" || i.ActualStatus != "running" || i.IntendedStatus != "running" || i.stopped() {
			t.Errorf("状態 = %+v", i)
		}
		if i.sshPort() != 15253 || i.PublicIP != "203.0.113.38" {
			t.Errorf("接続先 = %s:%d", i.PublicIP, i.sshPort())
		}
	}
}

// next_token があれば after_token を付けて次のページを読むこと。
func TestAPIListPagination(t *testing.T) {
	a, reqs := newScriptedAPI(t,
		scripted{200, `{"success": true, "instances": [{"id": 1}], "next_token": "abc=="}`},
		scripted{200, `{"success": true, "instances": [{"id": 2}], "next_token": null}`})
	list, err := a.ListInstances(context.Background(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "1" || list[1].ID != "2" {
		t.Fatalf("結果 = %+v", list)
	}
	rs := reqs()
	if len(rs) != 2 {
		t.Fatalf("要求の数 = %d", len(rs))
	}
	q0, _ := url.ParseQuery(rs[0].Query)
	q1, _ := url.ParseQuery(rs[1].Query)
	if q0.Has("after_token") || q1.Get("after_token") != "abc==" || q1.Get("limit") != "25" {
		t.Errorf("クエリ = %v / %v", q0, q1)
	}
}

// 一覧として読めない応答は、空の一覧ではなくエラーになること。
func TestAPIListErrors(t *testing.T) {
	cases := map[string]scripted{
		"http500":       {500, "Internal Server Error"},
		"http401":       {401, `{"success": false}`},
		"not json":      {200, "<html>"},
		"no instances":  {200, `{"success": true}`},
		"null":          {200, `{"instances": null}`},
		"success false": {200, `{"success": false, "instances": []}`},
	}
	for name, c := range cases {
		a, _ := newScriptedAPI(t, c)
		if list, err := a.ListInstances(context.Background(), 5*time.Second); err == nil {
			t.Errorf("%s: エラーになりません: %v", name, list)
		}
	}
	// ページが終わらない場合
	a, _ := newScriptedAPI(t, scripted{200, `{"instances": [], "next_token": "x"}`})
	if _, err := a.ListInstances(context.Background(), 5*time.Second); err == nil {
		t.Error("ページが終わらないのにエラーになりません")
	}
	// 2ページ目の失敗で、途中までの結果を返さないこと
	a, _ = newScriptedAPI(t, scripted{200, `{"instances": [], "next_token": "x"}`}, scripted{500, ""})
	if _, err := a.ListInstances(context.Background(), 5*time.Second); err == nil {
		t.Error("2ページ目が失敗したのにエラーになりません")
	}
}

// 個別取得: 記録した応答と、存在しない ID。
func TestAPIShow(t *testing.T) {
	a, reqs := newScriptedAPI(t, scripted{200, string(readTestdata(t, "instance_show_stopped.json"))})
	i, err := a.ShowInstance(context.Background(), 5*time.Second, "30000002")
	if err != nil || i == nil || i.ID != "30000002" || !i.stopped() {
		t.Fatalf("結果 = %+v, %v", i, err)
	}
	if r := oneRequest(t, reqs(), "GET", "/api/v0/instances/30000002/"); r.Query != "owner=me" {
		t.Errorf("クエリ = %q", r.Query)
	}

	a, _ = newScriptedAPI(t, scripted{200, string(readTestdata(t, "instance_show_missing.json"))})
	if i, err := a.ShowInstance(context.Background(), 5*time.Second, "1"); i != nil || err != nil {
		t.Errorf("存在しない ID: %+v, %v", i, err)
	}
	a, _ = newScriptedAPI(t, scripted{500, ""})
	if _, err := a.ShowInstance(context.Background(), 5*time.Second, "1"); err == nil {
		t.Error("500 がエラーになりません")
	}
}

// 停止・起動の要求の形と、成功の判定。
func TestAPISetState(t *testing.T) {
	for _, state := range []string{"stopped", "running"} {
		a, reqs := newScriptedAPI(t, scripted{200, string(readTestdata(t, "stop_already_stopped.json"))})
		if err := a.SetState(context.Background(), 5*time.Second, "7", state); err != nil {
			t.Fatal(err)
		}
		r := oneRequest(t, reqs(), "PUT", "/api/v0/instances/7/")
		wantJSON(t, r.Body, `{"state": "`+state+`"}`)
	}
	for name, c := range map[string]scripted{
		"404":           {404, string(readTestdata(t, "destroy_missing.json"))},
		"success false": {200, `{"success": false}`},
		"not json":      {200, "ok"},
		"500":           {500, `{"success": true}`},
	} {
		a, _ := newScriptedAPI(t, c)
		if a.SetState(context.Background(), 5*time.Second, "7", "stopped") == nil {
			t.Errorf("%s: 失敗になりません", name)
		}
	}
}

// 破棄の要求の形と、存在しない ID への応答。
func TestAPIDestroy(t *testing.T) {
	a, reqs := newScriptedAPI(t, scripted{200, `{"success": true}`})
	if err := a.Destroy(context.Background(), 5*time.Second, "7"); err != nil {
		t.Fatal(err)
	}
	r := oneRequest(t, reqs(), "DELETE", "/api/v0/instances/7/")
	wantJSON(t, r.Body, `{}`)

	a, _ = newScriptedAPI(t, scripted{404, string(readTestdata(t, "destroy_missing.json"))})
	err := a.Destroy(context.Background(), 5*time.Second, "999999999")
	if err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "not found") {
		t.Errorf("エラー = %v", err)
	}
}

// 検索の要求ボディの項目と型、記録した応答の読み取り。
func TestAPISearchOffers(t *testing.T) {
	a, reqs := newScriptedAPI(t, scripted{200, string(readTestdata(t, "bundles_search.json"))})
	offers, err := a.SearchOffers(context.Background(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(offers) != 4 {
		t.Fatalf("件数 = %d", len(offers))
	}
	o := offers[0]
	if o.ID != "47375950" || o.MachineID != "143874" || o.GPUName != "RTX 3090" || o.Geolocation != "South Korea, KR" || o.DphTotal <= 0 || o.StorageCost <= 0 {
		t.Errorf("読み取り結果 = %+v", o)
	}
	r := oneRequest(t, reqs(), "POST", "/api/v0/bundles/")
	wantJSON(t, r.Body, `{
		"verified": {"eq": true}, "external": {"eq": false}, "rentable": {"eq": true},
		"gpu_name": {"in": ["RTX 3090", "RTX 3090 Ti"]},
		"num_gpus": {"eq": "1"}, "reliability": {"gt": "0.99"}, "disk_space": {"gte": "10"},
		"inet_down": {"gte": "200"}, "direct_port_count": {"gte": "1"}, "cuda_max_good": {"gte": "12.8"},
		"dph_total": {"lte": "0.30"}, "storage_cost": {"lte": "0.25"},
		"cpu_arch": {"in": ["amd64"]}, "order": [["dph_total", "asc"]],
		"type": "on-demand", "allocated_storage": 10,
		"geolocation": {"notin": ["CN"]}
	}`)

	// 除外する国が無ければ geolocation を送らない
	a, reqs = newScriptedAPI(t, scripted{200, `{"offers": []}`})
	a.cfg.ExcludeCountries = nil
	if offers, err := a.SearchOffers(context.Background(), 5*time.Second); err != nil || len(offers) != 0 {
		t.Fatalf("空の結果: %v, %v", offers, err)
	}
	if strings.Contains(reqs()[0].Body, "geolocation") {
		t.Error("geolocation が送られています")
	}

	for name, c := range map[string]scripted{"500": {500, ""}, "no offers": {200, `{}`}, "not json": {200, "x"}} {
		a, _ = newScriptedAPI(t, c)
		if _, err := a.SearchOffers(context.Background(), 5*time.Second); err == nil {
			t.Errorf("%s: エラーになりません", name)
		}
	}
}

// 設定で選んだ GPU の種類・料金の上限・ディスクの容量が、そのまま検索と借りる要求に入る。
func TestAPIRequestsFollowGPUPreset(t *testing.T) {
	for gpu, want := range map[string]struct{ names, price string }{
		"":         {`["RTX 3090", "RTX 3090 Ti"]`, "0.30"},
		"RTX 4090": {`["RTX 4090"]`, "0.60"},
		"RTX 5090": {`["RTX 5090"]`, "0.90"},
	} {
		kv := map[string]string{"KATAGO_GAAS_HOME": t.TempDir(), "DISK_GB": "4"}
		if gpu != "" {
			kv["GPU"] = gpu
		}
		loaded, err := loadConfig(t.TempDir(), envMap(kv))
		if err != nil {
			t.Fatal(err)
		}
		a, reqs := newScriptedAPI(t, scripted{200, `{"offers": []}`}, scripted{200, `{"success": true, "new_contract": 12345}`})
		a.cfg.GPU, a.cfg.GPUNames, a.cfg.MaxPrice, a.cfg.DiskGB = loaded.GPU, loaded.GPUNames, loaded.MaxPrice, loaded.DiskGB
		if _, err := a.SearchOffers(context.Background(), 5*time.Second); err != nil {
			t.Fatal(err)
		}
		if verdict, _, _ := a.Create(context.Background(), 5*time.Second, "1", ""); verdict != createOK {
			t.Fatalf("%s: 借りる要求 = %s", gpu, verdict)
		}
		rs := reqs()
		var search, create map[string]any
		if err := json.Unmarshal([]byte(rs[0].Body), &search); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(rs[1].Body), &create); err != nil {
			t.Fatal(err)
		}
		var names any
		_ = json.Unmarshal([]byte(want.names), &names)
		if got := search["gpu_name"].(map[string]any)["in"]; !reflect.DeepEqual(got, names) {
			t.Errorf("%s: gpu_name = %v", gpu, got)
		}
		if got := search["dph_total"].(map[string]any)["lte"]; got != want.price {
			t.Errorf("%s: dph_total = %v", gpu, got)
		}
		if got := search["disk_space"].(map[string]any)["gte"]; got != "8" {
			t.Errorf("%s: disk_space = %v", gpu, got)
		}
		if got := search["allocated_storage"]; got != float64(8) {
			t.Errorf("%s: allocated_storage = %v", gpu, got)
		}
		if got := create["disk"]; got != float64(8) {
			t.Errorf("%s: disk = %v", gpu, got)
		}
	}
}

// 借りる要求のパスとボディ、成功と拒否の読み取り。
func TestAPICreate(t *testing.T) {
	a, reqs := newScriptedAPI(t, scripted{200, `{"success": true, "new_contract": 12345, "instance_api_key": "SECRETVALUE"}`})
	verdict, id, raw := a.Create(context.Background(), 5*time.Second, "47375950", "#!/bin/bash\n")
	if verdict != createOK || id != "12345" {
		t.Errorf("結果 = %s %s", verdict, id)
	}
	if strings.Contains(raw, "SECRETVALUE") || !strings.Contains(raw, "new_contract=12345") {
		t.Errorf("記録に鍵が入っているか、成否の項目が抜けています: %s", raw)
	}
	r := oneRequest(t, reqs(), "PUT", "/api/v0/asks/47375950/")
	wantJSON(t, r.Body, `{
		"client_id": "me", "image": "nvidia/cuda:12.8.1-cudnn-runtime-ubuntu22.04", "env": {},
		"price": null, "disk": 10, "label": "katago", "extra": null, "onstart": "#!/bin/bash\n",
		"image_login": null, "python_utf8": false, "lang_utf8": false, "use_jupyter_lab": false,
		"jupyter_dir": null, "force": false, "cancel_unavail": true, "template_hash_id": null,
		"user": null, "runtype": "ssh_direc ssh_proxy"
	}`)

	a, _ = newScriptedAPI(t, scripted{400, string(readTestdata(t, "create_refused_no_such_ask.json"))})
	verdict, id, raw = a.Create(context.Background(), 5*time.Second, "1", "")
	if verdict != createRefused || id != "" || !strings.Contains(raw, "no_such_ask") {
		t.Errorf("結果 = %s %s %s", verdict, id, raw)
	}

	// 通信の失敗は「分からない」
	a, _ = newScriptedAPI(t, scripted{200, ""})
	a.Base = "http://127.0.0.1:1/api"
	verdict, id, raw = a.Create(context.Background(), 5*time.Second, "1", "")
	if verdict != createUnknown || id != "" || !strings.Contains(raw, "error:") {
		t.Errorf("結果 = %s %s %s", verdict, id, raw)
	}
}

func TestClassifyCreate(t *testing.T) {
	cases := []struct {
		name    string
		st      int
		body    string
		err     error
		verdict string
		id      string
	}{
		{"ok", 200, `{"success": true, "new_contract": 42}`, nil, createOK, "42"},
		{"ok string id", 200, `{"success": true, "new_contract": "42"}`, nil, createOK, "42"},
		{"200 without contract", 200, `{"success": true}`, nil, createUnknown, ""},
		{"200 zero contract", 200, `{"success": true, "new_contract": 0}`, nil, createUnknown, ""},
		{"200 success false", 200, `{"success": false}`, nil, createRefused, ""},
		{"200 empty object", 200, `{}`, nil, createUnknown, ""},
		{"400", 400, string(readTestdata(t, "create_refused_no_such_ask.json")), nil, createRefused, ""},
		{"404 json", 404, `{"success": false, "error": "no_such_ask"}`, nil, createRefused, ""},
		{"429 json", 429, `{"detail": "rate limited"}`, nil, createRefused, ""},
		// 本文が JSON として読めない 4xx は、はっきり断られたとは言えない
		{"404 unreadable", 404, "not found", nil, createUnknown, ""},
		{"429 unreadable", 429, "Too Many Requests", nil, createUnknown, ""},
		{"400 array", 400, `[]`, nil, createUnknown, ""},
		{"500", 500, "error", nil, createUnknown, ""},
		{"500 success false", 500, `{"success": false}`, nil, createUnknown, ""},
		{"502", 502, "<html>", nil, createUnknown, ""},
		{"network", 0, "", errors.New("connection reset"), createUnknown, ""},
		{"body read error", 200, "", errors.New("unexpected EOF"), createUnknown, ""},
		{"unreadable", 200, "<html>", nil, createUnknown, ""},
		{"truncated", 200, `{"success": true, "new_con`, nil, createUnknown, ""},
	}
	for _, c := range cases {
		v, id := classifyCreate(c.st, []byte(c.body), c.err)
		if v != c.verdict || id != c.id {
			t.Errorf("%s: (%s, %q), want (%s, %q)", c.name, v, id, c.verdict, c.id)
		}
	}
}

func TestRedactKeys(t *testing.T) {
	in := `{"instance_api_key": "aaa", "jupyter_token":"bbb", "Client_Secret" : "ccc", "PASSWORD": "ddd", "msg": "eee", "new_contract": 5}`
	got := redactKeys(in)
	for _, s := range []string{"aaa", "bbb", "ccc", "ddd"} {
		if strings.Contains(got, s) {
			t.Errorf("%s が残っています: %s", s, got)
		}
	}
	for _, s := range []string{"eee", `"new_contract": 5`, `"instance_api_key": "REDACTED"`} {
		if !strings.Contains(got, s) {
			t.Errorf("%s が消えています: %s", s, got)
		}
	}
}

func TestSSHPort(t *testing.T) {
	cases := map[string]int{
		``:                 0,
		`null`:             0,
		`{}`:               0,
		`{"22/tcp": []}`:   0,
		`{"22/tcp": null}`: 0,
		`{"22/tcp": [{"HostIp": "0.0.0.0", "HostPort": "17102"}]}`: 17102,
		`{"22/tcp": [{"HostPort": 17102}]}`:                        17102,
		`{"22/tcp": [{"HostPort": "abc"}]}`:                        0,
		`{"22/tcp": [{"HostPort": "0"}]}`:                          0,
		`{"22/tcp": [{"HostPort": "65536"}]}`:                      0,
		`{"22/tcp": [{}]}`:                                         0,
		`{"8080/tcp": [{"HostPort": "1"}]}`:                        0,
		`"broken"`:                                                 0,
	}
	for in, want := range cases {
		i := Instance{Ports: json.RawMessage(in)}
		if got := i.sshPort(); got != want {
			t.Errorf("sshPort(%s) = %d, want %d", in, got, want)
		}
	}
}

// 残高の読み取り。
func TestAPICredit(t *testing.T) {
	a, reqs := newScriptedAPI(t, scripted{200, string(readTestdata(t, "user_current.json"))})
	c, err := a.Credit(context.Background(), 5*time.Second)
	if err != nil || formatMoney(c) != "9.70" {
		t.Fatalf("残高 = %v, %v", c, err)
	}
	oneRequest(t, reqs(), "GET", "/api/v0/users/current")
	for _, s := range []scripted{{500, ""}, {200, `{}`}, {200, "x"}} {
		a, _ = newScriptedAPI(t, s)
		if _, err := a.Credit(context.Background(), 5*time.Second); err == nil {
			t.Errorf("%+v: エラーになりません", s)
		}
	}
}

// キーの確認: 受け付けられないキーと、それ以外の失敗を区別する。
func TestAPICheckKey(t *testing.T) {
	a, reqs := newScriptedAPI(t, scripted{200, string(readTestdata(t, "user_current.json"))})
	c, err := a.CheckKey(context.Background(), 5*time.Second)
	if err != nil || formatMoney(c) != "9.70" {
		t.Fatalf("残高 = %v, %v", c, err)
	}
	oneRequest(t, reqs(), "GET", "/api/v0/users/current")

	for name, c := range map[string]struct {
		reply  scripted
		badKey bool
	}{
		"401":       {scripted{401, string(readTestdata(t, "user_current_bad_key.json"))}, true},
		"403":       {scripted{403, ""}, true},
		"500":       {scripted{500, ""}, false},
		"429":       {scripted{429, tooFrequentBody}, false},
		"not json":  {scripted{200, "<html>"}, false},
		"no credit": {scripted{200, `{}`}, false},
	} {
		a, _ = newScriptedAPI(t, c.reply)
		_, err := a.CheckKey(context.Background(), 5*time.Second)
		if err == nil || errors.Is(err, errBadKey) != c.badKey {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	a, _ = newScriptedAPI(t, scripted{200, ""})
	a.Base = "http://127.0.0.1:1/api"
	if _, err := a.CheckKey(context.Background(), 5*time.Second); err == nil || errors.Is(err, errBadKey) {
		t.Errorf("通信の失敗: %v", err)
	}
}

func TestAPIListSSHKeys(t *testing.T) {
	a, reqs := newScriptedAPI(t, scripted{200, string(readTestdata(t, "ssh_keys_list.json"))})
	keys, err := a.ListSSHKeys(context.Background(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	want := []SSHKey{{1001, "ssh-ed25519 AAAAREDACTED comment"}, {1002, "ssh-ed25519 AAAAREDACTED comment"}}
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("結果 = %+v", keys)
	}
	oneRequest(t, reqs(), "GET", "/api/v0/ssh/")

	for name, c := range map[string]scripted{"401": {401, `[]`}, "500": {500, ""}, "not array": {200, `{}`}, "not json": {200, "x"}} {
		a, _ = newScriptedAPI(t, c)
		if _, err := a.ListSSHKeys(context.Background(), 5*time.Second); err == nil {
			t.Errorf("%s: エラーになりません", name)
		}
	}
	a.Base = "http://127.0.0.1:1/api"
	if _, err := a.ListSSHKeys(context.Background(), 5*time.Second); err == nil {
		t.Error("通信の失敗がエラーになりません")
	}
}

func TestAPIAddSSHKey(t *testing.T) {
	ok := scripted{200, string(readTestdata(t, "ssh_key_create.json"))}
	busy := scripted{429, tooFrequentBody}
	add := func(a *API, ctx context.Context) error {
		return a.AddSSHKey(ctx, 5*time.Second, "ssh-ed25519 AAAA katago-gaas")
	}

	a, reqs := newScriptedAPI(t, ok)
	if err := add(a, context.Background()); err != nil {
		t.Fatal(err)
	}
	r := oneRequest(t, reqs(), "POST", "/api/v0/ssh/")
	wantJSON(t, r.Body, `{"ssh_key": "ssh-ed25519 AAAA katago-gaas"}`)

	a, reqs = newScriptedAPI(t, busy, busy, busy, ok)
	if err := add(a, context.Background()); err != nil {
		t.Fatalf("429 の後の成功: %v", err)
	}
	if rs := reqs(); len(rs) != 4 || rs[3].Body != rs[0].Body {
		t.Errorf("要求 = %+v", rs)
	}

	a, reqs = newScriptedAPI(t, busy)
	if err := add(a, context.Background()); err == nil || !strings.Contains(err.Error(), "429") {
		t.Errorf("429 が続くとき: %v", err)
	}
	if n := len(reqs()); n != 4 {
		t.Errorf("要求の数 = %d, want 4", n)
	}

	a, reqs = newScriptedAPI(t, scripted{400, string(readTestdata(t, "ssh_key_create_duplicate.json"))})
	if err := add(a, context.Background()); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("登録済みの鍵: %v", err)
	}
	if n := len(reqs()); n != 1 {
		t.Errorf("400 をやり直しています: %d", n)
	}

	// 待っている間に取り消されたら、やり直さない
	a, reqs = newScriptedAPI(t, busy)
	a.cfg.WaitScale = 1000
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := add(a, ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("取り消し: %v", err)
	}
	if n := len(reqs()); n != 1 {
		t.Errorf("要求の数 = %d", n)
	}

	a.Base = "http://127.0.0.1:1/api"
	if err := add(a, context.Background()); err == nil {
		t.Error("通信の失敗がエラーになりません")
	}
}
