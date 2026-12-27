//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

// 「起動」「停止」「破棄」のボタンの絵柄と、マウスを載せたときに出す名前。
// 絵柄は、Windows に入っている絵柄用の文字(Segoe Fluent Icons。無ければ Segoe MDL2 Assets)から作る。
// 絵柄を付けたボタンには文字を表示しない(ボタンの名前は、読み上げなどのために部品の文字として残す)。
// どちらの文字も無い環境では絵柄を付けず、文字だけのボタンのままにする。

var (
	pCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	pCreateDIBSection   = gdi32.NewProc("CreateDIBSection")
	pCreateBitmap       = gdi32.NewProc("CreateBitmap")
	pSelectObject       = gdi32.NewProc("SelectObject")
	pDeleteObject       = gdi32.NewProc("DeleteObject")
	pDeleteDC           = gdi32.NewProc("DeleteDC")
	pSetTextColor       = gdi32.NewProc("SetTextColor")
	pSetBkMode          = gdi32.NewProc("SetBkMode")
	pGetTextFace        = gdi32.NewProc("GetTextFaceW")
	pGetGlyphIndices    = gdi32.NewProc("GetGlyphIndicesW")
	pGdiFlush           = gdi32.NewProc("GdiFlush")

	pGetWindowLongPtr   = user32.NewProc("GetWindowLongPtrW")
	pSetWindowLongPtr   = user32.NewProc("SetWindowLongPtrW")
	pDrawText           = user32.NewProc("DrawTextW")
	pCreateIconIndirect = user32.NewProc("CreateIconIndirect")
	pDestroyIcon        = user32.NewProc("DestroyIcon")

	pImageListCreate      = comctl.NewProc("ImageList_Create")
	pImageListReplaceIcon = comctl.NewProc("ImageList_ReplaceIcon")
	pImageListDestroy     = comctl.NewProc("ImageList_Destroy")
)

const (
	bcmSetImageList  = 0x1602      // BCM_SETIMAGELIST
	imageAlignCenter = 4           // BUTTON_IMAGELIST_ALIGN_CENTER: 絵柄を中央に置き、文字は表示しない
	bcclNoGlyph      = ^uintptr(0) // BCCL_NOGLYPH: 絵柄を外す
	ilcColor32       = 0x0020
	bsIcon           = 0x0040       // BS_ICON
	gwlStyle         = ^uintptr(15) // GWL_STYLE (-16)

	ttmAddTool       = 0x0432 // TTM_ADDTOOLW
	ttmUpdateTipText = 0x0439 // TTM_UPDATETIPTEXTW
	ttfIDIsHwnd      = 0x0001
	ttfSubclass      = 0x0010

	// 絵柄用の文字の番号。文字の種類によっては入っていない絵柄があるので、使う前に確かめる。
	glyphPlay     = 0xF5B0 // 塗りつぶした三角
	glyphPlayLine = 0xE768 // 線の三角(塗りつぶした三角が無いとき)
	glyphStop     = 0xEE95 // 塗りつぶした四角
	glyphStopLine = 0xE71A // 線の四角(塗りつぶした四角が無いとき)
	glyphDelete   = 0xE74D // ごみ箱
	glyphSetup    = 0xE713 // 歯車

	// 絵柄の色(0xRRGGBB)
	colorStart    = 0x107C10 // 緑
	colorStop     = 0xC42B1C // 赤
	colorDestroy  = 0x3B3B3B // 濃い灰色
	colorSetup    = 0x005FB8 // 青
	colorDisabled = 0xA6A6A6 // 押せないとき
)

var glyphFaces = []string{"Segoe Fluent Icons", "Segoe MDL2 Assets"}

type bitmapInfoHeader struct {
	size                   uint32
	width, height          int32
	planes, bitCount       uint16
	compression, sizeImage uint32
	xPelsPerM, yPelsPerM   int32
	clrUsed, clrImportant  uint32
	_                      [12]byte // 色の表の分(32 ビットでは使わない)
}

type iconInfo struct {
	fIcon              int32
	xHotspot, yHotspot uint32
	hbmMask, hbmColor  uintptr
}

type buttonImageList struct {
	himl   uintptr
	margin winRect
	align  uint32
}

// glyphIcon は、絵柄用の文字 1 つを、指定の色・大きさ(ピクセル)のアイコンにする。作れなければ 0 を返す。
func glyphIcon(face string, glyph rune, size int, color uint32) uintptr {
	hdc, _, _ := pCreateCompatibleDC.Call(0)
	if hdc == 0 {
		return 0
	}
	defer pDeleteDC.Call(hdc)

	bi := bitmapInfoHeader{width: int32(size), height: -int32(size), planes: 1, bitCount: 32}
	bi.size = 40
	var bits unsafe.Pointer
	dib, _, _ := pCreateDIBSection.Call(hdc, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if dib == 0 || bits == nil {
		return 0
	}
	defer pDeleteObject.Call(dib)

	lf := logFont{height: -int32(size), weight: 400, charSet: 1, quality: 4} // 4: 色のにじみのない滑らかな縁
	copy(lf.faceName[:len(lf.faceName)-1], syscall.StringToUTF16(face))
	font, _, _ := pCreateFontIndirect.Call(uintptr(unsafe.Pointer(&lf)))
	if font == 0 {
		return 0
	}
	defer pDeleteObject.Call(font)

	oldBmp, _, _ := pSelectObject.Call(hdc, dib)
	oldFont, _, _ := pSelectObject.Call(hdc, font)
	// 指定した文字が無いと、Windows は別の文字で代用する。代用されたら絵柄にならないのでやめる。
	var got [64]uint16
	pGetTextFace.Call(hdc, uintptr(len(got)), uintptr(unsafe.Pointer(&got[0])))
	ok := syscall.UTF16ToString(got[:]) == face
	text := syscall.StringToUTF16(string(glyph))
	if ok {
		// その文字に絵柄が入っていなければ、四角い枠などが出るのでやめる。
		var index [2]uint16
		n, _, _ := pGetGlyphIndices.Call(hdc, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)-1), uintptr(unsafe.Pointer(&index[0])), 1)
		ok = len(text) == 2 && int32(n) == 1 && index[0] != 0xFFFF
	}
	if ok {
		pSetBkMode.Call(hdc, 1)             // 背景は塗らない
		pSetTextColor.Call(hdc, 0x00FFFFFF) // 黒地に白で描き、明るさを濃さとして使う
		rc := winRect{0, 0, int32(size), int32(size)}
		pDrawText.Call(hdc, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)-1), uintptr(unsafe.Pointer(&rc)), 0x0001|0x0004|0x0020|0x0100|0x0800) // 中央・1行・切り取らない・& を解釈しない
		pGdiFlush.Call()
	}
	pSelectObject.Call(hdc, oldFont)
	pSelectObject.Call(hdc, oldBmp)
	if !ok {
		return 0
	}

	// 明るさを不透明度に、色を指定の色に置き換える(並びは 青・緑・赤・不透明度)。
	px := unsafe.Slice((*byte)(bits), size*size*4)
	drawn := false
	for i := 0; i < len(px); i += 4 {
		a := px[i]
		if px[i+1] > a {
			a = px[i+1]
		}
		if px[i+2] > a {
			a = px[i+2]
		}
		px[i], px[i+1], px[i+2], px[i+3] = byte(color), byte(color>>8), byte(color>>16), a
		drawn = drawn || a != 0
	}
	if !drawn {
		return 0
	}
	mask, _, _ := pCreateBitmap.Call(uintptr(size), uintptr(size), 1, 1, 0)
	if mask == 0 {
		return 0
	}
	defer pDeleteObject.Call(mask)
	ii := iconInfo{fIcon: 1, hbmMask: mask, hbmColor: dib}
	icon, _, _ := pCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	return icon
}

// glyphImageList は、ボタンの状態ごとの絵柄(通常・マウスが上・押下・押せない・既定・ペン)をまとめたものを作る。
// 押せないときだけ灰色にする。glyphs は使いたい順に並べた絵柄で、Windows に入っている最初のものを使う。
// 作れなければ 0 を返す。
func glyphImageList(size int, color uint32, glyphs ...rune) uintptr {
	for _, try := range glyphTries(glyphs) {
		face, glyph := try.face, try.glyph
		normal := glyphIcon(face, glyph, size, color)
		if normal == 0 {
			continue
		}
		disabled := glyphIcon(face, glyph, size, colorDisabled)
		var himl uintptr
		if disabled != 0 {
			himl, _, _ = pImageListCreate.Call(uintptr(size), uintptr(size), ilcColor32, 6, 0)
		}
		if himl != 0 {
			// 1 枚でも入らなければ、その状態のボタンが空白になるので、全体をやめる。
			for _, icon := range []uintptr{normal, normal, normal, disabled, normal, normal} {
				if n, _, _ := pImageListReplaceIcon.Call(himl, ^uintptr(0), icon); int32(n) < 0 {
					pImageListDestroy.Call(himl)
					himl = 0
					break
				}
			}
		}
		pDestroyIcon.Call(normal)
		if disabled != 0 {
			pDestroyIcon.Call(disabled)
		}
		return himl
	}
	return 0
}

type glyphTry struct {
	face  string
	glyph rune
}

// glyphTries は、試す順(絵柄の順。同じ絵柄の中では文字の種類の順)を返す。
func glyphTries(glyphs []rune) []glyphTry {
	var tries []glyphTry
	for _, glyph := range glyphs {
		for _, face := range glyphFaces {
			tries = append(tries, glyphTry{face, glyph})
		}
	}
	return tries
}

// setButtonGlyph は、ボタンの中央に絵柄を置き、文字を表示しないようにする。
// himl が 0 のときと、絵柄を付けられなかったときは、文字だけのボタンにして false を返す。
func (g *gui) setButtonGlyph(button, himl uintptr) bool {
	style, _, _ := pGetWindowLongPtr.Call(button, gwlStyle)
	if himl != 0 {
		// BS_ICON を付けると、ボタンは文字を描かなくなる(部品の文字そのものは残る)。
		pSetWindowLongPtr.Call(button, gwlStyle, style|bsIcon)
		bil := buttonImageList{himl: himl, align: imageAlignCenter}
		if ok, _, _ := pSendMessage.Call(button, bcmSetImageList, 0, uintptr(unsafe.Pointer(&bil))); ok != 0 {
			return true
		}
	}
	bil := buttonImageList{himl: bcclNoGlyph}
	pSendMessage.Call(button, bcmSetImageList, 0, uintptr(unsafe.Pointer(&bil)))
	pSetWindowLongPtr.Call(button, gwlStyle, style&^bsIcon)
	return false
}

type toolInfo struct {
	size, flags uint32
	hwnd, id    uintptr
	rect        winRect
	hinst       uintptr
	text        *uint16
	lParam      uintptr
	reserved    uintptr
}

// addTip は、ボタンにマウスを載せたときに名前を出すようにする。
// 押せない状態のボタンにはマウスの動きが届かないので、同じ場所を親のウィンドウの側にも登録する(番号は id)。
func (g *gui) addTip(button, id uintptr, x, y, w, h int, text string) {
	if g.hTip == 0 {
		hInst, _, _ := pGetModuleHandle.Call(0)
		g.hTip, _, _ = pCreateWindowEx.Call(0x00000008, uintptr(unsafe.Pointer(u16("tooltips_class32"))), 0,
			0x80000000|0x01|0x02, 0, 0, 0, 0, g.hwnd, 0, hInst, 0) // 手前に出す・常に出す・& を解釈しない
		if g.hTip == 0 {
			return
		}
	}
	p := u16(text)
	ti := toolInfo{flags: ttfIDIsHwnd | ttfSubclass, hwnd: g.hwnd, id: button, text: p}
	ti.size = uint32(unsafe.Sizeof(ti))
	pSendMessage.Call(g.hTip, ttmAddTool, 0, uintptr(unsafe.Pointer(&ti)))
	ti = toolInfo{flags: ttfSubclass, hwnd: g.hwnd, id: id, text: p,
		rect: winRect{int32(g.px(x)), int32(g.px(y)), int32(g.px(x + w)), int32(g.px(y + h))}}
	ti.size = uint32(unsafe.Sizeof(ti))
	pSendMessage.Call(g.hTip, ttmAddTool, 0, uintptr(unsafe.Pointer(&ti)))
}

// setTip は、addTip で登録した名前を変える。
func (g *gui) setTip(button, id uintptr, text string) {
	if g.hTip == 0 {
		return
	}
	p := u16(text)
	for _, tool := range []uintptr{button, id} {
		ti := toolInfo{hwnd: g.hwnd, id: tool, text: p}
		ti.size = uint32(unsafe.Sizeof(ti))
		pSendMessage.Call(g.hTip, ttmUpdateTipText, 0, uintptr(unsafe.Pointer(&ti)))
	}
}
