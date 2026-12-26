package web

// Meilensteine Paket 3 (Entwurf 2026-12-16): Widget „Nächste Meilensteine“, Folie „Meilensteine
// eines Projekts“ und Erinnerungen. Sicht immer über das Projekt. Auf die Folie kommen nur
// Projekte, die dafür freigegeben sind, und nur Name und Termin – keine Personen.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

const (
	slideKindMilestones = "milestones"

	msWidgetRows   = 10
	msSlideRows    = 14
	msMissedRepeat = 7 * 24 * time.Hour
	msRemindFrom   = 6 // Ortszeit, ab der Erinnerungen verschickt werden
)

// msIsOpen: noch nicht erreicht und nicht entfallen.
func msIsOpen(state string) bool { return state == msOpen || state == msAtRisk || state == msMissed }

// ── Widget „Nächste Meilensteine“ ────────────────────────────

func loadListMilestones(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permProjectsView)
	if r == nil || err != nil || h.projects == nil {
		return []listItem(nil), err
	}
	set, err := h.projectsShown(r, "")
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, p := range set.shown {
		if p.Status != "completed" {
			ids = append(ids, p.ID)
		}
	}
	all, err := h.milestonesIn(ctx, h.constructionSight(r), ids)
	if err != nil {
		return nil, err
	}
	open := slices.DeleteFunc(all, func(m milestoneView) bool { return !msIsOpen(m.State) })
	slices.SortStableFunc(open, func(a, b milestoneView) int { return strings.Compare(a.EffectiveISO, b.EffectiveISO) })
	lang := ctxLang(ctx)
	var out []listItem
	for _, m := range open[:min(len(open), msWidgetRows)] {
		badge := "b-gray"
		switch m.State {
		case msMissed:
			badge = "b-red"
		case msAtRisk:
			badge = "b-amber"
		}
		out = append(out, listItem{Icon: "ti-diamond", Title: m.Name, Sub: joinSub(m.ProjectName, tr(lang, m.StateLabel)),
			URL: "/projects/" + m.ProjectID + "?tab=milestones", Badge: isoToDE(m.EffectiveISO), BadgeClass: badge})
	}
	return out, nil
}

// ── Folie „Meilensteine eines Projekts“ ──────────────────────

type msSlideItem struct {
	Name string `json:"name"`
	Date string `json:"date"`
	Late bool   `json:"late,omitempty"`
	Done bool   `json:"done,omitempty"`
	iso  string
}

type msSlideData struct {
	Project string        `json:"project"`
	Items   []msSlideItem `json:"items"`
	More    int           `json:"more,omitempty"`
}

// milestonesSlide: Inhalt der Folie für den Terminal-Benutzer; nil = die Folie entfällt
// (Projekt nicht freigegeben, gelöscht, außerhalb der Rechte oder an gesperrter Anlage).
func (h *Handler) milestonesSlide(ctx context.Context, v slideViewer, s terminalSlide) (*msSlideData, error) {
	if !isUUIDString(s.ProjectID) {
		return nil, nil
	}
	sc, err := h.planSlideScope(ctx, v, permProjectsView, nil)
	if err != nil || sc.empty() {
		return nil, err
	}
	depts := sc.Depts
	if depts == nil {
		depts = []string{}
	}
	lock, largs := sightLockCond(&sc.Lock, "p", 3)
	if lock != "" {
		lock = " AND " + lock
	}
	out := &msSlideData{Items: []msSlideItem{}}
	err = h.db.QueryRow(ctx, `SELECT p.name FROM projects p WHERE p.id = $1::uuid AND p.milestone_board
		  AND (EXISTS (SELECT 1 FROM infrastructure_department x WHERE x.infrastructure_id = p.infrastructure_id AND x.department_id = ANY($2::uuid[]))
		       OR ($3::boolean AND NOT EXISTS (SELECT 1 FROM infrastructure_department x WHERE x.infrastructure_id = p.infrastructure_id)))`+lock,
		append([]any{s.ProjectID, depts, sc.NoDept}, largs...)...).Scan(&out.Project)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := h.db.Query(ctx, `SELECT name, status, to_char(planned_date, 'YYYY-MM-DD'),
			COALESCE(to_char(forecast_date, 'YYYY-MM-DD'), ''), COALESCE(to_char(reached_date, 'YYYY-MM-DD'), '')
		FROM project_milestones WHERE project_id = $1::uuid AND status <> 'dropped' ORDER BY sort_order, planned_date, id`, s.ProjectID)
	if err != nil {
		return nil, err
	}
	var name, status, planned, forecast, reached string
	var open, done []msSlideItem
	today := msToday()
	if _, err := pgx.ForEachRow(rows, []any{&name, &status, &planned, &forecast, &reached}, func() error {
		m := milestoneView{Stored: status, PlannedISO: planned, ForecastISO: forecast, ReachedISO: reached}
		m.fill(today)
		it := msSlideItem{Name: name, iso: m.EffectiveISO, Late: m.State == msMissed, Done: m.State == msReached}
		if it.Done && reached != "" {
			it.iso = reached
		}
		it.Date = isoToDE(it.iso)
		if it.Done {
			done = append(done, it)
		} else {
			open = append(open, it)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	byDate := func(a, b msSlideItem) int { return strings.Compare(a.iso, b.iso) }
	slices.SortStableFunc(open, byDate)
	slices.SortStableFunc(done, byDate)
	// Platz: zuerst die offenen, dann die zuletzt erreichten
	total := len(open) + len(done)
	open = open[:min(len(open), msSlideRows)]
	done = done[max(0, len(done)-(msSlideRows-len(open))):]
	out.Items = append(out.Items, done...)
	out.Items = append(out.Items, open...)
	slices.SortStableFunc(out.Items, byDate)
	out.More = total - len(out.Items)
	return out, nil
}

// slideProjectOptions: freigegebene Projekte, die die Person sehen darf; die gewählte bleibt stehen.
func (h *Handler) slideProjectOptions(r *http.Request, selected string) []protoOption {
	ids, err := h.queryStrings(r.Context(), `SELECT id::text FROM projects WHERE milestone_board`)
	if err != nil {
		componentLog("terminal").Warn().Err(err).Msg("freigegebene projekte nicht ladbar")
		return nil
	}
	return slices.DeleteFunc(h.protoProjects(r, selected), func(o protoOption) bool {
		return !o.Selected && !slices.Contains(ids, o.ID)
	})
}

// MilestoneBoardWeb: POST /projects/{id}/milestones/board – on = 1 gibt die Meilensteine für den
// Infobildschirm frei (projects.edit am Projekt).
func (h *Handler) MilestoneBoardWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.msWriteGate(w, r, id) {
		return
	}
	if !h.mayEditMilestones(r, id) {
		h.msReply(w, r, id, msNoEdit, false)
		return
	}
	on := r.PostFormValue("on") == "1"
	tag, err := h.db.Exec(r.Context(), `UPDATE projects SET milestone_board = $2 WHERE id = $1::uuid AND milestone_board <> $2`, id, on)
	if err != nil {
		componentLog("projekte").Error().Err(err).Str("projekt", id).Msg("freigabe für den infobildschirm")
		h.msReply(w, r, id, "Das konnte nicht gespeichert werden.", false)
		return
	}
	msg := "Für den Infobildschirm freigegeben."
	if !on {
		msg = "Freigabe für den Infobildschirm zurückgenommen."
	}
	if tag.RowsAffected() > 0 {
		h.addHistory(r.Context(), "project", id, "update", "milestone_board", "", "", "Meilensteine: "+msg, getUser(r).ID)
	}
	h.msReply(w, r, id, msg, true)
}

// ── Erinnerungen ─────────────────────────────────────────────

type msReminder struct {
	id, project, projectName, name, responsible, lead, due string
	missed                                                 bool
}

// remindMilestones: X Tage vor dem wirksamen Termin (projects.milestone_lead_days) einmal an die
// verantwortliche Person; nach Ablauf an sie und die Projektleitung, dann wöchentlich. Nur an
// Personen, die das Projekt sehen dürfen. Der Zeitstempel wird vor dem Senden gesetzt, damit
// kein zweiter Lauf dasselbe schickt.
func (h *Handler) remindMilestones(ctx context.Context, now time.Time) {
	local := now.In(workLocation)
	if h.db == nil || local.Hour() < msRemindFrom {
		return
	}
	today := local.Format(msDateLayout)
	const eff = `COALESCE(m.forecast_date, m.planned_date)`
	const open = `m.reached_date IS NULL AND m.status NOT IN ('reached', 'dropped') AND m.archived_at IS NULL
		AND p.status::text NOT IN ('completed', 'paused')`
	collect := func(missed bool, sql string, args ...any) []msReminder {
		rows, err := h.db.Query(ctx, sql, args...)
		if err != nil {
			componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerungen laden")
			return nil
		}
		var out []msReminder
		x := msReminder{missed: missed}
		if _, err := pgx.ForEachRow(rows, []any{&x.id, &x.project, &x.projectName, &x.name, &x.responsible, &x.lead, &x.due}, func() error {
			out = append(out, x)
			return nil
		}); err != nil {
			componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerungen lesen")
		}
		return out
	}
	const sel = `SELECT m.id::text, p.id::text, p.name, m.name, COALESCE(m.responsible_id::text, ''),
			COALESCE(p.responsible_to::text, ''), to_char(` + eff + `, 'YYYY-MM-DD')
		FROM project_milestones m JOIN projects p ON p.id = m.project_id WHERE ` + open
	list := collect(false, sel+` AND m.responsible_id IS NOT NULL AND p.milestone_lead_days > 0
		AND `+eff+` >= $1::date AND `+eff+` <= $1::date + p.milestone_lead_days
		AND (m.notified_due_at IS NULL OR m.notified_due_at::date < `+eff+` - p.milestone_lead_days)`, today)
	list = append(list, collect(true, sel+` AND `+eff+` < $1::date
		AND (m.notified_missed_at IS NULL OR m.notified_missed_at::date <= `+eff+` OR m.notified_missed_at <= $2)`,
		today, now.Add(-msMissedRepeat))...)
	for _, x := range list {
		column := "notified_due_at"
		if x.missed {
			column = "notified_missed_at"
		}
		if _, err := h.db.Exec(ctx, `UPDATE project_milestones SET `+column+` = $2 WHERE id = $1::uuid`, x.id, now); err != nil {
			componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerung vormerken")
			continue
		}
		to := []string{x.responsible}
		if x.missed {
			to = append(to, x.lead)
		}
		to = slices.DeleteFunc(uniqueStrings(to), func(uid string) bool {
			r, ok := h.userRequest(ctx, uid)
			return !ok || !h.canViewRec(r, "project", x.project)
		})
		if len(to) == 0 {
			continue
		}
		head := "Meilenstein „" + x.name + "“ ist am " + isoToDE(x.due) + " fällig"
		if x.missed {
			head = "Meilenstein „" + x.name + "“ ist überfällig (Termin " + isoToDE(x.due) + ")"
		}
		h.systemNotify(ctx, to, head+" – Projekt „"+x.projectName+"“: /projects/"+x.project+"?tab=milestones")
	}
}
