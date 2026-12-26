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
	// Eine Abfrage für Freigabe, Sicht und Inhalt: eine gleichzeitig zurückgenommene Freigabe
	// oder ein umgehängtes Projekt fällt nicht zwischen Prüfung und Laden.
	rows, err := h.db.Query(ctx, `SELECT p.name, m.id IS NOT NULL, COALESCE(m.name, ''), COALESCE(m.status, ''),
			COALESCE(to_char(m.planned_date, 'YYYY-MM-DD'), ''), COALESCE(to_char(m.forecast_date, 'YYYY-MM-DD'), ''),
			COALESCE(to_char(m.reached_date, 'YYYY-MM-DD'), '')
		FROM projects p LEFT JOIN project_milestones m ON m.project_id = p.id AND m.status <> 'dropped'
		WHERE p.id = $1::uuid AND p.milestone_board
		  AND (EXISTS (SELECT 1 FROM infrastructure_department x WHERE x.infrastructure_id = p.infrastructure_id AND x.department_id = ANY($2::uuid[]))
		       OR ($3::boolean AND NOT EXISTS (SELECT 1 FROM infrastructure_department x WHERE x.infrastructure_id = p.infrastructure_id)))`+lock+`
		ORDER BY m.sort_order, m.planned_date, m.id`,
		append([]any{s.ProjectID, depts, sc.NoDept}, largs...)...)
	if err != nil {
		return nil, err
	}
	out := &msSlideData{Items: []msSlideItem{}}
	var project, name, status, planned, forecast, reached string
	var has, found bool
	var open, done []msSlideItem
	today := msToday()
	if _, err := pgx.ForEachRow(rows, []any{&project, &has, &name, &status, &planned, &forecast, &reached}, func() error {
		found, out.Project = true, project
		if !has {
			return nil
		}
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
	if !found {
		return nil, nil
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
	old                                                    *time.Time // bisheriger Merker
}

// remindMilestones: X Tage vor dem wirksamen Termin (projects.milestone_lead_days) einmal an die
// verantwortliche Person; nach Ablauf an sie und die Projektleitung, dann wöchentlich. Nur an
// Personen, die das Projekt sehen dürfen (vor dem Vormerken und nochmals vor dem Versand geprüft).
// Vor dem Senden wird die Erinnerung beansprucht (nur bei unverändertem Stand), damit kein zweiter
// Lauf dasselbe schickt. Scheitert die Direktnachricht an eine Person, wird sie für diese nach
// msRetryAfter nachgereicht (Migration 509); die E-Mail geht schon beim ersten Versuch an alle.
// Was beim Einspielen der Erinnerungen schon überfällig war, bleibt still, bis sein Termin
// verschoben wird (Migration 507).
func (h *Handler) remindMilestones(ctx context.Context, now time.Time) {
	local := now.In(workLocation)
	if h.db == nil || local.Hour() < msRemindFrom {
		return
	}
	today := local.Format(msDateLayout)
	const eff, open = msRemindEff, msRemindOpen
	h.retryMilestoneReminders(ctx, now, today)
	collect := func(missed bool, sql string, args ...any) []msReminder {
		rows, err := h.db.Query(ctx, sql, args...)
		if err != nil {
			componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerungen laden")
			return nil
		}
		var out []msReminder
		x := msReminder{missed: missed}
		if _, err := pgx.ForEachRow(rows, []any{&x.id, &x.project, &x.projectName, &x.name, &x.responsible, &x.lead, &x.due, &x.old}, func() error {
			out = append(out, x)
			return nil
		}); err != nil {
			componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerungen lesen")
		}
		return out
	}
	sel := func(column string) string {
		return `SELECT m.id::text, p.id::text, p.name, m.name, COALESCE(m.responsible_id::text, ''),
			COALESCE(p.responsible_to::text, ''), to_char(` + eff + `, 'YYYY-MM-DD'), m.` + column + `
		FROM project_milestones m JOIN projects p ON p.id = m.project_id WHERE ` + open
	}
	list := collect(false, sel("notified_due_at")+` AND m.responsible_id IS NOT NULL AND p.milestone_lead_days > 0
		AND `+eff+` >= $1::date AND `+eff+` <= $1::date + p.milestone_lead_days
		AND (m.notified_due_at IS NULL OR m.notified_due_at::date < `+eff+` - p.milestone_lead_days)`, today)
	list = append(list, collect(true, sel("notified_missed_at")+` AND `+eff+` < $1::date
		AND m.reminder_silent_date IS DISTINCT FROM `+eff+` -- beim Einspielen schon überfällig
		AND (m.notified_missed_at IS NULL OR m.notified_missed_at::date <= `+eff+` OR m.notified_missed_at <= $2)`,
		today, now.Add(-msMissedRepeat))...)
	for _, x := range list {
		column := "notified_due_at"
		if x.missed {
			column = "notified_missed_at"
		}
		if to, err := h.msRecipients(ctx, x.id, x.missed); err != nil || len(to) == 0 {
			continue // niemand darf es sehen: nicht vormerken
		}
		// Ab dem Vormerken zählt der Stand auch bei einem Abbruch: Merker und Nachreichen ohne ctx.
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		h.sendMilestoneReminder(ctx, bg, now, x, column, open, eff)
		cancel()
	}
}

const (
	msRemindEff  = `COALESCE(m.forecast_date, m.planned_date)`
	msRemindOpen = `m.reached_date IS NULL AND m.status NOT IN ('reached', 'dropped') AND m.archived_at IS NULL
		AND p.status::text NOT IN ('completed', 'paused')`
	msRetryAfter = 15 * time.Minute
)

// msRecipients: wer die Erinnerung jetzt bekommen darf – die verantwortliche Person, nach Ablauf
// auch die Projektleitung, jeweils mit Sicht auf das Projekt.
func (h *Handler) msRecipients(ctx context.Context, mid string, missed bool) ([]string, error) {
	var project, responsible, lead string
	err := h.db.QueryRow(ctx, `SELECT p.id::text, COALESCE(m.responsible_id::text, ''), COALESCE(p.responsible_to::text, '')
		FROM project_milestones m JOIN projects p ON p.id = m.project_id WHERE m.id = $1::uuid`, mid).Scan(&project, &responsible, &lead)
	if err != nil {
		componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerung: empfänger")
		return nil, err
	}
	to := []string{responsible}
	if missed {
		to = append(to, lead)
	}
	return slices.DeleteFunc(uniqueStrings(to), func(uid string) bool {
		if uid == "" {
			return true
		}
		r, ok := h.userRequest(ctx, uid)
		return !ok || !h.canViewRec(r, "project", project)
	}), nil
}

func msReminderText(name, projectName, project, due string, missed bool) string {
	head := "Meilenstein „" + name + "“ ist am " + isoToDE(due) + " fällig"
	if missed {
		head = "Meilenstein „" + name + "“ ist überfällig (Termin " + isoToDE(due) + ")"
	}
	return head + " – Projekt „" + projectName + "“: /projects/" + project + "?tab=milestones"
}

func (h *Handler) sendMilestoneReminder(ctx, bg context.Context, now time.Time, x msReminder, column, open, eff string) {
	// beanspruchen: nur, wenn Merker, Termin und Person unverändert sind und er noch offen ist
	var claimed string
	err := h.db.QueryRow(bg, `UPDATE project_milestones m SET `+column+` = $2 FROM projects p
		WHERE m.id = $1::uuid AND p.id = m.project_id AND `+open+`
		  AND m.`+column+` IS NOT DISTINCT FROM $3 AND COALESCE(m.responsible_id::text, '') = $4 AND `+eff+` = $5::date
		RETURNING m.id::text`, x.id, now, x.old, x.responsible, x.due).Scan(&claimed)
	if errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if err != nil {
		componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerung vormerken")
		return
	}
	unclaim := func() {
		if _, err := h.db.Exec(bg, `UPDATE project_milestones SET `+column+` = $3 WHERE id = $1::uuid AND `+column+` = $2`, x.id, now, x.old); err != nil {
			componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerung zurücknehmen")
		}
	}
	// unmittelbar vor dem Versand erneut: Leitung und Sicht können sich geändert haben
	to, err := h.msRecipients(ctx, x.id, x.missed)
	if err != nil || len(to) == 0 {
		unclaim()
		return
	}
	if _, err := h.db.Exec(bg, `DELETE FROM milestone_reminder_retry WHERE milestone_id = $1::uuid AND missed = $2`, x.id, x.missed); err != nil {
		componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerung: altes nachreichen verwerfen")
	}
	body := msReminderText(x.name, x.projectName, x.project, x.due, x.missed)
	sent, lost := 0, false
	for _, uid := range to {
		if h.systemChat(ctx, []string{uid}, body) > 0 {
			sent++
			continue
		}
		if _, err := h.db.Exec(bg, `INSERT INTO milestone_reminder_retry (milestone_id, user_id, missed, due, created_at, not_before)
			VALUES ($1::uuid, $2::uuid, $3, $4::date, $5, $6)
			ON CONFLICT (milestone_id, user_id, missed) DO UPDATE SET due = EXCLUDED.due, created_at = EXCLUDED.created_at, not_before = EXCLUDED.not_before`,
			x.id, uid, x.missed, x.due, now, now.Add(msRetryAfter)); err != nil {
			componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerung zum nachreichen merken")
			lost = true
		}
	}
	if lost && sent == 0 {
		unclaim() // nichts angekommen und nicht gemerkt: der nächste Lauf versucht alles erneut
		return
	}
	h.mailSystemNotify(bg, to, body)
}

// retryMilestoneReminders reicht gescheiterte Direktnachrichten nach. Erledigtes, Verschobenes, ein
// verstrichener Vorwarntermin und Personen ohne Zuständigkeit oder Sicht fallen weg.
func (h *Handler) retryMilestoneReminders(ctx context.Context, now time.Time, today string) {
	if _, err := h.db.Exec(ctx, `DELETE FROM milestone_reminder_retry WHERE created_at < $1`, now.Add(-msMissedRepeat)); err != nil {
		componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerungen aufräumen")
		return
	}
	// beanspruchen: ein zweiter Lauf bekommt dieselben Zeilen nicht
	rows, err := h.db.Query(ctx, `UPDATE milestone_reminder_retry SET not_before = $2 WHERE not_before <= $1
		RETURNING milestone_id::text, user_id::text, missed, to_char(due, 'YYYY-MM-DD')`, now, now.Add(msRetryAfter))
	if err != nil {
		componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerungen nachreichen")
		return
	}
	type retry struct {
		mid, uid, due string
		missed        bool
	}
	var list []retry
	var x retry
	if _, err := pgx.ForEachRow(rows, []any{&x.mid, &x.uid, &x.missed, &x.due}, func() error {
		list = append(list, x)
		return nil
	}); err != nil {
		componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerungen nachreichen")
		return
	}
	for _, x := range list {
		var name, project, projectName string
		err := h.db.QueryRow(ctx, `SELECT m.name, p.id::text, p.name FROM project_milestones m JOIN projects p ON p.id = m.project_id
			WHERE m.id = $1::uuid AND `+msRemindOpen+` AND `+msRemindEff+` = $2::date AND ($3 OR `+msRemindEff+` >= $4::date)`,
			x.mid, x.due, x.missed, today).Scan(&name, &project, &projectName)
		if err == nil {
			to, rerr := h.msRecipients(ctx, x.mid, x.missed)
			if rerr != nil {
				continue
			}
			if slices.Contains(to, x.uid) && h.systemChat(ctx, []string{x.uid}, msReminderText(name, projectName, project, x.due, x.missed)) == 0 {
				continue // später noch einmal
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerung nachreichen")
			continue
		}
		if _, err := h.db.Exec(context.WithoutCancel(ctx), `DELETE FROM milestone_reminder_retry
			WHERE milestone_id = $1::uuid AND user_id = $2::uuid AND missed = $3`, x.mid, x.uid, x.missed); err != nil {
			componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerung nachgereicht, merker nicht entfernt")
		}
	}
}
