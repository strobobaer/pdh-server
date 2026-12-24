package web

// Baum und Detail – gemeinsamer Baum (Paket 2 Material, Plan
// docs/superpowers/plans/2026-12-02-baum-detail-paket2-material.md, Architektur 1):
// Der Baum links im neuen Rahmen ist nicht mehr an die Vorgänge gebunden. Hier liegen
// die neutralen Typen und der Kern assembleTree; die Anbieter bauen nur die flache
// Knotenliste und die Blätter:
//   - Vorgänge (Störungen, Tickets, Aufgaben, Wartung, Rüstzeiten): buildWorkTree, work_tree.go
//   - Lager (Ersatzteile, Lagerorte, Lagerbewegungen): stock_tree.go
// Alles ohne Datenbankzugriff, damit es sich ohne DB prüfen lässt. Die Vorlage ist
// widgets/work_tree.gohtml (Klassen wt-*), der Rahmen holt den Baum über
// BaseData.SideTree().

// treeLeaf: ein Blatt im Baum (Vorgang bzw. Ersatzteil).
type treeLeaf struct {
	ID, Title, URL string
	Icon           string // Symbol vor dem Titel, z. B. "ti-mail" ("" = kein Symbol)
	IconTone       string // "", "err", "warn", "muted", "ok", "accent"
	IconLabel      string // unsichtbarer Text für Bildschirmleser, z. B. „Priorität: Hoch“
	// Note: zweite Zeile vorn: Nummer, Zuständig, Fälligkeit ("" = keine).
	Note string
	// Qty: zweite Zeile, Menge z. B. „3 Stk“; QtyLow: in Fehlerfarbe.
	Qty                     string
	QtyLow                  bool
	StatusLabel, StatusTone string
	Overdue, Active         bool
	// Done: abgeschlossen (grün, Klasse is-done); NoCount: steht im Baum, zählt aber
	// an keinem Knoten mit (gerade gelöste Vorgänge in der offenen Ansicht).
	Done, NoCount bool
	// Direct: der Klick öffnet immer die Seite des Datensatzes, auch wenn er als Zeile in der
	// Liste steht (sonst klappt pdh-tree.js die Zeile auf).
	Direct bool
	// Alt: zweiter, kleiner Verweis rechts am Blatt (z. B. „Alter Editor“ im Design-Baum); AltTitle = Tooltip und Name.
	Alt, AltTitle string
}

// treeNode: ein Knoten des Baums. Level 1 = oberste Ebene (aria-level),
// Count = verschiedene sichtbare Blätter im Teilbaum (auch über der Blattgrenze).
type treeNode struct {
	ID, Name, Sub, Path, Icon, URL string
	Tier                           int // Ebene für die Schriftstärke (nodeTier): 1 fett, 2 halbfett, 0 normal
	// ParentID: echter Elternknoten ("" = oberste Ebene); nur mit Movable gesetzt
	// (Markup zum Ziehen, pdh-tree-drag.js).
	ParentID              string
	Level, Count          int
	Open, Active, Movable bool
	Children              []treeNode
	Leaves                []treeLeaf
	More                  int    // Blätter über der Grenze
	MoreURL               string // Liste des Knotens
	// Projektmodus: Locked = Anlage im Bau, für die Person gesperrt (kein Verweis, keine Zahl,
	// keine Blätter, nicht aufklappbar, nicht zu ziehen); Construction = im Bau (Schild).
	Locked, Construction bool
	NoCount              bool // Zahl am Knoten nicht zeigen
}

// treeParam: ein verstecktes Feld des Suchformulars im Baumkopf.
type treeParam struct{ Name, Value string }

// treeView: der Baum links. Kind bis Summary und Chips setzt die Anbindung der Seite
// (attachWorkTree bzw. attachStockTree), Nodes, NoInfra und Total der Aufbau.
type treeView struct {
	Kind, Base, Plural, Mode, View, Chip, Q, Infra, Selected string
	ListURL, BackURL, Summary                                string
	// SelHint: der gewählte Eintrag hat kein Blatt (abgeschlossen bzw. nicht in der
	// gewählten Ansicht); leer = Blatt da oder nichts gewählt.
	SelHint string
	Chips   []workChip
	Nodes   []treeNode
	NoInfra *treeNode // „Ohne Anlage“ bzw. „Ohne Lagerort“, am Ende; nil = keiner
	Total   int

	// Nur genutzt, wenn gesetzt (sonst wie bei den Vorgängen):
	Hidden    []treeParam // versteckte Felder der Suche; leer = tab=items, chip, infra
	RootLabel string      // Wurzel; leer = „Alle Anlagen“
	RootIcon  string      // Symbol der Wurzel; leer = ti-sitemap
	TreeLabel string      // aria-label des Baums; leer = „Vorgänge“
	// FilterNodes: der Filter im Kopf sucht in Knotennamen statt in Blättern.
	FilterNodes bool
	// Multi: ein Blatt kann an mehreren Knoten stehen (Teil an mehreren Orten).
	Multi bool
	// MoveURL: Knoten per Ziehen umhängen (data-tree-move, pdh-tree-drag.js); "" = aus.
	MoveURL string
	// TopDrop: Ziel „ganz oben“ beim Ziehen.
	TopDrop bool
	// NoCounts: keine Zahlen an der Wurzel (die Knoten tragen NoCount, assembleTree setzt es).
	NoCounts bool
	// FilterLocal: der Filter im Kopf sucht nur im Baum (Enter schickt nichts ab).
	FilterLocal bool
}

// Expandable: gibt es einen Knoten mit Kindern, Blättern oder „weitere N“? Nur dann zeigt der
// Kopf „Alle aufklappen“ und „Alle zuklappen“ (widgets/work_tree.gohtml).
func (v treeView) Expandable() bool {
	var any func(ns []treeNode) bool
	any = func(ns []treeNode) bool {
		for _, n := range ns {
			if n.Open || any(n.Children) {
				return true
			}
		}
		return false
	}
	return any(v.Nodes) || (v.NoInfra != nil && v.NoInfra.Open)
}

// treeFlat: ein Knoten der flachen Eingabe von assembleTree (Locked und Construction wie treeNode).
type treeFlat struct {
	ID, ParentID, Name, Path, Sub, Icon string
	Tier                                int // Ebene für die Schriftstärke (nodeTier)
	Locked, Construction                bool
}

// treeAssembleInput: Eingaben des Kerns.
//   - Nodes in Baumreihenfolge, ParentID schon umgehängt (z. B. Modus „Nur Anlagen“);
//     ein Elternknoten muss vorher stehen, sonst ist der Knoten oberste Ebene.
//   - Leaves je Knoten, schon sortiert; None = Blätter ohne Knoten.
//   - Keep: Knoten, die auch ohne Blätter bleiben (samt Vorfahren); KeepEmpty: alle.
//   - Mark: markierte Knoten (Active); SelLeaf: gewähltes Blatt (Active, bleibt über
//     der Grenze sichtbar).
//   - Compress: Ketten ohne Blätter zusammenziehen (compressWorkChains).
//   - HideLeaves: Blätter zählen, aber nicht ausgeben.
//   - Movable: Knoten tragen ParentID und Movable (Ziehen, nur ohne Compress sinnvoll).
//   - LeafLimit: höchstens so viele Blätter je Knoten (0 = workTreeLeafLimit).
type treeAssembleInput struct {
	Nodes                           []treeFlat
	Leaves                          map[string][]treeLeaf
	None                            []treeLeaf
	NoneID, NoneName, NoneIcon      string
	Keep, Mark                      map[string]bool
	SelLeaf                         string
	KeepEmpty, Compress, HideLeaves bool
	Movable                         bool
	LeafLimit                       int
	NoCounts                        bool // setzt NoCount an allen Knoten
	NodeURL                         func(id string) string
}

// assembleTree: der Kern des Baums. Zählt je Knoten die verschiedenen Blatt-Kennungen
// im Teilbaum (ein Teil an zwei Fächern desselben Regals zählt im Regal einmal),
// behält Knoten mit Blättern, aus Keep (bzw. alle mit KeepEmpty) und ihre Vorfahren,
// verschachtelt, kürzt die Blätter je Knoten und hängt „ohne …“ an. total =
// verschiedene Kennungen über alles, None eingeschlossen.
func assembleTree(in treeAssembleInput) (nodes []treeNode, none *treeNode, total int) {
	limit := in.LeafLimit
	if limit <= 0 {
		limit = workTreeLeafLimit
	}
	flat := in.Nodes
	pos := make(map[string]int, len(flat))
	for i := range flat {
		if _, dup := pos[flat[i].ID]; !dup {
			pos[flat[i].ID] = i
		}
	}
	// Eltern: nur ein vorher stehender Knoten – so bricht ein Zyklus ab.
	parent := make(map[string]string, len(flat))
	kids := make(map[string][]string, len(flat))
	for i, n := range flat {
		if pos[n.ID] != i || n.ParentID == "" {
			continue
		}
		if j, ok := pos[n.ParentID]; ok && j < i {
			parent[n.ID] = n.ParentID
			kids[n.ParentID] = append(kids[n.ParentID], n.ID)
		}
	}

	// Gesamtzahl verschiedener Kennungen; sind alle eindeutig, reicht einfaches Zählen.
	all := make(map[string]struct{})
	leafSum := 0
	for _, ls := range in.Leaves {
		for _, l := range ls {
			if l.NoCount {
				continue
			}
			all[l.ID] = struct{}{}
			leafSum++
		}
	}
	noneIDs := make(map[string]struct{}, len(in.None))
	for _, l := range in.None {
		if l.NoCount {
			continue
		}
		all[l.ID] = struct{}{}
		noneIDs[l.ID] = struct{}{}
		leafSum++
	}
	total = len(all)
	distinct := total == leafSum

	// Summen von hinten: Kinder stehen hinter ihren Eltern.
	sum := make(map[string]int, len(flat))
	if distinct {
		for i := len(flat) - 1; i >= 0; i-- {
			id := flat[i].ID
			if pos[id] != i {
				continue
			}
			s := 0
			for _, l := range in.Leaves[id] {
				if !l.NoCount {
					s++
				}
			}
			for _, c := range kids[id] {
				s += sum[c]
			}
			sum[id] = s
		}
	} else {
		// Mengen je Teilbaum, die kleinere jeweils in die größere (O(n log n)).
		sets := make(map[string]map[string]struct{}, len(flat))
		for i := len(flat) - 1; i >= 0; i-- {
			id := flat[i].ID
			if pos[id] != i {
				continue
			}
			var set map[string]struct{}
			for _, c := range kids[id] {
				cs := sets[c]
				delete(sets, c)
				if len(cs) > len(set) {
					set, cs = cs, set
				}
				if set == nil {
					set = cs
					continue
				}
				for k := range cs {
					set[k] = struct{}{}
				}
			}
			if set == nil {
				set = make(map[string]struct{}, len(in.Leaves[id]))
			}
			for _, l := range in.Leaves[id] {
				if !l.NoCount {
					set[l.ID] = struct{}{}
				}
			}
			sum[id] = len(set)
			sets[id] = set
		}
	}

	keep := make(map[string]bool, len(flat))
	for i, n := range flat {
		if pos[n.ID] != i || (!in.KeepEmpty && sum[n.ID] == 0 && !in.Keep[n.ID]) {
			continue
		}
		keep[n.ID] = true
		for p, guard := parent[n.ID], 0; p != "" && guard < 64; guard++ {
			keep[p] = true
			p = parent[p]
		}
	}

	mkLeaves := func(ls []treeLeaf) ([]treeLeaf, int) {
		if in.HideLeaves {
			return nil, 0
		}
		shown := ls
		if len(shown) > limit {
			shown = ls[:limit:limit]
			for _, l := range ls[limit:] {
				if in.SelLeaf != "" && l.ID == in.SelLeaf {
					shown = append(shown, l) // das gewählte Blatt bleibt sichtbar
				}
			}
		}
		out := make([]treeLeaf, len(shown))
		copy(out, shown)
		for i := range out {
			out[i].Active = in.SelLeaf != "" && out[i].ID == in.SelLeaf
		}
		return out, len(ls) - len(shown)
	}
	nodeURL := func(id string) string {
		if in.NodeURL == nil {
			return ""
		}
		return in.NodeURL(id)
	}

	var build func(id string) treeNode
	build = func(id string) treeNode {
		n := flat[pos[id]]
		if n.Locked { // gesperrte Anlage im Bau: nur Name und Symbol
			return treeNode{ID: n.ID, Name: n.Name, Sub: n.Sub, Path: n.Path, Icon: n.Icon, Locked: true, Construction: true}
		}
		node := treeNode{ID: n.ID, Name: n.Name, Sub: n.Sub, Path: n.Path, Icon: n.Icon, URL: nodeURL(n.ID),
			Count: sum[n.ID], Active: in.Mark[n.ID], NoCount: in.NoCounts, Tier: n.Tier, Construction: n.Construction}
		if in.Movable {
			node.Movable, node.ParentID = true, parent[n.ID]
		}
		for _, c := range kids[id] {
			if keep[c] {
				node.Children = append(node.Children, build(c))
			}
		}
		node.Leaves, node.More = mkLeaves(in.Leaves[id])
		if node.More > 0 {
			node.MoreURL = node.URL
		}
		return node
	}
	for i, n := range flat {
		if pos[n.ID] != i || !keep[n.ID] {
			continue
		}
		if _, hasParent := parent[n.ID]; hasParent {
			continue
		}
		nodes = append(nodes, build(n.ID))
	}
	if in.Compress {
		nodes = compressWorkChains(nodes)
	}
	finishWorkNodes(nodes, 1)
	if len(in.None) > 0 {
		no := treeNode{ID: in.NoneID, Name: in.NoneName, Path: in.NoneName, Icon: in.NoneIcon, Count: len(noneIDs), Level: 1, NoCount: in.NoCounts}
		no.Leaves, no.More = mkLeaves(in.None)
		no.Open = len(no.Leaves) > 0 || no.More > 0
		none = &no
	}
	return nodes, none, total
}
