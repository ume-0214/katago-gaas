package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// 英語の表示で、ひととおりの操作を通す。
// 文言の対訳がそろっていることは lang_test.go が確かめるので、ここでは、言語の切り替えが実際の出力に効くこと、
// 値を埋めた結果に日本語と書式の誤り(%!)が残らないこと、主な文言を確かめる。

// useEnglish は、このテストの間だけ表示を英語にする。
func useEnglish(t *testing.T) {
	t.Helper()
	setLang(langEN)
	t.Cleanup(func() { setLang(langJA) })
}

func wantEnglish(t *testing.T, what, s string) {
	t.Helper()
	if strings.TrimSpace(s) == "" {
		t.Errorf("%s が空です", what)
	}
	if hasJa(s) || strings.Contains(s, "%!") {
		t.Errorf("%s に日本語か書式の誤りが残っています:\n%s", what, s)
	}
}

func wantAll(t *testing.T, s string, subs ...string) {
	t.Helper()
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			t.Errorf("出力に %q がありません:\n%s", sub, s)
		}
	}
}

func TestEnglishVastFlow(t *testing.T) {
	e := newEnv(t)
	useEnglish(t)
	e.m.add(7, "other", "running")
	wantRC(t, e.app.status(bg), 0)
	wantRC(t, e.app.start(bg), 0)
	wantRC(t, e.app.status(bg), 0)
	wantRC(t, e.app.stop(bg, stopOpts{}), 0)
	wantRC(t, e.app.status(bg), 0)
	wantRC(t, e.app.start(bg), 0)
	wantRC(t, e.app.destroy(bg, stopOpts{}), 0)
	out := e.out.String()
	wantEnglish(t, "出力", out)
	wantAll(t, out,
		"[katago-gaas] No KataGo instances\n",
		"Searching for a GPU (maximum rates: GPU $0.30/h, disk $0.25/GB per month)",
		"Renting: ",
		"Ready: ",
		"The GPU stops automatically after 30 min of inactivity or 6 h of uptime.",
		": Not stopped (status: running / requested: running). GPU charges may apply.",
		"Stop confirmed. GPU charges for KataGo have stopped. Balance: $",
		": Stopped (no GPU charges, disk charges: $",
		"Resuming stopped instance ",
		"Ready (resumed): instance ",
		"Destruction confirmed. No KataGo instances remain. Balance: $",
		"Note: Instances unrelated to KataGo: 1.",
	)
}

func TestEnglishRunPodFlow(t *testing.T) {
	e := newRunPodEnv(t)
	useEnglish(t)
	wantRC(t, e.app.start(bg), 0)
	wantRC(t, e.app.stop(bg, stopOpts{}), 0)
	wantRC(t, e.app.start(bg), 0)
	wantRC(t, e.app.destroy(bg, stopOpts{}), 0)
	out := e.out.String()
	wantEnglish(t, "出力", out)
	wantAll(t, out,
		"Searching for a GPU (maximum rate: $1.00/h)",
		"Waiting for instance "+rpFirstNew+" to start (takes about 20 seconds to 1 minute)",
		"Stop confirmed. GPU charges have stopped. Balance: $",
		"Resuming stopped instance "+rpFirstNew+" (takes about 10–20 seconds)",
		"Destruction confirmed. No KataGo instances remain. No charges apply. Balance: $",
	)
}

func TestEnglishFailures(t *testing.T) {
	e := newEnv(t)
	useEnglish(t)
	e.m.listDown = true
	wantRC(t, e.app.status(bg), 1)
	wantRC(t, e.app.stop(bg, stopOpts{}), 1)
	out := e.out.String()
	wantEnglish(t, "出力", out)
	wantAll(t, out, "Could not retrieve the instance list", "[WARNING] Could not confirm that all instances stopped. Charges may continue.")

	// 設定の誤りと、キーが無いときのエラー
	_, err := loadConfig(e.cfg.StateDir, envMap(map[string]string{"KATAGO_GAAS_HOME": e.cfg.Home, "DISK_GB": "x"}))
	if err == nil {
		t.Fatal("設定の誤りが見つかりませんでした")
	}
	wantEnglish(t, "設定のエラー", err.Error())
	wantAll(t, err.Error(), "DISK_GB must be a positive integer. Current value: x")
	if got := errNoAPIKey.Error(); got != "API key not set" {
		t.Errorf("errNoAPIKey = %q", got)
	}
	setLang(langJA)
	if got := errNoAPIKey.Error(); got != "API キーが設定されていません" {
		t.Errorf("日本語に戻したときの errNoAPIKey = %q", got)
	}
}

func TestEnglishSetup(t *testing.T) {
	e := newEnv(t)
	useEnglish(t)
	e.removeKey()
	e.cfg.APIKey, e.api.Key = "", ""
	e.cfg.LizzieCmd = nil
	e.cfg.LizzieDir = filepath.Join(e.cfg.Home, "LizzieYzy", "2023-06-15-windows64")
	found := filepath.Join(e.cfg.Home, "Downloads", "lizzie")
	makeLizzie(t, found, true)
	e.m.validKeys = map[string]bool{secretKey: true}
	if needs := strings.Join(e.app.setupNeeds(), "|"); hasJa(needs) || needs == "" {
		t.Errorf("未設定の項目 = %q", needs)
	}

	u := &fakeUI{keys: []string{"bad key", secretKey}, confirms: []bool{true, true}}
	e.runSetupUI(u, true)
	wantAsked(t, u, "key", "key", "confirm", "confirm")
	asked := strings.Join(u.keyMsgs, "\n") + "\n" + strings.Join(u.confirmMsgs, "\n") + "\n" + strings.Join(u.infoMsgs, "\n")
	wantEnglish(t, "尋ねた内容", asked)
	wantAll(t, asked,
		"Paste your vast.ai API key.",
		"Create an API key on the vast.ai \"Keys\" page.",
		"Invalid API key format. Paste the key again.",
		"LizzieYzy was found. Use this folder?",
		"This will add the engine \""+engineName+"\" to LizzieYzy.",
	)
	out := e.out.String()
	wantEnglish(t, "出力", out)
	wantAll(t, out,
		"Initial setup 1/3: Checking your vast.ai API key",
		"API key saved. Balance: $",
		"Initial setup 2/3: Checking the SSH key pair",
		"Initial setup 3/3: Checking LizzieYzy",
		"Initial setup complete. Click \"Start\" to rent a GPU and start LizzieYzy.",
	)
}

// コマンドは、環境変数 UI_LANG、設定ファイルの UI_LANG の順に見て言語を決める。
func TestEnglishRun(t *testing.T) {
	e := newEnv(t)
	t.Cleanup(func() { setLang(langJA) })
	e.m.add(1, "katago", "stopped")
	vars := map[string]string{
		"KATAGO_GAAS_HOME":      e.dir,
		"KATAGO_GAAS_STATE_DIR": e.cfg.StateDir,
		"VAST_API_BASE":         e.cfg.APIBase,
		"VAST_API_KEY":          testKey,
	}
	status := func() string {
		t.Helper()
		var buf bytes.Buffer
		wantRC(t, run([]string{"status"}, envMap(vars), &buf), 0)
		return buf.String()
	}
	if out := status(); !strings.Contains(out, "インスタンス 1: 停止中") {
		t.Errorf("指定がないときは日本語(テストでは OS の言語を日本語として扱う): %q", out)
	}
	vars["UI_LANG"] = "en"
	if out := status(); !strings.Contains(out, "Instance 1: Stopped (") || hasJa(out) {
		t.Errorf("環境変数で en: %q", out)
	}
	delete(vars, "UI_LANG")
	e.writeFile(filepath.Join(e.cfg.StateDir, "katago-gaas.ini"), "UI_LANG=en\r\n")
	if out := status(); !strings.Contains(out, "Instance 1: Stopped (") || hasJa(out) {
		t.Errorf("設定ファイルで en: %q", out)
	}
	vars["UI_LANG"] = "ja"
	if out := status(); !strings.Contains(out, "インスタンス 1: 停止中") {
		t.Errorf("環境変数が設定ファイルより優先: %q", out)
	}
	// 誤った値は、設定の誤りとして知らせる(言語は次の候補で決まる)
	vars["UI_LANG"] = "fr"
	if out := status(); !strings.Contains(out, "UI_LANG must be ja or en. Current value: fr") || hasJa(out) {
		t.Errorf("誤った値: %q", out)
	}
	var buf bytes.Buffer
	wantRC(t, run([]string{"start"}, envMap(vars), &buf), 1)
	if out := buf.String(); !strings.Contains(out, "Invalid settings: ") || hasJa(out) {
		t.Errorf("誤った値での start: %q", out)
	}

	vars["UI_LANG"] = "en"
	// 案内の文に出る名前(Stop など)のまま打っても、コマンドとして通る
	buf.Reset()
	wantRC(t, run([]string{"Stop"}, envMap(vars), &buf), 0)
	if out := buf.String(); !strings.Contains(out, "Stop confirmed.") {
		t.Errorf("Stop: %q", out)
	}
	buf.Reset()
	wantRC(t, run(nil, envMap(vars), &buf), 2)
	if out := buf.String(); !strings.Contains(out, "Usage: katago-gaas [command]") || hasJa(out) {
		t.Errorf("使い方: %q", out)
	}
}
