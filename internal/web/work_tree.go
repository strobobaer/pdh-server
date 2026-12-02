package web

// Baum und Detail (Entwurf docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md):
// Im neuen Rahmen stehen links neben Liste und Detailseite der Störungen, Tickets,
// Aufgaben, Wartung und Rüstzeiten der Infrastrukturbaum mit den Vorgängen der Art
// als Blättern. Hier liegen die Datentypen und der Aufbau des Baums – alles ohne
// Datenbankzugriff, damit es sich ohne DB prüfen lässt. Die Anbindung an die Seiten
// (attachWorkTree) steht in work_frame.go, das Menüband in work_ribbon.go.
//
// Der klassische Rahmen bekommt nichts davon: BaseData.Work bleibt dort nil.

// workTreeLeafLimit: höchstens so viele Blätter je Knoten, darunter „weitere N in der Liste“.
const workTreeLeafLimit = 50

// Baum-Modus (Ansicht › Baum, je Benutzer gemerkt): vollständig oder nur Anlagen.
const (
	workTreeModeFull  = "full"
	workTreeModePlant = "plant"
)

// workTreeNoInfraID: Kennung des Knotens „Ohne Anlage“ (für den Zustand im Browser).
const workTreeNoInfraID = "none"

// workSel: der gewählte Vorgang (Detailseite); leer = Liste.
type workSel struct {
	ID, InfraID string
	Open        bool // offen (nicht abgeschlossen)
}

// workAct: eine Funktion im Menüband – OK = erlaubt, sonst Why = Grund, warum nicht.
type workAct struct {
	OK       bool
	Why, Arg string
}

// workRecActs: was die Person am gewählten Vorgang darf (work_frame.go rechnet es).
type workRecActs struct {
	Ref                                                                   string // Bezug, z. B. fault:<id>
	Complete, Finish, Assign, Status, Time, Material, Print, Delete, Edit workAct
	DoneLabel, DoneIcon                                                   string
}

// workTab: ein Reiter der Detailseite (Gruppe „Vorgang“ im Menüband).
type workTab struct{ Key, Label, Icon string }

// workTreeLeaf: ein Vorgang im Baum.
type workTreeLeaf struct {
	ID, Title, URL, Dot, PrioLabel, StatusLabel, StatusClass string
	Overdue, Active                                          bool
}

// workTreeNode: ein Knoten des Baums. Level 1 = oberste Ebene (aria-level),
// Count = alle sichtbaren Vorgänge im Teilbaum (auch über der Blattgrenze).
type workTreeNode struct {
	ID, Name, Sub, Path, Icon, URL string
	Level, Count                   int
	Open, Active                   bool
	Children                       []workTreeNode
	Leaves                         []workTreeLeaf
	More                           int    // Blätter über der Grenze
	MoreURL                        string // Liste des Knotens
}

// workTreeView: der Baum links. Kind bis Summary und Chips setzt attachWorkTree,
// den Rest buildWorkTree.
type workTreeView struct {
	Kind, Base, Plural, Mode, View, Chip, Q, Infra, Selected string
	ListURL, BackURL, Summary                                string
	// SelHint: der gewählte Vorgang hat kein Blatt (abgeschlossen bzw. nicht in der
	// gewählten Ansicht); leer = Blatt da oder kein Vorgang gewählt.
	SelHint string
	Chips   []workChip
	Nodes   []workTreeNode
	NoInfra *workTreeNode // „Ohne Anlage“, am Ende; nil = keine
	Total   int
}

// workFrame: Daten der Vorgangsseiten im neuen Rahmen (BaseData.Work). Tree nur
// auf Liste und Detail; Dashboard, Board und Regeln haben nur das Menüband.
type workFrame struct {
	Kind                   workKind
	Tab, Chip, ExtraActive string
	Extra                  []workLink
	News                   []workAct
	Rec                    *workRecActs
	Tabs                   []workTab
	Tree                   *workTreeView
	// OpenID: in der Liste aufgeklappte Zeile (0.82.99, ?open= bzw. Kurzansicht
	// /work/{art}/{id}/brief). Das Menüband gilt dann für diesen Vorgang, die Tasten
	// führen zur Detailseite, wo es dort erst geht (Reiter, Bearbeiten, Drucken).
	OpenID string
}

// workDetailTabs: genau die Reiter (data-tab in .rec-tabs) der fünf Detailvorlagen,
// in ihrer Reihenfolge (TestWorkDetailTabsMatchTemplates). Rüstzeit: „edit“ steht
// in der Vorlage nur mit .CanEdit.
var workDetailTabs = map[string][]workTab{
	"fault": {{"overview", "Übersicht", "ti-layout-dashboard"}, {"edit", "Bearbeiten", "ti-edit"},
		{"work", "Maßnahmen & Ersatzteile", "ti-tool"}, {"comments", "Kommentare", "ti-message"}, {"time", "Zeit", "ti-clock"},
		{"copilot", "Copilot", "ti-brain"}, {"fields", "Feldsätze", "ti-forms"}, {"docs", "Dokumente", "ti-paperclip"},
		{"links", "Verknüpfungen", "ti-link"}, {"history", "Historie", "ti-history"}},
	"ticket": {{"overview", "Übersicht", "ti-layout-dashboard"}, {"edit", "Bearbeiten", "ti-edit"},
		{"work", "Maßnahmen & Ersatzteile", "ti-tool"}, {"time", "Zeit", "ti-clock"}, {"comments", "Kommentare", "ti-message"},
		{"fields", "Feldsätze", "ti-forms"}, {"docs", "Dokumente", "ti-paperclip"}, {"links", "Verknüpfungen", "ti-link"},
		{"history", "Historie", "ti-history"}},
	"task": {{"overview", "Übersicht", "ti-layout-dashboard"}, {"edit", "Bearbeiten", "ti-edit"},
		{"work", "Maßnahmen & Ersatzteile", "ti-tool"}, {"time", "Zeit", "ti-clock"}, {"fields", "Feldsätze", "ti-forms"},
		{"docs", "Dokumente", "ti-paperclip"}, {"links", "Verknüpfungen", "ti-link"}, {"history", "Historie", "ti-history"}},
	"maintenance": {{"overview", "Übersicht", "ti-layout-dashboard"}, {"fields", "Feldsätze", "ti-forms"},
		{"links", "Verknüpfungen", "ti-link"}, {"history", "Historie", "ti-history"}},
	"setup": {{"overview", "Übersicht", "ti-layout-dashboard"}, {"edit", "Bearbeiten", "ti-edit"},
		{"fields", "Feldsätze", "ti-forms"}, {"docs", "Dokumente", "ti-paperclip"}, {"links", "Verknüpfungen", "ti-link"},
		{"history", "Historie", "ti-history"}},
}

// workTreeInput: Eingaben von buildWorkTree. Cards sind schon nach Abteilung,
// Kategorie, Chip, Suche, Priorität und Projekt gefiltert – nicht nach Anlage.
type workTreeInput struct {
	Cards     []workCard
	Nodes     []InfraNodeView
	Mode      string  // full (Vorgabe) | plant
	Sel       workSel // gewählter Vorgang (Detail)
	Infra     string  // ?infra= – markiert nur, fügt nie einen Knoten hinzu
	NodeURL   func(id string) string
	LeafURL   func(id string) string
	LeafLimit int    // 0 = workTreeLeafLimit
	Lang      string // Sprache der festen Texte („Ohne Anlage“, SelHint)
}

// workTreeKept: Typen, die im Modus „Nur Anlagen“ Knoten bleiben.
func workTreeKept(typ string) bool { return typ == "plant" || typ == "drying_chamber" }

// workTreePlant: Modus „Nur Anlagen“. Je Knoten der Knoten, an dem seine Vorgänge
// hängen: Anlagen (und Trockenkammern) sich selbst, Geräte, Linien und Gebäude der
// nächsten Anlage darüber; ohne Anlage darüber bleibt der Knoten selbst (oberste Ebene).
func workTreePlant(flat []InfraNodeView) (anchor map[string]string) {
	pos := make(map[string]int, len(flat))
	for i := range flat {
		pos[flat[i].ID] = i
	}
	anchor = make(map[string]string, len(flat))
	for _, n := range flat {
		if workTreeKept(n.Type) {
			anchor[n.ID] = n.ID
			continue
		}
		anchor[n.ID] = n.ID
		seen := map[string]bool{n.ID: true}
		for p, guard := n.ParentID, 0; p != "" && guard < 64 && !seen[p]; guard++ {
			i, ok := pos[p]
			if !ok {
				break
			}
			if workTreeKept(flat[i].Type) {
				anchor[n.ID] = p
				break
			}
			seen[p] = true
			p = flat[i].ParentID
		}
	}
	return anchor
}

// buildWorkTree: der Baum aus den Karten. Gezeigt werden nur Knoten mit Vorgängen
// im Teilbaum und ihre Vorfahren, dazu die Anlage des gewählten Vorgangs; eine
// Anlage aus ?infra= ohne sichtbare Vorgänge kommt nie dazu (sonst stünde ein
// fremder Anlagenpfad im Baum). Reihenfolge wie der Anlagenbaum, Blätter je Knoten
// nach sortByPriority, Vorgänge ohne (bekannte) Anlage zuletzt unter „Ohne Anlage“.
func buildWorkTree(in workTreeInput) workTreeView {
	v := workTreeView{Mode: workTreeModeFull, Infra: in.Infra, Selected: in.Sel.ID, Total: len(in.Cards)}
	if in.Mode == workTreeModePlant {
		v.Mode = workTreeModePlant
	}
	limit := in.LeafLimit
	if limit <= 0 {
		limit = workTreeLeafLimit
	}
	linkFor := func(f func(string) string, id string) string {
		if f == nil {
			return ""
		}
		return f(id)
	}

	flat := infraFlat(in.Nodes)
	pos := make(map[string]int, len(flat))
	for i := range flat {
		pos[flat[i].ID] = i
	}
	anchor := make(map[string]string, len(flat))
	if v.Mode == workTreeModePlant {
		anchor = workTreePlant(flat)
	} else {
		for _, n := range flat {
			anchor[n.ID] = n.ID
		}
	}
	// Eltern im Baum: im Modus „Nur Anlagen“ die nächste Anlage darüber. Ein
	// Elternknoten muss in der Liste vorher stehen – so bricht ein Zyklus ab.
	parent := make(map[string]string, len(flat))
	for i, n := range flat {
		if anchor[n.ID] != n.ID {
			continue // kein eigener Knoten (Modus „Nur Anlagen“)
		}
		p := n.ParentID
		if p == "" {
			continue
		}
		if v.Mode == workTreeModePlant {
			a, ok := anchor[p]
			if !ok || !workTreeKept(flat[pos[a]].Type) {
				continue
			}
			p = a
		}
		if j, ok := pos[p]; ok && j < i {
			parent[n.ID] = p
		}
	}

	// Blätter je Knoten; unbekannte oder leere Anlage → „Ohne Anlage“.
	leaves := make(map[string][]workCard, len(flat))
	var without []workCard
	selFound := false
	for _, c := range in.Cards {
		if in.Sel.ID != "" && c.ID == in.Sel.ID {
			selFound = true
		}
		a, ok := anchor[c.InfraID]
		if c.InfraID == "" || !ok {
			without = append(without, c)
			continue
		}
		leaves[a] = append(leaves[a], c)
	}
	// Ohne Blatt (abgeschlossen bzw. nicht in der gewählten Ansicht) wird der Knoten
	// seiner Anlage markiert und bleibt sichtbar – er ist ja schon offen gezeigt.
	selAnchor, markSel := "", in.Sel.ID != "" && !selFound
	if in.Sel.ID != "" && in.Sel.InfraID != "" {
		selAnchor = anchor[in.Sel.InfraID]
	}
	infraAnchor := ""
	if in.Infra != "" {
		infraAnchor = anchor[in.Infra]
	}

	// Summen von hinten: Kinder stehen hinter ihren Eltern.
	kids := make(map[string][]string, len(flat))
	for _, n := range flat {
		if p, ok := parent[n.ID]; ok {
			kids[p] = append(kids[p], n.ID)
		}
	}
	sum := make(map[string]int, len(flat))
	for i := len(flat) - 1; i >= 0; i-- {
		id := flat[i].ID
		if anchor[id] != id {
			continue
		}
		s := len(leaves[id])
		for _, c := range kids[id] {
			s += sum[c]
		}
		sum[id] = s
	}
	keep := make(map[string]bool, len(flat))
	for _, n := range flat {
		if anchor[n.ID] != n.ID || (sum[n.ID] == 0 && n.ID != selAnchor) {
			continue
		}
		keep[n.ID] = true
		for p, guard := parent[n.ID], 0; p != "" && guard < 64; guard++ {
			keep[p] = true
			p = parent[p]
		}
	}

	mkLeaves := func(cards []workCard) ([]workTreeLeaf, int) {
		cards = sortByPriority(cards)
		shown := cards
		if len(shown) > limit {
			shown = cards[:limit:limit]
			for _, c := range cards[limit:] {
				if in.Sel.ID != "" && c.ID == in.Sel.ID {
					shown = append(shown, c) // der gewählte Vorgang bleibt sichtbar
				}
			}
		}
		out := make([]workTreeLeaf, 0, len(shown))
		for _, c := range shown {
			out = append(out, workTreeLeaf{ID: c.ID, Title: c.Title, URL: linkFor(in.LeafURL, c.ID), Dot: c.PriorityDot,
				PrioLabel: c.PriorityLabel, StatusLabel: c.StatusLabel, StatusClass: c.StatusClass,
				Overdue: c.Overdue, Active: in.Sel.ID != "" && c.ID == in.Sel.ID})
		}
		return out, len(cards) - len(shown)
	}

	var build func(id string) workTreeNode
	build = func(id string) workTreeNode {
		n := flat[pos[id]]
		node := workTreeNode{ID: n.ID, Name: n.Name, Path: n.Path, Icon: n.TypeIcon, URL: linkFor(in.NodeURL, n.ID),
			Count: sum[n.ID], Active: n.ID == infraAnchor || (markSel && n.ID == selAnchor)}
		if v.Mode == workTreeModePlant {
			node.Sub = n.Path
		}
		for _, c := range kids[id] {
			if keep[c] {
				node.Children = append(node.Children, build(c))
			}
		}
		node.Leaves, node.More = mkLeaves(leaves[id])
		if node.More > 0 {
			node.MoreURL = node.URL
		}
		return node
	}
	for _, n := range flat {
		if !keep[n.ID] {
			continue
		}
		if _, hasParent := parent[n.ID]; hasParent {
			continue
		}
		v.Nodes = append(v.Nodes, build(n.ID))
	}
	v.Nodes = compressWorkChains(v.Nodes)
	finishWorkNodes(v.Nodes, 1)
	if len(without) > 0 {
		no := workTreeNode{ID: workTreeNoInfraID, Name: tr(in.Lang, "Ohne Anlage"), Icon: "ti-building-off", Count: len(without), Level: 1}
		no.Path = no.Name
		no.Leaves, no.More = mkLeaves(without)
		no.Open = true
		v.NoInfra = &no
	}
	if markSel {
		if in.Sel.Open {
			v.SelHint = tr(in.Lang, "Nicht in der gewählten Ansicht")
		} else {
			v.SelHint = tr(in.Lang, "Abgeschlossener Vorgang – nicht in der Liste der offenen")
		}
	}
	return v
}

// compressWorkChains: Knoten ohne eigene Blätter mit genau einem Kind werden mit
// dem Kind zusammengezogen („Halle 1 › Linie 2“, Entwurf 3.2) – in beiden Modi.
// Der zusammengezogene Knoten ist das Kind (Kennung, Adresse, Anzahl); er bleibt
// markiert, wenn einer der beiden markiert war.
func compressWorkChains(nodes []workTreeNode) []workTreeNode {
	for i := range nodes {
		n := nodes[i]
		for len(n.Leaves) == 0 && n.More == 0 && len(n.Children) == 1 {
			c := n.Children[0]
			c.Name = n.Name + " › " + c.Name
			c.Active = c.Active || n.Active
			n = c
		}
		n.Children = compressWorkChains(n.Children)
		nodes[i] = n
	}
	return nodes
}

// finishWorkNodes: Ebene (1 = oben) und „aufgeklappt“ als Vorgabe – der Browser
// merkt sich die zugeklappten (pdh-tree.js), neue Knoten kommen offen dazu.
func finishWorkNodes(nodes []workTreeNode, level int) {
	for i := range nodes {
		nodes[i].Level = level
		nodes[i].Open = len(nodes[i].Children) > 0 || len(nodes[i].Leaves) > 0 || nodes[i].More > 0
		finishWorkNodes(nodes[i].Children, level+1)
	}
}
