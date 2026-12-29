package projects

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"pdh/internal/core/assignees"
	"pdh/internal/core/timecheck"
	"pdh/pkg/database"
	"pdh/pkg/middleware"
	"pdh/pkg/response"
)

type Service struct{ repo *Repository }

func NewService(repo *Repository) *Service { return &Service{repo: repo} }

func (s *Service) Create(ctx context.Context, in *CreateProjectInput, userID string) (*Project, error) {
	var ids []string
	in.Assignees = assignees.Reconcile(nil, in.Assignees, in.AssignedTo)
	if len(in.Assignees) > 0 {
		var err error
		if ids, err = assignees.Check(ctx, s.repo.db, in.Assignees); err != nil {
			return nil, err
		}
	}
	in.AssignedTo = assignees.Main(in.Assignees, in.AssignedTo)
	p := &Project{
		assigneeIDs: ids,
		Name:        in.Name, Description: in.Description,
		ResponsibleTo: in.ResponsibleTo, AssignedTo: in.AssignedTo, InfrastructureID: in.InfrastructureID,
		CostCenterID: in.CostCenterID, CreatedBy: userID, OverhaulTaskID: in.OverhaulTaskID,
	}
	if in.StartDate != "" {
		if d, err := parseDate(in.StartDate); err == nil {
			p.StartDate = &d
		}
	}
	if in.EndDate != "" {
		if d, err := parseDate(in.EndDate); err == nil {
			p.EndDate = &d
		}
	}
	return p, s.repo.Create(ctx, p)
}

func (s *Service) GetByID(ctx context.Context, id string) (*Project, error) {
	return s.repo.GetByID(ctx, id)
}

func (s *Service) List(ctx context.Context, status Status) ([]*Project, error) {
	return s.repo.List(ctx, status)
}

func (s *Service) Update(ctx context.Context, id string, in *UpdateProjectInput) error {
	if in.Status == "" {
		in.Status = StatusPlanning
	}
	return s.repo.Update(ctx, id, in)
}

// SetInfrastructure ändert nur die Anlage, wenn sie noch oldID ist
// (siehe Repository.SetInfrastructure).
func (s *Service) SetInfrastructure(ctx context.Context, id string, oldID, infraID *string) (bool, error) {
	return s.repo.SetInfrastructure(ctx, id, NormalizeInfraID(oldID), NormalizeInfraID(infraID))
}

// NormalizeInfraID: leere Angabe = keine Anlage (nil), sonst ohne Leerzeichen.
func NormalizeInfraID(infraID *string) *string {
	if infraID == nil {
		return nil
	}
	v := strings.TrimSpace(*infraID)
	if v == "" {
		return nil
	}
	return &v
}

// SetStatus: siehe Repository.SetStatus.
func (s *Service) SetStatus(ctx context.Context, id string, from, to Status, actor string) error {
	return s.repo.SetStatus(ctx, id, from, to, actor)
}

func (s *Service) Delete(ctx context.Context, id string) error {
	return s.repo.Delete(ctx, id)
}

// ── Handler ──────────────────────────────────────────────────

type Handler struct {
	svc *Service
	// AssetAllowed: darf die anfragende Person ein Projekt an diese Anlage hängen
	// (projects.edit für die Abteilung der Anlage)? Eingehängt in cmd/server/main.go;
	// nil = keine Prüfung (Tests).
	AssetAllowed func(r *http.Request, infraID string) bool
	// ClearAllowed: darf die Person die Anlage des Projekts entfernen (nil = keine Prüfung)
	ClearAllowed func(r *http.Request, id string) bool
	// PeopleAllowed: darf die Person Leitung und Zuständige dieses Projekts ändern? Wird nur gefragt,
	// wenn sich die Leitung ändert (nil = keine Prüfung).
	PeopleAllowed func(r *http.Request, id string) bool
	// LockPeople: hält die Sperre der Anlagen im Bau, solange Prüfung (PeopleAllowed) und Schreiben
	// laufen, damit zwischen beiden niemand den Projektmodus einschaltet (nil = ohne Sperre).
	LockPeople func(ctx context.Context) (release func(), err error)
	// MilestoneList, MilestoneCreate: Meilensteine des Projekts (internal/web/milestones_api.go); ohne sie gibt es
	// die Wege nicht.
	MilestoneList, MilestoneCreate http.HandlerFunc
}

// assetDenied: neue Anlage angegeben, aber nicht erlaubt?
func (h *Handler) assetDenied(r *http.Request, infraID *string) bool {
	return infraID != nil && h.AssetAllowed != nil && !h.AssetAllowed(r, *infraID)
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

const errAssetDenied = "kein zugriff: projects.edit für diese anlage fehlt"

func (h *Handler) Routes(jwtSecret string) chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.Auth(jwtSecret))

	r.Get("/", h.List)
	r.Post("/", h.Create)
	r.Get("/{id}", h.GetByID)
	r.Post("/{id}/edit", h.Update)
	r.Delete("/{id}", h.Delete)
	if h.MilestoneList != nil && h.MilestoneCreate != nil {
		r.Get("/{id}/milestones", h.MilestoneList)
		r.Post("/{id}/milestones", h.MilestoneCreate)
	}

	return r
}

func uid(r *http.Request) string { v, _ := r.Context().Value(middleware.UserIDKey).(string); return v }

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	status := Status(r.URL.Query().Get("status"))
	list, err := h.svc.List(r.Context(), status)
	if err != nil {
		response.Error(w, 500, err.Error())
		return
	}
	response.JSON(w, 200, list)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	var in CreateProjectInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if response.Refused(w, response.Need("name", in.Name, "Bitte einen Namen angeben"), response.Day("start_date", in.StartDate), response.Day("end_date", in.EndDate)) {
		return
	}
	in.InfrastructureID = NormalizeInfraID(in.InfrastructureID)
	if h.assetDenied(r, in.InfrastructureID) {
		response.Error(w, 403, errAssetDenied)
		return
	}
	p, err := h.svc.Create(r.Context(), &in, uid(r))
	if assignees.IsInput(err) {
		response.Error(w, 400, err.Error())
		return
	}
	if err != nil {
		response.Error(w, 500, err.Error())
		return
	}
	response.JSON(w, 201, p)
}

func (h *Handler) GetByID(w http.ResponseWriter, r *http.Request) {
	p, err := h.svc.GetByID(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, 404, "projekt nicht gefunden")
		return
	}
	response.JSON(w, 200, p)
}

// DecodeUpdateInput liest die Eingabe für „Projekt bearbeiten“ und merkt sich,
// ob „infrastructure_id“ überhaupt vorkam: fehlt das Feld, bleibt die Anlage;
// null oder "" entfernt sie.
func DecodeUpdateInput(body io.Reader) (*UpdateProjectInput, error) {
	raw, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	var in UpdateProjectInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	_, in.InfrastructureSet = fields["infrastructure_id"]
	in.InfrastructureID = NormalizeInfraID(in.InfrastructureID)
	return &in, nil
}

func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	in, err := DecodeUpdateInput(r.Body)
	if err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if response.Refused(w, response.Need("name", in.Name, "Bitte einen Namen angeben"), response.Day("start_date", in.StartDate), response.Day("end_date", in.EndDate)) {
		return
	}
	if h.PeopleAllowed != nil && h.LockPeople != nil {
		release, err := h.LockPeople(r.Context())
		if err != nil {
			response.Error(w, 503, "Der Stand der Anlagen im Bau ist gerade nicht erreichbar – bitte gleich noch einmal versuchen.")
			return
		}
		defer release()
	}
	// Ändert sich die Leitung (auch durch ein fehlendes Feld – es setzt sie leer), fragt der
	// Aufrufer nach: Bei Anlagen im Bau ändern sie nur Projektleitung und Sonderrecht.
	if h.PeopleAllowed != nil {
		cur, err := h.svc.GetByID(r.Context(), chi.URLParam(r, "id"))
		if err != nil {
			response.Error(w, 404, "projekt nicht gefunden")
			return
		}
		norm := func(p *string) string {
			if p == nil {
				return ""
			}
			return strings.ToLower(strings.TrimSpace(*p))
		}
		if norm(cur.ResponsibleTo) != norm(in.ResponsibleTo) && !h.PeopleAllowed(r, chi.URLParam(r, "id")) {
			response.Error(w, 403, "Bei einem Projekt mit Anlagen im Bau ändern nur die Projektleitung und wer das Sonderrecht „Anlagen im Bau“ hat die Leitung.")
			return
		}
	}
	// Anlage nur prüfen, wenn sie angegeben ist – ohne Feld bleibt die bisherige.
	// Neue Anlage nur mit Recht für deren Abteilung; die bisherige bleibt erlaubt.
	if in.InfrastructureSet {
		cur, err := h.svc.GetByID(r.Context(), chi.URLParam(r, "id"))
		if err != nil {
			response.Error(w, 404, "projekt nicht gefunden")
			return
		}
		if in.InfrastructureID != nil {
			if (cur.InfrastructureID == nil || *cur.InfrastructureID != *in.InfrastructureID) && h.assetDenied(r, in.InfrastructureID) {
				response.Error(w, 403, errAssetDenied)
				return
			}
		} else if cur.InfrastructureID != nil && h.ClearAllowed != nil && !h.ClearAllowed(r, chi.URLParam(r, "id")) {
			// ausdrücklich null oder "": Anlage entfernen (wie die Karte „Anlage“ prüfen)
			response.Error(w, 403, "Die Anlage entfernen darf nur, wer Projekte in allen Abteilungen bearbeiten darf.")
			return
		}
		// nur speichern, wenn die Anlage noch die eben geprüfte ist
		in.InfrastructureCheck, in.InfrastructureOld = true, NormalizeInfraID(cur.InfrastructureID)
	}
	if err := h.svc.Update(r.Context(), chi.URLParam(r, "id"), in); err != nil {
		if errors.Is(err, ErrInfraChanged) {
			response.Error(w, 409, "Inzwischen geändert – bitte neu laden")
			return
		}
		response.Error(w, 500, err.Error())
		return
	}
	response.JSON(w, 200, map[string]string{"status": "gespeichert"})
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Delete(r.Context(), chi.URLParam(r, "id")); err != nil {
		if DeleteKept(err) {
			response.Error(w, http.StatusConflict, err.Error())
			return
		}
		if timecheck.DeleteBusy(err) {
			response.Error(w, http.StatusConflict, "Auf das Projekt wird gerade gebucht – bitte gleich noch einmal versuchen.")
			return
		}
		response.Error(w, 500, database.UserError(err).Error())
		return
	}
	response.JSON(w, 200, map[string]string{"status": "gelöscht"})
}
