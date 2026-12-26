package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/users"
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
	{"inventory", "Inventur", "ti-clipboard-check", "m.type IN ('inventory', 'count')"},
	{"storno", "Storno", "ti-arrow-back-up", "m.type = 'storno'"},
	{"reserve", "Reservierung", "ti-bookmark", "m.type IN ('reserve', 'unreserve', 'consume')"},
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
	InfraHidden                                 bool // Anlage einer anderen Abteilung: ohne Kennung und Namen
	Selected                                    bool
	URL                                         string // Liste mit dieser Bewegung im Detail
	at                                          time.Time
	movementProof                                      // Preis, Wert, Storno, Inventur (movement_proof.go)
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
	Message, Notice              string              // Rückmeldung nach „Stornieren“
	Correction                   *movementCorrection // zur gewählten Bewegung
	Storno                       movementStorno
	Back                         string // Filter der Liste, für die Rückkehr nach dem Stornieren
	SeeStocktake                 bool
}

// movesFilter: die gelesene Auswahl.
type movesFilter struct {
	from, to                                   time.Time
	tab, search, part, storage, infra, refKind string
	person                                     string
	infraIDs                                   []string
	searchInfra                                []string // Anlagen, in deren Pfad der Suchtext steht
	scopeAll                                   bool
	movesRefSight                              // Person (uid) und was sie an Vorgängen sieht
	deps                                       []string
	ownOnly                                    bool // nur eigene Buchungen (ohne Rechtedienst)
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
		if _, ok := movesRefKind(f.refKind); !ok {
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
	if f.search != "" {
		f.searchInfra = []string{}
		for id, path := range infraPathByID(nodes) {
			if strings.Contains(strings.ToLower(path), strings.ToLower(f.search)) {
				f.searchInfra = append(f.searchInfra, id)
			}
		}
	}
	return f
}

// baseSQL: alle Bewegungen mit Teil, Person, wirksamer Anlage und Vorgang. Feste
// Platzhalter: $1/$2 Zeitraum, ab $3 was die Person an Vorgängen sieht (movesRefSight.args; $3 = Person).
// ref_ok: Titel und Verweis des Vorgangs dürfen gezeigt werden (movement_ref.go).
func (s movesRefSight) baseSQL() string {
	return `WITH ` + movesDeptCTE + `, m AS (
	SELECT sm.id, sm.created_at, sm.type::text AS type, sm.qty, sm.qty_before, sm.qty_after,
	       sm.storage_node_id, sm.part_id, sp.part_number || ' · ' || sp.name AS part_label, sp.unit, sm.value_delta,
	       COALESCE(TRIM(u.first_name || ' ' || u.last_name), '') AS user_name, sm.created_by,
	       ` + movesBMRefSQL + ` AS reference, COALESCE(sm.notes, '') AS notes,
	       ` + movesBMEffSQL + ` AS eff, ` + movesInfraVisibleSQL(movesBMEffSQL, 3) + ` AS eff_ok, COALESCE(ei.name, '') AS eff_name,
	       ` + s.colsSQL(3) + `,
	       sm.reservation_id IS NOT NULL AS reserved, sm.transfer_id
	  FROM stock_movements sm
	  JOIN spare_parts sp ON sp.id = sm.part_id
	  LEFT JOIN users u ON u.id = sm.created_by` + movesRefJoins + movesBMJoin + `
	  LEFT JOIN infrastructure ei ON ei.id = ` + movesBMEffSQL + `
	 WHERE sm.created_at >= $1 AND sm.created_at < $2
)`
}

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

// where: Bedingungen samt Argumenten ($1/$2 = Zeitraum); withTab = Reiter mitzählen.
func (f movesFilter) where(withTab bool) (string, []any) {
	args := append([]any{f.from, f.to.AddDate(0, 0, 1)}, f.movesRefSight.args()...)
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
		args = append(args, "%"+escapeLike(f.search)+"%", f.searchInfra)
		conds = append(conds, fmt.Sprintf(`(%s ILIKE $%d OR (m.eff_ok AND m.eff::text = ANY($%d::text[])))`, movesShownSQL, len(args)-1, len(args)))
	}
	if f.storage != "" {
		add(`m.storage_node_id IN (WITH RECURSIVE s AS (SELECT id FROM storage_nodes WHERE id = $?::uuid
			UNION SELECT n.id FROM storage_nodes n JOIN s ON n.parent_id = s.id) SELECT id FROM s)`, f.storage)
	}
	if f.infra != "" {
		add("m.eff_ok AND m.eff::text = ANY($?::text[])", f.infraIDs) // sonst verriete der Filter, was an einer fremden Anlage liegt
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
	f.scopeAll, f.deps = false, []string{}
	sight, err := h.movesRefSightFor(r)
	if err != nil {
		return err
	}
	f.movesRefSight = sight
	if h.actorIsAdmin(r) {
		if lim := h.adminHomeLimit(r); len(lim) > 0 { // Stammabteilung des Administrators (Modus „on“)
			f.deps = lim
			return nil
		}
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
	rows, err := h.db.Query(ctx, f.movesRefSight.baseSQL()+`
		SELECT m.id::text, m.created_at, m.type, m.qty, m.qty_before, m.qty_after, COALESCE(m.storage_node_id::text, ''),
		       m.part_id::text, m.part_label, COALESCE(m.unit, ''), m.user_name, m.reference, m.notes,
		       COALESCE(m.eff::text, ''), m.eff_name, m.eff IS NOT NULL AND NOT m.eff_ok, m.reserved, m.transfer_id IS NOT NULL, `+movesRefCols+`
		  FROM m`+where+`
		 ORDER BY m.created_at DESC, m.id DESC LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MovementRow
	for rows.Next() {
		var mv MovementRow
		var qty, before, after float64
		var transfer bool
		var ref movementRef
		if err := rows.Scan(append([]any{&mv.ID, &mv.at, &mv.TypeKey, &qty, &before, &after, &mv.StorageID, &mv.PartID, &mv.PartLabel, &mv.Unit,
			&mv.User, &mv.Reference, &mv.Notes, &mv.InfraID, &mv.InfraName, &mv.InfraHidden, &mv.Reserved, &transfer}, ref.dest()...)...); err != nil {
			return nil, err
		}
		mv.At = mv.at.In(workLocation).Format("02.01.2006 15:04")
		mv.TypeLabel = movementLabel(mv.TypeKey, transfer)
		mv.Qty, mv.Before, mv.After = formatQty(qty), formatQty(before), formatQty(after)
		mv.Path = paths[mv.StorageID]
		if mv.InfraHidden {
			name := movesForeign
			if f.cs.Locked(mv.InfraID) {
				name = constructionNeutralName
			}
			mv.InfraID, mv.InfraName = "", name
		}
		mv.InfraPath = infraPaths[mv.InfraID]
		if mv.InfraPath == "" {
			mv.InfraPath = mv.InfraName
		}
		if mv.RefKind = ref.Kind; ref.Kind != "" { // ohne Sicht auf den Vorgang: nur die Art, kein Titel, kein Verweis
			mv.RefLabel, mv.RefTitle, mv.RefURL = ref.target()
			mv.RefHidden = !ref.ok
		}
		mv.Reference, mv.Notes = ref.texts(mv.Reference, mv.Notes)
		out = append(out, mv)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, h.movementProofs(ctx, out)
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
	if err := h.db.QueryRow(ctx, f.movesRefSight.baseSQL()+" SELECT "+strings.Join(parts, ", ")+" FROM m"+where, args...).Scan(dest...); err != nil {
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
	nodes := h.infraTreeFor(r)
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
			state := ""
			switch {
			case mv.CancelledAt != "":
				state = "storniert am " + mv.CancelledAt + " von " + mv.CancelledBy + " (" + mv.CancelReason + ")"
			case mv.StornoOf != "":
				state = "Storno der Buchung vom " + mv.StornoOf
			}
			if mv.Corrected {
				state = strings.TrimPrefix(state+"; berichtigt", "; ")
			}
			recs = append(recs, []string{mv.At, mv.TypeLabel, mv.PartLabel, mv.Qty, mv.Unit, mv.Before, mv.After, mv.Path,
				mv.InfraPath, mv.RefLabel, movesRefTitleCSV(mv), mv.User, mv.Reference, mv.Notes,
				mv.Price, mv.Value, mv.StocktakeNumber, state, mv.Reason})
		}
		writeListCSV(w, fmt.Sprintf("lagerbewegungen_%s_%s.csv", f.from.Format("2006-01-02"), f.to.Format("2006-01-02")),
			[]string{"Zeitpunkt", "Art", "Teil", "Menge", "Einheit", "Bestand vorher", "Bestand nachher", "Lagerort",
				"Anlage", "Vorgang", "Vorgang Titel", "Person", "Referenz", "Notiz",
				"Stückpreis", "Wertänderung", "Inventur", "Storno/Berichtigung", "Grund"}, recs)
		return
	}

	d := MovementsData{
		BaseData: h.baseData(r, "inventory-movements", "Lagerbewegungen", "Material"),
		Grouped:  q.Get("gruppe") != "keine",
		From:     f.from.Format("2006-01-02"), To: f.to.Format("2006-01-02"),
		Search: f.search, Part: f.part, Storage: f.storage, Infra: f.infra, RefKind: f.refKind, Person: f.person,
		People: h.userOptions(ctx), Limit: movesShowLimit, Back: r.URL.RawQuery,
		Message:      q.Get("msg"),
		Notice:       q.Get("err"),
		SeeStocktake: h.hasPerm(r, "inventory.book") || h.hasPerm(r, "inventory.audit"),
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
			if mv.StorageID != "" && !h.canSeeStorage(r, mv.StorageID) {
				mv.StorageID = "" // der Pfad bleibt (Entscheidung 4), aber ohne Link auf eine gesperrte Seite
			}
			d.Sel = &mv
			if mv.Corrected {
				if d.Correction, err = h.movementCorrectionFor(ctx, mv.ID, f.movesRefSight, infraPaths); err != nil {
					componentLog("lager").Error().Err(err).Msg("berichtigung zur bewegung laden")
				}
			}
			if d.Storno, err = h.movementStornoFor(r, mv.ID, mv.TypeKey, mv.CancelledAt != ""); err != nil {
				componentLog("lager").Error().Err(err).Msg("storno zur bewegung prüfen")
			}
			d.StornoField = d.Storno.Allowed
		}
	}
	d.Rows, d.Shown = rows, len(rows)
	info := fmt.Sprintf(tr(d.Lang, "%d Bewegungen vom %s bis %s"), d.Shown, f.from.Format("02.01.2006"), f.to.Format("02.01.2006"))
	if d.Capped {
		info += " · " + fmt.Sprintf(tr(d.Lang, "es werden die neuesten %d gezeigt – Filter enger stellen oder exportieren"), movesShowLimit)
	}
	if sum, noPrice, err := h.movesValueSum(ctx, f); err != nil {
		componentLog("lager").Error().Err(err).Msg("wert der lagerbewegungen summieren")
	} else {
		info += " · " + tr(d.Lang, "Wertänderung %s", formatEuro(sum))
		if noPrice > 0 {
			info += " " + tr(d.Lang, "(%d ohne Preis)", noPrice)
		}
	}
	d.Tools = listToolsFor(&d.BaseData, d.BaseURL, q, d.Grouped, true, d.ExportURL, info)
	if d.Grouped {
		d.Groups = groupRowsByInfra(rows, func(m MovementRow) (string, string) {
			if m.InfraHidden { // alle fremden Anlagen zusammen, die im Bau für sich
				return m.InfraName, m.InfraName
			}
			return m.InfraID, m.InfraName
		}, nodes)
		for i := range d.Groups {
			if k := d.Groups[i].Key; k != "" && k != movesForeign && k != constructionNeutralName {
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
		return movesNoAccess
	}
	return mv.RefTitle
}

// refPermScope: wo die Person einen Vorgang dieser Art sehen darf – Ansichts- oder
// Bearbeiten-Recht, zusammengenommen. ok = irgendwo; all = überall; sonst die
// Abteilungen samt Unterabteilungen. Ein leeres Ansichtsrecht (Aufgaben) gilt überall.
func (h *Handler) refPermScope(r *http.Request, perms ...string) (all bool, deps []string, ok bool, err error) {
	return h.permScopeOf(r.Context(), getUser(r), perms...)
}

// permScopeOf ist refPermScope für eine bekannte Person (ohne Anfrage, z. B. in Startseiten-Widgets).
func (h *Handler) permScopeOf(ctx context.Context, u *users.User, perms ...string) (all bool, deps []string, ok bool, err error) {
	if perms[0] == "" {
		return true, nil, true, nil
	}
	if u.Role == users.RoleAdmin {
		// Stammabteilung als Grenze (admin_home_gate.go): im Modus „on“ nur die erlaubten Abteilungen
		if d := h.adminHomeDepts(ctx, u.ID, string(u.Role)); len(d) > 0 {
			return false, d, true, nil
		}
		return true, nil, true, nil
	}
	if h.rbac == nil {
		return false, nil, false, nil
	}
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
	deps, err = h.deptSubtree(ctx, roots)
	if deps == nil {
		deps = []string{}
	}
	return false, deps, err == nil, err
}
