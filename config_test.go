package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// envMap は実際の環境変数を見ない getenv を作る。
func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadConfigDefaults(t *testing.T) {
	exeDir, home := t.TempDir(), t.TempDir()
	c, err := loadConfig(exeDir, envMap(map[string]string{"KATAGO_GAAS_HOME": home}))
	if err != nil {
		t.Fatal(err)
	}
	checks := []struct{ name, got, want string }{
		{"APIBase", c.APIBase, "https://console.vast.ai/api"},
		{"Label", c.Label, "katago"},
		{"MaxPrice", c.MaxPrice, "0.30"},
		{"MaxStoragePrice", c.MaxStoragePrice, "0.25"},
		{"StateDir", c.StateDir, exeDir},
		{"SSHConf", c.SSHConf, filepath.Join(home, ".ssh", "katago_gaas.conf")},
		{"KnownHosts", c.KnownHosts, filepath.Join(home, ".ssh", "known_hosts_katago_gaas")},
		{"KeyFile", c.KeyFile, filepath.Join(home, ".ssh", "vast_ed25519")},
		{"LizzieDir", c.LizzieDir, filepath.Join(home, "LizzieYzy", "2023-06-15-windows64")},
		{"Home", c.Home, home},
	}
	for _, x := range checks {
		if x.got != x.want {
			t.Errorf("%s = %q, want %q", x.name, x.got, x.want)
		}
	}
	ints := [][2]int{{c.DiskGB, 8}, {c.IdleLimitMin, 30}, {c.MaxHours, 6}, {c.BootTimeoutSec, 420}, {c.ResumeTimeoutSec, 120}, {c.UsageHoursPerMonth, 20}}
	for n, x := range ints {
		if x[0] != x[1] {
			t.Errorf("整数の項目 %d = %d, want %d", n, x[0], x[1])
		}
	}
	if !reflect.DeepEqual(c.GPUNames, []string{"RTX 3090", "RTX 3090 Ti"}) || !reflect.DeepEqual(c.ExcludeCountries, []string{"CN"}) {
		t.Errorf("一覧の項目 = %v %v", c.GPUNames, c.ExcludeCountries)
	}
	if len(c.LizzieCmd) != 0 {
		t.Errorf("LizzieCmd は空のはず: %v", c.LizzieCmd)
	}
	if c.WaitScale != 1 || c.OpScale != 1 || c.APIKey != "" {
		t.Error("倍率か API キーの既定値が違います")
	}
}

// 優先順位は 既定値 < ini < 環境変数。
func TestLoadConfigPrecedence(t *testing.T) {
	state, home := t.TempDir(), t.TempDir()
	ini := "\ufeff# コメント\n; コメント\n\n disk_gb = 20 \nMAX_PRICE=0.5\nMAX_HOURS=3\nLABEL_UNUSED=x\nIDLE_LIMIT_MIN=\nGPU_NAMES= A , B ,\nVAST_API_BASE=http://127.0.0.1:9/api/\n"
	if err := os.WriteFile(filepath.Join(state, "katago-gaas.ini"), []byte(ini), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := loadConfig(t.TempDir(), envMap(map[string]string{
		"KATAGO_GAAS_HOME": home, "KATAGO_GAAS_STATE_DIR": state, "MAX_PRICE": "0.7", "MAX_HOURS": "",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.DiskGB != 20 || c.MaxPrice != "0.7" || c.MaxHours != 3 || c.IdleLimitMin != 30 || c.StateDir != state {
		t.Errorf("結果 = %+v", c)
	}
	if !reflect.DeepEqual(c.GPUNames, []string{"A", "B"}) || c.APIBase != "http://127.0.0.1:9/api" {
		t.Errorf("GPUNames = %v, APIBase = %s", c.GPUNames, c.APIBase)
	}
}

func TestLoadConfigRejects(t *testing.T) {
	home := t.TempDir()
	bad := [][2]string{
		{"DISK_GB", "0"}, {"DISK_GB", "-1"}, {"DISK_GB", "1.5"}, {"DISK_GB", "1234567"},
		{"IDLE_LIMIT_MIN", "abc"}, {"MAX_HOURS", "6; rm"}, {"BOOT_TIMEOUT_SEC", "0"},
		{"RESUME_TIMEOUT_SEC", " 5"}, {"USAGE_HOURS_PER_MONTH", "x"},
		{"MAX_PRICE", "abc"}, {"MAX_PRICE", ".5"}, {"MAX_STORAGE_PRICE", "-1"},
		{"KATAGO_LABEL", "a b"}, {"KATAGO_LABEL", strings.Repeat("a", 65)},
		{"KATAGO_IMAGE", "-x"}, {"KATAGO_IMAGE", "a b"}, {"GPU_NAMES", " , "},
	}
	for _, kv := range bad {
		_, err := loadConfig(t.TempDir(), envMap(map[string]string{"KATAGO_GAAS_HOME": home, kv[0]: kv[1]}))
		if err == nil {
			t.Errorf("%s=%q が受け付けられました", kv[0], kv[1])
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "katago-gaas.ini"), []byte("DISK_GB 10\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(dir, envMap(map[string]string{"KATAGO_GAAS_HOME": home})); err == nil {
		t.Error("= の無い行が受け付けられました")
	}
}

func TestLoadAPIKey(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	def := filepath.Join(home, ".config", "vastai", "vast_api_key")
	other := filepath.Join(home, "other_key")
	if err := os.MkdirAll(filepath.Dir(def), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(path, body string) {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	get := func(extra ...string) (string, error) {
		m := map[string]string{"KATAGO_GAAS_HOME": home}
		for i := 0; i+1 < len(extra); i += 2 {
			m[extra[i]] = extra[i+1]
		}
		return loadAPIKey(svcVast, state, envMap(m))
	}
	if _, err := get(); !errors.Is(err, errNoAPIKey) {
		t.Errorf("ファイルが無いときは errNoAPIKey のはず: %v", err)
	}
	write(def, "\ufefffilekey\r\n")
	write(other, "otherkey\n")
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "filekey"},
		{[]string{"VAST_API_KEY_FILE", other}, "otherkey"},
		{[]string{"VAST_API_KEY", " envkey \n", "VAST_API_KEY_FILE", other}, "envkey"},
		{[]string{"VAST_API_KEY", "   "}, "filekey"},
	} {
		if got, err := get(c.args...); err != nil || got != c.want {
			t.Errorf("%v: %q, %v", c.args, got, err)
		}
	}
	for _, body := range []string{"", "  \n", "a b", "a\nb", "a\tb"} {
		write(def, body)
		if got, err := get(); err == nil {
			t.Errorf("中身 %q が受け付けられました: %q", body, got)
		}
	}
}

func TestScale(t *testing.T) {
	if scale(time.Second, 0) != time.Second || scale(time.Second, 1) != time.Second || scale(time.Second, 0.5) != 500*time.Millisecond || scale(time.Second, 1e-9) != time.Millisecond {
		t.Error("倍率の計算が違います")
	}
}

func TestRunArguments(t *testing.T) {
	none := envMap(nil)
	cases := []struct {
		args []string
		rc   int
		out  string
	}{
		{nil, 2, "使い方"},
		{[]string{"bogus"}, 2, "使い方"},
		{[]string{"stop", "--force"}, 2, "使い方"},
		{[]string{"version"}, 0, "katago-gaas " + version},
		{[]string{"--version"}, 0, "katago-gaas " + version},
	}
	for _, c := range cases {
		var buf bytes.Buffer
		if rc := run(c.args, none, &buf); rc != c.rc || !strings.Contains(buf.String(), c.out) {
			t.Errorf("run(%v) = %d, %q", c.args, rc, buf.String())
		}
	}
}

// run を設定の読み込みから通しで実行する(API は模擬サーバー)。
func TestRunCommands(t *testing.T) {
	e := newEnv(t)
	vars := map[string]string{
		"KATAGO_GAAS_HOME":      e.dir,
		"KATAGO_GAAS_STATE_DIR": e.cfg.StateDir,
		"VAST_API_BASE":         e.cfg.APIBase,
		"VAST_API_KEY":          testKey,
	}
	e.m.add(1, "katago", "stopped")
	var buf bytes.Buffer
	if rc := run([]string{"status"}, envMap(vars), &buf); rc != 0 || !strings.Contains(buf.String(), "停止中") {
		t.Errorf("status = %d, %q", rc, buf.String())
	}
	buf.Reset()
	if rc := run([]string{"status", "--after-close"}, envMap(vars), &buf); rc != 0 || buf.Len() != 0 {
		t.Errorf("--after-close は画面に出さない: %d, %q", rc, buf.String())
	}
	buf.Reset()
	if rc := run([]string{"stop"}, envMap(vars), &buf); rc != 0 || !strings.Contains(buf.String(), "停止を確認しました") {
		t.Errorf("stop = %d, %q", rc, buf.String())
	}
	buf.Reset()
	// run は待ち時間を縮められないので、破棄は対象が無い状態で通す
	e.m.update(func() { delete(e.m.insts, 1) })
	if rc := run([]string{"destroy"}, envMap(vars), &buf); rc != 0 {
		t.Errorf("destroy = %d, %q", rc, buf.String())
	}
	e.assertAllDestroyed()
	if log := e.readFile(e.cfg.logPath()); !strings.Contains(log, "--- destroy") || strings.Contains(log, testKey) {
		t.Errorf("ログ = %q", log)
	}

	// 設定に誤りがあるとき: 借りる操作(start)は始めない。状態表示・停止・破棄は既定値に置き換えて実行する。
	vars["DISK_GB"] = "x"
	before := len(e.m.requests())
	buf.Reset()
	if rc := run([]string{"start"}, envMap(vars), &buf); rc != 1 || !strings.Contains(buf.String(), "設定に誤りがあります") {
		t.Errorf("不正な設定での start = %d, %q", rc, buf.String())
	}
	if n := len(e.m.requests()); n != before {
		t.Errorf("不正な設定での start が API を呼んだ(%d 件)", n-before)
	}
	for _, name := range []string{"status", "stop", "destroy"} {
		buf.Reset()
		if rc := run([]string{name}, envMap(vars), &buf); rc != 0 || !strings.Contains(buf.String(), "既定値を使います") {
			t.Errorf("不正な設定での %s = %d, %q", name, rc, buf.String())
		}
	}
	delete(vars, "DISK_GB")
	delete(vars, "VAST_API_KEY")
	buf.Reset()
	if rc := run([]string{"status"}, envMap(vars), &buf); rc != 1 || !strings.Contains(buf.String(), "API キー") {
		t.Errorf("キー無し = %d, %q", rc, buf.String())
	}
}

func TestOpenLogRotates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	if err := os.WriteFile(path, make([]byte, 1<<20+1), 0o600); err != nil {
		t.Fatal(err)
	}
	f := openLog(path)
	if f == nil {
		t.Fatal("開けません")
	}
	f.Close()
	old, err1 := os.Stat(path + ".old")
	cur, err2 := os.Stat(path)
	if err1 != nil || err2 != nil || old.Size() != 1<<20+1 || cur.Size() != 0 {
		t.Error("ローテーションされていません")
	}
}

// 寛容モード(停止・破棄・状態表示用)では、誤りのある項目を既定値に置き換えて先へ進む。
func TestLoadConfigLenient(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	ini := "これは読めない行\nMAX_PRICE=abc\nKATAGO_LABEL=my-label\nDISK_GB=0\n"
	if err := os.WriteFile(filepath.Join(dir, "katago-gaas.ini"), []byte(ini), 0o600); err != nil {
		t.Fatal(err)
	}
	env := envMap(map[string]string{"KATAGO_GAAS_HOME": home, "KATAGO_IMAGE": "bad image!"})

	if _, _, err := loadConfigMode(dir, env, false); err == nil {
		t.Fatal("厳密モードでは誤りのある設定を拒否しなければならない")
	}
	c, warns, err := loadConfigMode(dir, env, true)
	if err != nil {
		t.Fatalf("寛容モードで失敗した: %v", err)
	}
	if len(warns) != 4 {
		t.Errorf("警告は4件のはず(読めない行・MAX_PRICE・DISK_GB・KATAGO_IMAGE): %q", warns)
	}
	// 読めた項目は生かし、誤りのある項目だけ既定値にする。
	if c.Label != "my-label" || c.MaxPrice != "0.30" || c.DiskGB != 8 || c.Image != "nvidia/cuda:12.8.1-cudnn-runtime-ubuntu22.04" {
		t.Errorf("label=%q max_price=%q disk=%d image=%q", c.Label, c.MaxPrice, c.DiskGB, c.Image)
	}

	// label が不正なら既定の label で停止・破棄する。
	env = envMap(map[string]string{"KATAGO_GAAS_HOME": home, "KATAGO_LABEL": "bad label"})
	c, warns, err = loadConfigMode(t.TempDir(), env, true)
	if err != nil || c.Label != "katago" || len(warns) != 1 {
		t.Errorf("label=%v warns=%q err=%v", c, warns, err)
	}
}

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func wantNoTmp(t *testing.T, dir string) {
	t.Helper()
	if m, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(m) != 0 {
		t.Errorf("一時ファイルが残っています: %v", m)
	}
}

// Windows 以外の既定の状態フォルダはホームの .katago-gaas。
func TestDefaultStateDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 以外の場所を確かめる")
	}
	home, userHome := t.TempDir(), t.TempDir()
	t.Setenv("HOME", userHome)
	for _, c := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"KATAGO_GAAS_HOME": home}, filepath.Join(home, ".katago-gaas")},
		{map[string]string{"KATAGO_GAAS_HOME": home, "LOCALAPPDATA": "/elsewhere"}, filepath.Join(home, ".katago-gaas")},
		{nil, filepath.Join(userHome, ".katago-gaas")},
	} {
		if got, err := defaultStateDir(envMap(c.env)); err != nil || got != c.want {
			t.Errorf("%v: %q, %v, want %q", c.env, got, err, c.want)
		}
	}
	t.Setenv("HOME", "")
	if got, err := defaultStateDir(envMap(nil)); err == nil {
		t.Errorf("ホームが分からないのに %q", got)
	}
}

// API キーの読み取り元の優先順: 環境変数 > 環境変数の指すファイル > 保存したキー > 以前からのファイル。
func TestLoadAPIKeyPrecedence(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	other := filepath.Join(home, "other_key")
	legacy := filepath.Join(home, ".config", "vastai", "vast_api_key")
	writeTestFile(t, other, "filekey\n")
	writeTestFile(t, legacy, "legacykey\n")
	if err := saveAPIKey(svcVast, state, "storedkey"); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"KATAGO_GAAS_HOME": home, "VAST_API_KEY": "envkey", "VAST_API_KEY_FILE": other}
	want := func(key string) {
		t.Helper()
		if got, err := loadAPIKey(svcVast, state, envMap(vars)); err != nil || got != key {
			t.Errorf("%q, %v, want %q", got, err, key)
		}
	}
	want("envkey")
	delete(vars, "VAST_API_KEY")
	want("filekey")
	delete(vars, "VAST_API_KEY_FILE")
	want("storedkey")
	if err := os.Remove(apiKeyStorePath(svcVast, state)); err != nil {
		t.Fatal(err)
	}
	want("legacykey")
	if err := os.Remove(legacy); err != nil {
		t.Fatal(err)
	}
	if got, err := loadAPIKey(svcVast, state, envMap(vars)); !errors.Is(err, errNoAPIKey) || got != "" {
		t.Errorf("どこにも無いとき: %q, %v", got, err)
	}
	// 指定されたファイルが読めないときは、ほかの場所に切り替えない。
	writeTestFile(t, legacy, "legacykey\n")
	vars["VAST_API_KEY_FILE"] = filepath.Join(home, "missing")
	if got, err := loadAPIKey(svcVast, state, envMap(vars)); err == nil || errors.Is(err, errNoAPIKey) {
		t.Errorf("指定のファイルが無いとき: %q, %v", got, err)
	}
}

// 保存したキーの中身が壊れていたら、ほかの場所に切り替えずエラーにする。
func TestLoadAPIKeyInvalidStore(t *testing.T) {
	for _, body := range []string{"", "a b", "key\x00", "\x01\x02\x03", strings.Repeat("a", 513)} {
		home, state := t.TempDir(), t.TempDir()
		writeTestFile(t, filepath.Join(home, ".config", "vastai", "vast_api_key"), "legacykey\n")
		writeTestFile(t, apiKeyStorePath(svcVast, state), body)
		got, err := loadAPIKey(svcVast, state, envMap(map[string]string{"KATAGO_GAAS_HOME": home}))
		if err == nil || errors.Is(err, errNoAPIKey) || got != "" {
			t.Errorf("中身 %.20q: %q, %v", body, got, err)
		}
	}
}

// 保存したキーがあるのに読めない場合(ここではフォルダになっている)。
func TestLoadAPIKeyUnreadableStore(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	writeTestFile(t, filepath.Join(home, ".config", "vastai", "vast_api_key"), "legacykey\n")
	if err := os.Mkdir(apiKeyStorePath(svcVast, state), 0o700); err != nil {
		t.Fatal(err)
	}
	// ほかの場所のキーで代用せず、エラーにする
	got, err := loadAPIKey(svcVast, state, envMap(map[string]string{"KATAGO_GAAS_HOME": home}))
	if err == nil || errors.Is(err, errNoAPIKey) {
		t.Errorf("保存したキーを読めないのにエラーになりません: key=%q err=%v", got, err)
	}
}

func TestSaveAPIKey(t *testing.T) {
	state := filepath.Join(t.TempDir(), "new", "state")
	for _, key := range []string{"firstkey", "secondkey"} {
		if err := saveAPIKey(svcVast, state, key); err != nil {
			t.Fatal(err)
		}
		got, err := loadAPIKey(svcVast, state, envMap(map[string]string{"KATAGO_GAAS_HOME": t.TempDir()}))
		if err != nil || got != key {
			t.Errorf("読み戻し = %q, %v", got, err)
		}
	}
	wantNoTmp(t, state)
	if st, err := os.Stat(apiKeyStorePath(svcVast, state)); err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("保存したファイル = %v, %v", st, err)
	}
	for _, key := range []string{"", "a b", "a\nb"} {
		if err := saveAPIKey(svcVast, state, key); err == nil {
			t.Errorf("%q を保存できました", key)
		}
	}
	if got := readTestFile(t, apiKeyStorePath(svcVast, state)); got != "secondkey" {
		t.Errorf("不正なキーで上書きされています: %q", got)
	}
}

func TestValidKey(t *testing.T) {
	for key, want := range map[string]bool{
		"abc123": true, "!~-_=+/": true, strings.Repeat("a", 512): true,
		"": false, strings.Repeat("a", 513): false, "a b": false, " a": false, "a\n": false,
		"a\t": false, "a\x00": false, "a\x7f": false, "キー": false, "aé": false,
	} {
		if got := validKey(key); got != want {
			t.Errorf("validKey(%.20q) = %v", key, got)
		}
	}
}

func TestSetIni(t *testing.T) {
	cases := []struct{ name, before, want string }{
		{"empty file", "", "KEY=new\r\n"},
		{"append", "A=1\n", "A=1\r\nKEY=new\r\n"},
		{"replace", "A=1\r\nKEY=old\r\nB=2\r\n", "A=1\r\nKEY=new\r\nB=2\r\n"},
		{"case and spaces", "  key = old\n", "KEY=new\r\n"},
		{"duplicates", "KEY=1\nA=x\nKey=2\nkey=3\n", "KEY=new\r\nA=x\r\n# Key=2\r\n# key=3\r\n"},
		{"comments kept", "\ufeff# KEY=c\n; KEY=d\n\nOTHERKEY=1\nKEY2=2\nno equals\n",
			"# KEY=c\r\n; KEY=d\r\n\r\nOTHERKEY=1\r\nKEY2=2\r\nno equals\r\nKEY=new\r\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "x.ini")
			writeTestFile(t, path, c.before)
			if err := setIni(path, "KEY", "new"); err != nil {
				t.Fatal(err)
			}
			if got := readTestFile(t, path); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
			wantNoTmp(t, filepath.Dir(path))
		})
	}

	// ファイルもフォルダも無ければ作り、読み戻せること
	path := filepath.Join(t.TempDir(), "sub", "x.ini")
	value := `C:\Program Files\a=b`
	if err := setIni(path, "LIZZIE_DIR", value); err != nil {
		t.Fatal(err)
	}
	if m, err := readIni(path, false); err != nil || m["LIZZIE_DIR"] != value {
		t.Errorf("読み戻し = %v, %v", m, err)
	}

	// 使えない文字があれば何も変えない
	before := readTestFile(t, path)
	for _, kv := range [][2]string{{"K", "a\nb"}, {"K", "a\rb"}, {"K\n", "v"}, {"K=L", "v"}} {
		if err := setIni(path, kv[0], kv[1]); err == nil {
			t.Errorf("%q が受け付けられました", kv)
		}
	}
	if got := readTestFile(t, path); got != before {
		t.Errorf("変更されています: %q", got)
	}
	// 読めないファイル
	if err := setIni(t.TempDir(), "K", "v"); err == nil {
		t.Error("フォルダを設定ファイルとして扱えました")
	}
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	for _, body := range []string{"one", "two"} {
		if err := writeFileAtomic(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := readTestFile(t, path); got != body {
			t.Errorf("中身 = %q", got)
		}
	}
	// 置き換えに失敗しても一時ファイルを残さない
	blocked := filepath.Join(dir, "blocked")
	writeTestFile(t, filepath.Join(blocked, "x"), "x")
	if err := writeFileAtomic(blocked, []byte("z"), 0o600); err == nil {
		t.Error("フォルダを置き換えられました")
	}
	wantNoTmp(t, dir)
}

// API キーを付けて送るので、暗号化されない接続先は受け付けない(この PC 自身への http は試験用に認める)。
func TestAPIBaseMustBeHTTPS(t *testing.T) {
	home := t.TempDir()
	for base, ok := range map[string]bool{
		"https://console.vast.ai/api": true,
		"https://cloud.vast.ai/api":   true,
		"https://example.com/api":     false,
		"https://vast.ai.example.com": false,
		"https://evilvast.ai/api":     false,
		"https://x@console.vast.ai/":  false,
		"http://127.0.0.1:9/api":      true,
		"http://localhost:9/api":      true,
		"http://console.vast.ai/api":  false,
		"console.vast.ai/api":         false,
		"ftp://console.vast.ai/api":   false,
	} {
		env := envMap(map[string]string{"KATAGO_GAAS_HOME": home, "VAST_API_BASE": base})
		_, err := loadConfig(t.TempDir(), env)
		if (err == nil) != ok {
			t.Errorf("%s: err=%v", base, err)
		}
		// 停止・破棄・状態表示のための読み込みでは、既定の接続先に置き換える
		c, warns, err := loadConfigMode(t.TempDir(), env, true)
		if err != nil || (len(warns) == 0) != ok || (!ok && c.APIBase != "https://console.vast.ai/api") {
			t.Errorf("%s (lenient): base=%v warns=%v err=%v", base, c, warns, err)
		}
	}
}

// 設定の書き間違いの知らせに、行の中身や環境変数の値(API キーかもしれない)を含めない。
func TestConfigErrorsDoNotEchoSecrets(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	const secret = "0123456789abcdefSECRETKEY"
	writeTestFile(t, filepath.Join(dir, "katago-gaas.ini"), "VAST_API_KEY "+secret+"\n")
	env := envMap(map[string]string{"KATAGO_GAAS_HOME": home})
	_, err := loadConfig(dir, env)
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("err=%v", err)
	}
	_, warns, _ := loadConfigMode(dir, env, true)
	if len(warns) == 0 || strings.Contains(strings.Join(warns, " "), secret) {
		t.Errorf("warns=%v", warns)
	}
	_, err = loadAPIKey(svcVast, t.TempDir(), envMap(map[string]string{"KATAGO_GAAS_HOME": home, "VAST_API_KEY_FILE": secret}))
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("err=%v", err)
	}
}

// UTF-16 で保存された設定ファイルは読み違えず、書き換えもしない。
func TestIniRejectsUTF16(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "katago-gaas.ini")
	utf16 := []byte{0xff, 0xfe, 'D', 0, 'I', 0, 'S', 0, 'K', 0, '_', 0, 'G', 0, 'B', 0, '=', 0, '2', 0, '0', 0, '\r', 0, '\n', 0}
	if err := os.WriteFile(path, utf16, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readIni(path, false); err == nil {
		t.Error("読めないはずの設定を読んでいます")
	}
	if err := setIni(path, "LIZZIE_DIR", "x"); err == nil {
		t.Error("読めない設定を書き換えています")
	}
	if got, _ := os.ReadFile(path); string(got) != string(utf16) {
		t.Error("設定ファイルが変更されています")
	}
}

// GPU の種類ごとに、探す名前と料金の上限の既定値が決まる。個別の項目を書けば、そちらが優先される。
func TestGPUPresets(t *testing.T) {
	home := t.TempDir()
	load := func(kv map[string]string) (*Config, error) {
		kv["KATAGO_GAAS_HOME"] = home
		return loadConfig(t.TempDir(), envMap(kv))
	}
	cases := []struct {
		env    map[string]string
		gpu    string
		names  string
		price  string
		custom bool
	}{
		{map[string]string{}, "RTX 3090", "RTX 3090,RTX 3090 Ti", "0.30", false},
		{map[string]string{"GPU": "RTX 4090"}, "RTX 4090", "RTX 4090", "0.60", false},
		{map[string]string{"GPU": " rtx 5090 "}, "RTX 5090", "RTX 5090", "0.90", false},
		{map[string]string{"GPU": "RTX 4090", "MAX_PRICE": "0.45"}, "RTX 4090", "RTX 4090", "0.45", false},
		{map[string]string{"GPU": "RTX 4090", "GPU_NAMES": "RTX 4080,RTX 4080S"}, "RTX 4090", "RTX 4080,RTX 4080S", "0.60", true},
	}
	for _, tc := range cases {
		c, err := load(tc.env)
		if err != nil {
			t.Errorf("%v: %v", tc.env, err)
			continue
		}
		if c.GPU != tc.gpu || strings.Join(c.GPUNames, ",") != tc.names || c.MaxPrice != tc.price || c.GPUCustom != tc.custom {
			t.Errorf("%v: gpu=%q names=%q price=%q custom=%v", tc.env, c.GPU, c.GPUNames, c.MaxPrice, c.GPUCustom)
		}
	}
	// 知らない種類は、解析を始めるときはエラー。停止などのための読み込みでは、既定の種類で動く。
	bad := map[string]string{"KATAGO_GAAS_HOME": home, "GPU": "GTX 1080"}
	if _, err := loadConfig(t.TempDir(), envMap(bad)); err == nil {
		t.Error("知らない GPU の種類を受け付けました")
	}
	c, warns, err := loadConfigMode(t.TempDir(), envMap(bad), true)
	if err != nil || len(warns) != 1 || c.GPU != "RTX 3090" || c.MaxPrice != "0.30" {
		t.Errorf("gpu=%v warns=%v err=%v", c, warns, err)
	}
}

func TestMatchesGPU(t *testing.T) {
	c := &Config{GPU: "RTX 3090", GPUNames: []string{"RTX 3090", "RTX 3090 Ti"}}
	for name, want := range map[string]bool{"RTX 3090": true, "rtx 3090 ti": true, " RTX 3090 ": true, "": true, "RTX 4090": false, "RTX 3090 D": false} {
		if got := c.matchesGPU(name); got != want {
			t.Errorf("matchesGPU(%q) = %v", name, got)
		}
	}
	if c.gpuLabel() != "RTX 3090" {
		t.Errorf("gpuLabel = %q", c.gpuLabel())
	}
	c.GPUCustom, c.GPUNames = true, []string{"RTX 4080", "RTX 4080S"}
	if c.gpuLabel() != "RTX 4080 / RTX 4080S" {
		t.Errorf("gpuLabel = %q", c.gpuLabel())
	}
}

// 取りやめたときの案内は、選択肢や設定ファイルに実在する名前で行う。
func TestKeepGPUHint(t *testing.T) {
	c := &Config{GPU: "RTX 4090", GPUNames: []string{"RTX 4090"}}
	for have, want := range map[string]string{
		"RTX 3090":    "GPU の選択を RTX 3090 に戻してください",
		"RTX 3090 Ti": "GPU の選択を RTX 3090 に戻してください",
		"RTX 5090":    "GPU の選択を RTX 5090 に戻してください",
		"RTX 4080":    "いまの GPU(RTX 4080)を使うには、設定ファイルの GPU と GPU_NAMES を見直してください",
	} {
		if got := c.keepGPUHint(have); !strings.Contains(got, want) {
			t.Errorf("%s: %s", have, got)
		}
	}
	c.GPUCustom = true
	if got := c.keepGPUHint("RTX 3090"); !strings.Contains(got, "設定ファイルの GPU と GPU_NAMES を見直してください") {
		t.Errorf("GPU_NAMES を指定しているとき: %s", got)
	}
}

// ディスクの容量は、vast.ai が実際に割り当てる最小の値より小さくしない(見積もりと課金を合わせるため)。
func TestDiskMinimum(t *testing.T) {
	home := t.TempDir()
	for in, want := range map[string]int{"": 8, "4": 8, "8": 8, "12": 12} {
		kv := map[string]string{"KATAGO_GAAS_HOME": home}
		if in != "" {
			kv["DISK_GB"] = in
		}
		c, err := loadConfig(t.TempDir(), envMap(kv))
		if err != nil || c.DiskGB != want {
			t.Errorf("DISK_GB=%q: disk=%v err=%v", in, c, err)
		}
	}
}
