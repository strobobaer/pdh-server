//go:build integration

// Testansicht eines Terminals: Befunde der Prüfung (eine Entscheidung je Anfrage, Ausstieg, fremde Seiten).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TerminalTestView ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/users"
)

// tvRevoke: führt nach der n-ten Prüfung des Schalters fire aus – Entzug mitten in einer Anfrage.
type tvRevoke struct {
	n     atomic.Int32
	after int32
	fire  func()
}

type tvRevokeKey struct{}

func (tr *tvRevoke) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "s.test_link") {
		return context.WithValue(ctx, tvRevokeKey{}, true)
	}
	return ctx
}

func (tr *tvRevoke) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if ctx.Value(tvRevokeKey{}) != nil && tr.n.Add(1) == tr.after && tr.fire != nil {
		tr.fire()
	}
}

// Entzug während der Anfrage darf die Kartenanmeldung am Wandgerät nie beenden.
func TestTerminalTestViewRevokeDuringRequest(t *testing.T) {
	v := newTVTerm(t)
	e := v.e
	v.pdhEnv.card(v.anna)
	before := v.cardRow()
	if before == "" {
		t.Fatal("keine Kartensitzung")
	}
	cfg := e.pool.Config()
	tr := &tvRevoke{}
	cfg.ConnConfig.Tracer = tr
	traced, err := pgxpool.NewWithConfig(e.ctx, cfg)
	e.must(err)
	t.Cleanup(traced.Close)
	plain := v.h.db
	for k := int32(1); k <= 8; k++ {
		e.must(v.h.saveTerminalTestLink(e.ctx, v.term, true))
		tr.n.Store(0)
		tr.after = k
		tr.fire = func() { e.exec(`UPDATE terminal_settings SET test_link = false WHERE user_id = $1::uuid`, v.term) }
		v.h.db = traced
		v.as("GET", "/terminal", nil)
		v.h.db = plain
		if after := v.cardRow(); after != before {
			t.Fatalf("Entzug nach Prüfung %d: Kartensitzung verändert: %q -> %q", k, before, after)
		}
	}
	e.must(v.h.saveTerminalTestLink(e.ctx, v.term, true))
	tr.n.Store(0)
	tr.fire = nil
	v.h.db = traced
	v.as("GET", "/terminal", nil)
	v.h.db = plain
	if n := tr.n.Load(); n != 1 {
		t.Errorf("Testansicht je Anfrage einmal entscheiden, geprüft: %d", n)
	}
}

func tvCleared(rec *httptest.ResponseRecorder) bool {
	for _, c := range rec.Result().Cookies() {
		if c.Name == testViewCookie && c.MaxAge < 0 {
			return true
		}
	}
	return false
}

const tvEndForm = `action="/terminal/test/beenden"`

func TestTerminalTestViewLeaveToPDH(t *testing.T) {
	v := newTVTerm(t)
	b := v.as("GET", "/terminal/neu", nil).Body.String()
	if strings.Contains(b, `href="/">PDH öffnen`) || !strings.Contains(b, `class="tb-btn">PDH öffnen</button>`) {
		t.Error("„PDH öffnen“ in der Leiste beendet die Testansicht nicht")
	}
	rec := v.as("POST", "/terminal/pdh", url.Values{"next": {"/maintenance"}})
	if rec.Code != http.StatusSeeOther || !tvCleared(rec) {
		t.Errorf("PDH öffnen: %d, Testcookie gelöscht: %v", rec.Code, tvCleared(rec))
	}
}

// Jede Ablehnung unter /bm und /inventory/book bietet in der Testansicht den Ausstieg an.
func TestTerminalTestViewDeniedOffersExit(t *testing.T) {
	v := newTVTerm(t)
	_, err := v.h.setTerminalFunctionsDetail(v.e.ctx, v.term, map[string]bool{"material": false, "bm": false})
	v.e.must(err)
	v.e.grant(v.card, "inventory.book", "", true)
	v.e.grant(v.card, "bm.issue", "", false)
	v.e.warm()
	root := v.h.PermissionGateMiddleware(v.h.Routes())
	do := func(method, path string, test bool, hdr ...string) *httptest.ResponseRecorder {
		var req *http.Request
		if method == "POST" {
			req = httptest.NewRequest(method, path, strings.NewReader("art=out"))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			req = httptest.NewRequest(method, path, nil)
		}
		req.AddCookie(v.sess)
		if test {
			req.AddCookie(v.test)
		}
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		return rec
	}
	for _, c := range []struct {
		method, path string
		code         int
	}{
		{"GET", "/inventory/book", 403}, {"GET", "/bm", 403}, {"POST", "/inventory/book", 403},
		{"POST", "/bm/issue", 403}, {"POST", "/bm/move", 403}, {"GET", "/bm/nix", 404}, {"GET", "/inventory/book/nix", 404},
	} {
		rec := do(c.method, c.path, true)
		if rec.Code != c.code || !strings.Contains(rec.Body.String(), tvEndForm) || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
			t.Errorf("%s %s: %d ohne Ausstieg %.200s", c.method, c.path, rec.Code, rec.Body.String())
		}
		if rec := do(c.method, c.path, false); strings.Contains(rec.Body.String(), tvEndForm) {
			t.Errorf("%s %s ohne Testansicht: Ausstieg angeboten", c.method, c.path)
		}
	}
	// Abfragen der Seite bleiben JSON (die Seite zeigt die Leiste schon)
	rec := do("GET", "/inventory/book/part", true, "Sec-Fetch-Dest", "empty")
	if rec.Code != 403 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Errorf("Teilesuche: %d %s", rec.Code, rec.Body.String())
	}
}

func TestTerminalTestViewForeignLink(t *testing.T) {
	v := newTVEnv(t)
	sess := v.cookie(v.person, "")
	link := "/terminal/test/" + v.termNormal
	call := func(method, site string) *httptest.ResponseRecorder {
		var form url.Values
		if method == "POST" {
			form = url.Values{}
		}
		req := v.req(method, link, form, sess)
		if site != "" {
			req.Header.Set("Sec-Fetch-Site", site)
		}
		return v.serve(req)
	}
	set := func(rec *httptest.ResponseRecorder) bool {
		for _, c := range rec.Result().Cookies() {
			if c.Name == testViewCookie && c.Value != "" {
				return true
			}
		}
		return false
	}
	for _, site := range []string{"cross-site", "same-site"} {
		rec := call("GET", site)
		b := rec.Body.String()
		if rec.Code != http.StatusOK || set(rec) || !strings.Contains(b, `method="post" action="`+link+`"`) || !strings.Contains(b, "Testansicht öffnen") {
			t.Errorf("GET %s: %d Cookie %v %.200s", site, rec.Code, set(rec), b)
		}
		if rec := call("POST", site); rec.Code != http.StatusForbidden || set(rec) {
			t.Errorf("POST %s: %d", site, rec.Code)
		}
	}
	for _, site := range []string{"", "none", "same-origin"} {
		if rec := call("GET", site); rec.Code != http.StatusSeeOther || !set(rec) {
			t.Errorf("GET %q: %d", site, rec.Code)
		}
	}
	if rec := call("POST", "same-origin"); rec.Code != http.StatusSeeOther || !set(rec) || rec.Header().Get("Location") != "/terminal" {
		t.Errorf("Knopf: %d", rec.Code)
	}
}

func TestTerminalTestViewSwitchForeign(t *testing.T) {
	v := newTVEnv(t)
	term := v.termNormal
	v.e.must(v.h.saveTerminalTestLink(v.e.ctx, term, false))
	admin := v.e.user("tvfadm", "admin", false)
	v.e.warm()
	r := chi.NewRouter()
	r.Post("/users/{id}/terminal-test", v.h.TerminalTestSwitchWeb)
	req := withUser(v.req("POST", "/users/"+term+"/terminal-test", url.Values{"on": {"1"}}), &users.User{ID: admin, Role: "admin"})
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	var d UserDetailData
	v.h.terminalTestCard(v.req("GET", "/users/"+term, nil), &d, term)
	if rec.Code != http.StatusForbidden || d.TestLink {
		t.Errorf("fremde Seite schaltet: %d, an=%v", rec.Code, d.TestLink)
	}
}
