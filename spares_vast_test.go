package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

// vast.ai で再開を断られたときの動きと、停止中のインスタンスを複数持つ動き方(USE_SPARES)の確認。
// vast.ai は、GPU が他の利用者に使われていると、起動の要求を HTTP 200 の「順番待ちにした」という応答で断る。
// 断られた要求は順番待ちとして残り、GPU が空くとひとりでに起動するので、断られたインスタンスは残さない。

const vastGPU4090 = "RTX 4090"

// newVastSpareEnv は、USE_SPARES を有効にした vast.ai の実行環境(選んでいる GPU は RTX 3090)。
func newVastSpareEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.cfg.Spares = true
	return e
}

// addGPU は、GPU の種類を指定して KataGo 用のインスタンスを足す。
func (e *env) addGPU(id int64, gpu, state string) *mockInst {
	i := e.m.add(id, "katago", state)
	i.gpu = gpu
	return i
}

// touched は、インスタンス id に出した、状態を変える要求。
func (e *env) touched(id int64) []string {
	var out []string
	for _, mu := range e.m.mutations() {
		if strings.Contains(mu, "/instances/"+strconv.FormatInt(id, 10)+"/") {
			out = append(out, mu)
		}
	}
	return out
}

// wantNoQueued は、起動の要求が順番待ちとして残ったインスタンスが、1台も残っていないことを確かめる。
func (e *env) wantNoQueued() {
	e.t.Helper()
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	for id, i := range e.m.insts {
		if i.queued {
			e.t.Errorf("起動の要求が順番待ちのまま、インスタンス %d が残っています", id)
		}
	}
}

// shows は、インスタンス id の状態を 1 台だけ問い合わせた回数(起動するのを待つときに使う)。
func (e *env) shows(id int64) int {
	n := 0
	for _, r := range e.m.requests() {
		if r.Method == "GET" && r.Path == "/api/v0/instances/"+strconv.FormatInt(id, 10)+"/" {
			n++
		}
	}
	return n
}

// --- 応答の見分け方 ---

func TestStartQueuedReply(t *testing.T) {
	for body, want := range map[string]bool{
		string(readTestdata(t, "start_resources_unavailable.json")): true,
		`{"success": false, "error": "resources_unavailable"}`:      true,
		`{"success": true, "error": "resources_unavailable"}`:       false,
		`{"success": false, "error": "invalid_args"}`:               false,
		`{"success": false}`:                 false,
		`{"error": "resources_unavailable"}`: false,
		`{"success": true}`:                  false,
		`resources_unavailable`:              false,
		``:                                   false,
	} {
		if got := startQueued([]byte(body)); got != want {
			t.Errorf("startQueued(%q) = %v, want %v", body, got, want)
		}
	}
}

func TestAPISetStateRefused(t *testing.T) {
	queued := string(readTestdata(t, "start_resources_unavailable.json"))
	a, _ := newScriptedAPI(t, scripted{200, queued})
	err := a.SetState(context.Background(), 5*time.Second, "7", "running")
	if !errors.Is(err, errStartRefused) {
		t.Errorf("起動を断られたときのエラー = %v", err)
	}
	// 停止の要求への応答としては、ふつうの失敗として扱う(断られた起動ではない)。
	a, _ = newScriptedAPI(t, scripted{200, queued})
	err = a.SetState(context.Background(), 5*time.Second, "7", "stopped")
	if err == nil || errors.Is(err, errStartRefused) {
		t.Errorf("停止の要求のエラー = %v", err)
	}
	// ほかの失敗は、断られたとは見なさない(要求が通っていることがあるので、起動するかどうかを待って確かめる)。
	a, _ = newScriptedAPI(t, scripted{200, `{"success": false, "error": "invalid_args"}`})
	err = a.SetState(context.Background(), 5*time.Second, "7", "running")
	if err == nil || errors.Is(err, errStartRefused) {
		t.Errorf("ほかの失敗のエラー = %v", err)
	}
}

// --- 予備を使わない場合: 断られたら、待たずに破棄して借り直す ---

func TestStartResumeRefusedRentsAtOnce(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped").refuse = true
	wantRC(t, e.app.start(bg), 0)
	e.wantState(1, "gone")
	e.wantState(firstNewID, "running/running")
	e.wantCreates(rankedOfferIDs[0])
	e.wantOutput("再開できませんでした")
	e.noOutput("応答:") // vast.ai では、断ってきた応答を表示しない
	e.wantNoQueued()
	// 断られたインスタンスが起動するのを待たない。
	if n := e.shows(1); n != 0 {
		t.Errorf("断られたインスタンスの状態を %d 回問い合わせています(待たずに借り直すはず)", n)
	}
	if calls := e.sshCalls(); strings.Contains(calls, " 19001\n") {
		t.Errorf("断られたインスタンスに SSH でつなごうとしています: %q", calls)
	}
	if got := e.touched(1); len(got) != 2 || !strings.HasPrefix(got[0], "PUT ") || !strings.HasPrefix(got[1], "DELETE ") {
		t.Errorf("断られたインスタンスへの要求 = %v, want 起動の要求と破棄だけ", got)
	}
}

// 破棄を確認できなければ、新しくは借りない。後始末でも、停止ではなく破棄を試みる。
func TestStartResumeRefusedCannotDestroy(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped").refuse = true
	e.m.destroyNever[1] = true
	wantRC(t, e.app.start(bg), 1)
	e.wantCreates()
	e.wantOutput("破棄を確認できませんでした")
	e.wantOutput("後からひとりでに起動することがあるので破棄します")
	e.noOutput("停止を確認しました")
	for _, mu := range e.touched(1) {
		if strings.Contains(mu, `"stopped"`) {
			t.Errorf("停止を要求しています(破棄するはず): %s", mu)
		}
	}
}

// 断られた直後に中止されても、順番待ちの残ったインスタンスを残さない。
func TestStartResumeRefusedThenCancelled(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped").refuse = true
	e.m.onRequest = func(kind string, _ int) {
		if kind == "running" {
			e.touchCancel()
		}
	}
	wantRC(t, e.app.start(bg), 1)
	e.wantState(1, "gone")
	e.wantCreates()
	e.wantNoQueued()
	e.wantOutput("後からひとりでに起動することがあるので破棄します")
}

// 起動の要求を送っている最中に中止されても、応答を受け取って、断られたインスタンスを破棄する。
func TestStartResumeRefusedWhileCancelling(t *testing.T) {
	for _, spares := range []bool{false, true} {
		name := "予備を使わない"
		if spares {
			name = "予備を使う"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.cfg.Spares = spares
			e.addGPU(1, "RTX 3090", "stopped").refuse = true
			if spares {
				e.addGPU(2, vastGPU4090, "stopped")
			}
			ctx, cancel := context.WithCancel(bg)
			defer cancel()
			e.m.onRequest = func(kind string, _ int) {
				if kind == "running" {
					cancel() // 応答が届く前に中止される
				}
			}
			wantRC(t, e.app.start(ctx), 130)
			e.wantState(1, "gone")
			e.wantNoQueued()
			e.wantCreates()
			if spares {
				e.wantState(2, "exited/stopped")
				if got := e.touched(2); len(got) != 0 {
					t.Errorf("ほかのインスタンスに要求が出ています: %v", got)
				}
			}
		})
	}
}

// 予備を使わない場合は、ホスト鍵を接続先で覚える(これまでどおり)。
func TestVastSSHConfWithoutSpares(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	wantRC(t, e.app.start(bg), 0)
	if conf := e.readFile(e.cfg.SSHConf); strings.Contains(conf, "HostKeyAlias") {
		t.Errorf("SSH 設定に HostKeyAlias があります:\n%s", conf)
	}
}

// --- 予備を使う場合 ---

// 選んでいる GPU のインスタンスを再開できれば、ほかには触らない。ホスト鍵は台ごとに覚える。
func TestVastSparesResumeSelected(t *testing.T) {
	e := newVastSpareEnv(t)
	e.addGPU(1, "RTX 3090", "stopped")
	e.addGPU(2, vastGPU4090, "stopped")
	wantRC(t, e.app.start(bg), 0)
	e.wantState(1, "running/running")
	e.wantState(2, "exited/stopped")
	e.wantCreates()
	if got := e.touched(2); len(got) != 0 {
		t.Errorf("ほかのインスタンスに要求が出ています: %v", got)
	}
	if conf := e.readFile(e.cfg.SSHConf); !strings.Contains(conf, "  HostKeyAlias katago-gaas-1\n") {
		t.Errorf("SSH 設定に HostKeyAlias がありません:\n%s", conf)
	}
}

// 選んでいる GPU の再開を断られたら、そのインスタンスは破棄して、ほかの停止中のインスタンスを再開する。
func TestVastSparesRefusedIsDestroyedAndOtherResumed(t *testing.T) {
	e := newVastSpareEnv(t)
	e.addGPU(1, "RTX 3090", "stopped").refuse = true
	e.addGPU(2, vastGPU4090, "stopped")
	wantRC(t, e.app.start(bg), 0)
	e.wantState(1, "gone")
	e.wantState(2, "running/running")
	e.wantCreates()
	e.wantNoQueued()
	e.wantOutput("断られた再開が後からひとりでに始まるので、このインスタンスは破棄します")
	e.wantOutput("準備完了(再開): RTX 4090")
	e.noOutput("停止中のまま残します")
	if n := e.shows(1); n != 0 {
		t.Errorf("断られたインスタンスの状態を %d 回問い合わせています", n)
	}
	if got := e.app.active(); got != "2" {
		t.Errorf("activeID = %q", got)
	}
}

// どれも断られたら、どれも破棄して新しく借りる。
func TestVastSparesAllRefusedRentsNew(t *testing.T) {
	e := newVastSpareEnv(t)
	e.addGPU(1, "RTX 3090", "stopped").refuse = true
	e.addGPU(2, vastGPU4090, "stopped").refuse = true
	wantRC(t, e.app.start(bg), 0)
	e.wantState(1, "gone")
	e.wantState(2, "gone")
	e.wantState(firstNewID, "running/running")
	e.wantCreates(rankedOfferIDs[0])
	e.wantNoQueued()
	if n := e.m.instanceCount(); n != 1 {
		t.Errorf("インスタンスが %d 台あります", n)
	}
}

// 断られたインスタンスの破棄を確認できなければ、ほかのインスタンスは起動しない
// (順番待ちの残ったものがひとりでに起動して、2 台が同時に動くのを避ける)。
func TestVastSparesRefusedCannotDestroy(t *testing.T) {
	e := newVastSpareEnv(t)
	e.addGPU(1, "RTX 3090", "stopped").refuse = true
	e.addGPU(2, vastGPU4090, "stopped")
	e.m.destroyNever[1] = true
	wantRC(t, e.app.start(bg), 1)
	e.wantState(2, "exited/stopped")
	e.wantCreates()
	e.wantOutput("破棄を確認できませんでした")
	if got := e.touched(2); len(got) != 0 {
		t.Errorf("ほかのインスタンスに要求が出ています: %v", got)
	}
}

// 選んでいる GPU のインスタンスが無ければ、ほかの停止中のインスタンスを残して新しく借りる。
// 残すインスタンスのホスト鍵は消さない。
func TestVastSparesRentKeepsOthers(t *testing.T) {
	e := newVastSpareEnv(t)
	e.addGPU(2, vastGPU4090, "stopped")
	e.writeFile(e.cfg.KnownHosts, "katago-gaas-2 ssh-ed25519 K2\nkatago-gaas-9 ssh-ed25519 K9\n")
	wantRC(t, e.app.start(bg), 0)
	e.wantState(2, "exited/stopped")
	e.wantState(firstNewID, "running/running")
	e.wantCreates(rankedOfferIDs[0])
	if got := e.touched(2); len(got) != 0 {
		t.Errorf("残すインスタンスに要求が出ています: %v", got)
	}
	if got, want := e.readFile(e.cfg.KnownHosts), "katago-gaas-2 ssh-ed25519 K2\n"; got != want {
		t.Errorf("ホスト鍵の記録 = %q, want %q", got, want)
	}
	if conf := e.readFile(e.cfg.SSHConf); !strings.Contains(conf, "  HostKeyAlias katago-gaas-"+strconv.Itoa(firstNewID)+"\n") {
		t.Errorf("SSH 設定に HostKeyAlias がありません:\n%s", conf)
	}
	e.wantOutput("停止中のインスタンス 1 台は、次回のために残しています")
}

// 動いているものがあれば、GPU の種類が違っても、そのまま使う。
func TestVastSparesRunningIsUsed(t *testing.T) {
	e := newVastSpareEnv(t)
	e.addGPU(1, "RTX 3090", "stopped")
	e.addGPU(2, vastGPU4090, "running")
	wantRC(t, e.app.start(bg), 0)
	e.wantState(1, "exited/stopped")
	e.wantState(2, "running/running")
	e.wantNoMutations()
	e.wantOutput("動作中のインスタンス 2")
}

// 解析セッションの終わりには、動かした 1 台だけを止める。停止中の予備は残す。
func TestVastSparesSession(t *testing.T) {
	e := newVastSpareEnv(t)
	e.addGPU(1, "RTX 3090", "stopped").refuse = true
	e.addGPU(2, vastGPU4090, "stopped")
	e.addGPU(3, "RTX 5090", "stopped")
	wantRC(t, e.app.session(bg), 0)
	e.wantState(1, "gone")
	e.wantState(2, "exited/stopped")
	e.wantState(3, "exited/stopped")
	e.wantNoQueued()
	e.assertAllStopped()
	if got := e.touched(3); len(got) != 0 {
		t.Errorf("使わなかった予備に要求が出ています: %v", got)
	}
}
