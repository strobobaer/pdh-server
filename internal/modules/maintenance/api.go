package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"pdh/internal/core/duedate"
	"pdh/internal/core/readings"
	"pdh/internal/modules/inventory"
	"pdh/pkg/middleware"
	"pdh/pkg/response"
)

// REST-Schnittstelle /api/v1/maintenance. Bisherige Pfade bleiben gleich
// (Leitstand, Assistent, Zeiterfassung, Anlegen-Assistent nutzen sie).

type Handler struct {
	svc *Service
	// MeasureAccess: Sicht auf Vorwerte und Recht zum Zählertausch (internal/web/readings_web.go).
	MeasureAccess func(r *http.Request) (context.Context, func(string) bool)
	// PendingPartAllowed: Material am Vorgang reservieren und entfernen (internal/web/record_material.go);
	// nicht verdrahtet = niemand darf es.
	PendingPartAllowed inventory.PendingPartCheck
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) Routes(jwtSecret string) chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.Auth(jwtSecret))

	// Plaene
	r.Get("/plans", h.ListPlans)
	r.Post("/plans", h.CreatePlan)
	r.Get("/plans/{id}", h.GetPlan)
	r.Put("/plans/{id}", h.UpdatePlan)
	r.Post("/plans/{id}/active", h.SetPlanActive)

	// Auftraege
	r.Get("/tasks", h.ListTasks)
	r.Post("/tasks", h.CreateTask)
	r.Get("/tasks/due", h.GetDueToday)
	r.Post("/tasks/generate", h.GenerateTasks)
	r.Get("/tasks/{id}", h.GetTask)
	r.Post("/tasks/{id}/due-date", h.UpdateDueDate)
	r.Post("/tasks/{id}/start", h.StartTask)
	r.Post("/tasks/{id}/complete", h.CompleteTask)
	r.Get("/tasks/{id}/steps", h.GetSteps)
	r.Post("/tasks/{id}/steps/{stepID}", h.SaveStep)
	r.Post("/tasks/{id}/checklists", h.AddTaskChecklist)
	r.Post("/tasks/{id}/actions", h.AddAction)
	r.Get("/tasks/{id}/actions", h.GetActions)
	r.Delete("/tasks/{id}/actions/{actionID}", h.DeleteAction)
	r.Get("/tasks/{id}/parts-usage", h.GetPartsUsage)
	r.Post("/tasks/{id}/pending-parts", h.AddPendingPart)
	r.Get("/tasks/{id}/pending-parts", h.GetPendingParts)
	r.Delete("/tasks/{id}/pending-parts/{partItemID}", h.DeletePendingPart)

	// Checklisten (Vorlagen)
	r.Get("/checklists", h.ListTemplates)
	r.Post("/checklists", h.CreateTemplate)
	r.Get("/checklists/{id}", h.GetTemplate)
	r.Put("/checklists/{id}", h.RenameTemplate)
	r.Delete("/checklists/{id}", h.DeleteTemplate)
	r.Post("/checklists/{id}/items", h.AddTemplateItem)
	r.Post("/checklists/{id}/order", h.ReorderTemplateItems)
	r.Put("/checklist-items/{itemID}", h.UpdateTemplateItem)
	r.Delete("/checklist-items/{itemID}", h.DeleteTemplateItem)
	return r
}

func uid(r *http.Request) string { v, _ := r.Context().Value(middleware.UserIDKey).(string); return v }

func decode(r *http.Request, v interface{}) bool {
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 256<<10)).Decode(v) == nil
}

// fail: Eingabefehler → 400 mit Klartext, sonst 500 (Ablehnung eines Auslösers: 409).
func fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrStepNotFound), errors.Is(err, ErrTaskNotFound):
		response.Error(w, http.StatusNotFound, InputMessage(err))
		return
	case errors.Is(err, ErrStepGone):
		response.Error(w, http.StatusConflict, ErrStepGone.Error())
		return
	case errors.Is(err, ErrTaskArchived): // wie der Archivschutz (ArchivedWriteGuard): 423
		response.Error(w, http.StatusLocked, ErrTaskArchived.Error())
		return
	}
	if errors.Is(err, ErrMeterReset) {
		response.Error(w, http.StatusForbidden, ErrMeterReset.Error())
		return
	}
	var conflict *StepConflict
	if errors.As(err, &conflict) {
		WriteStepConflict(w, conflict.Error(), conflict)
		return
	}
	var lower *readings.LowerError
	var rise *readings.RiseError
	if errors.As(err, &rise) && rise.Implausible { // klares Feld statt Fließtext: die Schnittstelle braucht „ask“
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "ask": "implausible",
			"error": rise.Msg + " Zum Bestätigen erneut senden mit confirm_plausible=true und note (Grund)."})
		return
	}
	if errors.As(err, &lower) || errors.As(err, &rise) {
		response.Error(w, http.StatusConflict, err.Error())
		return
	}
	var field *response.FieldError
	if errors.As(err, &field) && IsInputError(err) {
		response.Refused(w, field)
		return
	}
	if IsInputError(err) {
		response.Error(w, http.StatusBadRequest, InputMessage(err))
		return
	}
	response.Fail(w, http.StatusInternalServerError, err)
}

// WriteStepConflict: 409 {"success":false,"conflict":true,"error":<Satz>,"data":<jetziger Punkt>} – der Punkt wurde
// inzwischen mit einem anderen Wert gespeichert (Schnittstelle und Assistent; msg ist der Satz in der Sprache
// der Person).
func WriteStepConflict(w http.ResponseWriter, msg string, c *StepConflict) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(struct {
		Success  bool      `json:"success"`
		Conflict bool      `json:"conflict"`
		Error    string    `json:"error"`
		Data     *TaskStep `json:"data"`
	}{false, true, msg, c.Current})
}

// ── Plaene ──

func (h *Handler) ListPlans(w http.ResponseWriter, r *http.Request) {
	plans, err := h.svc.repo.ListPlans(r.Context(), r.URL.Query().Get("infrastructure_id"), r.URL.Query().Get("inactive") == "1")
	if err != nil {
		fail(w, err)
		return
	}
	if plans == nil {
		plans = []*MaintenancePlan{}
	}
	response.JSON(w, 200, plans)
}

func (h *Handler) GetPlan(w http.ResponseWriter, r *http.Request) {
	p, err := h.svc.GetPlan(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, 404, "Wartungsplan nicht gefunden")
		return
	}
	response.JSON(w, 200, p)
}

func (h *Handler) CreatePlan(w http.ResponseWriter, r *http.Request) {
	var in PlanInput
	if !decode(r, &in) {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if response.Refused(w, response.Day("next_due_at", in.NextDueAt), response.Day("first_due_at", in.FirstDueAt)) {
		return
	}
	_, err := h.svc.CheckPlanDue(r.Context(), "", &in, duedate.AnswerFrom(r, confirmDue(r)))
	if duedate.WriteFreeDay(w, err) {
		return
	}
	id, err := h.svc.CreatePlan(r.Context(), &in, uid(r))
	if err != nil {
		fail(w, err)
		return
	}
	p, _ := h.svc.GetPlan(r.Context(), id)
	response.JSON(w, 201, p)
}

func (h *Handler) UpdatePlan(w http.ResponseWriter, r *http.Request) {
	var raw json.RawMessage
	var in PlanInput
	var keys map[string]json.RawMessage
	if !decode(r, &raw) || json.Unmarshal(raw, &in) != nil || json.Unmarshal(raw, &keys) != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if response.Refused(w, response.Day("next_due_at", in.NextDueAt)) {
		return
	}
	id := chi.URLParam(r, "id")
	// Fehlt counter_field_id, bleibt ein Zählerplan ein Zählerplan; "" macht ihn bewusst zum Zeitplan.
	// Mitgeschickte counter_mode/counter_every gelten, nur fehlende kommen vom Plan.
	if _, sent := keys["counter_field_id"]; !sent {
		if p, err := h.svc.GetPlan(r.Context(), id); err == nil && p.Counter() {
			in.CounterFieldID = p.CounterFieldID
			if _, ok := keys["counter_mode"]; !ok {
				in.CounterMode = p.CounterMode
			}
			if _, ok := keys["counter_every"]; !ok {
				in.CounterEvery = p.CounterEvery
			}
		}
	}
	var confirm bool
	_ = json.Unmarshal(keys["confirm_due"], &confirm)
	_, err := h.svc.CheckPlanDue(r.Context(), id, &in, duedate.AnswerFrom(r, confirm))
	if duedate.WriteFreeDay(w, err) {
		return
	}
	if err := h.svc.UpdatePlan(r.Context(), id, &in, uid(r)); err != nil {
		fail(w, err)
		return
	}
	p, _ := h.svc.GetPlan(r.Context(), id)
	response.JSON(w, 200, p)
}

func (h *Handler) SetPlanActive(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Active bool `json:"active"`
	}
	if !decode(r, &in) {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if err := h.svc.SetPlanActive(r.Context(), chi.URLParam(r, "id"), in.Active); err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 200, map[string]bool{"active": in.Active})
}

// ── Auftraege ──

func (h *Handler) ListTasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var tasks []*MaintenanceTask
	var err error
	switch q.Get("status") {
	case "active": // offen + in Arbeit + wartet
		tasks, err = h.svc.repo.FindTasks(r.Context(), TaskFilter{Open: true, InfraID: q.Get("infrastructure_id")})
	default:
		tasks, err = h.svc.ListTasks(r.Context(), TaskStatus(q.Get("status")), q.Get("infrastructure_id"))
	}
	if err != nil {
		fail(w, err)
		return
	}
	if tasks == nil {
		tasks = []*MaintenanceTask{}
	}
	response.JSON(w, 200, tasks)
}

func (h *Handler) GetTask(w http.ResponseWriter, r *http.Request) {
	t, err := h.svc.GetTaskByID(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, 404, "Auftrag nicht gefunden")
		return
	}
	response.JSON(w, 200, t)
}

func (h *Handler) CreateTask(w http.ResponseWriter, r *http.Request) {
	var in CreateTaskInput
	if !decode(r, &in) {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if response.Refused(w, response.Day("due_date", in.DueDate)) {
		return
	}
	if err := h.svc.CheckDue(r.Context(), &in, duedate.AnswerFrom(r, in.ConfirmDue)); duedate.WriteFreeDay(w, err) {
		return
	}
	t, err := h.svc.CreateTask(r.Context(), &in, uid(r))
	if err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 201, t)
}

func (h *Handler) GetDueToday(w http.ResponseWriter, r *http.Request) {
	tasks, err := h.svc.GetDueToday(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	if tasks == nil {
		tasks = []*MaintenanceTask{}
	}
	response.JSON(w, 200, tasks)
}

// UpdateDueDate: nur den Termin setzen (Zeitstrahl), JSON {"due_date":"JJJJ-MM-TT"}.
func (h *Handler) UpdateDueDate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DueDate    string `json:"due_date"`
		ConfirmDue bool   `json:"confirm_due"`
	}
	if !decode(r, &in) {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	due, err := time.ParseInLocation("2006-01-02", in.DueDate, time.Local)
	if err != nil {
		response.Error(w, 400, "ungültiges datum")
		return
	}
	id := chi.URLParam(r, "id")
	day, check, err := h.svc.CheckTaskDue(r.Context(), id, in.DueDate, duedate.AnswerFrom(r, in.ConfirmDue))
	if duedate.WriteFreeDay(w, err) {
		return
	}
	if day != in.DueDate {
		due, _ = time.ParseInLocation("2006-01-02", day, time.Local)
	}
	if err := h.svc.UpdateDueDateHand(r.Context(), id, due, check, uid(r)); err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": "gespeichert"})
}

func (h *Handler) GenerateTasks(w http.ResponseWriter, r *http.Request) {
	n, err := h.svc.GenerateTasks(r.Context(), uid(r))
	if err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 200, map[string]int{"generated": n})
}

func (h *Handler) StartTask(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.StartTask(r.Context(), chi.URLParam(r, "id"), uid(r)); err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": string(TaskInProgress)})
}

func (h *Handler) CompleteTask(w http.ResponseWriter, r *http.Request) {
	var in CompleteTaskInput
	_ = decode(r, &in)
	if err := h.svc.Complete(r.Context(), chi.URLParam(r, "id"), uid(r), &in); err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": string(TaskDone)})
}

// ── Schritte ──

// measureAccess: Kontext mit der Sicht auf Vorwerte und das Recht zum Zählertausch (ohne Haken: keins).
func (h *Handler) measureAccess(r *http.Request) (context.Context, func(string) bool) {
	if h.MeasureAccess == nil {
		return r.Context(), nil
	}
	return h.MeasureAccess(r)
}

func (h *Handler) GetSteps(w http.ResponseWriter, r *http.Request) {
	ctx, _ := h.measureAccess(r)
	steps, err := h.svc.Steps(ctx, chi.URLParam(r, "id"))
	if err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 200, steps)
}

func (h *Handler) SaveStep(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Value            string `json:"value"`
		Done             bool   `json:"done"`
		Version          *int   `json:"version"` // Stand, auf dem die Eingabe beruht; fehlt er, wird ohne Prüfung gespeichert
		Reset            bool   `json:"reset"`   // Anlagenwerte: Zähler getauscht/zurückgesetzt, Grund in note
		Note             string `json:"note"`
		Confirm          bool   `json:"confirm"`           // ungewöhnlicher Anstieg bestätigt
		ConfirmPlausible bool   `json:"confirm_plausible"` // unplausibler Wert bestätigt, Grund in note
	}
	if !decode(r, &in) {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	ctx, mayReset := h.measureAccess(r)
	s, err := h.svc.SaveStepWith(ctx, StepSave{TaskID: chi.URLParam(r, "id"), StepRef: chi.URLParam(r, "stepID"),
		Value: in.Value, Done: in.Done, UserID: uid(r), Version: in.Version, Via: "api",
		MeterReset: in.Reset, Note: in.Note, ConfirmRise: in.Confirm, ConfirmPlausible: in.ConfirmPlausible, MayReset: mayReset})
	if err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 200, s)
}

func (h *Handler) AddTaskChecklist(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TemplateID string `json:"template_id"`
		Remove     bool   `json:"remove"`
	}
	if !decode(r, &in) || in.TemplateID == "" {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	id := chi.URLParam(r, "id")
	var err error
	if in.Remove {
		err = h.svc.repo.RemoveTemplateSteps(r.Context(), id, in.TemplateID)
	} else {
		_, err = h.svc.repo.AddTemplateSteps(r.Context(), id, in.TemplateID)
	}
	if err != nil {
		fail(w, err)
		return
	}
	h.GetSteps(w, r)
}

// ── Massnahmen & Ersatzteile ──

func (h *Handler) AddAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Description string `json:"description"`
	}
	if !decode(r, &in) {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	a, err := h.svc.AddAction(r.Context(), chi.URLParam(r, "id"), in.Description, uid(r))
	if err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 201, a)
}

func (h *Handler) GetActions(w http.ResponseWriter, r *http.Request) {
	a, err := h.svc.GetActions(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 200, a)
}

func (h *Handler) DeleteAction(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteAction(r.Context(), chi.URLParam(r, "id"), chi.URLParam(r, "actionID")); err != nil {
		if errors.Is(err, ErrActionNotFound) {
			response.Error(w, http.StatusNotFound, err.Error())
			return
		}
		fail(w, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": "gelöscht"})
}

func (h *Handler) AddPendingPart(w http.ResponseWriter, r *http.Request) {
	var in AddPendingPartInput
	if !decode(r, &in) {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	id := chi.URLParam(r, "id")
	if code, msg := h.PendingPartAllowed.Reserve(r, id, in.PartID, in.StorageNodeID); code != 0 {
		response.Error(w, code, msg)
		return
	}
	p, err := h.svc.AddPendingPart(inventory.OnceContext(r), id, &in, uid(r))
	if err != nil {
		if IsInputError(err) {
			fail(w, err)
			return
		}
		response.Fail(w, 400, err)
		return
	}
	response.JSON(w, 201, p)
}

func (h *Handler) GetPendingParts(w http.ResponseWriter, r *http.Request) {
	p, err := h.svc.GetPendingParts(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 200, p)
}

func (h *Handler) DeletePendingPart(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if code, msg := h.PendingPartAllowed.Remove(r, id); code != 0 {
		response.Error(w, code, msg)
		return
	}
	if err := h.svc.DeletePendingPart(r.Context(), id, chi.URLParam(r, "partItemID")); err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": "entfernt"})
}

func (h *Handler) GetPartsUsage(w http.ResponseWriter, r *http.Request) {
	u, err := h.svc.GetPartsUsage(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 200, u)
}

// ── Checklisten ──

func (h *Handler) ListTemplates(w http.ResponseWriter, r *http.Request) {
	t, err := h.svc.repo.ListTemplates(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 200, t)
}

func (h *Handler) GetTemplate(w http.ResponseWriter, r *http.Request) {
	t, err := h.svc.repo.GetTemplate(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, 404, "Checkliste nicht gefunden")
		return
	}
	response.JSON(w, 200, t)
}

func (h *Handler) CreateTemplate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if !decode(r, &in) {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	t, err := h.svc.repo.CreateTemplate(r.Context(), in.Name, in.Description, uid(r))
	if err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 201, t)
}

func (h *Handler) RenameTemplate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if !decode(r, &in) {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if err := h.svc.repo.RenameTemplate(r.Context(), chi.URLParam(r, "id"), in.Name, in.Description); err != nil {
		fail(w, err)
		return
	}
	h.GetTemplate(w, r)
}

func (h *Handler) DeleteTemplate(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.repo.DeleteTemplate(r.Context(), chi.URLParam(r, "id")); err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": "gelöscht"})
}

func (h *Handler) AddTemplateItem(w http.ResponseWriter, r *http.Request) {
	var in ChecklistItemInput
	if !decode(r, &in) {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if _, err := h.svc.repo.AddTemplateItem(r.Context(), chi.URLParam(r, "id"), &in); err != nil {
		fail(w, err)
		return
	}
	h.GetTemplate(w, r)
}

func (h *Handler) ReorderTemplateItems(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if !decode(r, &in) {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if err := h.svc.repo.ReorderTemplateItems(r.Context(), chi.URLParam(r, "id"), in.IDs); err != nil {
		fail(w, err)
		return
	}
	h.GetTemplate(w, r)
}

func (h *Handler) UpdateTemplateItem(w http.ResponseWriter, r *http.Request) {
	var in ChecklistItemInput
	if !decode(r, &in) {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if err := h.svc.repo.UpdateTemplateItem(r.Context(), chi.URLParam(r, "itemID"), &in); err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": "gespeichert"})
}

func (h *Handler) DeleteTemplateItem(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.repo.DeleteTemplateItem(r.Context(), chi.URLParam(r, "itemID")); err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": "gelöscht"})
}
