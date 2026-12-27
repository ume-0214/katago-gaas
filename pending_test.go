package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func (e *env) pendingExists() bool {
	_, err := os.Stat(e.cfg.pendingPath())
	return err == nil
}

// 借りる要求が通ったのに応答を受け取れず、一覧にもなかなか現れない場合。
// その事実が次の操作に引き継がれ、「課金なし」と言い切らず、重ねて借りないことを確かめる。
func TestUnknownCreateIsRememberedAcrossRuns(t *testing.T) {
	e := newEnv(t)
	e.cfg.PendingTTL = time.Hour
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	// 借りられているが、応答は 500。一覧には当分現れない。
	e.m.createFn = func(int) createReply { return createReply{kind: "500", appear: true, hidden: 100000} }
	e.m.onRequest = func(kind string, _ int) {
		if kind == "create" {
			cancel() // 応答待ちの間に中断
		}
	}
	wantRC(t, e.app.start(ctx), 130)
	e.wantCreates(rankedOfferIDs[0])
	if !e.pendingExists() {
		t.Fatal("結果が不明な要求の記録が残っていません")
	}
	e.wantOutput("結果を確認できていません")
	e.noOutput("課金は発生していません")
	e.m.onRequest = nil

	// 停止・破棄: 一覧は空でも、成功(課金なし)とは報告しない。
	e.out.Reset()
	wantRC(t, e.app.stop(bg, stopOpts{}), 1)
	e.wantOutput("結果を確認できていません")
	e.noOutput("課金は発生していません")
	e.noOutput("停止を確認しました")
	e.out.Reset()
	wantRC(t, e.app.destroy(bg, stopOpts{}), 1)
	e.noOutput("課金は発生していません")
	e.noOutput("破棄を確認しました")
	e.out.Reset()
	wantRC(t, e.app.status(bg), 0)
	e.noOutput("課金は発生していません")

	// 次の起動: 重ねて借りない。
	e.out.Reset()
	wantRC(t, e.app.start(bg), 1)
	e.wantCreates(rankedOfferIDs[0])
	e.wantOutput("新しく借りる操作はできません")

	// 遅れて一覧に現れた。停止がそれを見つけて止め、記録を解消する。
	e.m.update(func() {
		for _, i := range e.m.insts {
			i.hidden = 0
		}
	})
	e.out.Reset()
	wantRC(t, e.app.stop(bg, stopOpts{}), 0)
	e.wantOutput("停止を確認しました")
	e.assertAllStopped()
	if e.pendingExists() {
		t.Error("一覧に現れて停止できたのに、記録が残っています")
	}
}

// 解析セッションでも同じ: 結果が不明なまま終わるときは、正常終了にも「課金なし」にもしない。
func TestSessionUnknownCreateNotReportedClean(t *testing.T) {
	e := newEnv(t)
	e.cfg.PendingTTL = time.Hour
	e.m.createFn = func(int) createReply { return createReply{kind: "drop", appear: true, hidden: 100000} }
	if rc := e.app.session(bg); rc == 0 || rc == 3 {
		t.Errorf("終了コード = %d(異常終了のはず)", rc)
	}
	e.wantCreates(rankedOfferIDs[0])
	e.noOutput("課金は発生していません")
	e.noOutput("破棄を確認しました")
	if !e.pendingExists() {
		t.Error("結果が不明な要求の記録が残っていません")
	}
}

// 記録は、借りられた・断られた・一覧に現れた、のどれかで解消する。
func TestPendingClearedWhenResolved(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		e := newEnv(t)
		wantRC(t, e.app.start(bg), 0)
		if e.pendingExists() {
			t.Error("借りられたのに記録が残っています")
		}
	})
	t.Run("all refused", func(t *testing.T) {
		e := newEnv(t)
		e.m.createFn = func(int) createReply { return createReply{kind: "refused"} }
		wantRC(t, e.app.start(bg), 1)
		if e.pendingExists() {
			t.Error("断られたのに記録が残っています")
		}
	})
	t.Run("appears", func(t *testing.T) {
		e := newEnv(t)
		e.m.createFn = func(int) createReply { return createReply{kind: "500", appear: true, hidden: 2} }
		wantRC(t, e.app.start(bg), 0)
		if e.pendingExists() {
			t.Error("一覧に現れたのに記録が残っています")
		}
	})
}

// 記録の有効期間。期限を過ぎたら無効になり、新しく借りられる。読めない記録は未解決として扱う。
func TestPendingExpiry(t *testing.T) {
	e := newEnv(t)
	e.cfg.PendingTTL = 10 * time.Minute
	now := time.Now()
	if _, ok := e.app.pendingLeft(now); ok {
		t.Fatal("記録が無いのに未解決")
	}
	if err := e.app.markPending("123", now.Add(-9*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if left, ok := e.app.pendingLeft(now); !ok || left <= 0 || left > time.Minute+time.Second {
		t.Errorf("9分前の記録: left=%v ok=%v", left, ok)
	}
	wantRC(t, e.app.start(bg), 1)
	e.wantCreates()

	if err := e.app.markPending("123", now.Add(-11*time.Minute)); err != nil {
		t.Fatal(err)
	}
	// 期限切れの記録は無効として扱う。確かめるだけでは記録を変更しない(表示のためにも呼ばれるので)。
	if _, ok := e.app.pendingLeft(now); ok || !e.pendingExists() {
		t.Error("期限切れの記録が有効のまま、または確かめただけで消えました")
	}
	wantRC(t, e.app.start(bg), 0)

	// 中身を読めない記録(フォルダーになっている)は、更新時刻から数える。新しければ未解決。
	e2 := newEnv(t)
	e2.cfg.PendingTTL = 10 * time.Minute
	if err := os.Mkdir(e2.cfg.pendingPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e2.cfg.pendingPath()+"/x", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := e2.app.pendingLeft(time.Now()); !ok {
		t.Error("読めない記録を「記録なし」として扱っています")
	}
	wantRC(t, e2.app.start(bg), 1)
	e2.wantCreates()
	e2.wantOutput("新しく借りる操作はできません")
}

// 記録を書けないときは、借りる要求を出さない。
func TestStartRefusesWhenPendingUnwritable(t *testing.T) {
	e := newEnv(t)
	// 検索の時点(未解決の確認は済んでいる)で、記録の場所を書けなくする。
	e.m.onRequest = func(kind string, _ int) {
		if kind == "search" {
			_ = os.MkdirAll(e.cfg.pendingPath()+"/x", 0o700)
		}
	}
	wantRC(t, e.app.start(bg), 1)
	e.wantCreates()
	e.wantOutput("記録を書き込めないため、借りる操作を中止します")
}

// 記録を消せなくても、KataGo 用が一覧に見えて停止済みなら、停止は成功として扱う(破棄に進ませない)。
func TestStopSucceedsWhenPendingCannotBeRemoved(t *testing.T) {
	e := newEnv(t)
	e.cfg.PendingTTL = time.Hour
	e.m.add(1, "katago", "running")
	if err := os.MkdirAll(e.cfg.pendingPath()+"/x", 0o700); err != nil {
		t.Fatal(err)
	}
	wantRC(t, e.app.stop(bg, stopOpts{}), 0)
	e.wantOutput("停止を確認しました")
	e.assertAllStopped()
	if e.m.deletes != 0 {
		t.Error("停止できたのに破棄を要求しています")
	}
}

// 避けるマシンの記録が読めないときは、借りない。
func TestStartRefusesWhenBadMachinesUnreadable(t *testing.T) {
	e := newEnv(t)
	if err := os.Mkdir(e.cfg.badMachinesPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	wantRC(t, e.app.start(bg), 1)
	e.wantCreates()
	e.wantOutput("避けるマシンの記録を読めません")
}

// stop / destroy からの中止の合図は、固まった ssh の最中でもすぐ効く。
func TestCancelFlagInterruptsHangingSSH(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	e.writeFile(e.dir+"/hang_setup", "")
	go func() {
		for i := 0; i < 500; i++ {
			if strings.Contains(e.readFile(e.dir+"/ssh_calls"), "setup") {
				e.touchCancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	begin := time.Now()
	wantRC(t, e.app.start(bg), 1)
	if d := time.Since(begin); d > 15*time.Second {
		t.Errorf("中止の合図から戻るまでに %v かかりました", d)
	}
	e.wantOutput("停止が要求されました")
	e.assertAllStopped()
}

// KataGo が応答した後で接続が異常終了した場合は、準備失敗として扱う。
func TestGTPExitCodeMatters(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "running")
	e.failSSH("gtpexit", "")
	wantRC(t, e.app.start(bg), 1)
	e.wantOutput("KataGo が応答しませんでした")
}

// 借りる要求の応答の記録には、成否に関わる項目だけを残す(鍵は残さない)。
func TestSummarizeReply(t *testing.T) {
	s := summarizeReply(200, []byte(`{"success": true, "new_contract": 42, "instance_api_key": "SECRETVALUE"}`))
	if strings.Contains(s, "SECRETVALUE") || !strings.Contains(s, "new_contract=42") || !strings.Contains(s, "HTTP 200") {
		t.Errorf("要約 = %q", s)
	}
	// 途中で切れた本文は、中身を写さない。
	s = summarizeReply(200, []byte(`{"success": true, "instance_api_key": "SECRETVAL`))
	if strings.Contains(s, "SECRETVAL") || !strings.Contains(s, "読めません") {
		t.Errorf("要約 = %q", s)
	}
	s = summarizeReply(400, readTestdata(t, "create_refused_no_such_ask.json"))
	if !strings.Contains(s, "no_such_ask") {
		t.Errorf("要約 = %q", s)
	}
}
