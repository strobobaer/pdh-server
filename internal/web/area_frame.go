package web

// 0.90.0 Paket 5b – übrige Bereiche der Bereichsleiste (Planung, Anlagen › IT, Wissen, Daten):
// ein gemeinsamer, schlanker Rahmen für Seiten, die (noch) keinen eigenen Frame-Typ haben.
// Die Seite liefert den Baum links (optional) und ihre Aktionen fürs Menüband; der Rahmen hängt
// beides an BaseData (nur im neuen Rahmen, der klassische bleibt unverändert):
//
//   - IT-Assets (it_tree.go): Kategorien → Geräte
//   - Managementsysteme (ms_tree.go): Systeme → Arten → Dokumente
//   - Import, Export, Abgleich (io_tree.go): Arten → Verbindungen bzw. Zielarten → Profile
//   - Planer, Kalender, Statistik, Schulungen, Vorlagen & Signaturen, Datennetz, VPN, ESPPDH
//     (area_pages.go): nur Menüband, die Überschrift steht in der Kopfzeile
//
// Der Baum nutzt den gemeinsamen Kern (tree_frame.go, assembleTree) und die Vorlage
// widgets/work_tree.gohtml. Wer was sieht, entscheidet allein die Seite – der Baum zeigt nie mehr
// als die Liste daneben.

import (
	"net/http"
)

// areaFrame: Baum und Menüband einer Seite aus Paket 5b.
type areaFrame struct {
	Key  string    // Seite (it, ms, import, export, sync, planner, calendar …)
	Tree *treeView // Baum links; nil = kein Baum
	Acts pageActs  // Aktionen fürs Menüband (pageActionsByPage)
}

// attachAreaFrame: nur im neuen Rahmen; danach wird das Menüband neu gebaut.
func attachAreaFrame(b *BaseData, f *areaFrame) {
	if b == nil || !b.NewFrame || f == nil {
		return
	}
	b.AreaFrame = f
	b.Settings = nil // nie zwei Bäume (settings_frame.go)
	b.Ribbon = ribbonFor(b)
}

// areaTreeWanted: Baum nur im neuen Rahmen für angemeldete Personen – nicht am Terminal, nicht in
// der Kurzsitzung am Leitstand, nicht eingebettet, nicht für Teilantworten (wie planTreeWanted).
func areaTreeWanted(r *http.Request, b *BaseData) bool { return planTreeWanted(r, b) }

// areaGroup: ein Knoten des Gruppenbaums (ParentID "" = oberste Ebene; der Elternknoten muss
// vorher stehen). Leaves sind schon sortiert.
type areaGroup struct {
	ID, ParentID, Name, Icon, URL string
	Leaves                        []treeLeaf
}

// areaTreeInput: Eingaben des Gruppenbaums.
//   - SelNode: markierter Knoten (Filter der Seite), SelLeaf: gewähltes Blatt (Detailseite).
//   - KeepEmpty: auch Knoten ohne Blätter zeigen (z. B. leere Verbindungsart).
type areaTreeInput struct {
	Groups           []areaGroup
	SelNode, SelLeaf string
	KeepEmpty        bool
	LeafLimit        int
}

// buildAreaTree: Gruppen → Blätter mit dem gemeinsamen Kern. Kopf (Kind, Base, Chips …) setzt die
// Seite. Ohne Datenbank, damit es sich ohne DB prüfen lässt.
func buildAreaTree(in areaTreeInput) treeView {
	a := treeAssembleInput{Leaves: map[string][]treeLeaf{}, Keep: map[string]bool{}, Mark: map[string]bool{},
		SelLeaf: in.SelLeaf, KeepEmpty: in.KeepEmpty, LeafLimit: in.LeafLimit}
	urls := map[string]string{}
	for _, g := range in.Groups {
		a.Nodes = append(a.Nodes, treeFlat{ID: g.ID, ParentID: g.ParentID, Name: g.Name, Path: g.Name, Icon: g.Icon})
		urls[g.ID] = g.URL
		if len(g.Leaves) > 0 {
			a.Leaves[g.ID] = g.Leaves
		}
	}
	if in.SelNode != "" {
		a.Mark[in.SelNode] = true
		a.Keep[in.SelNode] = true
	}
	a.NodeURL = func(id string) string { return urls[id] }
	v := treeView{FilterLocal: true}
	v.Nodes, _, v.Total = assembleTree(a)
	v.Infra, v.Selected = in.SelNode, in.SelLeaf
	return v
}

// areaTreeHead: Kopf des Baums. view: "tree" (Handy zeigt erst den Baum), "list" oder "detail".
func areaTreeHead(v *treeView, kind, base, label, rootLabel, rootIcon, listURL, view string) {
	v.Kind, v.Base, v.Plural, v.TreeLabel = kind, base, label, label
	v.RootLabel, v.RootIcon, v.ListURL, v.View = rootLabel, rootIcon, listURL, view
	v.BackURL = listURL
	if v.Hidden == nil {
		v.Hidden = []treeParam{{Name: "baum", Value: "1"}} // die Suche filtert nur im Baum (FilterLocal)
	}
}

// areaGate: Taste nach Recht – erlaubt bleibt sie, sonst grau mit dem Grund (wie stockGate).
func areaGate(lang string, it ribbonItem, a workAct) ribbonItem { return stockGate(lang, it, a) }

// areaAct: Recht als workAct – ok, sonst der Grund mit der Bezeichnung des Rechts.
func areaAct(lang string, ok bool, label string) workAct {
	if ok {
		return workAct{OK: true}
	}
	return workAct{Why: permWhy(lang, label, false, nil)}
}
