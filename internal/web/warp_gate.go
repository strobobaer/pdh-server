package web

import (
	"context"
	"errors"
	"html"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/cfaccess"
)

// Eingang für Cloudflare-Geräte (warp.go): Jede Anfrage unter dem internen Namen braucht den signierten Nachweis von Cloudflare
// und eine zugelassene Person. Alles andere wird abgewiesen, bevor irgendeine Seite antwortet. Eine geprüfte Anfrage trägt die
// Marke warpCtxKey; daraus macht originAddr die Herkunft „Cloudflare-Gerät“. Sie zählt immer als außerhalb, nie als
// Firmennetz, Tailnet oder Kartennetz. Die Anmeldung am PDH bleibt wie gewohnt nötig.

const (
	warpGateTTL  = 5 * time.Second
	warpGateWait = 3 * time.Second
)

type warpCtxKey struct{}

// warpVisit: eine geprüfte Anfrage.
type warpVisit struct {
	Host, Email string
	Device      string // Zugang der Terminals: das Terminal, dem der Dienst-Token gehört (terminal_devices.id); Email ist dann leer
}

func warpVisitOf(r *http.Request) (warpVisit, bool) {
	v, ok := r.Context().Value(warpCtxKey{}).(warpVisit)
	return v, ok
}

// warpGateView: was der Eingang gerade weiß.
type warpGateView struct {
	Host   string // "" = kein Zugang eingerichtet
	Open   bool
	Team   string
	AUD    string
	Emails []string          // wer herein darf: Adressen, bei Terminals Client-IDs
	Terms  map[string]string // Client-ID → Terminal
	Since  string            // welches Einschalten, im Verbund samt Amtszeit
	Who    map[string]string // Adresse → welche Zulassung; wer entfernt und wieder zugelassen wird, hat eine neue
	Names  []string          // reserviert: nie ohne geprüften Nachweis, auch nach dem Ausschalten
	Known  bool              // seit dem Start mindestens einmal gelesen
	Blind  bool              // gerade nicht lesbar
}

// still: Gilt die Zulassung noch, mit der diese Verbindung hereinkam? Entfernen und neu Zulassen, Aus- und wieder Einschalten zählen
// auch dann, wenn den Zwischenstand niemand gelesen hat. Ein unlesbarer Stand zählt als nein.
func (v warpGateView) still(now warpGateView, email string) bool {
	return now.Open && !now.Blind && now.Host == v.Host && now.AUD == v.AUD && now.Since == v.Since && now.Who[email] != "" && now.Who[email] == v.Who[email]
}

type warpGateState struct {
	mu     sync.Mutex // schützt view, at, gen
	load   sync.Mutex // ein Lesen zugleich
	view   warpGateView
	at     time.Time
	gen    uint64
	ver    *cfaccess.Verifier
	loud   map[string]time.Time // zuletzt protokollierte Ablehnung je Grund
	quiet  map[string]int
	wake   chan struct{} // schließt, sobald sich etwas geändert hat (warpHold)
	client *http.Client  // nur Tests
}

// warpGateForget: Der nächste Zugriff liest neu.
func (h *warpLane) warpGateForget() {
	g := h.warpGate
	g.mu.Lock()
	g.at = time.Time{}
	g.gen++
	if g.wake != nil {
		close(g.wake)
		g.wake = nil
	}
	g.mu.Unlock()
}

func (g *warpGateState) waker() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.wake == nil {
		g.wake = make(chan struct{})
	}
	return g.wake
}

// warpGateKnow merkt die Namen eines eben gespeicherten Standes: Sie sind auch dann gesperrt, wenn er sich danach nicht lesen lässt.
func (h *warpLane) warpGateKnow(c warpState) {
	g := h.warpGate
	g.mu.Lock()
	g.view.Names = c.reserved()
	g.mu.Unlock()
}

// warpGateNow liefert den Stand, höchstens fünf Sekunden alt. Lässt er sich nicht lesen, bleibt ein bekannter Name gesperrt.
func (h *warpLane) warpGateNow(ctx context.Context) warpGateView {
	g := h.warpGate
	get := func() (warpGateView, bool) {
		g.mu.Lock()
		defer g.mu.Unlock()
		d := time.Since(g.at)
		return g.view, !g.at.IsZero() && d >= 0 && d < warpGateTTL
	}
	if v, ok := get(); ok {
		return v
	}
	g.load.Lock()
	defer g.load.Unlock()
	if v, ok := get(); ok {
		return v
	}
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), warpGateWait)
	defer cancel()
	for range 4 {
		g.mu.Lock()
		gen, old := g.gen, g.view
		g.mu.Unlock()
		v := h.warpGateRead(lctx, old)
		g.mu.Lock()
		if g.gen == gen {
			g.view, g.at = v, time.Now()
			g.mu.Unlock()
			return v
		}
		g.mu.Unlock() // inzwischen geändert, etwa eine Person entfernt: Die alte Sicht gilt auch für diese Anfrage nicht
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	v := g.view
	v.Open, v.Emails, v.Terms, v.Who, v.Blind = false, nil, nil, nil, true
	return v
}

func (h *warpLane) warpGateRead(ctx context.Context, old warpGateView) warpGateView {
	c, err := h.warpLoadE(ctx)
	v := warpGateView{Known: true, Names: c.reserved()}
	if err == nil && c.Active() {
		v.Host, v.Team, v.AUD = strings.ToLower(c.Host), c.Team, c.AUD
		node := h.sshHAState(ctx) // im Verbund öffnet nur der sicher aktive Server
		if c.Open() && !c.Resting(time.Now()) && (!node.Cluster || node.Sure()) {
			var ps []warpPerson
			if ps, err = h.warpPeople(ctx); err == nil {
				if h.term() {
					ps = slices.DeleteFunc(ps, func(p warpPerson) bool { return p.Account != c.Account || !slices.Contains(c.Proven, p.Email) })
					ps, v.Terms = warpByClient(ps)
				}
				v.Open, v.Emails, v.Who = true, warpEmails(ps), warpWho(ps)
				if v.Since = c.At.UTC().Format(time.RFC3339Nano); node.Cluster {
					v.Since += " " + node.Key()
				}
			}
		}
	}
	if err != nil {
		if v.Host == "" {
			v = old
		}
		v.Open, v.Emails, v.Terms, v.Who, v.Blind = false, nil, nil, nil, true
	}
	return v
}

func (g *warpGateState) verifier(team string) *cfaccess.Verifier {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ver == nil || g.ver.Team != team {
		g.ver = cfaccess.New(team)
		if g.client != nil {
			g.ver.Client = g.client
		}
	}
	return g.ver
}

func warpHostOf(r *http.Request) string {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// WarpMiddleware lässt unter den internen Namen nur geprüfte Anfragen durch; alle anderen Namen berührt sie nicht.
func (h *Handler) WarpMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, blind := warpHostOf(r), false
		for _, l := range h.warpLanes() {
			v := l.warpGateNow(r.Context())
			if slices.Contains(v.Names, host) || v.Host != "" && host == v.Host {
				l.warpServe(w, r, next, v, host)
				return
			}
			blind = blind || !v.Known
		}
		if blind && h.warpMaybe(r, host) {
			h.warpDev().warpRefuse(w, r, warpNoIdea)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *warpLane) warpServe(w http.ResponseWriter, r *http.Request, next http.Handler, v warpGateView, host string) {
	v.Open = v.Open && host == v.Host && !h.warpClosingNow()
	c, why := h.warpAdmit(r, v)
	if why == "" && h.term() {
		why = h.warpTermSession(r, v.Terms[c.Service])
		if why == "" && !h.warpTermCurrent(r.Context(), v, v.Terms[c.Service], c.Service) {
			why = warpNoTerm
		}
	}
	if why == warpNoTerm && h.warpTermEnded(r, v, c.Service) {
		h.warpRefuseLog(why)
		terminalJSON(w, http.StatusUnauthorized, map[string]string{"error": msgCFTermEnded, "code": codeCFTermEnded})
		return
	}
	if why != "" {
		h.warpRefuse(w, r, why)
		return
	}
	ctx, done, ok := h.warpHold(r, v, c)
	defer done()
	if !ok { // während der Prüfung widerrufen
		h.warpRefuse(w, r, warpNoProof)
		return
	}
	next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, warpCtxKey{}, warpVisit{Host: v.Host, Email: c.Email, Device: v.Terms[c.Service]})))
}

// warpClosingNow: Es wird gerade ausgeschaltet.
func (h *warpLane) warpClosingNow() bool { return h.warpStop.Load() > 0 || h.warpShut.Load() > 0 }

// Variablen für Tests.
var (
	warpHoldEvery = warpGateTTL // so oft wird eine offene Verbindung nachgesehen, auch ohne neue Anfragen
	warpHoldGrace = time.Minute // so lange darf eine gewöhnliche Anfrage zu Ende laufen, etwa ein Speichern
)

// warpHold: Der Kontext einer geprüften Anfrage endet, sobald sie nicht mehr hereinkäme: ausgeschaltet, ruhend, Rolle abgegeben,
// Person entfernt, Nachweis abgelaufen, Stand nicht lesbar. Ereignisströme und WebSockets enden damit (wie bei cutStreams). Eine
// gewöhnliche Anfrage wird erst nach einer Minute nachgesehen. ok = false: Die Zulassung gilt schon nicht mehr, die Seite startet nicht.
func (h *warpLane) warpHold(r *http.Request, v warpGateView, c cfaccess.Claims) (_ context.Context, done func(), ok bool) {
	// Der Ablauf wartet auf kein Lesen und gilt für jede Anfrage. Auch ein eben begonnenes Speichern behält Zeit: Cloudflare lässt mit
	// abgelaufener Anmeldung nichts mehr durch, hier zählt der Nachweis noch cfaccess.Leeway länger.
	ctx, cancel := context.WithDeadline(r.Context(), c.Until)
	still := func() bool {
		return !h.warpClosingNow() && time.Now().Before(c.Until) && v.still(h.warpGateNow(ctx), warpKey(c)) && !h.warpClosingNow()
	}
	wake := h.warpGate.waker() // immer vor dem Lesen: Eine Änderung danach weckt, eine davor steht im gelesenen Stand
	if !still() {
		return ctx, cancel, false
	}
	watch := func(wake <-chan struct{}) {
		defer cancel()
		t := time.NewTicker(warpHoldEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
			case <-t.C:
			}
			wake = h.warpGate.waker()
			if !still() {
				return
			}
		}
	}
	if isStreamRequest(r) {
		go watch(wake)
		return ctx, cancel, true
	}
	t := time.AfterFunc(warpHoldGrace, func() {
		now := make(chan struct{})
		close(now)
		watch(now)
	})
	return ctx, func() { t.Stop(); cancel() }, true
}

// warpMaybe: Der Stand war seit dem Start noch nie lesbar. Dann könnte jeder Name, der über Cloudflare kommt, der interne sein,
// außer der fest eingetragenen öffentlichen Adresse. Im Haus und im Tailnet ändert sich nichts.
func (h *Handler) warpMaybe(r *http.Request, host string) bool {
	cf := len(r.Header.Values(cfaccess.Header)) > 0
	for _, n := range []string{"Cf-Connecting-Ip", "Cf-Ray", "Cdn-Loop"} {
		cf = cf || len(r.Header.Values(n)) > 0
	}
	if !cf {
		return false
	}
	u, err := url.Parse(h.mailConfig().PublicURL)
	return err != nil || u.Hostname() == "" || !cfSameHost(u.Hostname(), host)
}

const (
	warpNoIdea   = "Das PDH kann gerade nicht prüfen, ob diese Adresse erlaubt ist. Bitte in einer Minute noch einmal versuchen."
	warpNoOff    = "Der Zugang ist gerade nicht offen."
	warpNoWay    = "Diese Adresse gilt nur für Geräte mit der Cloudflare-App."
	warpNoProof  = "Der Nachweis von Cloudflare fehlt oder gilt nicht mehr. Bitte die Seite neu laden."
	warpNoKeys   = "Der Nachweis von Cloudflare lässt sich gerade nicht prüfen. Bitte in einer Minute noch einmal versuchen."
	warpNoPerson = "Du bist im PDH für diesen Zugang nicht zugelassen."
)

// warpKey: worunter der Nachweis in der Liste des Eingangs steht.
func warpKey(c cfaccess.Claims) string { return firstNonEmpty(c.Service, c.Email) }

// warpAdmit prüft eine Anfrage; why = "" heißt zugelassen.
func (h *warpLane) warpAdmit(r *http.Request, v warpGateView) (c cfaccess.Claims, why string) {
	if !v.Open {
		return c, warpNoOff
	}
	if _, via := originAddr(r); via != viaCloudflare { // der Tunnel endet auf diesem Rechner
		return c, warpText(h.term(), warpNoWay, warpNoTermWay)
	}
	proof := r.Header.Values(cfaccess.Header)
	if len(proof) != 1 {
		return c, warpNoProof
	}
	verify := h.warpGate.verifier(v.Team).Verify
	if h.term() {
		verify = h.warpGate.verifier(v.Team).VerifyService
	}
	c, err := verify(r.Context(), proof[0], v.AUD)
	switch {
	case errors.Is(err, cfaccess.ErrKeys):
		return c, warpNoKeys
	case err != nil:
		return c, warpNoProof
	case h.term() && (!slices.Contains(v.Emails, c.Service) || v.Terms[c.Service] == ""):
		return c, warpNoTerm
	case !h.term() && !slices.Contains(v.Emails, c.Email):
		return c, warpNoPerson
	}
	return c, ""
}

// warpRefuseLog protokolliert eine Ablehnung, je Grund höchstens einmal in der Minute.
func (h *warpLane) warpRefuseLog(why string) {
	g := h.warpGate
	g.mu.Lock()
	if g.loud == nil {
		g.loud, g.quiet = map[string]time.Time{}, map[string]int{}
	}
	g.quiet[why]++
	n, tell := g.quiet[why], time.Since(g.loud[why]) >= time.Minute
	if tell {
		g.loud[why], g.quiet[why] = time.Now(), 0
	}
	g.mu.Unlock()
	if tell {
		componentLog("warp").Warn().Str("grund", why).Int("anzahl", n).Msg("zugriff über cloudflare abgewiesen")
	}
}

// warpRefuse: eine kleine Seite ohne Anmeldung. Die Terminal-Software erkennt sie an ihrem Anfang (Titel und Überschrift).
func (h *warpLane) warpRefuse(w http.ResponseWriter, r *http.Request, why string) {
	h.warpRefuseLog(why)
	lang := gateLang(r)
	hd := w.Header()
	hd.Set("Content-Type", "text/html; charset=utf-8")
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusForbidden)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(`<!doctype html><html lang="` + html.EscapeString(lang) + `"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="light dark"><title>PDH</title><h1>` +
			html.EscapeString(tr(lang, "Kein Zugang")) + `</h1><p>` + html.EscapeString(tr(lang, why)) + `</p></html>`))
	}
}
