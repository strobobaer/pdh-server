package web

import "net/url"

// Baum und Detail – Paket 2 Material (Plan docs/superpowers/plans/2026-12-02-baum-detail-paket2-material.md):
// Datentypen der Lagerseiten im neuen Rahmen (BaseData.Stock). Aufbau des Baums in
// stock_tree.go, Anbindung und Rechte in stock_frame.go, Menüband in stock_ribbon.go.
// Der klassische Rahmen bekommt nichts davon: BaseData.Stock bleibt dort nil.

// stockSel: Auswahl auf einer Lagerseite – Teil (Detail), Lagerort (Knoten bzw.
// Detail) und die in der Liste aufgeklappte Zeile (?open=, Kurzansicht).
type stockSel struct {
	PartID, NodeID, OpenID string
}

// stockActs: was die Person auf der Lagerseite darf – je Taste im Menüband
// (OK = erlaubt, sonst Why = Grund).
type stockActs struct {
	// Neu und Buchen
	NewPart, NewNode, Bulk, Book, Transfer, Stocktake, Labels workAct
	// Gewähltes Ersatzteil
	PartOpen, PartEdit, PartBook, PartBuy, PartState workAct
	// Gewählter Lagerort
	NodeOpen, NodeEdit, NodeAdd, NodeMove, NodeCopy, NodeLabels, NodeDelete workAct
	// Ansichten
	ViewMoves, ViewOrder workAct
}

// stockFrame: Daten der Lagerseiten im neuen Rahmen (BaseData.Stock).
type stockFrame struct {
	// Page: parts (Ersatzteilliste) | part (Ersatzteil) | storage (Lagerorte) |
	// storage-node (Lagerort) | moves (Lagerbewegungen)
	Page      string
	Tree      *treeView
	Sel       stockSel
	NodeName  string // Name des gewählten Lagerorts
	NodeType  string // Art des gewählten Lagerorts (platz: kein Unterort; "" = unbekannt)
	NodeStock int    // Teile mit Bestand im Teilbaum des gewählten Lagerorts (Löschen grau, wenn > 0)
	Acts      stockActs
	Tabs      []workTab // Reiter der Detailseite (partDetailTabs bzw. storageNodeTabs)
	// CanKanban: Reiter „Kanban“ sichtbar (wie die Detailseite: procurement.kanban oder
	// procurement.view irgendwo) – auch für die aufgeklappte Zeile der Liste
	CanKanban bool
	ListQuery url.Values // Auswahl der Liste (Export, Verweise im Menüband)
}

// deptOption: eine wählbare Abteilung (Formular Lagerort).
type deptOption struct{ ID, Name string }

// partDetailTabs: die Reiter der Ersatzteilseite (inventory_detail.gohtml, .rec-tabs) in
// ihrer Reihenfolge; „Stammdaten“ nur mit canEdit, „Kanban“ nur mit canKanban – wie in
// der Vorlage (TestStockDetailTabsMatchTemplates).
func partDetailTabs(canEdit, canKanban bool) []workTab {
	tabs := []workTab{{"overview", "Übersicht", "ti-layout-dashboard"}}
	if canEdit {
		tabs = append(tabs, workTab{"master", "Stammdaten", "ti-edit"})
	}
	tabs = append(tabs, workTab{"fields", "Feldsätze", "ti-forms"}, workTab{"stock", "Lager & Bewegungen", "ti-building-warehouse"},
		workTab{"purchasing", "Lieferanten & Einkauf", "ti-truck"})
	if canKanban {
		tabs = append(tabs, workTab{"kanban", "Kanban", "ti-layout-kanban"})
	}
	return append(tabs, workTab{"usage", "Verwendung", "ti-link"}, workTab{"docs", "Dokumente", "ti-paperclip"},
		workTab{"history", "Historie", "ti-history"})
}

// storageNodeTabs: die Reiter der Lagerort-Seite (storage_detail.gohtml, .rec-tabs) in
// ihrer Reihenfolge; „Bearbeiten“ nur im Baum-Modus (neuer Rahmen).
func storageNodeTabs(treeMode bool) []workTab {
	tabs := []workTab{{"overview", "Übersicht", "ti-layout-dashboard"}, {"stock", "Bestand", "ti-package"},
		{"moves", "Bewegungen", "ti-arrows-exchange"}, {"werkzeuge", "Werkzeuge", "ti-blade"}, {"fields", "Feldsätze", "ti-forms"}, {"docs", "Dokumente", "ti-paperclip"},
		{"links", "Verknüpfungen", "ti-link"}, {"history", "Historie", "ti-history"}}
	if treeMode {
		tabs = append(tabs, workTab{"edit", "Bearbeiten", "ti-edit"})
	}
	return tabs
}
