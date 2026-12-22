//go:build integration

// Stillstandszeit im Fertigmelde-Assistenten der Störung (completion_downtime.go) gegen die Labor-Datenbank.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run CompletionDowntime ./internal/web/
package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// cdEnv: Umgebung mit einer Anlage und Hilfen für Störungen mit eigener Buchungsstunde.
type cdEnv struct {
	*workMoveEnv
	infra string
	slot  int
}

func newCDEnv(t *testing.T) *cdEnv {
	e := &cdEnv{workMoveEnv: newWorkMoveEnv(t)}
	e.infra = e.workMoveEnv.infra("CD Anlage ", "", "")
	t.Cleanup(func() { // läuft vor dem Löschen der Anlage (LIFO)
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE infrastructure_id = $1::uuid`, e.infra)
		_, _ = e.pool.Exec(bg, `DELETE FROM downtimes WHERE infrastructure_id = $1::uuid`, e.infra)
		_, _ = e.pool.Exec(bg, `DELETE FROM infra_downtime_reasons WHERE infrastructure_id = $1::uuid`, e.infra)
		_, _ = e.pool.Exec(bg, `DELETE FROM downtime_reasons WHERE key LIKE 'cd_%'||$1`, e.sfx)
	})
	return e
}

// fault legt eine Störung des Arbeiters an (mit Anlage oder ohne).
func (e *cdEnv) fault(withInfra bool) string {
	infra := ""
	if withInfra {
		infra = e.infra
	}
	id := e.id(`INSERT INTO faults (title, description, severity, status, created_by, assigned_to, infrastructure_id)
		VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid, NULLIF($4, '')::uuid) RETURNING id::text`, "CD "+e.sfx, e.other, e.worker, infra)
	e.cleanTicket(id)
	return id
}

// body: Antwort des Assistenten mit eigener Buchungsstunde (keine Überschneidung zwischen den Störungen).
func (e *cdEnv) body(extra map[string]any) string {
	e.slot++
	m := map[string]any{"comment": "Pumpe getauscht", "minutes": 5, "no_parts": true, "finish": true,
		"start": time.Now().Add(-time.Duration(e.slot+1) * 2 * time.Hour).Format("2006-01-02T15:04")}
	for k, v := range extra {
		m[k] = v
	}
	return completionBody(m)
}

func (e *cdEnv) downtimes(fault string) int {
	return e.countQ(`SELECT count(*)::int FROM downtimes WHERE fault_id = $1::uuid`, fault)
}

func TestCompletionDowntime(t *testing.T) {
	e := newCDEnv(t)
	e.grant(e.worker, permDowntimeEdit, "", true)
	e.warm()

	// leer und 0: Störung wird gelöst, es entsteht nichts
	for i, extra := range []map[string]any{nil, {"downtime_min": 0}} {
		f := e.fault(true)
		code, m := e.completionCall(http.MethodPost, e.workerU, "fault", f, e.body(extra), false)
		if code != http.StatusOK || m["closed"] != true || m["warning"] != nil {
			t.Fatalf("Fall %d: %d %v", i, code, m)
		}
		if n := e.downtimes(f); n != 0 {
			t.Errorf("Fall %d: %d Stillstände, erwartet 0", i, n)
		}
	}

	// Angaben des Assistenten: Feld da, keine Gründe, kein vorhandener Stillstand
	f := e.fault(true)
	code, info := e.completionCall(http.MethodGet, e.workerU, "fault", f, "", false)
	dt, _ := data(info)["downtime"].(map[string]any)
	if code != http.StatusOK || dt == nil || dt["existing"] != nil {
		t.Fatalf("Angaben: %d %v", code, data(info))
	}

	// 30 Minuten: ein Stillstand, Ende = Fertigmelden, Beginn = Ende minus 30 min
	before := time.Now().Add(-2 * time.Second)
	code, m := e.completionCall(http.MethodPost, e.workerU, "fault", f, e.body(map[string]any{"downtime_min": 30}), false)
	after := time.Now().Add(2 * time.Second)
	if code != http.StatusOK || m["closed"] != true || m["warning"] != nil || !strings.Contains(fmt.Sprint(m["message"]), "Stillstand von") {
		t.Fatalf("30 min: %d %v", code, m)
	}
	var infra, origin, by string
	var start, end time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT infrastructure_id::text, origin, COALESCE(created_by::text, ''), started_at, ended_at FROM downtimes WHERE fault_id = $1::uuid`, f).
		Scan(&infra, &origin, &by, &start, &end))
	if infra != e.infra || origin != "manual" || by != e.worker {
		t.Errorf("Stillstand: Anlage %s Herkunft %s von %s", infra, origin, by)
	}
	if d := end.Sub(start); d != 30*time.Minute {
		t.Errorf("Dauer %v, erwartet 30 min", d)
	}
	if end.Before(before) || end.After(after) {
		t.Errorf("Ende %v liegt nicht beim Fertigmelden (%v – %v)", end, before, after)
	}
	if s := e.status("faults", f); s != "resolved" {
		t.Errorf("Störung %q", s)
	}

	// vorhandener Stillstand: dessen Dauer wird gezeigt, kein zweiter (auch nicht archiviert)
	g := e.fault(true)
	e.exec(`INSERT INTO downtimes (infrastructure_id, reason_name, started_at, ended_at, origin, fault_id)
		VALUES ($1::uuid, 'Abgleich', now() - interval '5 days', now() - interval '5 days' + interval '45 minutes', 'sync', $2::uuid)`, e.infra, g)
	_, info = e.completionCall(http.MethodGet, e.workerU, "fault", g, "", false)
	ex, _ := func() (map[string]any, bool) { d, _ := data(info)["downtime"].(map[string]any); x, ok := d["existing"].(map[string]any); return x, ok }()
	if ex == nil || ex["minutes"] != float64(45) {
		t.Errorf("vorhandener Stillstand nicht angezeigt: %v", data(info)["downtime"])
	}
	code, m = e.completionCall(http.MethodPost, e.workerU, "fault", g, e.body(map[string]any{"downtime_min": 60}), false)
	if code != http.StatusOK || m["closed"] != true || m["warning"] == nil {
		t.Fatalf("vorhanden: %d %v", code, m)
	}
	if n := e.downtimes(g); n != 1 {
		t.Errorf("vorhanden: %d Stillstände, erwartet 1", n)
	}

	// Überschneidung mit einem laufenden Stillstand der Anlage: kein zweiter, Fertigmeldung gilt
	e.exec(`INSERT INTO downtimes (infrastructure_id, reason_name, started_at, origin) VALUES ($1::uuid, 'Läuft', now() - interval '1 hour', 'manual')`, e.infra)
	h := e.fault(true)
	code, m = e.completionCall(http.MethodPost, e.workerU, "fault", h, e.body(map[string]any{"downtime_min": 30}), false)
	if code != http.StatusOK || m["closed"] != true || m["warning"] == nil || e.downtimes(h) != 0 {
		t.Errorf("Überschneidung: %d %v, %d Stillstände", code, m, e.downtimes(h))
	}
	if s := e.status("faults", h); s != "resolved" {
		t.Errorf("Überschneidung: Störung %q", s)
	}
	e.exec(`DELETE FROM downtimes WHERE infrastructure_id = $1::uuid AND fault_id IS NULL`, e.infra)

	// ungültige Dauer: abgelehnt, nichts gebucht, Störung offen
	for _, bad := range []int{-5, completionDowntimeMaxMin + 1} {
		k := e.fault(true)
		code, m = e.completionCall(http.MethodPost, e.workerU, "fault", k, e.body(map[string]any{"downtime_min": bad}), false)
		if code != http.StatusBadRequest || e.status("faults", k) != "detected" || e.minutes(e.worker, "fault", k) != 0 {
			t.Errorf("Dauer %d: %d %v", bad, code, m)
		}
	}

	// Grund: nur einer, der an der Anlage gilt (die Stillstände von oben liegen im selben Zeitraum – weg damit)
	e.exec(`DELETE FROM downtimes WHERE infrastructure_id = $1::uuid`, e.infra)
	reason := e.id(`INSERT INTO downtime_reasons (key, name, sort, active) VALUES ('cd_'||$1, 'CD Grund', 9000, true) RETURNING id::text`, e.sfx)
	other := e.id(`INSERT INTO downtime_reasons (key, name, sort, active) VALUES ('cd_x'||$1, 'CD Fremd', 9001, true) RETURNING id::text`, e.sfx)
	e.exec(`INSERT INTO infra_downtime_reasons (infrastructure_id, reason_id) VALUES ($1::uuid, $2::uuid)`, e.infra, reason)
	k := e.fault(true)
	code, m = e.completionCall(http.MethodPost, e.workerU, "fault", k, e.body(map[string]any{"downtime_min": 20, "downtime_reason": other}), false)
	if code != http.StatusBadRequest || e.status("faults", k) != "detected" {
		t.Errorf("fremder Grund: %d %v", code, m)
	}
	code, m = e.completionCall(http.MethodPost, e.workerU, "fault", k, e.body(map[string]any{"downtime_min": 20, "downtime_reason": reason}), false)
	if code != http.StatusOK || m["warning"] != nil {
		t.Fatalf("Grund: %d %v", code, m)
	}
	if got := e.id(`SELECT reason_name FROM downtimes WHERE fault_id = $1::uuid`, k); got != "CD Grund" {
		t.Errorf("Grund %q", got)
	}

	// Störung ohne Anlage: kein Feld, mit Dauer abgelehnt
	n := e.fault(false)
	_, info = e.completionCall(http.MethodGet, e.workerU, "fault", n, "", false)
	if data(info)["downtime"] != nil {
		t.Errorf("ohne Anlage: Feld angeboten %v", data(info)["downtime"])
	}
	code, m = e.completionCall(http.MethodPost, e.workerU, "fault", n, e.body(map[string]any{"downtime_min": 30}), false)
	if code != http.StatusBadRequest || e.status("faults", n) != "detected" {
		t.Errorf("ohne Anlage: %d %v", code, m)
	}
	// ohne Dauer geht sie wie bisher
	if code, m = e.completionCall(http.MethodPost, e.workerU, "fault", n, e.body(nil), false); code != http.StatusOK || m["closed"] != true {
		t.Errorf("ohne Anlage, ohne Dauer: %d %v", code, m)
	}
}

// Ohne das Recht „Stillstände bearbeiten“: kein Feld, mit Dauer abgelehnt (Störung bleibt offen, nichts gebucht).
func TestCompletionDowntimeNeedsRight(t *testing.T) {
	e := newCDEnv(t)
	e.grant(e.worker, permDowntimeEdit, "", false)
	e.warm()
	f := e.fault(true)
	_, info := e.completionCall(http.MethodGet, e.workerU, "fault", f, "", false)
	if data(info)["downtime"] != nil {
		t.Errorf("ohne Recht: Feld angeboten %v", data(info)["downtime"])
	}
	code, m := e.completionCall(http.MethodPost, e.workerU, "fault", f, e.body(map[string]any{"downtime_min": 30}), false)
	if code != http.StatusForbidden || e.status("faults", f) != "detected" || e.minutes(e.worker, "fault", f) != 0 || e.downtimes(f) != 0 {
		t.Errorf("ohne Recht: %d %v", code, m)
	}
	// ohne Dauer ist das Fertigmelden wie bisher möglich
	if code, m = e.completionCall(http.MethodPost, e.workerU, "fault", f, e.body(nil), false); code != http.StatusOK || m["closed"] != true {
		t.Errorf("ohne Recht, ohne Dauer: %d %v", code, m)
	}
}
