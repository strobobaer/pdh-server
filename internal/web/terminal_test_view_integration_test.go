//go:build integration

// Testansicht eines Terminals (Direktlink): Cookie, Zugang, Seiten, Buchungen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TerminalTestView ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

type tvEnv struct {
	*gtEnv
	person string
}

// newTVEnv: gtEnv, dazu eine Person ohne Rechte-Besonderheiten und eingeschaltete Schalter an beiden Terminals.
func newTVEnv(t *testing.T) *tvEnv {
	t.Helper()
	g := newGTEnv(t)
	v := &tvEnv{gtEnv: g, person: g.e.user("tvp", "viewer", false)}
	g.e.must(g.h.saveTerminalTestLink(g.e.ctx, g.termNormal, true))
	g.e.must(g.h.saveTerminalTestLink(g.e.ctx, g.termG, true))
	g.e.warm()
	return v
}

func (v *tvEnv) testCookie(person, term string, ttl time.Duration) *http.Cookie {
	s, err := v.h.testViewSigned(person, term, ttl)
	v.e.must(err)
	return &http.Cookie{Name: testViewCookie, Value: s}
}

func (v *tvEnv) req(method, path string, form url.Values, cookies ...*http.Cookie) *http.Request {
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	return req
}

func (v *tvEnv) serve(req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	v.r.ServeHTTP(rec, req)
	return rec
}

// as: Aufruf in der Testansicht (eigene Sitzung plus Testcookie).
func (v *tvEnv) as(term, method, path string, form url.Values) *httptest.ResponseRecorder {
	return v.serve(v.req(method, path, form, v.cookie(v.person, ""), v.testCookie(v.person, term, testViewTTL)))
}

func TestTerminalTestViewCookie(t *testing.T) {
	v := newTVEnv(t)
	h, term := v.h, v.termNormal
	sess := v.cookie(v.person, "")
	good := v.testCookie(v.person, term, time.Hour)
	view := func(path string, cookies ...*http.Cookie) *testView { return h.testView(v.req("GET", path, nil, cookies...)) }

	got := view("/terminal", sess, good)
	if got == nil || got.TermID != term || got.Person.ID != v.person {
		t.Fatalf("gültige Testansicht: %+v", got)
	}
	if view("/", sess, good) != nil || view("/tickets", sess, good) != nil {
		t.Error("außerhalb der Terminal-Seiten wirkt das Cookie nicht")
	}

	other := v.e.user("tvo", "viewer", false)
	sys := v.e.user("tvs", "viewer", true)
	v.e.warm()
	tampered := &http.Cookie{Name: testViewCookie, Value: good.Value[:len(good.Value)-3] + "abc"}
	bad := map[string][]*http.Cookie{
		"ohne Sitzung":            {good},
		"ohne Testcookie":         {sess},
		"fremde Person":           {v.cookie(other, ""), good},
		"verändert":               {sess, tampered},
		"abgelaufen":              {sess, v.testCookie(v.person, term, -time.Minute)},
		"Sitzung als Testcookie":  {sess, {Name: testViewCookie, Value: sess.Value}},
		"Systembenutzer":          {v.cookie(sys, ""), v.testCookie(sys, term, time.Hour)},
		"Gerätesitzung":           {v.cookie(term, v.devN), v.testCookie(term, term, time.Hour)},
		"Person am Gerät":         {v.cookie(v.person, v.devN), good},
		"Rückkehr-Token":          {sess, good, {Name: "pdh_return_token", Value: v.cookie(term, "").Value}},
		"unbekanntes Terminal":    {sess, v.testCookie(v.person, v.person, time.Hour)},
		"Kennung ist keine UUID":  {sess, v.testCookie(v.person, "x", time.Hour)},
	}
	for name, cookies := range bad {
		if view("/terminal", cookies...) != nil {
			t.Errorf("%s: Testansicht darf nicht gelten", name)
		}
	}
	// Testcookie ist nie eine Sitzung
	if u := h.sessionUser(v.req("GET", "/terminal", nil, &http.Cookie{Name: sessionCookieName, Value: good.Value})); u != nil {
		t.Error("Testcookie als Sitzung angenommen")
	}

	// Schalter aus und Recht entzogen wirken sofort
	v.e.must(h.saveTerminalTestLink(v.e.ctx, term, false))
	if view("/terminal", sess, good) != nil {
		t.Error("Schalter aus")
	}
	v.e.must(h.saveTerminalTestLink(v.e.ctx, term, true))
	v.e.grant(v.person, permTerminalTest, "", false)
	v.e.warm()
	if view("/terminal", sess, good) != nil {
		t.Error("ohne Recht")
	}
}

func TestTerminalTestViewSeam(t *testing.T) {
	v := newTVEnv(t)
	cookies := []*http.Cookie{v.cookie(v.person, ""), v.testCookie(v.person, v.termNormal, time.Hour)}
	uid := func(path string) string {
		req := v.req("GET", path, nil, cookies...)
		u := v.h.sessionUser(req)
		return v.h.terminalUserID(req.WithContext(context.WithValue(req.Context(), "user", u)))
	}
	for _, p := range []string{"/terminal", "/terminal/neu", "/inventory/book", "/bm", "/bm/issue", "/complete/fault/x"} {
		if uid(p) != v.termNormal {
			t.Errorf("%s: Testterminal erwartet", p)
		}
	}
	for _, p := range []string{"/", "/bmx", "/inventory", "/inventory/bookx", "/tickets", "/terminal-slides"} {
		if uid(p) != "" {
			t.Errorf("%s: kein Terminal erwartet", p)
		}
	}
}

func TestTerminalTestViewOpen(t *testing.T) {
	v := newTVEnv(t)
	sess := v.cookie(v.person, "")
	link := "/terminal/test/" + v.termNormal
	open := func(path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		return v.serve(v.req("GET", path, nil, cookies...))
	}
	find := func(rec *httptest.ResponseRecorder) *http.Cookie {
		for _, c := range rec.Result().Cookies() {
			if c.Name == testViewCookie {
				return c
			}
		}
		return nil
	}
	rec := open(link, sess)
	c := find(rec)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/terminal" || c == nil || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
		t.Fatalf("Link öffnen: %d %q %+v", rec.Code, rec.Header().Get("Location"), c)
	}
	if rec := open("/terminal", sess, c); rec.Code != http.StatusOK {
		t.Fatalf("Terminal nach dem Link: %d %s", rec.Code, rec.Body.String())
	}

	v.e.must(v.h.saveTerminalTestLink(v.e.ctx, v.termNormal, false))
	for name, p := range map[string]string{"Schalter aus": link, "anderes Terminal": "/terminal/test/" + v.termNoTickets, "unbekannt": "/terminal/test/" + v.person, "kaputt": "/terminal/test/x"} {
		rec := open(p, sess)
		if rec.Code != http.StatusForbidden || find(rec) != nil {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	v.e.must(v.h.saveTerminalTestLink(v.e.ctx, v.termNormal, true))
	v.e.grant(v.person, permTerminalTest, "", false)
	v.e.warm()
	if rec := open(link, sess); rec.Code != http.StatusForbidden || find(rec) != nil {
		t.Errorf("ohne Recht: %d", rec.Code)
	}

	// Gast: erst anmelden, dann zurück zum Terminal
	auth := v.h.authMiddleware(http.NotFoundHandler())
	guest := httptest.NewRecorder()
	auth.ServeHTTP(guest, v.req("GET", link, nil))
	want := "/login?next=" + url.QueryEscape(link)
	if guest.Code != http.StatusFound || guest.Header().Get("Location") != want {
		t.Errorf("Gast: %d %q", guest.Code, guest.Header().Get("Location"))
	}
	if loginNext(link) != link {
		t.Error("Anmeldung behält den Rücksprung nicht")
	}

	end := v.serve(v.req("POST", "/terminal/test/beenden", url.Values{}, sess, c))
	if e := find(end); end.Code != http.StatusSeeOther || e == nil || e.MaxAge >= 0 {
		t.Errorf("Beenden: %d %+v", end.Code, e)
	}
	out := httptest.NewRecorder()
	endSessionCookies(out, v.req("GET", "/logout", nil))
	if e := find(out); e == nil || e.MaxAge >= 0 {
		t.Error("Abmelden entfernt das Testcookie nicht")
	}
}

func TestTerminalTestViewSwitch(t *testing.T) {
	v := newTVEnv(t)
	h, term := v.h, v.termNormal
	v.e.must(h.saveTerminalTestLink(v.e.ctx, term, false))
	admin := v.e.user("tvadm", "admin", false)
	plain := v.e.user("tvplain", "viewer", false)
	v.e.warm()
	r := chi.NewRouter()
	r.Post("/users/{id}/terminal-test", h.TerminalTestSwitchWeb)
	post := func(actor, role, id, on string) *httptest.ResponseRecorder {
		form := url.Values{}
		if on != "" {
			form.Set("on", on)
		}
		req := withUser(v.req("POST", "/users/"+id+"/terminal-test", form), &users.User{ID: actor, Role: users.Role(role)})
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	card := func() UserDetailData {
		var d UserDetailData
		h.terminalTestCard(v.req("GET", "/users/"+term, nil), &d, term)
		return d
	}
	if d := card(); d.TestLink || d.TestURL != "" || d.TestQR != "" {
		t.Errorf("Karte bei ausgeschaltetem Zugriff: %+v", d.TestURL)
	}
	if rec := post(plain, "viewer", term, "1"); rec.Code != http.StatusForbidden || card().TestLink {
		t.Errorf("Schalten ohne Recht: %d", rec.Code)
	}
	if rec := post(admin, "admin", plain, "1"); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("kein Terminal-Benutzer: %d", rec.Code)
	}
	if rec := post(admin, "admin", term, "1"); rec.Code != http.StatusSeeOther {
		t.Fatalf("einschalten: %d %s", rec.Code, rec.Body.String())
	}
	if d := card(); !d.TestLink || !strings.HasSuffix(d.TestURL, "/terminal/test/"+term) || !strings.Contains(string(d.TestQR), "<svg") {
		t.Errorf("Karte nach dem Einschalten: %v %q", d.TestLink, d.TestURL)
	}
	post(admin, "admin", term, "")
	if card().TestLink {
		t.Error("Ausschalten wirkt nicht")
	}
}
