package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 停止中のインスタンスを複数持つ動き方(USE_SPARES)の確認。RunPod の模擬を使う。

const (
	rpGPU3090 = "NVIDIA GeForce RTX 3090"
	rpGPU5090 = "NVIDIA GeForce RTX 5090"
)

// newSpareEnv は、USE_SPARES を有効にした RunPod の実行環境(選んでいる GPU は RTX 4090)。
func newSpareEnv(t *testing.T) *rpEnv {
	t.Helper()
	e := newRunPodEnv(t)
	e.cfg.Spares = true
	return e
}

// addPod は KataGo 用の Pod を足す。
func (e *rpEnv) addPod(id, gpu, status string) *mockPod {
	p := e.rp.add(id, "katago", status)
	p.gpu = gpu
	return p
}

// actions は、Pod id に出した操作(start / stop)の回数。
func (e *rpEnv) actions(id, action string) int {
	n := 0
	for _, r := range e.rp.requests() {
		if r.Method == "POST" && r.Path == "/v2/pods/"+id+"/action" && strings.Contains(r.Body, `"`+action+`"`) {
			n++
		}
	}
	return n
}

func (e *rpEnv) deletes(id string) int { return e.rp.count("DELETE", "/v2/pods/"+id) }

// wantUntouched は、Pod に状態を変える要求が出ていないことを確かめる。
func (e *rpEnv) wantUntouched(id string) {
	e.t.Helper()
	for _, mu := range e.rp.mutations() {
		if strings.Contains(mu, "/v2/pods/"+id) {
			e.t.Errorf("Pod %s に要求が出ています: %s", id, mu)
		}
	}
}

// wantOneRunning は、動いている Pod が id の1台だけであることを確かめる(同時に 2 台を動かさない)。
func (e *rpEnv) wantOneRunning(id string) {
	e.t.Helper()
	e.rp.mu.Lock()
	defer e.rp.mu.Unlock()
	if _, ok := e.rp.pods[id]; id != "" && !ok {
		e.t.Errorf("Pod %s がありません", id)
	}
	for pid, p := range e.rp.pods {
		if (p.status == "RUNNING") != (pid == id) {
			e.t.Errorf("Pod %s の状態 = %s(動いているのは %q だけのはず)", pid, p.status, id)
		}
	}
}

// --- 起動 ---

// 選んでいる GPU のインスタンスを再開できれば、ほかには触らない。
func TestSparesResumeSelected(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("pod3", rpGPU3090, "EXITED")
	e.addPod("pod4", rpGPU4090, "EXITED")
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("準備完了(再開): RTX 4090")
	e.noOutput("とは違う種類")
	e.wantOneRunning("pod4")
	e.wantUntouched("pod3")
	e.wantCreateCount(0)
	e.wantConf("pod4", rpHost, e.rp.port("pod4"))
	e.noVastOnly()
}

// 選んでいる GPU の再開を断られたら、借りずに、ほかの停止中のインスタンスを起動する。断られたほうは残す。
func TestSparesRefusedUsesOther(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("pod3", rpGPU3090, "EXITED")
	e.addPod("pod4", rpGPU4090, "EXITED").refuse = 400
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("再開を断られました")
	e.wantOutput("応答: HTTP 400")
	e.wantOutput("There are not enough free GPUs on the host machine to start this pod.")
	e.wantOutput("準備完了(再開): RTX 3090")
	e.wantOutput("選んでいる GPU(RTX 4090)とは違う種類")
	e.wantOneRunning("pod3")
	e.wantPod("pod4", "EXITED")
	if n := e.deletes("pod4"); n != 0 {
		t.Errorf("断られたインスタンスを破棄しています: %d", n)
	}
	if n := e.rp.count("GET", "/v2/pods/pod4"); n != 1 {
		t.Errorf("断られた後の停止の確認 = %d 回, want 1", n)
	}
	e.wantCreateCount(0)
	e.wantConf("pod3", rpHost, e.rp.port("pod3"))
	if e.app.active() != "pod3" {
		t.Errorf("使っているインスタンス = %q", e.app.active())
	}
	e.noVastOnly()
}

// ほかのインスタンスは、料金の安い種類から試す。使わなかったものには触らない。
func TestSparesOrderCheapestFirst(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("a5", rpGPU5090, "EXITED")
	e.addPod("b3", rpGPU3090, "EXITED")
	e.addPod("c4", rpGPU4090, "EXITED").refuse = 400
	wantRC(t, e.app.start(bg), 0)
	e.wantOneRunning("b3")
	e.wantUntouched("a5")
	e.wantCreateCount(0)
}

// 安い種類も断られたら、次の種類を試す。
func TestSparesSecondOther(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("a5", rpGPU5090, "EXITED")
	e.addPod("b3", rpGPU3090, "EXITED").refuse = 400
	e.addPod("c4", rpGPU4090, "EXITED").refuse = 400
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("準備完了(再開): RTX 5090")
	e.wantOneRunning("a5")
	e.wantPod("b3", "EXITED")
	e.wantPod("c4", "EXITED")
	e.wantCreateCount(0)
	if mu := strings.Join(e.rp.mutations(), "\n"); strings.Contains(mu, "DELETE") {
		t.Errorf("破棄の要求が出ています:\n%s", mu)
	}
}

// どれも再開を断られたら、新しく借りる。借りられた後で、断られた同じ GPU のインスタンスだけを破棄する。
func TestSparesAllRefusedRentsNew(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("pod3", rpGPU3090, "EXITED").refuse = 400
	e.addPod("pod4", rpGPU4090, "EXITED").refuse = 400
	wantRC(t, e.app.start(bg), 0)
	e.wantCreateCount(1)
	e.wantOneRunning(rpFirstNew)
	e.wantPod("pod4", "gone")
	e.wantPod("pod3", "EXITED")
	e.wantOutput("同じ GPU を新しく借りたので破棄します")
	e.wantOutput("停止中のインスタンス 1 台は、次回のために残しています")
	// 借りる要求より前に破棄していないこと
	create, del := -1, -1
	for n, mu := range e.rp.mutations() {
		if strings.HasPrefix(mu, "POST /v2/pods ") && create < 0 {
			create = n
		}
		if strings.HasPrefix(mu, "DELETE /v2/pods/pod4") && del < 0 {
			del = n
		}
	}
	if create < 0 || del < create {
		t.Errorf("借りる(%d)より前に破棄(%d)しています: %v", create, del, e.rp.mutations())
	}
	if n := e.deletes("pod3"); n != 0 {
		t.Errorf("別の GPU のインスタンスを破棄しています: %d", n)
	}
	e.wantConf(rpFirstNew, rpOtherHost, e.rp.port(rpFirstNew))
}

// 選んでいる GPU のインスタンスがまだ無ければ、ほかを起動せずに新しく借りる(GPU を切り替えたとき)。
// ほかのインスタンスと、そのホスト鍵の記録は残す。
func TestSparesNoOwnRentsNew(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("pod3", rpGPU3090, "EXITED")
	e.writeFile(e.cfg.KnownHosts, "katago-gaas-pod3 ssh-ed25519 AAAA3\nkatago-gaas-podold ssh-ed25519 AAAAold\nexample.test ssh-ed25519 AAAAx\n")
	wantRC(t, e.app.start(bg), 0)
	e.wantCreateCount(1)
	e.wantOneRunning(rpFirstNew)
	e.wantUntouched("pod3")
	e.noOutput("選んでいる GPU(RTX 4090)のインスタンスを再開できなかった")
	e.wantOutput("停止中のインスタンス 1 台は、次回のために残しています")
	if got, want := e.readFile(e.cfg.KnownHosts), "katago-gaas-pod3 ssh-ed25519 AAAA3\nexample.test ssh-ed25519 AAAAx\n"; got != want {
		t.Errorf("ホスト鍵の記録 = %q, want %q", got, want)
	}
}

// 選んでいる GPU を新しく借りられなかったら、まだ試していない停止中のインスタンスを起動する。
func TestSparesRentFailsFallsBack(t *testing.T) {
	t.Run("空きがない", func(t *testing.T) {
		e := newSpareEnv(t)
		e.cfg.GPU, e.cfg.GPUNames = "RTX 3090", []string{"RTX 3090"} // 記録した一覧では空きがない
		e.addPod("pod4", rpGPU4090, "EXITED")
		wantRC(t, e.app.start(bg), 0)
		e.wantOutput("新しく借りられなかったので、停止中のほかのインスタンスを試します")
		e.wantOutput("準備完了(再開): RTX 4090")
		e.wantOneRunning("pod4")
		e.wantCreateCount(0)
		// 試せる停止中のインスタンスがあるので、探し直さずにそちらへ進む。
		if n := e.rp.count("GET", "/v2/catalog/gpus"); n != 1 {
			t.Errorf("候補を %d 回探しています, want 1", n)
		}
		e.noOutput("もう一度探します")
	})
	t.Run("借りる要求を断られた", func(t *testing.T) {
		e := newSpareEnv(t)
		e.rp.force["create"] = scripted{400, string(readTestdata(t, "runpod_error_no_instances.json"))}
		e.addPod("pod3", rpGPU3090, "EXITED")
		wantRC(t, e.app.start(bg), 0)
		e.wantCreateCount(1) // 試せる停止中のインスタンスがあるので、探し直さずにそちらへ進む
		e.noOutput("もう一度探します")
		e.wantOneRunning("pod3")
		if _, ok := e.app.pendingLeft(time.Now()); ok {
			t.Error("借りる要求の記録が残っています")
		}
	})
}

// どれも起動できず、借りることもできなければ、何も破棄せずに終わる。
func TestSparesNothingWorks(t *testing.T) {
	e := newSpareEnv(t)
	e.rp.force["create"] = scripted{400, string(readTestdata(t, "runpod_error_no_instances.json"))}
	e.addPod("pod3", rpGPU3090, "EXITED").refuse = 400
	e.addPod("pod4", rpGPU4090, "EXITED").refuse = 400
	wantRC(t, e.app.start(bg), 1)
	e.wantOneRunning("")
	if e.rp.podCount() != 2 {
		t.Errorf("Pod の数 = %d, want 2", e.rp.podCount())
	}
	if n := e.actions("pod3", "start") + e.actions("pod4", "start"); n != 2 {
		t.Errorf("起動の要求 = %d 回, want 2(1 台につき 1 回)", n)
	}
}

// 残高が足りないときは、ほかのインスタンスを試さず、借りもしない。
func TestSparesNoFunds(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("pod3", rpGPU3090, "EXITED")
	e.addPod("pod4", rpGPU4090, "EXITED").refuse = 402
	wantRC(t, e.app.start(bg), 1)
	e.wantOutput("チャージ")
	e.wantUntouched("pod3")
	e.wantCreateCount(0)
	e.wantOneRunning("")
	if e.rp.podCount() != 2 {
		t.Errorf("Pod の数 = %d, want 2", e.rp.podCount())
	}
}

// 起動はしたが使えなかったインスタンスは破棄して、次を試す。
func TestSparesBrokenIsDestroyed(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("pod3", rpGPU3090, "EXITED")
	p4 := e.addPod("pod4", rpGPU4090, "EXITED")
	e.failSSH("connect", strconv.Itoa(p4.port+100)) // 再開するとポートが 100 増える
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("再開できませんでした。このインスタンスは破棄します")
	e.wantPod("pod4", "gone")
	e.wantOneRunning("pod3")
	e.wantCreateCount(0)
}

// 動いているインスタンスがあれば、GPU の種類が違っても、それを使う(止めて切り替えない)。
func TestSparesRunningIsUsed(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("pod3", rpGPU3090, "RUNNING")
	e.addPod("pod4", rpGPU4090, "EXITED")
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("動作中のインスタンス pod3 の GPU は RTX 3090 です")
	e.wantOutput("動作中のインスタンス pod3 (running) を使います")
	if mu := e.rp.mutations(); len(mu) != 0 {
		t.Errorf("状態を変える要求が出ています: %v", mu)
	}
}

// 止まっていないインスタンスが複数あるときは、何もしない。
func TestSparesTwoRunning(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("pod3", rpGPU3090, "RUNNING")
	e.addPod("pod4", rpGPU4090, "RUNNING")
	e.addPod("pod5", rpGPU5090, "EXITED")
	wantRC(t, e.app.start(bg), 1)
	e.wantOutput("停止していないものが複数あります")
	if mu := e.rp.mutations(); len(mu) != 0 {
		t.Errorf("状態を変える要求が出ています: %v", mu)
	}
}

// 再開の途中で中断されたら、再開したインスタンスを停止する。ほかは停止中のまま。
func TestSparesCancelStopsResumed(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("pod3", rpGPU3090, "EXITED")
	e.addPod("pod4", rpGPU4090, "EXITED").refuse = 400
	e.writeFile(filepath.Join(e.dir, "hang_quick"), "") // 接続したまま応答しない
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	go func() {
		for e.rp.status("pod3") != "RUNNING" {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()
	wantRC(t, e.app.start(ctx), 130)
	e.wantOneRunning("")
	e.wantCreateCount(0)
	if e.rp.podCount() != 2 {
		t.Errorf("Pod の数 = %d, want 2", e.rp.podCount())
	}
}

// 解析セッション: ほかのインスタンスで始めても、終わりにはすべて停止している。
func TestSparesSession(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("pod3", rpGPU3090, "EXITED")
	e.addPod("pod4", rpGPU4090, "EXITED").refuse = 400
	wantRC(t, e.app.session(bg), 0)
	e.wantOutput("準備完了(再開): RTX 3090")
	e.wantOutput("停止を確認しました")
	e.wantOutput("2 台で月 $4.00")
	e.wantOneRunning("")
	if e.rp.podCount() != 2 {
		t.Errorf("Pod の数 = %d, want 2", e.rp.podCount())
	}
}

// --- 結果が分からなかった借りる要求 ---

// 借りる要求の結果が分からないとき、前からある停止中のインスタンスを、その結果と取り違えない。
func TestSparesCreateUnknown(t *testing.T) {
	e := newSpareEnv(t)
	e.rp.force["create"] = scripted{500, string(rpErrorBody(t, 500))}
	e.addPod("pod3", rpGPU3090, "EXITED")
	wantRC(t, e.app.start(bg), 1)
	e.wantCreateCount(1)
	e.wantOutput("借りられたか確認できませんでした")
	e.wantUntouched("pod3") // 後始末でも破棄しない
	rec := e.readFile(filepath.Join(e.cfg.StateDir, "pending_create_runpod.txt"))
	if !strings.Contains(rec, "\nknown pod3\n") {
		t.Errorf("借りる要求の記録 = %q", rec)
	}
	// 一覧に前からあるインスタンスが見えていても、記録は解消しない。
	if _, err := e.app.list(bg, rpT); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.app.pendingLeft(time.Now()); !ok {
		t.Fatal("借りる要求の記録が解消されています")
	}

	// 状態の表示と停止は、確認できていないことを知らせる。
	e.out.Reset()
	wantRC(t, e.app.status(bg), 0)
	e.wantOutput("結果を確認できていません")
	e.wantOutput("いまは新しく借りたインスタンスは見当たりません")
	e.out.Reset()
	wantRC(t, e.app.stop(bg, stopOpts{}), 1)
	e.wantOutput("結果を確認できていません")

	// 確認できるまでは、借りることも、停止中のインスタンスを起動することもしない(2 台が同時に動かないように)。
	delete(e.rp.force, "create")
	for _, gpu := range []string{"RTX 4090", "RTX 3090"} {
		e.out.Reset()
		e.cfg.GPU, e.cfg.GPUNames = gpu, []string{gpu}
		wantRC(t, e.app.start(bg), 1)
		e.wantOutput("確認が取れるまで")
		e.wantCreateCount(1)
		e.wantUntouched("pod3")
	}

	// 遅れて現れたら、それが結果。記録を解消して、動いているそれを使う。
	e.cfg.GPU, e.cfg.GPUNames = "RTX 4090", []string{"RTX 4090"}
	e.addPod("podlate", rpGPU4090, "RUNNING")
	e.out.Reset()
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("動作中のインスタンス podlate")
	if _, ok := e.app.pendingLeft(time.Now()); ok {
		t.Error("借りる要求の記録が残っています")
	}
	e.wantCreateCount(1)
	e.wantUntouched("pod3")
}

// 記録にあるインスタンスだけが見えている間は未解決。記録に無いインスタンスが見えたら解決。
func TestPendingKnown(t *testing.T) {
	e := newSpareEnv(t)
	now := time.Now()
	if err := e.app.markPending("NVIDIA GeForce RTX 4090", now, "pod3", "pod5"); err != nil {
		t.Fatal(err)
	}
	if got, ok := e.app.pendingKnown(); !ok || len(got) != 2 || !got["pod3"] || !got["pod5"] {
		t.Errorf("pendingKnown = %v", got)
	}
	if left, ok := e.app.pendingLeft(now); !ok || left <= 0 {
		t.Errorf("pendingLeft = %v %v", left, ok)
	}
	unresolved := func(ids ...string) bool {
		l := &listing{label: "katago"}
		for _, id := range ids {
			l.all = append(l.all, Instance{ID: id, Label: "katago"})
		}
		l.all = append(l.all, Instance{ID: "x", Label: "other"})
		_, ok := e.app.pendingUnresolved(l, now)
		return ok
	}
	for _, c := range []struct {
		ids  []string
		want bool
	}{
		{nil, true},
		{[]string{"pod3"}, true},
		{[]string{"pod3", "pod5"}, true},
		{[]string{"pod3", "podnew"}, false},
		{[]string{"podnew"}, false},
	} {
		if got := unresolved(c.ids...); got != c.want {
			t.Errorf("pendingUnresolved(%v) = %v, want %v", c.ids, got, c.want)
		}
	}
	// 前からあるインスタンスを書かない記録(これまでの形)では、KataGo 用が1台でも見えれば解決。
	if err := e.app.markPending("1", now); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.app.pendingKnown(); len(got) != 0 || unresolved("pod3") || !unresolved() {
		t.Error("これまでの形の記録の扱いが変わっています")
	}
}

// --- 設定 ---

// 有効にしていないときは、これまでどおり「1台だけ」で動く。
func TestSparesOffKeepsSingleInstance(t *testing.T) {
	t.Run("RunPod で無効", func(t *testing.T) {
		e := newRunPodEnv(t)
		e.addPod("pod3", rpGPU3090, "EXITED")
		e.addPod("pod4", rpGPU4090, "EXITED")
		wantRC(t, e.app.start(bg), 1)
		e.wantOutput("複数あります")
		if mu := e.rp.mutations(); len(mu) != 0 {
			t.Errorf("状態を変える要求が出ています: %v", mu)
		}
	})
	t.Run("vast.ai で無効", func(t *testing.T) {
		e := newEnv(t)
		if e.cfg.spares() {
			t.Fatal("設定していないのに有効になっています")
		}
		e.m.add(1, "katago", "stopped")
		e.m.add(2, "katago", "stopped")
		wantRC(t, e.app.start(bg), 1)
		e.wantOutput("複数あります")
		e.wantNoMutations()
	})
}

func TestUseSparesConfig(t *testing.T) {
	load := func(v string, lenient bool) (*Config, []string, error) {
		vars := map[string]string{"KATAGO_GAAS_HOME": t.TempDir(), "SERVICE": "runpod"}
		if v != "" {
			vars["USE_SPARES"] = v
		}
		return loadConfigMode(t.TempDir(), envMap(vars), lenient)
	}
	for v, want := range map[string]bool{"": false, "0": false, "off": false, "no": false, "false": false, "1": true, "on": true, "ON": true, "yes": true, "true": true} {
		c, _, err := load(v, false)
		if err != nil {
			t.Errorf("USE_SPARES=%q: %v", v, err)
			continue
		}
		if c.Spares != want || c.spares() != want {
			t.Errorf("USE_SPARES=%q: Spares = %v, spares() = %v, want %v", v, c.Spares, c.spares(), want)
		}
	}
	if _, _, err := load("2", false); err == nil || !strings.Contains(err.Error(), "USE_SPARES") {
		t.Errorf("誤った値を受け付けています: %v", err)
	}
	c, warns, err := load("2", true)
	if err != nil || c.Spares || len(warns) != 1 {
		t.Errorf("誤った値のときの既定値: Spares = %v, warns = %v, err = %v", c != nil && c.Spares, warns, err)
	}
	// 設定ファイルからも読める。vast.ai でも使う。
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "katago-gaas.ini"), []byte("USE_SPARES=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err = loadConfig(dir, envMap(map[string]string{"KATAGO_GAAS_HOME": t.TempDir()}))
	if err != nil || !c.Spares || !c.spares() {
		t.Errorf("vast.ai: Spares = %v, spares() = %v, err = %v", c != nil && c.Spares, c != nil && c.spares(), err)
	}
	// 対応していないサービスでは、設定していても使わない。
	plain := *svcVast
	plain.Spares = false
	c.Service = &plain
	if c.spares() {
		t.Error("対応していないサービスで有効になっています")
	}
}

func TestGPURank(t *testing.T) {
	for name, want := range map[string]int{"RTX 3090": 0, "RTX 3090 Ti": 0, " rtx 4090 ": 1, "RTX 5090": 2, "RTX A4000": 3, "": 3} {
		if got := gpuRank(name); got != want {
			t.Errorf("gpuRank(%q) = %d, want %d", name, got, want)
		}
	}
}

func TestPruneKnownHosts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := pruneKnownHosts(path, nil); err != nil {
		t.Errorf("記録が無いとき: %v", err)
	}
	in := "katago-gaas-a ssh-ed25519 K1\n\n[192.0.2.1]:2200 ssh-ed25519 K2\nkatago-gaas-b ssh-ed25519 K3\nkatago-gaas-ab ssh-rsa K4\n|1|hash|hash ssh-ed25519 K5\n"
	if err := os.WriteFile(path, []byte(in), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := pruneKnownHosts(path, map[string]bool{"a": true}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if got, want := string(b), "katago-gaas-a ssh-ed25519 K1\n[192.0.2.1]:2200 ssh-ed25519 K2\n|1|hash|hash ssh-ed25519 K5\n"; got != want {
		t.Errorf("記録 = %q, want %q", got, want)
	}
}

// --- 停止・状態・破棄 ---

func TestSparesStopAndStatus(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("pod3", rpGPU3090, "EXITED")
	e.addPod("pod4", rpGPU4090, "RUNNING")
	wantRC(t, e.app.status(bg), 0)
	e.wantOutput("インスタンス pod3: 停止中(RTX 3090。GPU の課金なし。ディスク料金 月 $2.00)")
	e.wantOutput("インスタンス pod4: 停止していません(RTX 4090。状態 running / 指示 running)")
	e.out.Reset()
	wantRC(t, e.app.stop(bg, stopOpts{}), 0)
	e.wantOutput("停止を確認しました")
	e.wantOutput("停止中はディスク料金(2 台で月 $4.00)だけ掛かります")
	e.wantOneRunning("")
	e.wantUntouched("pod3")
}

// 選んだインスタンスだけを破棄する。選んでいないものと、KataGo 用でないものには触らない。
func TestDestroyOnly(t *testing.T) {
	setup := func(t *testing.T) *rpEnv {
		e := newSpareEnv(t)
		e.addPod("pod3", rpGPU3090, "EXITED")
		e.addPod("pod4", rpGPU4090, "EXITED")
		e.addPod("pod5", rpGPU5090, "EXITED")
		e.rp.add("mine", "other", "EXITED")
		return e
	}
	t.Run("1台", func(t *testing.T) {
		e := setup(t)
		wantRC(t, e.app.destroy(bg, stopOpts{only: []string{"pod4"}}), 0)
		e.wantPod("pod4", "gone")
		e.wantUntouched("pod3")
		e.wantUntouched("pod5")
		e.wantUntouched("mine")
		e.wantOutput("選んだインスタンスの破棄を確認しました。KataGo 用のインスタンスは 2 台残っています(停止中。ディスク料金 月 $4.00)")
		e.noOutput("課金は発生していません")
	})
	t.Run("2台", func(t *testing.T) {
		e := setup(t)
		wantRC(t, e.app.destroy(bg, stopOpts{only: []string{"pod3", "pod5"}}), 0)
		e.wantPod("pod3", "gone")
		e.wantPod("pod5", "gone")
		e.wantUntouched("pod4")
		e.wantUntouched("mine")
		e.wantOutput("1 台残っています")
	})
	t.Run("すべてを選んだ", func(t *testing.T) {
		e := setup(t)
		wantRC(t, e.app.destroy(bg, stopOpts{only: []string{"pod3", "pod4", "pod5"}}), 0)
		e.wantUntouched("mine")
		e.wantOutput("破棄を確認しました。KataGo 用のインスタンスは残っていません")
		if e.rp.podCount() != 1 {
			t.Errorf("Pod の数 = %d, want 1", e.rp.podCount())
		}
	})
	t.Run("KataGo 用でないインスタンスは破棄しない", func(t *testing.T) {
		e := setup(t)
		wantRC(t, e.app.destroy(bg, stopOpts{only: []string{"mine", "nosuch"}}), 1)
		e.wantOutput("見つかりませんでした(何も破棄していません)")
		if mu := e.rp.mutations(); len(mu) != 0 {
			t.Errorf("状態を変える要求が出ています: %v", mu)
		}
	})
	t.Run("破棄を確認できない", func(t *testing.T) {
		e := setup(t)
		e.rp.deleteNoop = true
		wantRC(t, e.app.destroy(bg, stopOpts{only: []string{"pod4"}}), 1)
		e.wantOutput("破棄を確認できませんでした")
		e.noOutput("破棄を確認しました")
		e.wantUntouched("pod3")
	})
	t.Run("残りが動いている", func(t *testing.T) {
		e := setup(t)
		e.addPod("pod6", rpGPU4090, "RUNNING")
		wantRC(t, e.app.destroy(bg, stopOpts{only: []string{"pod4"}}), 0)
		e.wantOutput("停止していないものがあります")
		e.wantUntouched("pod6")
	})
}

// コマンドでは、destroy の後ろに ID を並べる。ほかのコマンドでは受け付けない。
func TestDestroyCommandArgs(t *testing.T) {
	o := newOtherEnv(t)
	o.vars["KATAGO_GAAS_STATE_DIR"] = o.defDir
	o.vars["SERVICE"] = "runpod"
	o.rp.add("pod3", "katago", "EXITED")
	o.rp.add("pod4", "katago", "EXITED")
	var out syncBuffer
	for _, args := range [][]string{{"stop", "pod3"}, {"status", "pod3"}, {"destroy", "--all"}, {"destroy", "a/b"}, {"destroy", "pod3", "-x"}} {
		if rc := run(args, envMap(o.vars), &out); rc != 2 {
			t.Errorf("%v: 終了コード = %d, want 2", args, rc)
		}
	}
	if mu := o.rp.mutations(); len(mu) != 0 {
		t.Fatalf("状態を変える要求が出ています: %v", mu)
	}
	wantRC(t, run([]string{"destroy", "pod3"}, envMap(o.vars), &out), 0)
	if o.rp.status("pod3") != "gone" || o.rp.status("pod4") != "EXITED" {
		t.Errorf("pod3 = %s, pod4 = %s\n%s", o.rp.status("pod3"), o.rp.status("pod4"), out.String())
	}
	if s := out.String(); !strings.Contains(s, "1 台残っています") {
		t.Errorf("出力 = %q", s)
	}
}

// --- 予備を巻き込まないこと ---

// 解析セッションで借りる要求の結果が分からなかったとき、終わりの処置で、前からある停止中のインスタンスを破棄しない。
func TestSparesSessionCreateUnknownKeepsSpares(t *testing.T) {
	e := newSpareEnv(t)
	e.rp.force["create"] = scripted{500, string(rpErrorBody(t, 500))}
	e.addPod("pod3", rpGPU3090, "EXITED")
	e.addPod("pod5", rpGPU5090, "EXITED")
	wantRC(t, e.app.session(bg), 1)
	e.wantCreateCount(1)
	e.wantOutput("停止していないインスタンスがあれば破棄します")
	e.wantOutput("結果を確認できていません")
	e.noOutput("課金は発生していません")
	e.wantUntouched("pod3")
	e.wantUntouched("pod5")
	if e.rp.podCount() != 2 {
		t.Errorf("Pod の数 = %d, want 2", e.rp.podCount())
	}
}

// 停止を確認できなかったときの破棄は、停止していないものだけを対象にする。
func TestDestroyLive(t *testing.T) {
	setup := func(t *testing.T) *rpEnv {
		e := newSpareEnv(t)
		e.addPod("pod3", rpGPU3090, "EXITED")
		e.addPod("pod4", rpGPU4090, "RUNNING")
		return e
	}
	t.Run("停止中は残す", func(t *testing.T) {
		e := setup(t)
		wantRC(t, e.app.destroy(bg, stopOpts{live: true}), 0)
		e.wantPod("pod4", "gone")
		e.wantUntouched("pod3")
		e.wantOutput("停止していないインスタンスは残っていません。停止中のインスタンス 1 台は残しています(ディスク料金 月 $2.00)")
	})
	t.Run("破棄できない", func(t *testing.T) {
		e := setup(t)
		e.rp.deleteNoop = true
		wantRC(t, e.app.destroy(bg, stopOpts{live: true}), 1)
		e.wantOutput("破棄を確認できませんでした")
		e.wantUntouched("pod3")
	})
	t.Run("停止していないものが無い", func(t *testing.T) {
		e := newSpareEnv(t)
		e.addPod("pod3", rpGPU3090, "EXITED")
		wantRC(t, e.app.destroy(bg, stopOpts{live: true}), 0)
		e.wantUntouched("pod3")
		e.noOutput("見つかりませんでした")
	})
}

// ウィンドウが閉じられて破棄を別プロセスに引き継ぐとき、指定された ID も引き継ぐ(すべて破棄に変わらない)。
func TestEmergencyKeepsDestroyIDs(t *testing.T) {
	e := newSpareEnv(t)
	calls := fakeSpawn(t, nil)
	e.app.emergency("destroy", nil, "pod4", "pod5")
	if len(*calls) != 1 || strings.Join((*calls)[0].args, " ") != "destroy --after-close pod4 pod5" {
		t.Errorf("別プロセスの起動 = %+v", *calls)
	}
}

// 検索する GPU を複数指定しているとき、新しく借りた後に破棄するのは、借りたのと同じ種類のインスタンスだけ。
func TestSparesDestroysOnlySameKind(t *testing.T) {
	e := newSpareEnv(t)
	e.cfg.GPUCustom, e.cfg.GPUNames = true, []string{"RTX 4090", "RTX 5090"}
	e.addPod("pod4", rpGPU4090, "EXITED").refuse = 400
	e.addPod("pod5", rpGPU5090, "EXITED").refuse = 400
	wantRC(t, e.app.start(bg), 0)
	e.wantCreateCount(1)
	e.wantOutput("準備完了: RTX 4090")
	e.wantOneRunning(rpFirstNew)
	e.wantPod("pod4", "gone")
	e.wantPod("pod5", "EXITED")
	if n := e.deletes("pod5"); n != 0 {
		t.Errorf("種類の違うインスタンスを破棄しています: %d", n)
	}
	e.wantOutput("停止中のインスタンス 1 台は、次回のために残しています")
}

// 借りる要求の結果が分からないまま USE_SPARES を無効にしても、前からある停止中のインスタンスは動かさない。
func TestPendingBlocksResumeAfterSparesOff(t *testing.T) {
	e := newSpareEnv(t)
	e.rp.force["create"] = scripted{500, string(rpErrorBody(t, 500))}
	e.addPod("pod3", rpGPU3090, "EXITED")
	wantRC(t, e.app.start(bg), 1)
	e.wantCreateCount(1)
	delete(e.rp.force, "create")
	e.cfg.Spares = false
	for _, gpu := range []string{"RTX 3090", "RTX 4090"} {
		e.out.Reset()
		e.cfg.GPU, e.cfg.GPUNames = gpu, []string{gpu}
		e.app.confirmSwitch = func(from, to string) bool { return true }
		wantRC(t, e.app.start(bg), 1)
		e.wantOutput("確認が取れるまで、起動する操作はできません")
		e.wantCreateCount(1)
		e.wantUntouched("pod3")
	}
	// 遅れて現れたら解決。停止してから、選んでいる GPU のインスタンスとして扱える。
	e.addPod("podlate", rpGPU4090, "RUNNING")
	if _, err := e.app.list(bg, rpT); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.app.pendingLeft(time.Now()); ok {
		t.Error("借りる要求の記録が残っています")
	}
}

// 新しく借りて準備が終わった後、古いインスタンスを破棄している間に中断されたら、借りた GPU を動かしたままにしない。
func TestSparesInterruptedWhileTidying(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("pod3", rpGPU3090, "EXITED").refuse = 400
	e.addPod("pod4", rpGPU4090, "EXITED").refuse = 400
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	e.rp.onDelete = func(id string) {
		if id == "pod4" {
			cancel()
		}
	}
	wantRC(t, e.app.start(ctx), 130)
	e.wantCreateCount(1)
	e.wantOutput("準備完了: RTX 4090")
	e.wantOutput("準備の終わったインスタンス " + rpFirstNew + " を停止します")
	e.wantOneRunning("")
	e.wantPod(rpFirstNew, "EXITED") // 破棄はしない
	e.wantPod("pod3", "EXITED")
	if n := e.deletes(rpFirstNew) + e.deletes("pod3"); n != 0 {
		t.Errorf("破棄の要求 = %d, want 0", n)
	}
}

// 借りる要求の記録を読めないときは、見えているインスタンスが前からあるものか分からないので、解決済みとは扱わない。
func TestPendingUnreadableStaysUnresolved(t *testing.T) {
	e := newSpareEnv(t)
	e.cfg.PendingTTL = time.Hour
	e.addPod("pod3", rpGPU3090, "EXITED")
	if err := os.Mkdir(e.cfg.pendingPath(), 0o700); err != nil { // 読めない記録(空のフォルダ。消すことはできる)
		t.Fatal(err)
	}
	if _, ok := e.app.pendingKnown(); ok {
		t.Fatal("読めない記録を、読めたものとして扱っています")
	}
	l, err := e.app.list(bg, rpT)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := e.app.pendingLeft(time.Now()); !ok {
		t.Fatal("一覧の取得で、読めない記録を解消しています")
	}
	if _, ok := e.app.pendingUnresolved(l, time.Now()); !ok {
		t.Error("読めない記録を、解決済みとして扱っています")
	}
	wantRC(t, e.app.start(bg), 1)
	e.wantOutput("確認が取れるまで")
	e.wantCreateCount(0)
	e.wantUntouched("pod3")
	e.out.Reset()
	wantRC(t, e.app.stop(bg, stopOpts{}), 1)
	e.wantOutput("結果を確認できていません")

	// 停止中のインスタンスを複数持たない動き方では、これまでどおり、見えているインスタンスが要求の結果。
	e.cfg.Spares = false
	if _, err := e.app.list(bg, rpT); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.app.pendingLeft(time.Now()); ok {
		t.Error("インスタンスが見えているのに、記録が残っています")
	}
}

// ID で指定したうちの一部が KataGo 用でなければ、ほかは破棄したうえで、成功とは報告しない。
func TestDestroyOnlyPartial(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("pod3", rpGPU3090, "EXITED")
	e.addPod("pod4", rpGPU4090, "EXITED")
	e.rp.add("mine", "other", "EXITED")
	wantRC(t, e.app.destroy(bg, stopOpts{only: []string{"pod4", "mine", "nosuch", "mine"}}), 1)
	e.wantPod("pod4", "gone")
	e.wantUntouched("pod3")
	e.wantUntouched("mine")
	e.wantOutput("指定したインスタンスのうち mine nosuch は、KataGo 用のインスタンスの中に見つかりませんでした(破棄しません)")
	e.wantOutput("【注意】指定したインスタンスのうち mine nosuch は破棄していません")
}

// ほかの停止中のインスタンスは、画面の選択肢に無い種類も含めて、料金の安い順に試す。
func TestSparesOrderByPrice(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("a3", rpGPU3090, "EXITED").cost = 0.46
	e.addPod("b5", rpGPU5090, "EXITED").cost = 0.99
	e.addPod("c4", rpGPU4090, "EXITED").refuse = 400
	e.addPod("z0", "NVIDIA RTX A4000", "EXITED").cost = 0.25
	wantRC(t, e.app.start(bg), 0)
	e.wantOneRunning("z0")
	e.wantUntouched("a3")
	e.wantUntouched("b5")
	e.wantCreateCount(0)

	for _, c := range []struct {
		a, b Instance
		want bool
	}{
		{Instance{ID: "x", GPUName: "RTX 5090", DphTotal: 0.5}, Instance{ID: "y", GPUName: "RTX 3090", DphTotal: 0.9}, true},
		{Instance{ID: "x", GPUName: "RTX 3090", DphTotal: 0.9}, Instance{ID: "y", GPUName: "RTX 5090", DphTotal: 0.5}, false},
		{Instance{ID: "x", GPUName: "RTX 5090", DphTotal: 0.9}, Instance{ID: "y", GPUName: "RTX 3090"}, true}, // 料金の分からないものは後
		{Instance{ID: "x", GPUName: "RTX 5090"}, Instance{ID: "y", GPUName: "RTX 3090"}, false},               // どちらも分からなければ、選択肢の並び順
		{Instance{ID: "x", GPUName: "RTX 3090", DphTotal: 0.5}, Instance{ID: "y", GPUName: "RTX 5090", DphTotal: 0.5}, true},
		{Instance{ID: "x", GPUName: "RTX 3090", DphTotal: 0.5}, Instance{ID: "y", GPUName: "RTX 3090", DphTotal: 0.5}, true}, // 最後は ID の順
	} {
		if got := cheaperSpare(&c.a, &c.b); got != c.want {
			t.Errorf("cheaperSpare(%+v, %+v) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// ID で選んで破棄するときは、進行中の起動処理を取りやめさせない(起動処理が借りたばかりのインスタンスを巻き込まない)。
// 起動処理が進行中なら、何もせずにやめる。
func TestDestroyOnlyDoesNotCancelStart(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("pod3", rpGPU3090, "EXITED")
	e.addPod("pod4", rpGPU4090, "EXITED")
	if err := e.app.touchCancel(); err != nil {
		t.Fatal(err)
	}
	mark := e.app.readCancel()

	lock, err := tryLock(e.cfg.startLockPath()) // 起動処理が進行中
	if err != nil {
		t.Fatal(err)
	}
	wantRC(t, e.app.destroy(bg, stopOpts{only: []string{"pod3"}}), 1)
	e.wantOutput("進行中のため、インスタンスを選んで破棄することはできません(何も破棄していません)")
	if mu := e.rp.mutations(); len(mu) != 0 {
		t.Errorf("状態を変える要求が出ています: %v", mu)
	}
	if e.app.readCancel() != mark {
		t.Error("起動処理への中止の合図を書き換えています")
	}

	// 引き継がれた後始末(--after-close)は、ロックが空くのを待ってから破棄する。
	go func() {
		time.Sleep(20 * time.Millisecond)
		lock.Unlock()
	}()
	e.out.Reset()
	wantRC(t, e.app.destroy(bg, stopOpts{only: []string{"pod3"}, settle: true}), 0)
	e.wantPod("pod3", "gone")
	e.wantUntouched("pod4")
	if e.app.readCancel() != mark {
		t.Error("起動処理への中止の合図を書き換えています")
	}
	// 終わったらロックを放している。
	l2, err := tryLock(e.cfg.startLockPath())
	if err != nil {
		t.Fatalf("ロックが残っています: %v", err)
	}
	l2.Unlock()
}

// ID を付けない破棄は、これまでどおり、進行中の起動処理に中止を合図する。
func TestDestroyAllStillCancelsStart(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("pod3", rpGPU3090, "EXITED")
	mark := e.app.readCancel()
	wantRC(t, e.app.destroy(bg, stopOpts{}), 0)
	if e.app.readCancel() == mark {
		t.Error("起動処理への中止の合図を書いていません")
	}
	e.wantPod("pod3", "gone")
}

// 停止中の予備を残して出した借りる要求の記録が残っている間は、設定を無効に変えても、
// 解析セッションの終わりの処置で予備を破棄しない。
func TestSessionKeepsKnownSparesAfterSparesOff(t *testing.T) {
	e := newSpareEnv(t)
	e.addPod("pod3", rpGPU3090, "EXITED")
	// 借りる要求を出した直後に強制終了された状態(記録だけが残っている)
	if err := e.app.markPending(rpGPU4090, time.Now(), "pod3"); err != nil {
		t.Fatal(err)
	}
	e.cfg.Spares = false
	e.cfg.GPU, e.cfg.GPUNames = "RTX 3090", []string{"RTX 3090"}
	wantRC(t, e.app.session(bg), 1)
	e.wantOutput("確認が取れるまで、起動する操作はできません")
	e.wantOutput("停止していないインスタンスがあれば破棄します")
	e.wantUntouched("pod3")
	e.wantCreateCount(0)
}
