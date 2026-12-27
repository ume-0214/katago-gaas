package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

var bg = context.Background()

func TestStopVerified(t *testing.T) {
	cases := []struct {
		name  string
		setup func(e *env)
		want  bool
		state string
	}{
		{"success", func(e *env) {}, true, "exited/stopped"},
		{"takes several lists", func(e *env) { e.m.stopAfter = 5 }, true, "exited/stopped"},
		{"retried request", func(e *env) { e.m.stopIgnore = 2 }, true, "exited/stopped"},
		{"list fails a few times", func(e *env) { e.m.listFail = 3 }, true, "exited/stopped"},
		{"disappears", func(e *env) {
			e.m.stopNever = true
			e.m.onRequest = func(kind string, _ int) {
				if kind == "stopped" {
					e.m.update(func() { delete(e.m.insts, 1) })
				}
			}
		}, true, "gone"},
		{"never stops", func(e *env) { e.m.stopNever = true }, false, "running/running"},
		{"all requests fail", func(e *env) { e.m.stopIgnore = 1000 }, false, "running/running"},
		{"list down", func(e *env) { e.m.listDown = true }, false, "running/stopped"},
		// 指示だけ stopped になり、実際の状態が exited にならない
		{"intended only", func(e *env) { e.m.stopAfter = 1000000 }, false, "running/stopped"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.m.add(1, "katago", "running")
			c.setup(e)
			if got := e.app.stopVerified(bg, "1"); got != c.want {
				t.Errorf("stopVerified = %v, want %v", got, c.want)
			}
			if s := e.m.state(1); s != c.state {
				t.Errorf("状態 = %s, want %s", s, c.state)
			}
		})
	}
}

// 実際の状態が exited でも、指示が running のままなら停止済みとみなさない。
func TestStopVerifiedExitedButIntendedRunning(t *testing.T) {
	e := newEnv(t)
	i := e.m.add(1, "katago", "running")
	i.actual = "exited"
	e.m.stopNever = true
	if e.app.stopVerified(bg, "1") {
		t.Error("停止済みと判定しました")
	}
}

func TestStopVerifiedContextCancelled(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "running")
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if e.app.stopVerified(ctx, "1") {
		t.Error("取り消し済みなのに true")
	}
}

func TestDestroyVerified(t *testing.T) {
	cases := []struct {
		name  string
		setup func(e *env)
		want  bool
	}{
		{"success", func(e *env) {}, true},
		{"retried", func(e *env) { e.m.destroyIgnore = 2 }, true},
		{"already gone", func(e *env) { e.m.update(func() { delete(e.m.insts, 1) }) }, true},
		{"list fails a few times", func(e *env) { e.m.listFail = 2 }, true},
		{"always fails", func(e *env) { e.m.destroyNever[1] = true }, false},
		{"reply success but remains", func(e *env) { e.m.destroyNoop = true }, false},
		{"list down", func(e *env) { e.m.listDown = true }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.m.add(1, "katago", "running")
			c.setup(e)
			if got := e.app.destroyVerified(bg, "1"); got != c.want {
				t.Errorf("destroyVerified = %v, want %v", got, c.want)
			}
			if c.want {
				e.assertAllDestroyed()
			}
		})
	}
}

func TestStopAllLabeled(t *testing.T) {
	t.Run("stops only labeled", func(t *testing.T) {
		e := newEnv(t)
		e.m.add(1, "katago", "running")
		e.m.add(2, "katago", "stopped")
		e.m.add(3, "other", "running")
		e.m.add(4, "katago", "running")
		if err := e.app.stopAllLabeled(bg); err != nil {
			t.Fatal(err)
		}
		e.assertAllStopped()
		if s := e.m.state(3); s != "running/running" {
			t.Errorf("別の label に触っています: %s", s)
		}
		for _, mu := range e.m.mutations() {
			if mu != `PUT /api/v0/instances/1/ {"state":"stopped"}` && mu != `PUT /api/v0/instances/4/ {"state":"stopped"}` {
				t.Errorf("想定外の要求: %s", mu)
			}
		}
	})
	t.Run("never stops then destroyed", func(t *testing.T) {
		e := newEnv(t)
		e.m.add(1, "katago", "running")
		e.m.stopNever = true
		if err := e.app.stopAllLabeled(bg); err != nil {
			t.Fatal(err)
		}
		e.assertAllDestroyed()
		e.wantOutput("破棄します")
	})
	t.Run("neither works, continues", func(t *testing.T) {
		e := newEnv(t)
		e.m.add(1, "katago", "running")
		e.m.add(2, "katago", "running")
		e.m.stopNever = true
		e.m.destroyNever[1] = true
		if err := e.app.stopAllLabeled(bg); err != nil {
			t.Fatal(err)
		}
		if s := e.m.state(2); s != "gone" {
			t.Errorf("2台目が残っています: %s", s)
		}
		e.wantOutput("インスタンス 1 の破棄をまだ確認できません")
	})
	t.Run("list retried", func(t *testing.T) {
		e := newEnv(t)
		e.m.add(1, "katago", "running")
		e.m.listFail = 4
		if err := e.app.stopAllLabeled(bg); err != nil {
			t.Fatal(err)
		}
		e.assertAllStopped()
	})
	t.Run("list down", func(t *testing.T) {
		e := newEnv(t)
		e.m.add(1, "katago", "running")
		e.m.listDown = true
		if e.app.stopAllLabeled(bg) == nil {
			t.Error("エラーになりません")
		}
	})
}

func TestDestroyAllLabeled(t *testing.T) {
	t.Run("continues after failure", func(t *testing.T) {
		e := newEnv(t)
		e.m.add(1, "katago", "running")
		e.m.add(2, "katago", "stopped")
		e.m.add(3, "other", "running")
		e.m.destroyNever[1] = true
		if err := e.app.destroyAllLabeled(bg); err != nil {
			t.Fatal(err)
		}
		if e.m.state(2) != "gone" || e.m.state(3) != "running/running" {
			t.Errorf("2=%s 3=%s", e.m.state(2), e.m.state(3))
		}
		e.wantOutput("インスタンス 1 の破棄をまだ確認できません")
	})
	t.Run("list down", func(t *testing.T) {
		e := newEnv(t)
		e.m.listDown = true
		if e.app.destroyAllLabeled(bg) == nil {
			t.Error("エラーになりません")
		}
	})
}

// 避けるマシンは14日で期限切れ。時刻の無い行は常に避ける。
func TestBadMachines(t *testing.T) {
	e := newEnv(t)
	now := time.Unix(1_800_000_000, 0)
	day := int64(24 * 3600)
	body := ""
	for _, l := range []struct {
		id  string
		age int64
	}{{"1", 0}, {"2", 13 * day}, {"3", 14 * day}, {"4", 30 * day}, {"5", 14*day - 1}} {
		body += l.id + " " + formatUnix(now.Unix()-l.age) + "\n"
	}
	// 数値でない行は読み飛ばす。先頭に 0 が付いていても同じ ID として扱う。
	body += "6\n\nabc 1\nabc\n7 notatime\r\n008\n"
	e.writeFile(e.cfg.badMachinesPath(), body)
	got, err := e.app.loadBadMachines(now)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"1": true, "2": true, "5": true, "6": true, "7": true, "8": true}
	if len(got) != len(want) {
		t.Errorf("結果 = %v", got)
	}
	for id := range want {
		if !got[id] {
			t.Errorf("%s がありません: %v", id, got)
		}
	}

	_ = os.Remove(e.cfg.badMachinesPath())
	if got, err := e.app.loadBadMachines(now); err != nil || len(got) != 0 {
		t.Errorf("ファイルが無いときは空で成功のはず: %v, %v", got, err)
	}
	for _, id := range []string{"10", "11"} {
		if err := e.app.appendBadMachine(id, now); err != nil {
			t.Fatal(err)
		}
	}
	got, _ = e.app.loadBadMachines(now.Add(time.Hour))
	if !got["10"] || !got["11"] || len(got) != 2 {
		t.Errorf("追記の結果 = %v", got)
	}
	if got, _ := e.app.loadBadMachines(now.Add(badMachineTTL)); len(got) != 0 {
		t.Error("期限切れが残っています")
	}

	// 記録があるのに読めないときは、エラーにする(空として扱うと、避けるはずのマシンを借りてしまう)。
	_ = os.Remove(e.cfg.badMachinesPath())
	if err := os.Mkdir(e.cfg.badMachinesPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.loadBadMachines(now); err == nil {
		t.Error("読めない記録を空として扱っています")
	}
	if err := e.app.appendBadMachine("12", now); err == nil {
		t.Error("書けないのに成功と返しています")
	}
}

// 表示用の一覧取得(peek)は、結果が不明な借りる要求の記録を消さない。list は消す。
func TestPeekKeepsPendingRecord(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	if err := e.app.markPending("1", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.peek(context.Background(), 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, pending := e.app.pendingLeft(time.Now()); !pending {
		t.Error("peek が記録を消しました")
	}
	if _, err := e.app.list(context.Background(), 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, pending := e.app.pendingLeft(time.Now()); pending {
		t.Error("list が記録を解消していません")
	}
}

// 状態の表示(status)は、結果が不明な借りる要求の記録を消さない。
// (遅れて返った古い一覧で、別の処理が書いた新しい記録を消さないため)
func TestStatusKeepsPendingRecord(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	if err := e.app.markPending("1", time.Now()); err != nil {
		t.Fatal(err)
	}
	wantRC(t, e.app.status(context.Background()), 0)
	if _, pending := e.app.pendingLeft(time.Now()); !pending {
		t.Error("status が記録を消しました")
	}
	// KataGo 用が一覧に見えているので、「結果を確認できていません」とは言わない
	if strings.Contains(e.out.String(), "確認できていません") {
		t.Errorf("一覧に見えているのに未確認と表示しています:\n%s", e.out.String())
	}
}
