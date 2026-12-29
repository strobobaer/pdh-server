package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"pdh/internal/core/assignees"
	"pdh/internal/core/duedate"
	"pdh/internal/core/waitdate"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/inventory"
	"pdh/pkg/appsettings"
	"pdh/pkg/database"
	"pdh/pkg/middleware"
	"pdh/pkg/response"
)

type Service struct {
	repo *Repository
	// DeleteGuard: weitere Bedingung vor dem Löschen durch die Person in ctx (internal/web/tooling_orders_delete.go). Der Rückgabewert
	// läuft unter der Sperre der Aufgabe und stellt sicher, dass sich seitdem nichts geändert hat; nil = nichts mehr zu prüfen.
	DeleteGuard func(ctx context.Context, id string) (func(context.Context, pgx.Tx) error, error)
}

func NewService(repo *Repository) *Service {
	globalTaskRepo = repo
	return &Service{repo: repo}
}

func (s *Service) Create(ctx context.Context, in *CreateTaskInput, userID string) (*Task, error) {
	if len(in.AssignedToIDs) == 0 {
		in.AssignedToIDs = in.Assignees
	}
	ids, err := assignees.Check(ctx, s.repo.db, in.AssignedToIDs)
	if err != nil {
		return nil, err
	}
	in.AssignedToIDs = ids
	t := &Task{
		Title: in.Title, Description: in.Description, Priority: in.Priority,
		AssignedToIDs: in.AssignedToIDs, ResponsibleTo: in.ResponsibleTo, ProjectID: in.ProjectID,
		InfrastructureID: in.InfrastructureID,
		CreatedBy:        userID, Color: in.Color,
	}
	if in.DueDate != "" {
		if due, err := parseDate(in.DueDate); err == nil {
			t.DueDate = &due
		}
	}
	if t.DueDate == nil {
		days := appsettings.GetInt(ctx, s.repo.db, appsettings.KeyDefaultDueDaysTask, appsettings.DefaultDueDaysFallback)
		due := time.Now().AddDate(0, 0, days)
		t.DueDate = &due
	}
	if in.StartDate != "" {
		if start, err := parseDate(in.StartDate); err == nil {
			t.StartDate = &start
		}
	}
	if in.Priority == "" {
		t.Priority = PrioMedium
	}
	t.due = in.due
	if err := s.repo.Create(ctx, t); err != nil {
		return t, err
	}
	if in.due.Confirmed {
		return t, nil
	}
	if day, ok := duedate.Apply(ctx, s.repo.db, duedate.Task, t.ID, true); ok {
		t.DueDate = &day
	}
	return t, nil
}

// CheckDue prüft die von Hand eingegebene Fälligkeit vor dem Anlegen (*duedate.FreeDayError = Rückfrage).
func (s *Service) CheckDue(ctx context.Context, in *CreateTaskInput, a duedate.Answer) error {
	day, err := parseDate(in.DueDate)
	if in.DueDate == "" || err != nil {
		return nil
	}
	people := in.AssignedToIDs
	if len(people) == 0 {
		people = in.Assignees
	}
	// erst die Zuständigen prüfen, dann den Kalender (sonst ließen sich fremde Abwesenheiten abfragen)
	if people, err = assignees.Check(ctx, s.repo.db, people); err != nil {
		return err
	}
	res, err := duedate.Hand(ctx, s.repo.db, duedate.HandInput{RefType: duedate.Task, People: people, Day: day}, a)
	if err != nil {
		return err
	}
	in.DueDate, in.due = res.Day.Format("2006-01-02"), res
	return nil
}

func (s *Service) GetByID(ctx context.Context, id string) (*Task, error) {
	return s.repo.GetByID(ctx, id)
}

func (s *Service) List(ctx context.Context, status Status, projectID string, unassignedOnly bool) ([]*Task, error) {
	return s.repo.List(ctx, status, projectID, unassignedOnly)
}

func (s *Service) Update(ctx context.Context, id string, in *UpdateTaskInput) error {
	if in.AssignedToIDs == nil {
		in.AssignedToIDs = in.Assignees
	}
	return s.repo.Update(ctx, id, in)
}

// Delete löscht eine Aufgabe für die Person in ctx (alle Löschwege der Oberfläche und der Schnittstelle).
func (s *Service) Delete(ctx context.Context, id string) error {
	var again func(context.Context, pgx.Tx) error
	if s.DeleteGuard != nil {
		var err error
		if again, err = s.DeleteGuard(ctx, id); err != nil {
			return err
		}
	}
	return s.repo.delete(ctx, id, again)
}

// DeleteIn: Delete in der Transaktion des Aufrufers. DeleteGuard prüft er selbst (mcpDeleteMay).
func (s *Service) DeleteIn(ctx context.Context, tx pgx.Tx, id string) (bool, attachments.Removed, error) {
	return s.repo.DeleteIn(ctx, tx, id)
}

// ── Handler ──────────────────────────────────────────────────

type Handler struct {
	svc *Service
	// ProjectAllowed: darf die anfragende Person eine Aufgabe mit diesem Projekt verknüpfen
	// (Ansichtsrecht, internal/web/view_rights.go)? nil = keine Prüfung.
	ProjectAllowed func(r *http.Request, projectID string) bool
	// PendingPartAllowed: Material am Vorgang reservieren und entfernen (internal/web/record_material.go);
	// nicht verdrahtet = niemand darf es.
	PendingPartAllowed inventory.PendingPartCheck
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

const msgProjectNotVisible = "Keine Berechtigung: Dieses Projekt darfst du nicht ansehen."

// projectRefused: Verknüpfung mit einem Projekt, das die Person nicht sehen darf? Ein schon
// verknüpftes Projekt (current) bleibt beim Speichern unverändert erlaubt.
func (h *Handler) projectRefused(r *http.Request, projectID *string, current string) bool {
	if h.ProjectAllowed == nil || projectID == nil || *projectID == "" || *projectID == current {
		return false
	}
	return !h.ProjectAllowed(r, *projectID)
}

func (h *Handler) Routes(jwtSecret string) chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.Auth(jwtSecret))

	r.Get("/", h.List)
	r.Post("/", h.Create)
	r.Get("/{id}", h.GetByID)
	r.Post("/{id}/edit", h.Update)
	r.Delete("/{id}", h.Delete)
	r.Post("/{id}/status", h.UpdateStatus)
	r.Post("/{id}/resolve", h.Resolve)
	r.Post("/{id}/actions", h.AddAction)
	r.Get("/{id}/actions", h.GetActions)
	r.Delete("/{id}/actions/{actionID}", h.DeleteAction)
	r.Get("/{id}/parts-usage", h.GetPartsUsage)
	r.Post("/{id}/pending-parts", h.AddPendingPart)
	r.Get("/{id}/pending-parts", h.GetPendingParts)
	r.Delete("/{id}/pending-parts/{partItemID}", h.DeletePendingPart)

	return r
}

func uid(r *http.Request) string { v, _ := r.Context().Value(middleware.UserIDKey).(string); return v }

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	status := Status(r.URL.Query().Get("status"))
	projectID := r.URL.Query().Get("project_id")
	unassigned := r.URL.Query().Get("unassigned") == "true"
	tasks, err := h.svc.List(r.Context(), status, projectID, unassigned)
	if err != nil {
		response.Error(w, 500, err.Error())
		return
	}
	response.JSON(w, 200, tasks)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	var in CreateTaskInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if response.Refused(w, response.Need("title", in.Title, "Bitte einen Titel angeben"), response.Day("due_date", in.DueDate), response.Day("start_date", in.StartDate)) {
		return
	}
	if h.projectRefused(r, in.ProjectID, "") {
		response.Error(w, http.StatusForbidden, msgProjectNotVisible)
		return
	}
	if err := h.svc.CheckDue(r.Context(), &in, duedate.AnswerFrom(r, in.ConfirmDue)); duedate.WriteFreeDay(w, err) {
		return
	}
	t, err := h.svc.Create(r.Context(), &in, uid(r))
	if err != nil {
		response.Error(w, assigneeStatus(err), err.Error())
		return
	}
	response.JSON(w, 201, t)
}

func (h *Handler) GetByID(w http.ResponseWriter, r *http.Request) {
	t, err := h.svc.GetByID(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, 404, "aufgabe nicht gefunden")
		return
	}
	response.JSON(w, 200, t)
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	var in UpdateTaskInput
	if err := in.decode(r.Body); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if response.Refused(w, in.refusal()) {
		return
	}
	if in.ProjectID != nil && *in.ProjectID != "" && h.ProjectAllowed != nil {
		current := ""
		if t, err := h.svc.GetByID(r.Context(), chi.URLParam(r, "id")); err == nil && t.ProjectID != nil {
			current = *t.ProjectID
		}
		if h.projectRefused(r, in.ProjectID, current) {
			response.Error(w, http.StatusForbidden, msgProjectNotVisible)
			return
		}
	}
	id := chi.URLParam(r, "id")
	if in.DueDate == "" && in.has("due_date") { // Termin geleert: eine Aufgabe behält ihren Termin
		if t, err := h.svc.GetByID(r.Context(), id); err == nil && t.DueDate != nil {
			response.Refused(w, &response.FieldError{Field: "due_date", Text: "Bitte einen Termin angeben"})
			return
		}
	}
	var check duedate.HandResult
	if day, err := parseDate(in.DueDate); in.DueDate != "" && err == nil {
		people := in.AssignedToIDs
		if people == nil {
			people = in.Assignees
		}
		if people != nil {
			// nur neu hinzukommende prüfen: eine inzwischen deaktivierte Bestandsperson hält das Speichern nicht auf
			old, err := duedate.People(r.Context(), h.svc.repo.db, duedate.Task, id)
			if err != nil {
				response.Error(w, http.StatusInternalServerError, database.UserError(err).Error())
				return
			}
			people = assignees.Normalize(people)
			added := slices.DeleteFunc(slices.Clone(people), func(p string) bool { return slices.Contains(old, p) })
			if _, err := assignees.Check(r.Context(), h.svc.repo.db, added); err != nil {
				response.Error(w, assigneeStatus(err), err.Error())
				return
			}
		}
		res, err := duedate.Hand(r.Context(), h.svc.repo.db, duedate.HandInput{RefType: duedate.Task, ID: id, Day: day, People: people},
			duedate.AnswerFrom(r, in.ConfirmDue))
		if duedate.WriteFreeDay(w, err) {
			return
		}
		in.DueDate, check = res.Day.Format("2006-01-02"), res
		if res.Same() {
			in.DueDate = "" // unverändert: nicht schreiben
		}
	}
	in.due, in.dueBy = check, uid(r)
	if err := h.svc.Update(r.Context(), id, &in); err != nil {
		response.Error(w, assigneeStatus(err), err.Error())
		return
	}
	response.JSON(w, 200, map[string]string{"status": "gespeichert"})
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Delete(r.Context(), chi.URLParam(r, "id")); err != nil {
		var ai *database.ArchivedInstead
		if errors.As(err, &ai) { // Lagerbuchungen: verworfen und archiviert statt gelöscht (kein Fehler)
			response.JSON(w, 200, map[string]string{"status": "archiviert", "message": ai.Error()})
			return
		}
		switch {
		case errors.Is(err, ErrTimeBooked), errors.Is(err, ErrWorkOpen):
			response.Error(w, http.StatusConflict, err.Error())
			return
		case DeleteBusy(err):
			response.Error(w, http.StatusConflict, "Auf die Aufgabe wird gerade gebucht – bitte gleich noch einmal versuchen.")
			return
		}
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": "gelöscht"})
}

func (h *Handler) UpdateStatus(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Status Status `json:"status"`
		// Wiedervorlage bei „pending“, freiwillig
		WaitUntil  string `json:"wait_until"`
		WaitReason string `json:"wait_reason"`
		ConfirmDue bool   `json:"confirm_due"` // freier Tag ausdrücklich bestätigt
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	var until time.Time
	var reason string
	if in.Status == "pending" {
		var werr error
		if until, reason, werr = waitdate.Parse(in.WaitUntil, in.WaitReason, false, time.Now()); werr != nil {
			response.Error(w, 400, werr.Error())
			return
		}
	}
	// freier Tag als Wiedervorlage: Rückfrage vor jeder Änderung
	var check duedate.HandResult
	if !until.IsZero() {
		var err error
		check, err = duedate.Hand(r.Context(), h.svc.repo.db, duedate.HandInput{RefType: duedate.WaitTask, ID: chi.URLParam(r, "id"), Day: until}, duedate.AnswerFrom(r, in.ConfirmDue))
		if duedate.WriteFreeDay(w, err) {
			return
		}
		if y, m, d := check.Day.Date(); !check.Day.Equal(duedate.Day(until)) {
			until = time.Date(y, m, d, 0, 0, 0, 0, until.Location())
		}
	}
	if err := h.svc.UpdateStatus(r.Context(), chi.URLParam(r, "id"), in.Status, uid(r)); errors.Is(err, ErrAlreadyClosed) {
		response.Fail(w, http.StatusConflict, err)
		return
	} else if err != nil {
		response.Fail(w, http.StatusBadRequest, err)
		return
	}
	if err := pgx.BeginFunc(r.Context(), h.svc.repo.db, func(tx pgx.Tx) error {
		if err := waitdate.Set(r.Context(), tx, "tasks", chi.URLParam(r, "id"), until, reason, uid(r)); err != nil {
			return err
		}
		return duedate.Remember(r.Context(), tx, duedate.WaitTask, chi.URLParam(r, "id"), check, uid(r))
	}); err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": string(in.Status)})
}

func (h *Handler) Resolve(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Resolution    string `json:"resolution"`
		RootCause     string `json:"root_cause"`
		NoPartsNeeded bool   `json:"no_parts_needed"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if err := h.svc.Resolve(r.Context(), chi.URLParam(r, "id"), in.Resolution, in.RootCause, uid(r), in.NoPartsNeeded); err != nil {
		response.Fail(w, 400, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": "resolved"})
}

func (h *Handler) AddAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Description string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	a, err := h.svc.AddAction(r.Context(), chi.URLParam(r, "id"), in.Description, uid(r))
	if err != nil {
		response.Error(w, 400, err.Error())
		return
	}
	response.JSON(w, 201, a)
}

func (h *Handler) GetActions(w http.ResponseWriter, r *http.Request) {
	actions, err := h.svc.GetActions(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, 500, err.Error())
		return
	}
	response.JSON(w, 200, actions)
}

func (h *Handler) DeleteAction(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteAction(r.Context(), chi.URLParam(r, "id"), chi.URLParam(r, "actionID")); err != nil {
		if errors.Is(err, ErrActionNotFound) {
			response.Error(w, 404, err.Error())
			return
		}
		response.Error(w, 500, err.Error())
		return
	}
	response.JSON(w, 200, map[string]string{"status": "gelöscht"})
}

func (h *Handler) AddPendingPart(w http.ResponseWriter, r *http.Request) {
	var in AddPendingPartInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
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
		response.Fail(w, 400, err)
		return
	}
	response.JSON(w, 201, p)
}

func (h *Handler) GetPendingParts(w http.ResponseWriter, r *http.Request) {
	parts, err := h.svc.GetPendingParts(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, 500, err.Error())
		return
	}
	response.JSON(w, 200, parts)
}

func (h *Handler) DeletePendingPart(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if code, msg := h.PendingPartAllowed.Remove(r, id); code != 0 {
		response.Error(w, code, msg)
		return
	}
	if err := h.svc.DeletePendingPart(r.Context(), id, chi.URLParam(r, "partItemID")); err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": "entfernt"})
}

func (h *Handler) GetPartsUsage(w http.ResponseWriter, r *http.Request) {
	usage, err := h.svc.GetPartsUsage(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, 500, err.Error())
		return
	}
	response.JSON(w, 200, usage)
}

// assigneeStatus: Eingabefehler der Zuständigen sind 400, sonst 500.
func assigneeStatus(err error) int {
	if errors.Is(err, assignees.ErrTooMany) || errors.Is(err, assignees.ErrUnknownUser) {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}
