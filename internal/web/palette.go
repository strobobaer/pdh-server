package web

import (
	"net/http"
	"strconv"
	"slices"
	"strings"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/vorgnr"
)

// Befehlszeile Strg+K des neuen Rahmens (0.90.0 Teil 2, Entwurf 5.2): Aktionen, Seiten
// und Anlagen – nur, was die vorhandenen Rechte erlauben. Vorgänge (Nummer, Titel)
// kommen mit Teil 3 hinzu, wenn die Listen die Rechte je Datensatz liefern.

type paletteItem struct {
	Kind  string `json:"kind"` // action, page, asset, record, part
	Label string `json:"label"`
	Href  string `json:"href"`
	Hint  string `json:"hint,omitempty"`
	// Badge: Schild hinter dem Treffer („Im Bau“); Locked: gesperrt – der Verweis führt zur
	// Hinweisseite (Projektmodus, Anlagen im Bau).
	Badge  string `json:"badge,omitempty"`
	Locked bool   `json:"locked,omitempty"`
}

const paletteMax = 20

// paletteActions: Anlegen über den vorhandenen Assistenten (#create:<art> → pdhCreate).
// Perm wie die Anlege-Regel: Störung und Ticket darf jeder Angemeldete melden (wie im
// Neu-anlegen-Assistenten), Aufgabe und Wartung nur mit Recht (Gate-Regeln).
var paletteActions = []struct{ Type, Perm, Label string }{
	{"fault", "", "Störung melden"},
	{"ticket", "", "Ticket anlegen"},
	{"task", "tasks.edit", "Aufgabe anlegen"},
	{"maintenance", "maintenance.edit", "Wartung planen"},
}

// paletteAssetMax: höchstens so viele Anlagen je Suche (je Treffer eine Rechteprüfung).
const paletteAssetMax = 10

// paletteAsset: Anlagen-Treffer, schon nach Recht gefiltert, mit Pfad. Construction = im Bau
// (Schild), Locked = für die Person gesperrt (nur der oberste Knoten im Bau, zur Hinweisseite).
type paletteAsset struct {
	ID, Name, Path, Type string
	Construction, Locked bool
}

// paletteAssets: Treffer der Anlagensuche, die allow (Recht am Datensatz) erlaubt, in
// der Reihenfolge der Suche, mit Pfad aus paths.
func paletteAssets(nodes []*infrastructure.Infrastructure, allow func(id string) bool, paths map[string]string) []paletteAsset {
	var out []paletteAsset
	for _, n := range nodes {
		if len(out) >= paletteAssetMax {
			break
		}
		if n == nil || (allow != nil && !allow(n.ID)) {
			continue
		}
		out = append(out, paletteAsset{ID: n.ID, Name: n.Name, Path: paths[n.ID], Type: string(n.Type)})
	}
	return out
}

// paletteAssetsFor: Anlagen-Treffer für q mit Recht am Datensatz und Pfad. Anlagen im Bau
// (Projektmodus, Sicht aus construction_sight.go): ein gesperrter oberster Knoten im Bau ist ein
// Treffer mit Schild (Verweis zur Hinweisseite), wenn die Person in seiner Abteilung Anlagen
// sehen oder bearbeiten darf; gesperrte Anlagen darunter sind keine Treffer.
func (h *Handler) paletteAssetsFor(r *http.Request, q string) []paletteAsset {
	q = strings.TrimSpace(q)
	if len([]rune(q)) < 2 || h.infra == nil {
		return nil
	}
	nodes, _ := h.infra.Search(r.Context(), q)
	cs := h.constructionSight(r)
	assets := paletteAssets(nodes, func(id string) bool {
		if cs.Locked(id) {
			return h.constructionRootShown(r, cs, id)
		}
		// wie canViewInfra, aber mit der Abteilung der Anlage (wie die Rüstzeit-Seite)
		return h.hasPermRec(r, "infrastructure.view", "infrastructure", id) || h.hasPermRec(r, "infrastructure.edit", "infrastructure", id)
	}, nil)
	if len(assets) == 0 {
		return nil
	}
	ids := make([]string, len(assets))
	for i, a := range assets {
		ids[i] = a.ID
	}
	paths := h.infraPaths(r.Context(), ids)
	for i := range assets {
		assets[i].Path = paths[assets[i].ID]
		assets[i].Locked, assets[i].Construction = constructionNodeState(cs, assets[i].ID)
	}
	return assets
}

// paletteItems: Treffer für q. Unter 2 Zeichen nur Aktionen und Favoriten.

// paletteRecord: gefundener Vorgang (schon nach Recht am Datensatz gefiltert).
type paletteRecord struct{ Kind, ID, Title, Status string }

// paletteRecordMax: höchstens so viele Vorgänge je Art (je Treffer eine Rechteprüfung).
// paletteRecordTotal: höchstens so viele zusammen, damit in der Liste (paletteMax) noch
// Platz für Seiten, Teile und Prüfaufträge bleibt.
const (
	paletteRecordMax   = 5
	paletteRecordTotal = 12
)

// paletteSpread verteilt die Plätze reihum auf die Arten, damit keine Art leer ausgeht;
// das Ergebnis bleibt nach Arten gruppiert.
func paletteSpread(lists [][]paletteRecord, total int) []paletteRecord {
	take := make([]int, len(lists))
	n := 0
	for round := 0; round < paletteRecordMax; round++ {
		for i := range lists {
			if n < total && round < len(lists[i]) {
				take[i]++
				n++
			}
		}
	}
	var out []paletteRecord
	for i, l := range lists {
		out = append(out, l[:take[i]]...)
	}
	return out
}

var paletteRecordKinds = []struct{ Kind, Table, Label, Href string }{
	{"fault", "faults", "Störung", "/faults/"},
	{"ticket", "tickets", "Ticket", "/tickets/"},
	{"task", "tasks", "Aufgabe", "/tasks/"},
	{"maintenance", "maintenance_tasks", "Wartung", "/maintenance/tasks/"},
	{"project", "projects", "Projekt", "/projects/"},
	{"kvp", "kvp_ideas", "KVP", "/kvp/"},
	{"milestone", "project_milestones", "Meilenstein", "/projects/"}, // ID = Projekt?tab=milestones (paletteMilestones)
}

// paletteRecords: Vorgänge, Projekte und Vorschläge, deren Titel q enthält – offene bzw.
// neueste zuerst; nur, was die Person am Datensatz sehen darf (Störung, Ticket, Wartung:
// Ansichtsrecht in der Abteilung des Vorgangs oder beteiligt, Aufgaben: wie das Menü
// „Aufgaben“ mit tasks.view bzw. tasks.edit oder beteiligt; Projekte und KVP: wie ihre
// Listen). Zusammen höchstens paletteRecordTotal.
func (h *Handler) paletteRecords(r *http.Request, q string) []paletteRecord {
	if h.db == nil || len([]rune(q)) < 2 {
		return nil
	}
	ctx := r.Context()
	u := getUser(r)
	var lists [][]paletteRecord
	// LIKE-Platzhalter im Suchtext wörtlich nehmen (Standard-Escape ist der Backslash).
	pat := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
	var scope *deptScope
	if u != nil {
		scope = h.scopeForUserID(ctx, u.ID)
	}
	for _, k := range paletteRecordKinds {
		if k.Kind == "project" || k.Kind == "kvp" {
			lists = append(lists, h.paletteViewRecords(r, k.Kind, k.Table, pat))
			continue
		}
		if k.Kind == "milestone" {
			lists = append(lists, h.paletteMilestones(r, pat))
			continue
		}
		// Die Abteilungsbegrenzung gilt schon in der Abfrage (wie die App-Listen):
		// gesperrte Vorgänge verdrängen keine sichtbaren, und die Rechteprüfung am
		// Datensatz läuft nur für wenige Kandidaten.
		cond, extra := sightSQL(scope, myWorkKind[k.Kind].scopeRef, "r", 1)
		args := append([]any{pat}, extra...)
		art, _ := vorgnr.ArtOf(k.Kind)
			rows, err := h.db.Query(ctx, `SELECT r.id::text, `+vorgnr.SQLTitle(art, "r", "r.title")+`, r.status::text FROM `+k.Table+` r
			WHERE (r.title ILIKE $1 OR `+vorgnr.SQL(art, "r")+` ILIKE $1)`+cond+` ORDER BY (r.archived_at IS NULL) DESC, r.created_at DESC LIMIT 10`, args...)
		if err != nil {
			componentLog("system").Warn().Err(err).Str("art", k.Kind).Msg("strg+k vorgänge")
			continue
		}
		var cand []paletteRecord
		for rows.Next() {
			var rec paletteRecord
			if rows.Scan(&rec.ID, &rec.Title, &rec.Status) == nil {
				rec.Kind = k.Kind
				cand = append(cand, rec)
			}
		}
		rows.Close()
		ref := myWorkKind[k.Kind].scopeRef
		perms := []string{appViewPerm[k.Kind]}
		if k.Kind == "task" { // appViewPerm leer: hier gilt die Regel des Menüs
			perms = []string{"tasks.view", "tasks.edit"}
		}
		_, work := workViewPerms[ref] // Störung, Ticket, Aufgabe, Wartung: dieselbe Regel wie auf der Seite
		var found []paletteRecord
		for _, rec := range cand {
			if len(found) >= paletteRecordMax {
				break
			}
			var ok bool
			if work {
				ok = u != nil && h.canViewRec(r, ref, rec.ID)
			} else {
				ok = slices.ContainsFunc(perms, func(p string) bool { return h.hasPermRec(r, p, ref, rec.ID) }) ||
					(u != nil && h.recordInvolved(ctx, u.ID, ref, rec.ID))
			}
			if ok {
				found = append(found, rec)
			}
		}
		lists = append(lists, found)
	}
	return paletteSpread(lists, paletteRecordTotal)
}

// paletteViewRecords: Projekte und KVP-Vorschläge mit den Sichtregeln ihrer Seiten (viewIDs,
// canViewRec). Ein Fehler heißt keine Treffer.
func (h *Handler) paletteViewRecords(r *http.Request, kind, table, pat string) []paletteRecord {
	all, visible, _, err := h.viewIDs(r, kind)
	if err != nil {
		componentLog("system").Warn().Err(err).Str("art", kind).Msg("strg+k sicht")
		return nil
	}
	shown, match := "r.title", "r.title ILIKE $1"
	if kind == "project" {
		// mit Vorgangsnummer („PR-0003 · Name“); die Suche findet auch die Nummer
		shown = vorgnr.SQLTitle(vorgnr.Projekt, "r", "r.name")
		match = "(r.name ILIKE $1 OR " + vorgnr.SQL(vorgnr.Projekt, "r") + " ILIKE $1)"
	}
	args := []any{pat}
	cond := ""
	if !all {
		cond, args = " AND r.id = ANY($2::uuid[])", append(args, visible)
	}
	// Abteilung der Rolle und Bau-Sperre wie in der Projektliste (KVP hat keine: leer).
	cond += h.scopeAllowedIDs(r, kind).SQL("r.id::text", &args)
	rows, err := h.db.Query(r.Context(), `SELECT r.id::text, `+shown+`::text, r.status::text FROM `+table+` r
		WHERE `+match+cond+` ORDER BY r.created_at DESC LIMIT 10`, args...)
	if err != nil {
		componentLog("system").Warn().Err(err).Str("art", kind).Msg("strg+k vorgänge")
		return nil
	}
	var cand []paletteRecord
	for rows.Next() {
		rec := paletteRecord{Kind: kind}
		if rows.Scan(&rec.ID, &rec.Title, &rec.Status) == nil {
			cand = append(cand, rec)
		}
	}
	rows.Close()
	var out []paletteRecord
	for _, rec := range cand {
		if len(out) < paletteRecordMax && h.canViewRec(r, kind, rec.ID) {
			out = append(out, rec)
		}
	}
	return out
}

// paletteMilestones: Meilensteine, deren Name q enthält – nur die Projekte, die die Person sehen darf
// (dieselbe Regel wie die Projektliste); Treffer „Name · Projekt“. Ein Fehler heißt keine Treffer.
func (h *Handler) paletteMilestones(r *http.Request, pat string) []paletteRecord {
	all, visible, _, err := h.viewIDs(r, "project")
	if err != nil {
		componentLog("system").Warn().Err(err).Str("art", "milestone").Msg("strg+k sicht")
		return nil
	}
	args := []any{pat}
	cond := ""
	if !all {
		cond, args = " AND m.project_id = ANY($2::uuid[])", append(args, visible)
	}
	cond += h.scopeAllowedIDs(r, "project").SQL("m.project_id::text", &args)
	rows, err := h.db.Query(r.Context(), `SELECT m.project_id::text, m.name, p.name, m.status,
		to_char(m.planned_date, 'YYYY-MM-DD'), COALESCE(to_char(m.forecast_date, 'YYYY-MM-DD'), ''), COALESCE(to_char(m.reached_date, 'YYYY-MM-DD'), '')
		FROM project_milestones m JOIN projects p ON p.id = m.project_id
		WHERE m.name ILIKE $1`+cond+` ORDER BY (m.reached_date IS NULL) DESC, m.planned_date LIMIT 10`, args...)
	if err != nil {
		componentLog("system").Warn().Err(err).Str("art", "milestone").Msg("strg+k meilensteine")
		return nil
	}
	defer rows.Close()
	today := msToday()
	var out []paletteRecord
	for rows.Next() {
		var pid, name, pname, stored, planned, forecast, reached string
		if rows.Scan(&pid, &name, &pname, &stored, &planned, &forecast, &reached) != nil {
			continue
		}
		if len(out) < paletteRecordMax && h.canViewRec(r, "project", pid) {
			out = append(out, paletteRecord{Kind: "milestone", ID: pid + "?tab=milestones", Title: name + " · " + pname,
				Status: milestoneState(stored, planned, forecast, reached, today)})
		}
	}
	return out
}

// paletteStatus: Status als Wort je Art (Projekte und KVP haben eigene Stände).
func paletteStatus(kind, s string) string {
	switch kind {
	case "project":
		return projectStatusLabel(s)
	case "kvp":
		return kvpStatus(s).Label
	case "milestone":
		l, _, _ := msStateLabel(s)
		return l
	}
	return statusWordFor(s)
}

func paletteItems(b *BaseData, v areaView, q string, assets []paletteAsset, records ...paletteRecord) []paletteItem {
	q = strings.TrimSpace(q)
	lq := strings.ToLower(q)
	long := len([]rune(q)) >= 2
	match := func(label string) bool { return !long || strings.Contains(strings.ToLower(label), lq) }
	var out []paletteItem
	push := func(it paletteItem) {
		if len(out) < paletteMax {
			out = append(out, it)
		}
	}
	for _, a := range paletteActions {
		label := tr(b.Lang, a.Label)
		if (a.Perm == "" || (b.navCan != nil && b.navCan(a.Perm))) && match(label) {
			push(paletteItem{Kind: "action", Label: label, Href: "#create:" + a.Type})
		}
	}
	if !long {
		for _, it := range v.Favorites {
			push(paletteItem{Kind: "page", Label: it.Label, Href: it.Href, Hint: tr(b.Lang, "Favorit")})
		}
		return out
	}
	for _, a := range v.Areas {
		for _, it := range a.Items {
			if match(it.Label) {
				push(paletteItem{Kind: "page", Label: it.Label, Href: it.Href, Hint: a.Label})
			}
		}
	}
	if b.CanViewInfra {
		for _, n := range assets { // schon von der Anlagensuche gefunden (auch über Seriennummer u. a.)
			hint := n.Path
			if hint == "" {
				hint = tr(b.Lang, "Anlage")
			}
			it := paletteItem{Kind: "asset", Label: n.Name, Href: "/infrastructure/" + n.ID, Hint: hint, Locked: n.Locked}
			if n.Construction {
				it.Badge = tr(b.Lang, "Im Bau")
			}
			push(it)
		}
	}
	for _, rec := range records { // Vorgänge (paletteRecords, schon nach Recht gefiltert)
		for _, k := range paletteRecordKinds {
			if k.Kind == rec.Kind {
				push(paletteItem{Kind: "record", Label: rec.Title, Href: k.Href + rec.ID, Hint: tr(b.Lang, k.Label) + " · " + tr(b.Lang, paletteStatus(rec.Kind, rec.Status))})
			}
		}
	}
	return out
}

// palettePart: gefundenes Ersatzteil (Suchfeld im Menüband, Entwurf 6.3 Baum und Detail).
type palettePart struct {
	ID, Number, Name, Unit string
	Stock                  float64
	Location               string // Pfad des Lagerorts mit dem größten Bestand ("" = keiner)
	Locations              int    // Lagerorte mit Bestand
}

// palettePartCandidates: so viele Teile liest die Suche, bevor das Recht je Teil filtert
// (gesperrte Teile sollen sichtbare nicht ganz verdrängen).
const palettePartCandidates = 30

// palettePartItems: Treffer für die Liste – nur Teile, die allow (Recht am Datensatz)
// erlaubt, höchstens paletteAssetMax. Ohne allow keine Treffer (fail-closed).
func palettePartItems(lang string, parts []palettePart, allow func(id string) bool) []paletteItem {
	if allow == nil {
		return nil
	}
	var out []paletteItem
	for _, p := range parts {
		if len(out) >= paletteAssetMax {
			break
		}
		if p.ID == "" || !allow(p.ID) {
			continue
		}
		hint := tr(lang, "Ersatzteil")
		if p.Number != "" {
			hint += " " + p.Number
		}
		if p.Location != "" {
			hint += " · " + p.Location
			if p.Locations > 1 {
				hint += " (+" + strconv.Itoa(p.Locations-1) + ")"
			}
		} else {
			hint += " · " + tr(lang, "Bestand") + " " + strings.TrimSpace(formatQty(p.Stock)+" "+p.Unit)
		}
		out = append(out, paletteItem{Kind: "part", Label: p.Name, Href: "/inventory/" + p.ID, Hint: hint})
	}
	return out
}

// paletteParts: aktive Ersatzteile, deren Name, Teilenummer oder Hersteller-Nummer q
// enthält – nur mit einem Lager-Recht (inventoryPagePerms) in einer Abteilung des Teils
// (Anlage ∪ Orte mit Bestand oder Reservierung, seit 0.82.100; ohne Abteilung: Recht
// irgendwo). Der Lagerort im Hinweis ist nur ein sichtbarer Ort. Hinweis in der Sprache lang.
// Die Abteilungen kommen in einer Abfrage; scheitert sie, gibt es keine Treffer (fail-closed,
// anders als recordDepartments).
func (h *Handler) paletteParts(r *http.Request, q, lang string) []paletteItem {
	q = strings.TrimSpace(q)
	if h.db == nil || h.rbac == nil || len([]rune(q)) < 2 || !h.canSeeInventory(r) {
		return nil
	}
	ctx := r.Context()
	sc, err := h.stockScopeFor(r)
	if err != nil || sc.None() {
		return nil
	}
	rows, err := h.db.Query(ctx, `WITH `+stockPartDeptCTE+`
		SELECT sp.id::text, sp.part_number, sp.name, COALESCE(sp.unit, ''), sp.stock_qty::float8,
		       COALESCE((SELECT st.storage_node_id::text FROM spare_part_stock st
		                 WHERE st.part_id = sp.id AND st.qty > 0 AND `+stockNodeColVisibleSQL("st.storage_node_id", 3)+` ORDER BY st.qty DESC LIMIT 1), ''),
		       (SELECT COUNT(*) FROM spare_part_stock st WHERE st.part_id = sp.id AND st.qty > 0 AND `+stockNodeColVisibleSQL("st.storage_node_id", 3)+`)
		FROM spare_parts sp
		WHERE sp.active AND (sp.name ILIKE $1 OR sp.part_number ILIKE $1 OR COALESCE(sp.manufacturer_part, '') ILIKE $1)
		  AND `+stockPartVisibleSQL("sp", 3)+`
		ORDER BY (lower(sp.part_number) = lower($2)) DESC, lower(sp.name), sp.part_number
		LIMIT `+strconv.Itoa(palettePartCandidates), likePattern(q), q, sc.Arg())
	if err != nil {
		componentLog("system").Warn().Err(err).Msg("strg+k ersatzteile")
		return nil
	}
	var parts []palettePart
	for rows.Next() {
		var p palettePart
		if rows.Scan(&p.ID, &p.Number, &p.Name, &p.Unit, &p.Stock, &p.Location, &p.Locations) == nil {
			parts = append(parts, p)
		}
	}
	failed := rows.Err() != nil
	rows.Close()
	if failed || len(parts) == 0 {
		return nil
	}
	ids := make([]string, len(parts))
	withLoc := false
	for i, p := range parts {
		ids[i] = p.ID
		withLoc = withLoc || p.Location != ""
	}
	depts, ok := h.recordDepartmentsBatch(ctx, "part", ids)
	if !ok {
		return nil
	}
	if withLoc {
		_, paths, _ := h.stockVisiblePaths(ctx, sc)
		for i := range parts {
			if parts[i].Location != "" {
				parts[i].Location = paths[parts[i].Location] // unbekannt (inaktiv): ohne Ort
			}
		}
	}
	return palettePartItems(lang, parts, func(id string) bool {
		for _, p := range inventoryPagePerms {
			if h.hasPermIn(r, p, depts[id]) {
				return true
			}
		}
		return false
	})
}

// statusWordFor: Status eines Vorgangs als Wort (für den Hinweis in Strg+K).
func statusWordFor(s string) string {
	switch s {
	case "open", "detected":
		return "Offen"
	case "analyzing", "in_progress":
		return "In Arbeit"
	case "pending":
		return "Wartet"
	case "resolved", "closed", "done", "completed":
		return "Erledigt"
	case "cancelled":
		return "Abgebrochen"
	case "skipped":
		return "Übersprungen"
	}
	return s
}

// PaletteWeb: GET /api/palette?q= – Treffer der Befehlszeile als JSON.
func (h *Handler) PaletteWeb(w http.ResponseWriter, r *http.Request) {
	uid := getUser(r).ID
	if uid == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "error": "nicht angemeldet"})
		return
	}
	q := r.URL.Query().Get("q")
	b := h.baseData(r, "", "", "") // keine eigene Seite (kein Handbuch-Kapitel), nur Rechte und Bereiche
	v := b.Rail
	if !b.NewFrame { // Leiste ist nur im neuen Rahmen gefüllt
		v = buildAreasAssigned(&b, h.areaPrefs(r.Context(), uid), "", h.navAssignment(r.Context()))
	}
	var assets []paletteAsset
	if b.CanViewInfra {
		assets = h.paletteAssetsFor(r, q)
	}
	items := paletteItems(&b, v, q, assets, h.paletteRecords(r, strings.TrimSpace(q))...)
	if len(items) < paletteMax && !b.IsSystemUser && !b.areaOff["verwaltung"] { // Einstellseiten, ohne die schon gefundenen Seiten
		seen := map[string]bool{}
		for _, it := range items {
			seen[it.Href] = true
		}
		c := h.settingsCanFor(r, &b)
		c.Order = h.companyTreeOrder(r.Context())
		for _, it := range paletteSettings(c, b.Lang, q, paletteMax-len(items)) {
			if !seen[it.Href] {
				items = append(items, it)
			}
		}
	}
	if len(items) < paletteMax { // Ersatzteile (Entwurf 6.3) hinten anhängen, Grenze paletteMax
		for _, it := range h.paletteParts(r, q, b.Lang) {
			if len(items) >= paletteMax {
				break
			}
			items = append(items, it)
		}
	}
	if len(items) < paletteMax { // Prüfaufträge (lab_palette.go)
		for _, it := range h.paletteLab(r, q, b.Lang) {
			if len(items) >= paletteMax {
				break
			}
			items = append(items, it)
		}
	}
	if len(items) < paletteMax { // Messmittel (gauges_palette.go)
		for _, it := range h.paletteGauges(r, q, b.Lang) {
			if len(items) >= paletteMax {
				break
			}
			items = append(items, it)
		}
	}
	if b.NewFrame && len(items) < paletteMax { // Werkzeuge (tooling_widgets.go)
		found := h.paletteTooling(r, q, b.Lang)
		items = append(items, found[:min(len(found), paletteMax-len(items))]...)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
