package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"pdh/internal/core/users"

	"github.com/go-chi/chi/v5"
)

// Dashboards der Abteilungen (0.82.364, Migration 449): Ein Dashboard gehört einer Abteilung und
// besteht aus Widgets wie die Startseite (Raster-Editor widget_board.go). Es lässt sich als Baustein
// „Dashboard“ in einen Leitstand legen (Rahmen derselben Seite mit ?embed=1) und unter
// /dashboards/<Kennung> öffnen.
//
// Rechte (keine neuen): Anlegen, ändern und löschen darf, wer „Leitstand verwalten“ in der Abteilung
// des Dashboards hat (Abteilungsebene, Abteilungsgrenze des Administrators über hasPermIn). Sehen
// darf es, wer in der Abteilung oder darunter arbeitet oder dort „Leitstand verwalten“ hat. Die
// Widgets laden mit den Rechten der betrachtenden Person – ein Dashboard gibt nie mehr frei, als die
// Person ohnehin sieht. Die Sicht wird bei jedem Aufruf geprüft (Seite, Widget-Fragmente, Baustein im
// Leitstand), nie zwischengespeichert.

const (
	deptDashRef    = "dept_dashboard" // Datensatzart (Abteilung des Dashboards, perm_gate.go)
	maxDeptDashLen = 80
)

// deptDash: ein Dashboard einer Abteilung.
type deptDash struct {
	ID, DepartmentID, DepartmentName, Name string
	Widgets                                []WidgetInstance
}

const deptDashSelect = `SELECT x.id::text, x.department_id::text, d.name, x.name, x.widgets
	FROM department_dashboards x JOIN departments d ON d.id = x.department_id`

func scanDeptDash(s rowScanner) (*deptDash, error) {
	var d deptDash
	var raw []byte
	if err := s.Scan(&d.ID, &d.DepartmentID, &d.DepartmentName, &d.Name, &raw); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(raw, &d.Widgets)
	return &d, nil
}

// deptDashByID: ein Dashboard (nil = unbekannt).
func (h *Handler) deptDashByID(ctx context.Context, id string) *deptDash {
	if h.db == nil || !isUUIDString(id) {
		return nil
	}
	d, err := scanDeptDash(h.db.QueryRow(ctx, deptDashSelect+` WHERE x.id = $1::uuid`, strings.ToLower(id)))
	if err != nil {
		return nil
	}
	return d
}

// deptDashAll: alle Dashboards, nach Abteilung und Name.
func (h *Handler) deptDashAll(ctx context.Context) []*deptDash {
	if h.db == nil {
		return nil
	}
	rows, err := h.db.Query(ctx, deptDashSelect+` ORDER BY lower(d.name), lower(x.name)`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []*deptDash
	for rows.Next() {
		if d, err := scanDeptDash(rows); err == nil {
			out = append(out, d)
		}
	}
	return out
}

// deptDashSee: darf diese Person das Dashboard der Abteilung sehen? Geprüft bei jedem Aufruf.
// Reihenfolge: Abteilungsgrenze eines Administrators mit Stammabteilung (nur mit handelnder Person
// im Kontext, adminActorCtx) → „Leitstand verwalten“ in der Abteilung → Mitglied der Abteilung
// oder einer Unterabteilung.
func (h *Handler) deptDashSee(ctx context.Context, u *users.User, dept string) bool {
	if u == nil || u.ID == "" || h.db == nil || h.rbac == nil || !isUUIDString(dept) {
		return false
	}
	dept = strings.ToLower(dept)
	role := string(u.Role)
	if lim := h.adminHomeDepts(ctx, u.ID, role); len(lim) > 0 && adminHomeMissing(lim, []string{dept}) != "" {
		return false
	}
	if h.rbac.HasPermissionInDepartment(u.ID, role, permLeitstand, []string{dept}) {
		return true
	}
	var ok bool
	err := h.db.QueryRow(ctx, `WITH RECURSIVE sub AS (
			SELECT id FROM departments WHERE id = $1::uuid
			UNION ALL
			SELECT c.id FROM departments c JOIN sub ON c.parent_id = sub.id)
		SELECT EXISTS (SELECT 1 FROM users WHERE id = $2::uuid AND active AND department_id IN (SELECT id FROM sub))`, dept, u.ID).Scan(&ok)
	return err == nil && ok
}

// canEditDeptDash: „Leitstand verwalten“ in der Abteilung des Dashboards; nie in der Kurzsitzung vom
// Leitstand aus (Karte am Bildschirm).
func (h *Handler) canEditDeptDash(r *http.Request, dept string) bool {
	if isBoardVisit(r) || !isUUIDString(dept) || !h.hasPerm(r, permLeitstand) {
		return false
	}
	return h.hasPermIn(r, permLeitstand, []string{strings.ToLower(dept)})
}

// deptDashDefs: Katalog der Widgets eines Abteilungs-Dashboards – wie die Übersichten der Bereiche,
// ohne den persönlichen Notizzettel (das Dashboard gehört allen, die es sehen).
var deptDashDefs = func() []WidgetDef {
	var out []WidgetDef
	for _, d := range overviewDefs {
		if d.Type != "note" {
			out = append(out, d)
		}
	}
	return out
}()

// deptDashBoard: das Raster eines Dashboards (widget_board.go) – die Zusammenstellung gilt für alle.
func deptDashBoard(id string) widgetBoard {
	return widgetBoard{
		Key:        "dept-dash",
		Base:       "/dashboards/" + id,
		Defs:       deptDashDefs,
		Categories: widgetCategories,
		Default:    func() []WidgetInstance { return nil },
		Load: func(h *Handler, ctx context.Context, _ string) []WidgetInstance {
			if d := h.deptDashByID(ctx, id); d != nil {
				return layoutWidgets(d.Widgets)
			}
			return nil
		},
		Store: func(h *Handler, ctx context.Context, _ string, list []WidgetInstance) error {
			if list == nil {
				list = []WidgetInstance{} // zurücksetzen = leeres Dashboard
			}
			data, _ := json.Marshal(list)
			tag, err := h.db.Exec(ctx, `UPDATE department_dashboards SET widgets = $1::jsonb, updated_at = NOW() WHERE id = $2::uuid`, string(data), id)
			if err == nil && tag.RowsAffected() == 0 {
				err = errOverviewNotSaved
			}
			return err
		},
	}
}

func (h *Handler) deptDashFromReq(r *http.Request) *deptDash {
	return h.deptDashByID(r.Context(), chi.URLParam(r, "did"))
}

// deptDashDenied: Antwort ohne Sicht – kein Inhalt, keine Angabe, ob es das Dashboard gibt.
func (h *Handler) deptDashDenied(w http.ResponseWriter, r *http.Request) {
	http.Error(w, tr(h.requestLang(r), "Kein Zugriff auf dieses Dashboard."), http.StatusForbidden)
}

// DeptDashData: Seite eines Abteilungs-Dashboards (Vorlage dept_dashboard).
type DeptDashData struct {
	BaseData
	Dash          *deptDash
	Widgets       []DashboardWidgetView
	WidgetCatalog []WidgetCatalogGroup
	WatchBoards   []watchBoard
	ProjectOpts   []UserOption
	WidgetBase    string
	Editing       bool
}

// DeptDashPage: GET /dashboards/{did} (?bearbeiten=1 = Raster bearbeiten, ?embed=1 = ohne Rahmen).
func (h *Handler) DeptDashPage(w http.ResponseWriter, r *http.Request) {
	d := h.deptDashFromReq(r)
	if d == nil || isBoardVisit(r) || !h.deptDashSee(r.Context(), getUser(r), d.DepartmentID) {
		h.deptDashDenied(w, r)
		return
	}
	canEdit := h.canEditDeptDash(r, d.DepartmentID)
	editing := canEdit && r.URL.Query().Get("bearbeiten") == "1"
	b := h.baseData(r, "leitstand", d.Name, "")
	b.Title = d.Name
	b.Leit = leitBand{Raster: canEdit, Editing: editing, DashID: d.ID}
	b.Ribbon = ribbonFor(&b)
	wb := deptDashBoard(d.ID)
	data := DeptDashData{BaseData: b, Dash: d, WidgetBase: wb.Base, Editing: editing}
	data.Widgets, data.WidgetCatalog, _ = h.widgetViewsFor(r, wb, h.canFn(r))
	if !editing {
		data.WidgetCatalog = nil
	} else {
		if h.canViewInfra(r) {
			data.WatchBoards = h.watchBoards(r.Context(), getUser(r).ID, h.canManageWatch(r))
		}
		data.ProjectOpts = h.timelineProjectOptions(r)
	}
	h.render(w, "dept_dashboard", data)
}

// DeptDashWidgetWeb: GET /dashboards/{did}/w/{id} – Inhalt eines Widgets mit den Rechten der Person.
func (h *Handler) DeptDashWidgetWeb(w http.ResponseWriter, r *http.Request) {
	d := h.deptDashFromReq(r)
	if d == nil || isBoardVisit(r) || !h.deptDashSee(r.Context(), getUser(r), d.DepartmentID) {
		h.deptDashDenied(w, r)
		return
	}
	h.widgetFragment(w, r, deptDashBoard(d.ID), h.canFn(r))
}

// DeptDashSaveWeb: POST /dashboards/{did}/widgets – Zusammenstellung speichern ({"reset":true} = leeren).
func (h *Handler) DeptDashSaveWeb(w http.ResponseWriter, r *http.Request) {
	d := h.deptDashFromReq(r)
	if d == nil || !h.canEditDeptDash(r, d.DepartmentID) {
		writeJSON(w, http.StatusForbidden, map[string]any{"success": false, "error": tr(h.requestLang(r), "Keine Berechtigung.")})
		return
	}
	h.widgetsSave(w, r, deptDashBoard(d.ID))
}

func deptDashBack(w http.ResponseWriter, r *http.Request, to, key, msg string) {
	http.Redirect(w, r, to+"?"+key+"="+url.QueryEscape(msg), http.StatusSeeOther)
}

// DeptDashCreateWeb: POST /dashboards/new (name, department_id).
func (h *Handler) DeptDashCreateWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	_ = r.ParseForm()
	name := strings.TrimSpace(r.FormValue("name"))
	dept := strings.ToLower(strings.TrimSpace(r.FormValue("department_id")))
	switch {
	case !h.canEditDeptDash(r, dept):
		deptDashBack(w, r, "/leitstaende", "error", tr(lang, "Für diese Abteilung darfst du kein Dashboard anlegen."))
		return
	case name == "" || len([]rune(name)) > maxDeptDashLen:
		deptDashBack(w, r, "/leitstaende", "error", tr(lang, "Der Name fehlt oder ist zu lang (höchstens 80 Zeichen)."))
		return
	}
	var id string
	err := h.db.QueryRow(r.Context(), `INSERT INTO department_dashboards (department_id, name, created_by)
		SELECT d.id, $2, $3::uuid FROM departments d WHERE d.id = $1::uuid RETURNING id::text`, dept, name, getUser(r).ID).Scan(&id)
	if err != nil {
		msg := tr(lang, "Nicht gespeichert.")
		if strings.Contains(err.Error(), "department_dashboards_department_id_name_key") {
			msg = tr(lang, "In dieser Abteilung gibt es schon ein Dashboard mit diesem Namen.")
		}
		deptDashBack(w, r, "/leitstaende", "error", msg)
		return
	}
	componentLog("leitstand").Info().Str("dashboard", id).Str("user", getUser(r).ID).Msg("abteilungs-dashboard angelegt")
	http.Redirect(w, r, "/dashboards/"+id+"?bearbeiten=1", http.StatusSeeOther)
}

// DeptDashRenameWeb: POST /dashboards/{did}/rename (name).
func (h *Handler) DeptDashRenameWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	d := h.deptDashFromReq(r)
	if d == nil || !h.canEditDeptDash(r, d.DepartmentID) {
		deptDashBack(w, r, "/leitstaende", "error", tr(lang, "Keine Berechtigung."))
		return
	}
	_ = r.ParseForm()
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" || len([]rune(name)) > maxDeptDashLen {
		deptDashBack(w, r, "/leitstaende", "error", tr(lang, "Der Name fehlt oder ist zu lang (höchstens 80 Zeichen)."))
		return
	}
	if _, err := h.db.Exec(r.Context(), `UPDATE department_dashboards SET name = $1, updated_at = NOW() WHERE id = $2::uuid`, name, d.ID); err != nil {
		msg := tr(lang, "Nicht gespeichert.")
		if strings.Contains(err.Error(), "department_dashboards_department_id_name_key") {
			msg = tr(lang, "In dieser Abteilung gibt es schon ein Dashboard mit diesem Namen.")
		}
		deptDashBack(w, r, "/leitstaende", "error", msg)
		return
	}
	deptDashBack(w, r, "/leitstaende", "notice", tr(lang, "Dashboard umbenannt."))
}

// DeptDashDeleteWeb: POST /dashboards/{did}/delete – Bausteine im Leitstand zeigen danach „nicht mehr vorhanden“.
func (h *Handler) DeptDashDeleteWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	d := h.deptDashFromReq(r)
	if d == nil || !h.canEditDeptDash(r, d.DepartmentID) {
		deptDashBack(w, r, "/leitstaende", "error", tr(lang, "Keine Berechtigung."))
		return
	}
	if _, err := h.db.Exec(r.Context(), `DELETE FROM department_dashboards WHERE id = $1::uuid`, d.ID); err != nil {
		deptDashBack(w, r, "/leitstaende", "error", tr(lang, "Nicht gespeichert."))
		return
	}
	componentLog("leitstand").Info().Str("dashboard", d.ID).Str("user", getUser(r).ID).Msg("abteilungs-dashboard gelöscht")
	deptDashBack(w, r, "/leitstaende", "notice", tr(lang, "Dashboard gelöscht."))
}

// ── Baustein „Dashboard“ im Leitstand ───────────────────────────

// Zustände des Bausteins.
const (
	dashOK       = "ok"       // Rahmen zeigen
	dashUnset    = "unset"    // noch kein Dashboard gewählt
	dashGone     = "gone"     // das gewählte Dashboard gibt es nicht mehr
	dashNoAccess = "noaccess" // die betrachtende Person darf es nicht sehen (oder ist nicht angemeldet)
)

type dashBlockData struct {
	State, Src string
}

// dashBlockState: Zustand des Bausteins für die betrachtende Person – bei jedem Aufbau der Seite
// geprüft. Gäste, Wandbildschirme ohne Anmeldung und die Kurzsitzung per Karte sehen nie Inhalt.
func (h *Handler) dashBlockState(r *http.Request, cfg map[string]string, loggedIn bool) dashBlockData {
	id := strings.ToLower(cfg["dash"])
	if !isUUIDString(id) {
		return dashBlockData{State: dashUnset}
	}
	u := h.sessionUser(r)
	if !loggedIn || u == nil {
		return dashBlockData{State: dashNoAccess}
	}
	ctx := adminActorCtx(r, u)
	d := h.deptDashByID(ctx, id)
	if d == nil {
		return dashBlockData{State: dashGone}
	}
	if !h.deptDashSee(ctx, u, d.DepartmentID) {
		return dashBlockData{State: dashNoAccess}
	}
	// Eigene Seite des PDH ohne Rahmen (?embed=1); sie prüft die Sicht noch einmal (DeptDashPage).
	return dashBlockData{State: dashOK, Src: "/dashboards/" + id + "?embed=1"}
}

// dashBlockHeight: Höhe des Rahmens in Pixeln aus der Einstellung (Vorgabe 480).
func dashBlockHeight(cfg map[string]string) int {
	if n, err := strconv.Atoi(cfg["height"]); err == nil && n > 0 {
		return n
	}
	return 480
}

// dashGroup: Auswahl im Editor, nach Abteilung gruppiert.
type dashGroup struct {
	Dept  string
	Items []*deptDash
}

// dashChoices: die Dashboards, die diese Person sehen darf, nach Abteilung gruppiert. cur = das
// bisher gewählte Dashboard, das (wenn nicht sichtbar) als „kein Zugriff“ erhalten bleibt.
func (h *Handler) dashChoices(ctx context.Context, u *users.User) []dashGroup {
	var groups []dashGroup
	idx := map[string]int{}
	for _, d := range h.deptDashAll(ctx) {
		if !h.deptDashSee(ctx, u, d.DepartmentID) {
			continue
		}
		i, ok := idx[d.DepartmentID]
		if !ok {
			i = len(groups)
			idx[d.DepartmentID] = i
			groups = append(groups, dashGroup{Dept: d.DepartmentName})
		}
		groups[i].Items = append(groups[i].Items, d)
	}
	sort.SliceStable(groups, func(a, b int) bool { return strings.ToLower(groups[a].Dept) < strings.ToLower(groups[b].Dept) })
	return groups
}

// dashBlocksFilter: wer den Leitstand bearbeitet, darf nur Dashboards wählen, die er selbst sehen darf.
// Eine Wahl, die schon vorher so gespeichert war (von jemandem mit weiterer Sicht), bleibt; jede neue,
// unbekannte oder nicht sichtbare Wahl entfällt.
func (h *Handler) dashBlocksFilter(r *http.Request, blocks, old []BoardBlock) []BoardBlock {
	was := map[string]string{}
	for _, o := range old {
		if o.Type == "dashboard" {
			was[o.ID] = o.Config["dash"]
		}
	}
	u := getUser(r)
	for i, b := range blocks {
		id := b.Config["dash"]
		if b.Type != "dashboard" || id == "" || was[b.ID] == id {
			continue
		}
		if d := h.deptDashByID(r.Context(), id); d == nil || !h.deptDashSee(r.Context(), u, d.DepartmentID) {
			cfg := map[string]string{}
			for k, v := range b.Config {
				if k != "dash" {
					cfg[k] = v
				}
			}
			blocks[i].Config = cfg
		}
	}
	return blocks
}

// keepOpaqueConfig: Die Verwaltungsseite /leitstaende/{id} kennt die Einstellungen der Bausteine
// „Grafana“ und „Dashboard“ nicht und sendet sie nicht mit: sie bleiben aus dem gespeicherten Stand
// (nur die Überschrift gilt von der Seite).
func keepOpaqueConfig(old, sent []BoardBlock) []BoardBlock {
	byID := map[string]BoardBlock{}
	for _, b := range old {
		byID[b.ID] = b
	}
	for i, b := range sent {
		if b.Type != "grafana" && b.Type != "dashboard" {
			continue
		}
		o, ok := byID[b.ID]
		if !ok || o.Type != b.Type {
			continue
		}
		cfg := map[string]string{}
		for k, v := range o.Config {
			cfg[k] = v
		}
		delete(cfg, "title")
		if t := b.Config["title"]; t != "" {
			cfg["title"] = t
		}
		sent[i].Config = cfg
	}
	return sent
}
