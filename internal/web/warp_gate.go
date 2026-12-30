package web

import (
	"context"
	"errors"
	"html"
	"net"
	"net/http"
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
type warpVisit struct{ Host, Email string }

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
	Emails []string
	Blind  bool // Stand nicht lesbar und noch kein Name bekannt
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
	client *http.Client // nur Tests
}

// warpGateForget: Der nächste Zugriff liest neu.
func (h *Handler) warpGateForget() {
	g := &h.warpGate
	g.mu.Lock()
	g.at = time.Time{}
	g.gen++
	g.mu.Unlock()
}

// warpGateNow liefert den Stand, höchstens fünf Sekunden alt. Lässt er sich nicht lesen, bleibt ein bekannter Name gesperrt.
func (h *Handler) warpGateNow(ctx context.Context) warpGateView {
	g := &h.warpGate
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
	g.mu.Lock()
	gen, old := g.gen, g.view
	g.mu.Unlock()
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), warpGateWait)
	defer cancel()
	c, err := h.warpLoadE(lctx)
	v := warpGateView{}
	if err == nil && c.Active() {
		v = warpGateView{Host: strings.ToLower(c.Host), Team: c.Team, AUD: c.AUD}
		if c.Open() && !c.Resting(time.Now()) {
			var ps []warpPerson
			if ps, err = h.warpPeople(lctx); err == nil {
				v.Open, v.Emails = true, warpEmails(ps)
			}
		}
	}
	if err != nil {
		if v.Host == "" {
			v = old
		}
		v.Open, v.Emails, v.Blind = false, nil, v.Host == ""
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.gen == gen { // inzwischen geändert: nur für diese Anfrage gültig, die nächste liest neu
		g.view, g.at = v, time.Now()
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

// WarpMiddleware lässt unter dem internen Namen nur geprüfte Anfragen durch; alle anderen Namen berührt sie nicht.
func (h *Handler) WarpMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := h.warpGateNow(r.Context())
		if v.Blind && len(r.Header.Values(cfaccess.Header)) > 0 { // könnte der interne Name sein: im Zweifel zu
			h.warpRefuse(w, r, warpNoOff)
			return
		}
		if v.Host == "" || warpHostOf(r) != v.Host {
			next.ServeHTTP(w, r)
			return
		}
		v.Open = v.Open && h.warpStop.Load() == 0 // gerade wird ausgeschaltet
		email, why := h.warpAdmit(r, v)
		if why != "" {
			h.warpRefuse(w, r, why)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), warpCtxKey{}, warpVisit{Host: v.Host, Email: email})))
	})
}

const (
	warpNoOff    = "Der Zugang ist gerade nicht offen."
	warpNoWay    = "Diese Adresse gilt nur für Geräte mit der Cloudflare-App."
	warpNoProof  = "Der Nachweis von Cloudflare fehlt oder gilt nicht mehr. Bitte die Seite neu laden."
	warpNoKeys   = "Der Nachweis von Cloudflare lässt sich gerade nicht prüfen. Bitte in einer Minute noch einmal versuchen."
	warpNoPerson = "Du bist im PDH für diesen Zugang nicht zugelassen."
)

// warpAdmit prüft eine Anfrage; why = "" heißt zugelassen.
func (h *Handler) warpAdmit(r *http.Request, v warpGateView) (email, why string) {
	if !v.Open {
		return "", warpNoOff
	}
	if _, via := originAddr(r); via != viaCloudflare { // der Tunnel endet auf diesem Rechner
		return "", warpNoWay
	}
	proof := r.Header.Values(cfaccess.Header)
	if len(proof) != 1 {
		return "", warpNoProof
	}
	c, err := h.warpGate.verifier(v.Team).Verify(r.Context(), proof[0], v.AUD)
	switch {
	case errors.Is(err, cfaccess.ErrKeys):
		return "", warpNoKeys
	case err != nil:
		return "", warpNoProof
	case !slices.Contains(v.Emails, c.Email):
		return "", warpNoPerson
	}
	return c.Email, ""
}

// warpRefuse: eine kleine Seite ohne Anmeldung. Protokolliert wird je Grund höchstens einmal in der Minute.
func (h *Handler) warpRefuse(w http.ResponseWriter, r *http.Request, why string) {
	g := &h.warpGate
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
