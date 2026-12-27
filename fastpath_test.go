package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// 再開した(または動いている)インスタンスの、準備を省く経路。
// 模擬の ssh が残す呼び出しの記録(quick / connect / setup / gtp / watchdog / mark)で、何を実行したかを確かめる。

// add で最初に足すインスタンスと、最初に借りるインスタンスの SSH のポート。
const (
	addedPort  = 19001
	rentedPort = 20001
)

// calls は指定のポートへの ssh の呼び出しの種類を、順に返す。
func (e *env) calls(port int) []string {
	var out []string
	for _, line := range strings.Split(e.sshCalls(), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == fmt.Sprint(port) {
			out = append(out, f[0])
		}
	}
	return out
}

func (e *env) wantCalls(port int, want ...string) {
	e.t.Helper()
	if got := e.calls(port); !reflect.DeepEqual(got, want) {
		e.t.Errorf("ポート %d への ssh = %v, want %v", port, got, want)
	}
}

var fullResume = []string{"quick", "setup", "gtp", "watchdog", "mark"}

// 新しく借りたとき、起動時の準備が済んでいなかった場合(印が無い)の流れ。
var fullRent = []string{"quick", "setup", "gtp", "watchdog", "mark"}

func TestFastPathResume(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	e.setMark(addedPort, setupStamp())
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("準備完了(再開)")
	e.noOutput("KataGo を準備しています")
	e.wantCalls(addedPort, "quick")
	if e.readFile(filepath.Join(e.dir, "setup_stdin")) != "" || e.readFile(filepath.Join(e.dir, "gtp_stdin")) != "" {
		t.Error("準備か試運転を実行しています")
	}
	e.wantState(1, "running/running")
	e.wantCreates()
}

// 印が無いか、別の内容の準備で付いた印なら、準備をすべて行って印を付け直す。
func TestFastPathNeedsMatchingMark(t *testing.T) {
	for name, stamp := range map[string]string{"no mark": "", "other stamp": "0123456789abcdef", "stamp prefix": setupStamp()[:8]} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.m.add(1, "katago", "stopped")
			if stamp != "" {
				e.setMark(addedPort, stamp)
			}
			wantRC(t, e.app.start(bg), 0)
			e.wantCalls(addedPort, fullResume...)
			if got := e.mark(addedPort); got != setupStamp() {
				t.Errorf("印 = %q, want %q", got, setupStamp())
			}
		})
	}
}

// 1回準備したインスタンスは、停止して再開すると準備を省く。
func TestFastPathSecondStart(t *testing.T) {
	e := newEnv(t)
	wantRC(t, e.app.start(bg), 0)
	e.wantCalls(rentedPort, fullRent...)
	wantRC(t, e.app.stop(bg, stopOpts{}), 0)
	e.writeFile(filepath.Join(e.dir, "ssh_calls"), "")
	wantRC(t, e.app.start(bg), 0)
	e.wantCalls(rentedPort, "quick")
	e.wantCreates(rankedOfferIDs[0])
}

// 新しく借りたインスタンスは、起動時に自分で準備と試運転を済ませて印を付ける。
// 印が付いていれば、つないで準備することも、KataGo を試しに動かすこともしない。
func TestFastPathNewRentalBootPrepDone(t *testing.T) {
	e := newEnv(t)
	e.setMark(rentedPort, setupStamp())
	wantRC(t, e.app.start(bg), 0)
	e.wantCalls(rentedPort, "quick")
	e.wantOutput("準備完了")
	e.noOutput("つないで準備します")
	cmd := e.readFile(filepath.Join(e.dir, "quick_cmd"))
	for _, want := range []string{prepRunning, prepLog, "KV_PREP", "KV_VERIFIED", "KV_WATCHDOG"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("確かめるコマンドに %q がありません: %s", want, cmd)
		}
	}
}

// 起動時の準備がまだ動いている間は、つなぎ直して終わるのを待つ。
func TestFastPathNewRentalBootPrepPending(t *testing.T) {
	e := newEnv(t)
	e.setMark(rentedPort, setupStamp())
	e.writeFile(filepath.Join(e.dir, "prep_pending"), "2\n")
	wantRC(t, e.app.start(bg), 0)
	e.wantCalls(rentedPort, "quick", "quick", "quick")
}

// 起動時の準備が済んでいなければ(印が無い)、つないで準備と試運転をしてから印を付ける。
func TestFastPathNewRentalBootPrepFailed(t *testing.T) {
	e := newEnv(t)
	wantRC(t, e.app.start(bg), 0)
	e.wantCalls(rentedPort, fullRent...)
	e.wantOutput("つないで準備します")
	if got := e.mark(rentedPort); got != setupStamp() {
		t.Errorf("印 = %q", got)
	}
}

// 印が付いていても、ウォッチドッグが動いていなければ使わない(自動停止が効かないため)。
func TestFastPathNewRentalBootPrepNoWatchdog(t *testing.T) {
	e := newEnv(t)
	e.setMark(rentedPort, setupStamp())
	e.failSSH("watchdog", "")
	wantRC(t, e.app.start(bg), 1)
	e.wantCalls(rentedPort, sixWatchdogChecks...)
	e.wantOutput("ウォッチドッグが動いていません")
}

// 準備か確認に失敗したインスタンスには印を付けない。
func TestNoMarkOnFailure(t *testing.T) {
	for _, stage := range []string{"setup", "gtp", "gtpexit", "watchdog"} {
		t.Run(stage, func(t *testing.T) {
			e := newEnv(t)
			e.m.add(1, "katago", "running")
			e.failSSH(stage, "")
			wantRC(t, e.app.start(bg), 1)
			if e.mark(addedPort) != "" || strings.Contains(e.sshCalls(), "mark ") {
				t.Errorf("印を付けています: %q", e.sshCalls())
			}
		})
	}
}

// 印を付けられなくても、準備は成功。
func TestMarkWriteFailureIsIgnored(t *testing.T) {
	e := newEnv(t)
	e.failSSH("mark", "")
	wantRC(t, e.app.start(bg), 0)
	e.wantCalls(rentedPort, fullRent...)
	if e.mark(rentedPort) != "" {
		t.Error("失敗させたのに印があります")
	}
}

// 最初の確認でウォッチドッグが見えなくても、確かめ直して動いていれば、準備を省いたまま使う。
func TestFastPathWatchdogComesUpLater(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	e.setMark(addedPort, setupStamp())
	e.failSSH("quickwatchdog", "")
	wantRC(t, e.app.start(bg), 0)
	e.wantCalls(addedPort, "quick", "watchdog")
}

func watchdogNeverAlive(e *env, port string) {
	e.failSSH("watchdog", port)
}

var sixWatchdogChecks = []string{"quick", "watchdog", "watchdog", "watchdog", "watchdog", "watchdog", "watchdog"}

// 再開したインスタンスのウォッチドッグが動かなければ、使わずに破棄して借り直す。
func TestFastPathWatchdogDeadResumeThenRents(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	e.setMark(addedPort, setupStamp())
	watchdogNeverAlive(e, fmt.Sprint(addedPort))
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("自動停止のウォッチドッグが動いていません")
	e.noOutput("準備完了(再開)")
	e.wantCalls(addedPort, sixWatchdogChecks...)
	e.wantState(1, "gone")
	e.wantCreates(rankedOfferIDs[0])
}

// 破棄できなければ起動は失敗し、再開したインスタンスは停止する。
func TestFastPathWatchdogDeadResumeEndsStopped(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	e.setMark(addedPort, setupStamp())
	watchdogNeverAlive(e, fmt.Sprint(addedPort))
	e.m.destroyNever[1] = true
	wantRC(t, e.app.start(bg), 1)
	e.wantState(1, "exited/stopped")
	e.wantCreates()
	e.assertNoStartedRunning()
	e.assertAllStopped()
}

// どのインスタンスでもウォッチドッグが動かなければ起動は失敗し、何も残らない。
func TestFastPathWatchdogDeadEverywhere(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	e.setMark(addedPort, setupStamp())
	watchdogNeverAlive(e, "")
	wantRC(t, e.app.start(bg), 1)
	e.assertNoStartedRunning()
	e.assertAllDestroyed()
}

func TestFastPathReuseRunning(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "running")
	e.setMark(addedPort, setupStamp())
	wantRC(t, e.app.start(bg), 0)
	e.wantCalls(addedPort, "quick")
	e.wantNoMutations()
}

func TestFastPathReuseRunningWatchdogDead(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "running")
	e.setMark(addedPort, setupStamp())
	watchdogNeverAlive(e, "")
	wantRC(t, e.app.start(bg), 1)
	e.wantCalls(addedPort, sixWatchdogChecks...)
	e.wantNoMutations()
	e.wantCreates()
}

// quickOnly は、呼び出しがすべて最初の確認(1回以上)であることを確かめる。
func (e *env) quickOnly(port int) {
	e.t.Helper()
	got := e.calls(port)
	if len(got) == 0 {
		e.t.Errorf("ポート %d への確認がありません", port)
	}
	for _, c := range got {
		if c != "quick" {
			e.t.Errorf("ポート %d への ssh = %v(確認だけのはず)", port, got)
			return
		}
	}
}

// 最初の確認がつながらない場合(異常終了した出力は、つながったとみなさない)。
func TestQuickCheckNeverConnects(t *testing.T) {
	for _, stage := range []string{"quick", "quickexit"} {
		t.Run("resume then rent "+stage, func(t *testing.T) {
			e := newEnv(t)
			e.m.add(1, "katago", "stopped")
			e.setMark(addedPort, setupStamp())
			e.failSSH(stage, fmt.Sprint(addedPort))
			wantRC(t, e.app.start(bg), 0)
			e.wantOutput("SSH で接続できませんでした")
			e.quickOnly(addedPort)
			e.wantState(1, "gone")
			e.wantCreates(rankedOfferIDs[0])
		})
		t.Run("resume cannot destroy "+stage, func(t *testing.T) {
			e := newEnv(t)
			e.m.add(1, "katago", "stopped")
			e.failSSH(stage, "")
			e.m.destroyNever[1] = true
			wantRC(t, e.app.start(bg), 1)
			e.wantState(1, "exited/stopped")
			e.assertNoStartedRunning()
			e.wantCreates()
		})
		t.Run("running "+stage, func(t *testing.T) {
			e := newEnv(t)
			e.m.add(1, "katago", "running")
			e.failSSH(stage, "")
			wantRC(t, e.app.start(bg), 1)
			e.quickOnly(addedPort)
			e.wantNoMutations()
			e.wantCreates()
		})
	}
}

// 最初の確認の最中に中止・中断された場合。
func TestCancelDuringQuickCheck(t *testing.T) {
	for _, state := range []string{"stopped", "running"} {
		for _, useCtx := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s ctx=%v", state, useCtx), func(t *testing.T) {
				e := newEnv(t)
				e.m.add(1, "katago", state)
				e.setMark(addedPort, setupStamp())
				e.writeFile(filepath.Join(e.dir, "hang_quick"), "")
				ctx, cancel := context.WithCancel(bg)
				defer cancel()
				done := make(chan struct{})
				go func() {
					defer close(done)
					for limit := time.Now().Add(10 * time.Second); time.Now().Before(limit); time.Sleep(5 * time.Millisecond) {
						if b, _ := os.ReadFile(filepath.Join(e.dir, "ssh_calls")); strings.Contains(string(b), "quick") {
							if useCtx {
								cancel()
							} else {
								e.touchCancel()
							}
							return
						}
					}
				}()
				begin := time.Now()
				rc := e.app.start(ctx)
				<-done
				if d := time.Since(begin); d > 15*time.Second {
					t.Errorf("戻るまでに %v かかりました", d)
				}
				want := 1
				if useCtx {
					want = 130
				}
				wantRC(t, rc, want)
				e.wantCreates()
				e.quickOnly(addedPort)
				if state == "stopped" {
					e.wantState(1, "exited/stopped")
					e.assertNoStartedRunning()
				} else {
					e.wantNoMutations()
				}
			})
		}
	}
}

// 確認と印のコマンドを、場所だけ差し替えて手元の sh で実行する。
// (ウォッチドッグの確認の部分は true / false に置き換える)
func TestQuickCheckAndMarkCommands(t *testing.T) {
	e := newEnv(t)
	wantRC(t, e.app.start(bg), 0)
	markCmd := e.readFile(filepath.Join(e.dir, "mark_cmd"))
	e.writeFile(filepath.Join(e.dir, "ssh_calls"), "")
	wantRC(t, e.app.stop(bg, stopOpts{}), 0)
	wantRC(t, e.app.start(bg), 0)
	quickCmd := e.readFile(filepath.Join(e.dir, "quick_cmd"))
	if !strings.Contains(quickCmd, watchdogCheck) {
		t.Fatalf("ウォッチドッグの確認が入っていません: %q", quickCmd)
	}

	// インスタンスの /root を手元のフォルダに置き換えて、コマンドを実際に動かす。待つ間隔は短くする(0.2 秒 → 0.01 秒)。
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "katago"), 0o755); err != nil {
		t.Fatal(err)
	}
	at := func(path string) string { return root + strings.TrimPrefix(path, "/root") }
	local := func(cmd string) string {
		return strings.ReplaceAll(strings.ReplaceAll(cmd, "/root/", root+"/"), "sleep 0.2", "sleep 0.01")
	}
	sh := func(cmd string) []string {
		t.Helper()
		out, err := exec.Command("sh", "-c", local(cmd)).Output()
		if err != nil {
			t.Fatalf("コマンドが失敗しました: %v: %s", err, cmd)
		}
		return strings.Fields(string(out))
	}
	quick := func(alive string) []string { return sh(strings.Replace(quickCmd, watchdogCheck, alive, 1)) }
	want := func(name string, got []string, tokens ...string) {
		t.Helper()
		if !reflect.DeepEqual(got, tokens) {
			t.Errorf("%s: %v, want %v", name, got, tokens)
		}
	}
	gtp, model := at("/root/katago/gtp.sh"), at("/root/katago/model.bin.gz")
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	// later は、コマンドが待っている間に(少し後で)f を実行する。
	later := func(f func()) (wait func()) {
		done := make(chan struct{})
		go func() { defer close(done); time.Sleep(150 * time.Millisecond); f() }()
		return func() { <-done }
	}
	timed := func(f func() []string) ([]string, time.Duration) {
		begin := time.Now()
		got := f()
		return got, time.Since(begin)
	}

	// 起動時の準備がまだ始まっていない(印も準備の記録も無い)間は待つ。始まらないままなら、あきらめて答える。
	got, d := timed(func() []string { return quick("false") })
	want("not started", got, "KV_UP")
	if d < 500*time.Millisecond {
		t.Errorf("準備が始まるのを待っていません: %v", d)
	}
	// 待っている間に準備が始まって終われば、印を確かめて答える。
	wait := later(func() {
		write(at(prepRunning), "", 0o644)
		write(at(prepLog), "prep started\n", 0o644)
		time.Sleep(150 * time.Millisecond)
		write(gtp, "#!/bin/sh\n", 0o755)
		write(model, "model", 0o644)
		sh(markCmd)
		os.Remove(at(prepRunning))
	})
	want("started late, then done", quick("true"), "KV_UP", "KV_VERIFIED", "KV_WATCHDOG")
	wait()
	// 準備が動いている間は待ち、時間内に終わらなければ KV_PREP だけを答える(印があっても、まだ信じない)。
	write(at(prepRunning), "", 0o644)
	got, d = timed(func() []string { return quick("true") })
	want("still running", got, "KV_UP", "KV_PREP")
	if d < 500*time.Millisecond {
		t.Errorf("準備が終わるのを待っていません: %v", d)
	}
	os.Remove(at(prepRunning))
	os.Remove(at(verifiedMark))
	os.Remove(gtp)
	os.Remove(model)

	// ここからは、準備が動き終わっている(記録がある)ので待たない。
	got, d = timed(func() []string { return quick("false") })
	want("empty", got, "KV_UP")
	if d > 400*time.Millisecond {
		t.Errorf("待つ必要がないのに待っています: %v", d)
	}
	want("watchdog only", quick("true"), "KV_UP", "KV_WATCHDOG")
	write(gtp, "#!/bin/sh\n", 0o755)
	write(model, "model", 0o644)
	want("no mark", quick("true"), "KV_UP", "KV_WATCHDOG")
	sh(markCmd)
	want("marked", quick("true"), "KV_UP", "KV_VERIFIED", "KV_WATCHDOG")
	want("marked, watchdog dead", quick("false"), "KV_UP", "KV_VERIFIED")
	// 印があれば、準備の記録が無くても待たない(起動時の準備を持たない、以前の版で借りたインスタンス)。
	os.Remove(at(prepLog))
	got, d = timed(func() []string { return quick("true") })
	want("marked, no prep log", got, "KV_UP", "KV_VERIFIED", "KV_WATCHDOG")
	if d > 400*time.Millisecond {
		t.Errorf("待つ必要がないのに待っています: %v", d)
	}
	write(at(prepLog), "", 0o644)
	write(model, "", 0o644)
	want("empty model", quick("false"), "KV_UP")
	write(model, "model", 0o644)
	write(gtp, "#!/bin/sh\n", 0o644)
	want("gtp not executable", quick("false"), "KV_UP")
	write(gtp, "#!/bin/sh\n", 0o755)
	write(at(verifiedMark), "old\n", 0o644)
	want("old mark", quick("false"), "KV_UP")
}

// --- 解析セッションの段階の知らせ ---

func (e *env) recordPhases() *[]string {
	phases := &[]string{}
	e.app.onPhase = func(p string) { *phases = append(*phases, p) }
	return phases
}

func TestSessionPhases(t *testing.T) {
	e := newEnv(t)
	phases := e.recordPhases()
	// 段階が切り替わる時点の状態も確かめる
	e.app.onPhase = func(p string) {
		*phases = append(*phases, p)
		if ran := e.lizzieRan(); ran != (p == phaseStopping) {
			t.Errorf("%s の時点で LizzieYzy の実行 = %v", p, ran)
		}
	}
	wantRC(t, e.app.session(bg), 0)
	if want := []string{"preparing", "analyzing", "stopping"}; !reflect.DeepEqual(*phases, want) {
		t.Errorf("段階 = %v, want %v", *phases, want)
	}
}

func TestSessionPhasesStartFails(t *testing.T) {
	e := newEnv(t)
	phases := e.recordPhases()
	e.failSSH("gtp", "")
	wantRC(t, e.app.session(bg), 1)
	if want := []string{"preparing", "stopping"}; !reflect.DeepEqual(*phases, want) {
		t.Errorf("段階 = %v, want %v", *phases, want)
	}
}
