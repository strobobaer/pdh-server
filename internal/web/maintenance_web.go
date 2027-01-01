package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"

	"pdh/internal/core/assignees"
	"pdh/internal/core/duedate"
	"pdh/internal/core/readings"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/maintenance"
	"pdh/pkg/database"
)

// Wartung (v2): Seiten der Weboberflaeche.
//
//   /maintenance?view=due|year|plans|done|checklists  Anstehend, Jahresplan, Plaene, Erledigt, Checklisten
//   /maintenance/plans/new, /maintenance/plans/{id}   Plan-Editor (speichert ueber /api/v1/maintenance/plans)
//   /maintenance/tasks/{id}                           Auftrag: „Wartung durchfuehren“ oeffnet den Abschluss-Assistenten
//
// Durchgefuehrt wird immer ueber den Abschluss-Assistenten (completion.go):
// Checkliste (Schritt fuer Schritt, Foto je Punkt) → Material → Zeit → wer war
// dabei → Kommentar → Fertig – gleich in App, Handy und Leitstand.

func (h *Handler) maintenanceRoutes(r chi.Router) {
	r.Get("/maintenance", h.MaintenancePage)
	r.Get("/maintenance/plans/new", h.MaintenancePlanPage)
	r.Get("/maintenance/plans/{id}", h.MaintenancePlanPage)
	r.Post("/maintenance/plans/{id}/duplicate-web", h.MaintenancePlanDuplicateWeb)
	r.Post("/maintenance/generate", h.MaintenanceGenerate)
	r.Post("/maintenance/plans/{id}/yearplan", h.MaintenanceYearPlanWeb)
	r.Post("/maintenance/yearplan", h.MaintenanceYearPlanAllWeb)
	r.Post("/maintenance/rules", h.MaintenanceRulesWeb)
	r.Post("/maintenance/production-default", h.MaintenanceProductionDefaultWeb)
	r.Post("/maintenance/visits/{id}/move", h.MaintenanceVisitMoveWeb)
	r.Post("/maintenance/visits/{id}/staff", h.MaintenanceVisitStaffWeb)
	r.Post("/maintenance/visits/{id}/reset", h.MaintenanceVisitResetWeb)
	r.Get("/maintenance/tasks/{id}", h.seenOnOpen("maintenance_task", h.MaintenanceTaskDetail))
	h.printRoute(r, "/maintenance/tasks/{id}/protokoll", h.MaintenanceProtocolPDF)
	r.Post("/maintenance/tasks/{id}/start-web", h.MaintenanceTaskStartWeb)
	r.Post("/maintenance/tasks/{id}/edit-web", h.MaintenanceTaskEditWeb)
	r.Post("/maintenance/tasks/{id}/delete-web", h.MaintenanceTaskDeleteWeb)
}

// ── Bezeichnungen ────────────────────────────────────────────

var maintTypeShort = map[maintenance.PlanType]string{"preventive": "Vorbeugend", "inspection": "Inspektion", "calibration": "Kalibrierung", "cleaning": "Reinigung"}

func maintenanceTypeLabel(t maintenance.PlanType) string {
	if l, ok := maintTypeShort[t]; ok {
		return l
	}
	return string(t)
}

// intervalLabel: „wöchentlich“, „alle 2 Wochen“ …; rhythm=true: „bei jedem Termin“ fuer always.
func intervalLabel(unit string, count int) string {
	if unit == maintenance.RhythmAlways {
		return "bei jedem Termin"
	}
	one := map[string]string{"day": "täglich", "week": "wöchentlich", "month": "monatlich", "year": "jährlich"}
	many := map[string]string{"day": "Tage", "week": "Wochen", "month": "Monate", "year": "Jahre"}
	if count <= 1 {
		return one[unit]
	}
	if unit == "month" && count == 3 {
		return "vierteljährlich"
	}
	if unit == "month" && count == 6 {
		return "halbjährlich"
	}
	if unit == "week" && count == 2 {
		return "14-tägig"
	}
	return fmt.Sprintf("alle %d %s", count, many[unit])
}

func deDate(t time.Time) string { return t.Local().Format("02.01.2006") }

// ── Uebersicht ───────────────────────────────────────────────

type maintPlanRow struct {
	Plan          *maintenance.MaintenancePlan
	IntervalLabel string
	ModeLabel     string
	NextDue       string
	Overdue       bool
	Checklists    string
	// Rundgang: Stationen in Reihenfolge und Stand des offenen Auftrags
	Stations      []string
	Filled, Total int
	Percent       int
	OpenStatus    string
	Pause         *maintPauseBox // offener Rundgang unterbrochen (nur neuer Rahmen)
}

type yearMark struct {
	Kind   string // done | skipped | open | overdue | planned | dropped
	Date   string
	TaskID string
	Note   string // z. B. „weicht vom Plan ab“
}

type yearRow struct {
	PlanID, Name, InfraName, IntervalLabel string
	Months                                 [12][]yearMark
}

type doneRow struct {
	Task                 *maintenance.MaintenanceTask
	Completed, Duration  string
	Points, OutOfRange   int
	Unchecked            int
	ProtocolURL, Skipped string
	Executors            string
	Photos               int
	Archived             bool // archiviert (Schild „archiviert“, nur lesen)
}

// maintArchive: Filter und Seite des Archivs (Reiter „Archiv“).
type maintArchive struct {
	Q, Infra, Plan, From, To, Status string
	Deviations                       bool
	Total, Page, Pages               int
	PrevURL, NextURL                 string
	PlanOptions                      []UserOption
	Filtered                         bool
}

const maintArchivePageSize = 50

type MaintenancePageData struct {
	BaseData
	View         string // area (Dashboard · Auftraege · Board · Regeln) | year | plans | rounds | archive | checklists
	Area         workArea
	InfraOptions []UserOption
	Plans        []maintPlanRow
	ShowInactive bool
	Year         int
	PrevYear     int
	NextYear     int
	Months       []string
	YearRows     []yearRow
	Done         []doneRow
	Archive      maintArchive
	// Wartungsregeln (Reiter „Regeln“) und Jahresplan-Knopf (Reiter „Pläne“)
	LeadWorkdays  int
	Prod          []string // Vorgabe der Produktionszeit: Beginn, Ende, Pause von, Pause bis
	CanMaintRules bool
	ArchiveDays   int // Tage bis zum automatischen Archivieren (0 = nie)
	CanYearPlan   bool
}

func (h *Handler) MaintenancePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	view := q.Get("view")
	if view == "done" {
		view = "archive" // fruehere Adresse des Reiters „Erledigt“ (Chip „Erledigt“, workRoute)
	}
	switch view {
	case "year", "plans", "rounds", "archive", "checklists":
	default:
		view = "area"
	}
	data := MaintenancePageData{
		BaseData: h.baseData(r, "maintenance", "Wartung", "Anstehend"),
		View:     view,
		Months:   []string{"Jan", "Feb", "Mär", "Apr", "Mai", "Jun", "Jul", "Aug", "Sep", "Okt", "Nov", "Dez"},
	}
	// Arbeitsbereich wie der KVP (work_board.go); Plaene & Co. sind weitere Reiter
	tab := ""
	if view != "area" && view != "archive" {
		tab = "extra" // nur Zaehler fuer die Reiter
	}
	data.Area = h.buildWorkAreaFrame(r, workKinds["maintenance"], tab, data.BaseData.NewFrame)
	if view == "area" && data.Area.Tab == "items" && workClosedChip(data.Area.Chip) {
		view, data.View = "archive", "archive" // Chips „Erledigt“ und „Archiv“ = Archiv mit Checklisten
	}
	if view == "archive" {
		data.Area.Tab = "items"
		if !workClosedChip(data.Area.Chip) {
			data.Area.Chip = "archive"
		}
		if len(data.Area.Chips) == 0 {
			h.workCountClosed(r, &data.Area)
			data.Area.buildChips(h.workOpenCards(r, workKinds["maintenance"]))
		}
	}
	data.Area.Extra = workExtraLinks("maintenance")
	if tab == "extra" {
		data.Area.ExtraActive = view
	}
	if view == "area" && data.BaseData.NewFrame && workExportWanted(r, &data.Area) { // Liste als CSV (Menüband „Liste“, nur neuer Rahmen)
		writeWorkCSV(w, data.Area.Kind, data.Area.Items)
		return
	}
	if view == "area" && data.Area.Tab == "rules" {
		data.LeadWorkdays = h.maint.Repo().DefaultLead(ctx)
		data.Prod = h.productionDefault(ctx).fields()
		data.CanMaintRules = h.canMaintRules(r)
		data.ArchiveDays = h.archiveDays(ctx, "maintenance_task")
	}
	data.CanYearPlan = h.hasPerm(r, "maintenance.edit")
	repo := h.maint.Repo()
	taskScope := h.scopeAllowedIDs(r, "maintenance_task")
	planScope := h.scopeAllowedIDs(r, "maintenance_plan")
	switch view {
	case "year":
		data.Year = time.Now().Year()
		if y, err := time.Parse("2006", q.Get("year")); err == nil && y.Year() > 2000 && y.Year() < 2200 {
			data.Year = y.Year()
		}
		data.PrevYear, data.NextYear = data.Year-1, data.Year+1
		h.maintYearRows(ctx, &data, planScope)
	case "plans", "rounds":
		data.ShowInactive = q.Get("inactive") == "1"
		plans, _ := repo.ListPlans(ctx, "", data.ShowInactive)
		today := time.Now()
		var openIDs []string
		cs := h.constructionSight(r)
		neutral := tr(h.requestLang(r), constructionNeutralName)
		var openTasks []string
		for _, p := range plans {
			if p.OpenTaskID != "" {
				openTasks = append(openTasks, p.OpenTaskID)
			}
		}
		waiting := h.waitMarks(ctx, openTasks) // Wartende sind nie überfällig, unterbrochene schon
		for id := range h.maintLate(ctx, openTasks) {
			delete(waiting, id)
		}
		for _, p := range plans {
			if !planScope.OK(p.ID) {
				continue
			}
			if view == "rounds" && !p.IsRound {
				continue
			}
			lists, _ := repo.PlanChecklists(ctx, p.ID)
			maintNeutralStations(lists, cs, neutral)
			var names, stations []string
			for _, c := range lists {
				name := c.TemplateName + " (" + intervalLabel(c.RhythmUnit, c.RhythmCount) + ")"
				if p.IsRound && c.InfraName != "" {
					name = c.InfraName + ": " + name
					if len(stations) == 0 || stations[len(stations)-1] != c.InfraName {
						stations = append(stations, c.InfraName)
					}
				}
				names = append(names, name)
			}
			_, waits := waiting[p.OpenTaskID]
			mode := "ab Durchführung"
			if p.ScheduleMode == maintenance.ScheduleFixed {
				mode = "fester Rhythmus"
			}
			row := maintPlanRow{Plan: p, IntervalLabel: intervalLabel(p.IntervalUnit, p.IntervalCount),
				ModeLabel: mode, NextDue: deDate(p.NextDueAt), Overdue: p.Active && !waits && p.NextDueAt.Before(localDayStart(today)),
				Checklists: strings.Join(names, " · "), Stations: stations}
			if p.Counter() {
				row.IntervalLabel, row.ModeLabel, row.NextDue, row.Overdue = p.CounterText(), "nach Zähler", counterDueText(p), false
			}
			data.Plans = append(data.Plans, row)
			if p.OpenTaskID != "" {
				openIDs = append(openIDs, p.OpenTaskID)
			}
		}
		if view == "rounds" && len(openIDs) > 0 {
			// Stand des offenen Rundgangs (z. B. unterbrochen bei Station 3)
			sums, _ := repo.StepSummaries(ctx, openIDs)
			var paused map[string]maintenance.PauseInfo
			if h.frameOf(r) {
				paused = h.maintPaused(ctx, openIDs)
			}
			for i := range data.Plans {
				pr := &data.Plans[i]
				if s, ok := sums[pr.Plan.OpenTaskID]; ok {
					pr.Filled, pr.Total = s.Filled, s.Total
					if s.Total > 0 {
						pr.Percent = s.Filled * 100 / s.Total
					}
				}
				if t, err := repo.GetTaskByID(ctx, pr.Plan.OpenTaskID); err == nil && t != nil {
					pr.OpenStatus = string(t.Status)
				}
				if p, ok := paused[pr.Plan.OpenTaskID]; ok {
					pr.Pause = h.maintPauseBoxOf(r, p)
				}
			}
		}
	case "archive":
		h.maintArchiveRows(ctx, r, &data, taskScope, data.Area.Chip == "archive")
	}
	// Neuer Rahmen: Baum links bei Aufträgen und Archiv, sonst nur das Menüband (work_frame.go)
	h.attachWorkTree(r, &data.BaseData, "maintenance", workSel{}, &data.Area)
	h.render(w, "maintenance", data)
}

// maintArchiveRows: abgeschlossene Auftraege mit Filtern, seitenweise (neueste zuerst) –
// archived = Chip „Archiv“ (nur archivierte), sonst Chip „Erledigt“ (noch nicht archiviert).
func (h *Handler) maintArchiveRows(ctx context.Context, r *http.Request, data *MaintenancePageData, sight *idSight, archived bool) {
	q := r.URL.Query()
	a := &data.Archive
	a.Q, a.Infra, a.Plan = strings.TrimSpace(q.Get("q")), q.Get("infra"), q.Get("plan")
	a.From, a.To, a.Status, a.Deviations = q.Get("from"), q.Get("to"), q.Get("status"), q.Get("dev") == "1"
	a.Filtered = a.Q != "" || a.Infra != "" || a.Plan != "" || a.From != "" || a.To != "" || a.Status != "" || a.Deviations
	a.Page = 1
	if p, err := strconv.Atoi(q.Get("page")); err == nil && p > 1 {
		a.Page = p
	}
	f := maintenance.ArchiveFilter{Query: a.Q, InfraID: a.Infra, PlanID: a.Plan, Status: a.Status, Deviations: a.Deviations,
		Limit: maintArchivePageSize, Offset: (a.Page - 1) * maintArchivePageSize, Archived: &archived}
	if d, err := time.ParseInLocation("2006-01-02", a.From, time.Local); err == nil {
		f.From = &d
	}
	if d, err := time.ParseInLocation("2006-01-02", a.To, time.Local); err == nil {
		f.To = &d
	}
	// Abteilung, Bau-Sperre und Kategorie (?tag=) wie die Zahlen der Chips (workVisibleCond)
	tags := h.categoryFilterIDs(r, "maintenance_task")
	var scope map[string]bool // Liste der sichtbaren (Abteilungsgrenze); sonst nur Ausschlüsse
	if sight != nil {
		if sight.allow != nil {
			scope = sight.allow
		} else {
			f.ExceptIDs = idList(sight.deny)
		}
	}
	if scope != nil || tags != nil {
		f.OnlyIDs = []string{}
		src := scope
		if src == nil {
			src = tags
		}
		for id, ok := range src {
			if ok && (tags == nil || tags[id]) && (scope == nil || scope[id]) {
				f.OnlyIDs = append(f.OnlyIDs, id)
			}
		}
	}
	cs := h.constructionSight(r)
	// „nur mit Abweichungen“: Rundgänge mit gesperrter Station fehlen, sonst verriete die Trefferliste deren Ergebnis
	if f.Deviations && cs.Active() {
		ids, lerr := h.lockedRounds(ctx, cs)
		if lerr != nil {
			componentLog("wartung").Error().Err(lerr).Msg("rundgänge mit anlagen im bau")
			f.OnlyIDs = []string{}
		}
		f.ExceptIDs = append(f.ExceptIDs, ids...)
	}
	// Filter auf eine für die Person gesperrte Anlage im Bau: nichts (sonst verriete der Treffer die Station eines Rundgangs)
	if a.Infra != "" && cs.Locked(a.Infra) {
		f.OnlyIDs = []string{}
	}
	entries, total, err := h.maint.Repo().ArchiveTasks(ctx, f)
	if err != nil {
		componentLog("wartung").Warn().Err(err).Msg("archiv nicht ladbar")
	}
	a.Total = total
	a.Pages = (total + maintArchivePageSize - 1) / maintArchivePageSize
	pageURL := func(p int) string {
		v := r.URL.Query()
		v.Set("view", "archive")
		v.Set("chip", data.Area.Chip)
		v.Set("page", strconv.Itoa(p))
		return "/maintenance?" + v.Encode()
	}
	if a.Page > 1 {
		a.PrevURL = pageURL(a.Page - 1)
	}
	if a.Page < a.Pages {
		a.NextURL = pageURL(a.Page + 1)
	}
	var ids []string
	for _, e := range entries {
		ids = append(ids, e.Task.ID)
	}
	pdfs := h.maintProtocolURLs(r, ids)
	for _, e := range entries {
		t := e.Task
		row := doneRow{Task: t, ProtocolURL: pdfs[t.ID], Executors: e.Executors, Photos: e.Photos, Archived: e.Archived,
			Completed: e.Closed.Local().Format("02.01.2006 15:04")}
		if t.DurationMin != nil && *t.DurationMin > 0 {
			row.Duration = durationText(*t.DurationMin)
		}
		row.Points, row.OutOfRange, row.Unchecked = e.Summary.Total, e.Summary.OutOfRange, e.Summary.Unchecked
		if h.maintStationsLocked(ctx, cs, t.ID) { // Zahlen eines Rundgangs schließen gesperrte Stationen ein
			row.Points, row.OutOfRange, row.Unchecked, row.Photos = 0, 0, 0, 0
		}
		data.Done = append(data.Done, row)
	}
	// Auswahllisten: Anlagen (mit Pfad) und Plaene
	for _, o := range h.maintInfraList(r) {
		data.InfraOptions = append(data.InfraOptions, UserOption{ID: o.ID, Name: o.Path})
	}
	if plans, err := h.maint.Repo().ListPlans(ctx, "", true); err == nil {
		for _, p := range plans {
			name := p.Name
			if p.IsRound {
				name += " (Rundgang)"
			}
			a.PlanOptions = append(a.PlanOptions, UserOption{ID: p.ID, Name: name})
		}
		sort.Slice(a.PlanOptions, func(i, j int) bool { return a.PlanOptions[i].Name < a.PlanOptions[j].Name })
	}
}

// maintDueGroups: offene Auftraege nach Dringlichkeit; spaetere (vor dem Vorlauf) nur gezaehlt.
// maintYearRows: je Plan die Termine des Jahres (erledigt, offen, geplant).
func (h *Handler) maintYearRows(ctx context.Context, data *MaintenancePageData, scope *idSight) {
	repo := h.maint.Repo()
	from := time.Date(data.Year, 1, 1, 0, 0, 0, 0, time.Local)
	to := from.AddDate(1, 0, 0)
	plans, _ := repo.ListPlans(ctx, "", false)
	marks, _ := repo.PlanTaskMarks(ctx, from, to)
	byPlan := map[string][]maintenance.TaskMark{}
	for _, m := range marks {
		byPlan[m.PlanID] = append(byPlan[m.PlanID], m)
	}
	today := time.Now()
	todayStart := localDayStart(today)
	var markIDs []string
	for _, m := range marks {
		markIDs = append(markIDs, m.TaskID)
	}
	waiting, late := h.waitMarks(ctx, markIDs), h.maintLate(ctx, markIDs)
	for _, p := range plans {
		if !scope.OK(p.ID) {
			continue
		}
		row := yearRow{PlanID: p.ID, Name: p.Name, InfraName: p.InfraName, IntervalLabel: intervalLabel(p.IntervalUnit, p.IntervalCount)}
		add := func(d time.Time, m yearMark) {
			d = d.Local()
			if d.Year() == data.Year {
				m.Date = d.Format("02.01.")
				row.Months[d.Month()-1] = append(row.Months[d.Month()-1], m)
			}
		}
		if p.Counter() {
			row.IntervalLabel = p.CounterText()
		}
		var openDue *time.Time
		for _, m := range byPlan[p.ID] {
			switch m.Status {
			case maintenance.TaskDone:
				d := m.Due
				if m.Completed != nil {
					d = *m.Completed
				}
				add(d, yearMark{Kind: "done", TaskID: m.TaskID})
			case maintenance.TaskSkipped:
				add(m.Due, yearMark{Kind: "skipped", TaskID: m.TaskID})
			default:
				kind := "open"
				if m.Due.Before(todayStart) {
					kind = "overdue"
				}
				due := m.Due
				openDue = &due
				day, mark := m.Due, yearMark{Kind: kind, TaskID: m.TaskID}
				if late[m.TaskID] { // unterbrochen: der Termin zählt
					mark.Note = "unterbrochen"
				} else if until, ok := waiting[m.TaskID]; ok {
					// wartet: nie überfällig; im angezeigten Jahr am Termin der Wiedervorlage
					mark.Kind, mark.Note = "open", "wartet"
					if until != nil {
						mark.Note = "wartet, Wiedervorlage " + until.Format("02.01.2006")
						if d := *until; d.Year() == data.Year {
							if d.Before(localDate(today)) {
								d = localDate(today)
							}
							day = time.Date(d.Year(), d.Month(), d.Day(), 12, 0, 0, 0, time.Local)
						}
					}
				}
				add(day, mark)
			}
		}
		if p.Counter() { // Zählerstände lassen sich nicht vorhersagen: nur vorhandene Aufträge
			data.YearRows = append(data.YearRows, row)
			continue
		}
		if p.YearPlanAt != nil {
			// Jahresplan: die gespeicherten Termine (verschoben, entfallen);
			// beauftragte stehen schon als Auftrag in der Zeile.
			visits, err := repo.PlanVisits(ctx, p.ID)
			if err != nil {
				componentLog("wartung").Warn().Err(err).Str("plan", p.ID).Msg("termine des jahresplans nicht ladbar")
			}
			for _, v := range visits {
				switch v.State {
				case maintenance.VisitPlanned:
					m := yearMark{Kind: "planned"}
					if v.OffPlan {
						m.Note = "weicht vom Plan ab"
					}
					add(v.Day, m)
				case maintenance.VisitDropped:
					add(v.Day, yearMark{Kind: "dropped"})
				}
			}
			data.YearRows = append(data.YearRows, row)
			continue
		}
		// Prognose der weiteren Termine
		start := p.NextDueAt
		if openDue != nil {
			start = maintenance.AddInterval(p.IntervalUnit, p.IntervalCount, *openDue)
		} else if p.OpenTaskID != "" {
			start = maintenance.AddInterval(p.IntervalUnit, p.IntervalCount, p.NextDueAt)
		}
		if start.Before(from) {
			start = from
		}
		for _, d := range maintenance.PlannedDates(p.IntervalUnit, p.IntervalCount, start, to.AddDate(0, 0, -1), 400) {
			add(d, yearMark{Kind: "planned"})
		}
		data.YearRows = append(data.YearRows, row)
	}
}

// maintProtocolURLs: Protokoll-PDF je Auftrag (am Auftrag abgelegt).
func (h *Handler) maintProtocolURLs(r *http.Request, taskIDs []string) map[string]string {
	ctx := r.Context()
	out := map[string]string{}
	if len(taskIDs) == 0 {
		return out
	}
	rows, err := h.db.Query(ctx, `SELECT DISTINCT ON (ref_id) ref_id::text FROM attachments
		WHERE ref_type = 'maintenance_task' AND ref_id::text = ANY($1) AND mimetype = 'application/pdf' AND caption LIKE 'Wartungsprotokoll%'
		ORDER BY ref_id, created_at DESC`, taskIDs)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			out[id] = "/maintenance/tasks/" + id + "/protokoll"
		}
	}
	rows.Close()
	cs := h.constructionSight(r)
	for id := range out {
		if h.maintStationsLocked(ctx, cs, id) {
			delete(out, id)
		}
	}
	return out
}

// MaintenanceProtocolPDF: GET /maintenance/tasks/{id}/protokoll – das am Auftrag abgelegte Wartungsprotokoll (printRoute).
func (h *Handler) MaintenanceProtocolPDF(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !isUUIDString(id) || h.db == nil || !h.canViewRec(r, "maintenance_task", id) || h.maintStationsLocked(r.Context(), h.constructionSight(r), id) {
		http.NotFound(w, r)
		return
	}
	var name, path string
	err := h.db.QueryRow(r.Context(), `SELECT filename, filepath FROM attachments
		WHERE ref_type = 'maintenance_task' AND ref_id = $1::uuid AND mimetype = 'application/pdf' AND caption LIKE 'Wartungsprotokoll%'
		ORDER BY created_at DESC LIMIT 1`, id).Scan(&name, &path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	rel := filepath.FromSlash(strings.ReplaceAll(path, `\`, "/"))
	if !filepath.IsLocal(rel) {
		http.NotFound(w, r)
		return
	}
	data, err := os.ReadFile(filepath.Join(attachments.UploadDir, rel))
	if err != nil {
		componentLog("wartung").Error().Err(err).Str("auftrag", id).Msg("datei des protokolls fehlt")
		http.Error(w, tr(h.requestLang(r), "Die Datei zu dieser Unterlage fehlt auf dem Server."), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": name}))
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
}

func (h *Handler) MaintenanceGenerate(w http.ResponseWriter, r *http.Request) {
	n, err := h.maint.GenerateTasks(r.Context(), getUser(r).ID)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err != nil {
		fmt.Fprintf(w, `<span style="color:var(--red);font-size:12px">Fehler: %s</span>`, esc(err.Error()))
		return
	}
	fmt.Fprintf(w, `<span style="color:var(--green);font-size:12px"><i class="ti ti-check"></i> %d fehlende Aufträge angelegt</span>`, n)
}

// ── Plan-Editor ──────────────────────────────────────────────

type MaintenancePlanPageData struct {
	BaseData
	IsNew        bool
	Plan         *maintenance.MaintenancePlan
	PlanJSON     template.JS
	Templates    template.JS
	Users        []UserOption
	GroupOptions template.HTML
	Preview      []string
	OpenTask     *maintenance.MaintenanceTask
	Today        string
	TypeLabels   map[maintenance.PlanType]string
	Infras       template.JS // Rundgang: Anlagen fuer die Stationen {id,name,parent_id,path}
	// Jahresplan und Vorlauf
	CanEdit      bool
	VisitCount   int
	YearPlanDone bool
	Paused       bool // Anlage im Bau: der Plan ruht bis zur Übergabe
	DefaultLead  int
	// Messwerte der Anlage, die dieser Plan abfragt (nur bei mehr als einem Plan an der Anlage)
	MeasureChoices *maintenance.MeasureChoices
	// Vorbelegung der Auswahlfelder
	AssignedID, ResponsibleID, CostCenterID, NextDueISO string
}

func (h *Handler) MaintenancePlanPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	data := MaintenancePlanPageData{
		BaseData:    h.baseData(r, "maintenance", "Wartungsplan", "Plan"),
		IsNew:       id == "",
		Users:       h.assigneeOptions(ctx),
		Today:       time.Now().Format("2006-01-02"),
		TypeLabels:  maintTypeShort,
		DefaultLead: h.maint.Repo().DefaultLead(ctx),
	}
	plan := &maintenance.MaintenancePlan{IntervalUnit: maintenance.UnitMonth, IntervalCount: 1, ScheduleMode: maintenance.ScheduleFromCompletion,
		Priority: maintenance.PrioMedium, Type: maintenance.PlanPreventive, Active: true, NextDueAt: time.Now(), EstimatedMin: 60}
	if id != "" {
		p, err := h.maint.GetPlan(ctx, id)
		if err != nil {
			http.Redirect(w, r, "/maintenance?view=plans", http.StatusFound)
			return
		}
		plan = p
		maintNeutralStations(plan.Checklists, h.constructionSight(r), tr(h.requestLang(r), constructionNeutralName))
		data.Title = p.Name
		data.CanEdit = h.hasPermRec(r, "maintenance.edit", "maintenance_plan", p.ID)
		data.VisitCount, data.YearPlanDone = p.VisitCount, p.YearPlanAt != nil
		if data.Paused, err = h.maint.Repo().PlanPaused(ctx, p.ID); err != nil {
			log.Error().Err(err).Msg("Wartungsplan: Stand „im Bau“ nicht lesbar")
		}
		if mc, err := h.maint.Repo().PlanMeasureChoices(ctx, p.ID); err == nil && mc.Show {
			mc.Editable = mc.Editable && data.CanEdit
			data.MeasureChoices = mc
		}
		if p.OpenTaskID != "" {
			data.OpenTask, _ = h.maint.GetTaskByID(ctx, p.OpenTaskID)
		}
		if !p.Counter() {
			for _, d := range maintenance.PlannedDates(p.IntervalUnit, p.IntervalCount, p.NextDueAt, p.NextDueAt.AddDate(5, 0, 0), 5) {
				data.Preview = append(data.Preview, deDate(d))
			}
		}
	} else {
		plan.IsRound = r.URL.Query().Get("round") == "1"
		if plan.IsRound {
			plan.Type, plan.Name, plan.IntervalUnit, plan.EstimatedMin = maintenance.PlanInspection, "", maintenance.UnitWeek, 30
		}
		// eine für die Person gesperrte Anlage im Bau wie eine unbekannte Kennung: kein Name
		if infra := r.URL.Query().Get("infra"); infra != "" && !h.constructionSight(r).Locked(infra) {
			plan.InfrastructureID = infra
			_ = h.db.QueryRow(ctx, `SELECT name FROM infrastructure WHERE id=$1::uuid`, infra).Scan(&plan.InfraName)
		}
	}
	if plan.IsRound {
		data.Title = "Kontrollrundgang"
		if !data.IsNew {
			data.Title = plan.Name
		}
		data.Infras = h.maintInfraOptions(r)
	}
	if plan.Checklists == nil {
		plan.Checklists = []*maintenance.PlanChecklist{}
	}
	data.Plan = plan
	data.AssignedID, data.ResponsibleID, data.CostCenterID = derefOr(plan.AssignedTo, ""), derefOr(plan.ResponsibleTo, ""), derefOr(plan.CostCenterID, "")
	data.NextDueISO = plan.NextDueAt.Local().Format("2006-01-02")
	if plan.Counter() { // kein Datum: wird die Fälligkeit auf Zeit umgestellt, ab heute
		data.NextDueISO = time.Now().Format("2006-01-02")
	}
	b, _ := json.Marshal(plan)
	data.PlanJSON = template.JS(b)
	tpls, _ := h.maint.Repo().ListTemplates(ctx)
	b, _ = json.Marshal(tpls)
	data.Templates = template.JS(b)
	data.GroupOptions = template.HTML(h.groupOptionsHTML(ctx, derefOr(plan.AssignedGroupID, "")))
	h.render(w, "maintenance_plan", data)
}

// maintNeutralStations: Stationen an einer für die Person gesperrten Anlage im Bau heißen neutral
// (kein Name, kein Pfad); die Kennung bleibt, damit der Editor die Station unverändert zurückschickt
// (constructionKeep). Ist der Stand nicht ladbar, sind alle gesperrt.
func maintNeutralStations(lists []*maintenance.PlanChecklist, cs constructionSight, neutral string) {
	for _, c := range lists {
		if c != nil && c.InfrastructureID != "" && cs.Locked(c.InfrastructureID) {
			c.InfraName = neutral
		}
	}
}

// maintNeutralSteps: dieselbe Regel für die Schritte eines Auftrags – die Station eines Rundgangs an
// einer für die Person gesperrten Anlage im Bau heißt neutral (Überschrift „Station · Checkliste“).
func maintNeutralSteps(steps []*maintenance.TaskStep, cs constructionSight, neutral string) {
	for _, s := range steps {
		if s != nil && s.StationInfraID != "" && cs.Locked(s.StationInfraID) {
			s.StationName = neutral
			blankStep(s)
		}
	}
}

type maintInfraOpt struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	ParentID string `json:"parent_id"`
	Path     string `json:"path"`
}

// maintInfraOptions: aktive Anlagen mit Pfad („Halle 2 › Linie 1 › Presse 3“) fuer die Stationen eines Rundgangs.
func (h *Handler) maintInfraOptions(r *http.Request) template.JS {
	b, _ := json.Marshal(h.maintInfraList(r))
	return template.JS(b)
}

// maintInfraList: aktive Anlagen mit Pfad, nach Pfad sortiert. Anlagen im Bau, die für die Person
// gesperrt sind, fehlen ganz (samt oberstem Knoten – auswählbar wäre er ohnehin nicht); ist der Stand
// nicht ladbar, sind alle gesperrt und die Liste bleibt leer (verschließend).
func (h *Handler) maintInfraList(r *http.Request) []maintInfraOpt {
	out := []maintInfraOpt{}
	cs := h.constructionSight(r)
	rows, err := h.db.Query(r.Context(), `WITH RECURSIVE t AS (
			SELECT id, parent_id, name, name::text AS path, 0 AS depth FROM infrastructure WHERE parent_id IS NULL AND active
			UNION ALL
			SELECT i.id, i.parent_id, i.name, t.path || ' › ' || i.name, t.depth + 1
			FROM infrastructure i JOIN t ON i.parent_id = t.id WHERE i.active AND t.depth < 20)
		SELECT id::text, COALESCE(parent_id::text,''), name, path FROM t ORDER BY path`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var o maintInfraOpt
			if rows.Scan(&o.ID, &o.ParentID, &o.Name, &o.Path) == nil && !cs.Locked(o.ID) {
				out = append(out, o)
			}
		}
	}
	return out
}

func (h *Handler) MaintenancePlanDuplicateWeb(w http.ResponseWriter, r *http.Request) {
	src := chi.URLParam(r, "id")
	p, err := h.maint.GetPlan(r.Context(), src)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.Error(w, "Wartungsplan nicht gefunden", http.StatusNotFound)
			return
		}
		http.Error(w, "Wartungsplan konnte nicht kopiert werden: "+plainErr(err), http.StatusInternalServerError)
		return
	}
	// Anlagen im Bau: Die Kopie ordnet Bereich und Stationen neu zu – das dürfen nur Mitglieder
	// (bzw. das Sonderrecht), wie beim Anlegen eines Plans (Schreibnetz).
	if cs := h.constructionSight(r); cs.Active() && maintPlanInConstruction(p, cs) {
		gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
		return
	}
	id, err := h.maint.DuplicatePlan(r.Context(), src, getUser(r).ID)
	if err != nil {
		http.Error(w, "Wartungsplan konnte nicht kopiert werden: "+plainErr(err), refusedCode(err, http.StatusInternalServerError))
		return
	}
	http.Redirect(w, r, "/maintenance/plans/"+id, http.StatusSeeOther)
}

// maintPlanInConstruction: liegt der Bereich oder eine Station des Plans an einer für die Person
// gesperrten Anlage im Bau?
func maintPlanInConstruction(p *maintenance.MaintenancePlan, cs constructionSight) bool {
	if cs.Locked(p.InfrastructureID) {
		return true
	}
	for _, c := range p.Checklists {
		if c != nil && cs.Locked(c.InfrastructureID) {
			return true
		}
	}
	return false
}

// ── Auftrag ──────────────────────────────────────────────────

type maintStepGroup struct {
	Name    string
	Station bool // Rundgang: Gruppe ist eine Station
	Steps   []*maintenance.TaskStep
}

type MaintenanceTaskDetailData struct {
	BaseData
	CanDelete   bool          // Bereichsadministrator Wartung
	Overhaul    *overhaulView // Generalüberholung (overhaul.go), nur neuer Rahmen
	Task        MaintenanceTaskDetailView
	StepGroups  []maintStepGroup
	StepCount   int
	FilledCount int
	Progress    int // Prozent erfasst
	Templates   []*maintenance.ChecklistTemplate
	PartsUsed   []*maintenance.PartUsage
	Pending     []*maintenance.PendingPart
	Users       []UserOption
	NextTaskID  string
	NextTaskDue string
	NextDay     string // geplanter nächster Termin ohne Auftrag
	NextOrderOn string // Tag, an dem sein Auftrag entsteht
	ProtocolURL string
	Stop        *plannedStopView // „Anlage steht dafür“
	// nur neuer Rahmen (maint_pause_view.go)
	Pause       *maintPauseBox
	Sessions    []maintSessionRow
	SessionsErr bool // Abschnitte nicht lesbar: sagen statt weglassen
}

type MaintenanceTaskDetailView struct {
	Number                                                                                int // fortlaufende Nummer (WA-0001, Migration 447)
	ID, Title, Description, TypeLabel, InfraID, InfraName, PlanID, PlanName, PlanInterval string
	Priority, PriorityClass, PriorityDot, Status, StatusLabel, StatusClass                string
	DueDate, DueDateISO, StartedAt, CompletedAt, DurationStr, Notes, CreatedAt            string
	AssignedID, ResponsibleID, AssigneeName, ResponsibleName, GroupName, RecordImageURL   string
	Assigned                                                                              []assignees.Person // Zuständige in Reihenfolge
	Overdue, IsOpen                                                                       bool
}

func (h *Handler) MaintenanceTaskDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	t, err := h.maint.GetTaskByID(ctx, id)
	if err != nil {
		http.Redirect(w, r, "/maintenance", http.StatusFound)
		return
	}
	v := MaintenanceTaskDetailView{
		ID: t.ID, Number: t.Number, Title: t.Title, Description: t.Description, TypeLabel: maintenanceTypeLabel(t.Type),
		InfraID: t.InfrastructureID, InfraName: t.InfraName, PlanID: derefOr(t.PlanID, ""), PlanName: t.PlanName,
		Priority: string(t.Priority), PriorityClass: priorityClass(string(t.Priority)), PriorityDot: priorityDot(string(t.Priority)),
		Status: string(t.Status), StatusLabel: statusLabel(string(t.Status)), StatusClass: statusClass(string(t.Status)),
		DueDate: deDate(t.DueDate), DueDateISO: t.DueDate.Local().Format("2006-01-02"), Notes: t.Notes,
		CreatedAt: t.CreatedAt.Local().Format("02.01.2006 15:04"), GroupName: t.GroupName, IsOpen: t.IsOpen(),
	}
	status := string(t.Status)
	if status == waitStatus && h.maintLate(ctx, []string{id})[id] {
		status = "open" // unterbrochen: der Termin zählt
	}
	v.Overdue = v.IsOpen && recordOverdue(status, localDate(t.DueDate), time.Now())
	if t.StartedAt != nil {
		v.StartedAt = t.StartedAt.Local().Format("02.01.2006 15:04")
	}
	if t.CompletedAt != nil {
		v.CompletedAt = t.CompletedAt.Local().Format("02.01.2006 15:04")
	}
	if t.DurationMin != nil && *t.DurationMin > 0 {
		v.DurationStr = durationText(*t.DurationMin)
	}
	if t.PlanID != nil {
		if p, err := h.maint.GetPlan(ctx, *t.PlanID); err == nil {
			v.PlanInterval = intervalLabel(p.IntervalUnit, p.IntervalCount)
		}
	}
	people := h.recordPeople(ctx, "maintenance_task", id)
	v.AssignedID, v.ResponsibleID, v.AssigneeName, v.ResponsibleName = people.AssignedID, people.ResponsibleID, people.AssignedName, people.ResponsibleName
	if v.Assigned = h.assigneesOf(ctx, assignees.Maintenance, id); len(v.Assigned) > 1 {
		v.AssigneeName = assigneeNames(v.Assigned)
	}
	v.RecordImageURL = h.recordImageURL(ctx, "maintenance_task", id)

	data := MaintenanceTaskDetailData{
		BaseData: h.baseData(r, "maintenance", t.Title, "Auftrag"),
		Task:     v,
		Users:    h.assigneeOptions(ctx),
	}
	steps, _ := h.maint.Steps(h.stepContext(r), id)
	maintNeutralSteps(steps, h.constructionSight(r), tr(h.requestLang(r), constructionNeutralName))
	for _, s := range steps {
		if len(data.StepGroups) == 0 || data.StepGroups[len(data.StepGroups)-1].Name != s.GroupName() {
			data.StepGroups = append(data.StepGroups, maintStepGroup{Name: s.GroupName(), Station: s.StationName != ""})
		}
		g := &data.StepGroups[len(data.StepGroups)-1]
		g.Steps = append(g.Steps, s)
		data.StepCount++
		if s.Filled() {
			data.FilledCount++
		}
	}
	if data.StepCount > 0 {
		data.Progress = data.FilledCount * 100 / data.StepCount
	}
	if v.IsOpen {
		data.Templates, _ = h.maint.Repo().ListTemplates(ctx)
		data.Pending, _ = h.maint.GetPendingParts(ctx, id)
	}
	data.Material = h.materialView(r, "maintenance", id)
	data.PartsUsed, _ = h.maint.GetPartsUsage(ctx, id)
	if !v.IsOpen && t.PlanID != nil {
		h.maintDetailNext(ctx, &data, id)
	}
	data.ProtocolURL = h.maintProtocolURLs(r, []string{id})[id]
	data.CanDelete = h.isAreaAdmin(r, "maintenance_task", id)
	if data.RecArchived = h.recordArchived(ctx, "maintenance_task", id); data.RecArchived { // nur lesen (archive_guard.go)
		data.CanDelete = false
		data.RecReopen = h.reopenURLFor(r, "maintenance_task", id)
	}
	h.attachWorkTree(r, &data.BaseData, "maintenance", workSel{ID: id, Name: v.Title, InfraID: v.InfraID, Open: v.IsOpen, Archived: data.RecArchived}, nil) // nur im neuen Rahmen
	data.Stop = h.plannedStopFor(r, "maintenance", id, data.RecArchived)
	if data.NewFrame {
		data.Overhaul = h.overhaulFor(r, overhaulMaint, id, data.RecArchived)
		if p, ok := h.maintPaused(ctx, []string{id})[id]; ok && v.IsOpen {
			data.Pause = h.maintPauseBoxOf(r, p)
		}
		if data.Sessions, err = h.maintSessionRows(r, id); err != nil {
			componentLog("wartung").Warn().Err(err).Msg("abschnitte lesen")
			data.SessionsErr = true
		}
	}
	h.render(w, "maintenance_detail", data)
}

func (h *Handler) MaintenanceTaskStartWeb(w http.ResponseWriter, r *http.Request) {
	if err := h.maint.StartTask(r.Context(), chi.URLParam(r, "id"), getUser(r).ID); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<span style="color:var(--green);font-size:12px">Gestartet</span>`)
}

func (h *Handler) MaintenanceTaskEditWeb(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	in := &maintenance.UpdateTaskInput{
		Title: strings.TrimSpace(r.FormValue("title")), Description: r.FormValue("description"),
		InfrastructureID: strings.TrimSpace(r.FormValue("infrastructure_id")), Priority: maintenance.Priority(r.FormValue("priority")),
		DueDate: r.FormValue("due_date"), Notes: r.FormValue("notes"),
	}
	// Kostenstelle nur ändern, wenn das Formular das Feld wirklich sendet –
	// sonst bliebe sie bei jedem Speichern ohne dieses Feld leer.
	if _, sent := r.PostForm["cost_center_id"]; sent {
		cc := strings.TrimSpace(r.PostForm.Get("cost_center_id"))
		in.CostCenterID = &cc
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	refuse := func(field, text string) { // Satz neben dem Formular, Grund und Feld für die Statusleiste
		lang := h.requestLang(r)
		setFieldHead(w, lang, inField(field, uiError(text)))
		fmt.Fprintf(w, `<span style="color:var(--red);font-size:12px">%s</span>`, esc(tr(lang, text)))
	}
	if in.Title == "" {
		refuse("title", "Bitte einen Titel angeben")
		return
	}
	// Ein Wartungsauftrag hat immer eine Anlage (wie beim Anlegen).
	if in.InfrastructureID == "" {
		refuse("infrastructure_id", "Bitte eine Anlage wählen")
		return
	}
	id := chi.URLParam(r, "id")
	// Neue Anlage: nur eine, an der man Wartungen bearbeiten (oder als
	// Beteiligter sehen) darf – Abteilung zählt. Ohne lesbaren Auftrag wird
	// nicht gespeichert (keine Prüfung, die bei Fehlern still entfällt).
	old, err := h.maint.GetTaskByID(r.Context(), id)
	if err != nil || old == nil {
		fmt.Fprint(w, `<span style="color:var(--red);font-size:12px">Wartungsauftrag nicht gefunden</span>`)
		return
	}
	if old.InfrastructureID != in.InfrastructureID && !h.maintTaskInfraAllowed(r, id, old.InfrastructureID, in.InfrastructureID) {
		fmt.Fprint(w, `<span style="color:var(--red);font-size:12px">Keine Berechtigung für diese Anlage</span>`)
		return
	}
	day, check, err := h.maint.CheckTaskDue(r.Context(), id, in.DueDate, duedate.AnswerFrom(r, r.FormValue("confirm_due") == "1"))
	if duedate.WriteFreeDay(w, err) {
		return
	}
	in.DueDate = day
	in.SetDue(check, getUser(r).ID)
	if err := h.maint.UpdateTask(r.Context(), id, in); err != nil {
		fmt.Fprintf(w, `<span style="color:var(--red);font-size:12px">Fehler: %s</span>`, esc(err.Error()))
		return
	}
	w.Header().Set("HX-Refresh", "true")
	fmt.Fprint(w, `<span style="color:var(--green);font-size:12px">Gespeichert</span>`)
}

// maintTaskInfraAllowed: darf die Person den Wartungsauftrag taskID von der
// Anlage oldID an die Anlage newID hängen? Erlaubt ist es, wenn einer der
// beiden Wege es zulässt – nie strenger als jeder Weg für sich:
//   - Bearbeiten-Recht: maintenance.edit gilt an der neuen Anlage (Abteilung).
//   - Beteiligte (zugewiesen, verantwortlich, angelegt, Gruppe – wie die
//     Rechte-Regel in perm_gate.go): Sie dürfen den Auftrag bearbeiten und
//     sollen durch das Update nicht ausgesperrt werden. Sie dürfen ihn an
//     Anlagen hängen, deren Wartungen sie in deren Abteilung sehen oder
//     abschließen dürfen, oder an eine Anlage, die in keiner anderen
//     Abteilung liegt als die bisherige.
//
// Wer maintenance.edit nur in einer dritten Abteilung hat, aber beteiligt ist,
// kommt so über den Weg der Beteiligten.
func (h *Handler) maintTaskInfraAllowed(r *http.Request, taskID, oldID, newID string) bool {
	if h.hasPermRec(r, "maintenance.edit", "infrastructure", newID) {
		return true
	}
	u := getUser(r)
	if u == nil || u.ID == "" || !h.recordInvolved(r.Context(), u.ID, "maintenance_task", taskID) {
		return false
	}
	// Anlage im Bau: der Weg der Beteiligten (auch über die Abteilung) nur für Projektmitglieder
	if h.recordLocked(r.Context(), u.ID, string(u.Role), "infrastructure", newID) {
		return false
	}
	if h.hasPermRec(r, "maintenance.view", "infrastructure", newID) ||
		h.hasPermRec(r, "maintenance.complete", "infrastructure", newID) {
		return true
	}
	return deptsWithin(h.recordDepartments(r.Context(), "infrastructure", newID),
		h.recordDepartments(r.Context(), "infrastructure", oldID))
}

// deptsWithin: liegen alle Abteilungen von inner auch in outer? Ohne Abteilung
// (leer) passt inner nur, wenn auch outer ohne Abteilung ist.
func deptsWithin(inner, outer []string) bool {
	if len(inner) == 0 {
		return len(outer) == 0
	}
	in := make(map[string]bool, len(outer))
	for _, d := range outer {
		in[d] = true
	}
	for _, d := range inner {
		if !in[d] {
			return false
		}
	}
	return true
}

func (h *Handler) MaintenanceTaskDeleteWeb(w http.ResponseWriter, r *http.Request) {
	if err := h.maint.DeleteTask(r.Context(), chi.URLParam(r, "id")); err != nil {
		var ai *database.ArchivedInstead
		if errors.As(err, &ai) { // Lagerbuchungen: verworfen und archiviert statt gelöscht (kein Fehler)
			http.Redirect(w, r, "/maintenance?msg="+url.QueryEscape(ai.Error()), http.StatusFound)
			return
		}
		http.Error(w, err.Error(), refusedCode(err, http.StatusInternalServerError))
		return
	}
	http.Redirect(w, r, "/maintenance", http.StatusFound)
}

// counterDueText: wann ein zählerbasierter Plan fällig ist, samt letztem Stand.
func counterDueText(p *maintenance.MaintenancePlan) string {
	at := p.CounterDueAt()
	if at == nil {
		return "noch kein Zählerstand"
	}
	s := strings.TrimSpace("bei " + readings.Format(*at) + " " + p.CounterUnit)
	if p.CounterNow != nil {
		s += " (Stand " + readings.Format(*p.CounterNow) + ")"
	}
	return s
}
