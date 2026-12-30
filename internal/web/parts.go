package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"pdh/internal/core/listsort"
	"pdh/internal/modules/inventory"
	"pdh/pkg/database"
)

// Ersatzteilstamm: Liste mit Kategorie-Reitern und Detailseite mit Reitern
// (Uebersicht, Stammdaten, Feldsaetze, Lager & Bewegungen, Lieferanten &
// Einkauf, Verwendung, Dokumente, Historie). Hersteller und Hauptlieferant
// werden gleichwertig gepflegt und nebeneinander dargestellt.

// Teilebild: die Liste speichert die URL bisher als Zeile im Beschreibungstext.
var partImageLineRe = regexp.MustCompile(`(?m)^PDH_IMAGE_URL:\s*(\S+)\s*$\n?`)

func splitPartImage(desc string) (clean, image string) {
	if m := partImageLineRe.FindStringSubmatch(desc); m != nil {
		image = m[1]
	}
	return strings.TrimSpace(partImageLineRe.ReplaceAllString(desc, "")), image
}

func joinPartImage(desc, image string) string {
	desc = strings.TrimSpace(desc)
	if image = strings.TrimSpace(image); image == "" {
		return desc
	}
	if desc == "" {
		return "PDH_IMAGE_URL: " + image
	}
	return desc + "\nPDH_IMAGE_URL: " + image
}

func partStatus(stock, min, critical float64) (key, label, class string) {
	switch {
	case stock <= 0:
		return "empty", "Leer", "b-red"
	case stock <= critical:
		return "critical", "Kritisch", "b-red"
	case stock <= min:
		return "low", "Niedrig", "b-amber"
	}
	return "ok", "OK", "b-green"
}

func (h *Handler) canEditParts(r *http.Request) bool { return h.hasPerm(r, "inventory.edit") }

// canEditPart: inventory.edit für dieses Ersatzteil – in einer seiner Abteilungen (Anlage,
// Orte mit Bestand oder Reservierung; ohne Abteilung: Recht irgendwo).
func (h *Handler) canEditPart(r *http.Request, id string) bool {
	return h.hasPermRec(r, "inventory.edit", "part", id)
}

// storagePaths liefert alle aktiven Lagerplaetze mit vollem Pfad.
func (h *Handler) storagePaths(ctx context.Context) ([]partnerOption, map[string]string) {
	rows, err := h.db.Query(ctx, `
		WITH RECURSIVE t AS (
			SELECT id, name::text AS path FROM storage_nodes WHERE parent_id IS NULL AND active
			UNION ALL
			SELECT n.id, t.path || ' › ' || n.name FROM storage_nodes n JOIN t ON n.parent_id = t.id WHERE n.active
		) SELECT id::text, path FROM t ORDER BY path`)
	byID := map[string]string{}
	if err != nil {
		return nil, byID
	}
	defer rows.Close()
	var list []partnerOption
	for rows.Next() {
		var o partnerOption
		if rows.Scan(&o.Value, &o.Label) == nil {
			list = append(list, o)
			byID[o.Value] = o.Label
		}
	}
	return list, byID
}

// ── Liste ────────────────────────────────────────────────────

type PartListRow struct {
	ID, PartNumber, Name, Category, ImageURL                 string
	ManufacturerID, ManufacturerName, SupplierID, Supplier   string
	Stock, MinQty, Unit, StatusKey, StatusLabel, StatusClass string
	Locations                                                int
	BuyerName                                                string
	Reserved                                                 string // reservierte Menge ("" = keine)
	LastCounted                                              string // „zuletzt gezählt“ (stock_counted.go)
}

type partCategoryTab struct {
	Key, Label string
	Count      int
}

type InventoryListData struct {
	BaseData
	Rows          []PartListRow
	Tabs          []partCategoryTab
	Category      string
	Status        string
	Query         string
	Total         int
	LowStock      int
	Critical      int
	Empty         int
	NoSupplier    int
	TotalValue    string
	CanEdit       bool
	CanBook       bool // Taste „Material buchen“
	Categories    []string
	LowStockParts []PartView // Kontextleiste
	Error         string
	// Baum und Detail (Paket 2 Material): Formular „Neues Teil“ im Baum-Modus
	// (inventory.create) und gewählter Lagerort (?lagerort=, "ohne" = ohne Lagerort)
	CanCreate bool
	Lagerort  string
}

const partNoCategory = "__none"

// inventoryPagePerms: wer Ersatzteile und Lager sehen darf – dieselben Rechte wie der
// Menüeintrag (nav.go), damit niemand ausgesperrt wird, der ihn heute sieht. Bis 0.82.98
// prüften Ersatzteilliste, Ersatzteil und Lager am Server gar nichts (nur das Menü).
var inventoryPagePerms = []string{"inventory.view", "inventory.edit", "inventory.book", "inventory.correct", "inventory.create"}

func (h *Handler) canSeeInventory(r *http.Request) bool {
	for _, p := range inventoryPagePerms {
		if h.hasPerm(r, p) {
			return true
		}
	}
	return false
}

// requireInventoryView: 403 ohne eines der Rechte (true = weiter).
func (h *Handler) requireInventoryView(w http.ResponseWriter, r *http.Request) bool {
	if h.canSeeInventory(r) {
		return true
	}
	http.Error(w, "keine berechtigung", http.StatusForbidden)
	return false
}

// partFilter: Auswahl der Ersatzteilliste (?cat=, ?status=, ?q=, ?tag=, ?lagerort=).
// Lagerort: Kennung eines Orts (samt sichtbarer Unterorte) oder "ohne" (kein Bestand an
// einem aktiven Ort).
type partFilter struct {
	Category, Status, Query, Tag, Lagerort string
}

// partStatusConds: Bedingung je Status der Liste („inactive“ ersetzt die Grundbedingung).
var partStatusConds = map[string]string{
	"low":        "sp.stock_qty <= sp.min_qty",
	"critical":   "sp.stock_qty <= sp.critical_qty",
	"empty":      "sp.stock_qty <= 0",
	"nosupplier": "sup.partner_id IS NULL",
	"inactive":   "",
	"locked":     "sp.locked_at IS NOT NULL",
}

func partFilterFrom(q url.Values) partFilter {
	f := partFilter{Category: q.Get("cat"), Status: q.Get("status"), Query: strings.TrimSpace(q.Get("q")),
		Tag: q.Get("tag"), Lagerort: strings.TrimSpace(q.Get("lagerort"))}
	if _, ok := partStatusConds[f.Status]; !ok {
		f.Status = ""
	}
	if f.Lagerort != "ohne" && !bareUUIDRe.MatchString(f.Lagerort) {
		f.Lagerort = ""
	}
	return f
}

// partListSQL: WITH-Teil der Ersatzteil-Abfragen – Abteilungen der Teile einmal je Abfrage
// (pdept, stock_scope.go), Lagerorte mit Bestand und reservierte Menge vorab summiert statt
// einer Unterabfrage je Zeile (Plan Architektur 5).
const partListSQL = `WITH ` + stockPartDeptCTE + `,
	stock_agg AS (SELECT part_id, COUNT(*) FILTER (WHERE qty <> 0) AS n FROM spare_part_stock GROUP BY 1),
	res_agg AS (SELECT part_id, SUM(qty) AS q FROM spare_part_reservations GROUP BY 1)
`

// sqlConds: Bedingungen samt Argumenten; "$?" im Text wird zum nächsten Platzhalter.
type sqlConds struct {
	where []string
	args  []any
}

func (c *sqlConds) add(cond string, v any) {
	c.args = append(c.args, v)
	c.where = append(c.where, strings.ReplaceAll(cond, "$?", "$"+strconv.Itoa(len(c.args))))
}

func (c *sqlConds) and() string { return strings.Join(c.where, " AND ") }

// inventoryScope: Abteilung und Lagerort (für Liste, Kennzahlen, Reiter und Baum gleich).
// sub: sichtbare Orte des Teilbaums von f.Lagerort (leer = keiner, dann nichts).
func inventoryScope(c *sqlConds, sc stockScope, lagerort string, sub []string) {
	switch {
	case sc.All:
	case sc.None():
		c.where = append(c.where, "false")
	default:
		c.args = append(c.args, sc.Arg())
		c.where = append(c.where, stockPartVisibleSQL("sp", len(c.args)))
	}
	switch {
	case lagerort == "":
	case lagerort == "ohne":
		c.where = append(c.where, `NOT EXISTS (SELECT 1 FROM spare_part_stock st JOIN storage_nodes n ON n.id = st.storage_node_id AND n.active
			WHERE st.part_id = sp.id AND st.qty <> 0)`)
	case len(sub) == 0:
		c.where = append(c.where, "false")
	default:
		c.add(`EXISTS (SELECT 1 FROM spare_part_stock st WHERE st.part_id = sp.id AND st.qty <> 0 AND st.storage_node_id = ANY($?::uuid[]))`, sub)
	}
}

// inventoryWhere: Bedingungen der Ersatzteilliste (Alias sp; Status „ohne Lieferant“ und die
// Suche brauchen die Verknüpfungen mf, sb und sup der Liste). Braucht partListSQL davor.
func inventoryWhere(f partFilter, sc stockScope, sub []string) (string, []any) {
	c := &sqlConds{where: []string{"sp.active"}}
	if f.Status == "inactive" { // deaktiviert/vorgemerkt, aber nicht vom Bereinigungslauf ausgeblendet
		c.where[0] = "NOT sp.active AND sp.hidden_at IS NULL"
	} else if cond := partStatusConds[f.Status]; cond != "" {
		c.where = append(c.where, cond)
	}
	inventoryScope(c, sc, f.Lagerort, sub)
	switch f.Category {
	case "":
	case partNoCategory:
		c.where = append(c.where, "COALESCE(sp.category, '') = ''")
	default:
		c.add("sp.category = $?", f.Category)
	}
	if f.Query != "" {
		c.add(`(sp.part_number || ' ' || sp.name || ' ' || COALESCE(sp.category, '') || ' ' || COALESCE(sp.manufacturer_part, '') || ' ' ||
		      COALESCE(mf.name, sp.manufacturer, '') || ' ' || COALESCE(sb.name, '') || ' ' || COALESCE(sup.supplier_part_no, '') || ' ' || COALESCE(sp.ean, '')) ILIKE $?`,
			likePattern(f.Query))
	}
	if f.Tag != "" {
		c.add(`sp.id IN (SELECT record_id FROM record_categories WHERE module = 'part' AND category_id::text = $?)`, f.Tag)
	}
	return c.and(), c.args
}

func (h *Handler) Inventory(w http.ResponseWriter, r *http.Request) {
	if !h.requireInventoryView(w, r) {
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	f := partFilterFrom(q)
	data := InventoryListData{
		CanBook:  h.canBookParts(r) || h.canCorrectParts(r),
		BaseData: h.baseData(r, "inventory", "Ersatzteillager", "Unter Mindestbestand"),
		Category: f.Category, Status: f.Status, Query: f.Query,
		CanEdit: h.canEditParts(r), Error: q.Get("err"),
		CanCreate: h.hasPerm(r, "inventory.create"), Lagerort: f.Lagerort,
	}
	// Abteilung (0.82.100): nur Teile, die die Person sehen darf; Fehler heißen „nichts sichtbar“
	sc, err := h.stockScopeFor(r)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilungen für die ersatzteilliste")
		sc = stockScope{}
	}
	// Lagerorte einmal laden: Ortsfilter (Teilbaum über die sichtbaren Orte, auch durch
	// inaktive Zwischenknoten hindurch), Export und Baum im neuen Rahmen aus derselben Abfrage
	export := q.Get("export") == "csv"
	lc := &stockListCtx{Scope: &sc, Filter: &f}
	var flat []treeFlat
	if h.db != nil && (data.NewFrame || f.Lagerort != "" || export) {
		nodes, nerr := h.stockNodes(ctx)
		if nerr != nil {
			componentLog("lager").Error().Err(nerr).Msg("lagerorte der ersatzteilliste")
			nodes = nil
		}
		lc.Nodes, lc.NodesOK = nodes, true
		flat = visibleStockNodes(nodes, sc, deptListHas)
	}
	var sub []string
	if bareUUIDRe.MatchString(f.Lagerort) {
		sub = storageSubtree(flat, f.Lagerort)
	}
	if export {
		h.inventoryExportCSV(w, r, f, sc, sub, flat)
		return
	}
	h.loadInventoryList(ctx, &data, f, sc, sub)
	lc.Total, lc.Value, lc.Totals = data.Total, data.TotalValue, true
	sel := stockSel{NodeID: f.Lagerort}
	if open := q.Get("open"); bareUUIDRe.MatchString(open) {
		for _, row := range data.Rows { // nur eine Zeile der Liste (sichtbar) wird aufgeklappt
			if row.ID == open {
				sel.OpenID = open
				break
			}
		}
	}
	h.attachStockTree(r, &data.BaseData, "parts", sel, lc)
	h.render(w, "inventory", data)
}

// loadInventoryList: Kennzahlen, Kategorie-Reiter und Zeilen der Ersatzteilliste – alle mit
// derselben Abteilungs- und Ortsbedingung (Kennzahlen zeigen nie mehr als die Liste).
func (h *Handler) loadInventoryList(ctx context.Context, data *InventoryListData, f partFilter, sc stockScope, sub []string) {
	scope := &sqlConds{where: []string{"sp.active"}}
	inventoryScope(scope, sc, f.Lagerort, sub)
	var value float64
	if err := h.db.QueryRow(ctx, partListSQL+`
		SELECT COUNT(*),
		       COUNT(*) FILTER (WHERE stock_qty <= min_qty AND stock_qty > critical_qty AND stock_qty > 0),
		       COUNT(*) FILTER (WHERE stock_qty <= critical_qty AND stock_qty > 0),
		       COUNT(*) FILTER (WHERE stock_qty <= 0),
		       COUNT(*) FILTER (WHERE NOT EXISTS (SELECT 1 FROM spare_part_suppliers s WHERE s.part_id = sp.id)),
		       COALESCE(SUM(stock_qty * price), 0)::float8
		FROM spare_parts sp WHERE `+scope.and(), scope.args...).Scan(&data.Total, &data.LowStock, &data.Critical, &data.Empty, &data.NoSupplier, &value); err != nil {
		componentLog("lager").Warn().Err(err).Msg("kennzahlen der ersatzteilliste")
	}
	data.TotalValue = formatEuro(value)

	if rows, err := h.db.Query(ctx, partListSQL+`
		SELECT COALESCE(sp.category, ''), COUNT(*) FROM spare_parts sp WHERE `+scope.and()+`
		GROUP BY 1 ORDER BY (COALESCE(sp.category, '') = ''), lower(COALESCE(sp.category, ''))`, scope.args...); err == nil {
		for rows.Next() {
			var t partCategoryTab
			if rows.Scan(&t.Key, &t.Count) == nil {
				t.Label = t.Key
				if t.Key == "" {
					t.Key, t.Label = partNoCategory, "Ohne Kategorie"
				} else {
					data.Categories = append(data.Categories, t.Key)
				}
				data.Tabs = append(data.Tabs, t)
			}
		}
		rows.Close()
	}

	rows, err := h.inventoryRows(ctx, f, sc, sub, inventoryListLimit)
	if err != nil {
		data.Error = err.Error()
		return
	}
	h.addLastCounted(ctx, data.Lang, sc, rows)
	data.Rows = rows
	for _, p := range rows {
		if p.StatusKey != "ok" && len(data.LowStockParts) < 15 {
			data.LowStockParts = append(data.LowStockParts, PartView{ID: p.ID, Name: p.Name, StockQty: p.Stock,
				StatusDot: map[string]string{"low": "d-amber", "critical": "d-red", "empty": "d-red"}[p.StatusKey]})
		}
	}
}

const (
	inventoryListLimit = 2000  // Zeilen der Ersatzteilliste
	inventoryCSVLimit  = 50000 // Zeilen im Export
)

// inventoryRows: Zeilen der Ersatzteilliste (Auswahl f, Abteilung sc, Teilbaum sub), höchstens limit.
func (h *Handler) inventoryRows(ctx context.Context, f partFilter, sc stockScope, sub []string, limit int) ([]PartListRow, error) {
	where, args := inventoryWhere(f, sc, sub)
	rows, err := h.db.Query(ctx, partListSQL+`
		SELECT sp.id::text, sp.part_number, sp.name, COALESCE(sp.category, ''), COALESCE(sp.description, ''),
		       COALESCE(sp.manufacturer_id::text, ''), COALESCE(NULLIF(mf.name, ''), sp.manufacturer, ''),
		       COALESCE(sup.partner_id::text, ''), COALESCE(sb.name, ''),
		       sp.stock_qty::float8, sp.min_qty::float8, sp.critical_qty::float8, sp.unit,
		       COALESCE(sa.n, 0),
		       COALESCE(TRIM(bu.first_name || ' ' || bu.last_name), ''),
		       COALESCE(ra.q, 0)::float8
		FROM spare_parts sp
		LEFT JOIN stock_agg sa ON sa.part_id = sp.id
		LEFT JOIN res_agg ra ON ra.part_id = sp.id
		LEFT JOIN business_partners mf ON mf.id = sp.manufacturer_id
		LEFT JOIN LATERAL (SELECT s.partner_id, s.supplier_part_no FROM spare_part_suppliers s
		                   WHERE s.part_id = sp.id ORDER BY s.preferred DESC, s.price NULLS LAST LIMIT 1) sup ON true
		LEFT JOIN business_partners sb ON sb.id = sup.partner_id
		LEFT JOIN users bu ON bu.id = sp.buyer_id
		WHERE `+where+`
		ORDER BY sp.name LIMIT `+strconv.Itoa(limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PartListRow
	for rows.Next() {
		var p PartListRow
		var desc string
		var stock, min, crit, reserved float64
		if rows.Scan(&p.ID, &p.PartNumber, &p.Name, &p.Category, &desc, &p.ManufacturerID, &p.ManufacturerName,
			&p.SupplierID, &p.Supplier, &stock, &min, &crit, &p.Unit, &p.Locations, &p.BuyerName, &reserved) != nil {
			continue
		}
		if reserved > 0 {
			p.Reserved = formatQty(reserved)
		}
		_, p.ImageURL = splitPartImage(desc)
		p.Stock, p.MinQty = formatQty(stock), formatQty(min)
		p.StatusKey, p.StatusLabel, p.StatusClass = partStatus(stock, min, crit)
		out = append(out, p)
	}
	return out, rows.Err()
}

// addLastCounted: Spalte „Zuletzt gezählt“ der Liste und des Exports.
func (h *Handler) addLastCounted(ctx context.Context, lang string, sc stockScope, rows []PartListRow) {
	ids := make([]string, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	counted := h.partsLastCounted(ctx, lang, sc, ids)
	for i := range rows {
		rows[i].LastCounted = counted[rows[i].ID]
	}
}

// inventoryCSVHead: Spalten des Exports der Ersatzteilliste.
var inventoryCSVHead = []string{"Teilenummer", "Name", "Kategorie", "Hersteller", "Hauptlieferant", "Bestand",
	"Mindestbestand", "Einheit", "Status", "Lagerorte", "Zuletzt gezählt"}

// inventoryCSVRecords: Zeilen des Exports; locs = sichtbare Lagerorte (Pfade) je Teil.
func inventoryCSVRecords(rows []PartListRow, locs map[string][]string) [][]string {
	out := make([][]string, 0, len(rows))
	for _, p := range rows {
		out = append(out, []string{p.PartNumber, p.Name, p.Category, p.ManufacturerName, p.Supplier, p.Stock,
			p.MinQty, p.Unit, p.StatusLabel, strings.Join(locs[p.ID], "; "), p.LastCounted})
	}
	return out
}

// inventoryExportCSV: GET /inventory?export=csv – die Liste mit derselben Auswahl, Abteilung
// und demselben Ort wie auf der Seite; als Lagerorte nur sichtbare Pfade (flat), Bestand an
// fremden Orten steht nur in der Summe.
func (h *Handler) inventoryExportCSV(w http.ResponseWriter, r *http.Request, f partFilter, sc stockScope, sub []string, flat []treeFlat) {
	ctx := r.Context()
	fail := func(err error) {
		componentLog("lager").Error().Err(err).Msg("ersatzteilliste exportieren")
		http.Error(w, tr(h.requestLang(r), "Die Daten konnten nicht geladen werden."), http.StatusInternalServerError)
	}
	rows, err := h.inventoryRows(ctx, f, sc, sub, inventoryCSVLimit+1)
	if err != nil {
		fail(err)
		return
	}
	if len(rows) > inventoryCSVLimit {
		http.Error(w, fmt.Sprintf(tr(h.requestLang(r), "Mehr als %d Ersatzteile – bitte den Filter enger stellen und erneut exportieren."), inventoryCSVLimit),
			http.StatusRequestEntityTooLarge)
		return
	}
	h.addLastCounted(ctx, h.requestLang(r), sc, rows)
	paths := make(map[string]string, len(flat))
	for _, n := range flat {
		paths[n.ID] = n.Path
	}
	ids := make([]string, 0, len(rows))
	for _, p := range rows {
		ids = append(ids, p.ID)
	}
	locs := map[string][]string{}
	if len(ids) > 0 {
		lr, err := h.db.Query(ctx, `SELECT part_id::text, storage_node_id::text FROM spare_part_stock
			WHERE qty <> 0 AND part_id = ANY($1::uuid[])`, ids)
		if err != nil {
			fail(err)
			return
		}
		for lr.Next() {
			var pid, nid string
			if lr.Scan(&pid, &nid) == nil && paths[nid] != "" {
				locs[pid] = append(locs[pid], paths[nid])
			}
		}
		lr.Close()
		if err := lr.Err(); err != nil {
			fail(err)
			return
		}
		for id := range locs {
			sort.Slice(locs[id], func(i, j int) bool { return naturalLess(locs[id][i], locs[id][j]) })
		}
	}
	writeListCSV(w, "ersatzteile_"+time.Now().Format("2006-01-02")+".csv", inventoryCSVHead, inventoryCSVRecords(rows, locs))
}

// ── Detail ───────────────────────────────────────────────────

type PartMaster struct {
	ID, PartNumber, Name, Description, ImageURL, Category, Unit string
	ManufacturerID, ManufacturerName, ManufacturerLegacy        string
	ManufacturerPart                                            string
	EAN                                                         string // EAN/GTIN (migrations/130)
	MinQty, CriticalQty, ReorderQty, Price, StockQty            float64
	ReservedQty                                                 float64 // abgebucht, noch nicht verbraucht
	InfraID, InfraName, BuyerID, BuyerName                      string
	StatusKey, StatusLabel, StatusClass                         string
	CreatedAt, UpdatedAt                                        string
	BMKind                                                      string // Betriebsmittel-Art (bm_loan.go)
	LoanDays                                                    int    // übliche Leihdauer, 0 = keine
}

// fmt-Helfer fuer Templates (Komma statt Punkt)
func (p PartMaster) Q(v float64) string { return formatQty(v) }
func (p PartMaster) E(v float64) string { return formatEuro(v) }

// Eingabewert fuer number-Felder (Punkt als Dezimaltrenner)
func (p PartMaster) In(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

type partnerContact struct {
	ID, Name, Phone, Email, Website, Hotline string
}

type PartStockRow struct {
	NodeID, Path, Qty string
	Reserved          string // reservierte Menge an diesem Lagerplatz ("" = keine)
}

// PartReservationRow: aktive Reservierung eines Teils fuer einen Vorgang.
type PartReservationRow struct {
	ID, Kind, RefID, RefLabel, RefURL, Path, Qty, User, Date string
	QtyRaw                                                   float64
	CanReturn                                                bool // Zurückbuchen; an einer Anlage auch „Verbraucht“
	Archived                                                 bool // Vorgang archiviert: erst zurückholen
}

type PartMovementRow struct {
	Date, TypeKey, TypeLabel, Qty, Before, After, Path, User, Reference, Notes string
	RecordURL, RecordLabel                                                     string
}

type PartUsageRow struct {
	ModuleLabel, Title, URL, Qty, Date string
}

type PartDetailData struct {
	BaseData
	Tab, Message, Error  string
	CanEdit, CanPartners bool
	CanMovements         bool // Seite Lagerbewegungen (inventory.view)
	CanPurchasing        bool
	Part                 PartMaster
	Manufacturer         *partnerContact
	MainSupplier         *PartSupplierView
	MainSupplierID       string
	MainSupplierContact  *partnerContact
	Suppliers            []PartSupplierView
	Purchases            []purchaseLinkView // Bestellvorgänge mit diesem Teil
	CanPurchase          bool               // Bestellvorgang anlegen
	Stock                []PartStockRow
	Reservations         []PartReservationRow
	StockValue           string
	Movements            []PartMovementRow
	RecentMoves          []PartMovementRow // „Letzte Bewegungen“ (5) der Übersicht, immer neueste zuerst
	MovesBar             SortBar
	Usage                []PartUsageRow
	UsedIn               []PartUsedInRow // Geräte, die das Teil brauchen („Verwendet in“)
	UsedInForeign        int             // weitere Geräte in anderen Abteilungen, ohne Namen
	InfraLocked          bool            // Anlage des Teils ist im Bau und für die Person gesperrt: nur Pfad bis zum obersten Knoten
	CanUsedIn            bool            // Anlagen am Teil eintragen: infrastructure.edit an mindestens einer Stelle
	Categories           []string
	Users                []UserOption
	SupplierOptions      []partnerOption
	StorageOptions       []partnerOption
	// Kanban (Reiter „Kanban“, migrations/132)
	Kanban         *kanbanLoopView
	CanKanban      bool // Regelkreis einrichten
	CanKanbanView  bool // Reiter sehen
	CanCardActions bool
	CanBook        bool
	Contracts      []contractView
	// Betriebsmittel: Art pflegen; offene Leihen (Summe für alle, Zeilen nach bm_loan.go)
	CanBMKind bool
	LoanSum   string
	Tooling   *toolingPartCard // Karte „Werkzeugarchiv“ (nur neuer Rahmen)
	Loans     []bmLoanRow
}

var movementTypeLabels = map[string]string{
	"in": "Zugang", "out": "Abgang", "transfer": "Umlagerung", "correction": "Korrektur", "inventory": "Inventur",
	"reserve": "Reservierung", "unreserve": "Rückbuchung Reservierung",
	"consume": "Verbrauch aus Reservierung", "count": "Zählung ohne Abweichung", "storno": "Storno",
}

// movementLabel: Art einer Lagerbewegung; die Zielseite einer Umbuchung (Art „in“ mit
// transfer_id, seit 0.82.103) ist kein Wareneingang und heißt auch nicht so.
func movementLabel(typ string, transfer bool) string {
	if transfer && typ == "in" {
		return "Umlagerung (Zugang)"
	}
	return movementTypeLabels[typ]
}

func (h *Handler) loadPartMaster(ctx context.Context, id string) (PartMaster, error) {
	var p PartMaster
	var desc string
	var returnable, consumable bool
	var created, updated time.Time
	err := h.db.QueryRow(ctx, `
		SELECT sp.id::text, sp.part_number, sp.name, COALESCE(sp.description, ''), COALESCE(sp.category, ''), sp.unit,
		       COALESCE(sp.manufacturer_id::text, ''), COALESCE(mf.name, ''), COALESCE(sp.manufacturer, ''),
		       COALESCE(sp.manufacturer_part, ''), COALESCE(sp.ean, ''),
		       sp.min_qty::float8, sp.critical_qty::float8, sp.reorder_qty::float8, sp.price::float8, sp.stock_qty::float8,
		       COALESCE((SELECT SUM(rv.qty) FROM spare_part_reservations rv WHERE rv.part_id = sp.id), 0)::float8,
		       COALESCE(sp.infrastructure_id::text, ''), COALESCE(i.name, ''),
		       COALESCE(sp.buyer_id::text, ''), COALESCE(TRIM(bu.first_name || ' ' || bu.last_name), ''),
		       sp.created_at, sp.updated_at, sp.returnable, sp.bm_consumable, COALESCE(sp.loan_days, 0)
		FROM spare_parts sp
		LEFT JOIN business_partners mf ON mf.id = sp.manufacturer_id
		LEFT JOIN infrastructure i ON i.id = sp.infrastructure_id
		LEFT JOIN users bu ON bu.id = sp.buyer_id
		WHERE sp.id = $1::uuid`, id).Scan(&p.ID, &p.PartNumber, &p.Name, &desc, &p.Category, &p.Unit,
		&p.ManufacturerID, &p.ManufacturerName, &p.ManufacturerLegacy, &p.ManufacturerPart, &p.EAN,
		&p.MinQty, &p.CriticalQty, &p.ReorderQty, &p.Price, &p.StockQty, &p.ReservedQty,
		&p.InfraID, &p.InfraName, &p.BuyerID, &p.BuyerName, &created, &updated, &returnable, &consumable, &p.LoanDays)
	if err != nil {
		return p, err
	}
	p.BMKind = bmKindOf(returnable, consumable)
	p.Description, p.ImageURL = splitPartImage(desc)
	p.StatusKey, p.StatusLabel, p.StatusClass = partStatus(p.StockQty, p.MinQty, p.CriticalQty)
	p.CreatedAt, p.UpdatedAt = created.Local().Format("02.01.2006"), updated.Local().Format("02.01.2006 15:04")
	return p, nil
}

func (h *Handler) partnerContactInfo(ctx context.Context, id string, forParts bool) *partnerContact {
	if id == "" {
		return nil
	}
	c := &partnerContact{ID: id}
	// Fuer Ersatzteile zuerst die Ersatzteil-Kontakte, sonst Zentrale
	phoneExpr, mailExpr := "phone", "email"
	if forParts {
		phoneExpr = "COALESCE(NULLIF(spare_parts_phone, ''), NULLIF(service_phone, ''), phone)"
		mailExpr = "COALESCE(NULLIF(spare_parts_email, ''), NULLIF(order_email, ''), email)"
	}
	if err := h.db.QueryRow(ctx, `SELECT name, `+phoneExpr+`, `+mailExpr+`, website, support_hotline FROM business_partners WHERE id = $1::uuid`, id).
		Scan(&c.Name, &c.Phone, &c.Email, &c.Website, &c.Hotline); err != nil {
		return nil
	}
	return c
}

func (h *Handler) PartDetailPage(w http.ResponseWriter, r *http.Request) {
	if !h.requireInventoryView(w, r) {
		return
	}
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	// Abteilung (0.82.100): ein Teil, das die Person nicht sehen darf, gilt als nicht vorhanden
	if !h.canSeePart(r, id) {
		http.Redirect(w, r, "/inventory?err="+url.QueryEscape("Ersatzteil nicht gefunden"), http.StatusFound)
		return
	}
	p, err := h.loadPartMaster(ctx, id)
	if err != nil {
		http.Redirect(w, r, "/inventory?err="+url.QueryEscape("Ersatzteil nicht gefunden"), http.StatusFound)
		return
	}
	q := r.URL.Query()
	data := PartDetailData{
		CanMovements: h.hasPerm(r, "inventory.view"),
		BaseData:     h.baseData(r, "inventory", p.Name, "Ersatzteil"),
		Tab:          q.Get("tab"), Message: q.Get("msg"), Error: q.Get("err"),
		CanEdit: h.canEditPart(r, id), CanPartners: h.canEditPartners(r),
		Part: p,
	}
	data.InfraLocked = h.partMaskInfra(r, &data.Part)
	sc, scErr := h.stockScopeFor(r)
	if scErr != nil {
		componentLog("lager").Error().Err(scErr).Msg("abteilungen für das ersatzteil")
		sc = stockScope{}
	}
	data.CanPurchasing = data.CanEdit || data.CanPartners
	data.CanBMKind = h.hasPermRec(r, "bm.admin", "part", id)
	data.LoanSum, data.Loans = h.bmLoanCard(r, inventory.BMLoanFilter{Part: id})
	if data.NewFrame {
		data.Tooling = h.toolingPartCardFor(r, id)
	}
	if data.Tab == "" {
		data.Tab = "overview"
	}
	data.Manufacturer = h.partnerContactInfo(ctx, p.ManufacturerID, true)
	data.Suppliers = h.partSuppliers(ctx, id)
	if h.canPurchaseView(r) {
		data.Purchases = h.purchasesFor(ctx, id, "")
		data.CanPurchase = h.hasPerm(r, permPurchaseEdit)
	}
	if len(data.Suppliers) > 0 {
		main := data.Suppliers[0] // bevorzugt, sonst guenstigster (Sortierung in partSuppliers)
		data.MainSupplier = &main
		data.MainSupplierID = main.PartnerID
		data.MainSupplierContact = h.partnerContactInfo(ctx, main.PartnerID, true)
	}

	// Lagerorte: nur sichtbare mit Pfad; Bestand an Orten fremder Abteilungen mit Menge, ohne Pfad
	storageOpts, visPaths, foreign := h.stockVisiblePaths(ctx, sc)
	paths := map[string]string{}
	for nid := range foreign {
		paths[nid] = stockNodePath(data.Lang, nid, visPaths, foreign)
	}
	for nid, pth := range visPaths {
		paths[nid] = pth
	}
	data.Stock = h.partStockRows(ctx, sc, id, paths)
	data.StockValue = formatEuro(p.StockQty * p.Price)
	refSight := h.movesRefSightOrNone(r) // Vorgänge und Anlagen an Reservierungen, Bewegungen und Verwendung
	data.Reservations = h.partReservations(r, refSight, id, paths)

	movMode := h.sortMode(r, "moves")
	data.Movements = h.partMovements(ctx, refSight, id, paths, 150, movMode)
	data.MovesBar = h.sortBar(r, "moves", movMode, r.URL.Path+"?tab=stock", "")
	if movMode == listsort.Newest {
		data.RecentMoves = data.Movements
	} else {
		data.RecentMoves = h.partMovements(ctx, refSight, id, paths, 5, listsort.Newest)
	}
	if len(data.RecentMoves) > 5 {
		data.RecentMoves = data.RecentMoves[:5]
	}

	data.Usage = h.partUsage(ctx, refSight, id)
	data.UsedIn, data.UsedInForeign = h.partUsedIn(r, id)
	data.CanUsedIn = h.hasPerm(r, "infrastructure.edit") // je Anlage prüft der Server noch einmal (savePartUses)

	if rows, err := h.db.Query(ctx, `SELECT DISTINCT category FROM spare_parts WHERE category <> '' ORDER BY category`); err == nil {
		for rows.Next() {
			var c string
			if rows.Scan(&c) == nil {
				data.Categories = append(data.Categories, c)
			}
		}
		rows.Close()
	}
	if data.CanEdit || data.CanPurchasing {
		data.Users = h.userOptions(ctx)
		data.SupplierOptions = h.supplierOptions(ctx)
		data.StorageOptions = storageOpts
	}
	data.CanBook = h.systemBookOK(r) && (h.hasPermRec(r, "inventory.book", "part", id) || h.hasPermRec(r, "inventory.correct", "part", id))
	data.CanKanban = h.canKanbanSetup(r)
	data.CanKanbanView = data.CanKanban || h.canProcurement(r)
	data.CanCardActions = h.canBookParts(r) || h.canProcureOrder(r)
	if data.CanKanbanView {
		h.kanbanSync(ctx, id)
		data.Kanban = h.kanbanLoop(ctx, id)
		if data.CanKanban {
			data.StorageOptions = storageOpts
			data.SupplierOptions = h.supplierOptions(ctx)
			data.Contracts = h.contractsList(ctx, "", true)
		}
	}
	h.attachStockTree(r, &data.BaseData, "part", stockSel{PartID: id}, &stockListCtx{Scope: &sc})
	h.render(w, "inventory_detail", data)
}

// partReservations: offene Reservierungen eines Teils; paths = Pfad je Ort. „Zurückbuchen“ steht nur,
// wo es geht: am Vorgang nach der Regel in record_material.go, an einer sichtbaren Anlage (dort auch
// „Verbraucht“) mit dem Recht zum Buchen in ihrer Abteilung (plantReservationOK) – und beides nur, wenn die
// Person auch an den Lagerort der Reservierung darf (reservationPlaceOK). Je Bezug einmal geprüft.
func (h *Handler) partReservations(r *http.Request, sight movesRefSight, partID string, paths map[string]string) []PartReservationRow {
	res, err := h.inv.Reservations(r.Context(), partID)
	if err != nil {
		componentLog("lager").Error().Err(err).Str("teil", partID).Msg("reservierungen des teils laden")
		return nil
	}
	out := make([]PartReservationRow, 0, len(res))
	visible := h.reservationsVisible(r.Context(), sight, partID)
	type check struct {
		g    materialGrant
		code int
	}
	checked, places := map[string]check{}, map[string]bool{} // je Bezug; je Bezug und Lagerort
	for _, rv := range res {
		typ := reservationTyp(rv.Kind)
		c, ok := checked[typ+rv.RefID]
		if !ok {
			if typ == movesInfraRef.ref {
				c.code, _ = h.plantReservationOK(r, rv.RefID)
			} else {
				c.g, c.code, _ = h.materialCheck(r, typ, rv.RefID, MaterialRemove)
			}
			checked[typ+rv.RefID] = c
		}
		code := c.code
		if code == 0 {
			at := typ + rv.RefID + rv.StorageNodeID
			place, ok := places[at]
			if !ok {
				place = h.reservationPlaceOK(r, c.g, rv)
				places[at] = place
			}
			if !place {
				code = http.StatusForbidden
			}
		}
		lockedPlant := rv.Kind == movesInfraRef.ref && sight.cs.Locked(rv.RefID)
		if !visible[rv.ID] { // nur die Art, kein Titel, kein Verweis
			rv.RefTitle, rv.RefURL = "", ""
			if rv.Kind == movesInfraRef.ref { // ihre Kennung stünde in den Tasten
				rv.RefID, code = "", http.StatusForbidden
			}
		}
		href, label := movesLink(sight.lang, rv.KindLabel, rv.RefTitle, rv.RefURL)
		if lockedPlant {
			href, label = "", tr(sight.lang, constructionNeutralName)
		}
		out = append(out, PartReservationRow{
			CanReturn: code == 0, Archived: code == inventory.ErrRecordArchived.Status,
			ID: rv.ID, Kind: rv.Kind, RefID: rv.RefID, RefLabel: label, RefURL: href,
			Path: paths[rv.StorageNodeID], Qty: formatQty(rv.Qty), QtyRaw: rv.Qty, User: rv.CreatedByName,
			Date: rv.CreatedAt.Local().Format("02.01.2006 15:04"),
		})
	}
	return out
}

// reservationPlaceOK: darf die Person an den Lagerort der Reservierung? Am Vorgang nach der Regel der
// Auswahl (g aus materialCheck), an der Anlage wie beim Buchen am Ort. Fehler: nein.
func (h *Handler) reservationPlaceOK(r *http.Request, g materialGrant, rv *inventory.Reservation) bool {
	if rv.Kind == movesInfraRef.ref {
		return h.bookAllowedAt(r, "inventory.book", rv.PartID, rv.StorageNodeID)
	}
	ok, err := h.materialNodeOK(g, rv.StorageNodeID)
	if err != nil {
		componentLog("lager").Error().Err(err).Str("teil", rv.PartID).Msg("lagerort der reservierung prüfen")
	}
	return err == nil && ok
}

// reservationsVisible: Reservierungen eines Teils, deren Vorgang (oder Anlage) die Person sehen darf – dieselbe
// Regel wie bei den Bewegungen (movement_ref.go). Fehler: keine.
func (h *Handler) reservationsVisible(ctx context.Context, sight movesRefSight, partID string) map[string]bool {
	out := map[string]bool{}
	refs := movesAllRefs()
	rows, err := h.db.Query(ctx, `WITH `+movesDeptCTE+` SELECT rv.id::text, CASE rv.kind`+movesEach(refs, "", func(d movesRefDef) string {
		return "\n\t\t       WHEN '" + d.ref + "' THEN " + sight.visibleSQL(d, 2)
	})+` ELSE false END
		FROM spare_part_reservations rv`+movesEach(refs, "", func(d movesRefDef) string {
		return fmt.Sprintf("\n\t\tLEFT JOIN %[1]s %[2]s ON rv.kind = '%[3]s' AND %[2]s.id = rv.ref_id", d.table, d.alias, d.ref)
	})+`
		WHERE rv.part_id = $1::uuid`, append([]any{partID}, sight.recArgs()...)...)
	if err != nil {
		componentLog("lager").Error().Err(err).Str("teil", partID).Msg("sicht auf reservierungen")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var ok bool
		if err := rows.Scan(&id, &ok); err != nil {
			componentLog("lager").Error().Err(err).Str("teil", partID).Msg("sicht auf reservierung lesen")
			continue
		}
		out[id] = ok
	}
	if err := rows.Err(); err != nil {
		componentLog("lager").Error().Err(err).Str("teil", partID).Msg("sicht auf reservierungen unvollständig")
	}
	return out
}

// partUsage: wofür ein Teil verbraucht wurde, je Vorgang (oder Anlage) eine Zeile; ohne Sicht auf ihn nur Art
// und Menge.
func (h *Handler) partUsage(ctx context.Context, sight movesRefSight, partID string) []PartUsageRow {
	rows, err := h.db.Query(ctx, `WITH `+movesDeptCTE+`
		SELECT label, url, title, ok, SUM(net)::float8, MAX(at) FROM (`+movesEach(movesAllRefs(), " UNION ALL ", func(d movesRefDef) string {
		more := ""
		if d.Key == movesInfraRef.Key { // sonst zählt die Buchung schon beim Vorgang
			more = movesEach(movesRefKinds, "", func(k movesRefDef) string { return " AND sm." + k.col + " IS NULL" })
		}
		return fmt.Sprintf(`
			SELECT '%[1]s' AS label, '%[2]s' || %[3]s.id AS url, %[3]s.%[4]s::text AS title, %[5]s AS ok,
			       %[9]s AS net, sm.created_at AS at
			  FROM stock_movements sm JOIN %[6]s %[3]s ON %[3]s.id = sm.%[7]s
			 WHERE sm.part_id = $1::uuid AND sm.type IN %[10]s%[8]s`,
			d.Label, d.URL, d.alias, d.title, sight.visibleSQL(d, 2), d.table, d.col, more, consumedSQL, consumedTypesSQL)
	})+`
		) x GROUP BY label, url, title, ok ORDER BY MAX(at) DESC LIMIT 200`, append([]any{partID}, sight.recArgs()...)...)
	if err != nil {
		componentLog("lager").Error().Err(err).Str("teil", partID).Msg("verwendung des teils laden")
		return nil
	}
	defer rows.Close()
	var out []PartUsageRow
	for rows.Next() {
		var us PartUsageRow
		var qty float64
		var at time.Time
		var ok bool
		if err := rows.Scan(&us.ModuleLabel, &us.URL, &us.Title, &ok, &qty, &at); err != nil {
			componentLog("lager").Error().Err(err).Str("teil", partID).Msg("verwendung des teils lesen")
			continue
		}
		if !ok {
			plant, isPlant := strings.CutPrefix(us.URL, movesInfraRef.URL)
			us.URL, us.Title = movesLink(sight.lang, us.ModuleLabel, "", "")
			if isPlant && sight.cs.Locked(plant) {
				us.Title = tr(sight.lang, constructionNeutralName)
			}
		}
		us.Qty, us.Date = formatQty(qty), at.Local().Format("02.01.2006")
		out = append(out, us)
	}
	if err := rows.Err(); err != nil {
		componentLog("lager").Error().Err(err).Str("teil", partID).Msg("verwendung des teils unvollständig")
	}
	return out
}

// partStockRows: Bestand und Reservierung eines Teils je Lagerort; paths = Pfad je Ort (fremde
// Orte als „Lagerort einer anderen Abteilung“, stockNodePath), sonst „nicht mehr aktiv“. Die Kennung
// (für das Etikett) nur an Orten, die die Person mit sc sieht – auch an nicht mehr aktiven.
func (h *Handler) partStockRows(ctx context.Context, sc stockScope, id string, paths map[string]string) []PartStockRow {
	rows, err := h.db.Query(ctx, `
		SELECT CASE WHEN `+stockNodeColVisibleSQL("COALESCE(st.storage_node_id, rv.storage_node_id)", 2)+` THEN COALESCE(st.storage_node_id, rv.storage_node_id)::text ELSE '' END,
		       COALESCE(st.storage_node_id, rv.storage_node_id)::text, COALESCE(st.qty, 0)::float8, COALESCE(rv.qty, 0)::float8
		FROM (SELECT storage_node_id, qty FROM spare_part_stock WHERE part_id = $1::uuid AND qty <> 0) st
		FULL JOIN (SELECT storage_node_id, SUM(qty) AS qty FROM spare_part_reservations WHERE part_id = $1::uuid GROUP BY storage_node_id) rv
		  ON rv.storage_node_id = st.storage_node_id`, id, sc.Arg())
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []PartStockRow
	for rows.Next() {
		var s PartStockRow
		var node string
		var qty, res float64
		if rows.Scan(&s.NodeID, &node, &qty, &res) == nil {
			s.Path, s.Qty = paths[node], formatQty(qty)
			if res > 0 {
				s.Reserved = formatQty(res)
			}
			if s.Path == "" {
				s.Path = "(Lagerplatz nicht mehr aktiv)"
			}
			out = append(out, s)
		}
	}
	return out
}

func partRedirect(w http.ResponseWriter, r *http.Request, id, tab, msg string, err error) {
	target := "/inventory/" + id + "?tab=" + url.QueryEscape(tab)
	if err != nil {
		target += "&err=" + url.QueryEscape(friendlyPartError(err))
	} else if msg != "" {
		target += "&msg=" + url.QueryEscape(msg)
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func friendlyPartError(err error) string {
	s := err.Error()
	if strings.Contains(s, "idx_spare_partno") {
		return "Diese Teilenummer ist bereits vergeben"
	}
	if t := friendlyDBError(err); t != s {
		return t
	}
	return plainErr(err)
}

// plainErr: Fehler für die Anzeige auf den Lagerseiten. Der Kern fängt klein an („nicht genug Bestand
// am Lagerort“), hier steht ein großer Anfang; Texte der Datenbank werden zum allgemeinen Satz.
func plainErr(err error) string { return upperFirst(database.UserError(err).Error()) }

func formFloat(r *http.Request, key string) (float64, error) {
	v, err := parseOptFloat(r.FormValue(key))
	if err != nil {
		return 0, err
	}
	if v == nil {
		return 0, nil
	}
	return *v, nil
}

// mayClearPartInfra: Anlage eines Ersatzteils entfernen (wie mayClearRecordInfra). Das Teil
// gehört dann nur noch den Abteilungen seiner Orte mit Bestand oder Reservierung; bleibt keine
// übrig, obwohl die Anlage eine hatte, wäre es für alle mit einem Lager-Recht sichtbar – das
// darf nur, wer das Lager überall bearbeiten darf. Fehler heißen „nein“.
func (h *Handler) mayClearPartInfra(r *http.Request, id string) bool {
	if h.hasPermHook != nil {
		return h.hasPermHook(r, "inventory.edit")
	}
	if h.rbac == nil || h.db == nil {
		return false
	}
	if h.stockPermAll(r, "inventory.edit") {
		return true
	}
	var keeps bool
	if err := h.db.QueryRow(r.Context(), `SELECT
		    EXISTS (SELECT 1 FROM spare_part_stock st JOIN storage_department sd ON sd.storage_node_id = st.storage_node_id
		             WHERE st.part_id = $1::uuid AND st.qty <> 0)
		 OR EXISTS (SELECT 1 FROM spare_part_reservations rv JOIN storage_department sd ON sd.storage_node_id = rv.storage_node_id
		             WHERE rv.part_id = $1::uuid)
		 OR NOT EXISTS (SELECT 1 FROM spare_parts p JOIN infrastructure_department idp ON idp.infrastructure_id = p.infrastructure_id
		                 WHERE p.id = $1::uuid)`, id).Scan(&keeps); err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilungen des ersatzteils laden")
		return false
	}
	return keeps
}

// partInfraChange: darf das Teil id (leer = neues Teil) statt der Anlage oldInfra die Anlage newInfra
// bekommen ("" = keine)? Für die Stammdaten und die Schnittstelle (PartAssetAllowed).
//   - Eine neue Anlage braucht perm in deren Abteilung – sonst ließe sich das Teil in eine fremde
//     Abteilung schieben.
//   - Entfernen, wenn das Teil danach für alle sichtbar wäre, nur mit inventory.edit überall.
//
// code 0 = erlaubt, sonst Code und Text (deutsch, für tr). Nicht lesbare Abteilungen heißen 500.
func (h *Handler) partInfraChange(r *http.Request, perm, id, oldInfra, newInfra string) (code int, why string) {
	if newInfra != oldInfra {
		cs := h.constructionSight(r)
		if cs.Broken { // Sperre nicht lesbar: nichts erlauben, aber als Ladefehler melden
			return http.StatusInternalServerError, "Die Daten konnten nicht geladen werden."
		}
		if cs.Locked(oldInfra) || cs.Locked(newInfra) {
			return http.StatusForbidden, msgConstructionLocked
		}
	}
	switch {
	case newInfra == oldInfra:
		return 0, ""
	case newInfra == "":
		if !h.mayClearPartInfra(r, id) {
			return http.StatusForbidden, "Die Anlage entfernen darf nur, wer das Lager überall bearbeiten darf – das Teil wäre danach für alle sichtbar."
		}
		return 0, ""
	case !bareUUIDRe.MatchString(newInfra):
		return http.StatusBadRequest, "Diese Anlage gibt es nicht."
	}
	depts, err := h.recordDepartmentsErr(r.Context(), "infrastructure", newInfra)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilung der anlage laden")
		return http.StatusInternalServerError, "Die Daten konnten nicht geladen werden."
	}
	if len(depts) == 0 { // ohne Abteilung – oder es gibt sie gar nicht
		var exists bool
		if err := h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM infrastructure WHERE id = $1::uuid)`, newInfra).Scan(&exists); err != nil {
			componentLog("lager").Error().Err(err).Msg("anlage suchen")
			return http.StatusInternalServerError, "Die Daten konnten nicht geladen werden."
		}
		if !exists {
			return http.StatusBadRequest, "Diese Anlage gibt es nicht."
		}
	}
	if h.rbac == nil || !h.hasPerm(r, perm) || !h.hasPermIn(r, perm, depts) {
		if perm == "inventory.create" {
			return http.StatusForbidden, "Für die Abteilung dieser Anlage fehlt das Recht „Lager: Ersatzteile und Lagerorte anlegen“."
		}
		return http.StatusForbidden, "Für die Abteilung dieser Anlage fehlt das Recht „Lager bearbeiten“."
	}
	return 0, ""
}

// PartMasterSaveWeb speichert die Stammdaten inkl. Hauptlieferant und
// protokolliert geaenderte Felder in der Historie.
func (h *Handler) PartMasterSaveWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.canEditPart(r, id) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	r.ParseForm()
	old, err := h.loadPartMaster(ctx, id)
	if err != nil {
		partRedirect(w, r, id, "master", "", err)
		return
	}
	v := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	n := PartMaster{
		PartNumber: v("part_number"), Name: v("name"), Category: v("category"), Unit: v("unit"),
		Description: v("description"), ImageURL: v("image_url"),
		ManufacturerID: v("manufacturer_id"), ManufacturerPart: v("manufacturer_part"), EAN: normGTIN(v("ean")),
		InfraID: v("infrastructure_id"), BuyerID: v("buyer_id"),
	}
	if n.Unit == "" {
		n.Unit = "Stück"
	}
	if n.PartNumber == "" || n.Name == "" {
		partRedirect(w, r, id, "master", "", errors.New("Teilenummer und Name sind Pflicht"))
		return
	}
	if raw := v("ean"); raw != "" && n.EAN == "" {
		partRedirect(w, r, id, "master", "", errors.New("EAN ungültig – 8, 12, 13 oder 14 Ziffern mit passender Prüfziffer"))
		return
	}
	for key, dst := range map[string]*float64{"min_qty": &n.MinQty, "critical_qty": &n.CriticalQty, "reorder_qty": &n.ReorderQty, "price": &n.Price} {
		if *dst, err = formFloat(r, key); err != nil {
			partRedirect(w, r, id, "master", "", err)
			return
		}
		if *dst < 0 {
			partRedirect(w, r, id, "master", "", errors.New("Mengen und Preise dürfen nicht negativ sein"))
			return
		}
	}
	supply, err := supplyConditionsFromForm(r)
	if err != nil {
		partRedirect(w, r, id, "master", "", err)
		return
	}
	// Gesperrte Anlage (im Bau): das Formular führt das Feld nicht – sie bleibt, wie sie ist
	if _, sent := r.Form["infrastructure_id"]; !sent && h.constructionSight(r).Locked(old.InfraID) {
		n.InfraID = old.InfraID
	}
	mainSupplier := v("main_supplier_id")
	if code, why := h.partInfraChange(r, "inventory.edit", id, old.InfraID, n.InfraID); code != 0 {
		partRedirect(w, r, id, "master", "", errors.New(tr(h.requestLang(r), why)))
		return
	}

	// Betriebsmittel-Art nur mit „Betriebsmittel verwalten“; ohne Feld bleibt sie, wie sie ist
	n.BMKind, n.LoanDays = old.BMKind, old.LoanDays
	var returnable, consumable bool
	if art := v("bm_art"); art != "" && h.hasPermRec(r, "bm.admin", "part", id) {
		if returnable, consumable, n.LoanDays, err = bmKindValues(art, v("loan_days")); err != nil {
			partRedirect(w, r, id, "master", "", err)
			return
		}
		n.BMKind = art
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		partRedirect(w, r, id, "master", "", err)
		return
	}
	defer tx.Rollback(ctx)
	if n.BMKind != old.BMKind || n.LoanDays != old.LoanDays {
		if _, err = tx.Exec(ctx, `UPDATE spare_parts SET returnable = $2, bm_consumable = $3, loan_days = NULLIF($4::int, 0) WHERE id = $1::uuid`,
			id, returnable, consumable, n.LoanDays); err != nil {
			partRedirect(w, r, id, "master", "", err)
			return
		}
	}
	if _, err = tx.Exec(ctx, `
		UPDATE spare_parts SET part_number=$1, name=$2, category=$3, unit=$4, description=$5,
		       manufacturer_id=NULLIF($6, '')::uuid, manufacturer_part=$7, min_qty=$8, critical_qty=$9, reorder_qty=$10,
		       price=$11, infrastructure_id=NULLIF($12, '')::uuid, buyer_id=NULLIF($13, '')::uuid, updated_at=NOW()
		WHERE id=$14::uuid`,
		n.PartNumber, n.Name, n.Category, n.Unit, joinPartImage(n.Description, n.ImageURL),
		n.ManufacturerID, n.ManufacturerPart, n.MinQty, n.CriticalQty, n.ReorderQty, n.Price,
		n.InfraID, n.BuyerID, id); err != nil {
		partRedirect(w, r, id, "master", "", err)
		return
	}
	if _, err = tx.Exec(ctx, `UPDATE spare_parts SET ean = $1 WHERE id = $2::uuid`, n.EAN, id); err != nil {
		partRedirect(w, r, id, "master", "", err)
		return
	}
	// Hauptlieferant = bevorzugter Lieferant mit Konditionen
	if mainSupplier != "" {
		if _, err = tx.Exec(ctx, `
			INSERT INTO spare_part_suppliers (part_id, partner_id, supplier_part_no, price, min_order_qty, lead_time_days, preferred, created_by)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, true, $7)
			ON CONFLICT (part_id, partner_id) DO UPDATE SET supplier_part_no = EXCLUDED.supplier_part_no, price = EXCLUDED.price,
			    min_order_qty = EXCLUDED.min_order_qty, lead_time_days = EXCLUDED.lead_time_days, preferred = true, updated_at = NOW()`,
			id, mainSupplier, supply.SupplierPartNo, supply.Price, supply.MinOrderQty, supply.LeadTimeDays, nullID(getUser(r).ID)); err == nil {
			_, err = tx.Exec(ctx, `UPDATE spare_part_suppliers SET preferred = false WHERE part_id = $1::uuid AND partner_id <> $2::uuid`, id, mainSupplier)
		}
	} else {
		_, err = tx.Exec(ctx, `UPDATE spare_part_suppliers SET preferred = false WHERE part_id = $1::uuid`, id)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		partRedirect(w, r, id, "master", "", err)
		return
	}
	h.logPartChanges(ctx, r, id, old, n)
	partRedirect(w, r, id, "overview", "Stammdaten gespeichert", nil)
}

func (h *Handler) logPartChanges(ctx context.Context, r *http.Request, id string, old, n PartMaster) {
	type diff struct{ field, o, n string }
	changes := []diff{
		{"Teilenummer", old.PartNumber, n.PartNumber}, {"Name", old.Name, n.Name},
		{"Kategorie", old.Category, n.Category}, {"Einheit", old.Unit, n.Unit},
		{"Beschreibung", old.Description, n.Description}, {"Teilebild", old.ImageURL, n.ImageURL},
		{"Hersteller-Teilenummer", old.ManufacturerPart, n.ManufacturerPart}, {"EAN", old.EAN, n.EAN},
		{"Mindestbestand", formatQty(old.MinQty), formatQty(n.MinQty)},
		{"Kritischer Bestand", formatQty(old.CriticalQty), formatQty(n.CriticalQty)},
		{"Nachbestellmenge", formatQty(old.ReorderQty), formatQty(n.ReorderQty)},
		{"Preis", formatEuro(old.Price), formatEuro(n.Price)},
		{"Hersteller", old.ManufacturerID, n.ManufacturerID}, {"Anlage", old.InfraID, n.InfraID},
		{"Einkäufer", old.BuyerID, n.BuyerID},
		{"Betriebsmittel-Art", bmKindLabel(old.BMKind), bmKindLabel(n.BMKind)},
		{"Leihdauer (Tage)", strconv.Itoa(old.LoanDays), strconv.Itoa(n.LoanDays)},
	}
	u := getUser(r)
	for _, c := range changes {
		if c.o == c.n {
			continue
		}
		_, _ = h.db.Exec(ctx, `
			INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, created_by, message)
			VALUES ('spare_part', $1::uuid, 'update', $2, $3, $4, $5, 'Stammdaten geändert')`,
			id, c.field, c.o, c.n, nullID(u.ID))
	}
}

// withTab haengt den aktiven Reiter an eine (ggf. schon parametrisierte) URL.
func withTab(target, tab string) string {
	if strings.Contains(target, "?") {
		return target + "&tab=" + url.QueryEscape(tab)
	}
	return target + "?tab=" + url.QueryEscape(tab)
}
