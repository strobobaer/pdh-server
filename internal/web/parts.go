package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"pdh/internal/core/listsort"
	"pdh/internal/modules/inventory"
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
	Categories    []string
	LowStockParts []PartView // Kontextleiste
	Error         string
}

const partNoCategory = "__none"

func (h *Handler) Inventory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	data := InventoryListData{
		BaseData: h.baseData(r, "inventory", "Ersatzteillager", "Unter Mindestbestand"),
		Category: q.Get("cat"), Status: q.Get("status"), Query: strings.TrimSpace(q.Get("q")),
		CanEdit: h.canEditParts(r), Error: q.Get("err"),
	}
	var value float64
	_ = h.db.QueryRow(ctx, `
		SELECT COUNT(*),
		       COUNT(*) FILTER (WHERE stock_qty <= min_qty AND stock_qty > critical_qty AND stock_qty > 0),
		       COUNT(*) FILTER (WHERE stock_qty <= critical_qty AND stock_qty > 0),
		       COUNT(*) FILTER (WHERE stock_qty <= 0),
		       COUNT(*) FILTER (WHERE NOT EXISTS (SELECT 1 FROM spare_part_suppliers s WHERE s.part_id = sp.id)),
		       COALESCE(SUM(stock_qty * price), 0)::float8
		FROM spare_parts sp WHERE active`).Scan(&data.Total, &data.LowStock, &data.Critical, &data.Empty, &data.NoSupplier, &value)
	data.TotalValue = formatEuro(value)

	if rows, err := h.db.Query(ctx, `
		SELECT COALESCE(category, ''), COUNT(*) FROM spare_parts WHERE active
		GROUP BY 1 ORDER BY (COALESCE(category, '') = ''), lower(COALESCE(category, ''))`); err == nil {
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

	where := []string{"sp.active"}
	var args []interface{}
	add := func(cond string, v interface{}) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "$?", "$"+strconv.Itoa(len(args))))
	}
	switch data.Category {
	case "":
	case partNoCategory:
		where = append(where, "COALESCE(sp.category, '') = ''")
	default:
		add("sp.category = $?", data.Category)
	}
	switch data.Status {
	case "low":
		where = append(where, "sp.stock_qty <= sp.min_qty")
	case "critical":
		where = append(where, "sp.stock_qty <= sp.critical_qty")
	case "empty":
		where = append(where, "sp.stock_qty <= 0")
	case "nosupplier":
		where = append(where, "sup.partner_id IS NULL")
	case "inactive": // deaktiviert/vorgemerkt, aber nicht vom Bereinigungslauf ausgeblendet
		where[0] = "NOT sp.active AND sp.hidden_at IS NULL"
	case "locked":
		where = append(where, "sp.locked_at IS NOT NULL")
	default:
		data.Status = ""
	}
	if data.Query != "" {
		add(`(sp.part_number || ' ' || sp.name || ' ' || COALESCE(sp.category, '') || ' ' || COALESCE(sp.manufacturer_part, '') || ' ' ||
		      COALESCE(mf.name, sp.manufacturer, '') || ' ' || COALESCE(sb.name, '') || ' ' || COALESCE(sup.supplier_part_no, '') || ' ' || COALESCE(sp.ean, '')) ILIKE $?`,
			likePattern(data.Query))
	}
	if tag := q.Get("tag"); tag != "" {
		add(`sp.id IN (SELECT record_id FROM record_categories WHERE module = 'part' AND category_id::text = $?)`, tag)
	}
	rows, err := h.db.Query(ctx, `
		SELECT sp.id::text, sp.part_number, sp.name, COALESCE(sp.category, ''), COALESCE(sp.description, ''),
		       COALESCE(sp.manufacturer_id::text, ''), COALESCE(NULLIF(mf.name, ''), sp.manufacturer, ''),
		       COALESCE(sup.partner_id::text, ''), COALESCE(sb.name, ''),
		       sp.stock_qty::float8, sp.min_qty::float8, sp.critical_qty::float8, sp.unit,
		       (SELECT COUNT(*) FROM spare_part_stock st WHERE st.part_id = sp.id AND st.qty <> 0),
		       COALESCE(TRIM(bu.first_name || ' ' || bu.last_name), ''),
		       COALESCE((SELECT SUM(rv.qty) FROM spare_part_reservations rv WHERE rv.part_id = sp.id), 0)::float8
		FROM spare_parts sp
		LEFT JOIN business_partners mf ON mf.id = sp.manufacturer_id
		LEFT JOIN LATERAL (SELECT s.partner_id, s.supplier_part_no FROM spare_part_suppliers s
		                   WHERE s.part_id = sp.id ORDER BY s.preferred DESC, s.price NULLS LAST LIMIT 1) sup ON true
		LEFT JOIN business_partners sb ON sb.id = sup.partner_id
		LEFT JOIN users bu ON bu.id = sp.buyer_id
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY sp.name LIMIT 2000`, args...)
	if err != nil {
		data.Error = err.Error()
	} else {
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
			data.Rows = append(data.Rows, p)
			if p.StatusKey != "ok" && len(data.LowStockParts) < 15 {
				data.LowStockParts = append(data.LowStockParts, PartView{ID: p.ID, Name: p.Name, StockQty: p.Stock,
					StatusDot: map[string]string{"low": "d-amber", "critical": "d-red", "empty": "d-red"}[p.StatusKey]})
			}
		}
		rows.Close()
	}
	h.render(w, "inventory", data)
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
}

var movementTypeLabels = map[string]string{
	"in": "Zugang", "out": "Abgang", "transfer": "Umlagerung", "correction": "Korrektur", "inventory": "Inventur",
	"reserve": "Reservierung", "unreserve": "Rückbuchung Reservierung",
}

func (h *Handler) loadPartMaster(ctx context.Context, id string) (PartMaster, error) {
	var p PartMaster
	var desc string
	var created, updated time.Time
	err := h.db.QueryRow(ctx, `
		SELECT sp.id::text, sp.part_number, sp.name, COALESCE(sp.description, ''), COALESCE(sp.category, ''), sp.unit,
		       COALESCE(sp.manufacturer_id::text, ''), COALESCE(mf.name, ''), COALESCE(sp.manufacturer, ''),
		       COALESCE(sp.manufacturer_part, ''), COALESCE(sp.ean, ''),
		       sp.min_qty::float8, sp.critical_qty::float8, sp.reorder_qty::float8, sp.price::float8, sp.stock_qty::float8,
		       COALESCE((SELECT SUM(rv.qty) FROM spare_part_reservations rv WHERE rv.part_id = sp.id), 0)::float8,
		       COALESCE(sp.infrastructure_id::text, ''), COALESCE(i.name, ''),
		       COALESCE(sp.buyer_id::text, ''), COALESCE(TRIM(bu.first_name || ' ' || bu.last_name), ''),
		       sp.created_at, sp.updated_at
		FROM spare_parts sp
		LEFT JOIN business_partners mf ON mf.id = sp.manufacturer_id
		LEFT JOIN infrastructure i ON i.id = sp.infrastructure_id
		LEFT JOIN users bu ON bu.id = sp.buyer_id
		WHERE sp.id = $1::uuid`, id).Scan(&p.ID, &p.PartNumber, &p.Name, &desc, &p.Category, &p.Unit,
		&p.ManufacturerID, &p.ManufacturerName, &p.ManufacturerLegacy, &p.ManufacturerPart, &p.EAN,
		&p.MinQty, &p.CriticalQty, &p.ReorderQty, &p.Price, &p.StockQty, &p.ReservedQty,
		&p.InfraID, &p.InfraName, &p.BuyerID, &p.BuyerName, &created, &updated)
	if err != nil {
		return p, err
	}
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
	ctx := r.Context()
	id := chi.URLParam(r, "id")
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
		CanEdit: h.canEditParts(r), CanPartners: h.canEditPartners(r),
		Part: p,
	}
	data.CanPurchasing = data.CanEdit || data.CanPartners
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

	storageOpts, paths := h.storagePaths(ctx)
	if rows, err := h.db.Query(ctx, `
		SELECT COALESCE(st.storage_node_id, rv.storage_node_id)::text, COALESCE(st.qty, 0)::float8, COALESCE(rv.qty, 0)::float8
		FROM (SELECT storage_node_id, qty FROM spare_part_stock WHERE part_id = $1::uuid AND qty <> 0) st
		FULL JOIN (SELECT storage_node_id, SUM(qty) AS qty FROM spare_part_reservations WHERE part_id = $1::uuid GROUP BY storage_node_id) rv
		  ON rv.storage_node_id = st.storage_node_id`, id); err == nil {
		for rows.Next() {
			var s PartStockRow
			var qty, res float64
			if rows.Scan(&s.NodeID, &qty, &res) == nil {
				s.Path, s.Qty = paths[s.NodeID], formatQty(qty)
				if res > 0 {
					s.Reserved = formatQty(res)
				}
				if s.Path == "" {
					s.Path = "(Lagerplatz nicht mehr aktiv)"
				}
				data.Stock = append(data.Stock, s)
			}
		}
		rows.Close()
	}
	data.StockValue = formatEuro(p.StockQty * p.Price)
	if res, err := h.inv.Reservations(ctx, id); err == nil {
		for _, rv := range res {
			data.Reservations = append(data.Reservations, PartReservationRow{
				ID: rv.ID, Kind: rv.Kind, RefID: rv.RefID, RefLabel: rv.KindLabel + ": " + rv.RefTitle, RefURL: rv.RefURL,
				Path: paths[rv.StorageNodeID], Qty: formatQty(rv.Qty), QtyRaw: rv.Qty, User: rv.CreatedByName,
				Date: rv.CreatedAt.Local().Format("02.01.2006 15:04"),
			})
		}
	}

	movMode := h.sortMode(r, "moves")
	data.Movements = h.partMovements(ctx, id, paths, 150, movMode)
	data.MovesBar = h.sortBar(r, "moves", movMode, r.URL.Path+"?tab=stock", "")
	if movMode == listsort.Newest {
		data.RecentMoves = data.Movements
	} else {
		data.RecentMoves = h.partMovements(ctx, id, paths, 5, listsort.Newest)
	}
	if len(data.RecentMoves) > 5 {
		data.RecentMoves = data.RecentMoves[:5]
	}

	if rows, err := h.db.Query(ctx, `
		SELECT label, id, title, SUM(net)::float8, MAX(at) FROM (
			SELECT 'Störung' AS label, '/faults/' || f.id AS id, f.title AS title,
			       CASE WHEN sm.type = 'out' THEN sm.qty ELSE -sm.qty END AS net, sm.created_at AS at
			FROM stock_movements sm JOIN faults f ON f.id = sm.fault_id WHERE sm.part_id = $1::uuid AND sm.type IN ('out', 'in')
			UNION ALL SELECT 'Ticket', '/tickets/' || t.id, t.title, CASE WHEN sm.type = 'out' THEN sm.qty ELSE -sm.qty END, sm.created_at
			FROM stock_movements sm JOIN tickets t ON t.id = sm.ticket_id WHERE sm.part_id = $1::uuid AND sm.type IN ('out', 'in')
			UNION ALL SELECT 'Aufgabe', '/tasks/' || ta.id, ta.title, CASE WHEN sm.type = 'out' THEN sm.qty ELSE -sm.qty END, sm.created_at
			FROM stock_movements sm JOIN tasks ta ON ta.id = sm.task_id WHERE sm.part_id = $1::uuid AND sm.type IN ('out', 'in')
			UNION ALL SELECT 'Wartung', '/maintenance/tasks/' || m.id, m.title, CASE WHEN sm.type = 'out' THEN sm.qty ELSE -sm.qty END, sm.created_at
			FROM stock_movements sm JOIN maintenance_tasks m ON m.id = sm.maintenance_task_id WHERE sm.part_id = $1::uuid AND sm.type IN ('out', 'in')
			UNION ALL SELECT 'Anlage', '/infrastructure/' || i.id, i.name, CASE WHEN sm.type = 'out' THEN sm.qty ELSE -sm.qty END, sm.created_at
			FROM stock_movements sm JOIN infrastructure i ON i.id = sm.infrastructure_id
			WHERE sm.part_id = $1::uuid AND sm.type IN ('out', 'in') AND sm.fault_id IS NULL AND sm.ticket_id IS NULL AND sm.task_id IS NULL AND sm.maintenance_task_id IS NULL
		) x GROUP BY label, id, title ORDER BY MAX(at) DESC LIMIT 200`, id); err == nil {
		for rows.Next() {
			var us PartUsageRow
			var qty float64
			var at time.Time
			if rows.Scan(&us.ModuleLabel, &us.URL, &us.Title, &qty, &at) == nil {
				us.Qty, us.Date = formatQty(qty), at.Local().Format("02.01.2006")
				data.Usage = append(data.Usage, us)
			}
		}
		rows.Close()
	}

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
	data.CanBook = h.canBookParts(r) || h.canCorrectParts(r)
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
	h.render(w, "inventory_detail", data)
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
	return friendlyDBError(err)
}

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

// PartMasterSaveWeb speichert die Stammdaten inkl. Hauptlieferant und
// protokolliert geaenderte Felder in der Historie.
func (h *Handler) PartMasterSaveWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.canEditParts(r) {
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
	mainSupplier := v("main_supplier_id")

	tx, err := h.db.Begin(ctx)
	if err != nil {
		partRedirect(w, r, id, "master", "", err)
		return
	}
	defer tx.Rollback(ctx)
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

// PartBookWeb bucht eine Lagerbewegung direkt aus der Detailseite.
func (h *Handler) PartBookWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	typ := inventory.MovementType(r.FormValue("type"))
	allowed := h.canBookParts(r)
	if typ == inventory.MovementCorrect || typ == inventory.MovementInventory {
		allowed = h.canCorrectParts(r) || h.canEditParts(r)
	}
	if !uuidInPathRe.MatchString(id) || !allowed {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	r.ParseForm()
	qty, err := formFloat(r, "qty")
	uid := getUser(r).ID
	if err == nil {
		_, err = h.inv.Book(r.Context(), &inventory.BookMovementInput{
			PartID: id, Type: typ, Qty: qty, NoNegative: typ == inventory.MovementOut,
			StorageNodeID: strings.TrimSpace(r.FormValue("storage_node_id")),
			Reference:     strings.TrimSpace(r.FormValue("reference")), Notes: strings.TrimSpace(r.FormValue("notes")),
		}, uid)
	}
	msg := fmt.Sprintf("Buchung erfasst (%s)", movementTypeLabels[string(typ)])
	if err == nil && typ == inventory.MovementIn {
		if n := h.kanbanReceive(r.Context(), id, qty, uid); n > 0 {
			msg += fmt.Sprintf(" – %d Kanban-Karte(n) wieder voll", n)
		}
	}
	h.kanbanSync(r.Context(), id)
	partRedirect(w, r, id, "stock", msg, triggerError(err))
}

// withTab haengt den aktiven Reiter an eine (ggf. schon parametrisierte) URL.
func withTab(target, tab string) string {
	if strings.Contains(target, "?") {
		return target + "&tab=" + url.QueryEscape(tab)
	}
	return target + "?tab=" + url.QueryEscape(tab)
}
