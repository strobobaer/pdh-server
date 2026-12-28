package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/modules/projects"
	"pdh/pkg/database"
	"pdh/pkg/middleware"
	"pdh/pkg/response"
)

// Meilensteine über die Schnittstelle (Entwurf 2026-12-16-projekt-meilensteine-design.md, Abschnitt 7;
// Beschreibung docs/meilensteine-api.md): /api/v1/projects/{id}/milestones und /api/v1/milestones/{id}.
// Sicht, Rechte und Schreibwege sind die der Seite (milestones.go, project_plan.go). Jede Änderung nennt den
// gelesenen Stand („stand“), das Anlegen eine request_id. Unbekannt und nicht sichtbar antworten gleich.

const msAPIBodyMax = 1 << 20

// msJSON: ein Meilenstein in der Antwort. Daten JJJJ-MM-TT, leer = nicht gesetzt.
type msJSON struct {
	ID              string       `json:"id"`
	ProjectID       string       `json:"project_id"`
	ProjectName     string       `json:"project_name"`
	Name            string       `json:"name"`
	Description     string       `json:"description"`
	Phase           string       `json:"phase"`
	PlannedDate     string       `json:"planned_date"`
	ForecastDate    string       `json:"forecast_date"`
	ReachedDate     string       `json:"reached_date"`
	EffectiveDate   string       `json:"effective_date"`
	DeltaDays       int          `json:"delta_days"`
	State           string       `json:"state"` // open | at_risk | missed | reached | dropped
	BaselineDate    string       `json:"baseline_date"`
	ShiftReason     string       `json:"shift_reason"`
	ResponsibleID   string       `json:"responsible_id"`
	ResponsibleName string       `json:"responsible_name"`
	AutoFromTasks   bool         `json:"auto_from_tasks"`
	TasksTotal      int          `json:"tasks_total"`
	TasksDone       int          `json:"tasks_done"`
	Tasks           []msTaskJSON `json:"tasks,omitempty"` // nur beim einzelnen Meilenstein
	Stand           string       `json:"stand"`
	URL             string       `json:"url"`
}

type msTaskJSON struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Done  bool   `json:"done"`
}

func msToJSON(m milestoneView, stand string) msJSON {
	return msJSON{ID: m.ID, ProjectID: m.ProjectID, ProjectName: m.ProjectName, Name: m.Name, Description: m.Description, Phase: m.Phase,
		PlannedDate: m.PlannedISO, ForecastDate: m.ForecastISO, ReachedDate: m.ReachedISO, EffectiveDate: m.EffectiveISO, DeltaDays: m.Delta,
		State: m.State, BaselineDate: m.BaselineISO, ShiftReason: m.ShiftReason, ResponsibleID: m.ResponsibleID, ResponsibleName: m.ResponsibleName,
		AutoFromTasks: m.Auto, TasksTotal: m.TaskTotal, TasksDone: m.TaskDone, Stand: stand, URL: "/projects/" + m.ProjectID + "?tab=milestones"}
}

// msText: Textfeld, das fehlen darf; null leert es.
type msText struct {
	Set bool
	Val string
}

func (t *msText) UnmarshalJSON(b []byte) error {
	t.Set = true
	if bytes.Equal(b, []byte("null")) {
		return nil
	}
	return json.Unmarshal(b, &t.Val)
}

func (t msText) or(old string) string {
	if t.Set {
		return t.Val
	}
	return old
}

// MilestoneAPI: Modul /api/v1/milestones.
type MilestoneAPI struct{ h *Handler }

func NewMilestoneAPI(h *Handler) *MilestoneAPI { return &MilestoneAPI{h} }

func (a *MilestoneAPI) Routes(jwtSecret string) chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.Auth(jwtSecret))
	r.Get("/{id}", a.h.msAPIGet)
	r.Put("/{id}", a.h.msAPIUpdate)
	r.Delete("/{id}", a.h.msAPIDelete)
	r.Post("/{id}/reach", a.h.msAPIReach)
	r.Post("/{id}/status", a.h.msAPIStatus)
	r.Post("/{id}/tasks", a.h.msAPITasks)
	return r
}

// GuardMilestones hängt Liste und Anlegen in das Modul Projekte (/api/v1/projects/{id}/milestones).
func (h *Handler) GuardMilestones(p *projects.Handler) {
	p.MilestoneList, p.MilestoneCreate = h.msAPIList, h.msAPICreate
}

func (h *Handler) msAPIError(w http.ResponseWriter, r *http.Request, err error) {
	var f *msFail
	switch {
	case duedate.WriteFreeDay(w, err):
	case errors.As(err, &f):
		response.Error(w, f.Code, tr(h.requestLang(r), f.Msg))
	default:
		componentLog("projekte").Error().Err(err).Str("pfad", r.URL.Path).Msg("meilensteine der schnittstelle")
		response.Error(w, http.StatusInternalServerError, tr(h.requestLang(r), database.UserError(err).Error()))
	}
}

// msAPIPerson: Anfrage mit der Person (nil = schon beantwortet).
func (h *Handler) msAPIPerson(w http.ResponseWriter, r *http.Request) *http.Request {
	req, code, msg := h.apiReq(r, apiNoPerm)
	if code != 0 {
		response.Error(w, code, msg)
		return nil
	}
	return req
}

// msSees: Sicht auf ein Projekt über Schnittstelle und KI-Zugang – Ansichtsrecht oder beteiligt (canViewRec) und
// innerhalb der Abteilung der Rolle (roles.department_id), wie auf der Projektseite.
func (h *Handler) msSees(r *http.Request, projectID string) bool {
	return h.canViewRec(r, "project", projectID) && h.recordInScope(r.Context(), h.requestScope(r), "project", projectID)
}

// msAPIProject: Person und Sicht auf ein vorhandenes Projekt.
func (h *Handler) msAPIProject(w http.ResponseWriter, r *http.Request, id string) *http.Request {
	if r = h.msAPIPerson(w, r); r == nil {
		return nil
	}
	ok := bareUUIDRe.MatchString(id) && h.msSees(r, id)
	if ok {
		var err error
		if ok, err = h.projectExists(r.Context(), id); err != nil {
			h.msAPIError(w, r, err)
			return nil
		}
	}
	if !ok {
		h.msAPIError(w, r, msRefuse(http.StatusNotFound, "Dieses Projekt gibt es nicht."))
		return nil
	}
	return r
}

// msAPITarget: Person, Meilenstein und Sicht auf sein Projekt.
func (h *Handler) msAPITarget(w http.ResponseWriter, r *http.Request) (req *http.Request, projectID, mid string) {
	if r = h.msAPIPerson(w, r); r == nil {
		return nil, "", ""
	}
	mid = strings.ToLower(chi.URLParam(r, "id"))
	err := error(pgx.ErrNoRows)
	if bareUUIDRe.MatchString(mid) {
		err = h.db.QueryRow(r.Context(), `SELECT project_id::text FROM project_milestones WHERE id = $1::uuid`, mid).Scan(&projectID)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		h.msAPIError(w, r, err)
		return nil, "", ""
	}
	if err != nil || !h.msSees(r, projectID) {
		h.msAPIError(w, r, msLoadFail(pgx.ErrNoRows))
		return nil, "", ""
	}
	return r, projectID, mid
}

// msAPIBody liest den Inhalt; unbekannte Felder sind ein Fehler, damit nichts still verfällt.
func (h *Handler) msAPIBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, msAPIBodyMax))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		if _, end := dec.Token(); end == io.EOF {
			return true
		}
	}
	text := tr(h.requestLang(r), "Die Anfrage ist kein gültiges JSON.")
	if err != nil {
		if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			text = tr(h.requestLang(r), "Dieses Feld kennt die Schnittstelle nicht:") + " " + strings.Trim(field, `"`)
		}
	}
	response.Error(w, http.StatusBadRequest, text)
	return false
}

// msAPIOp: Person, Antwort auf „freier Tag“ und der verlangte Stand.
func (h *Handler) msAPIOp(w http.ResponseWriter, r *http.Request, stand string, confirm bool) (msOp, bool) {
	op := msOp{Actor: getUser(r).ID, Answer: duedate.AnswerFrom(r, confirm), Stand: strings.TrimSpace(stand)}
	if op.Stand == "" {
		h.msAPIError(w, r, msRefuse(http.StatusBadRequest, "„stand“ fehlt – den Meilenstein zuerst lesen und dessen stand mitschicken."))
		return op, false
	}
	return op, true
}

// msAPISnapshot liest in einem Schnappschuss der Datenbank: „stand“ und Angaben einer Antwort gehören zusammen.
func (h *Handler) msAPISnapshot(r *http.Request, read func(tx pgx.Tx) error) error {
	return pgx.BeginTxFunc(r.Context(), h.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, read)
}

// msAPIReply: der Meilenstein nach dem Lesen oder Ändern, mit den sichtbaren verknüpften Aufgaben.
func (h *Handler) msAPIReply(w http.ResponseWriter, r *http.Request, code int, projectID, mid string) {
	ctx, cs, lang := r.Context(), h.constructionSight(r), h.requestLang(r)
	var stands map[string]string
	var m milestoneView
	var tasks []planTask
	err := h.msAPISnapshot(r, func(tx pgx.Tx) (err error) {
		if m, err = msReadFrom(ctx, tx, projectID, mid); err != nil {
			return msLoadFail(err)
		}
		if stands, err = msStands(ctx, tx, []string{mid}); err != nil {
			return err
		}
		tasks, err = milestoneBriefTasks(ctx, tx, cs, projectID, mid, lang)
		return err
	})
	if err != nil {
		h.msAPIError(w, r, err)
		return
	}
	out := msToJSON(m, stands[mid])
	for _, t := range tasks {
		if t.Linked {
			out.Tasks = append(out.Tasks, msTaskJSON{ID: t.ID, Title: t.Title, Done: t.Done})
			out.TasksTotal++
			if t.Done {
				out.TasksDone++
			}
		}
	}
	response.JSON(w, code, out)
}

// msAPIList: GET /api/v1/projects/{id}/milestones – in der Reihenfolge der Seite.
func (h *Handler) msAPIList(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(chi.URLParam(r, "id"))
	if r = h.msAPIProject(w, r, id); r == nil {
		return
	}
	cs := h.constructionSight(r)
	var stands map[string]string
	var ms []milestoneView
	err := h.msAPISnapshot(r, func(tx pgx.Tx) (err error) {
		if ms, err = milestonesFrom(r.Context(), tx, cs, []string{id}); err != nil {
			return err
		}
		ids := make([]string, len(ms))
		for i, m := range ms {
			ids[i] = m.ID
		}
		stands, err = msStands(r.Context(), tx, ids)
		return err
	})
	if err != nil {
		h.msAPIError(w, r, err)
		return
	}
	out := make([]msJSON, 0, len(ms))
	for _, m := range ms {
		out = append(out, msToJSON(m, stands[m.ID]))
	}
	response.JSON(w, http.StatusOK, out)
}

// msAPICreate: POST /api/v1/projects/{id}/milestones – projects.edit am Projekt. Dieselbe request_id mit demselben
// Inhalt liefert den schon angelegten Meilenstein (200 statt 201).
func (h *Handler) msAPICreate(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(chi.URLParam(r, "id"))
	if r = h.msAPIProject(w, r, id); r == nil {
		return
	}
	if !h.mayEditMilestones(r, id) {
		h.msAPIError(w, r, msRefuse(http.StatusForbidden, msNoEdit))
		return
	}
	var body struct {
		RequestID   string `json:"request_id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Phase       string `json:"phase"`
		Planned     string `json:"planned_date"`
		Forecast    string `json:"forecast_date"`
		Responsible string `json:"responsible_id"`
		ConfirmDue  bool   `json:"confirm_due"`
	}
	if !h.msAPIBody(w, r, &body) {
		return
	}
	req := msRequest{ID: strings.TrimSpace(body.RequestID)}
	if req.ID == "" || len([]rune(req.ID)) > mcpRequestIDMax {
		h.msAPIError(w, r, msRefuse(http.StatusBadRequest, "Bitte je neuem Meilenstein eine eigene request_id mitschicken (höchstens 120 Zeichen)."))
		return
	}
	if hasNul(req.ID) {
		h.msAPIError(w, r, msRefuse(http.StatusBadRequest, msNul))
		return
	}
	in := msInput{Name: body.Name, Description: body.Description, Phase: body.Phase, Planned: body.Planned, Forecast: body.Forecast, Responsible: body.Responsible}
	if bad := in.check(); bad != "" {
		h.msAPIError(w, r, msRefuse(http.StatusBadRequest, bad))
		return
	}
	raw, _ := json.Marshal([]any{id, in})
	sum := sha256.Sum256(raw)
	req.Hash = hex.EncodeToString(sum[:])
	op := msOp{Actor: getUser(r).ID, Answer: duedate.AnswerFrom(r, body.ConfirmDue)}
	created := false
	mid, err := h.msRequested(r.Context(), op.Actor, req)
	if err == nil && mid == "" {
		mid, created, err = h.msCreate(r.Context(), id, in, op, req)
	}
	if err != nil {
		h.msAPIError(w, r, err)
		return
	}
	code := http.StatusOK
	if created {
		code = http.StatusCreated
	}
	h.msAPIReply(w, r, code, id, mid)
}

// msAPIGet: GET /api/v1/milestones/{id}.
func (h *Handler) msAPIGet(w http.ResponseWriter, r *http.Request) {
	if r, pid, mid := h.msAPITarget(w, r); r != nil {
		h.msAPIReply(w, r, http.StatusOK, pid, mid)
	}
}

// msAPIUpdate: PUT /api/v1/milestones/{id} – projects.edit; nur genannte Felder ändern sich, null leert.
func (h *Handler) msAPIUpdate(w http.ResponseWriter, r *http.Request) {
	r, pid, mid := h.msAPITarget(w, r)
	if r == nil {
		return
	}
	if !h.mayEditMilestones(r, pid) {
		h.msAPIError(w, r, msRefuse(http.StatusForbidden, msNoEdit))
		return
	}
	var body struct {
		Stand       string `json:"stand"`
		Name        msText `json:"name"`
		Description msText `json:"description"`
		Phase       msText `json:"phase"`
		Planned     msText `json:"planned_date"`
		Forecast    msText `json:"forecast_date"`
		Responsible msText `json:"responsible_id"`
		Reason      string `json:"reason"`
		ConfirmDue  bool   `json:"confirm_due"`
	}
	if !h.msAPIBody(w, r, &body) {
		return
	}
	op, ok := h.msAPIOp(w, r, body.Stand, body.ConfirmDue)
	if !ok {
		return
	}
	err := h.msUpdate(r.Context(), pid, mid, func(old milestoneView) (msInput, string) {
		in := msInput{Name: body.Name.or(old.Name), Description: body.Description.or(old.Description), Phase: body.Phase.or(old.Phase),
			Planned: body.Planned.or(old.PlannedISO), Forecast: body.Forecast.or(old.ForecastISO), Responsible: body.Responsible.or(old.ResponsibleID)}
		return in, in.check()
	}, body.Reason, op)
	h.msAPIDone(w, r, pid, mid, err)
}

func (h *Handler) msAPIDone(w http.ResponseWriter, r *http.Request, pid, mid string, err error) {
	if err != nil {
		h.msAPIError(w, r, err)
		return
	}
	h.msAPIReply(w, r, http.StatusOK, pid, mid)
}

// msAPIDelete: DELETE /api/v1/milestones/{id}?stand=… – endgültig, nur projects.admin.
func (h *Handler) msAPIDelete(w http.ResponseWriter, r *http.Request) {
	r, pid, mid := h.msAPITarget(w, r)
	if r == nil {
		return
	}
	if !h.mayAdminMilestones(r, pid) {
		h.msAPIError(w, r, msRefuse(http.StatusForbidden, msNoDelete))
		return
	}
	op, ok := h.msAPIOp(w, r, r.URL.Query().Get("stand"), false)
	if !ok {
		return
	}
	if err := h.msDelete(r.Context(), pid, mid, op); err != nil {
		h.msAPIError(w, r, err)
		return
	}
	response.JSON(w, http.StatusOK, map[string]string{"id": mid, "status": "deleted"})
}

// msAPIReach: POST /api/v1/milestones/{id}/reach – erreicht, ohne Datum heute. projects.edit oder die
// verantwortliche Person (msSetStatus prüft).
func (h *Handler) msAPIReach(w http.ResponseWriter, r *http.Request) {
	r, pid, mid := h.msAPITarget(w, r)
	if r == nil {
		return
	}
	var body struct {
		Stand   string `json:"stand"`
		Reached string `json:"reached_date"`
	}
	if !h.msAPIBody(w, r, &body) {
		return
	}
	if op, ok := h.msAPIOp(w, r, body.Stand, false); ok {
		h.msAPIDone(w, r, pid, mid, h.msSetStatus(r.Context(), pid, mid, msStatusInput{Act: "reach", ReachedOn: body.Reached}, h.mayEditMilestones(r, pid), op))
	}
}

// msAPIStatus: POST /api/v1/milestones/{id}/status – status open | at_risk | dropped und/oder forecast_date, wie
// die Tasten der Seite. Rechte wie bei msAPIReach; „dropped“ und Zurückholen nur mit projects.edit.
func (h *Handler) msAPIStatus(w http.ResponseWriter, r *http.Request) {
	r, pid, mid := h.msAPITarget(w, r)
	if r == nil {
		return
	}
	var body struct {
		Stand      string `json:"stand"`
		Status     string `json:"status"`
		Forecast   msText `json:"forecast_date"`
		Reason     string `json:"reason"`
		ConfirmDue bool   `json:"confirm_due"`
	}
	if !h.msAPIBody(w, r, &body) {
		return
	}
	op, ok := h.msAPIOp(w, r, body.Stand, body.ConfirmDue)
	if !ok {
		return
	}
	m, err := h.msRead(r.Context(), pid, mid)
	if err != nil {
		h.msAPIError(w, r, msLoadFail(err))
		return
	}
	act := ""
	switch {
	case body.Status == "" && body.Forecast.Set:
		act = "forecast"
	case body.Status == msDropped && !body.Forecast.Set:
		act = "drop"
	case body.Status == msAtRisk:
		act = "risk"
	case body.Status == msOpen && m.Stored == msDropped:
		act = "restore"
	case body.Status == msOpen && m.State == msReached:
		act = "reopen"
	case body.Status == msOpen:
		act = "open"
	default:
		h.msAPIError(w, r, msRefuse(http.StatusBadRequest, "status ist open, at_risk oder dropped (dropped ohne forecast_date); „erreicht“ hat den eigenen Weg /reach."))
		return
	}
	h.msAPIDone(w, r, pid, mid, h.msSetStatus(r.Context(), pid, mid, msStatusInput{Act: act, SetsForecast: body.Forecast.Set, Forecast: body.Forecast.Val, Reason: body.Reason},
		h.mayEditMilestones(r, pid), op))
}

// msAPITasks: POST /api/v1/milestones/{id}/tasks – projects.edit; task_ids ersetzt die sichtbaren Verknüpfungen,
// verborgene bleiben. Ohne auto_from_tasks bleibt die Automatik, wie sie ist.
func (h *Handler) msAPITasks(w http.ResponseWriter, r *http.Request) {
	r, pid, mid := h.msAPITarget(w, r)
	if r == nil {
		return
	}
	if !h.mayEditMilestones(r, pid) {
		h.msAPIError(w, r, msRefuse(http.StatusForbidden, msNoEdit))
		return
	}
	var body struct {
		Stand   string    `json:"stand"`
		TaskIDs *[]string `json:"task_ids"`
		Auto    *bool     `json:"auto_from_tasks"`
	}
	if !h.msAPIBody(w, r, &body) {
		return
	}
	op, ok := h.msAPIOp(w, r, body.Stand, false)
	if !ok {
		return
	}
	if body.TaskIDs == nil { // ein vergessenes Feld darf nicht alle Verknüpfungen lösen
		h.msAPIError(w, r, msRefuse(http.StatusBadRequest, "„task_ids“ fehlt – eine leere Liste löst alle Verknüpfungen."))
		return
	}
	h.msAPIDone(w, r, pid, mid, h.msSetTasks(r.Context(), h.constructionSight(r), pid, mid, *body.TaskIDs, body.Auto, op))
}
