//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/windows"

	"pdh/internal/schoner"
)

// Anzeige /s: ein Fenster je Bildschirm, die Folienschau des Profils in WebView2, Ende bei jeder Eingabe.

const (
	showClass      = "PDHBildschirmschoner"
	timerInput     = 1
	timerLimit     = 2
	timerQuit      = 3
	wmResult       = wmApp + 1
	inputEvery     = 100 // ms
	quitDelay      = 300 // ms: DeleteAllCookies vor dem Schließen Zeit geben (Fenster sind dann schon unsichtbar)
	hangAfter      = 2 * time.Second
	loginTimeout   = 30 * time.Second
	smallW, smallH = 640, 360
)

type screen struct {
	hwnd    uintptr
	mon     monitor
	content bool // zeigt Folien (sonst nur schwarz, ohne WebView2)
	view    *view
	slides  bool // view gehört zur Folien-Umgebung (sonst Ersatzseite ohne erreichbares Ziel)
	wvErr   bool // WebView2 ließ sich nicht anlegen
}

type shower struct {
	small     bool
	lang      string
	dataDir   string // Profil der Folien
	ersatzDir string // Profil der Ersatzseite vor der Anmeldung (Nachbar)
	screens   []*screen
	main      uintptr

	watch     *inputWatch
	heartbeat atomic.Int64 // letzter Takt der Eingabe-Prüfung im Fenster-Thread
	ended     bool

	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	queue  []func()

	gen   int // jede neue Lage verwirft ältere Zeitgeber
	env   connectEnv
	sess  session
	allow *allowList

	relogged  bool // nach einer 401 der Folienseite schon neu angemeldet (bis zum nächsten erfolgreichen Laden)
	relogging bool // neue Anmeldung nach 401 läuft

	updateStarted bool // Selbst-Update in diesem Lauf schon angestoßen
}

// updateDelay: Wartezeit nach dem Anzeigen der Folien, bevor das Selbst-Update im Hintergrund einsetzt bzw. lädt (die
// erste Folie lädt zuerst).
const updateDelay = 20 * time.Second

var sh *shower

// post führt fn im Fenster-Thread aus (aus jeder Goroutine).
func (s *shower) post(fn func()) {
	s.mu.Lock()
	s.queue = append(s.queue, fn)
	s.mu.Unlock()
	postMessage(s.main, wmResult, 0, 0)
}

func (s *shower) drain() {
	s.mu.Lock()
	q := s.queue
	s.queue = nil
	s.mu.Unlock()
	for _, fn := range q {
		if !s.ended {
			fn()
		}
	}
}

// after ruft fn nach d im Fenster-Thread, wenn sich die Lage bis dahin nicht geändert hat.
func (s *shower) after(d time.Duration, fn func()) {
	gen := s.gen
	time.AfterFunc(d, func() {
		s.post(func() {
			if gen == s.gen {
				fn()
			}
		})
	})
}

func showMain(small bool, limit time.Duration) int {
	// Kein Selbst-Update vor dem ersten Fenster: ein Bildschirmschoner, der sperren soll, wartet nicht auf eine
	// Prüfung. Eine bereitgelegte Datei setzt startUpdate nach der Anmeldung im Hintergrund ein.
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
		logf("COM: %v", err)
	}

	dir := configDir()
	cfg, secret, err := loadConfig(dir, systemProtector())
	if err != nil {
		logf("Einstellungen: %v", err)
	}
	pol := readPolicy()
	host, _ := os.Hostname()
	ctx, cancel := context.WithCancel(context.Background())
	s := &shower{small: small, lang: uiLang(), ctx: ctx, cancel: cancel}
	if dir != "" {
		s.dataDir = filepath.Join(dir, slidesFolder)
		s.ersatzDir = filepath.Join(dir, ersatzFolder) // Nachbar, nicht Unterordner (M10)
		// M2: vor dem Anlegen der Umgebung alles außer dem Zwischenspeicher löschen (auch nach hartem Ende). Der
		// Ordner des Einstellungsdialogs bleibt unberührt (er kann gerade offen sein).
		for _, d := range []string{s.dataDir, s.ersatzDir} {
			if err := cleanProfile(d); err != nil {
				logf("Profilordner nicht ganz bereinigt: %v", err)
			}
		}
	}
	s.env = connectEnv{
		cfg: cfg, secret: secret, pol: pol, name: host, osInfo: osInfo(), noSave: dir == "",
		save:    func(c config, sec string) error { return saveConfig(dir, c, sec, systemProtector()) },
		canSave: func() error { return checkSavable(dir, systemProtector()) },
		dial: func(server string) (connector, error) {
			c, err := newClient(server, laborBuild)
			if err != nil {
				return nil, err // kein typisiertes nil in der Schnittstelle
			}
			return c, nil
		},
	}
	sh = s

	if err := registerClass(showClass, windows.NewCallback(showProc)); err != nil {
		logf("Fensterklasse: %v", err)
		return 1
	}
	mainOnly := cfg.MainOnly || pol.MainOnly
	if err := s.createWindows(mainOnly); err != nil {
		logf("Fenster: %v", err)
		return 1
	}
	// Ansichten erst mit der ersten Lage (apply): die Folien-Umgebung braucht eigenen Server und erlaubte Quellen
	// für die Netzschranke, die erst die Anmeldung liefert.

	s.watch = newInputWatch(lastInput(), cursorPos())
	s.heartbeat.Store(time.Now().UnixNano())
	setTimer(s.main, timerInput, inputEvery)
	if limit > 0 {
		setTimer(s.main, timerLimit, uint32(limit/time.Millisecond))
	}
	go s.watchdog()
	s.connect()
	messageLoop()
	s.cancel()
	return 0
}

// createWindows legt die Fenster an: im Laborbau mit --fenster ein kleines Fenster mit Titel, sonst eines je
// Bildschirm (Hauptbildschirm zuerst), randlos und zuoberst.
func (s *shower) createWindows(mainOnly bool) error {
	title := "PDH"
	if s.small {
		hwnd, err := createWindow(0, showClass, title+" (Labor)", wsCaption|wsVisible|wsClipChildren,
			40, 40, smallW, smallH, 0)
		if err != nil {
			return err
		}
		s.screens = append(s.screens, &screen{hwnd: hwnd, content: true})
		s.main = hwnd
		return nil
	}
	mons := monitors()
	if len(mons) == 0 {
		return errors.New("kein Bildschirm gefunden")
	}
	for i, m := range mons {
		hwnd, err := createWindow(wsExTopmost|wsExToolWindow, showClass, title, wsPopup|wsVisible|wsClipChildren,
			m.r.Left, m.r.Top, m.r.w(), m.r.h(), 0)
		if err != nil {
			if i == 0 {
				return err
			}
			logf("Fenster für Bildschirm %d: %v", i+1, err)
			continue
		}
		s.screens = append(s.screens, &screen{hwnd: hwnd, mon: m, content: !mainOnly || i == 0})
	}
	s.main = s.screens[0].hwnd
	procSetForegroundWindow.Call(s.main)
	hideCursor()
	return nil
}

func (s *shower) screenOf(hwnd uintptr) *screen {
	for _, sc := range s.screens {
		if sc.hwnd == hwnd {
			return sc
		}
	}
	return nil
}

// connect koppelt bzw. meldet im Hintergrund an; das Ergebnis kommt im Fenster-Thread an.
func (s *shower) connect() {
	env := s.env
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, 2*loginTimeout)
		res := connect(ctx, env)
		cancel()
		s.post(func() { s.apply(res) })
	}()
}

// apply zeigt die neue Lage: Folien oder Ersatzseite.
func (s *shower) apply(res session) {
	s.gen++
	s.relogging = false
	if res.secret != "" {
		s.env.cfg, s.env.secret = res.cfg, res.secret
	}
	s.sess = res
	logf("Lage: %d", res.state)
	if discardOnState(res.state) {
		go discardOwnStaged() // gesperrt oder entfernt: eine bereitgelegte Datei nie mehr einsetzen
	}
	if res.state == stateShow {
		if s.showSlides() {
			s.after(renewDelay(res.login.RenewAfter), s.renew)
			s.startUpdate()
			return
		}
		res.state = stateNotPaired
		s.sess.state = res.state
	}
	html := fallbackHTML(res.state, s.lang)
	for _, sc := range s.screens {
		if v := s.viewFor(sc, false, nil); v != nil {
			v.showHTML(html)
		}
		invalidate(sc.hwnd)
	}
	if retryState(res.state) {
		s.after(retryEvery, s.connect)
	}
}

// viewFor liefert die Ansicht eines Bildschirms mit Inhalt. slides: Folien-Umgebung im Profilordner mit der
// Netzschranke aus a (eigener Server und erlaubte Quellen); sonst eine Umgebung für die Ersatzseite in einem
// eigenen Unterordner, deren Schranke kein Ziel kennt (vor der ersten Anmeldung). Eine Ersatz-Ansicht weicht beim
// ersten Folienwunsch; eine Folien-Ansicht zeigt danach auch die Ersatzseite.
func (s *shower) viewFor(sc *screen, slides bool, a *allowList) *view {
	if !sc.content {
		return nil
	}
	if sc.view != nil && (sc.slides || !slides) {
		return sc.view
	}
	if sc.view != nil {
		sc.view.close()
		sc.view = nil
	}
	dir := s.dataDir
	if !slides {
		a, dir = nil, s.ersatzDir
	}
	v, err := newView(sc.hwnd, dir, a, func(why string) { s.end(why) })
	if err != nil {
		logf("WebView2: %v", err)
		sc.wvErr = true
		invalidate(sc.hwnd)
		return nil
	}
	sc.wvErr = false
	v.onNav = s.navDone
	if slides {
		v.guard = true
		v.onGuardFail = func(why string) { s.post(func() { s.guardFailed(why) }) } // nach dem Ereignis, nicht darin
	}
	sc.view, sc.slides = v, slides
	return v
}

// guardFailed: die Selbstprüfung WebRTC ist auf einem Bildschirm gescheitert – alle Folien-Ansichten schließen und
// die Ersatzseite „Anzeige abgeschaltet“ zeigen (Umgebung ohne erreichbares Ziel), ohne neuen Versuch in diesem Lauf.
func (s *shower) guardFailed(why string) {
	if s.sess.state == stateGuard {
		return
	}
	logf("Anzeige abgeschaltet: %s", why)
	for _, sc := range s.screens {
		if sc.view != nil && sc.slides {
			sc.view.clearCookies()
			sc.view.close()
			sc.view, sc.slides = nil, false
		}
	}
	s.apply(session{state: stateGuard})
}

// buildAllow: Sperrliste aus Server und den freigegebenen Quellen; ist eine Quelle ungültig, nur der Server.
func buildAllow(server string, extra []string) (*allowList, error) {
	a, err := newAllowList(server, extra, laborBuild)
	if err == nil {
		return a, nil
	}
	logf("Freigegebene Quellen ungültig (%v), nur der PDH-Server", err)
	return newAllowList(server, nil, laborBuild)
}

func (s *shower) showSlides() bool {
	a, err := buildAllow(s.sess.server, s.sess.login.Allow)
	if err != nil {
		logf("Serveradresse: %v", err)
		return false
	}
	s.allow = a
	u := a.base.Scheme + "://" + a.base.Host + schoner.PathShow
	for _, sc := range s.screens {
		v := s.viewFor(sc, true, a)
		if v == nil {
			continue
		}
		v.setAllow(a)
		if err := v.setPass(a.base.Hostname(), s.sess.login.Pass); err != nil {
			logf("Ausweis: %v", err)
			v.fail("Ausweis nicht gesetzt")
			continue
		}
		v.navigate(u)
	}
	return true
}

// startUpdate läuft nach erfolgreicher Anmeldung einmal je Lauf im Hintergrund: zuerst setzt es eine früher
// bereitgelegte, geprüfte Programmdatei ein (wirksam ab dem nächsten Start), sonst prüft es, ob das gekoppelte PDH eine
// neuere, signierte Programmdatei anbietet, lädt sie (höchstens 32 MB, über den Ausweis dieser Anmeldung), prüft sie
// und legt sie bereit. Die Anzeige läuft dabei unverändert weiter, das Ergebnis steht nur im Protokoll. Endet die
// Anzeige, bricht das Laden ab.
func (s *shower) startUpdate() {
	if !shouldStartUpdate(s.sess.state, s.updateStarted) {
		return
	}
	s.updateStarted = true
	var offer *schoner.ProgramInfo
	if s.sess.login.Program != nil {
		o := *s.sess.login.Program
		offer = &o
	}
	c, _ := s.sess.conn.(*client)
	pass := s.sess.login.Pass
	go func() {
		select {
		case <-time.After(updateDelay):
		case <-s.ctx.Done():
			return
		}
		exe, err := os.Executable()
		if err != nil {
			return
		}
		applied, staged, err := updateRound(s.ctx, updateEnv{
			plan:   currentPlan(exe),
			own:    schoner.ProgramVersion,
			offer:  offer,
			signed: func(p string) error { _, err := signedBy(p); return err },
			fetch: func(ctx context.Context, dst io.Writer, max int64) error {
				if c == nil {
					return errors.New("keine Verbindung zum PDH")
				}
				return c.program(ctx, pass, dst, max)
			},
			verify: verifyCandidate,
		}, applyStaged)
		switch {
		case applied:
			logf("Update eingespielt – gilt ab dem nächsten Start")
		case err != nil:
			logf("Selbst-Update: %v", err)
		case staged:
			logf("Selbst-Update: Version %s geprüft und bereitgelegt – wird nach der nächsten Anmeldung eingesetzt", offer.Version)
		}
	}()
}

// discardOwnStaged verwirft am eigenen Platz eine bereitgelegte neue Programmdatei (gesperrtes Gerät).
func discardOwnStaged() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if target, ok := updateTarget(currentPlan(exe)); ok {
		if err := discardStaged(target); err != nil {
			logf("bereitgelegtes Update nicht verworfen: %v", err)
		}
	}
}

// renew holt vor Ablauf einen neuen Ausweis; die Seite läuft dabei weiter.
func (s *shower) renew() {
	conn, secret, gen := s.sess.conn, s.sess.secret, s.gen
	if conn == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, loginTimeout)
		lr, err := conn.login(ctx, secret, osInfo())
		cancel()
		s.post(func() {
			if gen == s.gen {
				s.renewed(lr, err)
			}
		})
	}()
}

func (s *shower) renewed(lr schoner.LoginResponse, err error) {
	switch {
	case err == nil:
		s.sess.login = lr
		a, aerr := buildAllow(s.sess.server, lr.Allow)
		if aerr != nil {
			s.apply(session{state: stateNotPaired})
			return
		}
		s.allow = a
		for _, sc := range s.screens {
			if sc.view == nil {
				continue
			}
			sc.view.setAllow(a)
			if perr := sc.view.setPass(a.base.Hostname(), lr.Pass); perr != nil {
				logf("Ausweis: %v", perr)
				sc.view.fail("Ausweis nicht gesetzt")
			}
		}
		logf("Ausweis erneuert")
		s.after(renewDelay(lr.RenewAfter), s.renew)
	case errors.Is(err, errOffline), errors.Is(err, errMirror):
		logf("Erneuern: %v – neuer Versuch in %s", err, retryEvery)
		s.after(retryEvery, s.renew)
	default:
		logf("Erneuern: %v", err)
		res := s.sess
		res.state = startState(true, err)
		s.apply(res)
	}
}

// navDone wertet das Laden der Folienseite aus (pageOutcome). Eine 401 der Seite heißt zuerst „Ausweis
// abgelaufen“: einmal neu anmelden (connect); ob das Gerät gesperrt ist, entscheidet allein diese Anmeldung.
func (s *shower) navDone(ok bool, webErr, status int, blocked bool) {
	if s.sess.state != stateShow || s.relogging {
		return
	}
	step, st := pageOutcome(ok, webErr, status, blocked, s.relogged)
	switch step {
	case pageKeep:
		if ok && status < 400 {
			s.relogged = false
		}
		return
	case pageRelogin:
		logf("Folienseite: Status %d – neue Anmeldung", status)
		s.relogged, s.relogging = true, true
		s.gen++ // Erneuern und Wiederholung der alten Lage verwerfen
		s.connect()
		return
	}
	logf("Folienseite: ok=%v Fehler %d Status %d gesperrt=%v", ok, webErr, status, blocked)
	res := s.sess
	res.state = st
	s.apply(res)
}

// end beendet die Anzeige genau einmal: Cookies löschen, Ansichten schließen, Fenster weg.
func (s *shower) end(why string) {
	if s.ended {
		return
	}
	s.ended = true
	logf("Ende: %s", why)
	s.cancel()
	for _, sc := range s.screens {
		procShowWindow.Call(sc.hwnd, 0) // SW_HIDE: der Arbeitsplatz ist sofort wieder zu sehen
	}
	for _, sc := range s.screens {
		if sc.view != nil {
			sc.view.clearCookies()
		}
	}
	// Sicherheitsnetz: hängt danach irgendetwas, endet der Prozess trotzdem.
	go func() {
		time.Sleep(3 * time.Second)
		logf("Ende erzwungen")
		os.Exit(0)
	}()
	setTimer(s.main, timerQuit, quitDelay)
}

func (s *shower) quit() {
	for _, sc := range s.screens {
		if sc.view != nil {
			sc.view.close()
		}
	}
	postQuit()
}

// watchdog: bleibt der Fenster-Thread hängen (z. B. in WebView2), beendet jede Eingabe den Prozess trotzdem.
func (s *shower) watchdog() {
	var w *inputWatch
	for {
		time.Sleep(200 * time.Millisecond)
		if time.Since(time.Unix(0, s.heartbeat.Load())) < hangAfter {
			w = nil
			continue
		}
		if w == nil {
			w = newInputWatch(lastInput(), cursorPos())
			logf("Fenster reagiert nicht – Eingaben werden direkt überwacht")
			continue
		}
		if end, why := w.step(lastInput(), cursorPos()); end {
			logf("Ende (Fenster hängt): %s", why)
			os.Exit(0)
		}
	}
}

func (s *shower) tick() {
	s.heartbeat.Store(time.Now().UnixNano())
	if end, why := s.watch.step(lastInput(), cursorPos()); end {
		s.end(why)
		return
	}
	now := time.Now()
	for _, sc := range s.screens {
		if sc.view != nil {
			sc.view.checkTimeout(now)
		}
	}
}

func showProc(hwnd uintptr, m uint32, wp, lp uintptr) (r uintptr) {
	defer func() {
		if p := recover(); p != nil {
			logf("Fehler im Fenster: %v", p)
			r = 0
		}
	}()
	s := sh
	if s == nil {
		return defWindowProc(hwnd, m, wp, lp)
	}
	switch m {
	case wmKeyDown, wmSysKeyDown, wmLButtonDown, wmRButtonDown, wmMButtonDown, wmXButtonDown, wmMouseWheel, wmMouseHWheel:
		s.end("Eingabe im Fenster")
		return 0
	case wmSetCursor:
		if !s.small {
			procSetCursor.Call(0)
			return 1
		}
	case wmSysCommand:
		if wp&0xFFF0 == scScreenSave {
			return 0 // kein zweiter Bildschirmschoner
		}
	case wmSize:
		if sc := s.screenOf(hwnd); sc != nil && sc.view != nil {
			sc.view.resize()
		}
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		sc := s.screenOf(hwnd)
		if sc != nil && sc.content && !s.ended && (sc.wvErr || (sc.view != nil && sc.view.failed)) {
			// N4: ohne Profilordner der eigentliche Zustand (z. B. „nicht gekoppelt“) statt „WebView2 fehlt“
			title, line := stateText(paintState(s.sess.state, s.dataDir == ""), s.lang)
			paintText(hwnd, title, line)
		} else {
			paintText(hwnd, "", "")
		}
		return 0
	case wmTimer:
		switch wp {
		case timerInput:
			s.tick()
		case timerLimit:
			killTimer(hwnd, timerLimit)
			s.end("Laborgrenze erreicht")
		case timerQuit:
			killTimer(hwnd, timerQuit)
			s.quit()
		}
		return 0
	case wmResult:
		s.drain()
		return 0
	case wmClose:
		s.end("Fenster geschlossen")
		return 0
	}
	return defWindowProc(hwnd, m, wp, lp)
}

// osInfo: Windows-Version für die Geräteliste im PDH (keine Benutzerdaten).
func osInfo() string {
	v := windows.RtlGetVersion()
	if v == nil {
		return "Windows"
	}
	return fmt.Sprintf("Windows %d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
}
