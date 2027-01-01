//go:build integration

// Rundgänge am Anlagenterminal: Aufträge, deren Bereich woanders liegt, an ihrer Station zeigen; „Unterbrechen“ statt
// „Warten“ (terminal_rundgang.go). Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TerminalRound' ./internal/web/
package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

type roundEnv struct {
	*lsEnv
	hall, task string
}

// newRoundEnv: Rundgang durch eine fremde Halle mit drei Stationen, die zweite gehört zur Anlage des Terminals.
func newRoundEnv(t *testing.T, grantMaint bool) *roundEnv {
	t.Helper()
	x := &roundEnv{lsEnv: newLsEnv(t, grantMaint)}
	x.hall = x.e.infra("RGHalle", x.otherDept, "")
	x.task = x.mkMaint("RG-Rundgang", x.hall, time.Now().Add(-48*time.Hour))
	for i, st := range []string{x.foreign, x.sub, x.hall} {
		x.e.exec(`INSERT INTO maintenance_task_steps (task_id, station_infra_id, checklist_name, sort_order, label) VALUES ($1::uuid, $2::uuid, 'Sicht', $3, 'Leckage')`, x.task, st, i+1)
	}
	r := chi.NewRouter()
	r.Use(x.h.authMiddleware)
	x.h.terminalRoutes(r)
	r.Get("/complete/{type}/{id}", x.h.CompletionInfoWeb)
	r.Post("/complete/{type}/{id}", x.h.CompletionWeb)
	r.Post("/complete/{type}/{id}/steps/{stepID}", x.h.CompletionStepWeb)
	r.Get("/complete/{type}/{id}/pause", x.h.MaintPauseInfoWeb)
	r.Post("/complete/{type}/{id}/pause", x.h.MaintPauseWeb)
	x.mux2 = r
	return x
}

func (x *roundEnv) wizItem(t *testing.T) *terminalVorgItemJSON {
	t.Helper()
	return vorgFind(vorgWizData(t, x.req("GET", "/terminal/assistent/wartung", nil, x.devCookie, nil)).Vorg.Items, x.task)
}

type roundToken struct {
	Token, Only, Person string
	Card                bool
	Stations            []string
}

func (x *roundEnv) token(t *testing.T, path string, extra url.Values) roundToken {
	t.Helper()
	rec := x.postBar(path, "maintenance", x.task, extra)
	var out roundToken
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.Token == "" {
		t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
	}
	return out
}

func (x *roundEnv) call(tok, method, path, body string) (int, map[string]any) {
	req := httptest.NewRequest(method, "/complete/maintenance/"+x.task+path, bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(x.devCookie)
	rec := httptest.NewRecorder()
	x.mux2.ServeHTTP(rec, req)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return rec.Code, m
}

func TestTerminalRoundAtStation(t *testing.T) {
	x := newRoundEnv(t, true)
	x.pdhEnv.card(x.card)
	it := x.wizItem(t)
	if it == nil || it.Here != "Station 2 von 3 hier" || len(it.Stations) != 1 || it.Stations[0] != x.sub || !strings.Contains(it.Path, "VGUnter") || !it.CanAct {
		t.Fatalf("Rundgang am Terminal seiner Station: %+v", it)
	}
	if body := x.bar("", x.devCookie); !strings.Contains(body, "Station 2 von 3 hier") {
		t.Error("Leiste ohne den Rundgang")
	}
	// keine Station hier: nicht zu sehen und nicht zu bedienen
	x.e.exec(`UPDATE maintenance_task_steps SET station_infra_id = $2::uuid WHERE task_id = $1::uuid AND station_infra_id = $3::uuid`, x.task, x.foreign, x.sub)
	if it := x.wizItem(t); it != nil {
		t.Errorf("Rundgang ohne Station hier: %+v", it)
	}
	if rec := x.postBar("/terminal/vorgaenge/start", "maintenance", x.task, url.Values{"people": {x.card}}); rec.Code != http.StatusNotFound {
		t.Errorf("starten ohne Station hier: %d", rec.Code)
	}
}

// Ohne Karte zählt das Recht des Terminals in der Abteilung des Auftrags; „Freier Terminal-Benutzer“ hilft dort nicht.
func TestTerminalRoundRights(t *testing.T) {
	x := newRoundEnv(t, false)
	x.e.grant(x.term, "maintenance.view", "", true)
	x.e.exec(`UPDATE users SET terminal_free = true WHERE id = $1::uuid`, x.term)
	x.e.warm()
	start := func(who string) int {
		return x.postBar("/terminal/vorgaenge/start", "maintenance", x.task, url.Values{"people": {who}}).Code
	}
	if c := start(x.anna); c != http.StatusForbidden {
		t.Errorf("freies Terminal startet Rundgang einer fremden Abteilung: %d", c)
	}
	x.e.grant(x.term, "maintenance.edit", x.dept, true)
	x.e.warm()
	if c := start(x.anna); c != http.StatusForbidden {
		t.Errorf("Recht nur in der eigenen Abteilung: %d", c)
	}
	x.e.exec(`UPDATE user_permissions SET department_id = $2::uuid WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = 'maintenance.edit')`, x.term, x.otherDept)
	x.e.warm()
	if c := start(x.anna); c != http.StatusSeeOther {
		t.Errorf("Recht in der Abteilung des Auftrags: %d", c)
	}
}

// Titel und Zuständige eines Rundgangs aus einer fremden Abteilung zeigt das Terminal nur mit Ansichtsrecht dort –
// des Terminals oder der Karte.
func TestTerminalRoundSight(t *testing.T) {
	x := newRoundEnv(t, false)
	view := func(uid, dept string) { // "" = überall
		x.e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = 'maintenance.view')`, uid)
		x.e.grant(uid, "maintenance.view", dept, true)
		x.e.warm()
	}
	shown := func() bool { return strings.Contains(x.bar("", x.devCookie), "RG-Rundgang") }
	view(x.term, x.dept)
	if shown() {
		t.Error("Ansichtsrecht nur in der eigenen Abteilung: der fremde Rundgang darf nicht dastehen")
	}
	view(x.term, "")
	if !shown() {
		t.Error("mit Ansichtsrecht überall fehlt der Rundgang")
	}
	view(x.term, x.dept)
	view(x.card, x.otherDept)
	x.pdhEnv.card(x.card)
	if !shown() {
		t.Error("mit Ansichtsrecht der Karte fehlt der Rundgang")
	}
	view(x.card, x.dept)
	if shown() {
		t.Error("Karte ohne Sicht auf die fremde Abteilung")
	}
}

func TestTerminalRoundPause(t *testing.T) {
	x := newRoundEnv(t, true)
	x.pdhEnv.card(x.card)
	if rec := x.postBar("/terminal/vorgaenge/unterbrechen", "maintenance", x.task, nil); rec.Code != http.StatusConflict {
		t.Errorf("unterbrechen ohne Beginn: %d", rec.Code)
	}
	if rec := x.postBar("/terminal/vorgaenge/start", "maintenance", x.task, url.Values{"people": {x.card}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("start: %d %s", rec.Code, rec.Body.String())
	}
	if it := x.wizItem(t); it == nil || !it.Check || it.Group != "work" {
		t.Fatalf("laufender Rundgang: %+v", it)
	}
	if rec := x.postBar("/terminal/vorgaenge/warten", "maintenance", x.task, nil); rec.Code != http.StatusConflict || x.status("maintenance_tasks", x.task) != "in_progress" {
		t.Errorf("warten trotz Checkliste: %d", rec.Code)
	}
	if rec := x.postBar("/terminal/vorgaenge/unterbrechen", "fault", x.fault, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("Störung unterbrechen: %d", rec.Code)
	}
	tok := x.token(t, "/terminal/vorgaenge/unterbrechen", nil)
	if tok.Only != "pause" || !tok.Card || tok.Person != x.card || len(tok.Stations) != 1 {
		t.Errorf("Antwort: %+v", tok)
	}
	// das Token öffnet nur „Unterbrechen“
	if c, _ := x.call(tok.Token, "GET", "", ""); c != http.StatusUnauthorized {
		t.Errorf("Abschluss mit dem Unterbrechen-Token: %d", c)
	}
	if c, m := x.call(tok.Token, "GET", "/pause", ""); c != 200 {
		t.Fatalf("Auskunft: %d %v", c, m)
	}
	c, m := x.call(tok.Token, "POST", "/pause", `{"once":"abcdefabcdefabcdefabcdefabcdef12","minutes":5,"note":"Kran gesperrt"}`)
	if c != 200 || m["success"] != true {
		t.Fatalf("Unterbrechen: %d %v", c, m)
	}
	if st := x.status("maintenance_tasks", x.task); st != "pending" {
		t.Errorf("Status: %s", st)
	}
	if it := x.wizItem(t); it == nil || it.Group != "wait" || !strings.Contains(it.Wait, "nterbrochen") || strings.Contains(it.Wait, "Kran") {
		t.Errorf("unterbrochener Rundgang: %+v", it)
	}
}

// Ein Token, das nicht mehr gilt, läuft nie unter der Sitzung des Geräts weiter: 401, damit der Assistent ein neues holt.
func TestTerminalRoundTokenEnded(t *testing.T) {
	x := newRoundEnv(t, true)
	x.pdhEnv.card(x.card)
	x.postBar("/terminal/vorgaenge/start", "maintenance", x.task, url.Values{"people": {x.card}})
	old := x.token(t, "/terminal/vorgaenge/beenden", nil)
	if c, _ := x.call(old.Token, "GET", "", ""); c != 200 {
		t.Fatalf("frisches Token: %d", c)
	}
	neu := x.token(t, "/terminal/vorgaenge/beenden", nil) // löst das alte ab
	if c, m := x.call(old.Token, "GET", "", ""); c != 401 || m["code"] != "token" {
		t.Errorf("abgelöstes Token: %d %v", c, m)
	}
	x.e.exec(`DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, x.term)
	if c, m := x.call(neu.Token, "GET", "", ""); c != 401 || m["code"] != "token" {
		t.Errorf("Karte abgemeldet: %d %v", c, m)
	}
}
