package web

// Menüband der Zeichenflächen des Designers (0.82.365). Der Baum bleibt links stehen, das Gestaltungswerkzeug sitzt in der Mitte, und
// alle Knopfleisten (Menüs Datei/Bearbeiten/Einfügen/Ansicht, Variable einfügen, Mit KI vorschlagen, Schrift, Vorschau, Freitext/Linie/
// Kasten/Barcode, Rückgängig … Ganzes Etikett) liegen im Menüband der Seite. Die Knöpfe sind dieselben wie bisher: pdh-designer-insert.js
// hängt die vom Designer gebauten Leisten beim Laden in die „Einhängeplätze“ (ribbonGroup.Slot) des Bands um; Funktionen und Ereignisse
// bleiben unverändert. Im klassischen Rahmen (ohne Menüband) fehlen die Plätze, die Leisten bleiben im Inhalt.

import "pdh/internal/modules/document"

// designEditKind beschreibt, welche Gruppen eine Zeichenfläche im Menüband bekommt.
type designEditKind struct {
	Tools      bool   // Werkzeugleiste (Freitext, Linie, … Ganzes Etikett; Etikett, Formular, Folie)
	ToolsFirst bool   // Werkzeuge gleich nach „Datei“ (Ausfüllformular: ohne sie geht dort nichts, sie sollen auch bei 1366 px zu sehen sein)
	Print      string // Adresse „Etiketten drucken“ (nur Etikett), sonst leer
}

// designEditKindFor: Gruppen je Dokumentart. Protokoll, Schein, Plan und Mail haben keine eigene Werkzeugleiste.
func designEditKindFor(kind document.Kind, print string) designEditKind {
	return designEditKind{Print: print, ToolsFirst: document.IsFill(kind), Tools: kind == document.KindSlide || document.IsLabel(kind) || document.IsFill(kind)}
}

// designEditActs: Menüband der Zeichenfläche. Speichern und „Alter Editor“ sind echte Tasten; der Rest hängt sich in die Plätze.
func designEditActs(b *BaseData, k designEditKind, row designDocRow) pageActs {
	l := func(s string) string { return tr(b.Lang, s) }
	acts := pageActs{Std: defaultStd(b, tplDetail)}
	acts.Std.Item[stdNew] = stdItem{Why: l("Neue Dokumente legst du im Arbeitsplatz an.")}
	acts.Std.Item[stdSave] = stdItem{Why: l("Gespeichert wird mit der Taste „Speichern“ in der Gruppe „Datei“.")}
	// zurück zur Übersicht des Dokuments; ungespeicherte Eingaben meldet der Designer selbst (beforeunload)
	acts.Std.Item[stdCancel] = stdItem{Href: designLink("", row.ID)}

	save := ribbonItem{Key: "design-save", Label: l("Speichern"), Icon: "ti-device-floppy", Action: "design-cmd", Arg: "save", Primary: true, Disabled: true,
		Tip: l("Speichert das Dokument (frei, sobald etwas geändert ist)")}
	if !row.CanEdit {
		save = ribbonItem{Key: "design-save", Label: l("Speichern"), Icon: "ti-device-floppy", Primary: true, Why: permWhy(b.Lang, l("Gestalten"), false, nil)}
	}
	file := []ribbonItem{save}
	if f := row.Flow; f != nil && f.State == document.StateDraft { // nur Arten mit Prüfung (designFlowFor)
		submit := ribbonItem{Key: "design-submit", Label: l("Zur Prüfung"), Icon: "ti-send", Action: "design-cmd", Arg: "submit",
			Tip: l("Reicht den gespeicherten Entwurf zur Prüfung ein")}
		if !f.CanSubmit {
			submit = ribbonItem{Key: "design-submit", Label: l("Zur Prüfung"), Icon: "ti-send", Why: f.Why}
		}
		release := ribbonItem{Key: "design-release", Label: l("Freigeben"), Icon: "ti-check", Action: "design-cmd", Arg: "release",
			Tip: l("Reicht den gespeicherten Entwurf ein und gibt ihn gleich frei")}
		if !f.CanDirect {
			release = ribbonItem{Key: "design-release", Label: l("Freigeben"), Icon: "ti-check", Why: f.WhyDirect}
		}
		file = append(file, submit, release)
	}
	if k.Print != "" {
		file = append(file, ribbonItem{Key: "design-print", Label: l("Etiketten drucken"), Icon: "ti-printer", Href: k.Print, Blank: true})
	}
	if row.Old != "" {
		file = append(file, ribbonItem{Key: "design-old", Label: l("Alter Editor"), Icon: "ti-table", Href: row.Old, Tip: l("Dieses Dokument im bisherigen Editor öffnen")})
	}
	file = append(file, ribbonItem{Key: "design-home", Label: l("Arbeitsplatz"), Icon: "ti-palette", Href: "/design", Tip: l("Zurück zur Übersicht der Dokumentarten")})
	acts.Band = []ribbonGroup{{Label: l("Datei"), Items: file}}
	if k.ToolsFirst {
		acts.Band = append(acts.Band, ribbonGroup{Label: l("Werkzeuge"), Slot: "tools"})
	}
	acts.Band = append(acts.Band,
		ribbonGroup{Label: l("Menüs"), Slot: "menus"},
		ribbonGroup{Label: l("Einfügen und Schrift"), Slot: "insert"})
	if k.Tools && !k.ToolsFirst {
		acts.Band = append(acts.Band, ribbonGroup{Label: l("Werkzeuge"), Slot: "tools"})
	}
	acts.Start = []ribbonItem{save}
	return acts
}
