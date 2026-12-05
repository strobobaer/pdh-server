//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

// Einstellungsdialog /c (auch ohne Argument, Rechtsklick „Konfigurieren“): ein Fenster 520×420 mit eingebetteter
// Seite (NavigateToString, keine Netzquellen) in einer WebView2-Umgebung ohne erreichbares Ziel (eigener Unterordner
// des Profilordners, Schalter wie die Ersatzseite vor der Anmeldung: browserArgs("", nil)). Netz braucht nur das
// Programm selbst (Koppeln, Abmelden beim Entfernen). Windows-Einstellungen werden nur gelesen (readSaverSetup).

const (
	dialogClass   = "PDHBildschirmschonerEinstellungen"
	dialogW       = 520
	dialogH       = 420
	dlgTimerCheck = 1
	dlgTimerLimit = 2
	wmDlgResult   = wmApp + 2
	wmSetFocus    = 0x0007
	wmActivate    = 0x0006
	wmDpiChanged  = 0x02E0
	dialogFolder  = "Einstellungen" // Unterordner des Profilordners für die Umgebung des Dialogs
	webView2Page  = "https://developer.microsoft.com/microsoft-edge/webview2/"
	pairTimeout   = 30 * time.Second
	wsOverlapped  = 0x00000000
	wsSysMenu     = 0x00080000
	wsMinimizeBox = 0x00020000
	swpNoZOrder   = 0x0004
	swpNoActivate = 0x0010
	swpNoMove     = 0x0002
	mbOK          = 0x00000000
	mbYesNo       = 0x00000004
	mbIconWarning = 0x00000030
	mbIconInfo    = 0x00000040
	mbDefButton2  = 0x00000100
	idYes         = 6
	colorWindow   = 5
	smCxScreen    = 0
	smCyScreen    = 1
	swShowNormal  = 1
)

var (
	procMessageBoxW      = user32.NewProc("MessageBoxW")
	procSetWindowPos     = user32.NewProc("SetWindowPos")
	procGetDpiForSystem  = user32.NewProc("GetDpiForSystem")
	procAdjustWindowRect = user32.NewProc("AdjustWindowRectEx")
	procGetSystemMetrics = user32.NewProc("GetSystemMetrics")
)

// dialog ist der Zustand des Einstellungsdialogs (nur im Fenster-Thread verändert).
type dialog struct {
	hwnd    uintptr
	lang    string
	view    *view
	dataDir string // WebView2-Umgebung des Dialogs ("" ohne Benutzerordner)
	cfgDir  string
	cfg     config
	secret  string
	loadErr error
	pol     policy
	host    string
	plan    installPlan
	locked  bool // von Hand gesperrt (errLocked): kein weiteres Koppeln in diesem Lauf
	busy    bool
	note    string // Text im Fenster, wenn keine Seite zu sehen ist
	focused bool   // Seite hat einmal den Tastaturfokus bekommen
	msg     string // letzte Meldung in der Seite (bleibt beim Wechsel zwischen Fenstern stehen)
	msgErr  bool

	mu    sync.Mutex
	queue []func()
}

var dlg *dialog

// post führt fn im Fenster-Thread aus (aus jeder Goroutine).
func (d *dialog) post(fn func()) {
	d.mu.Lock()
	d.queue = append(d.queue, fn)
	d.mu.Unlock()
	postMessage(d.hwnd, wmDlgResult, 0, 0)
}

func (d *dialog) drain() {
	d.mu.Lock()
	q := d.queue
	d.queue = nil
	d.mu.Unlock()
	for _, fn := range q {
		fn()
	}
}

// webViewAvailable: die WebView2-Laufzeit ist installiert (nur amd64, Festlegung 14).
func webViewAvailable() bool {
	if runtime.GOARCH != "amd64" {
		return false
	}
	ver, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
	return err == nil && ver != ""
}

func messageBox(owner uintptr, text, title string, flags uint32) int {
	t, err1 := windows.UTF16PtrFromString(text)
	c, err2 := windows.UTF16PtrFromString(title)
	if err1 != nil || err2 != nil {
		return 0
	}
	r, _, _ := procMessageBoxW.Call(owner, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), uintptr(flags))
	return int(r)
}

func dialogTitle(lang string) string {
	return pick(lang, "PDH-Bildschirmschoner – Einstellungen", "PDH screen saver – settings")
}

// noWebViewBox: schlichtes Win32-Meldungsfenster mit Verweis auf die Microsoft-Seite der WebView2-Laufzeit.
func noWebViewBox(owner uintptr, lang string) {
	text := pick(lang,
		"Für die Einstellungen fehlt die WebView2-Laufzeit von Microsoft. Die IT kann sie installieren.\n\nSeite von Microsoft zur WebView2-Laufzeit öffnen?\n"+webView2Page,
		"The settings need the Microsoft WebView2 runtime. IT can install it.\n\nOpen Microsoft's WebView2 runtime page?\n"+webView2Page)
	if messageBox(owner, text, dialogTitle(lang), mbYesNo|mbIconInfo) == idYes {
		verb, _ := windows.UTF16PtrFromString("open")
		page, _ := windows.UTF16PtrFromString(webView2Page) // feste Adresse, nie aus Eingaben
		if err := windows.ShellExecute(windows.Handle(owner), verb, page, nil, nil, swShowNormal); err != nil {
			logf("Seite nicht geöffnet: %v", err)
		}
	}
}

// configMain zeigt den Einstellungsdialog; owner ist das Fenster der Windows-Einstellungen (/c:<HWND>) oder 0.
func configMain(owner uintptr, limit time.Duration) int {
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
		logf("COM: %v", err)
	}
	if owner != 0 && !isWindow(owner) {
		owner = 0
	}
	lang := uiLang()
	if !webViewAvailable() {
		noWebViewBox(owner, lang)
		return 0
	}
	exe, _ := os.Executable()
	d := &dialog{lang: lang, cfgDir: configDir(), pol: readPolicy(), plan: currentPlan(exe)}
	d.host, _ = os.Hostname()
	d.cfg, d.secret, d.loadErr = loadConfig(d.cfgDir, systemProtector())
	if d.loadErr != nil {
		logf("Einstellungen: %v", d.loadErr)
	}
	if d.cfgDir != "" {
		d.dataDir = filepath.Join(d.cfgDir, "WebView2", dialogFolder)
		if err := cleanProfile(d.dataDir); err != nil {
			logf("Profilordner des Dialogs nicht ganz bereinigt: %v", err)
		}
	}
	dlg = d
	if err := registerClassBg(dialogClass, windows.NewCallback(dialogProc), colorWindow+1); err != nil {
		logf("Fensterklasse: %v", err)
		return 1
	}
	w, h := dialogSize()
	x, y := (screenMetric(smCxScreen)-w)/2, (screenMetric(smCyScreen)-h)/2
	hwnd, err := createWindow(0, dialogClass, dialogTitle(lang), wsOverlapped|wsCaption|wsSysMenu|wsMinimizeBox|wsVisible|wsClipChildren,
		max(x, 0), max(y, 0), w, h, owner)
	if err != nil {
		logf("Fenster: %v", err)
		return 1
	}
	d.hwnd = hwnd
	procSetForegroundWindow.Call(hwnd)
	if d.dataDir == "" {
		d.note = pick(lang, "Kein Benutzerordner – Einstellungen nicht möglich.", "No user folder – settings not possible.")
	} else if v, err := newDialogView(hwnd, d.dataDir, d.onText); err != nil {
		logf("WebView2: %v", err)
		d.note = pick(lang, "WebView2 fehlt oder reagiert nicht.", "WebView2 is missing or not responding.")
	} else {
		d.view = v
		v.showHTML(dialogHTML(d.state("", false)))
	}
	setTimer(hwnd, dlgTimerCheck, 500)
	if limit > 0 {
		setTimer(hwnd, dlgTimerLimit, uint32(limit/time.Millisecond))
	}
	messageLoop()
	if d.view != nil {
		d.view.close()
	}
	return 0
}

// dialogSize: Fenstergröße für 520×420 Inhalt bei der Bildschirmskalierung des Systems.
func dialogSize() (int32, int32) {
	dpi := uintptr(96)
	if procGetDpiForSystem.Find() == nil {
		if r, _, _ := procGetDpiForSystem.Call(); r > 0 {
			dpi = r
		}
	}
	return dialogSizeFor(dpi)
}

// dialogSizeFor: Fenstergröße für 520×420 Inhalt bei dpi.
func dialogSizeFor(dpi uintptr) (int32, int32) {
	if dpi < 48 || dpi > 960 {
		dpi = 96
	}
	r := rect{Right: int32(dialogW * dpi / 96), Bottom: int32(dialogH * dpi / 96)}
	procAdjustWindowRect.Call(uintptr(unsafe.Pointer(&r)), wsOverlapped|wsCaption|wsSysMenu|wsMinimizeBox, 0, 0)
	return r.w(), r.h()
}

func screenMetric(i uintptr) int32 {
	r, _, _ := procGetSystemMetrics.Call(i)
	return int32(r)
}

// state baut den Zustand der Seite (Felder vorbelegt aus Einstellungen bzw. Gruppenrichtlinie, Hinweise aus der
// Windows-Auswahl, nur gelesen).
func (d *dialog) state(msg string, isErr bool) dialogState {
	server := d.cfg.Server
	if server == "" {
		server = d.pol.Server
	}
	name := d.cfg.Name
	if name == "" {
		name = d.host
	}
	hints := setupHints(readSaverSetup(), d.lang)
	if d.view != nil && d.view.limited {
		// M4 (Aufgabe 12): ohne ICoreWebView2_22 zeigt die Anzeige nur Folien des PDH-Servers
		hints = append(hints, pick(d.lang, "Die WebView2-Laufzeit ist veraltet: Website- und Grafana-Folien bleiben gesperrt – bitte die IT fragen.",
			"The WebView2 runtime is outdated: website and Grafana slides stay blocked – please ask IT."))
	}
	return dialogState{
		Lang:         d.lang,
		Texte:        dialogTexts(d.lang),
		Server:       server,
		Code:         d.pol.Code,
		Name:         name,
		NurHaupt:     d.cfg.MainOnly || d.pol.MainOnly,
		NurHauptIT:   d.pol.MainOnly,
		Zustand:      pairedLine(d.cfg, d.secret != "", d.loadErr, d.lang),
		Hinweise:     hints,
		Ablegen:      d.plan.CopySelf,
		Gesperrt:     d.locked,
		Beschaeftigt: d.busy,
		Meldung:      msg,
		Fehler:       isErr,
	}
}

// push schickt den Zustand an die Seite.
func (d *dialog) push(msg string, isErr bool) {
	d.msg, d.msgErr = msg, isErr
	if d.view == nil {
		return
	}
	b, err := json.Marshal(d.state(msg, isErr))
	if err != nil {
		return
	}
	d.view.postJSON(string(b))
}

// onText: Nachricht der Seite – nur über den geprüften Parser; der Text selbst gelangt nie in Pfade, Befehlszeilen
// oder Schalter.
func (d *dialog) onText(raw string) {
	m, err := parseDialogMessage(raw, laborBuild)
	if err != nil {
		logf("Nachricht der Seite: %v", err)
		d.push(pick(d.lang, "Eingabe nicht angenommen: Adresse mit https://, Verteilcode und Name prüfen (je höchstens 200 Zeichen).",
			"Input not accepted: check the https:// address, distribution code and name (200 characters each at most)."), true)
		return
	}
	// nach dem Ereignis ausführen, nicht darin (Nachfrage-Fenster und neue Aufrufe an WebView2 aus dem Ereignis)
	d.post(func() {
		if d.busy {
			return
		}
		switch m.Tat {
		case "koppeln":
			d.pair(m)
		case "speichern":
			d.saveMainOnly(m.NurHaupt)
		case "ablegen":
			d.place()
		case "entfernen":
			d.remove()
		}
	})
}

func (d *dialog) pair(m dialogMsg) {
	if d.locked {
		d.push(dialogPairError(errLocked, d.lang), true)
		return
	}
	if d.cfgDir == "" {
		d.push(dialogPairError(errSaveFailed, d.lang), true)
		return
	}
	if m.Name == "" {
		m.Name = d.host
	}
	m.NurHaupt = m.NurHaupt || d.pol.MainOnly
	dir := d.cfgDir
	e := pairEnv{
		cfg: d.cfg, secret: d.secret, osInfo: osInfo(),
		canSave: func() error { return checkSavable(dir, systemProtector()) },
		save:    func(c config, s string) error { return saveConfig(dir, c, s, systemProtector()) },
		dial: func(server string) (connector, error) {
			c, err := newClient(server, laborBuild)
			if err != nil {
				return nil, err // kein typisiertes nil in der Schnittstelle
			}
			return c, nil
		},
	}
	d.busy = true
	d.push("", false)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), pairTimeout)
		cfg, secret, err := dialogPair(ctx, e, m)
		cancel()
		d.post(func() {
			d.busy = false
			switch {
			case err == nil:
				d.cfg, d.secret, d.loadErr = cfg, secret, nil
				logf("gekoppelt (Profil %q)", cfg.Profile)
				d.push(pick(d.lang, "Gekoppelt.", "Paired."), false)
			case errors.Is(err, errLocked):
				d.locked = true // dauerhaft für diesen Lauf; die gespeicherte Kopplung bleibt (Ruling I3)
				logf("Kopplung abgelehnt: Gerät von Hand gesperrt")
				d.push(dialogPairError(err, d.lang), true)
			default:
				logf("Kopplung: %v", err)
				d.push(dialogPairError(err, d.lang), true)
			}
		})
	}()
}

func (d *dialog) saveMainOnly(v bool) {
	if d.pol.MainOnly {
		v = true
	}
	if d.loadErr != nil {
		d.push(pairedLine(d.cfg, false, d.loadErr, d.lang), true)
		return
	}
	c := d.cfg
	c.MainOnly = v
	if err := saveConfig(d.cfgDir, c, d.secret, systemProtector()); err != nil {
		logf("Einstellungen nicht gespeichert: %v", err)
		d.push(pick(d.lang, "Nicht gespeichert – die Einstellungen dieses Benutzers sind nicht beschreibbar.",
			"Not saved – the settings of this user cannot be written."), true)
		return
	}
	d.cfg = c
	d.push(pick(d.lang, "Gespeichert.", "Saved."), false)
}

func (d *dialog) place() {
	if !d.plan.CopySelf {
		d.push(pick(d.lang, "Nichts abzulegen.", "Nothing to place."), true)
		return
	}
	if err := placeFile(d.plan); err != nil {
		logf("Ablegen: %v", err)
		d.push(pick(d.lang, "Ablegen nicht möglich: ", "Placing not possible: ")+err.Error(), true)
		return
	}
	if err := showInExplorer(d.plan.Target); err != nil {
		logf("Explorer: %v", err)
	}
	d.push(pick(d.lang, "Abgelegt unter "+d.plan.Target+". Im Explorer: Rechtsklick → Installieren.",
		"Placed at "+d.plan.Target+". In Explorer: right-click → Install."), false)
}

// remove fragt nach (eigenes Windows-Meldungsfenster, nicht die Seite), schließt die Ansicht und gibt die Umgebung
// frei (der Browser gibt den WebView2-Ordner frei), meldet ab und löscht die eigenen Dateien.
func (d *dialog) remove() {
	q := pick(d.lang,
		"Den PDH-Bildschirmschoner für diesen Benutzer entfernen?\n\nDas Programm meldet sich am PDH ab und löscht seine Datei und seine Einstellungen. Die Windows-Einstellungen bleiben unverändert.",
		"Remove the PDH screen saver for this user?\n\nThe program signs off at PDH and deletes its file and its settings. The Windows settings remain unchanged.")
	if messageBox(d.hwnd, q, dialogTitle(d.lang), mbYesNo|mbIconWarning|mbDefButton2) != idYes {
		return
	}
	d.busy = true
	if d.view != nil {
		d.view.close()
		d.view = nil
	}
	releaseEnvs()
	d.note = pick(d.lang, "Wird entfernt …", "Removing …")
	invalidate(d.hwnd)
	var c *client
	if d.secret != "" && d.cfg.Server != "" {
		if cl, err := newClient(d.cfg.Server, laborBuild); err == nil {
			c = cl
		}
	}
	secret := d.secret
	go func() {
		still, err := uninstall(c, secret)
		d.post(func() { d.removed(still, err) })
	}()
}

func (d *dialog) removed(still bool, err error) {
	var b strings.Builder
	switch {
	case err == nil:
		b.WriteString(pick(d.lang, "Der PDH-Bildschirmschoner wurde entfernt.", "The PDH screen saver has been removed."))
	case errors.Is(err, errLogout) && strings.Count(err.Error(), "\n") == 0:
		b.WriteString(pick(d.lang, "Entfernt. Das Abmelden am PDH gelang nicht – die IT kann das Gerät im PDH entfernen.",
			"Removed. Signing off at PDH failed – IT can remove the device in PDH."))
	default:
		logf("Entfernen: %v", err)
		b.WriteString(pick(d.lang, "Nicht alles ließ sich entfernen:\n", "Not everything could be removed:\n") + err.Error())
	}
	if still {
		b.WriteString(pick(d.lang, "\n\nIn den Windows-Einstellungen einen anderen Bildschirmschoner wählen.",
			"\n\nChoose a different screen saver in the Windows settings."))
	}
	messageBox(d.hwnd, b.String(), dialogTitle(d.lang), mbOK|mbIconInfo)
	procDestroyWindow.Call(d.hwnd)
}

func dialogProc(hwnd uintptr, m uint32, wp, lp uintptr) (r uintptr) {
	defer func() {
		if p := recover(); p != nil {
			logf("Fehler im Dialog: %v", p)
			r = 0
		}
	}()
	d := dlg
	if d == nil || (d.hwnd != 0 && hwnd != d.hwnd) {
		return defWindowProc(hwnd, m, wp, lp)
	}
	switch m {
	case wmSize:
		if d.view != nil {
			d.view.resize()
		}
	case wmSetFocus:
		if d.view != nil {
			d.view.moveFocus()
		}
	case wmActivate:
		if wp&0xFFFF != 0 && d.view != nil && d.view.ready && !d.busy {
			d.push(d.msg, d.msgErr) // Hinweise neu lesen (z. B. nach „Installieren“ im Explorer)
		}
	case wmDpiChanged:
		// anderer Bildschirm mit anderer Skalierung: gleiche Inhaltsgröße bei der neuen Skalierung (HIWORD = DPI)
		w, h := dialogSizeFor(uintptr((wp >> 16) & 0xFFFF))
		procSetWindowPos.Call(hwnd, 0, 0, 0, uintptr(w), uintptr(h), swpNoZOrder|swpNoActivate|swpNoMove)
		return 0
	case wmPaint:
		if d.view == nil || d.view.failed {
			note := d.note
			if note == "" {
				note = pick(d.lang, "WebView2 fehlt oder reagiert nicht.", "WebView2 is missing or not responding.")
			}
			paintText(hwnd, dialogTitle(d.lang), note)
			return 0
		}
	case wmTimer:
		switch wp {
		case dlgTimerCheck:
			if d.view != nil {
				d.view.checkTimeout(time.Now())
				if d.view.ready && !d.view.failed && !d.focused {
					d.focused = true
					d.view.moveFocus()
					if d.view.limited {
						d.push(d.msg, d.msgErr) // Hinweis M4 nachreichen
					}
				}
			}
		case dlgTimerLimit:
			killTimer(hwnd, dlgTimerLimit)
			logf("Laborgrenze erreicht")
			procDestroyWindow.Call(hwnd)
		}
		return 0
	case wmDlgResult:
		d.drain()
		return 0
	case wmClose:
		if d.busy && d.view == nil {
			return 0 // Entfernen läuft: erst das Ergebnis zeigen
		}
		procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		postQuit()
		return 0
	}
	return defWindowProc(hwnd, m, wp, lp)
}
