package document

// Weitere Dokumentarten (D8): Ausgabe-/Übergabeschein, Arbeitsschein, Prüfprotokoll. Sie sind keine
// Protokolle: es gibt keine Protokoll-Zeile und keinen Nummernkreis je Ausdruck. Das Dokument (Vorlage mit
// Revisionen und Freigabe) steuert das Aussehen, das PDF entsteht beim Abruf aus den Daten des Vorgangs
// und jeder Ausdruck wird als Verwendungsvermerk am Dokument festgehalten.

import (
	"pdh/internal/modules/protocol"
)

// Neue Arten.
const (
	KindFormIssue      Kind = "form.issue"
	KindFormWork       Kind = "form.work"
	KindFormInspection Kind = "form.inspection"
	KindFormDelivery   Kind = "form.delivery" // Lieferschein (Werkzeugarchiv)
	KindFormTooling    Kind = "form.tooling"  // Werkzeugauswertung
)

// formKindOrder: feste Reihenfolge der Scheinarten (Nummern folgen den Protokollen).
var formKindOrder = []Kind{KindFormIssue, KindFormWork, KindFormInspection}

// formShippedOrder: spätere Scheinarten. Ihre Vorlagen legt nur EnsureShipped an (hoch und quer, keine davon Standard);
// ohne Standard druckt die Vorlage des Programms.
var formShippedOrder = []Kind{KindFormDelivery, KindFormTooling}

// FormImportNote: Änderungsvermerk der mitgelieferten Revision 1.
const FormImportNote = "Aus dem Programm übernommen"

// FormKinds: die Scheinarten in fester Reihenfolge.
func FormKinds() []Kind { return append(append([]Kind(nil), formKindOrder...), formShippedOrder...) }

// IsForm: ist es eine Scheinart (ohne Protokoll)?
func IsForm(k Kind) bool {
	for _, f := range FormKinds() {
		if f == k {
			return true
		}
	}
	return false
}

// FormTemplateKey: Schlüssel der mitgelieferten Vorlage einer Scheinart.
func FormTemplateKey(k Kind) string {
	switch k {
	case KindFormIssue:
		return protocol.FormIssue
	case KindFormWork:
		return protocol.FormWork
	case KindFormInspection:
		return protocol.FormInspection
	case KindFormDelivery:
		return protocol.FormDelivery
	case KindFormTooling:
		return protocol.FormTooling
	}
	return ""
}

func init() {
	one := func(k Kind) func() protocol.Template {
		return func() protocol.Template { t, _ := protocol.FormBuiltin(FormTemplateKey(k)); return t }
	}
	kinds[KindFormIssue] = KindInfo{Label: "Ausgabe-/Übergabeschein", Formats: []Format{A4Portrait, FormatA4Landscape}, Outputs: []string{"pdf"},
		ReleaseRequired: true, ArchiveRequired: true, Catalog: issueCatalog(), Builtin: one(KindFormIssue), Sample: sampleIssue}
	kinds[KindFormWork] = KindInfo{Label: "Arbeitsschein", Formats: []Format{A4Portrait, FormatA4Landscape}, Outputs: []string{"pdf"},
		ReleaseRequired: true, Catalog: workCatalog(), Builtin: one(KindFormWork), Sample: sampleWork}
	kinds[KindFormInspection] = KindInfo{Label: "Prüfprotokoll", Formats: []Format{A4Portrait, FormatA4Landscape}, Outputs: []string{"pdf"},
		ReleaseRequired: true, ArchiveRequired: true, Catalog: inspectionCatalog(), Builtin: one(KindFormInspection), Sample: sampleInspection}
	kinds[KindFormDelivery] = KindInfo{Label: "Lieferschein", Formats: []Format{A4Portrait, FormatA4Landscape}, Outputs: []string{"pdf"},
		ReleaseRequired: true, ArchiveRequired: true, Catalog: deliveryCatalog(), Builtin: one(KindFormDelivery), Sample: sampleDelivery}
	kinds[KindFormTooling] = KindInfo{Label: "Werkzeugauswertung", Formats: []Format{A4Portrait, FormatA4Landscape}, Outputs: []string{"pdf"},
		ReleaseRequired: true, Catalog: toolingCatalog(), Builtin: one(KindFormTooling), Sample: sampleTooling}
}

func issueCatalog() Catalog {
	return catalogOf(map[string]string{
		"form_title": "Titel des Scheins", "subject": "Überschrift", "person": "Empfänger", "issuer": "Ausgeber", "at": "Datum und Uhrzeit",
		"place": "Ausgabestelle", "cost_center": "Kostenstelle", "infra": "Anlage", "partner": "Partner (Kalibrierstelle)", "note": "Bemerkung",
	}, map[string][]string{"items": {"nr", "name", "number", "qty", "note"}})
}

func workCatalog() Catalog {
	return catalogOf(map[string]string{
		"form_title": "Titel des Scheins", "subject": "Überschrift", "kind_label": "Art des Vorgangs", "number": "Vorgangsnummer", "infra": "Anlage", "status": "Status",
		"priority": "Priorität", "assignee": "Zuständig", "due": "Fällig am", "created": "Gemeldet am", "printed_by": "Gedruckt von",
		"description": "Beschreibung",
	}, map[string][]string{"actions": {"when", "who", "text"}})
}

func inspectionCatalog() Catalog {
	return catalogOf(map[string]string{
		"form_title": "Titel des Scheins", "subject": "Überschrift", "infra": "Anlage", "obligation": "Prüfung", "kind_label": "Art",
		"basis": "Grundlage", "inspector": "Prüfer / Prüfstelle", "done_on": "Durchgeführt am", "result": "Ergebnis",
		"next_due": "Nächste Prüfung", "interval": "Intervall", "recorded_by": "Erfasst von", "note": "Bemerkung",
	}, map[string][]string{})
}

func deliveryCatalog() Catalog {
	return catalogOf(map[string]string{
		"form_title": "Titel des Scheins", "subject": "Überschrift", "number": "Nummer der Sendung", "partner": "Empfänger (Firma)",
		"partner_address": "Anschrift des Empfängers", "customer_no": "Kundennummer beim Empfänger", "at": "Versanddatum", "expected": "Rückkehr erwartet am",
		"tracking": "Sendungsnummer", "count": "Anzahl der Werkzeuge", "issuer": "Versendet von", "note": "Bemerkung",
	}, map[string][]string{"items": {"nr", "name", "kind", "number", "dims", "qty"}})
}

func toolingCatalog() Catalog {
	return catalogOf(map[string]string{
		"form_title": "Titel des Blatts", "subject": "Überschrift", "period": "Zeitraum", "group": "Gruppiert nach", "filter": "Filter", "note": "Hinweis, was nicht mitzählt",
	}, map[string][]string{"figures": {"label", "value", "base", "note"}, "reasons": {"place", "reason", "count", "share"}, "retired": {"place", "reason", "in", "out", "count", "share"}})
}

func sampleTooling(rows int) protocol.Data {
	d := sampleData(map[string]string{"form_title": "Werkzeugauswertung", "subject": "Werkzeugauswertung 01.01.2027 – 31.12.2027", "period": "01.01.2027 – 31.12.2027",
		"group": "Hersteller", "filter": "Art: Sägeband"},
		"figures", rows, map[string]string{"label": "Laufzeit", "value": "1240,5 h", "base": "18 Einsätze", "note": "2 ohne Wert"})
	d.Tables["reasons"] = protocol.Table{Rows: []protocol.Row{{Cells: map[string]string{"place": "1", "reason": "Riss", "count": "3", "share": "75 %"}}}}
	d.Tables["retired"] = protocol.Table{Rows: []protocol.Row{{Cells: map[string]string{"place": "1", "reason": "Schärfgrenze erreicht", "in": "2", "out": "1", "count": "3", "share": "100 %"}}}}
	return d
}

func sampleDelivery(rows int) protocol.Data {
	return sampleData(map[string]string{"form_title": "Lieferschein", "subject": "Lieferschein SA-00012", "number": "SA-00012", "partner": "Schärfdienst Muster GmbH",
		"partner_address": "Musterweg 1, 12345 Musterstadt", "customer_no": "K-4711", "at": "01.02.2027", "expected": "12.02.2027", "tracking": "00340000000000000000",
		"count": "3", "issuer": "Max Muster", "note": "Bitte nur schärfen, nicht kürzen."},
		"items", rows, map[string]string{"nr": "1", "name": "Sägeblatt 450", "kind": "Sägeblatt", "number": "WZ-00042 · A17", "dims": "450 x 4,4 x 30 Z72", "qty": "1"})
}

func sampleData(fields map[string]string, table string, rows int, cells map[string]string) protocol.Data {
	d := protocol.Data{Fields: map[string]string{"title": "Beispiel", "date": "01.02.2027"}, Tables: map[string]protocol.Table{}}
	for k, v := range fields {
		d.Fields[k] = v
	}
	if table != "" {
		t := protocol.Table{Empty: "Nichts erfasst."}
		for i := 0; i < rows; i++ {
			t.Rows = append(t.Rows, protocol.Row{Cells: cells})
		}
		d.Tables[table] = t
	}
	return d
}

func sampleIssue(rows int) protocol.Data {
	return sampleData(map[string]string{"form_title": "Ausgabeschein", "subject": "Ausgabe an Tim Technik", "person": "Tim Technik", "issuer": "Max Muster",
		"at": "01.02.2027, 08:15 Uhr", "place": "Werkzeugausgabe", "cost_center": "4711 Instandhaltung", "infra": "Halle › Presse"},
		"items", rows, map[string]string{"nr": "1", "name": "Schutzhandschuhe Gr. 9", "number": "BM-0042", "qty": "2", "note": "Rückgabe nötig"})
}

func sampleWork(rows int) protocol.Data {
	return sampleData(map[string]string{"subject": "Störung: ST-0012 · Öldruck zu niedrig", "kind_label": "Störung", "number": "ST-0012", "infra": "Halle › Presse", "status": "In Arbeit",
		"priority": "Hoch", "assignee": "Tim Technik", "due": "03.02.2027", "created": "01.02.2027", "printed_by": "Max Muster",
		"description": "Der Öldruck fällt nach dem Anlaufen unter den Sollwert."},
		"actions", rows, map[string]string{"when": "01.02.2027", "who": "Tim Technik", "text": "Ölstand geprüft"})
}

func sampleInspection(int) protocol.Data {
	return sampleData(map[string]string{"subject": "Prüfprotokoll: UVV-Prüfung", "infra": "Halle › Kran 2", "obligation": "UVV-Prüfung Kran", "kind_label": "Prüfpflicht",
		"basis": "DGUV Vorschrift 52", "inspector": "TÜV Süd", "done_on": "01.02.2027", "result": "Ohne Mängel", "next_due": "01.02.2028",
		"interval": "12 Monate", "recorded_by": "Max Muster", "note": "Keine Beanstandungen."}, "", 0, nil)
}
