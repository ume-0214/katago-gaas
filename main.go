// katago-gaas: GPU の貸し出しサービス(vast.ai / RunPod)の GPU で KataGo を動かし、LizzieYzy から使うための道具。
// サービスの API と ssh だけを使う(WSL も、サービスごとのコマンドも要らない)。
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"
)

const version = "3.4.0"

func usage(w io.Writer) {
	fmt.Fprint(w, tr(`使い方: katago-gaas [コマンド]

  (コマンドなし)  操作用のウィンドウを開く(Windows)
  session   GPU を用意して LizzieYzy を起動し、閉じたら GPU を停止する
  start     GPU を用意するだけ(停止中なら再開、無ければ新しく借りる)
  stop      GPU を停止する(ディスクは残す。次回は短い時間で再開できる)
  destroy   インスタンスを破棄する(課金を完全に止める)。後ろにインスタンスの ID を並べると、それだけを破棄する
  status    いまの状態と残高を表示する
  version   バージョンを表示する

使うサービス(vast.ai / RunPod)は、ウィンドウで選ぶか、設定ファイルの SERVICE で指定する。
`))
}

func main() {
	if len(os.Args) < 2 {
		os.Exit(runGUI(os.Getenv))
	}
	os.Exit(run(os.Args[1:], os.Getenv, consoleStdout()))
}

// spawnDetachedFn は、このウィンドウが閉じられても動き続ける別プロセスを起動する(テストで差し替える)。
var spawnDetachedFn = spawnDetached

func run(args []string, getenv func(string) string, stdout io.Writer) int {
	initLangFor(getenv)
	if len(args) == 0 {
		usage(stdout)
		return 2
	}
	name := strings.ToLower(args[0]) // 案内の文に出るボタンの名前(Stop など)のまま打っても通るようにする
	afterClose := false
	var only []string // destroy で、破棄するインスタンスを ID で指定したとき
	for _, x := range args[1:] {
		switch {
		case x == "--after-close":
			afterClose = true // ウィンドウが閉じられた後に、裏で後始末として呼ばれた
		case name == "destroy" && !strings.HasPrefix(x, "-") && reAliasID.MatchString(x):
			only = append(only, x)
		default:
			usage(stdout)
			return 2
		}
	}
	switch name {
	case "version", "--version":
		fmt.Fprintln(stdout, "katago-gaas", version)
		return 0
	case "session", "start", "stop", "destroy", "status":
	default:
		usage(stdout)
		return 2
	}

	out := &Out{w: stdout}
	if afterClose {
		out.w = io.Discard
	}
	defDir, err := defaultStateDir(getenv)
	if err != nil {
		out.Say("%v", err)
		return 1
	}
	// 借りる操作(session / start)は設定に誤りがあれば始めない。
	// 停止・破棄・状態表示は、誤りのある項目を既定値に置き換えてでも実行する。
	lenient := name != "session" && name != "start"
	cfg, warns, err := loadConfigMode(defDir, getenv, lenient)
	if err != nil {
		out.Say("設定に誤りがあります: %v", err)
		return 1
	}
	for _, w := range warns {
		out.Say("設定に誤りがあるため、その項目は既定値を使います: %s", w)
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		out.Say("フォルダを作れません: %s", cfg.StateDir)
		return 1
	}
	if f := openLog(cfg.logPath()); f != nil {
		defer f.Close()
		out.log = f
		fmt.Fprintf(f, "%s --- %s %v\n", time.Now().Format("2006-01-02 15:04:05"), name, args[1:])
	}
	cfg.APIKey, err = loadAPIKey(cfg.svc(), cfg.StateDir, getenv)
	if err != nil {
		out.Say("%v", err)
		out.Say("katago-gaas を引数なしで起動して(ダブルクリックして)、初期設定で API キーを入力してください。")
		return 1
	}
	app := &App{cfg: cfg, api: newProvider(cfg), out: out}
	ignorePipe()

	bg := context.Background()
	// どのコマンドでも、終わりに、選んでいないほうのサービスにインスタンスが残っていたら知らせる(そちらには何もしない)。
	others := func(rc int) int {
		if afterClose {
			return rc
		}
		for _, note := range otherServiceNotes(bg, defDir, getenv, cfg) {
			out.Say("%s", note)
		}
		return rc
	}
	switch name {
	case "session":
		ctx, cancel := context.WithCancel(bg)
		defer cancel()
		app.watchSignals(cancel, true, "stop")
		return others(app.session(ctx))
	case "start":
		ctx, cancel := context.WithCancel(bg)
		defer cancel()
		app.watchSignals(cancel, true, "stop")
		return others(app.start(ctx))
	case "stop":
		if !afterClose {
			app.watchSignals(nil, false, "stop")
		}
		return others(app.stop(bg, stopOpts{settle: afterClose}))
	case "destroy":
		if !afterClose {
			app.watchSignals(nil, false, "destroy", only...) // 引き継ぐ先でも、同じインスタンスだけを破棄する
		}
		return others(app.destroy(bg, stopOpts{settle: afterClose, only: only}))
	default:
		return others(app.status(bg))
	}
}

// openLog はログファイルを追記で開く。大きくなっていたら1世代だけ残して作り直す。
func openLog(path string) *os.File {
	if st, err := os.Stat(path); err == nil && st.Size() > 1<<20 {
		_ = os.Remove(path + ".old")
		_ = os.Rename(path, path+".old")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil
	}
	return f
}

// watchSignals は中断の合図を受け取る。
//   - Ctrl+C(handleInterrupt が true のとき): cancel を呼び、本体が後始末をしてから終わる。
//   - ウィンドウを閉じる・ログオフ・シャットダウン: Windows は数秒でこのプログラムを強制終了するので、
//     後始末が間に合わない。すぐに停止を要求し、確認は別プロセス(afterCmd)に引き継ぐ。
//
// handleInterrupt が false のとき、Ctrl+C は既定どおりその場で終了する。
// afterArgs は afterCmd に付ける引数(破棄するインスタンスの ID)。
func (a *App) watchSignals(cancel context.CancelFunc, handleInterrupt bool, afterCmd string, afterArgs ...string) {
	sigs := termSignals()
	if !closeKills && !handleInterrupt {
		return
	}
	if handleInterrupt {
		sigs = append(sigs, os.Interrupt)
	}
	c := make(chan os.Signal, 8)
	signal.Notify(c, sigs...)
	hookConsoleSignals(c, handleInterrupt)
	go func() {
		first := true
		var once sync.Once
		for sig := range c {
			if closeKills && sig != os.Interrupt {
				once.Do(func() { a.emergency(afterCmd, cancel, afterArgs...) })
				continue
			}
			if cancel == nil {
				continue
			}
			if first {
				first = false
				a.say("中断の合図を受け取りました。GPU の後始末をします(このままお待ちください)")
				cancel()
			} else {
				a.say("後始末の途中です。このままお待ちください")
			}
		}
	}()
}

// emergency は、このプログラムがまもなく強制終了されるときの処置。
// 確認つきの後始末を別プロセスに引き継ぎ、使っているインスタンスにはすぐ停止を要求する。
// afterArgs は引き継ぐ先に渡す引数(破棄するインスタンスを ID で指定していたときの、その ID)。
func (a *App) emergency(afterCmd string, cancel context.CancelFunc, afterArgs ...string) {
	spawned := false
	if exe, err := os.Executable(); err == nil {
		spawned = spawnDetachedFn(exe, append([]string{afterCmd, "--after-close"}, afterArgs...)...) == nil
	}
	var wg sync.WaitGroup
	if id := a.active(); id != "" && afterCmd == "stop" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = a.api.SetState(context.Background(), 4*time.Second, id, "stopped")
		}()
	}
	if spawned {
		a.say("ウィンドウが閉じられます。GPU の後始末は裏で続けます(記録: %s)", a.cfg.logPath())
	} else {
		a.say("【警告】ウィンドウが閉じられます。後始末を引き継げませんでした。必ず確認してください: %s", a.cfg.consoleURL())
	}
	if cancel != nil {
		cancel()
	}
	wg.Wait()
}
