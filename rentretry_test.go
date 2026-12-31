package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// 空きが無くて借りられなかったときの探し直しと、再開を断られたときの応答の扱いの確認。

// catalogs は、候補を探した回数。
func (e *rpEnv) catalogs() int { return e.rp.count("GET", "/v2/catalog/gpus") }

// 借りる要求を「空きが無い」と断られたら、少し待って探し直す。次に借りられたら、そのまま準備する。
func TestRentRetryAfterRefusal(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.createRefuse = 1
	wantRC(t, e.app.start(bg), 0)
	e.wantCreateCount(2)
	if n := e.catalogs(); n != 2 {
		t.Errorf("候補を %d 回探しています, want 2", n)
	}
	e.wantOutput("There are no longer any instances available")
	e.wantOutput("5 秒待って、もう一度探します(1/3 回目)")
	e.noOutput("(2/3 回目)")
	e.noOutput("どの候補でも準備できませんでした") // 探し直すときは、あきらめたときの案内を出さない
	e.wantOutput("準備完了: RTX 4090")
	e.wantPod(rpFirstNew, "RUNNING")
	if e.rp.podCount() != 1 {
		t.Errorf("Pod の数 = %d, want 1", e.rp.podCount())
	}
	e.noPending()
	e.noVastOnly()
}

// 断られ続けたら、決めた回数で打ち切る。何も借りていない。
func TestRentRetryGivesUp(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.force["create"] = scripted{400, string(readTestdata(t, "runpod_error_no_instances.json"))}
	wantRC(t, e.app.start(bg), 1)
	want := 1 + svcRunPod.RentRetries
	e.wantCreateCount(want)
	if n := e.catalogs(); n != want {
		t.Errorf("候補を %d 回探しています, want %d", n, want)
	}
	e.wantOutput(fmt.Sprintf("(%d/%d 回目)", svcRunPod.RentRetries, svcRunPod.RentRetries))
	e.noOutput(fmt.Sprintf("(%d/%d 回目)", svcRunPod.RentRetries+1, svcRunPod.RentRetries))
	if n := strings.Count(e.out.String(), "どの候補でも準備できませんでした"); n != 1 {
		t.Errorf("あきらめたときの案内が %d 回出ています, want 1", n)
	}
	if e.rp.podCount() != 0 {
		t.Errorf("Pod が残っています: %d", e.rp.podCount())
	}
	e.noPending()
	e.noVastOnly()
}

// 候補を探したときに「空きが無い」と案内されたときも、探し直す(空きの案内は短い間隔で変わる)。
func TestRentRetryAfterNoAvailability(t *testing.T) {
	e := newRunPodEnv(t)
	searches := 0
	e.rp.catalogEdit = func(gpus map[string]map[string]any) {
		if searches++; searches == 1 {
			gpus["RTX 4090"]["availability"] = "NONE"
		}
	}
	wantRC(t, e.app.start(bg), 0)
	e.wantCreateCount(1)
	if n := e.catalogs(); n != 2 {
		t.Errorf("候補を %d 回探しています, want 2", n)
	}
	e.wantOutput("RTX 4090 は、いま RunPod の Secure Cloud に空きがありません")
	e.wantOutput("5 秒待って、もう一度探します(1/3 回目)")
	e.noOutput("条件に合う GPU が見つかりませんでした")
	e.wantPod(rpFirstNew, "RUNNING")
	e.noPending()
}

// 空きが無い以外の理由で借りられなかったときは、探し直さない(待っても結果が変わらない)。
func TestRentRetryOnlyWhenSoldOut(t *testing.T) {
	for _, st := range []int{403, 422} {
		t.Run(fmt.Sprintf("HTTP %d", st), func(t *testing.T) {
			e := newRunPodEnv(t)
			e.rp.force["create"] = scripted{st, string(rpErrorBody(t, st))}
			wantRC(t, e.app.start(bg), 1)
			e.wantCreateCount(1)
			e.noOutput("もう一度探します")
			e.wantOutput("どの候補でも準備できませんでした")
			e.noPending()
		})
	}
	t.Run("公開鍵を読めない", func(t *testing.T) {
		e := newRunPodEnv(t)
		if err := os.Remove(e.cfg.KeyFile + ".pub"); err != nil {
			t.Fatal(err)
		}
		if rc := e.app.start(bg); rc == 0 {
			t.Errorf("終了コード = %d", rc)
		}
		e.wantCreateCount(0)
		e.noOutput("もう一度探します")
	})
	t.Run("料金が上限を超えている", func(t *testing.T) {
		e := newRunPodEnv(t)
		e.cfg.MaxPrice = "0.10"
		wantRC(t, e.app.start(bg), 1)
		e.wantCreateCount(0)
		if n := e.catalogs(); n != 1 {
			t.Errorf("候補を %d 回探しています, want 1", n)
		}
		e.noOutput("もう一度探します")
		e.wantOutput("条件に合う GPU が見つかりませんでした")
	})
	t.Run("空きが無く、料金も上限を超えている", func(t *testing.T) {
		e := newRunPodEnv(t)
		e.cfg.MaxPrice = "0.10"
		e.rp.catalogEdit = func(gpus map[string]map[string]any) { gpus["RTX 4090"]["availability"] = "NONE" }
		wantRC(t, e.app.start(bg), 1)
		if n := e.catalogs(); n != 1 {
			t.Errorf("候補を %d 回探しています, want 1", n)
		}
		e.noOutput("もう一度探します")
	})
}

// 探し直したときに候補が見つからなくても、回数が残っていれば続ける(断られた直後は、空きが無いと案内されることがある)。
func TestRentRetryThroughNoOffers(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.createRefuse = 1
	searches := 0
	e.rp.catalogEdit = func(gpus map[string]map[string]any) {
		searches++
		if searches == 2 {
			gpus["RTX 4090"]["availability"] = "NONE"
		}
	}
	wantRC(t, e.app.start(bg), 0)
	e.wantCreateCount(2)
	if n := e.catalogs(); n != 3 {
		t.Errorf("候補を %d 回探しています, want 3", n)
	}
	e.wantOutput("RTX 4090 は、いま RunPod の Secure Cloud に空きがありません")
	e.wantOutput("(2/3 回目)")
	e.noOutput("(3/3 回目)")
	e.wantPod(rpFirstNew, "RUNNING")
	e.noPending()
}

// 探し直しを待っている間に中止されたら、すぐにやめる。
func TestRentRetryCancelled(t *testing.T) {
	t.Run("待っている間", func(t *testing.T) {
		e := newRunPodEnv(t)
		e.cfg.WaitScale = 1 // 5 秒をそのまま待つ
		e.rp.force["create"] = scripted{400, string(readTestdata(t, "runpod_error_no_instances.json"))}
		ctx, cancel := context.WithCancel(bg)
		defer cancel()
		time.AfterFunc(500*time.Millisecond, cancel)
		begin := time.Now()
		if rc := e.app.start(ctx); rc == 0 {
			t.Errorf("終了コード = %d", rc)
		}
		if d := time.Since(begin); d > 4*time.Second {
			t.Errorf("中止されてからも待っています: %v", d)
		}
		e.wantCreateCount(1)
		e.wantOutput("もう一度探します(1/3 回目)")
		e.noPending()
	})
	t.Run("断られた直後", func(t *testing.T) {
		e := newRunPodEnv(t)
		e.rp.createRefuse = 1
		ctx, cancel := context.WithCancel(bg)
		defer cancel()
		searches := 0
		e.rp.catalogEdit = func(map[string]map[string]any) {
			if searches++; searches > 1 {
				t.Error("中止された後に、候補を探しています")
			}
		}
		e.rp.onRefuse = cancel
		if rc := e.app.start(ctx); rc == 0 {
			t.Errorf("終了コード = %d", rc)
		}
		e.wantCreateCount(1)
		e.noOutput("もう一度探します")
		e.noPending()
	})
}

// 停止中のインスタンスを複数持つ設定でも、ほかに試せるものが無ければ探し直す。
func TestRentRetryWithSpares(t *testing.T) {
	t.Run("停止中のインスタンスが無い", func(t *testing.T) {
		e := newSpareEnv(t)
		e.rp.createRefuse = 1
		wantRC(t, e.app.start(bg), 0)
		e.wantCreateCount(2)
		e.wantOneRunning(rpFirstNew)
	})
	t.Run("どれも再開を断られた後", func(t *testing.T) {
		e := newSpareEnv(t)
		e.rp.createRefuse = 1
		e.addPod("pod3", rpGPU3090, "EXITED").refuse = 400
		e.addPod("pod4", rpGPU4090, "EXITED").refuse = 400
		wantRC(t, e.app.start(bg), 0)
		e.wantCreateCount(2)
		e.wantOutput("もう一度探します(1/3 回目)")
		e.wantOneRunning(rpFirstNew)
		e.wantPod("pod3", "EXITED")
		e.wantPod("pod4", "gone") // 同じ GPU を新しく借りたので破棄する
	})
}

// 候補を複数試せるサービス(vast.ai)では、探し直さない。
func TestRentRetryOnlyWhereSet(t *testing.T) {
	if svcVast.RentRetries != 0 {
		t.Errorf("vast.ai の探し直しの回数 = %d, want 0", svcVast.RentRetries)
	}
	if svcRunPod.RentRetries != 3 {
		t.Errorf("RunPod の探し直しの回数 = %d, want 3", svcRunPod.RentRetries)
	}
	// どの候補でも断られたら、そこで終わる。
	e := newEnv(t)
	e.m.createFn = func(int) createReply { return createReply{kind: "refused"} }
	wantRC(t, e.app.start(bg), 1)
	e.wantCreates(rankedOfferIDs[0], rankedOfferIDs[1], rankedOfferIDs[2])
	e.noOutput("もう一度探します")
	e.wantOutput("どの候補でも準備できませんでした")
}

// 起動を断られたときのエラーは、errStartRefused に一致し、断ってきた応答を取り出せる。
func TestStartRefusalReply(t *testing.T) {
	var err error = &startRefusal{reply: "HTTP 400 detail=x"}
	if !errors.Is(err, errStartRefused) || errors.Is(err, errNoFunds) {
		t.Errorf("errors.Is が想定と違います: %v", err)
	}
	if got := refusalReply(fmt.Errorf("wrapped: %w", err)); got != "HTTP 400 detail=x" {
		t.Errorf("応答 = %q", got)
	}
	if got := refusalReply(errStartRefused); got != "" {
		t.Errorf("応答の無いエラーから %q を取り出しています", got)
	}
	if got := refusalReply(nil); got != "" {
		t.Errorf("nil から %q を取り出しています", got)
	}
	if want := errStartRefused.Error() + ": HTTP 400 detail=x"; err.Error() != want {
		t.Errorf("文言 = %q, want %q", err.Error(), want)
	}
}
