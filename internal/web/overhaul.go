package web

// Generalüberholung Teil 1: Verbindung Wartung–Projekt (0.82.424, Migration 474, Entwurf
// 2026-12-25-generalueberholung-design.md).
//
// Verbunden wird über projects.overhaul_task_id – beide Datensätze bleiben eigenständig, beim Lösen wird nichts
// gelöscht. Verbinden und Lösen brauchen „Wartung bearbeiten“ UND „Projekte bearbeiten“, je in der Abteilung des
// Datensatzes. Wer die Gegenseite nicht sehen darf, erfährt nur „verbunden“.
//
//	POST /maintenance/tasks/{id}/overhaul   on=1 & target=new|<projekt>   ohne on: was=<projekt> lösen
//	POST /projects/{id}/overhaul            on=1 & target=new|<wartung>   ohne on: was=<wartung> lösen

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/vorgnr"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/projects"
)

const (
	overhaulMaint   = "maintenance" // Seite der Wartung
	overhaulProject = "project"     // Seite des Projekts
	overhaulNew     = "new"
)

// overhaulSide: was je Seite gilt (eigener Datensatz).
type overhaulSide struct{ Ref, Edit, URL, Base string }

var overhaulSides = map[string]overhaulSide{
	overhaulMaint:   {"maintenance_task", "maintenance.edit", "/maintenance/tasks/", "/maintenance/tasks/"},
	overhaulProject: {"project", "projects.edit", "/projects/", "/projects/"},
}

func overhaulOther(side string) string {
	if side == overhaulMaint {
		return overhaulProject
	}
	return overhaulMaint
}

// overhaulRec: ein Datensatz, wie Karte, Auswahl und Widget ihn brauchen.
type overhaulRec struct {
	ID, Title, Status, InfraID string
	Number                     int
	Archived                   bool
}

func (rec overhaulRec) closed(side string) bool {
	if side == overhaulProject {
		return rec.Status == "completed"
	}
	return rec.Status == "done" || rec.Status == "skipped"
}

func overhaulLabel(side string, rec overhaulRec) string {
	kind := "maintenance"
	if side == overhaulProject {
		kind = "project"
	}
	return strings.TrimSpace(vorgnr.Format(vorgnr.Art(kind), rec.Number) + " " + rec.Title)
}

var overhaulSelect = map[string]string{
	overhaulMaint: `SELECT r.id::text, r.title, r.status::text, COALESCE(r.infrastructure_id::text, ''), r.number, r.archived_at IS NOT NULL
		FROM maintenance_tasks r`,
	overhaulProject: `SELECT r.id::text, r.name, r.status::text, COALESCE(r.infrastructure_id::text, ''), r.number, false
		FROM projects r`,
}

func scanOverhaulRec(row pgx.Row) (rec overhaulRec, err error) {
	err = row.Scan(&rec.ID, &rec.Title, &rec.Status, &rec.InfraID, &rec.Number, &rec.Archived)
	return
}

func (h *Handler) overhaulRecord(ctx context.Context, side, id string) (overhaulRec, error) {
	return scanOverhaulRec(h.db.QueryRow(ctx, overhaulSelect[side]+` WHERE r.id = $1::uuid`, id))
}

// overhaulPeer: Kennung der Gegenseite ("" = nicht verbunden).
func (h *Handler) overhaulPeer(ctx context.Context, side, id string) (string, error) {
	q := `SELECT COALESCE((SELECT id::text FROM projects WHERE overhaul_task_id = $1::uuid), '')`
	if side == overhaulProject {
		q = `SELECT COALESCE((SELECT overhaul_task_id::text FROM projects WHERE id = $1::uuid), '')`
	}
	var peer string
	err := h.db.QueryRow(ctx, q, id).Scan(&peer)
	return peer, err
}

// overhaulSees: Sicht auf einen Datensatz – Abteilungsgrenze und Bau-Sperre wie auf der Detailseite, dazu das
// Leserecht in seiner Abteilung oder Beteiligung. canViewRec prüft bei Projekten beides; Wartungen kennen
// dort kein Leserecht, deshalb gilt für sie die Regel des Protokolls (checklistReadDenied).
func (h *Handler) overhaulSees(r *http.Request, side, id string) bool {
	ref := overhaulSides[side].Ref
	if !h.canViewRec(r, ref, id) {
		return false
	}
	if s := h.requestScope(r); s != nil && !h.recordInScope(r.Context(), s, ref, id) {
		return false
	}
	if side == overhaulProject {
		return true
	}
	for _, p := range apiWorkViewPerms[ref] {
		if h.mayOnRecord(r, p, ref, id) {
			return true
		}
	}
	u := getUser(r)
	if u == nil || u.ID == "" {
		return false
	}
	if string(u.Role) == "admin" && h.adminHomeRecordBlocked(r.Context(), u.ID, string(u.Role), ref, id) {
		return false
	}
	return h.recordInvolved(r.Context(), u.ID, ref, id)
}

// overhaulMay: den Datensatz bearbeiten (Recht je Abteilung) und sehen.
func (h *Handler) overhaulMay(r *http.Request, side, id string) bool {
	sd := overhaulSides[side]
	return h.mayOnRecord(r, sd.Edit, sd.Ref, id) && h.overhaulSees(r, side, id)
}

type overhaulOption struct{ ID, Label string }

// overhaulView: Karte „Generalüberholung“ (widgets/overhaul.gohtml).
type overhaulView struct {
	Side, Action string
	Linked       bool
	Visible      bool // Gegenseite sichtbar
	// nur bei sichtbarer Gegenseite gesetzt
	PeerID, URL, Title, Status, StatusClass string
	MayEdit                                 bool // verbinden bzw. lösen
	MayCreate                               bool // Gegenstück neu anlegen
	NoInfra                                 bool // Projekt ohne Anlage
	Options                                 []overhaulOption
	ProjectOpen                             bool // Wartung abgeschlossen, Projekt noch offen
	InfraDiffers                            bool // nach dem Verbinden wurde auf einer Seite die Anlage geändert
}

// PeerIsProject: die Karte steht an der Wartung.
func (v *overhaulView) PeerIsProject() bool { return v.Side == overhaulMaint }

// overhaulFor: Karte der Detailseite; nil = nichts zu zeigen. Die Sicht auf den eigenen Datensatz prüft die Seite.
func (h *Handler) overhaulFor(r *http.Request, side, id string, archived bool) *overhaulView {
	if h.db == nil || !isUUIDString(id) {
		return nil
	}
	ctx := r.Context()
	log := componentLog("generalueberholung")
	peer, err := h.overhaulPeer(ctx, side, id)
	if err != nil {
		log.Warn().Err(err).Msg("verbindung lesen")
		return nil
	}
	own, err := h.overhaulRecord(ctx, side, id)
	if err != nil {
		log.Warn().Err(err).Msg("datensatz lesen")
		return nil
	}
	other := overhaulOther(side)
	v := &overhaulView{Side: side, Action: overhaulSides[side].Base + id + "/overhaul", Linked: peer != ""}
	mayOwn := !archived && !own.Archived && h.mayOnRecord(r, overhaulSides[side].Edit, overhaulSides[side].Ref, id)
	if v.Linked {
		if h.overhaulSees(r, other, peer) {
			rec, err := h.overhaulRecord(ctx, other, peer)
			if err != nil {
				log.Warn().Err(err).Msg("gegenseite lesen")
				return v
			}
			v.Visible, v.PeerID, v.URL = true, peer, overhaulSides[other].URL+peer
			v.Title = overhaulLabel(other, rec)
			v.InfraDiffers = own.InfraID != rec.InfraID
			if other == overhaulProject {
				v.Status, v.StatusClass = projectStatusLabel(rec.Status), projectStatusClass(rec.Status)
				v.ProjectOpen = own.closed(side) && !rec.closed(other)
			} else {
				v.Status, v.StatusClass = statusLabel(rec.Status), statusClass(rec.Status)
				v.ProjectOpen = rec.closed(other) && !own.closed(side)
			}
			v.MayEdit = mayOwn && !rec.Archived && h.mayOnRecord(r, overhaulSides[other].Edit, overhaulSides[other].Ref, peer)
		}
		return v
	}
	if !mayOwn {
		return nil
	}
	if own.InfraID == "" {
		// ohne Anlage nichts zu verbinden – der Hinweis nur für Leute, die die Gegenseite überhaupt bearbeiten
		if !h.hasPerm(r, overhaulSides[other].Edit) {
			return nil
		}
		v.NoInfra = true
		return v
	}
	v.MayCreate = h.assetGuardFor(r, overhaulSides[other].Edit)(own.InfraID)
	if v.Options, err = h.overhaulCandidates(r, other, own.InfraID); err != nil {
		log.Warn().Err(err).Msg("auswahl laden")
	}
	v.MayEdit = v.MayCreate || len(v.Options) > 0
	if !v.MayEdit {
		return nil
	}
	return v
}

// overhaulCandidates: freie Datensätze der Gegenseite an derselben Anlage, die die Person bearbeiten darf;
// offene zuerst.
func (h *Handler) overhaulCandidates(r *http.Request, side, infra string) ([]overhaulOption, error) {
	q := overhaulSelect[side] + ` WHERE r.infrastructure_id = $1::uuid AND r.archived_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM projects p WHERE p.overhaul_task_id = r.id)
		ORDER BY r.status IN ('done', 'skipped'), r.due_date DESC LIMIT 100`
	if side == overhaulProject {
		q = overhaulSelect[side] + ` WHERE r.infrastructure_id = $1::uuid AND r.overhaul_task_id IS NULL
			ORDER BY r.status = 'completed', r.number DESC LIMIT 100`
	}
	rows, err := h.db.Query(r.Context(), q, infra)
	if err != nil {
		return nil, err
	}
	var all []overhaulRec
	for rows.Next() {
		rec, err := scanOverhaulRec(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, rec)
	}
	rows.Close() // erst lesen, dann die Rechte prüfen
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []overhaulOption
	for _, rec := range all {
		if h.overhaulMay(r, side, rec.ID) {
			out = append(out, overhaulOption{rec.ID, overhaulLabel(side, rec)})
		}
	}
	return out, nil
}

// overhaulProjectOpen: gehört zur Wartung ein sichtbares, noch nicht abgeschlossenes Projekt?
func (h *Handler) overhaulProjectOpen(r *http.Request, taskID string) bool {
	if h.db == nil || !isUUIDString(taskID) {
		return false
	}
	var id, status string
	if err := h.db.QueryRow(r.Context(), `SELECT id::text, status::text FROM projects WHERE overhaul_task_id = $1::uuid`, taskID).Scan(&id, &status); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			componentLog("generalueberholung").Warn().Err(err).Msg("stand des projekts")
		}
		return false
	}
	return status != "completed" && h.overhaulSees(r, overhaulProject, id)
}

func (h *Handler) overhaulRoutes(r chi.Router) {
	r.Post("/maintenance/tasks/{id}/overhaul", h.overhaulWeb(overhaulMaint))
	r.Post("/projects/{id}/overhaul", h.overhaulWeb(overhaulProject))
}

// overhaulFail: Meldung im Feld der Karte; data-act-result lässt „Speichern“ im Menüband den Fehler erkennen.
// htmx tauscht 4xx nicht aus – dann 200, der Status steht in X-PDH-Status.
func overhaulFail(w http.ResponseWriter, r *http.Request, status int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("X-PDH-Status", strconv.Itoa(status))
		status = http.StatusOK
	}
	w.WriteHeader(status)
	fmt.Fprintf(w, `<div data-act-result="err" style="color:var(--err);font-size:var(--fs-xs)"><i class="ti ti-alert-circle" aria-hidden="true"></i> %s</div>`, html.EscapeString(msg))
}

var (
	errOverhaulTaken   = errors.New("gegenseite schon verbunden")
	errOverhaulChanged = errors.New("inzwischen geändert")
)

func (h *Handler) overhaulWeb(side string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		lang := h.requestLang(r)
		sd, other := overhaulSides[side], overhaulOther(side)
		od := overhaulSides[other]
		id := chi.URLParam(r, "id")
		u := getUser(r)
		fail := func(status int, msg string, args ...any) { overhaulFail(w, r, status, tr(lang, msg, args...)) }
		internal := func(err error) {
			componentLog("generalueberholung").Error().Err(err).Str("seite", side).Str("id", id).Msg("verbindung speichern")
			fail(http.StatusInternalServerError, "Nicht gespeichert – bitte später erneut versuchen.")
		}
		switch {
		case h.db == nil || u == nil || !isUUIDString(id):
			fail(http.StatusNotFound, "Vorgang nicht gefunden.")
			return
		case h.Mirror().On:
			fail(http.StatusConflict, "Dieser Server ist der Spiegel – nur lesen. Änderungen bitte am aktiven Server.")
			return
		case h.MaintLocked():
			fail(http.StatusServiceUnavailable, "Wartung läuft – bitte später erneut versuchen.")
			return
		}
		ctx := r.Context()
		if !h.overhaulMay(r, side, id) {
			fail(http.StatusForbidden, "Keine Berechtigung: Verbinden und Lösen brauchen „Wartung bearbeiten“ und „Projekte bearbeiten“.")
			return
		}
		own, err := h.overhaulRecord(ctx, side, id)
		if errors.Is(err, pgx.ErrNoRows) {
			fail(http.StatusNotFound, "Vorgang nicht gefunden.")
			return
		}
		if err != nil {
			internal(err)
			return
		}
		if own.Archived {
			fail(http.StatusLocked, "Archiviert – zuerst aus dem Archiv zurückholen.")
			return
		}
		peer, err := h.overhaulPeer(ctx, side, id)
		if err != nil {
			internal(err)
			return
		}

		// Lösen: nur die Verbindung, und nur die, die die Seite gezeigt hat
		if r.FormValue("on") != "1" {
			switch was := r.FormValue("was"); {
			case was == "": // unverbundene Karte ohne Haken (etwa „Speichern“ im Menüband): nichts zu tun
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				fmt.Fprintf(w, `<div style="color:var(--muted);font-size:var(--fs-xs)">%s</div>`, html.EscapeString(tr(lang, "Zum Verbinden bitte den Haken „Generalüberholung“ setzen.")))
			case peer == "" || was != peer:
				fail(http.StatusConflict, "Inzwischen geändert – bitte neu laden")
			case !h.overhaulMay(r, other, peer):
				fail(http.StatusForbidden, "Keine Berechtigung: Verbinden und Lösen brauchen „Wartung bearbeiten“ und „Projekte bearbeiten“.")
			case h.recordArchived(ctx, od.Ref, peer):
				fail(http.StatusLocked, "Archiviert – zuerst aus dem Archiv zurückholen.")
			default:
				project, task := id, peer
				if side == overhaulMaint {
					project, task = peer, id
				}
				tag, err := h.db.Exec(ctx, `UPDATE projects SET overhaul_task_id = NULL, updated_at = now()
					WHERE id = $1::uuid AND overhaul_task_id = $2::uuid`, project, task)
				if err != nil {
					internal(err)
					return
				}
				if tag.RowsAffected() == 0 {
					fail(http.StatusConflict, "Inzwischen geändert – bitte neu laden")
					return
				}
				h.overhaulHistory(ctx, task, project, "Generalüberholung: Verbindung gelöst", u.ID)
				w.Header().Set("HX-Refresh", "true")
				w.WriteHeader(http.StatusOK)
			}
			return
		}

		target := strings.TrimSpace(r.FormValue("target"))
		if peer != "" {
			if target == "" { // Haken unverändert gespeichert
				w.WriteHeader(http.StatusOK)
				return
			}
			if side == overhaulMaint {
				fail(http.StatusConflict, "Diese Wartung ist schon mit einem Projekt verbunden.")
			} else {
				fail(http.StatusConflict, "Dieses Projekt hat schon eine Generalüberholung.")
			}
			return
		}
		var project, task string
		switch {
		case target == overhaulNew:
			if own.InfraID == "" {
				fail(http.StatusBadRequest, "Bitte zuerst die Anlage eintragen.")
				return
			}
			if !h.assetGuardFor(r, od.Edit)(own.InfraID) {
				fail(http.StatusForbidden, "Keine Berechtigung für diese Anlage.")
				return
			}
			if side == overhaulMaint {
				task = id
				project, err = h.overhaulNewProject(ctx, id, u.ID)
			} else {
				project = id
				task, err = h.overhaulNewMaintenance(ctx, id, u.ID)
			}
		case isUUIDString(target):
			if !h.overhaulMay(r, other, target) {
				fail(http.StatusForbidden, "Keine Berechtigung: Verbinden und Lösen brauchen „Wartung bearbeiten“ und „Projekte bearbeiten“.")
				return
			}
			if project, task = id, target; side == overhaulMaint {
				project, task = target, id
			}
			err = h.overhaulConnect(ctx, project, task)
		default:
			fail(http.StatusBadRequest, "Ungültige Eingabe.")
			return
		}
		var pgErr *pgconn.PgError
		switch {
		case errors.Is(err, errOverhaulTaken) || (errors.As(err, &pgErr) && pgErr.Code == "23505"):
			fail(http.StatusConflict, "Inzwischen geändert – bitte neu laden")
			return
		case errors.Is(err, errOverhaulChanged):
			fail(http.StatusConflict, "Nicht verbunden: Wartung und Projekt müssen dieselbe Anlage haben und frei sein.")
			return
		case err != nil:
			internal(err)
			return
		}
		h.overhaulHistory(ctx, task, project, "Generalüberholung: Wartung und Projekt verbunden", u.ID)
		componentLog("generalueberholung").Info().Str("wartung", task).Str("projekt", project).Str("benutzer", u.ID).Str("von", sd.Ref).Msg("verbunden")
		w.Header().Set("HX-Refresh", "true")
		w.WriteHeader(http.StatusOK)
	}
}

// overhaulConnect: vorhandene Datensätze verbinden. Die Bedingungen stehen in der Anweisung selbst, damit
// zwischen Prüfen und Schreiben nichts durchrutscht.
func (h *Handler) overhaulConnect(ctx context.Context, project, task string) error {
	tag, err := h.db.Exec(ctx, `UPDATE projects p SET overhaul_task_id = m.id, updated_at = now()
		FROM maintenance_tasks m
		WHERE p.id = $1::uuid AND m.id = $2::uuid AND p.overhaul_task_id IS NULL
		  AND m.archived_at IS NULL AND p.infrastructure_id = m.infrastructure_id`, project, task)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errOverhaulChanged
	}
	return nil
}

// overhaulNewProject: Projekt zur Wartung – Titel, Anlage, Verantwortliche und Termine aus dem geplanten
// Stillstand. Ein Schreibvorgang: Scheitert die Verbindung (schon vergeben), entsteht kein Projekt.
func (h *Handler) overhaulNewProject(ctx context.Context, taskID, userID string) (string, error) {
	if h.projects == nil {
		return "", errors.New("projektdienst fehlt")
	}
	var title, infra, responsible string
	var from, to *time.Time
	if err := h.db.QueryRow(ctx, `SELECT title, infrastructure_id::text, COALESCE(responsible_to::text, ''), stop_from, stop_to
		FROM maintenance_tasks WHERE id = $1::uuid`, taskID).Scan(&title, &infra, &responsible, &from, &to); err != nil {
		return "", err
	}
	if responsible == "" {
		responsible = userID
	}
	in := &projects.CreateProjectInput{Name: title, InfrastructureID: &infra, ResponsibleTo: &responsible, OverhaulTaskID: &taskID}
	if from != nil && to != nil {
		in.StartDate, in.EndDate = from.In(time.Local).Format(dayISO), to.In(time.Local).Format(dayISO)
	}
	p, err := h.projects.Create(ctx, in, userID)
	if err != nil {
		return "", err
	}
	return p.ID, nil
}

// overhaulNewMaintenance: Wartung zum Projekt (Anlage, Titel, Verantwortliche; fällig am Projektbeginn, sonst
// Projektende, sonst die übliche Frist). Scheitert die Verbindung, wird die neue Wartung wieder entfernt.
func (h *Handler) overhaulNewMaintenance(ctx context.Context, projectID, userID string) (string, error) {
	if h.maint == nil || h.projects == nil {
		return "", errors.New("dienst fehlt")
	}
	p, err := h.projects.GetByID(ctx, projectID)
	if err != nil {
		return "", err
	}
	if p.InfrastructureID == nil {
		return "", errOverhaulChanged
	}
	in := &maintenance.CreateTaskInput{Title: p.Name, Description: p.Description, InfrastructureID: *p.InfrastructureID}
	if d := cmpDate(p.StartDate, p.EndDate); d != nil {
		in.DueDate = d.Format(dayISO)
	}
	if p.CostCenterID != nil {
		in.CostCenterID = p.CostCenterID
	}
	t, err := h.maint.CreateTask(ctx, in, userID)
	if err != nil {
		return "", err
	}
	responsible := userID
	if p.ResponsibleTo != nil {
		responsible = *p.ResponsibleTo
	}
	_, err = h.db.Exec(ctx, `UPDATE maintenance_tasks SET responsible_to = $2::uuid WHERE id = $1::uuid`, t.ID, responsible)
	if err == nil {
		err = h.overhaulConnect(ctx, projectID, t.ID)
	}
	if err != nil {
		h.overhaulDropNew(context.WithoutCancel(ctx), t.ID)
		return "", err
	}
	return t.ID, nil
}

// overhaulDropNew: eben angelegte Wartung wieder entfernen – nur, wenn kein Projekt auf sie zeigt (die
// Verbindung kann trotz Fehlermeldung zustande gekommen oder inzwischen gesetzt worden sein).
func (h *Handler) overhaulDropNew(ctx context.Context, taskID string) {
	if _, err := h.db.Exec(ctx, `DELETE FROM maintenance_tasks WHERE id = $1::uuid
		AND NOT EXISTS (SELECT 1 FROM projects WHERE overhaul_task_id = $1::uuid)`, taskID); err != nil {
		componentLog("generalueberholung").Error().Err(err).Str("wartung", taskID).Msg("unverbundene wartung entfernen")
	}
}

// cmpDate: der erste gesetzte Termin.
func cmpDate(a, b *time.Time) *time.Time {
	if a != nil {
		return a
	}
	return b
}

// overhaulHistory: in beiden Verläufen – ohne Titel und Nummer der Gegenseite.
func (h *Handler) overhaulHistory(ctx context.Context, task, project, message, userID string) {
	h.addHistory(ctx, "maintenance_task", task, "update", "overhaul", "", "", message, userID)
	h.addHistory(ctx, "project", project, "update", "overhaul", "", "", message, userID)
}

// ── Widget „Generalüberholungen“ ─────────────────────────────

// loadListOverhauls: laufende und kommende Generalüberholungen, laufende zuerst, dann nach Termin. Je Zeile
// gilt die Sicht beider Detailseiten; die verborgene Seite ist nur „verbunden“, ohne Titel, Termin und Anlage.
func loadListOverhauls(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permProjectsView+"|maintenance.view")
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	rows, err := h.db.Query(ctx, `SELECT p.id::text, p.number, p.name, p.status::text, p.start_date, p.end_date, COALESCE(pi.name, ''),
			m.id::text, m.number, m.title, m.status::text, m.stop_from, m.stop_to, m.due_date, COALESCE(mi.name, '')
		FROM projects p
		JOIN maintenance_tasks m ON m.id = p.overhaul_task_id
		LEFT JOIN infrastructure pi ON pi.id = p.infrastructure_id
		LEFT JOIN infrastructure mi ON mi.id = m.infrastructure_id
		WHERE NOT (p.status = 'completed' AND (m.status::text IN ('done', 'skipped') OR m.archived_at IS NOT NULL))
		ORDER BY COALESCE(m.stop_from::date, p.start_date, m.due_date::date), p.number`) // ohne LIMIT: erst die Rechte, dann kürzen
	if err != nil {
		return nil, err
	}
	type row struct {
		p, m             overhaulRec
		pInfra, mInfra   string
		start, end       *time.Time
		stopFrom, stopTo *time.Time
		due              time.Time
	}
	var all []row
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.p.ID, &x.p.Number, &x.p.Title, &x.p.Status, &x.start, &x.end, &x.pInfra,
			&x.m.ID, &x.m.Number, &x.m.Title, &x.m.Status, &x.stopFrom, &x.stopTo, &x.due, &x.mInfra); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, x)
	}
	rows.Close() // erst lesen, dann die Rechte prüfen
	if err := rows.Err(); err != nil {
		return nil, err
	}
	lang, now := ctxLang(ctx), time.Now()
	type entry struct {
		it       listItem
		running  bool
		budgetID string // Projekt, dessen Ampel die Zeile zeigen darf
	}
	var list []entry
	for _, x := range all {
		seesP, seesM := h.overhaulSees(r, overhaulProject, x.p.ID), h.overhaulSees(r, overhaulMaint, x.m.ID)
		if !seesP && !seesM {
			continue
		}
		e := entry{it: listItem{Icon: recordIcon("project"), BadgeClass: "b-gray"}}
		var parts []string
		if seesP {
			e.it.Title, e.it.URL = overhaulLabel(overhaulProject, x.p), "/projects/"+x.p.ID
			parts = append(parts, tr(lang, "Projekt")+": "+tr(lang, projectStatusLabel(x.p.Status)))
			e.running = x.p.Status == "active"
		} else {
			e.it.Icon = recordIcon("maintenance")
			e.it.Title, e.it.URL = overhaulLabel(overhaulMaint, x.m), "/maintenance/tasks/"+x.m.ID
			parts = append(parts, tr(lang, "Projekt verbunden"))
		}
		infra := x.pInfra
		if seesM {
			parts = append(parts, tr(lang, "Wartung")+": "+tr(lang, statusLabel(x.m.Status)))
			e.running = e.running || x.m.Status == "in_progress"
			infra = x.mInfra
		} else {
			parts = append(parts, tr(lang, "Wartung verbunden"))
		}
		switch { // Termin: geplanter Stillstand, sonst Projektzeitraum, sonst Fälligkeit – nur sichtbare Seiten
		case seesM && x.stopFrom != nil && x.stopTo != nil:
			e.it.Badge = plannedStopDayRange(*x.stopFrom, *x.stopTo)
			e.running = e.running || (!x.stopFrom.After(now) && x.stopTo.After(now) && !x.m.closed(overhaulMaint))
		case seesP && x.start != nil:
			e.it.Badge = x.start.Format("02.01.2006")
			if x.end != nil {
				e.it.Badge += " – " + x.end.Format("02.01.2006")
			}
		case seesM:
			e.it.Badge = x.due.In(time.Local).Format("02.01.2006")
		}
		if e.running {
			e.it.BadgeClass = "b-blue"
		}
		e.it.Sub = joinSub(append(parts, infra)...)
		if seesP {
			e.budgetID = x.p.ID
		}
		list = append(list, e)
	}
	slices.SortStableFunc(list, func(a, b entry) int {
		if a.running == b.running {
			return 0
		}
		if a.running {
			return -1
		}
		return 1
	})
	var out []listItem
	shown := list[:min(len(list), widgetRows)]
	var budgets []string // erst die gezeigten Zeilen rechnen, gebündelt
	for _, e := range shown {
		if e.budgetID != "" {
			budgets = append(budgets, e.budgetID)
		}
	}
	lights := h.budgetLights(r, lang, budgets)
	for _, e := range shown {
		e.it.Sub = joinSub(e.it.Sub, lights[e.budgetID])
		out = append(out, e.it)
	}
	return out, nil
}

// plannedStopDayRange: nur die Tage eines Zeitraums.
func plannedStopDayRange(from, to time.Time) string {
	a, b := from.In(time.Local).Format("02.01.2006"), to.In(time.Local).Format("02.01.2006")
	if a == b {
		return a
	}
	return a + " – " + b
}
