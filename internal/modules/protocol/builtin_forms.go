package protocol

// Mitgelieferte Vorlagen der weiteren Dokumentarten (Dokumenten-Designer D8): Ausgabe-/Übergabeschein,
// Arbeitsschein und Prüfprotokoll. Sie sind keine Protokollarten (kein Nummernkreis, keine Ablage in
// `protocols`); die Dokumentart legt sie als Revision 1 „Übernommen“ an (internal/modules/document/forms.go)
// und das PDF entsteht beim Abruf.

// Schlüssel der mitgelieferten Scheinvorlagen.
const (
	FormIssue      = "issue"
	FormWork       = "work"
	FormInspection = "inspection"
	FormDelivery   = "delivery"
	FormTooling    = "tooling"
)

// FormBuiltin liefert die mitgelieferte Vorlage einer Scheinart; false bei unbekanntem Schlüssel.
func FormBuiltin(key string) (Template, bool) {
	switch key {
	case FormIssue:
		return issueTemplate(), true
	case FormWork:
		return workTemplate(), true
	case FormInspection:
		return inspectionTemplate(), true
	case FormDelivery:
		return deliveryTemplate(), true
	case FormTooling:
		return toolingTemplate(), true
	}
	return Template{}, false
}

// formTitle: erste Zeile unter dem Kopf.
func formTitle() Element {
	return Element{Type: ElText, Text: "{subject}", X: 0, Y: 0, W: contentW, H: 6, Style: Style{Size: 13, Bold: true, Gray: 20}}
}

func issueTemplate() Template {
	t := Template{Key: "builtin-form-issue", Kind: Kind("form.issue"), Name: "Ausgabe-/Übergabeschein", Margin: 15, HeaderH: 29, FooterH: 9}
	t.Header, t.Footer = frame("{form_title}")
	t.Body = []Element{formTitle()}
	kv, y := fields(8, [][2]string{
		{"Empfänger", "person"}, {"Ausgeber", "issuer"}, {"Datum", "at"}, {"Ausgabestelle", "place"},
		{"Kostenstelle", "cost_center"}, {"Anlage", "infra"}, {"Partner", "partner"}, {"Bemerkung", "note"},
	})
	t.Body = append(t.Body, kv...)
	y += 3
	t.Body = append(t.Body,
		heading("Positionen", y, ""),
		Element{Type: ElTable, Source: "items", X: 0, Y: y + 9, W: contentW, H: 8, Style: Style{Size: 9, Grid: true},
			Columns: []Column{{Key: "nr", Title: "Nr.", W: 9}, {Key: "name", Title: "Bezeichnung", W: 84}, {Key: "number", Title: "Nummer", W: 35},
				{Key: "qty", Title: "Menge", W: 22, Align: "R"}, {Key: "note", Title: "Hinweis", W: 30}}},
		Element{Type: ElText, Text: "Mit der Unterschrift bestätigt der Empfänger, die oben genannten Positionen erhalten bzw. zurückgegeben zu haben.",
			X: 0, Y: y + 21, W: contentW, H: 9, Style: Style{Size: 8.5, Italic: true, Gray: 90}},
		Element{Type: ElSignature, Text: "Datum: {date}|Empfänger: {person}|Ausgeber: {issuer}", X: 0, Y: y + 36, W: contentW, H: 16, Style: Style{Size: 8.5, Gray: 90}},
	)
	return t
}

func workTemplate() Template {
	t := Template{Key: "builtin-form-work", Kind: Kind("form.work"), Name: "Arbeitsschein", Margin: 15, HeaderH: 29, FooterH: 9}
	t.Header, t.Footer = frame("Arbeitsschein")
	t.Body = []Element{formTitle()}
	kv, y := fields(8, [][2]string{
		{"Art", "kind_label"}, {"Anlage", "infra"}, {"Status", "status"}, {"Priorität", "priority"},
		{"Zuständig", "assignee"}, {"Fällig am", "due"}, {"Gemeldet am", "created"}, {"Gedruckt von", "printed_by"},
	})
	t.Body = append(t.Body, kv...)
	y += 3
	t.Body = append(t.Body,
		heading("Beschreibung", y, "description"),
		Element{Type: ElText, Text: "{description}", X: 0, Y: y + 9, W: contentW, H: 5, HideEmpty: true, When: "description", Style: Style{Size: 9.5, Gray: 20}},
		heading("Bisherige Maßnahmen", y+20, "actions"),
		Element{Type: ElTable, Source: "actions", X: 0, Y: y + 29, W: contentW, H: 6, When: "actions", Style: Style{Size: 9, Grid: true},
			Columns: []Column{{Key: "when", Title: "Wann", W: 30}, {Key: "who", Title: "Wer", W: 40}, {Key: "text", Title: "Maßnahme", W: 110}}},
		heading("Ausgeführte Arbeiten", y+40, ""),
		Element{Type: ElText, Text: "Beginn: ____________   Ende: ____________   Dauer: ____________", X: 0, Y: y + 49, W: contentW, H: 6, Style: Style{Size: 9.5}},
		Element{Type: ElBox, X: 0, Y: y + 57, W: contentW, H: 28},
		heading("Verwendetes Material", y+90, ""),
		Element{Type: ElBox, X: 0, Y: y + 99, W: contentW, H: 20},
		Element{Type: ElSignature, Text: "Datum|Ausführende(r)|Auftraggeber", X: 0, Y: y + 124, W: contentW, H: 16, Style: Style{Size: 8.5, Gray: 90}},
	)
	return t
}

func inspectionTemplate() Template {
	t := Template{Key: "builtin-form-inspection", Kind: Kind("form.inspection"), Name: "Prüfprotokoll", Margin: 15, HeaderH: 29, FooterH: 9}
	t.Header, t.Footer = frame("Prüfprotokoll")
	t.Body = []Element{formTitle()}
	kv, y := fields(8, [][2]string{
		{"Anlage", "infra"}, {"Prüfung", "obligation"}, {"Art", "kind_label"}, {"Grundlage", "basis"},
		{"Prüfer / Prüfstelle", "inspector"}, {"Durchgeführt am", "done_on"}, {"Ergebnis", "result"},
		{"Nächste Prüfung", "next_due"}, {"Intervall", "interval"}, {"Erfasst von", "recorded_by"},
	})
	t.Body = append(t.Body, kv...)
	y += 3
	t.Body = append(t.Body,
		heading("Bemerkung", y, "note"),
		Element{Type: ElText, Text: "{note}", X: 0, Y: y + 9, W: contentW, H: 5, HideEmpty: true, When: "note", Style: Style{Size: 9.5, Gray: 20}},
		Element{Type: ElSignature, Text: "Datum: {done_on}|Prüfer: {inspector}", X: 0, Y: y + 30, W: contentW, H: 16, Style: Style{Size: 8.5, Gray: 90}},
	)
	return t
}

// toolingTemplate: Auswertung des Werkzeugarchivs. Je Gruppe und Art steht eine Zwischenüberschrift, darunter je Kennzahl eine Zeile.
func toolingTemplate() Template {
	t := Template{Key: "builtin-form-tooling", Kind: Kind("form.tooling"), Name: "Werkzeugauswertung", Margin: 15, HeaderH: 29, FooterH: 9}
	// Excel legt Spalte i aller Tabellen übereinander: Die breite Textspalte steht deshalb überall vorn.
	t.Header, t.Footer = frame("{form_title}")
	t.Body = []Element{formTitle()}
	kv, y := fields(8, [][2]string{{"Zeitraum", "period"}, {"Gruppiert nach", "group"}, {"Filter", "filter"}, {"Hinweis", "note"}})
	t.Body = append(t.Body, kv...)
	y += 3
	t.Body = append(t.Body,
		heading("Kennzahlen", y, ""),
		Element{Type: ElTable, Source: "figures", X: 0, Y: y + 9, W: contentW, H: 6, Style: Style{Size: 9, Grid: true},
			Columns: []Column{{Key: "label", Title: "Kennzahl", W: 60}, {Key: "value", Title: "Wert", W: 26, Align: "R"}, {Key: "base", Title: "Grundlage", W: 48}, {Key: "note", Title: "Hinweis", W: 46}}},
		heading("Gründe außerplanmäßiger Wechsel", y+20, "reasons"),
		Element{Type: ElTable, Source: "reasons", X: 0, Y: y + 29, W: contentW, H: 6, When: "reasons", Style: Style{Size: 9, Grid: true},
			Columns: []Column{{Key: "reason", Title: "Grund", W: 105}, {Key: "place", Title: "Platz", W: 25, Align: "R"}, {Key: "count", Title: "Anzahl", W: 25, Align: "R"}, {Key: "share", Title: "Anteil", W: 25, Align: "R"}}},
		heading("Gründe der Ausmusterung", y+40, "retired"),
		Element{Type: ElTable, Source: "retired", X: 0, Y: y + 49, W: contentW, H: 6, When: "retired", Style: Style{Size: 9, Grid: true},
			Columns: []Column{{Key: "reason", Title: "Grund", W: 120}, {Key: "in", Title: "im Haus", W: 30, Align: "R"}, {Key: "out", Title: "außer Haus", W: 30, Align: "R"}}},
	)
	return t
}

// deliveryTemplate: Lieferschein zu einer Sendung an einen Schärfdienst. Er geht aus dem Haus: keine Kosten, keine Anlagen, keine Lagerorte.
func deliveryTemplate() Template {
	t := Template{Key: "builtin-form-delivery", Kind: Kind("form.delivery"), Name: "Lieferschein", Margin: 15, HeaderH: 29, FooterH: 9}
	t.Header, t.Footer = frame("{form_title}")
	t.Body = []Element{formTitle()}
	kv, y := fields(8, [][2]string{
		{"Empfänger", "partner"}, {"Anschrift", "partner_address"}, {"Kundennummer", "customer_no"}, {"Versendet am", "at"}, {"Rückkehr erwartet", "expected"},
		{"Sendungsnummer", "tracking"}, {"Anzahl", "count"}, {"Versendet von", "issuer"}, {"Bemerkung", "note"},
	})
	t.Body = append(t.Body, kv...)
	y += 3
	t.Body = append(t.Body,
		heading("Werkzeuge", y, ""),
		Element{Type: ElTable, Source: "items", X: 0, Y: y + 9, W: contentW, H: 8, Style: Style{Size: 9, Grid: true},
			Columns: []Column{{Key: "nr", Title: "Nr.", W: 9}, {Key: "name", Title: "Bezeichnung", W: 56}, {Key: "kind", Title: "Art", W: 30},
				{Key: "number", Title: "Nummer", W: 35}, {Key: "dims", Title: "Maße", W: 35}, {Key: "qty", Title: "Menge", W: 15, Align: "R"}}},
		Element{Type: ElSignature, Text: "Datum|Übergeben: {issuer}|Übernommen", X: 0, Y: y + 25, W: contentW, H: 16, Style: Style{Size: 8.5, Gray: 90}},
	)
	return t
}
