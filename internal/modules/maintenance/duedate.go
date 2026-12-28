package maintenance

import (
	"context"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/assignees"
	"pdh/internal/core/duedate"
)

// Fälligkeiten an Arbeitstagen (internal/core/duedate): Prüfung von Handeingaben und Aufträge aus Plänen.

// CheckDue prüft die von Hand eingegebene Fälligkeit vor dem Anlegen (*duedate.FreeDayError = Rückfrage).
func (s *Service) CheckDue(ctx context.Context, in *CreateTaskInput, a duedate.Answer) error {
	day, err := time.ParseInLocation("2006-01-02", in.DueDate, time.Local)
	if err != nil {
		return nil
	}
	var people []string // die Hauptperson zählt
	if p := nullID(assignees.Main(assignees.Reconcile(nil, in.Assignees, in.AssignedTo), in.AssignedTo)); p != nil {
		people = []string{*p}
	}
	res, err := duedate.Hand(ctx, s.repo.db, duedate.HandInput{RefType: duedate.Maintenance, People: people, Day: day}, a)
	if err != nil {
		return err
	}
	in.DueDate, in.due = res.Day.Format("2006-01-02"), res
	return nil
}

// CheckTaskDue: Handeingabe zu einem vorhandenen Auftrag (id); dayText "" oder ungültig = nichts zu prüfen.
// Liefert den zu speichernden Tag.
func (s *Service) CheckTaskDue(ctx context.Context, id, dayText string, a duedate.Answer) (string, duedate.HandResult, error) {
	day, err := time.ParseInLocation("2006-01-02", dayText, time.Local)
	if err != nil {
		return dayText, duedate.HandResult{}, nil
	}
	res, err := duedate.Hand(ctx, s.repo.db, duedate.HandInput{RefType: duedate.Maintenance, ID: id, Day: day}, a)
	if err != nil {
		return dayText, res, err
	}
	return res.Day.Format("2006-01-02"), res, nil
}

// SetDue: geprüfte Handeingabe (CheckTaskDue); UpdateTask speichert ihren Merker mit dem Datum.
func (in *UpdateTaskInput) SetDue(res duedate.HandResult, userID string) {
	in.due, in.dueBy = res, validUserID(userID)
}

// CheckPlanDue: von Hand gesetzter „nächster Termin“ eines Plans (planID "" = neuer Plan).
func (s *Service) CheckPlanDue(ctx context.Context, planID string, in *PlanInput, a duedate.Answer) (duedate.HandResult, error) {
	field := &in.NextDueAt
	if *field == "" && planID == "" {
		field = &in.FirstDueAt
	}
	day, err := time.ParseInLocation("2006-01-02", *field, time.Local)
	if err != nil || in.CounterFieldID != "" {
		return duedate.HandResult{}, nil
	}
	var stored []string // wie beim Speichern (updatePlanTx)
	if planID != "" && in.Assignees != nil && in.AssignedTo != nil {
		if stored, err = assignees.List(ctx, s.repo.db, assignees.MaintPlan, planID); err != nil {
			return duedate.HandResult{}, err
		}
	}
	var people []string
	if p := nullID(assignees.Main(assignees.Reconcile(stored, in.Assignees, in.AssignedTo), in.AssignedTo)); p != nil {
		people = []string{*p}
	}
	ref := duedate.HandInput{RefType: duedate.Plan, ID: planID, Day: day, People: people}
	res, err := duedate.Hand(ctx, s.repo.db, ref, a)
	if err != nil {
		return res, err
	}
	in.due = res
	*field = res.Day.Format("2006-01-02")
	if res.Same() { // unverändert: nicht schreiben
		in.NextDueAt, in.FirstDueAt = "", ""
	}
	return res, nil
}

// SetDueBy: wer den geprüften Termin gesetzt hat – für Aufrufer, die den Speicher direkt nutzen.
func (in *PlanInput) SetDueBy(userID string) { in.dueBy = validUserID(userID) }

// confirmDue: confirm_due als Adresszusatz (Anlegen eines Plans).
func confirmDue(r *http.Request) bool { return r.URL.Query().Get("confirm_due") == "1" }

// applyPlanTaskTx: Fälligkeit eines Auftrags aus dem Plan – ist der nächste Termin am Plan von Hand auf
// diesen Tag bestätigt, bleibt er, sonst gilt die Regel. Ein Fehler lässt das Datum stehen (Sicherungspunkt).
func applyPlanTaskTx(ctx context.Context, tx pgx.Tx, planID, taskID, userID string) error {
	var day time.Time
	err := tx.QueryRow(ctx, `SELECT s.set_day FROM due_shifts s JOIN maintenance_tasks mt ON mt.id = $2::uuid
		WHERE s.ref_type = 'maintenance_plan' AND s.ref_id = $1::uuid AND s.confirmed_at IS NOT NULL AND s.set_day = pdh_local_day(mt.due_date)`,
		planID, taskID).Scan(&day)
	switch {
	case err == nil:
		return duedate.Confirm(ctx, tx, duedate.Maintenance, taskID, day, validUserID(userID))
	case ignoreNoRows(err) != nil:
		return err
	}
	duedate.Apply(ctx, tx, duedate.Maintenance, taskID, true)
	return nil
}
