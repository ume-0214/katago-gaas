package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Out は画面への表示。同じ内容を時刻付きでログにも残す。
type Out struct {
	mu  sync.Mutex
	w   io.Writer // 画面(裏で動くときは捨てる)
	log io.Writer // ログファイル(無ければ nil)
}

func (o *Out) write(line string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	// 出力先が閉じていても止まらない(エラーは無視する)。
	_, _ = fmt.Fprintln(o.w, line)
	if o.log != nil {
		_, _ = fmt.Fprintf(o.log, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), line)
	}
}

// Say は "[katago-gaas] ..." の形で1行表示する。
func (o *Out) Say(format string, args ...any) {
	o.write("[katago-gaas] " + fmt.Sprintf(format, args...))
}

// Blank は空行を表示する(ログには残さない)。
func (o *Out) Blank() {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, _ = fmt.Fprintln(o.w)
}

// App は各コマンドが共有する道具。
type App struct {
	cfg *Config
	api Provider
	out *Out

	// activeID は、いま使っている(使おうとしている)インスタンス(無ければ空)。
	// ウィンドウが閉じられたとき、まずこれに停止を要求する。
	activeID atomic.Value

	// keyRejected は、初期設定の途中で「保存されていた API キーが受け付けられなかった」ことの印。
	keyRejected bool

	// onPhase は解析セッションの進み具合の知らせ先(画面の表示に使う。無ければ nil)。
	onPhase func(phase string)

	// confirmSwitch は、いまあるインスタンスの GPU が選んでいる種類と違うときに、
	// 破棄して借り直してよいかを利用者に尋ねる(画面があるときだけ。無ければ nil で、借り直さない)。
	confirmSwitch func(have, want string) bool
}

// rcDeclined は、GPU の種類が違うインスタンスを破棄して借り直すのを、利用者が取りやめたときの終了コード。
const rcDeclined = 4

// 解析セッションの段階。
const (
	phasePreparing = "preparing" // GPU を用意している
	phaseAnalyzing = "analyzing" // LizzieYzy が開いている
	phaseStopping  = "stopping"  // GPU を停止している
)

func (a *App) phase(p string) {
	if a.onPhase != nil {
		a.onPhase(p)
	}
}

func (a *App) say(format string, args ...any) { a.out.Say(format, args...) }

func (a *App) setActive(id string) { a.activeID.Store(id) }

func (a *App) active() string {
	id, _ := a.activeID.Load().(string)
	return id
}

// sleepCtx は d だけ待つ。ctx が取り消されたらすぐ戻って false を返す。
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// listing は一覧1回分。
type listing struct {
	all   []Instance
	label string
}

// mine は label が一致するインスタンス(KataGo 用)。
func (l *listing) mine() []Instance {
	var out []Instance
	for _, i := range l.all {
		if i.Label == l.label {
			out = append(out, i)
		}
	}
	return out
}

func (l *listing) others() int { return len(l.all) - len(l.mine()) }

// find は ID が一致するインスタンスを返す(label は問わない)。
func (l *listing) find(id string) *Instance {
	for n := range l.all {
		if l.all[n].ID == id {
			return &l.all[n]
		}
	}
	return nil
}

// peek は一覧を取るだけで、何も変更しない(画面の表示用)。
// 表示用の取得は操作と並行して動くことがあり、遅れて届いた古い一覧で記録を消してはいけないので、list と分ける。
func (a *App) peek(ctx context.Context, timeout time.Duration) (*listing, error) {
	all, err := a.api.ListInstances(ctx, timeout)
	if err != nil {
		return nil, err
	}
	return &listing{all: all, label: a.cfg.Label}, nil
}

func (a *App) list(ctx context.Context, timeout time.Duration) (*listing, error) {
	l, err := a.peek(ctx, timeout)
	if err != nil {
		return nil, err
	}
	if mine := l.mine(); len(mine) > 0 {
		// 結果が不明だった「借りる要求」があれば、一覧に現れたこれがその結果。
		// ここから先は通常の(確認つきの)停止・破棄・再利用で扱える。
		// ただし、要求を出す前からあったインスタンス(停止中の予備)は、その結果ではない。
		if known, ok := a.pendingKnown(); ok || !a.cfg.spares() {
			for n := range mine {
				if !known[mine[n].ID] {
					a.clearPending()
					break
				}
			}
		}
	}
	return l, nil
}

// listRetry は一覧の取得を数回やり直す。
func (a *App) listRetry(ctx context.Context) (*listing, error) {
	var last error
	for n := 0; n < 5; n++ {
		l, err := a.list(ctx, 120*time.Second)
		if err == nil {
			return l, nil
		}
		last = err
		if !sleepCtx(ctx, a.cfg.wait(3*time.Second)) {
			break
		}
	}
	if last == nil {
		last = ctx.Err()
	}
	return nil, last
}

// destroyVerified はインスタンスを破棄し、一覧から消えたことを確かめる。確認できたら true。
// (破棄の要求が成功と返っても、一覧で確かめるまで信用しない)
func (a *App) destroyVerified(ctx context.Context, id string) bool {
	for n := 0; n < 6; n++ {
		_ = a.api.Destroy(ctx, 120*time.Second, id)
		if !sleepCtx(ctx, a.cfg.wait(3*time.Second)) {
			return false
		}
		if l, err := a.list(ctx, 120*time.Second); err == nil && l.find(id) == nil {
			return true
		}
		if !sleepCtx(ctx, a.cfg.wait(5*time.Second)) {
			return false
		}
	}
	return false
}

// stopVerified はインスタンスを停止し、停止済み(exited / stopped)になったことを確かめる。
// 確認できたら true。インスタンスが一覧から消えていた場合も true(課金されるものが無い)。
// 停止済みになるまで実測で 20〜45 秒かかる。
func (a *App) stopVerified(ctx context.Context, id string) bool {
	deadline := time.Now().Add(a.cfg.wait(150 * time.Second))
	var nextRequest time.Time
	for {
		now := time.Now()
		if !now.Before(deadline) || ctx.Err() != nil {
			return false
		}
		// 停止の要求は最初と、その後 20 秒ごとに出し直す
		if !now.Before(nextRequest) {
			_ = a.api.SetState(ctx, 20*time.Second, id, "stopped")
			nextRequest = time.Now().Add(a.cfg.wait(20 * time.Second))
		}
		if !sleepCtx(ctx, a.cfg.wait(4*time.Second)) {
			return false
		}
		if l, err := a.list(ctx, 15*time.Second); err == nil {
			i := l.find(id)
			if i == nil || i.stopped() {
				return true
			}
		}
	}
}

// destroyAllLabeled は KataGo 用のインスタンスをすべて破棄する。1台失敗しても残りは続ける。
// 一覧を取得できなければエラー。
func (a *App) destroyAllLabeled(ctx context.Context) error { return a.destroyLabeled(ctx, nil) }

// destroyLabeled は KataGo 用のインスタンスのうち、pick が true を返すものを破棄する(pick が nil ならすべて)。
// KataGo 用でないインスタンスには、pick が何を返しても触らない。
func (a *App) destroyLabeled(ctx context.Context, pick func(i *Instance) bool) error {
	_, err := a.destroyPicked(ctx, pick)
	return err
}

// destroyPicked は destroyLabeled の本体。破棄しようとしたインスタンスの ID も返す。
func (a *App) destroyPicked(ctx context.Context, pick func(i *Instance) bool) (tried map[string]bool, err error) {
	l, err := a.listRetry(ctx)
	if err != nil {
		return nil, err
	}
	tried = map[string]bool{}
	for _, i := range l.mine() {
		if pick != nil && !pick(&i) {
			continue
		}
		tried[i.ID] = true
		a.say("インスタンス %s (%s) を破棄します", i.ID, i.actual())
		if !a.destroyVerified(ctx, i.ID) {
			a.say("インスタンス %s の破棄をまだ確認できません", i.ID)
		}
	}
	return tried, nil
}

// stopAllLabeled は KataGo 用のインスタンスをすべて停止する。停止を確認できないものは破棄する。
// 一覧を取得できなければエラー。
func (a *App) stopAllLabeled(ctx context.Context) error {
	l, err := a.listRetry(ctx)
	if err != nil {
		return err
	}
	for _, i := range l.mine() {
		if i.stopped() {
			continue
		}
		a.say("インスタンス %s (%s) を停止します", i.ID, i.actual())
		if !a.stopVerified(ctx, i.ID) {
			a.say("インスタンス %s の停止を確認できないため、破棄します", i.ID)
			if !a.destroyVerified(ctx, i.ID) {
				a.say("インスタンス %s の破棄をまだ確認できません", i.ID)
			}
		}
	}
	return nil
}

// --- 中止の合図 ---
// stop / destroy は合図のファイルに新しい印を書く。start は開始時の印を覚えておき、
// 変わっていたら「自分宛ての中止」とみなす。

func (a *App) touchCancel() error {
	token := fmt.Sprintf("%d %d\n", time.Now().UnixNano(), os.Getpid())
	return os.WriteFile(a.cfg.cancelFlagPath(), []byte(token), 0o600)
}

func (a *App) readCancel() string {
	b, err := os.ReadFile(a.cfg.cancelFlagPath())
	if err != nil {
		return ""
	}
	return string(b)
}

// --- ロック ---

var errLockBusy = errors.New("lock is held by another process")

// waitLock はロックが取れるまで最大 d 待つ。
func waitLock(ctx context.Context, path string, d, poll time.Duration) (*fileLock, error) {
	deadline := time.Now().Add(d)
	for {
		l, err := tryLock(path)
		if err == nil {
			return l, nil
		}
		if !errors.Is(err, errLockBusy) {
			return nil, err
		}
		if !time.Now().Before(deadline) {
			return nil, errLockBusy
		}
		if !sleepCtx(ctx, poll) {
			return nil, ctx.Err()
		}
	}
}

// --- 避けるマシンの記録 ---
// 1行に "マシンID 記録時刻(UNIX秒)"。記録から14日以内のマシンは候補に入れない。
// 時刻の無い行は常に避ける。

const badMachineTTL = 14 * 24 * time.Hour

func (a *App) loadBadMachines(now time.Time) (map[string]bool, error) {
	bad := map[string]bool{}
	b, err := os.ReadFile(a.cfg.badMachinesPath())
	if errors.Is(err, os.ErrNotExist) {
		return bad, nil
	}
	if err != nil {
		return nil, err // 読めないまま借りると、避けるはずのマシンを借りてしまう
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		n, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil {
			continue
		}
		id := strconv.FormatInt(n, 10)
		if len(f) >= 2 {
			ts, err := strconv.ParseFloat(f[1], 64)
			if err == nil && now.Sub(time.Unix(int64(ts), 0)) >= badMachineTTL {
				continue
			}
		}
		bad[id] = true
	}
	return bad, nil
}

func (a *App) appendBadMachine(machine string, now time.Time) error {
	if machine == "" || strings.ContainsAny(machine, " \t\r\n") {
		return nil // 貸し出し元のマシンという単位が無いサービス
	}
	f, err := os.OpenFile(a.cfg.badMachinesPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "%s %d\n", machine, now.Unix())
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// --- 結果が不明な「借りる要求」の記録 ---
// 借りる要求を出す前に記録を作り、結果が分かったら(借りられた・断られた・一覧に現れた)消す。
// 結果が分からないまま終わると記録が残る。記録が残っている間は、
//   - 新しく借りない(二重に借りないため)
//   - 一覧が空でも「課金は発生していません」と言い切らない
// 記録は pendingTTL を過ぎたら無効とみなす(要求が通っていれば、それまでに一覧に現れる)。

const pendingTTL = 10 * time.Minute

func (c *Config) pendingPath() string {
	return filepath.Join(c.StateDir, "pending_create"+c.svc().Suffix+".txt")
}

// markPending は記録を作る。known は、要求を出す前からある KataGo 用のインスタンスの ID(停止中の予備)。
// 記録の 2 行目に残し、「一覧に現れた」の判断から外す。
func (a *App) markPending(offerID string, now time.Time, known ...string) error {
	text := fmt.Sprintf("%d %s\n", now.Unix(), offerID)
	if len(known) > 0 {
		text += "known " + strings.Join(known, ",") + "\n"
	}
	return os.WriteFile(a.cfg.pendingPath(), []byte(text), 0o600)
}

// pendingKnown は、記録に残っている「要求を出す前からあったインスタンス」の ID。記録が無ければ空。
// 記録を読めなかったときは ok = false(どれが前からあったものか分からない)。
func (a *App) pendingKnown() (known map[string]bool, ok bool) {
	known = map[string]bool{}
	b, err := os.ReadFile(a.cfg.pendingPath())
	if errors.Is(err, os.ErrNotExist) {
		return known, true
	}
	if err != nil {
		return known, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "known ")
		if !ok {
			continue
		}
		for _, id := range strings.Split(rest, ",") {
			if id = strings.TrimSpace(id); id != "" {
				known[id] = true
			}
		}
	}
	return known, true
}

// pendingUnresolved は、結果が不明な「借りる要求」の記録が有効で、一覧 l にその結果らしいインスタンスが
// 見えていないかどうか。見えていなければ、記録が無効になるまでの残り時間を返す(何も変更しない)。
func (a *App) pendingUnresolved(l *listing, now time.Time) (left time.Duration, ok bool) {
	left, ok = a.pendingLeft(now)
	if !ok {
		return 0, false
	}
	known, readable := a.pendingKnown()
	if !readable && a.cfg.spares() {
		// 停止中の予備と、要求の結果とを見分けられない。安全側(未解決)に倒す。
		return left, true
	}
	for _, i := range l.mine() {
		if !known[i.ID] {
			return 0, false
		}
	}
	return left, true
}

// clearPending は記録を解消する。消せないときは、期限切れの内容で上書きする。
func (a *App) clearPending() {
	err := os.Remove(a.cfg.pendingPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = os.WriteFile(a.cfg.pendingPath(), []byte("0 0\n"), 0o600)
	}
}

// pendingLeft は、結果が不明な「借りる要求」の記録が有効なら、無効になるまでの残り時間を返す。
// 記録が無い・期限切れなら ok = false。ここでは記録を変更しない
// (表示のためにも呼ばれる。期限切れの記録は、次に借りる要求を出すときに上書きされる)。
func (a *App) pendingLeft(now time.Time) (left time.Duration, ok bool) {
	st, err := os.Stat(a.cfg.pendingPath())
	if errors.Is(err, os.ErrNotExist) {
		return 0, false
	}
	ttl := a.cfg.PendingTTL
	if ttl <= 0 {
		ttl = a.cfg.wait(pendingTTL)
	}
	if err != nil {
		return ttl, true // 記録があるかどうかも分からない。安全側(未解決)に倒す
	}
	// 中身を読めないときは、ファイルの更新時刻から数える(読めない記録が永久に残って借りられなくなるのを避ける)。
	when := st.ModTime()
	if b, err := os.ReadFile(a.cfg.pendingPath()); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			if ts, err := strconv.ParseInt(f[0], 10, 64); err == nil {
				when = time.Unix(ts, 0)
			}
		}
	}
	age := now.Sub(when)
	if age < 0 {
		age = 0
	}
	if age >= ttl {
		return 0, false
	}
	return ttl - age, true
}

// sayPending は、結果が不明な要求が残っていることを伝える。
// spares は、要求を出す前からあったインスタンス(停止中の予備)が一覧に見えているかどうか。
func (a *App) sayPending(left time.Duration, spares bool) {
	min := int(left/time.Minute) + 1
	a.say("【注意】直前の「GPU を借りる要求」の結果を確認できていません(通信の失敗など)。")
	if spares {
		a.say("いまは新しく借りたインスタンスは見当たりませんが、遅れて現れる可能性があります。")
	} else {
		a.say("いまは KataGo 用のインスタンスは見当たりませんが、遅れて現れる可能性があります。")
	}
	a.say("%d 分ほど待ってから「停止」を実行して確認してください: %s", min, a.cfg.consoleURL())
}

// formatMoney は金額を小数2桁で表す。
func formatMoney(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }
