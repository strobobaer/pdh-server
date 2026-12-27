package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/users"

	"github.com/go-chi/chi/v5"
)

// Mehrere Leitstände (Migration 145): Jeder Leitstand ist aus Bausteinen
// zusammengestellt (wie das Dashboard) und kann einer Abteilung, einer
// Gruppe/einem Team zugeordnet sein – dann zeigt er nur deren Vorgänge.
// Welcher Leitstand erscheint:
//   - angemeldet: am Terminal direkt gewählt (users.leitstand_id) → über
//     eine Gruppe → über die Abteilung → Standard-Leitstand,
//   - ohne Anmeldung: der zuletzt an diesem Gerät über /global/b/<adresse>
//     geöffnete (Cookie) → Standard-Leitstand.
// Ein Leitstand kann nach einer Zeit zum nächsten weiterblättern und Knöpfe
// zu anderen Leitständen zeigen. Verwaltung: /leitstaende (leitstand.manage).

const (
	permLeitstand    = "leitstand.manage"
	leitstandCookie  = "pdh_leitstand"
	maxBoardBlocks   = gridMaxTiles // 40 wie die Startseite (Entwurf 13.1)
	minRotateSeconds = 10
	maxRotateSeconds = 3600
)

var leitstandSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,58}$`)

// boardTypes: Vorgangsarten im Leitstand (Reihenfolge der Auswahl).
var boardTypes = []struct{ Key, Label string }{
	{"fault", "Störungen"}, {"ticket", "Tickets"}, {"maintenance", "Wartung"}, {"task", "Aufgaben"},
}

// BoardBlock: ein Baustein eines Leitstands.
type BoardBlock struct {
	ID     string            `json:"id"`
	Type   string            `json:"type"`
	Size   int               `json:"size"`
	Config map[string]string `json:"config,omitempty"`
	// Lage im Zwölf-Spalten-Raster wie die Startseite (leitstand_raster.go); fehlt sie (alte
	// Stände), gilt Size und der Baustein wird gepackt.
	Col    int `json:"col,omitempty"`
	Row    int `json:"row,omitempty"`
	Span   int `json:"span,omitempty"`
	Height int `json:"height,omitempty"`
}

// boardBlockDef: Eintrag im Baustein-Katalog.
type boardBlockDef struct {
	Type, Name, Icon, Desc string
	Size                   int
	Single                 bool   // höchstens einmal (feste Element-IDs der Seite)
	Config                 string // "" | "text" | "boards" | "url" | "docs"
}

var boardBlockDefs = []boardBlockDef{
	{"create", "Neu anlegen", "ti-plus", "Große Knöpfe: Störung und Ticket melden (mit Recht auch Aufgabe, Wartung)", 4, true, ""},
	{"vorgaenge", "Vorgänge", "ti-layout-grid", "Offene Vorgänge als Kacheln oder Tabelle – annehmen, fertig melden, öffnen", 4, true, ""},
	{"zeitstrahl", "Zeitstrahl", "ti-timeline", "Offene Vorgänge mit Termin", 4, true, ""},
	{"kennzahlen", "Kennzahlen", "ti-chart-bar", "Offen je Art, überfällig, ohne Zuständigen", 4, false, ""},
	{"stoerungen", "Aktuelle Störungen", "", "Die neuesten offenen Störungen", 2, false, ""},
	{"wartung", "Fällige Wartung", "", "Wartungen, die heute fällig oder überfällig sind", 2, false, ""},
	{"schichtplan", "Schichtplan", "ti-calendar-week", "Schichtplan wie im Planer: Schichten × Tage mit Namen, darunter Sonderdienste und Bereitschaft (mit Telefon) – Woche und Modell oben wählen", 4, false, ""},
	{"kalender", "Kalender", "ti-calendar", "Kalender wie unter Übersicht → Kalender: Personen × Tage mit Schichten, Bereitschaft, Abwesenheit und fälligen Vorgängen, Auswahl oben im Baustein", 4, false, ""},
	{"hinweis", "Hinweistext", "ti-info-circle", "Freier Text, z. B. Ansprechpartner, Schichtinfo oder Sicherheitshinweis", 2, false, "text"},
	{"links", "Andere Leitstände", "ti-arrows-exchange", "Knöpfe, die andere Leitstände öffnen", 2, false, "boards"},
	{"dokumente", "Dokumente", "ti-files", "Bilder, PDF, Word- und Excel-Dateien anzeigen – mehrere wechseln sich ab, z. B. Arbeitsanweisungen oder Aushänge", 2, false, "docs"},
	{"grafana", "Grafana", "ti-chart-line", "Ein Grafana-Dashboard oder einzelnes Panel eingebettet (nur für angemeldete Personen mit Recht „Statistik ansehen“)", 2, false, "grafana"},
	{"dashboard", "Dashboard", "ti-layout-dashboard", "Ein Dashboard einer Abteilung als Seite im Leitstand – jede Person sieht es mit ihren eigenen Rechten, wer es nicht sehen darf, bekommt nur einen Hinweis", 4, false, "dashboard"},
	{"webseite", "Webseite", "ti-world-www", "Externe Seite eingebettet, z. B. Anlagenvisualisierung, Wetter oder Intranet (die Seite muss das Einbetten erlauben)", 4, false, "url"},
}

// boardEmbedURL: nur http(s)-Adressen oder eigene Seiten ("/…") einbetten.
func boardEmbedURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) > 2000 {
		return ""
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return u.String()
}

func boardBlockDefFor(t string) (boardBlockDef, bool) {
	for _, d := range boardBlockDefsIcons() {
		if d.Type == t {
			return d, true
		}
	}
	return boardBlockDef{}, false
}

// defaultBoardBlocks: Aufbau wie der bisherige Leitstand.
func defaultBoardBlocks() []BoardBlock {
	return []BoardBlock{{ID: "s1", Type: "create", Size: 4}, {ID: "s2", Type: "vorgaenge", Size: 4}, {ID: "s3", Type: "zeitstrahl", Size: 4}}
}

// sanitizeBoardBlocks prüft eine gesendete Zusammenstellung.
func sanitizeBoardBlocks(in []BoardBlock) []BoardBlock {
	seen, single := map[string]bool{}, map[string]bool{}
	var out []BoardBlock
	for i, b := range in {
		if len(out) >= maxBoardBlocks {
			break
		}
		d, ok := boardBlockDefFor(b.Type)
		if !ok || (d.Single && single[d.Type]) {
			continue
		}
		single[d.Type] = true
		if b.ID == "" || len(b.ID) > 40 || seen[b.ID] {
			b.ID = fmt.Sprintf("b%d%d", time.Now().UnixNano()%1e9, i)
		}
		seen[b.ID] = true
		if b.Size < 1 || b.Size > 4 {
			b.Size = d.Size
		}
		cfg := map[string]string{}
		switch d.Config {
		case "text":
			t := strings.TrimSpace(b.Config["text"])
			if r := []rune(t); len(r) > 1000 {
				t = string(r[:1000])
			}
			cfg["text"] = t
		case "boards":
			var ids []string
			for _, s := range strings.Split(b.Config["boards"], ",") {
				if s = strings.TrimSpace(s); leitstandSlugRe.MatchString(s) {
					ids = append(ids, s)
				}
			}
			cfg["boards"] = strings.Join(ids, ",")
		case "docs":
			cleanDocConfig(b.Config, cfg)
		case "grafana":
			grafanaCleanConfig(b.Config, cfg)
			// Höhe in Pixeln, 150–2000 (wie „Webseite“)
			if hgt, err := strconv.Atoi(strings.TrimSpace(b.Config["height"])); err == nil {
				cfg["height"] = strconv.Itoa(min(max(hgt, 150), 2000))
			}
		case "dashboard":
			if id := strings.ToLower(strings.TrimSpace(b.Config["dash"])); isUUIDString(id) {
				cfg["dash"] = id
			}
			if hgt, err := strconv.Atoi(strings.TrimSpace(b.Config["height"])); err == nil {
				cfg["height"] = strconv.Itoa(min(max(hgt, 150), 2000))
			}
		case "url":
			if u := boardEmbedURL(b.Config["url"]); u != "" {
				cfg["url"] = u
			}
			// Höhe in Pixeln, 150–2000
			if hgt, err := strconv.Atoi(strings.TrimSpace(b.Config["height"])); err == nil {
				cfg["height"] = strconv.Itoa(min(max(hgt, 150), 2000))
			}
			if n, err := strconv.Atoi(strings.TrimSpace(b.Config["reload"])); err == nil && n > 0 {
				cfg["reload"] = strconv.Itoa(min(max(n, 1), 1440))
			}
		}
		if t := strings.TrimSpace(b.Config["title"]); t != "" {
			if r := []rune(t); len(r) > 60 {
				t = string(r[:60])
			}
			cfg["title"] = t
		}
		if len(cfg) > 0 {
			b.Config = cfg
		} else {
			b.Config = nil
		}
		out = append(out, b)
	}
	return layoutBoardBlocks(out) // Lage im Raster prüfen, einrasten, Lücken schließen
}

// leitstand: ein Leitstand samt Anzeigenamen der Zuordnung.
type leitstand struct {
	ID, Slug, Name, Subtitle  string
	IsDefault, Active         bool
	DepartmentID, GroupID     string
	DepartmentName, GroupName string
	Types                     []string
	Blocks                    []BoardBlock
	RotateSeconds             int
	RotateNext                string // ID
	RotateNextSlug            string
	RotateNextName            string
	RotateGrafana             []string // Grafana-Dashboards als Stationen beim Weiterblättern (leitstand_grafana.go)
	Terminals                 int      // direkt zugeordnete Terminals
}

// HasType: zeigt der Leitstand diese Vorgangsart?
func (b *leitstand) HasType(t string) bool {
	for _, x := range b.Types {
		if x == t {
			return true
		}
	}
	return false
}

// HasBlock: enthält der Leitstand diesen Baustein?
func (b *leitstand) HasBlock(t string) bool {
	for _, x := range b.Blocks {
		if x.Type == t {
			return true
		}
	}
	return false
}

// Scope: Kurztext der Zuordnung für Listen.
func (b *leitstand) Scope() string {
	var parts []string
	if b.DepartmentName != "" {
		parts = append(parts, "Abteilung "+b.DepartmentName)
	}
	if b.GroupName != "" {
		parts = append(parts, "Gruppe "+b.GroupName)
	}
	if len(parts) == 0 {
		return "alle Vorgänge"
	}
	return strings.Join(parts, " · ")
}

const leitstandSelect = `SELECT l.id::text, l.slug, l.name, l.subtitle, l.is_default, l.active,
	COALESCE(l.department_id::text, ''), COALESCE(l.group_id::text, ''), COALESCE(d.name, ''), COALESCE(g.name, ''),
	l.types, l.blocks, l.rotate_seconds, COALESCE(l.rotate_next::text, ''), COALESCE(n.slug, ''), COALESCE(n.name, ''), l.rotate_grafana,
	(SELECT COUNT(*) FROM users u WHERE u.leitstand_id = l.id AND u.active)
	FROM leitstaende l
	LEFT JOIN departments d ON d.id = l.department_id
	LEFT JOIN user_groups g ON g.id = l.group_id
	LEFT JOIN leitstaende n ON n.id = l.rotate_next`

func scanLeitstand(s rowScanner) (*leitstand, error) {
	var b leitstand
	var types string
	var blocks []byte
	var grafana string
	if err := s.Scan(&b.ID, &b.Slug, &b.Name, &b.Subtitle, &b.IsDefault, &b.Active, &b.DepartmentID, &b.GroupID,
		&b.DepartmentName, &b.GroupName, &types, &blocks, &b.RotateSeconds, &b.RotateNext, &b.RotateNextSlug, &b.RotateNextName, &grafana, &b.Terminals); err != nil {
		return nil, err
	}
	for _, t := range strings.Split(types, ",") {
		if t = strings.TrimSpace(t); t != "" {
			b.Types = append(b.Types, t)
		}
	}
	_ = json.Unmarshal(blocks, &b.Blocks)
	b.Blocks = sanitizeBoardBlocks(b.Blocks)
	for _, g := range strings.Split(grafana, ",") {
		if g = strings.TrimSpace(g); g != "" {
			b.RotateGrafana = append(b.RotateGrafana, g)
		}
	}
	return &b, nil
}

func (h *Handler) leitstandWhere(ctx context.Context, where string, args ...any) *leitstand {
	if h.db == nil {
		return nil
	}
	b, err := scanLeitstand(h.db.QueryRow(ctx, leitstandSelect+" WHERE "+where+" LIMIT 1", args...))
	if err != nil {
		return nil
	}
	return b
}

// defaultLeitstand: Standard-Leitstand; fehlt er (alte Datenbank), ein
// Ersatz mit dem bisherigen Aufbau.
func (h *Handler) defaultLeitstand(ctx context.Context) *leitstand {
	if b := h.leitstandWhere(ctx, "l.is_default"); b != nil {
		return b
	}
	return &leitstand{Slug: "standard", Name: globalDashboardDefaultTitle, Subtitle: globalDashboardDefaultSubtitle, IsDefault: true, Active: true,
		Types: []string{"fault", "ticket", "maintenance", "task"}, Blocks: defaultBoardBlocks()}
}

// listLeitstaende: alle Leitstände, der Standard zuerst.
func (h *Handler) listLeitstaende(ctx context.Context) []*leitstand {
	if h.db == nil {
		return nil
	}
	rows, err := h.db.Query(ctx, leitstandSelect+" ORDER BY l.is_default DESC, lower(l.name)")
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []*leitstand
	for rows.Next() {
		if b, err := scanLeitstand(rows); err == nil {
			out = append(out, b)
		}
	}
	return out
}

// leitstandForUser: eigener Leitstand einer Person (nil = Standard).
// Reihenfolge: direkt gewählt → Gruppe → Abteilung (nächste Ebene zuerst).
func (h *Handler) leitstandForUser(ctx context.Context, u *users.User) *leitstand {
	if u == nil || u.ID == "" || h.db == nil {
		return nil
	}
	if b := h.leitstandWhere(ctx, `l.active AND l.id = (SELECT leitstand_id FROM users WHERE id = $1::uuid)`, u.ID); b != nil {
		return b
	}
	if b := h.leitstandWhere(ctx, `l.active AND NOT l.is_default AND l.group_id IN (SELECT group_id FROM user_group_members WHERE user_id = $1::uuid)
		ORDER BY lower(l.name)`, u.ID); b != nil {
		return b
	}
	return h.leitstandWhere(ctx, `l.active AND NOT l.is_default AND l.department_id IN (
		WITH RECURSIVE up AS (
			SELECT d.id, d.parent_id, 0 AS depth FROM departments d WHERE d.id = (SELECT department_id FROM users WHERE id = $1::uuid)
			UNION ALL
			SELECT p.id, p.parent_id, up.depth + 1 FROM up JOIN departments p ON p.id = up.parent_id WHERE up.depth < 50
		) SELECT id FROM up)
		ORDER BY (SELECT depth FROM (WITH RECURSIVE up2 AS (
			SELECT d.id, d.parent_id, 0 AS depth FROM departments d WHERE d.id = (SELECT department_id FROM users WHERE id = $1::uuid)
			UNION ALL
			SELECT p.id, p.parent_id, up2.depth + 1 FROM up2 JOIN departments p ON p.id = up2.parent_id WHERE up2.depth < 50
		) SELECT id, depth FROM up2) x WHERE x.id = l.department_id)`, u.ID)
}

// resolveLeitstand: Leitstand für /global/ (siehe Kopf der Datei).
func (h *Handler) resolveLeitstand(r *http.Request) *leitstand {
	ctx := r.Context()
	if u := h.sessionUser(r); u != nil && !isBoardVisit(r) {
		if b := h.leitstandForUser(ctx, u); b != nil {
			return b
		}
		return h.defaultLeitstand(ctx)
	}
	if c, err := r.Cookie(leitstandCookie); err == nil && leitstandSlugRe.MatchString(c.Value) {
		if b := h.leitstandWhere(ctx, "l.active AND l.slug = $1", c.Value); b != nil {
			return b
		}
	}
	return h.defaultLeitstand(ctx)
}

// boardBySlug: Leitstand zur Adresse (inaktive nur für Verwalter, zur Vorschau).
func (h *Handler) boardBySlug(r *http.Request, slug string) *leitstand {
	if !leitstandSlugRe.MatchString(slug) {
		return nil
	}
	b := h.leitstandWhere(r.Context(), "l.slug = $1", slug)
	if b == nil || (!b.Active && !b.IsDefault && !h.canManageLeitstand(r)) {
		return nil
	}
	return b
}

// canManageLeitstand: Recht „Leitstand verwalten“ – auch auf den
// öffentlichen Leitstand-Seiten (ausserhalb von authMiddleware).
func (h *Handler) canManageLeitstand(r *http.Request) bool {
	if u := getUser(r); u.ID != "" {
		return h.hasPerm(r, permLeitstand)
	}
	u := h.sessionUser(r)
	return u != nil && h.rbac != nil && h.rbac.HasPermissionForUser(u.ID, string(u.Role), permLeitstand)
}

// boardAllowedIDs: sichtbare Vorgänge eines zugeordneten Leitstands je Art
// (nil = keine Einschränkung). Abteilung: Anlage in der Abteilung (oder
// Unterabteilung), zugewiesen an eine ihrer Gruppen oder an eine Person der
// Abteilung. Gruppe: zugewiesen an die Gruppe oder eines ihrer Mitglieder.
func (h *Handler) boardAllowedIDs(ctx context.Context, b *leitstand) map[string]map[string]bool {
	if b == nil || (b.DepartmentID == "" && b.GroupID == "") || h.db == nil {
		return nil
	}
	cond := func(alias string, task bool) string {
		person := alias + ".assigned_to"
		if task {
			person = "ANY(SELECT ta.user_id FROM task_assignees ta WHERE ta.task_id = " + alias + ".id)"
		}
		var parts []string
		if b.DepartmentID != "" {
			inPerson := person + " IN (SELECT u.id FROM users u WHERE u.department_id IN (SELECT id FROM sub))"
			if task {
				inPerson = "EXISTS (SELECT 1 FROM task_assignees ta JOIN users u ON u.id = ta.user_id WHERE ta.task_id = " + alias + ".id AND u.department_id IN (SELECT id FROM sub))"
			}
			parts = append(parts,
				"EXISTS (SELECT 1 FROM infrastructure_department idp WHERE idp.infrastructure_id = "+alias+".infrastructure_id AND idp.department_id IN (SELECT id FROM sub))",
				alias+".assigned_group_id IN (SELECT ug.id FROM user_groups ug WHERE ug.department_id IN (SELECT id FROM sub))",
				inPerson)
		}
		if b.GroupID != "" {
			inMember := person + " IN (SELECT gm.user_id FROM user_group_members gm WHERE gm.group_id = (SELECT grp FROM p))"
			if task {
				inMember = "EXISTS (SELECT 1 FROM task_assignees ta WHERE ta.task_id = " + alias + ".id AND ta.user_id IN (SELECT gm.user_id FROM user_group_members gm WHERE gm.group_id = (SELECT grp FROM p)))"
			}
			parts = append(parts, alias+".assigned_group_id = (SELECT grp FROM p)", inMember)
		}
		return "(" + strings.Join(parts, " OR ") + ")"
	}
	dept, group := any(nil), any(nil)
	if b.DepartmentID != "" {
		dept = b.DepartmentID
	}
	if b.GroupID != "" {
		group = b.GroupID
	}
	q := `WITH RECURSIVE p AS (SELECT $1::uuid AS dept, $2::uuid AS grp), sub AS (
			SELECT id FROM departments WHERE id = (SELECT dept FROM p)
			UNION ALL
			SELECT c.id FROM departments c JOIN sub ON c.parent_id = sub.id
		)
		SELECT 'fault', f.id::text FROM faults f WHERE f.archived_at IS NULL AND ` + cond("f", false) + `
		UNION ALL SELECT 'ticket', t.id::text FROM tickets t WHERE t.archived_at IS NULL AND ` + cond("t", false) + `
		UNION ALL SELECT 'maintenance', m.id::text FROM maintenance_tasks m WHERE m.archived_at IS NULL AND ` + cond("m", false) + `
		UNION ALL SELECT 'task', k.id::text FROM tasks k WHERE k.archived_at IS NULL AND ` + cond("k", true) + `
		UNION ALL SELECT 'project', p.id::text FROM projects p WHERE ` + cond("p", false) + `
		UNION ALL SELECT 'maintenance_planned', w.id::text FROM (SELECT v.id, mp.infrastructure_id, v.assigned_to, v.assigned_group_id
			FROM maintenance_visits v JOIN maintenance_plans mp ON mp.id = v.plan_id WHERE v.state <> 'ordered') w WHERE ` + cond("w", false)
	out := map[string]map[string]bool{"fault": {}, "ticket": {}, "maintenance": {}, "task": {}, "project": {}, "maintenance_planned": {}}
	rows, err := h.db.Query(ctx, q, dept, group)
	if err != nil {
		componentLog("leitstand").Error().Err(err).Str("leitstand", b.Slug).Msg("vorgänge des leitstands ermitteln")
		return out // im Fehlerfall lieber nichts als alles zeigen
	}
	defer rows.Close()
	for rows.Next() {
		var kind, id string
		if rows.Scan(&kind, &id) == nil {
			out[kind][id] = true
		}
	}
	return out
}

// ── Verwaltung /leitstaende ─────────────────────────────────────

// LeitstaendePageData: Liste und Bearbeiten.
type LeitstaendePageData struct {
	BaseData
	Boards      []*leitstand
	Edit        *leitstand // nil = Liste
	IsNew       bool
	BlockDefs   []boardBlockDef
	BlocksJSON  string
	Types       []struct{ Key, Label string }
	Departments []deptView
	Groups      []UserOption
	Grafana     []grafanaDashboard // zur Auswahl beim Weiterblättern (nur mit Recht „Statistik ansehen“)
	GrafanaNew  []grafanaFound     // in Grafana neu, noch nicht in der Statistik – beim Speichern übernommen
	Notice      string
	Error       string
	Editable    map[string]bool // Leitstände, die die Person bearbeiten und löschen darf (Abteilung, W1)
	CanDelete   bool            // Bearbeiten-Ansicht: Löschen erlaubt (nicht der Standard, Recht wie LeitstandDeleteWeb)
	// Dashboards der Abteilungen (dept_dashboards.go): nur Liste, nur was die Person sehen darf
	Dashboards   []*deptDash
	DashEditable map[string]bool // Dashboards, die die Person ändern und löschen darf
	DashDepts    []deptView      // Abteilungen, in denen die Person Dashboards anlegen darf
}

func (h *Handler) LeitstaendePage(w http.ResponseWriter, r *http.Request) {
	if !h.canManageLeitstand(r) {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	ctx := r.Context()
	d := LeitstaendePageData{
		BaseData: h.baseData(r, "leitstaende", "Leitstände", "Leitstände"),
		Boards:   h.listLeitstaende(ctx),
		Notice:   r.URL.Query().Get("notice"),
		Error:    r.URL.Query().Get("error"),
		Editable: map[string]bool{},
	}
	for _, b := range d.Boards {
		if h.canEditLeitstandRaster(r, b) {
			d.Editable[b.ID] = true
		}
	}
	if chi.URLParam(r, "id") == "" { // Liste: darunter die Dashboards der Abteilungen
		d.DashEditable = map[string]bool{}
		u := getUser(r)
		for _, x := range h.deptDashAll(ctx) {
			if h.deptDashSee(ctx, u, x.DepartmentID) {
				d.Dashboards = append(d.Dashboards, x)
				d.DashEditable[x.ID] = h.canEditDeptDash(r, x.DepartmentID)
			}
		}
		for _, dp := range h.loadDepartments(ctx) {
			if h.canEditDeptDash(r, dp.ID) {
				d.DashDepts = append(d.DashDepts, dp)
			}
		}
	}
	if id := chi.URLParam(r, "id"); id != "" {
		if id == "new" {
			d.IsNew = true
			d.Edit = &leitstand{Active: true, Types: []string{"fault", "ticket", "maintenance", "task"}, Blocks: defaultBoardBlocks()}
		} else {
			for _, b := range d.Boards {
				if b.ID == id {
					d.Edit = b
				}
			}
			if d.Edit == nil {
				http.Redirect(w, r, "/leitstaende?error="+url.QueryEscape("Leitstand nicht gefunden"), http.StatusSeeOther)
				return
			}
			if !d.Editable[d.Edit.ID] { // nur in der eigenen Abteilung bzw. mit Recht überall
				http.Redirect(w, r, "/leitstaende?error="+url.QueryEscape(tr(h.requestLang(r), "Diesen Leitstand darfst du nicht bearbeiten – er gehört zu einer anderen Abteilung oder gilt für alle.")), http.StatusSeeOther)
				return
			}
			d.CanDelete = !d.Edit.IsDefault
		}
		d.Title = "Leitstand bearbeiten"
		d.BlockDefs = boardBlockDefsIcons()
		data, _ := json.Marshal(d.Edit.Blocks)
		d.BlocksJSON = string(data)
		d.Types = boardTypes
		if h.canStatistics(r) {
			base, _ := h.grafanaBase(r)
			d.Grafana, _ = h.grafanaDashboards(ctx, base, false)
			all, _ := h.grafanaDashboards(ctx, base, true)
			d.GrafanaNew = h.grafanaDiscover(r, all)
		}
		d.Departments = h.loadDepartments(ctx)
		for _, g := range h.loadGroups(ctx) {
			d.Groups = append(d.Groups, UserOption{ID: g.ID, Name: g.Name})
		}
	}
	h.render(w, "leitstaende", d)
}

// LeitstandSaveWeb: POST /leitstaende/{id} (id = new legt an).
func (h *Handler) LeitstandSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageLeitstand(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	// Abteilung zählt (W1): einen bestehenden Leitstand ändert nur, wer das Recht in dessen
	// Abteilung hat (ohne Abteilung: überall); die neue Abteilung muss ebenso erlaubt sein.
	var old *leitstand
	if id != "new" {
		if isUUIDString(id) {
			old = h.leitstandWhere(ctx, "l.id = $1::uuid", id)
		}
		if old == nil {
			http.Error(w, "leitstand nicht gefunden", http.StatusNotFound)
			return
		}
		if !h.canEditLeitstandRaster(r, old) {
			http.Error(w, "keine berechtigung", http.StatusForbidden)
			return
		}
	}
	if isBoardVisit(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	back := "/leitstaende/" + id
	fail := func(msg string) {
		http.Redirect(w, r, back+"?error="+url.QueryEscape(msg), http.StatusSeeOther)
	}
	if !h.canLeitstandDept(r, strings.TrimSpace(r.FormValue("department_id"))) {
		if strings.TrimSpace(r.FormValue("department_id")) == "" {
			fail(tr(h.requestLang(r), "Ein Leitstand ohne Abteilung gilt für alle – dafür brauchst du „Leitstand verwalten“ überall. Bitte eine Abteilung wählen."))
		} else {
			fail(tr(h.requestLang(r), "Für diese Abteilung darfst du keinen Leitstand verwalten."))
		}
		return
	}
	var blocks []BoardBlock
	if err := json.Unmarshal([]byte(r.FormValue("blocks")), &blocks); err != nil {
		fail("Bausteine konnten nicht gelesen werden")
		return
	}
	// Die Verwaltungsseite kennt nur Reihenfolge und Breite: die Lage aus dem Raster bleibt
	if old != nil {
		blocks = keepBoardRaster(old.Blocks, blocks)
		blocks = keepOpaqueConfig(old.Blocks, blocks) // Grafana und Dashboard: Einstellung bleibt, die Seite kennt sie nicht
	}
	in := leitstandInput{Name: r.FormValue("name"), Slug: r.FormValue("slug"), Subtitle: r.FormValue("subtitle"),
		Active: r.FormValue("active") == "on", Department: r.FormValue("department_id"), Group: r.FormValue("group_id"),
		Blocks: blocks, Next: strings.TrimSpace(r.FormValue("rotate_next"))}
	in.Rotate, _ = strconv.Atoi(r.FormValue("rotate_seconds"))
	for _, t := range boardTypes {
		if r.FormValue("type_"+t.Key) == "on" {
			in.Types = append(in.Types, t.Key)
		}
	}
	// Grafana-Stationen nur ändern, wer sie sehen darf – sonst bleiben sie, wie sie sind
	if h.canStatistics(r) {
		in.Grafana = h.validGrafanaIDs(r, r.Form["rotate_grafana"])
	} else if old != nil {
		in.Grafana = old.RotateGrafana
	}
	name, slug := strings.TrimSpace(in.Name), strings.ToLower(strings.TrimSpace(in.Slug))
	id, err := h.storeLeitstand(r, h.db, id, old, in)
	if err != nil {
		var bad leitstandInputError
		if errors.As(err, &bad) {
			fail(string(bad))
			return
		}
		fail("Nicht gespeichert: " + err.Error())
		return
	}
	componentLog("leitstand").Info().Str("leitstand", slug).Str("user", getUser(r).ID).Msg("leitstand gespeichert")
	http.Redirect(w, r, "/leitstaende/"+id+"?notice="+url.QueryEscape("Gespeichert – „"+name+"“ ist unter /global/b/"+slug+" erreichbar"), http.StatusSeeOther)
}

// leitstandInput: die Angaben eines Leitstands (Verwaltungsseite und KI-Zugang).
type leitstandInput struct {
	Name, Slug, Subtitle    string
	Active                  bool
	Department, Group, Next string
	Types, Grafana          []string
	Blocks                  []BoardBlock
	Rotate                  int
}

// leitstandInputError: Meldung zu den Angaben (für die Anzeige).
type leitstandInputError string

func (e leitstandInputError) Error() string { return string(e) }

// storeLeitstand prüft die Angaben und legt an (id "new") oder ändert. Das Recht am bisherigen
// und am neuen Leitstand prüft der Aufrufer.
func (h *Handler) storeLeitstand(r *http.Request, q setupDB, id string, old *leitstand, in leitstandInput) (string, error) {
	ctx := r.Context()
	name := strings.TrimSpace(in.Name)
	slug := strings.ToLower(strings.TrimSpace(in.Slug))
	subtitle := strings.TrimSpace(in.Subtitle)
	if name == "" || len([]rune(name)) > 120 || len([]rune(subtitle)) > 200 {
		return "", leitstandInputError("Name fehlt oder ist zu lang (höchstens 120 Zeichen, Untertitel 200)")
	}
	if !leitstandSlugRe.MatchString(slug) {
		return "", leitstandInputError("Adresse: 2 bis 59 Kleinbuchstaben, Ziffern oder Bindestriche, z. B. instandhaltung-halle-2")
	}
	types := in.Types
	if len(types) == 0 {
		return "", leitstandInputError("Mindestens eine Vorgangsart wählen")
	}
	blocks := sanitizeBoardBlocks(in.Blocks)
	var oldBlocks []BoardBlock
	if old != nil {
		oldBlocks = old.Blocks
	}
	blocks = h.dashBlocksFilter(r, blocks, oldBlocks) // nur Dashboards wählen, die die Person selbst sehen darf
	blocksJSON, _ := json.Marshal(blocks)
	rotate := in.Rotate
	next := in.Next
	// Weiterblättern: 0 = aus, sonst in die erlaubten Grenzen ziehen statt die Eingaben zu verwerfen
	switch {
	case rotate <= 0:
		rotate = 0
	case rotate < minRotateSeconds:
		rotate = minRotateSeconds
	case rotate > maxRotateSeconds:
		rotate = maxRotateSeconds
	}
	grafana := in.Grafana
	if next == id {
		next = ""
	}
	if next == "" && len(grafana) == 0 { // ohne Ziel kein Weiterblättern
		rotate = 0
	}
	nullable := func(v string) any {
		if v == "" {
			return nil
		}
		return v
	}
	var err error
	if id == "new" {
		err = q.QueryRow(ctx, `INSERT INTO leitstaende (slug, name, subtitle, active, department_id, group_id, types, blocks, rotate_seconds, rotate_next, rotate_grafana)
			VALUES ($1, $2, $3, $4, $5::uuid, $6::uuid, $7, $8::jsonb, $9, $10::uuid, $11) RETURNING id::text`,
			slug, name, subtitle, in.Active, nullable(in.Department), nullable(in.Group),
			strings.Join(types, ","), string(blocksJSON), rotate, nullable(next), strings.Join(grafana, ",")).Scan(&id)
	} else {
		_, err = q.Exec(ctx, `UPDATE leitstaende SET slug=$1, name=$2, subtitle=$3, active=(is_default OR $4), department_id=$5::uuid, group_id=$6::uuid,
			types=$7, blocks=$8::jsonb, rotate_seconds=$9, rotate_next=$10::uuid, rotate_grafana=$12, updated_at=NOW() WHERE id=$11::uuid`,
			slug, name, subtitle, in.Active, nullable(in.Department), nullable(in.Group),
			strings.Join(types, ","), string(blocksJSON), rotate, nullable(next), id, strings.Join(grafana, ","))
	}
	if err != nil {
		if strings.Contains(err.Error(), "leitstaende_slug_key") {
			return "", leitstandInputError("Die Adresse „" + slug + "“ ist schon vergeben")
		}
		return "", err
	}
	return id, nil
}

// LeitstandDeleteWeb: POST /leitstaende/{id}/delete (nicht der Standard).
func (h *Handler) LeitstandDeleteWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var old *leitstand
	if isUUIDString(id) {
		old = h.leitstandWhere(r.Context(), "l.id = $1::uuid", id)
	}
	if old == nil {
		http.Error(w, "leitstand nicht gefunden", http.StatusNotFound)
		return
	}
	if !h.canEditLeitstandRaster(r, old) { // Recht in der Abteilung des Leitstands (W1)
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	tag, err := h.db.Exec(r.Context(), `DELETE FROM leitstaende WHERE id = $1::uuid AND NOT is_default`, id)
	if err == nil && tag.RowsAffected() == 0 {
		err = errors.New("der Standard-Leitstand lässt sich nicht löschen")
	}
	if err != nil {
		http.Redirect(w, r, "/leitstaende?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/leitstaende?notice="+url.QueryEscape("Leitstand gelöscht"), http.StatusSeeOther)
}

// terminalLeitstandStart: Startseite eines Terminals mit eigenem Leitstand
// (direkt, über Gruppe oder Abteilung) ist dieser Leitstand; „/?dash=1“
// öffnet trotzdem das Dashboard.
func (h *Handler) terminalLeitstandStart(r *http.Request) string {
	u := getUser(r)
	if !u.IsSystemUser || r.URL.Query().Get("dash") == "1" {
		return ""
	}
	if b := h.leitstandForUser(r.Context(), u); b != nil && !b.IsDefault {
		return "/global/b/" + b.Slug
	}
	return ""
}

// boardBlockDefsIcons: der Katalog mit dem Symbol der Vorgangsart (Register) bei den Bausteinen,
// die eine Art zeigen – gelesen wird er als JSON (LSM_DEFS), deshalb eine Kopie mit gesetztem Icon.
func boardBlockDefsIcons() []boardBlockDef {
	out := append([]boardBlockDef(nil), boardBlockDefs...)
	for i := range out {
		switch out[i].Type {
		case "stoerungen":
			out[i].Icon = recordIcon("fault")
		case "wartung":
			out[i].Icon = recordIcon("maintenance_task")
		}
	}
	return out
}
