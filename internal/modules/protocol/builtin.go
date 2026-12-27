package protocol

// Die mitgelieferten Vorlagen. Sie werden als Daten in protocol_templates
// geschrieben; Stufe 2 bearbeitet Kopien davon.

const contentW = 180.0 // A4 hoch mit 15 mm Rand

func frame(title string) (header, footer []Element) {
	right := Style{Size: 9, Gray: 90, Align: "R"}
	header = []Element{
		{Type: ElImage, Field: "logo", X: 0, Y: 0, W: 50, H: 14},
		{Type: ElText, Text: title, X: 60, Y: 0, W: 120, H: 8, Style: Style{Size: 16, Bold: true, Gray: 20, Align: "R"}},
		{Type: ElText, Text: "{company_line}", X: 60, Y: 8, W: 120, H: 4.5, Style: right},
		{Type: ElText, Text: "{company_address}", X: 60, Y: 12.5, W: 120, H: 4, Style: right, HideEmpty: true},
		{Type: ElText, Text: "{number_line}", X: 60, Y: 16.5, W: 120, H: 4, Style: right, HideEmpty: true},
		{Type: ElText, Text: "{release_line}", X: 0, Y: 20.5, W: 180, H: 4, Style: Style{Size: 9, Bold: true, Gray: 40, Align: "R"}},
		{Type: ElLine, X: 0, Y: 25.5, W: 180, H: 0},
	}
	foot := Style{Size: 8, Gray: 120}
	footer = []Element{
		{Type: ElText, Text: "{created_line}", X: 0, Y: 0, W: 130, H: 4, Style: foot},
		{Type: ElText, Text: "Seite {page} von {pages}", X: 130, Y: 0, W: 50, H: 4, Style: Style{Size: 8, Gray: 120, Align: "R"}},
		{Type: ElText, Text: "{legal_line}", X: 0, Y: 4.5, W: 180, H: 3.5, Style: Style{Size: 7, Gray: 120}, HideEmpty: true},
	}
	return header, footer
}

func heading(text string, y float64, when string) Element {
	return Element{Type: ElText, Text: text, X: 0, Y: y, W: contentW, H: 7, When: when,
		Style: Style{Size: 11, Bold: true, Gray: 20, Underline: true, KeepWithNext: true}}
}

func fields(y float64, rows [][2]string) (out []Element, next float64) {
	for _, r := range rows {
		out = append(out, Element{Type: ElField, Text: r[0], Field: r[1], X: 0, Y: y, W: contentW, H: 6, HideEmpty: true,
			Style: Style{Size: 9.5}})
		y += 6
	}
	return out, y
}

func maintenanceTemplate() Template {
	t := Template{Key: "builtin-maintenance", Kind: KindMaintenance, Name: "Wartungsprotokoll", Margin: 15, HeaderH: 29, FooterH: 9}
	t.Header, t.Footer = frame("Wartungsprotokoll")
	t.Body = []Element{{Type: ElText, Text: "{title}", X: 0, Y: 0, W: contentW, H: 6, Style: Style{Size: 13, Bold: true, Gray: 20}}}
	kv, y := fields(8, [][2]string{
		{"Anlage", "infra"}, {"Wartungsplan", "plan"}, {"Art", "type"}, {"Fällig am", "due"},
		{"Ausgeführt am", "completed"}, {"Ausführende(r)", "executor"}, {"Beteiligt", "participants"}, {"Dauer", "duration"},
	})
	t.Body = append(t.Body, kv...)
	y += 3
	t.Body = append(t.Body,
		heading("Checkliste", y, ""),
		Element{Type: ElTable, Source: "checklist", X: 0, Y: y + 9, W: contentW, H: 8, Style: Style{Size: 9, Grid: true},
			Columns: []Column{{Key: "nr", Title: "Nr.", W: 9}, {Key: "label", Title: "Prüfpunkt", W: 71},
				{Key: "result", Title: "Ergebnis", W: 40}, {Key: "spec", Title: "Vorgabe", W: 38}, {Key: "rating", Title: "Bewertung", W: 22}}},
		heading("Durchgeführte Maßnahmen", y+20, "actions"),
		Element{Type: ElTable, Source: "actions", X: 0, Y: y + 29, W: contentW, H: 6, When: "actions", Style: Style{Size: 9.5},
			Columns: []Column{{Key: "text", W: contentW}}},
		heading("Verwendete Ersatzteile", y+38, ""),
		Element{Type: ElTable, Source: "parts", X: 0, Y: y + 47, W: contentW, H: 6, Style: Style{Size: 9.5, Underline: true},
			Columns: []Column{{Key: "name", W: 150}, {Key: "qty", W: 30, Align: "R"}}},
		heading("Bemerkung", y+56, "notes"),
		Element{Type: ElText, Text: "{notes}", X: 0, Y: y + 65, W: contentW, H: 5, HideEmpty: true, When: "notes", Style: Style{Size: 9.5, Gray: 20}},
		Element{Type: ElSignature, Text: "Datum: {date}|Ausgeführt: {executor}", X: 0, Y: y + 80, W: contentW, H: 16, Style: Style{Size: 8.5, Gray: 90}},
	)
	return t
}

func timeTemplate() Template {
	t := Template{Key: "builtin-time", Kind: KindTime, Name: "Zeitprotokoll", Margin: 15, HeaderH: 29, FooterH: 9}
	t.Header, t.Footer = frame("Zeitprotokoll")
	t.Body = []Element{{Type: ElText, Text: "{title}", X: 0, Y: 0, W: contentW, H: 6, Style: Style{Size: 13, Bold: true, Gray: 20}}}
	kv, y := fields(8, [][2]string{{"Zeitraum", "period"}, {"Für", "subject"}, {"Erstellt von", "creator"}, {"Summe", "total"}})
	t.Body = append(t.Body, kv...)
	y += 3
	t.Body = append(t.Body,
		Element{Type: ElTable, Source: "times", X: 0, Y: y, W: contentW, H: 8, Style: Style{Size: 8.5, Grid: true},
			Columns: []Column{{Key: "date", Title: "Datum", W: 17}, {Key: "start", Title: "Beginn", W: 12}, {Key: "end", Title: "Ende", W: 12},
				{Key: "duration", Title: "Dauer", W: 19, Align: "R"}, {Key: "type", Title: "Art", W: 27}, {Key: "ref", Title: "Vorgang", W: 53},
				{Key: "infra", Title: "Anlage", W: 40}}},
		Element{Type: ElText, Text: "{unconfirmed_note}", X: 0, Y: y + 11, W: contentW, H: 5, HideEmpty: true, When: "unconfirmed_note",
			Style: Style{Size: 8.5, Italic: true, Gray: 90}},
		Element{Type: ElSignature, Text: "Datum|Unterschrift", X: 0, Y: y + 22, W: contentW, H: 16, Style: Style{Size: 8.5, Gray: 90}},
	)
	return t
}

// reportTable: Überschrift und Tabelle eines Berichts; beide nur, wenn das Feld
// bzw. die Tabelle when Inhalt hat (abgewählte Vorgangsarten entfallen ganz).
func reportTable(y float64, title, source, when string, cols []Column) []Element {
	return []Element{heading(title, y, when),
		{Type: ElTable, Source: source, X: 0, Y: y + 9, W: contentW, H: 6, When: when, Style: Style{Size: 8.5, Grid: true}, Columns: cols}}
}

func reportHead(t *Template, title string) float64 {
	t.Header, t.Footer = frame(title)
	t.Body = []Element{{Type: ElText, Text: "{title}", X: 0, Y: 0, W: contentW, H: 6, Style: Style{Size: 13, Bold: true, Gray: 20}}}
	kv, y := fields(8, [][2]string{{"Zeitraum", "period"}, {"Bereich", "subject"}, {"Erstellt von", "creator"}, {"Vorgangsarten", "types_text"}})
	t.Body = append(t.Body, kv...)
	return y + 3
}

func weekTemplate() Template {
	t := Template{Key: "builtin-week", Kind: KindWeek, Name: "Wochenbericht Vorgänge", Margin: 15, HeaderH: 29, FooterH: 9}
	y := reportHead(&t, "Wochenbericht Vorgänge")
	for i, k := range [][2]string{{"Neu", "k_new"}, {"Erledigt", "k_done"}, {"Ende der Woche offen", "k_open"},
		{"Überfällig", "k_overdue"}, {"Stillstandsdauer", "k_downtime"}} {
		t.Body = append(t.Body, Element{Type: ElKPI, Text: k[0], Field: k[1], X: float64(i) * contentW / 5, Y: y, W: contentW / 5, H: 14})
	}
	y += 18
	work := []Column{{Key: "number", Title: "Nummer", W: 20}, {Key: "title", Title: "Titel", W: 90},
		{Key: "status", Title: "Stand", W: 30}, {Key: "who", Title: "Zuständig", W: 40}}
	span := []Column{{Key: "start", Title: "Beginn", W: 30}, {Key: "title", Title: "Grund", W: 90},
		{Key: "duration", Title: "Dauer in der Woche", W: 30, Align: "R"}, {Key: "status", Title: "Stand", W: 30}}
	for _, s := range []struct {
		title, source string
		cols          []Column
	}{{"Störungen", "fault", work}, {"Tickets", "ticket", work}, {"Aufgaben", "task", work}, {"Wartung", "maintenance", work},
		{"Rüstzeiten", "setup", span}, {"Stillstände", "downtime", span}} {
		t.Body = append(t.Body, reportTable(y, s.title, s.source, "has_"+s.source, s.cols)...)
		y += 18
	}
	t.Body = append(t.Body, reportTable(y, "Anlagen mit den meisten neuen Störungen", "top", "top",
		[]Column{{Key: "infra", Title: "Anlage", W: 150}, {Key: "count", Title: "Störungen", W: 30, Align: "R"}})...)
	return t
}

func planningTemplate() Template {
	t := Template{Key: "builtin-planning", Kind: KindPlanning, Name: "Vorgangsplanung", Margin: 15, HeaderH: 29, FooterH: 9}
	y := reportHead(&t, "Vorgangsplanung")
	items := []Column{{Key: "kind", Title: "Art", W: 24}, {Key: "title", Title: "Vorgang", W: 68}, {Key: "infra", Title: "Anlage", W: 44},
		{Key: "who", Title: "Zuständig", W: 29}, {Key: "duration", Title: "Dauer", W: 15, Align: "R"}}
	dated := []Column{{Key: "date", Title: "Termin", W: 20}, {Key: "kind", Title: "Art", W: 24}, {Key: "title", Title: "Vorgang", W: 86},
		{Key: "infra", Title: "Anlage", W: 50}}
	t.Body = append(t.Body, reportTable(y, "Was ansteht, je Tag", "days", "", items)...)
	y += 18
	t.Body = append(t.Body, reportTable(y, "Verplante Stunden je Person", "persons", "persons",
		[]Column{{Key: "person", Title: "Person", W: 110}, {Key: "count", Title: "Vorgänge", W: 30, Align: "R"}, {Key: "hours", Title: "Stunden", W: 40, Align: "R"}})...)
	y += 18
	t.Body = append(t.Body, Element{Type: ElText, Text: "Die Dauer ist nur bei Wartungen geschätzt; andere Vorgänge zählen ohne Stunden.",
		X: 0, Y: y, W: contentW, H: 4, When: "persons", Style: Style{Size: 8, Italic: true, Gray: 90}})
	y += 8
	t.Body = append(t.Body, reportTable(y, "Noch niemandem zugewiesen", "unassigned", "", dated)...)
	y += 18
	t.Body = append(t.Body, reportTable(y, "Bereits überfällig – mitzuplanen", "overdue", "", dated)...)
	return t
}

// projectTemplate: Projektprotokoll; ohne Aufgaben und Zeiten ist es das Meilensteinprotokoll
// (abgewählte Abschnitte entfallen ganz).
func projectTemplate() Template {
	t := Template{Key: "builtin-project", Kind: KindProject, Name: "Projektprotokoll", Margin: 15, HeaderH: 29, FooterH: 9}
	t.Header, t.Footer = frame("Projektprotokoll")
	t.Body = []Element{{Type: ElText, Text: "{title}", X: 0, Y: 0, W: contentW, H: 6, Style: Style{Size: 13, Bold: true, Gray: 20}}}
	kv, y := fields(8, [][2]string{{"Projekt", "project"}, {"Ziel", "goal"}, {"Leitung", "lead"}, {"Laufzeit", "runtime"},
		{"Stand", "state"}, {"Berichtszeitraum", "period"}, {"Erstellt von", "creator"}})
	t.Body = append(t.Body, kv...)
	y += 3
	text := func(title, field string) {
		t.Body = append(t.Body, heading(title, y, field),
			Element{Type: ElText, Text: "{" + field + "}", X: 0, Y: y + 9, W: contentW, H: 5, HideEmpty: true, When: field, Style: Style{Size: 9.5, Gray: 20}})
		y += 18
	}
	text("Teilnehmende", "participants")
	t.Body = append(t.Body, reportTable(y, "Meilensteine", "milestones", "has_milestones", []Column{{Key: "name", Title: "Meilenstein", W: 56},
		{Key: "baseline", Title: "Festgesetzt", W: 21}, {Key: "current", Title: "Aktuell", W: 21}, {Key: "delta", Title: "Abweichung", W: 22, Align: "R"},
		{Key: "status", Title: "Stand", W: 22}, {Key: "who", Title: "Verantwortlich", W: 38}})...)
	y += 18
	work := []Column{{Key: "number", Title: "Nummer", W: 20}, {Key: "title", Title: "Titel", W: 90},
		{Key: "status", Title: "Stand", W: 30}, {Key: "who", Title: "Zuständig", W: 40}}
	t.Body = append(t.Body, reportTable(y, "Erledigte Aufgaben und Vorgänge", "done", "has_tasks", work)...)
	y += 18
	t.Body = append(t.Body, reportTable(y, "Offene Aufgaben und Vorgänge", "open", "has_tasks", work)...)
	y += 18
	t.Body = append(t.Body, reportTable(y, "Zeiten (Summe)", "times", "has_time",
		[]Column{{Key: "what", Title: "Gebucht auf", W: 140}, {Key: "duration", Title: "Dauer", W: 40, Align: "R"}})...)
	y += 18
	text("Beschlüsse", "decisions")
	return t
}

// Builtin liefert die mitgelieferte Vorlage einer Art.
func Builtin(kind Kind) Template {
	switch kind {
	case KindTime:
		return timeTemplate()
	case KindWeek:
		return weekTemplate()
	case KindPlanning:
		return planningTemplate()
	case KindProject:
		return projectTemplate()
	}
	return maintenanceTemplate()
}

// Frame: Kopf mit Firmenkopf (Logo, Titel, Firma, Anschrift, Nummer, Freigabe) und Fuß mit Pflichtangaben. Der Master „Firmenkopf“
// des Dokumenten-Designers nimmt genau diese Elemente.
func Frame(title string) (header, footer []Element) { return frame(title) }
