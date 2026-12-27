package main

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func formatUnix(v int64) string { return strconv.FormatInt(v, 10) }

// holdStartLock は起動処理が進行中の状態を作る。
func holdStartLock(e *env) *fileLock {
	e.t.Helper()
	l, err := tryLock(e.cfg.startLockPath())
	if err != nil {
		e.t.Fatal(err)
	}
	return l
}

func TestStopNoInstance(t *testing.T) {
	e := newEnv(t)
	wantRC(t, e.app.stop(bg, stopOpts{}), 0)
	e.wantOutput("KataGo 用のインスタンスはありません")
	e.wantOutput("残高: $9.70")
	if mu := e.m.mutations(); len(mu) != 0 {
		t.Errorf("要求 = %v", mu)
	}
}

func TestStopAlreadyStopped(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	wantRC(t, e.app.stop(bg, stopOpts{}), 0)
	e.wantOutput("停止を確認しました")
	e.wantOutput("月 $1.33")
	if mu := e.m.mutations(); len(mu) != 0 {
		t.Errorf("要求 = %v", mu)
	}
	e.assertAllStopped()
}

func TestStopRunning(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "running")
	wantRC(t, e.app.stop(bg, stopOpts{}), 0)
	e.wantOutput("停止を確認しました")
	e.assertAllStopped()
	if s := e.m.state(1); s != "exited/stopped" {
		t.Errorf("状態 = %s", s)
	}
}

func TestStopNeverStopsSwitchesToDestroy(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "running")
	e.m.stopNever = true
	wantRC(t, e.app.stop(bg, stopOpts{}), 0)
	e.assertAllDestroyed()
}

func TestStopNothingWorks(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "running")
	e.m.stopNever = true
	e.m.destroyNever[1] = true
	wantRC(t, e.app.stop(bg, stopOpts{}), 1)
	e.wantOutput("停止を確認できませんでした")
	e.noOutput("停止を確認しました")
}

func TestStopListDown(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "running")
	e.m.listDown = true
	wantRC(t, e.app.stop(bg, stopOpts{}), 1)
	e.wantOutput("停止を確認できませんでした")
	e.noOutput("停止を確認しました")
}

// 最後の一覧が取れないときは成功と報告しない。
func TestStopFinalListFails(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	e.m.onRequest = func(kind string, n int) {
		if kind == "list" && n == 1 {
			e.m.update(func() { e.m.listDown = true })
		}
	}
	wantRC(t, e.app.stop(bg, stopOpts{}), 1)
}

// 停止を確認した後でも、最後の一覧で動いていたら失敗にする。
func TestStopFinalListStillRunning(t *testing.T) {
	e := newEnv(t)
	i := e.m.add(1, "katago", "running")
	e.m.stopAfter = 1
	e.m.onRequest = func(kind string, _ int) {
		// 停止済みを返した一覧の直後に、別のところから起動される
		if kind == "list" {
			e.m.update(func() {
				if i.actual == "exited" {
					i.set("running")
				}
			})
		}
	}
	wantRC(t, e.app.stop(bg, stopOpts{}), 1)
	e.noOutput("停止を確認しました")
}

// 起動処理が終わるのを待ち、その間に現れたインスタンスも停止する。
func TestStopWaitsForStartLock(t *testing.T) {
	e := newEnv(t)
	lock := holdStartLock(e)
	e.m.onRequest = func(kind string, n int) {
		if kind == "list" && n == 1 {
			e.m.add(5, "katago", "running")
			time.AfterFunc(40*time.Millisecond, lock.Unlock)
		}
	}
	wantRC(t, e.app.stop(bg, stopOpts{}), 0)
	e.wantOutput("進行中の起動処理が止まるのを待っています")
	e.assertAllStopped()
	if s := e.m.state(5); s != "exited/stopped" {
		t.Errorf("状態 = %s", s)
	}
}

func TestStopLockNeverReleased(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "running")
	lock := holdStartLock(e)
	defer lock.Unlock()
	wantRC(t, e.app.stop(bg, stopOpts{}), 1)
	e.wantOutput("起動処理がまだ終わっていない")
	e.noOutput("停止を確認しました")
	e.assertAllStopped() // 待てなくても、見えている分は停止する
}

// 起動処理が強制終了された直後の呼び出しでは、後から現れたインスタンスも停止する。
func TestStopSettle(t *testing.T) {
	for _, settle := range []bool{true, false} {
		e := newEnv(t)
		e.m.add(1, "katago", "running")
		e.m.onRequest = func(kind string, n int) {
			if kind == "list" && n == 2 {
				e.m.add(5, "katago", "running")
			}
		}
		e.m.stopAfter = 1
		rc := e.app.stop(bg, stopOpts{settle: settle})
		if settle {
			wantRC(t, rc, 0)
			e.assertAllStopped()
		} else {
			// 待ち直さない場合でも、最後の一覧で気づいて失敗にする
			wantRC(t, rc, 1)
		}
	}
}

func TestStopOthersNotice(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	e.m.add(2, "something", "running")
	wantRC(t, e.app.stop(bg, stopOpts{}), 0)
	e.wantOutput("KataGo 用以外のインスタンスが 1 件あります")
	// ほかのインスタンスが動いているので、課金が止まっているとは言い切らない
	e.wantOutput("KataGo 用の GPU の課金は止まっています")
	if out := e.out.String(); strings.Contains(out, "停止を確認しました。GPU の課金は止まっています") || strings.Contains(out, "だけ掛かります") {
		t.Errorf("課金が止まっていると言い切っています:\n%s", out)
	}
	if s := e.m.state(2); s != "running/running" {
		t.Errorf("別の label に触っています: %s", s)
	}
}

func TestStopAndDestroyRewriteCancelFlag(t *testing.T) {
	e := newEnv(t)
	e.writeFile(e.cfg.cancelFlagPath(), "old\n")
	e.app.stop(bg, stopOpts{})
	first := e.app.readCancel()
	if first == "old\n" || first == "" {
		t.Errorf("合図が書き換わっていません: %q", first)
	}
	e.app.destroy(bg, stopOpts{})
	if second := e.app.readCancel(); second == first {
		t.Errorf("合図が書き換わっていません: %q", second)
	}
}

// 中止の合図を書けなくても、停止の要求は出す(課金を止めることを優先する)。
func TestStopStopsEvenIfCancelFlagUnwritable(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "running")
	if err := os.Mkdir(e.cfg.cancelFlagPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	e.app.stop(bg, stopOpts{})
	e.assertAllStopped()
}

func TestDestroyStopsEvenIfCancelFlagUnwritable(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "running")
	if err := os.Mkdir(e.cfg.cancelFlagPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	e.app.destroy(bg, stopOpts{})
	e.assertAllDestroyed()
}

func TestDestroyCommand(t *testing.T) {
	for _, state := range []string{"", "stopped", "running"} {
		t.Run("state="+state, func(t *testing.T) {
			e := newEnv(t)
			if state != "" {
				e.m.add(1, "katago", state)
			}
			e.m.add(2, "other", "running")
			wantRC(t, e.app.destroy(bg, stopOpts{}), 0)
			e.wantOutput("破棄を確認しました")
			e.wantOutput("KataGo 用以外のインスタンスが 1 件あります")
			e.wantOutput("残高: $9.70")
			e.assertAllDestroyed()
			if s := e.m.state(2); s != "running/running" {
				t.Errorf("別の label に触っています: %s", s)
			}
		})
	}
}

func TestDestroyFailures(t *testing.T) {
	cases := map[string]func(e *env){
		"list down":            func(e *env) { e.m.listDown = true },
		"one undestroyable":    func(e *env) { e.m.destroyNever[1] = true },
		"reply ok but remains": func(e *env) { e.m.destroyNoop = true },
		"final list fails": func(e *env) {
			e.m.onRequest = func(kind string, n int) {
				if kind == "list" && n == 3 { // 一覧、1台目の確認、2台目の確認 の後は失敗
					e.m.update(func() { e.m.listDown = true })
				}
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.m.add(1, "katago", "running")
			e.m.add(2, "katago", "running")
			setup(e)
			wantRC(t, e.app.destroy(bg, stopOpts{}), 1)
			e.wantOutput("破棄を確認できませんでした")
			e.noOutput("破棄を確認しました")
			if name == "one undestroyable" && e.m.state(2) != "gone" {
				t.Error("残りの破棄が続いていません")
			}
		})
	}
}

func TestDestroyWaitsForStartLock(t *testing.T) {
	e := newEnv(t)
	lock := holdStartLock(e)
	e.m.onRequest = func(kind string, n int) {
		if kind == "list" && n == 1 {
			e.m.add(5, "katago", "running")
			time.AfterFunc(40*time.Millisecond, lock.Unlock)
		}
	}
	wantRC(t, e.app.destroy(bg, stopOpts{}), 0)
	e.wantOutput("進行中の起動処理が止まるのを待っています")
	e.assertAllDestroyed()
}

func TestDestroyLockNeverReleased(t *testing.T) {
	e := newEnv(t)
	lock := holdStartLock(e)
	defer lock.Unlock()
	wantRC(t, e.app.destroy(bg, stopOpts{}), 1)
	e.noOutput("破棄を確認しました")
}

func TestDestroySettle(t *testing.T) {
	e := newEnv(t)
	e.m.onRequest = func(kind string, n int) {
		if kind == "list" && n == 1 {
			e.m.add(5, "katago", "running")
		}
	}
	wantRC(t, e.app.destroy(bg, stopOpts{settle: true}), 0)
	e.assertAllDestroyed()
}

// status は何も変更しない。
func TestStatus(t *testing.T) {
	e := newEnv(t)
	wantRC(t, e.app.status(bg), 0)
	e.wantOutput("KataGo 用のインスタンスはありません")

	e = newEnv(t)
	e.m.add(1, "katago", "stopped")
	e.m.add(2, "katago", "running")
	e.m.add(3, "other", "running")
	wantRC(t, e.app.status(bg), 0)
	e.wantOutput("インスタンス 1: 停止中")
	e.wantOutput("インスタンス 2: 停止していません")
	e.wantOutput("KataGo 用以外のインスタンスが 1 件あります")
	if mu := e.m.mutations(); len(mu) != 0 {
		t.Errorf("要求 = %v", mu)
	}

	e = newEnv(t)
	e.m.listDown = true
	wantRC(t, e.app.status(bg), 1)
}
