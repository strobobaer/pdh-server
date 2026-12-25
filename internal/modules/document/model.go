// Package document: Dokumente mit Nummer, Revisionen und Freigabe (Dokumenten-Designer).
// Ohne Web und ohne Rechte; die liegen in internal/web/document_*.go und forms_rights.go.
package document

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"pdh/internal/modules/protocol"
)

// Kind ist die Dokumentart. Der Namensraum lässt Platz für weitere Arten (label.*, slide …).
type Kind string

const (
	KindProtocolMaintenance Kind = "protocol.maintenance"
	KindProtocolTime        Kind = "protocol.time"
	// KindSlide: Folie des Infobildschirms (Bildschirm, 16:9). Entweder ein Dokument mit einem einzigen
	// Live-Objekt, das die ganze Folie ausfüllt (die Folienarten des Infobildschirms), oder eine frei
	// gestaltete Folie aus Text, Linien, Kästen und Bild.
	KindSlide Kind = "slide"

	// Etikettenvorlagen (D5): eine Dokumentart je Etikettenart.
	KindLabelPart   Kind = "label.part"
	KindLabelAsset  Kind = "label.asset"
	KindLabelIT     Kind = "label.it"
	KindLabelKanban Kind = "label.kanban"
)

// SlideFormat169 ist das Folienformat 16:9 (Bezugsgröße 320 × 180 mm, wird vektorbasiert skaliert).
var SlideFormat169 = Format{Size: "16:9", Orientation: "L", W: 320, H: 180}

// SlideFormat43 ist das Folienformat 4:3.
var SlideFormat43 = Format{Size: "4:3", Orientation: "L", W: 240, H: 180}

// Format einer Seite in Millimetern.
type Format struct {
	Size        string  `json:"size"`        // A4
	Orientation string  `json:"orientation"` // P hoch, L quer
	W           float64 `json:"w"`
	H           float64 `json:"h"`
}

// A4Portrait ist das Format der Protokolle.
var A4Portrait = Format{Size: "A4", Orientation: "P", W: 210, H: 297}

// KindInfo beschreibt eine Dokumentart (Programmcode, keine Daten).
type KindInfo struct {
	Label           string
	Formats         []Format
	Outputs         []string
	ReleaseRequired bool
	ArchiveRequired bool
	Protocol        protocol.Kind
	Catalog         Catalog
	Class           string // ClassProtocol, ClassShift oder ClassMail; leer bei Folien, Etiketten und Scheinen
	// Scheinarten (D8): mitgelieferte Vorlage und Beispieldaten für die Vorschau; bei Protokollen nil.
	Builtin func() protocol.Template
	Sample  func(rows int) protocol.Data
	// Elements: erlaubte Objekttypen; leer = die Vorgabe der Protokolle (allowedElements).
	Elements []string
	// Size: freie Seitengröße in Millimetern (Etiketten); nil = nur die Formate aus Formats.
	Size *SizeLimits
}

// SizeLimits: erlaubte Seitengröße einer Art mit freiem Format.
type SizeLimits struct{ MinW, MaxW, MinH, MaxH float64 }

// LabelSize: Grenzen der Etiketten (wie im Etiketten-Designer seit 0.82.188).
var LabelSize = &SizeLimits{MinW: 20, MaxW: 210, MinH: 10, MaxH: 297}

var kinds = map[Kind]KindInfo{
	KindProtocolMaintenance: {Label: "Wartungsprotokoll", Formats: []Format{A4Portrait}, Outputs: []string{"pdf"},
		ReleaseRequired: true, ArchiveRequired: true, Protocol: protocol.KindMaintenance, Catalog: maintenanceCatalog(), Class: ClassProtocol},
	KindProtocolTime: {Label: "Zeitprotokoll", Formats: []Format{A4Portrait}, Outputs: []string{"pdf"},
		ReleaseRequired: true, ArchiveRequired: true, Protocol: protocol.KindTime, Catalog: timeCatalog(), Class: ClassProtocol},
	KindScheduleShift: {Label: "Schichtplan", Formats: []Format{FormatA4Landscape, FormatA3Landscape}, Outputs: []string{"pdf"},
		ReleaseRequired: true, Catalog: catalogOf(nil, map[string][]string{}), Class: ClassShift},
	KindMailProtocol: {Label: "Mail: Protokoll-Versand", Formats: []Format{A4Portrait}, Outputs: []string{"mail"},
		ReleaseRequired: true, Catalog: mailCatalog(KindMailProtocol), Class: ClassMail},
	KindMailGeneral: {Label: "Mail: Absender und Fußzeile", Formats: []Format{A4Portrait}, Outputs: []string{"mail"},
		ReleaseRequired: true, Catalog: mailCatalog(KindMailGeneral), Class: ClassMail},
	KindMailNotify: {Label: "Mail: Statusmeldung", Formats: []Format{A4Portrait}, Outputs: []string{"mail"},
		ReleaseRequired: true, Catalog: mailCatalog(KindMailNotify), Class: ClassMail},
	KindMailReset: {Label: "Mail: Passwort zurücksetzen", Formats: []Format{A4Portrait}, Outputs: []string{"mail"},
		ReleaseRequired: true, Catalog: mailCatalog(KindMailReset), Class: ClassMail},
	KindMailTest: {Label: "Mail: Testmail", Formats: []Format{A4Portrait}, Outputs: []string{"mail"},
		ReleaseRequired: true, Catalog: mailCatalog(KindMailTest), Class: ClassMail},
	KindSlide: {Label: "Folie", Formats: []Format{SlideFormat169, SlideFormat43}, Outputs: []string{"screen"},
		Catalog: slideCatalog(), Elements: slideElements},
}

// kindOrder: feste Reihenfolge (Nummern FB-0001 Wartung, FB-0002 Zeit; die Arten ab D7 bekommen ihre Nummer beim
// Anlegen). Folien und Etiketten stehen nicht darin: sie haben keine mitgelieferte Protokollvorlage und werden vom
// Infobildschirm bzw. vom Etiketten-Designer angelegt.
var kindOrder = []Kind{KindProtocolMaintenance, KindProtocolTime, KindScheduleShift, KindMailProtocol, KindMailGeneral, KindMailNotify, KindMailReset, KindMailTest}

// LabelKinds: die Etikettenarten in der Reihenfolge der Liste im Etiketten-Designer.
var LabelKinds = []Kind{KindLabelPart, KindLabelAsset, KindLabelIT, KindLabelKanban}

func init() {
	for k, l := range map[Kind]string{KindLabelPart: "Etikett: Lagerplatz", KindLabelAsset: "Etikett: Anlage", KindLabelIT: "Etikett: IT", KindLabelKanban: "Etikett: Kanban-Karte"} {
		kinds[k] = KindInfo{Label: l, Outputs: []string{"pdf", "zpl", "dymo", "screen"}, Size: LabelSize}
	}
}

// IsLabel: Etikettenvorlage (Dokumentart label.*).
func IsLabel(k Kind) bool { return strings.HasPrefix(string(k), "label.") }

// LabelKindOf: die Etikettenart (part, asset, it, kanban) einer Dokumentart; leer, wenn es keine Etikettenart ist.
func LabelKindOf(k Kind) string {
	if !IsLabel(k) {
		return ""
	}
	return strings.TrimPrefix(string(k), "label.")
}

// Info der Art; false, wenn es sie nicht gibt.
func Info(k Kind) (KindInfo, bool) { i, ok := kinds[k]; return i, ok }

// Kinds: alle Arten in fester Reihenfolge.
func Kinds() []Kind {
	return append(append(append(append(append([]Kind(nil), kindOrder...), formKindOrder...), fillKindOrder...), LabelKinds...), LetterheadKinds...)
}

// KindOfProtocol: die Dokumentart zu einer Protokollart.
func KindOfProtocol(k protocol.Kind) Kind {
	for _, dk := range kindOrder {
		if kinds[dk].Protocol == k {
			return dk
		}
	}
	return ""
}

// HeaderSpec: Dokumentenkopf (Entwurf Abschnitt 6): iso, compact oder off.
type HeaderSpec struct {
	Style  string   `json:"style"`
	Fields []string `json:"fields,omitempty"`
}

// Header-Stile und die Felder, die der Kopf zeigen kann (feste Reihenfolge).
const (
	HeaderOff     = "off"
	HeaderISO     = "iso"
	HeaderCompact = "compact"
)

// HeaderFields: Felder des Dokumentenkopfs in fester Reihenfolge.
var HeaderFields = []string{"doc_number", "doc_rev", "doc_state", "doc_created", "doc_reviewed", "doc_released", "doc_valid_from", "doc_scope"}

// Master: Kopf, Fuß und Ränder, die mehrere Seiten teilen.
type Master struct {
	Key     string             `json:"key"`
	Margin  float64            `json:"margin"`
	HeaderH float64            `json:"header_h"`
	FooterH float64            `json:"footer_h"`
	Header  []protocol.Element `json:"header"`
	Footer  []protocol.Element `json:"footer"`
	// Gemeinsamer Designer (optional): Hintergrundfarbe, Standard-Schriftfarbe und -schriftart, Hintergrundbild (Asset).
	// So setzt eine Folie „schwarz mit Hellgrau“ einmal für alle Objekte.
	Bg      string `json:"bg,omitempty"`
	Fg      string `json:"fg,omitempty"`
	Font    string `json:"font,omitempty"`
	BgAsset string `json:"bg_asset,omitempty"`
}

// Page: Inhalt einer Seitenart.
type Page struct {
	Master string             `json:"master"`
	Body   []protocol.Element `json:"body"`
}

// Definition ist der Inhalt einer Revision (Schema 1).
type Definition struct {
	Schema  int        `json:"schema"`
	Format  Format     `json:"format"`
	Outputs []string   `json:"outputs,omitempty"`
	Header  HeaderSpec `json:"doc_header"`
	Masters []Master   `json:"masters"`
	Pages   []Page     `json:"pages"`
	Locked  []string   `json:"locked,omitempty"`
	Plan    *PlanSpec  `json:"plan,omitempty"` // nur Schichtplan (Sonderobjekt „Planraster“)
	Mail    *MailSpec  `json:"mail,omitempty"` // nur Mail-Vorlagen
	Fill    *FillSpec  `json:"fill,omitempty"` // nur Ausfüllformulare (D9a)
	// Firmenweiter Kopf und Fuß: leer = Firmenkopf (freigegebener Stand), "own" = der des Dokuments, "none" = ohne.
	HeadMode string `json:"head_mode,omitempty"`
	FootMode string `json:"foot_mode,omitempty"`
}

const standardMaster = "standard"

// FromProtocolTemplate wandelt eine Protokoll-Vorlage in eine Definition: ein Master „standard“,
// eine Seite, A4 hoch, Dokumentenkopf aus.
func FromProtocolTemplate(t protocol.Template) Definition {
	return Definition{
		Schema: 1, Format: A4Portrait, Outputs: []string{"pdf"}, Header: HeaderSpec{Style: HeaderOff}, HeadMode: t.HeadMode, FootMode: t.FootMode,
		Masters: []Master{{Key: standardMaster, Margin: t.Margin, HeaderH: t.HeaderH, FooterH: t.FooterH,
			Header: nz(t.Header), Footer: nz(t.Footer)}},
		Pages: []Page{{Master: standardMaster, Body: nz(t.Body)}},
	}
}

func nz(e []protocol.Element) []protocol.Element {
	if e == nil {
		return []protocol.Element{}
	}
	return e
}

// ProtocolTemplate liefert die Vorlage für den Protokoll-Zeichner (erster Master, erste Seite).
func (d Definition) ProtocolTemplate(key string, k protocol.Kind, name string) (protocol.Template, error) {
	if len(d.Masters) == 0 || len(d.Pages) == 0 {
		return protocol.Template{}, errors.New("die Definition hat keinen Master oder keine Seite")
	}
	m := d.Masters[0]
	for _, mm := range d.Masters {
		if mm.Key == d.Pages[0].Master {
			m = mm
		}
	}
	header, headerH, docH := m.Header, m.HeaderH, 0.0
	if h, ok := docHeaderHeight[d.Header.Style]; ok {
		// Dokumentenkopf: eigener Block ganz oben, der bisherige Kopf rückt darunter.
		style := protocol.Style{}
		if d.Header.Style == HeaderCompact {
			style.Align = "compact"
		}
		header = []protocol.Element{{Type: protocol.ElDocHeader, X: 0, Y: 0, W: 210 - 2*m.Margin, H: h, Style: style}}
		for _, e := range m.Header {
			e.Y += h + 2
			header = append(header, e)
		}
		headerH += h + 2
		docH = h
	}
	return protocol.Template{Key: key, Kind: k, Name: name, Margin: m.Margin, HeaderH: headerH, FooterH: m.FooterH,
		Header: header, Body: d.Pages[0].Body, Footer: m.Footer,
		HeadMode: d.HeadMode, FootMode: d.FootMode, DocHeaderH: docH, Landscape: d.Format.Orientation == "L"}, nil
}

// docHeaderHeight: Höhe des Dokumentenkopfs je Stil in mm.
var docHeaderHeight = map[string]float64{HeaderISO: 24, HeaderCompact: 8}

// Canonical: kanonische Form (Go-Typ als JSON, feste Feldreihenfolge). Der Fingerabdruck wird nie
// über den Datenbanktext gerechnet, weil jsonb Schlüssel umordnet.
func Canonical(d Definition) ([]byte, error) {
	b, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	if bytes.Contains(b, []byte(`\u0000`)) {
		return nil, errors.New("die Definition enthält ein Nullzeichen")
	}
	return b, nil
}

// Fingerprint: SHA-256 (hex) über Canonical.
func Fingerprint(d Definition) (string, error) {
	b, err := Canonical(d)
	if err != nil {
		return "", err
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:]), nil
}

// Decode liest eine Definition. Das alte Protokoll-Template-JSON (Schlüssel header/body/footer
// statt masters) wird dabei umgewandelt.
func Decode(raw []byte) (Definition, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return Definition{}, fmt.Errorf("definition lesen: %w", err)
	}
	if _, has := probe["masters"]; !has {
		if _, has := probe["body"]; has {
			var t protocol.Template
			if err := json.Unmarshal(raw, &t); err != nil {
				return Definition{}, fmt.Errorf("vorlage lesen: %w", err)
			}
			return FromProtocolTemplate(t), nil
		}
	}
	var d Definition
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return Definition{}, fmt.Errorf("definition lesen: %w", err)
	}
	return d, nil
}

var patternRe = regexp.MustCompile(`^([A-Z0-9-]{0,10})\{(0{3,6})\}$`)

// DefaultNumberPattern der Dokumentnummern.
const DefaultNumberPattern = "FB-{0000}"

// ValidPattern: Präfix aus Großbuchstaben, Ziffern und Bindestrich, dann {000…} mit 3 bis 6 Nullen.
func ValidPattern(p string) bool { return patternRe.MatchString(p) }

// FormatNumber setzt die laufende Nummer in das Muster ein.
func FormatNumber(pattern string, n int) (string, error) {
	m := patternRe.FindStringSubmatch(pattern)
	if m == nil {
		return "", errors.New("ungültiges Nummernmuster")
	}
	return fmt.Sprintf("%s%0*d", m[1], len(m[2]), n), nil
}

// Series: Nummernreihe eines Musters (das Präfix, damit Musterwechsel eine neue Reihe beginnen).
func Series(pattern string) string {
	m := patternRe.FindStringSubmatch(pattern)
	if m == nil || strings.TrimRight(m[1], "-") == "" {
		return "FB"
	}
	return strings.TrimRight(m[1], "-")
}
