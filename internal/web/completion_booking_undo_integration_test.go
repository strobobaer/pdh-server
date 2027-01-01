//go:build integration

package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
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

	body := `{"comment":"Auf Teile gewartet","colleagues":["` + mate + `"],"target":"pending","wait_until":"2099-01-02"}`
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
	b.add(e.uid, own, false, "eigene", ownS, ownE)
	theirs, ts, te, err := e.h.insertTimeEntryID(e.ctx, mate, "ticket", tk, "mitwirkend", start, end, e.uid, e.uid)
	if err != nil {
		t.Fatal(err)
	}
	b.add(mate, theirs, true, "mitwirkend", ts, te)
	// der Mitwirkende bestätigt, bevor die Rücknahme kommt
	if _, err := e.pool.Exec(e.ctx, `UPDATE time_entries SET pending = false WHERE id = $1::uuid`, theirs); err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(e.ctx)
	cancel() // die Anfrage ist abgebrochen
	kept, failed := e.h.completionUndoBooking(gone, &b, "ticket", tk)
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE id = $1::uuid`, own); n != 0 {
		t.Error("eigene Buchung nicht zurückgenommen (abgebrochener Kontext?)")
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE id = $1::uuid`, theirs); n != 1 {
		t.Error("bestätigte Buchung des Mitwirkenden gelöscht")
	}
	if len(kept) != 1 || kept[0] != "Mia Mit" {
		t.Errorf("stehen gelassen: %v, erwartet [Mia Mit]", kept)
	}
	if failed {
		t.Error("Rücknahme als gescheitert gemeldet, obwohl sie gelungen ist")
	}
	if len(b.entries) != 0 || b.stoppedRun != "" {
		t.Error("booking nach der Rücknahme nicht leer")
	}
}

// G2 (b): Scheitert die Rücknahme-Transaktion selbst (hier: eine unlesbare Kennung lässt die Abfrage scheitern),
// meldet completionUndoBooking failed – nichts ist zurückgenommen (zurückgerollt), die Antwort sagt es. Die
// Namen geänderter Zeilen kommen dann nicht zurück, der Satz deckt alles ab.
func TestCompletionUndoTxFailureReported(t *testing.T) {
	e := rcWebSetup(t)
	tk := e.tcTicket()
	end := time.Now().Add(-time.Minute)
	own, s, en, err := e.h.insertTimeEntryID(e.ctx, e.uid, "ticket", tk, "eigene", end.Add(-30*time.Minute), end, "", e.uid)
	if err != nil {
		t.Fatal(err)
	}
	var b completionBooking
	b.add(e.uid, own, false, "eigene", s, en)
	b.add(e.uid, "keine-kennung", false, "kaputt", s, en)
	kept, failed := e.h.completionUndoBooking(e.ctx, &b, "ticket", tk)
	if !failed {
		t.Error("gescheiterte Rücknahme-Transaktion nicht gemeldet")
	}
	if len(kept) != 0 {
		t.Errorf("Namen trotz gescheiterter Transaktion: %v", kept)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE id = $1::uuid`, own); n != 1 {
		t.Error("eigene Buchung gelöscht, obwohl die Transaktion gescheitert ist (zurückgerollt erwartet)")
	}
	if len(b.entries) != 0 {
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

// undoHook (G2): eigene Schreibstelle mit Haken nach jedem Schreiben – hook bekommt die Person und die laufende Nummer
// ihres Schreibens (1 = erstes Schreiben in dieser Anfrage, bei der eigenen Person also Anlegen bzw. Stopp).
func (e *rcWeb) undoHook(hook func(uid string, n int) error) {
	e.h.time = timetracking.NewService(timetracking.NewRepository(e.pool))
	var mu sync.Mutex
	count := map[string]int{}
	e.h.time.Writer().SetAfterWrite(func(_ context.Context, _ pgx.Tx, uid string, _, _ time.Time) error {
		mu.Lock()
		count[uid]++
		n := count[uid]
		mu.Unlock()
		return hook(uid, n)
	})
}

// undoMinutesBody: 20 Minuten in den letzten 24 Stunden mit einer Mitwirkenden, ohne Abschluss.
func undoMinutesBody(mate string) string {
	return completionBody(map[string]any{"comment": "gemacht", "minutes": 20, "start": recentSlot(0).Format("2006-01-02T15:04"),
		"finish": false, "colleagues": []string{mate}})
}

const undoFailedText = "Die gebuchte Zeit konnte nicht zurückgenommen werden – bitte die Zeitbuchungen prüfen."

// G2 (a): Die eigene Buchung ist festgeschrieben, dann ändert jemand ihren Text, dann scheitert die Buchung der
// Mitwirkenden. Die Rücknahme lässt die bearbeitete Zeile stehen und nennt die Person.
func TestCompletionUndoKeepsEditedDescription(t *testing.T) {
	e := rcWebSetup(t)
	tk := e.tcTicket()
	mate := e.tcMate("Edda", "Text")
	e.undoHook(func(uid string, _ int) error {
		if uid != mate {
			return nil
		}
		if _, err := e.pool.Exec(context.Background(), `UPDATE time_entries SET description = 'von Hand geändert'
			WHERE ref_id = $1::uuid AND user_id = $2::uuid`, tk, e.uid); err != nil {
			return err
		}
		return errors.New("Testfehler")
	})
	w := e.call(e.h.CompletionWeb, undoMinutesBody(mate), "application/json", map[string]string{"type": "ticket", "id": tk})
	if w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "Nicht zurückgenommen (inzwischen bestätigt oder geändert): Zeit von") {
		t.Fatalf("Text geändert: %d %s, erwartet Fehler mit „Nicht zurückgenommen“", w.Code, w.Body.String())
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE ref_id = $1::uuid AND description = 'von Hand geändert'`, tk); n != 1 {
		t.Errorf("bearbeitete eigene Buchung: %d Zeilen, erwartet 1 (stehen gelassen)", n)
	}
}

// G2 (a): wie oben, aber jemand setzt die Tätigkeit der eigenen Buchung.
func TestCompletionUndoKeepsEditedActivity(t *testing.T) {
	e := rcWebSetup(t)
	tk := e.tcTicket()
	mate := e.tcMate("Tilo", "Taetig")
	var act string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO cost_activities (number, name, created_by) VALUES ($1, 'Rücknahme', $2::uuid) RETURNING id::text`,
		"G2"+e.sfx[len(e.sfx)-8:], e.uid).Scan(&act); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE activity_id = $1::uuid`, act)
		_, _ = e.pool.Exec(bg, `DELETE FROM cost_activities WHERE id = $1::uuid`, act)
	})
	e.undoHook(func(uid string, _ int) error {
		if uid != mate {
			return nil
		}
		if _, err := e.pool.Exec(context.Background(), `UPDATE time_entries SET activity_id = $3::uuid
			WHERE ref_id = $1::uuid AND user_id = $2::uuid`, tk, e.uid, act); err != nil {
			return err
		}
		return errors.New("Testfehler")
	})
	w := e.call(e.h.CompletionWeb, undoMinutesBody(mate), "application/json", map[string]string{"type": "ticket", "id": tk})
	if w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "Nicht zurückgenommen (inzwischen bestätigt oder geändert): Zeit von") {
		t.Fatalf("Tätigkeit gesetzt: %d %s, erwartet Fehler mit „Nicht zurückgenommen“", w.Code, w.Body.String())
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE ref_id = $1::uuid AND activity_id IS NOT NULL`, tk); n != 1 {
		t.Errorf("eigene Buchung mit Tätigkeit: %d Zeilen, erwartet 1 (stehen gelassen)", n)
	}
}

// G2 (b): Scheitert das Löschen der eigenen Buchung bei der Rücknahme, sagt die Antwort es.
func TestCompletionUndoDeleteFailureReported(t *testing.T) {
	e := rcWebSetup(t)
	tk := e.tcTicket()
	mate := e.tcMate("Doro", "Loesch")
	e.undoHook(func(uid string, n int) error {
		switch {
		case uid == mate:
			return errors.New("Testfehler")
		case uid == e.uid && n == 2: // 1 = Anlegen, 2 = Löschen in der Rücknahme
			return errors.New("Testfehler beim Löschen")
		}
		return nil
	})
	w := e.call(e.h.CompletionWeb, undoMinutesBody(mate), "application/json", map[string]string{"type": "ticket", "id": tk})
	if w.Code == http.StatusOK || !strings.Contains(w.Body.String(), undoFailedText) {
		t.Fatalf("Löschen gescheitert: %d %s, erwartet den Satz %q", w.Code, w.Body.String(), undoFailedText)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE ref_id = $1::uuid`, tk); n != 1 {
		t.Errorf("%d Buchungen am Vorgang, erwartet 1 (Löschen gescheitert)", n)
	}
}

// G2 (b): Scheitert das Wiederöffnen der gestoppten Uhr bei der Rücknahme, sagt die Antwort es.
func TestCompletionUndoReopenFailureReported(t *testing.T) {
	e := rcWebSetup(t)
	tk := e.tcTicket()
	mate := e.tcMate("Rita", "Reopen")
	var runID string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO time_entries (id, user_id, ref_type, ref_id, description, started_at)
		VALUES (pdh_uuid_v7(), $1::uuid, 'ticket', $2::uuid, 'Uhr', NOW() - INTERVAL '20 minutes') RETURNING id::text`, e.uid, tk).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	e.undoHook(func(uid string, n int) error {
		switch {
		case uid == mate:
			return errors.New("Testfehler")
		case uid == e.uid && n == 2: // 1 = Stopp, 2 = Wiederöffnen in der Rücknahme
			return errors.New("Testfehler beim Wiederöffnen")
		}
		return nil
	})
	body := completionBody(map[string]any{"comment": "gemacht", "finish": false, "colleagues": []string{mate}})
	w := e.call(e.h.CompletionWeb, body, "application/json", map[string]string{"type": "ticket", "id": tk})
	if w.Code == http.StatusOK || !strings.Contains(w.Body.String(), undoFailedText) {
		t.Fatalf("Wiederöffnen gescheitert: %d %s, erwartet den Satz %q", w.Code, w.Body.String(), undoFailedText)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE id = $1::uuid AND ended_at IS NOT NULL`, runID); n != 1 {
		t.Error("Uhr läuft wieder, obwohl das Wiederöffnen gescheitert ist")
	}
}
