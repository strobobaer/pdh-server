package web

import (
	"fmt"
	"net/url"
	"strings"
)

// Standardtasten der Lagerseiten (Entwurf 4.1, 0.82.145): ersetzt die frühere Gruppe „Neu“ und
// die Tasten „Kopieren“ und „Verschieben“ der Gruppe „Lagerort“. Das Plus legt an, was die Seite
// zeigt (Ersatzteil bzw. Lagerort/Unterort); Kopieren, Ausschneiden und Einfügen merken den
// gewählten Lagerort in der Ablage des Browsers (pdh-std.js, ohne Inhalte) und gehen dann über
// das vorhandene Kopieren-Formular bzw. die Verschiebe-Route des Ziehens (tree_move.go).
// „Zum Löschen vormerken“ ruft POST /records/state/{part|storage}/{id} mit action=mark.
// Die Auswahl (Teil, Ort) kennt der Server aus der Adresse; sie steht als data-std-sel an der Gruppe.

func stockStd(b *BaseData, f *stockFrame, part, node string) *stdEdit {
	l := func(s string) string { return tr(b.Lang, s) }
	acts := f.Acts
	tpl := tplListe
	if f.Page == "storage" || f.Page == "storage-node" {
		tpl = tplBaum
	}
	if f.Page == "part" || f.Page == "storage-node" {
		tpl = tplDetail
	}
	s := defaultStd(b, tpl)
	s.Kind = "storage"
	why := func(a workAct) string { return stdWhyOf(b, a) }
	nodeURL := func(v url.Values) string { return stockURL("/storage/"+url.PathEscape(node), v) }
	onNodeList := f.Page == "storage"
	onNodeSeite := f.Page == "storage-node"
	onNodes := onNodeList || onNodeSeite

	// ── Plus ──
	switch {
	case onNodes:
		item := stdItem{Why: why(acts.NewNode), Label: l("Neuer Lagerort")}
		if node != "" { // markierter Ort: darunter anlegen
			item = stdItem{Why: why(acts.NodeAdd), Label: l("Neuer Unterort"),
				Tip:  fmt.Sprintf(l("Neuer Unterort in „%s“"), f.NodeName),
				Href: nodeURL(url.Values{"tab": {"edit"}}) + "#new-child"}
		} else if onNodeList {
			item.Arg = "show:new-root"
		} else {
			item.Href = "/storage?neu=1"
		}
		if item.Why != "" {
			item.Href, item.Arg = "", ""
		}
		s.Item[stdNew] = item
	case f.Page == "moves":
		s.Item[stdNew] = stdItem{Why: l("Bewegungen entstehen durch Buchen – Taste „Material buchen“.")}
	default: // Ersatzteile: Liste und Detailseite
		item := stdItem{Why: why(acts.NewPart), Label: l("Neues Ersatzteil")}
		if f.Page == "parts" {
			item.Arg = "show:new-part-form"
		} else {
			item.Href = "/inventory?neu=1"
		}
		if item.Why != "" {
			item.Href, item.Arg = "", ""
		}
		s.Item[stdNew] = item
	}

	// ── Speichern / Abbrechen ──
	switch f.Page {
	case "parts":
		s.Item[stdSave] = stdItem{Idle: l("Keine Änderung zu speichern.")} // offenes Formular „Neues Ersatzteil“
		s.Item[stdCancel] = stdItem{Idle: l("Keine Änderung zu verwerfen.")}
	case "storage":
		s.Item[stdSave] = stdItem{Idle: l("Keine Änderung zu speichern.")} // offene Karte (Neu, Sammelanlegen, Kopieren)
		s.Item[stdCancel] = stdItem{Idle: l("Keine Änderung zu verwerfen.")}
	case "part":
		s.Item[stdSave] = stdItem{Idle: l("Keine Änderung zu speichern.")} // Formular im Reiter „Stammdaten“ (pdh-std.js, .rec-actbar)
		s.Item[stdCancel] = stdItem{Idle: l("Keine Änderung zu verwerfen.")}
	case "storage-node":
		s.Item[stdSave] = stdItem{Idle: l("Keine Änderung zu speichern.")} // Formular im Reiter „Bearbeiten“
		s.Item[stdCancel] = stdItem{Idle: l("Keine Änderung zu verwerfen.")}
	case "moves":
		s.Item[stdSave] = stdItem{Why: l("Bewegungen werden nicht bearbeitet – nur Korrektur mit Grund.")}
		s.Item[stdCancel] = stdItem{Why: l("Bewegungen werden nicht bearbeitet – nur Korrektur mit Grund.")}
	}

	// ── Kopieren, Ausschneiden, Einfügen, Sammelanlegen, Vormerken ──
	if onNodes {
		s.Kind, s.Sel, s.SelName = "storage", node, f.NodeName
		cp := stdItem{Clip: "storage", Why: why(acts.NodeCopy)}
		cut := stdItem{Clip: "storage", Why: why(acts.NodeMove)}
		if node != "" && cp.Why == "" {
			cp.Tip = fmt.Sprintf(l("„%s“ kopieren – danach unter einem anderen Ort einfügen"), f.NodeName)
		}
		s.Item[stdCopy], s.Item[stdCut] = cp, cut
		// Einfügen nach Art der Ablage: Verschieben (NodeMove, ohne Auswahl ganz oben: Bearbeiten
		// irgendwo), Kopieren legt unter dem Ziel an (NodeAdd, ganz oben: NewNode) – getrennt, damit
		// die Taste grau bleibt, wenn nur die andere Aktion erlaubt ist; der Server prüft beim Absenden
		var into []string
		moveHere, copyHere := acts.NodeMove.OK, acts.NodeAdd.OK
		if node == "" {
			moveHere, copyHere = acts.Bulk.OK, acts.NewNode.OK
		}
		if moveHere {
			into = append(into, "cut")
		}
		if copyHere {
			into = append(into, "copy")
		}
		s.Into = "-"
		if len(into) > 0 {
			s.Into = strings.Join(into, " ")
		}
		s.Item[stdPaste] = stdItem{Idle: l("Erst einen Ort kopieren oder ausschneiden."), Clip: "storage", Arg: "url:/storage",
			NoRight: l("Dafür fehlt das Recht am Ziel.")}
		if !acts.NodeMove.OK && !acts.NodeCopy.OK && !acts.NewNode.OK { // ohne jedes Recht nichts einzufügen
			s.Item[stdPaste] = stdItem{Why: why(acts.NodeMove)}
		}
		bulk := stdItem{Why: why(acts.Bulk)}
		if bulk.Why == "" {
			bulk.Href = stockURL("/storage", url.Values{"bulk": {"1"}, "open": {node}})
			bulk.Tip = l("Mehrere Orte auf einmal anlegen – unter dem gewählten Ort")
		}
		s.Item[stdBulk] = bulk
		s.Item[stdMark] = stdItem{Why: why(acts.NodeDelete), Arg: "storage"}
		return s
	}
	// Ersatzteile (Liste, Detail) und Lagerbewegungen: Teile werden weder kopiert noch verschoben
	s.Kind, s.Sel = "part", part
	if f.Page == "moves" {
		return s // alles grau mit dem Grund der Vorlage; Plus und Speichern oben
	}
	s.Item[stdCopy] = stdItem{Why: l("Teile werden nicht kopiert – bitte neu anlegen.")}
	s.Item[stdPaste] = stdItem{Why: l("Teile werden nicht kopiert – nichts einzufügen.")}
	s.Item[stdCut] = stdItem{Why: l("Teile bucht man um – Taste „Umbuchen“.")}
	s.Item[stdBulk] = stdItem{Why: l("Sammelanlegen gibt es für Teile nicht – der Import steht unter Daten.")}
	s.Item[stdMark] = stdItem{Why: why(acts.PartState), Arg: "part"}
	if part == "" {
		s.Item[stdMark] = stdItem{Why: why(acts.PartOpen), Arg: "part"}
	}
	return s
}
