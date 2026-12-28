//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// 操作用のウィンドウ。引数なしで起動したとき(ダブルクリックしたとき)に開く。
// 画面の操作は1つのスレッド(このファイルの runGUI を呼んだスレッド)だけで行い、
// 通信などの時間の掛かる処理は別の goroutine で動かして、結果を post で画面に戻す。

var (
	user32  = syscall.NewLazyDLL("user32.dll")
	gdi32   = syscall.NewLazyDLL("gdi32.dll")
	shell32 = syscall.NewLazyDLL("shell32.dll")
	ole32   = syscall.NewLazyDLL("ole32.dll")
	comctl  = syscall.NewLazyDLL("comctl32.dll")

	pRegisterClassEx     = user32.NewProc("RegisterClassExW")
	pCreateWindowEx      = user32.NewProc("CreateWindowExW")
	pDefWindowProc       = user32.NewProc("DefWindowProcW")
	pGetMessage          = user32.NewProc("GetMessageW")
	pTranslateMessage    = user32.NewProc("TranslateMessage")
	pDispatchMessage     = user32.NewProc("DispatchMessageW")
	pIsDialogMessage     = user32.NewProc("IsDialogMessageW")
	pPostMessage         = user32.NewProc("PostMessageW")
	pSendMessage         = user32.NewProc("SendMessageW")
	pPostQuitMessage     = user32.NewProc("PostQuitMessage")
	pDestroyWindow       = user32.NewProc("DestroyWindow")
	pShowWindow          = user32.NewProc("ShowWindow")
	pUpdateWindow        = user32.NewProc("UpdateWindow")
	pEnableWindow        = user32.NewProc("EnableWindow")
	pSetWindowText       = user32.NewProc("SetWindowTextW")
	pGetWindowText       = user32.NewProc("GetWindowTextW")
	pGetWindowTextLength = user32.NewProc("GetWindowTextLengthW")
	pMessageBox          = user32.NewProc("MessageBoxW")
	pLoadCursor          = user32.NewProc("LoadCursorW")
	pGetSystemMetrics    = user32.NewProc("GetSystemMetrics")
	pSystemParametersInf = user32.NewProc("SystemParametersInfoW")
	pSetFocus            = user32.NewProc("SetFocus")
	pSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	pFindWindow          = user32.NewProc("FindWindowW")
	pSetTimer            = user32.NewProc("SetTimer")
	pAdjustWindowRectEx  = user32.NewProc("AdjustWindowRectEx")
	pGetDpiForSystem     = user32.NewProc("GetDpiForSystem")
	pSetDpiAwarenessCtx  = user32.NewProc("SetProcessDpiAwarenessContext")
	pSetProcessDPIAware  = user32.NewProc("SetProcessDPIAware")
	pInvalidateRect      = user32.NewProc("InvalidateRect")
	pFlashWindow         = user32.NewProc("FlashWindow")
	pGetWindowRect       = user32.NewProc("GetWindowRect")

	pCreateFontIndirect = gdi32.NewProc("CreateFontIndirectW")

	pShellExecute        = shell32.NewProc("ShellExecuteW")
	pSHBrowseForFolder   = shell32.NewProc("SHBrowseForFolderW")
	pSHGetPathFromIDList = shell32.NewProc("SHGetPathFromIDListW")
	pExtractIconEx       = shell32.NewProc("ExtractIconExW")

	pOleInitialize  = ole32.NewProc("OleInitialize")
	pCoTaskMemFree  = ole32.NewProc("CoTaskMemFree")
	pInitCommonCtrl = comctl.NewProc("InitCommonControlsEx")

	pGetModuleHandle = kernel32.NewProc("GetModuleHandleW")
	pCreateMutex     = kernel32.NewProc("CreateMutexW")
)

const (
	wmDestroy         = 0x0002
	wmClose           = 0x0010
	wmQueryEndSession = 0x0011
	wmSetFont         = 0x0030
	wmSetIcon         = 0x0080
	wmCommand         = 0x0111
	wmTimer           = 0x0113
	wmRun             = 0x8000 + 1 // WM_APP+1: 画面のスレッドで実行する処理が届いた

	emSetSel      = 0x00B1
	emScrollCaret = 0x00B7
	emReplaceSel  = 0x00C2
	emSetLimit    = 0x00C5

	wsChild      = 0x40000000
	wsVisible    = 0x10000000
	wsTabStop    = 0x00010000
	wsVScroll    = 0x00200000
	wsMainWindow = 0x00CA0000 | 0x02000000 // 枠・タイトル・閉じる・最小化、子の領域は塗らない
	wsDialog     = 0x80C80000              // WS_POPUP|WS_CAPTION|WS_SYSMENU
	wsExEdge     = 0x00000200
	wsExDlgFrame = 0x00000001

	bsDefault   = 0x0001
	bsAutoCheck = 0x0003
	bmGetCheck  = 0x00F0
	bmSetCheck  = 0x00F1
	ssNoPrefix  = 0x0080
	esMultiline = 0x0004
	esPassword  = 0x0020
	esAutoV     = 0x0040
	esAutoH     = 0x0080
	esReadOnly  = 0x0800

	mbOK       = 0x00
	mbOKCancel = 0x01
	mbYesNo    = 0x04
	mbError    = 0x10
	mbQuestion = 0x20
	mbWarning  = 0x30
	mbInfo     = 0x40
	mbDefault2 = 0x100
	idOK       = 1
	idCancel   = 2
	idYes      = 6
)

// 部品の番号
const (
	cStart = 101 + iota
	cStop
	cDestroy
	cSetup
	cRefresh
	cSite
	cKeyPage // 入力ウィンドウの「キーのページを開く」
	cGPU     // 借りる GPU の選択欄
	cService // 使うサービスの選択欄
	cSpare   // 「再開できないときは別の GPU の予備を使う」
	cPickGo  // 破棄するインスタンスを選ぶウィンドウの「選んだものを破棄」
	cLang    // 表示の言語の選択欄
)

// 選択欄(COMBOBOX)の合図と指示
const (
	cbsDropDownList = 0x0003
	cbnSelChange    = 1
	cbAddString     = 0x0143
	cbGetCurSel     = 0x0147
	cbResetContent  = 0x014B
	cbSetCurSel     = 0x014E
)

const (
	mainClass  = "KataGoGaasMain"
	inputClass = "KataGoGaasInput"
	pickClass  = "KataGoGaasPick"
	appTitle   = "katago-gaas"
)

type wndClassEx struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   uintptr
	icon       uintptr
	cursor     uintptr
	background uintptr
	menuName   *uint16
	className  *uint16
	iconSm     uintptr
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	x, y    int32
	private uint32
}

type winRect struct{ left, top, right, bottom int32 }

type logFont struct {
	height, width, escapement, orientation, weight       int32
	italic, underline, strikeOut, charSet                byte
	outPrecision, clipPrecision, quality, pitchAndFamily byte
	faceName                                             [32]uint16
}

type nonClientMetrics struct {
	size                                                        uint32
	borderWidth, scrollWidth, scrollHeight, capWidth, capHeight int32
	captionFont                                                 logFont
	smCapWidth, smCapHeight                                     int32
	smCaptionFont                                               logFont
	menuWidth, menuHeight                                       int32
	menuFont, statusFont, messageFont                           logFont
	paddedBorderWidth                                           int32
}

type browseInfo struct {
	owner       uintptr
	root        uintptr
	displayName *uint16
	title       *uint16
	flags       uint32
	callback    uintptr
	lParam      uintptr
	image       int32
}

func u16(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(strings.ReplaceAll(s, "\x00", " "))
	if err != nil {
		p, _ = syscall.UTF16PtrFromString("")
	}
	return p
}

// gui は主ウィンドウの状態。画面のスレッドからだけ触る(queue だけは例外)。
type gui struct {
	hwnd, hStatus, hDetail, hStart, hStop, hDestroy, hLog, hSetup, hRefresh, hSite uintptr
	hGPU, hGPUHint, hService, hSpare                                               uintptr
	hLang, hLblService, hLblGPU                                                    uintptr
	font, bigFont                                                                  uintptr
	scale                                                                          float64
	imlStart, imlSetup                                                             uintptr // 1 つ目のボタンの絵柄(「起動」用と「初期設定をする」用)
	startMode                                                                      int     // いまの 1 つ目のボタン(0: まだ決めていない、1: 「起動」、2: 「初期設定をする」)
	hTip                                                                           uintptr // ボタンの名前を出す部品

	getenv func(string) string
	app    *App
	defDir string
	cfgBad string // 設定の誤り(あれば、解析を始めさせない)

	busy          string // "" / "session" / "stop" / "destroy" / "setup"
	phase         string
	phaseSince    time.Time
	price         float64 // 動作中の1時間あたりの料金(分かれば)
	gpuName       string  // 動作中のインスタンスの GPU の種類(分かれば。選んでいる種類と違うことがある)
	cancel        context.CancelFunc
	stopRequested bool
	closeWhenDone bool
	needs         []string
	refreshSeq    int
	otherNote     string // 最後に表示した「ほかのサービスにインスタンスが残っている」知らせ(同じ内容を繰り返さない)

	mu    sync.Mutex
	queue []func()

	// 入力ウィンドウ(開いている間だけ)
	input struct {
		hwnd, edit uintptr
		done       bool
		ok         bool
		text       string
	}

	// 破棄するインスタンスを選ぶウィンドウ(開いている間だけ)
	pick struct {
		hwnd    uintptr
		boxes   []uintptr
		done    bool
		ok      bool
		checked []bool
	}
}

var theGUI *gui

// post は fn を画面のスレッドで実行させる(どの goroutine から呼んでもよい)。
func (g *gui) post(fn func()) {
	g.mu.Lock()
	g.queue = append(g.queue, fn)
	g.mu.Unlock()
	pPostMessage.Call(g.hwnd, wmRun, 0, 0)
}

func (g *gui) drain() {
	for {
		g.mu.Lock()
		q := g.queue
		g.queue = nil
		g.mu.Unlock()
		if len(q) == 0 {
			return
		}
		for _, fn := range q {
			fn()
		}
	}
}

// ask は fn を画面のスレッドで実行して、結果を待つ(画面のスレッド以外から呼ぶ)。
func ask[T any](g *gui, fn func() T) T {
	ch := make(chan T, 1)
	g.post(func() { ch <- fn() })
	return <-ch
}

// --- 部品 ---

func (g *gui) px(v int) uintptr { return uintptr(int(float64(v)*g.scale + 0.5)) }

func (g *gui) control(parent uintptr, class, text string, style, exStyle uintptr, x, y, w, h int, id uintptr) uintptr {
	hInst, _, _ := pGetModuleHandle.Call(0)
	h2, _, _ := pCreateWindowEx.Call(exStyle, uintptr(unsafe.Pointer(u16(class))), uintptr(unsafe.Pointer(u16(text))),
		wsChild|wsVisible|style, g.px(x), g.px(y), g.px(w), g.px(h), parent, id, hInst, 0)
	pSendMessage.Call(h2, wmSetFont, g.font, 1)
	return h2
}

func setText(h uintptr, s string) { pSetWindowText.Call(h, uintptr(unsafe.Pointer(u16(s)))) }

func getText(h uintptr) string {
	n, _, _ := pGetWindowTextLength.Call(h)
	buf := make([]uint16, n+1)
	pGetWindowText.Call(h, uintptr(unsafe.Pointer(&buf[0])), n+1)
	return syscall.UTF16ToString(buf)
}

func enable(h uintptr, on bool) {
	v := uintptr(0)
	if on {
		v = 1
	}
	pEnableWindow.Call(h, v)
}

func (g *gui) msgBox(owner uintptr, text string, flags uintptr) uintptr {
	r, _, _ := pMessageBox.Call(owner, uintptr(unsafe.Pointer(u16(text))), uintptr(unsafe.Pointer(u16(appTitle))), flags)
	return r
}

func openURL(owner uintptr, url string) {
	pShellExecute.Call(owner, uintptr(unsafe.Pointer(u16("open"))), uintptr(unsafe.Pointer(u16(url))), 0, 0, 1)
}

// --- 記録の表示 ---

// guiWriter は Out の出力を、時刻を付けて画面の記録欄に流す。
type guiWriter struct {
	g    *gui
	mu   sync.Mutex
	part string // 改行がまだ来ていない書きかけの行
}

func (w *guiWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	text := w.part + strings.ReplaceAll(string(p), "\r\n", "\n")
	i := strings.LastIndexByte(text, '\n')
	if i < 0 {
		w.part = text
		w.mu.Unlock()
		return len(p), nil
	}
	w.part = text[i+1:]
	lines := strings.Split(text[:i], "\n")
	w.mu.Unlock()

	now := time.Now().Format("15:04:05")
	var b strings.Builder
	for _, line := range lines {
		line = strings.TrimRight(strings.TrimPrefix(line, "[katago-gaas] "), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		b.WriteString(now + "  " + line + "\r\n")
	}
	if s := b.String(); s != "" {
		w.g.post(func() { w.g.appendLog(s) })
	}
	return len(p), nil
}

func (g *gui) appendLog(s string) {
	n, _, _ := pGetWindowTextLength.Call(g.hLog)
	if n > 200000 { // 長くなりすぎたら古い半分を捨てる(全文はログファイルにある)
		old := getText(g.hLog)
		cut := len(old) / 2
		if i := strings.Index(old[cut:], "\n"); i >= 0 {
			cut += i + 1
		}
		setText(g.hLog, old[cut:])
		n, _, _ = pGetWindowTextLength.Call(g.hLog)
	}
	pSendMessage.Call(g.hLog, emSetSel, n, n)
	pSendMessage.Call(g.hLog, emReplaceSel, 0, uintptr(unsafe.Pointer(u16(s))))
	pSendMessage.Call(g.hLog, emScrollCaret, 0, 0)
	pInvalidateRect.Call(g.hLog, 0, 1) // 描き残しが出ないよう、欄の全体を描き直させる
}

// --- 状態の表示 ---

func (g *gui) setStatus(status, detail string) {
	setText(g.hStatus, status)
	setText(g.hDetail, detail)
}

func (g *gui) updateButtons() {
	idle := g.busy == ""
	hasKey := g.app.cfg.APIKey != ""
	// 1 つ目のボタンは、初期設定が済むまでは「初期設定をする」(歯車)、済んだら「起動」(三角)になる。
	mode, label, iml := 1, tr("起動"), g.imlStart
	if len(g.needs) > 0 {
		mode, label, iml = 2, tr("初期設定をする"), g.imlSetup
	}
	if mode != g.startMode {
		g.startMode = mode
		text := label
		if !g.setButtonGlyph(g.hStart, iml) {
			// 絵柄を付けられないときは、どちらの状態も文字で表示する(前の絵柄を残さない)。
			g.imlStart, g.imlSetup = 0, 0
			if len(g.needs) > 0 {
				text = tr("設定") // ボタンに収まる長さにする
			}
		}
		setText(g.hStart, text)
		g.setTip(g.hStart, cStart, label)
		pInvalidateRect.Call(g.hStart, 0, 1)
	}
	enable(g.hStart, idle && (len(g.needs) > 0 || g.cfgBad == ""))
	enable(g.hStop, hasKey && (idle || g.busy == "session" && !g.stopRequested && g.phase != phaseStopping))
	enable(g.hDestroy, hasKey && idle)
	enable(g.hSetup, idle)
	enable(g.hRefresh, idle)
	enable(g.hGPU, idle && !g.app.cfg.GPUCustom)
	enable(g.hService, idle)
	enable(g.hSpare, idle)
	enable(g.hLang, idle)
}

// syncSpare は、「再開できないときは別の GPU の予備を使う」の欄を、いまの設定に合わせる。
// 対応していないサービスでは表示しない。
func (g *gui) syncSpare() {
	cfg := g.app.cfg
	show, check := uintptr(0), uintptr(0)
	if cfg.svc().Spares {
		show = 5
	}
	if cfg.Spares {
		check = 1
	}
	pSendMessage.Call(g.hSpare, bmSetCheck, check, 0)
	pShowWindow.Call(g.hSpare, show)
	enable(g.hSpare, g.busy == "")
}

// onSpare は、「再開できないときは別の GPU の予備を使う」が押されたときの処理。設定ファイルに保存して読み直す。
func (g *gui) onSpare() {
	if g.busy != "" {
		g.syncSpare()
		return
	}
	r, _, _ := pSendMessage.Call(g.hSpare, bmGetCheck, 0, 0)
	on, value := r == 1, "0"
	if on {
		value = "1"
	}
	err := os.MkdirAll(g.app.cfg.StateDir, 0o700)
	if err == nil {
		err = setIni(g.app.cfg.iniPath(), "USE_SPARES", value)
	}
	if err != nil {
		g.app.say("設定を保存できませんでした: %v", err)
		g.syncSpare()
		return
	}
	g.reload(false)
	switch {
	case g.app.cfg.Spares != on:
		g.app.say("設定を変えられませんでした(環境変数 USE_SPARES が設定されていると、そちらが使われます)")
	case on:
		g.app.say("選んでいる GPU のインスタンスを再開できないときは、ほかの GPU の停止中のインスタンスを起動します")
		g.app.say("GPU を切り替えても、停止中のインスタンスは破棄せずに残します(停止中も 1 台ごとにディスク料金が掛かります)")
		if sv := g.app.cfg.svc(); sv.StartQueues {
			g.app.say("%s では、再開を断られたインスタンスは残さずに破棄します(後からひとりでに起動して課金が始まるのを防ぐためです)", sv.Name)
		}
	default:
		g.app.say("ほかの GPU の停止中のインスタンスは使いません。停止中のインスタンスが複数あるときは、「破棄」で 1 台にしてから起動してください")
	}
	g.refresh()
}

// syncService は、サービスの選択欄と、管理画面のボタンの名前を、いまの設定に合わせる。
func (g *gui) syncService() {
	cur := g.app.cfg.svc()
	pSendMessage.Call(g.hService, cbResetContent, 0, 0)
	for i, sv := range services {
		pSendMessage.Call(g.hService, cbAddString, 0, uintptr(unsafe.Pointer(u16(sv.Name))))
		if sv == cur {
			pSendMessage.Call(g.hService, cbSetCurSel, uintptr(i), 0)
		}
	}
	site := trf("%s の管理画面", cur.Name)
	setText(g.hSite, site)
	g.setTip(g.hSite, cSite, site)
	enable(g.hService, g.busy == "")
}

// onService は、選択欄でサービスが選ばれたときの処理。設定ファイルに保存して読み直す。
// 切り替える前のサービスのインスタンスには何もしない(残っていれば、状態の表示のときに知らせる)。
func (g *gui) onService() {
	if g.busy != "" {
		g.syncService()
		return
	}
	i, _, _ := pSendMessage.Call(g.hService, cbGetCurSel, 0, 0)
	if int(i) < 0 || int(i) >= len(services) || services[i] == g.app.cfg.svc() {
		return
	}
	sv := services[i]
	err := os.MkdirAll(g.app.cfg.StateDir, 0o700)
	if err == nil {
		err = setIni(g.app.cfg.iniPath(), "SERVICE", sv.ID)
	}
	if err != nil {
		g.app.say("サービスの選択を保存できませんでした: %v", err)
		g.syncService()
		return
	}
	g.reload(false)
	if g.app.cfg.svc() == sv {
		g.app.say("使うサービスを %s にしました", sv.Name)
	} else {
		g.app.say("使うサービスを変えられませんでした(環境変数 SERVICE が設定されていると、そちらが使われます)")
	}
	g.otherNote = ""
	g.refresh()
}

// syncGPU は、選択欄と、その横の説明を、いまの設定に合わせる。
func (g *gui) syncGPU() {
	cfg := g.app.cfg
	pSendMessage.Call(g.hGPU, cbResetContent, 0, 0)
	if cfg.GPUCustom {
		// 設定ファイルで検索する名前を直接指定しているときは、画面からは変えない
		pSendMessage.Call(g.hGPU, cbAddString, 0, uintptr(unsafe.Pointer(u16(tr("設定ファイルの指定")))))
		pSendMessage.Call(g.hGPU, cbSetCurSel, 0, 0)
	} else {
		for i, p := range gpuPresets {
			pSendMessage.Call(g.hGPU, cbAddString, 0, uintptr(unsafe.Pointer(u16(p.Name))))
			if p.Name == cfg.GPU {
				pSendMessage.Call(g.hGPU, cbSetCurSel, uintptr(i), 0)
			}
		}
	}
	hint := trf("料金の上限 $%s/時 ・ ディスク %d GB", cfg.MaxPrice, cfg.DiskGB)
	if cfg.GPUCustom {
		hint = strings.Join(cfg.GPUNames, " / ") + tr(" ・ ") + hint
	}
	setText(g.hGPUHint, hint)
	enable(g.hGPU, g.busy == "" && !cfg.GPUCustom)
}

// onGPU は、選択欄で GPU の種類が選ばれたときの処理。設定ファイルに保存して読み直す。
func (g *gui) onGPU() {
	if g.busy != "" || g.app.cfg.GPUCustom {
		g.syncGPU()
		return
	}
	i, _, _ := pSendMessage.Call(g.hGPU, cbGetCurSel, 0, 0)
	if int(i) < 0 || int(i) >= len(gpuPresets) || gpuPresets[i].Name == g.app.cfg.GPU {
		return
	}
	name := gpuPresets[i].Name
	err := os.MkdirAll(g.app.cfg.StateDir, 0o700)
	if err == nil {
		err = setIni(g.app.cfg.iniPath(), "GPU", name)
	}
	if err != nil {
		g.app.say("GPU の選択を保存できませんでした: %v", err)
		g.syncGPU()
		return
	}
	g.reload(false)
	cfg := g.app.cfg
	if cfg.GPU == name && !cfg.GPUCustom {
		g.app.say("借りる GPU を %s にしました(料金の上限 $%s/時)。次に新しく借りるときから使います", name, cfg.MaxPrice)
	} else {
		g.app.say("借りる GPU を変えられませんでした(環境変数 GPU か GPU_NAMES が設定されていると、そちらが使われます)")
	}
	g.refresh()
}

// langNames は、表示の言語の選択欄に並べる名前(langJA、langEN の順)。
var langNames = []string{"日本語", "English"}

// syncLang は、言語の選択欄を、いまの表示の言語に合わせる。
func (g *gui) syncLang() {
	pSendMessage.Call(g.hLang, cbSetCurSel, uintptr(lang()), 0)
}

// applyLang は、作ったときに文字を入れた部品を、いまの表示の言語に書き換える。
// 状態の表示や選択欄の横の説明は、このあとの読み直しと状態の確認で書き換わる。
func (g *gui) applyLang() {
	setText(g.hLblService, tr("サービス:"))
	setText(g.hLblGPU, tr("借りる GPU:"))
	setText(g.hSpare, tr("再開できないときは別の GPU の予備を使う"))
	setText(g.hSetup, tr("初期設定"))
	setText(g.hRefresh, tr("状態を更新"))
	g.setTip(g.hSetup, cSetup, tr("初期設定"))
	g.setTip(g.hRefresh, cRefresh, tr("状態を更新"))
	setText(g.hStop, tr("停止"))
	setText(g.hDestroy, tr("破棄"))
	g.setTip(g.hStop, cStop, tr("停止"))
	g.setTip(g.hDestroy, cDestroy, tr("破棄"))
	g.startMode = 0 // 1 つ目のボタンの名前は updateButtons が付け直す
	g.syncLang()
}

// onLang は、選択欄で表示の言語が選ばれたときの処理。設定ファイルに保存して読み直す。
func (g *gui) onLang() {
	if g.busy != "" {
		g.syncLang()
		return
	}
	i, _, _ := pSendMessage.Call(g.hLang, cbGetCurSel, 0, 0)
	if int(i) < 0 || int(i) >= len(langNames) || langID(i) == lang() {
		return
	}
	want := langID(i)
	err := os.MkdirAll(g.app.cfg.StateDir, 0o700)
	if err == nil {
		err = setIni(g.app.cfg.iniPath(), "UI_LANG", want.code())
	}
	if err != nil {
		g.app.say("表示の言語を保存できませんでした: %v", err)
		g.syncLang()
		return
	}
	g.reload(false)
	if lang() == want {
		g.app.say("表示の言語を %s にしました", langNames[want])
	} else {
		g.app.say("表示の言語を変えられませんでした(環境変数 UI_LANG が設定されていると、そちらが使われます)")
		g.syncLang()
	}
	g.otherNote = ""
	g.refresh()
}

func elapsedText(d time.Duration) string {
	s := int(d.Seconds())
	if s < 3600 {
		return fmt.Sprintf("%d:%02d", s/60, s%60)
	}
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}

// showPhase は解析セッションの進み具合を表示する(1秒ごとにも呼ばれる)。
func (g *gui) showPhase() {
	el := elapsedText(time.Since(g.phaseSince))
	switch g.phase {
	case phasePreparing:
		g.setStatus(tr("GPU を準備しています…"), trf("経過 %s ・ 準備ができると LizzieYzy が開きます", el))
	case phaseAnalyzing:
		d := trf("経過 %s", el)
		if g.price > 0 {
			name := "GPU"
			if g.gpuName != "" {
				name = g.gpuName
			}
			d += trf(" ・ %s $%.3f/時", name, g.price)
		}
		g.setStatus(tr("解析中(LizzieYzy を閉じると GPU を停止します)"), d)
	case phaseStopping:
		g.setStatus(tr("GPU を停止しています…"), trf("経過 %s ・ 停止を確認するまでお待ちください", el))
	}
}

func (g *gui) setPhase(p string) {
	g.phase, g.phaseSince = p, time.Now()
	g.showPhase()
	g.updateButtons()
	if p == phaseAnalyzing {
		// 料金を表示するために、使っているインスタンスの情報を1回取る
		app := g.app
		if id := app.active(); id != "" {
			go func() {
				inst, err := app.api.ShowInstance(context.Background(), 30*time.Second, id)
				if err == nil && inst != nil {
					g.post(func() {
						// 取っている間に別のセッションに替わっていたら使わない
						if g.busy == "session" && g.app == app && app.active() == id {
							g.price, g.gpuName = inst.DphTotal, inst.GPUName
						}
					})
				}
			}()
		}
	}
}

// refresh は、いまの状態(初期設定の要否、インスタンス、残高)を調べて表示する。
func (g *gui) refresh() {
	if g.busy != "" {
		return
	}
	g.needs = g.app.setupNeeds()
	g.updateButtons()
	g.refreshSeq++
	seq := g.refreshSeq
	app := g.app
	// ほかのサービスに KataGo 用のインスタンスが残っていれば知らせる(何も変更しない)。
	// いま選んでいるサービスの初期設定が済んでいなくても調べる(切り替えた直後に気づけるように)。
	go func() {
		note := strings.Join(otherServiceNotes(context.Background(), g.defDir, g.getenv, app.cfg), "\n")
		g.post(func() {
			if seq != g.refreshSeq || g.app != app || note == g.otherNote {
				return
			}
			g.otherNote = note
			for _, line := range strings.Split(note, "\n") {
				if line != "" {
					app.say("%s", line)
				}
			}
		})
	}()
	if app.cfg.APIKey == "" {
		g.setStatus(tr("初期設定が必要です"), trf("「初期設定」を押して、%s の API キーなどを設定してください", app.cfg.svc().Name))
		return
	}
	if len(g.needs) > 0 {
		g.setStatus(tr("初期設定が必要です"), trf("未設定: %s", strings.Join(g.needs, tr("、"))))
	} else {
		g.setStatus(tr("状態を確認しています…"), "")
	}
	go func() {
		ctx := context.Background()
		l, err := app.peek(ctx, 60*time.Second) // 表示のためだけの取得(記録は変更しない)
		credit := "?"
		if err == nil {
			credit = app.creditText(ctx)
		}
		pending := false
		if err == nil {
			_, pending = app.pendingUnresolved(l, time.Now())
		}
		g.post(func() {
			if g.busy != "" || seq != g.refreshSeq {
				return
			}
			g.showSnapshot(l, err, credit, pending)
		})
	}()
}

func (g *gui) showSnapshot(l *listing, err error, credit string, pending bool) {
	if err != nil {
		g.setStatus(tr("状態を取得できませんでした"), tr("インターネット接続を確かめて「状態を更新」を押してください"))
		return
	}
	mine := l.mine()
	running, runningPrice, disk := 0, 0.0, 0.0
	var names []string
	for i := range mine {
		if !mine[i].stopped() {
			running++
			runningPrice = mine[i].DphTotal
		}
		disk += mine[i].monthlyDisk()
		if n := mine[i].GPUName; n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	sort.SliceStable(names, func(a, b int) bool { return gpuRank(names[a]) < gpuRank(names[b]) })
	bal := trf("残高 $%s", credit)
	var status, detail string
	switch {
	case running > 0:
		status = tr("GPU が動いています(課金中)")
		detail = trf("%s ・ 使い終わったら「停止」を押してください", bal)
		if running == 1 && runningPrice > 0 {
			detail = trf("GPU $%.3f/時 ・ %s", runningPrice, detail)
		}
	case pending:
		// 前からある停止中のインスタンスが見えていても、借りる要求の結果はまだ分かっていない
		status = tr("借りる要求の結果を確認できていません")
		detail = trf("%s ・ 数分後に「状態を更新」を押してください", bal)
	case len(mine) == 0 && l.others() != 0:
		// このプログラムの対象外のインスタンスがあるので、課金が無いとは言い切らない
		status = tr("KataGo 用のインスタンスなし")
		detail = trf("%s ・ ほかのインスタンスが %d 件あります(「%s の管理画面」で確認してください)", bal, l.others(), g.app.cfg.svc().Name)
	case len(mine) == 0:
		status = tr("インスタンスなし(課金は発生していません)")
		detail = trf("%s ・ 「起動」で新しく借ります(準備に数分かかります)", bal)
	case len(mine) == 1:
		status = tr("停止中(GPU の課金なし)")
		if l.others() != 0 {
			// このプログラムの対象外のインスタンスがあるので、課金が無いとは言い切らない
			status = tr("KataGo 用の GPU は停止中")
		}
		detail = trf("ディスク料金 月 $%s ・ %s", formatMoney(mine[0].monthlyDisk()), bal)
		if name := mine[0].GPUName; name != "" {
			detail = name + tr(" ・ ") + detail
		}
	case g.app.cfg.spares():
		// 停止中のインスタンスを GPU の種類ごとに残している
		status = tr("停止中(GPU の課金なし)")
		if l.others() != 0 {
			status = tr("KataGo 用の GPU は停止中")
		}
		detail = trf("%d 台 ・ ディスク料金 月 $%s ・ %s", len(mine), formatMoney(disk), bal)
		if len(names) > 0 {
			detail = trf("%s の %s", strings.Join(names, tr("・")), detail)
		}
	default:
		status = trf("停止中のインスタンスが %d 件あります", len(mine))
		detail = trf("%s ・ 「破棄」で整理してから起動してください", bal)
	}
	if len(g.needs) > 0 {
		if running == 0 {
			return // 初期設定の案内を表示したままにする
		}
		detail = trf("未設定: %s", strings.Join(g.needs, tr("、")))
		g.setStatus(status, detail)
		return
	}
	if n := l.others(); n != 0 && len(mine) != 0 {
		detail += trf(" ・ ほかのインスタンス %d 件(課金は管理画面で確認)", n)
	}
	g.setStatus(status, detail)
}

// --- 操作 ---

func (g *gui) begin(kind string) {
	g.busy, g.stopRequested, g.price, g.gpuName = kind, false, 0, ""
	g.updateButtons()
}

func (g *gui) finish() {
	g.busy, g.phase, g.cancel = "", "", nil
	g.app.onPhase = nil
	g.refresh()
}

func (g *gui) onStart() {
	if g.busy != "" {
		return
	}
	if len(g.needs) > 0 {
		g.runSetup()
		return
	}
	// 設定を読み直して、誤りがあれば借りる前に知らせる
	if !g.reload(true) {
		return
	}
	// 読み直した設定(API キーが変わっていることがある)でも初期設定が済んでいることを確かめる
	if g.needs = g.app.setupNeeds(); len(g.needs) > 0 {
		g.app.say("初期設定が済んでいません(未設定: %s)。「初期設定」を押してください", strings.Join(g.needs, tr("、")))
		g.refresh()
		return
	}
	g.begin("session")
	ctx, cancel := context.WithCancel(context.Background())
	g.cancel = cancel
	app := g.app
	app.onPhase = func(p string) { g.post(func() { g.setPhase(p) }) }
	app.confirmSwitch = func(have, want string) bool {
		q := trf("いまあるインスタンスの GPU は %s です。\r\n選んでいる GPU は %s です。\r\n\r\n"+
			"いまのインスタンスを破棄して、%s を新しく借りますか?\r\n"+
			"(準備に数分かかります。「いいえ」を選ぶと何も変更しません)", have, want, want)
		return ask(g, func() bool { return g.msgBox(g.hwnd, q, mbYesNo|mbQuestion|mbDefault2) == idYes })
	}
	go func() {
		rc := app.session(ctx)
		cancel()
		g.post(func() {
			done := g.closeWhenDone
			g.closeWhenDone = false
			g.finish()
			// 130 は「途中でやめて、後始末(停止の確認)まで済んだ」ことを表す。
			switch {
			case done && (rc == 0 || rc == 130):
				pDestroyWindow.Call(g.hwnd)
			case rc != 0 && rc != 130 && rc != rcDeclined:
				pFlashWindow.Call(g.hwnd, 1) // 正常に終わらなかったので、気づけるように知らせる
			}
		})
	}()
}

func (g *gui) onStop() {
	switch g.busy {
	case "session":
		if g.cancel != nil && !g.stopRequested {
			g.stopRequested = true
			g.app.say("「停止」が押されました")
			g.cancel()
			g.updateButtons()
		}
	case "":
		g.begin("stop")
		g.setStatus(tr("GPU を停止しています…"), tr("停止を確認するまでお待ちください"))
		app := g.app
		go func() {
			app.stop(context.Background(), stopOpts{})
			g.post(g.finish)
		}()
	}
}

// pickMax は、破棄するインスタンスを選ぶウィンドウに並べる台数の上限(これより多いときは、まとめて破棄するかだけを尋ねる)。
const pickMax = 16

// onDestroy は「破棄」が押されたときの処理。KataGo 用のインスタンスが複数あれば、破棄するものを選んでもらう。
func (g *gui) onDestroy() {
	if g.busy != "" {
		return
	}
	g.begin("destroy")
	g.setStatus(tr("インスタンスを確認しています…"), "")
	app := g.app
	go func() {
		// 表示のためだけの取得(記録は変更しない)。取得できなくても、まとめて破棄するかは尋ねる。
		var mine []Instance
		if l, err := app.peek(context.Background(), 30*time.Second); err == nil {
			mine = l.mine()
		}
		g.post(func() {
			var only []string
			if len(mine) >= 2 && len(mine) <= pickMax {
				ids, ok := g.pickBox(mine)
				if !ok {
					g.finish()
					return
				}
				if len(ids) < len(mine) {
					only = ids // すべて選んだときは、これまでどおり KataGo 用をすべて破棄する
				}
			} else {
				if len(mine) > pickMax {
					app.say("KataGo 用のインスタンスが %d 台あるため、選ぶ画面は出しません(1 台ずつ破棄するときは、コマンドの destroy に ID を指定します)", len(mine))
				}
				q := tr("KataGo 用のインスタンスを、ディスクごと破棄します。\r\n\r\n" +
					"KataGo 用のインスタンスの課金は完全に止まります。次回は新しく借りるので、準備に数分かかります。\r\n破棄しますか?")
				if g.msgBox(g.hwnd, q, mbYesNo|mbWarning|mbDefault2) != idYes {
					g.finish()
					return
				}
			}
			g.setStatus(tr("インスタンスを破棄しています…"), tr("破棄を確認するまでお待ちください"))
			go func() {
				app.destroy(context.Background(), stopOpts{only: only})
				g.post(g.finish)
			}()
		})
	}()
}

// pickBox は、破棄するインスタンスを選ぶウィンドウを開いて、閉じられるまで待つ。
// 選ばれたインスタンスの ID を返す。取りやめたときは ok = false。
func (g *gui) pickBox(mine []Instance) (ids []string, ok bool) {
	const w, rowH, top = 540, 26, 62
	h := top + rowH*len(mine) + 14 + 32 + 16
	hInst, _, _ := pGetModuleHandle.Call(0)
	var r winRect
	pGetWindowRect.Call(g.hwnd, uintptr(unsafe.Pointer(&r)))
	rc := winRect{0, 0, int32(g.px(w)), int32(g.px(h))}
	pAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&rc)), wsDialog, 0, wsExDlgFrame)
	dlg, _, _ := pCreateWindowEx.Call(wsExDlgFrame, uintptr(unsafe.Pointer(u16(pickClass))), uintptr(unsafe.Pointer(u16(tr("インスタンスの破棄")))),
		wsDialog, uintptr(r.left+int32(g.px(30))), uintptr(r.top+int32(g.px(60))), uintptr(rc.right-rc.left), uintptr(rc.bottom-rc.top), g.hwnd, 0, hInst, 0)
	if dlg == 0 {
		return nil, false
	}
	p := &g.pick
	p.hwnd, p.done, p.ok, p.boxes, p.checked = dlg, false, false, nil, nil
	g.control(dlg, "STATIC", tr("破棄するインスタンスを選んでください。\r\n選んだインスタンスは、ディスクごと破棄します(元に戻せません)。"), ssNoPrefix, 0, 16, 14, w-32, 40, 0)
	for n := range mine {
		i := &mine[n]
		gpu, state := i.GPUName, tr("停止中")
		if gpu == "" {
			gpu = "GPU"
		}
		if !i.stopped() {
			state = tr("停止していません")
		}
		text := trf("%s ・ %s ・ ディスク料金 月 $%s ・ %s", gpu, state, formatMoney(i.monthlyDisk()), i.ID)
		box := g.control(dlg, "BUTTON", text, wsTabStop|bsAutoCheck, 0, 20, top+rowH*n, w-40, 22, 0)
		pSendMessage.Call(box, bmSetCheck, 1, 0)
		p.boxes = append(p.boxes, box)
	}
	g.control(dlg, "BUTTON", tr("選んだものを破棄"), wsTabStop, 0, w-16-100-8-150, h-16-32, 150, 32, cPickGo)
	cancel := g.control(dlg, "BUTTON", tr("キャンセル"), wsTabStop|bsDefault, 0, w-16-100, h-16-32, 100, 32, idCancel)

	g.modal(dlg, cancel, &p.done)
	p.hwnd, p.boxes = 0, nil
	if !p.ok {
		return nil, false
	}
	for n, on := range p.checked {
		if on && n < len(mine) {
			ids = append(ids, mine[n].ID)
		}
	}
	return ids, len(ids) > 0
}

func pickProc(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
	g := theGUI
	p := &g.pick
	switch msg {
	case wmCommand:
		switch wp & 0xffff {
		case cPickGo:
			p.checked = p.checked[:0]
			any := false
			for _, box := range p.boxes {
				r, _, _ := pSendMessage.Call(box, bmGetCheck, 0, 0)
				p.checked = append(p.checked, r == 1)
				any = any || r == 1
			}
			if !any {
				g.msgBox(hwnd, tr("破棄するインスタンスを選んでください。"), mbOK|mbInfo)
				return 0
			}
			p.ok, p.done = true, true
			return 0
		case idCancel:
			p.done = true
			return 0
		case idOK:
			return 0 // Enter キーでは破棄しない(「選んだものを破棄」を押したときだけ)
		}
	case wmClose:
		p.done = true
		return 0
	case wmRun:
		g.drain()
		return 0
	}
	r, _, _ := pDefWindowProc.Call(hwnd, uintptr(msg), wp, lp)
	return r
}

// modal は、子のウィンドウ dlg を表示して、*done が true になるまで主ウィンドウを操作できなくする。
// 終わったら dlg を閉じる。
func (g *gui) modal(dlg, focus uintptr, done *bool) {
	enable(g.hwnd, false)
	pShowWindow.Call(dlg, 5)
	pSetFocus.Call(focus)
	var m winMsg
	for !*done {
		ret, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			pPostQuitMessage.Call(m.wParam) // 終了の合図は外側の繰り返しに渡す
			break
		}
		if ok, _, _ := pIsDialogMessage.Call(dlg, uintptr(unsafe.Pointer(&m))); ok != 0 {
			continue
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
	enable(g.hwnd, true)
	pDestroyWindow.Call(dlg)
	pSetForegroundWindow.Call(g.hwnd)
}

func (g *gui) onSetup() {
	if g.busy != "" {
		return
	}
	if len(g.app.setupNeeds()) == 0 {
		q := trf("初期設定は済んでいます。\r\n\r\n%s の API キーを入れ直しますか?", g.app.cfg.svc().Name)
		if g.msgBox(g.hwnd, q, mbYesNo|mbQuestion|mbDefault2) != idYes {
			return
		}
		cfg := *g.app.cfg
		cfg.APIKey = ""
		g.setApp(&cfg)
	}
	g.runSetup()
}

func (g *gui) runSetup() {
	// 初期設定は設定(API キーなど)を書き換えながら進むので、専用の App に切り替えてから始める。
	cfg := *g.app.cfg
	g.setApp(&cfg)
	g.begin("setup")
	g.setStatus(tr("初期設定をしています…"), "")
	app := g.app
	go func() {
		ok := app.setup(context.Background(), guiSetupUI{g})
		g.post(func() {
			if sv := app.cfg.svc(); ok && (g.getenv(sv.KeyEnv) != "" || g.getenv(sv.KeyFileEnv) != "") {
				app.say("注意: 環境変数 %s(または %s)が設定されています。画面で保存したキーではなく、環境変数のキーが使われます", sv.KeyEnv, sv.KeyFileEnv)
			}
			g.busy = ""
			if !app.keyRejected {
				// このあとの表示と操作に使うキーを、ふだんと同じ優先順(環境変数 → 保存したキー)で決め直す。
				// 入れ直しを取り消したときは、これで保存してあるキーに戻る。
				// (キーが受け付けられなかった場合は読み直さず、初期設定が必要な状態のままにする)
				g.reload(false)
			}
			g.finish()
		})
	}()
}

// guiSetupUI は初期設定からの問い合わせを、画面のスレッドで表示する。
type guiSetupUI struct{ g *gui }

func (u guiSetupUI) AskAPIKey(message string) (string, bool) {
	type res struct {
		s  string
		ok bool
	}
	r := ask(u.g, func() res { s, ok := u.g.inputBox(message); return res{s, ok} })
	return r.s, r.ok
}

func (u guiSetupUI) Confirm(message string) bool {
	return ask(u.g, func() bool { return u.g.msgBox(u.g.hwnd, message, mbYesNo|mbQuestion) == idYes })
}

func (u guiSetupUI) Info(message string) {
	ask(u.g, func() bool { u.g.msgBox(u.g.hwnd, message, mbOK|mbInfo); return true })
}

func (u guiSetupUI) PickFolder(message string) (string, bool) {
	type res struct {
		s  string
		ok bool
	}
	r := ask(u.g, func() res {
		if u.g.msgBox(u.g.hwnd, message, mbOKCancel|mbInfo) != idOK {
			return res{}
		}
		s, ok := u.g.pickFolder(tr("LizzieYzy のフォルダを選んでください"))
		return res{s, ok}
	})
	return r.s, r.ok
}

func (g *gui) pickFolder(title string) (string, bool) {
	var display [260]uint16
	bi := browseInfo{owner: g.hwnd, displayName: &display[0], title: u16(title),
		flags: 0x0001 | 0x0010 | 0x0040 | 0x0200} // フォルダのみ・入力欄あり・新しい形・「新しいフォルダ」なし
	pidl, _, _ := pSHBrowseForFolder.Call(uintptr(unsafe.Pointer(&bi)))
	if pidl == 0 {
		return "", false
	}
	defer pCoTaskMemFree.Call(pidl)
	var path [1024]uint16
	if r, _, _ := pSHGetPathFromIDList.Call(pidl, uintptr(unsafe.Pointer(&path[0]))); r == 0 {
		return "", false
	}
	return syscall.UTF16ToString(path[:]), true
}

// inputBox は API キーの入力ウィンドウを開いて、閉じられるまで待つ。
func (g *gui) inputBox(message string) (string, bool) {
	const w, h = 520, 290
	hInst, _, _ := pGetModuleHandle.Call(0)
	var r winRect
	pGetWindowRect.Call(g.hwnd, uintptr(unsafe.Pointer(&r)))
	rc := winRect{0, 0, int32(g.px(w)), int32(g.px(h))}
	pAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&rc)), wsDialog, 0, wsExDlgFrame)
	dlg, _, _ := pCreateWindowEx.Call(wsExDlgFrame, uintptr(unsafe.Pointer(u16(inputClass))), uintptr(unsafe.Pointer(u16(trf("%s の API キー", g.app.cfg.svc().Name)))),
		wsDialog, uintptr(r.left+int32(g.px(30))), uintptr(r.top+int32(g.px(60))), uintptr(rc.right-rc.left), uintptr(rc.bottom-rc.top), g.hwnd, 0, hInst, 0)
	if dlg == 0 {
		return "", false
	}
	in := &g.input
	in.hwnd, in.done, in.ok, in.text = dlg, false, false, ""
	g.control(dlg, "STATIC", message, ssNoPrefix, 0, 16, 14, w-32, 150, 0)
	in.edit = g.control(dlg, "EDIT", "", wsTabStop|esAutoH|esPassword, wsExEdge, 16, 172, w-32, 26, 0)
	g.control(dlg, "BUTTON", "OK", wsTabStop|bsDefault, 0, w-16-100-8-100, h-16-32, 100, 32, idOK)
	g.control(dlg, "BUTTON", tr("キャンセル"), wsTabStop, 0, w-16-100, h-16-32, 100, 32, idCancel)
	g.control(dlg, "BUTTON", tr("キーのページを開く"), wsTabStop, 0, 16, h-16-32, 170, 32, cKeyPage)

	g.modal(dlg, in.edit, &in.done)
	in.hwnd, in.edit = 0, 0
	text, ok := in.text, in.ok
	in.text = ""
	return text, ok
}

func inputProc(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
	g := theGUI
	switch msg {
	case wmCommand:
		switch wp & 0xffff {
		case idOK:
			g.input.text, g.input.ok, g.input.done = getText(g.input.edit), true, true
			return 0
		case idCancel:
			g.input.done = true
			return 0
		case cKeyPage:
			openURL(hwnd, g.app.cfg.svc().KeyPageURL)
			return 0
		}
	case wmClose:
		g.input.done = true
		return 0
	case wmRun:
		g.drain()
		return 0
	}
	r, _, _ := pDefWindowProc.Call(hwnd, uintptr(msg), wp, lp)
	return r
}

// onClose は主ウィンドウを閉じようとしたときの処理。GPU を動かしたまま閉じない。
func (g *gui) onClose() {
	switch g.busy {
	case "":
		pDestroyWindow.Call(g.hwnd)
	case "session":
		if g.stopRequested || g.phase == phaseStopping {
			g.closeWhenDone = true
			g.msgBox(g.hwnd, tr("GPU を停止しています。\r\n停止を確認したら、このウィンドウは自動で閉じます。"), mbOK|mbInfo)
			return
		}
		q := tr("解析セッションの途中です。\r\n\r\nGPU を停止して終了しますか?\r\n(LizzieYzy が開いていれば、そのまま残ります)")
		if g.msgBox(g.hwnd, q, mbYesNo|mbWarning|mbDefault2) == idYes && g.busy == "session" {
			g.closeWhenDone = true
			g.onStop()
		}
	default:
		g.msgBox(g.hwnd, tr("処理の途中です。終わるまでお待ちください。"), mbOK|mbInfo)
	}
}

func mainProc(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
	g := theGUI
	switch msg {
	case wmRun:
		g.drain()
		return 0
	case wmCommand:
		switch wp & 0xffff {
		case cStart:
			g.onStart()
		case cStop:
			g.onStop()
		case cDestroy:
			g.onDestroy()
		case cSetup:
			g.onSetup()
		case cRefresh:
			g.reload(false)
			g.refresh()
		case cSite:
			openURL(hwnd, g.app.cfg.consoleURL())
		case cGPU:
			if (wp>>16)&0xffff == cbnSelChange {
				g.onGPU()
			}
		case cService:
			if (wp>>16)&0xffff == cbnSelChange {
				g.onService()
			}
		case cSpare:
			if (wp>>16)&0xffff == 0 { // 押された
				g.onSpare()
			}
		case cLang:
			if (wp>>16)&0xffff == cbnSelChange {
				g.onLang()
			}
		}
		return 0
	case wmTimer:
		if g.busy == "session" && g.phase != "" {
			g.showPhase()
		}
		return 0
	case wmClose:
		g.onClose()
		return 0
	case wmQueryEndSession:
		// ログオフ・シャットダウン: 後始末を最後まで行う時間が無いので、すぐ停止を要求する。
		if g.busy == "session" {
			g.app.emergency("stop", g.cancel)
		}
		return 1
	case wmDestroy:
		pPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := pDefWindowProc.Call(hwnd, uintptr(msg), wp, lp)
	return r
}

// setApp は、設定を差し替えた新しい App に切り替える(処理をしていないときだけ呼ぶ)。
// 裏で動いている状態の確認などは、切り替える前の App を使い続けるので、互いに影響しない。
func (g *gui) setApp(cfg *Config) {
	g.app = &App{cfg: cfg, api: newProvider(cfg), out: g.app.out}
}

// reload は設定と API キーを読み直す。strict のときは、設定に誤りがあれば知らせて false を返す。
func (g *gui) reload(strict bool) bool {
	if g.busy != "" {
		return false
	}
	// 表示の言語は、設定を読む前に決める(設定の誤りの知らせも、その言語で出す)。
	prev := lang()
	initLang(g.defDir, g.getenv)
	if lang() != prev {
		g.applyLang()
	}
	cfg, warns, err := loadConfigMode(g.defDir, g.getenv, true)
	if err != nil {
		g.app.say("設定を読めません: %v", err)
		return false
	}
	g.cfgBad = strings.Join(warns, " / ")
	key, kerr := loadAPIKey(cfg.svc(), cfg.StateDir, g.getenv)
	if kerr != nil && !errors.Is(kerr, errNoAPIKey) {
		g.app.say("%v", kerr)
	}
	cfg.APIKey = key
	g.setApp(cfg)
	g.syncService()
	g.syncGPU()
	g.syncSpare()
	if g.cfgBad != "" {
		g.app.say("設定に誤りがあります: %s", g.cfgBad)
		if strict {
			g.msgBox(g.hwnd, trf("設定に誤りがあるため、解析を始められません。\r\n\r\n%s\r\n\r\n設定ファイル: %s", g.cfgBad, cfg.iniPath()), mbOK|mbError)
			g.updateButtons()
			return false
		}
	}
	return true
}

func registerClass(name string, proc any, icon uintptr) {
	hInst, _, _ := pGetModuleHandle.Call(0)
	cursor, _, _ := pLoadCursor.Call(0, 32512) // 矢印
	wc := wndClassEx{wndProc: syscall.NewCallback(proc), instance: hInst, icon: icon, iconSm: icon, cursor: cursor,
		background: 15 + 1, className: u16(name)} // COLOR_3DFACE
	wc.size = uint32(unsafe.Sizeof(wc))
	pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc)))
}

func fatalBox(text string) int {
	pMessageBox.Call(0, uintptr(unsafe.Pointer(u16(text))), uintptr(unsafe.Pointer(u16(appTitle))), mbOK|mbError)
	return 1
}

// runGUI は操作用のウィンドウを開いて、閉じられるまで動く。戻り値は終了コード。
func runGUI(getenv func(string) string) int {
	runtime.LockOSThread()
	initLangFor(getenv)
	if pSetDpiAwarenessCtx.Find() == nil {
		pSetDpiAwarenessCtx.Call(^uintptr(1)) // システムの倍率に合わせる(-2)
	} else {
		pSetProcessDPIAware.Call()
	}
	pOleInitialize.Call(0)
	icc := struct{ size, icc uint32 }{8, 0x4000 | 0x00FF} // 標準の部品と、ボタンの名前を出す部品
	pInitCommonCtrl.Call(uintptr(unsafe.Pointer(&icc)))

	defDir, err := defaultStateDir(getenv)
	if err != nil {
		return fatalBox(err.Error())
	}
	cfg, warns, err := loadConfigMode(defDir, getenv, true)
	if err != nil {
		return fatalBox(trf("設定を読めません。\r\n\r\n%s", err.Error()))
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return fatalBox(trf("フォルダを作れません。\r\n\r\n%s", cfg.StateDir))
	}

	// 同じ設定フォルダを使うウィンドウは1つだけにする。すでにあれば、それを手前に出して終わる。
	mname := "Local\\katago-gaas-" + keyStamp(strings.ToLower(cfg.StateDir))
	if h, _, e := pCreateMutex.Call(0, 0, uintptr(unsafe.Pointer(u16(mname)))); h != 0 && e == syscall.Errno(183) {
		if w, _, _ := pFindWindow.Call(uintptr(unsafe.Pointer(u16(mainClass))), 0); w != 0 {
			pShowWindow.Call(w, 9)
			pSetForegroundWindow.Call(w)
		}
		return 0
	}

	g := &gui{getenv: getenv, defDir: defDir, cfgBad: strings.Join(warns, " / "), scale: 1}
	theGUI = g
	if pGetDpiForSystem.Find() == nil {
		if d, _, _ := pGetDpiForSystem.Call(); d >= 96 {
			g.scale = float64(d) / 96
		}
	}

	// 文字: Windows の標準の文字と、その大きい太字(状態の表示用)
	ncm := nonClientMetrics{}
	ncm.size = uint32(unsafe.Sizeof(ncm))
	if r, _, _ := pSystemParametersInf.Call(0x0029, uintptr(ncm.size), uintptr(unsafe.Pointer(&ncm)), 0); r != 0 {
		lf := ncm.messageFont
		g.font, _, _ = pCreateFontIndirect.Call(uintptr(unsafe.Pointer(&lf)))
		lf.height = lf.height * 14 / 10
		lf.weight = 700
		g.bigFont, _, _ = pCreateFontIndirect.Call(uintptr(unsafe.Pointer(&lf)))
	}

	var icon uintptr
	if exe, err := os.Executable(); err == nil {
		pExtractIconEx.Call(uintptr(unsafe.Pointer(u16(exe))), 0, uintptr(unsafe.Pointer(&icon)), 0, 1)
	}
	registerClass(mainClass, mainProc, icon)
	registerClass(inputClass, inputProc, icon)
	registerClass(pickClass, pickProc, icon)

	const cw, ch = 620, 518
	rc := winRect{0, 0, int32(g.px(cw)), int32(g.px(ch))}
	pAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&rc)), wsMainWindow, 0, 0)
	ww, wh := rc.right-rc.left, rc.bottom-rc.top
	sw, _, _ := pGetSystemMetrics.Call(0)
	sh, _, _ := pGetSystemMetrics.Call(1)
	x, y := (int32(sw)-ww)/2, (int32(sh)-wh)/3
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	hInst, _, _ := pGetModuleHandle.Call(0)
	g.hwnd, _, _ = pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(u16(mainClass))), uintptr(unsafe.Pointer(u16(appTitle))),
		wsMainWindow, uintptr(x), uintptr(y), uintptr(ww), uintptr(wh), 0, 0, hInst, 0)
	if g.hwnd == 0 {
		return fatalBox(tr("ウィンドウを作れませんでした。"))
	}
	if icon != 0 {
		pSendMessage.Call(g.hwnd, wmSetIcon, 1, icon)
		pSendMessage.Call(g.hwnd, wmSetIcon, 0, icon)
	}

	const m, iw = 16, cw - 32
	// 上の段: 左に状態、右に主な操作の 3 つ(絵柄だけのボタン)。その下に、状態の補足を幅いっぱいに出す。
	const bw, bh, bgap, by = 40, 32, 6, 15
	const bx = m + iw - 3*bw - 2*bgap
	g.hStatus = g.control(g.hwnd, "STATIC", "", ssNoPrefix, 0, m, 16, bx-m-12, 30, 0)
	pSendMessage.Call(g.hStatus, wmSetFont, g.bigFont, 1)
	g.hStart = g.control(g.hwnd, "BUTTON", tr("起動"), wsTabStop|bsDefault, 0, bx, by, bw, bh, cStart)
	g.hStop = g.control(g.hwnd, "BUTTON", tr("停止"), wsTabStop, 0, bx+bw+bgap, by, bw, bh, cStop)
	g.hDestroy = g.control(g.hwnd, "BUTTON", tr("破棄"), wsTabStop, 0, bx+2*(bw+bgap), by, bw, bh, cDestroy)
	glyph := int(g.px(16))
	g.imlStart = glyphImageList(glyph, colorStart, glyphPlay, glyphPlayLine)
	g.imlSetup = glyphImageList(glyph, colorSetup, glyphSetup)
	if g.imlStart == 0 || g.imlSetup == 0 {
		g.imlStart, g.imlSetup = 0, 0 // 片方だけ作れたときも、1 つ目のボタンは文字で表示する
	}
	g.startMode = 1
	if !g.setButtonGlyph(g.hStart, g.imlStart) {
		g.imlStart, g.imlSetup = 0, 0
	}
	g.setButtonGlyph(g.hStop, glyphImageList(glyph, colorStop, glyphStop, glyphStopLine))
	g.setButtonGlyph(g.hDestroy, glyphImageList(glyph, colorDestroy, glyphDelete))
	g.addTip(g.hStart, cStart, bx, by, bw, bh, tr("起動"))
	g.addTip(g.hStop, cStop, bx+bw+bgap, by, bw, bh, tr("停止"))
	g.addTip(g.hDestroy, cDestroy, bx+2*(bw+bgap), by, bw, bh, tr("破棄"))
	g.hDetail = g.control(g.hwnd, "STATIC", "", ssNoPrefix, 0, m, 62, iw, 22, 0)
	// 選択欄。高さには、開いたときの一覧の分を含める
	const y2 = 96
	g.hLblService = g.control(g.hwnd, "STATIC", tr("サービス:"), ssNoPrefix, 0, m, y2+4, 76, 22, 0)
	g.hService = g.control(g.hwnd, "COMBOBOX", "", wsTabStop|wsVScroll|cbsDropDownList, 0, m+78, y2, 150, 200, cService)
	g.hSpare = g.control(g.hwnd, "BUTTON", tr("再開できないときは別の GPU の予備を使う"), wsTabStop|bsAutoCheck, 0, m+240, y2+2, iw-240, 22, cSpare)
	g.hLblGPU = g.control(g.hwnd, "STATIC", tr("借りる GPU:"), ssNoPrefix, 0, m, y2+36, 76, 22, 0)
	g.hGPU = g.control(g.hwnd, "COMBOBOX", "", wsTabStop|wsVScroll|cbsDropDownList, 0, m+78, y2+32, 150, 200, cGPU)
	g.hGPUHint = g.control(g.hwnd, "STATIC", "", ssNoPrefix, 0, m+240, y2+36, iw-240, 22, 0)
	// 記録欄と、下のボタン
	const y3, y4 = y2 + 68, ch - 12 - 30
	g.hLog = g.control(g.hwnd, "EDIT", "", wsTabStop|wsVScroll|esMultiline|esReadOnly|esAutoV, wsExEdge, m, y3, iw, y4-12-y3, 0)
	pSendMessage.Call(g.hLog, emSetLimit, 0, 0)
	// 下の段の左: 補助の操作 3 つ。上の段と同じく絵柄だけのボタンにして、マウスを載せたときに名前を出す。
	// 絵柄を作れない環境では、これまでどおり文字のボタンを並べる。
	// 線だけの絵柄は細く見えるので、少し太らせる。
	imlSetup := glyphImageListBold(glyph, colorSetup, boldSetup*glyph/16, glyphSetup)
	imlRefresh := glyphImageListBold(glyph, colorRefresh, boldLine*glyph/16, glyphRefresh)
	imlSite := glyphImageListBold(glyph, colorSite, boldLine*glyph/16, glyphOpenNew, glyphGlobe)
	tx, tw := [3]int{m, m + 130, m + 260}, [3]int{120, 120, 170}
	icons := imlSetup != 0 && imlRefresh != 0 && imlSite != 0
	if icons {
		tx, tw = [3]int{m, m + bw + bgap, m + 2*(bw+bgap)}, [3]int{bw, bw, bw}
	}
	g.hSetup = g.control(g.hwnd, "BUTTON", tr("初期設定"), wsTabStop, 0, tx[0], y4, tw[0], 30, cSetup)
	g.hRefresh = g.control(g.hwnd, "BUTTON", tr("状態を更新"), wsTabStop, 0, tx[1], y4, tw[1], 30, cRefresh)
	g.hSite = g.control(g.hwnd, "BUTTON", "", wsTabStop, 0, tx[2], y4, tw[2], 30, cSite)
	if icons {
		g.setButtonGlyph(g.hSetup, imlSetup)
		g.setButtonGlyph(g.hRefresh, imlRefresh)
		g.setButtonGlyph(g.hSite, imlSite)
		g.addTip(g.hSetup, cSetup, tx[0], y4, tw[0], 30, tr("初期設定"))
		g.addTip(g.hRefresh, cRefresh, tx[1], y4, tw[1], 30, tr("状態を更新"))
		g.addTip(g.hSite, cSite, tx[2], y4, tw[2], 30, "") // 名前はサービスで変わるので、syncService が付ける
	}
	// 表示の言語の選択欄(言語の名前は訳さない)と、版の表示
	g.hLang = g.control(g.hwnd, "COMBOBOX", "", wsTabStop|wsVScroll|cbsDropDownList, 0, m+440, y4+3, 90, 200, cLang)
	for _, name := range langNames {
		pSendMessage.Call(g.hLang, cbAddString, 0, uintptr(unsafe.Pointer(u16(name))))
	}
	g.syncLang()
	g.control(g.hwnd, "STATIC", "v"+version, ssNoPrefix|0x0002, 0, m+536, y4+6, iw-536, 20, 0) // 右寄せ

	out := &Out{w: &guiWriter{g: g}}
	if f := openLog(cfg.logPath()); f != nil {
		defer f.Close()
		out.log = f
		fmt.Fprintf(f, "%s --- window\n", time.Now().Format("2006-01-02 15:04:05"))
	}
	key, kerr := loadAPIKey(cfg.svc(), cfg.StateDir, getenv)
	cfg.APIKey = key
	g.app = &App{cfg: cfg, api: newProvider(cfg), out: out}
	if kerr != nil && !errors.Is(kerr, errNoAPIKey) {
		g.app.say("%v", kerr)
	}
	if g.cfgBad != "" {
		g.app.say("設定に誤りがあります(その項目は既定値で動きます。直すまで解析は始められません): %s", g.cfgBad)
		g.app.say("設定ファイル: %s", cfg.iniPath())
	}
	g.syncService()
	g.syncGPU()
	g.syncSpare()

	pSetTimer.Call(g.hwnd, 1, 1000, 0)
	pShowWindow.Call(g.hwnd, 5)
	pUpdateWindow.Call(g.hwnd)
	pSetFocus.Call(g.hStart)
	g.refresh()

	var msg winMsg
	for {
		ret, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		if ok, _, _ := pIsDialogMessage.Call(g.hwnd, uintptr(unsafe.Pointer(&msg))); ok != 0 {
			continue
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
	return 0
}
