package web

// Übersicht aller Inventuren (Inventur Paket A, B5 und FE-27): offene, gebuchte, abgebrochene und
// stornierte, mit Filter nach Geschäftsjahr und Lagerort, Wert der Differenzen, Stand von
// Protokoll und Unterschrift und Export als CSV.
//
// Sichtbar ist eine Inventur, wenn die Person an allen ihren Lagerorten buchen darf
// (inventory.book) oder an allen die Nachweise einsehen darf (inventory.audit).

import (
	"context"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"pdh/internal/modules/inventory"
)

// stocktakeStaleDays: so lange offen wird eine Inventur gelb hervorgehoben.
const stocktakeStaleDays = 14

// stocktakeViewPerms: wer Inventuren und ihre Unterlagen ansehen darf.
var stocktakeViewPerms = []string{"inventory.book", "inventory.audit"}

// stocktakeListTabDefs: Reiter der Übersicht. Status "" = alle.
var stocktakeListTabDefs = []struct {
	Key, Label, Icon string
	Status           inventory.StocktakeStatus
}{
	{"offen", "Offen", "ti-progress", inventory.StocktakeOpen},
	{"gebucht", "Gebucht", "ti-check", inventory.StocktakeBooked},
	{"abgebrochen", "Abgebrochen", "ti-x", inventory.StocktakeCancelled},
	{"storniert", "Storniert", "ti-arrow-back-up", inventory.StocktakeReversed},
	{"alle", "Alle", "ti-list", ""},
}

// stocktakeListRow: eine Inventur in der Übersicht.
type stocktakeListRow struct {
	ID, Number, Place, Year   string
	Status                    inventory.StocktakeStatus
	StatusLabel               string
	Created, Closed, Reason   string
	Counted, Total            int
	Stale                     string // „seit 16 Tagen offen“
	Value                     string // Wert der Differenzen ("" = keine Angabe)
	NoPrice                   int    // Differenzen ohne Preis
	Protocol, ProtocolLabel   string // Link und Stand des Protokolls
	SignatureMissing          bool
	nodes                     []string
	amount                    float64 // Wert der Differenzen als Zahl
	createdBy, closedBy, from string
}

// StocktakeListData: Übersicht der Inventuren.
type StocktakeListData struct {
	BaseData
	Rows               []stocktakeListRow
	Tabs               []ListTab
	Status             string // gewählter Reiter
	Years              []string
	Year, Storage      string
	Storages           []partnerOption // Filter
	Places             []partnerOption // Orte, an denen samt allen Unterorten gezählt werden darf
	Place              string
	ReadOnly           bool // nur Einsicht: keine neue Inventur
	Hidden             string
	Tools              listTools
	ExportURL          string
	Message, Error     string
}

// stocktakeAllAt: hat die Person perm an allen Orten?
func (h *Handler) stocktakeAllAt(r *http.Request, perm string, nodes []string, depts map[string][]string) bool {
	for _, n := range nodes {
		if !h.hasPermIn(r, perm, depts[strings.ToLower(n)]) {
			return false
		}
	}
	return len(nodes) > 0
}

// stocktakeAuditAll: darf die Person die Unterlagen einer Inventur mit diesen Orten einsehen
// (inventory.audit an allen)? Fehler beim Laden: Fehler, nie „erlaubt“.
func (h *Handler) stocktakeAuditAll(r *http.Request, nodes []string) (bool, error) {
	if getUser(r).IsSystemUser || !h.hasPerm(r, "inventory.audit") {
		return false, nil
	}
	ids := make([]string, len(nodes))
	for i, n := range nodes {
		ids[i] = strings.ToLower(n)
	}
	depts, ok := h.recordDepartmentsBatch(r.Context(), "storage", ids)
	if !ok {
		return false, inventory.StocktakeDenied(http.StatusInternalServerError, "Abteilungen der Lagerorte nicht lesbar")
	}
	return h.stocktakeAllAt(r, "inventory.audit", ids, depts), nil
}

// stocktakeRows: alle Inventuren mit Orten, Zählstand, Wert und Unterlagen (ungefiltert).
func (h *Handler) stocktakeRows(ctx context.Context) ([]stocktakeListRow, map[string][4]string, error) {
	rows, err := h.db.Query(ctx, `
		SELECT s.id::text, s.status::text, COALESCE(s.number, ''), COALESCE(s.fiscal_year, ''), s.created_at,
		       COALESCE(s.created_by::text, ''),
		       COALESCE(s.from_node_id::text, ''), COALESCE(f.name, ''), COALESCE(s.to_node_id::text, ''), COALESCE(t.name, ''),
		       COALESCE(CASE s.status::text WHEN 'reversed' THEN s.reversed_by
		                WHEN 'cancelled' THEN COALESCE(s.cancelled_by, s.booked_by) WHEN 'booked' THEN s.booked_by END::text, ''),
		       CASE s.status::text WHEN 'reversed' THEN s.reversed_at
		            WHEN 'cancelled' THEN COALESCE(s.cancelled_at, s.booked_at) WHEN 'booked' THEN s.booked_at END,
		       COALESCE(CASE s.status::text WHEN 'reversed' THEN s.reversed_reason WHEN 'cancelled' THEN s.cancel_reason END, ''),
		       x.nodes, x.counted, x.total, x.diffs, x.value, x.no_price,
		       EXISTS (SELECT 1 FROM attachments a WHERE a.ref_type = 'stocktake' AND a.ref_id = s.id AND a.doc_kind = $1),
		       EXISTS (SELECT 1 FROM attachments a WHERE a.ref_type = 'stocktake' AND a.ref_id = s.id AND a.doc_kind = $2)
		  FROM inventory_sessions s
		  LEFT JOIN storage_nodes f ON f.id = s.from_node_id
		  LEFT JOIN storage_nodes t ON t.id = s.to_node_id
		  JOIN LATERAL (
		       SELECT array_agg(DISTINCT i.storage_node_id::text) AS nodes,
		              count(i.counted_qty) AS counted, count(*) AS total,
		              count(*) FILTER (WHERE i.part_id IS NOT NULL AND i.counted_qty <> i.expected_qty) AS diffs,
		              COALESCE(sum(round(((i.counted_qty - i.expected_qty) * CASE WHEN s.status::text = 'open'
		                  THEN CASE WHEN p.price > 0 THEN p.price END ELSE i.unit_price END)::numeric, 2))
		                  FILTER (WHERE i.part_id IS NOT NULL), 0)::float8 AS value,
		              count(*) FILTER (WHERE i.part_id IS NOT NULL AND i.counted_qty <> i.expected_qty AND (CASE WHEN s.status::text = 'open'
		                  THEN CASE WHEN p.price > 0 THEN p.price END ELSE i.unit_price END) IS NULL) AS no_price
		         FROM inventory_session_items i LEFT JOIN spare_parts p ON p.id = i.part_id
		        WHERE i.session_id = s.id) x ON x.total > 0
		 ORDER BY s.created_at DESC, s.id DESC`, stocktakeDocProtocol, stocktakeDocSigned)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []stocktakeListRow
	ends := map[string][4]string{} // je Inventur: von-Ort, Name, bis-Ort, Name
	for rows.Next() {
		var x stocktakeListRow
		var fromID, fromName, toID, toName string
		var created time.Time
		var closed *time.Time
		var diffs int
		var value float64
		var protocol, signed bool
		if err := rows.Scan(&x.ID, &x.Status, &x.Number, &x.Year, &created, &x.createdBy, &fromID, &fromName, &toID, &toName,
			&x.closedBy, &closed, &x.Reason, &x.nodes, &x.Counted, &x.Total, &diffs, &value, &x.NoPrice, &protocol, &signed); err != nil {
			return nil, nil, err
		}
		ends[x.ID] = [4]string{fromID, fromName, toID, toName}
		x.Created = created.In(workLocation).Format(stocktakeTime)
		if closed != nil {
			x.Closed = closed.In(workLocation).Format(stocktakeTime)
		}
		if x.Status == inventory.StocktakeOpen {
			if days := int(time.Since(created).Hours() / 24); days > stocktakeStaleDays {
				x.Stale = strconv.Itoa(days)
			}
		}
		x.amount = value
		if x.Status != inventory.StocktakeCancelled && x.Counted > 0 {
			x.Value = formatEuro(value)
		}
		if x.Status != inventory.StocktakeOpen {
			if protocol {
				x.Protocol, x.ProtocolLabel = "/inventory/stocktake/"+x.ID+"/protocol", "vorhanden"
			} else {
				x.ProtocolLabel = "ausstehend"
			}
			x.SignatureMissing = !signed && x.Status != inventory.StocktakeCancelled
		}
		out = append(out, x)
	}
	return out, ends, rows.Err()
}

// stocktakeListFor: die Inventuren, die die Person sehen darf, und wie viele ihr verborgen bleiben.
func (h *Handler) stocktakeListFor(r *http.Request) (list []stocktakeListRow, hidden int, err error) {
	ctx, lang := r.Context(), h.requestLang(r)
	all, ends, err := h.stocktakeRows(ctx)
	if err != nil {
		return nil, 0, err
	}
	var nodes []string
	seen := map[string]bool{}
	for _, x := range all {
		for _, n := range x.nodes {
			if !seen[n] {
				seen[n] = true
				nodes = append(nodes, n)
			}
		}
	}
	depts := map[string][]string{}
	if len(nodes) > 0 {
		var ok bool
		if depts, ok = h.recordDepartmentsBatch(ctx, "storage", nodes); !ok {
			return nil, 0, inventory.StocktakeDenied(http.StatusInternalServerError, "Abteilungen der Lagerorte nicht lesbar")
		}
	}
	for _, x := range all {
		if h.stocktakeAllAt(r, "inventory.book", x.nodes, depts) || h.stocktakeAllAt(r, "inventory.audit", x.nodes, depts) {
			list = append(list, x)
		} else {
			hidden++
		}
	}
	if len(list) == 0 {
		return nil, hidden, nil
	}
	sc, err := h.stockScopeFor(r, stocktakeViewPerms...)
	if err != nil {
		return nil, 0, err
	}
	if err := h.stocktakeHideValues(r, list); err != nil {
		return nil, 0, err
	}
	_, paths, foreign := h.stockVisiblePaths(ctx, sc)
	var users []string
	for _, x := range list {
		for _, id := range []string{x.createdBy, x.closedBy} {
			if isUUIDString(id) {
				users = append(users, id)
			}
		}
	}
	people, err := h.stocktakePeople(ctx, users)
	if err != nil {
		return nil, 0, err
	}
	by := func(id, at string) string {
		if people[id] == "" {
			return at
		}
		if at == "" {
			return people[id]
		}
		return people[id] + ", " + at
	}
	for i := range list {
		x := &list[i]
		e := ends[x.ID]
		x.Place = stocktakePlaceName(lang, &inventory.StocktakeSession{FromNodeID: e[0], FromName: e[1], ToNodeID: e[2], ToName: e[3]}, sc, paths, foreign)
		x.Created = by(x.createdBy, x.Created)
		x.Closed = by(x.closedBy, x.Closed)
		if x.Stale != "" {
			days, _ := strconv.Atoi(x.Stale)
			x.Stale = tr(lang, "seit %d Tagen offen", days)
		}
		for _, d := range stocktakeListTabDefs {
			if d.Status == x.Status {
				x.StatusLabel = d.Label
			}
		}
	}
	return list, hidden, nil
}

// stocktakeHideValues nimmt aus Wert und „ohne Preis“, was die Person in den Zeilen nur als
// „Ersatzteil einer anderen Abteilung“ sieht (InventoryStocktakeItems) – wie die Summen der Seite.
func (h *Handler) stocktakeHideValues(r *http.Request, list []stocktakeListRow) error {
	sc, err := h.stockScopeFor(r, append([]string{"inventory.audit"}, inventoryPagePerms...)...)
	if err != nil || sc.All {
		return err
	}
	ids := make([]string, len(list))
	for i, x := range list {
		ids[i] = x.ID
	}
	const price = `CASE WHEN s.status::text = 'open' THEN CASE WHEN p.price > 0 THEN p.price END ELSE i.unit_price END`
	rows, err := h.db.Query(r.Context(), `WITH `+stockPartDeptCTE+`
		SELECT i.session_id::text,
		       COALESCE(sum(round(((i.counted_qty - i.expected_qty) * `+price+`)::numeric, 2)), 0)::float8,
		       count(*) FILTER (WHERE i.counted_qty <> i.expected_qty AND (`+price+`) IS NULL)
		  FROM inventory_session_items i
		  JOIN inventory_sessions s ON s.id = i.session_id
		  LEFT JOIN spare_parts p ON p.id = i.part_id
		 CROSS JOIN LATERAL (SELECT i.part_id AS id) x
		 WHERE i.session_id = ANY($2::uuid[]) AND i.part_id IS NOT NULL
		   AND i.storage_node_id NOT IN (SELECT storage_node_id FROM storage_department)
		   AND NOT `+stockPartVisibleSQL("x", 1)+`
		 GROUP BY i.session_id`, sc.Arg(), ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	at := make(map[string]int, len(list))
	for i, x := range list {
		at[x.ID] = i
	}
	for rows.Next() {
		var id string
		var value float64
		var noPrice int
		if err := rows.Scan(&id, &value, &noPrice); err != nil {
			return err
		}
		x := &list[at[id]]
		x.NoPrice -= noPrice
		if x.Value != "" {
			x.amount -= value
			x.Value = formatEuro(math.Round(x.amount*100)/100 + 0) // + 0: nie „-0,00“
		}
	}
	return rows.Err()
}

// StocktakeListPage: GET /inventory/stocktake
func (h *Handler) StocktakeListPage(w http.ResponseWriter, r *http.Request) {
	if !h.stocktakeViewOK(w, r) {
		return
	}
	ctx, q := r.Context(), r.URL.Query()
	d := StocktakeListData{BaseData: h.baseData(r, "inventory-stocktake", "Inventur", "Material"), Message: q.Get("msg"), Error: q.Get("err")}
	d.ReadOnly = !h.hasPerm(r, "inventory.book")
	d.StocktakeReadOnly = d.ReadOnly
	fail := func(err error) {
		componentLog("lager").Error().Err(err).Msg("inventuren laden")
		http.Error(w, tr(d.Lang, "Die Inventuren konnten nicht geladen werden. Bitte erneut versuchen."), http.StatusInternalServerError)
	}
	list, hidden, err := h.stocktakeListFor(r)
	if err != nil {
		fail(err)
		return
	}
	if !d.ReadOnly {
		if d.Places, err = h.stocktakePlaces(r); err != nil {
			fail(err)
			return
		}
	}
	// Hinweis auf verborgene Inventuren nur für die, die überall Einsicht haben
	if hidden > 0 && (h.stockPermAll(r, "inventory.audit") || h.stockPermAll(r, "inventory.admin")) {
		d.Hidden = tr(d.Lang, "%d Inventuren anderer Abteilungen nicht angezeigt", hidden)
	}

	// Filter Geschäftsjahr und Lagerort (mit Unterorten); die Reiter zählen innerhalb davon
	years := map[string]bool{}
	for _, x := range list {
		if x.Year != "" && !years[x.Year] {
			years[x.Year] = true
			d.Years = append(d.Years, x.Year)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(d.Years)))
	sc, err := h.stockScopeFor(r, stocktakeViewPerms...)
	if err != nil {
		fail(err)
		return
	}
	all, _, _ := h.stockVisiblePaths(ctx, sc)
	if d.Storages, err = h.stocktakeFilterPlaces(ctx, list, all); err != nil {
		fail(err)
		return
	}
	sort.SliceStable(d.Storages, func(a, b int) bool { return naturalLess(d.Storages[a].Label, d.Storages[b].Label) })
	if years[q.Get("jahr")] {
		d.Year = q.Get("jahr")
	}
	var within map[string]bool
	if v := strings.ToLower(q.Get("lagerort")); isUUIDString(v) {
		ids, err := h.stockSubtreeIDs(ctx, sc, v)
		if err != nil {
			fail(err)
			return
		}
		d.Storage, within = v, map[string]bool{}
		for _, id := range ids {
			within[strings.ToLower(id)] = true
		}
	}
	filtered := list[:0:0]
	for _, x := range list {
		if d.Year != "" && x.Year != d.Year {
			continue
		}
		if within != nil {
			hit := false
			for _, n := range x.nodes {
				hit = hit || within[n]
			}
			if !hit {
				continue
			}
		}
		filtered = append(filtered, x)
	}
	d.Status = stocktakeListTabDefs[0].Key
	for _, t := range stocktakeListTabDefs {
		if t.Key == q.Get("status") {
			d.Status = t.Key
		}
	}
	const base = "/inventory/stocktake"
	clean := url.Values{}
	for k, v := range q {
		if k == "jahr" || k == "lagerort" {
			clean[k] = v
		}
	}
	for _, t := range stocktakeListTabDefs {
		n := 0
		for _, x := range filtered {
			if t.Status == "" || x.Status == t.Status {
				n++
			}
		}
		d.Tabs = append(d.Tabs, ListTab{Key: t.Key, Label: t.Label, Icon: t.Icon, Count: n, Active: t.Key == d.Status,
			URL: listURL(base, clean, map[string]string{"status": t.Key})})
		if t.Key == d.Status {
			for _, x := range filtered {
				if t.Status == "" || x.Status == t.Status {
					d.Rows = append(d.Rows, x)
				}
			}
		}
	}

	if q.Get("export") == "csv" {
		recs := make([][]string, 0, len(d.Rows))
		for _, x := range d.Rows {
			signature := ""
			if x.SignatureMissing {
				signature = "fehlt"
			}
			recs = append(recs, []string{x.Number, x.Year, x.Place, x.StatusLabel, x.Created, strconv.Itoa(x.Counted), strconv.Itoa(x.Total),
				x.Closed, x.Reason, x.Value, strconv.Itoa(x.NoPrice), x.ProtocolLabel, signature})
		}
		writeListCSV(w, "inventuren_"+time.Now().In(workLocation).Format("2006-01-02")+".csv",
			[]string{"Nummer", "Geschäftsjahr", "Bereich", "Stand", "Angelegt", "Gezählt", "Positionen", "Abschluss", "Grund",
				"Wert der Differenzen", "Differenzen ohne Preis", "Protokoll", "Unterschrift"}, recs)
		return
	}
	d.ExportURL = listURL(base, q, map[string]string{"export": "csv", "msg": "", "err": "", "loc": ""})
	d.Tools = listToolsFor(&d.BaseData, base, q, false, false, d.ExportURL, tr(d.Lang, "Inventuren: %d", len(d.Rows)))

	if loc := strings.ToLower(q.Get("loc")); loc != "" {
		for _, p := range d.Places {
			if p.Value == loc {
				d.Place = loc
			}
		}
		if d.Place == "" && d.Error == "" && d.Message == "" {
			d.Error = tr(d.Lang, stocktakeNoPlace)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "inventory_stocktake", d)
}

// stocktakeFilterPlaces: Orte für den Filter – nur die, an denen (oder unter denen) eine der
// gezeigten Inventuren gezählt hat, und nur mit sichtbarem Namen.
func (h *Handler) stocktakeFilterPlaces(ctx context.Context, list []stocktakeListRow, visible []partnerOption) ([]partnerOption, error) {
	nodes, err := h.stockNodes(ctx)
	if err != nil {
		return nil, err
	}
	parent := make(map[string]string, len(nodes))
	for _, n := range nodes {
		parent[n.ID] = n.ParentID
	}
	used := map[string]bool{}
	for _, x := range list {
		for _, n := range x.nodes {
			for id := n; id != "" && !used[id]; id = parent[id] {
				used[id] = true
			}
		}
	}
	var out []partnerOption
	for _, p := range visible {
		if used[p.Value] {
			out = append(out, p)
		}
	}
	return out, nil
}

// stocktakeViewOK: gibt es die Inventurseiten für diese Person (Buchen oder Einsicht irgendwo,
// kein Terminal)? false = Antwort 403 geschrieben.
func (h *Handler) stocktakeViewOK(w http.ResponseWriter, r *http.Request) bool {
	lang := h.requestLang(r)
	if getUser(r).IsSystemUser {
		http.Error(w, tr(lang, "Eine Inventur gibt es am Terminal nicht."), http.StatusForbidden)
		return false
	}
	if !h.hasPerm(r, "inventory.book") && !h.hasPerm(r, "inventory.audit") {
		http.Error(w, tr(lang, "Keine Berechtigung für die Inventur."), http.StatusForbidden)
		return false
	}
	return true
}
