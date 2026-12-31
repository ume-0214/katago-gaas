package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// --- 道具 ---

func (e *rpEnv) wantPod(id, want string) {
	e.t.Helper()
	if got := e.rp.status(id); got != want {
		e.t.Errorf("Pod %s の状態 = %s, want %s", id, got, want)
	}
}

func (e *rpEnv) wantCreateCount(want int) {
	e.t.Helper()
	if got := e.rp.creates(); got != want {
		e.t.Errorf("借りる要求 = %d 回, want %d", got, want)
	}
}

// noVastOnly は vast.ai だけで行うことが起きていないことを確かめる。
func (e *rpEnv) noVastOnly() {
	e.t.Helper()
	for _, name := range []string{"bad_machines.txt", "bad_machines_runpod.txt"} {
		if _, err := os.Stat(filepath.Join(e.cfg.StateDir, name)); !errors.Is(err, os.ErrNotExist) {
			e.t.Errorf("%s が作られています: %v", name, err)
		}
	}
	if rs := e.m.requests(); len(rs) != 0 {
		e.t.Errorf("vast.ai の API を呼んでいます: %v", rs)
	}
	for _, r := range e.rp.requests() {
		if strings.Contains(strings.ToLower(r.Path), "ssh") {
			e.t.Errorf("SSH 鍵の要求が出ています: %s %s", r.Method, r.Path)
		}
	}
}

func (e *rpEnv) wantConf(id, host string, port int) {
	e.t.Helper()
	conf := e.readFile(e.cfg.SSHConf)
	for _, s := range []string{
		"HostName " + host + "\n",
		"Port " + strconv.Itoa(port) + "\n",
		"HostKeyAlias katago-gaas-" + id + "\n",
		"UserKnownHostsFile " + e.cfg.KnownHosts + "\n",
	} {
		if !strings.Contains(conf, s) {
			e.t.Errorf("SSH 設定に %q がありません:\n%s", s, conf)
		}
	}
}

// --- 起動の流れ ---

func TestRunPodStartRentsNew(t *testing.T) {
	e := newRunPodEnv(t)
	e.writeFile(e.cfg.KnownHosts, "old host key\n")
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("準備完了")
	e.wantCreateCount(1)
	e.wantPod(rpFirstNew, "RUNNING")
	e.wantConf(rpFirstNew, rpOtherHost, e.rp.port(rpFirstNew))
	if !strings.HasSuffix(e.cfg.KnownHosts, "_runpod") || e.readFile(e.cfg.KnownHosts) != "" {
		t.Errorf("ホスト鍵の記録が作り直されていません: %s", e.cfg.KnownHosts)
	}
	if got := e.app.active(); got != rpFirstNew {
		t.Errorf("activeID = %q", got)
	}
	e.noOutput("ディスク $")
	if _, ok := e.app.pendingLeft(time.Now()); ok {
		t.Error("借りる要求の記録が残っています")
	}
	e.noVastOnly()
}

// 新しく借りた Pod は、起動時に自分で準備と試運転を済ませて印を付ける。
// 印が付いていれば、つないで準備することも、KataGo を試しに動かすこともしない。
func TestRunPodStartBootPrepDone(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.onCreate = func(id string, port int) { e.setMark(port, setupStamp()) }
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("準備完了")
	e.noOutput("つないで準備します")
	port := strconv.Itoa(e.rp.port(rpFirstNew))
	if got := e.sshCalls(); got != "quick "+port+"\n" {
		t.Errorf("ssh の呼び出し = %q", got)
	}
	cmd := e.readFile(filepath.Join(e.dir, "quick_cmd"))
	for _, want := range []string{prepRunning, "KV_PREP", "KV_VERIFIED", "KV_WATCHDOG"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("確かめるコマンドに %q がありません: %s", want, cmd)
		}
	}
}

// 起動時の準備がまだ動いている間は、つなぎ直して終わるのを待つ。
func TestRunPodStartBootPrepPending(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.onCreate = func(id string, port int) { e.setMark(port, setupStamp()) }
	e.writeFile(filepath.Join(e.dir, "prep_pending"), "2\n")
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("準備完了")
	port := strconv.Itoa(e.rp.port(rpFirstNew))
	if got := e.sshCalls(); got != strings.Repeat("quick "+port+"\n", 3) {
		t.Errorf("ssh の呼び出し = %q", got)
	}
}

// 起動時の準備がいつまでも終わらないときは、待つのをやめて、つないで準備する(準備スクリプトが先の準備の終わりを待つ)。
func TestRunPodStartBootPrepNeverEnds(t *testing.T) {
	e := newRunPodEnv(t)
	e.writeFile(filepath.Join(e.dir, "prep_pending"), "1000000\n")
	e.cfg.WaitScale = 0.001 // 待つ上限(180 秒)を 0.18 秒にする
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("つないで準備します")
	e.wantOutput("準備完了")
	port := strconv.Itoa(e.rp.port(rpFirstNew))
	got := e.sshCalls()
	if !strings.HasSuffix(got, "setup "+port+"\ngtp "+port+"\nwatchdog "+port+"\nmark "+port+"\n") {
		t.Errorf("ssh の呼び出し = %q", got)
	}
	// 上限に達するまでは、つなぎ直して待っている
	if n := strings.Count(got, "quick "+port+"\n"); n < 2 {
		t.Errorf("待っている間の接続 = %d 回", n)
	}
}

// 起動時の準備が失敗していたら(印が無い)、これまでどおり、つないで準備と試運転をしてから印を付ける。
func TestRunPodStartBootPrepFailed(t *testing.T) {
	e := newRunPodEnv(t)
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("つないで準備します")
	e.wantOutput("準備完了")
	port := e.rp.port(rpFirstNew)
	p := strconv.Itoa(port)
	if got := e.sshCalls(); got != "quick "+p+"\nsetup "+p+"\ngtp "+p+"\nwatchdog "+p+"\nmark "+p+"\n" {
		t.Errorf("ssh の呼び出し = %q", got)
	}
	if e.mark(port) != setupStamp() {
		t.Errorf("印 = %q", e.mark(port))
	}
}

// 印が付いていても、ウォッチドッグが動いていなければ使わない(自動停止が効かないため)。
func TestRunPodStartBootPrepNoWatchdog(t *testing.T) {
	e := newRunPodEnv(t)
	created := 0
	e.rp.onCreate = func(id string, port int) { created = port; e.setMark(port, setupStamp()) }
	e.writeFile(filepath.Join(e.dir, "fail_watchdog"), "")
	wantRC(t, e.app.start(bg), 1)
	e.wantOutput("ウォッチドッグが動いていません")
	if e.rp.podCount() != 0 {
		t.Errorf("Pod が残っています: %d", e.rp.podCount())
	}
	// 印を確かめる接続の後は、ウォッチドッグを確かめ直すだけ(つないで準備したり、KataGo を試しに動かしたりしない)
	p := strconv.Itoa(created)
	if got := e.sshCalls(); got != "quick "+p+"\n"+strings.Repeat("watchdog "+p+"\n", 6) {
		t.Errorf("ssh の呼び出し = %q", got)
	}
}

// 設定の読み込みから通しても、RunPod 用の記録のファイルが使われる。
func TestRunPodStartWithLoadedConfig(t *testing.T) {
	e := newRunPodEnv(t)
	cfg, err := loadConfig(e.cfg.StateDir, envMap(map[string]string{
		"KATAGO_GAAS_HOME": e.cfg.Home,
		"SERVICE":          "runpod",
		"RUNPOD_API_BASE":  e.rp.srv.URL,
		"SSH_EXE":          fakeSSHPath,
		"SSH_KEY":          e.cfg.KeyFile,
		"GPU":              "RTX 4090",
	}))
	if err != nil {
		t.Fatal(err)
	}
	cfg.APIKey = testKey
	// ssh の模擬がテスト用のフォルダを割り出せるように、設定ファイルの場所は差し替える
	cfg.SSHConf = e.cfg.SSHConf
	cfg.WaitScale = 0.005
	if err := os.MkdirAll(filepath.Dir(cfg.KnownHosts), 0o700); err != nil {
		t.Fatal(err)
	}
	e.app.cfg, e.app.api, e.cfg = cfg, newProvider(cfg), cfg
	wantRC(t, e.app.start(bg), 0)
	want := filepath.Join(cfg.Home, ".ssh", "known_hosts_katago_gaas_runpod")
	if cfg.KnownHosts != want {
		t.Errorf("KnownHosts = %s", cfg.KnownHosts)
	}
	e.wantConf(rpFirstNew, rpOtherHost, e.rp.port(rpFirstNew))
}

func TestRunPodStartResume(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.add("pod1", "katago", "EXITED")
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("準備完了(再開)")
	e.wantPod("pod1", "RUNNING")
	e.wantCreateCount(0)
	e.wantConf("pod1", rpHost, e.rp.port("pod1"))
	e.noVastOnly()
}

// 起動を断られたら、再開の時間切れを待たずに破棄して借り直す。
func TestRunPodResumeRefusedRentsNew(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.add("pod1", "katago", "EXITED")
	e.rp.startStatus = 400
	e.cfg.ResumeTimeoutSec = 4000 // 待ってしまうと 20 秒かかる
	begin := time.Now()
	wantRC(t, e.app.start(bg), 0)
	if d := time.Since(begin); d > 10*time.Second {
		t.Errorf("再開を待っています: %v", d)
	}
	if n := e.rp.count("GET", "/v2/pods/pod1"); n != 0 {
		t.Errorf("断られた後に状態を %d 回確かめています", n)
	}
	e.wantOutput("再開できませんでした")
	e.wantOutput("応答: HTTP 400") // 断られた理由を記録に残す
	e.wantOutput("There are not enough free GPUs on the host machine to start this pod.")
	e.wantPod("pod1", "gone")
	e.wantCreateCount(1)
	e.wantPod(rpFirstNew, "RUNNING")
	e.noVastOnly()
}

// 残高が足りないときは、何も破棄せず、借りもしない。
func TestRunPodResumeNoFunds(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.add("pod1", "katago", "EXITED")
	e.rp.startStatus = 402
	wantRC(t, e.app.start(bg), 1)
	e.wantOutput("チャージ")
	e.wantOutput(svcRunPod.BillingURL)
	e.wantPod("pod1", "EXITED")
	e.wantCreateCount(0)
	if n := e.rp.count("DELETE", "/v2/pods/pod1"); n != 0 {
		t.Errorf("破棄を要求しています: %d", n)
	}
	e.noVastOnly()
}

// 再開した直後に前回の接続先が返っても、稼働時間で見分けて使わない。
func TestRunPodResumeStaleAddressIgnored(t *testing.T) {
	e := newRunPodEnv(t)
	p := e.rp.add("pod1", "katago", "EXITED")
	old := strconv.Itoa(p.port)
	e.rp.staleGets = 3
	e.failSSH("connect", old)
	wantRC(t, e.app.start(bg), 0)
	if strings.Contains(e.sshCalls(), " "+old+"\n") {
		t.Errorf("前回の接続先につないでいます: %q", e.sshCalls())
	}
	e.wantConf("pod1", rpHost, e.rp.port("pod1"))
}

// 稼働時間で見分けられない古い接続先は、つながらなければ確かめ直して新しい接続先に切り替える。
func TestRunPodResumeStaleAddressFollowed(t *testing.T) {
	e := newRunPodEnv(t)
	p := e.rp.add("pod1", "katago", "EXITED")
	old := p.port
	e.rp.staleGets, e.rp.staleUptime = 2, 0
	e.failSSH("connect", strconv.Itoa(old))
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("準備完了(再開)")
	now := e.rp.port("pod1")
	if now == old {
		t.Fatal("模擬のポートが変わっていません")
	}
	calls := e.sshCalls()
	for _, s := range []string{"quick " + strconv.Itoa(old) + "\n", "quick " + strconv.Itoa(now) + "\n"} {
		if !strings.Contains(calls, s) {
			t.Errorf("ssh の呼び出しに %q がありません: %q", s, calls)
		}
	}
	e.wantConf("pod1", rpHost, now)
	e.wantCreateCount(0)
	e.wantPod("pod1", "RUNNING")
}

func TestRunPodStartNeverGetsSSH(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.noSSH = true
	e.cfg.BootTimeoutSec = 60
	e.cfg.SlowBootSec = 0 // 起動が遅くても借り直さない設定
	wantRC(t, e.app.start(bg), 1)
	e.wantCreateCount(1) // 借りられたものが使えなかったときは、探し直さない
	e.noOutput("もう一度探します")
	if n := e.rp.count("GET", "/v2/catalog/datacenters"); n != 0 {
		t.Errorf("場所の一覧を %d 回取得しています", n)
	}
	e.wantOutput("起動を確認できませんでした")
	if e.rp.podCount() != 0 {
		t.Errorf("Pod が残っています: %d", e.rp.podCount())
	}
	if e.sshCalls() != "" {
		t.Errorf("ssh を呼んでいます: %q", e.sshCalls())
	}
	e.noVastOnly()
}

func TestRunPodStartNoAvailability(t *testing.T) {
	e := newRunPodEnv(t)
	e.cfg.GPU, e.cfg.GPUNames = "RTX 3090", []string{"RTX 3090"}
	wantRC(t, e.app.start(bg), 1)
	e.wantOutput("RTX 3090 は、いま RunPod の Secure Cloud に空きがありません")
	e.wantOutput(svcRunPod.NoOfferHint)
	e.wantCreateCount(0)
	// 空きの案内は短い間隔で変わるので、決めた回数だけ探し直してからあきらめる。
	if n, want := e.rp.count("GET", "/v2/catalog/gpus"), 1+svcRunPod.RentRetries; n != want {
		t.Errorf("候補を %d 回探しています, want %d", n, want)
	}
	if n := strings.Count(e.out.String(), "条件に合う GPU が見つかりませんでした"); n != 1 {
		t.Errorf("あきらめたときの案内が %d 回出ています, want 1", n)
	}
	if mu := e.rp.mutations(); len(mu) != 0 {
		t.Errorf("状態を変える要求が出ています: %v", mu)
	}
	e.noVastOnly()
}

func TestRunPodStartCreateRefused(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.force["create"] = scripted{400, string(readTestdata(t, "runpod_error_no_instances.json"))}
	wantRC(t, e.app.start(bg), 1)
	e.wantCreateCount(1 + svcRunPod.RentRetries) // 断られるたびに探し直す
	e.wantOutput("There are no longer any instances available")
	e.wantOutput("借りられませんでした")
	if _, ok := e.app.pendingLeft(time.Now()); ok {
		t.Error("借りる要求の記録が残っています")
	}
	e.noVastOnly()
}

// 結果が分からないときは、結果が不明な要求の記録を RunPod 用の名前で残す。
func TestRunPodStartCreateUnknown(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.force["create"] = scripted{500, string(rpErrorBody(t, 500))}
	wantRC(t, e.app.start(bg), 1)
	e.wantCreateCount(1)
	e.wantOutput("借りられたか確認できませんでした")
	if e.readFile(filepath.Join(e.cfg.StateDir, "pending_create_runpod.txt")) == "" {
		t.Error("借りる要求の記録がありません")
	}
}

// --- 停止・破棄・状態・セッション ---

func TestRunPodStop(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.add("pod1", "katago", "RUNNING")
	e.rp.add("pod2", "other", "RUNNING")
	wantRC(t, e.app.stop(bg, stopOpts{}), 0)
	e.wantPod("pod1", "EXITED")
	e.wantPod("pod2", "RUNNING")
	e.wantOutput("停止を確認しました")
	e.wantOutput("月 $2.00") // 10 GB × $0.20
	e.wantOutput("残高: $9.70")
	e.noVastOnly()
}

func TestRunPodStopUnverifiedDestroys(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.add("pod1", "katago", "RUNNING")
	e.rp.stopNoop = true
	wantRC(t, e.app.stop(bg, stopOpts{}), 0)
	e.wantOutput("停止を確認できないため、破棄します")
	e.wantPod("pod1", "gone")
}

func TestRunPodStopListFails(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.force["list"] = scripted{500, string(rpErrorBody(t, 500))}
	wantRC(t, e.app.stop(bg, stopOpts{}), 1)
	e.wantOutput("停止を確認できませんでした")
	e.wantOutput(svcRunPod.ConsoleURL)
	e.noOutput("課金は発生していません")
}

func TestRunPodDestroyFlow(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.add("pod1", "katago", "EXITED")
	wantRC(t, e.app.destroy(bg, stopOpts{}), 0)
	e.wantPod("pod1", "gone")
	e.wantOutput("破棄を確認しました")
	e.wantOutput("課金は発生していません")
	e.noVastOnly()
}

// 破棄の要求に成功と返っても、残っていれば失敗にする。
func TestRunPodDestroyIgnored(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.add("pod1", "katago", "EXITED")
	e.rp.deleteNoop = true
	wantRC(t, e.app.destroy(bg, stopOpts{}), 1)
	e.wantPod("pod1", "EXITED")
	e.wantOutput("破棄を確認できませんでした")
	e.noOutput("破棄を確認しました")
}

func TestRunPodStatus(t *testing.T) {
	for status, want := range map[string]string{
		"":        "KataGo 用のインスタンスはありません(課金は発生していません)",
		"EXITED":  "インスタンス pod1: 停止中(GPU の課金なし。ディスク料金 月 $2.00)",
		"RUNNING": "インスタンス pod1: 停止していません(状態 running / 指示 running)",
	} {
		e := newRunPodEnv(t)
		if status != "" {
			e.rp.add("pod1", "katago", status)
		}
		wantRC(t, e.app.status(bg), 0)
		e.wantOutput(want)
		e.wantOutput("残高: $9.70")
		if mu := e.rp.mutations(); len(mu) != 0 {
			t.Errorf("状態を変える要求が出ています: %v", mu)
		}
		e.noVastOnly()
	}
}

func TestRunPodSession(t *testing.T) {
	e := newRunPodEnv(t)
	wantRC(t, e.app.session(bg), 0)
	e.wantOutput("LizzieYzy が終了しました")
	e.wantCreateCount(1)
	e.wantPod(rpFirstNew, "EXITED")
	if got := e.readFile(filepath.Join(e.cfg.LizzieDir, "lizzie.runs")); got != "run\n" {
		t.Errorf("LizzieYzy の起動 = %q", got)
	}
	e.noVastOnly()
}

// --- 設定 ---

func TestServiceRunPodConfigDefaults(t *testing.T) {
	state, home := t.TempDir(), t.TempDir()
	for gpu, price := range map[string]string{"RTX 3090": "0.60", "RTX 4090": "1.00", "RTX 5090": "1.60"} {
		c, err := loadConfig(state, envMap(map[string]string{"KATAGO_GAAS_HOME": home, "SERVICE": "runpod", "GPU": gpu}))
		if err != nil {
			t.Fatal(err)
		}
		if c.svc() != svcRunPod || c.MaxPrice != price {
			t.Errorf("%s: サービス %s、上限 %s", gpu, c.svc().ID, c.MaxPrice)
		}
		for _, x := range []struct{ name, got, want string }{
			{"APIBase", c.APIBase, "https://api.runpod.io"},
			{"Image", c.Image, "runpod/pytorch:2.8.0-py3.11-cuda12.8.1-cudnn-devel-ubuntu22.04"},
			{"KnownHosts", c.KnownHosts, filepath.Join(home, ".ssh", "known_hosts_katago_gaas_runpod")},
			{"pending", c.pendingPath(), filepath.Join(state, "pending_create_runpod.txt")},
			{"bad", c.badMachinesPath(), filepath.Join(state, "bad_machines_runpod.txt")},
		} {
			if x.got != x.want {
				t.Errorf("%s = %q, want %q", x.name, x.got, x.want)
			}
		}
		if c.DiskGB != 10 {
			t.Errorf("DiskGB = %d", c.DiskGB)
		}
	}
	// 10 GB より小さい指定は切り上げる
	c, err := loadConfig(state, envMap(map[string]string{"KATAGO_GAAS_HOME": home, "SERVICE": " RunPod ", "DISK_GB": "4"}))
	if err != nil || c.svc() != svcRunPod || c.DiskGB != 10 {
		t.Errorf("DISK_GB=4: %v", err)
	}
}

func TestServiceVastDefaultsUnchanged(t *testing.T) {
	state, home := t.TempDir(), t.TempDir()
	for _, v := range []string{"", "vast.ai", "vastai", "vast", "VAST.AI"} {
		c, err := loadConfig(state, envMap(map[string]string{"KATAGO_GAAS_HOME": home, "SERVICE": v, "RUNPOD_API_BASE": "http://127.0.0.1:1"}))
		if err != nil {
			t.Fatalf("%q: %v", v, err)
		}
		if c.svc() != svcVast || c.APIBase != "https://console.vast.ai/api" || c.DiskGB != 8 || c.MaxPrice != "0.30" ||
			c.Image != "nvidia/cuda:12.8.1-cudnn-runtime-ubuntu22.04" {
			t.Errorf("%q: %+v", v, c)
		}
		if c.KnownHosts != filepath.Join(home, ".ssh", "known_hosts_katago_gaas") ||
			c.pendingPath() != filepath.Join(state, "pending_create.txt") || c.badMachinesPath() != filepath.Join(state, "bad_machines.txt") {
			t.Errorf("%q: 記録のファイル名が違います: %s", v, c.KnownHosts)
		}
	}
}

func TestServiceInvalid(t *testing.T) {
	env := envMap(map[string]string{"KATAGO_GAAS_HOME": t.TempDir(), "SERVICE": "lambda"})
	if _, err := loadConfig(t.TempDir(), env); err == nil || !strings.Contains(err.Error(), "SERVICE") {
		t.Errorf("厳格な読み込み: %v", err)
	}
	c, warns, err := loadConfigMode(t.TempDir(), env, true)
	if err != nil || c.svc() != svcVast || c.APIBase != svcVast.APIBase {
		t.Fatalf("寛容な読み込み: %v", err)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "SERVICE") || !strings.Contains(warns[0], "lambda") {
		t.Errorf("警告 = %v", warns)
	}
}

func TestServiceRunPodAPIBaseSafety(t *testing.T) {
	home := t.TempDir()
	for base, ok := range map[string]bool{
		"https://api.runpod.io":          true,
		"http://127.0.0.1:8080":          true,
		"http://api.runpod.io":           false,
		"https://runpod.io.evil.example": false,
		"https://console.vast.ai/api":    false,
		"https://user@api.runpod.io":     false,
		"https://evilrunpod.io":          false,
	} {
		env := envMap(map[string]string{"KATAGO_GAAS_HOME": home, "SERVICE": "runpod", "RUNPOD_API_BASE": base})
		c, err := loadConfig(t.TempDir(), env)
		if (err == nil) != ok {
			t.Errorf("%s: err = %v", base, err)
		}
		if ok {
			if c != nil && c.APIBase != base {
				t.Errorf("%s: APIBase = %s", base, c.APIBase)
			}
			continue
		}
		c, warns, err := loadConfigMode(t.TempDir(), env, true)
		if err != nil || c.APIBase != "https://api.runpod.io" || len(warns) != 1 {
			t.Errorf("%s: 寛容な読み込み = %v %v", base, warns, err)
		}
	}
}

func TestServiceRunPodAPIKeyPrecedence(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	def := filepath.Join(home, ".config", "runpod", "api_key")
	other := filepath.Join(home, "other_key")
	writeTestFile(t, def, "defaultkey\n")
	writeTestFile(t, other, "filekey\n")
	if err := saveAPIKey(svcRunPod, state, "storedkey"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(state, "api_key_runpod.dat")); err != nil {
		t.Errorf("保存先が違います: %v", err)
	}
	m := map[string]string{"KATAGO_GAAS_HOME": home, "RUNPOD_API_KEY": "envkey", "RUNPOD_API_KEY_FILE": other}
	want := func(key string) {
		t.Helper()
		if got, err := loadAPIKey(svcRunPod, state, envMap(m)); err != nil || got != key {
			t.Errorf("キー = %q, %v, want %q", got, err, key)
		}
	}
	want("envkey")
	delete(m, "RUNPOD_API_KEY")
	want("filekey")
	delete(m, "RUNPOD_API_KEY_FILE")
	want("storedkey")
	if err := os.Remove(filepath.Join(state, "api_key_runpod.dat")); err != nil {
		t.Fatal(err)
	}
	want("defaultkey")
}

// ほかのサービスの API キーは、どこに置いてあっても使わない。
func TestServiceAPIKeysSeparated(t *testing.T) {
	for _, c := range []struct{ has, asks *service }{{svcVast, svcRunPod}, {svcRunPod, svcVast}} {
		home, state := t.TempDir(), t.TempDir()
		file := filepath.Join(home, "keyfile")
		writeTestFile(t, file, "filekey\n")
		writeTestFile(t, filepath.Join(append([]string{home}, c.has.KeyFile...)...), "defaultkey\n")
		if err := saveAPIKey(c.has, state, "storedkey"); err != nil {
			t.Fatal(err)
		}
		env := envMap(map[string]string{"KATAGO_GAAS_HOME": home, c.has.KeyEnv: "envkey", c.has.KeyFileEnv: file})
		if key, err := loadAPIKey(c.asks, state, env); key != "" || !errors.Is(err, errNoAPIKey) {
			t.Errorf("%s のキーが %s で使われます: %q, %v", c.has.Name, c.asks.Name, key, err)
		}
	}
}

// --- ほかのサービスに残っているインスタンスの知らせ ---

type otherEnv struct {
	defDir string
	vars   map[string]string
	vast   *mockAPI
	rp     *mockRunPod
}

func newOtherEnv(t *testing.T) *otherEnv {
	t.Helper()
	o := &otherEnv{defDir: t.TempDir(), vast: newMockAPI(t), rp: newMockRunPod(t)}
	o.vars = map[string]string{
		"KATAGO_GAAS_HOME": t.TempDir(),
		"VAST_API_BASE":    o.vast.srv.URL + "/api",
		"RUNPOD_API_BASE":  o.rp.srv.URL,
		"VAST_API_KEY":     testKey,
		"RUNPOD_API_KEY":   testKey,
	}
	return o
}

func (o *otherEnv) notes(cur *service) []string {
	return otherServiceNotes(bg, o.defDir, envMap(o.vars), &Config{Service: cur, WaitScale: 0.005, OpScale: 1})
}

// addOther は、cur ではない方のサービスにインスタンスを足す。state は "stopped" か "running"。
func (o *otherEnv) addOther(cur *service, label, state string) {
	if cur == svcVast {
		o.rp.add("pod1", label, map[string]string{"stopped": "EXITED", "running": "RUNNING"}[state])
		return
	}
	o.vast.add(1, label, state)
}

func TestOtherServiceNotes(t *testing.T) {
	for _, c := range []struct {
		cur   *service
		other string
		disk  string
	}{
		{svcVast, "RunPod", "$2.00"},
		{svcRunPod, "vast.ai", "$1.33"},
	} {
		for _, state := range []string{"stopped", "running"} {
			t.Run(c.other+" "+state, func(t *testing.T) {
				o := newOtherEnv(t)
				o.addOther(c.cur, "katago", state)
				notes := o.notes(c.cur)
				if len(notes) != 1 {
					t.Fatalf("知らせ = %q", notes)
				}
				prefix, has := "注意: ", "月 "+c.disk
				if state == "running" {
					prefix, has = "【注意】", "停止していません"
				}
				if !strings.HasPrefix(notes[0], prefix) || !strings.Contains(notes[0], c.other) || !strings.Contains(notes[0], has) {
					t.Errorf("知らせ = %q", notes[0])
				}
				if mu := o.rp.mutations(); len(mu) != 0 {
					t.Errorf("状態を変える要求: %v", mu)
				}
				if mu := o.vast.mutations(); len(mu) != 0 {
					t.Errorf("状態を変える要求: %v", mu)
				}
				// 選んでいる方のサービスは調べない
				n := len(o.vast.requests())
				if c.cur == svcRunPod {
					n = len(o.rp.requests())
				}
				if n != 0 {
					t.Errorf("選んでいるサービスを呼んでいます: %d 回", n)
				}
			})
		}
	}
}

func TestOtherServiceNotesSilent(t *testing.T) {
	for _, cur := range []*service{svcVast, svcRunPod} {
		t.Run(cur.ID+" が現在", func(t *testing.T) {
			// キーが無ければ、要求も知らせも無い
			o := newOtherEnv(t)
			o.addOther(cur, "katago", "running")
			delete(o.vars, "VAST_API_KEY")
			delete(o.vars, "RUNPOD_API_KEY")
			if notes := o.notes(cur); len(notes) != 0 {
				t.Errorf("キーが無いのに知らせ: %q", notes)
			}
			if n := len(o.rp.requests()) + len(o.vast.requests()); n != 0 {
				t.Errorf("キーが無いのに要求: %d", n)
			}

			// KataGo 用ではないものだけ
			o = newOtherEnv(t)
			o.addOther(cur, "other", "running")
			if notes := o.notes(cur); len(notes) != 0 {
				t.Errorf("対象外なのに知らせ: %q", notes)
			}
		})
	}
}

// 一覧が取れなかったときは、「残っていない」と区別がつくように、確かめられなかったことを知らせる。
func TestOtherServiceNotesUnknown(t *testing.T) {
	for _, c := range []struct {
		cur   *service
		other string
	}{{svcVast, "RunPod"}, {svcRunPod, "vast.ai"}} {
		t.Run(c.other, func(t *testing.T) {
			o := newOtherEnv(t)
			o.addOther(c.cur, "katago", "running")
			o.rp.force["list"] = scripted{500, string(rpErrorBody(t, 500))}
			o.vast.listDown = true
			notes := o.notes(c.cur)
			if len(notes) != 1 || !strings.HasPrefix(notes[0], "注意: "+c.other+" にインスタンスが残っていないかを確認できませんでした") {
				t.Fatalf("知らせ = %q", notes)
			}
			if strings.Contains(notes[0], testKey) {
				t.Error("知らせに API キーが出ています")
			}
			if mu := append(o.rp.mutations(), o.vast.mutations()...); len(mu) != 0 {
				t.Errorf("状態を変える要求: %v", mu)
			}
		})
	}
}

// キーを設定しているのに読めないときも、確かめられなかったことを知らせる(キーが無いときとは区別する)。
func TestOtherServiceNotesKeyUnreadable(t *testing.T) {
	for _, c := range []struct {
		cur   *service
		other *service
	}{{svcVast, svcRunPod}, {svcRunPod, svcVast}} {
		t.Run(c.other.Name, func(t *testing.T) {
			o := newOtherEnv(t)
			o.addOther(c.cur, "katago", "running")
			delete(o.vars, c.other.KeyEnv)
			o.vars[c.other.KeyFileEnv] = filepath.Join(t.TempDir(), "no-such-file")
			notes := o.notes(c.cur)
			if len(notes) != 1 || !strings.HasPrefix(notes[0], "注意: "+c.other.Name+" にインスタンスが残っていないかを確認できませんでした") {
				t.Fatalf("知らせ = %q", notes)
			}
			if n := len(o.rp.requests()) + len(o.vast.requests()); n != 0 {
				t.Errorf("キーを読めないのに要求: %d", n)
			}
		})
	}
}

// どのコマンドも、終わりに、ほかのサービスの知らせを表示する(そちらには何もしない)。
// start と session は、ここでは準備が足りずにすぐ終わる(終わり方によらず、知らせは出す)。
func TestOtherServiceNotesInCommands(t *testing.T) {
	for _, name := range []string{"status", "stop", "destroy", "start", "session"} {
		t.Run(name, func(t *testing.T) {
			o := newOtherEnv(t)
			o.addOther(svcVast, "katago", "running")
			o.vars["KATAGO_GAAS_STATE_DIR"] = o.defDir
			var out syncBuffer
			rc := run([]string{name}, envMap(o.vars), &out)
			if name != "start" && name != "session" {
				wantRC(t, rc, 0)
			}
			if mu := o.vast.mutations(); len(mu) != 0 {
				t.Fatalf("準備が足りないのに、選んでいるサービスの状態を変えています: %v", mu)
			}
			if s := out.String(); !strings.Contains(s, "【注意】RunPod にも") {
				t.Errorf("出力 = %q", s)
			}
			if mu := o.rp.mutations(); len(mu) != 0 {
				t.Errorf("選んでいないサービスの状態を変えています: %v", mu)
			}
		})
	}
}

// --- 初期設定 ---

func runPodSetupEnv(t *testing.T) *rpEnv {
	t.Helper()
	e := newRunPodEnv(t)
	makeLizzie(t, e.cfg.LizzieDir, true)
	e.cfg.LizzieCmd = nil
	e.writeFile(filepath.Join(e.cfg.LizzieDir, "config.txt"), "{}")
	e.cfg.APIKey = ""
	e.provider().SetKey("")
	e.rp.validKey = secretKey
	return e
}

func TestRunPodSetup(t *testing.T) {
	e := runPodSetupEnv(t)
	u := &fakeUI{keys: []string{secretKey}, confirms: []bool{true}}
	e.runSetupUI(u, true)
	wantAsked(t, u, "key", "confirm")
	if !strings.Contains(u.keyMsgs[0], "RunPod") {
		t.Errorf("入力の案内 = %q", u.keyMsgs[0])
	}
	if got, err := loadAPIKey(svcRunPod, e.cfg.StateDir, envMap(map[string]string{"KATAGO_GAAS_HOME": e.cfg.Home})); err != nil || got != secretKey {
		t.Errorf("保存したキーを読めません: %v", err)
	}
	if e.readFile(filepath.Join(e.cfg.StateDir, "api_key_runpod.dat")) == "" {
		t.Error("api_key_runpod.dat がありません")
	}
	for _, name := range []string{"api_key.dat", "ssh_key_registered.txt"} {
		if _, err := os.Stat(filepath.Join(e.cfg.StateDir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s が作られています", name)
		}
	}
	if mu := e.rp.mutations(); len(mu) != 0 {
		t.Errorf("状態を変える要求(鍵の登録など)が出ています: %v", mu)
	}
	if needs := e.app.setupNeeds(); len(needs) != 0 {
		t.Errorf("必要な項目が残っています: %v", needs)
	}
	e.noVastOnly()
}

func TestRunPodSetupKeyScope(t *testing.T) {
	e := runPodSetupEnv(t)
	e.rp.scopeKey = "rejected-key-zzz"
	e.rp.forbid["catalog"] = true
	u := &fakeUI{keys: []string{"rejected-key-zzz", secretKey}, confirms: []bool{true}}
	e.runSetupUI(u, true)
	wantAsked(t, u, "key", "key", "confirm")
	if len(u.keyMsgs) == 2 && !strings.Contains(u.keyMsgs[1], "権限") {
		t.Errorf("2回目の案内 = %q", u.keyMsgs[1])
	}
	if e.cfg.APIKey != secretKey {
		t.Error("権限のあるキーになっていません")
	}
}

// 保存されていたキーの権限が足りないときも、入力し直せる。
func TestRunPodSetupStoredKeyScope(t *testing.T) {
	e := runPodSetupEnv(t)
	e.rp.scopeKey = "rejected-key-zzz"
	e.rp.forbid["balance"] = true
	e.cfg.APIKey = "rejected-key-zzz"
	e.provider().SetKey("rejected-key-zzz")
	u := &fakeUI{keys: []string{secretKey}, confirms: []bool{true}}
	e.runSetupUI(u, true)
	wantAsked(t, u, "key", "confirm")
	if len(u.keyMsgs) == 1 && !strings.Contains(u.keyMsgs[0], "権限") {
		t.Errorf("案内 = %q", u.keyMsgs[0])
	}
}

func TestRunPodSetupNeeds(t *testing.T) {
	e := runPodSetupEnv(t)
	register(t, e.cfg.LizzieDir, engineCommand(e.cfg), true)
	want := func(items ...string) {
		t.Helper()
		if got := e.app.setupNeeds(); !reflect.DeepEqual(got, items) {
			t.Errorf("必要な項目 = %v, want %v", got, items)
		}
	}
	want("RunPod の API キー")
	e.cfg.APIKey = secretKey
	var none []string
	want(none...)
	if err := os.Remove(e.cfg.KeyFile + ".pub"); err != nil {
		t.Fatal(err)
	}
	want("SSH の鍵")
	e.writeFile(e.cfg.KeyFile+".pub", rpPublicKey+"\n")
	if err := os.Remove(e.cfg.KeyFile); err != nil {
		t.Fatal(err)
	}
	want("SSH の鍵")
	if rs := e.rp.requests(); len(rs) != 0 {
		t.Errorf("通信しています: %v", rs)
	}
}

// --- スクリプト ---

func TestRunPodRenderOnstart(t *testing.T) {
	cfg := newRunPodEnv(t).cfg
	cfg.IdleLimitMin, cfg.MaxHours = 17, 9
	s := renderOnstart(cfg)
	for _, want := range []string{"\nIDLE_LIMIT_MIN=17\n", "\nMAX_HOURS=9\n", "RUNPOD_POD_ID"} {
		if !strings.Contains(s, want) {
			t.Errorf("%q がありません", want)
		}
	}
	if left := rePlaceholder.FindAllString(s, -1); left != nil {
		t.Errorf("置き換え残し: %v", left)
	}
	if strings.Contains(s, "\r") {
		t.Error("CR を含んでいます")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash がありません")
	}
	// 借りる要求で渡す形(後ろに /start.sh を付けたもの)で文法を確かめる
	cmd := exec.Command(bash, "-n")
	cmd.Stdin = strings.NewReader(s + "\nexec /start.sh\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("bash -n: %v\n%s", err, out)
	}
}

// 起動時の準備(Pod の中で動く)が付ける印は、起動する側が確かめる印と、場所も中身も一致する。
// 準備か試運転が失敗したら印を付けない。どの場合も、動いている間の目印は消す。
func TestRunPodBootPrepScript(t *testing.T) {
	s := renderOnstart(newRunPodEnv(t).cfg)
	if !strings.Contains(s, "<<'KATAGO_GAAS_SETUP_EOF'\n"+strings.TrimRight(remoteSetupScript, "\n")+"\nKATAGO_GAAS_SETUP_EOF\n") {
		t.Error("準備スクリプトがそのまま入っていません")
	}
	for _, want := range []string{"\nPREP=" + prepRunning + "\n", "\nMARK=" + verifiedMark + "\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("%q がありません", want)
		}
	}
	_, rest, ok := strings.Cut(s, "<<'KATAGO_GAAS_PREP_EOF'\n")
	prep, _, ok2 := strings.Cut(rest, "\nKATAGO_GAAS_PREP_EOF\n")
	if !ok || !ok2 {
		t.Fatal("起動時の準備の部分が見つかりません")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash がありません")
	}
	const answer = "cat > /dev/null; printf '= KataGo\\n\\n= \\n\\n'\n"
	for _, c := range []struct {
		name, setup, gtp string
		marked           bool
	}{
		{"成功", "exit 0\n", answer, true},
		{"準備が失敗", "exit 1\n", answer, false},
		{"試運転が異常終了", "exit 0\n", answer + "exit 1\n", false},
		{"試運転が答えない", "exit 0\n", "cat > /dev/null\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			at := func(path string) string { return root + strings.TrimPrefix(path, "/root") }
			if err := os.MkdirAll(filepath.Join(root, "katago"), 0o755); err != nil {
				t.Fatal(err)
			}
			for path, body := range map[string]string{
				"/root/katago-gaas-setup.sh": c.setup,
				"/root/katago/gtp.sh":        "#!/bin/bash\n" + c.gtp,
				prepRunning:                  "",
			} {
				if err := os.WriteFile(at(path), []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			out, _ := exec.Command(bash, "-c", strings.ReplaceAll(prep, "/root/", root+"/")).CombinedOutput()
			mark, err := os.ReadFile(at(verifiedMark))
			if c.marked && strings.TrimSpace(string(mark)) != setupStamp() {
				t.Errorf("印 = %q (%v)\n%s", mark, err, out)
			}
			if !c.marked && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("印が付いています: %q\n%s", mark, out)
			}
			if _, err := os.Stat(at(prepRunning)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("動いている間の目印が残っています: %v", err)
			}
		})
	}
}

// 以前の登録名のエンジンは、登録し直すときに今の名前に直す。
func TestServiceLegacyEngineRenamed(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "config.txt"), `{"leelaz":{"engine-settings-list":[`+
		`{"name":"`+legacyEngineName+`","command":"ssh -F /old/katago_gaas.conf katago-gaas /root/katago/gtp.sh","isDefault":true}]}}`)
	register(t, dir, testCommand, true)
	want := []engineEntry{{engineName, testCommand, true}}
	if got := engines(t, dir); !reflect.DeepEqual(got, want) {
		t.Errorf("エンジン = %+v", got)
	}
}
