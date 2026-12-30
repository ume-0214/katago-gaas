package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// --- 起動の遅いインスタンスの借り直し(RunPod) ---
//
// 模擬サーバーは、場所を指定しない要求を EUR-IS-1 に、場所を指定した要求を EU-RO-1、US-IL-1 の順に割り当てる。
// 待ち時間は 0.005 倍なので、15 秒の見切りは 0.075 秒、問い合わせの間隔は 0.01 秒になる。

// slowPolls は、見切りの時間を過ぎても接続先が現れない(が、いずれ現れる)問い合わせの回数。
const slowPolls = 60

// createdIn は、n 番目(0 始まり)の借りる要求が指定した場所の一覧。
func (e *rpEnv) createdIn(n int) []string {
	e.t.Helper()
	var bodies []string
	for _, r := range e.rp.requests() {
		if r.Method == "POST" && r.Path == "/v2/pods" {
			bodies = append(bodies, r.Body)
		}
	}
	if n >= len(bodies) {
		e.t.Fatalf("借りる要求は %d 回だけです", len(bodies))
	}
	var body struct {
		DataCenterIDs []string `json:"dataCenterIds"`
	}
	if err := json.Unmarshal([]byte(bodies[n]), &body); err != nil {
		e.t.Fatal(err)
	}
	return body.DataCenterIDs
}

func (e *rpEnv) noPending() {
	e.t.Helper()
	if _, ok := e.app.pendingLeft(time.Now()); ok {
		e.t.Error("借りる要求の記録が残っています")
	}
}

// 起動が遅いときは、別の場所で借りてから、遅いほうを破棄する。
func TestSlowBootSwaps(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.newSSHWait = []int{-1}
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("起動に 15 秒以上かかっているので、別の場所で借り直します")
	e.wantOutput("借り直しました(EU-RO-1)。起動の遅いインスタンス podnew001 を破棄します")
	e.wantOutput("準備完了: RTX 4090  $0.890/時  (インスタンス podnew002)")
	e.wantCreateCount(2)
	if got := e.createdIn(0); len(got) != 0 {
		t.Errorf("最初の要求が場所を指定しています: %v", got)
	}
	if got, want := e.createdIn(1), []string{"EU-RO-1", "US-IL-1", "US-TX-3"}; !reflect.DeepEqual(got, want) {
		t.Errorf("借り直しの場所 = %v, want %v", got, want)
	}
	e.wantPod("podnew001", "gone")
	e.wantPod("podnew002", "RUNNING")
	e.wantConf("podnew002", rpOtherHost, e.rp.port("podnew002"))
	if got := e.app.active(); got != "podnew002" {
		t.Errorf("activeID = %q", got)
	}
	e.noPending()
	e.noVastOnly()
	// 借りてから破棄する(先に破棄しない)
	mu := strings.Join(e.rp.mutations(), " ")
	if i, j := strings.Index(mu, "DELETE /v2/pods/podnew001"), strings.LastIndex(mu, "POST /v2/pods {"); i < 0 || j < 0 || i < j {
		t.Errorf("破棄(%d)が、借りる要求(%d)より前に出ています", i, j)
	}
}

// すぐ起動したときは、場所の一覧も取得しない。
func TestSlowBootNotTriggered(t *testing.T) {
	e := newRunPodEnv(t)
	wantRC(t, e.app.start(bg), 0)
	e.wantCreateCount(1)
	if n := e.rp.count("GET", "/v2/catalog/datacenters"); n != 0 {
		t.Errorf("場所の一覧を %d 回取得しています", n)
	}
	e.noOutput("借り直")
}

// 起動を確かめたときの接続先を、そのまま使う(確かめた後に、もう一度問い合わせない)。
func TestSlowBootKeepsAddress(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.showLimit = 2 // 1 回目は接続先なし、2 回目で接続先が現れる。その後の問い合わせは失敗する
	e.cfg.BootTimeoutSec = 60
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("準備完了")
	e.wantCreateCount(1)
	e.wantConf(rpFirstNew, rpOtherHost, e.rp.port(rpFirstNew))
}

// 別の場所に空きが無ければ、いまのインスタンスを破棄せずに待つ。
func TestSlowBootNoOtherPlace(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.newSSHWait = []int{slowPolls}
	e.rp.dcFree = nil
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("別の場所では借りられなかったので、このまま起動を待ちます")
	e.wantOutput("準備完了: RTX 4090  $0.890/時  (インスタンス podnew001)")
	e.wantCreateCount(2) // 2 回目は断られている
	e.wantPod("podnew001", "RUNNING")
	if e.rp.podCount() != 1 {
		t.Errorf("Pod = %d 台", e.rp.podCount())
	}
	if n := e.deletes("podnew001"); n != 0 {
		t.Errorf("破棄の要求が %d 回出ています", n)
	}
	e.noPending()
}

// 借り直せずに同じインスタンスを待ち続けるときは、起動待ちの上限を最初から数える(見切りの時間の分だけ延びない)。
func TestSlowBootKeepsBootLimit(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.noSSH = true
	e.rp.dcFree = nil
	e.cfg.SlowBootSec, e.cfg.BootTimeoutSec = 180, 200 // 0.9 秒と 1.0 秒。足すと 1.9 秒
	begin := time.Now()
	wantRC(t, e.app.start(bg), 1)
	if el := time.Since(begin); el < 900*time.Millisecond || el > 1500*time.Millisecond {
		t.Errorf("掛かった時間 = %s(上限は 1.0 秒)", el)
	}
	e.wantOutput("別の場所では借りられなかったので、このまま起動を待ちます")
	e.wantOutput("起動を確認できませんでした")
	e.wantCreateCount(2)
	if e.rp.podCount() != 0 {
		t.Errorf("Pod が残っています: %d", e.rp.podCount())
	}
}

// 借り直しを試みている間に起動待ちの上限を過ぎても、1 回は状態を確かめる(その間に起動していれば使う)。
func TestSlowBootChecksOnceAfterLimit(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.noSSH = true
	e.rp.dcFree = nil
	e.cfg.SlowBootSec, e.cfg.BootTimeoutSec = 30, 40 // 0.15 秒と 0.2 秒
	// 場所の一覧の応答が遅れ、その間に起動待ちの上限を過ぎる。Pod は、その間に起動している。
	e.rp.onPlaces = func() {
		time.Sleep(150 * time.Millisecond)
		e.rp.pods[rpFirstNew].noSSH = false
	}
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("別の場所では借りられなかったので、このまま起動を待ちます")
	e.wantOutput("準備完了: RTX 4090  $0.890/時  (インスタンス podnew001)")
	e.wantPod(rpFirstNew, "RUNNING")
}

// 借り直したインスタンスの起動待ちは、借りられたときから数える(前のインスタンスの破棄に掛かった時間も含む)。
// 上限を過ぎていたら、もう借り直さない。
func TestSlowBootLimitCountsDestroy(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.noSSH = true
	e.cfg.SlowBootSec, e.cfg.BootTimeoutSec = 30, 40 // 0.15 秒と 0.2 秒
	e.rp.onDelete = func(id string) {
		if id == rpFirstNew {
			time.Sleep(300 * time.Millisecond) // 遅いほうの破棄に、起動待ちの上限より長く掛かる
		}
	}
	wantRC(t, e.app.start(bg), 1)
	e.wantCreateCount(2)
	e.wantOutput("起動を確認できませんでした")
	if e.rp.podCount() != 0 {
		t.Errorf("Pod が残っています: %d", e.rp.podCount())
	}
}

// 見切りの時間が起動待ちの上限以上なら、借り直さない。
func TestSlowBootBeyondBootLimit(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.noSSH = true
	e.cfg.SlowBootSec, e.cfg.BootTimeoutSec = 60, 60
	wantRC(t, e.app.start(bg), 1)
	e.wantCreateCount(1)
	e.noOutput("借り直")
}

// 中止の合図が届いた後は、借りる要求を出さない。
func TestSlowBootCancelledBeforeCreate(t *testing.T) {
	e := newRunPodEnv(t)
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	e.rp.onPlaces = cancel
	verdict, _, _, _ := e.provider().CreateElsewhere(ctx, rpT, rpGPU4090, renderOnstart(e.cfg), nil)
	if verdict != createRefused {
		t.Errorf("結果 = %s", verdict)
	}
	e.wantCreateCount(0)

	// 起動の流れの中でも同じ。いまのインスタンスは、中止の後始末で破棄する。
	e = newRunPodEnv(t)
	e.rp.noSSH = true
	ctx, cancel = context.WithCancel(bg)
	defer cancel()
	e.rp.onPlaces = cancel
	if rc := e.app.start(ctx); rc == 0 {
		t.Errorf("終了コード = %d", rc)
	}
	e.wantCreateCount(1)
	e.noOutput("別の場所では借りられなかった")
	if e.rp.podCount() != 0 {
		t.Errorf("Pod が残っています: %d", e.rp.podCount())
	}
	e.noPending()
}

// 場所の一覧を取得できないときも、いまのインスタンスを待つ(借りる要求は出さない)。
func TestSlowBootPlacesUnavailable(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.newSSHWait = []int{slowPolls}
	e.rp.force["datacenters"] = scripted{500, string(rpErrorBody(t, 500))}
	wantRC(t, e.app.start(bg), 0)
	e.wantOutput("別の場所では借りられなかったので、このまま起動を待ちます")
	e.wantCreateCount(1)
	e.wantPod("podnew001", "RUNNING")
	e.noPending()
}

// 借り直した先も遅ければ、もう一度だけ別の場所で借り直す。3 台目は遅くても待つ。
func TestSlowBootSwapLimit(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.noSSH = true
	e.cfg.BootTimeoutSec = 60
	wantRC(t, e.app.start(bg), 1)
	e.wantCreateCount(3)
	if got, want := e.createdIn(2), []string{"US-IL-1", "US-TX-3"}; !reflect.DeepEqual(got, want) {
		t.Errorf("2 回目の借り直しの場所 = %v, want %v", got, want)
	}
	e.wantOutput("借り直しました(EU-RO-1)。起動の遅いインスタンス podnew001 を破棄します")
	e.wantOutput("借り直しました(US-IL-1)。起動の遅いインスタンス podnew002 を破棄します")
	e.wantOutput("起動を確認できませんでした")
	if e.rp.podCount() != 0 {
		t.Errorf("Pod が残っています: %d", e.rp.podCount())
	}
	e.noPending()
}

// 3 台目は、見切りの時間を過ぎても起動待ちの上限まで待つ。
func TestSlowBootThirdWaits(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.newSSHWait = []int{-1, -1, slowPolls}
	wantRC(t, e.app.start(bg), 0)
	e.wantCreateCount(3)
	e.wantOutput("準備完了: RTX 4090  $0.890/時  (インスタンス podnew003)")
	e.wantPod("podnew001", "gone")
	e.wantPod("podnew002", "gone")
	e.wantPod("podnew003", "RUNNING")
	e.noPending()
}

// 借り直せたか分からないときは、2 台目が残らないよう中止して、どちらも破棄する。
func TestSlowBootSwapUnknown(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prep   func(e *rpEnv)
		record bool // 終わった後も、借りる要求の記録が残る
	}{
		// 借りられていない(ように見える)。遅れて現れることがあるので、記録は残す。
		{"応答が 500", func(e *rpEnv) { e.rp.elsewhere = scripted{500, string(rpErrorBody(e.t, 500))} }, true},
		// 借りられていた。終了時に見つけて破棄するので、記録は解消される。
		{"借りられたが応答が届かない", func(e *rpEnv) { e.rp.lostCreate = 2 }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newRunPodEnv(t)
			e.rp.newSSHWait = []int{slowPolls, slowPolls}
			tc.prep(e)
			wantRC(t, e.app.start(bg), 1)
			e.wantOutput("借り直せたか分からないので、中止します")
			e.wantOutput("準備が完了しなかったので、借りたインスタンス podnew001 を破棄します")
			e.wantOutput("借りる要求の結果を確認できていません。残っていれば破棄します")
			e.wantCreateCount(2)
			if e.rp.podCount() != 0 {
				t.Errorf("Pod が残っています: %d", e.rp.podCount())
			}
			// 記録には、前からあった 1 台目を「この要求の結果ではない」と書いてある。
			rec := e.readFile(filepath.Join(e.cfg.StateDir, "pending_create_runpod.txt"))
			if tc.record != strings.Contains(rec, "known podnew001") {
				t.Errorf("借りる要求の記録 = %q", rec)
			}
			if _, pending := e.app.pendingLeft(time.Now()); pending != tc.record {
				t.Errorf("借りる要求の記録が有効 = %v, want %v", pending, tc.record)
			}
			if !tc.record {
				e.wantOutput("インスタンス podnew002 (running) を破棄します")
			}
		})
	}
}

// 遅いほうの破棄を確かめられないときは、先へ進まない。終了時に、どちらももう一度破棄する。
func TestSlowBootOldNotDestroyed(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.newSSHWait = []int{-1}
	e.rp.deleteNoop = true
	wantRC(t, e.app.start(bg), 1)
	e.wantOutput("【警告】インスタンス podnew001 の破棄を確認できませんでした")
	e.wantOutput("起動の遅かったインスタンス podnew001 を破棄します")
	e.wantOutput("準備が完了しなかったので、借りたインスタンス podnew002 を破棄します")
	e.wantOutput("【警告】破棄を確認できませんでした。必ず確認してください")
	e.wantCreateCount(2)
	// 遅いほうは、借り直した直後と終了時の 2 度、破棄を試みている(終了時だけの、借り直したほうより多い)。
	if a, b := e.deletes("podnew001"), e.deletes("podnew002"); b < 1 || a <= b {
		t.Errorf("破棄の要求 = %d 回 / %d 回", a, b)
	}
	e.noOutput("準備完了")
	if e.sshCalls() != "" {
		t.Errorf("ssh を呼んでいます: %q", e.sshCalls())
	}
}

// 状態を問い合わせられない間は、起動が遅いとは判断しない(通信の不調で借り直さない)。
func TestSlowBootNeedsObservation(t *testing.T) {
	e := newRunPodEnv(t)
	e.rp.force["show"] = scripted{500, string(rpErrorBody(t, 500))}
	e.cfg.BootTimeoutSec = 60
	wantRC(t, e.app.start(bg), 1)
	e.wantCreateCount(1)
	e.noOutput("借り直")
	if n := e.rp.count("GET", "/v2/catalog/datacenters"); n != 0 {
		t.Errorf("場所の一覧を %d 回取得しています", n)
	}
}

// 停止中の予備があるときも、借り直しで予備には触れない。
func TestSlowBootKeepsSpares(t *testing.T) {
	e := newRunPodEnv(t)
	e.cfg.Spares = true
	p := e.rp.add("spare3090", e.cfg.Label, "EXITED")
	p.gpu = "NVIDIA GeForce RTX 3090"
	p.refuse = 400
	e.rp.newSSHWait = []int{-1}
	wantRC(t, e.app.start(bg), 0)
	e.wantCreateCount(2)
	e.wantPod("spare3090", "EXITED")
	if n := e.deletes("spare3090"); n != 0 {
		t.Errorf("予備に破棄の要求が %d 回出ています", n)
	}
	e.wantPod("podnew001", "gone")
	e.wantPod("podnew002", "RUNNING")
}

// 停止中の予備があるときに借り直せたか分からなくなっても、予備は破棄しない。
func TestSlowBootUnknownKeepsSpares(t *testing.T) {
	e := newRunPodEnv(t)
	e.cfg.Spares = true
	p := e.rp.add("spare3090", e.cfg.Label, "EXITED")
	p.gpu = "NVIDIA GeForce RTX 3090"
	p.refuse = 400
	e.rp.newSSHWait = []int{slowPolls}
	e.rp.elsewhere = scripted{500, string(rpErrorBody(t, 500))}
	wantRC(t, e.app.start(bg), 1)
	e.wantOutput("借り直せたか分からないので、中止します")
	e.wantPod("spare3090", "EXITED")
	if n := e.deletes("spare3090"); n != 0 {
		t.Errorf("予備に破棄の要求が %d 回出ています", n)
	}
	e.wantPod("podnew001", "gone")
	// 記録には、予備と 1 台目の両方を「この要求の結果ではない」と書いてある。
	rec := e.readFile(filepath.Join(e.cfg.StateDir, "pending_create_runpod.txt"))
	if !strings.Contains(rec, "spare3090") || !strings.Contains(rec, "podnew001") {
		t.Errorf("借りる要求の記録 = %q", rec)
	}
}

// --- 呼び出し単位 ---

func TestRunPodCreateElsewhere(t *testing.T) {
	e := newRunPodEnv(t)
	verdict, id, where, _ := e.provider().CreateElsewhere(bg, rpT, rpGPU4090, renderOnstart(e.cfg), []string{"EU-RO-1", "EUR-IS-1"})
	if verdict != createOK || id != rpFirstNew || where != "US-IL-1" {
		t.Fatalf("結果 = %s %q %q", verdict, id, where)
	}
	if got, want := e.createdIn(0), []string{"US-IL-1", "US-TX-3"}; !reflect.DeepEqual(got, want) {
		t.Errorf("場所 = %v, want %v", got, want)
	}
	if n := e.rp.count("GET", "/v2/catalog/datacenters"); n != 1 {
		t.Errorf("場所の一覧の取得 = %d 回", n)
	}
}

func TestRunPodCreateElsewhereRefusals(t *testing.T) {
	// 避ける場所を除くと、どこも残らない。借りる要求は出さない。
	e := newRunPodEnv(t)
	verdict, _, _, raw := e.provider().CreateElsewhere(bg, rpT, rpGPU4090, renderOnstart(e.cfg), []string{"EU-RO-1", "EUR-IS-1", "US-IL-1", "US-TX-3"})
	if verdict != createRefused || !strings.Contains(raw, "ほかに借りられる場所がありません") {
		t.Errorf("結果 = %s %q", verdict, raw)
	}
	e.wantCreateCount(0)

	// 場所の一覧が想定と違う。借りる要求は出さない。
	for _, body := range []string{`{}`, `[]`, `not json`} {
		e = newRunPodEnv(t)
		e.rp.force["datacenters"] = scripted{200, body}
		if verdict, _, _, _ := e.provider().CreateElsewhere(bg, rpT, rpGPU4090, renderOnstart(e.cfg), nil); verdict != createRefused {
			t.Errorf("%s: 結果 = %s", body, verdict)
		}
		e.wantCreateCount(0)
	}

	// 想定していない形の ID は、要求に入れない。
	e = newRunPodEnv(t)
	e.rp.force["datacenters"] = scripted{200, `{"dataCenters":[{"id":"US-IL-1"},{"id":"bad id"},{"id":"../x"},{"id":""}]}`}
	if verdict, _, where, _ := e.provider().CreateElsewhere(bg, rpT, rpGPU4090, renderOnstart(e.cfg), nil); verdict != createOK || where != "US-IL-1" {
		t.Errorf("結果 = %s %q", verdict, where)
	}
	if got, want := e.createdIn(0), []string{"US-IL-1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("場所 = %v, want %v", got, want)
	}

	// 指定した場所に空きが無いと断られる。
	e = newRunPodEnv(t)
	e.rp.dcFree = nil
	if verdict, _, _, raw := e.provider().CreateElsewhere(bg, rpT, rpGPU4090, renderOnstart(e.cfg), nil); verdict != createRefused || !strings.Contains(raw, "no longer any instances") {
		t.Errorf("結果 = %s %q", verdict, raw)
	}
}

// vast.ai は、場所を変えて借り直す対象ではない。
func TestSlowBootOnlyWhereSupported(t *testing.T) {
	e := newEnv(t)
	if _, ok := e.app.api.(relocator); ok {
		t.Error("vast.ai の呼び出しが relocator になっています")
	}
	if svcVast.SlowBootSec != 0 || svcRunPod.SlowBootSec != 15 {
		t.Errorf("既定値 = %d / %d", svcVast.SlowBootSec, svcRunPod.SlowBootSec)
	}
}

func TestSlowBootConfig(t *testing.T) {
	home := t.TempDir()
	load := func(kv map[string]string) (*Config, error) {
		kv["KATAGO_GAAS_HOME"] = home
		return loadConfig(t.TempDir(), envMap(kv))
	}
	for _, tc := range []struct {
		service, value string
		want           int
	}{
		{"runpod", "", 15}, {"vastai", "", 0}, {"runpod", "0", 0}, {"runpod", "45", 45}, {"vastai", "20", 20},
	} {
		kv := map[string]string{"SERVICE": tc.service}
		if tc.value != "" {
			kv["SLOW_BOOT_SEC"] = tc.value
		}
		c, err := load(kv)
		if err != nil || c.SlowBootSec != tc.want {
			t.Errorf("%s SLOW_BOOT_SEC=%q: %v, err %v", tc.service, tc.value, c, err)
		}
	}
	for _, v := range []string{"-1", "1.5", "abc", " 5", "1234567", "00"} {
		if _, err := load(map[string]string{"SERVICE": "runpod", "SLOW_BOOT_SEC": v}); err == nil {
			t.Errorf("SLOW_BOOT_SEC=%q が受け付けられました", v)
		}
	}
}
