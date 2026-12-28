//go:build windows

package main

import (
	"io"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

// closeKills: ウィンドウを閉じると、Windows が数秒でこのプログラムを強制終了する。
const closeKills = true

// termSignals は「まもなく終了させられる」合図。Windows ではウィンドウを閉じる・ログオフ・
// シャットダウンが SIGTERM として届く。
func termSignals() []os.Signal { return []os.Signal{syscall.SIGTERM} }

func ignorePipe() {}

// osLang は Windows の表示言語から、表示の言語を決める(日本語のときだけ日本語、ほかは英語)。
func osLang() langID {
	id, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetUserDefaultUILanguage").Call()
	if id&0x3ff == 0x11 { // LANG_JAPANESE
		return langJA
	}
	return langEN
}

const (
	detachedProcess       = 0x00000008
	createNewProcessGroup = 0x00000200
)

// spawnDetached は、このウィンドウ(コンソール)に属さない別プロセスを起動する。
// ウィンドウが閉じられても巻き添えで終了させられない。
func spawnDetached(exe string, args ...string) error {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | createNewProcessGroup}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

var procLockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

const (
	lockfileFailImmediately = 0x1
	lockfileExclusiveLock   = 0x2
	errorLockViolation      = syscall.Errno(33)
)

// fileLock はファイルの排他ロック。プロセスが終了すれば(強制終了でも)OS が解放する。
type fileLock struct{ f *os.File }

// tryLock はロックを取る。ほかのプロセス(または同じプロセスの別の箇所)が持っていれば errLockBusy。
func tryLock(path string) (*fileLock, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	var ol syscall.Overlapped
	r, _, e := procLockFileEx.Call(f.Fd(), lockfileExclusiveLock|lockfileFailImmediately, 0, 1, 0, uintptr(unsafe.Pointer(&ol)))
	if r == 0 {
		f.Close()
		if e == errorLockViolation {
			return nil, errLockBusy
		}
		return nil, e
	}
	return &fileLock{f: f}, nil
}

func (l *fileLock) Unlock() {
	if l != nil && l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
}

// --- 子プロセスの窓 ---

const createNoWindow = 0x08000000

// hideWindow は、子プロセス(ssh など)が黒い窓を開かないようにする。
// 窓を持たないプログラムからコンソール用のプログラムを起動すると、指定しない限り窓が開く。
func hideWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}

// --- API キーの保護(DPAPI: ログオン中のユーザーだけが元に戻せる) ---

var (
	crypt32              = syscall.NewLazyDLL("crypt32.dll")
	kernel32             = syscall.NewLazyDLL("kernel32.dll")
	procCryptProtect     = crypt32.NewProc("CryptProtectData")
	procCryptUnprotect   = crypt32.NewProc("CryptUnprotectData")
	procLocalFree        = kernel32.NewProc("LocalFree")
	procAttachConsole    = kernel32.NewProc("AttachConsole")
	procGetStdHandle     = kernel32.NewProc("GetStdHandle")
	procGetFileType      = kernel32.NewProc("GetFileType")
	cryptUIForbiddenFlag = uintptr(0x1)
)

type dataBlob struct {
	size uint32
	data *byte
}

func blobOf(b []byte) dataBlob {
	if len(b) == 0 {
		return dataBlob{}
	}
	return dataBlob{size: uint32(len(b)), data: &b[0]}
}

func (b *dataBlob) bytes() []byte {
	if b.data == nil || b.size == 0 {
		return nil
	}
	out := make([]byte, b.size)
	copy(out, unsafe.Slice(b.data, b.size))
	return out
}

func cryptCall(proc *syscall.LazyProc, in []byte) ([]byte, error) {
	src := blobOf(in)
	var dst dataBlob
	r, _, e := proc.Call(uintptr(unsafe.Pointer(&src)), 0, 0, 0, 0, cryptUIForbiddenFlag, uintptr(unsafe.Pointer(&dst)))
	if r == 0 {
		return nil, e
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(dst.data)))
	return dst.bytes(), nil
}

func protect(plain []byte) ([]byte, error) { return cryptCall(procCryptProtect, plain) }
func unprotect(enc []byte) ([]byte, error) { return cryptCall(procCryptUnprotect, enc) }

// --- コマンドとして呼ばれたときの出力先 ---

// consoleStdout は、コマンドプロンプトなどから引数付きで呼ばれたときの出力先を返す。
// このプログラムは窓を持つ種類として作られているので、出力先が渡されていなければ
// 呼び出し元のコンソールにつないで、そこへ書く。つなげなければ os.Stdout のまま。
// コンソールへは文字として書く(バイト列のまま書くと、コンソールの文字コードによっては文字化けする)。
func consoleStdout() io.Writer {
	const stdOutputHandle = ^uintptr(10) // (DWORD)-11
	h, _, _ := procGetStdHandle.Call(stdOutputHandle)
	if h != 0 && h != ^uintptr(0) {
		var mode uint32
		if syscall.GetConsoleMode(syscall.Handle(h), &mode) == nil {
			return consoleWriter{syscall.Handle(h)}
		}
		if t, _, _ := procGetFileType.Call(h); t != 0 {
			return os.Stdout // ファイルやパイプに向けられている
		}
	}
	const attachParentProcess = ^uintptr(0)
	if r, _, _ := procAttachConsole.Call(attachParentProcess); r == 0 {
		return os.Stdout
	}
	// コンソールにつなぐと、中断・終了の合図の受け取り口が初期状態に戻る(Go が起動時に登録したものも外れる)。
	// 合図を受け取れないと後始末ができないので、登録し直す。
	if r, _, _ := procSetConsoleCtrlHandler.Call(syscall.NewCallback(consoleCtrl), 1); r != 0 {
		consoleReattached = true
	}
	name, _ := syscall.UTF16PtrFromString("CONOUT$")
	con, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		return os.Stdout
	}
	return consoleWriter{con}
}

var (
	procSetConsoleCtrlHandler = kernel32.NewProc("SetConsoleCtrlHandler")
	consoleReattached         bool
	consoleSignals            = make(chan os.Signal, 8)
	interruptWatched          atomic.Bool // Ctrl+C を自分で処理する(後始末をしてから終わる)
	closeWatched              atomic.Bool // ウィンドウを閉じる・ログオフ・シャットダウンを自分で処理する
)

// consoleCtrl は、つなぎ直したコンソールからの合図を受け取る(Windows が別のスレッドで呼ぶ)。
func consoleCtrl(event uint32) uintptr {
	switch event {
	case 0, 1: // Ctrl+C / Ctrl+Break
		if !interruptWatched.Load() {
			return 0 // 既定の動作(その場で終了)に任せる
		}
		select {
		case consoleSignals <- os.Interrupt:
		default:
		}
		return 1
	case 2, 5, 6: // ウィンドウを閉じる / ログオフ / シャットダウン
		if !closeWatched.Load() {
			return 0
		}
		select {
		case consoleSignals <- syscall.SIGTERM:
		default:
		}
		// ここから戻ると Windows がすぐにこのプログラムを終了させる。
		// 強制終了されるまでの数秒を後始末に使えるよう、戻らずに待つ。
		time.Sleep(time.Hour)
	}
	return 0
}

// hookConsoleSignals は、つなぎ直したコンソールからの合図を c に流す(つなぎ直していなければ何もしない)。
func hookConsoleSignals(c chan<- os.Signal, handleInterrupt bool) {
	if !consoleReattached {
		return
	}
	if handleInterrupt {
		interruptWatched.Store(true)
	}
	closeWatched.Store(true)
	go func() {
		for s := range consoleSignals {
			c <- s
		}
	}()
}

// consoleWriter はコンソールへ文字として書く。
type consoleWriter struct{ h syscall.Handle }

func (w consoleWriter) Write(p []byte) (int, error) {
	u := utf16.Encode([]rune(string(p)))
	for len(u) > 0 {
		n := len(u)
		if n > 8000 {
			n = 8000
		}
		var done uint32
		if err := syscall.WriteConsole(w.h, &u[0], uint32(n), &done, nil); err != nil {
			return 0, err
		}
		if done == 0 {
			break
		}
		u = u[done:]
	}
	return len(p), nil
}
