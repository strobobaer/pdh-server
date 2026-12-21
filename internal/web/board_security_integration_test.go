//go:build integration

// Sicherheitspaket 2 (Leitstand): Aktionen und Anlegen brauchen einen Nachweis und Recht am Vorgang,
// die Tafel zeigt Gästen nur das Nötigste.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestBoardSec ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const boardInside = "10.10.20.5:4000"

// boardSecUser: Person aus der Instandhaltung (nur sie handelt am Leitstand), ohne Rechte.
func boardSecUser(e *b5Env, name string) string {
	uid := e.user(name, "technician", false)
	e.exec(`UPDATE users SET department = 'Instandhaltung' WHERE id = $1::uuid`, uid)
	return uid
}

func boardSecTicket(e *b5Env, infra, title string) string {
	id := e.id(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id)
		VALUES ($1, 'Geheime Beschreibung', 'medium', 'open', $2::uuid, $3::uuid) RETURNING id::text`, title, e.creator, infra)
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM global_dashboard_actions WHERE ref_id = $1::uuid`, id)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1`, id)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, id)
	})
	return id
}

func boardSecAct(h *Handler, tok, action, id string, extra string) *httptest.ResponseRecorder {
	body := `{"type":"ticket","id":"` + id + `","action":"` + action + `"` + extra + `}`
	req := httptest.NewRequest("POST", "/global/actions", strings.NewReader(body))
	req.RemoteAddr = boardInside
	if tok != "" {
		req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
	}
	rec := httptest.NewRecorder()
	h.GlobalDashboardAction(rec, req)
	return rec
}

func TestBoardSecActions(t *testing.T) {
	e, h, _ := newFinalEnv(t)
	editor := boardSecUser(e, "bsed")
	e.grant(editor, "tickets.edit", "", true)
	e.grant(editor, "tickets.view", "", true)
	e.grant(editor, "infrastructure.view", "", true)
	plain := boardSecUser(e, "bspl")
	e.exec(`UPDATE users SET role = $2 WHERE id = $1::uuid`, plain, "bsx"+e.sfx) // Rolle ohne Rechte
	e.grant(plain, "tickets.view", "", true)
	e.grant(plain, "infrastructure.view", "", true)
	e.warm()
	h.forgetConstruction()
	ok := boardSecTicket(e, e.halle, "BS ok "+e.sfx)
	bau := boardSecTicket(e, e.presse, "BS bau "+e.sfx)
	other := boardSecTicket(e, e.halle, "BS zwei "+e.sfx)

	// ohne Nachweis: abgewiesen, auch von innen
	if rec := boardSecAct(h, "", "accept", ok, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("ohne Nachweis: %d %s", rec.Code, rec.Body.String())
	}
	// Auswahl ohne Rückfall wird ignoriert → ebenfalls kein Nachweis
	if rec := boardSecAct(h, "", "accept", ok, `,"user_id":"`+editor+`"`); rec.Code != http.StatusUnauthorized {
		t.Errorf("Auswahl ohne Rückfall: %d %s", rec.Code, rec.Body.String())
	}
	// angemeldet, aber ohne Recht am Vorgang
	if rec := boardSecAct(h, e.token(plain), "accept", ok, ""); rec.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: %d %s", rec.Code, rec.Body.String())
	}
	// Anlage im Bau ohne Mitgliedschaft
	if rec := boardSecAct(h, e.token(editor), "accept", bau, ""); rec.Code != http.StatusForbidden {
		t.Errorf("Anlage im Bau: %d %s", rec.Code, rec.Body.String())
	}
	// Zuweisen an eine Person, die den Vorgang nicht sehen darf (Bau-Sperre, Nicht-Mitglied)
	if rec := boardSecAct(h, e.token(editor), "accept", other, `,"assigned_to":"`+e.creator+`x"`); rec.Code == http.StatusOK {
		t.Errorf("Zuweisen an ungültige Person: %d", rec.Code)
	}
	// mit Recht und Sicht: geht
	if rec := boardSecAct(h, e.token(editor), "accept", ok, ""); rec.Code != http.StatusOK {
		t.Errorf("mit Recht: %d %s", rec.Code, rec.Body.String())
	}
	// Verwerfen braucht zusätzlich „Leitstand verwalten“
	if rec := boardSecAct(h, e.token(editor), "discard", other, ""); rec.Code != http.StatusForbidden {
		t.Errorf("Verwerfen ohne leitstand.manage: %d %s", rec.Code, rec.Body.String())
	}
	// Rückfall: Auswahl ohne Karte wirkt wieder, aber das Recht am Vorgang gilt weiter
	h.boardPickFn = func(context.Context) bool { return true }
	if rec := boardSecAct(h, "", "accept", other, `,"user_id":"`+plain+`"`); rec.Code != http.StatusForbidden {
		t.Errorf("Rückfall ohne Recht: %d %s", rec.Code, rec.Body.String())
	}
	if rec := boardSecAct(h, "", "accept", other, `,"user_id":"`+editor+`"`); rec.Code != http.StatusOK {
		t.Errorf("Rückfall mit Recht: %d %s", rec.Code, rec.Body.String())
	}
}

func TestBoardSecCreate(t *testing.T) {
	e, h, _ := newFinalEnv(t)
	editor := boardSecUser(e, "bscr")
	e.grant(editor, "tickets.view", "", true)
	e.grant(editor, "infrastructure.view", "", true)
	e.warm()
	h.forgetConstruction()
	create := func(tok, infra string) *httptest.ResponseRecorder {
		body := `{"type":"ticket","title":"BS neu ` + e.sfx + `","description":"Die Presse macht seltsame Geräusche beim Anfahren","priority":"medium","infrastructure_id":"` + infra + `","reporter_name":"Nobody"}`
		req := httptest.NewRequest("POST", "/global/create", strings.NewReader(body))
		req.RemoteAddr = boardInside
		if tok != "" {
			req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		}
		rec := httptest.NewRecorder()
		h.GlobalDashboardCreate(rec, req)
		return rec
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM tickets WHERE title = $1`, "BS neu "+e.sfx)
	})
	if rec := create("", e.halle); rec.Code != http.StatusUnauthorized {
		t.Errorf("Anlegen ohne Nachweis: %d %s", rec.Code, rec.Body.String())
	}
	if rec := create(e.token(editor), e.presse); rec.Code == http.StatusOK || rec.Code == http.StatusCreated {
		t.Errorf("Anlegen an Anlage im Bau: %d %s", rec.Code, rec.Body.String())
	}
	if rec := create(e.token(editor), e.halle); rec.Code >= 300 {
		t.Errorf("Anlegen mit Anmeldung: %d %s", rec.Code, rec.Body.String())
	}
}

func TestBoardSecGuestBoard(t *testing.T) {
	e, h, _ := newFinalEnv(t)
	e.warm()
	h.forgetConstruction()
	title := "BS Gast " + e.sfx
	boardSecTicket(e, e.halle, title)
	get := func(addr string) (GlobalDashboardData, string) {
		req := httptest.NewRequest("GET", "/global/data", nil)
		req.RemoteAddr = addr
		rec := httptest.NewRecorder()
		h.GlobalDashboardData(rec, req)
		if rec.Code != 200 {
			t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
		}
		var d GlobalDashboardData
		e.must(json.Unmarshal(rec.Body.Bytes(), &d))
		return d, rec.Body.String()
	}
	// im Haus: Titel ja, Beschreibung nein
	d, raw := get(boardInside)
	found := false
	for _, it := range d.Items {
		if strings.Contains(it.Title, title) {
			found = true
		}
	}
	if !found {
		t.Error("Gast im Haus sieht den Vorgang nicht")
	}
	if strings.Contains(raw, "Geheime Beschreibung") {
		t.Error("Gast sieht die Beschreibung")
	}
	// von außen: nichts
	d, raw = get("203.0.113.9:4000")
	if len(d.Items) != 0 || strings.Contains(raw, title) {
		t.Errorf("Gast von außen sieht Vorgänge: %d", len(d.Items))
	}
	// Schalter: im Haus aus
	e.setting(KeyBoardPublic, "0")
	if d, _ := get(boardInside); len(d.Items) != 0 {
		t.Error("board_public=0: Gast im Haus sieht Vorgänge")
	}
	// Schalter: von außen an
	e.setting(KeyBoardPublic, "1")
	e.setting(KeyBoardPublicOutside, "1")
	if _, raw := get("203.0.113.9:4000"); !strings.Contains(raw, title) {
		t.Error("board_public_outside=1: Gast von außen sieht nichts")
	}
}

// Fertigmeldung starten: Sicht, Abteilung und Bau-Sperre gelten, das Recht erst im Assistenten.
func TestBoardSecCompleteStart(t *testing.T) {
	e, h, _ := newFinalEnv(t)
	sighted := boardSecUser(e, "bsc") // ohne Recht, aber mit Sicht (Rolle ohne Abteilungsgrenze)
	e.grant(sighted, "tickets.view", "", true)
	e.grant(sighted, "infrastructure.view", "", true)
	foreign := boardSecUser(e, "bsf")
	fdept := e.dept("BSF")
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'BS', $2::uuid)`, "bsf"+e.sfx, fdept)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, "bsf"+e.sfx) })
	e.exec(`UPDATE users SET role = $2 WHERE id = $1::uuid`, foreign, "bsf"+e.sfx)
	e.grant(foreign, "tickets.view", "", true)
	e.warm()
	h.forgetConstruction()
	ok := boardSecTicket(e, e.halle, "BS cs "+e.sfx)
	bau := boardSecTicket(e, e.presse, "BS csb "+e.sfx)
	start := func(uid, id string) int {
		req := httptest.NewRequest("POST", "/global/complete-start", strings.NewReader(`{"type":"ticket","id":"`+id+`"}`))
		req.RemoteAddr = boardInside
		req.AddCookie(&http.Cookie{Name: "pdh_token", Value: e.token(uid)})
		rec := httptest.NewRecorder()
		h.GlobalDashboardCompleteStart(rec, req)
		return rec.Code
	}
	if c := start(sighted, ok); c != http.StatusOK {
		t.Errorf("mit Sicht, ohne Recht: %d", c)
	}
	if c := start(sighted, bau); c != http.StatusForbidden {
		t.Errorf("Anlage im Bau: %d", c)
	}
	if c := start(foreign, ok); c != http.StatusForbidden {
		t.Errorf("andere Abteilung: %d", c)
	}
}

// Karte an /global/actions: nur in einem ausdrücklich freigegebenen Kartennetz.
func TestBoardSecCardInCardNet(t *testing.T) {
	e, h, _ := newFinalEnv(t)
	card := "bsk" + e.sfx
	u := boardSecUser(e, "bskp")
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2)) ON CONFLICT (uid_hash) DO UPDATE SET user_id = EXCLUDED.user_id`, u, card)
	e.grant(u, "tickets.edit", "", true)
	e.grant(u, "tickets.view", "", true)
	e.warm()
	h.forgetConstruction()
	tk := boardSecTicket(e, e.halle, "BS karte "+e.sfx)
	body := `,"rfid_uid":"` + card + `"`
	if rec := boardSecAct(h, "", "accept", tk, body); rec.Code != http.StatusUnauthorized {
		t.Fatalf("Karte ohne Kartennetz: %d %s", rec.Code, rec.Body.String())
	}
	e.exec(`INSERT INTO net_segments (name, subnet, cards_allowed) VALUES ($1, '10.10.20.0/24', true)`, "ZZ-BS"+e.sfx)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM net_segments WHERE name = $1`, "ZZ-BS"+e.sfx)
		h.forgetAuthNets()
	})
	h.forgetAuthNets()
	if rec := boardSecAct(h, "", "accept", tk, body); rec.Code != http.StatusOK {
		t.Errorf("Karte im Kartennetz: %d %s", rec.Code, rec.Body.String())
	}
}

// Wartung starten: ohne Nachweis oder Recht abgewiesen.
func TestBoardSecMaintenanceStart(t *testing.T) {
	e, h, _ := newFinalEnv(t)
	plain := boardSecUser(e, "bsm")
	e.warm()
	rt := h.GlobalDashboardRoutes()
	call := func(tok string) int {
		req := httptest.NewRequest("POST", "/maintenance/"+e.halle+"/start", nil)
		req.RemoteAddr = boardInside
		if tok != "" {
			req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		}
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := call(""); c == http.StatusOK {
		t.Errorf("ohne Nachweis: %d", c)
	}
	if c := call(e.token(plain)); c == http.StatusOK {
		t.Errorf("ohne Recht: %d", c)
	}
}

// Gäste von außen: Kalender, Schichtplan, „Neu“ und Meldungen über den Link sind gesperrt.
func TestBoardSecGuestGate(t *testing.T) {
	e, h, _ := newFinalEnv(t)
	e.warm()
	rt := h.GlobalDashboardRoutes()
	code := func(method, path, addr string) int {
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr = addr
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		return rec.Code
	}
	feed := "/feed/ticket/" + e.halle
	for _, p := range []string{"/calendar", "/shiftplan", "/unseen", feed} {
		if c := code("GET", p, "203.0.113.9:4000"); c != http.StatusForbidden {
			t.Errorf("%s von außen: %d", p, c)
		}
		ok := false
		h.boardGuestGate(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { ok = true })).ServeHTTP(httptest.NewRecorder(), func() *http.Request {
			r := httptest.NewRequest("GET", p, nil)
			r.RemoteAddr = boardInside
			return r
		}())
		if !ok {
			t.Errorf("%s im Haus gesperrt", p)
		}
	}
	if c := code("POST", feed, "203.0.113.9:4000"); c != http.StatusForbidden {
		t.Errorf("POST Feed von außen: %d", c)
	}
	e.setting(KeyBoardPublic, "off")
	if c := code("GET", "/calendar", boardInside); c != http.StatusForbidden {
		t.Errorf("board_public=off: %d", c)
	}
	// die Seite selbst zeigt dem Gast nur den Anmeldehinweis
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = boardInside
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "/login") || strings.Contains(rec.Body.String(), "global_dashboard") {
		t.Errorf("Seite für Gast ohne Sicht: %d", rec.Code)
	}
}

// Stundengrenze je Person; die gemeinsame Grenze ist davon getrennt.
func TestBoardSecHourlyLimits(t *testing.T) {
	key := fmt.Sprintf("u:test-%d", time.Now().UnixNano())
	now := time.Now()
	for i := 0; i < 30; i++ {
		if _, ok := boardCreateHourly.charge(key, now); !ok {
			t.Fatalf("Meldung %d abgewiesen", i+1)
		}
	}
	if _, ok := boardCreateHourly.charge(key, now); ok {
		t.Error("31. Meldung einer Person nicht begrenzt")
	}
	if _, ok := boardCreateHourly.charge(key+"x", now); !ok {
		t.Error("andere Person mitbegrenzt")
	}
}
