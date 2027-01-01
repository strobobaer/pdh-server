package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	"pdh/pkg/database"
)

// Meilensteine in Projekten (Paket 1; Migration 347, Tabelle project_milestones).
// Entwurf: docs/superpowers/specs/2026-12-16-projekt-meilensteine-design.md.
//
// Sicht: wer das Projekt sehen darf (canViewRec „project“ – Ansichtsrecht mit Abteilung, Beteiligung,
// Sperre der Anlagen im Bau), sieht dessen Meilensteine; eine Regel für Reiter, Karte und Widget.
// Ändern: projects.edit am Projekt (hasPermRec). Die verantwortliche Person eines Meilensteins darf
// dessen Status und Prognose selbst setzen, aber nichts sonst. Endgültig löschen nur projects.admin,
// sonst „Entfällt“ (Status dropped, bleibt in der Historie sichtbar).
//
// „Verpasst“ wird nie gespeichert: der wirksame Termin (prognostiziert, sonst geplant) liegt vor heute
// und nichts ist erreicht. „In Gefahr“: von Hand gesetzt oder Prognose später als geplant.

const (
	msOpen    = "open"
	msAtRisk  = "at_risk"
	msReached = "reached"
	msMissed  = "missed"
	msDropped = "dropped"

	msDateLayout = "2006-01-02"
)

// msNoEdit: Hinweis ohne Recht (Menüband und Meldungen).
const msNoEdit = "Keine Berechtigung: Meilensteine ändert, wer das Projekt bearbeiten darf."

const msNoDelete = "Endgültig löschen darf nur der Bereichsadministrator. Setze den Meilenstein sonst auf „Entfällt“."

// milestoneState: Anzeigezustand aus Datum und Speicherstatus. Alle Daten als ISO-Text
// („2026-12-31“, leer = nicht gesetzt), today ebenso.
func milestoneState(stored, planned, forecast, reached, today string) string {
	switch {
	case stored == msDropped:
		return msDropped
	case stored == msReached || reached != "":
		return msReached
	}
	eff := forecast
	if eff == "" {
		eff = planned
	}
	switch {
	case eff != "" && eff < today:
		return msMissed
	case stored == msAtRisk, forecast != "" && planned != "" && forecast > planned:
		return msAtRisk
	}
	return msOpen
}

// msDayDiff: Tage von a bis b (ISO-Daten); 0, wenn eines nicht lesbar ist.
func msDayDiff(a, b string) int {
	ta, e1 := time.Parse(msDateLayout, a)
	tb, e2 := time.Parse(msDateLayout, b)
	if e1 != nil || e2 != nil {
		return 0
	}
	return int(tb.Sub(ta).Hours() / 24)
}

// msToday: heutiger Ortstag als ISO-Text.
func msToday() string { return time.Now().In(workLocation).Format(msDateLayout) }

func msStateLabel(state string) (label, class, icon string) {
	switch state {
	case msReached:
		return "Erreicht", "b-green", "ti-circle-check"
	case msMissed:
		return "Verpasst", "b-red", "ti-alert-triangle"
	case msAtRisk:
		return "In Gefahr", "b-amber", "ti-alert-circle"
	case msDropped:
		return "Entfällt", "b-gray", "ti-ban"
	}
	return "Offen", "b-blue", "ti-circle"
}

// milestoneView: ein Meilenstein für Anzeige und Widget.
type milestoneView struct {
	ID, ProjectID, ProjectName     string
	ProjectNumber                  int // für „PR-0001“ vor dem Projektnamen
	Name, Description, Phase       string
	Sort                           int
	PlannedISO, ForecastISO        string
	ReachedISO                     string
	Planned, Forecast, Reached     string // 02.01.2006
	State, StateLabel, StateClass  string
	StateIcon                      string
	Delta                          int // prognostiziert − geplant in Tagen
	DeltaText                      string
	ResponsibleID, ResponsibleName string
	TaskTotal, TaskDone            int
	Auto                           bool
	AutoActive                     bool   // Automatik mit mindestens einer zählenden Aufgabe (auch nicht sichtbaren)
	CanStatus                      bool   // darf die Person Status und Prognose setzen
	BaselineISO, Baseline          string // festgesetzter Termin (Freigabe eines Protokolls)
	BaselineProtocol, ShiftReason  string
	Stored                         string
	EffectiveISO                   string
	First, Last                    bool // Reihenfolge: erster/letzter der Liste (Auf-/Ab-Tasten)
}

func isoToDE(s string) string {
	if t, err := time.Parse(msDateLayout, s); err == nil {
		return t.Format("02.01.2006")
	}
	return s
}

const milestoneSelect = `SELECT m.id::text, m.project_id::text, p.name, m.name, m.description, m.phase, m.sort_order,
	to_char(m.planned_date, 'YYYY-MM-DD'), COALESCE(to_char(m.forecast_date, 'YYYY-MM-DD'), ''),
	COALESCE(to_char(m.reached_date, 'YYYY-MM-DD'), ''), m.status, m.auto_from_tasks,
	COALESCE(m.responsible_id::text, ''), COALESCE(NULLIF(btrim(u.first_name || ' ' || u.last_name), ''), ''),
	m.auto_from_tasks AND EXISTS (SELECT 1 FROM project_milestone_tasks mt JOIN tasks t ON t.id = mt.task_id
		WHERE mt.milestone_id = m.id AND t.project_id = m.project_id AND ` + msCountableTask + `),
		COALESCE(to_char(m.baseline_date, 'YYYY-MM-DD'), ''), m.baseline_protocol, m.shift_reason, p.number
  FROM project_milestones m
  JOIN projects p ON p.id = m.project_id
  LEFT JOIN users u ON u.id = m.responsible_id`

type msScanner interface{ Scan(dest ...any) error }

func scanMilestone(rows msScanner, today string) (milestoneView, error) {
	var m milestoneView
	err := rows.Scan(&m.ID, &m.ProjectID, &m.ProjectName, &m.Name, &m.Description, &m.Phase, &m.Sort,
		&m.PlannedISO, &m.ForecastISO, &m.ReachedISO, &m.Stored, &m.Auto, &m.ResponsibleID, &m.ResponsibleName, &m.AutoActive,
		&m.BaselineISO, &m.BaselineProtocol, &m.ShiftReason, &m.ProjectNumber)
	if err != nil {
		return m, err
	}
	m.fill(today)
	return m, nil
}

func (m *milestoneView) fill(today string) {
	m.State = milestoneState(m.Stored, m.PlannedISO, m.ForecastISO, m.ReachedISO, today)
	m.StateLabel, m.StateClass, m.StateIcon = msStateLabel(m.State)
	m.Planned, m.Forecast, m.Reached = isoToDE(m.PlannedISO), isoToDE(m.ForecastISO), isoToDE(m.ReachedISO)
	m.Baseline = isoToDE(m.BaselineISO)
	m.EffectiveISO = m.ForecastISO
	if m.EffectiveISO == "" {
		m.EffectiveISO = m.PlannedISO
	}
	if m.ForecastISO != "" {
		m.Delta = msDayDiff(m.PlannedISO, m.ForecastISO)
	}
	if m.State == msReached && m.ReachedISO != "" {
		m.Delta = msDayDiff(m.PlannedISO, m.ReachedISO)
	}
}

// msDelta: „+3 Tage“, „−2 Tage“ oder leer.
func msDelta(n int, lang string) string {
	switch {
	case n == 0:
		return ""
	case n == 1 || n == -1:
		sign := "+"
		if n < 0 {
			sign = "−"
		}
		return sign + "1 " + tr(lang, "Tag")
	case n > 0:
		return "+" + itoa(n) + " " + tr(lang, "Tage")
	}
	return "−" + itoa(-n) + " " + tr(lang, "Tage")
}

// milestonesOf: alle Meilensteine eines Projekts in Reihenfolge. Der Aufrufer hat die Sicht auf das
// Projekt schon geprüft. Aufgabenzahlen ohne Aufgaben an für die Person gesperrten Anlagen im Bau.
func (h *Handler) milestonesOf(ctx context.Context, cs constructionSight, projectID string) ([]milestoneView, error) {
	out, err := h.milestonesIn(ctx, cs, []string{projectID})
	for i := range out {
		out[i].First, out[i].Last = i == 0, i == len(out)-1
	}
	return out, err
}

// milestonesIn: die Meilensteine mehrerer Projekte, je Projekt in dessen Reihenfolge. Die Sicht auf die
// Projekte hat der Aufrufer schon geprüft.
func (h *Handler) milestonesIn(ctx context.Context, cs constructionSight, projectIDs []string) ([]milestoneView, error) {
	if h.db == nil || len(projectIDs) == 0 {
		return nil, nil
	}
	return milestonesFrom(ctx, h.db, cs, projectIDs)
}

func milestonesFrom(ctx context.Context, q msQuerier, cs constructionSight, projectIDs []string) ([]milestoneView, error) {
	rows, err := q.Query(ctx, milestoneSelect+` WHERE m.project_id::text = ANY($1) ORDER BY m.project_id, m.sort_order, m.planned_date, m.created_at, m.id`, projectIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	today := msToday()
	var out []milestoneView
	for rows.Next() {
		m, err := scanMilestone(rows, today)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	milestoneTaskStats(ctx, q, cs, out)
	return out, nil
}

// milestoneTaskStats: Zahl der verknüpften und erledigten Aufgaben je Meilenstein (ohne Aufgaben an
// gesperrten Anlagen im Bau); ein Fehler lässt die Zahlen bei 0.
func milestoneTaskStats(ctx context.Context, q msQuerier, cs constructionSight, ms []milestoneView) {
	if len(ms) == 0 {
		return
	}
	ids := make([]string, len(ms))
	idx := make(map[string]int, len(ms))
	for i, m := range ms {
		ids[i], idx[m.ID] = m.ID, i
	}
	lock, largs := projectTaskLock(cs, 1)
	rows, err := q.Query(ctx, `SELECT mt.milestone_id::text, COUNT(*)::int,
		COUNT(*) FILTER (WHERE t.status::text IN ('resolved','closed'))::int
		FROM project_milestone_tasks mt JOIN tasks t ON t.id = mt.task_id
		WHERE mt.milestone_id::text = ANY($1) AND `+msCountableTask+strings.ReplaceAll(lock, "infrastructure_id", "t.infrastructure_id")+` GROUP BY mt.milestone_id`,
		append([]any{ids}, largs...)...)
	if err != nil {
		componentLog("projekte").Error().Err(err).Msg("aufgaben je meilenstein zählen")
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var total, done int
		if rows.Scan(&id, &total, &done) == nil {
			ms[idx[id]].TaskTotal, ms[idx[id]].TaskDone = total, done
		}
	}
}

// ── Rechte ───────────────────────────────────────────────

func (h *Handler) mayEditMilestones(r *http.Request, projectID string) bool {
	return h.hasPermRec(r, "projects.edit", "project", projectID)
}

func (h *Handler) mayAdminMilestones(r *http.Request, projectID string) bool {
	return h.hasPermRec(r, "projects.admin", "project", projectID)
}

// ── Karte „Nächster Meilenstein“ ─────────────────────────

// milestoneSummary: Zähler für Reiter und Karte der Projektübersicht.
type milestoneSummary struct {
	Total, Reached, Missed int
	Next                   *milestoneView
}

func summarizeMilestones(ms []milestoneView) milestoneSummary {
	var s milestoneSummary
	for i := range ms {
		m := &ms[i]
		if m.State == msDropped {
			continue
		}
		s.Total++
		switch m.State {
		case msReached:
			s.Reached++
			continue
		case msMissed:
			s.Missed++
		}
		if s.Next == nil || m.EffectiveISO < s.Next.EffectiveISO {
			s.Next = m
		}
	}
	return s
}

// ── Seite im Projekt ─────────────────────────────────────

type milestoneGroup struct {
	Phase string
	Items []milestoneView
}

// milestonePane: das Fragment des Reiters „Meilensteine“ (Vorlage project-milestones).
type milestonePane struct {
	Lang, ProjectID string
	Groups          []milestoneGroup
	Count           int
	Sum             milestoneSummary
	CanEdit         bool
	CanAdmin        bool
	Users           []UserOption
	Phases          []string
	Msg             string
	MsgOK           bool
	Err             bool
	Today           string
	OpenID          string // diese Zeile bleibt nach dem Speichern aufgeklappt
	NewFrame        bool   // Freigabe für den Infobildschirm und Protokoll: nur im neuen Rahmen
	Board           bool   // für den Infobildschirm freigegeben
	CanProtocol     bool
}

func (p milestonePane) Language() string { return p.Lang }

func (h *Handler) milestonePaneFor(r *http.Request, projectID, msg string, ok bool) milestonePane {
	lang := h.requestLang(r)
	p := milestonePane{Lang: lang, ProjectID: projectID, Msg: msg, MsgOK: ok, Today: msToday()}
	ms, err := h.milestonesOf(r.Context(), h.constructionSight(r), projectID)
	if err != nil {
		componentLog("projekte").Error().Err(err).Str("projekt", projectID).Msg("meilensteine laden")
		p.Err = true
		return p
	}
	p.Sum = summarizeMilestones(ms)
	p.Count = len(ms)
	u := getUser(r)
	edit := h.mayEditMilestones(r, projectID)
	p.CanEdit, p.CanAdmin = edit, h.mayAdminMilestones(r, projectID)
	if p.NewFrame = h.newFrameFor(r); p.NewFrame && h.db != nil {
		if err := h.db.QueryRow(r.Context(), `SELECT milestone_board FROM projects WHERE id = $1::uuid`, projectID).Scan(&p.Board); err != nil {
			componentLog("projekte").Warn().Err(err).Str("projekt", projectID).Msg("freigabe lesen")
		}
		p.CanProtocol = h.hasPermRec(r, permFormsCreate, "project", projectID)
	}
	seen := map[string]int{}
	for _, m := range ms {
		m.DeltaText = msDelta(m.Delta, lang)
		m.CanStatus = edit || (u != nil && m.ResponsibleID != "" && m.ResponsibleID == u.ID)
		gi, found := seen[m.Phase]
		if !found {
			gi = len(p.Groups)
			seen[m.Phase] = gi
			p.Groups = append(p.Groups, milestoneGroup{Phase: m.Phase})
			if m.Phase != "" {
				p.Phases = append(p.Phases, m.Phase)
			}
		}
		p.Groups[gi].Items = append(p.Groups[gi].Items, m)
	}
	if edit {
		p.Users = h.assigneeOptions(r.Context())
	}
	return p
}

// MilestonesPaneWeb: GET /projects/{id}/milestones – der Reiter (Fragment).
func (h *Handler) MilestonesPaneWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.msReadGate(w, r, id) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "project-milestones", h.milestonePaneFor(r, id, "", false))
}

// MilestoneBriefWeb: GET /projects/{id}/milestones/{mid}/brief – Kurzansicht unter der Zeile
// (Beschreibung, Historie).
func (h *Handler) MilestoneBriefWeb(w http.ResponseWriter, r *http.Request) {
	id, mid := chi.URLParam(r, "id"), chi.URLParam(r, "mid")
	if !h.msReadGate(w, r, id) {
		return
	}
	if !bareUUIDRe.MatchString(mid) {
		http.NotFound(w, r)
		return
	}
	var owner string
	if err := h.db.QueryRow(r.Context(), `SELECT project_id::text FROM project_milestones WHERE id = $1::uuid`, mid).Scan(&owner); err != nil || owner != id {
		http.NotFound(w, r)
		return
	}
	lang := h.requestLang(r)
	w.Header().Set("Cache-Control", "no-store")
	brief := msBrief{Lang: lang, ProjectID: id, MID: mid, History: h.queryHistory(r.Context(), "milestone", mid, 12)}
	m, ok := h.msLoad(r.Context(), id, mid)
	if !ok {
		http.NotFound(w, r)
		return
	}
	brief.Auto = m.Auto
	brief.CanEdit = h.mayEditMilestones(r, id) && !h.Mirror().On
	tasks, err := milestoneBriefTasks(r.Context(), h.db, h.constructionSight(r), id, mid, lang)
	if err != nil {
		componentLog("projekte").Error().Err(err).Str("projekt", id).Msg("aufgaben des meilensteins laden")
		brief.TaskErr = true
	}
	brief.Tasks = tasks
	for _, t := range tasks {
		if t.Linked {
			brief.LinkedN++
		}
	}
	// Vorgeschlagen (Entwurf, Frage 3) nur bei offenem Meilenstein ohne jede Verknüpfung, auch ohne
	// verborgene: sonst ginge beim Speichern ein „Erreicht“ von Hand oder bewusster Handbetrieb verloren
	if !brief.Auto && m.State != msReached && m.State != msDropped {
		var links int
		if err := h.db.QueryRow(r.Context(), `SELECT count(*) FROM project_milestone_tasks WHERE milestone_id = $1::uuid`, mid).Scan(&links); err == nil {
			brief.Auto = links == 0
		}
	}
	h.renderFragment(w, "project-milestone-brief", brief)
}

type msBrief struct {
	Lang           string
	ProjectID, MID string
	Tasks          []planTask
	LinkedN        int
	Auto, CanEdit  bool
	TaskErr        bool
	History        []HistoryView
}

func (b msBrief) Language() string { return b.Lang }

// msReadGate: Sicht auf das Projekt (dieselbe Regel wie die Projektseite).
func (h *Handler) msReadGate(w http.ResponseWriter, r *http.Request, projectID string) bool {
	if !bareUUIDRe.MatchString(projectID) || h.db == nil {
		http.NotFound(w, r)
		return false
	}
	if !h.canViewRec(r, "project", projectID) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung"), http.StatusForbidden)
		return false
	}
	return true
}

// ── Schreiben ────────────────────────────────────────────

// msWriteGate: Spiegel/Wartung und Sicht auf das Projekt; true = weiter.
func (h *Handler) msWriteGate(w http.ResponseWriter, r *http.Request, projectID string) bool {
	if h.mirrorGate(w, r) {
		return false
	}
	if h.Mirror().On {
		h.mirrorRefuse(w, r)
		return false
	}
	return h.msReadGate(w, r, projectID)
}

// msReply: die Seite nach einer Änderung (mit Meldung). Mit view=plan antwortet der Zeitplan; die
// jeweils andere Ansicht lädt über das Ereignis aus HX-Trigger nach.
func (h *Handler) msReply(w http.ResponseWriter, r *http.Request, projectID, msg string, ok bool) {
	w.Header().Set("Cache-Control", "no-store")
	plan := r.FormValue("view") == "plan"
	if r.Header.Get("HX-Request") != "true" {
		tab := "milestones"
		if plan {
			tab = "plan"
		}
		http.Redirect(w, r, "/projects/"+projectID+"?tab="+tab, http.StatusSeeOther)
		return
	}
	text := tr(h.requestLang(r), msg)
	if plan {
		if ok {
			w.Header().Set("HX-Trigger", "ms-plan-changed")
		}
		h.renderFragment(w, "project-plan", h.planViewFor(r, projectID, text, ok))
		return
	}
	if ok {
		w.Header().Set("HX-Trigger", "ms-changed")
	}
	pane := h.milestonePaneFor(r, projectID, text, ok)
	if strings.HasSuffix(r.URL.Path, "/tasks") {
		pane.OpenID = chi.URLParam(r, "mid")
	}
	h.renderFragment(w, "project-milestones", pane)
}

// msInput: geprüfte Formularwerte.
type msInput struct {
	Name, Description, Phase string
	Planned, Forecast        string
	Responsible              string
}

func parseMsDate(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", true
	}
	t, err := time.Parse(msDateLayout, s)
	if err != nil || t.Year() < 2000 || t.Year() > 2100 {
		return "", false
	}
	return t.Format(msDateLayout), true
}

func (h *Handler) msParse(r *http.Request) (msInput, string) {
	_ = r.ParseForm()
	in := msInput{Name: r.FormValue("name"), Description: r.FormValue("description"), Phase: r.FormValue("phase"),
		Planned: r.FormValue("planned_date"), Forecast: r.FormValue("forecast_date"), Responsible: r.FormValue("responsible_id")}
	return in, in.check()
}

const msNul = "Der Text enthält ein ungültiges Zeichen (Nullzeichen)."

// hasNul: Nullzeichen kann die Datenbank nicht speichern.
func hasNul(texts ...string) bool {
	return slices.ContainsFunc(texts, func(s string) bool { return strings.ContainsRune(s, 0) })
}

// check vereinheitlicht und prüft die Angaben (Seite und Schnittstelle); liefert die Meldung.
func (in *msInput) check() string {
	in.Name, in.Description, in.Phase = strings.TrimSpace(in.Name), strings.TrimSpace(in.Description), strings.TrimSpace(in.Phase)
	in.Responsible = strings.ToLower(strings.TrimSpace(in.Responsible))
	switch {
	case hasNul(in.Name, in.Description, in.Phase):
		return msNul
	case in.Name == "":
		return "Bitte einen Namen eingeben."
	case len([]rune(in.Name)) > 200:
		return "Der Name ist zu lang (höchstens 200 Zeichen)."
	case len([]rune(in.Description)) > 4000:
		return "Die Beschreibung ist zu lang."
	case len([]rune(in.Phase)) > 80:
		return "Die Phase ist zu lang (höchstens 80 Zeichen)."
	}
	var ok bool
	if in.Planned, ok = parseMsDate(in.Planned); !ok || in.Planned == "" {
		return "Bitte den geplanten Termin als Datum eingeben."
	}
	if in.Forecast, ok = parseMsDate(in.Forecast); !ok {
		return "Der prognostizierte Termin ist kein gültiges Datum."
	}
	if in.Responsible != "" && !bareUUIDRe.MatchString(in.Responsible) {
		return "Diese Person gibt es nicht."
	}
	return ""
}

// msFail: Ablehnung einer Änderung mit Text für die Anzeige; Code nutzt nur die Schnittstelle.
type msFail struct {
	Code int
	Msg  string
}

func (e *msFail) Error() string { return e.Msg }

func msRefuse(code int, msg string) error { return &msFail{Code: code, Msg: msg} }

// msDBFail: Datenbankfehler protokollieren und ohne Datenbanktext melden.
func msDBFail(projectID, what string, err error) error {
	componentLog("projekte").Error().Err(err).Str("projekt", projectID).Msg(what)
	return msRefuse(http.StatusInternalServerError, database.UserError(err).Error())
}

// msOp: wer schreibt, die Antwort auf die Rückfrage „freier Tag“ und der gelesene Stand. Stand leer = nicht
// prüfen (die Seite); die Schnittstelle verlangt ihn.
type msOp struct {
	Actor  string
	Answer duedate.Answer
	Stand  string
}

func msOpFor(r *http.Request) msOp {
	return msOp{Actor: getUser(r).ID, Answer: duedate.AnswerFrom(r, r.FormValue("confirm_due") == "1")}
}

const msStale = "Der Meilenstein wurde inzwischen geändert – bitte neu lesen und die Änderung prüfen."

// msStands: Fingerabdruck je Meilenstein samt verknüpften Aufgaben, ohne Reihenfolge und Erinnerungen. Für eine
// Antwort im selben Schnappschuss wie die Angaben lesen (msAPISnapshot).
func msStands(ctx context.Context, q msQuerier, ids []string) (map[string]string, error) {
	rows, err := q.Query(ctx, `SELECT m.id::text, md5((to_jsonb(m) - ARRAY['sort_order', 'created_at', 'updated_at', 'notified_due_at',
			'notified_missed_at', 'reminder_silent_date', 'request_id', 'request_hash'])::text || COALESCE((SELECT string_agg(mt.task_id::text, ',' ORDER BY mt.task_id)
				FROM project_milestone_tasks mt WHERE mt.milestone_id = m.id), ''))
		FROM project_milestones m WHERE m.id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string, len(ids))
	for rows.Next() {
		var id, stand string
		if err := rows.Scan(&id, &stand); err != nil {
			return nil, err
		}
		out[id] = stand
	}
	return out, rows.Err()
}

// msCheckStand: gilt der mitgegebene Stand noch? Endgültig nur unter der Zeilensperre.
func msCheckStand(ctx context.Context, q msQuerier, mid string, op msOp) error {
	if op.Stand == "" {
		return nil
	}
	stands, err := msStands(ctx, q, []string{mid})
	if err != nil {
		return msRefuse(http.StatusInternalServerError, database.UserError(err).Error())
	}
	if stands[mid] != op.Stand {
		return msRefuse(http.StatusConflict, msStale)
	}
	return nil
}

// msAnswer: Antwort der Seite auf das Ergebnis einer Änderung.
func (h *Handler) msAnswer(w http.ResponseWriter, r *http.Request, projectID string, err error, done string) {
	switch {
	case duedate.WriteFreeDay(w, err):
	case err != nil:
		h.msReply(w, r, projectID, err.Error(), false)
	default:
		h.msReply(w, r, projectID, done, true)
	}
}

const msReasonMax = 500

// msReason: Grund der Verschiebung. Weicht ein festgesetzter Termin ab, ist er Pflicht; zurück auf
// den festgesetzten Termin entfällt er. Ohne Terminänderung bleibt der bisherige (ein neuer
// Wortlaut ersetzt ihn). Zweiter Rückgabewert: Meldung.
func msReason(given string, old milestoneView, planned, forecast string) (string, string) {
	eff := forecast
	if eff == "" {
		eff = planned
	}
	given = strings.TrimSpace(given)
	switch {
	case hasNul(given):
		return "", msNul
	case len([]rune(given)) > msReasonMax:
		return "", "Der Grund ist zu lang (höchstens 500 Zeichen)."
	case old.BaselineISO != "" && eff == old.BaselineISO:
		return "", ""
	case eff == old.EffectiveISO:
		if given != "" {
			return given, ""
		}
		return old.ShiftReason, ""
	case old.BaselineISO != "" && given == "":
		return "", "Der Termin ist festgesetzt. Bitte den Grund der Verschiebung angeben."
	}
	return given, ""
}

// msAskDay: Rückfrage für den wirksamen Termin eines Meilensteins (Prognose, sonst geplant). „Vorschlag
// nehmen“ ändert genau diesen. Ein unveränderter Termin fragt nicht.
func (h *Handler) msAskDay(ctx context.Context, answer duedate.Answer, mid string, in *msInput) (duedate.HandResult, error) {
	field := &in.Planned
	if in.Forecast != "" {
		field = &in.Forecast
	}
	value, res, err := h.askISOFor(ctx, answer, duedate.HandInput{RefType: duedate.Milestone, ID: mid, People: msPeople(in.Responsible)}, *field)
	*field = value
	return res, err
}

func msPeople(responsible string) []string {
	if responsible == "" {
		return []string{}
	}
	return []string{responsible}
}

// msPersonOK: aktive, echte Person (kein Systembenutzer) als Verantwortliche.
func (h *Handler) msPersonOK(ctx context.Context, id string) bool {
	if id == "" {
		return true
	}
	var n int
	err := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM users WHERE id = $1::uuid AND active AND is_system_user = false`, id).Scan(&n)
	return err == nil && n == 1
}

// msHistory schreibt den Verlauf an Meilenstein und Projekt, in der Transaktion der Änderung.
func msHistory(ctx context.Context, q identityExecer, projectID, mid, msg, field, oldV, newV, actor string) error {
	if err := writeHistory(ctx, q, "milestone", mid, "update", field, oldV, newV, msg, actor); err != nil {
		return err
	}
	return writeHistory(ctx, q, "project", projectID, "update", "milestone", oldV, newV, "Meilenstein: "+msg, actor)
}

// MilestoneCreateWeb: POST /projects/{id}/milestones – neuer Meilenstein am Ende der Liste.
func (h *Handler) MilestoneCreateWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.msWriteGate(w, r, id) {
		return
	}
	if !h.mayEditMilestones(r, id) {
		h.msReply(w, r, id, msNoEdit, false)
		return
	}
	in, bad := h.msParse(r)
	if bad != "" {
		h.msReply(w, r, id, bad, false)
		return
	}
	_, _, err := h.msCreate(r.Context(), id, in, msOpFor(r), msRequest{})
	h.msAnswer(w, r, id, err, "Meilenstein angelegt.")
}

// msRequest: Kennung eines Auftrags der Schnittstelle und Fingerabdruck seines Inhalts (Migration 543).
type msRequest struct{ ID, Hash string }

// msRequested: der mit diesem Auftrag schon angelegte Meilenstein ("" = noch keiner). Dieselbe Kennung mit
// anderem Inhalt ist ein Konflikt.
func (h *Handler) msRequested(ctx context.Context, actor string, req msRequest) (string, error) {
	var mid, hash string
	err := h.db.QueryRow(ctx, `SELECT id::text, COALESCE(request_hash, '') FROM project_milestones WHERE created_by = $1::uuid AND request_id = $2`,
		actor, req.ID).Scan(&mid, &hash)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", nil
	case err != nil:
		return "", msRefuse(http.StatusInternalServerError, database.UserError(err).Error())
	case hash != req.Hash:
		return "", msRefuse(http.StatusConflict, "Diese request_id wurde schon für einen anderen Auftrag verwendet.")
	}
	return mid, nil
}

// msCreate legt einen Meilenstein am Ende der Liste an; created = false: derselbe Auftrag war gleichzeitig
// schneller. Recht und Angaben (check) sind geprüft.
func (h *Handler) msCreate(ctx context.Context, id string, in msInput, op msOp, req msRequest) (mid string, created bool, err error) {
	if !h.msPersonOK(ctx, in.Responsible) {
		return "", false, msRefuse(http.StatusBadRequest, "Diese Person kann nicht verantwortlich sein.")
	}
	check, err := h.msAskDay(ctx, op.Answer, "", &in)
	if err != nil {
		return "", false, err
	}
	err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
		INSERT INTO project_milestones (project_id, name, description, phase, sort_order, planned_date, forecast_date, responsible_id, created_by, request_id, request_hash)
		VALUES ($1::uuid, $2, $3, $4,
		        COALESCE((SELECT MAX(sort_order) + 10 FROM project_milestones WHERE project_id = $1::uuid), 10),
		        $5::date, NULLIF($6, '')::date, NULLIF($7, '')::uuid, $8::uuid, NULLIF($9, ''), NULLIF($10, ''))
		ON CONFLICT (created_by, request_id) WHERE request_id IS NOT NULL DO NOTHING
		RETURNING id::text`, id, in.Name, in.Description, in.Phase, in.Planned, in.Forecast, in.Responsible, op.Actor, req.ID, req.Hash).Scan(&mid); err != nil {
			return err
		}
		if check.Confirmed || check.Unchecked {
			if err := rememberDay(ctx, tx, duedate.Milestone, mid, check, op.Actor); err != nil {
				return err
			}
		}
		return msHistory(ctx, tx, id, mid, "Meilenstein „"+in.Name+"“ angelegt (geplant "+isoToDE(in.Planned)+")", "created", "", in.Name, op.Actor)
	})
	if errors.Is(err, pgx.ErrNoRows) && req.ID != "" {
		mid, err = h.msRequested(ctx, op.Actor, req)
		if err == nil && mid == "" { // inzwischen schon wieder gelöscht
			err = msLoadFail(pgx.ErrNoRows)
		}
		return mid, false, err
	}
	if err != nil {
		return "", false, msDBFail(id, "meilenstein anlegen", err)
	}
	return mid, true, nil
}

// msLoad: Meilenstein dieses Projekts (fremde Kennung = nicht gefunden).
func (h *Handler) msLoad(ctx context.Context, projectID, mid string) (milestoneView, bool) {
	m, err := h.msRead(ctx, projectID, mid)
	return m, err == nil
}

// msRead: wie msLoad, mit Fehler – vor einem Schreiben darf ein Lesefehler nicht als „gibt es nicht“ gelten.
func (h *Handler) msRead(ctx context.Context, projectID, mid string) (milestoneView, error) {
	if !bareUUIDRe.MatchString(mid) {
		return milestoneView{}, pgx.ErrNoRows
	}
	return msReadFrom(ctx, h.db, projectID, mid)
}

func msReadFrom(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, projectID, mid string) (milestoneView, error) {
	return scanMilestone(q.QueryRow(ctx, milestoneSelect+` WHERE m.id = $1::uuid AND m.project_id = $2::uuid`, mid, projectID), msToday())
}

// msChanged: die Rückfrage „freier Tag“ lief mit dem ungesperrten Stand before. Weichen Termine oder die
// verantwortliche Person unter der Sperre davon ab, gilt ihre Antwort nicht – dann nicht schreiben.
func msChanged(before, locked milestoneView) bool {
	return before.PlannedISO != locked.PlannedISO || before.ForecastISO != locked.ForecastISO || before.ResponsibleID != locked.ResponsibleID
}

const msConflict = "Der Termin wurde inzwischen geändert – bitte den neuen Stand prüfen."

// msLoadFail: nur eine fehlende Zeile heißt „gibt es nicht mehr“, nicht ein Sperr- oder Datenbankfehler.
func msLoadFail(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return msRefuse(http.StatusNotFound, "Diesen Meilenstein gibt es nicht mehr.")
	}
	return msRefuse(http.StatusInternalServerError, database.UserError(err).Error())
}

// msLoadLocked sperrt den Meilenstein bis zum Ende der Transaktion und liest ihn danach: eine
// gleichzeitige Freigabe (Festsetzen) ist dann entweder sichtbar oder wartet.
func msLoadLocked(ctx context.Context, tx pgx.Tx, projectID, mid string) (milestoneView, error) {
	if !bareUUIDRe.MatchString(mid) {
		return milestoneView{}, pgx.ErrNoRows
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM project_milestones WHERE id = $1::uuid AND project_id = $2::uuid FOR UPDATE`, mid, projectID); err != nil {
		return milestoneView{}, err
	}
	return msReadFrom(ctx, tx, projectID, mid)
}

// MilestoneUpdateWeb: POST /projects/{id}/milestones/{mid} – Stammdaten ändern.
func (h *Handler) MilestoneUpdateWeb(w http.ResponseWriter, r *http.Request) {
	id, mid := chi.URLParam(r, "id"), chi.URLParam(r, "mid")
	if !h.msWriteGate(w, r, id) {
		return
	}
	if !h.mayEditMilestones(r, id) {
		h.msReply(w, r, id, msNoEdit, false)
		return
	}
	in, bad := h.msParse(r)
	err := h.msUpdate(r.Context(), id, mid, func(milestoneView) (msInput, string) { return in, bad }, r.FormValue("reason"), msOpFor(r))
	h.msAnswer(w, r, id, err, "Gespeichert.")
}

// msUpdate ändert die Stammdaten; build liefert aus dem bisherigen Stand die neuen, geprüften Angaben oder eine
// Meldung. Das Recht ist geprüft.
func (h *Handler) msUpdate(ctx context.Context, id, mid string, build func(old milestoneView) (msInput, string), given string, op msOp) error {
	// Prüfungen über den Verbindungspool vor der Zeilensperre
	before, err := h.msRead(ctx, id, mid)
	if err != nil {
		return msLoadFail(err)
	}
	if err := msCheckStand(ctx, h.db, mid, op); err != nil {
		return err
	}
	in, bad := build(before)
	if bad != "" {
		return msRefuse(http.StatusBadRequest, bad)
	}
	if in.Responsible != before.ResponsibleID && !h.msPersonOK(ctx, in.Responsible) {
		return msRefuse(http.StatusBadRequest, "Diese Person kann nicht verantwortlich sein.")
	}
	check, err := h.msAskDay(ctx, op.Answer, mid, &in)
	if err != nil {
		return err
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return msLoadFail(err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	old, err := msLoadLocked(ctx, tx, id, mid)
	if err != nil {
		return msLoadFail(err)
	}
	if err := msCheckStand(ctx, tx, mid, op); err != nil {
		return err
	}
	if msChanged(before, old) {
		return msRefuse(http.StatusConflict, msConflict)
	}
	reason, bad := msReason(given, old, in.Planned, in.Forecast)
	if bad != "" {
		return msRefuse(http.StatusBadRequest, bad)
	}
	_, err = tx.Exec(ctx, `UPDATE project_milestones SET name = $3, description = $4, phase = $5,
			planned_date = $6::date, forecast_date = NULLIF($7, '')::date, responsible_id = NULLIF($8, '')::uuid, shift_reason = $9, updated_at = now()
		WHERE id = $1::uuid AND project_id = $2::uuid`, mid, id, in.Name, in.Description, in.Phase, in.Planned, in.Forecast, in.Responsible, reason)
	if err == nil {
		err = rememberDay(ctx, tx, duedate.Milestone, mid, check, op.Actor)
	}
	note := func(changed bool, msg, field, oldV, newV string) {
		if changed && err == nil {
			err = msHistory(ctx, tx, id, mid, msg, field, oldV, newV, op.Actor)
		}
	}
	note(in.Name != old.Name, "Name „"+old.Name+"“ → „"+in.Name+"“", "name", old.Name, in.Name)
	note(in.Planned != old.PlannedISO, "„"+in.Name+"“: geplant "+isoToDE(old.PlannedISO)+" → "+isoToDE(in.Planned), "planned", old.PlannedISO, in.Planned)
	note(in.Forecast != old.ForecastISO, msForecastText(in.Name, old.ForecastISO, in.Forecast), "forecast", old.ForecastISO, in.Forecast)
	note(reason != "" && reason != old.ShiftReason, "„"+in.Name+"“: Grund der Verschiebung: "+reason, "shift_reason", old.ShiftReason, reason)
	note(in.Responsible != old.ResponsibleID, "„"+in.Name+"“: Verantwortliche Person geändert", "responsible", old.ResponsibleID, in.Responsible)
	note(in.Phase != old.Phase || in.Description != old.Description, "„"+in.Name+"“: Phase oder Beschreibung geändert", "details", old.Phase, in.Phase)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		return msDBFail(id, "meilenstein ändern", err)
	}
	return nil
}

func msForecastText(name, oldISO, newISO string) string {
	return "„" + name + "“: Prognose " + dashIfEmpty(isoToDE(oldISO)) + " → " + dashIfEmpty(isoToDE(newISO))
}

// MilestoneStatusWeb: POST /projects/{id}/milestones/{mid}/status – act = reach | reopen | risk | open |
// drop | restore; dazu optional forecast_date (Prognose). Mit projects.edit alles, die verantwortliche
// Person des Meilensteins alles außer „Entfällt“.
func (h *Handler) MilestoneStatusWeb(w http.ResponseWriter, r *http.Request) {
	id, mid := chi.URLParam(r, "id"), chi.URLParam(r, "mid")
	if !h.msWriteGate(w, r, id) {
		return
	}
	_ = r.ParseForm()
	err := h.msSetStatus(r.Context(), id, mid, msStatusInput{Act: r.FormValue("act"), SetsForecast: r.Form.Has("forecast_date"),
		Forecast: r.FormValue("forecast_date"), ReachedOn: r.FormValue("reached_date"), Reason: r.FormValue("reason")}, h.mayEditMilestones(r, id), msOpFor(r))
	h.msAnswer(w, r, id, err, "Gespeichert.")
}

// msStatusInput: Statuswechsel (Act wie bei MilestoneStatusWeb).
type msStatusInput struct {
	Act          string
	SetsForecast bool // Forecast gilt; sonst bleibt die Prognose
	Forecast     string
	ReachedOn    string // leer = heute
	Reason       string
}

// msSetStatus setzt Status oder Prognose. edit: darf die Person das Projekt bearbeiten (vor der Zeilensperre
// geprüft)? Sonst gilt nur, was der verantwortlichen Person erlaubt ist.
func (h *Handler) msSetStatus(ctx context.Context, id, mid string, in msStatusInput, edit bool, op msOp) error {
	act := in.Act
	// freier Tag bei einer neu eingetragenen Prognose: Rückfrage, ebenfalls vor der Zeilensperre und
	// erst für jemanden, der die Prognose auch setzen darf
	var check duedate.HandResult
	asked := "" // der Tag, nach dem gefragt wurde
	var pre milestoneView
	setsForecast := false // nur dann zählt der Stand vor der Sperre
	if act != "reach" && act != "drop" && in.SetsForecast {
		setsForecast = true
		day, valid := parseMsDate(in.Forecast)
		var err error
		pre, err = h.msRead(ctx, id, mid)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return msLoadFail(err)
		}
		found := err == nil
		if found { // ein überholter Stand wird abgelehnt, bevor nach dem freien Tag gefragt wird
			if err := msCheckStand(ctx, h.db, mid, op); err != nil {
				return err
			}
		}
		may := edit || (pre.ResponsibleID != "" && pre.ResponsibleID == op.Actor && pre.Stored != msDropped && act != "restore")
		refused := act == "forecast" && (pre.State == msReached || pre.State == msDropped)
		if valid && found && may && !refused && day != "" && day != pre.ForecastISO {
			if _, check, err = h.askISOFor(ctx, op.Answer, duedate.HandInput{RefType: duedate.Milestone, ID: mid, People: msPeople(pre.ResponsibleID)}, day); err != nil {
				return err
			}
			asked = day
		}
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return msLoadFail(err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	m, err := msLoadLocked(ctx, tx, id, mid)
	if err != nil {
		return msLoadFail(err)
	}
	if err := msCheckStand(ctx, tx, mid, op); err != nil {
		return err
	}
	responsible := m.ResponsibleID != "" && m.ResponsibleID == op.Actor
	if !edit && !responsible {
		return msRefuse(http.StatusForbidden, msNoEdit)
	}
	if m.Stored == msDropped && !edit { // ein entfallener Meilenstein bleibt Sache der Projektbearbeitung
		return msRefuse(http.StatusForbidden, "„Entfällt“ setzt, wer das Projekt bearbeiten darf.")
	}
	if (act == "drop" || act == "restore") && !edit {
		return msRefuse(http.StatusForbidden, "„Entfällt“ setzt, wer das Projekt bearbeiten darf.")
	}
	forecast := m.ForecastISO // ohne Feld „forecast_date“ bleibt die Prognose
	if in.SetsForecast {
		var ok bool
		if forecast, ok = parseMsDate(in.Forecast); !ok {
			return msRefuse(http.StatusBadRequest, "Der prognostizierte Termin ist kein gültiges Datum.")
		}
	}
	reachedOn, ok := parseMsDate(in.ReachedOn)
	if !ok {
		return msRefuse(http.StatusBadRequest, "Das Erreichtdatum ist kein gültiges Datum.")
	}
	// Automatik: „erreicht“ setzt und nimmt allein die Datenbank (Migration 355)
	if m.AutoActive && (act == "reach" || act == "reopen" || (m.State == msReached && (act == "risk" || act == "open"))) {
		return msRefuse(http.StatusConflict, "Dieser Meilenstein wird automatisch erreicht, wenn alle verknüpften Aufgaben erledigt sind. Stelle ihn sonst bei den verknüpften Aufgaben auf Handbetrieb um.")
	}
	if act == "forecast" && (m.State == msReached || m.State == msDropped) {
		return msRefuse(http.StatusConflict, "Die Prognose lässt sich nur bei einem offenen Meilenstein ändern.")
	}
	today := msToday()
	if reachedOn == "" {
		reachedOn = today
	}
	var status, msg string
	reached := "" // neues Erreichtdatum ("" = leeren)
	switch act {
	case "reach":
		if reachedOn > today {
			return msRefuse(http.StatusBadRequest, "Erreicht kann nur ein Termin bis heute sein.")
		}
		status, reached, msg = msReached, reachedOn, "erreicht am "+isoToDE(reachedOn)
	case "reopen", "restore":
		status, msg = msOpen, "wieder geöffnet"
	case "risk":
		status, msg = msAtRisk, "in Gefahr"
	case "open":
		status, msg = msOpen, "offen"
	case "drop":
		status, msg = msDropped, "entfällt"
	case "forecast":
		status = m.Stored
	default:
		return msRefuse(http.StatusBadRequest, "Unbekannte Aktion.")
	}
	if act == "reach" || act == "drop" {
		forecast = m.ForecastISO
	}
	// auch Status und Erreichtdatum: davon hing ab, ob überhaupt gefragt wurde
	if setsForecast && (msChanged(pre, m) || pre.Stored != m.Stored || pre.ReachedISO != m.ReachedISO) {
		return msRefuse(http.StatusConflict, msConflict)
	}
	if asked != "" && forecast == asked {
		forecast = check.Day.Format(msDateLayout)
	}
	reason := m.ShiftReason
	if act != "reach" && act != "drop" {
		var bad string
		if reason, bad = msReason(in.Reason, m, m.PlannedISO, forecast); bad != "" {
			return msRefuse(http.StatusBadRequest, bad)
		}
	}
	if act == "forecast" || act == "risk" || act == "open" {
		// nur solange offen und ohne Erreichtdatum: ein gleichzeitig von der Datenbank gesetztes
		// „erreicht“ (Migration 355) darf nicht überschrieben werden. „forecast“ lässt den Status stehen.
		newStatus := status
		if act == "forecast" {
			newStatus = ""
		}
		tag, err := tx.Exec(ctx, `UPDATE project_milestones SET status = COALESCE(NULLIF($3, ''), status),
				forecast_date = NULLIF($4, '')::date, shift_reason = $5, updated_at = now()
			WHERE id = $1::uuid AND project_id = $2::uuid AND reached_date IS NULL AND status NOT IN ('reached', 'dropped')`, mid, id, newStatus, forecast, reason)
		if err != nil {
			return msDBFail(id, "meilenstein status", err)
		}
		if tag.RowsAffected() == 0 {
			refused := "Das geht nur bei einem offenen Meilenstein."
			if act == "forecast" {
				refused = "Die Prognose lässt sich nur bei einem offenen Meilenstein ändern."
			}
			return msRefuse(http.StatusConflict, refused)
		}
	} else if _, err := tx.Exec(ctx, `UPDATE project_milestones SET status = $3, reached_date = NULLIF($4, '')::date,
			forecast_date = NULLIF($5, '')::date, shift_reason = $6, updated_at = now()
		WHERE id = $1::uuid AND project_id = $2::uuid`, mid, id, status, reached, forecast, reason); err != nil {
		return msDBFail(id, "meilenstein status", err)
	}
	if err := rememberDay(ctx, tx, duedate.Milestone, mid, check, op.Actor); err != nil {
		return msDBFail(id, "meilenstein: freien tag merken", err)
	}
	var herr error
	note := func(changed bool, msg, field, oldV, newV string) {
		if changed && herr == nil {
			herr = msHistory(ctx, tx, id, mid, msg, field, oldV, newV, op.Actor)
		}
	}
	note(act != "forecast", "„"+m.Name+"“: "+msg, "status", m.Stored, status)
	note(forecast != m.ForecastISO, msForecastText(m.Name, m.ForecastISO, forecast), "forecast", m.ForecastISO, forecast)
	note(reason != "" && reason != m.ShiftReason, "„"+m.Name+"“: Grund der Verschiebung: "+reason, "shift_reason", m.ShiftReason, reason)
	if herr != nil {
		return msDBFail(id, "meilenstein: verlauf", herr)
	}
	if err := tx.Commit(ctx); err != nil {
		return msLoadFail(err)
	}
	return nil
}

// MilestoneMoveWeb: POST /projects/{id}/milestones/{mid}/move – dir = up | down (Reihenfolge tauschen).
func (h *Handler) MilestoneMoveWeb(w http.ResponseWriter, r *http.Request) {
	id, mid := chi.URLParam(r, "id"), chi.URLParam(r, "mid")
	if !h.msWriteGate(w, r, id) {
		return
	}
	if !h.mayEditMilestones(r, id) {
		h.msReply(w, r, id, msNoEdit, false)
		return
	}
	if _, found := h.msLoad(r.Context(), id, mid); !found {
		h.msReply(w, r, id, "Diesen Meilenstein gibt es nicht mehr.", false)
		return
	}
	_ = r.ParseForm()
	up := r.FormValue("dir") == "up"
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		h.msReply(w, r, id, database.UserError(err).Error(), false)
		return
	}
	defer tx.Rollback(r.Context())
	// Reihenfolge eindeutig machen (10, 20, 30 …), dann mit dem Nachbarn tauschen
	if _, err := tx.Exec(r.Context(), `SELECT 1 FROM projects WHERE id = $1::uuid FOR UPDATE`, id); err != nil {
		h.msReply(w, r, id, database.UserError(err).Error(), false)
		return
	}
	if _, err := tx.Exec(r.Context(), `
		WITH n AS (SELECT id, row_number() OVER (ORDER BY sort_order, planned_date, created_at, id) * 10 AS rn
		             FROM project_milestones WHERE project_id = $1::uuid)
		UPDATE project_milestones m SET sort_order = n.rn FROM n WHERE m.id = n.id`, id); err != nil {
		h.msReply(w, r, id, database.UserError(err).Error(), false)
		return
	}
	cmp, ord := ">", "ASC"
	if up {
		cmp, ord = "<", "DESC"
	}
	var other string
	var otherSort, mySort int
	if err := tx.QueryRow(r.Context(), `SELECT sort_order FROM project_milestones WHERE id = $1::uuid`, mid).Scan(&mySort); err != nil {
		h.msReply(w, r, id, database.UserError(err).Error(), false)
		return
	}
	err = tx.QueryRow(r.Context(), `SELECT id::text, sort_order FROM project_milestones
		WHERE project_id = $1::uuid AND sort_order `+cmp+` $2 ORDER BY sort_order `+ord+` LIMIT 1`, id, mySort).Scan(&other, &otherSort)
	if err == nil {
		if _, err = tx.Exec(r.Context(), `UPDATE project_milestones SET sort_order = CASE WHEN id = $1::uuid THEN $3::int ELSE $4::int END
			WHERE id IN ($1::uuid, $2::uuid)`, mid, other, otherSort, mySort); err != nil {
			h.msReply(w, r, id, database.UserError(err).Error(), false)
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.msReply(w, r, id, database.UserError(err).Error(), false)
		return
	}
	h.msReply(w, r, id, "", true)
}

// MilestoneDeleteWeb: POST /projects/{id}/milestones/{mid}/delete – endgültig nur projects.admin.
func (h *Handler) MilestoneDeleteWeb(w http.ResponseWriter, r *http.Request) {
	id, mid := chi.URLParam(r, "id"), chi.URLParam(r, "mid")
	if !h.msWriteGate(w, r, id) {
		return
	}
	if !h.mayAdminMilestones(r, id) {
		h.msReply(w, r, id, msNoDelete, false)
		return
	}
	h.msAnswer(w, r, id, h.msDelete(r.Context(), id, mid, msOpFor(r)), "Meilenstein gelöscht.")
}

// msDelete löscht endgültig samt Verlauf; am Projekt bleibt die Zeile „gelöscht“. Das Recht ist geprüft.
func (h *Handler) msDelete(ctx context.Context, id, mid string, op msOp) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return msLoadFail(err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	m, err := msLoadLocked(ctx, tx, id, mid)
	if err != nil {
		return msLoadFail(err)
	}
	if err := msCheckStand(ctx, tx, mid, op); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM project_milestones WHERE id = $1::uuid AND project_id = $2::uuid`, mid, id)
	if err == nil {
		_, err = tx.Exec(ctx, `DELETE FROM record_history WHERE ref_type = 'milestone' AND ref_id = $1`, mid)
	}
	if err == nil {
		err = writeHistory(ctx, tx, "project", id, "update", "milestone", m.Name, "", "Meilenstein „"+m.Name+"“ gelöscht", op.Actor)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		return msDBFail(id, "meilenstein löschen", err)
	}
	return nil
}
