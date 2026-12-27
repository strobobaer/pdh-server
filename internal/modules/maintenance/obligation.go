package maintenance

// Prüfpflicht und Wartungsauftrag (Betriebsmittel Teil 2): nächste Fälligkeit, Nachweis,
// Auftrag aus einer Pflicht. Ohne http: die Oberfläche (Erledigt, Erzeuger im
// Prüfpflicht-Lauf) und das Fertigstellen eines Auftrags nutzen dieselben Wege, je in
// einer Transaktion.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
)

// Ergebnis einer Prüfung (infra_obligation_log.result).
const (
	CheckOK      = "ok"
	CheckDefects = "defects"
)

// obligationClosedNote: Bemerkung am Auftrag, den ein direktes „Erledigt“ schließt.
const obligationClosedNote = "Erledigt durch Nachweis an der Anlage"

// ObligationLabel: Bezeichnung der Arten mit Fälligkeit (für Verlauf und Meldungen).
func ObligationLabel(kind string) string {
	if kind == "replacement" {
		return "Wechselfrist"
	}
	return "Prüfpflicht"
}

// MonthEnd: letzter Tag des Monats von d.
func MonthEnd(d time.Time) time.Time {
	return time.Date(d.Year(), d.Month()+1, 0, 0, 0, 0, 0, d.Location())
}

// ObligationNextDue: nächste Fälligkeit nach einer Durchführung (nil = ohne Frist). Mit
// monthEnd gilt das Ende des Zielmonats („zum Monatsende“, TÜV).
func ObligationNextDue(done time.Time, months int, monthEnd bool) *time.Time {
	if months <= 0 {
		return nil
	}
	if monthEnd { // vom Ersten aus rechnen: 31.01. + 1 Monat ist der 28.02., nicht der März
		t := MonthEnd(time.Date(done.Year(), done.Month()+time.Month(months), 1, 0, 0, 0, 0, done.Location()))
		return &t
	}
	t := done.AddDate(0, months, 0)
	return &t
}

// Proof: Nachweis einer Durchführung.
type Proof struct {
	ObligationID string
	TaskID       string // Auftrag, in dem geprüft wurde ("" = direkt erfasst)
	Done         time.Time
	Result       string // CheckOK oder CheckDefects
	Note         string
	UserID       string
}

// RecordedProof: was der Nachweis getroffen hat.
type RecordedProof struct {
	LogID, Title, Kind, InfraID string
}

// RecordProofTx schreibt den Nachweis und setzt letzte Durchführung und nächste Fälligkeit.
// Sperrt die Pflicht bis zum Ende der Transaktion.
func RecordProofTx(ctx context.Context, tx pgx.Tx, p Proof) (RecordedProof, error) {
	var out RecordedProof
	var months int
	var monthEnd bool
	if err := tx.QueryRow(ctx, `SELECT interval_months, month_end, title, kind, infrastructure_id::text
		FROM infra_obligations WHERE id = $1::uuid FOR UPDATE`, p.ObligationID).
		Scan(&months, &monthEnd, &out.Title, &out.Kind, &out.InfraID); err != nil {
		return out, err
	}
	if err := tx.QueryRow(ctx, `INSERT INTO infra_obligation_log (obligation_id, done_on, result, note, done_by, task_id)
		VALUES ($1::uuid, $2, $3, $4, NULLIF($5, '')::uuid, NULLIF($6, '')::uuid) RETURNING id::text`,
		p.ObligationID, p.Done, p.Result, strings.TrimSpace(p.Note), p.UserID, p.TaskID).Scan(&out.LogID); err != nil {
		return out, err
	}
	// zwischen dem vorverlegten Prüftermin und der Frist geprüft: der Rhythmus zählt ab der Frist
	base, err := duedate.RhythmBase(ctx, tx, duedate.Obligation, p.ObligationID, p.Done)
	if err != nil {
		return out, err
	}
	_, err = tx.Exec(ctx, `UPDATE infra_obligations SET last_done = $2, next_due = $3, reminded_due = NULL,
		overdue_reminded_due = NULL, updated_at = NOW() WHERE id = $1::uuid`,
		p.ObligationID, p.Done, ObligationNextDue(base, months, monthEnd))
	return out, err
}

// ObligationOrder: Angaben für den Auftrag aus einer Pflicht.
type ObligationOrder struct {
	ObligationID, InfraID, Title, Description string
	Type                                      PlanType
	ResponsibleID, CreatedBy                  string
	Due                                       time.Time // Kalendertag
}

// CreateObligationTaskTx legt den Auftrag an. id "" = zur Pflicht gibt es schon einen offenen.
func CreateObligationTaskTx(ctx context.Context, tx pgx.Tx, o ObligationOrder) (string, error) {
	title := []rune(o.Title)
	if len(title) > 255 {
		title = title[:255]
	}
	var id string
	err := tx.QueryRow(ctx, `INSERT INTO maintenance_tasks
		  (title, description, type, infrastructure_id, priority, status, assigned_to, responsible_to, due_date,
		   upcoming_from, created_by, obligation_id)
		VALUES ($1, $2, $3, $4::uuid, $5, 'open', NULLIF($6, '')::uuid, NULLIF($6, '')::uuid, $7, $8::date, $9::uuid, $10::uuid)
		ON CONFLICT (obligation_id) WHERE obligation_id IS NOT NULL AND status IN ('open', 'in_progress', 'pending') DO NOTHING
		RETURNING id::text`,
		string(title), o.Description, o.Type, o.InfraID, PrioMedium, o.ResponsibleID,
		time.Date(o.Due.Year(), o.Due.Month(), o.Due.Day(), 0, 0, 0, 0, time.Local),
		time.Now().Format("2006-01-02"), o.CreatedBy, o.ObligationID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err == nil { // der Auftrag an einem Arbeitstag; die Frist der Pflicht (next_due) bleibt
		var confirmed bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM due_shifts s JOIN infra_obligations o ON o.id = s.ref_id
			WHERE s.ref_type = $1 AND s.ref_id = $2::uuid AND s.confirmed_at IS NOT NULL AND s.planned_day = o.next_due)`,
			duedate.Obligation, o.ObligationID).Scan(&confirmed); err != nil {
			return "", err
		}
		if confirmed { // die Frist wurde bewusst auf einen freien Tag gelegt: der Auftrag bleibt dort
			err = duedate.Confirm(ctx, tx, duedate.Maintenance, id, o.Due, "")
		} else {
			duedate.Apply(ctx, tx, duedate.Maintenance, id, true)
		}
	}
	return id, err
}

// CloseObligationTaskTx: die Pflicht wurde direkt als erledigt erfasst – der offene Auftrag
// ist damit erledigt, der Nachweis verweist auf ihn. Mit vorgemerktem oder reserviertem
// Material bleibt er offen (blocked), damit nichts ungeprüft gebucht oder freigegeben wird.
func CloseObligationTaskTx(ctx context.Context, tx pgx.Tx, obligationID, logID string) (taskID string, blocked bool, err error) {
	var parts bool
	err = tx.QueryRow(ctx, `SELECT t.id::text, EXISTS (SELECT 1 FROM maintenance_task_pending_parts p WHERE p.task_id = t.id)
		FROM maintenance_tasks t WHERE t.obligation_id = $1::uuid AND t.status IN ('open', 'in_progress', 'pending') FOR UPDATE`,
		obligationID).Scan(&taskID, &parts)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if parts {
		return taskID, true, nil
	}
	if _, err = tx.Exec(ctx, `UPDATE maintenance_tasks SET status = 'done', completed_at = NOW(), notes = $2,
		no_parts_needed = TRUE, updated_at = NOW() WHERE id = $1::uuid`, taskID, obligationClosedNote); err != nil {
		return "", false, err
	}
	_, err = tx.Exec(ctx, `UPDATE infra_obligation_log SET task_id = $2::uuid WHERE id = $1::uuid`, logID, taskID)
	return taskID, false, err
}

// NotifyCompleted: Folgen eines abgeschlossenen Auftrags (Protokoll, Ereignis), für Wege, die
// ihn selbst abschließen.
func NotifyCompleted(ctx context.Context, taskID, userID string) {
	runCompletedHooks(ctx, taskID, userID)
	if eventBus != nil {
		eventBus.Publish("maintenance.task_completed", map[string]interface{}{"id": taskID, "completed_by": userID})
	}
}

// pendingProof: Pflicht, deren Nachweis beim Abschluss dieses Auftrags noch fehlt ("" = keine).
func (r *Repository) pendingProof(ctx context.Context, taskID string) (string, error) {
	var id string
	err := r.db.QueryRow(ctx, `SELECT t.obligation_id::text FROM maintenance_tasks t
		WHERE t.id = $1::uuid AND t.obligation_id IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM infra_obligation_log l WHERE l.task_id = t.id)`, taskID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// markDoneWithProof: Auftrag abschließen und Nachweis samt Verlauf in einer Transaktion.
func (r *Repository) markDoneWithProof(ctx context.Context, taskID, userID, obligationID string, in *CompleteTaskInput) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Reihenfolge der Sperren wie beim direkten „Erledigt“: erst die Pflicht, dann der Auftrag
	if _, err := tx.Exec(ctx, `SELECT 1 FROM infra_obligations WHERE id = $1::uuid FOR UPDATE`, obligationID); err != nil {
		return err
	}
	if err := markDoneTx(ctx, tx, taskID, strings.TrimSpace(in.Notes), in.DurationMin, in.NoPartsNeeded); err != nil {
		return err
	}
	now := time.Now()
	done := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC) // Ortstag, wie pgx DATE liefert
	p, err := RecordProofTx(ctx, tx, Proof{ObligationID: obligationID, TaskID: taskID, Done: done,
		Result: in.CheckResult, Note: in.CheckNote, UserID: userID})
	if err != nil {
		return err
	}
	res := "ohne Mängel"
	if in.CheckResult == CheckDefects {
		res = "mit Mängeln"
	}
	label := ObligationLabel(p.Kind)
	if _, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		VALUES ('infrastructure', $1, 'update', $2, '', $3, $4, NULLIF($5, '')::uuid)`,
		p.InfraID, label, p.Title+" – "+done.Format("02.01.2006")+" "+res, label+" durchgeführt", userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
