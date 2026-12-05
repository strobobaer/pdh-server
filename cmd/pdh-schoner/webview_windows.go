//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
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

// Zusätzliche Schalter für den Browser: SmartScreen fragt sonst Adressen bei Microsoft nach (Anfragen des
// Browserprozesses, die kein Filter der Seite sieht).
const browserArgs = "--disable-features=msSmartScreenProtection"

const (
	eNoInterface = 0x80004002
	ePointer     = 0x80004003

	webErrorCanceled = 14 // COREWEBVIEW2_WEB_ERROR_STATUS_OPERATION_CANCELED
	permissionDeny   = 2  // COREWEBVIEW2_PERMISSION_STATE_DENY
	sameSiteStrict   = 2  // COREWEBVIEW2_COOKIE_SAME_SITE_KIND_STRICT
	sourceKindsAll   = 0xFFFFFFFF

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
	wvReload                = 31
	wvAddWebMessage         = 34
	wvAddNewWindow          = 44
	wvAddResourceRequested  = 55
	wvAddResourceFilter     = 57
	wv2GetCookieManager     = 66  // ICoreWebView2_2
	wv4AddDownloadStarting  = 75  // ICoreWebView2_4
	wv22AddFilterWithKinds  = 123 // ICoreWebView2_22

	// ICoreWebView2Controller (…2 ab 26, …3 ab 28, …4 ab 36)
	ctlPutIsVisible     = 4
	ctlPutBounds        = 6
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
	ckPutIsHTTPOnly    = 11
	ckPutSameSite      = 13
	ckPutIsSecure      = 15
	argsGetURI         = 3 // NavigationStarting, NewWindowRequested, WebResourceRequest: get_Uri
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
)

// mustGUID liest eine feste Kennung; eine unlesbare ergibt die Null-Kennung (jede Abfrage damit scheitert sauber).
func mustGUID(s string) windows.GUID {
	g, _ := windows.GUIDFromString(s)
	return g
}

// comObj ist ein COM-Schnittstellenzeiger: das erste Wort zeigt auf die Methodentabelle.
type comObj struct{ vtbl *[256]uintptr }

// call ruft die Methode mit der Nummer slot.
//
//go:uintptrescapes
func (o *comObj) call(slot int, args ...uintptr) uintptr {
	a := make([]uintptr, 0, len(args)+1)
	a = append(a, uintptr(unsafe.Pointer(o)))
	a = append(a, args...)
	r, _, _ := syscall.SyscallN(o.vtbl[slot], a...)
	return r
}

func (o *comObj) addRef() {
	if o != nil {
		o.call(1)
	}
}

func (o *comObj) release() {
	if o != nil {
		o.call(2)
	}
}

// query fragt eine weitere Schnittstelle ab (nil, wenn das Objekt sie nicht hat).
func (o *comObj) query(iid *windows.GUID) *comObj {
	var out *comObj
	if o == nil || hresult(o.call(0, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))) != nil {
		return nil
	}
	return out
}

// hresult: negative Werte sind Fehler.
func hresult(r uintptr) error {
	if int32(uint32(r)) < 0 {
		return fmt.Errorf("HRESULT 0x%08X", uint32(r))
	}
	return nil
}

func boolArg(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

// getString liest eine Text-Eigenschaft (LPWSTR, vom Aufgerufenen angelegt) und gibt den Speicher frei.
func (o *comObj) getString(slot int) (string, error) {
	var p *uint16
	if err := hresult(o.call(slot, uintptr(unsafe.Pointer(&p)))); err != nil {
		return "", err
	}
	if p == nil {
		return "", nil
	}
	s := windows.UTF16PtrToString(p)
	windows.CoTaskMemFree(unsafe.Pointer(p))
	return s, nil
}

func (o *comObj) getInt(slot int) (int32, error) {
	var v int32
	err := hresult(o.call(slot, uintptr(unsafe.Pointer(&v))))
	return v, err
}

// putBool setzt eine BOOL-Eigenschaft (als Wert, nicht als Zeiger) und prüft sie über die Lese-Methode davor.
func (o *comObj) putBool(slot int, v bool) error {
	if err := hresult(o.call(slot, boolArg(v))); err != nil {
		return err
	}
	got, err := o.getInt(slot - 1)
	if err != nil {
		return err
	}
	if (got != 0) != v {
		return fmt.Errorf("Einstellung %d nicht übernommen", slot)
	}
	return nil
}

// callStrings ruft eine Methode mit Text-Argumenten (vorn) und weiteren Werten.
func (o *comObj) callStrings(slot int, strs []string, rest ...uintptr) error {
	args := make([]uintptr, 0, len(strs)+len(rest))
	keep := make([]*uint16, 0, len(strs))
	for _, s := range strs {
		p, err := windows.UTF16PtrFromString(s)
		if err != nil {
			return err
		}
		keep = append(keep, p)
		args = append(args, uintptr(unsafe.Pointer(p)))
	}
	args = append(args, rest...)
	err := hresult(o.call(slot, args...))
	runtime.KeepAlive(keep)
	return err
}

// comHandler ist ein Ereignis- oder Rückmelde-Objekt für WebView2 (IUnknown + Invoke mit zwei Argumenten).
// a ist bei Ereignissen der Absender, bei Rückmeldungen das HRESULT; b das Argument- bzw. Ergebnisobjekt.
type comHandler struct {
	vtbl *handlerVtbl
	fn   func(a uintptr, b *comObj) uintptr
}

type handlerVtbl struct{ qi, addRef, release, invoke uintptr }

var (
	handlerTable = &handlerVtbl{
		qi:      windows.NewCallback(handlerQI),
		addRef:  windows.NewCallback(func(*comHandler) uintptr { return 1 }),
		release: windows.NewCallback(func(*comHandler) uintptr { return 1 }),
		invoke:  windows.NewCallback(handlerInvoke),
	}
	// keepHandlers hält die Objekte am Leben: WebView2 kennt nur ihre Adresse.
	keepHandlers []*comHandler
)

func handlerQI(this *comHandler, riid *windows.GUID, ppv **comHandler) uintptr {
	if ppv == nil {
		return ePointer
	}
	if riid != nil && *riid == iidIUnknown {
		*ppv = this
		return 0
	}
	*ppv = nil
	return eNoInterface
}

// handlerInvoke fängt jede Panik ab: ein Fehler in einem Ereignis darf das Programm nicht beenden.
func handlerInvoke(this *comHandler, a uintptr, b *comObj) (r uintptr) {
	defer func() {
		if p := recover(); p != nil {
			logf("Fehler in einem WebView2-Ereignis: %v", p)
			r = 0
		}
	}()
	return this.fn(a, b)
}

func newHandler(fn func(a uintptr, b *comObj) uintptr) *comHandler {
	h := &comHandler{vtbl: handlerTable, fn: fn}
	keepHandlers = append(keepHandlers, h)
	return h
}

func (h *comHandler) ptr() uintptr { return uintptr(unsafe.Pointer(h)) }

// wvEnv ist die gemeinsame WebView2-Umgebung aller Fenster (ein Profilordner, ein Browserprozess).
var wvEnv struct {
	started bool
	dir     string
	env     *comObj
	failed  bool
	waiting []*view
}

type envDone struct{}

// EnvironmentCompleted wird vom Lader gerufen (auch bei Fehlern, dann ohne Umgebung).
func (envDone) EnvironmentCompleted(code webviewloader.HRESULT, env *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	waiting := wvEnv.waiting
	wvEnv.waiting = nil
	if code < 0 || env == nil {
		wvEnv.failed = true
		logf("WebView2-Umgebung nicht angelegt: HRESULT 0x%08X", uint32(code))
		for _, v := range waiting {
			v.fail("WebView2-Umgebung nicht angelegt")
		}
		return 0
	}
	e := (*comObj)(unsafe.Pointer(env))
	e.addRef() // der Lader gibt seine Referenz nach diesem Aufruf frei
	wvEnv.env = e
	for _, v := range waiting {
		v.createController()
	}
	return 0
}

// ensureEnv legt die Umgebung einmal an. Fehlt die WebView2-Laufzeit, meldet sie errNoWebView.
func ensureEnv(dataDir string) error {
	if wvEnv.started {
		if wvEnv.failed {
			return errNoWebView
		}
		if !strings.EqualFold(wvEnv.dir, dataDir) {
			return errors.New("anderer Profilordner")
		}
		return nil
	}
	wvEnv.started, wvEnv.dir = true, dataDir
	ver, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
	if err != nil || ver == "" {
		wvEnv.failed = true
		return errNoWebView
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		wvEnv.failed = true
		return fmt.Errorf("%w: Profilordner: %v", errNoWebView, err)
	}
	if err := webviewloader.CreateCoreWebView2EnvironmentWithOptions(envDone{},
		webviewloader.WithUserDataFolder(dataDir),
		webviewloader.WithAdditionalBrowserArguments(browserArgs)); err != nil {
		wvEnv.failed = true
		return fmt.Errorf("%w: %v", errNoWebView, err)
	}
	logf("WebView2 %s", ver)
	return nil
}

// view ist eine WebView2-Ansicht in einem Fenster.
type view struct {
	hwnd    uintptr
	allow   *allowList
	onEnd   func(string)
	onNav   func(ok bool, webErr, status int) // Ergebnis der Navigationen zur Folienseite (optional)
	started time.Time

	ctrl    *comObj // ICoreWebView2Controller
	wv      *comObj // ICoreWebView2
	cookies *comObj // ICoreWebView2CookieManager
	ready   bool
	failed  bool
	closed  bool

	expectHTML bool   // nächste Navigation der Hauptseite ist die eigene Ersatzseite
	showing    string // "url" oder "html"
	navID      uint64 // letzte erlaubte Navigation der Hauptseite
	reloads    int

	// bis die Ansicht bereit ist
	passHost, pass string
	pendKind       string // "url" | "html"
	pendText       string
}

// newView legt die Ansicht im Fenster an (asynchron; Navigationen davor werden gemerkt). DevTools, Kontextmenü,
// Zoom, Browser-Tasten und Statusleiste sind aus; jede Anfrage außerhalb der Sperrliste bekommt 403.
func newView(hwnd uintptr, dataDir string, allow *allowList, onEnd func(string)) (*view, error) {
	if dataDir == "" {
		return nil, errNoWebView
	}
	if err := ensureEnv(dataDir); err != nil {
		return nil, err
	}
	v := &view{hwnd: hwnd, allow: allow, onEnd: onEnd, started: time.Now()}
	if wvEnv.env != nil {
		v.createController()
	} else {
		wvEnv.waiting = append(wvEnv.waiting, v)
	}
	return v, nil
}

func (v *view) createController() {
	h := newHandler(func(code uintptr, ctrl *comObj) uintptr {
		v.controllerDone(int32(uint32(code)), ctrl)
		return 0
	})
	if err := hresult(wvEnv.env.call(envCreateController, v.hwnd, h.ptr())); err != nil {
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

// setup schaltet alles ab, was ein Bildschirmschoner nicht braucht, und hängt Filter und Ereignisse an. Schlägt
// ein sicherheitsrelevanter Schritt fehl, wird die Ansicht nie benutzt.
func (v *view) setup() error {
	var s *comObj
	if err := hresult(v.wv.call(wvGetSettings, uintptr(unsafe.Pointer(&s)))); err != nil || s == nil {
		return errors.New("Einstellungen von WebView2 nicht lesbar")
	}
	defer s.release()
	for _, st := range []struct {
		slot int
		val  bool
		name string
	}{
		{4, true, "Skripte"}, {6, true, "Nachrichten"}, {8, false, "Skript-Dialoge"}, {10, false, "Statusleiste"},
		{12, false, "DevTools"}, {14, false, "Kontextmenü"}, {16, false, "Host-Objekte"}, {18, false, "Zoom"},
		{20, false, "eingebaute Fehlerseite"},
	} {
		if err := s.putBool(st.slot, st.val); err != nil {
			return fmt.Errorf("Einstellung %s: %v", st.name, err)
		}
	}
	// neuere Einstellungen (ältere Laufzeiten haben sie nicht)
	optional := []struct {
		iid  *windows.GUID
		slot int
		name string
	}{
		{&iidSettings3, 24, "Browser-Tasten"}, {&iidSettings4, 26, "Kennwörter merken"}, {&iidSettings4, 28, "Autofill"},
		{&iidSettings5, 30, "Zoom mit zwei Fingern"}, {&iidSettings6, 32, "Wischen zum Navigieren"},
	}
	for _, o := range optional {
		sx := s.query(o.iid)
		if sx == nil {
			logf("WebView2 ohne Einstellung %s", o.name)
			continue
		}
		if err := sx.putBool(o.slot, false); err != nil {
			sx.release()
			if o.slot == 24 {
				return fmt.Errorf("Browser-Tasten nicht abschaltbar: %v", err)
			}
			logf("Einstellung %s: %v", o.name, err)
			continue
		}
		sx.release()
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
		logf("WebView2 älter als Filter für alle Quellen: Rahmen in eigenen Prozessen und Worker sind nicht gefiltert")
		if err := v.wv.callStrings(wvAddResourceFilter, []string{"*"}, 0); err != nil {
			return fmt.Errorf("Filter nicht gesetzt: %v", err)
		}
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
		w4.release()
	} else {
		logf("WebView2 ohne Ereignis Herunterladen (Downloads außerhalb der Sperrliste bekommen trotzdem 403)")
	}
	noop := newHandler(func(uintptr, *comObj) uintptr { return 0 })
	if err := v.wv.callStrings(wvAddScriptOnCreated, []string{wakeScript}, noop.ptr()); err != nil {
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
	// CreateWebResourceResponse(content, status, reason, headers, out): leerer Inhalt, 403.
	var resp *comObj
	reason, _ := windows.UTF16PtrFromString("Forbidden")
	headers, _ := windows.UTF16PtrFromString("")
	if wvEnv.env == nil || hresult(wvEnv.env.call(envCreateResponse, 0, 403, uintptr(unsafe.Pointer(reason)),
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
	logf("Navigation gesperrt: %s", logURL(uri))
}

func (v *view) onNewWindow(args *comObj) {
	uri, _ := args.getString(argsGetURI)
	args.call(newWinPutHandled, 1) // behandelt, ohne neues Fenster: es entsteht keins
	logf("neues Fenster verhindert: %s", logURL(uri))
}

func (v *view) onMessage(args *comObj) {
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
	if v.showing != "url" || hresult(args.call(doneGetNavID, uintptr(unsafe.Pointer(&id)))) != nil || id != v.navID {
		return
	}
	logf("Folienseite geladen: ok=%v Status %d", ok != 0, status)
	if v.onNav != nil {
		v.onNav(ok != 0, int(webErr), int(status))
	}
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
}

func (v *view) resize() {
	if v.ctrl == nil || v.failed || v.closed {
		return
	}
	r := clientRect(v.hwnd)
	// RECT als Wert: unter amd64 als Zeiger übergeben, unter arm64 in zwei Registern, unter 386 als vier Werte.
	switch runtime.GOARCH {
	case "arm64":
		v.ctrl.call(ctlPutBounds, uintptr(uint64(uint32(r.Left))|uint64(uint32(r.Top))<<32),
			uintptr(uint64(uint32(r.Right))|uint64(uint32(r.Bottom))<<32))
	case "386":
		v.ctrl.call(ctlPutBounds, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom))
	default:
		v.ctrl.call(ctlPutBounds, uintptr(unsafe.Pointer(&r)))
	}
}

func (v *view) setAllow(a *allowList) { v.allow = a }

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
	v.showing, v.expectHTML, v.reloads = "url", false, 0
	if err := v.wv.callStrings(wvNavigate, []string{u}); err != nil {
		logf("Navigation: %v", err)
		if v.onNav != nil {
			v.onNav(false, 0, 0)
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
	if err := v.wv.callStrings(wvNavigateToString, []string{h}); err != nil {
		v.expectHTML = false
		logf("Ersatzseite: %v", err)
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
	if v.ctrl != nil && !v.failed {
		v.ctrl.call(ctlClose)
	}
	v.cookies.release()
	v.wv.release()
	v.ctrl.release()
	v.cookies, v.wv, v.ctrl = nil, nil, nil
}
