//go:build windows

package main

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Dünne Win32-Schicht für /s, /p und /c: Fenster, Bildschirme, Zeitgeber, Eingabe, GDI-Text. Nur Lesen und eigene
// Fenster – keine Windows-Einstellungen (kein SystemParametersInfo, keine Registry).

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW         = user32.NewProc("RegisterClassExW")
	procCreateWindowExW          = user32.NewProc("CreateWindowExW")
	procDefWindowProcW           = user32.NewProc("DefWindowProcW")
	procDestroyWindow            = user32.NewProc("DestroyWindow")
	procShowWindow               = user32.NewProc("ShowWindow")
	procGetMessageW              = user32.NewProc("GetMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessageW         = user32.NewProc("DispatchMessageW")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procPostQuitMessage          = user32.NewProc("PostQuitMessage")
	procSetTimer                 = user32.NewProc("SetTimer")
	procKillTimer                = user32.NewProc("KillTimer")
	procGetLastInputInfo         = user32.NewProc("GetLastInputInfo")
	procGetCursorPos             = user32.NewProc("GetCursorPos")
	procShowCursor               = user32.NewProc("ShowCursor")
	procSetCursor                = user32.NewProc("SetCursor")
	procEnumDisplayMonitors      = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW          = user32.NewProc("GetMonitorInfoW")
	procBeginPaint               = user32.NewProc("BeginPaint")
	procEndPaint                 = user32.NewProc("EndPaint")
	procFillRect                 = user32.NewProc("FillRect")
	procDrawTextW                = user32.NewProc("DrawTextW")
	procGetClientRect            = user32.NewProc("GetClientRect")
	procInvalidateRect           = user32.NewProc("InvalidateRect")
	procIsWindow                 = user32.NewProc("IsWindow")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procGetStockObject           = gdi32.NewProc("GetStockObject")
	procSetTextColor             = gdi32.NewProc("SetTextColor")
	procSetBkMode                = gdi32.NewProc("SetBkMode")
	procCreateFontW              = gdi32.NewProc("CreateFontW")
	procSelectObject             = gdi32.NewProc("SelectObject")
	procDeleteObject             = gdi32.NewProc("DeleteObject")
	procGetUserDefaultUILanguage = kernel32.NewProc("GetUserDefaultUILanguage")
	procGetModuleHandleW         = kernel32.NewProc("GetModuleHandleW")
)

const (
	wmDestroy       = 0x0002
	wmSize          = 0x0005
	wmPaint         = 0x000F
	wmClose         = 0x0010
	wmEraseBkgnd    = 0x0014
	wmSetCursor     = 0x0020
	wmKeyDown       = 0x0100
	wmSysKeyDown    = 0x0104
	wmSysCommand    = 0x0112
	wmTimer         = 0x0113
	wmLButtonDown   = 0x0201
	wmRButtonDown   = 0x0204
	wmMButtonDown   = 0x0207
	wmMouseWheel    = 0x020A
	wmXButtonDown   = 0x020B
	wmMouseHWheel   = 0x020E
	wmApp           = 0x8000
	scScreenSave    = 0xF140
	scMonitorPower  = 0xF170
	wsPopup         = 0x80000000
	wsChild         = 0x40000000
	wsVisible       = 0x10000000
	wsClipChildren  = 0x02000000
	wsCaption       = 0x00C00000
	wsExTopmost     = 0x00000008
	wsExToolWindow  = 0x00000080
	swShow          = 5
	blackBrush      = 4
	transparent     = 1
	dtCenter        = 0x0001
	dtWordBreak     = 0x0010
	dtNoPrefix      = 0x0800
	dtCalcRect      = 0x0400
	monitorPrimary  = 0x1
	csHRedraw       = 0x0002
	csVRedraw       = 0x0001
	fwNormal        = 400
	fwSemiBold      = 600
	defaultCharset  = 1
	clearTypeQualit = 5 // CLEARTYPE_QUALITY
)

type rect struct{ Left, Top, Right, Bottom int32 }

func (r rect) w() int32 { return r.Right - r.Left }
func (r rect) h() int32 { return r.Bottom - r.Top }

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type msg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	Private uint32
}

type monitorInfo struct {
	Size    uint32
	Monitor rect
	Work    rect
	Flags   uint32
}

type paintStruct struct {
	Hdc       uintptr
	Erase     int32
	Paint     rect
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

type lastInputInfo struct {
	Size uint32
	Time uint32
}

// monitor ist ein Bildschirm in echten Pixeln (das Programm ist DPI-bewusst je Bildschirm).
type monitor struct {
	r       rect
	primary bool
}

// monitors zählt die Bildschirme auf; der Hauptbildschirm steht vorn.
func monitors() []monitor {
	var list []monitor
	cb := windows.NewCallback(func(hmon, hdc uintptr, r *rect, data uintptr) uintptr {
		mi := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
		if ok, _, _ := procGetMonitorInfoW.Call(hmon, uintptr(unsafe.Pointer(&mi))); ok == 0 {
			return 1
		}
		m := monitor{r: mi.Monitor, primary: mi.Flags&monitorPrimary != 0}
		if m.primary {
			list = append([]monitor{m}, list...)
		} else {
			list = append(list, m)
		}
		return 1
	})
	procEnumDisplayMonitors.Call(0, 0, cb, 0)
	return list
}

func moduleHandle() uintptr {
	h, _, _ := procGetModuleHandleW.Call(0)
	return h
}

// registerClass meldet die Fensterklasse an (schwarzer Hintergrund, kein Zeiger).
func registerClass(name string, proc uintptr) error {
	bg, _, _ := procGetStockObject.Call(blackBrush)
	return registerClassBg(name, proc, bg)
}

// registerClassBg meldet eine Fensterklasse mit eigenem Hintergrund an (Pinsel oder Systemfarbe + 1).
func registerClassBg(name string, proc, bg uintptr) error {
	cn, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	wc := wndClassEx{
		Size:       uint32(unsafe.Sizeof(wndClassEx{})),
		Style:      csHRedraw | csVRedraw,
		WndProc:    proc,
		Instance:   moduleHandle(),
		Background: bg,
		ClassName:  cn,
	}
	if r, _, e := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return e
	}
	return nil
}

func createWindow(exStyle uint32, class, title string, style uint32, x, y, w, h int32, parent uintptr) (uintptr, error) {
	cn, err := windows.UTF16PtrFromString(class)
	if err != nil {
		return 0, err
	}
	tn, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return 0, err
	}
	hwnd, _, e := procCreateWindowExW.Call(uintptr(exStyle), uintptr(unsafe.Pointer(cn)), uintptr(unsafe.Pointer(tn)),
		uintptr(style), uintptr(x), uintptr(y), uintptr(w), uintptr(h), parent, 0, moduleHandle(), 0)
	if hwnd == 0 {
		if e == nil || errors.Is(e, windows.ERROR_SUCCESS) {
			e = errors.New("CreateWindowExW fehlgeschlagen")
		}
		return 0, e
	}
	return hwnd, nil
}

func defWindowProc(hwnd uintptr, m uint32, wp, lp uintptr) uintptr {
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(m), wp, lp)
	return r
}

func clientRect(hwnd uintptr) rect {
	var r rect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r
}

func invalidate(hwnd uintptr) { procInvalidateRect.Call(hwnd, 0, 1) }

func isWindow(hwnd uintptr) bool {
	r, _, _ := procIsWindow.Call(hwnd)
	return r != 0
}

func postMessage(hwnd uintptr, m uint32, wp, lp uintptr) {
	procPostMessageW.Call(hwnd, uintptr(m), wp, lp)
}

func postQuit() { procPostQuitMessage.Call(0) }

func setTimer(hwnd, id uintptr, ms uint32) { procSetTimer.Call(hwnd, id, uintptr(ms), 0) }

func killTimer(hwnd, id uintptr) { procKillTimer.Call(hwnd, id) }

// lastInput liefert den Zeitpunkt der letzten Eingabe in der Sitzung (in ms seit dem Start von Windows).
func lastInput() uint32 {
	li := lastInputInfo{Size: uint32(unsafe.Sizeof(lastInputInfo{}))}
	procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&li)))
	return li.Time
}

func cursorPos() point {
	var p point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	return p
}

// hideCursor blendet den Zeiger für diesen Thread aus (Zähler unter 0).
func hideCursor() {
	for i := 0; i < 10; i++ {
		if n, _, _ := procShowCursor.Call(0); int32(n) < 0 {
			return
		}
	}
}

// messageLoop läuft bis WM_QUIT; Fehler von GetMessage (-1) beenden ebenfalls.
func messageLoop() {
	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// uiLang: "de" bei deutscher Anzeigesprache, sonst "en".
func uiLang() string {
	id, _, _ := procGetUserDefaultUILanguage.Call()
	return langFromLangID(uint16(id))
}

// paintText malt den Fensterinhalt schwarz und darunter zentriert Überschrift und Zeile (GDI, ohne WebView2).
// Leere Texte ergeben nur Schwarz.
func paintText(hwnd uintptr, title, line string) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	r := clientRect(hwnd)
	bg, _, _ := procGetStockObject.Call(blackBrush)
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), bg)
	if title == "" && line == "" {
		return
	}
	procSetBkMode.Call(hdc, transparent)
	unit := r.h() / 24
	if unit < 12 {
		unit = 12
	}
	draw := func(text string, height int32, weight int, color uint32, top int32) int32 {
		face, _ := windows.UTF16PtrFromString("Segoe UI")
		font, _, _ := procCreateFontW.Call(uintptr(-height), 0, 0, 0, uintptr(weight), 0, 0, 0, defaultCharset, 0, 0,
			clearTypeQualit, 0, uintptr(unsafe.Pointer(face)))
		if font != 0 {
			old, _, _ := procSelectObject.Call(hdc, font)
			defer func() { procSelectObject.Call(hdc, old); procDeleteObject.Call(font) }()
		}
		procSetTextColor.Call(hdc, uintptr(color))
		t, err := windows.UTF16FromString(text)
		if err != nil || len(t) < 2 {
			return 0
		}
		box := rect{Left: r.Left + r.w()/8, Top: top, Right: r.Right - r.w()/8, Bottom: r.Bottom}
		procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&t[0])), uintptr(len(t)-1), uintptr(unsafe.Pointer(&box)), dtCenter|dtWordBreak|dtNoPrefix|dtCalcRect)
		box.Left, box.Right = r.Left+r.w()/8, r.Right-r.w()/8
		procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&t[0])), uintptr(len(t)-1), uintptr(unsafe.Pointer(&box)), dtCenter|dtWordBreak|dtNoPrefix)
		return box.h()
	}
	y := r.Top + r.h()/3
	y += draw("PDH", unit*2, fwSemiBold, 0x00A0A0A0, y) + unit // GDI-Logo
	y += draw(title, unit, fwSemiBold, 0x00D2D2D2, y) + unit/2
	draw(line, unit*3/4, fwNormal, 0x008C8C8C, y)
}
