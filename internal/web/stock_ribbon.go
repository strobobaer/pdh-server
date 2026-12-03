package web

import (
	"fmt"
	"net/url"
)

// Menüband der Lagerseiten im neuen Rahmen (Baum und Detail – Paket 2 Material, Plan
// docs/superpowers/plans/2026-12-02-baum-detail-paket2-material.md, Aufgabe B5).
// pageActions ruft stockPageActs, sobald BaseData.Stock gesetzt ist (attachStockTree,
// nur neuer Rahmen). Gruppen in dieser Reihenfolge:
// Neu | Buchen | Ersatzteil (Liste, Teil) | Reiter | Lagerort (Lagerorte) | Ansichten | Liste.
//
// Jede Taste ist immer da: was die Person nicht darf oder was ohne Auswahl nicht geht,
// steht ausgegraut mit Grund (ribbonItem.Why). Die Gründe rechnet buildStockActs
// (stock_frame.go) – hier wird nur daraus das Band gebaut, ohne Datenbank.

// stockGate: Taste nach workAct – erlaubt bleibt sie, sonst grau mit dem Grund.
func stockGate(lang string, it ribbonItem, a workAct) ribbonItem {
	if !a.OK {
		it.Why = a.Why
		if it.Why == "" {
			it.Why = tr(lang, "Dafür fehlt das Recht.")
		}
	}
	return it
}

// stockPartRef: das gewählte Ersatzteil (Detailseite oder aufgeklappte Zeile).
func stockPartRef(sel stockSel) string {
	if sel.PartID != "" {
		return sel.PartID
	}
	return sel.OpenID
}

// stockNodeRef: der gewählte Lagerort ("ohne" ist keiner).
func stockNodeRef(sel stockSel) string {
	if sel.NodeID == stockTreeNoneID {
		return ""
	}
	return sel.NodeID
}

func stockPageActs(b *BaseData) pageActs {
	f := b.Stock
	l := func(s string) string { return tr(b.Lang, s) }
	gate := func(it ribbonItem, a workAct) ribbonItem { return stockGate(b.Lang, it, a) }
	acts := f.Acts
	part, node := stockPartRef(f.Sel), stockNodeRef(f.Sel)
	onPart := f.Page == "part"         // Ersatzteil-Detailseite
	onNode := f.Page == "storage-node" // Lagerort-Detailseite
	onList := f.Page == "parts"
	onStorage := f.Page == "storage"
	lq := f.ListQuery
	if lq == nil {
		lq = url.Values{}
	}
	partURL := func(tab string) string {
		u := "/inventory/" + url.PathEscape(part)
		if tab != "" {
			u += "?tab=" + url.QueryEscape(tab)
		}
		return u
	}
	nodeURL := func(v url.Values) string { return stockURL("/storage/"+url.PathEscape(node), v) }

	var a pageActs

	// ── Neu ──
	newPart := ribbonItem{Key: "stock-new-part", Label: l("Ersatzteil"), Icon: "ti-package", Primary: true}
	if onList {
		newPart.Action, newPart.Arg = "show", "new-part-form"
	} else {
		newPart.Href = "/inventory?neu=1"
	}
	newNode := ribbonItem{Key: "stock-new-node", Label: l("Lagerort"), Icon: "ti-building-warehouse"}
	if onStorage {
		newNode.Action, newNode.Arg = "show", "new-root"
	} else {
		newNode.Href = "/storage?neu=1"
	}
	bulkQ := url.Values{"bulk": {"1"}, "open": {node}}
	bulk := ribbonItem{Key: "stock-bulk", Label: l("Sammelanlegen"), Icon: "ti-list-tree", Href: stockURL("/storage", bulkQ)}
	a.Band = append(a.Band, ribbonGroup{Label: l("Neu"), Items: []ribbonItem{
		gate(newPart, acts.NewPart), gate(newNode, acts.NewNode), gate(bulk, acts.Bulk)}})

	// ── Buchen ──
	bookQ := url.Values{"teil": {part}, "loc": {node}}
	book := ribbonItem{Key: "stock-book", Label: l("Material buchen"), Icon: "ti-package-import", Href: stockURL("/inventory/book", bookQ)}
	transfer := ribbonItem{Key: "stock-transfer", Label: l("Umbuchen"), Icon: "ti-replace",
		Href: stockURL("/inventory/transfer", url.Values{"teil": {part}, "loc": {node}})}
	stocktake := ribbonItem{Key: "stock-stocktake", Label: l("Inventur"), Icon: "ti-list-check",
		Href: stockURL("/inventory/stocktake", url.Values{"loc": {node}})}
	labelQ := url.Values{}
	switch {
	case part != "":
		labelQ.Set("part", part)
	case node != "" && (onStorage || onNode):
		labelQ.Set("node", node)
	default:
		labelQ.Set("list", "1")
		for _, k := range []string{"cat", "status", "q", "lagerort"} {
			if v := lq.Get(k); v != "" {
				labelQ.Set(k, v)
			}
		}
	}
	labels := ribbonItem{Key: "stock-labels", Label: l("Etikett drucken"), Icon: "ti-printer", Href: stockURL("/inventory/labels", labelQ), Blank: true}
	booking := []ribbonItem{gate(book, acts.Book), gate(transfer, acts.Transfer)}
	if !b.IsSystemUser { // am Terminal gibt es keine Inventur
		booking = append(booking, gate(stocktake, acts.Stocktake))
	}
	a.Band = append(a.Band, ribbonGroup{Label: l("Buchen"), Items: append(booking, gate(labels, acts.Labels))})
	a.Start = []ribbonItem{gate(book, acts.Book)}

	// ── Ersatzteil (Liste und Detailseite) ──
	if onList || onPart {
		var items []ribbonItem
		if onList { // „Öffnen“: volle Detailseite der gewählten Zeile
			op := ribbonItem{Key: "part-open", Label: l("Öffnen"), Icon: "ti-arrow-right", Tip: l("Volle Detailseite öffnen (Doppelklick auf die Zeile)")}
			if part != "" {
				op.Href = partURL("")
			}
			items = append(items, gate(op, acts.PartOpen))
		}
		edit := ribbonItem{Key: "part-edit", Label: l("Bearbeiten"), Icon: "ti-edit"}
		buy := ribbonItem{Key: "part-buy", Label: l("Einkauf"), Icon: "ti-truck"}
		state := ribbonItem{Key: "part-state", Label: l("Sperren/Ausblenden"), Icon: "ti-lock"}
		partBook := ribbonItem{Key: "part-book", Label: l("Buchen für dieses Teil"), Icon: "ti-package-import"}
		if part != "" {
			partBook.Href = stockURL("/inventory/book", url.Values{"teil": {part}, "loc": {node}}) // mit festem Ort wie „Material buchen“
		}
		if onPart {
			edit.Action, edit.Arg = "rec-tab", "master"
			buy.Action, buy.Arg = "rec-tab", "purchasing"
			state.Action, state.Arg = "rec-focus", "state"
		} else if part != "" {
			edit.Href, buy.Href, state.Href = partURL("master"), partURL("purchasing"), partURL("")
			edit.Tip = l("Auf der Detailseite im Reiter Stammdaten")
		}
		items = append(items, gate(edit, acts.PartEdit), gate(partBook, acts.PartBook), gate(buy, acts.PartBuy), gate(state, acts.PartState))
		a.Band = append(a.Band, ribbonGroup{Label: l("Ersatzteil"), Items: items})
	}

	// ── Reiter: Detailseite (rec-tab) bzw. aufgeklappte Zeile der Liste (Link ?tab=) ──
	switch {
	case onPart || (onList && part != ""):
		// alle Reiter bleiben da; was die Person nicht sieht, ist grau (gleiche Tasten für alle)
		have := map[string]bool{}
		for _, t := range f.Tabs {
			have[t.Key] = true
		}
		var tabs []ribbonItem
		for _, t := range partDetailTabs(true, true) {
			it := ribbonItem{Key: "rtab-" + t.Key, Label: l(t.Label), Icon: t.Icon}
			if onPart {
				it.Action, it.Arg = "rec-tab", t.Key
				if len(f.Tabs) > 0 && !have[t.Key] {
					if t.Key == "master" {
						it.Why = acts.PartEdit.Why
					}
					if it.Why == "" {
						it.Why = l("Diesen Reiter gibt es für dich nicht.")
					}
				}
			} else {
				it.Href = partURL(t.Key)
				if t.Key == "master" {
					it = gate(it, acts.PartEdit)
				}
				if t.Key == "kanban" && !f.CanKanban { // wie die Detailseite: nur mit Kanban-Recht
					it.Href, it.Why = "", l("Diesen Reiter gibt es für dich nicht.")
				}
			}
			tabs = append(tabs, it)
		}
		a.Band = append(a.Band, ribbonGroup{Label: l("Reiter"), Items: tabs})
	case onList: // ohne aufgeklappte Zeile grau – die Gruppe bleibt, damit die Kurzansicht sie tauschen kann
		var tabs []ribbonItem
		for _, t := range partDetailTabs(true, true) {
			tabs = append(tabs, gate(ribbonItem{Key: "rtab-" + t.Key, Label: l(t.Label), Icon: t.Icon}, acts.PartOpen))
		}
		a.Band = append(a.Band, ribbonGroup{Label: l("Reiter"), Items: tabs})
	case onNode:
		var tabs []ribbonItem
		for _, t := range storageNodeTabs(true) {
			it := ribbonItem{Key: "rtab-" + t.Key, Label: l(t.Label), Icon: t.Icon, Action: "rec-tab", Arg: t.Key}
			if t.Key == "edit" {
				it = gate(it, acts.NodeEdit)
			}
			tabs = append(tabs, it)
		}
		a.Band = append(a.Band, ribbonGroup{Label: l("Reiter"), Items: tabs})
	}

	// ── Lagerort (Lagerorte und Lagerort-Seite) ──
	if onStorage || onNode {
		open := ribbonItem{Key: "node-open", Label: l("Öffnen"), Icon: "ti-arrow-right"}
		edit := ribbonItem{Key: "node-edit", Label: l("Bearbeiten"), Icon: "ti-edit"}
		add := ribbonItem{Key: "node-add", Label: l("Unterort anlegen"), Icon: "ti-plus"}
		move := ribbonItem{Key: "node-move", Label: l("Verschieben"), Icon: "ti-arrows-move"}
		cp := ribbonItem{Key: "node-copy", Label: l("Kopieren"), Icon: "ti-copy"}
		lab := ribbonItem{Key: "node-labels", Label: l("Etiketten"), Icon: "ti-printer", Blank: true}
		del := ribbonItem{Key: "node-delete", Label: l("Löschen"), Icon: "ti-trash", Action: "rec-post"}
		if node != "" {
			open.Href = "/storage/" + url.PathEscape(node)
			if onNode {
				edit.Action, edit.Arg = "rec-tab", "edit"
			} else {
				edit.Href = nodeURL(url.Values{"tab": {"edit"}})
			}
			add.Href = nodeURL(url.Values{"tab": {"edit"}}) + "#new-child"
			move.Action, move.Arg = "tree-move", node // Lager-Seiten: Auswahl des Ziels im Baum (pdh-tree-drag.js)
			cp.Href = stockURL("/storage", url.Values{"kopieren": {node}})
			lab.Href = stockURL("/inventory/labels", url.Values{"node": {node}})
			del.Arg = "/storage/" + url.PathEscape(node) + "/delete-web"
			del.Confirm = fmt.Sprintf(l("„%s“ löschen? Geht nur ohne Bestand."), f.NodeName)
		}
		a.Band = append(a.Band, ribbonGroup{Label: l("Lagerort"), Items: []ribbonItem{
			gate(open, acts.NodeOpen), gate(edit, acts.NodeEdit), gate(add, acts.NodeAdd), gate(move, acts.NodeMove),
			gate(cp, acts.NodeCopy), gate(lab, acts.NodeLabels), gate(del, acts.NodeDelete)}})
	}

	// ── Ansichten: Ersatzteile, Lager, Lagerbewegungen, Bestellvorschlag ──
	keepLoc := url.Values{}
	if v := lq.Get("lagerort"); v != "" {
		keepLoc.Set("lagerort", v)
	}
	moves := ribbonItem{Key: "view-moves", Label: l("Lagerbewegungen"), Icon: "ti-history", Href: stockURL("/inventory/movements", keepLoc), On: f.Page == "moves"}
	order := ribbonItem{Key: "view-order", Label: l("Bestellvorschlag"), Icon: "ti-shopping-cart", Href: "/procurement?tab=proposal"}
	a.Band = append(a.Band, ribbonGroup{Label: l("Ansichten"), Items: []ribbonItem{
		{Key: "view-parts", Label: l("Ersatzteile"), Icon: "ti-package", Href: stockURL("/inventory", keepLoc), On: onList || onPart},
		{Key: "view-storage", Label: l("Lager"), Icon: "ti-building-warehouse", Href: "/storage", On: onStorage || onNode},
		gate(moves, acts.ViewMoves), gate(order, acts.ViewOrder)}})

	// ── Liste (Ersatzteile, Lagerbewegungen) ──
	switch f.Page {
	case "parts":
		a.Band = append(a.Band, listBandGroup(b, listURL("/inventory", lq, map[string]string{"export": "csv"})))
	case "moves":
		base := "/inventory/movements"
		a.Band = append(a.Band,
			listBandGroup(b, listURL(base, b.reqQuery, map[string]string{"export": "csv", "sel": ""})),
			listGroupingGroup(b, base, b.reqQuery.Get("gruppe") != "keine"))
	}
	return a
}
