package main

import (
	"context"
	"errors"
	"time"
)

// stopOpts は stop / destroy の動き方。
type stopOpts struct {
	// settle: 起動処理が強制終了された直後に呼ばれたとき。借りる要求が入れ違いで通っているかもしれないので、
	// 少し待ってからもう一度確かめる。
	settle bool
}

// waitStartLock は起動処理のロックを取る。進行中なら終わるのを待ち、again でもう一度処理させる。
// 戻り値: 取れたロック(取れなければ nil)、起動処理がまだ動いているか、エラー。
func (a *App) waitStartLock(ctx context.Context, opts stopOpts, again func() error) (lock *fileLock, startRunning bool, err error) {
	lock, err = tryLock(a.cfg.startLockPath())
	if err == nil {
		if opts.settle {
			sleepCtx(ctx, a.cfg.wait(15*time.Second))
			if err := again(); err != nil {
				lock.Unlock()
				return nil, false, err
			}
		}
		return lock, false, nil
	}
	if !errors.Is(err, errLockBusy) {
		return nil, false, err
	}
	a.say("進行中の起動処理が止まるのを待っています")
	lock, err = waitLock(ctx, a.cfg.startLockPath(), a.cfg.wait(180*time.Second), a.cfg.wait(500*time.Millisecond))
	if err != nil {
		lock = nil
		startRunning = true
	} else if opts.settle {
		sleepCtx(ctx, a.cfg.wait(15*time.Second))
	}
	if err := again(); err != nil {
		if lock != nil {
			lock.Unlock()
		}
		return nil, startRunning, err
	}
	return lock, startRunning, nil
}

func (a *App) creditText(ctx context.Context) string {
	c, err := a.api.Credit(ctx, 30*time.Second)
	if err != nil {
		return "?"
	}
	return formatMoney(c)
}

// stop は KataGo 用のインスタンスを停止して GPU の課金を止める(ディスクは残すので、次回は1分ほどで再開できる)。
// 停止中はディスク料金だけ掛かる。停止を確認できないインスタンスは破棄する。
// どちらも確認できなければ非ゼロを返す。
func (a *App) stop(ctx context.Context, opts stopOpts) int {
	fail := func() int {
		a.say("【警告】停止を確認できませんでした。課金が続いている可能性があります。")
		a.say("「破棄」を実行するか、ここで確認してください: %s", a.cfg.consoleURL())
		return 1
	}

	// 起動処理が進行中なら、次の GPU を借りないよう中止を合図する。
	// 合図を書けなくても停止は進める(起動処理が終わるのを待ってから、もう一度停止するので取りこぼさない)。
	if err := a.touchCancel(); err != nil {
		a.say("起動処理への中止の合図を書き込めませんでした(停止は続けます): %s", a.cfg.cancelFlagPath())
	}
	if err := a.stopAllLabeled(ctx); err != nil {
		return fail()
	}

	// 起動処理が終わるのを待ってから、もう一度停止する(入れ違いで動き出した分を拾う)。
	lock, startRunning, err := a.waitStartLock(ctx, opts, func() error { return a.stopAllLabeled(ctx) })
	if err != nil {
		return fail()
	}
	if lock != nil {
		defer lock.Unlock()
	}
	if startRunning {
		a.say("起動処理がまだ終わっていないため、このあと GPU が動き出す可能性があります。")
		return fail()
	}

	// 最後に取った一覧1回分で、KataGo 用がすべて停止済み(または無し)であることを確かめる。
	final, err := a.list(ctx, 120*time.Second)
	if err != nil {
		return fail()
	}
	mine := final.mine()
	disk := 0.0
	for _, i := range mine {
		if !i.stopped() {
			return fail()
		}
		disk += i.monthlyDisk()
	}
	if n := final.others(); n != 0 {
		a.say("注意: KataGo 用以外のインスタンスが %d 件あります(このプログラムの対象外です。課金されていないか確認してください): %s", n, a.cfg.consoleURL())
	}
	if len(mine) == 0 {
		// 一覧は空でも、結果が不明な借りる要求が残っていれば「課金なし」とは言い切らない。
		// (KataGo 用が一覧に見えていれば、それが要求の結果なので、記録に関係なく解決済み)
		if left, pending := a.pendingLeft(time.Now()); pending {
			a.sayPending(left)
			return 1
		}
	}
	credit := a.creditText(ctx)
	switch {
	case len(mine) == 0 && final.others() != 0:
		a.say("KataGo 用のインスタンスはありません。残高: $%s", credit)
	case len(mine) == 0:
		a.say("KataGo 用のインスタンスはありません。課金は発生していません。残高: $%s", credit)
	case final.others() != 0:
		a.say("停止を確認しました。KataGo 用の GPU の課金は止まっています。残高: $%s", credit)
		a.say("KataGo 用は、停止中もディスク料金(月 $%s)が掛かります。しばらく使わないときは「破棄」を実行してください。", formatMoney(disk))
	default:
		a.say("停止を確認しました。GPU の課金は止まっています。残高: $%s", credit)
		a.say("停止中はディスク料金(月 $%s)だけ掛かります。しばらく使わないときは「破棄」を実行してください。", formatMoney(disk))
	}
	return 0
}

// destroy は KataGo 用のインスタンスをすべて破棄して課金を完全に止め、残っていないことを確認する。
// (ディスクも消えるので、次回は新しく借りて準備し直す)
// 1台の破棄に失敗しても残りの破棄は続ける。確認できなければ非ゼロを返す。
func (a *App) destroy(ctx context.Context, opts stopOpts) int {
	fail := func() int {
		a.say("【警告】破棄を確認できませんでした。課金が続いている可能性があります。")
		a.say("必ずここで確認してください: %s", a.cfg.consoleURL())
		return 1
	}

	// 合図を書けなくても破棄は進める(起動処理が終わるのを待ってから、もう一度破棄するので取りこぼさない)。
	if err := a.touchCancel(); err != nil {
		a.say("起動処理への中止の合図を書き込めませんでした(破棄は続けます): %s", a.cfg.cancelFlagPath())
	}
	if err := a.destroyAllLabeled(ctx); err != nil {
		return fail()
	}

	// 起動処理が終わるのを待ってから、もう一度破棄する(入れ違いで借りられた分を拾う)。
	lock, startRunning, err := a.waitStartLock(ctx, opts, func() error { return a.destroyAllLabeled(ctx) })
	if err != nil {
		return fail()
	}
	if lock != nil {
		defer lock.Unlock()
	}
	if startRunning {
		a.say("起動処理がまだ終わっていないため、このあと GPU が借りられる可能性があります。")
		return fail()
	}

	// 最後に取った一覧1回分で、KataGo 用が残っていないことと、それ以外の件数を確かめる。
	final, err := a.list(ctx, 120*time.Second)
	if err != nil {
		return fail()
	}
	if len(final.mine()) != 0 {
		return fail()
	}
	if n := final.others(); n != 0 {
		a.say("注意: KataGo 用以外のインスタンスが %d 件あります(このプログラムの対象外です。課金されていないか確認してください): %s", n, a.cfg.consoleURL())
	}
	if left, pending := a.pendingLeft(time.Now()); pending {
		a.sayPending(left)
		return 1
	}
	if final.others() != 0 {
		a.say("破棄を確認しました。KataGo 用のインスタンスは残っていません。残高: $%s", a.creditText(ctx))
	} else {
		a.say("破棄を確認しました。KataGo 用のインスタンスは残っておらず、課金は発生していません。残高: $%s", a.creditText(ctx))
	}
	return 0
}

// status は KataGo 用のインスタンスの状態と残高を表示する(何も変更しない)。
func (a *App) status(ctx context.Context) int {
	l, err := a.peek(ctx, 60*time.Second) // 表示のためだけの取得(記録は変更しない)
	if err != nil {
		a.say("インスタンスの一覧を取得できませんでした。ここで確認してください: %s", a.cfg.consoleURL())
		return 1
	}
	mine := l.mine()
	if left, pending := a.pendingLeft(time.Now()); pending && len(mine) == 0 {
		a.sayPending(left)
	} else if len(mine) == 0 && l.others() != 0 {
		a.say("KataGo 用のインスタンスはありません")
	} else if len(mine) == 0 {
		a.say("KataGo 用のインスタンスはありません(課金は発生していません)")
	}
	for _, i := range mine {
		switch {
		case i.stopped():
			a.say("インスタンス %s: 停止中(GPU の課金なし。ディスク料金 月 $%s)", i.ID, formatMoney(i.monthlyDisk()))
		default:
			a.say("インスタンス %s: 停止していません(状態 %s / 指示 %s)。GPU の課金が発生している可能性があります", i.ID, i.actual(), i.intended())
		}
	}
	if n := l.others(); n != 0 {
		a.say("注意: KataGo 用以外のインスタンスが %d 件あります(このプログラムの対象外です。課金されていないか確認してください): %s", n, a.cfg.consoleURL())
	}
	a.say("残高: $%s", a.creditText(ctx))
	return 0
}
