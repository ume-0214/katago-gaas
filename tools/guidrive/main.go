//go:build windows

// guidrive は、開発中にウィンドウの動作を確かめるための小さな道具。
// ウィンドウを探す・部品の一覧を出す・ボタンを押す・文字を入れる・画像に保存する、ができる。
//
//	guidrive list
//	guidrive tree  <窓>
//	guidrive tips  <窓>
//	guidrive shot  <窓> <出力.png>
//	guidrive click <窓> <ボタンの文字>
//	guidrive combo <窓> <項目の番号> [何番目の選択欄]
//	guidrive settext <窓> <部品の種類> <何番目> <文字の入ったファイル>
//	guidrive gettext <窓> <部品の種類> <何番目>
//	guidrive redraw <窓>
//	guidrive editinfo <窓> <部品の種類> <何番目>
//	guidrive close <窓>
//	guidrive wait  <窓> <秒>
//
// <窓> は "class=種類" / "title=題名の一部" / "0x番号" のいずれか。
package main

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32 = syscall.NewLazyDLL("user32.dll")
	gdi32  = syscall.NewLazyDLL("gdi32.dll")

	pEnumWindows      = user32.NewProc("EnumWindows")
	pEnumChildWindows = user32.NewProc("EnumChildWindows")
	pGetClassName     = user32.NewProc("GetClassNameW")
	pGetWindowText    = user32.NewProc("GetWindowTextW")
	pSendMessage      = user32.NewProc("SendMessageW")
	pPostMessage      = user32.NewProc("PostMessageW")
	pIsWindowVisible  = user32.NewProc("IsWindowVisible")
	pIsWindowEnabled  = user32.NewProc("IsWindowEnabled")
	pGetWindowRect    = user32.NewProc("GetWindowRect")
	pGetDlgCtrlID     = user32.NewProc("GetDlgCtrlID")
	pPrintWindow      = user32.NewProc("PrintWindow")
	pGetDC            = user32.NewProc("GetDC")
	pReleaseDC        = user32.NewProc("ReleaseDC")
	pGetWindowPID     = user32.NewProc("GetWindowThreadProcessId")

	pCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	pCreateDIBSection   = gdi32.NewProc("CreateDIBSection")
	pSelectObject       = gdi32.NewProc("SelectObject")
	pDeleteObject       = gdi32.NewProc("DeleteObject")
	pDeleteDC           = gdi32.NewProc("DeleteDC")
)

type rect struct{ left, top, right, bottom int32 }

func className(h uintptr) string {
	var b [256]uint16
	pGetClassName.Call(h, uintptr(unsafe.Pointer(&b[0])), 256)
	return syscall.UTF16ToString(b[:])
}

// text は部品の文字を取る(ほかのプロセスの入力欄からも取れるよう WM_GETTEXT を使う)。
func text(h uintptr) string {
	n, _, _ := pSendMessage.Call(h, 0x000E, 0, 0) // WM_GETTEXTLENGTH
	b := make([]uint16, n+1)
	pSendMessage.Call(h, 0x000D, n+1, uintptr(unsafe.Pointer(&b[0]))) // WM_GETTEXT
	return syscall.UTF16ToString(b)
}

func topWindows() []uintptr {
	var out []uintptr
	cb := syscall.NewCallback(func(h, _ uintptr) uintptr {
		if v, _, _ := pIsWindowVisible.Call(h); v != 0 {
			out = append(out, h)
		}
		return 1
	})
	pEnumWindows.Call(cb, 0)
	return out
}

func children(parent uintptr) []uintptr {
	var out []uintptr
	cb := syscall.NewCallback(func(h, _ uintptr) uintptr {
		out = append(out, h)
		return 1
	})
	pEnumChildWindows.Call(parent, cb, 0)
	return out
}

func find(sel string) uintptr {
	if strings.HasPrefix(sel, "0x") {
		v, _ := strconv.ParseUint(sel[2:], 16, 64)
		return uintptr(v)
	}
	kind, want, ok := strings.Cut(sel, "=")
	if !ok {
		kind, want = "title", sel
	}
	for _, h := range topWindows() {
		switch kind {
		case "class":
			if className(h) == want {
				return h
			}
		default:
			if strings.Contains(text(h), want) {
				return h
			}
		}
	}
	return 0
}

func must(sel string) uintptr {
	h := find(sel)
	if h == 0 {
		fmt.Println("window not found:", sel)
		os.Exit(1)
	}
	return h
}

func nth(parent uintptr, class string, index int) uintptr {
	n := 0
	for _, c := range children(parent) {
		if strings.EqualFold(className(c), class) {
			if n == index {
				return c
			}
			n++
		}
	}
	fmt.Printf("control not found: %s #%d\n", class, index)
	os.Exit(1)
	return 0
}

func shot(h uintptr, path string) error {
	var r rect
	pGetWindowRect.Call(h, uintptr(unsafe.Pointer(&r)))
	w, ht := int(r.right-r.left), int(r.bottom-r.top)
	if w <= 0 || ht <= 0 {
		return fmt.Errorf("empty window")
	}
	screen, _, _ := pGetDC.Call(0)
	defer pReleaseDC.Call(0, screen)
	dc, _, _ := pCreateCompatibleDC.Call(screen)
	defer pDeleteDC.Call(dc)
	bi := struct {
		size          uint32
		width, height int32
		planes, bits  uint16
		compression   uint32
		sizeImage     uint32
		xppm, yppm    int32
		used, imp     uint32
	}{size: 40, width: int32(w), height: -int32(ht), planes: 1, bits: 32}
	var bitsPtr unsafe.Pointer
	bmp, _, _ := pCreateDIBSection.Call(dc, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bitsPtr)), 0, 0)
	if bmp == 0 || bitsPtr == nil {
		return fmt.Errorf("CreateDIBSection failed")
	}
	defer pDeleteObject.Call(bmp)
	old, _, _ := pSelectObject.Call(dc, bmp)
	pPrintWindow.Call(h, dc, 2) // PW_RENDERFULLCONTENT
	pSelectObject.Call(dc, old)
	src := unsafe.Slice((*byte)(bitsPtr), w*ht*4)
	img := image.NewNRGBA(image.Rect(0, 0, w, ht))
	for i := 0; i < w*ht; i++ {
		img.Pix[i*4+0] = src[i*4+2]
		img.Pix[i*4+1] = src[i*4+1]
		img.Pix[i*4+2] = src[i*4+0]
		img.Pix[i*4+3] = 255
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

func main() {
	a := os.Args[1:]
	if len(a) == 0 {
		fmt.Println("usage: guidrive list|tree|shot|click|combo|settext|gettext|close|wait ...")
		os.Exit(2)
	}
	switch a[0] {
	case "list":
		for _, h := range topWindows() {
			c := className(h)
			if strings.HasPrefix(c, "KataGoGaas") || c == "#32770" || strings.Contains(text(h), "Lizzie") {
				var pid uint32
				pGetWindowPID.Call(h, uintptr(unsafe.Pointer(&pid)))
				fmt.Printf("0x%x pid=%d class=%s title=%q\n", h, pid, c, text(h))
			}
		}
	case "tips":
		// <窓> と同じプログラムが持つ、ボタンの名前を出す部品(見えていないものを含む)と、登録の数を出す。
		var want uint32
		pGetWindowPID.Call(must(a[1]), uintptr(unsafe.Pointer(&want)))
		cb := syscall.NewCallback(func(h, _ uintptr) uintptr {
			var pid uint32
			pGetWindowPID.Call(h, uintptr(unsafe.Pointer(&pid)))
			if pid == want && className(h) == "tooltips_class32" {
				n, _, _ := pSendMessage.Call(h, 0x040D, 0, 0) // TTM_GETTOOLCOUNT
				fmt.Printf("0x%x tools=%d\n", h, n)
			}
			return 1
		})
		pEnumWindows.Call(cb, 0)
	case "tree":
		h := must(a[1])
		fmt.Printf("0x%x class=%s title=%q\n", h, className(h), text(h))
		for _, c := range children(h) {
			id, _, _ := pGetDlgCtrlID.Call(c)
			en, _, _ := pIsWindowEnabled.Call(c)
			t := text(c)
			if strings.EqualFold(className(c), "Edit") && len(t) > 4000 {
				t = "..." + t[len(t)-4000:]
			}
			fmt.Printf("  0x%x id=%d class=%s enabled=%d text=%q\n", c, id, className(c), en, t)
		}
	case "shot":
		if err := shot(must(a[1]), a[2]); err != nil {
			fmt.Println("shot failed:", err)
			os.Exit(1)
		}
	case "click":
		h := must(a[1])
		for _, c := range children(h) {
			if strings.EqualFold(className(c), "Button") && strings.Contains(text(c), a[2]) {
				if en, _, _ := pIsWindowEnabled.Call(c); en == 0 {
					fmt.Println("button disabled:", a[2])
					os.Exit(1)
				}
				pPostMessage.Call(c, 0x00F5, 0, 0) // BM_CLICK
				return
			}
		}
		fmt.Println("button not found:", a[2])
		os.Exit(1)
	case "combo":
		// combo <窓> <番号> [何番目の選択欄]: 選択欄の項目を選び、利用者が選んだときと同じ合図を親に送る
		h := must(a[1])
		idx, _ := strconv.Atoi(a[2])
		skip := 0
		if len(a) > 3 {
			skip, _ = strconv.Atoi(a[3])
		}
		for _, c := range children(h) {
			if strings.EqualFold(className(c), "ComboBox") {
				if skip > 0 {
					skip--
					continue
				}
				id, _, _ := pGetDlgCtrlID.Call(c)
				pSendMessage.Call(c, 0x014E, uintptr(idx), 0) // CB_SETCURSEL
				pSendMessage.Call(h, 0x0111, id|(1<<16), c)   // WM_COMMAND, CBN_SELCHANGE
				return
			}
		}
		fmt.Println("combo not found")
		os.Exit(1)
	case "settext":
		h := must(a[1])
		idx, _ := strconv.Atoi(a[3])
		b, err := os.ReadFile(a[4])
		if err != nil {
			fmt.Println("cannot read file")
			os.Exit(1)
		}
		p, _ := syscall.UTF16PtrFromString(strings.TrimSpace(string(b)))
		pSendMessage.Call(nth(h, a[2], idx), 0x000C, 0, uintptr(unsafe.Pointer(p))) // WM_SETTEXT
	case "gettext":
		h := must(a[1])
		idx, _ := strconv.Atoi(a[3])
		fmt.Println(text(nth(h, a[2], idx)))
	case "redraw":
		// 窓と中の部品をすべて描き直させる(描き残しの切り分け用)
		user32.NewProc("RedrawWindow").Call(must(a[1]), 0, 0, 0x0001|0x0004|0x0080|0x0100)
	case "editinfo":
		h := must(a[1])
		idx, _ := strconv.Atoi(a[3])
		e := nth(h, a[2], idx)
		lines, _, _ := pSendMessage.Call(e, 0x00BA, 0, 0) // EM_GETLINECOUNT
		first, _, _ := pSendMessage.Call(e, 0x00CE, 0, 0) // EM_GETFIRSTVISIBLELINE
		n, _, _ := pSendMessage.Call(e, 0x000E, 0, 0)
		fmt.Printf("lines=%d firstVisible=%d chars=%d\n", lines, first, n)
	case "close":
		pPostMessage.Call(must(a[1]), 0x0010, 0, 0) // WM_CLOSE
	case "wait":
		sec, _ := strconv.Atoi(a[2])
		for end := time.Now().Add(time.Duration(sec) * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			if h := find(a[1]); h != 0 {
				fmt.Printf("0x%x\n", h)
				return
			}
		}
		fmt.Println("timeout waiting for", a[1])
		os.Exit(1)
	default:
		fmt.Println("unknown command")
		os.Exit(2)
	}
}
