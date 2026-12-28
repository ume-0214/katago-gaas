package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// 模擬の ssh(と ssh-keygen)と LizzieYzy。テストの並びに関係なく使えるよう、最初に1回だけ作る。
var (
	fakeSSHPath    string
	fakeLizziePath string
)

// ssh の模擬。-F で渡される設定ファイル(<テスト用フォルダ>/ssh/katago_gaas.conf)から
// テスト用フォルダを割り出す。fail_<段階> のファイルがあれば失敗する(中身がポート番号なら、そのポートだけ)。
const fakeSSHScript = `#!/bin/sh
d=$(dirname "$(dirname "$2")")
port=$(sed -n 's/^  Port //p' "$2")
for last in "$@"; do :; done
fail() {
  [ -e "$d/fail_$1" ] || return 1
  p=$(cat "$d/fail_$1")
  [ -z "$p" ] || [ "$p" = "$port" ]
}
# hang_<段階> のファイルがあれば、その段階で固まる(応答しない接続の代わり)。
hang() { [ -e "$d/hang_$1" ] && exec sleep 60; }
# 「準備と確認が済んだ印」はインスタンスごと(ポート番号ごと)に mark_<ポート> に残す。
case "$last" in
  "echo KV_UP;"*)
    echo "quick $port" >> "$d/ssh_calls"; printf %s "$last" > "$d/quick_cmd"; hang quick
    { fail connect || fail quick; } && exit 255
    want=${last#*= x}; want=${want%% *}
    echo KV_UP
    # prep_pending(中身は残りの回数)があれば、起動時の準備がまだ動いていると答える。
    if [ -e "$d/prep_pending" ]; then
      n=$(cat "$d/prep_pending")
      if [ "$n" -gt 0 ]; then echo $((n - 1)) > "$d/prep_pending"; echo KV_PREP; exit 0; fi
    fi
    [ -e "$d/mark_$port" ] && [ "$(cat "$d/mark_$port")" = "$want" ] && echo KV_VERIFIED
    { fail watchdog || fail quickwatchdog; } || echo KV_WATCHDOG
    fail quickexit && exit 255
    exit 0 ;;
  "echo "*" > /root/katago/.katago-gaas-verified")
    echo "mark $port" >> "$d/ssh_calls"; printf %s "$last" > "$d/mark_cmd"; fail mark && exit 1
    v=${last#echo }; printf '%s\n' "${v%% *}" > "$d/mark_$port"; exit 0 ;;
  true) echo "connect $port" >> "$d/ssh_calls"; fail connect && exit 255; exit 0 ;;
  "bash -s") echo "setup $port" >> "$d/ssh_calls"; cat > "$d/setup_stdin"; hang setup; fail setup && exit 1; exit 0 ;;
  /root/katago/gtp.sh) echo "gtp $port" >> "$d/ssh_calls"; cat > "$d/gtp_stdin"; fail gtp && exit 1; printf '= KataGo\n\n= \n\n'; fail gtpexit && exit 1; exit 0 ;;
  *watchdog*) echo "watchdog $port" >> "$d/ssh_calls"; printf %s "$last" > "$d/watchdog_cmd"; fail watchdog && exit 1; exit 0 ;;
esac
exit 99
`

// ssh-keygen の模擬。-f で渡される鍵(<テスト用フォルダ>/ssh/<名前>)からテスト用フォルダを割り出す。
// fail_keygen があれば常に失敗し、fail_keygen_pub があれば公開鍵の作り直し(-y)だけ失敗する。
// 秘密鍵の中身は "fake-private <番号>" で、公開鍵の本体はその番号から決まる。
const fakeKeygenScript = `#!/bin/sh
mode=new comment= path=
while [ $# -gt 0 ]; do
  case "$1" in
    -q) ;;
    -t) [ "$2" = ed25519 ] || exit 98; shift ;;
    -N) [ -z "$2" ] || exit 98; shift ;;
    -C) comment=$2; shift ;;
    -f) path=$2; shift ;;
    -y) mode=pub ;;
    *) exit 99 ;;
  esac
  shift
done
[ -n "$path" ] || exit 99
d=$(dirname "$(dirname "$path")")
echo "$mode" >> "$d/keygen_calls"
[ -e "$d/fail_keygen" ] && exit 1
if [ "$mode" = pub ]; then
  [ -e "$d/fail_keygen_pub" ] && exit 1
  [ -f "$path" ] || exit 1
  echo "ssh-ed25519 AAAAFAKE$(awk '{print $2; exit}' "$path")"
  exit 0
fi
[ -e "$path" ] && exit 1
id=$$x$(date +%N)
echo "fake-private $id" > "$path"
echo "ssh-ed25519 AAAAFAKE$id $comment" > "$path.pub"
exit 0
`

// LizzieYzy の模擬。作業フォルダは LizzieDir。
const fakeLizzieScript = `#!/bin/sh
echo run >> lizzie.runs
case "$1" in
  ok) exit 0 ;;
  fail) exit 7 ;;
  sleep) echo $$ > lizzie.pid.tmp; mv lizzie.pid.tmp lizzie.pid; exec sleep 30 ;;
esac
exit 99
`

func TestMain(m *testing.M) {
	// 外部へは一切つながない。
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil || (host != "127.0.0.1" && host != "::1") {
			return nil, errors.New("テストから外部への接続は禁止: " + addr)
		}
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
	http.DefaultTransport = tr

	dir, err := os.MkdirTemp("", "katago-gaas-test")
	if err != nil {
		panic(err)
	}
	fakeSSHPath = filepath.Join(dir, "ssh")
	fakeLizziePath = filepath.Join(dir, "lizzie")
	keygenPath := filepath.Join(dir, "ssh-keygen")
	for path, body := range map[string]string{fakeSSHPath: fakeSSHScript, keygenPath: fakeKeygenScript, fakeLizziePath: fakeLizzieScript} {
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			panic(err)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func readTestdata(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// --- 模擬 API サーバー ---

type mockInst struct {
	id               int64
	label            string
	actual, intended string
	port             int

	pending    string // 次に移る状態("running" / "stopped")
	countdown  int    // あと何回の参照で移るか
	hidden     int    // あと何回の一覧のあいだ現れないか
	neverStart bool   // 起動を要求しても running にならない
	refuse     bool   // 起動を要求すると「GPU が空いていないので順番待ちにした」と断られる
	queued     bool   // 断られた起動の要求が、順番待ちとして残っている(GPU が空くとひとりでに起動する)
	gpu        string // GPU の名前(空なら、記録した応答のまま = RTX 3090)
}

type recorded struct {
	Method, Path, Query, Body, Auth string
}

// createReply は借りる要求への応じ方。
type createReply struct {
	kind   string // "ok"(既定) / "refused" / "429" / "500" / "drop" / "nocontract"
	appear bool   // "500" / "drop" / "nocontract" でも実際には借りられている
	hidden int    // 借りた後、この回数の一覧には現れない
}

type mockAPI struct {
	t   *testing.T
	srv *httptest.Server

	mu      sync.Mutex
	insts   map[int64]*mockInst
	reqs    []recorded
	started map[int64]bool // この実行で動かし始めた(再開・新規レンタルした)インスタンス
	nextSeq int
	lists   int
	creates []int64 // 借りる要求の対象(候補の ID)
	states  int     // 停止・起動の要求の回数
	deletes int

	// アカウントに登録された SSH 公開鍵と、その要求への応じ方
	sshKeys       []string
	sshPosts      int
	sshBusy       int  // 次の K 回の登録を 429 にする
	sshPostStatus int  // 0 以外なら登録をこの状態コードで失敗させる
	sshPostLost   bool // 登録に成功と返すが、一覧に加えない
	sshListStatus int  // 0 以外なら一覧をこの状態コードで失敗させる

	// 残高の取得への応じ方
	validKeys  map[string]bool // nil でなければ、ここに無い API キーは 401
	userBody   []byte
	userStatus int

	// 挙動の差し替え
	stopAfter     int  // 停止の要求の後、この回数目の一覧で停止済みになる
	stopNever     bool // 停止の要求は受け付けるが、止まらない
	stopIgnore    int  // 最初の K 回の停止の要求を 500 で失敗させる
	startAfter    int  // 起動の後、この回数目の参照で running になる
	destroyNever  map[int64]bool
	destroyNoop   bool // 破棄の要求に成功と返すが、消さない
	destroyIgnore int  // 最初の K 回の破棄の要求を 500 で失敗させる
	listFail      int  // 次の K 回の一覧を 500 にする
	listDown      bool // 一覧がずっと 500
	searchBody    []byte
	searchStatus  int
	createFn      func(n int) createReply  // n は 1 始まり
	onRequest     func(kind string, n int) // 応答を書く直前に呼ぶ。kind: list / show / running / stopped / destroy / search / create
}

func newMockAPI(t *testing.T) *mockAPI {
	m := &mockAPI{
		t:            t,
		insts:        map[int64]*mockInst{},
		started:      map[int64]bool{},
		destroyNever: map[int64]bool{},
		stopAfter:    2,
		startAfter:   2,
	}
	m.srv = httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.srv.Close)
	return m
}

// add は最初からあるインスタンスを足す。state は "stopped" か "running"。
func (m *mockAPI) add(id int64, label, state string) *mockInst {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSeq++
	i := &mockInst{id: id, label: label, port: 19000 + m.nextSeq}
	i.set(state)
	m.insts[id] = i
	return i
}

func (i *mockInst) set(state string) {
	switch state {
	case "running":
		i.actual, i.intended = "running", "running"
	case "stopped":
		i.actual, i.intended = "exited", "stopped"
	default:
		panic("unknown state " + state)
	}
	i.pending, i.countdown = "", 0
}

func (m *mockAPI) update(fn func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fn()
}

// state は "actual/intended"。無ければ "gone"。
func (m *mockAPI) state(id int64) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.insts[id]
	if i == nil {
		return "gone"
	}
	return i.actual + "/" + i.intended
}

func (m *mockAPI) requests() []recorded {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]recorded(nil), m.reqs...)
}

// mutations は状態を変える要求(停止・起動・破棄・レンタル)の一覧。
func (m *mockAPI) mutations() []string {
	var out []string
	for _, r := range m.requests() {
		if r.Method == http.MethodDelete || r.Method == http.MethodPut {
			out = append(out, r.Method+" "+r.Path+" "+r.Body)
		}
	}
	return out
}

func (m *mockAPI) createCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.creates)
}

func (m *mockAPI) instanceCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.insts)
}

// advance は参照1回分だけ状態を進める。
func (m *mockAPI) advance(i *mockInst, isList bool) {
	if i.pending == "" || (i.pending == "stopped" && !isList) {
		return
	}
	i.countdown--
	if i.countdown <= 0 {
		i.set(i.pending)
	}
}

// render は記録した応答の1台分を元に、状態に関わる項目だけを書き換える。
// kind は "instances_list_v1" か "instance_show"。running は動作中の記録、それ以外は停止中の記録を元にする。
func (m *mockAPI) render(kind string, i *mockInst) map[string]any {
	file := kind + "_stopped.json"
	if i.actual == "running" {
		file = kind + "_running.json"
	}
	var doc map[string]any
	if err := json.Unmarshal(readTestdata(m.t, file), &doc); err != nil {
		m.t.Error(err)
		return nil
	}
	var o map[string]any
	switch v := doc["instances"].(type) {
	case []any:
		o = v[0].(map[string]any)
	case map[string]any:
		o = v
	}
	o["id"] = i.id
	o["label"] = i.label
	o["actual_status"] = i.actual
	if i.gpu != "" {
		o["gpu_name"] = i.gpu
	}
	o["intended_status"] = i.intended
	o["cur_state"] = i.intended
	o["next_state"] = i.intended
	if i.actual == "running" {
		// インスタンスを取り違えないよう、ポート番号だけ台ごとに変える
		for _, p := range o["ports"].(map[string]any)["22/tcp"].([]any) {
			p.(map[string]any)["HostPort"] = strconv.Itoa(i.port)
		}
	}
	return o
}

func (m *mockAPI) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	m.mu.Lock()
	m.reqs = append(m.reqs, recorded{r.Method, r.URL.Path, r.URL.RawQuery, string(body), r.Header.Get("Authorization")})
	status, reply, kind, n, drop := m.handle(r, body)
	hook := m.onRequest
	m.mu.Unlock()

	if hook != nil && kind != "" {
		hook(kind, n)
	}
	if drop {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(reply)
}

var serverError = []byte("Internal Server Error")

func (m *mockAPI) handle(r *http.Request, body []byte) (status int, reply []byte, kind string, n int, drop bool) {
	p := r.URL.Path
	switch {
	case r.Method == http.MethodGet && p == "/api/v1/instances/":
		m.lists++
		if m.listDown || m.listFail > 0 {
			if m.listFail > 0 {
				m.listFail--
			}
			return 500, serverError, "list", m.lists, false
		}
		var ids []int64
		for id, i := range m.insts {
			if i.hidden > 0 {
				i.hidden--
				continue
			}
			ids = append(ids, id)
		}
		sort.Slice(ids, func(a, b int) bool { return ids[a] < ids[b] })
		items := []any{}
		for _, id := range ids {
			m.advance(m.insts[id], true)
			items = append(items, m.render("instances_list_v1", m.insts[id]))
		}
		var doc map[string]any
		_ = json.Unmarshal(readTestdata(m.t, "instances_list_v1_stopped.json"), &doc)
		doc["instances"] = items
		doc["instances_found"] = len(items)
		doc["total_instances"] = len(items)
		b, _ := json.Marshal(doc)
		return 200, b, "list", m.lists, false

	case r.Method == http.MethodGet && strings.HasPrefix(p, "/api/v0/instances/"):
		i := m.insts[idFromPath(p)]
		if i == nil || i.hidden > 0 {
			return 200, readTestdata(m.t, "instance_show_missing.json"), "show", 0, false
		}
		m.advance(i, false)
		b, _ := json.Marshal(map[string]any{"instances": m.render("instance_show", i)})
		return 200, b, "show", 0, false

	case r.Method == http.MethodPut && strings.HasPrefix(p, "/api/v0/instances/"):
		id := idFromPath(p)
		var req struct {
			State string `json:"state"`
		}
		_ = json.Unmarshal(body, &req)
		m.states++
		i := m.insts[id]
		if i == nil {
			return 404, readTestdata(m.t, "destroy_missing.json"), req.State, m.states, false
		}
		switch req.State {
		case "stopped":
			if m.stopIgnore > 0 {
				m.stopIgnore--
				return 500, serverError, req.State, m.states, false
			}
			if !m.stopNever && !(i.actual == "exited" && i.intended == "stopped") {
				// 出し直された要求で数え直さない
				if i.pending != "stopped" {
					i.intended, i.pending, i.countdown = "stopped", "stopped", m.stopAfter
				}
			}
		case "running":
			if i.refuse {
				// 記録した応答のとおり、HTTP 200 で断る。状態は停止中のまま変わらない。
				// 順番待ちは、停止を要求しても消えないものとして扱う(消えることを実機で確かめられていない)。
				i.queued = true
				return 200, readTestdata(m.t, "start_resources_unavailable.json"), req.State, m.states, false
			}
			m.started[id] = true
			i.intended = "running"
			if !i.neverStart {
				i.pending, i.countdown = "running", m.startAfter
			}
		default:
			return 400, serverError, req.State, m.states, false
		}
		return 200, readTestdata(m.t, "stop_already_stopped.json"), req.State, m.states, false

	case r.Method == http.MethodDelete && strings.HasPrefix(p, "/api/v0/instances/"):
		id := idFromPath(p)
		m.deletes++
		if m.destroyIgnore > 0 {
			m.destroyIgnore--
			return 500, serverError, "destroy", m.deletes, false
		}
		if m.destroyNever[id] {
			return 500, serverError, "destroy", m.deletes, false
		}
		if m.insts[id] == nil {
			return 404, readTestdata(m.t, "destroy_missing.json"), "destroy", m.deletes, false
		}
		if !m.destroyNoop {
			delete(m.insts, id)
		}
		return 200, []byte(`{"success": true}`), "destroy", m.deletes, false

	case r.Method == http.MethodPost && p == "/api/v0/bundles/":
		if m.searchStatus != 0 {
			return m.searchStatus, serverError, "search", 0, false
		}
		if m.searchBody != nil {
			return 200, m.searchBody, "search", 0, false
		}
		return 200, readTestdata(m.t, "bundles_search.json"), "search", 0, false

	case r.Method == http.MethodPut && strings.HasPrefix(p, "/api/v0/asks/"):
		m.creates = append(m.creates, idFromPath(p))
		n = len(m.creates)
		rep := createReply{kind: "ok"}
		if m.createFn != nil {
			rep = m.createFn(n)
		}
		var newID int64
		if rep.kind == "" || rep.kind == "ok" || rep.appear {
			var req struct {
				Label string `json:"label"`
			}
			_ = json.Unmarshal(body, &req)
			m.nextSeq++
			newID = int64(90000000 + n)
			m.insts[newID] = &mockInst{
				id: newID, label: req.Label, port: 20000 + n,
				actual: "loading", intended: "running", pending: "running", countdown: m.startAfter,
				hidden: rep.hidden,
			}
			m.started[newID] = true
		}
		switch rep.kind {
		case "", "ok":
			return 200, []byte(fmt.Sprintf(`{"success": true, "new_contract": %d, "instance_api_key": "dummy-instance-key"}`, newID)), "create", n, false
		case "refused":
			return 400, readTestdata(m.t, "create_refused_no_such_ask.json"), "create", n, false
		case "429":
			return 429, []byte("Too Many Requests"), "create", n, false
		case "500":
			return 500, serverError, "create", n, false
		case "drop":
			return 0, nil, "create", n, true
		case "nocontract":
			return 200, []byte(`{"success": true}`), "create", n, false
		}
		m.t.Errorf("unknown create reply %q", rep.kind)
		return 500, serverError, "create", n, false

	case r.Method == http.MethodGet && p == "/api/v0/users/current":
		if m.validKeys != nil && !m.validKeys[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")] {
			return 401, readTestdata(m.t, "user_current_bad_key.json"), "", 0, false
		}
		if m.userStatus != 0 {
			return m.userStatus, serverError, "", 0, false
		}
		if m.userBody != nil {
			return 200, m.userBody, "", 0, false
		}
		return 200, readTestdata(m.t, "user_current.json"), "", 0, false

	case r.Method == http.MethodGet && p == "/api/v0/ssh/":
		if m.sshListStatus != 0 {
			return m.sshListStatus, serverError, "sshlist", 0, false
		}
		var recordedKeys []map[string]any
		if err := json.Unmarshal(readTestdata(m.t, "ssh_keys_list.json"), &recordedKeys); err != nil {
			m.t.Error(err)
		}
		items := []any{}
		for n, k := range m.sshKeys {
			o := map[string]any{}
			for name, v := range recordedKeys[0] {
				o[name] = v
			}
			o["id"], o["public_key"] = 1001+n, k
			items = append(items, o)
		}
		b, _ := json.Marshal(items)
		return 200, b, "sshlist", 0, false

	case r.Method == http.MethodPost && p == "/api/v0/ssh/":
		m.sshPosts++
		if m.sshBusy > 0 {
			m.sshBusy--
			return 429, []byte(tooFrequentBody), "sshadd", m.sshPosts, false
		}
		if m.sshPostStatus != 0 {
			return m.sshPostStatus, serverError, "sshadd", m.sshPosts, false
		}
		var req struct {
			Key string `json:"ssh_key"`
		}
		_ = json.Unmarshal(body, &req)
		for _, k := range m.sshKeys {
			if keyBody(k) == keyBody(req.Key) {
				return 400, readTestdata(m.t, "ssh_key_create_duplicate.json"), "sshadd", m.sshPosts, false
			}
		}
		if !m.sshPostLost {
			m.sshKeys = append(m.sshKeys, req.Key)
		}
		var doc map[string]any
		if err := json.Unmarshal(readTestdata(m.t, "ssh_key_create.json"), &doc); err != nil {
			m.t.Error(err)
		}
		doc["key"].(map[string]any)["public_key"] = req.Key
		b, _ := json.Marshal(doc)
		return 200, b, "sshadd", m.sshPosts, false
	}
	m.t.Errorf("想定外の要求: %s %s", r.Method, p)
	return 404, serverError, "", 0, false
}

// tooFrequentBody は、鍵の登録を続けて呼んだときに本物の API が返した本文(HTTP 429)。
const tooFrequentBody = `{"error":"HTTPTooManyRequests","msg":"API requests too frequent","retry_after":2,"limit":1,"remaining":0}`

// keyBody は公開鍵の行から本体の欄を取り出す。
func keyBody(line string) string {
	if f := strings.Fields(line); len(f) >= 2 {
		return f[1]
	}
	return line
}

func (m *mockAPI) sshPostCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sshPosts
}

func idFromPath(p string) int64 {
	parts := strings.Split(strings.Trim(p, "/"), "/")
	n, _ := strconv.ParseInt(parts[len(parts)-1], 10, 64)
	return n
}

// --- 実行環境 ---

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

// Reset はここまでの出力を捨てる(続きの操作の出力だけを調べたいとき)。
func (s *syncBuffer) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.b.Reset()
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type env struct {
	t   *testing.T
	dir string
	cfg *Config
	m   *mockAPI
	api *API // app.api と同じもの(vast.ai の API。キーを直接確かめるのに使う)
	app *App
	out *syncBuffer
}

const testKey = "test-api-key"

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"state", "ssh", "lizzie", "home"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m := newMockAPI(t)
	cfg := &Config{
		Service:            svcVast,
		APIBase:            m.srv.URL + "/api",
		APIKey:             testKey,
		Label:              "katago",
		Image:              "nvidia/cuda:12.8.1-cudnn-runtime-ubuntu22.04",
		DiskGB:             10,
		MaxPrice:           "0.30",
		MaxStoragePrice:    "0.25",
		IdleLimitMin:       30,
		MaxHours:           6,
		BootTimeoutSec:     420,
		ResumeTimeoutSec:   120,
		UsageHoursPerMonth: 20,
		GPUNames:           []string{"RTX 3090", "RTX 3090 Ti"},
		GPU:                "RTX 3090",
		ExcludeCountries:   []string{"CN"},
		Home:               filepath.Join(dir, "home"),
		StateDir:           filepath.Join(dir, "state"),
		SSHExe:             fakeSSHPath,
		SSHConf:            filepath.Join(dir, "ssh", "katago_gaas.conf"),
		KnownHosts:         filepath.Join(dir, "ssh", "known_hosts"),
		KeyFile:            filepath.Join(dir, "ssh", "key"),
		LizzieDir:          filepath.Join(dir, "lizzie"),
		LizzieCmd:          []string{fakeLizziePath, "ok"},
		WaitScale:          0.005,
		OpScale:            1,
	}
	e := &env{t: t, dir: dir, cfg: cfg, m: m, out: &syncBuffer{}}
	e.api = newAPI(cfg)
	e.app = &App{cfg: cfg, api: e.api, out: &Out{w: e.out}}
	e.writeFile(cfg.KeyFile, "dummy")
	e.writeFile(filepath.Join(cfg.LizzieDir, "config.txt"), `{"engine": "ssh -F katago_gaas.conf katago-gaas"}`)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("画面の出力:\n%s", e.out.String())
		}
	})
	return e
}

func (e *env) writeFile(path, body string) {
	e.t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// failSSH は模擬 ssh の指定の段階を失敗させる。port が空ならすべてのインスタンスで失敗する。
func (e *env) failSSH(stage, port string) {
	e.writeFile(filepath.Join(e.dir, "fail_"+stage), port)
}

func (e *env) readFile(path string) string {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return string(b)
}

func (e *env) touchCancel() {
	if err := e.app.touchCancel(); err != nil {
		e.t.Error(err)
	}
}

func (e *env) wantOutput(substr string) {
	e.t.Helper()
	if !strings.Contains(e.out.String(), substr) {
		e.t.Errorf("出力に %q がありません", substr)
	}
}

func (e *env) noOutput(substr string) {
	e.t.Helper()
	if strings.Contains(e.out.String(), substr) {
		e.t.Errorf("出力に %q があってはいけません", substr)
	}
}

func wantRC(t *testing.T, got, want int) {
	t.Helper()
	if got != want {
		t.Errorf("終了コード = %d, want %d", got, want)
	}
}

// --- ssh の呼び出しと、準備と確認が済んだ印 ---

func (e *env) sshCalls() string { return e.readFile(filepath.Join(e.dir, "ssh_calls")) }

func (e *env) markPath(port int) string { return filepath.Join(e.dir, "mark_"+strconv.Itoa(port)) }

// setMark はポート番号で指定したインスタンスに印を置く。
func (e *env) setMark(port int, stamp string) { e.writeFile(e.markPath(port), stamp+"\n") }

// mark はインスタンスの印の中身。無ければ空。
func (e *env) mark(port int) string { return strings.TrimSpace(e.readFile(e.markPath(port))) }

// --- 課金安全の不変条件 ---

func (i *mockInst) billingGPU() bool { return !(i.actual == "exited" && i.intended == "stopped") }

// assertNoStartedRunning は、この実行が動かし始めた KataGo 用インスタンスが動いたまま残っていないことを確かめる。
// (まだ一覧に現れていないものも含める)
func (e *env) assertNoStartedRunning() {
	e.t.Helper()
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	for id := range e.m.started {
		if i := e.m.insts[id]; i != nil && i.label == e.cfg.Label && i.billingGPU() {
			e.t.Errorf("この実行で動かしたインスタンス %d が残っています: %s/%s", id, i.actual, i.intended)
		}
	}
}

// assertAllStopped は、KataGo 用がすべて停止済み(または無し)であることを確かめる。
func (e *env) assertAllStopped() {
	e.t.Helper()
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	for id, i := range e.m.insts {
		if i.label == e.cfg.Label && i.billingGPU() {
			e.t.Errorf("インスタンス %d が停止していません: %s/%s", id, i.actual, i.intended)
		}
	}
}

// assertAllDestroyed は、KataGo 用が1台も残っていないことを確かめる。
func (e *env) assertAllDestroyed() {
	e.t.Helper()
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	for id, i := range e.m.insts {
		if i.label == e.cfg.Label {
			e.t.Errorf("インスタンス %d が残っています: %s/%s", id, i.actual, i.intended)
		}
	}
}
