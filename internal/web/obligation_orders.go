package web

// Prüfpflicht erzeugt Wartungsauftrag (Betriebsmittel Teil 2). Der Erzeuger läuft im
// Prüfpflicht-Lauf (StartObligationReminders), also nie am Spiegel und nicht während der
// Wartung. Er legt Aufträge nur für Pflichten mit Schalter an, deren Fälligkeit im Vorlauf
// liegt; Anlagen im Bau bleiben außen vor. Die Meldung zum Auftrag ersetzt die
// Vorlauf-Erinnerung.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/maintenance"
)

// obligationOrderCond: Pflichten, für die jetzt ein Auftrag entsteht.
const obligationOrderCond = obligationDueCond + ` AND o.create_task AND o.kind IN ('inspection', 'replacement')
	AND o.task_due IS DISTINCT FROM o.next_due
	AND NOT EXISTS (SELECT 1 FROM infrastructure_construction c WHERE c.infrastructure_id = o.infrastructure_id)
	AND NOT EXISTS (SELECT 1 FROM maintenance_tasks t WHERE t.obligation_id = o.id AND t.status IN ('open', 'in_progress', 'pending'))`

// runObligationOrders legt die fälligen Aufträge an und meldet sie; liefert die Anzahl.
func (h *Handler) runObligationOrders(ctx context.Context) (int, error) {
	rows, err := h.db.Query(ctx, `SELECT o.id::text FROM infra_obligations o JOIN infrastructure i ON i.id = o.infrastructure_id
		WHERE `+obligationOrderCond+` ORDER BY o.next_due, o.id`)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	made := 0
	var firstErr error
	for _, id := range ids {
		ok, err := h.createObligationOrder(ctx, id)
		if err != nil { // eine Pflicht mit Fehler hält die anderen nicht auf
			componentLog("pruefpflichten").Error().Err(err).Str("pflicht", id).Msg("wartungsauftrag anlegen")
			if firstErr == nil {
				firstErr = err
			}
		}
		if ok {
			made++
		}
	}
	return made, firstErr
}

// createObligationOrder: eine Pflicht unter Sperre prüfen, Auftrag anlegen, Merker setzen, melden.
func (h *Handler) createObligationOrder(ctx context.Context, oid string) (bool, error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var (
		kind, title, basis, inspector, notes, infraID, infraName string
		responsible, createdBy                                   string
		due                                                      time.Time
	)
	err = tx.QueryRow(ctx, `SELECT o.kind, o.title, o.basis, o.inspector, o.notes, o.infrastructure_id::text, i.name, o.next_due,
			COALESCE((SELECT u.id::text FROM users u WHERE u.id = o.responsible_to AND u.active), ''),
			COALESCE(o.created_by, o.responsible_to,
				(SELECT u.id FROM users u WHERE u.active AND NOT u.is_bot AND u.role = 'admin' ORDER BY u.created_at, u.id LIMIT 1))::text
		FROM infra_obligations o JOIN infrastructure i ON i.id = o.infrastructure_id
		WHERE o.id = $1::uuid AND `+obligationOrderCond+` FOR UPDATE OF o`, oid).
		Scan(&kind, &title, &basis, &inspector, &notes, &infraID, &infraName, &due, &responsible, &createdBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // inzwischen erledigt, geändert oder schon beauftragt
	}
	if err != nil {
		return false, err
	}
	typ, prefix := maintenance.PlanInspection, "Prüfung: "
	if kind == "replacement" {
		typ, prefix = maintenance.PlanPreventive, "Wechsel: "
	}
	desc := []string{maintenance.ObligationLabel(kind) + " „" + title + "“, fällig am " + due.Format("02.01.2006") + "."}
	if basis != "" {
		desc = append(desc, "Grundlage: "+basis)
	}
	if inspector != "" {
		desc = append(desc, "Prüfer: "+inspector)
	}
	if notes != "" {
		desc = append(desc, notes)
	}
	taskID, err := maintenance.CreateObligationTaskTx(ctx, tx, maintenance.ObligationOrder{
		ObligationID: oid, InfraID: infraID, Title: prefix + title, Description: strings.Join(desc, "\n"), Type: typ,
		ResponsibleID: responsible, CreatedBy: createdBy, Due: due,
	})
	if err != nil || taskID == "" {
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE infra_obligations SET task_due = next_due, reminded_due = next_due WHERE id = $1::uuid`, oid); err != nil {
		return false, err
	}
	if err := historyTx(ctx, tx, "maintenance_task", taskID, "create", "", "", prefix+title,
		"Automatisch aus der "+maintenance.ObligationLabel(kind)+" angelegt", ""); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	h.notifyObligationOrder(ctx, infraID, responsible, fmt.Sprintf("🔧 Wartungsauftrag „%s“ an %s angelegt, fällig am %s.",
		prefix+title, infraName, due.Format("02.01.2006")), taskID)
	return true, nil
}

// notifyObligationOrder: an die verantwortliche Person, ersatzweise die Administratoren.
func (h *Handler) notifyObligationOrder(ctx context.Context, infraID, responsible, text, taskID string) {
	to := []string{responsible}
	if responsible == "" {
		to = h.adminIDs(ctx)
	}
	to, err := h.constructionRecipientsErr(ctx, "infrastructure", infraID, to)
	if err != nil {
		componentLog("benachrichtigung").Warn().Err(err).Str("auftrag", taskID).Msg("meldung zum wartungsauftrag entfällt - empfänger nicht ermittelbar")
		return
	}
	base := strings.TrimRight(strings.TrimSpace(h.mailConfig().PublicURL), "/")
	h.systemNotify(ctx, to, text+"\n"+base+"/maintenance/tasks/"+taskID)
}

// closeObligationOrder: nach einem direkten „Erledigt“ den offenen Auftrag der Pflicht schließen
// (in der Transaktion des Nachweises). Nur, wenn der Nachweis den Termin des Auftrags abdeckt –
// ein nachgetragener alter Nachweis lässt ihn stehen. Ohne nächste Fälligkeit (einmalig) zählt
// eine Durchführung ab dem Tag, an dem der Auftrag entstanden ist.
func closeObligationOrder(ctx context.Context, tx pgx.Tx, oid, logID string) (taskID string, blocked bool, err error) {
	var next, created *time.Time
	var done, due time.Time
	err = tx.QueryRow(ctx, `SELECT o.next_due, l.done_on, t.due_date, t.upcoming_from
		FROM infra_obligations o
		JOIN maintenance_tasks t ON t.obligation_id = o.id AND t.status IN ('open', 'in_progress', 'pending')
		JOIN infra_obligation_log l ON l.id = $2::uuid AND l.obligation_id = o.id
		WHERE o.id = $1::uuid`, oid, logID).Scan(&next, &done, &due, &created)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	// Kalendertage vergleichen: der Termin ist ein Zeitpunkt, sein Ortstag zählt (Sommerzeit)
	day := func(t time.Time) string { return t.Format("2006-01-02") }
	covered := next != nil && day(*next) > day(due.In(time.Local))
	if next == nil {
		covered = created == nil || day(done) >= day(*created)
	}
	if !covered {
		return "", false, nil
	}
	return maintenance.CloseObligationTaskTx(ctx, tx, oid, logID)
}
