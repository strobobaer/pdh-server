package web

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"

	"pdh/internal/core/storage"
)

// Anbindung der Lagerseiten an den neuen Rahmen (Baum und Detail – Paket 2 Material, Plan
// docs/superpowers/plans/2026-12-02-baum-detail-paket2-material.md, Architektur 2 und 4):
// Gegenstück zu attachWorkTree (work_frame.go). attachStockTree setzt BaseData.Stock mit
// dem Baum links (stock_tree.go) und dem, was die Person auf der Seite darf (stockActs),
// und baut das Menüband neu. Der klassische Rahmen bleibt, wie er ist.

// stockPages: Seiten mit Lager-Baum bzw. Lager-Menüband.
var stockPages = map[string]bool{"parts": true, "part": true, "storage": true, "storage-node": true, "moves": true}

// stockListCtx: was die Seite schon geladen hat – damit attachStockTree nichts doppelt
// lädt. Leere Felder lädt attachStockTree selbst.
type stockListCtx struct {
	Scope   *stockScope    // Lager-Sicht der Person (nil = laden)
	Nodes   []stockNode    // Lagerorte (stockNodes), gültig mit NodesOK
	NodesOK bool           //
	Rows    []stockLeafRow // Baum-Zeilen (stockTreeRows), gültig mit RowsOK
	RowsOK  bool           //
	Filter  *partFilter    // Auswahl der Ersatzteilliste (nil = aus der Adresse)
	// Kennzahlen der Liste für die Zeile unter dem Baumkopf (Totals = gesetzt)
	Total  int
	Value  string
	Totals bool
}

// attachStockTree: Daten der Lagerseite für den neuen Rahmen (BaseData.Stock) und das
// Menüband neu bauen. page: parts | part | storage | storage-node | moves. Den Baum gibt es
// nicht eingebettet (?embed=1). Fehler beim Laden heißen „nichts sichtbar“.
func (h *Handler) attachStockTree(r *http.Request, b *BaseData, page string, sel stockSel, lc *stockListCtx) {
	if b == nil || !b.NewFrame || !stockPages[page] {
		return
	}
	if lc == nil {
		lc = &stockListCtx{}
	}
	ctx := r.Context()
	q := r.URL.Query()
	f := &stockFrame{Page: page, Sel: sel, ListQuery: stockListQuery(q)}
	log := componentLog("lager")

	if q.Get("embed") != "1" {
		sc := stockScope{}
		if lc.Scope != nil {
			sc = *lc.Scope
		} else if s, err := h.stockScopeFor(r); err != nil {
			log.Error().Err(err).Msg("lager-baum: abteilungen")
		} else {
			sc = s
		}
		nodes := lc.Nodes
		if !lc.NodesOK && h.db != nil {
			var err error
			if nodes, err = h.stockNodes(ctx); err != nil {
				log.Error().Err(err).Msg("lager-baum: lagerorte")
				nodes = nil
			}
		}
		pf := partFilter{}
		if lc.Filter != nil {
			pf = *lc.Filter
		} else if page == "parts" || page == "part" {
			pf = partFilterFrom(q)
		}
		rows := lc.Rows
		if !lc.RowsOK && h.db != nil && !sc.None() {
			var err error
			if rows, err = h.stockTreeRows(ctx, sc, pf); err != nil {
				log.Error().Err(err).Msg("lager-baum: ersatzteile")
				rows = nil
			}
		}
		flat := visibleStockNodes(nodes, sc, deptListHas)
		v := buildStockTree(stockTreeInput{Nodes: flat, Rows: rows, Chip: pf.Status, Sel: sel, Page: page, Query: q, Lang: b.Lang})
		v.Plural = tr(b.Lang, "Ersatzteile")
		if stockStoragePage(page) {
			v.Plural = tr(b.Lang, "Lagerorte")
			v.Summary = countLine(b.Lang, len(flat), "Lagerort", "%d Lagerorte")
			_, anywhere := h.workPermFuncs(r, nil)
			if anywhere("inventory.edit") {
				v.TopDrop = h.stockPermAll(r, "inventory.edit") // „ganz oben“ nur mit Recht überall
			} else {
				stockNoMove(&v) // ohne Bearbeiten-Recht nichts zum Ziehen
			}
		} else {
			total, value := lc.Total, lc.Value
			if !lc.Totals {
				total, value = stockTotals(rows)
			}
			v.Summary = fmt.Sprintf(tr(b.Lang, "%d Teile · Lagerwert %s"), total, value)
		}
		v.View = stockTreeView(page, q, sel)
		v.BackURL = v.ListURL
		f.Tree = &v

		for _, n := range flat {
			if n.ID == sel.NodeID {
				f.NodeName = n.Name
			}
		}
		for _, n := range nodes {
			if n.ID == sel.NodeID {
				f.NodeType = n.Type
			}
		}
		f.NodeStock = stockNodeStock(flat, rows, sel.NodeID)
	}
	// ein fremder Ort aus der Adresse ist keiner: keine Taste mit seiner Kennung, kein Grund mit dem Namen seiner
	// Abteilung (die Lagerort-Seite selbst hat die Sicht schon geprüft)
	if n := stockNodeRef(sel); n != "" && page != "storage-node" && !h.canSeeStorage(r, n) {
		sel.NodeID = ""
		f.Sel.NodeID = ""
	}
	b.Stock = f
	b.Settings = nil // nie zwei Bäume (settings_frame.go)
	f.Acts = h.stockActsFor(r, b, sel)
	f.CanKanban = h.stockCanKanban(r)
	switch page {
	case "part":
		f.Tabs = partDetailTabs(f.Acts.PartEdit.OK, f.CanKanban)
	case "storage-node":
		f.Tabs = storageNodeTabs(true)
		if !h.hasPerm(r, permToolingView) { // wie toolingTab: den Reiter gibt es nur mit dem Leserecht
			f.Tabs = slices.DeleteFunc(f.Tabs, func(t workTab) bool { return t.Key == "werkzeuge" })
		}
	}
	b.RecState = h.stockRecState(r, f) // Taste „Status“ (record_status_ribbon.go)
	b.Ribbon = ribbonFor(b)            // baseData hat das Band schon ohne Stock gebaut
}

// stockCanKanban: Reiter „Kanban“ am Ersatzteil – dieselbe Freigabe wie die Detailseite.
func (h *Handler) stockCanKanban(r *http.Request) bool {
	_, anywhere := h.workPermFuncs(r, nil)
	return anywhere("procurement.kanban") || anywhere("procurement.view")
}

// stockListQuery: Auswahl der Seite für Export und Verweise im Menüband – ohne die
// Parameter, die nur die Ansicht steuern.
func stockListQuery(q url.Values) url.Values {
	out := url.Values{}
	for k, v := range q {
		switch k {
		case "open", "embed", "export", "sel":
			continue
		}
		out[k] = append([]string(nil), v...)
	}
	return out
}

// stockTreeView: was am Handy zuerst zu sehen ist (tree | list | detail).
func stockTreeView(page string, q url.Values, sel stockSel) string {
	switch page {
	case "part", "storage-node":
		return "detail"
	case "parts":
		if sel.NodeID != "" || sel.OpenID != "" {
			return "list"
		}
	case "storage":
		for _, k := range []string{"neu", "bulk", "kopieren"} {
			if q.Get(k) != "" {
				return "list" // Karte offen
			}
		}
	case "moves":
		// sel/msg: angetippte Buchung samt Storno-Formular und dessen Meldung
		for _, k := range []string{"lagerort", "teil", "q", "art", "vorgang", "anlage", "person", "von", "bis", "sel", "msg", "err"} {
			if q.Get(k) != "" {
				return "list"
			}
		}
	}
	return "tree"
}

// stockTotals: Anzahl der aktiven Teile und Lagerwert (Gesamtbestand × Preis, wie die
// Kennzahlen der Liste) aus den Baum-Zeilen – je Teil einmal.
func stockTotals(rows []stockLeafRow) (int, string) {
	seen := map[string]bool{}
	var value float64
	for _, r := range rows {
		if r.Inactive || seen[r.PartID] {
			continue
		}
		seen[r.PartID] = true
		value += r.Stock * r.Price
	}
	return len(seen), formatEuro(value)
}

// stockNodeStock: verschiedene Teile mit Bestand im sichtbaren Teilbaum des Orts (Löschen
// grau, wenn > 0). Zählt nur, was die Zeilen kennen; der Server prüft beim Löschen selbst.
func stockNodeStock(flat []treeFlat, rows []stockLeafRow, id string) int {
	if id == "" || id == stockTreeNoneID {
		return 0
	}
	in := map[string]bool{}
	for _, x := range storageSubtree(flat, id) {
		in[x] = true
	}
	parts := map[string]bool{}
	for _, r := range rows {
		if r.NodeID != "" && in[r.NodeID] && r.Qty != 0 {
			parts[r.PartID] = true
		}
	}
	return len(parts)
}

// stockNoMove: Ziehen aus (Person ohne inventory.edit).
func stockNoMove(v *treeView) {
	v.MoveURL, v.TopDrop = "", false
	var strip func(ns []treeNode)
	strip = func(ns []treeNode) {
		for i := range ns {
			ns[i].Movable, ns[i].ParentID = false, ""
			strip(ns[i].Children)
		}
	}
	strip(v.Nodes)
}

// stockActInput: alles, was buildStockActs braucht – ohne Datenbank.
type stockActInput struct {
	Page string
	Sel  stockSel
	Lang string
	// Can: Recht am gewählten Ersatzteil (Abteilung zählt); Anywhere: Recht irgendwo;
	// CanNode: Recht am gewählten Lagerort.
	Can, Anywhere func(string) bool
	CanNode       func(string) bool
	Label         func(string) string // Bezeichnung eines Rechts
	// Namen der Abteilungen von Teil und Ort (Grund-Text „in Abteilung …“)
	PartDepts, NodeDepts []string
	NodeStock            int // Teile mit Bestand im Teilbaum des Orts
	// BookAt: Buchen am vorgewählten Ort (Lagerort-Seite, Liste mit Lagerort) – wie die Buchung
	// selbst (bookAllowedAt: Abteilung des Orts, Ort ohne Abteilung → Anlage des Teils);
	// nil = kein fester Ort. BookDepts: Namen dieser Abteilungen (Grund-Text).
	BookAt    func(string) bool
	BookDepts []string
	NodeType  string // Art des Orts (platz: kein Unterort)
	// NoRootDept: inventory.create nur in Abteilungen, von denen keine wählbar ist – ein neuer
	// oberster Lagerort ginge nicht (StorageCreateRoot)
	NoRootDept         bool
	NodeHasParent      bool // Ort liegt unter einem anderen (für das Menüband; keine eigene Regel)
	BookOK             bool // systemBookOK: am Terminal Buchen freigegeben (sonst immer true)
	SeeMoves, SeeOrder bool // Lagerbewegungen bzw. Bestellvorschlag sichtbar
}

// buildStockActs: was die Person auf der Lagerseite darf – dieselben Regeln wie der Server
// (Plan Architektur 6). Jede Taste bekommt OK oder einen Grund.
func buildStockActs(in stockActInput) stockActs {
	lang := in.Lang
	fn := func(f func(string) bool) func(string) bool {
		return func(p string) bool { return f != nil && f(p) }
	}
	can, canNode, anywhere := fn(in.Can), fn(in.CanNode), fn(in.Anywhere)
	label := func(p string) string {
		if in.Label != nil {
			if s := in.Label(p); s != "" {
				return s
			}
		}
		return p
	}
	ok := workAct{OK: true}
	no := func(why string) workAct { return workAct{Why: why} }
	// Recht irgendwo (Neu, Ansichten)
	some := func(perms ...string) workAct {
		for _, p := range perms {
			if anywhere(p) {
				return ok
			}
		}
		return no(permWhy(lang, label(perms[0]), false, nil))
	}
	// Recht am Datensatz: Grund nennt die Abteilung, wenn es das Recht anderswo gibt
	rec := func(c func(string) bool, depts []string, perms ...string) workAct {
		for _, p := range perms {
			if c(p) {
				return ok
			}
		}
		elsewhere := false
		for _, p := range perms {
			elsewhere = elsewhere || anywhere(p)
		}
		return no(permWhy(lang, label(perms[0]), elsewhere, depts))
	}
	book := func(a workAct) workAct {
		if a.OK && !in.BookOK {
			return no(tr(lang, "Am Terminal ist Buchen nicht freigegeben."))
		}
		return a
	}

	// Öffnen: die Seite zeigt nur Sichtbares; ohne jedes Lager-Recht trotzdem nichts (fail-closed)
	see := some(inventoryPagePerms...)

	var out stockActs
	// Neu und Buchen
	out.NewPart = some("inventory.create")
	out.NewNode = some("inventory.create")
	if out.NewNode.OK && in.NoRootDept {
		out.NewNode = no(fmt.Sprintf(tr(lang, "Dafür fehlt das Recht ‚%s‘ in einer Abteilung."), label("inventory.create")))
	}
	out.Book = book(some("inventory.book", "inventory.correct"))
	if in.BookAt != nil { // fester Ort: nur, wenn dort gebucht werden darf
		out.Book = book(rec(in.BookAt, in.BookDepts, "inventory.book", "inventory.correct"))
	}
	out.Transfer = book(some("inventory.book")) // Umbuchen: Korrektur-Recht genügt nicht
	if in.BookAt != nil {
		out.Transfer = book(rec(in.BookAt, in.BookDepts, "inventory.book"))
	}
	out.Stocktake = some("inventory.book")
	out.Labels = some("inventory.view", "inventory.edit")

	// Gewähltes Ersatzteil
	part := in.Sel.PartID
	if part == "" {
		part = in.Sel.OpenID
	}
	if part == "" {
		pick := no(tr(lang, "Erst ein Ersatzteil wählen – in der Liste oder links im Baum."))
		out.PartOpen, out.PartEdit, out.PartBook, out.PartBuy, out.PartState = pick, pick, pick, pick, pick
	} else {
		out.PartOpen = see
		out.PartEdit = rec(can, in.PartDepts, "inventory.edit")
		out.PartBook = book(rec(can, in.PartDepts, "inventory.book", "inventory.correct"))
		if in.BookAt != nil {
			out.PartBook = out.Book // fester Ort: Teil und Ort wie die Buchung
		}
		out.PartBuy = see // Reiter „Lieferanten & Einkauf“ sieht jeder, der das Teil sieht
		out.PartState = rec(can, in.PartDepts, "inventory.edit")
	}

	// Gewählter Lagerort ("ohne" ist kein Ort)
	node := in.Sel.NodeID
	if node == stockTreeNoneID {
		node = ""
	}
	if node == "" {
		pick := no(tr(lang, "Erst links einen Lagerort wählen."))
		out.NodeOpen, out.NodeEdit, out.NodeAdd, out.NodeMove, out.NodeCopy, out.NodeLabels, out.NodeDelete =
			pick, pick, pick, pick, pick, pick, pick
		out.Bulk = some("inventory.edit") // Ziel wählt man im Formular
	} else {
		out.NodeOpen = see
		out.NodeEdit = rec(canNode, in.NodeDepts, "inventory.edit")
		out.NodeAdd = rec(canNode, in.NodeDepts, "inventory.create")
		if in.NodeType == string(storage.TypePlatz) { // unterste Ebene (storageChildTypes)
			out.NodeAdd = no(tr(lang, "Ein Platz hat keine Unterorte."))
		}
		out.NodeMove = rec(canNode, in.NodeDepts, "inventory.edit")
		out.NodeCopy = rec(canNode, in.NodeDepts, "inventory.edit")
		out.NodeLabels = out.Labels
		out.NodeDelete = rec(canNode, in.NodeDepts, "inventory.edit")
		if out.NodeDelete.OK && in.NodeStock > 0 {
			out.NodeDelete = no(tr(lang, "Hier liegt noch Bestand – erst umlagern oder ausbuchen."))
		}
		out.Bulk = rec(canNode, in.NodeDepts, "inventory.edit")
	}

	// Ansichten
	out.ViewMoves = no(permWhy(lang, label("inventory.view"), false, nil))
	if in.SeeMoves {
		out.ViewMoves = ok
	}
	out.ViewOrder = no(permWhy(lang, label("directory.view"), false, nil))
	if in.SeeOrder {
		out.ViewOrder = ok
	}
	return out
}

// stockActsFor: Eingaben für buildStockActs aus der Datenbank – Abteilungen von Teil und
// Ort je einmal, Rechte über workPermFuncs (ohne Rechtedienst: nichts erlaubt).
func (h *Handler) stockActsFor(r *http.Request, b *BaseData, sel stockSel) stockActs {
	ctx := r.Context()
	in := stockActInput{Sel: sel, Label: h.workPermLabels(r), BookOK: h.systemBookOK(r)}
	if b != nil {
		in.Lang = b.Lang
		if b.Stock != nil {
			in.Page, in.NodeStock, in.NodeType = b.Stock.Page, b.Stock.NodeStock, b.Stock.NodeType
			if t := b.Stock.Tree; t != nil {
				in.NodeHasParent = stockTreeHasParent(t.Nodes, sel.NodeID)
			}
		}
	}
	part := sel.PartID
	if part == "" {
		part = sel.OpenID
	}
	var partDepts, nodeDepts []string
	if part != "" {
		partDepts = h.recordDepartments(ctx, "part", part)
	}
	node := sel.NodeID
	if node != "" && node != stockTreeNoneID {
		nodeDepts = h.recordDepartments(ctx, "storage", node)
	}
	can, anywhere := h.workPermFuncs(r, partDepts)
	canNode, _ := h.workPermFuncs(r, nodeDepts)
	in.Can, in.Anywhere, in.CanNode = can, anywhere, canNode
	if node != "" && node != stockTreeNoneID { // fester Ort: Buchen wie bookAllowedAt(Teil, Ort)
		bookDepts, err := nodeDepts, error(nil)
		if part != "" {
			bookDepts, err = h.bookDeptsFor(ctx, part, node)
		}
		if err != nil {
			componentLog("lager").Error().Err(err).Msg("abteilung der buchung laden")
			in.BookAt = func(string) bool { return false } // fail-closed
		} else {
			in.BookAt, _ = h.workPermFuncs(r, bookDepts)
			in.BookDepts = h.departmentNamesOf(ctx, bookDepts)
		}
	}
	in.PartDepts = h.departmentNamesOf(ctx, partDepts)
	in.NodeDepts = h.departmentNamesOf(ctx, nodeDepts)
	in.SeeMoves = anywhere("inventory.view")
	// neuer oberster Lagerort: ohne Recht überall braucht es eine Abteilung mit inventory.create
	if h.rbac != nil && anywhere("inventory.create") && !h.stockPermAll(r, "inventory.create") {
		in.NoRootDept = len(h.storageRootDeptOptions(r)) == 0
	}
	in.SeeOrder = anywhere("directory.view") || anywhere("directory.edit") // wie canViewPartners
	return buildStockActs(in)
}

// stockTreeHasParent: liegt der Ort im Baum unter einem anderen? (Ohne Kürzen, also nur auf
// den Lagerort-Seiten genau; sonst reicht „ist kein oberster Knoten“.)
func stockTreeHasParent(nodes []treeNode, id string) bool {
	if id == "" {
		return false
	}
	var find func(ns []treeNode, depth int) (bool, bool)
	find = func(ns []treeNode, depth int) (found, hasParent bool) {
		for _, n := range ns {
			if n.ID == id {
				return true, depth > 0 || n.ParentID != ""
			}
			if f, p := find(n.Children, depth+1); f {
				return f, p
			}
		}
		return false, false
	}
	_, p := find(nodes, 0)
	return p
}
