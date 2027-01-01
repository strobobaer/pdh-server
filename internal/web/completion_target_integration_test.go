//go:build integration

package web

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"pdh/internal/modules/faults"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tasks"
)

// Board per Ziehen ohne work.board_move: der Assistent mit Ziel-Spalte
// speichert Zeit und Kommentar und verschiebt erst dann – ohne Material.
func TestCompletionTargetMove(t *testing.T) {
	e := rcWebSetup(t)
	e.h.faults = faults.NewService(faults.NewRepository(e.pool), nil)
	e.h.tasks = tasks.NewService(tasks.NewRepository(e.pool))
	e.h.maint = maintenance.NewService(maintenance.NewRepository(e.pool))
	post := func(typ, id, body string) (int, string) {
		w := e.call(e.h.CompletionWeb, body, "application/json", map[string]string{"type": typ, "id": id})
		return w.Code, w.Body.String()
	}
	status := func(table, id string) string {
		var s string
		if err := e.pool.QueryRow(e.ctx, `SELECT status::text FROM `+table+` WHERE id = $1::uuid`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	cleanup := func(table, id string) {
		t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM `+table+` WHERE id = $1::uuid`, id) })
	}

	// Zeit 1: Dieselbe Person darf sich nicht überschneiden – jede gebuchte Zeit bekommt ihren eigenen Platz
	// (recentSlot; vorher alle „jetzt“ und damit überlappend; der Assistent lehnt das zu Recht ab).
	at := func(slot int) string { return recentSlot(slot).Format("2006-01-02T15:04") }

	// eigener Vorgang (zugewiesen): ohne work.board_move nur so in offene Spalten
	assign := func(table, id string) {
		if _, err := e.pool.Exec(e.ctx, `UPDATE `+table+` SET assigned_to = $2::uuid WHERE id = $1::uuid`, id, e.uid); err != nil {
			t.Fatal(err)
		}
	}

	// Ticket: nach „Wartet“, Material wird nicht verlangt
	tk := e.ticket(false)
	cleanup("tickets", tk)
	assign("tickets", tk)
	if code, body := post("ticket", tk, `{"comment":"Auf Teile gewartet","minutes":15,"start":"`+at(8)+`","target":"pending","wait_until":"2099-01-02"}`); code != http.StatusOK || !strings.Contains(body, `"moved":true`) {
		t.Fatalf("Ticket nach Wartet: %d %s", code, body)
	}
	if s := status("tickets", tk); s != "pending" {
		t.Fatalf("Ticket-Status %q, erwartet pending", s)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM ticket_actions WHERE ticket_id = $1::uuid`, tk); n != 1 {
		t.Fatalf("Ticket: %d Maßnahmen, erwartet 1", n)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE ref_id = $1::uuid AND user_id = '`+e.uid+`'::uuid`, tk); n != 1 {
		t.Fatalf("Ticket: %d Zeiteinträge, erwartet 1", n)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE ref_id = $1::uuid`, tk)
	})
	if n := e.count(`SELECT COUNT(*)::int FROM record_history WHERE ref_type = 'ticket' AND ref_id = $1::uuid AND action = 'status' AND new_value = 'pending'`, tk); n < 1 {
		t.Fatal("Ticket: kein Verlaufseintrag zum Status")
	}
	// gleiche Spalte noch einmal: abgewiesen, nichts gespeichert
	if code, _ := post("ticket", tk, `{"comment":"nochmal","minutes":5,"target":"pending","wait_until":"2099-01-02"}`); code != http.StatusConflict {
		t.Fatalf("gleiche Spalte: %d, erwartet 409", code)
	}
	// Zeit ist schon gebucht – weitere Zeit ist dann freiwillig
	if code, body := post("ticket", tk, `{"comment":"Teile da, weiter","target":"in_progress"}`); code != http.StatusOK || !strings.Contains(body, `"moved":true`) {
		t.Fatalf("Ticket nach In Arbeit ohne neue Zeit: %d %s", code, body)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM ticket_actions WHERE ticket_id = $1::uuid`, tk); n != 2 {
		t.Fatalf("Ticket: %d Maßnahmen, erwartet 2", n)
	}

	// unbekannte Spalte, Spalte einer anderen Art: abgewiesen
	tk2 := e.ticket(false)
	cleanup("tickets", tk2)
	assign("tickets", tk2)
	for _, bad := range []string{"analyzing", "resolved", "x"} {
		if code, _ := post("ticket", tk2, `{"comment":"Test","minutes":5,"target":"`+bad+`"}`); code != http.StatusBadRequest {
			t.Fatalf("Ziel %q: %d, erwartet 400", bad, code)
		}
	}
	// ohne Zeit (noch keine gebucht) und ohne Text: abgewiesen
	if code, _ := post("ticket", tk2, `{"comment":"Test","target":"pending","wait_until":"2099-01-02"}`); code != http.StatusBadRequest {
		t.Fatalf("ohne Zeit: %d, erwartet 400", code)
	}
	if code, _ := post("ticket", tk2, `{"comment":" ","minutes":5,"target":"pending","wait_until":"2099-01-02"}`); code != http.StatusBadRequest {
		t.Fatalf("ohne Text: %d, erwartet 400", code)
	}
	// nach „Erledigt“: Material (oder „kein Material“) ist Pflicht, dann Abschluss
	if code, body := post("ticket", tk2, `{"comment":"Erledigt","minutes":5,"target":"done"}`); code != http.StatusBadRequest || !strings.Contains(body, "Material") {
		t.Fatalf("Erledigt ohne Material: %d %s", code, body)
	}
	if code, body := post("ticket", tk2, `{"comment":"Erledigt","minutes":5,"start":"`+at(9)+`","no_parts":true,"target":"done"}`); code != http.StatusOK || !strings.Contains(body, `"closed":true`) {
		t.Fatalf("Erledigt: %d %s", code, body)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE ref_id = $1::uuid`, tk2)
	})
	if s := status("tickets", tk2); s != "resolved" {
		t.Fatalf("Ticket-Status %q, erwartet resolved", s)
	}

	// fremdes Ticket (anderer Person zugewiesen): kein Zugriff
	var other string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role)
		VALUES ($1::text, $1::text || '@x', 'x', 'Otto', 'Fremd', 'technician') RETURNING id::text`, "rcx"+e.sfx).Scan(&other); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1::uuid`, other) })
	tk3 := e.ticket(false)
	cleanup("tickets", tk3)
	if _, err := e.pool.Exec(e.ctx, `UPDATE tickets SET assigned_to = $2::uuid WHERE id = $1::uuid`, tk3, other); err != nil {
		t.Fatal(err)
	}
	if code, _ := post("ticket", tk3, `{"comment":"Test","minutes":5,"target":"pending","wait_until":"2099-01-02"}`); code != http.StatusForbidden {
		t.Fatalf("fremdes Ticket: %d, erwartet 403", code)
	}
	if s := status("tickets", tk3); s != "open" {
		t.Fatalf("fremdes Ticket verschoben: %q", s)
	}

	// Störung: von „Erkannt“ nach „Analysiert“ (eigener Statusweg der Störungen)
	var fid string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO faults (title, created_by) VALUES ('Board-Störung', $1::uuid) RETURNING id::text`, e.uid).Scan(&fid); err != nil {
		t.Fatal(err)
	}
	cleanup("faults", fid)
	assign("faults", fid)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE ref_id = $1::uuid`, fid)
	})
	if code, body := post("fault", fid, `{"comment":"Ursache wird gesucht","minutes":10,"start":"`+at(10)+`","target":"analyzing"}`); code != http.StatusOK || !strings.Contains(body, `"moved":true`) {
		t.Fatalf("Störung nach Analysiert: %d %s", code, body)
	}
	if s := status("faults", fid); s != "analyzing" {
		t.Fatalf("Störungs-Status %q, erwartet analyzing", s)
	}

	// Aufgabe: nach „Wartet“, Verlaufseintrag kommt aus dem Assistenten
	var tid string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO tasks (title, description, priority, created_by, status, responsible_to) VALUES ('Board-Aufgabe', 'x', 'medium', $1::uuid, 'open', $1::uuid) RETURNING id::text`, e.uid).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	cleanup("tasks", tid)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE ref_id = $1::uuid`, tid)
	})
	if code, body := post("task", tid, `{"comment":"blockiert","minutes":10,"start":"`+at(11)+`","target":"pending","wait_until":"2099-01-02"}`); code != http.StatusOK || !strings.Contains(body, `"moved":true`) {
		t.Fatalf("Aufgabe nach Wartet: %d %s", code, body)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM record_history WHERE ref_type = 'task' AND ref_id = $1::uuid AND action = 'status' AND old_value = 'open' AND new_value = 'pending'`, tid); n != 1 {
		t.Fatalf("Aufgabe: %d Statuseinträge im Verlauf, erwartet 1", n)
	}

	// Wartung: nach „In Arbeit“ setzt den Beginn
	var infra, mid string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'device') RETURNING id::text`, "Board-Anlage"+e.sfx).Scan(&infra); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, infra)
	})
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO maintenance_tasks (title, type, infrastructure_id, priority, status, due_date, created_by)
		VALUES ('Board-Wartung', 'preventive', $1::uuid, 'medium', 'open', NOW(), $2::uuid) RETURNING id::text`, infra, e.uid).Scan(&mid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE ref_id = $1::uuid`, mid)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, mid)
	})
	assign("maintenance_tasks", mid)
	if code, body := post("maintenance", mid, `{"comment":"begonnen","minutes":10,"start":"`+at(12)+`","target":"in_progress"}`); code != http.StatusOK || !strings.Contains(body, `"moved":true`) {
		t.Fatalf("Wartung nach In Arbeit: %d %s", code, body)
	}
	var started bool
	if err := e.pool.QueryRow(e.ctx, `SELECT status::text = 'in_progress' AND started_at IS NOT NULL FROM maintenance_tasks WHERE id = $1::uuid`, mid).Scan(&started); err != nil || !started {
		t.Fatalf("Wartung nicht gestartet (%v)", err)
	}
}

// Wettlauf: ändert jemand den Status zwischen Lesen und Verschieben, wird
// nicht überschrieben.
func TestCompletionSetStatusConditional(t *testing.T) {
	e := rcWebSetup(t)
	tk := e.ticket(false)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM tickets WHERE id = $1::uuid`, tk) })
	k := completionKinds["ticket"]
	if err := e.h.completionSetStatus(e.ctx, k, tk, "in_progress", "pending", e.uid); err != errCompletionStatusChanged {
		t.Fatalf("veralteter Status: %v, erwartet errCompletionStatusChanged", err)
	}
	var s string
	if err := e.pool.QueryRow(e.ctx, `SELECT status::text FROM tickets WHERE id = $1::uuid`, tk).Scan(&s); err != nil || s != "open" {
		t.Fatalf("Status %q (%v), erwartet open", s, err)
	}
	if err := e.h.completionSetStatus(e.ctx, k, tk, "open", "resolved", e.uid); err == nil {
		t.Fatal("Abschluss über completionSetStatus darf nicht gehen")
	}
}
