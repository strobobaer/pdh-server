//go:build windows

// Der PDH-Bildschirmschoner für Windows (.scr): zeigt die Folienschau seines Profils.
// Er setzt keine Windows-Einstellungen.
package main

import (
	"os"
	"runtime"

	"golang.org/x/sys/windows"
)

// Die drei Aufrufarten.
var (
	runShow    = showMain    // /s
	runPreview = previewMain // /p <HWND>
	runConfig  = configMain  // /c[:<HWND>] und ohne Argument
)

func init() {
	// Fenster und Nachrichtenschleife müssen auf demselben Betriebssystem-Thread bleiben.
	runtime.LockOSThread()
}

// setDPIAware: pro Bildschirm die echte Pixelgröße (DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4);
// das Manifest sagt dasselbe, dies ist die Absicherung.
func setDPIAware() {
	p := windows.NewLazySystemDLL("user32.dll").NewProc("SetProcessDpiAwarenessContext")
	if p.Find() == nil {
		p.Call(^uintptr(3))
	}
}

func main() {
	setDPIAware()
	rest, small, limit := laborFlags(os.Args[1:])
	if d := laborRetry(os.Args[1:]); d > 0 {
		retryEvery = d // nur im Laborbau
	}
	m, hwnd := parseArgs(rest)
	if exe, err := os.Executable(); err == nil {
		cleanupLeftovers(currentPlan(exe)) // eine beim Ersetzen oder Entfernen zur Seite gelegte alte Datei (.alt)
	}
	switch m {
	case modeShow:
		os.Exit(runShow(small, limit))
	case modePreview:
		os.Exit(runPreview(hwnd))
	default:
		os.Exit(runConfig(hwnd, limit))
	}
}
