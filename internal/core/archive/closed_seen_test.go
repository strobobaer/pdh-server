package archive

import (
	"context"
	"slices"
	"testing"
	"time"
)

// 0.82.104: Frist ab der Erledigung im PDH (closed_seen_at, Migration 251).

// Längst beendet, aber erst vor zwei Tagen im PDH erledigt (Import): bleibt sichtbar,
// bis die Frist ab diesem Zeitpunkt um ist.
func TestDueWaitsForClosedInPDH(t *testing.T) {
	ctx := context.Background()
	for _, kind := range allKinds {
		t.Run(kind, func(t *testing.T) {
			tx := testTx(t)
			id := newDone(t, tx, kind, 60)
			seen := func(days int) {
				_, err := tx.Exec(ctx, `UPDATE `+Kinds[kind].Table+` SET closed_seen_at = $2 WHERE id = $1::uuid`, id, ago(days))
				must(t, err)
			}
			seen(2)
			if n, err := Due(ctx, tx, kind, 10, testNow, systemUser); err != nil || n != 0 {
				t.Fatalf("vor 2 Tagen erledigt: archiviert %d (%v), erwartet 0", n, err)
			}
			seen(11)
			if n, err := Due(ctx, tx, kind, 10, testNow, systemUser); err != nil || n != 1 {
				t.Fatalf("vor 11 Tagen erledigt: archiviert %d (%v), erwartet 1", n, err)
			}
		})
	}
}

// Der Auslöser führt closed_seen_at: gesetzt beim Erledigen, unverändert, wenn sich nur
// das Datum ändert, geleert beim Wiederöffnen, leer gebliebener Bestand bleibt leer.
func TestClosedSeenTrigger(t *testing.T) {
	ctx := context.Background()
	open := map[string]string{
		"ticket": `status = 'open'`, "fault": `status = 'detected'`, "task": `status = 'open'`,
		"maintenance_task": `status = 'open', completed_at = NULL`,
		"setup":            `status = 'running', ended_at = NULL`, "downtime": `ended_at = NULL`,
	}
	done := map[string]string{
		"ticket": `status = 'resolved', resolved_at = $2`, "fault": `status = 'closed', resolved_at = $2`,
		"task": `status = 'resolved', resolved_at = $2`, "maintenance_task": `status = 'done', completed_at = $2`,
		"setup": `status = 'done', ended_at = $2`, "downtime": `ended_at = $2`,
	}
	move := map[string]string{
		"ticket": `resolved_at = $2`, "fault": `resolved_at = $2`, "task": `resolved_at = $2`,
		"maintenance_task": `completed_at = $2`, "setup": `ended_at = $2`, "downtime": `ended_at = $2`,
	}
	for _, kind := range allKinds {
		t.Run(kind, func(t *testing.T) {
			tx := testTx(t)
			id := newDone(t, tx, kind, 60)
			set := func(expr string, args ...any) {
				t.Helper()
				_, err := tx.Exec(ctx, `UPDATE `+Kinds[kind].Table+` SET `+expr+` WHERE id = $1::uuid`, append([]any{id}, args...)...)
				must(t, err)
			}
			seen := func() *time.Time {
				t.Helper()
				var v *time.Time
				must(t, tx.QueryRow(ctx, `SELECT closed_seen_at FROM `+Kinds[kind].Table+` WHERE id = $1::uuid`, id).Scan(&v))
				return v
			}
			set(open[kind])
			if v := seen(); v != nil {
				t.Fatalf("wieder offen, aber closed_seen_at = %v", v)
			}
			before := time.Now().Add(-time.Minute)
			set(done[kind], ago(30))
			v := seen()
			if v == nil || v.Before(before) {
				t.Fatalf("erledigt mit altem Datum: closed_seen_at = %v, erwartet jetzt", v)
			}
			set(move[kind], ago(40)) // nur das Datum
			if w := seen(); w == nil || !w.Equal(*v) {
				t.Fatalf("Datum geändert: closed_seen_at %v → %v", v, w)
			}
			set(`closed_seen_at = NULL`) // Bestand vor Migration 251
			set(move[kind], ago(20))
			if w := seen(); w != nil {
				t.Fatalf("Bestand ohne Wert: closed_seen_at = %v, erwartet leer", w)
			}
		})
	}
}

// Ein Abschluss meldet weiter nur die Angaben, die Anwender kennen – die technische
// Spalte erscheint nicht im Änderungshinweis („weitere Angaben geändert“).
func TestClosedSeenNotInChangeQueue(t *testing.T) {
	ctx := context.Background()
	tx := testTx(t)
	id := newDone(t, tx, "ticket", 3)
	_, err := tx.Exec(ctx, `UPDATE tickets SET status = 'open' WHERE id = $1::uuid`, id)
	must(t, err)
	_, err = tx.Exec(ctx, `DELETE FROM record_change_queue WHERE record_id = $1::uuid`, id)
	must(t, err)
	_, err = tx.Exec(ctx, `UPDATE tickets SET status = 'resolved', resolved_at = now() WHERE id = $1::uuid`, id)
	must(t, err)
	var fields []string
	must(t, tx.QueryRow(ctx, `SELECT fields FROM record_change_queue WHERE record_id = $1::uuid`, id).Scan(&fields))
	if !slices.Equal(fields, []string{"resolved_at", "status"}) {
		t.Fatalf("gemeldete Felder %v, erwartet resolved_at und status", fields)
	}
}
