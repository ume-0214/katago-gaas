package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// --- 模擬 RunPod サーバー ---
//
// 応答は、記録した本物の応答(testdata/runpod_*.json)を読み、状態に関わる項目だけを書き換えて作る。

const (
	rpGPU4090   = "NVIDIA GeForce RTX 4090"
	rpHost      = "192.0.2.20"
	rpOtherHost = "192.0.2.21"
	rpFirstNew  = "podnew001"
)

type mockPod struct {
	id, name, status, gpu string

	host    string
	port    int
	oldPort int // 前回の起動のときのポート(再開した直後の古い応答に使う)
	started time.Time

	sshWait  int  // 接続先が現れるまでの、個別取得の回数
	noSSH    bool // 接続先がいつまでも現れない
	staleGet int  // 再開した後、この回数の個別取得には前回の接続先を返す
	refuse   int  // 0 以外なら、この Pod の起動の要求をこの状態コードで断る

	cost float64 // 0 以外なら、一覧に載せる 1 時間あたりの料金
	dc   string  // 空でなければ、応答に入れるデータセンター
}

type mockRunPod struct {
	t   *testing.T
	srv *httptest.Server

	mu    sync.Mutex
	pods  map[string]*mockPod
	reqs  []recorded
	seq   int
	newNo int

	validKey string              // この API キー以外は 401
	scopeKey string              // この API キーは有効だが、forbid の操作が 403
	forbid   map[string]bool     // 403 にする操作(list / catalog / balance / show / create / action / delete)
	force    map[string]scripted // 操作ごとに、この応答を返す(状態は変えない)

	pageSize     int     // 0 以外なら一覧をこの件数ごとのページに分ける
	createDrop   bool    // 借りる要求の接続を切る
	createRefuse int     // 借りる要求を、この回数だけ「空きが無い」と断る
	startStatus  int     // 0 以外なら起動の要求をこの状態コードで断る
	stopNoop     bool    // 停止の要求に成功と返すが、止まらない
	deleteNoop   bool    // 破棄の要求に成功と返すが、消さない
	noSSH        bool    // 新しく借りた Pod に接続先がいつまでも現れない
	staleGets    int     // 再開の後、この回数の個別取得には前回の接続先を返す
	staleUptime  float64 // そのときに返す稼働時間
	catalogEdit  func(gpus map[string]map[string]any)
	onCreate     func(id string, port int) // Pod を借りる要求を受け付けたときに呼ぶ(起動時の準備の代わり)
	onDelete     func(id string)           // Pod を破棄する要求を受け付けたときに呼ぶ

	newDC      string   // 場所を指定しない借りる要求で割り当てるデータセンター
	dcFree     []string // 場所を指定した借りる要求で、空きのあるデータセンター(先頭から割り当てる)
	newSSHWait []int    // 新しく借りた Pod ごとの、接続先が現れるまでの個別取得の回数(指定の無い分は 1。負の数は「現れない」)
	elsewhere  scripted // status が 0 以外なら、場所を指定した借りる要求にこの応答を返す
	lostCreate int      // 0 以外なら、この番目の借りる要求は受け付けるが、応答を返さずに接続を切る
	showLimit  int      // 0 以外なら、個別取得に答えるのはこの回数まで(その後は 500)
	shows      int      // 個別取得に答えた回数
	onPlaces   func()   // 場所の一覧に答える直前に呼ぶ
	onRefuse   func()   // createRefuse で借りる要求を断る直前に呼ぶ
}

func newMockRunPod(t *testing.T) *mockRunPod {
	m := &mockRunPod{
		t:           t,
		pods:        map[string]*mockPod{},
		validKey:    testKey,
		forbid:      map[string]bool{},
		force:       map[string]scripted{},
		staleUptime: 3600,
		newDC:       "EUR-IS-1",
		dcFree:      []string{"EU-RO-1", "US-IL-1"},
	}
	m.srv = httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.srv.Close)
	return m
}

// add は最初からある Pod を足す。status は API の値("RUNNING" / "EXITED" など)。
func (m *mockRunPod) add(id, name, status string) *mockPod {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	p := &mockPod{
		id: id, name: name, status: status, gpu: rpGPU4090,
		host: rpHost, port: 21000 + m.seq, started: time.Now().Add(-time.Hour),
	}
	m.pods[id] = p
	return p
}

// status は Pod の状態。無ければ "gone"。
func (m *mockRunPod) status(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.pods[id]; p != nil {
		return p.status
	}
	return "gone"
}

func (m *mockRunPod) port(id string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.pods[id]; p != nil {
		return p.port
	}
	return 0
}

func (m *mockRunPod) podCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.pods)
}

func (m *mockRunPod) requests() []recorded {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]recorded(nil), m.reqs...)
}

// count は method と path が一致する要求の数。
func (m *mockRunPod) count(method, path string) int {
	n := 0
	for _, r := range m.requests() {
		if r.Method == method && r.Path == path {
			n++
		}
	}
	return n
}

func (m *mockRunPod) creates() int { return m.count("POST", "/v2/pods") }

// mutations は状態を変える要求の一覧。
func (m *mockRunPod) mutations() []string {
	var out []string
	for _, r := range m.requests() {
		if r.Method != http.MethodGet {
			out = append(out, r.Method+" "+r.Path+" "+r.Body)
		}
	}
	return out
}

func rpFixture(t testing.TB, name string) map[string]any {
	var doc map[string]any
	if err := json.Unmarshal(readTestdata(t, name), &doc); err != nil {
		t.Error(err)
	}
	return doc
}

func marshalReply(t testing.TB, v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		t.Error(err)
	}
	return b
}

// rpErrorBody は状態コードに対応するエラーの本文。400・401・404 は記録した応答をそのまま使う。
// 402・403・500 は記録が無いので、記録したエラーと同じ形({"detail","status","title"})で作る。
func rpErrorBody(t testing.TB, status int) []byte {
	switch status {
	case 400:
		return readTestdata(t, "runpod_error_no_free_gpus.json")
	case 401:
		return readTestdata(t, "runpod_error_unauthorized.json")
	case 404:
		return readTestdata(t, "runpod_error_not_found.json")
	}
	doc := rpFixture(t, "runpod_error_not_found.json")
	doc["status"], doc["title"], doc["detail"] = status, http.StatusText(status), "mock: "+http.StatusText(status)
	return marshalReply(t, doc)
}

// set は記録した Pod の形の o に、p の状態を書き込む。
func (p *mockPod) set(o map[string]any) map[string]any {
	o["id"], o["name"], o["status"] = p.id, p.name, p.status
	o["gpu"].(map[string]any)["id"] = p.gpu
	o["startedAt"] = p.started.UTC().Format(time.RFC3339Nano)
	if p.cost > 0 {
		o["cost"] = p.cost
	}
	if p.dc != "" {
		o["dataCenterId"] = p.dc
	}
	if p.status != "RUNNING" {
		o["actions"] = rpFixtureActionsExited
	}
	return o
}

var rpFixtureActionsExited = []any{"start", "terminate"}

// withSSH は、動作中の記録の形の o に接続先と稼働時間を書き込む。
func withSSH(o map[string]any, host string, port int, uptime float64) {
	d := o["ssh"].(map[string]any)["direct"].(map[string]any)
	d["host"], d["port"] = host, port
	d["command"] = "ssh root@" + host + " -p " + strconv.Itoa(port)
	o["runtime"].(map[string]any)["uptime"] = uptime
}

// renderShow は個別取得の応答。
func (m *mockRunPod) renderShow(p *mockPod) []byte {
	if p.status != "RUNNING" {
		return marshalReply(m.t, p.set(rpFixture(m.t, "runpod_pod_exited.json")))
	}
	stale := p.staleGet > 0
	if stale {
		p.staleGet--
	}
	if !stale && (p.noSSH || p.sshWait > 0) {
		if p.sshWait > 0 {
			p.sshWait--
		}
		return marshalReply(m.t, p.set(rpFixture(m.t, "runpod_create.json")))
	}
	o := p.set(rpFixture(m.t, "runpod_pod_running.json"))
	if stale {
		withSSH(o, p.host, p.oldPort, m.staleUptime)
	} else {
		withSSH(o, p.host, p.port, float64(int(time.Since(p.started).Seconds())))
	}
	return marshalReply(m.t, o)
}

// renderList は一覧の応答。本物と同じく、接続先と稼働時間は入らない。
func (m *mockRunPod) renderList(q url.Values) []byte {
	var ids []string
	for id := range m.pods {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	from, _ := strconv.Atoi(q.Get("cursor"))
	to := len(ids)
	if m.pageSize > 0 && from+m.pageSize < to {
		to = from + m.pageSize
	}
	items := []any{}
	for _, id := range ids[from:to] {
		p := m.pods[id]
		file := "runpod_pods_list_exited.json"
		if p.status == "RUNNING" {
			file = "runpod_pods_list_running.json"
		}
		items = append(items, p.set(rpFixture(m.t, file)["pods"].([]any)[0].(map[string]any)))
	}
	doc := rpFixture(m.t, "runpod_pods_list_empty.json")
	doc["pods"] = items
	if to < len(ids) {
		pg := doc["pagination"].(map[string]any)
		pg["hasNextPage"], pg["nextCursor"] = true, strconv.Itoa(to)
	}
	return marshalReply(m.t, doc)
}

func (m *mockRunPod) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	m.mu.Lock()
	m.reqs = append(m.reqs, recorded{r.Method, r.URL.Path, r.URL.RawQuery, string(body), r.Header.Get("Authorization")})
	status, reply, drop := m.handle(r, body)
	m.mu.Unlock()
	if drop {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
		return
	}
	if len(reply) > 0 {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(status)
	_, _ = w.Write(reply)
}

func (m *mockRunPod) handle(r *http.Request, body []byte) (status int, reply []byte, drop bool) {
	path := r.URL.Path
	rest, isPod := strings.CutPrefix(path, "/v2/pods/")
	id, isAction := strings.CutSuffix(rest, "/action")
	op := ""
	switch {
	case path == "/v2/pods" && r.Method == http.MethodGet:
		op = "list"
	case path == "/v2/pods" && r.Method == http.MethodPost:
		op = "create"
	case path == "/v2/catalog/gpus" && r.Method == http.MethodGet:
		op = "catalog"
	case path == "/v2/catalog/datacenters" && r.Method == http.MethodGet:
		op = "datacenters"
	case path == "/v2/billing/balance" && r.Method == http.MethodGet:
		op = "balance"
	case isPod && isAction && r.Method == http.MethodPost:
		op = "action"
	case isPod && !isAction && r.Method == http.MethodGet:
		op = "show"
	case isPod && !isAction && r.Method == http.MethodDelete:
		op = "delete"
	default:
		m.t.Errorf("想定外の要求: %s %s", r.Method, path)
		return 404, rpErrorBody(m.t, 404), false
	}
	key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	scoped := m.scopeKey != "" && key == m.scopeKey
	if !scoped && key != m.validKey {
		return 401, rpErrorBody(m.t, 401), false
	}
	if m.forbid[op] && (m.scopeKey == "" || scoped) {
		return 403, rpErrorBody(m.t, 403), false
	}
	if f, ok := m.force[op]; ok {
		return f.status, []byte(f.body), false
	}

	switch op {
	case "list":
		return 200, m.renderList(r.URL.Query()), false
	case "catalog":
		doc := rpFixture(m.t, "runpod_catalog_gpus.json")
		if m.catalogEdit != nil {
			byName := map[string]map[string]any{}
			for _, g := range doc["gpus"].([]any) {
				o := g.(map[string]any)
				byName[o["name"].(string)] = o
			}
			m.catalogEdit(byName)
		}
		return 200, marshalReply(m.t, doc), false
	case "datacenters":
		if m.onPlaces != nil {
			m.onPlaces()
		}
		return 200, readTestdata(m.t, "runpod_catalog_datacenters.json"), false
	case "balance":
		return 200, readTestdata(m.t, "runpod_balance.json"), false
	case "create":
		if m.createDrop {
			return 0, nil, true
		}
		if m.createRefuse > 0 {
			m.createRefuse--
			if m.onRefuse != nil {
				m.onRefuse()
			}
			return 400, readTestdata(m.t, "runpod_error_no_instances.json"), false
		}
		var req struct {
			Name string `json:"name"`
			GPU  struct {
				ID string `json:"id"`
			} `json:"gpu"`
			DataCenterIDs []string `json:"dataCenterIds"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			m.t.Error(err)
		}
		dc := m.newDC
		if len(req.DataCenterIDs) > 0 {
			// 場所を指定した要求は、そのどこにも空きが無ければ断る(本物と同じ)。
			if m.elsewhere.status != 0 {
				return m.elsewhere.status, []byte(m.elsewhere.body), false
			}
			dc = ""
			for _, free := range m.dcFree {
				if dc == "" && slices.Contains(req.DataCenterIDs, free) {
					dc = free
				}
			}
			if dc == "" {
				return 400, readTestdata(m.t, "runpod_error_no_instances.json"), false
			}
		}
		m.seq++
		m.newNo++
		p := &mockPod{
			id: "podnew00" + strconv.Itoa(m.newNo), name: req.Name, status: "RUNNING", gpu: req.GPU.ID,
			host: rpOtherHost, port: 22000 + m.seq, started: time.Now(), sshWait: 1, noSSH: m.noSSH, dc: dc,
		}
		if n := m.newNo - 1; n < len(m.newSSHWait) {
			p.sshWait, p.noSSH = m.newSSHWait[n], p.noSSH || m.newSSHWait[n] < 0
		}
		m.pods[p.id] = p
		if m.onCreate != nil {
			m.onCreate(p.id, p.port)
		}
		if m.lostCreate == m.newNo {
			return 0, nil, true
		}
		return 201, marshalReply(m.t, p.set(rpFixture(m.t, "runpod_create.json"))), false
	}

	p := m.pods[id]
	if p == nil {
		return 404, rpErrorBody(m.t, 404), false
	}
	switch op {
	case "show":
		if m.showLimit != 0 && m.shows >= m.showLimit {
			return 500, rpErrorBody(m.t, 500), false
		}
		m.shows++
		return 200, m.renderShow(p), false
	case "delete":
		if m.onDelete != nil {
			m.onDelete(id)
		}
		if !m.deleteNoop {
			delete(m.pods, id)
		}
		return 204, nil, false
	}
	var req struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(body, &req)
	switch req.Action {
	case "stop":
		if !m.stopNoop {
			p.status = "EXITED"
		}
		file := "runpod_action_stop.json"
		if p.status == "RUNNING" {
			file = "runpod_action_start.json"
		}
		return 200, marshalReply(m.t, p.set(rpFixture(m.t, file))), false
	case "start":
		if m.startStatus != 0 {
			return m.startStatus, rpErrorBody(m.t, m.startStatus), false
		}
		if p.refuse != 0 {
			return p.refuse, rpErrorBody(m.t, p.refuse), false
		}
		// 再開のたびにポートが変わる
		p.oldPort, p.port = p.port, p.port+100
		p.status, p.started, p.staleGet = "RUNNING", time.Now(), m.staleGets
		o := p.set(rpFixture(m.t, "runpod_action_start.json"))
		withSSH(o, p.host, p.oldPort, m.staleUptime)
		return 200, marshalReply(m.t, o), false
	}
	m.t.Errorf("想定外の操作: %q", body)
	return 400, rpErrorBody(m.t, 400), false
}

// --- 実行環境 ---

// rpEnv は RunPod を使う実行環境。埋め込んだ env の m(vast.ai の模擬)は使われないことを確かめるのに使う。
type rpEnv struct {
	*env
	rp *mockRunPod
}

const rpPublicKey = "ssh-ed25519 AAAAFAKEKEY"

func newRunPodEnv(t *testing.T) *rpEnv {
	t.Helper()
	e := newEnv(t)
	rp := newMockRunPod(t)
	c := e.cfg
	c.Service = svcRunPod
	c.APIBase = rp.srv.URL
	c.Image = svcRunPod.Image
	c.DiskGB = 10
	c.MaxPrice = "1.00"
	c.GPU = "RTX 4090"
	c.GPUNames = []string{"RTX 4090"}
	c.SlowBootSec = svcRunPod.SlowBootSec
	c.KnownHosts = filepath.Join(e.dir, "ssh", "known_hosts_katago_gaas"+svcRunPod.Suffix)
	e.writeFile(c.KeyFile+".pub", rpPublicKey+" test\n")
	e.api = nil
	e.app.api = newProvider(c)
	return &rpEnv{env: e, rp: rp}
}

func (e *rpEnv) provider() *RunPod {
	e.t.Helper()
	r, ok := e.app.api.(*RunPod)
	if !ok {
		e.t.Fatalf("RunPod の呼び出しではありません: %T", e.app.api)
	}
	return r
}

const rpT = 5 * time.Second

// --- 呼び出し単位 ---

func TestRunPodProviderSelected(t *testing.T) {
	e := newRunPodEnv(t)
	e.provider()
	if _, ok := e.app.api.(keyRegistrar); ok {
		t.Error("RunPod では SSH 鍵を登録しないはず")
	}
	if _, ok := e.app.api.(offerExplainer); !ok {
		t.Error("候補が無い理由を説明できないはず")
	}
}

func TestRunPodStatusMapping(t *testing.T) {
	cases := []struct{ status, actual, intended string }{
		{"RUNNING", "running", "running"},
		{"EXITED", "exited", "stopped"},
		{"PROVISIONING", "loading", "running"},
		{"STARTING", "loading", "running"},
		{"ERROR", "error", ""},
	}
	for _, c := range cases {
		t.Run(c.status, func(t *testing.T) {
			e := newRunPodEnv(t)
			e.rp.add("pod1", "katago", c.status)
			list, err := e.provider().ListInstances(bg, rpT)
			if err != nil || len(list) != 1 {
				t.Fatalf("一覧 = %+v, %v", list, err)
			}
			one, err := e.provider().ShowInstance(bg, rpT, "pod1")
			if err != nil || one == nil {
				t.Fatalf("個別 = %+v, %v", one, err)
			}
			for _, i := range []Instance{list[0], *one} {
				if i.ID != "pod1" || i.Label != "katago" || i.ActualStatus != c.actual || i.IntendedStatus != c.intended {
					t.Errorf("状態 = %+v", i)
				}
				if i.GPUName != "RTX 4090" || i.DiskSpace != 10 || formatMoney(i.monthlyDisk()) != "2.00" || i.DphTotal != 0.25 {
					t.Errorf("項目 = %+v", i)
				}
				if i.stopped() != (c.status == "EXITED") {
					t.Errorf("停止済みの判定 = %v", i.stopped())
				}
			}
			// 一覧には接続先が入らない
			if list[0].sshPort() != 0 {
				t.Errorf("一覧にポートがあります: %d", list[0].sshPort())
			}
			if c.status != "RUNNING" && one.sshPort() != 0 {
				t.Errorf("動作中でないのにポートがあります: %d", one.sshPort())
			}
		})
	}
}

func TestRunPodTerminatedSkipped(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.add("pod1", "katago", "TERMINATED")
	e.rp.add("pod2", "katago", "EXITED")
	list, err := e.provider().ListInstances(bg, rpT)
	if err != nil || len(list) != 1 || list[0].ID != "pod2" {
		t.Errorf("一覧 = %+v, %v", list, err)
	}
	if i, err := e.provider().ShowInstance(bg, rpT, "pod1"); i != nil || err != nil {
		t.Errorf("破棄済みの Pod: %+v, %v", i, err)
	}
}

func TestRunPodListPagination(t *testing.T) {
	e := newRunPodEnv(t)
	for _, id := range []string{"pod1", "pod2", "pod3"} {
		e.rp.add(id, "katago", "EXITED")
	}
	e.rp.pageSize = 1
	list, err := e.provider().ListInstances(bg, rpT)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, i := range list {
		ids = append(ids, i.ID)
	}
	if !reflect.DeepEqual(ids, []string{"pod1", "pod2", "pod3"}) {
		t.Errorf("一覧 = %v", ids)
	}
	var cursors []string
	for _, r := range e.rp.requests() {
		q, _ := url.ParseQuery(r.Query)
		cursors = append(cursors, q.Get("cursor"))
		if r.Auth != "Bearer "+testKey || q.Get("limit") != "100" {
			t.Errorf("要求 = %+v", r)
		}
	}
	if !reflect.DeepEqual(cursors, []string{"", "1", "2"}) {
		t.Errorf("cursor = %q", cursors)
	}
}

// 記録した応答をそのまま読めること。
func TestRunPodRecordedReplies(t *testing.T) {
	e := newRunPodEnv(t)
	for file, want := range map[string]int{"runpod_pods_list_running.json": 1, "runpod_pods_list_exited.json": 1, "runpod_pods_list_empty.json": 0} {
		e.rp.force["list"] = scripted{200, string(readTestdata(t, file))}
		if list, err := e.provider().ListInstances(bg, rpT); err != nil || len(list) != want {
			t.Errorf("%s: %+v, %v", file, list, err)
		}
	}
	e.rp.force["show"] = scripted{200, string(readTestdata(t, "runpod_pod_exited.json"))}
	i, err := e.provider().ShowInstance(bg, rpT, "pod0example001")
	if err != nil || i == nil || !i.stopped() || i.sshPort() != 0 || i.GPUName != "RTX A4000" || i.Geolocation != "EUR-IS-1" {
		t.Errorf("停止中 = %+v, %v", i, err)
	}
	// 記録の開始時刻は過去なので、稼働時間(32 秒)は「起動からの時間」に収まる
	e.rp.force["show"] = scripted{200, string(readTestdata(t, "runpod_pod_running.json"))}
	i, err = e.provider().ShowInstance(bg, rpT, "pod0example001")
	if err != nil || i == nil {
		t.Fatalf("動作中 = %+v, %v", i, err)
	}
	p := rpPod{}
	if err := json.Unmarshal(readTestdata(t, "runpod_pod_running.json"), &p); err != nil {
		t.Fatal(err)
	}
	started, err := time.Parse(time.RFC3339Nano, p.StartedAt)
	if err != nil {
		t.Fatal(err)
	}
	// 応答の時刻を開始の 40 秒後にすれば新しい応答、10 秒後なら稼働時間が長すぎるので前回のもの
	if got, ok := p.instance(started.Add(40 * time.Second)); !ok || got.PublicIP != "192.0.2.10" || got.sshPort() != 21043 {
		t.Errorf("新しい応答 = %+v", got)
	}
	if got, ok := p.instance(started.Add(10 * time.Second)); !ok || got.sshPort() != 0 || got.PublicIP != "" {
		t.Errorf("前回の起動の応答 = %+v", got)
	}
}

func TestRunPodListAndShowErrors(t *testing.T) {
	bad := map[string]scripted{
		"http500":      {500, string(rpErrorBody(t, 500))},
		"http401":      {401, string(rpErrorBody(t, 401))},
		"http403":      {403, string(rpErrorBody(t, 403))},
		"not json":     {200, "<html>"},
		"empty object": {200, "{}"},
		"empty body":   {200, ""},
	}
	for name, reply := range bad {
		t.Run(name, func(t *testing.T) {
			e := newRunPodEnv(t)
			e.rp.force["list"] = reply
			e.rp.force["show"] = reply
			if list, err := e.provider().ListInstances(bg, rpT); err == nil {
				t.Errorf("一覧がエラーになりません: %v", list)
			}
			if i, err := e.provider().ShowInstance(bg, rpT, "pod1"); err == nil {
				t.Errorf("個別がエラーになりません: %+v", i)
			}
		})
	}
	// 次のページがいつまでもある場合
	e := newRunPodEnv(t)
	doc := rpFixture(t, "runpod_pods_list_running.json")
	pg := doc["pagination"].(map[string]any)
	pg["hasNextPage"], pg["nextCursor"] = true, "x"
	e.rp.force["list"] = scripted{200, string(marshalReply(t, doc))}
	if list, err := e.provider().ListInstances(bg, rpT); err == nil {
		t.Errorf("ページが終わらないのにエラーになりません: %d 件", len(list))
	}
}

func TestRunPodShowMissing(t *testing.T) {
	e := newRunPodEnv(t)
	if i, err := e.provider().ShowInstance(bg, rpT, "nopod"); i != nil || err != nil {
		t.Errorf("存在しない ID: %+v, %v", i, err)
	}
	oneRequest(t, e.rp.requests(), "GET", "/v2/pods/nopod")
}

// 再開した直後の、前回の起動の接続先は使わない。
func TestRunPodStaleRuntime(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.add("pod1", "katago", "EXITED")
	e.rp.staleGets = 1
	if err := e.provider().SetState(bg, rpT, "pod1", "running"); err != nil {
		t.Fatal(err)
	}
	i, err := e.provider().ShowInstance(bg, rpT, "pod1")
	if err != nil || i == nil || i.ActualStatus != "running" || i.sshPort() != 0 || i.PublicIP != "" {
		t.Errorf("前回の接続先を返しています: %+v, %v", i, err)
	}
	i, err = e.provider().ShowInstance(bg, rpT, "pod1")
	if err != nil || i == nil || i.sshPort() != e.rp.port("pod1") || i.PublicIP != rpHost {
		t.Errorf("新しい接続先を読めません: %+v, %v", i, err)
	}
}

func TestRunPodInvalidIDs(t *testing.T) {
	e := newRunPodEnv(t)
	r := e.provider()
	for _, id := range []string{"", "a/b", "../pods", "a?x=1", "a b", "a%2F", strings.Repeat("a", 65)} {
		if _, err := r.ShowInstance(bg, rpT, id); err == nil {
			t.Errorf("ShowInstance(%q) がエラーになりません", id)
		}
		if err := r.SetState(bg, rpT, id, "running"); err == nil {
			t.Errorf("SetState(%q) がエラーになりません", id)
		}
		if err := r.Destroy(bg, rpT, id); err == nil {
			t.Errorf("Destroy(%q) がエラーになりません", id)
		}
	}
	if err := r.SetState(bg, rpT, "pod1", "restart"); err == nil {
		t.Error("想定していない状態を受け付けています")
	}
	if rs := e.rp.requests(); len(rs) != 0 {
		t.Errorf("要求を出しています: %v", rs)
	}
}

func TestRunPodSetState(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.add("pod1", "katago", "RUNNING")
	for state, action := range map[string]string{"stopped": "stop", "running": "start"} {
		before := len(e.rp.requests())
		if err := e.provider().SetState(bg, rpT, "pod1", state); err != nil {
			t.Fatalf("%s: %v", state, err)
		}
		r := oneRequest(t, e.rp.requests()[before:], "POST", "/v2/pods/pod1/action")
		wantJSON(t, r.Body, `{"action":"`+action+`"}`)
	}
}

func TestRunPodSetStateErrors(t *testing.T) {
	cases := []struct {
		state            string
		status           int
		refused, noFunds bool
	}{
		{"running", 400, true, false},
		{"running", 402, false, true},
		{"running", 500, false, false},
		{"running", 404, false, false},
		{"stopped", 400, false, false},
		{"stopped", 402, false, false},
		{"stopped", 500, false, false},
	}
	for _, c := range cases {
		e := newRunPodEnv(t)
		e.rp.force["action"] = scripted{c.status, string(rpErrorBody(t, c.status))}
		err := e.provider().SetState(bg, rpT, "pod1", c.state)
		if err == nil || errors.Is(err, errStartRefused) != c.refused || errors.Is(err, errNoFunds) != c.noFunds {
			t.Errorf("%s %d: %v", c.state, c.status, err)
		}
	}
}

// 断られた応答の本文を読み切れなくても(途中で通信が切れても)、状態コードで理由を見分ける。
func TestRunPodSetStateRefusalWithBrokenBody(t *testing.T) {
	for _, c := range []struct {
		status           int
		refused, noFunds bool
	}{{400, true, false}, {402, false, true}, {500, false, false}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "1000") // 本文は途中まで
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(`{"detail":`))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}))
		e := newRunPodEnv(t)
		p := e.provider()
		p.Base = srv.URL
		err := p.SetState(bg, rpT, "pod1", "running")
		srv.Close()
		if err == nil || errors.Is(err, errStartRefused) != c.refused || errors.Is(err, errNoFunds) != c.noFunds {
			t.Errorf("%d: %v", c.status, err)
		}
	}
}

func TestRunPodDestroy(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.add("pod1", "katago", "RUNNING")
	if err := e.provider().Destroy(bg, rpT, "pod1"); err != nil {
		t.Fatal(err)
	}
	oneRequest(t, e.rp.requests(), "DELETE", "/v2/pods/pod1")
	if got := e.rp.status("pod1"); got != "gone" {
		t.Errorf("状態 = %s", got)
	}
	if err := e.provider().Destroy(bg, rpT, "pod1"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("存在しない Pod の破棄: %v", err)
	}
}

func TestRunPodSearchOffers(t *testing.T) {
	e := newRunPodEnv(t)
	offers, err := e.provider().SearchOffers(bg, rpT)
	if err != nil {
		t.Fatal(err)
	}
	want := []Offer{{ID: rpGPU4090, GPUName: "RTX 4090", DphTotal: 0.89, Geolocation: "Secure Cloud", StorageCost: 0.20}}
	if !reflect.DeepEqual(offers, want) {
		t.Errorf("候補 = %+v", offers)
	}
	if why := e.provider().whyNoOffers(); why != "" {
		t.Errorf("候補があるのに理由があります: %s", why)
	}
	r := oneRequest(t, e.rp.requests(), "GET", "/v2/catalog/gpus")
	q, err := url.ParseQuery(r.Query)
	if err != nil || q.Get("include") != "AVAILABILITY" || q.Get("product") != "POD" {
		t.Errorf("クエリ = %q", r.Query)
	}
}

func TestRunPodSearchNoOffers(t *testing.T) {
	cases := map[string]struct {
		names    []string
		maxPrice string
		edit     func(map[string]map[string]any)
		why      []string
	}{
		"空きが無い": {[]string{"RTX 3090"}, "1.00", nil, []string{"RTX 3090", "空きがありません"}},
		"上限超え":  {[]string{"RTX 4090"}, "0.50", nil, []string{"$0.89", "上限 $0.50"}},
		"Secure Cloud に無い": {[]string{"RTX 3090 Ti"}, "1.00", func(g map[string]map[string]any) {
			g["RTX 3090 Ti"]["availability"] = "HIGH"
		}, []string{"RTX 3090 Ti", "提供されていません"}},
		"該当する GPU が無い": {[]string{"RTX 9999"}, "1.00", nil, nil},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := newRunPodEnv(t)
			e.cfg.GPUNames, e.cfg.MaxPrice = c.names, c.maxPrice
			e.rp.catalogEdit = c.edit
			offers, err := e.provider().SearchOffers(bg, rpT)
			if err != nil || len(offers) != 0 {
				t.Fatalf("候補 = %+v, %v", offers, err)
			}
			why := e.provider().whyNoOffers()
			if c.why == nil && why != "" {
				t.Errorf("理由 = %q", why)
			}
			for _, s := range c.why {
				if !strings.Contains(why, s) {
					t.Errorf("理由に %q がありません: %q", s, why)
				}
			}
		})
	}
}

// 前の検索の理由が、候補のある検索の後に残らないこと。上限ちょうどの料金は対象にする。
func TestRunPodSearchReasonReset(t *testing.T) {
	e := newRunPodEnv(t)
	e.cfg.MaxPrice = "0.10"
	if _, err := e.provider().SearchOffers(bg, rpT); err != nil || e.provider().whyNoOffers() == "" {
		t.Fatalf("理由がありません: %v", err)
	}
	e.cfg.MaxPrice = "0.89"
	offers, err := e.provider().SearchOffers(bg, rpT)
	if err != nil || len(offers) != 1 || e.provider().whyNoOffers() != "" {
		t.Errorf("候補 = %+v, %v, 理由 = %q", offers, err, e.provider().whyNoOffers())
	}
}

func TestRunPodSearchErrors(t *testing.T) {
	for name, reply := range map[string]scripted{
		"http500":      {500, string(rpErrorBody(t, 500))},
		"not json":     {200, "<html>"},
		"empty object": {200, "{}"},
	} {
		e := newRunPodEnv(t)
		e.rp.force["catalog"] = reply
		if offers, err := e.provider().SearchOffers(bg, rpT); err == nil {
			t.Errorf("%s: エラーになりません: %v", name, offers)
		}
	}
}

func TestRunPodCreateRequest(t *testing.T) {
	e := newRunPodEnv(t)
	e.cfg.DiskGB = 25
	boot := renderOnstart(e.cfg)
	verdict, id, _ := e.provider().Create(bg, rpT, rpGPU4090, boot)
	if verdict != createOK || id != rpFirstNew {
		t.Fatalf("結果 = %s %q", verdict, id)
	}
	r := oneRequest(t, e.rp.requests(), "POST", "/v2/pods")
	var body struct {
		Name  string `json:"name"`
		Image string `json:"image"`
		GPU   struct {
			ID    string `json:"id"`
			Count int    `json:"count"`
		} `json:"gpu"`
		Cloud  string `json:"cloud"`
		Disk   int    `json:"disk"`
		Mounts struct {
			Persistent struct {
				Size int    `json:"size"`
				Path string `json:"path"`
			} `json:"persistent"`
		} `json:"mounts"`
		Ports []string          `json:"ports"`
		Env   map[string]string `json:"env"`
		Cmd   []string          `json:"cmd"`
	}
	if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
		t.Fatal(err)
	}
	if body.Name != e.cfg.Label || body.Image != e.cfg.Image || body.GPU.ID != rpGPU4090 || body.GPU.Count != 1 {
		t.Errorf("名前・イメージ・GPU = %+v", body)
	}
	if body.Cloud != "SECURE" || body.Disk != 10 || body.Mounts.Persistent.Size != 25 || body.Mounts.Persistent.Path != "/workspace" {
		t.Errorf("種類・ディスク = %+v", body)
	}
	if !reflect.DeepEqual(body.Ports, []string{"22/tcp"}) {
		t.Errorf("ports = %v", body.Ports)
	}
	if !reflect.DeepEqual(body.Env, map[string]string{"PUBLIC_KEY": rpPublicKey + " katago-gaas"}) {
		t.Errorf("env = %v", body.Env)
	}
	if len(body.Cmd) != 3 || body.Cmd[0] != "bash" || body.Cmd[1] != "-c" {
		t.Fatalf("cmd の形 = %d 要素", len(body.Cmd))
	}
	if !strings.HasPrefix(body.Cmd[2], boot) || !strings.HasSuffix(strings.TrimSpace(body.Cmd[2]), "\nexec /start.sh") {
		t.Error("起動スクリプトの後で /start.sh に進んでいません")
	}
}

func TestRunPodCreateVerdicts(t *testing.T) {
	cases := map[string]struct {
		setup func(m *mockRunPod)
		want  string
	}{
		"created": {func(*mockRunPod) {}, createOK},
		"refused": {func(m *mockRunPod) {
			m.force["create"] = scripted{400, string(readTestdata(m.t, "runpod_error_no_instances.json"))}
		}, createRefused},
		"http500":        {func(m *mockRunPod) { m.force["create"] = scripted{500, string(rpErrorBody(m.t, 500))} }, createUnknown},
		"2xx unreadable": {func(m *mockRunPod) { m.force["create"] = scripted{201, "<html>"} }, createUnknown},
		"4xx unreadable": {func(m *mockRunPod) { m.force["create"] = scripted{429, "Too Many Requests"} }, createUnknown},
		"2xx no id":      {func(m *mockRunPod) { m.force["create"] = scripted{201, "{}"} }, createUnknown},
		"drop":           {func(m *mockRunPod) { m.createDrop = true }, createUnknown},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := newRunPodEnv(t)
			c.setup(e.rp)
			verdict, id, raw := e.provider().Create(bg, rpT, rpGPU4090, "true")
			if verdict != c.want || (id != "") != (c.want == createOK) {
				t.Errorf("結果 = %s %q (%s)", verdict, id, raw)
			}
			if name == "refused" && !strings.Contains(raw, "no longer any instances available") {
				t.Errorf("理由が入っていません: %s", raw)
			}
			if strings.Contains(raw, "AAAA") || strings.Contains(raw, "REDACTED katago-gaas") {
				t.Errorf("公開鍵が記録に入っています: %s", raw)
			}
			if n := e.rp.creates(); n != 1 {
				t.Errorf("借りる要求 = %d 回", n)
			}
		})
	}
}

// 要求を出す前に分かる誤りは「断られた」にする。
func TestRunPodCreateLocalProblems(t *testing.T) {
	cases := map[string]struct {
		setup func(e *rpEnv)
		offer string
	}{
		"公開鍵が無い": {func(e *rpEnv) {
			if err := os.Remove(e.cfg.KeyFile + ".pub"); err != nil {
				e.t.Fatal(err)
			}
		}, rpGPU4090},
		"公開鍵が壊れている":    {func(e *rpEnv) { e.writeFile(e.cfg.KeyFile+".pub", "garbage\n") }, rpGPU4090},
		"GPU の ID が不正": {func(*rpEnv) {}, "../x"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := newRunPodEnv(t)
			c.setup(e)
			verdict, id, raw := e.provider().Create(bg, rpT, c.offer, "true")
			if verdict != createRefused || id != "" || raw == "" {
				t.Errorf("結果 = %s %q %q", verdict, id, raw)
			}
			if rs := e.rp.requests(); len(rs) != 0 {
				t.Errorf("要求を出しています: %v", rs)
			}
		})
	}
}

func TestRunPodSummaryHidesPublicKey(t *testing.T) {
	doc := rpFixture(t, "runpod_create.json")
	doc["env"].(map[string]any)["PUBLIC_KEY"] = "ssh-ed25519 AAAAUNIQUEVALUE katago-gaas"
	got := rpSummary(201, marshalReply(t, doc))
	for _, s := range []string{"HTTP 201", "pod0example001", "RUNNING"} {
		if !strings.Contains(got, s) {
			t.Errorf("要約に %q がありません: %s", s, got)
		}
	}
	for _, s := range []string{"PUBLIC_KEY", "AAAAUNIQUEVALUE", "ssh-ed25519"} {
		if strings.Contains(got, s) {
			t.Errorf("要約に %q があります: %s", s, got)
		}
	}
	if got := rpSummary(500, []byte("AAAAUNIQUEVALUE")); strings.Contains(got, "AAAAUNIQUEVALUE") {
		t.Errorf("読めない本文が入っています: %s", got)
	}
}

func TestRunPodCredit(t *testing.T) {
	e := newRunPodEnv(t)
	got, err := e.provider().Credit(bg, rpT)
	if err != nil || got != 9.7 {
		t.Errorf("残高 = %v, %v", got, err)
	}
	oneRequest(t, e.rp.requests(), "GET", "/v2/billing/balance")
	for name, reply := range map[string]scripted{
		"http500":    {500, string(rpErrorBody(t, 500))},
		"not json":   {200, "<html>"},
		"no balance": {200, "{}"},
	} {
		e.rp.force["balance"] = reply
		if v, err := e.provider().Credit(bg, rpT); err == nil {
			t.Errorf("%s: エラーになりません: %v", name, v)
		}
	}
}

func TestRunPodCheckKey(t *testing.T) {
	e := newRunPodEnv(t)
	if got, err := e.provider().CheckKey(bg, rpT); err != nil || got != 9.7 {
		t.Errorf("成功 = %v, %v", got, err)
	}
	var paths []string
	for _, r := range e.rp.requests() {
		paths = append(paths, r.Method+" "+r.Path)
	}
	if !reflect.DeepEqual(paths, []string{"GET /v2/pods", "GET /v2/catalog/gpus", "GET /v2/billing/balance"}) {
		t.Errorf("要求 = %v", paths)
	}

	e.provider().SetKey("wrong-key")
	if _, err := e.provider().CheckKey(bg, rpT); !errors.Is(err, errBadKey) {
		t.Errorf("誤ったキー: %v", err)
	}

	for _, op := range []string{"list", "catalog", "balance"} {
		e := newRunPodEnv(t)
		e.rp.forbid[op] = true
		if _, err := e.provider().CheckKey(bg, rpT); !errors.Is(err, errKeyScope) {
			t.Errorf("%s の権限が無い: %v", op, err)
		}
		e = newRunPodEnv(t)
		e.rp.force[op] = scripted{500, string(rpErrorBody(t, 500))}
		if _, err := e.provider().CheckKey(bg, rpT); err == nil || errors.Is(err, errBadKey) || errors.Is(err, errKeyScope) {
			t.Errorf("%s が 500: %v", op, err)
		}
	}
}
