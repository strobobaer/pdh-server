package maintenance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"

	"pdh/internal/core/addins"
	"pdh/internal/core/assignees"
	"pdh/internal/core/duedate"
	"pdh/internal/modules/inventory"
	"pdh/pkg/appsettings"
	"pdh/pkg/database"
)

type Service struct{ repo *Repository }

func NewService(repo *Repository) *Service { return &Service{repo: repo} }

// Repo: Zugriff auf das Repository (Web-Oberflaeche).
func (s *Service) Repo() *Repository { return s.repo }

var (
	eventBus   *addins.EventBus
	invService *inventory.Service
)

// SetEventBus verbindet das Modul mit dem Add-in-Ereignis-Bus (main.go).
func SetEventBus(b *addins.EventBus) { eventBus = b }

// SetInventoryService verbindet das Modul mit dem Lager (Reservieren/Buchen).
func SetInventoryService(inv *inventory.Service) { invService = inv }

// completedHooks laufen nach jedem erfolgreichen Abschluss – egal ueber
// welchen Weg (Assistent, Leitstand, API). Genutzt fuer Protokoll-PDF und
// Rueckmeldung.
var (
	completedHooksMu sync.RWMutex
	completedHooks   []func(ctx context.Context, taskID, userID string)
)

// OnTaskCompleted meldet eine Funktion fuer abgeschlossene Auftraege an.
func OnTaskCompleted(fn func(ctx context.Context, taskID, userID string)) {
	completedHooksMu.Lock()
	defer completedHooksMu.Unlock()
	completedHooks = append(completedHooks, fn)
}

func runCompletedHooks(ctx context.Context, taskID, userID string) {
	completedHooksMu.RLock()
	hooks := append([]func(context.Context, string, string){}, completedHooks...)
	completedHooksMu.RUnlock()
	for _, fn := range hooks {
		runCompletedHook(context.WithoutCancel(ctx), fn, taskID, userID)
	}
}

// runCompletedHook: ein fehlerhafter Hook (Protokoll, Rueckmeldung) darf den
// bereits gespeicherten Abschluss nicht mehr abbrechen.
func runCompletedHook(ctx context.Context, fn func(context.Context, string, string), taskID, userID string) {
	defer func() {
		if r := recover(); r != nil {
			log.Error().Interface("panic", r).Str("task", taskID).Msg("wartung: abschluss-hook abgestuerzt")
		}
	}()
	fn(ctx, taskID, userID)
}

// IsInputError: Fehler stammt aus einer ungueltigen Eingabe (HTTP 400).
func IsInputError(err error) bool { return errors.Is(err, ErrInput) }

// InputMessage: Meldung eines Eingabefehlers ohne Praefix.
func InputMessage(err error) string {
	return strings.TrimPrefix(err.Error(), ErrInput.Error()+": ")
}

// ── Plaene ───────────────────────────────────────────────────

func (s *Service) ListPlans(ctx context.Context, infraID string) ([]*MaintenancePlan, error) {
	return s.repo.ListPlans(ctx, infraID, false)
}

func (s *Service) GetPlan(ctx context.Context, id string) (*MaintenancePlan, error) {
	return s.repo.GetPlan(ctx, id)
}

// CreatePlan legt den Plan an und sofort seinen ersten Auftrag.
func (s *Service) CreatePlan(ctx context.Context, in *PlanInput, userID string) (string, error) {
	in.dueBy = validUserID(userID)
	id, err := s.repo.CreatePlan(ctx, in, userID)
	if err != nil {
		return "", err
	}
	_, err = s.repo.ensureTaskForPlan(ctx, id, userID, time.Now())
	return id, err
}

func (s *Service) UpdatePlan(ctx context.Context, id string, in *PlanInput, userID string) error {
	in.dueBy = validUserID(userID)
	if err := s.repo.UpdatePlan(ctx, id, in); err != nil {
		return err
	}
	_, err := s.repo.ensureTaskForPlan(ctx, id, userID, time.Now())
	return err
}

func (s *Service) SetPlanActive(ctx context.Context, id string, active bool) error {
	return s.repo.SetPlanActive(ctx, id, active)
}

// PlanActivated: Folgen des Einschaltens nachholen (siehe Repository.PlanActivated).
func (s *Service) PlanActivated(ctx context.Context, id string) error {
	return s.repo.PlanActivated(ctx, id)
}

func (s *Service) DuplicatePlan(ctx context.Context, id, userID string) (string, error) {
	newID, err := s.repo.DuplicatePlan(ctx, id, userID)
	if err == nil {
		_, err = s.repo.ensureTaskForPlan(ctx, newID, userID, time.Now())
	}
	return newID, err
}

// EnsurePlanTask: Auftrag zum Plan anlegen, falls keiner offen ist.
func (s *Service) EnsurePlanTask(ctx context.Context, planID, userID string) error {
	_, err := s.repo.ensureTaskForPlan(ctx, planID, userID, time.Now())
	return err
}

// GenerateTasks: fehlende Auftraege fuer aktive Plaene anlegen (je Plan genau einer).
func (s *Service) GenerateTasks(ctx context.Context, userID string) (int, error) {
	return s.repo.EnsurePlanTasks(ctx)
}

// ── Auftraege ────────────────────────────────────────────────

func (s *Service) ListTasks(ctx context.Context, status TaskStatus, infraID string) ([]*MaintenanceTask, error) {
	return s.repo.ListTasks(ctx, status, infraID)
}

func (s *Service) GetTaskByID(ctx context.Context, id string) (*MaintenanceTask, error) {
	return s.repo.GetTaskByID(ctx, id)
}

func (s *Service) GetDueToday(ctx context.Context) ([]*MaintenanceTask, error) {
	return s.repo.GetDueToday(ctx)
}

// CreateTask: Auftrag (meist ohne Plan) anlegen, optional mit Checklisten.
func (s *Service) CreateTask(ctx context.Context, in *CreateTaskInput, userID string) (*MaintenanceTask, error) {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return nil, fieldErr("title", "Bitte einen Titel angeben")
	}
	if strings.TrimSpace(in.InfrastructureID) == "" {
		return nil, fieldErr("infrastructure_id", "Bitte eine Anlage wählen")
	}
	if err := checkTypePriority(&in.Type, &in.Priority); err != nil {
		return nil, err
	}
	due, err := time.ParseInLocation("2006-01-02", in.DueDate, time.Local)
	if err != nil {
		days := appsettings.GetInt(ctx, s.repo.db, appsettings.KeyDefaultDueDaysMaintenance, appsettings.DefaultDueDaysFallback)
		due = dayStart(time.Now()).AddDate(0, 0, days)
	}
	var ids []string
	in.Assignees = assignees.Reconcile(nil, in.Assignees, in.AssignedTo)
	if len(in.Assignees) > 0 {
		if ids, err = assignees.Check(ctx, s.repo.db, in.Assignees); err != nil {
			return nil, assigneeErr(err)
		}
	}
	in.AssignedTo = assignees.Main(in.Assignees, in.AssignedTo)
	t := &MaintenanceTask{PlanID: nullID(in.PlanID), Title: in.Title, Description: strings.TrimSpace(in.Description),
		Type: in.Type, InfrastructureID: in.InfrastructureID, Priority: in.Priority, AssignedTo: nullID(in.AssignedTo),
		DueDate: due, CreatedBy: userID, CostCenterID: nullID(in.CostCenterID)}
	t.due, t.assigneeIDs = in.due, ids
	if err := s.repo.CreateTask(ctx, t); err != nil {
		return nil, err
	}
	if !in.due.Confirmed {
		if day, ok := duedate.Apply(ctx, s.repo.db, duedate.Maintenance, t.ID, true); ok {
			t.DueDate = duedate.OnDay(t.DueDate, day)
		}
	}
	for _, tpl := range in.TemplateIDs {
		if strings.TrimSpace(tpl) != "" {
			if _, err := s.repo.AddTemplateSteps(ctx, t.ID, tpl); err != nil && !IsInputError(err) {
				return t, err
			}
		}
	}
	return t, nil
}

// UpdateTask: Auftrag aendern. Wie beim Anlegen braucht er eine Anlage;
// Leeren der Anlage wird abgewiesen statt still uebergangen.
func (s *Service) UpdateTask(ctx context.Context, id string, in *UpdateTaskInput) error {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return inputErr("Bitte einen Titel angeben")
	}
	in.InfrastructureID = strings.TrimSpace(in.InfrastructureID)
	if in.InfrastructureID == "" {
		return inputErr("Bitte eine Anlage wählen")
	}
	if in.Priority == "" {
		in.Priority = PrioMedium
	}
	return s.repo.UpdateTask(ctx, id, in)
}

func (s *Service) UpdateDueDate(ctx context.Context, id string, due time.Time) error {
	return s.repo.UpdateDueDate(ctx, id, due)
}

// UpdateDueDateHand: Handeingabe samt Merker in einer Transaktion.
func (s *Service) UpdateDueDateHand(ctx context.Context, id string, due time.Time, check duedate.HandResult, userID string) error {
	return s.repo.updateDueDate(ctx, id, due, check, validUserID(userID))
}

func (s *Service) DeleteTask(ctx context.Context, id string) error {
	return s.repo.DeleteTask(ctx, id)
}

// DropNewTask: eben angelegten Auftrag wieder entfernen (Repository.DropNewTask).
func (s *Service) DropNewTask(ctx context.Context, id string) error {
	return s.repo.DropNewTask(ctx, id)
}

// StartTask: Auftrag beginnen (in Arbeit).
func (s *Service) StartTask(ctx context.Context, id, userID string) error {
	return s.repo.SetStatus(ctx, id, TaskInProgress)
}

// Accept: Leitstand „Annehmen“ – zuweisen und starten; liefert, was sich an den Zuständigen geändert hat.
func (s *Service) Accept(ctx context.Context, id, assigneeID, actorID string) (assignees.Change, error) {
	return s.repo.Assign(ctx, id, assigneeID, actorID)
}

// Wait: Auftrag auf „Wartet“; der Termin bleibt, die Wiedervorlage setzt der Aufrufer.
func (s *Service) Wait(ctx context.Context, id string) error {
	return s.repo.SetStatus(ctx, id, TaskPending)
}

// Skip: Termin ueberspringen – der Plan bekommt seinen naechsten Auftrag.
func (s *Service) Skip(ctx context.Context, id, userID string) (*time.Time, error) {
	if err := s.repo.markSkipped(ctx, id); err != nil {
		return nil, err
	}
	return s.repo.ScheduleNext(ctx, id, userID, false)
}

// TaskSkipped: Folgetermin fuer einen bereits uebersprungenen Auftrag planen.
func (s *Service) TaskSkipped(ctx context.Context, taskID, userID string) (*time.Time, error) {
	return s.repo.ScheduleNext(ctx, taskID, userID, false)
}

// NextTermForTask: nächster Termin des Plans (geplant oder als Auftrag).
func (s *Service) NextTermForTask(ctx context.Context, taskID string) *NextTerm {
	return s.repo.NextTermForTask(ctx, taskID, time.Now())
}

// ── Schritte ─────────────────────────────────────────────────

// Steps: Schritte eines Auftrags zum Ansehen – schreibt nichts (StepsView). Bei einem offenen
// Plan-Auftrag, an dem noch nichts erfasst ist, tragen noch nicht angelegte Punkte ihre Vorschau-Kennung.
func (s *Service) Steps(ctx context.Context, taskID string) ([]*TaskStep, error) {
	return s.repo.StepsView(ctx, taskID)
}

// ResolveStep: Kennung eines Punkts (auch Vorschau, Messwert, Alias) wie beim Speichern auflösen.
func (s *Service) ResolveStep(ctx context.Context, taskID, ref string) (string, error) {
	return s.repo.ResolveStep(ctx, taskID, ref)
}

// SaveStep: ohne Stand (Version nil) – stepID ist eine gespeicherte Kennung, eine Vorschau-Kennung (StepRef)
// oder ein Alias. Siehe SaveStepWith.
func (s *Service) SaveStep(ctx context.Context, taskID, stepID, value string, done bool, userID string) (*TaskStep, error) {
	return s.SaveStepWith(ctx, StepSave{TaskID: taskID, StepRef: stepID, Value: value, Done: done, UserID: userID})
}

// SaveStepWith: ein Punkt in einer Transaktion – Sperre des Auftrags, Kennung auflösen (der erste gespeicherte
// Punkt legt die Liste an), Stand prüfen, schreiben (Repository.SaveStepTx). Jeder Fehler rollt zurück, auch
// das Anlegen der Liste. Die Antwort trägt die echte Kennung und die neue Version; ein *StepConflict den
// jetzigen Stand.
func (s *Service) SaveStepWith(ctx context.Context, in StepSave) (*TaskStep, error) {
	return s.repo.saveStepWith(ctx, in)
}

// ── Abschluss ────────────────────────────────────────────────

// stockErr: Fehler beim Verbuchen des Materials. Was das Lager fachlich ablehnt (auch ein Auslöser), ist eine
// Eingabe mit dessen Text; ein Fehler der Datenbank bleibt einer – die Anzeige macht daraus den allgemeinen
// Satz (database.UserError), und die App versucht es noch einmal.
func stockErr(what string, err error) error {
	if database.Technical(err) {
		return fmt.Errorf("%s: %w", what, err)
	}
	return inputErr(what + ": " + database.UserError(err).Error())
}

// Complete schliesst einen Auftrag ab: Pflichtpunkte, mindestens eine
// Massnahme, Ersatzteile oder „kein Material“. Reservierte Teile werden zum
// Verbrauch, vorgemerkte gebucht – alles in einer Transaktion (completeTx).
// Danach: Checklisten-Takt fortschreiben,
// Folgetermin planen, Protokoll und Rueckmeldung (Hooks), Add-in-Ereignis.
func (s *Service) Complete(ctx context.Context, taskID, userID string, in *CompleteTaskInput) error {
	t, err := s.repo.GetTaskByID(ctx, taskID)
	if err != nil {
		return inputErr("Auftrag nicht gefunden")
	}
	if !t.IsOpen() {
		return inputErr("Der Auftrag ist bereits abgeschlossen")
	}
	booked, err := s.completeTx(ctx, taskID, userID, in)
	if err != nil {
		return err
	}
	// ab hier ist der Abschluss gespeichert
	inventory.PublishBooked(booked...)
	// Takt der enthaltenen Plan-Checklisten fortschreiben
	_, _ = s.repo.db.Exec(ctx, `UPDATE maintenance_plan_checklists SET last_done_at = NOW()
		WHERE id IN (SELECT DISTINCT plan_checklist_id FROM maintenance_task_steps WHERE task_id=$1::uuid AND plan_checklist_id IS NOT NULL)`, taskID)
	s.repo.scheduleNextLogged(ctx, taskID, userID, true)
	runCompletedHooks(ctx, taskID, userID)
	if eventBus != nil {
		eventBus.Publish("maintenance.task_completed", map[string]interface{}{
			"id": taskID, "completed_by": userID, "notes": in.Notes, "duration_min": in.DurationMin,
		})
	}
	return nil
}

// completeTx: Prüfungen, Material, Nachweis und „erledigt“ in einer Transaktion – ganz oder gar nicht. Liefert die
// gebuchten Bewegungen (Ereignisse schickt der Aufrufer nach dem Commit). Gleichzeitige Abschlüsse warten an der
// Sperre des Auftrags; der zweite findet ihn erledigt und bucht nichts.
//
// Reihenfolge der Sperren: Auftrag (LockTask, wie beim Speichern der Punkte und beim Löschen), Pflicht und Zeile des
// Auftrags (wie beim direkten „Erledigt“ der Pflicht), dann das Lager (ConsumeReservationsInTx). Den Plan braucht
// der Abschluss hier nicht; Takt und Folgetermin folgen erst nach dem Commit.
func (s *Service) completeTx(ctx context.Context, taskID, userID string, in *CompleteTaskInput) ([]*inventory.StockMovement, error) {
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err := LockTask(ctx, tx, taskID); err != nil {
		return nil, err
	}
	proof, err := pendingProof(ctx, tx, taskID)
	if err != nil {
		return nil, err
	}
	if proof != "" {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM infra_obligations WHERE id = $1::uuid FOR UPDATE`, proof); err != nil {
			return nil, err
		}
	}
	var open bool
	err = tx.QueryRow(ctx, `SELECT status IN `+openStatuses+` FROM maintenance_tasks WHERE id = $1::uuid FOR NO KEY UPDATE`, taskID).Scan(&open)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, inputErr("Auftrag nicht gefunden")
	}
	if err != nil {
		return nil, err
	}
	if !open {
		return nil, inputErr("Der Auftrag ist bereits abgeschlossen")
	}
	if in.RefuseOthers { // unter der Sperre: Wer eben einen Punkt gespeichert hat, steht hier schon drin
		busy, err := OthersOpenTx(ctx, tx, taskID, userID)
		if err != nil {
			return nil, err
		}
		if busy {
			return nil, ErrOthersWorking
		}
	}
	if a := strings.TrimSpace(in.Action); a != "" {
		if _, err := addAction(ctx, tx, taskID, a, userID); err != nil {
			return nil, err
		}
	}
	// Abgleich mit dem Plan, Pflichtprüfung und „erledigt“ unter derselben Sperre: Leert jemand gerade einen
	// Pflichtpunkt, wird der Abschluss abgelehnt statt mit altem Stand durchzugehen.
	if err := s.repo.EnsureStepsTx(ctx, tx, taskID); err != nil {
		return nil, err
	}
	if proof != "" { // die Pflicht kann beim Warten auf ihre Sperre gelöscht worden sein
		if proof, err = pendingProof(ctx, tx, taskID); err != nil {
			return nil, err
		}
	}
	missing, err := missingRequired(ctx, tx, taskID)
	if err != nil {
		return nil, err
	}
	if len(missing) > 0 {
		return nil, inputErr("Bitte zuerst die Checkliste ausfüllen: " + strings.Join(missing, ", "))
	}
	if n, err := countActions(ctx, tx, taskID); err != nil {
		return nil, err
	} else if n == 0 {
		return nil, inputErr("Bitte kurz beschreiben, was gemacht wurde (Maßnahme)")
	}
	// Auftrag aus einer Prüfpflicht braucht das Ergebnis
	if proof != "" && in.CheckResult != CheckOK && in.CheckResult != CheckDefects {
		return nil, inputErr("Der Auftrag gehört zu einer Prüfpflicht – bitte unter „Fertigstellen“ das Ergebnis der Prüfung angeben (in Ordnung oder Mängel)")
	}
	parts, err := pendingParts(ctx, tx, taskID)
	if err != nil {
		return nil, err
	}
	if !in.NoPartsNeeded && len(parts) == 0 {
		return nil, inputErr("Bitte verwendetes Material erfassen oder „Kein Material verwendet“ bestätigen")
	}
	var booked []*inventory.StockMovement
	if invService != nil {
		// Reservierungen sind bereits abgebucht und werden zum Verbrauch
		if booked, err = invService.ConsumeReservationsInTx(ctx, tx, "maintenance_task", taskID); err != nil {
			return nil, stockErr("Reservierungen konnten nicht verbucht werden", err)
		}
		// übrig sind alte, noch nicht abgebuchte Vormerkungen
		if parts, err = pendingParts(ctx, tx, taskID); err != nil {
			return nil, err
		}
		for _, pp := range parts {
			if err := inventory.DeletePending(ctx, tx, "maintenance_task", taskID, pp.ID); err != nil {
				return nil, stockErr("Buchung für „"+pp.PartName+"“ fehlgeschlagen", err)
			}
			m, err := invService.BookInTx(ctx, tx, &inventory.BookMovementInput{
				PartID: pp.PartID, Type: inventory.MovementOut, Qty: pp.Qty, StorageNodeID: pp.StorageNodeID,
				Reference: "Wartungsauftrag " + taskID, MaintenanceTaskID: taskID,
			}, pp.CreatedBy)
			if err != nil {
				return nil, stockErr("Buchung für „"+pp.PartName+"“ fehlgeschlagen", err)
			}
			booked = append(booked, m)
		}
	}
	if err := markDoneTx(ctx, tx, taskID, strings.TrimSpace(in.Notes), in.DurationMin, in.NoPartsNeeded); err != nil {
		return nil, err
	}
	if proof != "" {
		if err := completeProofTx(ctx, tx, taskID, userID, proof, in); err != nil {
			return nil, err
		}
	}
	return booked, tx.Commit(ctx)
}

// CompleteTaskValidated: bisheriger Name (Leitstand, API).
func (s *Service) CompleteTaskValidated(ctx context.Context, taskID, userID string, in *CompleteTaskInput, noPartsNeeded bool) error {
	in.NoPartsNeeded = noPartsNeeded
	return s.Complete(ctx, taskID, userID, in)
}

// ── Massnahmen & Ersatzteile ─────────────────────────────────

func (s *Service) AddAction(ctx context.Context, taskID, description, userID string) (*TaskAction, error) {
	if strings.TrimSpace(description) == "" {
		return nil, inputErr("Beschreibung ist Pflicht")
	}
	return s.repo.AddAction(ctx, taskID, strings.TrimSpace(description), userID)
}

func (s *Service) GetActions(ctx context.Context, taskID string) ([]*TaskAction, error) {
	return s.repo.GetActions(ctx, taskID)
}

func (s *Service) DeleteAction(ctx context.Context, taskID, id string) error {
	return s.repo.DeleteAction(ctx, taskID, id)
}

// AddPendingPart: Ersatzteil reservieren (Lager bucht sofort ab) bzw. vormerken.
func (s *Service) AddPendingPart(ctx context.Context, taskID string, in *AddPendingPartInput, userID string) (*PendingPart, error) {
	if in.PartID == "" || in.StorageNodeID == "" {
		return nil, inputErr("Ersatzteil und Lagerort sind Pflicht")
	}
	if in.Qty <= 0 {
		return nil, inputErr("Menge muss größer als 0 sein")
	}
	if invService != nil {
		id, err := invService.Reserve(ctx, "maintenance_task", taskID, in.PartID, in.StorageNodeID, in.Qty, userID)
		if err != nil {
			return nil, err
		}
		return &PendingPart{ID: id, TaskID: taskID, PartID: in.PartID, StorageNodeID: in.StorageNodeID, Qty: in.Qty, Reserved: true, CreatedBy: userID}, nil
	}
	return s.repo.AddPendingPart(ctx, taskID, in.PartID, in.StorageNodeID, in.Qty, userID)
}

func (s *Service) GetPendingParts(ctx context.Context, taskID string) ([]*PendingPart, error) {
	return s.repo.GetPendingParts(ctx, taskID)
}

func (s *Service) DeletePendingPart(ctx context.Context, taskID, itemID string) error {
	return s.repo.DeletePendingPart(ctx, taskID, itemID)
}

func (s *Service) GetPartsUsage(ctx context.Context, taskID string) ([]*PartUsage, error) {
	return s.repo.GetPartsUsage(ctx, taskID)
}
