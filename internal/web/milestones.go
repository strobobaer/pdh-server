package web

import (
	"context"
	"errors"
	"net/http"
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
		COALESCE(to_char(m.baseline_date, 'YYYY-MM-DD'), ''), m.baseline_protocol, m.shift_reason
  FROM project_milestones m
  JOIN projects p ON p.id = m.project_id
  LEFT JOIN users u ON u.id = m.responsible_id`

type msScanner interface{ Scan(dest ...any) error }

func scanMilestone(rows msScanner, today string) (milestoneView, error) {
	var m milestoneView
	err := rows.Scan(&m.ID, &m.ProjectID, &m.ProjectName, &m.Name, &m.Description, &m.Phase, &m.Sort,
		&m.PlannedISO, &m.ForecastISO, &m.ReachedISO, &m.Stored, &m.Auto, &m.ResponsibleID, &m.ResponsibleName, &m.AutoActive,
		&m.BaselineISO, &m.BaselineProtocol, &m.ShiftReason)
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
	rows, err := h.db.Query(ctx, milestoneSelect+` WHERE m.project_id::text = ANY($1) ORDER BY m.project_id, m.sort_order, m.planned_date, m.created_at, m.id`, projectIDs)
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
	h.milestoneTaskStats(ctx, cs, out)
	return out, nil
}

// milestoneTaskStats: Zahl der verknüpften und erledigten Aufgaben je Meilenstein (ohne Aufgaben an
// gesperrten Anlagen im Bau); ein Fehler lässt die Zahlen bei 0.
func (h *Handler) milestoneTaskStats(ctx context.Context, cs constructionSight, ms []milestoneView) {
	if h.db == nil || len(ms) == 0 {
		return
	}
	ids := make([]string, len(ms))
	idx := make(map[string]int, len(ms))
	for i, m := range ms {
		ids[i], idx[m.ID] = m.ID, i
	}
	lock, largs := projectTaskLock(cs, 1)
	rows, err := h.db.Query(ctx, `SELECT mt.milestone_id::text, COUNT(*)::int,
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
	tasks, err := h.milestoneBriefTasks(r, id, mid, lang)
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
	in := msInput{
		Name:        strings.TrimSpace(r.FormValue("name")),
		Description: strings.TrimSpace(r.FormValue("description")),
		Phase:       strings.TrimSpace(r.FormValue("phase")),
		Responsible: strings.TrimSpace(r.FormValue("responsible_id")),
	}
	switch {
	case in.Name == "":
		return in, "Bitte einen Namen eingeben."
	case len([]rune(in.Name)) > 200:
		return in, "Der Name ist zu lang (höchstens 200 Zeichen)."
	case len([]rune(in.Description)) > 4000:
		return in, "Die Beschreibung ist zu lang."
	case len([]rune(in.Phase)) > 80:
		return in, "Die Phase ist zu lang (höchstens 80 Zeichen)."
	}
	var ok bool
	if in.Planned, ok = parseMsDate(r.FormValue("planned_date")); !ok || in.Planned == "" {
		return in, "Bitte den geplanten Termin als Datum eingeben."
	}
	if in.Forecast, ok = parseMsDate(r.FormValue("forecast_date")); !ok {
		return in, "Der prognostizierte Termin ist kein gültiges Datum."
	}
	if in.Responsible != "" && !bareUUIDRe.MatchString(in.Responsible) {
		return in, "Diese Person gibt es nicht."
	}
	return in, ""
}

const msReasonMax = 500

// msReason: Grund der Verschiebung. Weicht ein festgesetzter Termin ab, ist er Pflicht; zurück auf
// den festgesetzten Termin entfällt er. Ohne Terminänderung bleibt der bisherige (ein neuer
// Wortlaut ersetzt ihn). Zweiter Rückgabewert: Meldung.
func msReason(r *http.Request, old milestoneView, planned, forecast string) (string, string) {
	eff := forecast
	if eff == "" {
		eff = planned
	}
	given := strings.TrimSpace(r.FormValue("reason"))
	switch {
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
func (h *Handler) msAskDay(w http.ResponseWriter, r *http.Request, mid string, in *msInput) (duedate.HandResult, bool) {
	field := &in.Planned
	if in.Forecast != "" {
		field = &in.Forecast
	}
	people := []string{}
	if in.Responsible != "" {
		people = []string{in.Responsible}
	}
	value, res, ok := h.askISO(w, r, duedate.HandInput{RefType: duedate.Milestone, ID: mid, People: people}, *field)
	*field = value
	return res, ok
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

func (h *Handler) msHistory(ctx context.Context, projectID, mid, msg, field, oldV, newV, actor string) {
	h.addHistory(ctx, "milestone", mid, "update", field, oldV, newV, msg, actor)
	h.addHistory(ctx, "project", projectID, "update", "milestone", oldV, newV, "Meilenstein: "+msg, actor)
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
	if !h.msPersonOK(r.Context(), in.Responsible) {
		h.msReply(w, r, id, "Diese Person kann nicht verantwortlich sein.", false)
		return
	}
	actor := getUser(r).ID
	check, ok := h.msAskDay(w, r, "", &in)
	if !ok {
		return
	}
	var mid string
	err := h.db.QueryRow(r.Context(), `
		INSERT INTO project_milestones (project_id, name, description, phase, sort_order, planned_date, forecast_date, responsible_id, created_by)
		VALUES ($1::uuid, $2, $3, $4,
		        COALESCE((SELECT MAX(sort_order) + 10 FROM project_milestones WHERE project_id = $1::uuid), 10),
		        $5::date, NULLIF($6, '')::date, NULLIF($7, '')::uuid, $8::uuid)
		RETURNING id::text`, id, in.Name, in.Description, in.Phase, in.Planned, in.Forecast, in.Responsible, actor).Scan(&mid)
	if err != nil {
		componentLog("projekte").Error().Err(err).Str("projekt", id).Msg("meilenstein anlegen")
		h.msReply(w, r, id, database.UserError(err).Error(), false)
		return
	}
	if check.Confirmed || check.Unchecked {
		if err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
			return rememberDay(r.Context(), tx, duedate.Milestone, mid, check, actor)
		}); err != nil {
			componentLog("projekte").Error().Err(err).Str("projekt", id).Msg("meilenstein: freien tag merken")
		}
	}
	h.msHistory(r.Context(), id, mid, "Meilenstein „"+in.Name+"“ angelegt (geplant "+isoToDE(in.Planned)+")", "created", "", in.Name, actor)
	h.msReply(w, r, id, "Meilenstein angelegt.", true)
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
	return scanMilestone(h.db.QueryRow(ctx, milestoneSelect+` WHERE m.id = $1::uuid AND m.project_id = $2::uuid`, mid, projectID), msToday())
}

// msChanged: die Rückfrage „freier Tag“ lief mit dem ungesperrten Stand before. Weichen Termine oder die
// verantwortliche Person unter der Sperre davon ab, gilt ihre Antwort nicht – dann nicht schreiben.
func msChanged(before, locked milestoneView) bool {
	return before.PlannedISO != locked.PlannedISO || before.ForecastISO != locked.ForecastISO || before.ResponsibleID != locked.ResponsibleID
}

const msConflict = "Der Termin wurde inzwischen geändert – bitte den neuen Stand prüfen."

// msLoadFail: nur eine fehlende Zeile heißt „gibt es nicht mehr“, nicht ein Sperr- oder Datenbankfehler.
func msLoadFail(err error) string {
	if errors.Is(err, pgx.ErrNoRows) {
		return "Diesen Meilenstein gibt es nicht mehr."
	}
	return database.UserError(err).Error()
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
	m, err := scanMilestone(tx.QueryRow(ctx, milestoneSelect+` WHERE m.id = $1::uuid AND m.project_id = $2::uuid`, mid, projectID), msToday())
	return m, err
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
	// Prüfungen über den Verbindungspool vor der Zeilensperre
	in, bad := h.msParse(r)
	personOK := bad != "" || h.msPersonOK(r.Context(), in.Responsible)
	var check duedate.HandResult
	var before milestoneView
	if bad == "" {
		var err error
		before, err = h.msRead(r.Context(), id, mid)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			h.msReply(w, r, id, msLoadFail(err), false)
			return
		}
		if err == nil {
			var ok bool
			if check, ok = h.msAskDay(w, r, mid, &in); !ok {
				return
			}
		}
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		h.msReply(w, r, id, database.UserError(err).Error(), false)
		return
	}
	defer tx.Rollback(context.WithoutCancel(r.Context()))
	old, err := msLoadLocked(r.Context(), tx, id, mid)
	if err != nil {
		h.msReply(w, r, id, msLoadFail(err), false)
		return
	}
	if bad != "" {
		h.msReply(w, r, id, bad, false)
		return
	}
	if msChanged(before, old) {
		h.msReply(w, r, id, msConflict, false)
		return
	}
	if in.Responsible != old.ResponsibleID && !personOK {
		h.msReply(w, r, id, "Diese Person kann nicht verantwortlich sein.", false)
		return
	}
	reason, bad := msReason(r, old, in.Planned, in.Forecast)
	if bad != "" {
		h.msReply(w, r, id, bad, false)
		return
	}
	actor := getUser(r).ID
	_, err = tx.Exec(r.Context(), `UPDATE project_milestones SET name = $3, description = $4, phase = $5,
			planned_date = $6::date, forecast_date = NULLIF($7, '')::date, responsible_id = NULLIF($8, '')::uuid, shift_reason = $9, updated_at = now()
		WHERE id = $1::uuid AND project_id = $2::uuid`, mid, id, in.Name, in.Description, in.Phase, in.Planned, in.Forecast, in.Responsible, reason)
	if err == nil {
		err = rememberDay(r.Context(), tx, duedate.Milestone, mid, check, actor)
	}
	if err != nil {
		componentLog("projekte").Error().Err(err).Str("projekt", id).Msg("meilenstein ändern")
		h.msReply(w, r, id, database.UserError(err).Error(), false)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.msReply(w, r, id, database.UserError(err).Error(), false)
		return
	}
	if in.Name != old.Name {
		h.msHistory(r.Context(), id, mid, "Name „"+old.Name+"“ → „"+in.Name+"“", "name", old.Name, in.Name, actor)
	}
	if in.Planned != old.PlannedISO {
		h.msHistory(r.Context(), id, mid, "„"+in.Name+"“: geplant "+isoToDE(old.PlannedISO)+" → "+isoToDE(in.Planned), "planned", old.PlannedISO, in.Planned, actor)
	}
	if in.Forecast != old.ForecastISO {
		h.msHistory(r.Context(), id, mid, "„"+in.Name+"“: Prognose "+dashIfEmpty(isoToDE(old.ForecastISO))+" → "+dashIfEmpty(isoToDE(in.Forecast)), "forecast", old.ForecastISO, in.Forecast, actor)
	}
	if reason != "" && reason != old.ShiftReason {
		h.msHistory(r.Context(), id, mid, "„"+in.Name+"“: Grund der Verschiebung: "+reason, "shift_reason", old.ShiftReason, reason, actor)
	}
	if in.Responsible != old.ResponsibleID {
		h.msHistory(r.Context(), id, mid, "„"+in.Name+"“: Verantwortliche Person geändert", "responsible", old.ResponsibleID, in.Responsible, actor)
	}
	if in.Phase != old.Phase || in.Description != old.Description {
		h.msHistory(r.Context(), id, mid, "„"+in.Name+"“: Phase oder Beschreibung geändert", "details", old.Phase, in.Phase, actor)
	}
	h.msReply(w, r, id, "Gespeichert.", true)
}

// MilestoneStatusWeb: POST /projects/{id}/milestones/{mid}/status – act = reach | reopen | risk | open |
// drop | restore; dazu optional forecast_date (Prognose). Mit projects.edit alles, die verantwortliche
// Person des Meilensteins alles außer „Entfällt“.
func (h *Handler) MilestoneStatusWeb(w http.ResponseWriter, r *http.Request) {
	id, mid := chi.URLParam(r, "id"), chi.URLParam(r, "mid")
	if !h.msWriteGate(w, r, id) {
		return
	}
	u := getUser(r)
	edit := h.mayEditMilestones(r, id) // über den Verbindungspool, deshalb vor der Zeilensperre
	// freier Tag bei einer neu eingetragenen Prognose: Rückfrage, ebenfalls vor der Zeilensperre und
	// erst für jemanden, der die Prognose auch setzen darf
	_ = r.ParseForm()
	var check duedate.HandResult
	asked := "" // der Tag, nach dem gefragt wurde
	var pre milestoneView
	setsForecast := false // nur dann zählt der Stand vor der Sperre
	if act := r.FormValue("act"); act != "reach" && act != "drop" && r.Form.Has("forecast_date") {
		setsForecast = true
		day, valid := parseMsDate(r.FormValue("forecast_date"))
		var err error
		pre, err = h.msRead(r.Context(), id, mid)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			h.msReply(w, r, id, msLoadFail(err), false)
			return
		}
		found := err == nil
		may := edit || (u != nil && pre.ResponsibleID != "" && pre.ResponsibleID == u.ID && pre.Stored != msDropped && act != "restore")
		refused := act == "forecast" && (pre.State == msReached || pre.State == msDropped)
		if valid && found && may && !refused && day != "" && day != pre.ForecastISO {
			people := []string{}
			if pre.ResponsibleID != "" {
				people = []string{pre.ResponsibleID}
			}
			var ok bool
			if _, check, ok = h.askISO(w, r, duedate.HandInput{RefType: duedate.Milestone, ID: mid, People: people}, day); !ok {
				return
			}
			asked = day
		}
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		h.msReply(w, r, id, database.UserError(err).Error(), false)
		return
	}
	defer tx.Rollback(context.WithoutCancel(r.Context()))
	m, err := msLoadLocked(r.Context(), tx, id, mid)
	if err != nil {
		h.msReply(w, r, id, msLoadFail(err), false)
		return
	}
	responsible := u != nil && m.ResponsibleID != "" && m.ResponsibleID == u.ID
	if !edit && !responsible {
		h.msReply(w, r, id, msNoEdit, false)
		return
	}
	act := r.FormValue("act")
	if m.Stored == msDropped && !edit { // ein entfallener Meilenstein bleibt Sache der Projektbearbeitung
		h.msReply(w, r, id, "„Entfällt“ setzt, wer das Projekt bearbeiten darf.", false)
		return
	}
	if (act == "drop" || act == "restore") && !edit {
		h.msReply(w, r, id, "„Entfällt“ setzt, wer das Projekt bearbeiten darf.", false)
		return
	}
	forecast := m.ForecastISO // ohne Feld „forecast_date“ bleibt die Prognose
	if r.Form.Has("forecast_date") {
		var ok bool
		if forecast, ok = parseMsDate(r.FormValue("forecast_date")); !ok {
			h.msReply(w, r, id, "Der prognostizierte Termin ist kein gültiges Datum.", false)
			return
		}
	}
	reachedOn, ok := parseMsDate(r.FormValue("reached_date"))
	if !ok {
		h.msReply(w, r, id, "Das Erreichtdatum ist kein gültiges Datum.", false)
		return
	}
	// Automatik: „erreicht“ setzt und nimmt allein die Datenbank (Migration 355)
	if m.AutoActive && (act == "reach" || act == "reopen" || (m.State == msReached && (act == "risk" || act == "open"))) {
		h.msReply(w, r, id, "Dieser Meilenstein wird automatisch erreicht, wenn alle verknüpften Aufgaben erledigt sind. Stelle ihn sonst bei den verknüpften Aufgaben auf Handbetrieb um.", false)
		return
	}
	if act == "forecast" && (m.State == msReached || m.State == msDropped) {
		h.msReply(w, r, id, "Die Prognose lässt sich nur bei einem offenen Meilenstein ändern.", false)
		return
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
			h.msReply(w, r, id, "Erreicht kann nur ein Termin bis heute sein.", false)
			return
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
		h.msReply(w, r, id, "Unbekannte Aktion.", false)
		return
	}
	if act == "reach" || act == "drop" {
		forecast = m.ForecastISO
	}
	// auch Status und Erreichtdatum: davon hing ab, ob überhaupt gefragt wurde
	if setsForecast && (msChanged(pre, m) || pre.Stored != m.Stored || pre.ReachedISO != m.ReachedISO) {
		h.msReply(w, r, id, msConflict, false)
		return
	}
	if asked != "" && forecast == asked {
		forecast = check.Day.Format(msDateLayout)
	}
	reason := m.ShiftReason
	if act != "reach" && act != "drop" {
		var bad string
		if reason, bad = msReason(r, m, m.PlannedISO, forecast); bad != "" {
			h.msReply(w, r, id, bad, false)
			return
		}
	}
	if act == "forecast" || act == "risk" || act == "open" {
		// nur solange offen und ohne Erreichtdatum: ein gleichzeitig von der Datenbank gesetztes
		// „erreicht“ (Migration 355) darf nicht überschrieben werden. „forecast“ lässt den Status stehen.
		newStatus := status
		if act == "forecast" {
			newStatus = ""
		}
		tag, err := tx.Exec(r.Context(), `UPDATE project_milestones SET status = COALESCE(NULLIF($3, ''), status),
				forecast_date = NULLIF($4, '')::date, shift_reason = $5, updated_at = now()
			WHERE id = $1::uuid AND project_id = $2::uuid AND reached_date IS NULL AND status NOT IN ('reached', 'dropped')`, mid, id, newStatus, forecast, reason)
		if err != nil {
			componentLog("projekte").Error().Err(err).Str("projekt", id).Msg("meilenstein status")
			h.msReply(w, r, id, database.UserError(err).Error(), false)
			return
		}
		if tag.RowsAffected() == 0 {
			refused := "Das geht nur bei einem offenen Meilenstein."
			if act == "forecast" {
				refused = "Die Prognose lässt sich nur bei einem offenen Meilenstein ändern."
			}
			h.msReply(w, r, id, refused, false)
			return
		}
	} else if _, err := tx.Exec(r.Context(), `UPDATE project_milestones SET status = $3, reached_date = NULLIF($4, '')::date,
			forecast_date = NULLIF($5, '')::date, shift_reason = $6, updated_at = now()
		WHERE id = $1::uuid AND project_id = $2::uuid`, mid, id, status, reached, forecast, reason); err != nil {
		componentLog("projekte").Error().Err(err).Str("projekt", id).Msg("meilenstein status")
		h.msReply(w, r, id, database.UserError(err).Error(), false)
		return
	}
	if err := rememberDay(r.Context(), tx, duedate.Milestone, mid, check, u.ID); err != nil {
		componentLog("projekte").Error().Err(err).Str("projekt", id).Msg("meilenstein: freien tag merken")
		h.msReply(w, r, id, database.UserError(err).Error(), false)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.msReply(w, r, id, database.UserError(err).Error(), false)
		return
	}
	switch {
	case act != "forecast":
		h.msHistory(r.Context(), id, mid, "„"+m.Name+"“: "+msg, "status", m.Stored, status, u.ID)
	case forecast != m.ForecastISO:
		h.msHistory(r.Context(), id, mid, "„"+m.Name+"“: Prognose "+dashIfEmpty(isoToDE(m.ForecastISO))+" → "+dashIfEmpty(isoToDE(forecast)), "forecast", m.ForecastISO, forecast, u.ID)
	}
	if reason != "" && reason != m.ShiftReason {
		h.msHistory(r.Context(), id, mid, "„"+m.Name+"“: Grund der Verschiebung: "+reason, "shift_reason", m.ShiftReason, reason, u.ID)
	}
	h.msReply(w, r, id, "Gespeichert.", true)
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
		if _, err = tx.Exec(r.Context(), `UPDATE project_milestones SET sort_order = CASE WHEN id = $1::uuid THEN $3 ELSE $4 END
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
		h.msReply(w, r, id, "Endgültig löschen darf nur der Bereichsadministrator. Setze den Meilenstein sonst auf „Entfällt“.", false)
		return
	}
	m, found := h.msLoad(r.Context(), id, mid)
	if !found {
		h.msReply(w, r, id, "Diesen Meilenstein gibt es nicht mehr.", false)
		return
	}
	if _, err := h.db.Exec(r.Context(), `DELETE FROM project_milestones WHERE id = $1::uuid AND project_id = $2::uuid`, mid, id); err != nil {
		componentLog("projekte").Error().Err(err).Str("projekt", id).Msg("meilenstein löschen")
		h.msReply(w, r, id, database.UserError(err).Error(), false)
		return
	}
	_, _ = h.db.Exec(r.Context(), `DELETE FROM record_history WHERE ref_type = 'milestone' AND ref_id = $1`, mid)
	h.addHistory(r.Context(), "project", id, "update", "milestone", m.Name, "", "Meilenstein „"+m.Name+"“ gelöscht", getUser(r).ID)
	h.msReply(w, r, id, "Meilenstein gelöscht.", true)
}
