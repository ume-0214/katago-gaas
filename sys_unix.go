//go:build !windows

package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

// closeKills: Windows 以外では、終了の合図を受けても後始末を最後まで実行できる。
const closeKills = false

func termSignals() []os.Signal { return []os.Signal{syscall.SIGTERM, syscall.SIGHUP} }

// osLang: Windows 以外(テスト用)では、いつも日本語にする。
func osLang() langID { return langJA }

// ignorePipe: 出力先が閉じていても止まらないようにする。
func ignorePipe() { signal.Ignore(syscall.SIGPIPE) }

func spawnDetached(exe string, args ...string) error {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// fileLock はファイルの排他ロック。プロセスが終了すれば OS が解放する。
type fileLock struct{ f *os.File }

// tryLock はロックを取る。ほかのプロセス(または同じプロセスの別の箇所)が持っていれば errLockBusy。
func tryLock(path string) (*fileLock, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errLockBusy
		}
		return nil, err
	}
	return &fileLock{f: f}, nil
}

func (l *fileLock) Unlock() {
	if l != nil && l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
}

// hideWindow は Windows 専用の処置(ここでは何もしない)。
func hideWindow(cmd *exec.Cmd) {}

// protect / unprotect は Windows 専用の保護(ここではそのまま返す)。
func protect(plain []byte) ([]byte, error) { return plain, nil }
func unprotect(enc []byte) ([]byte, error) { return enc, nil }

func consoleStdout() io.Writer { return os.Stdout }

// hookConsoleSignals は Windows 専用(ここでは何もしない)。
func hookConsoleSignals(c chan<- os.Signal, handleInterrupt bool) {}

// runGUI は Windows 専用。
func runGUI(getenv func(string) string) int {
	initLangFor(getenv)
	usage(os.Stderr)
	return 2
}
