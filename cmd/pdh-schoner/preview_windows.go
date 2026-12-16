//go:build windows

package main

import "golang.org/x/sys/windows"

// Vorschau /p <HWND>: ein Kindfenster in der kleinen Vorschau der Windows-Einstellungen mit dem PDH-Zeichen.
// Kein WebView2, kein Netz; endet, sobald das Elternfenster verschwindet.

const (
	previewClass = "PDHBildschirmschonerVorschau"
	previewTimer = 1
)

var previewParent uintptr

func previewMain(parent uintptr) int {
	if parent == 0 || !isWindow(parent) {
		logf("Vorschau: kein gültiges Fenster")
		return 1
	}
	previewParent = parent
	if err := registerClass(previewClass, windows.NewCallback(previewProc)); err != nil {
		logf("Vorschau: %v", err)
		return 1
	}
	r := clientRect(parent)
	hwnd, err := createWindow(0, previewClass, "PDH", wsChild|wsVisible, 0, 0, r.w(), r.h(), parent)
	if err != nil {
		logf("Vorschau: %v", err)
		return 1
	}
	setTimer(hwnd, previewTimer, 500)
	messageLoop()
	return 0
}

func previewProc(hwnd uintptr, m uint32, wp, lp uintptr) (r uintptr) {
	defer func() {
		if p := recover(); p != nil {
			r = 0
		}
	}()
	switch m {
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		title := "Bildschirmschoner"
		if uiLang() != "de" {
			title = "Screen saver"
		}
		paintText(hwnd, title, "")
		return 0
	case wmTimer:
		if !isWindow(previewParent) {
			killTimer(hwnd, previewTimer)
			procDestroyWindow.Call(hwnd)
		}
		return 0
	case wmDestroy:
		postQuit()
		return 0
	}
	return defWindowProc(hwnd, m, wp, lp)
}
