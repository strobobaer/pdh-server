package document

// Ausfüllformulare (D9a): die Dokumentart form.fill. Die Vorlage beschreibt Eingabeobjekte (Text, Zahl, Datum, Auswahl,
// Haken, Foto, Unterschrift, Bezug) und legt fest, ob das Formular einen Bezug zu einer Anlage, einem Messmittel,
// einer Person, einem Lagerort oder einem Vorgang haben muss, darf oder nicht haben soll. Das Eingabeschema ist Teil der
// Definition der Revision (kanonisches JSON) und damit im Fingerabdruck der freigegebenen Revision. Das Ausfüllen selbst
// (Instanzen, Antworten, Abgabe) kommt mit D9b.

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"pdh/internal/modules/protocol"
)

// KindFormFill: Ausfüllformular (von Hand am Bildschirm auszufüllen).
const KindFormFill Kind = "form.fill"

// fillKindOrder: die Arten für Ausfüllformulare. Sie haben keine mitgelieferte Vorlage (kein Eintrag in formKindOrder,
// sonst legte EnsureFormDocuments ein Firmendokument aus einer nicht vorhandenen Vorlage an).
var fillKindOrder = []Kind{KindFormFill}

// Bezugsarten eines Ausfüllformulars (Schlüssel in FillSpec.Refs) und ihre Modi.
const (
	RefAsset   = "asset"
	RefGauge   = "gauge"
	RefPerson  = "person"
	RefStorage = "storage"
	RefRecord  = "record"

	RefNone     = "none"
	RefAllowed  = "allowed"
	RefRequired = "required"
)

// FillRefKinds: die Bezugsarten in fester Reihenfolge.
var FillRefKinds = []string{RefAsset, RefGauge, RefPerson, RefStorage, RefRecord}

// FillRefModes: die Modi je Bezugsart.
var FillRefModes = []string{RefNone, RefAllowed, RefRequired}

// inputRefKinds: Ziele eines Eingabeobjekts „Bezug“ (in.ref).
var inputRefKinds = []string{RefAsset, RefGauge, "part", RefPerson, RefStorage}

// FillSpec: Einstellungen eines Ausfüllformulars.
type FillSpec struct {
	// Refs: Bezug des ganzen Formulars je Art (none, allowed, required); fehlt eine Art, gilt „none“.
	Refs map[string]string `json:"refs,omitempty"`
}

// RefMode: der Modus einer Bezugsart; leer oder unbekannt = none.
func (f *FillSpec) RefMode(kind string) string {
	if f == nil {
		return RefNone
	}
	if m, ok := f.Refs[kind]; ok && slices.Contains(FillRefModes, m) {
		return m
	}
	return RefNone
}

// DefaultFillDefinition: Ausgangsfassung eines neuen Ausfüllformulars (Titel und ein Textfeld).
func DefaultFillDefinition() Definition {
	return Definition{Schema: 1, Format: A4Portrait, Outputs: []string{"pdf"}, Header: HeaderSpec{Style: HeaderOff},
		Masters: []Master{{Key: standardMaster, Margin: 15, Header: nz(nil), Footer: nz(nil)}},
		Pages: []Page{{Master: standardMaster, Body: []protocol.Element{
			{Type: protocol.ElText, Text: "{doc_name}", X: 0, Y: 0, W: 180, H: 8, Style: protocol.Style{Size: 14, Bold: true}},
			{Type: protocol.ElInText, X: 0, Y: 14, W: 180, H: 8, Input: &protocol.Input{Key: "bemerkung", Label: "Bemerkung"}},
		}}},
		Fill: &FillSpec{Refs: map[string]string{}}}
}

func init() {
	els := append(append([]string(nil), allowedElements...), protocol.InputTypes...)
	kinds[KindFormFill] = KindInfo{Label: "Ausfüllformular", Formats: []Format{A4Portrait, FormatA4Landscape}, Outputs: []string{"pdf"},
		ReleaseRequired: true, Catalog: catalogOf(map[string]string{"subject": "Überschrift"}, map[string][]string{}), Elements: els,
		Class: ClassFill, Sample: func(int) protocol.Data {
			return protocol.Data{Fields: map[string]string{"title": "Beispiel", "date": "01.02.2027"}, Tables: map[string]protocol.Table{}}
		}}
}

// ClassFill: Klasse der Ausfüllformulare.
const ClassFill = "fill"

// IsFill: Ausfüllformular?
func IsFill(k Kind) bool { return k == KindFormFill }

var (
	inputKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	showOps    = []string{"eq", "ne", "set", "unset"}
)

// Grenzen des Eingabeschemas.
const (
	MaxInputs       = 200
	maxInputLabel   = 200
	maxInputHelp    = 500
	maxInputUnit    = 20
	maxInputOptions = 50
	maxOptionLen    = 80
	maxPhotoCount   = 10
	maxShowValue    = 80
)

// FillInputs: die Eingabeobjekte der Definition in der Reihenfolge der Seiten (Kopf und Fuß der Master tragen keine).
func FillInputs(d Definition) []protocol.Input {
	var out []protocol.Input
	for _, pg := range d.Pages {
		for _, e := range pg.Body {
			if protocol.IsInput(e.Type) && e.Input != nil {
				out = append(out, *e.Input)
			}
		}
	}
	return out
}

// InputEntry: ein Eingabeobjekt samt Objekttyp (für das Schema).
type InputEntry struct {
	Type string `json:"type"`
	protocol.Input
}

// FillSchema: das Eingabeschema einer Definition (Objekttyp, Beschreibung, Reihenfolge) und die Bezugs-Einstellungen.
type FillSchema struct {
	Refs   map[string]string `json:"refs"`
	Inputs []InputEntry      `json:"inputs"`
}

// SchemaOf liest das Eingabeschema aus der Definition. Es steckt schon in der Definition (und damit im Fingerabdruck der
// Revision); diese Sicht ist für die Ausfüllseite (D9b) und die Prüfung der Antworten gedacht.
func SchemaOf(d Definition) FillSchema {
	s := FillSchema{Refs: map[string]string{}, Inputs: []InputEntry{}}
	for _, k := range FillRefKinds {
		s.Refs[k] = d.Fill.RefMode(k)
	}
	for _, pg := range d.Pages {
		for _, e := range pg.Body {
			if protocol.IsInput(e.Type) && e.Input != nil {
				s.Inputs = append(s.Inputs, InputEntry{Type: e.Type, Input: *e.Input})
			}
		}
	}
	return s
}

// SchemaJSON: das Schema als kanonisches JSON (feste Feldreihenfolge, Go-Typ).
func SchemaJSON(d Definition) ([]byte, error) { return json.Marshal(SchemaOf(d)) }

// validateFill prüft Eingabeobjekte und Bezugs-Einstellungen. Nur Ausfüllformulare dürfen sie haben.
func validateFill(k Kind, d Definition, add func(string, string, ...any)) {
	if !IsFill(k) {
		if d.Fill != nil {
			add("fill", "Dieses Dokument hat keine Angaben für ein Ausfüllformular.")
		}
		for i, pg := range d.Pages {
			for j, e := range pg.Body {
				if e.Input != nil {
					add(fmt.Sprintf("pages[%d].body[%d].input", i, j), "Eingabefelder gibt es nur in Ausfüllformularen.")
				}
			}
		}
		return
	}
	if d.Fill != nil {
		for key, mode := range d.Fill.Refs {
			if !slices.Contains(FillRefKinds, key) {
				add("fill.refs", "Den Bezug „%s“ gibt es nicht.", key)
			}
			if !slices.Contains(FillRefModes, mode) {
				add("fill.refs."+key, "Der Modus „%s“ ist unbekannt (erlaubt: none, allowed, required).", mode)
			}
		}
	}
	// Master tragen keine Eingabeobjekte
	for i, m := range d.Masters {
		for j, e := range append(append([]protocol.Element(nil), m.Header...), m.Footer...) {
			if protocol.IsInput(e.Type) || e.Input != nil {
				add(fmt.Sprintf("masters[%d][%d]", i, j), "Eingabefelder gehören in den Inhalt, nicht in Kopf oder Fuß.")
			}
		}
	}
	seen := map[string]string{} // Schlüssel -> Typ
	n := 0
	for i, pg := range d.Pages {
		for j, e := range pg.Body {
			p := fmt.Sprintf("pages[%d].body[%d]", i, j)
			isIn := protocol.IsInput(e.Type)
			switch {
			case isIn && e.Input == nil:
				add(p+".input", "Dem Eingabefeld fehlt seine Beschreibung.")
				continue
			case !isIn && e.Input != nil:
				add(p+".input", "Nur ein Eingabefeld trägt eine Beschreibung.")
				continue
			case !isIn:
				continue
			}
			n++
			in := e.Input
			ip := p + ".input"
			if !inputKeyRe.MatchString(in.Key) {
				add(ip+".key", "Die Schlüsselkennung „%s“ ist ungültig (Kleinbuchstaben, Ziffern und _, mit einem Buchstaben beginnen, höchstens 40 Zeichen).", in.Key)
			} else if _, dup := seen[in.Key]; dup {
				add(ip+".key", "Die Schlüsselkennung „%s“ gibt es schon.", in.Key)
			}
			label := strings.TrimSpace(in.Label)
			if label == "" || utf8.RuneCountInString(in.Label) > maxInputLabel || strings.ContainsAny(in.Label, "\x00\r\n") {
				add(ip+".label", "Die Beschriftung fehlt oder ist zu lang (höchstens %d Zeichen, eine Zeile).", maxInputLabel)
			}
			if utf8.RuneCountInString(in.Help) > maxInputHelp || strings.ContainsRune(in.Help, 0) {
				add(ip+".help", "Der Hilfetext ist zu lang (höchstens %d Zeichen).", maxInputHelp)
			}
			checkInputKind(e.Type, in, ip, add)
			if s := in.ShowIf; s != nil {
				typ, known := seen[s.Key]
				switch {
				case !known:
					add(ip+".show_if", "Die Bedingung verweist auf „%s“; das Feld muss weiter oben stehen.", s.Key)
				case typ == protocol.ElInPhoto || typ == protocol.ElInSign:
					add(ip+".show_if", "Eine Bedingung kann sich nicht auf ein Foto oder eine Unterschrift beziehen.")
				}
				if !slices.Contains(showOps, s.Op) {
					add(ip+".show_if", "Die Bedingung „%s“ gibt es nicht (eq, ne, set, unset).", s.Op)
				}
				if utf8.RuneCountInString(s.Value) > maxShowValue || strings.ContainsRune(s.Value, 0) {
					add(ip+".show_if", "Der Vergleichswert ist zu lang.")
				}
			}
			if in.Key != "" {
				seen[in.Key] = e.Type
			}
			// ein Eingabefeld ohne Pflicht darf keine Pflicht-Bedingung unterlaufen: bedingte Felder sind nie Pflicht ohne Sicht;
			// das prüft D9b zur Laufzeit (nur sichtbare Pflichtfelder zählen).
		}
	}
	if n > MaxInputs {
		add("pages", "Zu viele Eingabefelder (%d, höchstens %d).", n, MaxInputs)
	}
}

func checkInputKind(t string, in *protocol.Input, p string, add func(string, string, ...any)) {
	// Felder, die zu einer anderen Art gehören, bleiben leer: sonst stünden nie benutzte Angaben im Fingerabdruck.
	misfit := func(name string, set bool) {
		if set {
			add(p+"."+name, "Die Angabe „%s“ passt nicht zu diesem Eingabefeld.", name)
		}
	}
	misfit("multiline", in.Multiline && t != protocol.ElInText)
	misfit("unit", in.Unit != "" && t != protocol.ElInNumber)
	misfit("min", in.Min != nil && t != protocol.ElInNumber)
	misfit("max", in.Max != nil && t != protocol.ElInNumber)
	misfit("options", len(in.Options) > 0 && t != protocol.ElInChoice)
	misfit("multi", in.Multi && t != protocol.ElInChoice)
	misfit("ref", in.Ref != "" && t != protocol.ElInRef)
	misfit("max_photos", in.MaxPhotos != 0 && t != protocol.ElInPhoto)
	misfit("counter", in.Counter && t != protocol.ElInSign)
	switch t {
	case protocol.ElInNumber:
		if utf8.RuneCountInString(in.Unit) > maxInputUnit || strings.ContainsAny(in.Unit, "\x00\r\n") {
			add(p+".unit", "Die Einheit ist zu lang (höchstens %d Zeichen).", maxInputUnit)
		}
		if in.Min != nil && in.Max != nil && *in.Min > *in.Max {
			add(p+".min", "Das Minimum ist größer als das Maximum.")
		}
	case protocol.ElInChoice:
		if len(in.Options) < 1 || len(in.Options) > maxInputOptions {
			add(p+".options", "Eine Auswahl braucht 1 bis %d Einträge.", maxInputOptions)
		}
		seen := map[string]bool{}
		for _, o := range in.Options {
			if strings.TrimSpace(o) == "" || utf8.RuneCountInString(o) > maxOptionLen || strings.ContainsAny(o, "\x00\r\n") || seen[o] {
				add(p+".options", "Ein Eintrag der Auswahl ist leer, zu lang (höchstens %d Zeichen) oder doppelt.", maxOptionLen)
				break
			}
			seen[o] = true
		}
	case protocol.ElInPhoto:
		if in.MaxPhotos < 1 || in.MaxPhotos > maxPhotoCount {
			add(p+".max_photos", "Die Zahl der Fotos liegt zwischen 1 und %d.", maxPhotoCount)
		}
	case protocol.ElInRef:
		if !slices.Contains(inputRefKinds, in.Ref) {
			add(p+".ref", "Das Bezugsziel „%s“ gibt es nicht.", in.Ref)
		}
	}
}

// NewInput: ein neues Eingabeobjekt mit sinnvollen Vorgaben (Schlüsselkennung nummeriert, damit sie eindeutig ist).
func NewInput(t string, taken map[string]bool) protocol.Input {
	base := map[string]string{
		protocol.ElInText: "text", protocol.ElInNumber: "zahl", protocol.ElInDate: "datum", protocol.ElInChoice: "auswahl",
		protocol.ElInCheck: "haken", protocol.ElInPhoto: "foto", protocol.ElInSign: "unterschrift", protocol.ElInRef: "bezug",
	}[t]
	if base == "" {
		base = "feld"
	}
	key := base
	for i := 2; taken[key]; i++ {
		key = fmt.Sprintf("%s_%d", base, i)
	}
	in := protocol.Input{Key: key, Label: map[string]string{
		protocol.ElInText: "Text", protocol.ElInNumber: "Zahl", protocol.ElInDate: "Datum", protocol.ElInChoice: "Auswahl",
		protocol.ElInCheck: "Haken", protocol.ElInPhoto: "Foto", protocol.ElInSign: "Unterschrift", protocol.ElInRef: "Bezug",
	}[t]}
	switch t {
	case protocol.ElInChoice:
		in.Options = []string{"Ja", "Nein"}
	case protocol.ElInPhoto:
		in.MaxPhotos = 1
	case protocol.ElInRef:
		in.Ref = RefAsset
	}
	return in
}
