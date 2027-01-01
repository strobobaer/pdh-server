package web

import (
	"regexp"
	"strings"
)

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
	Name        string // für die Rückfrage vor dem Löschen
	Open        bool   // offen (nicht abgeschlossen)
	Archived    bool   // archiviert: nur lesen (archive_guard.go); sonst fragt workRecActs nach
}

// workAct: eine Funktion im Menüband – OK = erlaubt, sonst Why = Grund, warum nicht.
type workAct struct {
	OK       bool
	Why, Arg string
}

// workRecActs: was die Person am gewählten Vorgang darf (work_frame.go rechnet es).
type workRecActs struct {
	Ref, Name                                                             string // Bezug, z. B. fault:<id>; Name für Rückfragen
	Complete, Finish, Assign, Status, Time, Material, Print, Delete, Edit workAct
	Wait                                                                  workAct // „Warten“ bzw. „Weiter warten“ (wait.go)
	// Pause: „Unterbrechen“ an offenen Wartungen mit Checkliste (pdh-pause.js); sonst leer (die Taste fehlt)
	Pause workAct
	// Attach: Büroklammer „Dokument/Bild hinzufügen“ (0.82.325; Arg = Anhangsbezug art:id). Recht wie die Anhangsroute
	// (apiAttachmentWrite): Vorgänge – wer sie sieht, Rüstzeiten – Bearbeiten-Recht der Rüstzeit.
	Attach workAct
	// Reopen: „Aus dem Archiv zurückholen“ – nur an archivierten Vorgängen mit Recht
	// (Arg = Adresse des Fensters, record_reopen.go); sonst leer (die Taste fehlt).
	Reopen workAct
	// OpenAgain: „Wieder öffnen“ an erledigten, nicht archivierten Störungen und Aufgaben
	// (Arg = Adresse, record_open_again.go); sonst leer (die Taste fehlt).
	OpenAgain workAct
	// PrintForm: Arbeitsschein als PDF (forms_scheine.go) – die Taste ist im neuen Rahmen immer da, ohne
	// „Formulare drucken“ am Vorgang ist sie grau (OK false, Why = Grund). Bei Rüstzeiten leer.
	PrintForm workAct
	// Planned: „geplant in produktionsfreier Zeit“ setzen oder entfernen (record_planned.go)
	Planned             workAct
	PlannedOn           bool
	PlannedURL          string
	DoneLabel, DoneIcon string
}

// workTab: ein Reiter der Detailseite (Gruppe „Vorgang“ im Menüband).
type workTab struct{ Key, Label, Icon string }

// workTreeLeaf, workTreeNode, workTreeView: die alten Namen des Baums der Vorgänge –
// seit Paket 2 (Material) die neutralen Typen aus tree_frame.go.
type (
	workTreeLeaf = treeLeaf
	workTreeNode = treeNode
	workTreeView = treeView
)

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
		{"msgs", "Meldungen", "ti-message"}, {"parts", "Ersatzteile", "ti-package"}, {"time", "Zeit", "ti-clock"},
		{"copilot", "Copilot", "ti-brain"}, {"fields", "Feldsätze", "ti-forms"}, {"docs", "Dokumente", "ti-paperclip"},
		{"links", "Verknüpfungen", "ti-link"}, {"history", "Historie", "ti-history"}},
	"ticket": {{"overview", "Übersicht", "ti-layout-dashboard"}, {"edit", "Bearbeiten", "ti-edit"},
		{"msgs", "Meldungen", "ti-message"}, {"parts", "Ersatzteile", "ti-package"}, {"time", "Zeit", "ti-clock"},
		{"fields", "Feldsätze", "ti-forms"}, {"docs", "Dokumente", "ti-paperclip"}, {"links", "Verknüpfungen", "ti-link"},
		{"history", "Historie", "ti-history"}},
	"task": {{"overview", "Übersicht", "ti-layout-dashboard"}, {"edit", "Bearbeiten", "ti-edit"},
		{"msgs", "Meldungen", "ti-message"}, {"parts", "Ersatzteile", "ti-package"}, {"time", "Zeit", "ti-clock"}, {"fields", "Feldsätze", "ti-forms"},
		{"docs", "Dokumente", "ti-paperclip"}, {"links", "Verknüpfungen", "ti-link"}, {"history", "Historie", "ti-history"}},
	"maintenance": {{"overview", "Übersicht", "ti-layout-dashboard"}, {"msgs", "Meldungen", "ti-message"}, {"parts", "Ersatzteile", "ti-package"}, {"time", "Zeit", "ti-clock"}, {"fields", "Feldsätze", "ti-forms"},
		{"docs", "Dokumente", "ti-paperclip"}, {"links", "Verknüpfungen", "ti-link"}, {"history", "Historie", "ti-history"}},
	"setup": {{"overview", "Übersicht", "ti-layout-dashboard"}, {"edit", "Bearbeiten", "ti-edit"}, {"msgs", "Meldungen", "ti-message"},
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
	Kind      string // Modul der Art (workKind.Module) – bestimmt das Symbol vor dem Titel
}

// workTreeKept: Typen, die im Modus „Nur Anlagen“ Knoten bleiben. Betriebsmittel
// (Fahrzeuge, Druckgeräte, Gebäudeteile …) zählen wie Anlagen, Schläuche hängen an
// der Maschine darüber.
func workTreeKept(typ string) bool {
	switch typ {
	case "plant", "drying_chamber", "vehicle", "trailer", "pressure_device", "hydraulic_unit", "building_part", "building_system":
		return true
	}
	return false
}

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
	cards := make(map[string][]workCard, len(flat))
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
		cards[a] = append(cards[a], c)
	}
	for _, c := range in.Cards {
		if c.Recent {
			v.Total--
		}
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

	mkLeaves := func(cs []workCard) []treeLeaf {
		cs = sortByPriority(cs)
		out := make([]treeLeaf, 0, len(cs))
		for _, c := range cs {
			sym := singleKindSymbol(in.Lang, in.Kind, c.Priority)
			title, line2 := c.Title, workLeafLine2(in.Lang, c)
			if m := setupNumberRe.FindStringSubmatch(c.Title); m != nil {
				title, line2 = m[2], m[1]+" · "+line2
			}
			out = append(out, treeLeaf{ID: c.ID, Title: title, URL: linkFor(in.LeafURL, c.ID),
				Icon: sym.Icon, IconTone: sym.Tone, IconLabel: sym.Label, Note: line2,
				StatusLabel: c.StatusLabel, StatusTone: statusTone(c.Status), Overdue: c.Overdue,
				Done: c.Done, NoCount: c.Recent})
		}
		return out
	}
	// Flache Knotenliste für den Kern: nur eigene Knoten, Eltern schon umgehängt.
	nodes := make([]treeFlat, 0, len(flat))
	for _, n := range flat {
		if anchor[n.ID] != n.ID {
			continue // kein eigener Knoten (Modus „Nur Anlagen“)
		}
		f := treeFlat{ID: n.ID, ParentID: parent[n.ID], Name: n.Name, Path: n.Path, Icon: n.TypeIcon, Tier: nodeTier("infra", n.Type),
			Locked: n.Locked, Construction: n.Construction}
		if v.Mode == workTreeModePlant {
			f.Sub = n.Path
		}
		nodes = append(nodes, f)
	}
	leaves := make(map[string][]treeLeaf, len(cards))
	for a, cs := range cards {
		leaves[a] = mkLeaves(cs)
	}
	keep, mark := map[string]bool{}, map[string]bool{}
	for a, cs := range cards { // auch eine Anlage, an der nur gerade Gelöstes hängt
		for _, c := range cs {
			if c.Recent {
				keep[a] = true
			}
		}
	}
	if selAnchor != "" {
		keep[selAnchor] = true
		if markSel {
			mark[selAnchor] = true
		}
	}
	if infraAnchor != "" {
		mark[infraAnchor] = true
	}
	v.Nodes, v.NoInfra, _ = assembleTree(treeAssembleInput{Nodes: nodes, Leaves: leaves, None: mkLeaves(without),
		NoneID: workTreeNoInfraID, NoneName: tr(in.Lang, "Ohne Anlage"), NoneIcon: "ti-building-off",
		Keep: keep, Mark: mark, SelLeaf: in.Sel.ID, Compress: true, LeafLimit: limit, NodeURL: in.NodeURL})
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
// zeigt beim Einstieg alles zu und merkt sich die geöffneten (pdh-tree.js).
func finishWorkNodes(nodes []workTreeNode, level int) {
	for i := range nodes {
		nodes[i].Level = level
		nodes[i].Open = len(nodes[i].Children) > 0 || len(nodes[i].Leaves) > 0 || nodes[i].More > 0
		finishWorkNodes(nodes[i].Children, level+1)
	}
}

// setupNumberRe: Titel einer Rüstzeit „RZ-0012 · Werkzeugwechsel“ – Nummer und Name getrennt.
var setupNumberRe = regexp.MustCompile(`^((?:RZ|ST|TK|AU|WA|PR)-\d+) · (.+)$`)

// workLeafLine2: zweite Zeile eines Vorgangs im Baum (F8): „Zuständig“ bzw. „Ohne Zuweisung“,
// dann „fällig 12.12.“, „überfällig seit 03.12.“ (auch ohne Farbe lesbar) oder, ohne Fälligkeit,
// wie lange der Vorgang schon besteht. Die Nummer einer Rüstzeit setzt mkLeaves davor.
func workLeafLine2(lang string, c workCard) string {
	who := c.Who
	if c.Unassigned || who == "" {
		who = tr(lang, "Ohne Zuweisung")
	}
	parts := []string{who}
	switch {
	case c.Done: // Abgeschlossenes: kein „fällig …“
		if c.CreatedAgo != "" {
			parts = append(parts, c.CreatedAgo)
		}
	case c.Overdue && c.Due != "" && (c.WaitDue || c.WaitText != ""): // unterbrochene Wartung, deren Termin zählt
		text := c.WaitText
		if text == "" {
			text = tr(lang, "Wiedervorlage fällig")
		}
		parts = append(parts, tr(lang, "überfällig seit %s", dayMonth(c.Due)), text)
	case c.WaitDue:
		parts = append(parts, tr(lang, "Wiedervorlage fällig"))
	case c.WaitText != "":
		parts = append(parts, c.WaitText)
	case c.Due != "" && c.Overdue:
		parts = append(parts, tr(lang, "überfällig seit %s", dayMonth(c.Due)))
	case c.Due != "":
		parts = append(parts, tr(lang, "fällig %s", dayMonth(c.Due)))
	case c.CreatedAgo != "":
		parts = append(parts, c.CreatedAgo)
	}
	return strings.Join(parts, " · ")
}

// dayMonth: „12.12.2026“ → „12.12.“ (andere Schreibweisen bleiben ganz).
func dayMonth(d string) string {
	if len(d) == 10 && d[2] == '.' && d[5] == '.' {
		return d[:6]
	}
	return d
}
