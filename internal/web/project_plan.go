package web

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/vorgnr"
)

// Zeitplan am Projekt und Verknüpfung Meilenstein ↔ Aufgaben (Meilensteine Paket 2, Migration 355).
//
// Der Zeitplan nutzt die Bausteine des Widgets „Projekt-Zeitstrahl“ (project_timeline.go, pdh-mstl.js):
// Monatsmarken, Raute in Statusfarbe, Info-Fenster; dazu Aufgabenbalken und die Marke des geplanten
// Termins. Die Raute lässt sich ziehen oder mit den Pfeiltasten verschieben (pdh-milestones.js); das
// Speichern ist derselbe Weg wie „Prognose speichern“ (…/status, act=forecast) mit denselben Rechten.
//
// Aufgaben: dieselbe Sicht wie die Projektseite (projectTaskLock: ohne Aufgaben an Anlagen im Bau, die
// für die Person gesperrt sind). Verworfene Aufgaben zählen nirgends mit. Die Automatik „erreicht, wenn
// alle verknüpften Aufgaben erledigt“ liegt allein in der Datenbank (pdh_milestone_eval).

const (
	planPxPerDay  = 3  // Mindestbreite je Tag
	planMaxMonths = 60 // längster Zeitraum; was weiter liegt, steht am Rand
)

// msCountableTask: Bedingung „Aufgabe t zählt für Meilensteine“ (nicht verworfen).
const msCountableTask = `NOT pdh_milestone_task_discarded(t.status::text, t.resolved_at, t.archived_at)`

// msTaskLock: Sperre der Anlagen im Bau für den Alias t – dieselbe Regel wie auf der Projektseite
// (projectTaskLock), über die zentrale Regel sightLockCond.
func msTaskLock(cs constructionSight, n int) (string, []any) {
	s := &deptScope{All: true, Broken: cs.Broken}
	for id := range cs.Blocked {
		s.Blocked = append(s.Blocked, id)
	}
	lock, args := sightLockCond(s, "t", n)
	if lock != "" {
		lock = " AND " + lock
	}
	return lock, args
}

type planTask struct {
	ID, Nr, Title    string // Nr = Vorgangsnummer („AU-0012“)
	Status           string // open | running | waiting | overdue | done
	StatusLabel      string
	StartISO, DueISO string
	Range            string
	HasBar           bool
	Left, Width      float64
	Done, Linked     bool
}

// projectTasksFor: die zählenden Aufgaben eines Projekts, die die Person sehen darf.
func projectTasksFor(ctx context.Context, q msQuerier, cs constructionSight, projectID, lang string) ([]planTask, error) {
	lock, largs := msTaskLock(cs, 1)
	rows, err := q.Query(ctx, `SELECT t.id::text, `+vorgnr.SQL(vorgnr.Aufgabe, "t")+`, t.title, t.status::text,
			COALESCE(to_char(t.start_date, 'YYYY-MM-DD'), ''), COALESCE(to_char(t.due_date, 'YYYY-MM-DD'), '')
		  FROM tasks t WHERE t.project_id = $1::uuid AND `+msCountableTask+lock+`
		 ORDER BY COALESCE(t.start_date, t.due_date) NULLS LAST, t.due_date NULLS LAST, t.created_at, t.id`,
		append([]any{projectID}, largs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	today := msToday()
	var out []planTask
	for rows.Next() {
		var t planTask
		var status string
		if err := rows.Scan(&t.ID, &t.Nr, &t.Title, &status, &t.StartISO, &t.DueISO); err != nil {
			return nil, err
		}
		t.Status, t.StatusLabel = planTaskState(status, t.DueISO, today)
		t.StatusLabel = tr(lang, t.StatusLabel)
		t.Done = t.Status == "done"
		switch {
		case t.StartISO != "" && t.DueISO != "":
			t.Range = isoToDE(t.StartISO) + " – " + isoToDE(t.DueISO)
		case t.StartISO != "":
			t.Range = tr(lang, "ab %s", isoToDE(t.StartISO))
		case t.DueISO != "":
			t.Range = tr(lang, "fällig %s", isoToDE(t.DueISO))
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// planTaskState: Anzeigezustand einer Aufgabe im Zeitplan.
func planTaskState(status, due, today string) (string, string) {
	switch {
	case status == "resolved" || status == "closed":
		return "done", "Erledigt"
	case status == "pending":
		return "waiting", "Wartet"
	case due != "" && due < today:
		return "overdue", "Überfällig"
	case status == "in_progress":
		return "running", "In Arbeit"
	}
	return "open", "Offen"
}

// planWindow: Zeitraum aus allen Terminen (mit Luft zum Ziehen), in ganzen Monaten.
func planWindow(today time.Time, days []time.Time) (from, to time.Time) {
	lo, hi := today, today
	for _, d := range days {
		if d.Before(lo) {
			lo = d
		}
		if d.After(hi) {
			hi = d
		}
	}
	month := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC) }
	from = month(lo.AddDate(0, 0, -14))
	to = month(hi.AddDate(0, 0, 45)).AddDate(0, 1, 0)
	if min := from.AddDate(0, 3, 0); to.Before(min) {
		to = min
	}
	if to.After(from.AddDate(0, planMaxMonths, 0)) { // sehr lang: um heute herum begrenzen
		if early := month(today).AddDate(-2, 0, 0); from.Before(early) {
			from = early
		}
		if late := from.AddDate(0, planMaxMonths, 0); to.After(late) {
			to = late
		}
	}
	return from, to
}

type planMilestone struct {
	milestoneView
	Pct, PlannedPct float64
	LinkLeft        float64 // Verbindung geplant → Prognose
	LinkWidth       float64
	PlannedShown    bool
	DayISO          string // Termin, an dem die Raute steht
	Edge            bool   // außerhalb des Zeitraums, an den Rand geklemmt
	Drag            bool
	Deny            string // warum die Raute nicht verschoben werden kann
	Tasks           string // „4 von 6“
}

type planView struct {
	Lang, ProjectID string
	Msg             string
	MsgOK, Err      bool
	FromISO         string
	From, To        string
	Days, Width     int
	Ticks           []tlTick
	TodayShown      bool
	TodayPct        float64
	Milestones      []planMilestone
	Tasks, Undated  []planTask
	CanDrag         bool
}

func (p planView) Language() string { return p.Lang }

func (h *Handler) planViewFor(r *http.Request, projectID, msg string, ok bool) planView {
	lang := h.requestLang(r)
	v := planView{Lang: lang, ProjectID: projectID, Msg: msg, MsgOK: ok}
	cs := h.constructionSight(r)
	ms, err := h.milestonesOf(r.Context(), cs, projectID)
	var tasks []planTask
	if err == nil {
		tasks, err = projectTasksFor(r.Context(), h.db, cs, projectID, lang)
	}
	var start, end string
	if err == nil {
		err = h.db.QueryRow(r.Context(), `SELECT COALESCE(to_char(start_date, 'YYYY-MM-DD'), ''), COALESCE(to_char(end_date, 'YYYY-MM-DD'), '')
			FROM projects WHERE id = $1::uuid`, projectID).Scan(&start, &end)
	}
	if err != nil {
		componentLog("projekte").Error().Err(err).Str("projekt", projectID).Msg("zeitplan laden")
		v.Err = true
		return v
	}
	today, _ := parseISODay(msToday())
	var days []time.Time
	add := func(isos ...string) {
		for _, s := range isos {
			if d, ok := parseISODay(s); ok {
				days = append(days, d)
			}
		}
	}
	add(start, end)
	for _, t := range tasks {
		add(t.StartISO, t.DueISO)
	}
	for _, m := range ms {
		if m.State != msDropped {
			add(m.PlannedISO, m.ForecastISO, m.ReachedISO)
		}
	}
	from, to := planWindow(today, days)
	v.FromISO = from.Format(msDateLayout)
	v.From, v.To = from.Format("02.01.2006"), to.AddDate(0, 0, -1).Format("02.01.2006")
	v.Days = int(to.Sub(from).Hours() / 24)
	v.Width = v.Days * planPxPerDay
	v.Ticks = timelineTicks(from, to, lang)
	if !today.Before(from) && today.Before(to) {
		v.TodayShown, v.TodayPct = true, timelinePct(today, from, to)
	}
	clamp := func(p float64) float64 { return math.Max(0, math.Min(100, p)) }

	edit := h.mayEditMilestones(r, projectID)
	u := getUser(r)
	readOnly := h.Mirror().On
	for _, m := range ms {
		if m.State == msDropped {
			continue
		}
		m.DeltaText = msDelta(m.Delta, lang)
		pm := planMilestone{milestoneView: m, DayISO: m.EffectiveISO}
		if m.State == msReached && m.ReachedISO != "" {
			pm.DayISO = m.ReachedISO
		}
		if m.TaskTotal > 0 {
			pm.Tasks = tr(lang, "%d von %d", m.TaskDone, m.TaskTotal)
		}
		if d, ok := parseISODay(pm.DayISO); ok {
			pm.Edge = d.Before(from) || !d.Before(to)
			pm.Pct = clamp(timelinePct(d, from, to))
		}
		if d, ok := parseISODay(m.PlannedISO); ok && m.PlannedISO != pm.DayISO && !d.Before(from) && d.Before(to) {
			pm.PlannedShown, pm.PlannedPct = true, timelinePct(d, from, to)
			pm.LinkLeft = math.Min(pm.PlannedPct, pm.Pct)
			pm.LinkWidth = math.Round(math.Abs(pm.Pct-pm.PlannedPct)*100) / 100
		}
		may := edit || (u != nil && m.ResponsibleID != "" && m.ResponsibleID == u.ID)
		switch {
		case readOnly:
			pm.Deny = tr(lang, "Dieser Server ist nur zum Lesen.")
		case !may:
			pm.Deny = tr(lang, "Die Prognose ändert nur, wer das Projekt bearbeiten darf, oder die verantwortliche Person.")
		case m.State == msReached:
			pm.Deny = tr(lang, "Der Meilenstein ist schon erreicht.")
		case pm.Edge:
			pm.Deny = tr(lang, "Der Termin liegt außerhalb des Zeitplans. Ändere ihn im Reiter „Meilensteine“.")
		default:
			pm.Drag = true
			v.CanDrag = true
		}
		v.Milestones = append(v.Milestones, pm)
	}
	for _, t := range tasks {
		s, sok := parseISODay(t.StartISO)
		e, eok := parseISODay(t.DueISO)
		if !sok && !eok {
			v.Undated = append(v.Undated, t)
			continue
		}
		if !sok {
			s = e
		}
		if !eok || e.Before(s) {
			e = s
		}
		if e.Before(from) || !s.Before(to) {
			// außerhalb des begrenzten Zeitraums: Zeile ohne Balken
			v.Tasks = append(v.Tasks, t)
			continue
		}
		t.HasBar = true
		t.Left = clamp(timelinePct(s, from, to))
		t.Width = math.Round(math.Max(clamp(timelinePct(e.AddDate(0, 0, 1), from, to))-t.Left, 0.3)*100) / 100
		v.Tasks = append(v.Tasks, t)
	}
	return v
}

// ProjectPlanWeb: GET /projects/{id}/plan – der Reiter „Zeitplan“ (Fragment).
func (h *Handler) ProjectPlanWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.msReadGate(w, r, id) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "project-plan", h.planViewFor(r, id, "", false))
}

// ── Verknüpfte Aufgaben ──────────────────────────────────

// milestoneBriefTasks: Aufgabenliste der Kurzansicht (Linked markiert die verknüpften).
func milestoneBriefTasks(ctx context.Context, q msQuerier, cs constructionSight, projectID, mid, lang string) ([]planTask, error) {
	all, err := projectTasksFor(ctx, q, cs, projectID, lang)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT task_id::text FROM project_milestone_tasks WHERE milestone_id = $1::uuid`, mid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	linked := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		linked[id] = true
	}
	for i := range all {
		all[i].Linked = linked[all[i].ID]
	}
	return all, rows.Err()
}

// MilestoneTasksWeb: POST /projects/{id}/milestones/{mid}/tasks – verknüpfte Aufgaben (task_id,
// mehrfach) und Automatik (auto=1). Recht projects.edit am Projekt. Verknüpfungen zu Aufgaben, die
// die Person nicht sehen darf, bleiben unberührt.
func (h *Handler) MilestoneTasksWeb(w http.ResponseWriter, r *http.Request) {
	id, mid := chi.URLParam(r, "id"), chi.URLParam(r, "mid")
	if !h.msWriteGate(w, r, id) {
		return
	}
	if !h.mayEditMilestones(r, id) {
		h.msReply(w, r, id, msNoEdit, false)
		return
	}
	_ = r.ParseForm()
	auto := r.PostForm.Get("auto") == "1"
	h.msAnswer(w, r, id, h.msSetTasks(r.Context(), h.constructionSight(r), id, mid, r.PostForm["task_id"], &auto, msOpFor(r)), "Gespeichert.")
}

// msSetTasks setzt die verknüpften Aufgaben (von den sichtbaren genau taskIDs) und, wenn genannt, die Automatik.
// Das Recht ist geprüft.
func (h *Handler) msSetTasks(ctx context.Context, cs constructionSight, id, mid string, taskIDs []string, setAuto *bool, op msOp) error {
	if _, err := h.msRead(ctx, id, mid); err != nil {
		return msLoadFail(err)
	}
	if err := msCheckStand(ctx, h.db, mid, op); err != nil {
		return err
	}
	want := map[string]bool{}
	for _, t := range taskIDs {
		if !bareUUIDRe.MatchString(t) {
			return msRefuse(http.StatusBadRequest, "Diese Aufgabe gehört nicht zum Projekt.")
		}
		want[strings.ToLower(t)] = true
	}
	err := h.saveMilestoneTasks(ctx, cs, id, mid, want, setAuto, op)
	var refused *msFail
	switch {
	case err == errMsForeignTask:
		return msRefuse(http.StatusBadRequest, "Diese Aufgabe gehört nicht zum Projekt.")
	case errors.As(err, &refused):
		return err
	case err != nil:
		return msDBFail(id, "aufgaben verknüpfen", err)
	}
	return nil
}

type msError string

func (e msError) Error() string { return string(e) }

const errMsForeignTask = msError("aufgabe nicht im projekt")

// saveMilestoneTasks: eine Transaktion samt Verlauf; auto nil lässt die Automatik, wie sie unter der Sperre
// steht. Sperrreihenfolge wie beim Erledigen einer Aufgabe (erst die Aufgaben, dann der Meilenstein), damit ein
// gleichzeitiges Erledigen die neue Verknüpfung sieht.
func (h *Handler) saveMilestoneTasks(ctx context.Context, cs constructionSight, projectID, mid string, want map[string]bool, auto *bool, op msOp) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	lock, largs := msTaskLock(cs, 1)
	rows, err := tx.Query(ctx, `SELECT t.id::text FROM tasks t WHERE t.project_id = $1::uuid AND `+msCountableTask+lock+` ORDER BY t.id FOR SHARE`,
		append([]any{projectID}, largs...)...)
	if err != nil {
		return err
	}
	visible := map[string]bool{}
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			rows.Close()
			return err
		}
		visible[t] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	ids := make([]string, 0, len(want))
	for t := range want {
		if !visible[t] {
			return errMsForeignTask
		}
		ids = append(ids, t)
	}
	seen := make([]string, 0, len(visible))
	for t := range visible {
		seen = append(seen, t)
	}
	old, err := msLoadLocked(ctx, tx, projectID, mid)
	if errors.Is(err, pgx.ErrNoRows) {
		return msLoadFail(err)
	}
	if err != nil {
		return err
	}
	if err := msCheckStand(ctx, tx, mid, op); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM project_milestone_tasks WHERE milestone_id = $1::uuid
		AND task_id = ANY($2::uuid[]) AND NOT task_id = ANY($3::uuid[])`, mid, seen, ids)
	if err != nil {
		return err
	}
	removed := tag.RowsAffected()
	tag, err = tx.Exec(ctx, `INSERT INTO project_milestone_tasks (milestone_id, task_id)
		SELECT $1::uuid, x FROM unnest($2::uuid[]) x ON CONFLICT DO NOTHING`, mid, ids)
	if err != nil {
		return err
	}
	added := tag.RowsAffected()
	if _, err := tx.Exec(ctx, `UPDATE project_milestones SET auto_from_tasks = COALESCE($2, auto_from_tasks), updated_at = now() WHERE id = $1::uuid`, mid, auto); err != nil {
		return err
	}
	// nur Zahlen: Titel von Aufgaben an Anlagen im Bau dürfen nicht in die Historie
	if added+removed > 0 {
		if err := msHistory(ctx, tx, projectID, mid, fmt.Sprintf("„%s“: verknüpfte Aufgaben geändert (+%d, −%d)", old.Name, added, removed), "tasks", "", "", op.Actor); err != nil {
			return err
		}
	}
	if auto != nil && *auto != old.Auto {
		mode := "von Hand"
		if *auto {
			mode = "automatisch, wenn alle verknüpften Aufgaben erledigt sind"
		}
		if err := msHistory(ctx, tx, projectID, mid, "„"+old.Name+"“: Erreichen ab jetzt "+mode, "auto", "", mode, op.Actor); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
