package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// 記録した検索結果を月額の見込み順に並べたときの、上位3件。
var (
	rankedOfferIDs   = []int64{36757258, 47375950, 67637928}
	rankedMachineIDs = []int64{108924, 143874, 152641}
)

const firstNewID = 90000001

func sameIDs(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (e *env) wantCreates(want ...int64) {
	e.t.Helper()
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	if !sameIDs(e.m.creates, want) {
		e.t.Errorf("借りる要求 = %v, want %v", e.m.creates, want)
	}
}

func (e *env) wantState(id int64, want string) {
	e.t.Helper()
	if got := e.m.state(id); got != want {
		e.t.Errorf("インスタンス %d の状態 = %s, want %s", id, got, want)
	}
}

func (e *env) wantNoMutations() {
	e.t.Helper()
	if mu := e.m.mutations(); len(mu) != 0 {
		e.t.Errorf("状態を変える要求が出ています: %v", mu)
	}
}

func (e *env) badMachines() map[string]bool {
	e.t.Helper()
	bad, err := e.app.loadBadMachines(time.Now())
	if err != nil {
		e.t.Fatal(err)
	}
	return bad
}

// --- 手元の確認と二重起動 ---

func TestStartLocalPrerequisites(t *testing.T) {
	cases := map[string]func(e *env){
		"no ssh":     func(e *env) { e.cfg.SSHExe = filepath.Join(e.dir, "nossh") },
		"no key":     func(e *env) { e.cfg.KeyFile = filepath.Join(e.dir, "nokey") },
		"key is dir": func(e *env) { e.cfg.KeyFile = e.dir },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			setup(e)
			wantRC(t, e.app.start(bg), 1)
			if rs := e.m.requests(); len(rs) != 0 {
				t.Errorf("API を呼んでいます: %v", rs)
			}
		})
	}
}

func TestStartLockBusy(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	lock := holdStartLock(e)
	defer lock.Unlock()
	wantRC(t, e.app.start(bg), 1)
	e.wantOutput("別の起動処理が進行中です")
	e.wantNoMutations()
}

func TestStartLockUnavailable(t *testing.T) {
	e := newEnv(t)
	if err := os.Mkdir(e.cfg.startLockPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	wantRC(t, e.app.start(bg), 1)
	e.wantNoMutations()
}

func TestStartListDown(t *testing.T) {
	e := newEnv(t)
	e.m.listDown = true
	wantRC(t, e.app.start(bg), 1)
	e.wantNoMutations()
	e.wantCreates()
}

// --- すでにあるインスタンス ---

func TestStartResume(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("準備完了(再開)")
	e.wantState(1, "running/running")
	e.wantCreates()
	if got := e.app.active(); got != "1" {
		t.Errorf("activeID = %q", got)
	}
	conf := e.readFile(e.cfg.SSHConf)
	for _, s := range []string{"Host katago-gaas\n", "HostName 203.0.113.38\n", "Port 19001\n", "IdentityFile " + e.cfg.KeyFile, "UserKnownHostsFile " + e.cfg.KnownHosts, "BatchMode yes"} {
		if !strings.Contains(conf, s) {
			t.Errorf("SSH 設定に %q がありません:\n%s", s, conf)
		}
	}
	if got := e.readFile(filepath.Join(e.dir, "setup_stdin")); got != remoteSetupScript {
		t.Error("準備スクリプトが標準入力に渡っていません")
	}
	if got := e.readFile(filepath.Join(e.dir, "gtp_stdin")); got != "name\nquit\n" {
		t.Errorf("GTP の入力 = %q", got)
	}
	// 印の無いインスタンスは、1回の確認の後に準備をすべて行い、最後に印を付ける。
	if got := e.sshCalls(); got != "quick 19001\nsetup 19001\ngtp 19001\nwatchdog 19001\nmark 19001\n" {
		t.Errorf("ssh の呼び出し = %q", got)
	}
}

// 再開しても running にならなければ、破棄して新しく借りる。
func TestStartResumeNeverRunsThenRents(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped").neverStart = true
	wantRC(t, e.app.start(bg), 0)
	e.wantState(1, "gone")
	e.wantState(firstNewID, "running/running")
	e.wantCreates(rankedOfferIDs[0])
	e.wantOutput("再開できませんでした")
}

func TestStartResumeSSHFailsThenRents(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	e.failSSH("connect", "19001")
	wantRC(t, e.app.start(bg), 0)
	e.wantState(1, "gone")
	e.wantCreates(rankedOfferIDs[0])
}

func TestStartResumeFailsAndCannotDestroy(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	e.failSSH("gtp", "")
	e.m.destroyNever[1] = true
	wantRC(t, e.app.start(bg), 1)
	e.wantCreates()
	e.wantOutput("破棄を確認できませんでした")
	e.assertNoStartedRunning() // 後始末で停止する
}

func TestStartReuseRunning(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "running")
	e.m.add(2, "other", "running")
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("動作中のインスタンス 1")
	e.wantNoMutations()
}

// 使い回しに失敗しても、この実行で動かしたものではないので変更しない。
func TestStartReuseRunningFails(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "running")
	e.failSSH("gtp", "")
	wantRC(t, e.app.start(bg), 1)
	e.wantNoMutations()
	e.wantCreates()
	e.assertNoStartedRunning()
}

func TestStartMultipleLabeled(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	e.m.add(2, "katago", "running")
	wantRC(t, e.app.start(bg), 1)
	e.wantOutput("複数あります")
	e.wantNoMutations()
	e.wantCreates()
}

func TestStartWaitsForStopping(t *testing.T) {
	e := newEnv(t)
	i := e.m.add(1, "katago", "running")
	i.intended, i.pending, i.countdown = "stopped", "stopped", 4
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("停止の途中")
	e.wantOutput("準備完了(再開)")
	e.wantCreates()
}

// 使えない状態で残っているものは破棄して借り直す。
func TestStartBrokenInstance(t *testing.T) {
	e := newEnv(t)
	i := e.m.add(1, "katago", "stopped")
	i.actual, i.intended = "offline", "running"
	wantRC(t, e.app.start(bg), 0)
	e.wantState(1, "gone")
	e.wantCreates(rankedOfferIDs[0])

	e = newEnv(t)
	i = e.m.add(1, "katago", "stopped")
	i.actual, i.intended = "offline", "running"
	e.m.destroyNever[1] = true
	wantRC(t, e.app.start(bg), 1)
	e.wantCreates()
}

// --- 中止と中断 ---

func TestStartCancelledBeforeTouchingExisting(t *testing.T) {
	for _, state := range []string{"stopped", "running", ""} {
		t.Run("flag state="+state, func(t *testing.T) {
			e := newEnv(t)
			if state != "" {
				e.m.add(1, "katago", state)
			}
			e.m.onRequest = func(kind string, n int) {
				if kind == "list" && n == 1 {
					e.touchCancel()
				}
			}
			wantRC(t, e.app.start(bg), 1)
			e.wantOutput("停止が要求されました")
			e.wantNoMutations()
			e.wantCreates()
		})
		t.Run("ctx state="+state, func(t *testing.T) {
			e := newEnv(t)
			if state != "" {
				e.m.add(1, "katago", state)
			}
			ctx, cancel := context.WithCancel(bg)
			defer cancel()
			e.m.onRequest = func(kind string, n int) {
				if kind == "list" && n == 1 {
					cancel()
				}
			}
			wantRC(t, e.app.start(ctx), 130)
			e.wantNoMutations()
			e.wantCreates()
		})
	}
}

// 再開の途中で中止・中断されたら、再開したインスタンスを停止する(破棄はしない)。
func TestStartCancelledDuringResume(t *testing.T) {
	for _, useCtx := range []bool{false, true} {
		for _, at := range []string{"running", "show"} {
			name := at + " flag"
			if useCtx {
				name = at + " ctx"
			}
			t.Run(name, func(t *testing.T) {
				e := newEnv(t)
				e.m.add(1, "katago", "stopped").neverStart = at == "show"
				ctx, cancel := context.WithCancel(bg)
				defer cancel()
				e.m.onRequest = func(kind string, _ int) {
					if kind != at {
						return
					}
					if useCtx {
						cancel()
					} else {
						e.touchCancel()
					}
				}
				rc := e.app.start(ctx)
				if useCtx {
					wantRC(t, rc, 130)
				} else {
					wantRC(t, rc, 1)
				}
				e.assertNoStartedRunning()
				e.wantState(1, "exited/stopped")
				e.wantCreates()
				e.wantOutput("再開したインスタンス 1 を停止します")
			})
		}
	}
}

func TestStartCancelledDuringResumeStopFails(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	e.m.stopNever = true
	e.m.onRequest = func(kind string, _ int) {
		if kind == "running" {
			e.touchCancel()
		}
	}
	wantRC(t, e.app.start(bg), 1)
	e.assertNoStartedRunning()
	e.wantState(1, "gone")
	e.wantOutput("停止を確認できなかったため、破棄しました")
}

func TestStartCleanupCannotStopOrDestroy(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped")
	e.m.stopNever = true
	e.m.destroyNever[1] = true
	e.m.onRequest = func(kind string, _ int) {
		if kind == "running" {
			e.touchCancel()
		}
	}
	wantRC(t, e.app.start(bg), 1)
	e.wantOutput("停止も破棄も確認できませんでした")
}

func TestStartCancelledDuringBoot(t *testing.T) {
	for _, useCtx := range []bool{false, true} {
		for _, at := range []string{"create", "show"} {
			name := at + " flag"
			if useCtx {
				name = at + " ctx"
			}
			t.Run(name, func(t *testing.T) {
				e := newEnv(t)
				e.m.startAfter = 1000000
				ctx, cancel := context.WithCancel(bg)
				defer cancel()
				e.m.onRequest = func(kind string, _ int) {
					if kind != at {
						return
					}
					if useCtx {
						cancel()
					} else {
						e.touchCancel()
					}
				}
				rc := e.app.start(ctx)
				if useCtx {
					wantRC(t, rc, 130)
				} else {
					wantRC(t, rc, 1)
				}
				e.assertNoStartedRunning()
				e.assertAllDestroyed()
				e.wantCreates(rankedOfferIDs[0])
				if len(e.badMachines()) != 0 {
					t.Error("中止なのに避けるマシンに記録しています")
				}
			})
		}
	}
}

// --- 新しく借りる ---

func TestStartRentFirst(t *testing.T) {
	e := newEnv(t)
	e.writeFile(e.cfg.KnownHosts, "old host key\n")
	wantRC(t, e.app.start(bg), 0)
	e.wantCreates(rankedOfferIDs[0])
	e.wantState(firstNewID, "running/running")
	if got := e.readFile(e.cfg.KnownHosts); got != "" {
		t.Errorf("ホスト鍵の記録が残っています: %q", got)
	}
	e.wantOutput("準備完了")
	var body struct {
		Onstart string `json:"onstart"`
	}
	for _, r := range e.m.requests() {
		if strings.HasPrefix(r.Path, "/api/v0/asks/") {
			if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
				t.Fatal(err)
			}
		}
	}
	want, err := bootPayload(e.cfg)
	if err != nil || body.Onstart != want {
		t.Errorf("onstart が起動時のスクリプトではありません(%v)", err)
	}
	if got := unpackBoot(t, body.Onstart); got != stripComments(renderOnstart(e.cfg)) {
		t.Error("onstart を元に戻したものが、起動時のスクリプトと一致しません")
	}
}

// unpackBoot は、短くまとめた起動時のスクリプトを元に戻す。
func unpackBoot(t *testing.T, packed string) string {
	t.Helper()
	b64, ok := strings.CutPrefix(packed, "#!/bin/bash\necho ")
	b64, ok2 := strings.CutSuffix(b64, " | base64 -d | gunzip | bash\n")
	if !ok || !ok2 {
		t.Fatalf("まとめ方が想定と違います: %.80q", packed)
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// stripComments は、注釈の行(行頭が #。"#!" は除く)を除く。
func stripComments(s string) string {
	var kept []string
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimLeft(line, " \t"); strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "#!") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// vast.ai に渡す起動時のスクリプトは、長さの上限に収まり、元に戻すと文法の正しいスクリプトになる。
// 中身は、ウォッチドッグの起動と、準備を先に始める部分(準備スクリプトを含む)。
func TestBootPayloadVast(t *testing.T) {
	cfg := newEnv(t).cfg
	cfg.IdleLimitMin, cfg.MaxHours = 17, 9
	packed, err := bootPayload(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(packed) > bootLimit {
		t.Errorf("長さ %d が上限 %d を超えています", len(packed), bootLimit)
	}
	t.Logf("長さ %d / 上限 %d", len(packed), bootLimit)
	s := unpackBoot(t, packed)
	for _, want := range []string{
		"\nIDLE_LIMIT_MIN=17\n", "\nMAX_HOURS=9\n", "CONTAINER_API_KEY", "nohup setsid /root/watchdog.sh",
		"\nPREP=" + prepRunning + "\n", "\nMARK=" + verifiedMark + "\n", "echo " + setupStamp() + " > " + verifiedMark + "\n",
		"> " + prepLog + " 2>&1", "set -euo pipefail", "flock", "media\\.katagotraining\\.org", "GTP_EOF",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("%q がありません", want)
		}
	}
	if left := rePlaceholder.FindAllString(s, -1); left != nil {
		t.Errorf("置き換え残し: %v", left)
	}
	// 準備スクリプトは、注釈の行を除いたものがそのまま入っている
	if !strings.Contains(s, "<<'KATAGO_GAAS_SETUP_EOF'\n"+stripComments(strings.TrimRight(remoteSetupScript, "\n"))+"\nKATAGO_GAAS_SETUP_EOF\n") {
		t.Error("準備スクリプトが入っていません")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash がありません")
	}
	cmd := exec.Command(bash, "-n")
	cmd.Stdin = strings.NewReader(s)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("bash -n: %v\n%s", err, out)
	}
	// インスタンスの側の戻し方(base64 -d | gunzip)でも同じものになる(最後の bash には渡さない)
	line, ok := strings.CutSuffix(strings.TrimPrefix(packed, "#!/bin/bash\n"), " | bash\n")
	if !ok {
		t.Fatal("まとめ方が想定と違います")
	}
	out, err := exec.Command(bash, "-c", line).Output()
	if err != nil || string(out) != s {
		t.Errorf("base64 -d | gunzip の結果が一致しません: %v", err)
	}
}

// まとめても上限を超えるときは、準備を先に始める部分を付けず、ウォッチドッグだけを渡す(途中で切られないように)。
// それも上限を超えるなら、借りる前にやめる。埋め込みスクリプトの変数を差し替えるので、並列にしない。
func TestBootPayloadTooLong(t *testing.T) {
	oldSetup, oldOnstart := remoteSetupScript, remoteOnstartScript
	defer func() { remoteSetupScript, remoteOnstartScript = oldSetup, oldOnstart }()
	var junk strings.Builder
	sum := sha256.Sum256([]byte("x"))
	for junk.Len() < 3*bootLimit {
		sum = sha256.Sum256(sum[:])
		junk.WriteString("echo " + hex.EncodeToString(sum[:]) + "\n")
	}
	remoteSetupScript += junk.String()
	e := newEnv(t)
	got, err := bootPayload(e.cfg)
	if err != nil || got != renderWatchdog(e.cfg) || utf8.RuneCountInString(got) > bootLimit {
		t.Fatalf("ウォッチドッグだけのスクリプトになっていません(%v, 長さ %d)", err, len(got))
	}
	wantRC(t, e.app.start(bg), 0)
	e.wantCalls(rentedPort, fullRent...)

	remoteOnstartScript += junk.String()
	e = newEnv(t)
	if _, err := bootPayload(e.cfg); err == nil {
		t.Error("長すぎるのにエラーになりません")
	}
	wantRC(t, e.app.start(bg), 1)
	e.wantOutput("自動停止の設定を組み立てられませんでした")
	e.wantCreates()
	e.wantNoMutations()
}

// RunPod には、まとめずにそのまま渡す。
func TestBootPayloadRunPod(t *testing.T) {
	cfg := newRunPodEnv(t).cfg
	got, err := bootPayload(cfg)
	if err != nil || got != renderOnstart(cfg) {
		t.Errorf("そのまま渡していません(%v)", err)
	}
}

func TestStartRefusedThenOK(t *testing.T) {
	for _, kind := range []string{"refused"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t)
			e.m.createFn = func(n int) createReply {
				if n == 1 {
					return createReply{kind: kind}
				}
				return createReply{}
			}
			wantRC(t, e.app.start(bg), 0)
			e.wantCreates(rankedOfferIDs[0], rankedOfferIDs[1])
			e.wantOutput("借りられませんでした")
			if e.m.instanceCount() != 1 {
				t.Errorf("台数 = %d", e.m.instanceCount())
			}
			if e.readFile(e.cfg.createLogPath()) == "" {
				t.Error("断られた応答が記録されていません")
			}
		})
	}
}

func TestStartAllRefused(t *testing.T) {
	e := newEnv(t)
	e.m.createFn = func(int) createReply { return createReply{kind: "refused"} }
	wantRC(t, e.app.start(bg), 1)
	e.wantCreates(rankedOfferIDs...)
	e.assertNoStartedRunning()
	e.assertAllDestroyed()
	if len(e.badMachines()) != 0 {
		t.Error("断られただけのマシンを記録しています")
	}
}

// 借りられたか分からないとき、後から一覧に現れたらそれを使う。
// (本文が JSON として読めない 429 も「分からない」に入る)
func TestStartUnknownThenAppears(t *testing.T) {
	for _, kind := range []string{"500", "drop", "nocontract", "429"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t)
			e.m.createFn = func(int) createReply { return createReply{kind: kind, appear: true, hidden: 2} }
			wantRC(t, e.app.start(bg), 0)
			e.wantCreates(rankedOfferIDs[0])
			e.wantState(firstNewID, "running/running")
			e.wantOutput("借りられたか分からないので確認しています")
		})
	}
}

// 分からないまま現れなければ、次の候補は借りずに終わる。
func TestStartUnknownNeverAppears(t *testing.T) {
	for _, kind := range []string{"500", "drop", "nocontract", "429"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t)
			e.m.createFn = func(int) createReply { return createReply{kind: kind} }
			wantRC(t, e.app.start(bg), 1)
			e.wantCreates(rankedOfferIDs[0])
			e.wantOutput("借りられたか確認できませんでした")
			e.wantOutput("借りる要求の結果を確認できていません")
			e.wantOutput("いまのところ KataGo 用のインスタンスはありません")
			e.assertNoStartedRunning()
		})
	}
}

// 確認の回数を過ぎてから現れた分は、後始末で破棄する。
func TestStartUnknownAppearsLate(t *testing.T) {
	e := newEnv(t)
	e.m.createFn = func(int) createReply { return createReply{kind: "500", appear: true, hidden: 6} }
	wantRC(t, e.app.start(bg), 1)
	e.wantCreates(rankedOfferIDs[0])
	e.assertNoStartedRunning()
	e.assertAllDestroyed()
}

// 後始末で一覧が取れなければ、残っていないとは言わない。
func TestStartUnknownCleanupCannotList(t *testing.T) {
	e := newEnv(t)
	e.m.createFn = func(int) createReply { return createReply{kind: "500"} }
	e.m.onRequest = func(kind string, _ int) {
		if kind == "create" {
			e.m.update(func() { e.m.listDown = true })
		}
	}
	wantRC(t, e.app.start(bg), 1)
	e.wantCreates(rankedOfferIDs[0])
	e.wantOutput("確認できませんでした。必ず確認してください")
	e.noOutput("インスタンスはありません")
	e.noOutput("課金は発生していません")
}

// 借りる要求の最中の中断。
func TestStartInterruptedDuringUnknownCreate(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	e.m.createFn = func(int) createReply { return createReply{kind: "500", appear: true} }
	e.m.onRequest = func(kind string, _ int) {
		if kind == "create" {
			cancel()
		}
	}
	wantRC(t, e.app.start(ctx), 130)
	e.wantCreates(rankedOfferIDs[0])
	e.assertNoStartedRunning()
	e.assertAllDestroyed()
}

// 準備に失敗したマシンは記録して破棄し、次の候補へ進む。
func TestStartPrepareFailureTriesNext(t *testing.T) {
	cases := map[string]func(e *env){
		"ssh connect": func(e *env) { e.failSSH("connect", "20001") },
		"setup":       func(e *env) { e.failSSH("setup", "20001") },
		"gtp":         func(e *env) { e.failSSH("gtp", "20001") },
		"watchdog":    func(e *env) { e.failSSH("watchdog", "20001") },
		"never running": func(e *env) {
			e.cfg.BootTimeoutSec = 60
			e.m.onRequest = func(kind string, n int) {
				if kind == "create" && n == 1 {
					e.m.update(func() { e.m.insts[firstNewID].pending = "" })
				}
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			setup(e)
			wantRC(t, e.app.start(bg), 0)
			e.wantCreates(rankedOfferIDs[0], rankedOfferIDs[1])
			e.wantState(firstNewID, "gone")
			e.wantState(firstNewID+1, "running/running")
			bad := e.badMachines()
			if len(bad) != 1 || !bad[idText(rankedMachineIDs[0])] {
				t.Errorf("避けるマシン = %v", bad)
			}
		})
	}
}

func TestStartAllCandidatesFail(t *testing.T) {
	e := newEnv(t)
	e.failSSH("gtp", "")
	wantRC(t, e.app.start(bg), 1)
	e.wantCreates(rankedOfferIDs...)
	e.wantOutput("どの候補でも準備できませんでした")
	e.assertNoStartedRunning()
	e.assertAllDestroyed()
	bad := e.badMachines()
	for _, m := range rankedMachineIDs {
		if !bad[idText(m)] {
			t.Errorf("マシン %d が記録されていません: %v", m, bad)
		}
	}
}

// 失敗したインスタンスを破棄できなければ、次は借りない。
func TestStartPrepareFailureCannotDestroy(t *testing.T) {
	e := newEnv(t)
	e.failSSH("gtp", "")
	e.m.destroyNever[firstNewID] = true
	wantRC(t, e.app.start(bg), 1)
	e.wantCreates(rankedOfferIDs[0])
	e.wantOutput("必ず確認してください")
}

// SSH の設定を書けないのは手元の問題なので、借り直さない。
func TestStartSSHConfUnwritable(t *testing.T) {
	for _, resume := range []bool{false, true} {
		name := "rent"
		if resume {
			name = "resume"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			blocker := filepath.Join(e.dir, "blocker")
			e.writeFile(blocker, "")
			e.cfg.SSHConf = filepath.Join(blocker, "katago_gaas.conf")
			if resume {
				e.m.add(1, "katago", "stopped")
			}
			wantRC(t, e.app.start(bg), 1)
			e.wantOutput("手元の問題のため中止します")
			e.assertNoStartedRunning()
			if resume {
				e.wantCreates()
				e.wantState(1, "exited/stopped")
			} else {
				e.wantCreates(rankedOfferIDs[0])
				e.assertAllDestroyed()
			}
			if len(e.badMachines()) != 0 {
				t.Error("手元の問題なのに避けるマシンに記録しています")
			}
		})
	}
}

func TestStartSearchProblems(t *testing.T) {
	cases := map[string]func(e *env){
		"search error": func(e *env) { e.m.searchStatus = 500 },
		"no offers":    func(e *env) { e.m.searchBody = []byte(`{"offers": []}`) },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			setup(e)
			wantRC(t, e.app.start(bg), 1)
			e.wantCreates()
			e.assertNoStartedRunning()
		})
	}
}

func TestStartSkipsBadMachines(t *testing.T) {
	e := newEnv(t)
	e.app.appendBadMachine(idText(rankedMachineIDs[0]), time.Now())
	wantRC(t, e.app.start(bg), 0)
	e.wantCreates(rankedOfferIDs[1])
}

// --- 順位付けと埋め込みスクリプト ---

func recordedOffers(t *testing.T) []Offer {
	t.Helper()
	var r struct {
		Offers []vastOffer `json:"offers"`
	}
	if err := json.Unmarshal(readTestdata(t, "bundles_search.json"), &r); err != nil {
		t.Fatal(err)
	}
	var out []Offer
	for _, v := range r.Offers {
		o := v.Offer
		o.ID, o.MachineID = idText(v.NumID), idText(v.NumMachine)
		out = append(out, o)
	}
	return out
}

// idText は数値の ID を、プログラムの中での形(文字列)にする。
func idText(n int64) string { return strconv.FormatInt(n, 10) }

func offerIDs(o []Offer) []int64 {
	var out []int64
	for _, x := range o {
		n, _ := strconv.ParseInt(x.ID, 10, 64)
		out = append(out, n)
	}
	return out
}

func TestRankOffers(t *testing.T) {
	cfg := newEnv(t).cfg
	offers := recordedOffers(t)
	if got := offerIDs(rankOffers(offers, nil, cfg, 3)); !sameIDs(got, rankedOfferIDs) {
		t.Errorf("順位 = %v", got)
	}
	bad := map[string]bool{idText(rankedMachineIDs[0]): true}
	if got := offerIDs(rankOffers(offers, bad, cfg, 10)); !sameIDs(got, []int64{47375950, 67637928, 63723884}) {
		t.Errorf("避けるマシンを除いた順位 = %v", got)
	}
	// 利用時間が長ければ GPU 料金の安い順になる
	cfg.UsageHoursPerMonth = 10000
	if got := offerIDs(rankOffers(offers, nil, cfg, 2)); !sameIDs(got, []int64{47375950, 67637928}) {
		t.Errorf("長時間利用の順位 = %v", got)
	}
	if len(rankOffers(nil, nil, cfg, 3)) != 0 {
		t.Error("空の入力")
	}
}

func TestRenderOnstartReplacesPlaceholders(t *testing.T) {
	cfg := newEnv(t).cfg
	cfg.IdleLimitMin, cfg.MaxHours = 17, 9
	s := renderOnstart(cfg)
	for _, line := range []string{"\nIDLE_LIMIT_MIN=17\n", "\nMAX_HOURS=9\n"} {
		if !strings.Contains(s, line) {
			t.Errorf("ウォッチドッグの設定 %q がありません", strings.TrimSpace(line))
		}
	}
	if left := regexp.MustCompile(`@[A-Za-z0-9_]+@`).FindAllString(s, -1); left != nil {
		t.Errorf("置き換え残し: %v", left)
	}
}

// 置き換え残しがあるときは、借りる前に終了する。
// 埋め込みスクリプトの変数を差し替えるので、並列にしない。
func TestStartRefusesUnreplacedPlaceholder(t *testing.T) {
	old := remoteOnstartScript
	defer func() { remoteOnstartScript = old }()
	remoteOnstartScript += "\nX=@UNKNOWN_1@\n"
	e := newEnv(t)
	wantRC(t, e.app.start(bg), 1)
	e.wantOutput("自動停止の設定を組み立てられませんでした")
	e.wantCreates()
	e.wantNoMutations()
}

// ウォッチドッグの確認は、最後の起動記録の設定値が数値のときだけ成功する。
// (プロセスの有無を見る前半は実行せず、記録を調べる後半だけを手元の sh で動かす)
func TestWatchdogCheckLog(t *testing.T) {
	e := newEnv(t)
	wantRC(t, e.app.start(bg), 0)
	_, logCheck, ok := strings.Cut(e.readFile(filepath.Join(e.dir, "watchdog_cmd")), "&&")
	if !ok || !strings.HasPrefix(strings.TrimSpace(logCheck), "grep ") {
		t.Fatalf("確認コマンドの形が想定と違います: %q", logCheck)
	}
	if !strings.Contains(renderOnstart(e.cfg), `log "started: idle limit ${IDLE_LIMIT_MIN}min, max ${MAX_HOURS}h"`) {
		t.Fatal("起動記録の行がウォッチドッグにありません")
	}
	logPath := filepath.Join(e.dir, "watchdog.log")
	good := "2026-12-26T00:00:00Z started: idle limit 30min, max 6h\n"
	bad := "2026-12-26T00:00:00Z started: idle limit @IDLE_LIMIT_MIN@min, max @MAX_HOURS@h\n"
	for _, c := range []struct {
		name, log string
		want      bool
	}{
		{"good", good, true},
		{"bad", bad, false},
		{"last is bad", good + bad, false},
		{"last is good", bad + good + "other line\n", true},
		{"no start line", "other line\n", false},
	} {
		e.writeFile(logPath, c.log)
		err := exec.Command("sh", "-c", strings.ReplaceAll(logCheck, "/root/watchdog.log", logPath)).Run()
		if (err == nil) != c.want {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}

func TestEmbeddedScriptsHaveNoCR(t *testing.T) {
	for name, s := range map[string]string{"setup": remoteSetupScript, "onstart": remoteOnstartScript} {
		if s == "" || strings.Contains(s, "\r") {
			t.Errorf("%s: 空か CR を含んでいます", name)
		}
	}
}

func TestSSHPathArg(t *testing.T) {
	if got := sshPathArg(`/a/b`); got != `/a/b` {
		t.Errorf("got %s", got)
	}
	if got := sshPathArg(`C:\Users\a b\key`); got != `"C:\Users\a b\key"` {
		t.Errorf("got %s", got)
	}
}

// 選んでいる GPU と違う種類のインスタンスが残っているときは、尋ねずに再開も破棄もしない。
func TestStartGPUMismatchWithoutConfirm(t *testing.T) {
	for _, state := range []string{"stopped", "running"} {
		e := newEnv(t)
		e.m.add(1, "katago", state).gpu = "RTX 4090"
		wantRC(t, e.app.start(bg), rcDeclined)
		want := "exited/stopped"
		if state == "running" {
			want = "running/running"
		}
		e.wantState(1, want)
		e.wantCreates()
		e.wantOutput("いまあるインスタンス 1 の GPU は RTX 4090 です(選んでいる GPU: RTX 3090)")
		e.wantOutput("何も変更していません")
		if got := e.sshCalls(); got != "" {
			t.Errorf("%s: ssh を呼んでいます: %q", state, got)
		}
	}
}

// 尋ねて断られたら、何も変更しない。
func TestStartGPUMismatchDeclined(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped").gpu = "RTX 4090"
	var asked []string
	e.app.confirmSwitch = func(have, want string) bool {
		asked = append(asked, have+" -> "+want)
		return false
	}
	wantRC(t, e.app.start(bg), rcDeclined)
	e.wantState(1, "exited/stopped")
	e.wantCreates()
	if len(asked) != 1 || asked[0] != "RTX 4090 -> RTX 3090" {
		t.Errorf("尋ね方 = %q", asked)
	}
}

// 尋ねて了承されたら、破棄を確認してから、選んでいる種類を新しく借りる。
func TestStartGPUMismatchAccepted(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped").gpu = "RTX 4090"
	e.app.confirmSwitch = func(have, want string) bool { return true }
	wantRC(t, e.app.start(bg), 0)
	e.wantState(1, "gone")
	e.wantState(firstNewID, "running/running")
	e.wantCreates(rankedOfferIDs[0])
	e.wantOutput("インスタンス 1 を破棄して、RTX 3090 を新しく借ります")
}

// 破棄の要求が成功と返っても、消えたことを確かめられなければ、新しく借りない。
func TestStartGPUMismatchDestroyUnverified(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped").gpu = "RTX 4090"
	e.m.destroyNoop = true
	e.app.confirmSwitch = func(have, want string) bool { return true }
	wantRC(t, e.app.start(bg), 1)
	e.wantState(1, "exited/stopped")
	e.wantCreates()
	e.wantOutput("破棄を確認できませんでした")
}

// 尋ねている間に、ほかの操作でインスタンスが入れ替わっていたら、何も破棄せず、借りもしない。
func TestStartGPUMismatchChangedWhileAsking(t *testing.T) {
	for name, change := range map[string]func(e *env){
		"入れ替わった": func(e *env) {
			e.m.update(func() { delete(e.m.insts, 1) })
			e.m.add(2, "katago", "running").gpu = "RTX 3090"
		},
		"増えた": func(e *env) { e.m.add(2, "katago", "running").gpu = "RTX 3090" },
	} {
		e := newEnv(t)
		e.m.add(1, "katago", "stopped").gpu = "RTX 4090"
		e.app.confirmSwitch = func(have, want string) bool {
			change(e)
			return true
		}
		wantRC(t, e.app.start(bg), rcDeclined)
		e.wantState(2, "running/running")
		e.wantCreates()
		e.wantNoMutations()
		e.wantOutput("確認の間にインスタンスの状態が変わりました")
		if t.Failed() {
			t.Logf("場合: %s", name)
		}
	}
}

// 「はい」の後の取り直しの間に停止の要求が届いたら、破棄へ進まない。
func TestStartGPUMismatchCancelledAfterAsking(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped").gpu = "RTX 4090"
	e.app.confirmSwitch = func(have, want string) bool { return true }
	e.m.onRequest = func(kind string, n int) {
		if kind == "list" && n == 2 {
			e.touchCancel()
		}
	}
	wantRC(t, e.app.start(bg), 1)
	e.wantOutput("停止が要求されました")
	e.wantState(1, "exited/stopped")
	e.wantNoMutations()
	e.wantCreates()
}

// 破棄した直後に、同じラベルのインスタンスがほかに現れていたら、新しく借りない(2 台にしない)。
func TestStartGPUMismatchOtherAppearsAfterDestroy(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped").gpu = "RTX 4090"
	e.app.confirmSwitch = func(have, want string) bool { return true }
	var once sync.Once
	e.m.onRequest = func(kind string, n int) {
		if kind == "destroy" {
			once.Do(func() { e.m.add(2, "katago", "running").gpu = "RTX 3090" })
		}
	}
	wantRC(t, e.app.start(bg), 1)
	e.wantState(1, "gone")
	e.wantState(2, "running/running")
	e.wantCreates()
	e.wantOutput("インスタンスがほかに見つかったため、新しく借りません")
}

// 種類が同じなら、これまでどおり尋ねずに再開する。名前が分からないときも止めない。
func TestStartGPUMatchResumes(t *testing.T) {
	e := newEnv(t)
	e.m.add(1, "katago", "stopped").gpu = "RTX 3090 Ti"
	e.app.confirmSwitch = func(have, want string) bool {
		t.Error("同じ種類なのに尋ねました")
		return false
	}
	wantRC(t, e.app.start(bg), 0)
	e.wantState(1, "running/running")
	e.wantCreates()
}
