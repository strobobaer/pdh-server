//go:build integration

package web

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/timetracking"
)

// Scheitert das Speichern nach dem Buchen der Zeit (hier: die Maßnahme), nimmt
// der Assistent die in dieser Anfrage gebuchte Zeit zurück – ein erneutes
// Absenden bucht sie dann genau einmal.
func TestCompletionUndoBookingOnFailure(t *testing.T) {
	e := rcWebSetup(t)
	tk := e.ticket(false)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE ref_id = $1::uuid`, tk)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, tk)
	})
	if _, err := e.pool.Exec(e.ctx, `UPDATE tickets SET assigned_to = $2::uuid WHERE id = $1::uuid`, tk, e.uid); err != nil {
		t.Fatal(err)
	}
	// Maßnahme für genau dieses Ticket scheitern lassen (Auslöser nur im Test)
	fn := "pdh_test_fail_action_" + strings.ReplaceAll(e.sfx, "-", "_")
	if _, err := e.pool.Exec(e.ctx, `CREATE FUNCTION `+fn+`() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN IF NEW.ticket_id = '`+tk+`'::uuid THEN RAISE EXCEPTION 'Testfehler'; END IF; RETURN NEW; END $$`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `CREATE TRIGGER `+fn+` BEFORE INSERT ON ticket_actions FOR EACH ROW EXECUTE FUNCTION `+fn+`()`); err != nil {
		_, _ = e.pool.Exec(e.ctx, `DROP FUNCTION IF EXISTS `+fn+`()`)
		t.Fatal(err)
	}
	dropped := false
	drop := func() {
		if dropped {
			return
		}
		dropped = true
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DROP TRIGGER IF EXISTS `+fn+` ON ticket_actions`)
		_, _ = e.pool.Exec(bg, `DROP FUNCTION IF EXISTS `+fn+`()`)
	}
	t.Cleanup(drop)

	// Mitwirkender, damit auch dessen Eintrag zurückgenommen wird
	var mate string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role)
		VALUES ($1::text, $1::text || '@x', 'x', 'Mia', 'Mit', 'technician') RETURNING id::text`, "rcmate"+e.sfx).Scan(&mate); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, mate)
		_, _ = e.pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, mate)
	})
	// laufender Timer: wird beim Fehler wieder gestartet
	var runID string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO time_entries (id, user_id, ref_type, ref_id, description, started_at)
		VALUES (pdh_uuid_v7(), $1::uuid, 'ticket', $2::uuid, 'Timer', NOW() - INTERVAL '20 minutes') RETURNING id::text`, e.uid, tk).Scan(&runID); err != nil {
		t.Fatal(err)
	}

	body := `{"comment":"Auf Teile gewartet","colleagues":["` + mate + `"],"target":"pending"}`
	post := func() (int, string) {
		w := e.call(e.h.CompletionWeb, body, "application/json", map[string]string{"type": "ticket", "id": tk})
		return w.Code, w.Body.String()
	}
	if code, out := post(); code != http.StatusInternalServerError {
		t.Fatalf("Maßnahme gescheitert: %d %s, erwartet 500", code, out)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE ref_id = $1::uuid AND ended_at IS NOT NULL`, tk); n != 0 {
		t.Fatalf("nach dem Fehler %d gebuchte Zeiteinträge, erwartet 0", n)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE id = $1::uuid AND ended_at IS NULL AND duration_min IS NULL`, runID); n != 1 {
		t.Fatal("der gestoppte Timer läuft nach dem Fehler nicht wieder")
	}
	var st string
	if err := e.pool.QueryRow(e.ctx, `SELECT status::text FROM tickets WHERE id = $1::uuid`, tk).Scan(&st); err != nil || st != "open" {
		t.Fatalf("Status %q (%v), erwartet open (Verschieben zurückgenommen)", st, err)
	}

	// erneut absenden, jetzt ohne Fehler: genau ein eigener und ein Eintrag des Mitwirkenden
	drop()
	if code, out := post(); code != http.StatusOK || !strings.Contains(out, `"moved":true`) {
		t.Fatalf("zweiter Versuch: %d %s", code, out)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE ref_id = $1::uuid AND user_id = '`+e.uid+`'::uuid`, tk); n != 1 {
		t.Fatalf("%d eigene Zeiteinträge, erwartet 1", n)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE ref_id = $1::uuid AND user_id = '`+mate+`'::uuid`, tk); n != 1 {
		t.Fatalf("%d Einträge des Mitwirkenden, erwartet 1", n)
	}
}

// completionUndoBooking lässt einen inzwischen anders beendeten Timer in Ruhe.
func TestCompletionUndoBookingKeepsForeignStop(t *testing.T) {
	e := rcWebSetup(t)
	tk := e.ticket(false)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE ref_id = $1::uuid`, tk)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, tk)
	})
	var runID string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO time_entries (id, user_id, ref_type, ref_id, description, started_at, ended_at, duration_min)
		VALUES (pdh_uuid_v7(), $1::uuid, 'ticket', $2::uuid, 'Timer', NOW() - INTERVAL '20 minutes', NOW() - INTERVAL '5 minutes', 15) RETURNING id::text`, e.uid, tk).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	b := completionBooking{stoppedRun: runID, stoppedEnd: time.Now()}
	e.h.completionUndoBooking(e.ctx, &b, "ticket", tk)
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE id = $1::uuid AND ended_at IS NOT NULL AND duration_min = 15`, runID); n != 1 {
		t.Fatal("fremd beendeter Timer wurde verändert")
	}
	if b.stoppedRun != "" {
		t.Fatal("booking nach der Rücknahme nicht leer")
	}
}

// Anstehende Wartung (vor dem Vorlauf): auch ein direkter Aufruf des Assistenten
// verschiebt sie nicht in eine offene Spalte – wie das Board.
func TestCompletionTargetRefusesUpcomingMaintenance(t *testing.T) {
	e := rcWebSetup(t)
	e.h.maint = maintenance.NewService(maintenance.NewRepository(e.pool))
	var infra, mid string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'device') RETURNING id::text`, "Anstehend-Anlage"+e.sfx).Scan(&infra); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, infra)
	})
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO maintenance_tasks (title, type, infrastructure_id, priority, status, due_date, created_by, assigned_to)
		VALUES ('Anstehende Wartung', 'preventive', $1::uuid, 'medium', 'open', NOW() + INTERVAL '30 days', $2::uuid, $2::uuid) RETURNING id::text`, infra, e.uid).Scan(&mid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE ref_id = $1::uuid`, mid)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_actions WHERE maintenance_task_id = $1::uuid`, mid)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, mid)
	})
	w := e.call(e.h.CompletionWeb, `{"comment":"vorziehen","minutes":10,"target":"in_progress"}`, "application/json", map[string]string{"type": "maintenance", "id": mid})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Anstehende Wartungen") {
		t.Fatalf("anstehende Wartung: %d %s, erwartet 409", w.Code, w.Body.String())
	}
	var st string
	if err := e.pool.QueryRow(e.ctx, `SELECT status::text FROM maintenance_tasks WHERE id = $1::uuid`, mid).Scan(&st); err != nil || st != "open" {
		t.Fatalf("Status %q (%v), erwartet open", st, err)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE ref_id = $1::uuid`, mid); n != 0 {
		t.Fatalf("%d Zeiteinträge, erwartet 0", n)
	}
	// fällig (ohne Vorlauf): verschieben geht weiter
	if _, err := e.pool.Exec(e.ctx, `UPDATE maintenance_tasks SET due_date = NOW() WHERE id = $1::uuid`, mid); err != nil {
		t.Fatal(err)
	}
	w = e.call(e.h.CompletionWeb, `{"comment":"begonnen","minutes":10,"target":"in_progress"}`, "application/json", map[string]string{"type": "maintenance", "id": mid})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"moved":true`) {
		t.Fatalf("fällige Wartung: %d %s", w.Code, w.Body.String())
	}
}

// F8 (Schlussprüfung): Die Rücknahme läuft mit eigenem, begrenztem Kontext – auch wenn die Anfrage schon
// abgebrochen ist. Eine Buchung, die der Mitwirkende inzwischen bestätigt hat (oder die sich geändert hat), bleibt
// stehen; ihr Name kommt zurück für den Fehlertext.
func TestCompletionUndoBookingCanceledAndConfirmed(t *testing.T) {
	e := rcWebSetup(t)
	tk := e.ticket(false)
	var mate string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role)
		VALUES ($1::text, $1::text || '@x', 'x', 'Mia', 'Mit', 'technician') RETURNING id::text`, "rcmate8"+e.sfx).Scan(&mate); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE ref_id = $1::uuid`, tk)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, tk)
		_, _ = e.pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, mate)
	})
	end := time.Now().Add(-time.Minute).Truncate(time.Second)
	start := end.Add(-30 * time.Minute)
	var b completionBooking
	own, ownS, ownE, err := e.h.insertTimeEntryID(e.ctx, e.uid, "ticket", tk, "eigene", start, end, "", e.uid)
	if err != nil {
		t.Fatal(err)
	}
	b.add(e.uid, own, false, ownS, ownE)
	theirs, ts, te, err := e.h.insertTimeEntryID(e.ctx, mate, "ticket", tk, "mitwirkend", start, end, e.uid, e.uid)
	if err != nil {
		t.Fatal(err)
	}
	b.add(mate, theirs, true, ts, te)
	// der Mitwirkende bestätigt, bevor die Rücknahme kommt
	if _, err := e.pool.Exec(e.ctx, `UPDATE time_entries SET pending = false WHERE id = $1::uuid`, theirs); err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(e.ctx)
	cancel() // die Anfrage ist abgebrochen
	kept := e.h.completionUndoBooking(gone, &b, "ticket", tk)
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE id = $1::uuid`, own); n != 0 {
		t.Error("eigene Buchung nicht zurückgenommen (abgebrochener Kontext?)")
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE id = $1::uuid`, theirs); n != 1 {
		t.Error("bestätigte Buchung des Mitwirkenden gelöscht")
	}
	if len(kept) != 1 || kept[0] != "Mia Mit" {
		t.Errorf("stehen gelassen: %v, erwartet [Mia Mit]", kept)
	}
	if len(b.entries) != 0 || b.stoppedRun != "" {
		t.Error("booking nach der Rücknahme nicht leer")
	}
}

// G1 (Korrekturrunde 2): Minuten ohne „Beginn“ – der Assistent nimmt time.Now() mit Nanosekunden, die Datenbank
// speichert Mikrosekunden. Wird danach die Buchung der Mitwirkenden abgelehnt, muss die eigene Buchung trotzdem
// zurückgenommen werden (die Rücknahme vergleicht mit den gespeicherten Werten der Schreibstelle), und die Antwort
// nennt niemanden als „nicht zurückgenommen“. Drei Runden: unter Windows ist time.Now() in 100-ns-Schritten, eine
// einzelne Runde träfe zufällig eine volle Mikrosekunde.
func TestCompletionUndoOwnBookingWithoutStart(t *testing.T) {
	e := rcWebSetup(t)
	e.h.time = timetracking.NewService(timetracking.NewRepository(e.pool))
	tk := e.tcTicket()
	mate := e.tcMate("Gina", "Gleich")
	var armed atomic.Bool
	e.h.time.Writer().SetAfterWrite(func(_ context.Context, _ pgx.Tx, uid string, from, to time.Time) error {
		if uid != e.uid || !armed.CompareAndSwap(true, false) {
			return nil
		}
		// nach der Vorprüfung, vor der Buchung der Mitwirkenden: sie bucht dieselbe Strecke anderswo (zweite Verbindung)
		_, err := e.pool.Exec(context.Background(), `INSERT INTO time_entries (id, user_id, ref_type, ref_id, description, started_at, ended_at, duration_min)
			VALUES (pdh_uuid_v7(), $1::uuid, 'ticket', gen_random_uuid(), 'inzwischen gebucht', $2, $3, $4)`, mate, from, to, int(to.Sub(from).Minutes()))
		return err
	})
	body := completionBody(map[string]any{"comment": "gemacht", "minutes": 20, "finish": false, "colleagues": []string{mate}})
	for i := 0; i < 3; i++ {
		armed.Store(true)
		w := e.call(e.h.CompletionWeb, body, "application/json", map[string]string{"type": "ticket", "id": tk})
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Bei Gina Gleich überschneidet sich die Zeit") {
			t.Fatalf("Runde %d: %d %s, erwartet 409 mit dem Satz zur Mitwirkenden", i, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "Nicht zurückgenommen") {
			t.Errorf("Runde %d: Antwort nennt eine Buchung als nicht zurückgenommen: %s", i, w.Body.String())
		}
		if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE ref_id = $1::uuid`, tk); n != 0 {
			t.Fatalf("Runde %d: %d Buchungen am Vorgang nach der Ablehnung, erwartet 0 (eigene nicht zurückgenommen)", i, n)
		}
		if _, err := e.pool.Exec(e.ctx, `DELETE FROM time_entries WHERE user_id = $1::uuid`, mate); err != nil {
			t.Fatal(err)
		}
	}
}
