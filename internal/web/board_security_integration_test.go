//go:build integration

// Sicherheitspaket 2 (Leitstand): Aktionen und Anlegen brauchen einen Nachweis und Recht am Vorgang,
// die Tafel zeigt Gästen nur das Nötigste.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestBoardSec ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
