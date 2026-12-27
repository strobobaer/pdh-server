package document

import (
	"fmt"
	"math"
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
	"title": "Titel", "date": "Datum", "head_title": "Titel im Kopf",
	// Felder des Dokumentenkopfs (ab D1b gesetzt)
	"doc_number": "Formblatt-Nr.", "doc_rev": "Revision", "doc_state": "Stand der Revision", "doc_created": "Erstellt von",
	"doc_reviewed": "Geprüft von", "doc_released": "Freigegeben von", "doc_valid_from": "Gültig ab", "doc_scope": "Ebene",
}

// IsCommonField: gehört der Schlüssel zu den allgemeinen Angaben (Stempel, Briefkopf, Dokumentenkopf) aller Arten?
// Der Designer gliedert damit seine Variablenliste.
func IsCommonField(key string) bool { _, ok := common[key]; return ok }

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

// slideCatalog: Folien kennen nur Angaben, die keine Daten des PDH preisgeben (Firmenzeile, Datum, Titel).
// Daten zeigt allein ein Live-Objekt – und das prüft bei jedem Anzeigen die Rechte des Betrachters.
func slideCatalog() Catalog {
	return Catalog{
		Fields: map[string]string{"company_line": "Firma", "today": "Heutiges Datum", "date": "Datum", "title": "Titel", "doc_name": "Dokumentname"},
		Tables: map[string][]string{},
		Images: map[string]string{"logo": "Firmenlogo"},
		Photos: map[string]string{},
	}
}

// slideElements: Objekttypen einer frei gestalteten Folie (und des Live-Objekts). Bilder (Bild-Asset oder Firmenlogo) und die
// laufende Uhr/Datum zeichnet der Player seit Paket 1 des Designers (0.82.344).
var slideElements = []string{protocol.ElText, protocol.ElField, protocol.ElLine, protocol.ElBox, protocol.ElDate, protocol.ElImage, protocol.ElClock, protocol.ElLive,
	protocol.ElValue, protocol.ElQR}

// ClockFormats: die Formate des Objekts Uhr/Datum (Schlüssel im Feld „field“). Der Bildschirm rechnet sie mit der Ortszeit
// des Geräts.
var ClockFormats = []string{"time", "time_s", "date", "date_long", "weekday_date", "datetime"}

// isSlideInfo: die Art zeigt auf einem Bildschirm (Folie), nicht auf Papier oder Etikett.
func isSlideInfo(info KindInfo) bool {
	return info.Size == nil && slices.Contains(info.Outputs, "screen")
}

// LiveKinds: die Arten, die ein Live-Objekt einer Folie haben kann (Folienarten des Infobildschirms).
var LiveKinds = []string{"image", "text", "vorgaenge", "stats_faults", "stats_tickets", "stats_setup", "stats_downtime", "grafana", "website",
	"plan_shifts", "plan_absences", "plan_duties", "plan_maint", "tasks", "projects_year", "milestones"}

// EmbedLiveKinds: die Arten, die als Live-Objekt in einer frei gestalteten Folie stehen dürfen (Paket 2 des Designers). Rahmen
// (Grafana, Website) und die Bildfolie gehören nicht dazu: ihre frame-src-Regel hängt an den Zeilen des Infobildschirms.
var EmbedLiveKinds = []string{"vorgaenge", "stats_faults", "stats_tickets", "stats_setup", "stats_downtime",
	"plan_shifts", "plan_absences", "plan_duties", "plan_maint", "tasks", "projects_year"}

// MaxDataObjects: so viele Daten-Objekte (Live und Messwert) trägt eine Folie höchstens; jedes fragt beim Anzeigen Daten ab.
const MaxDataObjects = 12

// IsLiveSlide: besteht die Definition aus einem Live-Objekt, das die ganze Folie füllt? Liefert es. Ein Live-Objekt mit Kennung
// (Designer, Paket 2) ist ein Objekt einer frei gestalteten Folie, auch wenn es allein steht und alles füllt.
func (d Definition) IsLiveSlide() (*protocol.Live, bool) {
	if len(d.Pages) != 1 || len(d.Pages[0].Body) != 1 {
		return nil, false
	}
	e := d.Pages[0].Body[0]
	if e.Type != protocol.ElLive || e.Live == nil || e.ID != "" {
		return nil, false
	}
	return e.Live, true
}

// DataObject: ein Objekt einer Folie, das beim Anzeigen Daten liest (Live-Objekt oder Messwert). OID ist die Kennung des Objekts.
type DataObject struct {
	OID   string
	Live  *protocol.Live
	Value *protocol.ValueSpec
}

// DataObjects: die sichtbaren Daten-Objekte der ersten Seite (nur sie zeigt der Bildschirm) in der Reihenfolge der Seite.
func (d Definition) DataObjects() []DataObject {
	var out []DataObject
	if len(d.Pages) == 0 {
		return out
	}
	for _, e := range d.Pages[0].Body {
		if e.Hidden || e.ID == "" {
			continue
		}
		switch {
		case e.Type == protocol.ElLive && e.Live != nil:
			out = append(out, DataObject{OID: e.ID, Live: e.Live})
		case e.Type == protocol.ElValue && e.Value != nil:
			out = append(out, DataObject{OID: e.ID, Value: e.Value})
		}
	}
	return out
}

func maintenanceCatalog() Catalog {
	return catalogOf(map[string]string{
		"number": "Vorgangsnummer", "infra": "Anlage", "plan": "Wartungsplan", "type": "Art", "due": "Fällig am", "completed": "Ausgeführt am",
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
	protocol.ElDocHeader, protocol.ElHistory, protocol.ElPageNumber, protocol.ElDate, protocol.ElRepeat}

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
	if info.Size != nil {
		if s := info.Size; !(d.Format.W >= s.MinW && d.Format.W <= s.MaxW && d.Format.H >= s.MinH && d.Format.H <= s.MaxH) {
			add("format", "Diese Größe ist für %s nicht erlaubt.", info.Label)
		}
	} else if !slices.Contains(info.Formats, d.Format) {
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
	validateLetterhead(k, d, add)
	validateFill(k, d, add)
	if k == KindSlide {
		slideLiveChecks(d, add)
	}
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
		if m.Margin < 0 || m.Margin > 50 || m.HeaderH < 0 || m.FooterH < 0 || (info.Size == nil && m.HeaderH+m.FooterH > d.Format.H-20) {
			add(p, "Ränder oder Höhen von Kopf und Fuß sind unzulässig.")
		}
		n += len(m.Header) + len(m.Footer)
		if IsSpecial(k) && len(m.Header)+len(m.Footer) > 0 {
			add(p, "Kopf und Fuß dieses Dokuments steuern die Angaben im Dokument selbst; Master-Elemente gibt es hier nicht.")
		}
		checkMasterDesign(m, p, add)
		for _, e := range append(append([]protocol.Element(nil), m.Header...), m.Footer...) {
			if e.Type == protocol.ElRepeat {
				add(p, "Ein Wiederholbereich gehört in den Inhalt, nicht in Kopf oder Fuß.")
			}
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
		if pg.When != "" {
			switch {
			case i == 0:
				add(p+".when", "Die erste Seite wird immer gedruckt und kann keine Bedingung haben.")
			case !PagesChoice(k):
				add(p+".when", "Eine Seitenbedingung gibt es nur bei Protokollen und Scheinen.")
			case !info.Catalog.has(pg.When):
				add(p+".when", "Die Bedingung „%s“ verweist auf nichts Bekanntes.", pg.When)
			}
		}
		checkElements(info, d.Format, margin, pg.Body, p+".body", add)
		checkRepeats(info, d, pg, p+".body", add)
	}
	if prof, ok := ProfileFor(k); ok {
		ids := map[string]bool{}
		each := func(els []protocol.Element, path string) {
			for i, e := range els {
				p := fmt.Sprintf("%s[%d]", path, i)
				checkDesignerFields(prof, e, p, add)
				if e.ID != "" {
					if ids[e.ID] {
						add(p+".id", "Die Kennung des Objekts kommt doppelt vor.")
					}
					ids[e.ID] = true
				}
			}
		}
		for i, m := range d.Masters {
			each(m.Header, fmt.Sprintf("masters[%d].header", i))
			each(m.Footer, fmt.Sprintf("masters[%d].footer", i))
		}
		for i, pg := range d.Pages {
			each(pg.Body, fmt.Sprintf("pages[%d].body", i))
		}
	}
	if n > maxObjects {
		add("pages", "Zu viele Objekte (%d, höchstens %d).", n, maxObjects)
	}
	return out
}

// slideLiveChecks: ein Live-Objekt ohne Kennung füllt die ganze Folie und steht allein (alte Folienarten des Infobildschirms).
// Live-Objekte und Messwerte mit Kennung (Designer, Paket 2) stehen frei auf der Fläche; je Folie höchstens MaxDataObjects.
func slideLiveChecks(d Definition, add func(string, string, ...any)) {
	legacy, data := 0, 0
	for pi, pg := range d.Pages {
		for i, e := range pg.Body {
			p := fmt.Sprintf("pages[%d].body[%d]", pi, i)
			switch e.Type {
			case protocol.ElLive:
				if e.ID == "" {
					legacy++
					continue
				}
				data++
				switch {
				case e.Live == nil:
					add(p+".live", "Dem Live-Objekt fehlt seine Art.")
				case !slices.Contains(EmbedLiveKinds, e.Live.Kind):
					add(p+".live.kind", "Diese Art von Live-Objekt gibt es auf einer frei gestalteten Folie nicht.")
				}
			case protocol.ElValue:
				data++
				checkValueSpec(e, p, add)
			}
		}
	}
	if data > MaxDataObjects {
		add("pages", "Zu viele Objekte mit Daten (%d, höchstens %d je Folie).", data, MaxDataObjects)
	}
	for _, m := range d.Masters {
		for _, e := range append(append([]protocol.Element(nil), m.Header...), m.Footer...) {
			if e.Type == protocol.ElLive || e.Type == protocol.ElValue {
				add("masters", "Ein Objekt mit Daten gehört in den Inhalt der Folie, nicht in Kopf oder Fuß.")
			}
		}
	}
	if legacy == 0 {
		return
	}
	l, ok := d.IsLiveSlide()
	if !ok {
		add("pages", "Ein Live-Objekt ohne Kennung füllt die ganze Folie aus und steht allein auf einer Seite.")
		return
	}
	if !slices.Contains(LiveKinds, l.Kind) {
		add("pages[0].body[0].live.kind", "Diese Art von Live-Objekt gibt es nicht.")
	}
	e := d.Pages[0].Body[0]
	if e.X != 0 || e.Y != 0 || e.W != d.Format.W || e.H != d.Format.H {
		add("pages[0].body[0]", "Das Live-Objekt füllt die ganze Folie aus.")
	}
}

func checkElements(info KindInfo, f Format, margin float64, els []protocol.Element, path string, add func(string, string, ...any)) {
	cat := info.Catalog
	contentW := f.W - 2*margin
	allowed := allowedElements
	if len(info.Elements) > 0 {
		allowed = info.Elements
	}
	owner := protocol.RepeatOf(els)
	for i, e := range els {
		cat := cat
		if j := owner[i]; j >= 0 { // im Wiederholbereich zählen auch die Spalten seiner Quelle
			cat = withColumns(cat, els[j].Source)
		}
		p := fmt.Sprintf("%s[%d]", path, i)
		if e.Type == ElPlanGrid && info.Class == ClassShift {
			continue // Größe und Lage bestimmt der Zeichner
		}
		if e.Live != nil && e.Type != protocol.ElLive {
			add(p+".live", "Nur ein Live-Objekt trägt Einstellungen einer Live-Art.")
		}
		if !slices.Contains(allowed, e.Type) && !(info.Size != nil && (e.Type == protocol.ElQR || e.Type == protocol.ElBarcode)) {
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
			if _, ok := cat.Fields[m[1]]; !ok && info.Size == nil {
				add(p+".text", "Den Platzhalter {%s} gibt es für %s nicht.", m[1], info.Label)
			}
		}
		if info.Size != nil { // Etiketten: die Felder der Art prüft der Etiketten-Designer
			continue
		}
		switch e.Type {
		case protocol.ElField, protocol.ElKPI:
			if _, ok := cat.Fields[e.Field]; !ok {
				add(p+".field", "Das Feld „%s“ gibt es nicht.", e.Field)
			}
		case protocol.ElClock:
			if !slices.Contains(ClockFormats, e.Field) {
				add(p+".field", "Dieses Format für Uhr oder Datum gibt es nicht.")
			}
		case protocol.ElQR:
			if isSlideInfo(info) && (strings.TrimSpace(e.Text) == "" || len([]rune(e.Text)) > MaxQRText) {
				add(p+".text", "Der Text des QR-Codes fehlt oder ist zu lang (höchstens %d Zeichen).", MaxQRText)
			}
		case protocol.ElImage:
			if isSlideInfo(info) && (e.Asset != "" || e.Field == "") { // Bild-Asset oder noch kein Bild gewählt
				if e.Asset != "" && e.Field != "" {
					add(p+".field", "Ein Bild ist entweder ein Bild-Asset oder das Firmenlogo.")
				}
				break
			}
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
		if e.When != "" && !cat.has(e.When) {
			add(p+".when", "Die Bedingung „%s“ verweist auf nichts Bekanntes.", e.When)
		}
		if e.Type == protocol.ElTable || e.Type == protocol.ElRepeat {
			checkGroup(cat, e, p, add)
		}
	}
}

// has: ist key ein Feld oder eine Tabelle des Katalogs (Ziel einer Bedingung)?
func (c Catalog) has(key string) bool {
	_, f := c.Fields[key]
	_, t := c.Tables[key]
	return f || t
}

// summable: die Spalten einer Quelle, deren Werte sich addieren lassen (Dauer, Menge).
var summable = map[string][]string{"times": {"duration"}, "parts": {"qty"}, "items": {"qty"}}

// SummableColumns: die Spalten der Quelle, für die es eine Zwischensumme gibt.
func SummableColumns(source string) []string { return summable[source] }

// checkGroup prüft Gruppierung und Zwischensumme einer Tabelle oder eines Wiederholbereichs.
func checkGroup(cat Catalog, e protocol.Element, p string, add func(string, string, ...any)) {
	if e.GroupBy != "" && !slices.Contains(cat.Tables[e.Source], e.GroupBy) {
		add(p+".group_by", "Die Spalte „%s“ gibt es in der Tabelle „%s“ nicht.", e.GroupBy, e.Source)
	}
	if e.GroupSum == "" {
		return
	}
	switch {
	case e.GroupBy == "":
		add(p+".group_sum", "Eine Zwischensumme braucht eine Gruppierung.")
	case !slices.Contains(SummableColumns(e.Source), e.GroupSum):
		add(p+".group_sum", "Die Spalte „%s“ lässt sich nicht summieren.", e.GroupSum)
	case e.Type == protocol.ElTable && !slices.ContainsFunc(e.Columns, func(c protocol.Column) bool { return c.Key == e.GroupSum }):
		add(p+".group_sum", "Die Summenspalte „%s“ steht nicht in den Spalten der Tabelle.", e.GroupSum)
	}
}

// MaxQRText: längster Text eines QR-Codes auf einer Folie (Zeichen).
const MaxQRText = 500

// Grenzen des Messwert-Objekts.
const (
	maxValueLabel   = 80
	maxValueUnit    = 20
	maxValueDecimal = 6
	maxValueStale   = 7 * 24 * 60
)

// ValueDirs: Richtung der Schwellen eines Messwerts: „above“ = ab dem Wert, „below“ = bis zum Wert (leer = above).
var ValueDirs = []string{"above", "below"}

// checkValueSpec prüft ein Messwert-Objekt: Quelle aus fester Liste, Kennungen als UUID, Zahlen in Grenzen. Ob die Quelle
// besteht und die Person sie sehen darf, prüft der Server beim Speichern und bei jedem Anzeigen.
func checkValueSpec(e protocol.Element, p string, add func(string, string, ...any)) {
	v := e.Value
	if e.ID == "" {
		add(p+".id", "Dem Messwert fehlt seine Kennung.")
	}
	if v == nil {
		add(p+".value", "Dem Messwert fehlt seine Quelle.")
		return
	}
	switch v.Src {
	case protocol.ValueSrcMeter, protocol.ValueSrcMapping:
		if v.Field != "" {
			add(p+".value.field", "Diese Quelle hat keine Messgröße.")
		}
	case protocol.ValueSrcMeasure:
		if !ValidAssetID(v.Field) {
			add(p+".value.field", "Die Messgröße ist ungültig.")
		}
	default:
		add(p+".value.src", "Diese Quelle für einen Messwert gibt es nicht.")
	}
	if !ValidAssetID(v.Ref) {
		add(p+".value.ref", "Die Quelle des Messwerts ist ungültig.")
	}
	if len([]rune(v.Label)) > maxValueLabel || strings.ContainsAny(v.Label, "\x00\r\n") || len([]rune(v.Unit)) > maxValueUnit || strings.ContainsAny(v.Unit, "\x00\r\n") {
		add(p+".value", "Bezeichnung oder Einheit sind zu lang oder enthalten unzulässige Zeichen.")
	}
	if v.Decimals < 0 || v.Decimals > maxValueDecimal {
		add(p+".value.decimals", "Die Nachkommastellen liegen zwischen 0 und %d.", maxValueDecimal)
	}
	if v.StaleMin < 0 || v.StaleMin > maxValueStale {
		add(p+".value.stale_min", "Die Zeit bis „veraltet“ liegt zwischen 0 und %d Minuten.", maxValueStale)
	}
	if v.Dir != "" && !slices.Contains(ValueDirs, v.Dir) {
		add(p+".value.dir", "Unbekannte Richtung der Schwellen.")
	}
	for _, f := range []*float64{v.Warn, v.Crit} {
		if f != nil && (math.IsNaN(*f) || math.IsInf(*f, 0) || math.Abs(*f) > 1e12) {
			add(p+".value", "Eine Schwelle ist keine gültige Zahl.")
		}
	}
}

// AllowedElements: die Elementarten, die ein Dokument enthalten darf (Auswahl im Editor).
func AllowedElements() []string { return append([]string(nil), allowedElements...) }

// ElementsFor: die Elementarten einer Dokumentart für den Editor. „live“ erscheint nie: Live-Objekte
// entstehen nur mit der Folienart des Infobildschirms. Für den Schichtplan kommt das Planraster dazu.
func ElementsFor(k Kind) []string {
	info, ok := Info(k)
	var out []string
	if !ok || len(info.Elements) == 0 {
		out = AllowedElements()
	} else {
		for _, t := range info.Elements {
			if t != protocol.ElLive && t != protocol.ElValue && t != protocol.ElQR {
				out = append(out, t)
			}
		}
	}
	if ok && info.Class == ClassShift {
		out = append(out, ElPlanGrid)
	}
	return out
}

// AllowedElementsFor: wie ElementsFor (Name aus D7).
func AllowedElementsFor(k Kind) []string { return ElementsFor(k) }
