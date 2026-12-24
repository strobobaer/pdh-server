package web

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"pdh/internal/core/storage"
)

// Lager-Baum (Baum und Detail – Paket 2 Material, Plan
// docs/superpowers/plans/2026-12-02-baum-detail-paket2-material.md, Architektur 2 und 4):
// links im neuen Rahmen stehen die Lagerorte, auf Ersatzteile, Ersatzteil und
// Lagerbewegungen mit den Ersatzteilen als Blättern (ein Teil an zwei Orten = zwei
// Blätter), auf Lager und Lagerort nur die Orte (zum Ziehen). Daten laden stockNodes
// und stockTreeRows (je eine Abfrage), den Baum baut buildStockTree ohne Datenbank über
// den gemeinsamen Kern assembleTree (tree_frame.go). Anbindung: stock_frame.go.

// stockTreeNoneID: Kennung von „Ohne Lagerort“ – zugleich der Wert von ?lagerort= dafür.
const stockTreeNoneID = "ohne"

// stockTreeKind: Art des Baums (data-wt-kind; alle Lagerseiten teilen den Zustand im Browser).
const stockTreeKind = "lager"

// stockTreeRowLimit: höchstens so viele Zeilen (Teil × Ort) lädt der Baum – die Liste zeigt
// höchstens 2000 Teile, bei mehreren Orten je Teil reicht das reichlich.
const stockTreeRowLimit = 20000

// stockNode: ein Lagerort, wie stockNodes ihn lädt (aktive und inaktive).
// DeptOwn: eigene Abteilung, DeptEff: wirksame (eigene oder geerbt); "" = keine.
type stockNode struct {
	ID, ParentID, Name, Type string
	Active                   bool
	DeptOwn, DeptEff         string
}

// stockNodes: alle Lagerorte mit eigener und wirksamer Abteilung in einer Abfrage. Inaktive
// gelten wie bisher als „nicht mehr aktiv“: visibleStockNodes lässt sie weg, ihre Teile
// stehen unter „Ohne Lagerort“.
func (h *Handler) stockNodes(ctx context.Context) ([]stockNode, error) {
	if h.db == nil {
		return nil, errRecordDeptNoDB
	}
	rows, err := h.db.Query(ctx, `SELECT n.id::text, COALESCE(n.parent_id::text, ''), n.name, n.type::text, n.active,
			COALESCE(n.department_id::text, ''), COALESCE(sd.department_id::text, '')
		FROM storage_nodes n LEFT JOIN storage_department sd ON sd.storage_node_id = n.id
		ORDER BY n.type, n.name, n.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []stockNode
	for rows.Next() {
		var n stockNode
		if err := rows.Scan(&n.ID, &n.ParentID, &n.Name, &n.Type, &n.Active, &n.DeptOwn, &n.DeptEff); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// stockTypeOrder: Reihenfolge der Arten wie die Aufzählung storage_node_type (storage.GetTree
// sortiert nach Art, dann Name).
var stockTypeOrder = map[string]int{string(storage.TypeLagerort): 0, string(storage.TypeRegal): 1,
	string(storage.TypeFach): 2, string(storage.TypePlatz): 3}

// stockNodeIcon: Symbol eines Lagerorts – die einstellbaren Symbole (storageTypeIcon), sonst
// die festen der Lagerort-Seite (storageNodeIcons).
func stockNodeIcon(typ string) string {
	if ic := storageTypeIcon(storage.NodeType(typ)); ic != "" && ic != "ti-point" {
		return ic
	}
	if ic := storageNodeIcons[typ]; ic != "" {
		return ic
	}
	return "ti-building-warehouse"
}

// visibleStockNodes: die Orte, die die Person sieht, in Baumreihenfolge (je Ebene nach Art
// und Name wie storage.GetTree). Inaktive und fremde Orte fehlen; ein sichtbarer Ort unter
// ihnen hängt am nächsten sichtbaren Vorfahren (ohne einen: oberste Ebene), und sein Pfad
// nennt nur sichtbare Namen. inAny wie bei stockscope.Sight.Sees (deptListHas).
func visibleStockNodes(all []stockNode, sc stockScope, inAny func(string, []string) bool) []treeFlat {
	if sc.None() || len(all) == 0 {
		return nil
	}
	byID := make(map[string]*stockNode, len(all))
	for i := range all {
		if _, dup := byID[all[i].ID]; !dup {
			byID[all[i].ID] = &all[i]
		}
	}
	visible := func(n *stockNode) bool {
		if !n.Active {
			return false
		}
		var eff []string
		if n.DeptEff != "" {
			eff = []string{n.DeptEff}
		}
		return sc.Sees(eff, inAny)
	}
	vis := make(map[string]bool, len(all))
	for id, n := range byID {
		vis[id] = visible(n)
	}
	// Elternknoten: nächster sichtbarer Vorfahr (Zyklen brechen über seen/guard ab)
	parent := make(map[string]string, len(byID))
	kids := make(map[string][]*stockNode, len(byID))
	var roots []*stockNode
	for id, n := range byID {
		if !vis[id] {
			continue
		}
		p := ""
		seen := map[string]bool{id: true}
		for cur, guard := n.ParentID, 0; cur != "" && guard < 64 && !seen[cur]; guard++ {
			pn, ok := byID[cur]
			if !ok {
				break
			}
			if vis[cur] {
				p = cur
				break
			}
			seen[cur] = true
			cur = pn.ParentID
		}
		parent[id] = p
		if p == "" {
			roots = append(roots, n)
		} else {
			kids[p] = append(kids[p], n)
		}
	}
	less := func(list []*stockNode) {
		sort.SliceStable(list, func(i, j int) bool {
			a, b := list[i], list[j]
			if oa, ob := stockTypeOrderOf(a.Type), stockTypeOrderOf(b.Type); oa != ob {
				return oa < ob
			}
			if la, lb := strings.ToLower(a.Name), strings.ToLower(b.Name); la != lb {
				return la < lb
			}
			if a.Name != b.Name {
				return a.Name < b.Name
			}
			return a.ID < b.ID
		})
	}
	less(roots)
	out := make([]treeFlat, 0, len(vis))
	var walk func(n *stockNode, path string, depth int)
	walk = func(n *stockNode, path string, depth int) {
		if depth > 64 {
			return
		}
		p := n.Name
		if path != "" {
			p = path + " › " + n.Name
		}
		out = append(out, treeFlat{ID: n.ID, ParentID: parent[n.ID], Name: n.Name, Path: p, Icon: stockNodeIcon(n.Type), Tier: nodeTier("storage", n.Type)})
		ks := kids[n.ID]
		less(ks)
		for _, k := range ks {
			walk(k, p, depth+1)
		}
	}
	for _, r := range roots {
		walk(r, "", 0)
	}
	return out
}

func stockTypeOrderOf(t string) int {
	if o, ok := stockTypeOrder[t]; ok {
		return o
	}
	return len(stockTypeOrder)
}

// storageSubtree: id und alle Orte darunter aus der flachen Liste (visibleStockNodes);
// leer, wenn id nicht darin steht.
func storageSubtree(flat []treeFlat, id string) []string {
	if id == "" {
		return nil
	}
	kids := make(map[string][]string, len(flat))
	found := false
	for _, n := range flat {
		if n.ID == id {
			found = true
		}
		if n.ParentID != "" {
			kids[n.ParentID] = append(kids[n.ParentID], n.ID)
		}
	}
	if !found {
		return nil
	}
	out := []string{id}
	seen := map[string]bool{id: true}
	for i := 0; i < len(out); i++ {
		for _, c := range kids[out[i]] {
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	return out
}

// stockLeafRow: ein Ersatzteil an einem Ort (Qty = Menge dort). NodeID leer = kein Bestand an
// einem aktiven Ort. Stock, Min und Crit sind die Werte des Teils (Status wie die Liste);
// Price für den Lagerwert, Inactive = deaktiviert, aber nicht ausgeblendet (Ansicht
// „Deaktiviert“ der Liste).
type stockLeafRow struct {
	PartID, NodeID, Number, Name, Unit string
	Qty, Stock, Min, Crit              float64
	Price                              float64
	HasSupplier, Locked                bool
	Inactive                           bool
}

// stockTreeRows: Teile × Bestand an aktiven Orten in einer Abfrage – gefiltert nach
// Abteilung (sc), Kategorie, Suche und Schlagwort wie die Liste, aber nicht nach Status
// und Ort (die rechnet buildStockTree bzw. markiert der Baum). Teile ohne Bestand an einem
// aktiven Ort kommen einmal mit leerem NodeID. Dazu die deaktivierten, nicht ausgeblendeten
// Teile (Ansicht „Deaktiviert“).
func (h *Handler) stockTreeRows(ctx context.Context, sc stockScope, f partFilter) ([]stockLeafRow, error) {
	if h.db == nil {
		return nil, errRecordDeptNoDB
	}
	where, args, err := stockTreeWhere(f, sc)
	if err != nil {
		return nil, err
	}
	rows, err := h.db.Query(ctx, `WITH `+stockPartDeptCTE+`,
		st AS (SELECT s.part_id, s.storage_node_id, s.qty FROM spare_part_stock s
		       JOIN storage_nodes n ON n.id = s.storage_node_id AND n.active WHERE s.qty <> 0)
		SELECT sp.id::text, COALESCE(st.storage_node_id::text, ''), sp.part_number, sp.name, COALESCE(sp.unit, ''),
		       COALESCE(st.qty, 0)::float8, sp.stock_qty::float8, sp.min_qty::float8, sp.critical_qty::float8,
		       COALESCE(sp.price, 0)::float8, sup.partner_id IS NOT NULL, sp.locked_at IS NOT NULL, NOT sp.active
		FROM spare_parts sp
		LEFT JOIN st ON st.part_id = sp.id
		LEFT JOIN business_partners mf ON mf.id = sp.manufacturer_id
		LEFT JOIN LATERAL (SELECT s.partner_id, s.supplier_part_no FROM spare_part_suppliers s
		                   WHERE s.part_id = sp.id ORDER BY s.preferred DESC, s.price NULLS LAST LIMIT 1) sup ON true
		LEFT JOIN business_partners sb ON sb.id = sup.partner_id
		WHERE `+where+`
		ORDER BY sp.name, sp.id LIMIT `+fmt.Sprint(stockTreeRowLimit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []stockLeafRow
	for rows.Next() {
		var x stockLeafRow
		if err := rows.Scan(&x.PartID, &x.NodeID, &x.Number, &x.Name, &x.Unit, &x.Qty, &x.Stock, &x.Min, &x.Crit,
			&x.Price, &x.HasSupplier, &x.Locked, &x.Inactive); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	stockTreeLimitWarn(len(out))
	return out, nil
}

// stockTreeLimitWarn: Grenze stockTreeRowLimit erreicht – der Baum zeigt dann nicht alle
// Teile; Warnung ins Protokoll (die Liste rechnet weiter vollständig). true = erreicht.
func stockTreeLimitWarn(n int) bool {
	if n < stockTreeRowLimit {
		return false
	}
	componentLog("lager").Warn().Int("zeilen", n).Int("grenze", stockTreeRowLimit).
		Msg("lager-baum: zeilengrenze erreicht – nicht alle teile im baum")
	return true
}

// stockTreeWhere: Bedingung der Baum-Zeilen – die der Liste (inventoryWhere) ohne Status und
// Ort, statt „nur aktive“ aber „aktiv oder nicht ausgeblendet“ (Ansicht „Deaktiviert“).
func stockTreeWhere(f partFilter, sc stockScope) (string, []any, error) {
	f.Status, f.Lagerort = "", ""
	where, args := inventoryWhere(f, sc, nil)
	const base = "sp.active"
	rest, ok := strings.CutPrefix(where, base)
	if !ok || (rest != "" && !strings.HasPrefix(rest, " AND ")) {
		return "", nil, errors.New("lager-baum: grundbedingung der ersatzteilliste unerwartet")
	}
	return "(sp.active OR sp.hidden_at IS NULL)" + rest, args, nil
}

// stockStatusChip: Status eines Teils für das Schild am Blatt – gesperrt vor dem Bestand
// (partStatus: leer, kritisch, niedrig); sonst "ok" (kein Schild). „Ohne Lieferant“ bekommt
// am Blatt kein Schild (der Teilename hat Vorrang), bleibt aber Auswahl im Baumkopf.
func stockStatusChip(r stockLeafRow) string {
	if r.Locked {
		return "locked"
	}
	if k, _, _ := partStatus(r.Stock, r.Min, r.Crit); k != "ok" {
		return k
	}
	return "ok"
}

// stockStatusPills: Pille am Blatt je Status (Text, Ton aus tokens.css; "" = neutral, F10).
var stockStatusPills = map[string][2]string{
	"locked":   {"Gesperrt", ""},
	"empty":    {"Leer", "err"},
	"critical": {"Kritisch", "err"},
	"low":      {"Niedrig", "warn"},
}

// stockChipDefs: Auswahl nach Status im Baumkopf – dieselben Werte wie ?status= der Liste
// (partStatusConds), "" = alle aktiven.
var stockChipDefs = []struct{ Key, Label string }{
	{"", "Alle Bestände"}, {"low", "Unter Mindestbestand"}, {"critical", "Kritisch"}, {"empty", "Leer"},
	{"nosupplier", "Ohne Lieferant"}, {"locked", "Gesperrt"}, {"inactive", "Deaktiviert"},
}

// stockChipMatch: passt die Zeile zur Auswahl? Dieselben Bedingungen wie partStatusConds
// (nicht ausschließend: „Leer“ ist auch „Kritisch“ und „Unter Mindestbestand“).
func stockChipMatch(r stockLeafRow, chip string) bool {
	if chip == "inactive" {
		return r.Inactive
	}
	if r.Inactive {
		return false
	}
	switch chip {
	case "low":
		return r.Stock <= r.Min
	case "critical":
		return r.Stock <= r.Crit
	case "empty":
		return r.Stock <= 0
	case "nosupplier":
		return !r.HasSupplier
	case "locked":
		return r.Locked
	}
	return true
}

// stockTreeInput: Eingaben von buildStockTree.
//   - Nodes: sichtbare Orte (visibleStockNodes), Rows: stockTreeRows.
//   - Chip: Auswahl nach Status (?status=), Sel: Auswahl der Seite.
//   - Page: parts | part | storage | storage-node | moves; Base: Adresse der Seite (leer =
//     aus Page); Query: Adresse der Seite (Filter bleiben in den Verweisen erhalten).
type stockTreeInput struct {
	Nodes []treeFlat
	Rows  []stockLeafRow
	Chip  string
	Sel   stockSel
	Page  string
	Base  string
	Query url.Values
	Lang  string
}

// stockPageBase: Adresse je Lagerseite.
func stockPageBase(page string) string {
	switch page {
	case "storage", "storage-node":
		return "/storage"
	case "moves":
		return "/inventory/movements"
	}
	return "/inventory"
}

// stockStoragePage: Seite Lager bzw. Lagerort (nur Orte, Ziehen).
func stockStoragePage(page string) bool { return page == "storage" || page == "storage-node" }

// stockURL: Adresse mit Parametern (leere fallen weg).
func stockURL(base string, q url.Values) string {
	for k, v := range q {
		if len(v) == 0 || v[0] == "" {
			delete(q, k)
		}
	}
	if len(q) == 0 {
		return base
	}
	return base + "?" + q.Encode()
}

// stockMovesDrop: Parameter der Lagerbewegungen, die der Baum selbst setzt bzw. die nicht
// weitergegeben werden.
var stockMovesDrop = map[string]bool{"lagerort": true, "teil": true, "open": true, "sel": true, "export": true, "embed": true}

// stockTreeLinks: Adressen des Baums je Seite – Liste („Alle Lagerorte“), Knoten, Blatt
// (Teil an einem Knoten bzw. "ohne") und die versteckten Felder der Suche.
type stockTreeLinks struct {
	list   string
	node   func(id string) string
	leaf   func(node, part string) string
	hidden []treeParam
}

func stockLinks(in stockTreeInput, base string) stockTreeLinks {
	q := in.Query
	if q == nil {
		q = url.Values{}
	}
	var l stockTreeLinks
	switch {
	case stockStoragePage(in.Page):
		l.list = base
		l.node = func(id string) string { return "/storage/" + url.PathEscape(id) }
		// Die Suche filtert hier nur Knotennamen im Browser; das Feld hält den Kopf unabhängig
		// von den Vorgaben der Vorgänge (sonst tab=items).
		l.hidden = []treeParam{{"lagerort", in.Sel.NodeID}}
	case in.Page == "moves":
		keep := url.Values{}
		var keys []string
		for k, v := range q {
			if !stockMovesDrop[k] && len(v) > 0 && v[0] != "" {
				keep.Set(k, v[0])
				if k != "q" {
					keys = append(keys, k)
				}
			}
		}
		sort.Strings(keys)
		with := func(extra ...string) url.Values {
			v := url.Values{}
			for k := range keep {
				v.Set(k, keep.Get(k))
			}
			for i := 0; i+1 < len(extra); i += 2 {
				v.Set(extra[i], extra[i+1])
			}
			return v
		}
		l.list = stockURL(base, with())
		l.node = func(id string) string { return stockURL(base, with("lagerort", id)) }
		l.leaf = func(node, part string) string { return stockURL(base, with("lagerort", node, "teil", part)) }
		l.hidden = []treeParam{{"lagerort", in.Sel.NodeID}}
		for _, k := range keys {
			l.hidden = append(l.hidden, treeParam{k, keep.Get(k)})
		}
	default: // parts, part
		filt := func(extra ...string) url.Values {
			v := url.Values{"status": {in.Chip}, "cat": {q.Get("cat")}, "q": {q.Get("q")}, "tag": {q.Get("tag")}}
			for i := 0; i+1 < len(extra); i += 2 {
				v.Set(extra[i], extra[i+1])
			}
			return v
		}
		l.list = stockURL(base, filt())
		l.node = func(id string) string { return stockURL(base, filt("lagerort", id)) }
		l.leaf = func(node, part string) string { return stockURL("/inventory/"+url.PathEscape(part), filt("lagerort", node)) }
		lagerort := ""
		if in.Page == "parts" {
			lagerort = in.Sel.NodeID
		}
		l.hidden = []treeParam{{"status", in.Chip}, {"lagerort", lagerort}}
		for _, k := range []string{"cat", "tag"} {
			if v := q.Get(k); v != "" {
				l.hidden = append(l.hidden, treeParam{k, v})
			}
		}
	}
	return l
}

// stockChips: Auswahl nach Status mit Anzahl (verschiedene Teile, aus allen Zeilen vor dem
// Filter) und Adresse /inventory?status=… mit lagerort, cat, q und tag.
func stockChips(in stockTreeInput) []workChip {
	q := in.Query
	if q == nil {
		q = url.Values{}
	}
	counts := make([]map[string]struct{}, len(stockChipDefs))
	for i := range counts {
		counts[i] = map[string]struct{}{}
	}
	for _, r := range in.Rows {
		for i, d := range stockChipDefs {
			if stockChipMatch(r, d.Key) {
				counts[i][r.PartID] = struct{}{}
			}
		}
	}
	lagerort := ""
	if in.Page == "parts" {
		lagerort = in.Sel.NodeID
	}
	out := make([]workChip, 0, len(stockChipDefs))
	for i, d := range stockChipDefs {
		v := url.Values{"status": {d.Key}, "lagerort": {lagerort}, "cat": {q.Get("cat")}, "q": {q.Get("q")}, "tag": {q.Get("tag")}}
		out = append(out, workChip{Key: d.Key, Label: tr(in.Lang, d.Label), URL: stockURL("/inventory", v),
			Count: len(counts[i]), Active: d.Key == in.Chip})
	}
	return out
}

// buildStockTree: der Lager-Baum aus Orten und Zeilen, ohne Datenbank.
//   - Ersatzteile, Ersatzteil, Lagerbewegungen: Teile als Blätter je Ort (nach Name), Status
//     als Schild (nicht bei OK), höchstens workTreeLeafLimit je Knoten; Teile ohne Bestand an
//     einem sichtbaren aktiven Ort unter „Ohne Lagerort“; leere Ketten zusammengezogen.
//   - Lager, Lagerort: alle sichtbaren Orte, keine Blätter (gezählt = Teile mit Bestand),
//     nicht gekürzt, zum Ziehen markiert; die Suche filtert Knotennamen.
//
// Kind, Base, Summary, View und BackURL setzt attachStockTree.
func buildStockTree(in stockTreeInput) treeView {
	base := in.Base
	if base == "" {
		base = stockPageBase(in.Page)
	}
	storagePage := stockStoragePage(in.Page)
	links := stockLinks(in, base)
	v := treeView{Kind: stockTreeKind, Base: base, Q: strings.TrimSpace(in.Query.Get("q")), ListURL: links.list,
		Hidden: links.hidden, RootLabel: tr(in.Lang, "Alle Lagerorte"), RootIcon: "ti-building-warehouse",
		TreeLabel: tr(in.Lang, "Lager")}
	if in.Sel.NodeID != "" {
		v.Infra = in.Sel.NodeID // Wurzel „Alle Lagerorte“ nicht gewählt
	}
	if in.Page == "part" {
		v.Selected = in.Sel.PartID
	}
	known := make(map[string]bool, len(in.Nodes))
	for _, n := range in.Nodes {
		known[n.ID] = true
	}

	chip := in.Chip
	if storagePage || in.Page == "moves" {
		chip = "" // nur die Ersatzteilseiten haben die Auswahl nach Status
	} else {
		v.Chip = in.Chip
		v.Chips = stockChips(in)
	}

	// Blätter je sichtbarem Ort; Zeilen an fremden (unsichtbaren) Orten fallen weg. Unter
	// „Ohne Lagerort“ nur Teile ohne Bestand an einem aktiven Ort (Zeile mit leerem NodeID, wie
	// der Listenfilter ?lagerort=ohne). Ein Teil nur an fremden Orten hat kein Blatt, zählt aber
	// unter „Alle Lagerorte“ wie in der Liste mit.
	selLeaf := in.Sel.PartID
	if selLeaf == "" {
		selLeaf = in.Sel.OpenID
	}
	if t := in.Query.Get("teil"); selLeaf == "" && in.Page == "moves" && bareUUIDRe.MatchString(t) {
		selLeaf = t // Lagerbewegungen eines Teils: seine Blätter markiert
	}
	leaves := map[string][]treeLeaf{}
	var none []treeLeaf
	listed := map[string]bool{} // Teile der Liste (nach Auswahl) – Anzahl „Alle Lagerorte“
	noneSeen := map[string]bool{}
	selFound := false
	for _, r := range in.Rows {
		if storagePage {
			if r.NodeID != "" && known[r.NodeID] {
				leaves[r.NodeID] = append(leaves[r.NodeID], treeLeaf{ID: r.PartID})
			}
			continue
		}
		if !stockChipMatch(r, chip) {
			continue
		}
		listed[r.PartID] = true
		switch {
		case r.NodeID == "":
			if !noneSeen[r.PartID] {
				noneSeen[r.PartID] = true
				none = append(none, stockLeaf(in.Lang, r, stockTreeNoneID, r.Stock, links.leaf))
				selFound = selFound || r.PartID == selLeaf
			}
		case known[r.NodeID]:
			leaves[r.NodeID] = append(leaves[r.NodeID], stockLeaf(in.Lang, r, r.NodeID, r.Qty, links.leaf))
			selFound = selFound || r.PartID == selLeaf
		}
	}
	for id := range leaves {
		sortStockLeaves(leaves[id])
	}
	sortStockLeaves(none)

	keep, mark := map[string]bool{}, map[string]bool{}
	if in.Sel.NodeID != "" && known[in.Sel.NodeID] {
		keep[in.Sel.NodeID], mark[in.Sel.NodeID] = true, true
	}
	ai := treeAssembleInput{Nodes: in.Nodes, Leaves: leaves, None: none, NoneID: stockTreeNoneID,
		NoneName: tr(in.Lang, "Ohne Lagerort"), NoneIcon: "ti-package-off", Keep: keep, Mark: mark,
		SelLeaf: selLeaf, NodeURL: links.node}
	if storagePage {
		ai.None, ai.SelLeaf = nil, ""
		ai.KeepEmpty, ai.HideLeaves, ai.Movable = true, true, true
		v.FilterNodes, v.MoveURL = true, "/storage/"
	} else {
		ai.Compress = true
		v.Multi = true
	}
	v.Nodes, v.NoInfra, v.Total = assembleTree(ai)
	if !storagePage {
		v.Total = len(listed) // auch Teile nur an fremden Orten (ohne Blatt), wie die Liste
	}
	if v.NoInfra != nil {
		v.NoInfra.URL = links.node(stockTreeNoneID)
		if v.NoInfra.More > 0 {
			v.NoInfra.MoreURL = v.NoInfra.URL
		}
		v.NoInfra.Active = in.Sel.NodeID == stockTreeNoneID
	}
	nodeMissing := in.Sel.NodeID != "" && in.Sel.NodeID != stockTreeNoneID && !known[in.Sel.NodeID]
	if (selLeaf != "" && !storagePage && !selFound) || nodeMissing {
		v.SelHint = tr(in.Lang, "Nicht im Baum – Lagerort einer anderen Abteilung oder Filter")
	}
	return v
}

// stockLeaf: Blatt eines Teils an einem Ort (bzw. "ohne").
func stockLeaf(lang string, r stockLeafRow, node string, qty float64, leafURL func(node, part string) string) treeLeaf {
	l := treeLeaf{ID: r.PartID, Title: r.Name, Icon: recordIcon("part"), IconTone: "muted", Note: r.Number,
		Qty: strings.TrimSpace(formatQty(qty) + " " + r.Unit), Direct: true}
	if leafURL != nil {
		l.URL = leafURL(node, r.PartID)
	}
	st := stockStatusChip(r)
	if b, ok := stockStatusPills[st]; ok {
		l.StatusLabel, l.StatusTone = tr(lang, b[0]), b[1]
	}
	// Menge in Fehlerfarbe, wenn der Bestand leer, kritisch oder niedrig ist (nicht bei „gesperrt“).
	l.QtyLow = st == "empty" || st == "critical" || st == "low"
	return l
}

// sortStockLeaves: Blätter nach Name (wie ein Explorer), dann Nummer.
func sortStockLeaves(ls []treeLeaf) {
	sort.SliceStable(ls, func(i, j int) bool {
		if a, b := strings.ToLower(ls[i].Title), strings.ToLower(ls[j].Title); a != b {
			return a < b
		}
		if ls[i].Note != ls[j].Note {
			return ls[i].Note < ls[j].Note
		}
		return ls[i].ID < ls[j].ID
	})
}
