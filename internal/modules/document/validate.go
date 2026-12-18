package document

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"pdh/internal/modules/protocol"
)

// Catalog: Positivliste der Quellen einer Dokumentart (Felder, Tabellen, Bilder, Fotos).
// Nur was hier steht, darf eine Definition verwenden.
type Catalog struct {
	Fields map[string]string   // Schlüssel -> Beschriftung
	Tables map[string][]string // Tabelle -> Spaltenschlüssel
	Images map[string]string
	Photos map[string]string
}

// Stempelfelder (setzt der Zeichner) und Briefkopf (setzt der Aufbau der Daten).
var common = map[string]string{
	"number_line": "Nummer und Fassung", "release_line": "Freigabevermerk", "page": "Seite", "pages": "Seitenzahl",
	"doc_name": "Dokumentname", "today": "Heutiges Datum",
	"company_line": "Firma", "company_address": "Anschrift", "created_line": "Erstellt-Zeile", "legal_line": "Pflichtangaben",
	"title": "Titel", "date": "Datum",
	// Felder des Dokumentenkopfs (ab D1b gesetzt)
	"doc_number": "Formblatt-Nr.", "doc_rev": "Revision", "doc_state": "Stand der Revision", "doc_created": "Erstellt von",
	"doc_reviewed": "Geprüft von", "doc_released": "Freigegeben von", "doc_valid_from": "Gültig ab", "doc_scope": "Ebene",
}

func catalogOf(fields map[string]string, tables map[string][]string) Catalog {
	c := Catalog{Fields: map[string]string{}, Tables: tables, Images: map[string]string{"logo": "Firmenlogo"}, Photos: map[string]string{}}
	for k, v := range common {
		c.Fields[k] = v
	}
	for k, v := range fields {
		c.Fields[k] = v
	}
	return c
}

func maintenanceCatalog() Catalog {
	return catalogOf(map[string]string{
		"infra": "Anlage", "plan": "Wartungsplan", "type": "Art", "due": "Fällig am", "completed": "Ausgeführt am",
		"executor": "Ausführende(r)", "participants": "Beteiligt", "duration": "Dauer", "notes": "Bemerkung",
	}, map[string][]string{
		"checklist": {"nr", "label", "result", "spec", "rating"},
		"actions":   {"text"},
		"parts":     {"name", "qty"},
	})
}

func timeCatalog() Catalog {
	return catalogOf(map[string]string{
		"period": "Zeitraum", "subject": "Für", "creator": "Erstellt von", "total": "Summe",
		"unconfirmed_note": "Hinweis unbestätigte Buchungen", "running": "Laufende Buchung",
	}, map[string][]string{
		"times": {"date", "start", "end", "duration", "type", "ref", "infra"},
	})
}

// Problem einer Prüfung: Pfad in der Definition und Satz für Menschen.
type Problem struct{ Path, Text string }

func (p Problem) Error() string { return p.Path + ": " + p.Text }

const (
	maxObjects = 500
	maxTextLen = 20000
)

var placeholderRe = regexp.MustCompile(`\{([a-zA-Z_][a-zA-Z0-9_]*)\}`)

var allowedElements = []string{protocol.ElText, protocol.ElField, protocol.ElTable, protocol.ElKPI, protocol.ElImage,
	protocol.ElPhotos, protocol.ElLine, protocol.ElBox, protocol.ElSignature,
	protocol.ElDocHeader, protocol.ElHistory, protocol.ElPageNumber, protocol.ElDate}

// Validate prüft eine Definition gegen die Art. Leer = in Ordnung.
func Validate(k Kind, d Definition) []Problem {
	info, ok := Info(k)
	if !ok {
		return []Problem{{"kind", "Unbekannte Dokumentart."}}
	}
	var out []Problem
	add := func(path, format string, a ...any) { out = append(out, Problem{path, fmt.Sprintf(format, a...)}) }
	if d.Schema != 1 {
		add("schema", "Nicht unterstützte Fassung des Aufbaus (%d).", d.Schema)
	}
	if !slices.Contains(info.Formats, d.Format) {
		add("format", "Dieses Format ist für %s nicht erlaubt.", info.Label)
	}
	for _, o := range d.Outputs {
		if !slices.Contains(info.Outputs, o) {
			add("outputs", "Die Ausgabeart „%s“ ist für %s nicht erlaubt.", o, info.Label)
		}
	}
	for _, t := range d.Locked {
		if !slices.Contains(LockTokens, t) {
			add("locked", "Den sperrbaren Teil „%s“ gibt es nicht.", t)
		}
	}
	switch d.Header.Style {
	case HeaderOff, HeaderISO, HeaderCompact:
	default:
		add("doc_header.style", "Unbekannter Kopfstil „%s“.", d.Header.Style)
	}
	for _, f := range d.Header.Fields {
		if !slices.Contains(HeaderFields, f) {
			add("doc_header.fields", "Unbekanntes Kopffeld „%s“.", f)
		}
	}
	validateSpecial(k, info, d, add)
	if len(d.Masters) == 0 {
		add("masters", "Es fehlt ein Master (Kopf und Fuß).")
	}
	if len(d.Pages) == 0 {
		add("pages", "Es fehlt eine Seite.")
	}
	masters := map[string]bool{}
	n := 0
	for i, m := range d.Masters {
		p := fmt.Sprintf("masters[%d]", i)
		if m.Key == "" || masters[m.Key] {
			add(p+".key", "Der Master braucht einen eindeutigen Namen.")
		}
		masters[m.Key] = true
		if m.Margin < 0 || m.Margin > 50 || m.HeaderH < 0 || m.FooterH < 0 || m.HeaderH+m.FooterH > d.Format.H-20 {
			add(p, "Ränder oder Höhen von Kopf und Fuß sind unzulässig.")
		}
		n += len(m.Header) + len(m.Footer)
		if info.Class != ClassProtocol && len(m.Header)+len(m.Footer) > 0 {
			add(p, "Kopf und Fuß dieses Dokuments steuern die Angaben im Dokument selbst; Master-Elemente gibt es hier nicht.")
		}
		checkElements(info, d.Format, m.Margin, m.Header, p+".header", add)
		checkElements(info, d.Format, m.Margin, m.Footer, p+".footer", add)
	}
	for i, pg := range d.Pages {
		p := fmt.Sprintf("pages[%d]", i)
		if !masters[pg.Master] {
			add(p+".master", "Der Master „%s“ gibt es nicht.", pg.Master)
		}
		n += len(pg.Body)
		margin := 0.0
		for _, m := range d.Masters {
			if m.Key == pg.Master {
				margin = m.Margin
			}
		}
		checkElements(info, d.Format, margin, pg.Body, p+".body", add)
	}
	if n > maxObjects {
		add("pages", "Zu viele Objekte (%d, höchstens %d).", n, maxObjects)
	}
	return out
}

func checkElements(info KindInfo, f Format, margin float64, els []protocol.Element, path string, add func(string, string, ...any)) {
	cat := info.Catalog
	contentW := f.W - 2*margin
	for i, e := range els {
		p := fmt.Sprintf("%s[%d]", path, i)
		if e.Type == ElPlanGrid && info.Class == ClassShift {
			continue // Größe und Lage bestimmt der Zeichner
		}
		if !slices.Contains(allowedElements, e.Type) {
			add(p+".type", "Der Objekttyp „%s“ ist nicht erlaubt.", e.Type)
			continue
		}
		if e.X < 0 || e.Y < 0 || e.W < 0 || e.H < 0 || e.X+e.W > contentW+0.01 {
			add(p, "Das Objekt liegt außerhalb der Seite.")
		}
		if len(e.Text) > maxTextLen {
			add(p+".text", "Der Text ist zu lang (höchstens %d Zeichen).", maxTextLen)
		}
		if strings.ContainsRune(e.Text, 0) {
			add(p+".text", "Der Text enthält ein unzulässiges Zeichen.")
		}
		for _, m := range placeholderRe.FindAllStringSubmatch(e.Text, -1) {
			if _, ok := cat.Fields[m[1]]; !ok {
				add(p+".text", "Den Platzhalter {%s} gibt es für %s nicht.", m[1], info.Label)
			}
		}
		switch e.Type {
		case protocol.ElField, protocol.ElKPI:
			if _, ok := cat.Fields[e.Field]; !ok {
				add(p+".field", "Das Feld „%s“ gibt es nicht.", e.Field)
			}
		case protocol.ElImage:
			if _, ok := cat.Images[e.Field]; !ok {
				add(p+".field", "Das Bild „%s“ gibt es nicht.", e.Field)
			}
		case protocol.ElTable:
			cols, ok := cat.Tables[e.Source]
			if !ok {
				add(p+".source", "Die Tabelle „%s“ gibt es nicht.", e.Source)
				break
			}
			for _, c := range e.Columns {
				if !slices.Contains(cols, c.Key) {
					add(p+".columns", "Die Spalte „%s“ gibt es in der Tabelle „%s“ nicht.", c.Key, e.Source)
				}
			}
		case protocol.ElPhotos:
			if _, ok := cat.Photos[e.Source]; !ok {
				add(p+".source", "Die Fotoreihe „%s“ gibt es nicht.", e.Source)
			}
		}
		if e.When != "" {
			_, f := cat.Fields[e.When]
			_, t := cat.Tables[e.When]
			if !f && !t {
				add(p+".when", "Die Bedingung „%s“ verweist auf nichts Bekanntes.", e.When)
			}
		}
	}
}

// AllowedElements: die Elementarten, die ein Dokument enthalten darf (Auswahl im Editor).
func AllowedElements() []string { return append([]string(nil), allowedElements...) }

// AllowedElementsFor: wie AllowedElements, für den Schichtplan zusätzlich das Planraster.
func AllowedElementsFor(k Kind) []string {
	out := AllowedElements()
	if info, ok := Info(k); ok && info.Class == ClassShift {
		out = append(out, ElPlanGrid)
	}
	return out
}
