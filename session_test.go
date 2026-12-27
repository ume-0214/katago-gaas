package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func (e *env) lizzieRan() bool {
	return e.readFile(filepath.Join(e.cfg.LizzieDir, "lizzie.runs")) != ""
}

func TestSessionLockBusy(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "running")
	l, err := tryLock(e.cfg.sessionLockPath())
	if err != nil {
		t.Fatal(err)
	}
	defer l.Unlock()
	wantRC(t, e.app.session(bg), 3)
	if rs := e.m.requests(); len(rs) != 0 {
		t.Errorf("API を呼んでいます: %v", rs)
	}
}

// LizzieYzy 側の準備ができていなければ、API を呼ばずに終わる。
func TestSessionLizzieNotReady(t *testing.T) {
	cases := map[string]func(e *env){
		"no config":  func(e *env) { _ = os.Remove(filepath.Join(e.cfg.LizzieDir, "config.txt")) },
		"no engine":  func(e *env) { e.writeFile(filepath.Join(e.cfg.LizzieDir, "config.txt"), "{}") },
		"no program": func(e *env) { e.cfg.LizzieCmd = []string{"nothing/here"} },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			setup(e)
			wantRC(t, e.app.session(bg), 1)
			if rs := e.m.requests(); len(rs) != 0 {
				t.Errorf("API を呼んでいます: %v", rs)
			}
		})
	}
}

func TestSessionNormal(t *testing.T) {
	for _, state := range []string{"", "stopped", "running"} {
		t.Run("state="+state, func(t *testing.T) {
			e := newEnv(t)
			if state != "" {
				e.m.add(1, "katago", state)
			}
			wantRC(t, e.app.session(bg), 0)
			if !e.lizzieRan() {
				t.Error("LizzieYzy が起動していません")
			}
			e.wantOutput("停止を確認しました")
			e.assertAllStopped()
			e.assertNoStartedRunning()
			if e.m.instanceCount() != 1 {
				t.Errorf("台数 = %d", e.m.instanceCount())
			}
		})
	}
}

func TestSessionStopIneffectiveDestroys(t *testing.T) {
	e := newEnv(t)
	e.m.stopNever = true
	wantRC(t, e.app.session(bg), 0)
	e.assertAllDestroyed()
}

// stop が失敗を返したら、destroy を実行する。
func TestSessionStopFailsThenDestroyCommand(t *testing.T) {
	e := newEnv(t)
	e.m.stopNever = true
	e.m.destroyIgnore = 6 // stop の中の破棄はすべて失敗する
	wantRC(t, e.app.session(bg), 0)
	e.wantOutput("停止を確認できなかったため、停止していないインスタンスがあれば破棄します")
	e.wantOutput("破棄を確認しました")
	e.assertAllDestroyed()
}

// 停止を確認できなかったときに破棄するのは、停止していないものだけ。停止中のインスタンスは巻き込まない
// (起動できずに終わったセッションが、たまたま一覧を取得できなかっただけで、残してあるインスタンスを消さない)。
func TestSessionFallbackKeepsStoppedInstances(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	e.m.add(2, "katago", "stopped")
	e.m.onRequest = func(kind string, n int) {
		if kind == "list" && n == 2 { // 起動の一覧・停止の一覧の次(停止の最後の確認)だけ失敗させる
			e.m.update(func() { e.m.listFail = 1 })
		}
	}
	wantRC(t, e.app.session(bg), 1)
	e.wantOutput("複数あります")
	e.wantOutput("停止を確認できませんでした")
	e.wantOutput("停止していないインスタンスは残っていません。停止中のインスタンス 2 台は残しています")
	e.wantNoMutations()
}

func TestSessionCannotStopOrDestroy(t *testing.T) {
	e := newEnv(t)
	e.m.stopNever = true
	e.m.destroyNoop = true
	wantRC(t, e.app.session(bg), 1)
	e.wantOutput("破棄を確認できませんでした")
}

func TestSessionLizzieFails(t *testing.T) {
	e := newEnv(t)
	e.cfg.LizzieCmd = []string{fakeLizziePath, "fail"}
	wantRC(t, e.app.session(bg), 1)
	e.wantOutput("異常終了")
	e.assertAllStopped()
	e.assertNoStartedRunning()
}

// LizzieYzy の実行中に中断されたら、GPU を停止して 130。
func TestSessionInterruptedWhileLizzieRuns(t *testing.T) {
	e := newEnv(t)
	e.cfg.LizzieCmd = []string{fakeLizziePath, "sleep"}
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	pidFile := filepath.Join(e.cfg.LizzieDir, "lizzie.pid")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for limit := time.Now().Add(10 * time.Second); time.Now().Before(limit); time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(pidFile); err == nil {
				break
			}
		}
		cancel()
	}()
	t.Cleanup(func() {
		pid, err := strconv.Atoi(strings.TrimSpace(e.readFile(pidFile)))
		if err == nil {
			if p, err := os.FindProcess(pid); err == nil {
				_ = p.Kill()
			}
		}
	})
	rc := e.app.session(ctx)
	<-done
	wantRC(t, rc, 130)
	e.wantOutput("中断されました")
	e.assertAllStopped()
	e.assertNoStartedRunning()
}

func TestSessionStartFails(t *testing.T) {
	e := newEnv(t)
	e.failSSH("gtp", "")
	wantRC(t, e.app.session(bg), 1)
	if e.lizzieRan() {
		t.Error("準備に失敗したのに LizzieYzy を起動しています")
	}
	e.assertNoStartedRunning()
	e.assertAllDestroyed()
}

// 使い回しに失敗した動作中のインスタンスも、セッションの終了時に停止する。
func TestSessionStartFailsOnRunningInstance(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "running")
	e.failSSH("gtp", "")
	wantRC(t, e.app.session(bg), 1)
	e.assertAllStopped()
}

func TestSessionInterruptedDuringStart(t *testing.T) {
	e := newEnv(t)
	e.m.startAfter = 1000000
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	e.m.onRequest = func(kind string, _ int) {
		if kind == "show" {
			cancel()
		}
	}
	wantRC(t, e.app.session(ctx), 130)
	if e.lizzieRan() {
		t.Error("中断されたのに LizzieYzy を起動しています")
	}
	e.assertNoStartedRunning()
	e.assertAllDestroyed()
}

// --- ウィンドウが閉じられるとき ---

type spawnCall struct {
	exe  string
	args []string
}

// spawnDetachedFn を差し替えるので、このテスト群は並列にしない。
func fakeSpawn(t *testing.T, err error) *[]spawnCall {
	t.Helper()
	calls := &[]spawnCall{}
	old := spawnDetachedFn
	spawnDetachedFn = func(exe string, args ...string) error {
		*calls = append(*calls, spawnCall{exe, args})
		return err
	}
	t.Cleanup(func() { spawnDetachedFn = old })
	return calls
}

func TestEmergency(t *testing.T) {
	e := newEnv(t)
	calls := fakeSpawn(t, nil)
	e.m.add(1, "katago", "running")
	e.app.setActive("1")
	cancelled := false
	e.app.emergency("stop", func() { cancelled = true })

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || (*calls)[0].exe != exe || strings.Join((*calls)[0].args, " ") != "stop --after-close" {
		t.Errorf("別プロセスの起動 = %+v", *calls)
	}
	if !cancelled {
		t.Error("cancel が呼ばれていません")
	}
	mu := e.m.mutations()
	if len(mu) != 1 || mu[0] != `PUT /api/v0/instances/1/ {"state":"stopped"}` {
		t.Errorf("要求 = %v", mu)
	}
	e.wantOutput("裏で続けます")
}

func TestEmergencyWithoutInstanceOrHandoff(t *testing.T) {
	e := newEnv(t)
	calls := fakeSpawn(t, io.ErrClosedPipe)
	e.app.emergency("stop", nil)
	if len(*calls) != 1 {
		t.Errorf("呼び出し = %+v", *calls)
	}
	e.wantOutput("後始末を引き継げませんでした")
	if rs := e.m.requests(); len(rs) != 0 {
		t.Errorf("要求 = %v", rs)
	}

	// destroy の場合は停止を要求しない
	e.app.setActive("1")
	e.app.emergency("destroy", nil)
	if got := strings.Join((*calls)[1].args, " "); got != "destroy --after-close" {
		t.Errorf("引数 = %s", got)
	}
	e.wantNoMutations()
}

// GPU の借り直しを取りやめたときは、失敗とは伝えず、LizzieYzy も起動しない。
// 停止中でも動作中でも、インスタンスには何もしない(止めも破棄もしない)。
func TestSessionGPUSwitchDeclined(t *testing.T) {
	for _, state := range []string{"stopped", "running"} {
		for _, ask := range []bool{false, true} {
			e := newEnv(t)
			e.m.add(1, "katago", state).gpu = "RTX 4090"
			if ask {
				e.app.confirmSwitch = func(have, want string) bool { return false }
			}
			wantRC(t, e.app.session(bg), rcDeclined)
			want := "exited/stopped"
			if state == "running" {
				want = "running/running"
			}
			e.wantState(1, want)
			e.wantCreates()
			e.wantNoMutations()
			out := e.out.String()
			if strings.Contains(out, "準備に失敗しました") || strings.Contains(out, "LizzieYzy を起動します") {
				t.Errorf("%s: 取りやめたのに、失敗または起動として扱っています:\n%s", state, out)
			}
			if got := strings.Contains(out, "GPU の課金が続いています"); got != (state == "running") {
				t.Errorf("%s: 動作中の注意の有無が違います:\n%s", state, out)
			}
		}
	}
}

// 以前の名前で登録されているエンジンは、起動のときに名前だけを今の名前へ直す。
// コマンド・既定の指定・並び順と、ほかのエンジンは変えない。
func TestSessionRenamesLegacyEngine(t *testing.T) {
	const oldCommand = "ssh -F /old/katago_gaas.conf katago-gaas /root/katago/gtp.sh"
	for name, c := range map[string]struct {
		before  func(cur string) []engineEntry
		renamed []int // 名前が変わるはずの項目
	}{
		"legacy": {func(cur string) []engineEntry {
			return []engineEntry{{"A", "a.exe", true}, {legacyEngineName, cur, false}}
		}, []int{1}},
		"current": {func(cur string) []engineEntry {
			return []engineEntry{{"A", "a.exe", true}, {engineName, cur, false}}
		}, nil},
		"legacy with old command": {func(cur string) []engineEntry {
			return []engineEntry{{legacyEngineName, oldCommand, true}, {"B", cur, false}}
		}, []int{0}},
		// 利用者が名前を付けた登録と、以前の名前の登録の両方がある。名前のほかは触らない。
		"user named and legacy": {func(cur string) []engineEntry {
			return []engineEntry{{"自分で付けた名前", oldCommand, false}, {legacyEngineName, cur, true}}
		}, []int{1}},
		// 以前の名前でも、この仕組みのコマンドでなければ触らない
		"legacy name on other engine": {func(cur string) []engineEntry {
			return []engineEntry{{legacyEngineName, "other.exe", true}, {engineName, cur, false}}
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			before := c.before(engineCommand(e.cfg))
			list, err := json.Marshal(before)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(e.cfg.LizzieDir, "config.txt")
			body := `{"leelaz":{"engine-settings-list":` + string(list) + `}}`
			e.writeFile(path, body)
			wantRC(t, e.app.session(bg), 0)
			if len(c.renamed) == 0 {
				if readTestFile(t, path) != body {
					t.Errorf("直す必要がないのに設定を書き換えています: %s", readTestFile(t, path))
				}
				e.noOutput("エンジンの名前を")
				return
			}
			want := append([]engineEntry(nil), before...)
			for _, i := range c.renamed {
				want[i].Name = engineName
			}
			if got := engines(t, e.cfg.LizzieDir); !reflect.DeepEqual(got, want) {
				t.Errorf("エンジン = %+v\n期待 = %+v", got, want)
			}
			e.wantOutput("エンジンの名前を「" + engineName + "」に変えました")
			if readTestFile(t, path+".katago-gaas.bak") != body {
				t.Error("元の設定の控えがありません")
			}
		})
	}
}
