package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"pdh/internal/core/assignees"
	"pdh/internal/core/users"
	"pdh/internal/modules/projects"
	"pdh/internal/modules/tasks"
	"pdh/pkg/middleware"
)

type ProjectView struct {
	ID               string
	Number           int // fortlaufende Nummer (PR-0001, Migration 447)
	Name             string
	Description      string
	StartDate        string
	StartDateISO     string
	EndDate          string
	EndDateISO       string
	Status           string
	StatusLabel      string
	StatusClass      string
	ResponsibleID    string
	ResponsibleName  string
	AssignedID       string
	AssigneeName     string             // Hauptperson, in Listen mit „+n“, auf der Detailseite alle Namen
	Assigned         []assignees.Person // Zuständige in Reihenfolge (nur Detailseite)
	InfraID          string
	InfraName        string
	CostCenterID     string
	CostCenterNumber string
	CostCenterName   string
	TaskCount        int

	// Uebergeordnetes Aufgabenmanagement: Stand der Aufgaben im Projekt
	TasksDone, TasksOpen, TasksOverdue int
	Progress                           int
	NextDue                            string
	NextOverdue                        bool
	NextWhat                           string // Name des Meilensteins, wenn er der nächste Termin ist (nur neuer Rahmen)
}

// projectTaskLock: Bedingung „Aufgabe nicht an einer für die Person gesperrten Anlage im Bau“
// (Projektmodus B1, Korrektur A9 W3) ab Platzhalter $n+1; leer = nichts gesperrt.
func projectTaskLock(cs constructionSight, n int) (string, []any) {
	switch {
	case cs.Broken:
		return " AND infrastructure_id IS NULL", nil
	case len(cs.Blocked) > 0:
		ids := make([]string, 0, len(cs.Blocked))
		for id := range cs.Blocked {
			ids = append(ids, id)
		}
		return fmt.Sprintf(" AND (infrastructure_id IS NULL OR infrastructure_id <> ALL($%d::uuid[]))", n+1), []any{ids}
	}
	return "", nil
}

// projectTaskVisible: Aufgabe eines Projekts nur, wenn ihre Anlage für die Person nicht im Bau
// gesperrt ist (Projektseite: Titel, Gruppen, Zeitstrahl).
func projectTaskVisible(cs constructionSight, t *tasks.Task) bool {
	return t.InfrastructureID == nil || !cs.Locked(*t.InfrastructureID)
}

// projectTaskStats: je Projekt alle/erledigte/offene/ueberfaellige Aufgaben und naechster Termin –
// ohne Aufgaben an Anlagen im Bau, die für die Person gesperrt sind (cs; auch keine Zahl).
func (h *Handler) projectTaskStats(ctx context.Context, cs constructionSight, views []ProjectView) {
	if h.db == nil || len(views) == 0 {
		return
	}
	idx := map[string]int{}
	ids := make([]string, 0, len(views))
	for i, v := range views {
		idx[v.ID] = i
		ids = append(ids, v.ID)
	}
	lock, largs := projectTaskLock(cs, 1)
	for i := range views { // scheitert die Abfrage, bleibt keine Zahl aus dem Modul stehen (sie zählt verborgene Aufgaben mit)
		views[i].TaskCount = 0
	}
	rows, err := h.db.Query(ctx, `
		SELECT project_id::text, COUNT(*)::int,
		       COUNT(*) FILTER (WHERE status IN ('resolved','closed') OR archived_at IS NOT NULL)::int,
		       COUNT(*) FILTER (WHERE status IN ('open','in_progress','pending') AND archived_at IS NULL)::int,
		       COUNT(*) FILTER (WHERE status IN ('open','in_progress') AND archived_at IS NULL AND due_date < CURRENT_DATE)::int,
		       MIN(due_date) FILTER (WHERE status IN ('open','in_progress','pending') AND archived_at IS NULL)
		  FROM tasks WHERE project_id::text = ANY($1)`+lock+` GROUP BY project_id`, append([]any{ids}, largs...)...)
	if err != nil {
		componentLog("projekte").Error().Err(err).Msg("aufgaben je projekt zählen")
		return
	}
	defer rows.Close()
	for i := range views { // Projekte ohne (sichtbare) Aufgabe: 0 statt der Zahl aus dem Modul
		views[i].TaskCount = 0
	}
	today := localDate(time.Now())
	for rows.Next() {
		var id string
		var total, done, open, overdue int
		var next *time.Time
		if rows.Scan(&id, &total, &done, &open, &overdue, &next) != nil {
			continue
		}
		v := &views[idx[id]]
		v.TaskCount, v.TasksDone, v.TasksOpen, v.TasksOverdue = total, done, open, overdue
		if done+open > 0 {
			v.Progress = done * 100 / (done + open)
		}
		if next != nil {
			v.NextDue, v.NextOverdue = next.Format("02.01.2006"), overdue > 0 && next.Before(today) // Wartende sind nie überfällig
		}
	}
}

// projectNextMilestones: der früheste offene Meilenstein zählt als nächster Termin, wenn er vor der
// nächsten Aufgabe liegt. Es gilt die Prognose, sonst der geplante Tag. Wer das Projekt sieht, sieht
// auch seine Meilensteine – eine weitere Sichtregel gibt es nicht.
func (h *Handler) projectNextMilestones(ctx context.Context, views []ProjectView) {
	if h.db == nil || len(views) == 0 {
		return
	}
	idx := map[string]int{}
	ids := make([]string, 0, len(views))
	for i, v := range views {
		idx[v.ID] = i
		ids = append(ids, v.ID)
	}
	rows, err := h.db.Query(ctx, `
		SELECT DISTINCT ON (project_id) project_id::text, name, COALESCE(forecast_date, planned_date)
		  FROM project_milestones
		 WHERE project_id = ANY($1::uuid[]) AND status NOT IN ('reached', 'dropped') AND reached_date IS NULL
		 ORDER BY project_id, COALESCE(forecast_date, planned_date), sort_order`, ids)
	if err != nil {
		componentLog("projekte").Error().Err(err).Msg("nächste meilensteine laden")
		return
	}
	defer rows.Close()
	today := localDate(time.Now())
	for rows.Next() {
		var id, name string
		var day time.Time
		if rows.Scan(&id, &name, &day) != nil {
			continue
		}
		v := &views[idx[id]]
		if task, err := time.Parse("02.01.2006", v.NextDue); err == nil && !day.Before(task) {
			continue
		}
		v.NextDue, v.NextWhat, v.NextOverdue = day.Format("02.01.2006"), name, day.Before(today)
	}
}

// projectTaskGroup: Aufgaben eines Projekts, gruppiert wie Wartungsauftraege.
type projectTaskGroup struct {
	Key, Label, Icon string
	Tasks            []TaskView
}

func projectStatusLabel(s string) string {
	labels := map[string]string{
		"planning": "In Planung", "active": "Aktiv",
		"paused": "Pausiert", "completed": "Abgeschlossen",
	}
	if l, ok := labels[s]; ok {
		return l
	}
	return s
}

func projectStatusClass(s string) string {
	switch s {
	case "active":
		return "b-blue"
	case "completed":
		return "b-green"
	case "paused":
		return "b-amber"
	default:
		return "b-gray"
	}
}

func projectView(p *projects.Project) ProjectView {
	v := ProjectView{
		ID: p.ID, Number: p.Number, Name: p.Name, Description: p.Description,
		Status: string(p.Status), StatusLabel: projectStatusLabel(string(p.Status)),
		StatusClass:      projectStatusClass(string(p.Status)),
		ResponsibleName:  p.ResponsibleName,
		AssigneeName:     p.AssigneeName,
		InfraName:        p.InfraName,
		CostCenterNumber: p.CostCenterNumber, CostCenterName: p.CostCenterName,
		TaskCount: p.TaskCount,
	}
	if v.Assigned = p.Assignees; len(p.Assignees) > 1 {
		v.AssigneeName = assigneeNames(p.Assignees)
	} else if p.AssigneeMore > 0 {
		v.AssigneeName += fmt.Sprintf(" +%d", p.AssigneeMore)
	}
	if p.StartDate != nil {
		v.StartDate = p.StartDate.Format("02.01.2006")
		v.StartDateISO = p.StartDate.Format("2006-01-02")
	}
	if p.EndDate != nil {
		v.EndDate = p.EndDate.Format("02.01.2006")
		v.EndDateISO = p.EndDate.Format("2006-01-02")
	}
	if p.ResponsibleTo != nil {
		v.ResponsibleID = *p.ResponsibleTo
	}
	if p.AssignedTo != nil {
		v.AssignedID = *p.AssignedTo
	}
	if p.InfrastructureID != nil {
		v.InfraID = *p.InfrastructureID
	}
	if p.CostCenterID != nil {
		v.CostCenterID = *p.CostCenterID
	}
	return v
}

type ProjectsPageData struct {
	BaseData
	Tabs     []ListTab
	Projects []ProjectView
	Total    int
	Users    []UserOption
	Mine     bool // ohne Ansichtsrecht: nur die Projekte, an denen die Person beteiligt ist
	// CanCreate: „Neues Projekt“ zeigen – dasselbe Recht wie die Rechte-Regel für POST /api/v1/projects
	CanCreate bool
}

// mayCreateProject: darf neue Projekte anlegen (Rechte-Regel in perm_gate.go).
func (h *Handler) mayCreateProject(r *http.Request) bool {
	return gatePermOK("projects.edit", func(p string) bool { return h.hasPerm(r, p) })
}

// projectStatusDefs: die Status-Filter der Projektliste.
var projectStatusDefs = []statusTabDef{
	{"planning", "Planung", "ti-pencil"}, {"active", "Aktiv", "ti-player-play"},
	{"paused", "Pausiert", "ti-player-pause"}, {"completed", "Abgeschlossen", "ti-check"},
}

// projectSet: die Projekte, die die Person im Status-Filter sieht, und die Zähler je Status.
type projectSet struct {
	shown  []ProjectView
	counts map[string]int
}

// projectsShown: Liste und Reiterzähler aus derselben Menge, je einmal geladen: Ansichtsrecht
// (view_rights.go; ohne Recht nur die eigenen, „Meine Projekte“) und Abteilungssperre der Rolle
// (scopeIDs). Die Kategorie-Auswahl grenzt erst der Aufrufer ein.
func (h *Handler) projectsShown(r *http.Request, filter string) (projectSet, error) {
	set := projectSet{counts: map[string]int{}}
	all, err := h.projects.List(r.Context(), "")
	if err != nil {
		componentLog("projekte").Error().Err(err).Msg("projekte laden")
		return set, err
	}
	var visible map[string]bool // nil = Recht überall
	if !h.viewsAll(r, "project") {
		ids := make([]string, len(all))
		for i, p := range all {
			ids[i] = p.ID
		}
		vis, _ := h.viewSplit(r, "project", ids)
		visible = make(map[string]bool, len(vis))
		for _, id := range vis {
			visible[id] = true
		}
	}
	scopeIDs := h.scopeAllowedIDs(r, "project")
	for _, p := range all {
		if visible != nil && !visible[p.ID] || !scopeIDs.OK(p.ID) {
			continue
		}
		set.counts[""]++
		set.counts[string(p.Status)]++
		if filter == "" || string(p.Status) == filter {
			set.shown = append(set.shown, projectView(p))
		}
	}
	return set, nil
}

func (h *Handler) ProjectsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	filter := r.URL.Query().Get("status")
	data := ProjectsPageData{
		BaseData: h.baseData(r, "projects", "Projektplanung", "Projekte"),
		Users:    h.assigneeOptions(ctx),
	}
	// neuer Rahmen: Baum links (projects_tree.go); ?embed=1 bleibt wie bisher
	framed := data.NewFrame && r.URL.Query().Get("embed") != "1"
	if !framed {
		data.Tabs = h.statusTabs(ctx, "projects", "/projects", filter, projectStatusDefs, false)
	}
	data.Mine = !h.mayViewAny(r, "project")
	data.CanCreate = h.mayCreateProject(r)
	set, err := h.projectsShown(r, filter)
	if framed {
		h.projectsFramed(w, r, data, set, err)
		return
	}
	if err != nil {
		h.render(w, "projects", data)
		return
	}
	data.Total = len(set.shown)
	tagIDs := h.categoryFilterIDs(r, "project")
	for _, v := range set.shown {
		if tagIDs == nil || tagIDs[v.ID] {
			data.Projects = append(data.Projects, v)
		}
	}
	for i := range data.Tabs {
		data.Tabs[i].Count = set.counts[data.Tabs[i].Key]
	}
	h.projectTaskStats(ctx, h.constructionSight(r), data.Projects)
	h.render(w, "projects", data)
}

type ProjectDetailData struct {
	BaseData
	Project ProjectView
	Tasks   []TaskView
	Groups  []projectTaskGroup
	Users   []UserOption
	// CanEdit: Anlage des Projekts ändern (projects.edit für die Abteilung des Projekts)
	CanEdit bool
	// Karte „Mitglieder“ (project_members.go): Personen des Projekts mit Quelle; MemberOptions =
	// Personen, die noch aufgenommen werden können; CanManageMembers = mayManageMembers.
	Members          []projectPerson
	MembersErr       bool
	MemberOptions    []UserOption
	CanManageMembers bool
	// Construction: Anlagen im Bau des Projekts (Karte nur, wenn es welche gibt)
	Construction []projectConstruction
	// MS: Meilensteine (milestones.go) – Zähler am Reiter und Karte „Nächster Meilenstein“
	MS       milestoneSummary
	MSNext   milestoneView
	MSHasNxt bool
	MSLoaded bool
	// Overhaul: Generalüberholung (overhaul.go), nur neuer Rahmen
	Overhaul *overhaulView
	// Budget: Reiter „Budget“ (project_budget.go), nur neuer Rahmen und mit dem Recht
	Budget bool
	// Resources: Reiter „Ressourcen“ (project_resources.go), nur neuer Rahmen
	Resources bool
}

func (h *Handler) ProjectDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")

	// Ansichtsrecht für die Abteilung des Projekts oder beteiligt (view_rights.go)
	if !h.canViewRec(r, "project", id) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung"), http.StatusForbidden)
		return
	}
	p, err := h.projects.GetByID(ctx, id)
	if err != nil {
		http.Redirect(w, r, "/projects", http.StatusFound)
		return
	}

	data := ProjectDetailData{
		BaseData: h.baseData(r, "projects", p.Name, "Projekt"),
		Project:  projectView(p),
		Users:    h.assigneeOptions(ctx),
		CanEdit:  h.hasPermRec(r, "projects.edit", "project", id),
	}
	h.fillProjectMembers(r, id, &data)
	h.attachProjectDetail(r, &data.BaseData, id)
	if data.NewFrame {
		data.Overhaul = h.overhaulFor(r, overhaulProject, id, false)
		data.Budget = h.budgetSees(r, id)
		data.Resources = h.overhaulSees(r, overhaulProject, id)
	}

	// Aufgaben an Anlagen im Bau nur mit der Sichtregel (Projektmodus B1): Nichtmitglieder mit
	// „Projekte ansehen“ sehen weder Titel noch Zahl
	cs := h.constructionSight(r)
	if tl, err := h.tasks.List(ctx, "", id, false); err == nil {
		for _, t := range tl {
			if projectTaskVisible(cs, t) {
				data.Tasks = append(data.Tasks, taskView(t))
			}
		}
	}
	views := []ProjectView{data.Project}
	h.projectTaskStats(ctx, cs, views)
	data.Project = views[0]
	if ms, err := h.milestonesOf(ctx, cs, id); err == nil {
		data.MS, data.MSLoaded = summarizeMilestones(ms), true
		if data.MS.Next != nil {
			data.MSNext, data.MSHasNxt = *data.MS.Next, true
			data.MSNext.DeltaText = msDelta(data.MSNext.Delta, data.Lang)
		}
	}
	groups := []projectTaskGroup{
		{Key: "overdue", Label: "Überfällig", Icon: "ti-alert-triangle"},
		{Key: "in_progress", Label: "In Arbeit", Icon: "ti-tool"},
		{Key: "open", Label: "Offen", Icon: "ti-circle"},
		{Key: "pending", Label: "Wartet", Icon: "ti-hourglass"},
		{Key: "done", Label: "Erledigt", Icon: "ti-circle-check"},
	}
	gi := map[string]int{"overdue": 0, "in_progress": 1, "open": 2, "pending": 3, "done": 4}
	today := time.Now().Format("2006-01-02")
	for _, t := range data.Tasks {
		key := t.Status
		if !t.CanResolve {
			key = "done"
		} else if t.Status != waitStatus && t.DueDateISO != "" && t.DueDateISO < today {
			key = "overdue"
		}
		if i, ok := gi[key]; ok {
			groups[i].Tasks = append(groups[i].Tasks, t)
		}
	}
	for _, g := range groups {
		if len(g.Tasks) > 0 {
			data.Groups = append(data.Groups, g)
		}
	}

	h.render(w, "project_detail", data)
}

// MayUseProjectAsset: darf die Person einer Schnittstellen-Anfrage (Benutzer aus
// middleware.Auth) ein Projekt an diese Anlage hängen? projects.edit für die
// Abteilung der Anlage (projects.Handler.AssetAllowed, eingehängt in cmd/server/main.go).
func (h *Handler) MayUseProjectAsset(r *http.Request, infraID string) bool {
	if !uuidInPathRe.MatchString(infraID) || len(infraID) != 36 {
		return false
	}
	if _, ok := r.Context().Value("user").(*users.User); !ok {
		uid, _ := r.Context().Value(middleware.UserIDKey).(string)
		if uid == "" || (h.users == nil && h.userByIDFn == nil) {
			return false
		}
		u, err := h.userByID(r.Context(), uid)
		if err != nil || u == nil {
			return false
		}
		r = r.WithContext(context.WithValue(r.Context(), "user", u))
	}
	return h.assetGuardFor(r, "projects.edit")(infraID)
}

// projectInfraMsg: kurze Rückmeldung im Feld unter der Anlagen-Auswahl. htmx tauscht
// Antworten mit 4xx/5xx nicht aus – bei einer htmx-Anfrage kommt die Meldung deshalb
// immer mit 200, damit sie im Feld erscheint; der eigentliche Status steht dann in
// X-PDH-Status. Andere Aufrufer bekommen den echten Status.
func projectInfraMsg(w http.ResponseWriter, r *http.Request, status int, ok bool, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Header.Get("HX-Request") == "true" && status != http.StatusOK {
		w.Header().Set("X-PDH-Status", strconv.Itoa(status))
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if ok {
		fmt.Fprintf(w, `<span style="color:var(--ok);font-size:var(--fs-xs)"><i class="ti ti-check"></i> %s</span>`, html.EscapeString(msg))
		return
	}
	fmt.Fprintf(w, `<span style="color:var(--err);font-size:var(--fs-xs)"><i class="ti ti-alert-triangle"></i> %s</span>`, html.EscapeString(msg))
}

// projectKeepsDepartment: bleibt das Projekt ohne Anlage über seine Gruppe einer
// Abteilung zugeordnet?
func (h *Handler) projectKeepsDepartment(ctx context.Context, id string) bool {
	if h.db == nil {
		return false
	}
	var ok bool
	_ = h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM projects r JOIN user_groups g ON g.id = r.assigned_group_id
		WHERE r.id = $1::uuid AND g.department_id IS NOT NULL)`, id).Scan(&ok)
	return ok
}

// mayClearProjectInfra: Anlage entfernen. Ohne Anlage (und ohne Gruppe mit
// Abteilung) gilt das Projekt als keiner Abteilung zugeordnet und wäre für
// Bearbeiter aller Abteilungen offen – das darf nur, wer projects.edit überall hat.
// MayClearProjectAsset: dieselbe Regel für die Schnittstelle /api/v1/projects/{id}/edit
// (projects.Handler.ClearAllowed, gesetzt in cmd/server/main.go).
// msgProjectPeopleLocked: Ablehnung, wenn jemand ohne Leitung und Sonderrecht Leitung, Zuständige
// oder Gruppe eines Projekts mit Anlagen im Bau ändern will.
const msgProjectPeopleLocked = "Keine Berechtigung: Bei einem Projekt mit Anlagen im Bau ändern nur die Projektleitung und wer das Sonderrecht „Anlagen im Bau“ hat Leitung, Zuständige und Gruppe."

// projectPeopleRouteRe: Web-Wege, die nur Leitung, Zuständige oder Gruppe eines Projekts ändern.
var projectPeopleRouteRe = regexp.MustCompile(`^/records/project/` + uuidRe + `/(?:people|group)$`)

func projectPeopleRoute(path string) bool { return projectPeopleRouteRe.MatchString(path) }

// projectHasBuild: trägt eine Anlage das Projekt als „im Bau“? Jeder Fehler: ja (sperrt).
func (h *Handler) projectHasBuild(ctx context.Context, projectID string) bool {
	if h.db == nil || !bareUUIDRe.MatchString(projectID) {
		return true
	}
	var has bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM infrastructure WHERE construction_project_id = $1::uuid)`, projectID).Scan(&has); err != nil {
		return true
	}
	return has
}

// projectPeopleLocked: Hat das Projekt Anlagen im Bau und darf die Person Mitglieder nicht pflegen
// (mayManageMembers: Projektleitung oder Sonderrecht), dann ändert sie dort Leitung, Zuständige und
// Gruppe nicht. Projekte ohne Bau: nie gesperrt.
func (h *Handler) projectPeopleLocked(r *http.Request, projectID string) bool {
	return h.projectHasBuild(r.Context(), projectID) && !h.mayManageMembers(r, projectID)
}

// MayChangeProjectPeople: Schnittstelle /api/v1/projects/{id}/edit, wenn sich die Leitung ändert
// (projects.Handler.PeopleAllowed, gesetzt in cmd/server/main.go).
func (h *Handler) MayChangeProjectPeople(r *http.Request, id string) bool {
	return !h.projectPeopleLocked(r, id)
}

func (h *Handler) MayClearProjectAsset(r *http.Request, id string) bool {
	return h.mayClearProjectInfra(r, id)
}

func (h *Handler) mayClearProjectInfra(r *http.Request, id string) bool {
	if h.rbac == nil {
		return false
	}
	if all, _ := h.scopeHome(r, "projects.edit"); all {
		return true
	}
	return h.projectKeepsDepartment(r.Context(), id)
}

// ProjectInfraWeb: POST /projects/{id}/infrastructure – ändert nur die Anlage des
// Projekts (Karte „Anlage“ auf der Projektseite). Recht projects.edit für die
// Abteilung des Projekts und – bei einer neuen Anlage – für die Abteilung der
// Anlage; die Anlage bestimmt danach die Abteilung des Projekts.
func (h *Handler) ProjectInfraWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	id := chi.URLParam(r, "id")
	if !uuidInPathRe.MatchString(id) || len(id) != 36 {
		projectInfraMsg(w, r, http.StatusBadRequest, false, tr(lang, "Vorgang nicht gefunden"))
		return
	}
	if !h.hasPermRec(r, "projects.edit", "project", id) {
		projectInfraMsg(w, r, http.StatusForbidden, false, tr(lang, "Keine Berechtigung"))
		return
	}
	_ = r.ParseForm()
	infra := strings.TrimSpace(r.FormValue("infrastructure_id"))
	if infra != "" && (!uuidInPathRe.MatchString(infra) || len(infra) != 36) {
		projectInfraMsg(w, r, http.StatusBadRequest, false, tr(lang, "Diese Anlage gibt es nicht."))
		return
	}
	cur, err := h.projects.GetByID(r.Context(), id)
	if err != nil {
		projectInfraMsg(w, r, http.StatusNotFound, false, tr(lang, "Vorgang nicht gefunden"))
		return
	}
	old := ""
	if cur.InfrastructureID != nil {
		old = *cur.InfrastructureID
	}
	if strings.EqualFold(old, infra) {
		projectInfraMsg(w, r, http.StatusOK, true, tr(lang, "Anlage gespeichert"))
		return
	}
	if infra != "" && !h.assetGuardFor(r, "projects.edit")(infra) {
		projectInfraMsg(w, r, http.StatusForbidden, false, tr(lang, "Keine Berechtigung für diese Anlage."))
		return
	}
	if infra == "" && !h.mayClearProjectInfra(r, id) {
		projectInfraMsg(w, r, http.StatusForbidden, false, tr(lang, "Keine Berechtigung"))
		return
	}
	// nur speichern, wenn die Anlage noch die eben geprüfte ist
	found, err := h.projects.SetInfrastructure(r.Context(), id, cur.InfrastructureID, &infra)
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, projects.ErrInfraChanged):
		projectInfraMsg(w, r, http.StatusConflict, false, tr(lang, "Inzwischen geändert – bitte neu laden"))
		return
	case errors.As(err, &pgErr) && pgErr.Code == "23503": // Fremdschlüssel: Anlage gibt es nicht
		projectInfraMsg(w, r, http.StatusBadRequest, false, tr(lang, "Diese Anlage gibt es nicht."))
		return
	case err != nil:
		componentLog("projekte").Error().Err(err).Str("projekt", id).Msg("anlage speichern")
		projectInfraMsg(w, r, http.StatusInternalServerError, false, tr(lang, "Nicht gespeichert"))
		return
	case !found:
		projectInfraMsg(w, r, http.StatusNotFound, false, tr(lang, "Vorgang nicht gefunden"))
		return
	}
	// Historie mit lesbarem Anlagenpfad statt Kennung
	oldName, newName := h.projectInfraLabel(r.Context(), old), h.projectInfraLabel(r.Context(), infra)
	h.addHistory(r.Context(), "project", id, "update", "infrastructure_id", oldName, newName, "Anlage geändert", getUser(r).ID)
	projectInfraMsg(w, r, http.StatusOK, true, tr(lang, "Anlage gespeichert"))
}

// projectInfraLabel: Anlagenpfad für die Historie (Kennung, wenn der Pfad fehlt).
func (h *Handler) projectInfraLabel(ctx context.Context, id string) string {
	if id == "" || h.db == nil {
		return ""
	}
	if p := h.infraPath(ctx, id); p != "" {
		return p
	}
	return id
}
