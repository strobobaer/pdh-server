//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"pdh/internal/schoner"
)

// Dünne Hülle um WebView2. Aus go-webview2 kommt nur der Lader (webviewloader: findet die WebView2-Laufzeit und
// legt die Umgebung an, ohne Microsoft-DLL). Die übrigen Aufrufe gehen hier selbst über die COM-Methodentabellen:
// edge.Chromium beendet das Programm bei Fehlern (os.Exit, log.Fatal in WebResourceRequested), und die erzeugten
// Bindungen in pkg/webview2 übergeben Wahrheitswerte und Fensternummern als Zeiger und kennen die Tabellen
// abgeleiteter Schnittstellen nicht vollständig. Kein Weg hier beendet das Programm; Fehler machen die Ansicht
// "gestört" (GDI-Text), Eingaben beenden weiter über das Fenster.
//
// Methodennummern: IUnknown 0–2, danach in der Reihenfolge der WebView2-IDL; abgeleitete Schnittstellen
// (ICoreWebView2_2 …, Settings2 …, Controller2 …) setzen die Tabelle ihrer Basis fort.

// errNoWebView: WebView2 fehlt oder lässt sich nicht starten.
var errNoWebView = errors.New("WebView2 fehlt")

// viewTimeout: so lange darf das Anlegen einer Ansicht dauern, danach gilt sie als gestört.
const viewTimeout = 30 * time.Second

// guardTimeout: so lange darf die Selbstprüfung WebRTC (rtcGuardScript) dauern; danach gilt sie als gescheitert.
const guardTimeout = 10 * time.Second

// Schalter des Browsers (Netzschranke): browserArgs in schranke.go.

const (
	eNoInterface = 0x80004002
	ePointer     = 0x80004003

	permissionDeny = 2 // COREWEBVIEW2_PERMISSION_STATE_DENY
	sameSiteStrict = 2 // COREWEBVIEW2_COOKIE_SAME_SITE_KIND_STRICT
	sourceKindsAll = 0xFFFFFFFF

	// ICoreWebView2
	wvGetSettings           = 3
	wvNavigate              = 5
	wvNavigateToString      = 6
	wvAddNavigationStarting = 7
	wvAddNavigationDone     = 15
	wvAddFrameNavStarting   = 17
	wvAddPermission         = 23
	wvAddProcessFailed      = 25
	wvAddScriptOnCreated    = 27
	wvExecuteScript         = 29
	wvReload                = 31
	wvPostWebMessageAsJSON  = 32
	wvAddWebMessage         = 34
	wvAddNewWindow          = 44
	wvAddResourceRequested  = 55
	wvAddResourceFilter     = 57
	wv2GetCookieManager     = 66  // ICoreWebView2_2
	wv4AddFrameCreated      = 73  // ICoreWebView2_4
	wv4AddDownloadStarting  = 75  // ICoreWebView2_4
	wv22AddFilterWithKinds  = 123 // ICoreWebView2_22

	// ICoreWebView2Controller (…2 ab 26, …3 ab 28, …4 ab 36)
	ctlPutIsVisible     = 4
	ctlPutBounds        = 6
	ctlMoveFocus        = 12
	ctlClose            = 24
	ctlGetCoreWebView2  = 25
	ctl2PutBackground   = 27
	ctl4PutExternalDrop = 37

	// ICoreWebView2Environment
	envCreateController = 3
	envCreateResponse   = 4

	// ICoreWebView2CookieManager / ICoreWebView2Cookie
	cmCreateCookie     = 3
	cmAddOrUpdate      = 6
	cmDeleteAll        = 10
	ckGetIsHTTPOnly    = 10
	ckPutIsHTTPOnly    = 11
	ckGetSameSite      = 12
	ckPutSameSite      = 13
	ckGetIsSecure      = 14
	ckPutIsSecure      = 15
	argsGetURI         = 3 // NavigationStarting, NewWindowRequested, WebResourceRequest: get_Uri
	navGetRedirected   = 5
	navPutCancel       = 8
	navGetID           = 9
	doneGetNavID       = 5
	newWinPutHandled   = 6
	permPutState       = 7
	resGetRequest      = 3
	resPutResponse     = 5
	msgTryGetString    = 5
	failGetKind        = 3
	doneGetIsSuccess   = 3
	doneGetWebError    = 4
	done2GetHTTPStatus = 6
	dlPutCancel        = 5
	dlPutHandled       = 9

	// Rahmen (M1): ICoreWebView2FrameCreatedEventArgs, ICoreWebView2Frame, ICoreWebView2Frame2
	fcGetFrame                = 3
	frAddDestroyed            = 8
	frIsDestroyed             = 10
	fr2AddNavigationCompleted = 15
	fr2ExecuteScript          = 19
)

var (
	iidIUnknown     = mustGUID("{00000000-0000-0000-C000-000000000046}")
	iidWebView2_2   = mustGUID("{9E8F0CF8-E670-4B5E-B2BC-73E061E3184C}")
	iidWebView2_4   = mustGUID("{20d02d59-6df2-42dc-bd06-f98a694b1302}")
	iidWebView2_22  = mustGUID("{db75dfc7-a857-4632-a398-6969dde26c0a}")
	iidSettings3    = mustGUID("{fdb5ab74-af33-4854-84f0-0a631deb5eba}")
	iidSettings4    = mustGUID("{cb56846c-4168-4d53-b04f-03b6d6796ff2}")
	iidSettings5    = mustGUID("{183e7052-1d03-43a0-ab99-98e043b66b39}")
	iidSettings6    = mustGUID("{11cb3acd-9bc8-43b8-83bf-f40753714f87}")
	iidController2  = mustGUID("{c979903e-d4ca-4228-92eb-47ee3fa96eab}")
	iidController4  = mustGUID("{97d418d5-a426-4e49-a151-e1a10f327d9e}")
	iidNavDoneArgs2 = mustGUID("{fdf8b738-ee1e-4db2-a329-8d7d7b74d792}")
	iidFrame2       = mustGUID("{7a6a5834-d185-4dbf-b63f-4a9bc43107d4}")
)

// wvEnvironment ist eine WebView2-Umgebung: ein Profilordner, ein Browserprozess, feste Schalter (Netzschranke).
// Die Schalter einer Umgebung gelten bis zum Ende des Programms; ein zweiter Satz Schalter für denselben Ordner
// ist in WebView2 nicht möglich.
type wvEnvironment struct {
	dir     string
	args    string
	env     *comObj
	failed  bool
	waiting []*view
}

// wvEnvs: Umgebungen je Profilordner (Folien im Profilordner, Ersatzseite vor der Anmeldung in einem Unterordner).
var wvEnvs = map[string]*wvEnvironment{}

type envDone struct{ e *wvEnvironment }

// EnvironmentCompleted wird vom Lader gerufen (auch bei Fehlern, dann ohne Umgebung).
func (d envDone) EnvironmentCompleted(code webviewloader.HRESULT, env *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	e := d.e
	waiting := e.waiting
	e.waiting = nil
	if code < 0 || env == nil {
		e.failed = true
		logf("WebView2-Umgebung nicht angelegt: HRESULT 0x%08X", uint32(code))
		for _, v := range waiting {
			v.fail("WebView2-Umgebung nicht angelegt")
		}
		return 0
	}
	o := (*comObj)(unsafe.Pointer(env))
	o.addRef() // der Lader gibt seine Referenz nach diesem Aufruf frei
	e.env = o
	for _, v := range waiting {
		v.createController()
	}
	return 0
}

// ensureEnv legt die Umgebung für dataDir einmal an, mit der Netzschranke aus allow (eigener Server und erlaubte
// Fremdquellen; allow == nil: kein Ziel erreichbar). Fehlt die WebView2-Laufzeit, meldet sie errNoWebView. Wird
// dieselbe Umgebung später mit anderer Sperrliste gebraucht, bleibt die Schranke beim alten Stand (neue Quellen
// gesperrt, entfernte nur noch vom Filter und vom Seitenskript abgewiesen) – bis zum nächsten Start.
func ensureEnv(dataDir string, allow *allowList) (*wvEnvironment, error) {
	own, extra := allow.origins()
	args, err := browserArgs(own, extra)
	if err != nil {
		return nil, fmt.Errorf("%w: Netzschranke: %v", errNoWebView, err)
	}
	line := joinArgs(args)
	key := strings.ToLower(filepath.Clean(dataDir))
	if e := wvEnvs[key]; e != nil {
		if e.failed {
			return nil, errNoWebView
		}
		if e.args != line {
			logf("Netzschranke bleibt bis zum nächsten Start beim Stand der ersten Anmeldung")
		}
		return e, nil
	}
	e := &wvEnvironment{dir: dataDir, args: line}
	wvEnvs[key] = e
	// Angehängte Schalter (WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS, Registrierung; der letzte Schalter gewinnt) könnten
	// die Netzschranke aufheben. Der Lader aus go-webview2 setzt die WEBVIEW2_*-Variablen beim Start und direkt vor dem
	// Anlegen selbst leer (preventEnvAndRegistryOverrides; eine vorhandene, leere Variable schließt laut go-webview2
	// auch die Registrierung aus). Eine Richtlinie der IT wird hier nur gelesen und gemeldet.
	if name := webviewPolicyOverride(); name != "" {
		logf("Hinweis: WebView2-Richtlinie %s gesetzt (vom Lader übergangen, nicht geprüft)", name)
	}
	ver, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
	if err != nil || ver == "" {
		e.failed = true
		return nil, errNoWebView
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		e.failed = true
		return nil, fmt.Errorf("%w: Profilordner: %v", errNoWebView, err)
	}
	if err := webviewloader.CreateCoreWebView2EnvironmentWithOptions(envDone{e},
		webviewloader.WithUserDataFolder(dataDir),
		webviewloader.WithAdditionalBrowserArguments(line)); err != nil {
		e.failed = true
		return nil, fmt.Errorf("%w: %v", errNoWebView, err)
	}
	logf("WebView2 %s, Schalter: %s", ver, line)
	return e, nil
}

// webviewPolicyOverride liest (nur lesend) die Richtlinien, mit denen der WebView2-Lader Schalter anhängt oder
// Profilordner und Laufzeit ersetzt (HKLM, dann HKCU, Software\Policies\Microsoft\Edge\WebView2\<Einstellung>, Wert
// = Programmname oder "*"). Liefert den Namen der ersten gefundenen Einstellung.
func webviewPolicyOverride() string {
	exe := schoner.FileName
	if p, err := os.Executable(); err == nil {
		exe = filepath.Base(p)
	}
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		for _, setting := range []string{"AdditionalBrowserArguments", "UserDataFolder", "BrowserExecutableFolder"} {
			k, err := registry.OpenKey(root, `Software\Policies\Microsoft\Edge\WebView2\`+setting, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			names, _ := k.ReadValueNames(0)
			k.Close()
			for _, n := range names {
				if n == "*" || strings.EqualFold(n, exe) {
					return setting + " (" + n + ")"
				}
			}
		}
	}
	return ""
}

// view ist eine WebView2-Ansicht in einem Fenster.
type view struct {
	hwnd    uintptr
	env     *wvEnvironment
	allow   *allowList
	onEnd   func(string)
	onNav   func(ok bool, webErr, status int, blocked bool) // Ergebnis der Navigationen zur Folienseite (optional)
	script  string                                          // Seitenskript für jedes Dokument ("": wakeScript)
	onText  func(string)                                    // Nachrichten der Seite (Einstellungsdialog); nil: nur "ende"
	started time.Time

	ctrl    *comObj // ICoreWebView2Controller
	wv      *comObj // ICoreWebView2
	cookies *comObj // ICoreWebView2CookieManager
	ready   bool
	failed  bool
	closed  bool
	limited bool // ohne Filter für alle Quellen (ICoreWebView2_22 fehlt): nur der eigene Server

	expectHTML bool            // nächste Navigation der Hauptseite ist die eigene Ersatzseite
	showing    string          // "url" oder "html"
	navID      uint64          // letzte erlaubte Navigation der Hauptseite
	loaded     bool            // seit dem letzten navigate stand eine Folienseite
	cancelled  map[uint64]bool // vom eigenen Filter abgebrochene Navigationen der Hauptseite
	reloads    int

	// Selbstprüfung WebRTC nach jedem Laden der Folienseite (nur Folien-Ansichten): scheitert sie, ist die Ansicht
	// gestört, und onGuardFail schaltet die Anzeige ab.
	guard         bool
	onGuardFail   func(why string)
	guardSeq      int
	guardPending  bool
	guardDeadline time.Time
	// M1: Rahmen der Hauptseite (FrameCreated), je Rahmen eine eigene Prüfung nach jeder Navigation
	frames   map[int]*frameGuard
	frameSeq int
	noFrames bool // FrameCreated nicht verfügbar: Rahmen nicht prüfbar (Folien verschließend aus)

	// bis die Ansicht bereit ist
	passHost, pass string
	pendKind       string // "url" | "html"
	pendText       string
}

// frameGuard: ein Rahmen (ICoreWebView2Frame2) und seine laufende Selbstprüfung.
type frameGuard struct {
	f2       *comObj
	seq      int
	pending  bool
	deadline time.Time
}

// newView legt die Ansicht im Fenster an (asynchron; Navigationen davor werden gemerkt). DevTools, Kontextmenü,
// Zoom, Browser-Tasten und Statusleiste sind aus; jede Anfrage außerhalb der Sperrliste bekommt 403, und die
// Netzschranke der Umgebung (aus allow) schickt alles außer eigenem Server und erlaubten Quellen ins Leere.
// Nur unter amd64 (Festlegung 14: RECT und die übrigen Werte sind nur dort geprüft übergeben).
func newView(hwnd uintptr, dataDir string, allow *allowList, onEnd func(string)) (*view, error) {
	return newViewWith(&view{hwnd: hwnd, allow: allow, onEnd: onEnd}, dataDir)
}

// newDialogView legt die Ansicht des Einstellungsdialogs an: Umgebung ohne erreichbares Ziel (allow == nil, wie die
// Ersatzseite vor der Anmeldung), Seitenskript nur mit der Netzsperre (ohne „Ende bei Eingabe“), Nachrichten der
// Seite gehen als Text an onText (dort durch parseDialogMessage).
func newDialogView(hwnd uintptr, dataDir string, onText func(string)) (*view, error) {
	return newViewWith(&view{hwnd: hwnd, script: dialogScript, onText: onText}, dataDir)
}

func newViewWith(v *view, dataDir string) (*view, error) {
	if runtime.GOARCH != "amd64" {
		logf("WebView2 nur unter amd64 (hier %s)", runtime.GOARCH)
		return nil, errNoWebView
	}
	if dataDir == "" {
		return nil, errNoWebView
	}
	e, err := ensureEnv(dataDir, v.allow)
	if err != nil {
		return nil, err
	}
	v.env, v.started, v.cancelled = e, time.Now(), map[uint64]bool{}
	if e.env != nil {
		v.createController()
	} else {
		e.waiting = append(e.waiting, v)
	}
	return v, nil
}

func (v *view) createController() {
	h := newHandler(func(code uintptr, ctrl *comObj) uintptr {
		v.controllerDone(int32(uint32(code)), ctrl)
		return 0
	})
	if err := hresult(v.env.env.call(envCreateController, v.hwnd, h.ptr())); err != nil {
		v.fail("Ansicht nicht angelegt: " + err.Error())
	}
}

func (v *view) controllerDone(code int32, ctrl *comObj) {
	if v.failed || v.closed {
		if ctrl != nil {
			ctrl.call(ctlClose) // zu spät (Zeitüberschreitung oder Ende): gleich wieder schließen
		}
		return
	}
	if code < 0 || ctrl == nil {
		v.fail(fmt.Sprintf("Ansicht nicht angelegt: HRESULT 0x%08X", uint32(code)))
		return
	}
	ctrl.addRef()
	v.ctrl = ctrl
	var wv *comObj
	if err := hresult(ctrl.call(ctlGetCoreWebView2, uintptr(unsafe.Pointer(&wv)))); err != nil || wv == nil {
		v.fail("WebView2 nicht erreichbar")
		return
	}
	v.wv = wv
	if err := v.setup(); err != nil {
		v.fail(err.Error())
		return
	}
	v.ready = true
	v.resize()
	v.ctrl.call(ctlPutIsVisible, 1)
	if v.pass != "" {
		if err := v.applyPass(v.passHost, v.pass); err != nil {
			v.fail("Ausweis nicht gesetzt: " + err.Error())
			return
		}
	}
	switch v.pendKind {
	case "url":
		v.navigate(v.pendText)
	case "html":
		v.showHTML(v.pendText)
	}
	v.pendKind, v.pendText = "", ""
}

// settingsList: Einstellungen der Ansicht. slot = put_<prop> (get_<prop> = slot-1, putBool liest so zurück);
// iid == nil: ICoreWebView2Settings, sonst die neuere Schnittstelle iface. must: Fehler beim Setzen macht die
// Ansicht unbrauchbar (fehlt eine neuere Schnittstelle ganz, wird das nur protokolliert).
var settingsList = []struct {
	iid   *windows.GUID
	iface string
	prop  string
	slot  int
	val   bool
	must  bool
}{
	{nil, "", "IsScriptEnabled", 4, true, true},
	{nil, "", "IsWebMessageEnabled", 6, true, true},
	{nil, "", "AreDefaultScriptDialogsEnabled", 8, false, true},
	{nil, "", "IsStatusBarEnabled", 10, false, true},
	{nil, "", "AreDevToolsEnabled", 12, false, true},
	{nil, "", "AreDefaultContextMenusEnabled", 14, false, true},
	{nil, "", "AreHostObjectsAllowed", 16, false, true},
	{nil, "", "IsZoomControlEnabled", 18, false, true},
	{nil, "", "IsBuiltInErrorPageEnabled", 20, false, true},
	{&iidSettings3, "ICoreWebView2Settings3", "AreBrowserAcceleratorKeysEnabled", 24, false, true},
	{&iidSettings4, "ICoreWebView2Settings4", "IsPasswordAutosaveEnabled", 26, false, false},
	{&iidSettings4, "ICoreWebView2Settings4", "IsGeneralAutofillEnabled", 28, false, false},
	{&iidSettings5, "ICoreWebView2Settings5", "IsPinchZoomEnabled", 30, false, false},
	{&iidSettings6, "ICoreWebView2Settings6", "IsSwipeNavigationEnabled", 32, false, false},
}

// setup schaltet alles ab, was ein Bildschirmschoner nicht braucht, und hängt Filter und Ereignisse an. Schlägt
// ein sicherheitsrelevanter Schritt fehl, wird die Ansicht nie benutzt.
func (v *view) setup() error {
	var s *comObj
	if err := hresult(v.wv.call(wvGetSettings, uintptr(unsafe.Pointer(&s)))); err != nil || s == nil {
		return errors.New("Einstellungen von WebView2 nicht lesbar")
	}
	defer s.release()
	for _, st := range settingsList {
		target := s
		if st.iid != nil {
			// neuere Einstellungen: ältere Laufzeiten haben sie nicht
			if target = s.query(st.iid); target == nil {
				logf("WebView2 ohne Einstellung %s", st.prop)
				continue
			}
		}
		err := target.putBool(st.slot, st.val)
		if target != s {
			target.release()
		}
		if err != nil {
			if st.must {
				return fmt.Errorf("Einstellung %s: %v", st.prop, err)
			}
			logf("Einstellung %s: %v", st.prop, err)
		}
	}
	if c2 := v.ctrl.query(&iidController2); c2 != nil {
		c2.call(ctl2PutBackground, 0xFF) // COREWEBVIEW2_COLOR{A: 255, R: 0, G: 0, B: 0}: schwarz statt weiß beim Laden
		c2.release()
	}
	if c4 := v.ctrl.query(&iidController4); c4 != nil {
		if err := hresult(c4.call(ctl4PutExternalDrop, 0)); err != nil {
			logf("Ziehen von außen: %v", err)
		}
		c4.release()
	}

	// Filter für JEDE Anfrage: mit ICoreWebView2_22 auch Rahmen in eigenen Prozessen und Worker.
	filtered := false
	if w22 := v.wv.query(&iidWebView2_22); w22 != nil {
		if err := w22.callStrings(wv22AddFilterWithKinds, []string{"*"}, 0, sourceKindsAll); err == nil {
			filtered = true
		} else {
			logf("Filter für alle Quellen: %v", err)
		}
		w22.release()
	}
	if !filtered {
		// M4: Rahmen in eigenen Prozessen und Worker wären ungefiltert – deshalb keine Fremdquellen, nur der eigene Server.
		logf("WebView2 älter als Filter für alle Quellen: nur der PDH-Server, Website- und Grafana-Folien bleiben gesperrt")
		if err := v.wv.callStrings(wvAddResourceFilter, []string{"*"}, 0); err != nil {
			return fmt.Errorf("Filter nicht gesetzt: %v", err)
		}
		v.limited = true
		v.allow = v.allow.ownOnly()
	}
	must := []struct {
		slot int
		h    *comHandler
		name string
	}{
		{wvAddResourceRequested, newHandler(func(_ uintptr, a *comObj) uintptr { v.onResource(a); return 0 }), "Anfragen"},
		{wvAddNavigationStarting, newHandler(func(_ uintptr, a *comObj) uintptr { v.onNavStart(a, false); return 0 }), "Navigation"},
		{wvAddFrameNavStarting, newHandler(func(_ uintptr, a *comObj) uintptr { v.onNavStart(a, true); return 0 }), "Navigation in Rahmen"},
		{wvAddNewWindow, newHandler(func(_ uintptr, a *comObj) uintptr { v.onNewWindow(a); return 0 }), "neue Fenster"},
		{wvAddPermission, newHandler(func(_ uintptr, a *comObj) uintptr { a.call(permPutState, permissionDeny); return 0 }), "Berechtigungen"},
		{wvAddWebMessage, newHandler(func(_ uintptr, a *comObj) uintptr { v.onMessage(a); return 0 }), "Nachrichten"},
		{wvAddProcessFailed, newHandler(func(_ uintptr, a *comObj) uintptr { v.onProcessFailed(a); return 0 }), "Prozessfehler"},
		{wvAddNavigationDone, newHandler(func(_ uintptr, a *comObj) uintptr { v.onNavDone(a); return 0 }), "Navigation fertig"},
	}
	for _, m := range must {
		var token int64
		if err := hresult(v.wv.call(m.slot, m.h.ptr(), uintptr(unsafe.Pointer(&token)))); err != nil {
			return fmt.Errorf("Ereignis %s nicht angemeldet: %v", m.name, err)
		}
	}
	if w4 := v.wv.query(&iidWebView2_4); w4 != nil {
		var token int64
		h := newHandler(func(_ uintptr, a *comObj) uintptr {
			a.call(dlPutCancel, 1)
			a.call(dlPutHandled, 1)
			logf("Herunterladen verhindert")
			return 0
		})
		if err := hresult(w4.call(wv4AddDownloadStarting, h.ptr(), uintptr(unsafe.Pointer(&token)))); err != nil {
			logf("Ereignis Herunterladen: %v", err)
		}
		// M1: Rahmen der Hauptseite einzeln prüfen (Selbstprüfung WebRTC nach jeder Navigation im Rahmen)
		fc := newHandler(func(_ uintptr, a *comObj) uintptr { v.onFrameCreated(a); return 0 })
		if err := hresult(w4.call(wv4AddFrameCreated, fc.ptr(), uintptr(unsafe.Pointer(&token)))); err != nil {
			logf("Ereignis Rahmen: %v", err)
			v.noFrames = true
		}
		w4.release()
	} else {
		logf("WebView2 ohne Ereignis Herunterladen (Downloads außerhalb der Sperrliste bekommen trotzdem 403)")
		v.noFrames = true
	}
	noop := newHandler(func(uintptr, *comObj) uintptr { return 0 })
	script := v.script
	if script == "" {
		script = wakeScript
	}
	if err := v.wv.callStrings(wvAddScriptOnCreated, []string{script}, noop.ptr()); err != nil {
		if v.onText != nil {
			return fmt.Errorf("Seitenskript nicht gesetzt: %v", err) // Dialog: ohne Netzsperre nie anzeigen
		}
		logf("Seitenskript für Eingaben: %v", err)
	}
	w2 := v.wv.query(&iidWebView2_2)
	if w2 == nil {
		return errors.New("WebView2 zu alt (keine Cookie-Verwaltung)")
	}
	defer w2.release()
	if err := hresult(w2.call(wv2GetCookieManager, uintptr(unsafe.Pointer(&v.cookies)))); err != nil || v.cookies == nil {
		return errors.New("Cookie-Verwaltung nicht erreichbar")
	}
	return nil
}

// onResource: jede Anfrage außerhalb der Sperrliste bekommt 403 ohne Inhalt. Ist die Anfrage nicht lesbar, ebenfalls.
func (v *view) onResource(args *comObj) {
	uri := ""
	var req *comObj
	if err := hresult(args.call(resGetRequest, uintptr(unsafe.Pointer(&req)))); err == nil && req != nil {
		uri, err = req.getString(argsGetURI)
		req.release()
		if err != nil {
			uri = ""
		}
	}
	if uri != "" && resourceAllowed(v.allow, uri) {
		return
	}
	// CreateWebResourceResponse(content, status, reason, headers, out): leerer Inhalt, 403. Lässt sich die Antwort
	// nicht erzeugen oder setzen, schließt fail() die Ansicht – die gerade geprüfte Anfrage selbst ist dann nicht
	// beantwortet und kann noch durchgehen (nur bis zur Netzschranke): fail-closed erst ab der nächsten Anfrage (M7).
	var resp *comObj
	reason, _ := windows.UTF16PtrFromString("Forbidden")
	headers, _ := windows.UTF16PtrFromString("")
	if v.env.env == nil || hresult(v.env.env.call(envCreateResponse, 0, 403, uintptr(unsafe.Pointer(reason)),
		uintptr(unsafe.Pointer(headers)), uintptr(unsafe.Pointer(&resp)))) != nil || resp == nil {
		v.fail("Sperre nicht durchsetzbar")
		return
	}
	err := hresult(args.call(resPutResponse, uintptr(unsafe.Pointer(resp))))
	resp.release()
	if err != nil {
		v.fail("Sperre nicht durchsetzbar")
		return
	}
	logf("gesperrt (403): %s", logURL(uri))
}

func (v *view) onNavStart(args *comObj, frame bool) {
	uri, err := args.getString(argsGetURI)
	expect := false
	if !frame {
		expect, v.expectHTML = v.expectHTML, false
	}
	if err == nil && navAllowed(v.allow, uri, frame, expect) {
		if expect {
			logf("Ersatzseite: Navigation %s", logURL(uri))
		}
		if !frame && v.showing == "url" {
			var id uint64
			if hresult(args.call(navGetID, uintptr(unsafe.Pointer(&id)))) == nil {
				v.navID = id // nur das Ergebnis dieser Navigation zählt (gesperrte melden sich nicht)
			}
		}
		return
	}
	args.call(navPutCancel, 1)
	if !frame && v.showing == "url" {
		// M1: eine abgebrochene Weiterleitung (gleiche Kennung) oder Navigation, bevor eine Folienseite stand, ließe
		// sonst ein schwarzes Bild zurück – onNavDone zeigt dann die Ersatzseite mit neuem Versuch.
		var id uint64
		if hresult(args.call(navGetID, uintptr(unsafe.Pointer(&id)))) == nil {
			if len(v.cancelled) > 64 {
				clear(v.cancelled)
			}
			v.cancelled[id] = true
		}
		redirected, _ := args.getInt(navGetRedirected)
		logf("Navigation gesperrt: %s (Weiterleitung: %v)", logURL(uri), redirected != 0)
		return
	}
	logf("Navigation gesperrt: %s", logURL(uri))
}

func (v *view) onNewWindow(args *comObj) {
	uri, _ := args.getString(argsGetURI)
	args.call(newWinPutHandled, 1) // behandelt, ohne neues Fenster: es entsteht keins
	logf("neues Fenster verhindert: %s", logURL(uri))
}

func (v *view) onMessage(args *comObj) {
	if v.onText != nil {
		if s, err := args.getString(msgTryGetString); err == nil {
			v.onText(s) // nur über parseDialogMessage weiter
		}
		return
	}
	if s, err := args.getString(msgTryGetString); err == nil && s == "ende" && v.onEnd != nil {
		v.onEnd("Eingabe in der Seite")
	}
}

func (v *view) onProcessFailed(args *comObj) {
	kind, _ := args.getInt(failGetKind)
	switch kind {
	case 0: // Browserprozess beendet
		v.fail("Browserprozess beendet")
	case 1, 2: // Seite abgestürzt oder hängt
		if v.reloads >= 3 {
			v.fail("Seite stürzt wiederholt ab")
			return
		}
		v.reloads++
		logf("Seite neu geladen (Prozessfehler %d)", kind)
		v.wv.call(wvReload)
	default:
		logf("WebView2-Prozessfehler %d", kind)
	}
}

func (v *view) onNavDone(args *comObj) {
	ok, _ := args.getInt(doneGetIsSuccess)
	webErr, _ := args.getInt(doneGetWebError)
	status := int32(0)
	if a2 := args.query(&iidNavDoneArgs2); a2 != nil {
		status, _ = a2.getInt(done2GetHTTPStatus)
		a2.release()
	}
	var id uint64
	if v.showing != "url" || hresult(args.call(doneGetNavID, uintptr(unsafe.Pointer(&id)))) != nil {
		return
	}
	blocked := v.cancelled[id] && (id == v.navID || !v.loaded)
	delete(v.cancelled, id)
	if id != v.navID && !blocked {
		return // überholt oder gesperrt, während eine Folienseite steht (sie bleibt stehen)
	}
	good := ok != 0 && !blocked && status < 400
	if good {
		v.loaded = true
	}
	logf("Folienseite geladen: ok=%v Status %d gesperrt=%v", ok != 0, status, blocked)
	if good && v.guard {
		if v.noFrames {
			v.guardFailed("Rahmen nicht prüfbar (WebView2 ohne Ereignis FrameCreated)") // verschließend
		} else {
			v.checkGuard()
		}
	}
	if v.onNav != nil {
		v.onNav(ok != 0, int(webErr), int(status), blocked)
	}
}

// checkGuard prüft nach dem Laden der Folienseite per ExecuteScript, dass WebRTC in der Seite und in einem frisch
// eingefügten Rahmen fehlt (rtcGuardScript). Ein anderes Ergebnis, ein Fehler oder keine Antwort binnen guardTimeout
// macht die Ansicht unbrauchbar (verschließend): WebRTC hängt allein am Seitenskript, eine Aktualisierung der
// Laufzeit, die dessen Einspeisung bricht, fiele sonst nicht auf.
func (v *view) checkGuard() {
	if v.failed || v.closed || v.wv == nil {
		return
	}
	v.guardSeq++
	seq := v.guardSeq
	v.guardPending, v.guardDeadline = true, time.Now().Add(guardTimeout)
	h := newHandler(func(code uintptr, res *comObj) uintptr {
		if seq != v.guardSeq || !v.guardPending {
			return 0 // überholt: eine neue Seite wird gerade selbst geprüft
		}
		v.guardPending = false
		out := ""
		if res != nil {
			// ICoreWebView2ExecuteScriptCompletedHandler: zweites Argument ist das Ergebnis als JSON (LPCWSTR, gehört WebView2)
			out = windows.UTF16PtrToString((*uint16)(unsafe.Pointer(res)))
		}
		if err := hresult(code); err != nil || !rtcGuardOK(out) {
			if len(out) > 80 {
				out = out[:80] + "…"
			}
			v.guardFailed(fmt.Sprintf("Selbstprüfung WebRTC: %q (Fehler: %v)", out, err))
			return 0
		}
		logf("Selbstprüfung WebRTC bestanden")
		return 0
	})
	if err := v.wv.callStrings(wvExecuteScript, []string{rtcGuardScript}, h.ptr()); err != nil {
		v.guardPending = false
		v.guardFailed("Selbstprüfung WebRTC nicht ausführbar: " + err.Error())
	}
}

// guardFailed: die Selbstprüfung ist gescheitert – Ansicht gestört, Anzeige abschalten (onGuardFail).
func (v *view) guardFailed(why string) {
	if v.failed {
		return
	}
	v.clearCookies() // M3: Ausweis löschen, solange die Ansicht noch nicht als gestört gilt (danach tut es nichts)
	v.fail(why)
	if v.onGuardFail != nil {
		v.onGuardFail(why)
	}
}

// onFrameCreated: ein Rahmen der Hauptseite entsteht (auch anderer Herkunft, in eigenem Prozess). In Folien-Ansichten
// wird er nach jeder seiner Navigationen geprüft (M1); lässt er sich nicht beobachten, ist die Ansicht gestört.
// Verschachtelte Rahmen meldet ICoreWebView2_4 nicht (erst ICoreWebView2Frame7) – siehe Bericht.
func (v *view) onFrameCreated(args *comObj) {
	if !v.guard || v.failed || v.closed {
		return
	}
	var fr *comObj
	if hresult(args.call(fcGetFrame, uintptr(unsafe.Pointer(&fr)))) != nil || fr == nil {
		v.guardFailed("Selbstprüfung WebRTC: Rahmen nicht erreichbar")
		return
	}
	f2 := fr.query(&iidFrame2)
	fr.release()
	if f2 == nil {
		v.guardFailed("Selbstprüfung WebRTC: Rahmen nicht prüfbar (WebView2 zu alt)")
		return
	}
	v.frameSeq++
	key := v.frameSeq
	if v.frames == nil {
		v.frames = map[int]*frameGuard{}
	}
	v.frames[key] = &frameGuard{f2: f2}
	var token int64
	done := newHandler(func(_ uintptr, a *comObj) uintptr { v.onFrameNavDone(key, a); return 0 })
	if err := hresult(f2.call(fr2AddNavigationCompleted, done.ptr(), uintptr(unsafe.Pointer(&token)))); err != nil {
		v.guardFailed("Selbstprüfung WebRTC: Rahmen nicht beobachtbar: " + err.Error())
		return
	}
	gone := newHandler(func(uintptr, *comObj) uintptr { v.dropFrame(key); return 0 })
	if err := hresult(f2.call(frAddDestroyed, gone.ptr(), uintptr(unsafe.Pointer(&token)))); err != nil {
		logf("Rahmen: Ereignis Ende: %v", err) // dann bleibt er bis zum Schließen der Ansicht im Speicher
	}
}

// onFrameNavDone: eine Navigation im Rahmen ist fertig. Hat ein Server ein Dokument geliefert (Erfolg oder HTTP-Status),
// wird geprüft; ohne Dokument (abgebrochen: das alte bleibt und ist schon geprüft; Netzfehler: Fehlerseite des
// Browsers ohne fremden Inhalt) nicht.
func (v *view) onFrameNavDone(key int, args *comObj) {
	g := v.frames[key]
	if g == nil || !v.guard || v.failed || v.closed {
		return
	}
	ok, _ := args.getInt(doneGetIsSuccess)
	status := int32(0)
	if a2 := args.query(&iidNavDoneArgs2); a2 != nil {
		status, _ = a2.getInt(done2GetHTTPStatus)
		a2.release()
	}
	if ok == 0 && status == 0 {
		return
	}
	v.checkFrame(key, g)
}

// checkFrame führt rtcFrameGuardScript im Rahmen aus; ein anderes Ergebnis, ein Fehler oder keine Antwort binnen
// guardTimeout macht die Ansicht unbrauchbar – außer der Rahmen ist inzwischen weg (Folienwechsel).
func (v *view) checkFrame(key int, g *frameGuard) {
	g.seq++
	seq := g.seq
	g.pending, g.deadline = true, time.Now().Add(guardTimeout)
	h := newHandler(func(code uintptr, res *comObj) uintptr {
		if v.frames[key] != g || seq != g.seq || !g.pending {
			return 0 // überholt oder Rahmen weg
		}
		g.pending = false
		out := ""
		if res != nil {
			out = windows.UTF16PtrToString((*uint16)(unsafe.Pointer(res)))
		}
		if err := hresult(code); err != nil || !rtcFrameGuardOK(out) {
			if v.frameGone(g) {
				v.dropFrame(key)
				return 0
			}
			if len(out) > 80 {
				out = out[:80] + "…"
			}
			v.guardFailed(fmt.Sprintf("Selbstprüfung WebRTC im Rahmen: %q (Fehler: %v)", out, err))
			return 0
		}
		logf("Selbstprüfung WebRTC im Rahmen bestanden")
		return 0
	})
	if err := g.f2.callStrings(fr2ExecuteScript, []string{rtcFrameGuardScript}, h.ptr()); err != nil {
		g.pending = false
		if v.frameGone(g) {
			v.dropFrame(key)
			return
		}
		v.guardFailed("Selbstprüfung WebRTC im Rahmen nicht ausführbar: " + err.Error())
	}
}

// frameGone: der Rahmen ist entfernt (IsDestroyed); im Zweifel nicht.
func (v *view) frameGone(g *frameGuard) bool {
	d, err := g.f2.getInt(frIsDestroyed)
	return err == nil && d != 0
}

func (v *view) dropFrame(key int) {
	if g := v.frames[key]; g != nil {
		g.f2.release()
		delete(v.frames, key)
	}
}

// resetGuard verwirft eine laufende Prüfung (die Seite wechselt; die neue Seite wird nach ihrem Laden geprüft).
func (v *view) resetGuard() {
	v.guardSeq++
	v.guardPending = false
}

// fail macht die Ansicht unbrauchbar (GDI-Text im Fenster); sie wird nie wieder benutzt.
func (v *view) fail(reason string) {
	if v.failed {
		return
	}
	v.failed, v.ready = true, false
	logf("Ansicht gestört: %s", reason)
	if v.ctrl != nil {
		v.ctrl.call(ctlPutIsVisible, 0)
		v.ctrl.call(ctlClose)
	}
	invalidate(v.hwnd)
}

// checkTimeout: hängt das Anlegen, gilt die Ansicht als gestört.
func (v *view) checkTimeout(now time.Time) {
	if !v.ready && !v.failed && !v.closed && now.Sub(v.started) > viewTimeout {
		v.fail("WebView2 antwortet nicht")
	}
	if v.guardPending && !v.failed && !v.closed && now.After(v.guardDeadline) {
		v.guardPending = false
		v.guardFailed("Selbstprüfung WebRTC: keine Antwort")
	}
	for key, g := range v.frames {
		if g.pending && !v.failed && !v.closed && now.After(g.deadline) {
			g.pending = false
			if v.frameGone(g) {
				v.dropFrame(key)
				continue
			}
			v.guardFailed("Selbstprüfung WebRTC im Rahmen: keine Antwort")
		}
	}
}

func (v *view) resize() {
	if v.ctrl == nil || v.failed || v.closed {
		return
	}
	r := clientRect(v.hwnd)
	// RECT als Wert: unter amd64 (Windows x64) per Zeiger auf eine Kopie übergeben; andere Architekturen legen keine
	// Ansicht an (newView).
	v.ctrl.call(ctlPutBounds, uintptr(unsafe.Pointer(&r)))
}

// setAllow setzt die Sperrliste des Filters (ohne Filter für alle Quellen nur den eigenen Server, M4).
func (v *view) setAllow(a *allowList) {
	if v.limited {
		a = a.ownOnly()
	}
	v.allow = a
}

// setPass setzt den Ausweis als Sitzungs-Cookie pdh_saver: Pfad /schoner, HttpOnly, Secure (nur der Laborbau über http
// ohne Secure), SameSite=Strict, ohne Ablauf. Vor der Bereitschaft wird er gemerkt.
func (v *view) setPass(host, pass string) error {
	if host == "" || !validPass(pass) {
		return errors.New("Ausweis ungültig")
	}
	if v.failed {
		return errNoWebView
	}
	if !v.ready {
		v.passHost, v.pass = host, pass
		return nil
	}
	v.passHost, v.pass = host, pass
	return v.applyPass(host, pass)
}

func (v *view) applyPass(host, pass string) error {
	var ck *comObj
	if err := v.cookies.callStrings(cmCreateCookie, []string{"pdh_saver", pass, host, "/schoner"}, uintptr(unsafe.Pointer(&ck))); err != nil || ck == nil {
		return fmt.Errorf("Cookie nicht angelegt: %v", err)
	}
	defer ck.release()
	httpServer := v.allow != nil && v.allow.base != nil && strings.EqualFold(v.allow.base.Scheme, "http")
	secure := !laborBuild || !httpServer
	if err := hresult(ck.call(ckPutIsHTTPOnly, 1)); err != nil {
		return err
	}
	if err := hresult(ck.call(ckPutSameSite, sameSiteStrict)); err != nil {
		return err
	}
	if err := hresult(ck.call(ckPutIsSecure, boolArg(secure))); err != nil {
		return err
	}
	// Zurücklesen (M8): stimmt eine Methodennummer nicht, fiele das sonst nirgends auf.
	httpOnly, err1 := ck.getInt(ckGetIsHTTPOnly)
	sameSite, err2 := ck.getInt(ckGetSameSite)
	isSecure, err3 := ck.getInt(ckGetIsSecure)
	if err := errors.Join(err1, err2, err3); err != nil {
		return fmt.Errorf("Cookie nicht lesbar: %v", err)
	}
	if httpOnly == 0 || sameSite != sameSiteStrict || (isSecure != 0) != secure {
		return fmt.Errorf("Cookie-Eigenschaften nicht übernommen (HttpOnly %d, SameSite %d, Secure %d)", httpOnly, sameSite, isSecure)
	}
	return hresult(v.cookies.call(cmAddOrUpdate, uintptr(unsafe.Pointer(ck))))
}

// navigate öffnet eine Adresse (die Sperrliste prüft auch diese Navigation).
func (v *view) navigate(u string) {
	if v.failed || v.closed {
		return
	}
	if !v.ready {
		v.pendKind, v.pendText = "url", u
		return
	}
	v.showing, v.expectHTML, v.reloads, v.loaded = "url", false, 0, false
	v.resetGuard()
	clear(v.cancelled)
	if err := v.wv.callStrings(wvNavigate, []string{u}); err != nil {
		logf("Navigation: %v", err)
		if v.onNav != nil {
			v.onNav(false, 0, 0, false)
		}
	}
}

// showHTML zeigt eine eingebaute Seite (NavigateToString).
func (v *view) showHTML(h string) {
	if v.failed || v.closed {
		return
	}
	if !v.ready {
		v.pendKind, v.pendText = "html", h
		return
	}
	v.showing, v.expectHTML, v.reloads = "html", true, 0
	v.resetGuard()
	if err := v.wv.callStrings(wvNavigateToString, []string{h}); err != nil {
		v.expectHTML = false
		logf("Ersatzseite: %v", err)
	}
}

// postJSON schickt der Seite eine Nachricht (JSON, PostWebMessageAsJson); vor der Bereitschaft geht sie verloren –
// die Seite trägt ihren Anfangszustand selbst.
func (v *view) postJSON(js string) {
	if !v.ready || v.failed || v.closed || v.wv == nil {
		return
	}
	if err := v.wv.callStrings(wvPostWebMessageAsJSON, []string{js}); err != nil {
		logf("Nachricht an die Seite: %v", err)
	}
}

// moveFocus gibt der Seite den Tastaturfokus (COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC).
func (v *view) moveFocus() {
	if v.ready && !v.failed && !v.closed && v.ctrl != nil {
		v.ctrl.call(ctlMoveFocus, 0)
	}
}

// releaseEnvs gibt alle Umgebungen frei (danach endet der Browserprozess und gibt den Profilordner frei); nur, wenn
// keine Ansicht mehr offen ist.
func releaseEnvs() {
	for k, e := range wvEnvs {
		if e.env != nil {
			e.env.release()
			e.env = nil
		}
		delete(wvEnvs, k)
	}
}

// clearCookies löscht beim Ende alle Cookies des Profils.
func (v *view) clearCookies() {
	if v.cookies != nil && !v.failed {
		if err := hresult(v.cookies.call(cmDeleteAll)); err != nil {
			logf("Cookies nicht gelöscht: %v", err)
		}
	}
}

// close schließt die Ansicht.
func (v *view) close() {
	if v.closed {
		return
	}
	v.closed, v.ready = true, false
	for key := range v.frames {
		v.dropFrame(key)
	}
	if v.ctrl != nil && !v.failed {
		v.ctrl.call(ctlClose)
	}
	v.cookies.release()
	v.wv.release()
	v.ctrl.release()
	v.cookies, v.wv, v.ctrl = nil, nil, nil
}
