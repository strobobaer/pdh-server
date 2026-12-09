package web

// Menüband der Seite „Infrastruktur“ im neuen Rahmen (Entwurf Standardtasten 4.1, 0.82.145):
// erstmals ein eigenes Band. Das Plus legt einen Eintrag in der Mitte an – ist im Baum ein Knoten
// markiert (pdh-std.js), darunter. Kopieren, Ausschneiden, Einfügen, Sammelanlegen und Vormerken
// wirken auf diesen Knoten; verschoben wird über dieselbe Route wie beim Ziehen (tree_move.go),
// kopiert über das vorhandene Kopieren-Formular. Alle Wege prüft der Server je Datensatz
// (hasPermRec) – das Band zeigt nur, was die Person überhaupt darf.

// infraRightWhy: Grund der grauen Tasten ohne Recht.
func infraRightWhy(b *BaseData) string {
	return tr(b.Lang, "Dafür fehlt das Recht „Infrastruktur anlegen, bearbeiten & deaktivieren“.")
}

func infraStd(b *BaseData) *stdEdit {
	s := defaultStd(b, tplBaum)
	s.Kind = "infrastructure"
	pick := tr(b.Lang, "Erst einen Eintrag im Baum markieren.")
	if !b.CanEditInfra {
		why := infraRightWhy(b)
		for _, k := range []stdKey{stdNew, stdSave, stdPaste, stdBulk, stdCancel, stdCut, stdMark} {
			s.Item[k] = stdItem{Why: why}
		}
		// Kopieren merkt nur den Eintrag – Einfügen verlangt das Recht am Ziel
		s.Item[stdCopy] = stdItem{Idle: pick, Clip: "infrastructure"}
		return s
	}
	// Rechte am markierten Knoten bzw. am Ziel liefert der Server je Zeile (data-std-can, infraStdRights);
	// ganz oben (nichts markiert) gilt s.Into. Ohne Recht bleibt die Taste grau mit diesem Grund.
	here := tr(b.Lang, "Dafür fehlt das Recht an diesem Eintrag.")
	target := tr(b.Lang, "Dafür fehlt das Recht am Ziel.")
	s.Into = b.infraInto
	s.Item[stdNew] = stdItem{Label: tr(b.Lang, "Neuer Eintrag"), Arg: "call:new", NoRight: target, Tip: tr(b.Lang, "Neuen Eintrag anlegen – ist im Baum ein Eintrag markiert, darunter")}
	s.Item[stdSave] = stdItem{Idle: tr(b.Lang, "Keine Änderung zu speichern.")}
	s.Item[stdCancel] = stdItem{Idle: tr(b.Lang, "Keine Änderung zu verwerfen.")}
	s.Item[stdCopy] = stdItem{Idle: pick, Clip: "infrastructure"}
	s.Item[stdPaste] = stdItem{Idle: tr(b.Lang, "Erst einen Eintrag kopieren oder ausschneiden."), Clip: "infrastructure", NoRight: target}
	s.Item[stdBulk] = stdItem{Arg: "call:bulk", NoRight: target, Tip: tr(b.Lang, "Mehrere Einträge auf einmal anlegen – unter dem markierten Eintrag, sonst ganz oben")}
	s.Item[stdCut] = stdItem{Idle: pick, Clip: "infrastructure", NoRight: here}
	s.Item[stdMark] = stdItem{Idle: pick, Arg: "infrastructure", NoRight: here}
	return s
}

func infraPageActs(b *BaseData) pageActs {
	if b.reqPath != "" && b.reqPath != "/infrastructure" { // Anlagenseite selbst: noch ohne Standardtasten
		return pageActs{}
	}
	return pageActs{Std: infraStd(b)}
}
