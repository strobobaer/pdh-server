//go:build integration

// Angemeldet scannen (scan_widget.go) und die strenge Fertigmelde-Regel an Tafel und Schnittstelle (scan_jump.go)
// gegen die Labor-Datenbank.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'ScanWidget|ScanGate' ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// scanEnv: Umgebung mit Instandhaltung, Außenstehendem und Sprung-Sitzungen.
func scanEnv(t *testing.T) *wfEnv {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.h.jwtSecret = "test-geheim"
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-geheim", 1)
	scanTeamForget()
	t.Cleanup(scanTeamForget)
	return e
}

// scanUser: Person mit Abschluss-Recht für Tickets, in der Abteilung dept (leer = keine).
func (e *wfEnv) scanUser(name, dept string, perms ...string) *users.User {
	e.t.Helper()
	u := e.roleUser(name, "")
	e.exec(`UPDATE users SET department_id = NULLIF($2,'')::uuid WHERE id = $1::uuid`, u.ID, dept)
	for _, p := range perms {
		e.grant(u.ID, p, "", true)
	}
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE created_by = $1::uuid`, u.ID)
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE created_by = $1::uuid`, u.ID)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE created_by = $1::uuid`, u.ID)
	})
	return u
}

// Tafel und Schnittstelle: in einer Sprung-Sitzung nur mit der strengen Regel, sonst bleibt alles wie es war.
func TestScanGateBoardAndAPI(t *testing.T) {
	e := scanEnv(t)
	inst := e.instandhaltung()
	id := e.ticketAt("SW Vorgang", "open", e.infraA)
	perms := []string{"tickets.edit", "tickets.resolve", permWorkBoardMove}
	outsider := e.scanUser("swout", "", perms...)
	maint := e.scanUser("swmaint", inst, perms...)
	e.warm()

	// Tafel: workMoveOne
	denied := func(u *users.User, jump bool) bool {
		req := withUser(httptest.NewRequest("POST", "/work/ticket/"+id+"/move", nil), u)
		if jump {
			req = e.jumpReq(req, u)
		}
		out := e.h.workMoveOne(req, workKinds["ticket"], id, workMoveDone, waitSpec{}, false)
		return out.err != nil && out.err.Error() == msgScanFinishDenied
	}
	if !denied(outsider, true) {
		t.Error("Tafel: Sprung-Sitzung ohne Instandhaltung darf nicht fertigmelden")
	}
	if denied(maint, true) {
		t.Error("Tafel: Instandhaltung in der Sprung-Sitzung abgewiesen")
	}
	if denied(outsider, false) {
		t.Error("Tafel: normale Sitzung wird von der Sprung-Regel behindert")
	}
	// auch das Sammel-Verschieben läuft über dieselbe Prüfung
	bulk := e.h.workMoveOne(e.jumpReq(withUser(httptest.NewRequest("POST", "/work/ticket/move", nil), outsider), outsider), workKinds["ticket"], id, workMoveDone, waitSpec{}, true)
	if bulk.code != http.StatusForbidden || bulk.err == nil || bulk.err.Error() != msgScanFinishDenied {
		t.Errorf("Sammel-Verschieben: %+v", bulk)
	}

	// Schnittstelle: /api/v1/tickets/{id}/resolve und /status (Rechte-Sperre PermissionGateMiddleware)
	reached := 0
	gate := e.h.PermissionGateMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached++ }))
	call := func(u *users.User, path string, jump bool) int {
		r := httptest.NewRequest("POST", path, strings.NewReader("{}"))
		if jump {
			r = e.jumpReq(r, u) // Sitzungs-Cookie und Sprung-Merker
		} else {
			for _, c := range scanTestReq(t, e.h, "POST", u.ID).Cookies() {
				r.AddCookie(c)
			}
		}
		w := httptest.NewRecorder()
		gate.ServeHTTP(w, r)
		return w.Code
	}
	for _, p := range []string{"/api/v1/tickets/" + id + "/resolve", "/api/v1/tickets/" + id + "/status"} {
		before := reached
		if c := call(outsider, p, true); c != http.StatusForbidden || reached != before {
			t.Errorf("%s Sprung-Sitzung ohne Instandhaltung: %d", p, c)
		}
		if c := call(maint, p, true); c != 200 || reached != before+1 {
			t.Errorf("%s Sprung-Sitzung mit Instandhaltung: %d", p, c)
		}
		if c := call(outsider, p, false); c != 200 || reached != before+2 {
			t.Errorf("%s normale Sitzung bleibt unberührt: %d", p, c)
		}
	}
	// Kommentare an der Schnittstelle sind kein Fertigmelden: auch in der Sprung-Sitzung frei
	before := reached
	if c := call(outsider, "/api/v1/tickets/"+id+"/comments", true); c != 200 || reached != before+1 {
		t.Errorf("Kommentar in der Sprung-Sitzung: %d", c)
	}
}

// Auswahl nach dem Scannen: nur mit ?scan=1, Knöpfe nur mit Recht.
func TestScanWidgetView(t *testing.T) {
	e := scanEnv(t)
	inst := e.instandhaltung()
	id := e.ticketAt("SV Vorgang", "open", e.infraA)
	maint := e.scanUser("svmaint", inst, "tickets.edit", "tickets.resolve", "tickets.view", "faults.view")
	reader := e.scanUser("svread", "", "tickets.view")
	e.warm()
	groups := []assetOpenGroup{
		{Key: "fault", NewLabel: "Störung melden", NewURL: "/assignments/new?type=fault&infra=" + e.infraA},
		{Key: "ticket", NewLabel: "Ticket", NewURL: "/assignments/new?type=ticket&infra=" + e.infraA,
			Items: []assetOpenItem{{ID: id, Title: "SV Vorgang", StatusLabel: "Offen", StatusClass: "b-blue"}}},
		{Key: "task", NewLabel: "Aufgabe", Items: []assetOpenItem{{ID: id, Title: "Aufgabe darf nicht erscheinen"}}},
	}
	get := func(u *users.User, q string) scanView {
		return e.h.scanViewFor(withUser(httptest.NewRequest("GET", "/a/"+e.infraA+q, nil), u), e.infraA, groups)
	}
	if v := get(maint, ""); v.On || len(v.Items) != 0 {
		t.Errorf("ohne ?scan=1 keine Auswahl: %+v", v)
	}
	v := get(maint, "?scan=1")
	if !v.On || len(v.Items) != 1 || v.Items[0].ID != id || v.Items[0].Kind != "ticket" {
		t.Fatalf("Auswahl: %+v", v)
	}
	if !v.Items[0].CanFinish || !v.Items[0].CanComment {
		t.Errorf("Instandhaltung: %+v", v.Items[0])
	}
	if v.NewFaultURL == "" || v.NewTicketURL == "" {
		t.Errorf("Neu-Assistent: %+v", v)
	}
	if !v.ReportTicket {
		t.Errorf("kurze Meldung (Ticket) fehlt: %+v", v)
	}
	// Person ohne Abschluss-Recht und ohne Instandhaltung: kein Fertigmelden
	if r := get(reader, "?scan=1"); len(r.Items) != 1 || r.Items[0].CanFinish {
		t.Errorf("Leser darf nicht fertigmelden: %+v", r.Items)
	}
}

// Kurze Meldung im eigenen Namen: Ersteller ist die Person, Recht, Eingaben und Betrachter-Rolle werden geprüft.
func TestScanWidgetReport(t *testing.T) {
	e := scanEnv(t)
	u := e.scanUser("srrep", "", "tickets.view", "faults.view")
	noRight := e.scanUser("srnone", "")
	e.exec(`DELETE FROM role_permissions WHERE role_id = (SELECT id FROM roles WHERE key = $1)`, string(noRight.Role)) // wirklich ohne Recht
	viewer := &users.User{ID: u.ID, Role: "viewer", Username: "v"}
	e.warm()
	post := func(who *users.User, asset string, body map[string]any) (int, map[string]any) {
		b, _ := json.Marshal(body)
		r := httptest.NewRequest("POST", "/a/"+asset+"/report", strings.NewReader(string(b)))
		r.Header.Set("Content-Type", "application/json")
		if who != nil {
			r = withUser(r, who)
		}
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", asset)
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc))
		w := httptest.NewRecorder()
		e.h.AssetReportWeb(w, r)
		var m map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &m)
		return w.Code, m
	}
	good := map[string]any{"type": "ticket", "text": "Pumpe tropft am Flansch", "kind": "mechanical", "state": "running"}
	code, m := post(u, e.infraA, good)
	if code != 200 || m["success"] != true {
		t.Fatalf("Ticket: %d %v", code, m)
	}
	if n := e.count(`SELECT COUNT(*) FROM tickets WHERE id = $1::uuid AND created_by = $2::uuid AND infrastructure_id = $3::uuid AND description LIKE '%Pumpe tropft%'`, m["id"], u.ID, e.infraA); n != 1 {
		t.Errorf("Ticket auf den Namen der Person an der Anlage: %d", n)
	}
	stop := map[string]any{"type": "fault", "text": "Antrieb steht", "kind": "electrical", "state": "stopped"}
	code, m = post(u, e.infraA, stop)
	if code != 200 || m["success"] != true {
		t.Fatalf("Störung: %d %v", code, m)
	}
	if n := e.count(`SELECT COUNT(*) FROM faults WHERE id = $1::uuid AND created_by = $2::uuid AND infrastructure_id = $3::uuid`, m["id"], u.ID, e.infraA); n != 1 {
		t.Errorf("Störung auf den Namen der Person: %d", n)
	}
	for name, c := range map[string]struct {
		who   *users.User
		asset string
		body  map[string]any
		want  int
	}{
		"ohne Anmeldung":        {nil, e.infraA, good, 404},
		"ohne Recht":            {noRight, e.infraA, good, 403},
		"Betrachter":            {viewer, e.infraA, good, 403},
		"unbekannte Anlage":     {u, "33333333-3333-4333-8333-333333333333", good, 403},
		"Art Aufgabe":           {u, e.infraA, map[string]any{"type": "task", "text": "abc", "kind": "mechanical", "state": "running"}, 400},
		"zu kurzer Text":        {u, e.infraA, map[string]any{"type": "ticket", "text": "ab", "kind": "mechanical", "state": "running"}, 400},
		"fehlende Fehlerart":    {u, e.infraA, map[string]any{"type": "ticket", "text": "abcd", "state": "running"}, 400},
		"fehlender Zustand":     {u, e.infraA, map[string]any{"type": "ticket", "text": "abcd", "kind": "mechanical"}, 400},
		"keine IT-Asset-Anlage": {u, "zz", good, 404},
	} {
		if code, m := post(c.who, c.asset, c.body); code != c.want || m["success"] == true {
			t.Errorf("%s: %d %v, erwartet %d", name, code, m, c.want)
		}
	}
}
