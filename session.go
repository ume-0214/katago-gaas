package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// lizzieConfigured は LizzieYzy にこの仕組みのエンジン設定が入っているかどうか。
func (a *App) lizzieConfigured() bool {
	b, err := os.ReadFile(filepath.Join(a.cfg.LizzieDir, "config.txt"))
	return err == nil && bytes.Contains(b, []byte("katago_gaas.conf"))
}

// lizzieCommand は LizzieYzy を起動するコマンドを作る。
// 設定で指定されていなければ、LizzieYzy のフォルダの中から本体と Java を探す。
func (a *App) lizzieCommand() (*exec.Cmd, error) {
	parts := a.cfg.LizzieCmd
	if len(parts) == 0 {
		exe, args, err := lizzieProgram(a.cfg.LizzieDir)
		if err != nil {
			return nil, err
		}
		parts = append([]string{exe}, args...)
	}
	exe := parts[0]
	if !filepath.IsAbs(exe) {
		exe = filepath.Join(a.cfg.LizzieDir, exe)
	}
	if _, err := exec.LookPath(exe); err != nil {
		return nil, fmt.Errorf("LizzieYzy を起動するプログラムが見つかりません: %s", exe)
	}
	cmd := exec.Command(exe, parts[1:]...)
	cmd.Dir = a.cfg.LizzieDir
	return cmd, nil
}

// runLizzie は LizzieYzy を起動して、閉じられるまで待つ。
// ctx が取り消されたら待つのをやめて戻る(LizzieYzy は閉じない。保存していない作業を消さないため)。
func (a *App) runLizzie(ctx context.Context) error {
	cmd, err := a.lizzieCommand()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// session は1回の解析セッション: GPU を用意する → LizzieYzy を起動 → LizzieYzy を閉じたら GPU を停止。
// 途中で失敗・中断しても、終了時に必ず停止を試みる。停止を確認できなければ、停止していないものを破棄する。
// 終了コード: 0=正常 / 3=すでに起動中 / 4=GPU の借り直しを取りやめた(何も変更していない) / それ以外=異常(停止も破棄も確認できなかった場合を含む)
func (a *App) session(ctx context.Context) int {
	// 二重起動を防ぐ(2つ目が1つ目の GPU を止めてしまわないように)。
	lock, err := tryLock(a.cfg.sessionLockPath())
	if errors.Is(err, errLockBusy) {
		a.say("すでに解析セッションが動いています。先に開いているウィンドウを使ってください。")
		return 3
	}
	if err != nil {
		a.say("ロックを作れません: %s", a.cfg.sessionLockPath())
		return 1
	}
	defer lock.Unlock()

	// GPU を用意する前に、LizzieYzy 側の準備を確かめる(課金中に設定で手間取らないように)。
	if !a.lizzieConfigured() {
		a.say("LizzieYzy にエンジン設定がありません: %s", filepath.Join(a.cfg.LizzieDir, "config.txt"))
		return 1
	}
	if _, err := a.lizzieCommand(); err != nil {
		a.say("%v", err)
		return 1
	}
	a.renameLegacyEngine()

	rc := a.sessionBody(ctx)
	if rc == rcDeclined {
		// GPU の借り直しを取りやめた。何も変更していないので、停止もしない(動いているものは動いたままにする)。
		return rc
	}

	// ここから先は中断の合図があっても最後まで進む。
	a.phase(phaseStopping)
	a.out.Blank()
	bg := context.Background()
	if a.stop(bg, stopOpts{}) != 0 {
		// 止めたいのは GPU の課金なので、破棄するのは停止していないものだけにする。
		// 停止を確認できているインスタンス(停止中の予備を含む)は、ここでは破棄しない。
		a.say("停止を確認できなかったため、停止していないインスタンスがあれば破棄します。")
		if a.destroy(bg, stopOpts{live: true}) != 0 {
			rc = 1
		}
	}
	return rc
}

// renameLegacyEngine は、LizzieYzy に以前の名前(対応するサービスが vast.ai だけだったころの名前)で
// 登録されているエンジンの名前を、いまの名前に直す。名前のほか(コマンドや既定の指定)は変えない。
// 直せなくても解析には差し支えないので、失敗は知らせるだけにする。
func (a *App) renameLegacyEngine() {
	renamed, err := renameLegacyLizzieEngine(a.cfg.LizzieDir)
	if err != nil {
		a.say("LizzieYzy のエンジンの名前を直せませんでした(解析には影響しません): %v", err)
		return
	}
	if !renamed {
		return
	}
	a.say("LizzieYzy のエンジンの名前を「%s」に変えました(これまでの名前: %s)", engineName, legacyEngineName)
}

func (a *App) sessionBody(ctx context.Context) int {
	a.phase(phasePreparing)
	a.say("GPU を用意して KataGo を準備します。")
	if rc := a.start(ctx); rc != 0 {
		if rc == rcDeclined {
			return rc // 利用者が借り直しを取りやめた(失敗ではない)
		}
		a.say("準備に失敗しました。課金が残らないよう、停止を確認します。")
		if ctx.Err() != nil {
			return 130
		}
		return 1
	}

	a.out.Blank()
	a.phase(phaseAnalyzing)
	a.say("LizzieYzy を起動します。")
	a.say("LizzieYzy を閉じると、GPU を自動で停止します。")
	err := a.runLizzie(ctx)
	switch {
	case ctx.Err() != nil:
		a.say("中断されました。GPU を停止します。(LizzieYzy が開いていれば、そのまま残ります)")
		return 130
	case err == nil:
		a.say("LizzieYzy が終了しました。GPU を停止します。")
		return 0
	default:
		a.say("LizzieYzy が異常終了しました(%v)。GPU を停止します。", err)
		return 1 // 3 は「すでに起動中」専用なので、異常終了はすべて 1 にまとめる
	}
}
