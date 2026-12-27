package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// --- 道具 ---

// removeKey は env が最初に置く秘密鍵を消す。
func (e *env) removeKey() {
	e.t.Helper()
	for _, p := range []string{e.cfg.KeyFile, e.cfg.KeyFile + ".pub"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			e.t.Fatal(err)
		}
	}
}

func (e *env) keygenCalls() string { return e.readFile(filepath.Join(e.dir, "keygen_calls")) }

func (e *env) registeredKeys() []string {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	return append([]string(nil), e.m.sshKeys...)
}

const testPub = "ssh-ed25519 AAAATESTKEY"

func (e *env) writePub(line string) { e.writeFile(e.cfg.KeyFile+".pub", line+"\n") }

const testJar = "lizzie-yzy2.5.3-shaded.jar"

// makeLizzie は dir に LizzieYzy の本体を置く。withJava なら同梱の Java(模擬)も置く。
func makeLizzie(t *testing.T, dir string, withJava bool) {
	t.Helper()
	writeTestFile(t, filepath.Join(dir, testJar), "jar")
	if withJava {
		makeFakeJava(t, filepath.Join(dir, "jre", "java11", "bin"))
	}
}

func javaName() string {
	if runtime.GOOS == "windows" {
		return "javaw.exe"
	}
	return "javaw"
}

// makeFakeJava は、引数を java.args に書き残すだけの Java の模擬を置く。
func makeFakeJava(t *testing.T, bin string) string {
	t.Helper()
	path := filepath.Join(bin, javaName())
	writeTestFile(t, path, "#!/bin/sh\necho \"$@\" >> java.args\n")
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// fakeUI は尋ねられた内容を記録し、決めた順に答える。答えを使い切ったら取り消し(または いいえ)。
type fakeUI struct {
	keys     []string
	confirms []bool
	folders  []string

	log                                        []string // 尋ねた順の種類
	keyMsgs, confirmMsgs, folderMsgs, infoMsgs []string
}

func (u *fakeUI) AskAPIKey(msg string) (string, bool) {
	u.log, u.keyMsgs = append(u.log, "key"), append(u.keyMsgs, msg)
	if len(u.keys) == 0 {
		return "", false
	}
	k := u.keys[0]
	u.keys = u.keys[1:]
	return k, true
}

func (u *fakeUI) Confirm(msg string) bool {
	u.log, u.confirmMsgs = append(u.log, "confirm"), append(u.confirmMsgs, msg)
	if len(u.confirms) == 0 {
		return false
	}
	v := u.confirms[0]
	u.confirms = u.confirms[1:]
	return v
}

func (u *fakeUI) PickFolder(msg string) (string, bool) {
	u.log, u.folderMsgs = append(u.log, "folder"), append(u.folderMsgs, msg)
	if len(u.folders) == 0 {
		return "", false
	}
	d := u.folders[0]
	u.folders = u.folders[1:]
	return d, true
}

func (u *fakeUI) Info(msg string) { u.log, u.infoMsgs = append(u.log, "info"), append(u.infoMsgs, msg) }

func wantAsked(t *testing.T, u *fakeUI, want ...string) {
	t.Helper()
	if !reflect.DeepEqual(u.log, want) {
		t.Errorf("尋ねた順 = %v, want %v", u.log, want)
	}
}

const secretKey = "SECRET-api-key-0123"

// runSetupUI は setup を実行し、API キーが画面とログに出ていないことを確かめる。
func (e *env) runSetupUI(u *fakeUI, want bool) {
	e.t.Helper()
	log := &syncBuffer{}
	e.app.out.log = log
	if got := e.app.setup(context.Background(), u); got != want {
		e.t.Errorf("setup = %v, want %v", got, want)
	}
	shown := e.out.String() + log.String() + strings.Join(u.infoMsgs, "") + strings.Join(u.confirmMsgs, "") + strings.Join(u.keyMsgs, "")
	for _, k := range []string{secretKey, testKey, "rejected-key-zzz"} {
		if strings.Contains(shown, k) {
			e.t.Errorf("API キー %s が表示かログに出ています", k)
		}
	}
}

// ready は、API キー・鍵・LizzieYzy の本体がそろっている状態にする(エンジンは env の config.txt のまま)。
func setupReady(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	makeLizzie(t, e.cfg.LizzieDir, true)
	e.cfg.LizzieCmd = nil
	e.writeFile(filepath.Join(e.cfg.LizzieDir, "config.txt"), "{}")
	return e
}

func (e *env) lizzieConfig() string {
	return e.readFile(filepath.Join(e.cfg.LizzieDir, "config.txt"))
}

// --- SSH の鍵 ---

func TestNormalizeKey(t *testing.T) {
	for in, want := range map[string]string{
		"ssh-ed25519 AAAA comment here\n":     "ssh-ed25519 AAAA",
		"  ssh-rsa   BBBB  ":                  "ssh-rsa BBBB",
		"ecdsa-sha2-nistp256 CCCC x":          "ecdsa-sha2-nistp256 CCCC",
		"sk-ssh-ed25519@openssh.com DDDD":     "sk-ssh-ed25519@openssh.com DDDD",
		"":                                    "",
		"ssh-ed25519":                         "",
		"not-a-key AAAA":                      "",
		"-----BEGIN OPENSSH PRIVATE KEY-----": "",
	} {
		if got := normalizeKey(in); got != want {
			t.Errorf("normalizeKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReadPublicKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.pub")
	if _, err := readPublicKey(path); err == nil {
		t.Error("無いファイル")
	}
	writeTestFile(t, path, "\ufeff"+testPub+" me@host\r\n")
	if got, err := readPublicKey(path); err != nil || got != testPub {
		t.Errorf("%q, %v", got, err)
	}
	writeTestFile(t, path, "garbage\n")
	if _, err := readPublicKey(path); err == nil {
		t.Error("中身が正しくないファイル")
	}
}

func TestSSHKeygenPath(t *testing.T) {
	name := "ssh-keygen"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if got := sshKeygenPath(&Config{SSHExe: "ssh"}); got != name {
		t.Errorf("got %s", got)
	}
	dir := t.TempDir()
	if got := sshKeygenPath(&Config{SSHExe: filepath.Join(dir, "ssh")}); got != filepath.Join(dir, name) {
		t.Errorf("got %s", got)
	}
}

func TestEnsureSSHKey(t *testing.T) {
	t.Run("creates", func(t *testing.T) {
		e := newEnv(t)
		e.cfg.KeyFile = filepath.Join(e.dir, "ssh", "new_key")
		created, err := e.app.ensureSSHKey(bg)
		if err != nil || !created {
			t.Fatalf("%v, %v", created, err)
		}
		if _, err := readPublicKey(e.cfg.KeyFile + ".pub"); err != nil || e.readFile(e.cfg.KeyFile) == "" {
			t.Errorf("鍵がありません: %v", err)
		}
		if got := e.keygenCalls(); got != "new\n" {
			t.Errorf("ssh-keygen の呼び出し = %q", got)
		}
	})
	t.Run("existing untouched", func(t *testing.T) {
		e := newEnv(t)
		e.writePub(testPub + " mine")
		created, err := e.app.ensureSSHKey(bg)
		if err != nil || created {
			t.Fatalf("%v, %v", created, err)
		}
		if e.readFile(e.cfg.KeyFile) != "dummy" || e.readFile(e.cfg.KeyFile+".pub") != testPub+" mine\n" || e.keygenCalls() != "" {
			t.Error("すでにある鍵を変えています")
		}
	})
	t.Run("missing pub", func(t *testing.T) {
		e := newEnv(t)
		e.writeFile(e.cfg.KeyFile, "fake-private 77")
		created, err := e.app.ensureSSHKey(bg)
		if err != nil || created {
			t.Fatalf("%v, %v", created, err)
		}
		if got := e.readFile(e.cfg.KeyFile + ".pub"); got != "ssh-ed25519 AAAAFAKE77\n" {
			t.Errorf("公開鍵 = %q", got)
		}
		if e.readFile(e.cfg.KeyFile) != "fake-private 77" || e.keygenCalls() != "pub\n" {
			t.Errorf("呼び出し = %q", e.keygenCalls())
		}
	})
	t.Run("stale pub without private", func(t *testing.T) {
		e := newEnv(t)
		e.removeKey()
		e.writePub("ssh-ed25519 AAAASTALE")
		created, err := e.app.ensureSSHKey(bg)
		if err != nil || !created {
			t.Fatalf("%v, %v", created, err)
		}
		if strings.Contains(e.readFile(e.cfg.KeyFile+".pub"), "STALE") {
			t.Error("古い公開鍵が残っています")
		}
	})
	t.Run("keygen fails", func(t *testing.T) {
		e := newEnv(t)
		e.removeKey()
		e.writeFile(filepath.Join(e.dir, "fail_keygen"), "")
		if created, err := e.app.ensureSSHKey(bg); err == nil || created {
			t.Errorf("%v, %v", created, err)
		}
	})
	t.Run("cannot derive pub", func(t *testing.T) {
		e := newEnv(t)
		e.writeFile(filepath.Join(e.dir, "fail_keygen_pub"), "")
		if _, err := e.app.ensureSSHKey(bg); err == nil || !strings.Contains(err.Error(), "パスフレーズ") {
			t.Errorf("%v", err)
		}
		if _, err := os.Stat(e.cfg.KeyFile + ".pub"); err == nil {
			t.Error("失敗したのに公開鍵のファイルがあります")
		}
	})
	t.Run("broken pub", func(t *testing.T) {
		e := newEnv(t)
		e.writePub("garbage")
		if _, err := e.app.ensureSSHKey(bg); err == nil {
			t.Error("壊れた公開鍵を受け付けています")
		}
	})
}

func TestEnsureKeyRegistered(t *testing.T) {
	prepare := func(t *testing.T) *env {
		e := newEnv(t)
		e.writePub(testPub + " local-comment")
		return e
	}
	t.Run("already registered", func(t *testing.T) {
		e := prepare(t)
		e.m.sshKeys = []string{"ssh-rsa OTHER x", testPub + " another-comment\n"}
		added, err := e.app.ensureKeyRegistered(bg)
		if err != nil || added {
			t.Fatalf("%v, %v", added, err)
		}
		if n := e.m.sshPostCount(); n != 0 {
			t.Errorf("登録を要求しています: %d", n)
		}
		if !e.app.keyRegisteredLocally() {
			t.Error("登録済みの記録がありません")
		}
	})
	t.Run("absent then added", func(t *testing.T) {
		e := prepare(t)
		e.m.sshKeys = []string{"ssh-rsa OTHER x"}
		if e.app.keyRegisteredLocally() {
			t.Fatal("登録前なのに記録があります")
		}
		added, err := e.app.ensureKeyRegistered(bg)
		if err != nil || !added {
			t.Fatalf("%v, %v", added, err)
		}
		if got := e.registeredKeys(); !reflect.DeepEqual(got, []string{"ssh-rsa OTHER x", testPub + " katago-gaas"}) {
			t.Errorf("登録された鍵 = %q", got)
		}
		var lists int
		for _, r := range e.m.requests() {
			if r.Method == "GET" && r.Path == "/api/v0/ssh/" {
				lists++
			}
		}
		if lists != 2 {
			t.Errorf("一覧の取得 = %d 回(登録の後の確認を含めて2回のはず)", lists)
		}
		if !e.app.keyRegisteredLocally() {
			t.Error("登録済みの記録がありません")
		}
		e.writePub("ssh-ed25519 AAAACHANGED")
		if e.app.keyRegisteredLocally() {
			t.Error("鍵が変わったのに登録済みのままです")
		}
	})
	t.Run("busy then added", func(t *testing.T) {
		e := prepare(t)
		e.m.sshBusy = 2
		if added, err := e.app.ensureKeyRegistered(bg); err != nil || !added || e.m.sshPostCount() != 3 {
			t.Errorf("%v, %v, %d", added, err, e.m.sshPostCount())
		}
	})
	for name, breakIt := range map[string]func(e *env){
		"post fails":   func(e *env) { e.m.sshPostStatus = 500 },
		"list fails":   func(e *env) { e.m.sshListStatus = 500 },
		"never listed": func(e *env) { e.m.sshPostLost = true },
		"confirm fails": func(e *env) {
			e.m.onRequest = func(kind string, _ int) {
				if kind == "sshadd" {
					e.m.update(func() { e.m.sshListStatus = 500 })
				}
			}
		},
		"no public key": func(e *env) { _ = os.Remove(e.cfg.KeyFile + ".pub") },
	} {
		t.Run(name, func(t *testing.T) {
			e := prepare(t)
			breakIt(e)
			if added, err := e.app.ensureKeyRegistered(bg); err == nil || added {
				t.Errorf("%v, %v", added, err)
			}
			if e.readFile(e.cfg.keyRegisteredPath()) != "" || e.app.keyRegisteredLocally() {
				t.Error("失敗したのに登録済みの記録があります")
			}
			if name == "list fails" && e.m.sshPostCount() != 0 {
				t.Error("一覧が取れないのに登録を要求しています")
			}
		})
	}
}

// --- LizzieYzy を探す ---

func TestFindLizzieJar(t *testing.T) {
	dir := t.TempDir()
	if findLizzieJar("") != "" || findLizzieJar(dir) != "" {
		t.Error("無いのに見つかりました")
	}
	want := func(name string) {
		t.Helper()
		if got := findLizzieJar(dir); got != filepath.Join(dir, name) {
			t.Errorf("got %s, want %s", got, name)
		}
	}
	writeTestFile(t, filepath.Join(dir, "other.jar"), "")
	writeTestFile(t, filepath.Join(dir, "lizzie-yzy2.5.1.jar"), "")
	writeTestFile(t, filepath.Join(dir, "lizzie-yzy2.5.3.jar"), "")
	want("lizzie-yzy2.5.3.jar")
	writeTestFile(t, filepath.Join(dir, "lizzie-yzy2.5.2-shaded.jar"), "")
	want("lizzie-yzy2.5.2-shaded.jar")
}

func TestLizzieProgram(t *testing.T) {
	onPath := t.TempDir()
	t.Setenv("PATH", onPath)
	dir := t.TempDir()
	if _, _, err := lizzieProgram(dir); err == nil || !strings.Contains(err.Error(), "lizzie-yzy") {
		t.Errorf("本体が無いとき: %v", err)
	}
	writeTestFile(t, filepath.Join(dir, testJar), "jar")
	if _, _, err := lizzieProgram(dir); err == nil || !strings.Contains(err.Error(), "Java") {
		t.Errorf("Java が無いとき: %v", err)
	}
	want := func(java string) {
		t.Helper()
		exe, args, err := lizzieProgram(dir)
		if err != nil || exe != java || !reflect.DeepEqual(args, []string{"-jar", testJar}) {
			t.Errorf("%s %v %v, want %s", exe, args, err, java)
		}
	}
	system := makeFakeJava(t, onPath)
	want(system)
	bundled := makeFakeJava(t, filepath.Join(dir, "jre", "java11", "bin"))
	want(bundled)
}

func TestFindLizzieDirs(t *testing.T) {
	home := t.TempDir()
	if got := findLizzieDirs(home); len(got) != 0 {
		t.Errorf("何も無いのに %v", got)
	}
	want := []string{
		filepath.Join(home, "LizzieYzy", "v1"),
		filepath.Join(home, "Desktop"),
		filepath.Join(home, "Downloads", "a", "b"),
		filepath.Join(home, "OneDrive", "Documents", "x"),
	}
	for _, d := range want {
		writeTestFile(t, filepath.Join(d, testJar), "")
		writeTestFile(t, filepath.Join(d, "lizzie-yzy-second.jar"), "") // 同じフォルダは1回だけ
	}
	writeTestFile(t, filepath.Join(home, "Downloads", "a", "b", "c", testJar), "") // 深すぎる
	writeTestFile(t, filepath.Join(home, "Elsewhere", testJar), "")
	if got := findLizzieDirs(home); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
}

// --- エンジンの登録 ---

func TestEngineCommand(t *testing.T) {
	for in, want := range map[string]string{"ssh": "ssh", "/a b/ssh": `"/a b/ssh"`, "a\tb": "\"a\tb\"", "it's": `"it's"`} {
		if got := quoteArg(in); got != want {
			t.Errorf("quoteArg(%q) = %s", in, got)
		}
	}
	cfg := &Config{SSHExe: `C:\Windows\System32\OpenSSH\ssh.exe`, SSHConf: `C:\Users\Taro Yamada\.ssh\katago_gaas.conf`}
	want := `C:\Windows\System32\OpenSSH\ssh.exe -F "C:\Users\Taro Yamada\.ssh\katago_gaas.conf" katago-gaas /root/katago/gtp.sh`
	if got := engineCommand(cfg); got != want {
		t.Errorf("got %s", got)
	}
	cfg.SSHExe = `C:\Program Files\ssh.exe`
	if got := engineCommand(cfg); !strings.HasPrefix(got, `"C:\Program Files\ssh.exe" -F "`) || !isOurEngine(got) {
		t.Errorf("got %s", got)
	}
}

func TestReadLizzieConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.txt")
	root, exists, err := readLizzieConfig(dir)
	if err != nil || exists || root == nil || len(root) != 0 {
		t.Errorf("無いとき: %v %v %v", root, exists, err)
	}
	writeTestFile(t, path, "\ufeff{\"a\": 1.0E-4}")
	root, exists, err = readLizzieConfig(dir)
	if err != nil || !exists || root["a"] != json.Number("1.0E-4") {
		t.Errorf("BOM 付き: %v %v %v", root, exists, err)
	}
	for name, body := range map[string]string{
		"invalid utf-8": "{\"a\": \"\x82\xa0\"}", "invalid json": "{\"a\":", "empty": "",
		"array": "[1]", "null": "null", "string": `"x"`,
	} {
		writeTestFile(t, path, body)
		if root, exists, err := readLizzieConfig(dir); err == nil || !exists || root != nil {
			t.Errorf("%s: %v %v %v", name, root, exists, err)
		}
	}
	_ = os.Remove(path)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readLizzieConfig(dir); err == nil {
		t.Error("読めないのにエラーになりません")
	}
}

const testCommand = "ssh -F /x/katago_gaas.conf katago-gaas /root/katago/gtp.sh"

func TestLizzieEngineState(t *testing.T) {
	for name, c := range map[string]struct {
		body string
		want lizzieEngine
		bad  bool
	}{
		"empty":       {body: `{}`},
		"null leelaz": {body: `{"leelaz": null}`},
		"no list":     {body: `{"leelaz": {}}`},
		"registered":  {body: `{"leelaz":{"engine-settings-list":[{"command":"` + testCommand + `"}]}}`, want: lizzieEngine{Registered: true}},
		"old command": {body: `{"leelaz":{"engine-settings-list":[{"command":"ssh -F /old/katago_gaas.conf katago-gaas /root/katago/gtp.sh"}]}}`},
		"others":      {body: `{"leelaz":{"engine-settings-list":[{"command":"a"},{"command":"` + testCommand + `"},{"command":"b"}]}}`, want: lizzieEngine{Registered: true, Others: 2}},
		"bad leelaz":  {body: `{"leelaz": []}`, bad: true},
		"bad list":    {body: `{"leelaz": {"engine-settings-list": {}}}`, bad: true},
		"invalid":     {body: `{`, bad: true},
	} {
		dir := t.TempDir()
		writeTestFile(t, filepath.Join(dir, "config.txt"), c.body)
		got, err := lizzieEngineState(dir, testCommand)
		if (err != nil) != c.bad || got != c.want {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
		if readTestFile(t, filepath.Join(dir, "config.txt")) != c.body {
			t.Errorf("%s: 調べるだけなのに変更しています", name)
		}
	}
}

type engineEntry struct {
	Name      string `json:"name"`
	Command   string `json:"command"`
	IsDefault bool   `json:"isDefault"`
}

func engines(t *testing.T, dir string) []engineEntry {
	t.Helper()
	var doc struct {
		Leelaz struct {
			List []engineEntry `json:"engine-settings-list"`
		} `json:"leelaz"`
	}
	if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(dir, "config.txt"))), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Leelaz.List
}

func register(t *testing.T, dir, command string, makeDefault bool) {
	t.Helper()
	if err := registerLizzieEngine(dir, command, makeDefault); err != nil {
		t.Fatal(err)
	}
	wantNoTmp(t, dir)
}

func TestRegisterEngineNewConfig(t *testing.T) {
	for _, makeDefault := range []bool{true, false} {
		dir := t.TempDir()
		register(t, dir, testCommand, makeDefault)
		// ほかのエンジンが無いので、常に既定になる
		if got := engines(t, dir); !reflect.DeepEqual(got, []engineEntry{{engineName, testCommand, true}}) {
			t.Errorf("エンジン = %+v", got)
		}
		if _, err := os.Stat(filepath.Join(dir, "config.txt.katago-gaas.bak")); err == nil {
			t.Error("元の設定が無いのに控えを作っています")
		}
		if st, err := lizzieEngineState(dir, testCommand); err != nil || st != (lizzieEngine{Registered: true}) {
			t.Errorf("状態 = %+v, %v", st, err)
		}
	}
}

const otherEngines = `{"leelaz":{"engine-settings-list":[{"name":"A","command":"a.exe","isDefault":true},{"name":"B","command":"b.exe","isDefault":false}]}}`

func TestRegisterEngineWithOthers(t *testing.T) {
	for _, makeDefault := range []bool{true, false} {
		dir := t.TempDir()
		writeTestFile(t, filepath.Join(dir, "config.txt"), otherEngines)
		register(t, dir, testCommand, makeDefault)
		want := []engineEntry{{"A", "a.exe", !makeDefault}, {"B", "b.exe", false}, {engineName, testCommand, makeDefault}}
		if got := engines(t, dir); !reflect.DeepEqual(got, want) {
			t.Errorf("makeDefault=%v: %+v", makeDefault, got)
		}
	}
}

func TestRegisterEngineUpdatesOurs(t *testing.T) {
	before := `{"leelaz":{"engine-settings-list":[{"name":"A","command":"a.exe","isDefault":true},` +
		`{"name":"my name","command":"ssh -F /old/katago_gaas.conf katago-gaas /root/katago/gtp.sh","isDefault":false,"komi":7.5}]}}`
	for _, makeDefault := range []bool{true, false} {
		dir := t.TempDir()
		writeTestFile(t, filepath.Join(dir, "config.txt"), before)
		register(t, dir, testCommand, makeDefault)
		want := []engineEntry{{"A", "a.exe", !makeDefault}, {"my name", testCommand, makeDefault}}
		if got := engines(t, dir); !reflect.DeepEqual(got, want) {
			t.Errorf("makeDefault=%v: %+v", makeDefault, got)
		}
		if !strings.Contains(readTestFile(t, filepath.Join(dir, "config.txt")), `"komi": 7.5`) {
			t.Error("ほかの項目が消えています")
		}
	}
}

func TestRegisterEngineBackupOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.txt")
	original := "\ufeff" + otherEngines + "\r\n"
	writeTestFile(t, path, original)
	register(t, dir, testCommand, true)
	if got := readTestFile(t, path+".katago-gaas.bak"); got != original {
		t.Errorf("控え = %q", got)
	}
	register(t, dir, testCommand+" again", true)
	if got := readTestFile(t, path+".katago-gaas.bak"); got != original {
		t.Errorf("控えが上書きされています: %q", got)
	}
}

func TestRegisterEnginePreservesValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.txt")
	writeTestFile(t, path, `{"small":1.0E-4,"big":12345678901234567890,"neg":-0.0,"名前":"囲碁の設定 <a&b>","unknown":{"deep":[null,true,{"x":2.50}]},`+
		`"leelaz":{"other-key":"値","engine-settings-list":["not an object",{"name":"日本語エンジン","command":"C:\\碁\\k.exe","extra":1e+3}]}}`)
	register(t, dir, testCommand, false)
	got := readTestFile(t, path)
	for _, s := range []string{
		`"small": 1.0E-4`, `"big": 12345678901234567890`, `"neg": -0.0`, `"名前": "囲碁の設定 <a&b>"`, `2.50`,
		`"other-key": "値"`, `"not an object"`, `"日本語エンジン"`, `"C:\\碁\\k.exe"`, `"extra": 1e+3`,
	} {
		if !strings.Contains(got, s) {
			t.Errorf("%s がそのまま残っていません:\n%s", s, got)
		}
	}
}

func TestRegisterEngineRejectsUnexpectedShapes(t *testing.T) {
	for name, body := range map[string]string{
		"leelaz array":  `{"leelaz": []}`,
		"leelaz string": `{"leelaz": "x"}`,
		"list object":   `{"leelaz": {"engine-settings-list": {}}}`,
		"list string":   `{"leelaz": {"engine-settings-list": "x"}}`,
		"top array":     `[]`,
		"invalid json":  `{"leelaz":`,
		"not utf-8":     "{\"a\":\"\x82\xa0\"}",
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.txt")
		writeTestFile(t, path, body)
		if err := registerLizzieEngine(dir, testCommand, true); err == nil {
			t.Errorf("%s: エラーになりません", name)
		}
		if got := readTestFile(t, path); got != body {
			t.Errorf("%s: 変更されています: %q", name, got)
		}
		if m, _ := filepath.Glob(path + ".*"); len(m) != 0 {
			t.Errorf("%s: 余分なファイル %v", name, m)
		}
	}
	// 控えを作れないときは書き換えない
	dir := t.TempDir()
	path := filepath.Join(dir, "config.txt")
	writeTestFile(t, path, "{}")
	// 控えの書きかけを置く場所をフォルダにして、控えを書けなくする
	if err := os.Mkdir(path+".katago-gaas.bak.tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := registerLizzieEngine(dir, testCommand, true); err == nil || readTestFile(t, path) != "{}" {
		t.Errorf("控えを作れないのに書き換えています: %v", err)
	}
}

// JSON の後ろに余分な内容がある設定は、想定と違う形なので変更しないことを期待する。
func TestRegisterEngineTrailingData(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.txt")
	body := `{"a":1} {"b":2}`
	writeTestFile(t, path, body)
	if err := registerLizzieEngine(dir, testCommand, true); err == nil {
		t.Error("余分な内容のある設定を書き換えています")
	}
	if readTestFile(t, path) != body {
		t.Error("変更されています")
	}
}

// --- 初期設定が必要な項目 ---

func TestSetupNeeds(t *testing.T) {
	const key, ssh, dir, engine = "vast.ai の API キー", "SSH の鍵", "LizzieYzy のフォルダ", "LizzieYzy のエンジン登録"
	e := newEnv(t)
	want := func(items ...string) {
		t.Helper()
		if got := e.app.setupNeeds(); !reflect.DeepEqual(got, items) {
			t.Errorf("必要な項目 = %v, want %v", got, items)
		}
	}
	e.cfg.APIKey = ""
	want(key, ssh, dir)
	e.cfg.APIKey = testKey
	e.writePub(testPub)
	want(ssh, dir)
	if _, err := e.app.ensureKeyRegistered(bg); err != nil {
		t.Fatal(err)
	}
	want(dir)
	makeLizzie(t, e.cfg.LizzieDir, false)
	want(engine)
	register(t, e.cfg.LizzieDir, engineCommand(e.cfg), true)
	var none []string
	n := len(e.m.requests())
	want(none...)
	e.writeFile(filepath.Join(e.cfg.LizzieDir, "config.txt"), "{broken")
	want(engine)
	register(t, t.TempDir(), testCommand, true)
	_ = os.Remove(e.cfg.KeyFile)
	want(ssh, engine)
	if len(e.m.requests()) != n {
		t.Error("通信しています")
	}
}

// --- 初期設定の通し ---

// 何も無い状態からの初期設定。続けて、そのまま解析セッションができる。
func TestSetupFreshUserThenSession(t *testing.T) {
	e := newEnv(t)
	e.removeKey()
	e.cfg.APIKey, e.api.Key = "", ""
	e.cfg.LizzieCmd = nil
	e.cfg.LizzieDir = filepath.Join(e.cfg.Home, "LizzieYzy", "2023-06-15-windows64") // まだ無い
	found := filepath.Join(e.cfg.Home, "Downloads", "lizzie")
	makeLizzie(t, found, true)
	e.m.validKeys = map[string]bool{secretKey: true}

	u := &fakeUI{keys: []string{"  " + secretKey + "\n"}, confirms: []bool{true, true}}
	e.runSetupUI(u, true)
	wantAsked(t, u, "key", "confirm", "confirm")
	if !strings.Contains(u.confirmMsgs[0], found) || !strings.Contains(u.confirmMsgs[1], engineName) {
		t.Errorf("確認の内容 = %q", u.confirmMsgs)
	}
	if e.cfg.APIKey != secretKey || e.api.Key != secretKey || e.readFile(apiKeyStorePath(svcVast, e.cfg.StateDir)) != secretKey {
		t.Error("API キーが保存されていません")
	}
	if got := e.registeredKeys(); len(got) != 1 {
		t.Errorf("登録された鍵 = %v", got)
	}
	if e.cfg.LizzieDir != found {
		t.Errorf("LizzieDir = %s", e.cfg.LizzieDir)
	}
	cfg, err := loadConfig(e.cfg.StateDir, envMap(map[string]string{"KATAGO_GAAS_HOME": e.cfg.Home}))
	if err != nil || cfg.LizzieDir != found {
		t.Errorf("保存した設定 = %v, %v", cfg, err)
	}
	if got := engines(t, found); !reflect.DeepEqual(got, []engineEntry{{engineName, engineCommand(e.cfg), true}}) {
		t.Errorf("エンジン = %+v", got)
	}
	if needs := e.app.setupNeeds(); len(needs) != 0 {
		t.Errorf("まだ必要な項目があります: %v", needs)
	}
	e.wantOutput("初期設定が終わりました")

	// 2回目は何も尋ねず、鍵も作り直さない
	u = &fakeUI{}
	e.runSetupUI(u, true)
	wantAsked(t, u)
	if e.m.sshPostCount() != 1 || e.keygenCalls() != "new\n" {
		t.Errorf("登録 %d 回、ssh-keygen %q", e.m.sshPostCount(), e.keygenCalls())
	}

	// 解析セッション: LizzieYzy はフォルダの中の Java で起動する
	wantRC(t, e.app.session(bg), 0)
	if got := e.readFile(filepath.Join(found, "java.args")); got != "-jar "+testJar+"\n" {
		t.Errorf("Java の引数 = %q", got)
	}
	e.assertAllStopped()
}

func TestSetupKeyRetries(t *testing.T) {
	e := setupReady(t)
	e.cfg.APIKey, e.api.Key = "", ""
	e.m.validKeys = map[string]bool{secretKey: true}
	u := &fakeUI{keys: []string{"has space", "rejected-key-zzz", secretKey}, confirms: []bool{true}}
	e.runSetupUI(u, true)
	wantAsked(t, u, "key", "key", "key", "confirm")
	if !strings.Contains(u.keyMsgs[1], "形が正しくありません") || !strings.Contains(u.keyMsgs[2], "受け付けられませんでした") {
		t.Errorf("案内 = %q", u.keyMsgs)
	}
	if e.readFile(apiKeyStorePath(svcVast, e.cfg.StateDir)) != secretKey {
		t.Error("正しいキーが保存されていません")
	}
	// 形の正しくないキーは送らない
	for _, r := range e.m.requests() {
		if strings.Contains(r.Auth, "has space") {
			t.Error("形の正しくないキーを送っています")
		}
	}
}

// noChanges は、キーの確認より先に進んでいないことを確かめる。
func (e *env) noChanges() {
	e.t.Helper()
	if e.readFile(apiKeyStorePath(svcVast, e.cfg.StateDir)) != "" || e.m.sshPostCount() != 0 || e.keygenCalls() != "" {
		e.t.Error("キーが確かめられていないのに、先へ進んでいます")
	}
}

func TestSetupKeyCancelled(t *testing.T) {
	e := setupReady(t)
	e.removeKey()
	e.cfg.APIKey, e.api.Key = "", ""
	u := &fakeUI{}
	e.runSetupUI(u, false)
	wantAsked(t, u, "key")
	e.noChanges()
	if len(e.m.requests()) != 0 {
		t.Error("API を呼んでいます")
	}
}

func TestSetupConnectionFailure(t *testing.T) {
	for _, entered := range []bool{true, false} {
		for _, kind := range []string{"transport", "500"} {
			t.Run(kind+map[bool]string{true: " new key", false: " stored key"}[entered], func(t *testing.T) {
				e := setupReady(t)
				e.removeKey()
				if entered {
					e.cfg.APIKey, e.api.Key = "", ""
				}
				if kind == "transport" {
					e.api.Base = "http://127.0.0.1:1/api"
				} else {
					e.m.userStatus = 500
				}
				u := &fakeUI{keys: []string{secretKey}}
				e.runSetupUI(u, false)
				if entered {
					wantAsked(t, u, "key", "info")
					if e.cfg.APIKey != "" || e.api.Key != "" {
						t.Error("確かめられていないキーが残っています")
					}
				} else {
					wantAsked(t, u, "info")
				}
				if len(u.infoMsgs) != 1 || !strings.Contains(u.infoMsgs[0], "接続できません") {
					t.Errorf("知らせ = %q", u.infoMsgs)
				}
				e.noChanges()
			})
		}
	}
}

func TestSetupStoredKey(t *testing.T) {
	e := setupReady(t)
	u := &fakeUI{confirms: []bool{true}}
	e.runSetupUI(u, true)
	wantAsked(t, u, "confirm")
	e.wantOutput("API キーは有効です。残高: $9.70")
}

func TestSetupStoredKeyRejected(t *testing.T) {
	e := setupReady(t)
	e.m.validKeys = map[string]bool{secretKey: true}
	u := &fakeUI{keys: []string{secretKey}, confirms: []bool{true}}
	e.runSetupUI(u, true)
	wantAsked(t, u, "key", "confirm")
	if !strings.Contains(u.keyMsgs[0], "保存されている API キー") {
		t.Errorf("案内 = %q", u.keyMsgs[0])
	}
	if e.cfg.APIKey != secretKey || e.readFile(apiKeyStorePath(svcVast, e.cfg.StateDir)) != secretKey {
		t.Error("新しいキーが保存されていません")
	}

	// 入力し直しを取り消した場合
	e = setupReady(t)
	e.m.validKeys = map[string]bool{}
	u = &fakeUI{}
	e.runSetupUI(u, false)
	wantAsked(t, u, "key")
	if e.cfg.APIKey != "" || e.api.Key != "" {
		t.Error("受け付けられないキーが残っています")
	}
}

func TestSetupZeroCredit(t *testing.T) {
	e := setupReady(t)
	e.cfg.APIKey, e.api.Key = "", ""
	e.m.userBody = []byte(`{"credit": 0}`)
	u := &fakeUI{keys: []string{secretKey}, confirms: []bool{true}}
	e.runSetupUI(u, true)
	wantAsked(t, u, "key", "info", "confirm")
	if len(u.infoMsgs) != 1 || !strings.Contains(u.infoMsgs[0], svcVast.BillingURL) {
		t.Errorf("知らせ = %q", u.infoMsgs)
	}
}

func TestSetupKeyCannotBeSaved(t *testing.T) {
	e := setupReady(t)
	e.cfg.APIKey, e.api.Key = "", ""
	if err := os.MkdirAll(filepath.Join(apiKeyStorePath(svcVast, e.cfg.StateDir), "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	u := &fakeUI{keys: []string{secretKey}}
	e.runSetupUI(u, false)
	if e.cfg.APIKey != "" || e.api.Key != "" {
		t.Error("保存できないキーが残っています")
	}

	e = setupReady(t)
	blocker := filepath.Join(e.dir, "blocker")
	e.writeFile(blocker, "")
	e.cfg.StateDir = filepath.Join(blocker, "state")
	u = &fakeUI{}
	e.runSetupUI(u, false)
	wantAsked(t, u)
}

func TestSetupSSHProblems(t *testing.T) {
	t.Run("no ssh", func(t *testing.T) {
		e := setupReady(t)
		e.removeKey()
		e.cfg.SSHExe = filepath.Join(e.dir, "nossh")
		u := &fakeUI{}
		e.runSetupUI(u, false)
		wantAsked(t, u, "info")
		if !strings.Contains(u.infoMsgs[0], "OpenSSH") || !strings.Contains(u.infoMsgs[0], e.cfg.SSHExe) {
			t.Errorf("知らせ = %q", u.infoMsgs)
		}
		if e.keygenCalls() != "" || e.m.sshPostCount() != 0 {
			t.Error("鍵の処理に進んでいます")
		}
	})
	for name, breakIt := range map[string]func(e *env){
		"keygen":       func(e *env) { e.removeKey(); e.writeFile(filepath.Join(e.dir, "fail_keygen"), "") },
		"registration": func(e *env) { e.m.sshPostStatus = 500 },
	} {
		t.Run(name, func(t *testing.T) {
			e := setupReady(t)
			breakIt(e)
			u := &fakeUI{confirms: []bool{true}}
			e.runSetupUI(u, false)
			wantAsked(t, u)
			if e.lizzieConfig() != "{}" {
				t.Error("エンジンの登録に進んでいます")
			}
		})
	}
}

// 新しく鍵を登録したとき、すでにある KataGo 用インスタンスには入っていないことを伝える。
func TestSetupNewKeyWithExistingInstance(t *testing.T) {
	const note = "新しい鍵が入っていません"
	for label, want := range map[string]bool{"katago": true, "other": false, "": false} {
		t.Run("label="+label, func(t *testing.T) {
			e := setupReady(t)
			if label != "" {
				e.m.add(1, label, "stopped")
			}
			e.runSetupUI(&fakeUI{confirms: []bool{true}}, true)
			if got := strings.Contains(e.out.String(), note); got != want {
				t.Errorf("注意の表示 = %v, want %v", got, want)
			}
			e.wantNoMutations()
			// 登録済みになった後は伝えない
			e.out.Reset()
			e.runSetupUI(&fakeUI{}, true)
			e.noOutput(note)
			e.wantOutput("SSH の公開鍵は vast.ai に登録済みです")
		})
	}
}

// folderEnv は LizzieYzy のフォルダがまだ設定されていない状態。
func folderEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.cfg.LizzieCmd = nil
	e.cfg.LizzieDir = filepath.Join(e.dir, "missing")
	return e
}

func TestSetupLizzieFolder(t *testing.T) {
	t.Run("detected declined then picked", func(t *testing.T) {
		e := folderEnv(t)
		detected := filepath.Join(e.cfg.Home, "Desktop", "old")
		makeLizzie(t, detected, true)
		empty, picked := t.TempDir(), t.TempDir()
		makeLizzie(t, picked, true)
		u := &fakeUI{confirms: []bool{false, true}, folders: []string{empty, picked}}
		e.runSetupUI(u, true)
		wantAsked(t, u, "confirm", "folder", "folder", "confirm")
		if !strings.Contains(u.folderMsgs[0], lizzieReleaseURL) || !strings.Contains(u.folderMsgs[1], empty) {
			t.Errorf("案内 = %q", u.folderMsgs)
		}
		if e.cfg.LizzieDir != picked || !strings.Contains(e.readFile(e.cfg.iniPath()), "LIZZIE_DIR="+picked) {
			t.Errorf("LizzieDir = %s, ini = %q", e.cfg.LizzieDir, e.readFile(e.cfg.iniPath()))
		}
		if _, err := os.Stat(filepath.Join(detected, "config.txt")); err == nil {
			t.Error("選ばなかったフォルダに書いています")
		}
	})
	t.Run("second candidate", func(t *testing.T) {
		e := folderEnv(t)
		first, second := filepath.Join(e.cfg.Home, "LizzieYzy"), filepath.Join(e.cfg.Home, "Desktop", "l")
		makeLizzie(t, first, true)
		makeLizzie(t, second, true)
		u := &fakeUI{confirms: []bool{false, true, true}}
		e.runSetupUI(u, true)
		wantAsked(t, u, "confirm", "confirm", "confirm")
		if e.cfg.LizzieDir != second {
			t.Errorf("LizzieDir = %s", e.cfg.LizzieDir)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		e := folderEnv(t)
		u := &fakeUI{}
		e.runSetupUI(u, false)
		wantAsked(t, u, "folder")
		if e.readFile(e.cfg.iniPath()) != "" || e.cfg.LizzieDir != filepath.Join(e.dir, "missing") {
			t.Error("取り消したのに設定が変わっています")
		}
	})
	t.Run("ini unwritable", func(t *testing.T) {
		e := folderEnv(t)
		picked := t.TempDir()
		makeLizzie(t, picked, true)
		if err := os.Mkdir(e.cfg.iniPath(), 0o700); err != nil {
			t.Fatal(err)
		}
		u := &fakeUI{folders: []string{picked}}
		e.runSetupUI(u, false)
		wantAsked(t, u, "folder")
	})
	t.Run("no java", func(t *testing.T) {
		e := folderEnv(t)
		picked := t.TempDir()
		makeLizzie(t, picked, false)
		e.cfg.LizzieDir = picked
		e.writeFile(e.cfg.KeyFile+".pub", testPub+"\n")
		t.Setenv("PATH", t.TempDir())
		u := &fakeUI{confirms: []bool{true}}
		e.runSetupUI(u, false)
		wantAsked(t, u, "info")
		if !strings.Contains(u.infoMsgs[0], "Java") {
			t.Errorf("知らせ = %q", u.infoMsgs)
		}
		if _, err := os.Stat(filepath.Join(picked, "config.txt")); err == nil {
			t.Error("エンジンを登録しています")
		}
	})
}

func TestSetupEngineDeclined(t *testing.T) {
	e := setupReady(t)
	e.writeFile(filepath.Join(e.cfg.LizzieDir, "config.txt"), otherEngines)
	// 1回目の確認だけ「いいえ」(続けて尋ねられたら「はい」と答える)
	u := &fakeUI{confirms: []bool{false, true, true}}
	e.runSetupUI(u, false)
	wantAsked(t, u, "confirm")
	if e.lizzieConfig() != otherEngines {
		t.Errorf("設定が変わっています: %s", e.lizzieConfig())
	}
	e.noOutput("初期設定が終わりました")
}

func TestSetupEngineDefaultQuestion(t *testing.T) {
	for _, answer := range []bool{true, false} {
		e := setupReady(t)
		e.writeFile(filepath.Join(e.cfg.LizzieDir, "config.txt"), otherEngines)
		u := &fakeUI{confirms: []bool{true, answer}}
		e.runSetupUI(u, true)
		wantAsked(t, u, "confirm", "confirm")
		if !strings.Contains(u.confirmMsgs[1], "2 件") || !strings.Contains(u.confirmMsgs[1], "既定") {
			t.Errorf("質問 = %q", u.confirmMsgs[1])
		}
		want := []engineEntry{{"A", "a.exe", !answer}, {"B", "b.exe", false}, {engineName, engineCommand(e.cfg), answer}}
		if got := engines(t, e.cfg.LizzieDir); !reflect.DeepEqual(got, want) {
			t.Errorf("answer=%v: %+v", answer, got)
		}
	}
}

func TestSetupEngineAlreadyRegistered(t *testing.T) {
	e := setupReady(t)
	register(t, e.cfg.LizzieDir, engineCommand(e.cfg), true)
	before := e.lizzieConfig()
	u := &fakeUI{}
	e.runSetupUI(u, true)
	wantAsked(t, u)
	e.wantOutput("エンジンは登録済みです")
	if e.lizzieConfig() != before {
		t.Error("登録済みの設定を書き換えています")
	}
}

func TestSetupEngineProblems(t *testing.T) {
	t.Run("broken config", func(t *testing.T) {
		e := setupReady(t)
		e.writeFile(filepath.Join(e.cfg.LizzieDir, "config.txt"), "{broken")
		u := &fakeUI{confirms: []bool{true}}
		e.runSetupUI(u, false)
		wantAsked(t, u, "info")
		if !strings.Contains(u.infoMsgs[0], engineCommand(e.cfg)) {
			t.Errorf("手で登録するコマンドがありません: %q", u.infoMsgs)
		}
		if e.lizzieConfig() != "{broken" {
			t.Error("壊れた設定を書き換えています")
		}
	})
	t.Run("write fails", func(t *testing.T) {
		e := setupReady(t)
		if err := os.MkdirAll(filepath.Join(e.cfg.LizzieDir, "config.txt.tmp", "x"), 0o700); err != nil {
			t.Fatal(err)
		}
		u := &fakeUI{confirms: []bool{true}}
		e.runSetupUI(u, false)
		wantAsked(t, u, "confirm", "info")
		if !strings.Contains(u.infoMsgs[0], engineCommand(e.cfg)) {
			t.Errorf("知らせ = %q", u.infoMsgs)
		}
	})
}

// 利用者が別に作ったエンジン(設定ファイル名が似ているだけのもの)は、このプログラムのものとして扱わない。
func TestIsOurEngine(t *testing.T) {
	for cmd, want := range map[string]bool{
		testCommand: true,
		`C:\Windows\System32\OpenSSH\ssh.exe -F "C:\Users\Taro Yamada\.ssh\katago_gaas.conf" katago-gaas /root/katago/gtp.sh`: true,
		"ssh -F /x/katago_gaas.conf.backup other-host /root/katago/gtp.sh":                                                    false,
		"ssh -F /x/katago_gaas.conf katago-gaas /root/katago/gtp.sh -extra":                                                   false,
		"ssh -F /x/katago_gaas.conf old": false,
		"katago.exe gtp":                 false,
	} {
		if got := isOurEngine(cmd); got != want {
			t.Errorf("isOurEngine(%q) = %v", cmd, got)
		}
	}
}

// 秘密鍵が無いのに残っている公開鍵は、消さずに名前を変えて残す。
func TestEnsureSSHKeyKeepsStalePublicKey(t *testing.T) {
	e := newEnv(t)
	_ = os.Remove(e.cfg.KeyFile)
	const stale = "ssh-ed25519 AAAAstale someone@else\n"
	e.writeFile(e.cfg.KeyFile+".pub", stale)
	if created, err := e.app.ensureSSHKey(context.Background()); err != nil || !created {
		t.Fatalf("created=%v err=%v", created, err)
	}
	kept, _ := filepath.Glob(e.cfg.KeyFile + ".pub.*.bak")
	if len(kept) != 1 || readTestFile(t, kept[0]) != stale {
		t.Errorf("残っていた公開鍵が保たれていません: %v", kept)
	}
	if readTestFile(t, e.cfg.KeyFile+".pub") == stale {
		t.Error("公開鍵が新しい鍵のものになっていません")
	}
}

// 登録済みの記録は API キー(アカウント)ごと。キーを替えたら確かめ直す。
func TestKeyRegisteredIsPerAccount(t *testing.T) {
	e := newEnv(t)
	if _, err := e.app.ensureSSHKey(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.ensureKeyRegistered(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !e.app.keyRegisteredLocally() {
		t.Fatal("登録直後に登録済みになっていません")
	}
	e.cfg.APIKey = "another-account-key"
	if e.app.keyRegisteredLocally() {
		t.Error("API キーを替えても登録済みのままです")
	}
}
