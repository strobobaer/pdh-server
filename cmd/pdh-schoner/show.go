package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"html"
	"log"
	"net/url"
	"os"
	"strings"
	"time"

	"pdh/internal/schoner"
)

// Plattformunabhängiger Teil der Anzeige (/s): Zustände, Ersatzseite, Eingabe-Erkennung, Prüfung der
// Navigationen und der Ablauf von Kopplung und Anmeldung. Fenster und WebView2 stehen in *_windows.go.

// screenState ist das, was der Schoner gerade zeigt.
type screenState int

const (
	stateShow       screenState = iota // Folienschau des PDH
	stateNotPaired                     // nicht gekoppelt
	stateOffline                       // PDH nicht erreichbar (neuer Versuch in 60 s)
	stateOutside                       // außerhalb des Firmennetzes
	stateRevoked                       // Gerät gesperrt oder entfernt
	stateDisabled                      // Bildschirmschoner im PDH ausgeschaltet
	stateNoWebView                     // WebView2 fehlt oder reagiert nicht
	stateLocked                        // von der IT gesperrt: kein neuer Versuch, keine neue Kopplung
	stateSaveFailed                    // Kopplung nicht speicherbar: nicht bei jedem Start neu koppeln
	stateGuard                         // Selbstprüfung WebRTC gescheitert: Folien abgeschaltet, kein neuer Versuch
)

// retryAfter ist die Wartezeit bis zum neuen Versuch (offline, außerhalb, ausgeschaltet).
const retryAfter = 60 * time.Second

// retryEvery ist die tatsächlich verwendete Wartezeit: retryAfter, nur im Laborbau mit "--wiederholung" kürzer
// (Probe des Wechsels Ersatzseite → Folien innerhalb der 5-s-Grenze).
var retryEvery = retryAfter

// startState ordnet das Ergebnis von Kopplung und Anmeldung einem Zustand zu. Ohne Geheimnis ist der PC
// nicht gekoppelt, es sei denn, das PDH war gar nicht erreichbar.
func startState(hasSecret bool, err error) screenState {
	switch {
	case err == nil && hasSecret:
		return stateShow
	case err == nil:
		return stateNotPaired
	case errors.Is(err, errLocked):
		return stateLocked
	case errors.Is(err, errSaveFailed):
		return stateSaveFailed
	case errors.Is(err, errRevoked):
		return stateRevoked
	case errors.Is(err, errOutside):
		return stateOutside
	case errors.Is(err, errDisabled):
		return stateDisabled
	case errors.Is(err, errCode), errors.Is(err, errFull):
		return stateNotPaired
	}
	// errOffline, errMirror und alles Unerwartete (kaputte Antwort, Weiterleitung, Fehlercode): neuer Versuch
	return stateOffline
}

// retryState: Zustände, aus denen das Programm nach retryAfter selbst neu versucht.
func retryState(s screenState) bool {
	return s == stateOffline || s == stateOutside || s == stateDisabled
}

//go:embed pages/ersatz.html
var ersatzPage string

// stateText liefert Überschrift und Zeile für Ersatzseite und GDI-Text.
func stateText(s screenState, lang string) (title, line string) {
	en := lang != "de"
	pick := func(de1, de2, en1, en2 string) (string, string) {
		if en {
			return en1, en2
		}
		return de1, de2
	}
	switch s {
	case stateNotPaired:
		return pick("Bildschirmschoner nicht gekoppelt", "In den Einstellungen des Bildschirmschoners mit einem Verteilcode koppeln.",
			"Screen saver not paired", "Pair it with a distribution code in the screen saver settings.")
	case stateOffline:
		return pick("PDH nicht erreichbar", "Neuer Versuch in 60 s",
			"PDH not reachable", "Retrying in 60 s")
	case stateOutside:
		return pick("Nur im Firmennetz oder Tailnet", "Das PDH zeigt seine Folien nur im Firmennetz oder im Tailnet. Neuer Versuch in 60 s",
			"Company network or tailnet only", "PDH shows its slides only inside the company network or the tailnet. Retrying in 60 s")
	case stateRevoked:
		return pick("Gerät nicht mehr gekoppelt", "Mit neuem Verteilcode in den Einstellungen wieder koppeln.",
			"Device no longer paired", "Pair it again with a new distribution code in the settings.")
	case stateDisabled:
		return pick("Bildschirmschoner im PDH ausgeschaltet", "Neuer Versuch in 60 s",
			"Screen saver switched off in PDH", "Retrying in 60 s")
	case stateNoWebView:
		return pick("WebView2 fehlt", "WebView2 fehlt oder reagiert nicht. Die IT kann die WebView2-Laufzeit von Microsoft installieren.",
			"WebView2 missing", "WebView2 is missing or not responding. IT can install the Microsoft WebView2 runtime.")
	case stateLocked:
		return pick("Dieses Gerät wurde gesperrt", "Bitte an die IT wenden.",
			"This device has been blocked", "Please contact IT.")
	case stateSaveFailed:
		return pick("Kopplung konnte nicht gespeichert werden", "Die Einstellungen dieses Benutzers sind nicht beschreibbar. Bitte an die IT wenden.",
			"Pairing could not be saved", "The settings of this user cannot be written. Please contact IT.")
	case stateGuard:
		return pick("Anzeige abgeschaltet", "Der Schutz der Folienseite (WebRTC aus) greift nicht. Bitte an die IT wenden.",
			"Display switched off", "The protection of the slide page (WebRTC off) is not in effect. Please contact IT.")
	}
	return "", ""
}

// paintState: welcher Text im Fenster steht (GDI), wenn ein Bildschirm keine funktionierende Ansicht hat. Ohne
// Profilordner (kein Benutzerordner) liegt das nicht an WebView2: dann der eigentliche Zustand (N4); eine
// abgeschaltete Anzeige (Selbstprüfung) nennt immer diesen Grund; sonst „WebView2 fehlt“.
func paintState(st screenState, noProfile bool) screenState {
	switch {
	case st == stateGuard:
		return stateGuard
	case noProfile && st != stateShow:
		return st
	}
	return stateNoWebView
}

// fallbackHTML ist die eingebaute Ersatzseite (Uhr, Logo, Text). Sie lädt nichts von außen (eigene
// Content-Security-Policy "default-src 'none'"); die Uhr läuft im Skript der Seite ohne Netz.
func fallbackHTML(s screenState, lang string) string {
	if lang != "de" {
		lang = "en" // nur bekannte Kennungen gelangen in die Seite
	}
	title, line := stateText(s, lang)
	return strings.NewReplacer(
		"{{LANG}}", lang,
		"{{TITLE}}", html.EscapeString(title),
		"{{TEXT}}", html.EscapeString(line),
	).Replace(ersatzPage)
}

// langFromLangID: Deutsch, wenn die Windows-Anzeigesprache Deutsch ist (primäre Sprache 0x07), sonst Englisch.
func langFromLangID(id uint16) string {
	if id&0x3FF == 0x07 {
		return "de"
	}
	return "en"
}

// point ist eine Bildschirmposition in Pixeln.
type point struct{ X, Y int32 }

// moveLimit: Bewegung des Zeigers (Summe der Abstände in x und y) ab der der Schoner endet.
const moveLimit = 10

// inputWatch erkennt Eingaben aus dem Zeitpunkt der letzten Eingabe (GetLastInputInfo) und der Zeigerposition.
type inputWatch struct {
	lastTick    uint32
	start, last point
}

func newInputWatch(tick uint32, p point) *inputWatch {
	return &inputWatch{lastTick: tick, start: p, last: p}
}

func absDiff(a, b int32) int64 {
	d := int64(a) - int64(b)
	if d < 0 {
		return -d
	}
	return d
}

// step prüft eine Messung (alle 100 ms). Ende bei Bewegung um mehr als 10 px gegenüber dem Start oder wenn
// sich der Eingabe-Zeitpunkt ändert, ohne dass sich der Zeiger bewegt hat (Taste, Klick, Rad). Kleines
// Zittern der Maus (Zeitpunkt neu, Zeiger kaum bewegt) beendet nicht.
func (w *inputWatch) step(tick uint32, p point) (end bool, why string) {
	if absDiff(p.X, w.start.X)+absDiff(p.Y, w.start.Y) > moveLimit {
		return true, "Mausbewegung"
	}
	if tick != w.lastTick {
		if p == w.last {
			return true, "Taste, Klick oder Rad"
		}
		w.lastTick, w.last = tick, p
	}
	return false, ""
}

// wakeScript läuft in jeder Seite und jedem Rahmen vor deren eigenen Skripten (Einfangphase): jede Eingabe
// meldet "ende" an das Programm; neue Fenster gibt es nicht.
//
// Zweite, umgehbare Schicht der Netzschranke (die erste sind die Browser-Schalter, browserArgs): WebSocket nur zum
// eigenen Host der Seite bzw. des Rahmens, kein WebRTC und kein WebTransport. WebRTC hängt allein an dieser Schicht
// (der Browser-Schalter wirkt in WebView2 nicht) – deshalb prüft rtcGuardScript nach jedem Laden, ob sie greift.
const wakeScript = `(function () {
` + netLockJS + wakeJS + `})();`

// netLockJS sperrt im Dokument WebSocket zu fremden Hosts, WebRTC und WebTransport und lässt keine neuen Fenster zu.
// N1: auch WebSocket.prototype.constructor zeigt auf die gesicherte Fassung, und window.WebSocket lässt sich weder
// überschreiben noch löschen.
const netLockJS = `  try { window.open = function () { return null; }; } catch (e) {}
  try {
    var NativeWS = window.WebSocket;
    if (NativeWS) {
      var eigen = function (u) {
        try { return new URL(String(u), location.href).host === location.host && location.host !== ""; } catch (e) { return false; }
      };
      var Gesichert = function (u, p) {
        if (!eigen(u)) { throw new DOMException("Ziel gesperrt", "SecurityError"); }
        return p === undefined ? new NativeWS(u) : new NativeWS(u, p);
      };
      Gesichert.prototype = NativeWS.prototype;
      Gesichert.CONNECTING = 0; Gesichert.OPEN = 1; Gesichert.CLOSING = 2; Gesichert.CLOSED = 3;
      try { Object.defineProperty(NativeWS.prototype, "constructor", { value: Gesichert, configurable: false, writable: false }); } catch (e) {}
      try { Object.defineProperty(window, "WebSocket", { value: Gesichert, configurable: false, writable: false }); } catch (e) { window.WebSocket = Gesichert; }
    }
    ["RTCPeerConnection", "webkitRTCPeerConnection", "RTCDataChannel", "WebTransport"].forEach(function (n) {
      try { Object.defineProperty(window, n, { value: undefined, configurable: false, writable: false }); } catch (e) {}
    });
  } catch (e) {}
`

// wakeJS: jede Eingabe meldet "ende" an das Programm (nur in der Anzeige, nicht im Einstellungsdialog).
const wakeJS = `  var gesendet = false;
  function ende() {
    if (gesendet) { return; }
    gesendet = true;
    try { window.chrome.webview.postMessage("ende"); } catch (e) {}
  }
  ["keydown", "pointerdown", "mousedown", "wheel", "touchstart"].forEach(function (t) {
    window.addEventListener(t, ende, true);
  });
  window.addEventListener("contextmenu", function (e) { e.preventDefault(); ende(); }, true);
  var sx = null, sy = null;
  window.addEventListener("mousemove", function (e) {
    if (sx === null) { sx = e.screenX; sy = e.screenY; return; }
    if (Math.abs(e.screenX - sx) + Math.abs(e.screenY - sy) > 10) { ende(); }
  }, true);
`

// rtcGuardScript ist die Selbstprüfung nach jedem Laden der Folienseite (ExecuteScript im Hauptrahmen): WebRTC muss
// in der Seite und in einem frisch eingefügten Rahmen fehlen. Ergebnis: Liste aus vier typeof-Werten.
const rtcGuardScript = `(function () {
  var r = [typeof RTCPeerConnection, typeof webkitRTCPeerConnection];
  try {
    var f = document.createElement("iframe");
    f.style.display = "none";
    (document.body || document.documentElement).appendChild(f);
    var w = f.contentWindow;
    r.push(w ? typeof w.RTCPeerConnection : "fehlt", w ? typeof w.webkitRTCPeerConnection : "fehlt");
    f.parentNode.removeChild(f);
  } catch (e) {
    r.push("fehler", "fehler");
  }
  return r;
})();`

// rtcGuardOK wertet das Ergebnis von rtcGuardScript aus (JSON, wie ExecuteScript es liefert): nur genau viermal
// "undefined" besteht; alles andere – auch ein leeres oder unlesbares Ergebnis – sperrt.
func rtcGuardOK(resultJSON string) bool { return allUndefined(resultJSON, 4) }

// rtcFrameGuardScript ist die Selbstprüfung in einem Rahmen (ICoreWebView2Frame2.ExecuteScript, auch Rahmen anderer
// Herkunft), nach jeder seiner Navigationen (M1: Folienwechsel per iframe.src). Es liest nur und legt nichts an.
const rtcFrameGuardScript = `(function () {
  return [typeof window.RTCPeerConnection, typeof window.webkitRTCPeerConnection, typeof window.RTCDataChannel, typeof window.WebTransport];
})();`

// rtcFrameGuardOK wertet rtcFrameGuardScript aus: nur genau viermal "undefined" besteht.
func rtcFrameGuardOK(resultJSON string) bool { return allUndefined(resultJSON, 4) }

// allUndefined: das JSON-Ergebnis ist eine Liste aus genau n-mal "undefined".
func allUndefined(resultJSON string, n int) bool {
	var r []string
	if err := json.Unmarshal([]byte(resultJSON), &r); err != nil || len(r) != n {
		return false
	}
	for _, v := range r {
		if v != "undefined" {
			return false
		}
	}
	return true
}

// navAllowed prüft eine Navigation (Hauptseite oder Rahmen). Erlaubt sind die leere Seite, im Rahmen "about:srcdoc"
// und die Adressen der Sperrliste; in der Hauptseite die eigene Ersatzseite, wenn das Programm sie gerade selbst
// per NavigateToString öffnet (expectHTML), und sonst nur /schoner… des eigenen Servers – Fremdquellen erscheinen
// nur im Rahmen. Alles andere (data:, blob:, javascript:, file:, mailto: …) nie.
func navAllowed(a *allowList, uri string, frame, expectHTML bool) bool {
	switch {
	case uri == "about:blank":
		return true
	case frame && uri == "about:srcdoc":
		return true
	case !frame && expectHTML && strings.HasPrefix(uri, "data:text/html"):
		return true
	case !frame:
		return mainPageAllowed(a, uri)
	}
	return resourceAllowed(a, uri)
}

// mainPageAllowed: die Hauptseite darf nur /schoner bzw. /schoner/… des eigenen Servers zeigen.
func mainPageAllowed(a *allowList, uri string) bool {
	if !resourceAllowed(a, uri) {
		return false
	}
	u, err := url.Parse(uri)
	if err != nil || !sameOrigin(u, a.base) {
		return false
	}
	p := u.EscapedPath()
	return p == "/schoner" || strings.HasPrefix(p, "/schoner/")
}

// webErrCanceled: COREWEBVIEW2_WEB_ERROR_STATUS_OPERATION_CANCELED (Navigation abgebrochen).
const webErrCanceled = 14

// pageStep ist der nächste Schritt nach dem Laden der Folienseite.
type pageStep int

const (
	pageKeep     pageStep = iota // nichts tun (geladen oder durch eine neuere Navigation ersetzt)
	pageRelogin                  // einmal neu anmelden (Ausweis abgelaufen?) und neu laden
	pageFallback                 // Ersatzseite mit dem genannten Zustand
)

// pageOutcome ordnet das Ergebnis einer Navigation der Folienseite einem Schritt zu. blocked: der eigene Filter hat
// diese Navigation (z. B. eine Weiterleitung auf einen gesperrten Weg) abgebrochen, bevor eine Seite stand.
// retried: seit dem letzten erfolgreichen Laden wurde schon einmal neu angemeldet – dann keine zweite Anmeldung,
// sondern Ersatzseite mit Wiederholung nach retryAfter (keine Schleife). "Gerät nicht mehr gekoppelt" entscheidet
// allein die Anmeldung (startState), nie eine 401 der Seite.
func pageOutcome(ok bool, webErr, status int, blocked, retried bool) (pageStep, screenState) {
	switch {
	case blocked:
		return pageFallback, stateOffline
	case status == 401 && !retried:
		return pageRelogin, stateShow
	case status == 401:
		return pageFallback, stateOffline
	case status == 403:
		return pageFallback, stateOutside
	case status == 409:
		return pageFallback, stateDisabled
	case !ok && webErr == webErrCanceled:
		return pageKeep, stateShow
	case !ok || status >= 400:
		return pageFallback, stateOffline
	}
	return pageKeep, stateShow
}

// resourceAllowed prüft eine Anfrage an das Netz (jede Ressource, auch Navigationen): nur die Sperrliste.
func resourceAllowed(a *allowList, uri string) bool {
	return a != nil && a.base != nil && a.allowed(uri)
}

// logURL kürzt eine Adresse für das Protokoll auf Schema, Host und Pfad (ohne Anfrageteil und Zugangsdaten).
func logURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return "(nicht lesbar)"
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "ws", "wss":
		return u.Scheme + "://" + u.Host + u.EscapedPath()
	}
	return u.Scheme + ":…"
}

// renewDelay: Zeit bis zur Erneuerung des Ausweises (Vorgabe des PDH, zwischen 1 min und 1 h; ohne Angabe 30 min).
func renewDelay(sec int) time.Duration {
	switch {
	case sec <= 0:
		return 30 * time.Minute
	case sec < 60:
		return time.Minute
	case sec > 3600:
		return time.Hour
	}
	return time.Duration(sec) * time.Second
}

// logger schreibt das Protokoll nach stderr (nie in eine Datei: keine Daten auf der Platte). Nie Geheimnis oder Ausweis.
var logger = log.New(os.Stderr, "pdh-schoner: ", log.LstdFlags)

func logf(format string, args ...any) { logger.Printf(format, args...) }

// connector ist der Teil des Clients, den die Anzeige braucht (in Tests ersetzbar).
type connector interface {
	pair(ctx context.Context, code, name, osInfo, prevID, prevSecret string) (schoner.PairResponse, error)
	login(ctx context.Context, secret, osInfo string) (schoner.LoginResponse, error)
}

// connectEnv ist alles, was connect braucht.
type connectEnv struct {
	cfg    config
	secret string
	pol    policy
	name   string // Computername (für neue Kopplungen, wenn die Einstellungen keinen Namen haben)
	osInfo string
	noSave bool                                // kein Ordner für Einstellungen: nie koppeln
	save   func(c config, secret string) error // speichert Einstellungen und Geheimnis
	dial   func(server string) (connector, error)
	// canSave prüft vor einer Kopplung, ob sie sich speichern ließe (nil: keine Vorprüfung)
	canSave func() error
}

// session ist das Ergebnis von connect.
type session struct {
	state  screenState
	server string
	cfg    config
	secret string
	login  schoner.LoginResponse
	conn   connector
}

// sameServer vergleicht zwei Serveradressen nach Ursprung (Schema, Host, Port ohne Standardport).
func sameServer(a, b string) bool {
	ua, err1 := url.Parse(strings.TrimSpace(a))
	ub, err2 := url.Parse(strings.TrimSpace(b))
	return err1 == nil && err2 == nil && ua.Host != "" && sameOrigin(ua, ub)
}

// connect koppelt bei Bedarf und meldet an:
//   - ohne Geheimnis, aber mit Server und Verteilcode aus der Gruppenrichtlinie: koppeln (Name = Computername),
//     speichern, dann anmelden;
//   - meldet die Anmeldung "gesperrt" und nennt die Richtlinie einen Verteilcode (für denselben Server): einmal neu
//     koppeln mit alter Kennung und altem Geheimnis (der Server ersetzt die alte Zeile nur nach der automatischen
//     180-Tage-Sperre), dann anmelden. Lehnt der Server ab, weil das Gerät von Hand gesperrt ist (ErrCodeLocked),
//     bleibt es gesperrt (stateLocked, kein neuer Versuch in diesem Lauf); die gespeicherte Kopplung wird NICHT
//     gelöscht, sonst käme der PC beim nächsten Start als neues Gerät an der Sperre vorbei.
//   - Gekoppelt wird nur, wenn sich das Ergebnis speichern lässt (canSave); scheitert das Speichern trotzdem, zeigt
//     der Schoner stateSaveFailed statt der Folien – sonst entstünde bei jedem Start eine neue Gerätezeile.
//
// Der Aufruf sperrt nichts am PDH; logout wird hier nie verwendet.
func connect(ctx context.Context, e connectEnv) session {
	cfg, secret := e.cfg, e.secret
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		name = e.name
	}
	savable := func() bool {
		if e.canSave == nil {
			return true
		}
		if err := e.canSave(); err != nil {
			logf("keine Kopplung: %v", err)
			return false
		}
		return true
	}
	if secret == "" {
		if e.noSave || e.pol.Server == "" || e.pol.Code == "" {
			return session{state: stateNotPaired}
		}
		if !savable() {
			return session{state: stateSaveFailed}
		}
		c, err := e.dial(e.pol.Server)
		if err != nil {
			logf("Server aus der Richtlinie nicht nutzbar: %v", err)
			return session{state: stateNotPaired}
		}
		pr, err := c.pair(ctx, e.pol.Code, name, e.osInfo, "", "")
		if err != nil {
			logf("Kopplung über die Richtlinie: %v", err)
			return session{state: startState(false, err)}
		}
		cfg = config{Server: e.pol.Server, DeviceID: pr.DeviceID, Name: name, MainOnly: cfg.MainOnly,
			Profile: pr.Profile, PairedAt: time.Now().UTC().Format(time.RFC3339), IdentityUntil: pr.ExpiresAt}
		secret = pr.Secret
		if err := e.save(cfg, secret); err != nil {
			logf("Einstellungen nicht gespeichert: %v", err)
			return session{state: stateSaveFailed}
		}
		logf("gekoppelt über die Richtlinie (Profil %q)", pr.Profile)
	}
	if cfg.Server == "" {
		return session{state: stateNotPaired}
	}
	c, err := e.dial(cfg.Server)
	if err != nil {
		logf("Serveradresse nicht nutzbar: %v", err)
		return session{state: stateNotPaired}
	}
	lr, err := c.login(ctx, secret, e.osInfo)
	if errors.Is(err, errRevoked) && e.pol.Code != "" && !e.noSave && (e.pol.Server == "" || sameServer(e.pol.Server, cfg.Server)) {
		if !savable() {
			return session{state: stateSaveFailed}
		}
		pr, perr := c.pair(ctx, e.pol.Code, name, e.osInfo, cfg.DeviceID, secret)
		switch {
		case errors.Is(perr, errLocked):
			logf("neue Kopplung abgelehnt: Gerät von Hand gesperrt")
			err = errLocked
		case perr != nil:
			logf("neue Kopplung nach Sperre: %v", perr)
		default:
			cfg.DeviceID, cfg.Name = pr.DeviceID, name
			cfg.Profile, cfg.PairedAt, cfg.IdentityUntil = pr.Profile, time.Now().UTC().Format(time.RFC3339), pr.ExpiresAt
			secret = pr.Secret
			if serr := e.save(cfg, secret); serr != nil {
				logf("Einstellungen nicht gespeichert: %v", serr)
				return session{state: stateSaveFailed}
			}
			logf("nach Sperre neu gekoppelt (Profil %q)", pr.Profile)
			lr, err = c.login(ctx, secret, e.osInfo)
		}
	}
	if err == nil && !e.noSave && e.save != nil {
		var ok bool
		var ncfg config
		var nsec string
		if ncfg, nsec, ok = maintainIdentity(ctx, c, e, cfg, secret, savable); ok {
			if nlr, lerr := c.login(ctx, nsec, e.osInfo); lerr == nil {
				cfg, secret, lr = ncfg, nsec, nlr
			} else {
				// gespeichert ist die neue Identität; die Anmeldung damit scheiterte (später erneut)
				cfg, secret, lr, err = ncfg, nsec, schoner.LoginResponse{}, lerr
			}
		}
	}
	if err != nil {
		logf("Anmeldung: %v", err)
	}
	return session{state: startState(true, err), server: cfg.Server, cfg: cfg, secret: secret, login: lr, conn: c}
}

// maxPass ist die größte Länge des Ausweises, die das Programm als Cookie setzt.
const maxPass = 4096

// validPass: nur Zeichen, die in einem Cookie-Wert unverändert bleiben (Base64, URL-sicher, Punkt), 1 bis maxPass.
func validPass(p string) bool {
	if p == "" || len(p) > maxPass {
		return false
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case strings.IndexByte("._~+/=-", c) >= 0:
		default:
			return false
		}
	}
	return true
}
