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
		out = append(out, listItem{Icon: "ti-diamond", Title: m.Name, Sub: joinSub(vorgNr("project", m.ProjectNumber), m.ProjectName, tr(lang, m.StateLabel)),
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
// Personen, die das Projekt sehen dürfen. Ein Postausgang (Tabelle milestone_reminder_retry): Merker
// und je eine Zeile pro Empfänger entstehen in derselben Transaktion, gesendet wird allein in
// sendMilestoneReminders. Was beim Einspielen der Erinnerungen schon überfällig war, bleibt still,
// bis sein Termin verschoben wird (Migration 507).
func (h *Handler) remindMilestones(ctx context.Context, now time.Time) {
	local := now.In(workLocation)
	if h.db == nil || local.Hour() < msRemindFrom || h.protoPaused() {
		return
	}
	today := local.Format(msDateLayout)
	const eff, open = msRemindEff, msRemindOpen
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
		if !h.msMaySee(ctx, x.responsible, x.project) && !(x.missed && h.msMaySee(ctx, x.lead, x.project)) {
			continue // niemand darf es sehen: nicht vormerken
		}
		if err := h.claimMilestoneReminder(ctx, now, x, column); err != nil {
			componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerung vormerken")
		}
	}
	h.sendMilestoneReminders(ctx, now)
}

const (
	msRemindEff  = `COALESCE(m.forecast_date, m.planned_date)`
	msRemindOpen = `m.reached_date IS NULL AND m.status NOT IN ('reached', 'dropped') AND m.archived_at IS NULL
		AND p.status::text NOT IN ('completed', 'paused')`
	msRetryAfter  = 15 * time.Minute
	msMaxAttempts = 96 // bei dauerndem Fehler rund ein Tag
)

// msMaySee: darf die Person das Projekt jetzt sehen? Ein Datenbankfehler heißt hier ebenfalls nein.
func (h *Handler) msMaySee(ctx context.Context, uid, project string) bool {
	r, ok := h.userRequest(ctx, uid)
	return ok && h.canViewRec(r, "project", project)
}

func msReminderText(name, projectName, project, due string, missed bool) string {
	head := "Meilenstein „" + name + "“ ist am " + isoToDE(due) + " fällig"
	if missed {
		head = "Meilenstein „" + name + "“ ist überfällig (Termin " + isoToDE(due) + ")"
	}
	return head + " – Projekt „" + projectName + "“: /projects/" + project + "?tab=milestones"
}

// claimMilestoneReminder setzt den Merker (nur bei unverändertem Stand, damit kein zweiter Lauf
// dasselbe schickt) und legt in derselben Transaktion je Empfänger eine Zeile in den Postausgang.
func (h *Handler) claimMilestoneReminder(ctx context.Context, now time.Time, x msReminder, column string) error {
	return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE project_milestones m SET `+column+` = $2 FROM projects p
			WHERE m.id = $1::uuid AND p.id = m.project_id AND `+msRemindOpen+`
			  AND m.`+column+` IS NOT DISTINCT FROM $3 AND COALESCE(m.responsible_id::text, '') = $4 AND `+msRemindEff+` = $5::date`,
			x.id, now, x.old, x.responsible, x.due)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM milestone_reminder_retry WHERE milestone_id = $1::uuid AND missed = $2`, x.id, x.missed); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO milestone_reminder_retry (milestone_id, user_id, missed, due, created_at, not_before)
			SELECT $1::uuid, r.uid, $2, $3::date, $4, $4 FROM (
				SELECT m.responsible_id FROM project_milestones m WHERE m.id = $1::uuid
				UNION
				SELECT p.responsible_to FROM project_milestones m JOIN projects p ON p.id = m.project_id WHERE m.id = $1::uuid AND $2
			) r(uid) WHERE r.uid IS NOT NULL`, x.id, x.missed, x.due, now)
		return err
	})
}

// msSendTimeout: Zeitgrenze je Versand (Mail und Chat), weit unter dem Anspruch auf die Zeile (msRetryAfter).
var msSendTimeout = 2 * time.Minute

type msOutbox struct {
	mid, uid, due, claim string
	missed, mailDone     bool
}

// sendMilestoneReminders ist der einzige Sendeweg: Zeile für Zeile beanspruchen (eigene Kennung,
// nächster Versuch nach msRetryAfter) und zustellen. Zugestellt wird mindestens einmal: Stürzt der
// Prozess nach dem Senden ab oder scheitert das Löschen, folgt die Nachricht noch einmal, höchstens
// msMaxAttempts-mal.
func (h *Handler) sendMilestoneReminders(ctx context.Context, now time.Time) {
	if _, err := h.db.Exec(ctx, `DELETE FROM milestone_reminder_retry WHERE created_at < $1 OR (attempts >= $2 AND not_before <= $3)`,
		now.Add(-msMissedRepeat), msMaxAttempts, now); err != nil {
		componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerungen aufräumen")
		return
	}
	for ctx.Err() == nil && !h.protoPaused() { // Wartungssperre gilt vor jedem einzelnen Versand
		var x msOutbox
		err := h.db.QueryRow(ctx, `WITH c AS MATERIALIZED (
				SELECT milestone_id, user_id, missed FROM milestone_reminder_retry WHERE not_before <= $1 AND attempts < $3
				ORDER BY not_before, created_at FOR UPDATE SKIP LOCKED LIMIT 1)
			UPDATE milestone_reminder_retry t SET claim = pdh_uuid_v7(), attempts = t.attempts + 1, not_before = $2 FROM c
			WHERE t.milestone_id = c.milestone_id AND t.user_id = c.user_id AND t.missed = c.missed
			RETURNING t.milestone_id::text, t.user_id::text, t.missed, to_char(t.due, 'YYYY-MM-DD'), t.mail_done, t.claim::text`,
			now, now.Add(msRetryAfter), msMaxAttempts).Scan(&x.mid, &x.uid, &x.missed, &x.due, &x.mailDone, &x.claim)
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerung beanspruchen")
			}
			return
		}
		h.deliverMilestoneReminder(ctx, now, x)
	}
}

// msOutboxWrite ändert die beanspruchte Zeile, auch wenn der Lauf gerade abgebrochen wird. Die
// Kennung schützt eine inzwischen neu angelegte oder neu beanspruchte Zeile.
func (h *Handler) msOutboxWrite(ctx context.Context, x msOutbox, sql string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if _, err := h.db.Exec(ctx, sql+` WHERE milestone_id = $1::uuid AND user_id = $2::uuid AND missed = $3 AND claim = $4::uuid`,
		x.mid, x.uid, x.missed, x.claim); err != nil {
		componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerung abschließen")
	}
}

// deliverMilestoneReminder prüft Stand, Rolle und Sicht unmittelbar vor der Zustellung an diese eine
// Person. Überholtes wird gelöscht; alles, was auch ein Datenbankfehler sein kann, bleibt für später.
func (h *Handler) deliverMilestoneReminder(ctx context.Context, now time.Time, x msOutbox) {
	const done = `DELETE FROM milestone_reminder_retry`
	var name, project, projectName string
	var role bool
	err := h.db.QueryRow(ctx, `SELECT m.name, p.id::text, p.name,
			COALESCE(m.responsible_id = $5::uuid, FALSE) OR ($3 AND COALESCE(p.responsible_to = $5::uuid, FALSE))
		FROM project_milestones m JOIN projects p ON p.id = m.project_id
		WHERE m.id = $1::uuid AND `+msRemindOpen+` AND `+msRemindEff+` = $2::date
		  AND ($3 OR (`+msRemindEff+` >= $4::date AND p.milestone_lead_days > 0))`,
		x.mid, x.due, x.missed, now.In(workLocation).Format(msDateLayout), x.uid).Scan(&name, &project, &projectName, &role)
	switch {
	case errors.Is(err, pgx.ErrNoRows): // erledigt, verschoben, Termin der Vorwarnung vorbei, Vorlauf 0
		h.msOutboxWrite(ctx, x, done)
		return
	case err != nil:
		componentLog("projekte").Warn().Err(err).Msg("meilenstein-erinnerung prüfen")
		return
	case !role:
		h.msOutboxWrite(ctx, x, done)
		return
	}
	if !h.msMaySee(ctx, x.uid, project) {
		return
	}
	body := msReminderText(name, projectName, project, x.due, x.missed)
	if !x.mailDone { // einmal je Zeile, auch wenn die Direktnachricht scheitert
		mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), msSendTimeout)
		h.mailSystemNotify(mctx, []string{x.uid}, body)
		cancel()
		h.msOutboxWrite(ctx, x, `UPDATE milestone_reminder_retry SET mail_done = TRUE`)
		if !h.msMaySee(ctx, x.uid, project) { // der E-Mail-Aufruf kann gedauert haben
			return
		}
	}
	cctx, cancel := context.WithTimeout(ctx, msSendTimeout)
	defer cancel()
	if h.systemChat(cctx, []string{x.uid}, body) > 0 {
		h.msOutboxWrite(ctx, x, done)
	}
}
