package archive

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Zurückholen aus dem Archiv (0.82.102, Entscheidung 10): zwei Wege – „Erledigt lassen,
// nur nachbearbeiten“ (Status und Abschlusszeit bleiben) und „Wieder öffnen“ (offener Status
// der Art, bei Rüstzeit und Stillstand „läuft wieder“).

// newArchived: erledigt vor 20 Tagen, archiviert vor 5 Tagen.
func newArchived(t *testing.T, tx pgx.Tx, kind string) string {
	t.Helper()
	id := newDone(t, tx, kind, 20)
	_, err := tx.Exec(context.Background(), `UPDATE `+Kinds[kind].Table+` SET archived_at = $2, archived_by = $3::uuid WHERE id = $1::uuid`, id, ago(5), systemUser)
	must(t, err)
	return id
}

func reopenIn(kind, id, mode, status, reason string) ReopenInput {
	return ReopenInput{Kind: kind, ID: id, Mode: mode, Status: status, Reason: reason, UserID: systemUser, Now: testNow}
}

type rowState struct {
	status               string
	closed, unarchived   *time.Time
	archived, archivedBy bool
	reopened             bool
}

func readState(t *testing.T, tx pgx.Tx, kind, id string) rowState {
	t.Helper()
	ctx := context.Background()
	var s rowState
	var q string
	switch kind {
	case "ticket", "fault", "task":
		q = `SELECT status::text, resolved_at, unarchived_at, archived_at IS NOT NULL, archived_by IS NOT NULL, false FROM ` + Kinds[kind].Table + ` WHERE id = $1::uuid`
	case "maintenance_task":
		q = `SELECT status::text, completed_at, unarchived_at, archived_at IS NOT NULL, archived_by IS NOT NULL, reopened FROM maintenance_tasks WHERE id = $1::uuid`
	case "setup":
		q = `SELECT status, ended_at, unarchived_at, archived_at IS NOT NULL, archived_by IS NOT NULL, false FROM setup_times WHERE id = $1::uuid`
	case "downtime":
		q = `SELECT CASE WHEN ended_at IS NULL THEN 'running' ELSE 'done' END, ended_at, unarchived_at, archived_at IS NOT NULL, archived_by IS NOT NULL, false FROM downtimes WHERE id = $1::uuid`
	}
	must(t, tx.QueryRow(ctx, q, id).Scan(&s.status, &s.closed, &s.unarchived, &s.archived, &s.archivedBy, &s.reopened))
	return s
}

func TestReopenKeepKeepsStatusAndResolvedAt(t *testing.T) {
	ctx := context.Background()
	for _, kind := range allKinds {
		t.Run(kind, func(t *testing.T) {
			tx := testTx(t)
			id := newArchived(t, tx, kind)
			before := readState(t, tx, kind, id)
			res, err := Reopen(ctx, tx, reopenIn(kind, id, ModeKeep, "", "Nachtrag Messwert"))
			must(t, err)
			after := readState(t, tx, kind, id)
			if after.archived || after.archivedBy {
				t.Fatalf("noch archiviert: %+v", after)
			}
			if after.status != before.status || res.OldStatus != before.status || res.NewStatus != before.status {
				t.Fatalf("Status %q → %q (Ergebnis %+v), erwartet unverändert", before.status, after.status, res)
			}
			if after.closed == nil || before.closed == nil || !after.closed.Equal(*before.closed) {
				t.Fatalf("Abschlusszeit %v → %v, erwartet unverändert", before.closed, after.closed)
			}
			if after.unarchived == nil || !after.unarchived.Equal(testNow) {
				t.Fatalf("unarchived_at = %v, erwartet %v", after.unarchived, testNow)
			}
			if after.reopened {
				t.Fatal("Wartung: nur nachbearbeiten setzt reopened")
			}
			// Verlauf ohne Status-Paar „erledigt → erledigt“, nur der Text (C1)
			var field, oldV, newV *string
			var msg string
			must(t, tx.QueryRow(ctx, `SELECT field_name, old_value, new_value, message FROM record_history
				WHERE ref_type = $1 AND ref_id = $2::uuid AND action = 'unarchive'`, Kinds[kind].HistoryRef, id).Scan(&field, &oldV, &newV, &msg))
			if field != nil || oldV != nil || newV != nil || msg != HistoryKeepPrefix+"Nachtrag Messwert" {
				t.Fatalf("Verlauf: Feld %v, %v → %v, %q", field, oldV, newV, msg)
			}
		})
	}
}

func TestReopenOpenSetsStatus(t *testing.T) {
	ctx := context.Background()
	want := map[string]string{"ticket": "in_progress", "fault": "analyzing", "task": "pending",
		"maintenance_task": "open", "setup": "running", "downtime": "running"}
	for _, kind := range allKinds {
		t.Run(kind, func(t *testing.T) {
			tx := testTx(t)
			id := newArchived(t, tx, kind)
			status := want[kind]
			if kind == "setup" || kind == "downtime" {
				status = "" // „läuft wieder“ braucht keinen Status
			}
			res, err := Reopen(ctx, tx, reopenIn(kind, id, ModeOpen, status, "Wieder aufgetreten"))
			must(t, err)
			s := readState(t, tx, kind, id)
			if s.status != want[kind] || res.NewStatus != want[kind] {
				t.Fatalf("Status %q (Ergebnis %+v), erwartet %q", s.status, res, want[kind])
			}
			if s.closed != nil {
				t.Fatalf("Abschlusszeit bleibt %v, erwartet leer", s.closed)
			}
			if s.archived || s.unarchived == nil {
				t.Fatalf("archiviert %v, unarchived_at %v", s.archived, s.unarchived)
			}
			if kind == "maintenance_task" && !s.reopened {
				t.Fatal("Wartung: reopened nicht gesetzt")
			}
		})
	}
}

func TestReopenReasonRequired(t *testing.T) {
	ctx := context.Background()
	for _, reason := range []string{"", "   ", strings.Repeat("ä", MaxReasonLen+1)} {
		tx := testTx(t)
		id := newArchived(t, tx, "ticket")
		_, err := Reopen(ctx, tx, reopenIn("ticket", id, ModeKeep, "", reason))
		if !errors.Is(err, ErrReasonRequired) && !errors.Is(err, ErrReasonTooLong) {
			t.Fatalf("Grund mit %d Zeichen: %v", len([]rune(reason)), err)
		}
		if !readState(t, tx, "ticket", id).archived {
			t.Fatal("ohne gültigen Grund zurückgeholt")
		}
	}
	// genau 1000 Zeichen gehen
	tx := testTx(t)
	id := newArchived(t, tx, "ticket")
	if _, err := Reopen(ctx, tx, reopenIn("ticket", id, ModeKeep, "", strings.Repeat("ä", MaxReasonLen))); err != nil {
		t.Fatalf("1000 Zeichen: %v", err)
	}
}

func TestReopenOnlyOpenStatuses(t *testing.T) {
	ctx := context.Background()
	bad := map[string][]string{
		"ticket":           {"resolved", "closed", "detected", "x"},
		"fault":            {"resolved", "closed", "open"},
		"task":             {"resolved", "closed", "detected"},
		"maintenance_task": {"done", "skipped", "in_progress"},
	}
	for kind, list := range bad {
		for _, st := range list {
			tx := testTx(t)
			id := newArchived(t, tx, kind)
			if _, err := Reopen(ctx, tx, reopenIn(kind, id, ModeOpen, st, "x")); !errors.Is(err, ErrStatusNotOpen) {
				t.Errorf("%s mit Status %q: %v, erwartet ErrStatusNotOpen", kind, st, err)
			}
		}
	}
	tx := testTx(t)
	id := newArchived(t, tx, "ticket")
	if _, err := Reopen(ctx, tx, reopenIn("ticket", id, "weg", "", "x")); !errors.Is(err, ErrBadMode) {
		t.Errorf("unbekannter Weg: %v", err)
	}
	for kind, list := range OpenStatuses {
		if len(list) == 0 {
			t.Errorf("%s ohne offenen Status", kind)
		}
	}
}

func TestReopenWritesHistory(t *testing.T) {
	ctx := context.Background()
	tx := testTx(t)
	id := newArchived(t, tx, "ticket")
	_, err := Reopen(ctx, tx, reopenIn("ticket", id, ModeOpen, "in_progress", "Kunde meldet erneut"))
	must(t, err)
	var action, field, oldV, newV, msg string
	var at time.Time
	must(t, tx.QueryRow(ctx, `SELECT action, field_name, old_value, new_value, message, created_at FROM record_history
		WHERE ref_type = 'ticket' AND ref_id = $1::uuid ORDER BY created_at DESC LIMIT 1`, id).Scan(&action, &field, &oldV, &newV, &msg, &at))
	if action != HistoryReopenAction || field != "status" || oldV != "resolved" || newV != "in_progress" {
		t.Errorf("Verlauf %s/%s %q → %q", action, field, oldV, newV)
	}
	if msg != "Aus dem Archiv zurückgeholt: Kunde meldet erneut" {
		t.Errorf("Text %q", msg)
	}
	if !at.Equal(testNow) {
		t.Errorf("Zeitpunkt %v", at)
	}
}

func TestReopenNotArchived(t *testing.T) {
	ctx := context.Background()
	tx := testTx(t)
	id := newDone(t, tx, "fault", 20)
	if _, err := Reopen(ctx, tx, reopenIn("fault", id, ModeKeep, "", "x")); !errors.Is(err, ErrNotArchived) {
		t.Fatalf("nicht archiviert: %v", err)
	}
	if _, err := Reopen(ctx, tx, reopenIn("fault", "00000000-0000-4000-8000-0000000000aa", ModeKeep, "", "x")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("gibt es nicht: %v", err)
	}
	if _, err := Reopen(ctx, tx, reopenIn("kvp", id, ModeKeep, "", "x")); err == nil {
		t.Fatal("unbekannte Art ohne Fehler")
	}
}

// Läuft an der Anlage schon eine Rüstzeit gleicher Art bzw. ein Stillstand, geht nur
// „nachbearbeiten“; der Eintrag bleibt archiviert.
func TestReopenSetupRunningConflict(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"setup", "downtime"} {
		t.Run(kind, func(t *testing.T) {
			tx := testTx(t)
			id := newArchived(t, tx, kind)
			var infra string
			must(t, tx.QueryRow(ctx, `SELECT infrastructure_id::text FROM `+Kinds[kind].Table+` WHERE id = $1::uuid`, id).Scan(&infra))
			if kind == "setup" {
				_, err := tx.Exec(ctx, `INSERT INTO setup_times (infrastructure_id, started_at, reason_id, origin, status, max_minutes, grace_minutes, created_by)
					VALUES ($1::uuid, $2, (SELECT id FROM setup_reasons ORDER BY sort LIMIT 1), 'manual', 'running', 120, 15, $3::uuid)`, infra, ago(1), systemUser)
				must(t, err)
			} else {
				_, err := tx.Exec(ctx, `INSERT INTO downtimes (infrastructure_id, started_at, origin, created_by) VALUES ($1::uuid, $2, 'manual', $3::uuid)`, infra, ago(1), systemUser)
				must(t, err)
			}
			if _, err := Reopen(ctx, tx, reopenIn(kind, id, ModeOpen, "", "x")); !errors.Is(err, ErrRunning) {
				t.Fatalf("Wieder öffnen trotz laufendem Eintrag: %v", err)
			}
			if !readState(t, tx, kind, id).archived {
				t.Fatal("nach dem Konflikt nicht mehr archiviert")
			}
			// nachbearbeiten geht
			if _, err := Reopen(ctx, tx, reopenIn(kind, id, ModeKeep, "", "x")); err != nil {
				t.Fatalf("nachbearbeiten: %v", err)
			}
		})
	}
	// Ordnung & Sauberkeit ist eine andere Art: eine laufende Reinigung hindert die Rüstzeit nicht
	tx := testTx(t)
	id := newArchived(t, tx, "setup")
	var infra string
	must(t, tx.QueryRow(ctx, `SELECT infrastructure_id::text FROM setup_times WHERE id = $1::uuid`, id).Scan(&infra))
	_, err := tx.Exec(ctx, `INSERT INTO setup_times (infrastructure_id, started_at, reason_id, origin, status, max_minutes, grace_minutes, created_by, kind)
		VALUES ($1::uuid, $2, (SELECT id FROM setup_reasons ORDER BY sort LIMIT 1), 'manual', 'running', 120, 15, $3::uuid, 'clean')`, infra, ago(1), systemUser)
	must(t, err)
	if _, err := Reopen(ctx, tx, reopenIn("setup", id, ModeOpen, "", "x")); err != nil {
		t.Fatalf("Rüstzeit neben laufender Reinigung: %v", err)
	}
}

// Die Frist bis zum erneuten Archivieren zählt ab dem Zurückholen neu, mit voller Tagezahl
// (Entscheidung 11) – auch wenn der Abschluss viel länger zurückliegt.
func TestReopenThenArchiveAfterFullDays(t *testing.T) {
	ctx := context.Background()
	for _, kind := range allKinds {
		t.Run(kind, func(t *testing.T) {
			tx := testTx(t)
			id := newArchived(t, tx, kind)
			_, err := Reopen(ctx, tx, reopenIn(kind, id, ModeKeep, "", "Nachtrag"))
			must(t, err)
			n, err := Due(ctx, tx, kind, 10, testNow.Add(9*24*time.Hour), systemUser)
			must(t, err)
			if n != 0 || readState(t, tx, kind, id).archived {
				t.Fatalf("nach 9 Tagen wieder archiviert (%d)", n)
			}
			n, err = Due(ctx, tx, kind, 10, testNow.Add(10*24*time.Hour+time.Minute), systemUser)
			must(t, err)
			if n != 1 || !readState(t, tx, kind, id).archived {
				t.Fatalf("nach 10 Tagen nicht archiviert (%d)", n)
			}
		})
	}
}

// „Nur nachbearbeiten“ lässt updated_at stehen: Ersatz-Abschlusszeiten
// (COALESCE(resolved_at, updated_at), übersprungene Wartung) und die 90-Tage-Frist der
// Material-Rückgabe hängen daran.
func TestReopenKeepKeepsUpdatedAt(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"ticket", "fault", "task", "maintenance_task", "setup"} {
		t.Run(kind, func(t *testing.T) {
			tx := testTx(t)
			id := newArchived(t, tx, kind)
			var before, after time.Time
			must(t, tx.QueryRow(ctx, `SELECT updated_at FROM `+Kinds[kind].Table+` WHERE id = $1::uuid`, id).Scan(&before))
			_, err := Reopen(ctx, tx, reopenIn(kind, id, ModeKeep, "", "Nachtrag"))
			must(t, err)
			must(t, tx.QueryRow(ctx, `SELECT updated_at FROM `+Kinds[kind].Table+` WHERE id = $1::uuid`, id).Scan(&after))
			if !after.Equal(before) {
				t.Fatalf("updated_at %v → %v", before, after)
			}
		})
	}
}
