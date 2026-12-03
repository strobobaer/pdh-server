package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Seite „Lagerbewegungen“ (Entwurf 2026-11-30-vorlagen-buchung 4.2):
//
//	GET /inventory/movements   Verlauf über alle stock_movements, Baustein Liste
//
// Filter-Reiter nach Art, Filter Teil (über ?teil= aus der Teileseite), Suche,
// Lagerort mit Unterorten, Anlage mit Unteranlagen, Vorgangsart, Person und
// Zeitraum; Gruppen nach Infrastruktur, Detail daneben (?sel=), Export als CSV.
//
// Recht inventory.view. Abteilung (Entscheidung 10 vom 30.11.2026): eine Bewegung
// gehört zur Anlage, auf die sie gebucht ist – sonst zur Anlage ihres Vorgangs.
// Mit dem Recht nur in Abteilungen sieht man Bewegungen dieser Anlagen (Anlagen
// ohne Abteilung gelten für alle) und die eigenen; Bewegungen ohne Anlage und ohne
// Vorgang (Zugang, Umlagerung, Inventur) nur mit dem Recht überall.

const (
	movesMaxDays   = 731   // höchstens zwei Jahre auf einmal
	movesShowLimit = 1000  // Zeilen auf der Seite
	movesCSVLimit  = 50000 // Zeilen im Export
)

// movesTabDefs: Filter-Reiter nach Art der Bewegung (Reservierung samt Rückbuchung). Beide
// Seiten einer Umbuchung (transfer_id, seit 0.82.103) stehen unter „Umlagerung“.
var movesTabDefs = []struct{ Key, Label, Icon, Cond string }{
	{"in", "Zugang", "ti-arrow-down-to-arc", "m.type = 'in' AND m.transfer_id IS NULL"},
	{"out", "Abgang", "ti-arrow-up-from-arc", "m.type = 'out'"},
	{"transfer", "Umlagerung", "ti-arrows-exchange", "(m.type = 'transfer' OR m.transfer_id IS NOT NULL)"},
	{"correction", "Korrektur", "ti-adjustments", "m.type = 'correction'"},
	{"inventory", "Inventur", "ti-clipboard-check", "m.type = 'inventory'"},
	{"reserve", "Reservierung", "ti-bookmark", "m.type IN ('reserve', 'unreserve')"},
}

// movesRefKinds: Vorgangsarten im Filter „Vorgang“.
var movesRefKinds = []struct{ Key, Label, URL string }{
	{"fault", "Störung", "/faults/"},
	{"ticket", "Ticket", "/tickets/"},
	{"maintenance", "Wartung", "/maintenance/tasks/"},
	{"task", "Aufgabe", "/tasks/"},
}

func movesRefKind(k string) (label, base string, ok bool) {
	for _, d := range movesRefKinds {
		if d.Key == k {
			return d.Label, d.URL, true
		}
	}
	return "", "", false
}

// MovementRow: eine Bewegung in der Liste.
type MovementRow struct {
	ID, At, TypeKey, TypeLabel                  string
	PartID, PartLabel, Unit, Qty, Before, After string
	StorageID, Path, User, Reference, Notes     string
	InfraID, InfraName, InfraPath               string
	RefKind, RefLabel, RefTitle, RefURL         string
	Reserved                                    bool // gehört zu einer Reservierung
	RefHidden                                   bool // Vorgang ohne Sichtrecht: nur die Art
	Selected                                    bool
	URL                                         string // Liste mit dieser Bewegung im Detail
	at                                          time.Time
}

// MovementsData: Seite „Lagerbewegungen“.
type MovementsData struct {
	BaseData
	Rows                         []MovementRow
	Groups                       []listGroup[MovementRow]
	Grouped                      bool
	Tabs                         []ListTab
	From, To                     string
	Search, Part, PartLabel      string
	Storage, Infra, InfraLabel   string
	RefKind, Person              string
	Storages                     []partnerOption
	People                       []UserOption
	RefKinds                     []partnerOption
	Sel                          *MovementRow
	Shown, Limit                 int
	Capped                       bool
	ExportURL, ResetURL, BaseURL string
	Error                        string
	Tools                        listTools
}

// movesFilter: die gelesene Auswahl.
type movesFilter struct {
	from, to                                   time.Time
	tab, search, part, storage, infra, refKind string
	person                                     string
	infraIDs                                   []string
	scopeAll                                   bool
	uid                                        string
	deps                                       []string
	refDeps                                    []string // Abteilungssicht auf Vorgänge (nil = keine Einschränkung)
	refKinds                                   []string // Vorgangsarten, die die Person ansehen darf
	refPermDeps                                [4][]string // je Art (fault, ticket, maintenance, task): Abteilungen des Rechts, nil = überall
	ownOnly                                    bool        // nur eigene Buchungen (ohne Rechtedienst)
}

// movesFilterFrom liest die Auswahl; ungültige Kennungen fallen weg.
func movesFilterFrom(q url.Values, nodes []InfraNodeView) movesFilter {
	today := listToday()
	f := movesFilter{tab: q.Get("art"), search: strings.TrimSpace(q.Get("q")), refKind: q.Get("vorgang")}
	f.from, f.to = listDateRange(q, today.AddDate(0, 0, -29), today, movesMaxDays)
	if r := []rune(f.search); len(r) > 100 {
		f.search = string(r[:100])
	}
	for _, p := range []struct {
		dst *string
		key string
	}{{&f.part, "teil"}, {&f.storage, "lagerort"}, {&f.infra, "anlage"}, {&f.person, "person"}} {
		if v := q.Get(p.key); isUUIDString(v) {
			*p.dst = v
		}
	}
	if f.refKind != "none" {
		if _, _, ok := movesRefKind(f.refKind); !ok {
			f.refKind = ""
		}
	}
	known := false
	for _, d := range movesTabDefs {
		known = known || d.Key == f.tab
	}
	if !known {
		f.tab = ""
	}
	if f.infra != "" {
		for id := range infraSubtreeIDs(nodes, f.infra) {
			f.infraIDs = append(f.infraIDs, id)
		}
	}
	return f
}

// movesBaseSQL: alle Bewegungen mit Teil, Person, wirksamer Anlage und Vorgang. Feste
// Platzhalter: $1/$2 Zeitraum, $3 Person, $4 Abteilungssicht auf Vorgänge (NULL = keine
// Einschränkung), $5 erlaubte Vorgangsarten, $6–$9 je Art die Abteilungen des Rechts
// (Störung, Ticket, Wartung, Aufgabe; NULL = überall). ref_ok: Titel und Verweis des
// Vorgangs dürfen gezeigt werden – das Recht für die Art gilt in der Abteilung des
// Vorgangs (über seine Anlage; ohne Abteilung für alle mit dem Recht, wie
// HasPermissionInDepartment) und dieselbe Sicht wie in den Vorgangslisten (Abteilung oder
// beteiligt, dept_scope.go).
var movesBaseSQL = func() string {
	ok := func(kind, scope, ref, alias string, p int) string {
		perm := fmt.Sprintf(`($%[1]d::text[] IS NULL OR %[2]s.infrastructure_id IS NULL
			OR NOT EXISTS (SELECT 1 FROM infrastructure_department idp WHERE idp.infrastructure_id = %[2]s.infrastructure_id)
			OR EXISTS (SELECT 1 FROM infrastructure_department idp WHERE idp.infrastructure_id = %[2]s.infrastructure_id AND idp.department_id::text = ANY($%[1]d::text[])))`, p, alias)
		return fmt.Sprintf(`WHEN sm.%s IS NOT NULL THEN ('%s' = ANY($5::text[]) AND %s AND ($4::text[] IS NULL OR %s))`,
			ref, kind, perm, scopeCond(scopeTables[scope], alias, 3, 4))
	}
	return `WITH m AS (
	SELECT sm.id, sm.created_at, sm.type::text AS type, sm.qty, sm.qty_before, sm.qty_after,
	       sm.storage_node_id, sm.part_id, sp.part_number || ' · ' || sp.name AS part_label, sp.unit,
	       COALESCE(TRIM(u.first_name || ' ' || u.last_name), '') AS user_name, sm.created_by,
	       COALESCE(sm.reference, '') AS reference, COALESCE(sm.notes, '') AS notes,
	       ` + movesEffSQL + ` AS eff,
	       CASE WHEN sm.fault_id IS NOT NULL THEN 'fault' WHEN sm.ticket_id IS NOT NULL THEN 'ticket'
	            WHEN sm.maintenance_task_id IS NOT NULL THEN 'maintenance' WHEN sm.task_id IS NOT NULL THEN 'task' ELSE '' END AS ref_kind,
	       COALESCE(sm.fault_id, sm.ticket_id, sm.maintenance_task_id, sm.task_id) AS ref_id,
	       COALESCE(f.title, t.title, mt.title, tk.title, '') AS ref_title,
	       CASE ` + ok("fault", "fault", "fault_id", "f", 6) + `
	            ` + ok("ticket", "ticket", "ticket_id", "t", 7) + `
	            ` + ok("maintenance", "maintenance_task", "maintenance_task_id", "mt", 8) + `
	            ` + ok("task", "task", "task_id", "tk", 9) + `
	            ELSE true END AS ref_ok,
	       sm.reservation_id IS NOT NULL AS reserved, sm.transfer_id
	  FROM stock_movements sm
	  JOIN spare_parts sp ON sp.id = sm.part_id
	  LEFT JOIN users u ON u.id = sm.created_by` + movesRefJoins + `
	 WHERE sm.created_at >= $1 AND sm.created_at < $2
)`
}()

// movesEffSQL: wirksame Anlage einer Lagerbewegung (Alias sm) – ihre eigene, sonst die des
// Vorgangs (braucht movesRefJoins).
const movesEffSQL = `COALESCE(sm.infrastructure_id, f.infrastructure_id, t.infrastructure_id, mt.infrastructure_id, tk.infrastructure_id)`

// movesRefJoins: Vorgänge einer Lagerbewegung sm (f, t, mt, tk) für movesEffSQL.
const movesRefJoins = `
	  LEFT JOIN faults f ON f.id = sm.fault_id
	  LEFT JOIN tickets t ON t.id = sm.ticket_id
	  LEFT JOIN maintenance_tasks mt ON mt.id = sm.maintenance_task_id
	  LEFT JOIN tasks tk ON tk.id = sm.task_id`

// movesSightSQL: Sicht auf eine Lagerbewegung mit einem Recht in den Abteilungen $d (text[],
// samt Unterabteilungen) – eigene Buchung ($u), wirksame Anlage (eff) ohne Abteilung oder in $d,
// oder Lagerort (node) in $d (seit 0.82.100). Ohne Anlage an einem Ort ohne Abteilung nur die
// eigene; „Recht überall“ lässt der Aufrufer die Bedingung weg. Gleiche Regel für die Seite
// Lagerbewegungen und das Lagerort-Detail.
func movesSightSQL(createdBy, eff, node string, u, d int) string {
	return fmt.Sprintf(`(%[1]s = $%[4]d::uuid OR (%[2]s IS NOT NULL AND (
			NOT EXISTS (SELECT 1 FROM infrastructure_department idp WHERE idp.infrastructure_id = %[2]s)
			OR EXISTS (SELECT 1 FROM infrastructure_department idp WHERE idp.infrastructure_id = %[2]s AND idp.department_id::text = ANY($%[5]d::text[]))))
			OR EXISTS (SELECT 1 FROM storage_department sd WHERE sd.storage_node_id = %[3]s AND sd.department_id::text = ANY($%[5]d::text[])))`,
		createdBy, eff, node, u, d)
}

// movesRefEditPerm: wer einen Vorgang bearbeiten darf, darf ihn auch ansehen.
var movesRefEditPerm = map[string]string{"fault": "faults.edit", "ticket": "tickets.edit", "maintenance": "maintenance.edit", "task": "tasks.edit"}

// where: Bedingungen samt Argumenten ($1/$2 = Zeitraum); withTab = Reiter mitzählen.
func (f movesFilter) where(withTab bool) (string, []any) {
	kinds := f.refKinds
	if kinds == nil {
		kinds = []string{}
	}
	args := []any{f.from, f.to.AddDate(0, 0, 1), f.uid, f.refDeps, kinds,
		f.refPermDeps[0], f.refPermDeps[1], f.refPermDeps[2], f.refPermDeps[3]}
	var conds []string
	if f.ownOnly {
		conds = append(conds, "m.created_by = $3::uuid")
	}
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(cond, "$?", "$"+strconv.Itoa(len(args))))
	}
	if !f.scopeAll {
		// sichtbar: eigene Buchung, die Anlagen-Regel passt oder der Lagerort liegt in einer
		// eigenen Abteilung (0.82.100); ohne Anlage an Orten ohne Abteilung nur mit Recht überall
		args = append(args, f.deps)
		conds = append(conds, movesSightSQL("m.created_by", "m.eff", "m.storage_node_id", 3, len(args)))
	}
	if withTab && f.tab != "" {
		for _, d := range movesTabDefs {
			if d.Key == f.tab {
				conds = append(conds, d.Cond)
			}
		}
	}
	if f.part != "" {
		add("m.part_id = $?::uuid", f.part)
	}
	if f.person != "" {
		add("m.created_by = $?::uuid", f.person)
	}
	if f.search != "" {
		add(`(m.part_label ILIKE $? OR m.reference ILIKE $? OR m.notes ILIKE $? OR (m.ref_ok AND m.ref_title ILIKE $?))`, "%"+escapeLike(f.search)+"%")
	}
	if f.storage != "" {
		add(`m.storage_node_id IN (WITH RECURSIVE s AS (SELECT id FROM storage_nodes WHERE id = $?::uuid
			UNION SELECT n.id FROM storage_nodes n JOIN s ON n.parent_id = s.id) SELECT id FROM s)`, f.storage)
	}
	if f.infra != "" {
		add("m.eff::text = ANY($?::text[])", f.infraIDs)
	}
	switch f.refKind {
	case "":
	case "none":
		conds = append(conds, "m.ref_kind = ''")
	default:
		add("m.ref_kind = $?", f.refKind)
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// movesScope: Abteilungsumfang von inventory.view für die angemeldete Person.
func (h *Handler) movesScope(r *http.Request, f *movesFilter) error {
	u := getUser(r)
	f.uid, f.scopeAll, f.deps = u.ID, false, []string{}
	for i, k := range movesRefKinds {
		all, deps, ok, err := h.refPermScope(r, appViewPerm[k.Key], movesRefEditPerm[k.Key])
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		f.refKinds = append(f.refKinds, k.Key)
		if !all {
			f.refPermDeps[i] = deps
		}
	}
	if s := h.deptScopeFor(r.Context(), u.ID, string(u.Role)); s != nil {
		f.refDeps = s.Departments
		if f.refDeps == nil {
			f.refDeps = []string{}
		}
	}
	if h.actorIsAdmin(r) {
		f.scopeAll = true
		return nil
	}
	if h.rbac == nil { // ohne Rechtedienst nur die eigenen Buchungen (fail-closed)
		f.ownOnly = true
		return nil
	}
	all, roots := h.rbac.Scope(u.ID, string(u.Role), "inventory.view")
	if all {
		f.scopeAll = true
		return nil
	}
	deps, err := h.deptSubtree(r.Context(), roots)
	if err != nil {
		return err
	}
	if deps == nil {
		deps = []string{}
	}
	f.deps = deps
	return nil
}

// loadMovements: Bewegungen der Auswahl, neueste zuerst (limit+1 = „mehr da?“).
func (h *Handler) loadMovements(ctx context.Context, f movesFilter, limit int, paths map[string]string, infraPaths map[string]string) ([]MovementRow, error) {
	where, args := f.where(true)
	args = append(args, limit)
	rows, err := h.db.Query(ctx, movesBaseSQL+`
		SELECT m.id::text, m.created_at, m.type, m.qty, m.qty_before, m.qty_after, COALESCE(m.storage_node_id::text, ''),
		       m.part_id::text, m.part_label, COALESCE(m.unit, ''), m.user_name, m.reference, m.notes,
		       COALESCE(m.eff::text, ''), COALESCE(i.name, ''), m.ref_kind, COALESCE(m.ref_id::text, ''), m.ref_title, m.reserved, m.ref_ok, m.transfer_id IS NOT NULL
		  FROM m LEFT JOIN infrastructure i ON i.id = m.eff`+where+`
		 ORDER BY m.created_at DESC, m.id DESC LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MovementRow
	for rows.Next() {
		var mv MovementRow
		var qty, before, after float64
		var refID string
		var refOK, transfer bool
		if err := rows.Scan(&mv.ID, &mv.at, &mv.TypeKey, &qty, &before, &after, &mv.StorageID, &mv.PartID, &mv.PartLabel, &mv.Unit,
			&mv.User, &mv.Reference, &mv.Notes, &mv.InfraID, &mv.InfraName, &mv.RefKind, &refID, &mv.RefTitle, &mv.Reserved, &refOK, &transfer); err != nil {
			return nil, err
		}
		mv.At = mv.at.In(workLocation).Format("02.01.2006 15:04")
		mv.TypeLabel = movementLabel(mv.TypeKey, transfer)
		mv.Qty, mv.Before, mv.After = formatQty(qty), formatQty(before), formatQty(after)
		mv.Path = paths[mv.StorageID]
		mv.InfraPath = infraPaths[mv.InfraID]
		if mv.InfraPath == "" {
			mv.InfraPath = mv.InfraName
		}
		if label, base, ok := movesRefKind(mv.RefKind); ok && refID != "" {
			mv.RefLabel = label
			if refOK {
				mv.RefURL = base + refID
			} else { // kein Recht für den Vorgang: nur die Art, kein Titel, kein Verweis
				mv.RefTitle, mv.RefHidden = "", true
			}
		}
		out = append(out, mv)
	}
	return out, rows.Err()
}

// movesTabs: Reiter mit Anzahl unter derselben Auswahl (ohne den Reiter selbst).
func (h *Handler) movesTabs(ctx context.Context, f movesFilter, q url.Values) []ListTab {
	where, args := f.where(false)
	parts := []string{"COUNT(*)"}
	for _, d := range movesTabDefs {
		parts = append(parts, "COUNT(*) FILTER (WHERE "+d.Cond+")")
	}
	counts := make([]int, len(parts))
	dest := make([]any, len(parts))
	for i := range counts {
		dest[i] = &counts[i]
	}
	if err := h.db.QueryRow(ctx, movesBaseSQL+" SELECT "+strings.Join(parts, ", ")+" FROM m"+where, args...).Scan(dest...); err != nil {
		componentLog("lager").Warn().Err(err).Msg("lagerbewegungen zählen")
	}
	base := "/inventory/movements"
	clean := url.Values{}
	for k, v := range q {
		if k != "art" && k != "sel" && k != "export" {
			clean[k] = v
		}
	}
	tabs := []ListTab{{Key: "", Label: "Alle", Icon: "ti-list", URL: listURL(base, clean, nil), Count: counts[0], Active: f.tab == ""}}
	for i, d := range movesTabDefs {
		tabs = append(tabs, ListTab{Key: d.Key, Label: d.Label, Icon: d.Icon, URL: listURL(base, clean, map[string]string{"art": d.Key}),
			Count: counts[i+1], Active: f.tab == d.Key})
	}
	return tabs
}

// InventoryMovementsPage: GET /inventory/movements
func (h *Handler) InventoryMovementsPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, "inventory.view") {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if h.db == nil {
		http.Error(w, "Keine Datenbank", http.StatusServiceUnavailable)
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	nodes := h.infraTreeViews(ctx)
	f := movesFilterFrom(q, nodes)
	if err := h.movesScope(r, &f); err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilungen für lagerbewegungen")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	_, paths := h.storagePaths(ctx) // Pfad an der Buchung: auch fremde Orte (Entscheidung 4)
	infraPaths := infraPathByID(nodes)

	if q.Get("export") == "csv" {
		rows, err := h.loadMovements(ctx, f, movesCSVLimit+1, paths, infraPaths)
		if err != nil {
			componentLog("lager").Error().Err(err).Msg("lagerbewegungen exportieren")
			http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
			return
		}
		if len(rows) > movesCSVLimit {
			http.Error(w, fmt.Sprintf("Mehr als %d Bewegungen – bitte den Zeitraum oder Filter enger stellen und erneut exportieren.", movesCSVLimit), http.StatusRequestEntityTooLarge)
			return
		}
		recs := make([][]string, 0, len(rows))
		for _, mv := range rows {
			recs = append(recs, []string{mv.At, mv.TypeLabel, mv.PartLabel, mv.Qty, mv.Unit, mv.Before, mv.After, mv.Path,
				mv.InfraPath, mv.RefLabel, movesRefTitleCSV(mv), mv.User, mv.Reference, mv.Notes})
		}
		writeListCSV(w, fmt.Sprintf("lagerbewegungen_%s_%s.csv", f.from.Format("2006-01-02"), f.to.Format("2006-01-02")),
			[]string{"Zeitpunkt", "Art", "Teil", "Menge", "Einheit", "Bestand vorher", "Bestand nachher", "Lagerort",
				"Anlage", "Vorgang", "Vorgang Titel", "Person", "Referenz", "Notiz"}, recs)
		return
	}

	d := MovementsData{
		BaseData: h.baseData(r, "inventory-movements", "Lagerbewegungen", "Material"),
		Grouped:  q.Get("gruppe") != "keine",
		From:     f.from.Format("2006-01-02"), To: f.to.Format("2006-01-02"),
		Search: f.search, Part: f.part, Storage: f.storage, Infra: f.infra, RefKind: f.refKind, Person: f.person,
		People: h.userOptions(ctx), Limit: movesShowLimit,
		BaseURL: "/inventory/movements", ResetURL: "/inventory/movements",
	}
	// Auswahl Lagerort: nur sichtbare Orte (Abteilung, 0.82.100); Fehler heißen „keine“
	if !d.NewFrame { // im neuen Rahmen wählt der Baum den Ort
		if sc, err := h.stockScopeFor(r); err == nil {
			d.Storages, _, _ = h.stockVisiblePaths(ctx, sc)
		}
	}
	for _, k := range movesRefKinds {
		d.RefKinds = append(d.RefKinds, partnerOption{Value: k.Key, Label: k.Label})
	}
	d.RefKinds = append(d.RefKinds, partnerOption{Value: "none", Label: "Ohne Vorgang"})
	d.InfraLabel = workInfraLabel(nodes, f.infra, nil)
	if f.part != "" {
		_ = h.db.QueryRow(ctx, `SELECT part_number || ' · ' || name FROM spare_parts WHERE id = $1::uuid`, f.part).Scan(&d.PartLabel)
	}
	d.ExportURL = listURL(d.BaseURL, q, map[string]string{"export": "csv", "sel": ""})
	d.Tabs = h.movesTabs(ctx, f, q)
	rows, err := h.loadMovements(ctx, f, movesShowLimit+1, paths, infraPaths)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("lagerbewegungen laden")
		d.Error = "Die Bewegungen konnten nicht geladen werden."
	}
	if len(rows) > movesShowLimit {
		rows, d.Capped = rows[:movesShowLimit], true
	}
	sel := q.Get("sel")
	for i := range rows {
		rows[i].URL = listURL(d.BaseURL, q, map[string]string{"sel": rows[i].ID}) + "#lb-detail"
		if rows[i].ID == sel {
			rows[i].Selected = true
			mv := rows[i]
			d.Sel = &mv
		}
	}
	d.Rows, d.Shown = rows, len(rows)
	info := fmt.Sprintf(tr(d.Lang, "%d Bewegungen vom %s bis %s"), d.Shown, f.from.Format("02.01.2006"), f.to.Format("02.01.2006"))
	if d.Capped {
		info += " · " + fmt.Sprintf(tr(d.Lang, "es werden die neuesten %d gezeigt – Filter enger stellen oder exportieren"), movesShowLimit)
	}
	d.Tools = listToolsFor(&d.BaseData, d.BaseURL, q, d.Grouped, true, d.ExportURL, info)
	if d.Grouped {
		d.Groups = groupRowsByInfra(rows, func(m MovementRow) (string, string) { return m.InfraID, m.InfraName }, nodes)
		for i := range d.Groups {
			if d.Groups[i].Key != "" {
				d.Groups[i].URL = listURL(d.BaseURL, q, map[string]string{"anlage": d.Groups[i].Key, "sel": ""})
			}
		}
	}
	h.attachStockTree(r, &d.BaseData, "moves", stockSel{NodeID: f.storage}, nil)
	h.render(w, "inventory_movements", d)
}

// movesRefTitleCSV: Vorgangstitel im Export – ohne Sichtrecht „kein Zugriff“.
func movesRefTitleCSV(mv MovementRow) string {
	if mv.RefHidden {
		return "kein Zugriff"
	}
	return mv.RefTitle
}

// refPermScope: wo die Person einen Vorgang dieser Art sehen darf – Ansichts- oder
// Bearbeiten-Recht, zusammengenommen. ok = irgendwo; all = überall; sonst die
// Abteilungen samt Unterabteilungen. Ein leeres Ansichtsrecht (Aufgaben) gilt überall.
func (h *Handler) refPermScope(r *http.Request, perms ...string) (all bool, deps []string, ok bool, err error) {
	if perms[0] == "" || h.actorIsAdmin(r) {
		return true, nil, true, nil
	}
	if h.rbac == nil {
		return false, nil, false, nil
	}
	u := getUser(r)
	var roots []string
	for _, p := range perms {
		if p == "" {
			continue
		}
		a, d := h.rbac.Scope(u.ID, string(u.Role), p)
		if a {
			return true, nil, true, nil
		}
		roots = append(roots, d...)
	}
	if len(roots) == 0 {
		return false, nil, false, nil
	}
	deps, err = h.deptSubtree(r.Context(), roots)
	if deps == nil {
		deps = []string{}
	}
	return false, deps, err == nil, err
}
