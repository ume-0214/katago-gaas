package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

//go:embed remote/remote_setup.sh
var remoteSetupScript string

//go:embed remote/remote_onstart.sh
var remoteOnstartScript string

//go:embed remote/remote_boot_runpod.sh
var remoteBootRunPodScript string

//go:embed remote/remote_boot_prep.sh
var remoteBootPrepScript string

// renderOnstart は、インスタンスが起動するたびに実行させるスクリプトを作る。
// ウォッチドッグの起動に、KataGo の準備と試運転を先に始める部分(remote_boot_prep.sh)を付け足したもの。
func renderOnstart(cfg *Config) string {
	return renderWatchdog(cfg) + "\n" + renderBootPrep()
}

// renderWatchdog は、ウォッチドッグを立ち上げるところまでのスクリプトを作る。
func renderWatchdog(cfg *Config) string {
	s := remoteOnstartScript
	if cfg.svc() == svcRunPod {
		s = remoteBootRunPodScript
	}
	s = strings.ReplaceAll(s, "@IDLE_LIMIT_MIN@", strconv.Itoa(cfg.IdleLimitMin))
	s = strings.ReplaceAll(s, "@MAX_HOURS@", strconv.Itoa(cfg.MaxHours))
	return strings.TrimRight(s, "\n") + "\n"
}

// renderBootPrep は、起動時に KataGo の準備と試運転を始める部分を作る。
// 準備スクリプトは最後に入れる(中身を置き換えの対象にしない)。
func renderBootPrep() string {
	s := strings.ReplaceAll(remoteBootPrepScript, "@SETUP_STAMP@", setupStamp())
	return strings.ReplaceAll(s, "@SETUP_SCRIPT@", strings.TrimRight(remoteSetupScript, "\n"))
}

// bootLimit は、vast.ai が受け付ける onstart の長さの上限(文字数)。公式の説明の小さいほうの値。
const bootLimit = 4048

// packBoot は、起動時のスクリプトを短くまとめる: 注釈の行を除き、gzip で縮め、base64 にして、
// 元に戻して実行する 1 行のスクリプトにする(vast.ai の onstart の長さの上限に収めるため)。
// 注釈の行は、行頭(字下げを除く)が # の行。"#!" で始まる行は残す。
func packBoot(script string) (string, error) {
	var kept []string
	for _, line := range strings.Split(script, "\n") {
		t := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "#!") {
			continue
		}
		kept = append(kept, line)
	}
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return "", err
	}
	if _, err := zw.Write([]byte(strings.Join(kept, "\n"))); err != nil {
		return "", err
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	return "#!/bin/bash\necho " + base64.StdEncoding.EncodeToString(buf.Bytes()) + " | base64 -d | gunzip | bash\n", nil
}

// bootPayload は、借りる要求で渡す起動時のスクリプト。
// 長さに上限のあるサービス(PackBoot)では短くまとめる。それでも上限を超えるときは、
// 途中で切られてウォッチドッグが動かなくなるのを避けるため、準備を先に始める部分を付けない(準備は SSH でつないでから行う)。
func bootPayload(cfg *Config) (string, error) {
	full := renderOnstart(cfg)
	if rePlaceholder.MatchString(full) {
		return "", errors.New(tr("置き換えていない目印が残っています"))
	}
	if !cfg.svc().PackBoot {
		return full, nil
	}
	packed, err := packBoot(full)
	if err != nil {
		return "", err
	}
	if len(packed) <= bootLimit {
		return packed, nil
	}
	if plain := renderWatchdog(cfg); utf8.RuneCountInString(plain) <= bootLimit {
		return plain, nil
	}
	return "", errors.New(tr("起動時のスクリプトが長すぎます"))
}

// rePlaceholder は置き換え残しの目印("@NAME@" の形)。
var rePlaceholder = regexp.MustCompile(`@[A-Z][A-Z0-9_]*@`)

// rankOffers は避けるマシンを除き、月額の見込みが安い順に最大 max 件を返す。
// 月額の見込み = GPU 料金 × 想定利用時間 + ディスク料金(停止中も掛かる)
func rankOffers(offers []Offer, bad map[string]bool, cfg *Config, max int) []Offer {
	var good []Offer
	for _, o := range offers {
		if o.MachineID == "" || !bad[o.MachineID] {
			good = append(good, o)
		}
	}
	cost := func(o Offer) float64 {
		return o.DphTotal*float64(cfg.UsageHoursPerMonth) + o.StorageCost*float64(cfg.DiskGB)
	}
	sort.SliceStable(good, func(i, j int) bool { return cost(good[i]) < cost(good[j]) })
	if len(good) > max {
		good = good[:max]
	}
	return good
}

// starter は1回の起動処理の状態。
type starter struct {
	*App
	ctx        context.Context // 中断(Ctrl+C など)か、stop / destroy からの中止の合図で取り消される
	parent     context.Context // 中断(Ctrl+C など)だけで取り消される
	cancelMark string          // 開始時の「中止の合図」の印

	ownID         string // この実行で動かし始めたインスタンス(無ければ空)。準備が終わるまでは終了時に後始末する
	ownKind       string // "new"(新しく借りた → 破棄する) / "resumed"(再開した → 停止する) / "prepared"(準備まで終えた後に中止された → 停止する) / "refused"(再開を断られ、要求が順番待ちとして残った → 破棄する)
	oldID         string // 起動が遅くて別の場所で借り直したときの、前のインスタンス。破棄を確かめるまで残す(終了時に破棄する)
	boot          bootHead
	createPending bool // 借りる要求を出したが、結果をまだ確かめていない
	ready         bool
	failKind      string // "local"(手元の問題) / "machine"(インスタンス側の問題)

	// 停止中のインスタンスを複数持つ動き方(USE_SPARES)のときだけ使う。
	spare   bool            // その動き方で進めている
	keep    map[string]bool // 借りる前からある KataGo 用のインスタンス(借りる要求の結果として扱わず、後始末でも破棄しない)
	abortRC int             // resumeSpare が resumeAbort を返したときの終了コード
	rented  string          // rentNew で借りた GPU の種類
}

// bootHead は、新しく借りたインスタンスの起動を swapSlow が先に待った結果。prepare が引き継ぐ。
type bootHead struct {
	id    string
	since time.Time // 起動を待ち始めた時刻(起動待ちの上限は、ここから数える)
	up    bool      // 起動を確かめた。host と port はそのときの接続先
	host  string
	port  int
}

// start は GPU で KataGo を使える状態にする。
//   - 停止中のインスタンスがあれば再開する。
//   - 動いているインスタンスがあればそれを使う。
//   - 無ければ新しく借りる。
//
// 途中で失敗・中断したときは、この実行で再開したものは停止し、新しく借りたものは破棄してから戻る。
// 戻り値は終了コード(0 = 準備完了)。
func (a *App) start(ctx context.Context) int {
	cfg := a.cfg
	// 手元の準備を、借りる前に確かめる(手元の問題で借り直しを繰り返さないように)。
	if _, err := exec.LookPath(cfg.SSHExe); err != nil {
		a.say("ssh が見つかりません: %s", cfg.SSHExe)
		return 1
	}
	if st, err := os.Stat(cfg.KeyFile); err != nil || st.IsDir() {
		a.say("SSH の秘密鍵が見つかりません: %s", cfg.KeyFile)
		return 1
	}

	// stop / destroy からの中止の合図を見張り、届いたら進行中の待ちや ssh もすぐ打ち切る。
	runCtx, stopRun := context.WithCancel(ctx)
	defer stopRun()
	s := &starter{App: a, ctx: runCtx, parent: ctx, cancelMark: a.readCancel()}
	go func() {
		for sleepCtx(runCtx, a.cfg.wait(time.Second)) {
			if a.readCancel() != s.cancelMark {
				stopRun()
				return
			}
		}
	}()

	// 二重起動を防ぐ。
	lock, err := tryLock(cfg.startLockPath())
	if errors.Is(err, errLockBusy) {
		a.say("別の起動処理が進行中です")
		return 1
	}
	if err != nil {
		a.say("ロックを作れません: %s", cfg.startLockPath())
		return 1
	}
	defer lock.Unlock()
	defer s.cleanup() // ロックを持ったまま後始末する
	return s.run()
}

// cancelled は中断(Ctrl+C など)か、stop / destroy からの中止の合図があったかどうか。
func (s *starter) cancelled() bool {
	return s.ctx.Err() != nil || s.readCancel() != s.cancelMark
}

// cancelRC は中止の理由を表示して終了コードを返す。
func (s *starter) cancelRC() int {
	if s.parent.Err() != nil {
		s.say("中断されました")
		return 130
	}
	s.say("停止が要求されました")
	return 1
}

func (s *starter) snooze(d time.Duration) bool { return sleepCtx(s.ctx, s.cfg.wait(d)) }

func (s *starter) run() int {
	cfg := s.cfg
	svc := cfg.svc()
	consoleURL := cfg.consoleURL()
	bg := context.Background()

	// --- すでにあるインスタンスを使う ---
	// 停止の要求が出ていたら、既存のインスタンスには何もしない(再開も破棄もしない)。
	l, err := s.listRetry(s.ctx)
	if err != nil {
		if s.ctx.Err() != nil {
			return s.cancelRC()
		}
		s.say("インスタンスの一覧を取得できませんでした")
		return 1
	}
	if s.cancelled() {
		return s.cancelRC()
	}
	mine := l.mine()
	if cfg.spares() {
		return s.runSpares(mine)
	}
	if len(mine) > 1 {
		s.say("label=%s のインスタンスが複数あります。「破棄」を実行してからやり直してください:", cfg.Label)
		for _, i := range mine {
			s.say("  %s %s %s", i.ID, i.actual(), i.intended())
		}
		return 1
	}
	if len(mine) == 1 {
		cur := mine[0]
		exists := true
		// 停止の途中なら、止まりきるまで待つ(最大 90 秒)
		if cur.IntendedStatus == "stopped" && cur.ActualStatus != "exited" {
			s.say("インスタンス %s が停止の途中なので、止まるのを待ちます", cur.ID)
			deadline := time.Now().Add(cfg.wait(90 * time.Second))
			for time.Now().Before(deadline) {
				if s.cancelled() {
					return s.cancelRC()
				}
				s.snooze(3 * time.Second)
				l2, err := s.list(s.ctx, 20*time.Second)
				if err != nil {
					continue
				}
				m := l2.mine()
				if len(m) == 0 {
					exists = false
					break
				}
				cur = m[0]
				if cur.ActualStatus == "exited" {
					break
				}
			}
		}
		if s.cancelled() {
			return s.cancelRC()
		}
		if exists {
			// 結果が不明な借りる要求の記録が、このインスタンスが見えていても残っているのは、このインスタンスが
			// 要求より前からあったとき(停止中の予備)。要求が遅れて通ると 2 台が同時に動くので、
			// 動いているものをそのまま使う場合のほかは、確認できるまで何もしない。
			inUse := cur.IntendedStatus != "stopped" && cfg.matchesGPU(cur.GPUName)
			known, _ := s.pendingKnown()
			if left, ok := s.pendingLeft(time.Now()); ok && known[cur.ID] && !inUse {
				s.sayPending(left, true)
				s.say("確認が取れるまで、起動する操作はできません。")
				return 1
			}
		}
		if exists && !cfg.matchesGPU(cur.GPUName) {
			// 選んでいる GPU と違う種類のインスタンスが残っている。黙って再開も破棄もせず、尋ねてから借り直す。
			id, want := cur.ID, cfg.gpuLabel()
			s.say("いまあるインスタンス %s の GPU は %s です(選んでいる GPU: %s)", id, cur.GPUName, want)
			if s.confirmSwitch == nil || !s.confirmSwitch(cur.GPUName, want) {
				s.say("何も変更していません。GPU を切り替えるには、「破棄」を実行してから、もう一度起動してください。%s", cfg.keepGPUHint(cur.GPUName))
				if cur.IntendedStatus != "stopped" {
					s.say("【注意】インスタンス %s は動いたままで、GPU の課金が続いています。使わないときは「停止」を実行してください", id)
				}
				return rcDeclined
			}
			if s.cancelled() {
				return s.cancelRC()
			}
			// 尋ねている間に状態が変わっていないかを確かめる(ほかの PC からの操作など)。
			// 変わっていたら、何も破棄せずにやめる。
			l2, err := s.listRetry(s.ctx)
			if err != nil {
				if s.ctx.Err() != nil {
					return s.cancelRC()
				}
				s.say("インスタンスの一覧を取得できませんでした。何も変更していません")
				return rcDeclined
			}
			if s.cancelled() {
				return s.cancelRC()
			}
			if m := l2.mine(); len(m) != 1 || m[0].ID != id {
				s.say("確認の間にインスタンスの状態が変わりました。何も変更していません。状態を確かめてから、もう一度始めてください")
				return rcDeclined
			}
			s.say("インスタンス %s を破棄して、%s を新しく借ります", id, want)
			if !s.destroyVerified(bg, id) {
				s.say("【警告】破棄を確認できませんでした。確認してください: %s", consoleURL)
				return 1
			}
			// 破棄した後に、同じラベルのインスタンスが残っていたら借りない(2 台になるのを防ぐ)。
			l3, err := s.listRetry(bg)
			if err != nil {
				s.say("インスタンスの一覧を取得できませんでした。確認してください: %s", consoleURL)
				return 1
			}
			if m := l3.mine(); len(m) != 0 {
				s.say("【警告】label=%s のインスタンスがほかに見つかったため、新しく借りません。確認してください: %s", cfg.Label, consoleURL)
				return 1
			}
			exists = false
		}
		if exists {
			id := cur.ID
			switch {
			case cur.stopped():
				// 停止中 → 再開する
				s.say("停止中のインスタンス %s を再開します(%sかかります)", id, tr(svc.ResumeHint))
				if s.cancelled() {
					return s.cancelRC()
				}
				s.ownID, s.ownKind = id, "resumed"
				s.setActive(id)
				// 起動をはっきり断られたとき(GPU が他の利用者に使われているとき)は、待たずに借り直す。
				// それ以外の失敗は、要求が通っていることがあるので、起動するかどうかを待って確かめる。
				startErr := s.requestStart(id)
				if errors.Is(startErr, errNoFunds) {
					// 借り直しても同じ理由で断られるので、破棄しない(終了時の後始末で、止まっていることを確かめる)。
					s.say("残高が足りないため、再開できませんでした。チャージしてから、もう一度起動してください: %s", svc.BillingURL)
					return 1
				}
				refused := errors.Is(startErr, errStartRefused)
				if refused && svc.StartQueues {
					// 断られた要求は順番待ちとして残り、GPU が空くとひとりでに起動する。
					// 後始末でも、停止ではなく破棄する。
					s.ownKind = "refused"
				}
				if !refused && s.prepare(id, cfg.ResumeTimeoutSec, false) && !s.cancelled() {
					s.ready = true
					s.say("準備完了(再開): インスタンス %s", id)
					s.say("GPU を使わない状態が続くと自動で停止します(時間の設定は、このインスタンスを借りたときの値のまま)")
					return 0
				}
				if s.cancelled() {
					return s.cancelRC() // 後始末で停止する(順番待ちが残るサービスで断られたときは破棄する)
				}
				if !refused && s.failKind == "local" {
					s.say("手元の問題のため中止します")
					return 1
				}
				// GPU が他の利用者に使われていると再開できない。待たずに破棄して借り直す。
				s.sayRefusal(startErr)
				s.say("再開できませんでした(GPU が他の利用者に使われている可能性があります)。破棄して新しく借ります")
				if !s.destroyVerified(bg, id) {
					s.say("【警告】破棄を確認できませんでした。確認してください: %s", consoleURL)
					return 1
				}
				s.ownID, s.ownKind = "", ""
			case cur.IntendedStatus != "stopped" && (cur.ActualStatus == "running" || cur.ActualStatus == "loading" || cur.ActualStatus == "created"):
				// 動いている → そのまま使う
				s.say("動作中のインスタンス %s (%s) を使います", id, cur.actual())
				s.setActive(id)
				if s.prepare(id, cfg.BootTimeoutSec, false) && !s.cancelled() {
					s.ready = true
					s.say("準備完了: インスタンス %s", id)
					return 0
				}
				if s.cancelled() {
					return s.cancelRC() // このインスタンスは止めない(止めるのは合図を出した側)
				}
				s.say("動作中のインスタンスを使えませんでした。「停止」か「破棄」を実行してからやり直してください")
				return 1
			default:
				// 使えない状態で残っている → 破棄して借り直す
				s.say("使えない状態のインスタンス %s (%s) が残っているので破棄します", id, cur.actual())
				if !s.destroyVerified(bg, id) {
					s.say("【警告】破棄を確認できませんでした。確認してください: %s", consoleURL)
					return 1
				}
			}
		}
	}

	rc, _ := s.rentNew(true)
	return rc
}

// rentRetryWait は、空きが無くて借りられなかったとき(候補が見つからなかったときと、借りる要求を断られたとき)に、
// 探し直すまでの待ち時間。
const rentRetryWait = 5 * time.Second

// sayRefusal は、再開を断られたときの応答を表示する(断られた理由を、あとから記録で確かめられるように)。
func (s *starter) sayRefusal(err error) {
	if reply := refusalReply(err); reply != "" && s.cfg.svc().ShowRefusal {
		s.say("  応答: %s", truncate(reply, 200))
	}
}

// rentNew は新しく借りて準備する。
// retry が true のときは、空きが無くて借りられなかったら、少し待って探し直す(サービスごとに決めた回数まで)。
// すぐに試せるほかの手段が呼び出し側にあるときは false にする。
// noGPU は、借りられる候補が無かったか、どの候補でも準備できなかったとき true(ほかの手段を試す余地がある)。
func (s *starter) rentNew(retry bool) (rc int, noGPU bool) {
	retries := 0
	if _, ok := s.api.(restocker); ok && retry {
		retries = s.cfg.svc().RentRetries
	}
	for n := 0; ; n++ {
		rc, noGPU, again := s.rentOnce(n >= retries)
		if !again || n >= retries {
			return rc, noGPU
		}
		if s.cancelled() {
			return s.cancelRC(), false
		}
		s.say("%d 秒待って、もう一度探します(%d/%d 回目)", int(rentRetryWait/time.Second), n+1, retries)
		if !s.snooze(rentRetryWait) {
			return s.cancelRC(), false
		}
	}
}

// rentOnce は候補を 1 回探して、借りて準備する(月額の見込みが安い順に最大3件試す)。
// again は、空きが無いという理由だけで何も借りられなかったとき true(少し待って探し直してよい)。
// last は、これが最後の試みかどうか(探し直すときは、あきらめたときの案内を出さない)。
func (s *starter) rentOnce(last bool) (rc int, noGPU, again bool) {
	cfg := s.cfg
	svc := cfg.svc()
	consoleURL := cfg.consoleURL()
	bg := context.Background()
	end := func(rc int) (int, bool, bool) { return rc, false, false }
	// soldOut は、直前の検索か借りる要求が、空きが無いという理由で終わったかどうか。
	soldOut := func() bool {
		r, ok := s.api.(restocker)
		return ok && r.soldOut()
	}
	created := false // 借りられたものがある(使えずに破棄したものを含む)
	noStock := false // 空きが無いという理由で、借りる要求を断られた

	if s.cancelled() {
		return end(s.cancelRC())
	}
	if left, ok := s.pendingLeft(time.Now()); ok {
		// 前回の借りる要求が通っているかもしれない。確認できるまでは重ねて借りない。
		s.sayPending(left, len(s.keep) != 0)
		s.say("確認が取れるまで、新しく借りる操作はできません。")
		return end(1)
	}
	bad, err := s.loadBadMachines(time.Now())
	if err != nil {
		s.say("避けるマシンの記録を読めません: %s", cfg.badMachinesPath())
		return end(1)
	}
	if svc.StorageCap {
		s.say("GPU を探しています(上限: GPU $%s/時、ディスク $%s/GB・月)", cfg.MaxPrice, cfg.MaxStoragePrice)
	} else {
		s.say("GPU を探しています(上限: GPU $%s/時)", cfg.MaxPrice)
	}
	offers, err := s.api.SearchOffers(s.ctx, 120*time.Second)
	if err != nil {
		if s.ctx.Err() != nil {
			return end(s.cancelRC())
		}
		s.say("GPU の検索に失敗しました")
		return end(1)
	}
	cands := rankOffers(offers, bad, cfg, 3)
	if len(cands) == 0 {
		if ex, ok := s.api.(offerExplainer); ok && ex.whyNoOffers() != "" {
			s.say("%s", ex.whyNoOffers())
		}
		if soldOut() && !last {
			return 1, true, true
		}
		s.say("条件に合う GPU が見つかりませんでした。%s", tr(svc.NoOfferHint))
		return 1, true, false
	}
	onstart, err := bootPayload(cfg)
	if err != nil {
		// 置き換え残しがあるとウォッチドッグが動かない。借りる前に止める。
		s.say("自動停止の設定を組み立てられませんでした(プログラムの不具合です)。中止します")
		return end(1)
	}
	// 借りる前からあるインスタンス。借りる要求の結果が分からなかったときに、これらを結果と取り違えない。
	var keepIDs []string
	for id := range s.keep {
		keepIDs = append(keepIDs, id)
	}
	sort.Strings(keepIDs)

	for _, o := range cands {
		if s.cancelled() {
			return end(s.cancelRC())
		}
		geo := o.Geolocation
		if geo == "" {
			geo = "?"
		}
		s.say("借ります: %s  $%.3f/時  %s  (停止中のディスク料金: 月 $%.2f)", o.GPUName, o.DphTotal, geo, o.StorageCost*float64(cfg.DiskGB))
		// 要求を出す前に記録を作る。結果が分からないまま終わっても、次の操作がそれを知ることができる。
		if err := s.markPending(o.ID, time.Now(), keepIDs...); err != nil {
			s.say("記録を書き込めないため、借りる操作を中止します: %s", cfg.pendingPath())
			return end(1)
		}
		s.createPending = true
		// 借りる要求は途中で打ち切らない(中断されても、結果を受け取ってから後始末する)。
		verdict, id, raw := s.api.Create(bg, 120*time.Second, o.ID, onstart)
		switch verdict {
		case createRefused:
			s.createPending = false
			s.clearPending()
			_ = os.WriteFile(cfg.createLogPath(), []byte(raw+"\n"), 0o600)
			if svc.ShowRefusal {
				s.say("  応答: %s", truncate(raw, 200))
			}
			noStock = noStock || soldOut()
			s.say("借りられませんでした。次の候補を試します")
			continue
		case createUnknown:
			// 応答が取れなかっただけで、実際には借りられていることがある。1分ほど一覧を確かめる。
			_ = os.WriteFile(cfg.createLogPath(), []byte(raw+"\n"), 0o600)
			s.say("借りられたか分からないので確認しています")
			s.say("  応答: %s", truncate(raw, 200))
			for n := 0; n < 6 && !s.cancelled(); n++ {
				s.snooze(10 * time.Second)
				after, err := s.list(s.ctx, 20*time.Second)
				if err != nil {
					continue
				}
				for _, i := range after.mine() {
					if !s.keep[i.ID] { // 借りる前からあるものは、この要求の結果ではない
						s.ownID, s.ownKind = i.ID, "new"
						break
					}
				}
				if s.ownID != "" {
					break
				}
			}
			// 見つからなくても、後から現れるかもしれないので次は借りない(終了時にもう一度確かめる)
			if s.ownID == "" {
				if s.parent.Err() != nil {
					return end(s.cancelRC())
				}
				s.say("借りられたか確認できませんでした。確認してください: %s", consoleURL)
				return end(1)
			}
		default:
			s.ownID, s.ownKind = id, "new"
		}
		created = true
		s.createPending = false
		s.clearPending() // どのインスタンスか分かったので、以後は ID で後始末できる
		s.setActive(s.ownID)
		if s.hostKeyByID() {
			// 停止中のインスタンスのホスト鍵は残し、もう無いインスタンスの分だけ取り除く
			_ = pruneKnownHosts(cfg.KnownHosts, s.keep)
		} else {
			_ = os.WriteFile(cfg.KnownHosts, nil, 0o600) // 新しいインスタンスなので、ホスト鍵の記録を作り直す
		}
		s.say("インスタンス %s の起動を待っています(%sかかります)", s.ownID, tr(svc.BootHint))
		if !s.swapSlow(o, onstart, keepIDs) {
			return end(1) // 後始末は終了時に行う
		}
		if s.prepare(s.ownID, cfg.BootTimeoutSec, true) && !s.cancelled() {
			s.ready = true
			s.rented = o.GPUName
			s.say("準備完了: %s  $%.3f/時  (インスタンス %s)", o.GPUName, o.DphTotal, s.ownID)
			s.say("GPU が %d 分使われないか、起動から %d 時間経つと自動で停止します", cfg.IdleLimitMin, cfg.MaxHours)
			return end(0)
		}
		if s.cancelled() {
			return end(s.cancelRC()) // 破棄は終了時の後始末で行う
		}
		if s.failKind == "local" {
			s.say("手元の問題のため中止します")
			return end(1)
		}
		s.say("このインスタンスは使えないので破棄します")
		if err := s.appendBadMachine(o.MachineID, time.Now()); err != nil { // しばらくこのマシンは避ける
			s.say("避けるマシンの記録に書き込めませんでした: %s", cfg.badMachinesPath())
		}
		if !s.destroyVerified(bg, s.ownID) {
			s.say("【警告】インスタンス %s の破棄を確認できませんでした。確認してください: %s", s.ownID, consoleURL)
			return end(1) // 残っているかもしれないので、次は借りない
		}
		s.ownID, s.ownKind = "", ""
	}

	if noStock && !created && !last {
		return 1, true, true
	}
	s.say("どの候補でも準備できませんでした")
	return 1, true, false
}

// --- 起動の遅いインスタンスの借り直し ---

// slowBootSwaps は、起動が遅いときに別の場所で借り直す回数の上限。最後に借りたものは、遅くても待つ。
const slowBootSwaps = 2

// bootedWithin は、インスタンス id が until までに起動する(SSH の接続先が割り当たる)かどうかを見る。
// until を過ぎていても、1 回は問い合わせる。
//   - at: 起動していれば、その接続先(起動していなければ nil)
//   - slow: 起動していないことを、最後の問い合わせで確かめた(問い合わせに失敗しただけなら false)
//   - where: 最後に見えた場所(分からなければ空)
func (s *starter) bootedWithin(id string, until time.Time) (at *addr, slow bool, where string) {
	for {
		if s.cancelled() {
			return nil, false, where
		}
		inst, err := s.api.ShowInstance(s.ctx, 20*time.Second, id)
		slow = false
		if err == nil && inst != nil {
			where = strings.TrimSpace(inst.Geolocation)
			if h := strings.TrimSpace(inst.PublicIP); inst.ActualStatus == "running" && inst.IntendedStatus == "running" && inst.sshPort() > 0 && reHost.MatchString(h) {
				return &addr{h, inst.sshPort()}, false, where
			}
			slow = true
		}
		if !time.Now().Before(until) {
			return nil, slow, where
		}
		s.snooze(2 * time.Second)
	}
}

// swapSlow は、新しく借りたインスタンス(ownID)の起動が遅いときに、別の場所で借り直して乗り換える。
// 先に別の場所で借りてから、遅いほうを破棄する(借りられなければ、いまのインスタンスをそのまま待つ)。
// 起動が遅いのは、たいてい割り当てられたマシンの側の事情なので、同じ場所は避けて借りる。
// 借り直しは、借りる要求 1 回(rentNew の候補 1 つ)につき slowBootSwaps 回まで。
// ここで待った分と、確かめた接続先は、s.boot に入れて prepare に引き継ぐ。起動待ちの数え方は次のとおり。
//   - 起点は、インスタンスごとに 1 回だけ決める(待ち始めたとき。借り直したものは、借りられたとき)
//   - 起動待ちの上限(BOOT_TIMEOUT_SEC)を過ぎていたら、借り直さない(見切るかどうかは prepare が決める)
//   - prepare は、上限を過ぎていても、1 回は状態を確かめてから見切る
//
// 戻り値が false なら、これ以上は進めない(後始末は終了時に行う)。
func (s *starter) swapSlow(o Offer, boot string, keepIDs []string) bool {
	cfg := s.cfg
	s.boot = bootHead{}
	rel, can := s.api.(relocator)
	// 見切りが起動待ちの上限以上なら、借り直す前に上限に達する。
	if !can || cfg.SlowBootSec <= 0 || cfg.SlowBootSec >= cfg.BootTimeoutSec {
		return true
	}
	bg := context.Background()
	slowAfter := cfg.wait(time.Duration(cfg.SlowBootSec) * time.Second)
	giveUpAfter := cfg.wait(time.Duration(cfg.BootTimeoutSec) * time.Second)
	var avoid []string
	for n := 0; n < slowBootSwaps; n++ {
		if s.boot.id != s.ownID {
			s.boot = bootHead{id: s.ownID, since: time.Now()}
		}
		since := s.boot.since
		at, slow, where := s.bootedWithin(s.ownID, since.Add(slowAfter))
		if at != nil {
			s.boot.up, s.boot.host, s.boot.port = true, at.host, at.port
			return true
		}
		if !slow || s.cancelled() || time.Since(since) >= giveUpAfter {
			return true
		}
		if where != "" {
			avoid = append(avoid, where)
		}
		s.say("起動に %d 秒以上かかっているので、別の場所で借り直します", cfg.SlowBootSec)
		// いまのインスタンスは、この要求の結果ではない。結果が分からなかったときに取り違えないよう、記録に残す。
		known := append(append([]string{}, keepIDs...), s.ownID)
		if err := s.markPending(o.ID, time.Now(), known...); err != nil {
			s.say("記録を書き込めないため、借り直さずに起動を待ちます: %s", cfg.pendingPath())
			return true
		}
		s.createPending = true
		// 借りる要求を出す前なら、中止の合図で打ち切る。出した後は打ち切らない
		// (中断されても、結果を受け取ってから後始末する)。
		verdict, id, place, raw := rel.CreateElsewhere(s.ctx, 120*time.Second, o.ID, boot, avoid)
		switch verdict {
		case createRefused:
			s.createPending = false
			s.clearPending()
			if s.cancelled() {
				return true
			}
			_ = os.WriteFile(cfg.createLogPath(), []byte(raw+"\n"), 0o600)
			s.say("別の場所では借りられなかったので、このまま起動を待ちます")
			return true
		case createUnknown:
			// 借りられているかもしれない。2 台目が残らないよう、ここで止めて後始末に任せる。
			_ = os.WriteFile(cfg.createLogPath(), []byte(raw+"\n"), 0o600)
			s.say("借り直せたか分からないので、中止します")
			s.say("  応答: %s", truncate(raw, 200))
			return false
		}
		s.createPending = false
		s.clearPending()
		s.oldID, s.ownID = s.ownID, id
		s.boot = bootHead{id: id, since: time.Now()}
		s.setActive(s.ownID)
		if place == "" {
			place = "?"
		}
		s.say("借り直しました(%s)。起動の遅いインスタンス %s を破棄します", place, s.oldID)
		if !s.destroyVerified(bg, s.oldID) {
			s.say("【警告】インスタンス %s の破棄を確認できませんでした。確認してください: %s", s.oldID, cfg.consoleURL())
			return false // 終了時にもう一度破棄を試みる
		}
		s.oldID = ""
		if s.cancelled() {
			return true
		}
		s.say("インスタンス %s の起動を待っています(%sかかります)", s.ownID, tr(cfg.svc().BootHint))
	}
	return true
}

// --- 停止中のインスタンスを複数持つ動き方(USE_SPARES) ---
//
// 停止中のインスタンスを GPU の種類ごとに残しておき、選んでいる GPU のインスタンスの再開を断られたら、
// 新しく借りる前に、ほかの停止中のインスタンスを順に再開してみる。
// 同時に動かすのは1台だけ。起動を断られたことがすぐ分かるサービス(service.Spares)だけで使う。
// 断られた起動の要求が順番待ちとして残るサービス(service.StartQueues)では、断られたインスタンスは残さずに破棄する。

// resumeSpare の結果。
const (
	resumeReady   = iota // 準備できた
	resumeRefused        // 起動を断られた(インスタンスは停止中のまま残っている)
	resumeGone           // 使えなかったので破棄した(または、もう無かった)
	resumeAbort          // これ以上は進めない(終了コードは abortRC)
)

func (s *starter) runSpares(mine []Instance) int {
	cfg := s.cfg
	bg := context.Background()
	consoleURL := cfg.consoleURL()
	s.spare = true
	s.keep = map[string]bool{}

	var live, idle []Instance
	for _, i := range mine {
		if i.stopped() {
			idle = append(idle, i)
		} else {
			live = append(live, i)
		}
	}
	if len(live) > 1 {
		s.say("label=%s のインスタンスのうち、停止していないものが複数あります。「停止」か「破棄」を実行してからやり直してください:", cfg.Label)
		for _, i := range live {
			s.say("  %s %s %s", i.ID, i.actual(), i.intended())
		}
		return 1
	}
	if len(live) == 1 {
		cur, exists := live[0], true
		id := cur.ID
		// 停止の途中なら、止まりきるまで待つ(最大 90 秒)
		if cur.IntendedStatus == "stopped" {
			s.say("インスタンス %s が停止の途中なので、止まるのを待ちます", id)
			deadline := time.Now().Add(cfg.wait(90 * time.Second))
			for time.Now().Before(deadline) && !cur.stopped() {
				if s.cancelled() {
					return s.cancelRC()
				}
				s.snooze(3 * time.Second)
				l2, err := s.list(s.ctx, 20*time.Second)
				if err != nil {
					continue
				}
				i := l2.find(id)
				if i == nil {
					exists = false
					break
				}
				cur = *i
			}
		}
		if s.cancelled() {
			return s.cancelRC()
		}
		switch {
		case !exists:
		case cur.stopped():
			idle = append(idle, cur)
		case cur.IntendedStatus != "stopped" && (cur.ActualStatus == "running" || cur.ActualStatus == "loading" || cur.ActualStatus == "created"):
			// 動いている → そのまま使う(選んでいる GPU と違っても、止めて切り替えることはしない)
			if !cfg.matchesGPU(cur.GPUName) {
				s.say("動作中のインスタンス %s の GPU は %s です(選んでいる GPU: %s)。切り替えるには、「停止」を実行してから起動してください", id, cur.GPUName, cfg.gpuLabel())
			}
			s.say("動作中のインスタンス %s (%s) を使います", id, cur.actual())
			s.setActive(id)
			if s.prepare(id, cfg.BootTimeoutSec, false) && !s.cancelled() {
				s.ready = true
				s.say("準備完了: インスタンス %s", id)
				return 0
			}
			if s.cancelled() {
				return s.cancelRC() // このインスタンスは止めない(止めるのは合図を出した側)
			}
			s.say("動作中のインスタンスを使えませんでした。「停止」か「破棄」を実行してからやり直してください")
			return 1
		default:
			s.say("使えない状態のインスタンス %s (%s) が残っているので破棄します", id, cur.actual())
			if !s.destroyVerified(bg, id) {
				s.say("【警告】破棄を確認できませんでした。確認してください: %s", consoleURL)
				return 1
			}
		}
	}

	if left, ok := s.pendingLeft(time.Now()); ok {
		// 直前の借りる要求が通っているかもしれない。停止中のインスタンスを再開すると、遅れて現れたインスタンスと
		// 2 台が同時に動くおそれがあるので、確認できるまでは起動しない。
		s.sayPending(left, len(idle) != 0)
		s.say("確認が取れるまで、起動する操作はできません。")
		return 1
	}

	// 停止中のインスタンスを、選んでいる GPU のもの(own)と、それ以外(others)に分ける。
	// それ以外は、料金の安い種類から試す。
	var own, others []Instance
	for _, i := range idle {
		s.keep[i.ID] = true
		if cfg.matchesGPU(i.GPUName) {
			own = append(own, i)
		} else {
			others = append(others, i)
		}
	}
	sort.SliceStable(others, func(a, b int) bool { return cheaperSpare(&others[a], &others[b]) })

	refused := map[string]bool{}
	// resumeAny は list を順に再開してみる。準備できたか、これ以上進めなくなったら done = true。
	resumeAny := func(list []Instance) (done bool, rc int) {
		for _, c := range list {
			switch s.resumeSpare(c) {
			case resumeReady:
				return true, 0
			case resumeAbort:
				return true, s.abortRC
			case resumeRefused:
				refused[c.ID] = true
			default:
				delete(s.keep, c.ID)
			}
		}
		return false, 0
	}

	if done, rc := resumeAny(own); done {
		return rc
	}
	// 選んでいる GPU のインスタンスを再開できなかったときは、借りる前に、ほかの停止中のインスタンスを試す。
	// 選んでいる GPU のインスタンスがまだ無いときは、先に新しく借りる(GPU を切り替えたときは、こうして増える)。
	tried := false
	if len(own) > 0 && len(others) > 0 {
		s.say("選んでいる GPU(%s)のインスタンスを再開できなかったので、停止中のほかのインスタンスを試します", cfg.gpuLabel())
		tried = true
		if done, rc := resumeAny(others); done {
			return rc
		}
	}
	if len(own) > 0 {
		s.say("停止中のインスタンスはどれも再開できなかったので、新しく借ります")
	}
	// 借りられなかったときに試せる停止中のインスタンスが残っているなら、探し直さずにそちらへ進む。
	rc, noGPU := s.rentNew(tried || len(others) == 0)
	if rc == 0 {
		// 新しく借りられたので、再開を断られたインスタンスのうち、借りたのと同じ種類の GPU のものは破棄する
		// (同じ GPU を 2 台持たない。種類の違うものは残す)。
		for _, c := range own {
			if !refused[c.ID] || !sameGPU(c.GPUName, s.rented) || s.cancelled() {
				continue
			}
			s.say("再開を断られたインスタンス %s は、同じ GPU を新しく借りたので破棄します", c.ID)
			if s.destroyVerified(s.ctx, c.ID) {
				delete(s.keep, c.ID)
			} else if !s.cancelled() {
				s.say("【注意】インスタンス %s の破棄を確認できませんでした(停止中のディスク料金が掛かり続けます)。あとで「破棄」を実行してください", c.ID)
			}
		}
		if s.cancelled() {
			// 準備は終わっているが、この片付けの間に中止の合図が届いた。借りた GPU を動かしたままにしない
			// (終了時の後始末で停止する)。
			s.ready = false
			s.ownKind = "prepared"
			return s.cancelRC()
		}
		if n := len(s.keep); n > 0 {
			s.say("停止中のインスタンス %d 台は、次回のために残しています(1 台ごとにディスク料金が掛かります)", n)
		}
		return 0
	}
	if !noGPU || tried || len(others) == 0 || s.cancelled() {
		return rc
	}
	s.say("新しく借りられなかったので、停止中のほかのインスタンスを試します")
	if done, rc := resumeAny(others); done {
		return rc
	}
	s.say("どのインスタンスも起動できませんでした")
	return 1
}

// requestStart は、停止中のインスタンス id の起動を要求する。
// 断られた要求が順番待ちとして残るサービスでは、途中で中止されても応答を最後まで受け取る
// (断られたかどうかが分からないまま終わると、順番待ちの残ったインスタンスを、停止中のものとして残してしまう)。
func (s *starter) requestStart(id string) error {
	if s.cfg.svc().StartQueues {
		return s.api.SetState(context.Background(), 30*time.Second, id, "running")
	}
	return s.api.SetState(s.ctx, 120*time.Second, id, "running")
}

// hostKeyByID は、新しく借りたときに、ホスト鍵の記録を作り直さずに、もう無いインスタンスの分だけ取り除くかどうか。
// 停止中のインスタンスを複数持つときは、残しておくインスタンスのホスト鍵を消さない。
func (s *starter) hostKeyByID() bool { return s.spare }

// sameGPU は、GPU の種類の名前が同じかどうか(どちらかが空なら、同じとはみなさない)。
func sameGPU(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	return a != "" && strings.EqualFold(a, b)
}

// cheaperSpare は、停止中のインスタンス a を b より先に試すかどうか。
// 動かしたときの料金の安い順。料金の分からないものは後ろに回し、画面で選べる種類の並び順、ID の順で決める。
func cheaperSpare(a, b *Instance) bool {
	pa, pb := a.DphTotal > 0, b.DphTotal > 0
	switch {
	case pa != pb:
		return pa
	case pa && a.DphTotal != b.DphTotal:
		return a.DphTotal < b.DphTotal
	}
	if ra, rb := gpuRank(a.GPUName), gpuRank(b.GPUName); ra != rb {
		return ra < rb
	}
	return a.ID < b.ID
}

// resumeSpare は停止中のインスタンス c を再開して準備する。
// 起動を断られたインスタンスは破棄せずに残す(次は再開できるかもしれない)。
// ただし、断られた要求が順番待ちとして残るサービスでは破棄する。
func (s *starter) resumeSpare(c Instance) int {
	cfg := s.cfg
	svc := cfg.svc()
	bg := context.Background()
	id := c.ID
	abort := func(rc int) int {
		s.abortRC = rc
		return resumeAbort
	}
	gpu := c.GPUName
	if gpu == "" {
		gpu = "GPU"
	}
	s.say("停止中のインスタンス %s(%s)を再開します(%sかかります)", id, gpu, tr(svc.ResumeHint))
	if s.cancelled() {
		return abort(s.cancelRC())
	}
	s.ownID, s.ownKind = id, "resumed"
	s.setActive(id)
	startErr := s.requestStart(id)
	if errors.Is(startErr, errNoFunds) {
		// どのインスタンスでも同じ理由で断られるので、ここでやめる(終了時の後始末で、止まっていることを確かめる)。
		s.say("残高が足りないため、再開できませんでした。チャージしてから、もう一度起動してください: %s", svc.BillingURL)
		return abort(1)
	}
	if errors.Is(startErr, errStartRefused) && svc.StartQueues {
		// 断られた要求は順番待ちとして残り、GPU が空くとひとりでに起動する(誰も使っていないのに課金が始まる)。
		// 順番待ちを取り消せることを確かめられていないので、このインスタンスは残さずに破棄する。
		s.ownKind = "refused" // 破棄を確認できずに終わるときは、後始末でもう一度破棄する
		s.sayRefusal(startErr)
		s.say("再開を断られました(GPU がほかの利用者に使われています)。%s では、断られた再開が後からひとりでに始まるので、このインスタンスは破棄します", svc.Name)
		if !s.destroyVerified(bg, id) {
			s.say("【警告】破棄を確認できませんでした。確認してください: %s", cfg.consoleURL())
			return abort(1)
		}
		s.ownID, s.ownKind = "", ""
		return resumeGone
	}
	if errors.Is(startErr, errStartRefused) {
		// 断られたので動いていないはずだが、残しておくインスタンスなので、停止中のままであることを確かめる。
		inst, err := s.api.ShowInstance(s.ctx, 20*time.Second, id)
		switch {
		case err == nil && inst == nil:
			s.ownID, s.ownKind = "", ""
			s.say("インスタンス %s は、もうありませんでした", id)
			return resumeGone
		case err == nil && inst.stopped():
		default:
			if s.cancelled() {
				return abort(s.cancelRC()) // 後始末で停止する
			}
			if !s.stopVerified(bg, id) {
				s.say("【警告】インスタンス %s が停止していることを確認できませんでした", id)
				return abort(1) // 後始末で、もう一度停止を試み、だめなら破棄する
			}
		}
		s.ownID, s.ownKind = "", ""
		s.sayRefusal(startErr)
		s.say("再開を断られました(GPU がほかの利用者に使われています)。このインスタンスは停止中のまま残します")
		return resumeRefused
	}
	if s.prepare(id, cfg.ResumeTimeoutSec, false) && !s.cancelled() {
		s.ready = true
		price := ""
		if c.DphTotal > 0 {
			price = trf("  $%.3f/時", c.DphTotal)
		}
		s.say("準備完了(再開): %s%s  (インスタンス %s)", gpu, price, id)
		if !cfg.matchesGPU(c.GPUName) {
			s.say("選んでいる GPU(%s)とは違う種類のインスタンスを起動しました", cfg.gpuLabel())
		}
		s.say("GPU を使わない状態が続くと自動で停止します(時間の設定は、このインスタンスを借りたときの値のまま)")
		return resumeReady
	}
	if s.cancelled() {
		return abort(s.cancelRC()) // 後始末で停止する
	}
	if s.failKind == "local" {
		s.say("手元の問題のため中止します")
		return abort(1)
	}
	// 起動の要求は通ったのに使えなかった。残しても次も使えないので破棄する。
	s.say("再開できませんでした。このインスタンスは破棄します")
	if !s.destroyVerified(bg, id) {
		s.say("【警告】破棄を確認できませんでした。確認してください: %s", cfg.consoleURL())
		return abort(1)
	}
	s.ownID, s.ownKind = "", ""
	return resumeGone
}

// pruneKnownHosts は、ホスト鍵の記録から、keep に無いインスタンスの行を取り除く
// (ホスト鍵をインスタンスの ID で覚えるサービス用。writeSSHConf の HostKeyAlias と同じ名前で見分ける)。
// 見分けられない行は残す。
func pruneKnownHosts(path string, keep map[string]bool) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		names, _, _ := strings.Cut(strings.TrimSpace(line), " ")
		drop := false
		for _, h := range strings.Split(names, ",") {
			if id, ok := strings.CutPrefix(h, "katago-gaas-"); ok && !keep[id] {
				drop = true
			}
		}
		if !drop {
			out = append(out, line)
		}
	}
	text := strings.Join(out, "\n")
	if text != "" {
		text += "\n"
	}
	return os.WriteFile(path, []byte(text), 0o600)
}

// cleanup は準備が完了しなかったときの後始末。中断の合図とは無関係に最後まで進む。
func (s *starter) cleanup() {
	if s.ready {
		return
	}
	bg := context.Background()
	consoleURL := s.cfg.consoleURL()
	if s.oldID != "" {
		// 別の場所で借り直した後、前のインスタンスの破棄を確かめられていない。
		s.say("起動の遅かったインスタンス %s を破棄します", s.oldID)
		if s.destroyVerified(bg, s.oldID) {
			s.say("破棄を確認しました")
		} else {
			s.say("【警告】破棄を確認できませんでした。必ず確認してください: %s", consoleURL)
		}
	}
	switch {
	case s.ownID != "" && s.ownKind == "refused":
		// 再開を断られたインスタンス。再開の要求が順番待ちとして残っているので、停止ではなく破棄する。
		s.say("再開を断られたインスタンス %s は、後からひとりでに起動することがあるので破棄します", s.ownID)
		if s.destroyVerified(bg, s.ownID) {
			s.say("破棄を確認しました")
		} else {
			s.say("【警告】破棄を確認できませんでした。必ず確認してください: %s", consoleURL)
		}
	case s.ownID != "" && (s.ownKind == "resumed" || s.ownKind == "prepared"):
		if s.ownKind == "prepared" {
			s.say("中止されたので、準備の終わったインスタンス %s を停止します", s.ownID)
		} else {
			s.say("準備が完了しなかったので、再開したインスタンス %s を停止します", s.ownID)
		}
		if s.stopVerified(bg, s.ownID) {
			s.say("停止を確認しました")
		} else if s.destroyVerified(bg, s.ownID) {
			s.say("停止を確認できなかったため、破棄しました")
		} else {
			s.say("【警告】停止も破棄も確認できませんでした。必ず確認してください: %s", consoleURL)
		}
	case s.ownID != "":
		s.say("準備が完了しなかったので、借りたインスタンス %s を破棄します", s.ownID)
		if s.destroyVerified(bg, s.ownID) {
			s.say("破棄を確認しました")
		} else {
			s.say("【警告】破棄を確認できませんでした。必ず確認してください: %s", consoleURL)
		}
	}
	// 借りる要求の結果が分からないまま終わる(借り直しの要求では、いまのインスタンスを上で破棄した後にここへ来る)。
	if s.createPending {
		// 少し待ってから、できていれば破棄する。
		s.say("借りる要求の結果を確認できていません。残っていれば破棄します")
		sleepCtx(bg, s.cfg.wait(15*time.Second))
		ok := false
		// 借りる前からあるインスタンス(停止中の予備)は、この要求の結果ではないので破棄しない。
		fresh := func(i *Instance) bool { return !s.keep[i.ID] }
		if s.destroyLabeled(bg, fresh) == nil {
			if l, err := s.listRetry(bg); err == nil {
				ok = true
				for _, i := range l.mine() {
					if fresh(&i) {
						ok = false
					}
				}
			}
		}
		if ok {
			// 要求が遅れて通ることもあるので、「残っていない」とは言い切らない。記録は残したままにする。
			if len(s.keep) != 0 {
				s.say("いまのところ、新しく借りたインスタンスはありません。")
			} else {
				s.say("いまのところ KataGo 用のインスタンスはありません。")
			}
			if left, pending := s.pendingLeft(time.Now()); pending {
				s.sayPending(left, len(s.keep) != 0)
			}
		} else {
			s.say("【警告】確認できませんでした。必ず確認してください: %s", consoleURL)
		}
	}
}

// --- 接続と準備 ---

var reHost = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.:-]{0,252}$`)

// waitRunning はインスタンスが running になり SSH のポートが割り当たるまで、最大 limit 待つ。
// 30 秒ごとに経過を表示する。
func (s *starter) waitRunning(id string, limit time.Duration) (host string, port int, ok bool) {
	begin := time.Now()
	step := s.cfg.wait(30 * time.Second)
	shown := 0
	last := tr("状態を取得できませんでした")
	// 時間切れのときは、原因を調べられるよう最後に見た状態を残す。
	timedOut := func() (string, int, bool) {
		s.say("  最後に見た状態: %s", last)
		return "", 0, false
	}
	for {
		if s.cancelled() {
			return "", 0, false
		}
		left := limit - time.Since(begin)
		if left <= 0 {
			return timedOut()
		}
		t := 120 * time.Second
		if left < t {
			t = left
		}
		inst, err := s.api.ShowInstance(s.ctx, t, id)
		switch {
		case err != nil:
		case inst == nil:
			last = tr("インスタンスが見つかりません")
		default:
			last = trf("%s / 指示 %s / %s", inst.actual(), inst.intended(), truncate(strings.TrimSpace(inst.StatusMsg), 160))
		}
		if time.Since(begin) >= limit {
			return timedOut()
		}
		if err == nil && inst != nil && inst.ActualStatus == "running" && inst.IntendedStatus == "running" {
			h := strings.TrimSpace(inst.PublicIP)
			if p := inst.sshPort(); p > 0 && reHost.MatchString(h) {
				return h, p, true
			}
		}
		if el := time.Since(begin); int(el/step) > shown {
			shown = int(el / step)
			s.say("  起動待ち... %d 秒経過", int(el.Seconds()))
		}
		s.snooze(2 * time.Second)
	}
}

// sshPathArg は SSH の設定ファイルに書くパス。空白を含むときだけ引用符で囲む。
func sshPathArg(p string) string {
	if strings.ContainsAny(p, " \t") {
		return `"` + p + `"`
	}
	return p
}

// reAliasID は、ホスト鍵の記録の名前に使える ID の形。
var reAliasID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// writeSSHConf は、インスタンス id に host:port でつなぐ SSH の設定を書く。
func (s *starter) writeSSHConf(id, host string, port int) error {
	cfg := s.cfg
	if err := os.MkdirAll(filepath.Dir(cfg.SSHConf), 0o700); err != nil {
		return err
	}
	// 再開のたびに接続先が変わるサービスでは、ホスト鍵を接続先ではなくインスタンスの ID で覚える
	// (接続先が変わっても同じ鍵であることを確かめられ、別のインスタンスに割り当て直された接続先にはつながらない)。
	// 停止中のインスタンスを複数持つときも、台ごとに覚えておけるように ID で覚える。
	alias := ""
	if cfg.svc().HostKeyAlias || s.spare {
		if !reAliasID.MatchString(id) {
			return errf("インスタンスの ID が正しくありません: %s", id)
		}
		alias = "  HostKeyAlias katago-gaas-" + id + "\n"
	}
	// 訳すのは先頭の注記だけにする(設定の行を訳し損ねないため)。
	text := fmt.Sprintf(`# %s
Host katago-gaas
  HostName %s
  Port %d
  User root
  IdentityFile %s
  IdentitiesOnly yes
  BatchMode yes
  StrictHostKeyChecking accept-new
  UserKnownHostsFile %s
%s  ServerAliveInterval 30
  ServerAliveCountMax 4
  LogLevel ERROR
`, tr("katago-gaas が毎回書き換える。手で編集しない。"), host, port, sshPathArg(cfg.KeyFile), sshPathArg(cfg.KnownHosts), alias)
	tmp := cfg.SSHConf + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		return err
	}
	// 置き換えの瞬間に ssh が読んでいると失敗することがあるので、少しやり直す。
	var err error
	for n := 0; n < 5; n++ {
		if err = os.Rename(tmp, cfg.SSHConf); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return err
}

// ssh は設定ファイルの katago-gaas 宛てに ssh を実行する。全体に制限時間を付ける。
func (a *App) ssh(ctx context.Context, timeout time.Duration, stdin io.Reader, stdout, stderr io.Writer, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, a.cfg.op(timeout))
	defer cancel()
	full := append([]string{"-F", a.cfg.SSHConf}, args...)
	cmd := exec.CommandContext(ctx, a.cfg.SSHExe, full...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = 3 * time.Second
	hideWindow(cmd)
	return cmd.Run()
}

// addr は SSH の接続先。
type addr struct {
	host string
	port int
}

// followAddr は、SSH でつながらなかったときに接続先を確かめ直し、変わっていたら SSH の設定を書き直す。
// 再開のたびに接続先が変わるサービスでは、再開した直後の少しの間、API が前回の接続先を返すことがある。
func (s *starter) followAddr(id string, cur *addr) {
	if !s.cfg.svc().AddrChanges {
		return
	}
	inst, err := s.api.ShowInstance(s.ctx, 20*time.Second, id)
	if err != nil || inst == nil || inst.ActualStatus != "running" {
		return
	}
	h, p := strings.TrimSpace(inst.PublicIP), inst.sshPort()
	if p <= 0 || !reHost.MatchString(h) || (h == cur.host && p == cur.port) {
		return
	}
	if s.writeSSHConf(id, h, p) == nil {
		cur.host, cur.port = h, p
	}
}

func (s *starter) waitSSH(id string, cur *addr) bool {
	deadline := time.Now().Add(s.cfg.wait(180 * time.Second))
	for time.Now().Before(deadline) {
		if s.cancelled() {
			return false
		}
		if s.ssh(s.ctx, 30*time.Second, nil, nil, nil, "-o", "ConnectTimeout=10", "katago-gaas", "true") == nil {
			return true
		}
		s.snooze(3 * time.Second)
		s.followAddr(id, cur)
	}
	return false
}

func (s *starter) runSetup() bool {
	w := s.out.w
	return s.ssh(s.ctx, 1200*time.Second, strings.NewReader(remoteSetupScript), w, w, "katago-gaas", "bash -s") == nil
}

func (s *starter) checkGTP() bool {
	var out bytes.Buffer
	if s.ssh(s.ctx, 180*time.Second, strings.NewReader("name\nquit\n"), &out, nil, "katago-gaas", "/root/katago/gtp.sh") != nil {
		return false // 応答の後で異常終了した場合も失敗とする
	}
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(line, "= KataGo") {
			return true
		}
	}
	return false
}

// watchdogCheck は、ウォッチドッグが動いていて、最後に起動したときの設定値が数値で入っていることを確かめるコマンド。
const watchdogCheck = `pgrep -f '[w]atchdog\.sh' >/dev/null && grep 'started:' /root/watchdog.log | tail -n 1 | grep -Eq 'idle limit [0-9]+min, max [0-9]+h'`

// watchdogAlive はウォッチドッグが動いていることを確かめる(動いていなければ自動停止が効かない)。
func (s *starter) watchdogAlive() bool {
	for n := 0; n < 6; n++ {
		if s.cancelled() {
			return false
		}
		if s.ssh(s.ctx, 30*time.Second, nil, nil, nil, "katago-gaas", watchdogCheck) == nil {
			return true
		}
		s.snooze(5 * time.Second)
	}
	return false
}

// verifiedMark は「このインスタンスは準備と動作確認が済んでいる」ことの印を置く場所。
// 中身は、確認したときの準備スクリプトの指紋(setupStamp)。
const verifiedMark = "/root/katago/.katago-gaas-verified"

// setupStamp は、このプログラムに入っている準備スクリプトの指紋。
// 準備の内容が変わったら値が変わるので、古い印の付いたインスタンスは準備し直すことになる。
func setupStamp() string {
	sum := sha256.Sum256([]byte(remoteSetupScript))
	return hex.EncodeToString(sum[:8])
}

// prepRunning は、インスタンスが起動時に始めた準備(BootPrep)が動いている間だけある目印。
// prepLog は、その準備の記録(準備が始まるとできる)。
const (
	prepRunning = "/root/.katago-gaas-prep-running"
	prepLog     = "/root/katago-gaas-prep.log"
)

// quickCheck は、インスタンスを1回の接続で確かめる。
//   - up: SSH でつながった
//   - verified: 同じ内容で準備と動作確認が済んでいる
//   - watchdog: ウォッチドッグが動いている
//
// インスタンスが起動時に始めた準備が動いている間は、終わるのを待つ(1回の接続で最大 20 秒。まだなら KV_PREP を返すので、つなぎ直して待つ)。
// 準備がまだ始まっていないように見える間(印も準備の記録も無い)も、1回の接続の中で最大 20 秒待つ。
// つながるまで、または準備が終わるまで、最大 180 秒待つ。それでも準備が終わらなければ verified は false。
func (s *starter) quickCheck(id string, cur *addr) (up, verified, watchdog bool) {
	// 待つのは、起動時の準備が動いている間と、まだ始まってもいない間(印も、準備の記録も無い。
	// vast.ai では、SSH でつながった後に起動時のスクリプトが動くことがある)。
	cmd := fmt.Sprintf("echo KV_UP; n=0; while [ $n -lt 100 ] && { [ -e %s ] || { [ ! -e %s ] && [ ! -e %s ]; }; }; do sleep 0.2; n=$((n+1)); done; if [ -e %s ]; then echo KV_PREP; exit 0; fi; "+
		"if [ \"x$(cat %s 2>/dev/null)\" = x%s ] && [ -x /root/katago/gtp.sh ] && [ -s /root/katago/model.bin.gz ]; then echo KV_VERIFIED; fi; if %s; then echo KV_WATCHDOG; fi; exit 0",
		prepRunning, verifiedMark, prepLog, prepRunning, verifiedMark, setupStamp(), watchdogCheck)
	deadline := time.Now().Add(s.cfg.wait(180 * time.Second))
	for time.Now().Before(deadline) {
		if s.cancelled() {
			return false, false, false
		}
		var out bytes.Buffer
		err := s.ssh(s.ctx, 30*time.Second, nil, &out, nil, "-o", "ConnectTimeout=10", "katago-gaas", cmd)
		if err == nil {
			// 行がその語だけのものを数える(ほかの出力に紛れた文字列では成立させない)
			got := map[string]bool{}
			for _, line := range strings.Split(out.String(), "\n") {
				got[strings.TrimSpace(line)] = true
			}
			if got["KV_UP"] && got["KV_PREP"] {
				up = true // つながったが、起動時の準備がまだ動いている。すぐつなぎ直して待つ
				continue
			}
			if got["KV_UP"] {
				return true, got["KV_VERIFIED"], got["KV_WATCHDOG"]
			}
		}
		s.snooze(2 * time.Second)
		s.followAddr(id, cur)
	}
	return up, false, false
}

// markVerified は準備と動作確認が済んだ印を付ける。失敗しても、次回の準備が速くならないだけ。
func (s *starter) markVerified() {
	_ = s.ssh(s.ctx, 30*time.Second, nil, nil, nil, "katago-gaas", fmt.Sprintf("echo %s > %s", setupStamp(), verifiedMark))
}

// prepare は接続して KataGo を準備する。limitSec は起動待ちの上限(秒)。
// fresh は新しく借りた直後かどうか。再開した(または動いている)インスタンスでは、以前に準備と
// 動作確認が済んでいれば、接続とウォッチドッグだけを確かめてすぐ使う(準備と KataGo の試運転を省く)。
// 新しく借りた直後でも、インスタンスが起動時に自分で準備と試運転を済ませるサービス(BootPrep)では同じ確かめ方をする。
// 失敗の種類を failKind に入れる。
func (s *starter) prepare(id string, limitSec int, fresh bool) bool {
	s.failKind = "machine"
	limit := s.cfg.wait(time.Duration(limitSec) * time.Second)
	head := s.boot
	s.boot = bootHead{}
	var host string
	var port int
	ok := false
	if head.id == id && head.up {
		host, port, ok = head.host, head.port, true // 起動は確かめてある。接続先もそのときのものを使う
	} else {
		if head.id == id {
			limit -= time.Since(head.since) // すでに待った分を、上限から引く
			if once := s.cfg.wait(10 * time.Second); limit < once {
				limit = once // 上限を過ぎていても、1 回は状態を確かめてから見切る
			}
		}
		host, port, ok = s.waitRunning(id, limit)
	}
	if !ok {
		s.say("起動を確認できませんでした")
		return false
	}
	if err := s.writeSSHConf(id, host, port); err != nil {
		s.failKind = "local"
		s.say("SSH 設定を書き込めませんでした: %s", s.cfg.SSHConf)
		return false
	}
	cur := &addr{host, port}
	// 新しく借りた直後でも、インスタンスが起動時に自分で準備を始めるサービスでは、その準備が終わるのを待って印を確かめる。
	bootPrep := fresh && s.cfg.svc().BootPrep
	if fresh && !bootPrep {
		if !s.waitSSH(id, cur) {
			s.say("SSH で接続できませんでした")
			return false
		}
	} else {
		if bootPrep {
			s.say("KataGo を準備しています")
		}
		up, verified, watchdog := s.quickCheck(id, cur)
		if !up {
			s.say("SSH で接続できませんでした")
			return false
		}
		if verified {
			if watchdog || s.watchdogAlive() {
				return true
			}
			s.say("自動停止のウォッチドッグが動いていません")
			return false
		}
	}
	if bootPrep {
		s.say("起動時の準備が済んでいないので、つないで準備します")
	} else {
		s.say("KataGo を準備しています")
	}
	if !s.runSetup() {
		s.say("KataGo の準備に失敗しました")
		return false
	}
	s.say("KataGo の起動を確認しています")
	if !s.checkGTP() {
		s.say("KataGo が応答しませんでした")
		return false
	}
	if !s.watchdogAlive() {
		s.say("自動停止のウォッチドッグが動いていません")
		return false
	}
	s.markVerified()
	return true
}
