//go:build integration

// Abteilungsgrenze: Probelauf mit Listen und Zugangsweg, Ersteinstellung „aus“, Schalter in der Oberfläche (0.82.303).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'AdminHomeSwitch|AdminHomeProbe' ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"pdh/internal/core/users"
)

// Fehlt die Zeile rights.admin_home, gilt „aus“ (Ersteinstellung); „report“ und „on“ nur, wenn sie so steht.
func TestAdminHomeSwitchDefaultOff(t *testing.T) {
	e := newATEnv(t)
	h, _, _, _, _, _ := e.adminHome(t)
	e.exec(`DELETE FROM app_settings WHERE key = $1`, adminHomeSetting)
	adminHomeModeCache.Lock()
	adminHomeModeCache.val = ""
	adminHomeModeCache.Unlock()
	if got := h.adminHomeMode(context.Background()); got != "off" {
		t.Fatalf("ohne Zeile muss „off“ gelten, nicht %q", got)
	}
	for _, v := range []string{"report", "on"} {
		e.adminMode(v)
		if got := h.adminHomeMode(context.Background()); got != v {
			t.Fatalf("%q: %q", v, got)
		}
	}
	e.adminMode("unsinn")
	if got := h.adminHomeMode(context.Background()); got != "off" {
		t.Fatalf("unbekannter Wert muss wie „aus“ gelten: %q", got)
	}
}

// Probelauf: gefilterte Listen werden gemeldet (einmal je Person, Adresse und Zugangsweg), ohne das Verhalten zu ändern.
func TestAdminHomeProbeListsAndWay(t *testing.T) {
	e := newATEnv(t)
	h, u, _, _, _, _ := e.adminHome(t)
	e.adminMode("report")
	adminHomeReported.Lock()
	adminHomeReported.m = map[string]bool{}
	adminHomeReported.Unlock()

	seen := func(way string) bool {
		adminHomeReported.Lock()
		defer adminHomeReported.Unlock()
		return adminHomeReported.m[u.ID+"|Sicht /faults|"+way]
	}
	before := adminHomeReports.Load()
	cookie := withAdminActorWay(context.Background(), u.ID, "fp", adminWayCookie, "/faults")
	if deps := h.adminHomeDepts(cookie, u.ID, "admin"); deps != nil {
		t.Fatalf("im Probelauf ändert sich nichts: %v", deps)
	}
	if s := h.deptScopeFor(cookie, u.ID, "admin"); s != nil && !s.All {
		t.Fatalf("die Liste darf im Probelauf nicht gefiltert werden: %+v", s)
	}
	if !seen(adminWayCookie) {
		t.Fatal("die gefilterte Liste muss mit dem Zugangsweg „Cookie“ gemeldet werden")
	}
	if got := adminHomeReports.Load() - before; got != 1 {
		t.Fatalf("eine Meldung je Person, Adresse und Weg, gezählt %d", got)
	}
	// anderer Weg = eigene Meldung
	for _, w := range []string{adminWayBearer, adminWayApp, adminWayMCP, adminWayCard} {
		h.adminHomeDepts(withAdminActorWay(context.Background(), u.ID, "", w, "/faults"), u.ID, "admin")
		if !seen(w) {
			t.Fatalf("Zugangsweg %q fehlt im Probelauf", w)
		}
	}
	// Modus „aus“: nichts wird gemeldet
	e.adminMode("off")
	adminHomeReported.Lock()
	adminHomeReported.m = map[string]bool{}
	adminHomeReported.Unlock()
	h.adminHomeDepts(cookie, u.ID, "admin")
	if seen(adminWayCookie) {
		t.Fatal("im Modus „aus“ wird nichts gemeldet")
	}
}

// Der Weg einer Datensatz-Entscheidung steht ebenfalls im Eintrag (Datensatz + Adresse + Weg).
func TestAdminHomeProbeRecordWay(t *testing.T) {
	e := newATEnv(t)
	h, u, _, dB, _, _ := e.adminHome(t)
	e.adminMode("report")
	adminHomeReported.Lock()
	adminHomeReported.m = map[string]bool{}
	adminHomeReported.Unlock()
	ctx := withAdminActorWay(context.Background(), u.ID, "", adminWayMCP, "/mcp")
	if h.adminHomeBlocksDepts(ctx, u.ID, "admin", []string{dB}) {
		t.Fatal("im Probelauf sperrt nichts")
	}
	adminHomeReported.Lock()
	ok := adminHomeReported.m[u.ID+"|Datensatz /mcp|"+adminWayMCP]
	adminHomeReported.Unlock()
	if !ok {
		t.Fatal("der Datensatz-Eintrag muss den Zugangsweg „KI-Zugang“ tragen")
	}
}

type switchEnv struct {
	h      *Handler
	u      *users.User // Administrator MIT Stammabteilung
	free   *users.User // Administrator ohne Stammabteilung
	notice map[string]string
	mu     sync.Mutex
}

func (e *atEnv) switchEnv(t *testing.T) *switchEnv {
	t.Helper()
	h, u, _, _, _, _ := e.adminHome(t)
	s := &switchEnv{h: h, u: u, notice: map[string]string{}}
	fid := e.user("ahfree", "admin", false)
	hash, err := bcrypt.GenerateFromPassword([]byte(adminHomePw), bcrypt.MinCost)
	e.must(err)
	e.exec(`UPDATE users SET password_hash = $2, department_id = NULL WHERE id = $1::uuid`, fid, string(hash))
	s.free = &users.User{ID: fid, Role: users.Role("admin"), PasswordHash: string(hash), Active: true, FirstName: "F", LastName: "R"}
	h.ssoPersonNoticeFn = func(uid, body string) { s.mu.Lock(); s.notice[uid] = body; s.mu.Unlock() }
	e.adminMode("report")
	return s
}

func (s *switchEnv) post(u *users.User, mode, pw string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.h.AdminHomeSwitch(w, sessionReq("POST", "/admin/security/admin-home", u, url.Values{"mode": {mode}, "password": {pw}}))
	return w
}

// Schalter: nur mit richtigem Kennwort; das Umschalten wirkt sofort, steht im Protokoll und benachrichtigt die Administratoren.
func TestAdminHomeSwitchNeedsPassword(t *testing.T) {
	e := newATEnv(t)
	s := e.switchEnv(t)
	cur := func() string { return s.h.adminHomeMode(context.Background()) }

	for _, pw := range []string{"", "falsch"} {
		w := s.post(s.free, "on", pw)
		if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "msg=admin_home_pw") {
			t.Fatalf("falsches Kennwort %q: %d %s", pw, w.Code, w.Header().Get("Location"))
		}
		if cur() != "report" {
			t.Fatalf("ohne richtiges Kennwort darf nichts umgeschaltet werden: %q", cur())
		}
	}
	if w := s.post(s.free, "quatsch", adminHomePw); !strings.Contains(w.Header().Get("Location"), "msg=invalid") || cur() != "report" {
		t.Fatalf("unbekannter Modus: %s %q", w.Header().Get("Location"), cur())
	}
	w := s.post(s.free, "on", adminHomePw)
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "msg=admin_home_on") {
		t.Fatalf("richtiges Kennwort: %d %s", w.Code, w.Header().Get("Location"))
	}
	if cur() != "on" {
		t.Fatalf("Modus nicht umgeschaltet: %q", cur())
	}
	if !strings.Contains(s.notice[s.free.ID], "Nur melden") || !strings.Contains(s.notice[s.free.ID], "An") {
		t.Fatalf("Administratoren müssen benachrichtigt werden: %v", s.notice)
	}
	// dasselbe noch einmal: keine Änderung, keine neue Nachricht
	s.notice = map[string]string{}
	if w := s.post(s.free, "on", adminHomePw); !strings.Contains(w.Header().Get("Location"), "msg=admin_home_same") || len(s.notice) != 0 {
		t.Fatalf("unverändert: %s %v", w.Header().Get("Location"), s.notice)
	}
	// auch das Ausschalten geht nur mit Kennwort
	if w := s.post(s.free, "off", "falsch"); cur() != "on" || !strings.Contains(w.Header().Get("Location"), "admin_home_pw") {
		t.Fatalf("Ausschalten ohne Kennwort darf nicht gehen: %q", cur())
	}
	if w := s.post(s.free, "off", adminHomePw); cur() != "off" || !strings.Contains(w.Header().Get("Location"), "admin_home_off") {
		t.Fatalf("Ausschalten mit Kennwort: %q %s", cur(), w.Header().Get("Location"))
	}
}

// Ohne das Recht system.admin_home_switch: 403, auch mit dem Recht für die Seite Security.
func TestAdminHomeSwitchForbiddenWithoutRight(t *testing.T) {
	e := newATEnv(t)
	s := e.switchEnv(t)
	uid := e.user("ahplain", "user", false)
	e.grant(uid, "system.security", "", true)
	e.warm()
	plain := &users.User{ID: uid, Role: users.Role("user"), Active: true, FirstName: "P", LastName: "Q"}
	w := s.post(plain, "on", "egal")
	if w.Code != http.StatusForbidden {
		t.Fatalf("ohne Recht muss 403 kommen: %d", w.Code)
	}
	if s.h.adminHomeMode(context.Background()) != "report" {
		t.Fatal("ohne Recht darf nichts umgeschaltet werden")
	}
	// mit dem Recht (überall) und Kennwort geht es – das Kennwort der Person selbst
	e.grant(uid, permAdminHomeSwitch, "", true)
	e.warm()
	if w := s.post(plain, "on", "egal"); w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "admin_home_pw") {
		t.Fatalf("mit Recht, aber falschem Kennwort: %d %s", w.Code, w.Header().Get("Location"))
	}
}

// Die Karte zeigt Modus, Administratoren mit Stammabteilung und die Zahl der Meldungen.
func TestAdminHomeSwitchCard(t *testing.T) {
	e := newATEnv(t)
	s := e.switchEnv(t)
	r := sessionReq("GET", "/admin/security", s.u, nil)
	c := s.h.adminHomeCard(r)
	if c.Mode != "report" || c.CanSwitch || !c.HomeAdmin {
		t.Fatalf("Administrator mit Stammabteilung sieht die Karte nur lesend: %+v", c)
	}
	if cf := s.h.adminHomeCard(sessionReq("GET", "/admin/security", s.free, nil)); !cf.CanSwitch || cf.HomeAdmin {
		t.Fatalf("Administrator ohne Stammabteilung darf umschalten: %+v", cf)
	}
	found := false
	for _, a := range c.Admins {
		if strings.HasPrefix(strings.ToLower(a.Name), "t u") && a.Dept != "" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Administrator mit Stammabteilung fehlt auf der Karte: %+v", c.Admins)
	}
}
