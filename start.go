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
		return "", errors.New("置き換えていない目印が残っています")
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
	return "", errors.New("起動時のスクリプトが長すぎます")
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
	ownKind       string // "new"(新しく借りた → 破棄する) / "resumed"(再開した → 停止する)
	createPending bool   // 借りる要求を出したが、結果をまだ確かめていない
	ready         bool
	failKind      string // "local"(手元の問題) / "machine"(インスタンス側の問題)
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
				s.say("停止中のインスタンス %s を再開します(%sかかります)", id, svc.ResumeHint)
				if s.cancelled() {
					return s.cancelRC()
				}
				s.ownID, s.ownKind = id, "resumed"
				s.setActive(id)
				// 起動をはっきり断られたとき(GPU が他の利用者に使われているとき)は、待たずに借り直す。
				// それ以外の失敗は、要求が通っていることがあるので、起動するかどうかを待って確かめる。
				startErr := s.api.SetState(s.ctx, 120*time.Second, id, "running")
				if errors.Is(startErr, errNoFunds) {
					// 借り直しても同じ理由で断られるので、破棄しない(終了時の後始末で、止まっていることを確かめる)。
					s.say("残高が足りないため、再開できませんでした。チャージしてから、もう一度起動してください: %s", svc.BillingURL)
					return 1
				}
				refused := errors.Is(startErr, errStartRefused)
				if !refused && s.prepare(id, cfg.ResumeTimeoutSec, false) && !s.cancelled() {
					s.ready = true
					s.say("準備完了(再開): インスタンス %s", id)
					s.say("GPU を使わない状態が続くと自動で停止します(時間の設定は、このインスタンスを借りたときの値のまま)")
					return 0
				}
				if s.cancelled() {
					return s.cancelRC() // 後始末で停止する
				}
				if !refused && s.failKind == "local" {
					s.say("手元の問題のため中止します")
					return 1
				}
				// GPU が他の利用者に使われていると再開できない。待たずに破棄して借り直す。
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

	// --- 新しく借りる(月額の見込みが安い順に最大3件試す) ---
	if s.cancelled() {
		return s.cancelRC()
	}
	if left, ok := s.pendingLeft(time.Now()); ok {
		// 前回の借りる要求が通っているかもしれない。確認できるまでは重ねて借りない。
		s.sayPending(left)
		s.say("確認が取れるまで、新しく借りる操作はできません。")
		return 1
	}
	bad, err := s.loadBadMachines(time.Now())
	if err != nil {
		s.say("避けるマシンの記録を読めません: %s", cfg.badMachinesPath())
		return 1
	}
	if svc.StorageCap {
		s.say("GPU を探しています(上限: GPU $%s/時、ディスク $%s/GB・月)", cfg.MaxPrice, cfg.MaxStoragePrice)
	} else {
		s.say("GPU を探しています(上限: GPU $%s/時)", cfg.MaxPrice)
	}
	offers, err := s.api.SearchOffers(s.ctx, 120*time.Second)
	if err != nil {
		if s.ctx.Err() != nil {
			return s.cancelRC()
		}
		s.say("GPU の検索に失敗しました")
		return 1
	}
	cands := rankOffers(offers, bad, cfg, 3)
	if len(cands) == 0 {
		if ex, ok := s.api.(offerExplainer); ok && ex.whyNoOffers() != "" {
			s.say("%s", ex.whyNoOffers())
		}
		s.say("条件に合う GPU が見つかりませんでした。%s", svc.NoOfferHint)
		return 1
	}
	onstart, err := bootPayload(cfg)
	if err != nil {
		// 置き換え残しがあるとウォッチドッグが動かない。借りる前に止める。
		s.say("自動停止の設定を組み立てられませんでした(プログラムの不具合です)。中止します")
		return 1
	}

	for _, o := range cands {
		if s.cancelled() {
			return s.cancelRC()
		}
		geo := o.Geolocation
		if geo == "" {
			geo = "?"
		}
		s.say("借ります: %s  $%.3f/時  %s  (停止中のディスク料金: 月 $%.2f)", o.GPUName, o.DphTotal, geo, o.StorageCost*float64(cfg.DiskGB))
		// 要求を出す前に記録を作る。結果が分からないまま終わっても、次の操作がそれを知ることができる。
		if err := s.markPending(o.ID, time.Now()); err != nil {
			s.say("記録を書き込めないため、借りる操作を中止します: %s", cfg.pendingPath())
			return 1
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
				if m := after.mine(); len(m) > 0 {
					s.ownID, s.ownKind = m[0].ID, "new"
					break
				}
			}
			// 見つからなくても、後から現れるかもしれないので次は借りない(終了時にもう一度確かめる)
			if s.ownID == "" {
				if s.parent.Err() != nil {
					return s.cancelRC()
				}
				s.say("借りられたか確認できませんでした。確認してください: %s", consoleURL)
				return 1
			}
		default:
			s.ownID, s.ownKind = id, "new"
		}
		s.createPending = false
		s.clearPending() // どのインスタンスか分かったので、以後は ID で後始末できる
		s.setActive(s.ownID)
		_ = os.WriteFile(cfg.KnownHosts, nil, 0o600) // 新しいインスタンスなので、ホスト鍵の記録を作り直す
		s.say("インスタンス %s の起動を待っています(%sかかります)", s.ownID, svc.BootHint)
		if s.prepare(s.ownID, cfg.BootTimeoutSec, true) && !s.cancelled() {
			s.ready = true
			s.say("準備完了: %s  $%.3f/時  (インスタンス %s)", o.GPUName, o.DphTotal, s.ownID)
			s.say("GPU が %d 分使われないか、起動から %d 時間経つと自動で停止します", cfg.IdleLimitMin, cfg.MaxHours)
			return 0
		}
		if s.cancelled() {
			return s.cancelRC() // 破棄は終了時の後始末で行う
		}
		if s.failKind == "local" {
			s.say("手元の問題のため中止します")
			return 1
		}
		s.say("このインスタンスは使えないので破棄します")
		if err := s.appendBadMachine(o.MachineID, time.Now()); err != nil { // しばらくこのマシンは避ける
			s.say("避けるマシンの記録に書き込めませんでした: %s", cfg.badMachinesPath())
		}
		if !s.destroyVerified(bg, s.ownID) {
			s.say("【警告】インスタンス %s の破棄を確認できませんでした。確認してください: %s", s.ownID, consoleURL)
			return 1 // 残っているかもしれないので、次は借りない
		}
		s.ownID, s.ownKind = "", ""
	}

	s.say("どの候補でも準備できませんでした")
	return 1
}

// cleanup は準備が完了しなかったときの後始末。中断の合図とは無関係に最後まで進む。
func (s *starter) cleanup() {
	if s.ready {
		return
	}
	bg := context.Background()
	consoleURL := s.cfg.consoleURL()
	switch {
	case s.ownID != "" && s.ownKind == "resumed":
		s.say("準備が完了しなかったので、再開したインスタンス %s を停止します", s.ownID)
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
	case s.createPending:
		// 借りる要求の結果が分からないまま終わる。少し待ってから、できていれば破棄する。
		s.say("借りる要求の結果を確認できていません。残っていれば破棄します")
		sleepCtx(bg, s.cfg.wait(15*time.Second))
		ok := false
		if s.destroyAllLabeled(bg) == nil {
			if l, err := s.listRetry(bg); err == nil && len(l.mine()) == 0 {
				ok = true
			}
		}
		if ok {
			// 要求が遅れて通ることもあるので、「残っていない」とは言い切らない。記録は残したままにする。
			s.say("いまのところ KataGo 用のインスタンスはありません。")
			if left, pending := s.pendingLeft(time.Now()); pending {
				s.sayPending(left)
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
	last := "状態を取得できませんでした"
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
			last = "インスタンスが見つかりません"
		default:
			last = fmt.Sprintf("%s / 指示 %s / %s", inst.actual(), inst.intended(), truncate(strings.TrimSpace(inst.StatusMsg), 160))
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
	alias := ""
	if cfg.svc().HostKeyAlias {
		if !reAliasID.MatchString(id) {
			return fmt.Errorf("インスタンスの ID が正しくありません: %s", id)
		}
		alias = "  HostKeyAlias katago-gaas-" + id + "\n"
	}
	text := fmt.Sprintf(`# katago-gaas が毎回書き換える。手で編集しない。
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
`, host, port, sshPathArg(cfg.KeyFile), sshPathArg(cfg.KnownHosts), alias)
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
	host, port, ok := s.waitRunning(id, s.cfg.wait(time.Duration(limitSec)*time.Second))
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
