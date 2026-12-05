//go:build windows

// Der PDH-Bildschirmschoner für Windows (.scr): zeigt die Folienschau seines Profils.
// Er setzt keine Windows-Einstellungen.
package main

import (
	"os"
	"runtime"
	"time"

	_ "github.com/wailsapp/go-webview2/pkg/edge" // WebView2-Hülle folgt mit der Anzeige (Aufgabe 12)
	"golang.org/x/sys/windows"
)

// Die drei Aufrufarten. Aufgaben 11 bis 13 ersetzen diese Platzhalter.
var (
	runShow    = func(small bool, limit time.Duration) int { return 0 } // /s
	runPreview = func(hwnd uintptr) int { return 0 }                    // /p <HWND>
	runConfig  = func(hwnd uintptr) int { return 0 }                    // /c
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
	m, hwnd := parseArgs(rest)
	switch m {
	case modeShow:
		os.Exit(runShow(small, limit))
	case modePreview:
		os.Exit(runPreview(hwnd))
	default:
		os.Exit(runConfig(hwnd))
	}
}
