//go:build integration

// „Warten“ im Fertigstellen-Assistenten (completion_wait.go) gegen die Labor-Datenbank.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run CompletionWait ./internal/web/
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/core/users"
)

// data: die Angaben des Assistenten.
func data(m map[string]any) map[string]any {
	d, _ := m["data"].(map[string]any)
	return d
}

// completionCall: Anfrage an den Assistenten; board = mit Karte am Leitstand.
func (e *workMoveEnv) completionCall(method string, u *users.User, kind, id, body string, board bool) (int, map[string]any) {
	e.t.Helper()
	req := httptest.NewRequest(method, "/complete/"+kind+"/"+id, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(duedate.HeaderAnswer, "keep")
	rc := chi.NewRouteContext()
	rc.URLParams.Add("type", kind)
	rc.URLParams.Add("id", id)
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rc)
	if board {
		ctx = context.WithValue(ctx, boardCompleteKey{}, true)
	}
	req = withUser(req.WithContext(ctx), u)
	w := httptest.NewRecorder()
	if method == http.MethodGet {
		e.h.CompletionInfoWeb(w, req)
	} else {
		e.h.CompletionWeb(w, req)
	}
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

// Alle vier Arten: speichern wie „geht noch weiter“, Status „Wartet“ mit Wiedervorlage.
func TestCompletionWaitAllKinds(t *testing.T) {
	e := newWorkMoveEnv(t)
	infra := e.infra("WA Anlage ", "", "")
	cases := []struct{ kind, table, id string }{
		{"ticket", "tickets", e.ticket("Warten", "open", e.worker)},
		{"fault", "faults", e.id(`INSERT INTO faults (title, description, severity, status, created_by, assigned_to) VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid) RETURNING id::text`,
			"S "+e.sfx, e.other, e.worker)},
		{"task", "tasks", e.id(`INSERT INTO tasks (title, status, created_by, responsible_to) VALUES ($1, 'open', $2::uuid, $3::uuid) RETURNING id::text`,
			"A "+e.sfx, e.other, e.worker)},
		{"maintenance", "maintenance_tasks", e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, created_by, assigned_to)
			VALUES ($1, $2::uuid, 'low', 'open', now(), $3::uuid, $4::uuid) RETURNING id::text`, "W "+e.sfx, infra, e.other, e.worker)},
	}
	for i, c := range cases {
		e.cleanTicket(c.id)
		kind, id := c.kind, c.id
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM global_dashboard_actions WHERE ref_id = $1::uuid`, id)
		})

		code, info := e.completionCall(http.MethodGet, e.workerU, kind, id, "", false)
		if code != 200 || data(info)["can_wait"] != true || data(info)["waiting"] == true {
			t.Fatalf("%s Angaben: %d can_wait=%v waiting=%v", kind, code, data(info)["can_wait"], data(info)["waiting"])
		}
		// ohne Datum bzw. in der Vergangenheit: abgelehnt, nichts gebucht
		for _, until := range []string{"", waitDay(-1)} {
			code, m := e.completionCall(http.MethodPost, e.workerU, kind, id, `{"comment":"Ein Arbeitsschritt","minutes":15,"wait":true,"wait_until":"`+until+`"}`, false)
			if code != http.StatusBadRequest {
				t.Fatalf("%s Datum %q: %d %v", kind, until, code, m)
			}
		}
		if n := e.minutes(e.worker, kind, id); n != 0 {
			t.Fatalf("%s: trotz Ablehnung %d Minuten", kind, n)
		}

		body := `{"comment":"Teil bestellt","minutes":15,"finish":true,"wait":true,"wait_until":"` + waitDay(7) + `","wait_reason":"Lieferung"}`
		code, m := e.completionCall(http.MethodPost, e.workerU, kind, id, body, true)
		if code != 200 || m["success"] != true || m["closed"] != false || m["status"] != waitStatus || m["warning"] != nil {
			t.Fatalf("%s warten: %d %v", kind, code, m)
		}
		if s := e.status(c.table, id); s != waitStatus {
			t.Errorf("%s Status %q", kind, s)
		}
		if got := e.waitOf(c.table, id); got != waitDay(7)+"|Lieferung" {
			t.Errorf("%s Wiedervorlage %q", kind, got)
		}
		if n := e.minutes(e.worker, kind, id); n != 15 {
			t.Errorf("%s: %d Minuten, erwartet 15", kind, n)
		}
		if n := e.countQ(`SELECT COUNT(*)::int FROM global_dashboard_actions WHERE ref_id = $1::uuid AND action = 'wait' AND follow_up_date = $2::date`, id, waitDay(7)); n != 1 {
			t.Errorf("%s: %d Leitstand-Einträge", kind, n)
		}

		// wartet schon: nur Termin und Grund neu, Zeit kommt dazu
		code, info = e.completionCall(http.MethodGet, e.workerU, kind, id, "", false)
		if code != 200 || data(info)["waiting"] != true || data(info)["wait_until"] != waitDay(7) || data(info)["wait_reason"] != "Lieferung" {
			t.Errorf("%s Angaben wartend: %d %v %v %v", kind, code, data(info)["waiting"], data(info)["wait_until"], data(info)["wait_reason"])
		}
		// die erste Buchung liegt auf „jetzt“ – in die Vergangenheit schieben (keine Überschneidung)
		e.exec(`UPDATE time_entries SET started_at = started_at - make_interval(days => $3), ended_at = ended_at - make_interval(days => $3)
			WHERE user_id = $1::uuid AND ref_id = $2::uuid`, e.worker, id, 2*i+1)
		code, m = e.completionCall(http.MethodPost, e.workerU, kind, id, `{"comment":"noch nicht da","minutes":5,"wait":true,"wait_until":"`+waitDay(14)+`"}`, false)
		if code != 200 || m["success"] != true || m["warning"] != nil {
			t.Fatalf("%s weiter warten: %d %v", kind, code, m)
		}
		if got := e.waitOf(c.table, id); got != waitDay(14)+"|" {
			t.Errorf("%s neue Wiedervorlage %q", kind, got)
		}
		if n := e.minutes(e.worker, kind, id); n != 20 {
			t.Errorf("%s: %d Minuten, erwartet 20", kind, n)
		}
		e.exec(`UPDATE time_entries SET started_at = started_at - make_interval(days => $3), ended_at = ended_at - make_interval(days => $3)
			WHERE user_id = $1::uuid AND ref_id = $2::uuid AND started_at > now() - interval '12 hours'`, e.worker, id, 2*i+2)
	}
}

// Rechte wie beim Setzen auf „Wartet“: Bearbeiten-Recht oder beteiligt; nicht mit Spalte kombinierbar.
func TestCompletionWaitRefused(t *testing.T) {
	e := newWorkMoveEnv(t)
	until := waitDay(3)
	body := `{"comment":"Ein Arbeitsschritt","minutes":15,"wait":true,"wait_until":"` + until + `"}`

	// ohne Bearbeiten-Recht für Störungen: die fremde Störung gehört ihm nicht
	e.grant(e.worker, "faults.edit", "", false)
	e.warm()
	foreign := e.id(`INSERT INTO faults (title, description, severity, status, created_by, assigned_to) VALUES ($1, '', 'low', 'detected', $2::uuid, $2::uuid) RETURNING id::text`, "SF "+e.sfx, e.other)
	e.cleanTicket(foreign)
	if code, info := e.completionCall(http.MethodGet, e.workerU, "fault", foreign, "", false); code == 200 && data(info)["can_wait"] == true {
		t.Error("unbeteiligt ohne Recht: Warten angeboten")
	}
	if code, m := e.completionCall(http.MethodPost, e.workerU, "fault", foreign, body, false); code != http.StatusForbidden {
		t.Errorf("unbeteiligt ohne Recht: %d %v", code, m)
	}

	mine := e.ticket("Meins", "open", e.worker)
	e.cleanTicket(mine)
	both := `{"comment":"Ein Arbeitsschritt","minutes":15,"wait":true,"target":"pending","wait_until":"` + until + `"}`
	if code, m := e.completionCall(http.MethodPost, e.workerU, "ticket", mine, both, false); code != http.StatusBadRequest {
		t.Errorf("Warten und Spalte zugleich: %d %v", code, m)
	}
	if s := e.status("faults", foreign); s != "detected" {
		t.Errorf("Störung Status %q", s)
	}
	if s := e.status("tickets", mine); s != "open" {
		t.Errorf("Status %q", s)
	}
	for _, id := range []string{foreign, mine} {
		if n := e.countQ(`SELECT COUNT(*)::int FROM time_entries WHERE ref_id = $1::uuid`, id); n != 0 {
			t.Errorf("%d Zeiten trotz Ablehnung", n)
		}
	}

	infra := e.infra("WA Anlage ", "", "")
	later := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, created_by, assigned_to)
		VALUES ($1, $2::uuid, 'low', 'open', now() + interval '30 days', $3::uuid, $4::uuid) RETURNING id::text`, "WL "+e.sfx, infra, e.other, e.worker)
	e.cleanTicket(later)
	if code, m := e.completionCall(http.MethodPost, e.workerU, "maintenance", later, body, false); code != http.StatusConflict {
		t.Errorf("anstehende Wartung: %d %v", code, m)
	}
	if n := e.minutes(e.worker, "maintenance", later); n != 0 {
		t.Errorf("anstehend: %d Minuten gebucht", n)
	}
}
