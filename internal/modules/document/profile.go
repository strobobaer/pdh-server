package document

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"pdh/internal/modules/protocol"
)

// Profile des gemeinsamen Designers (Entwurf 2.3 und 3.1): Der Kern (web/static/ui/pdh-designer.js) kennt kein Wissen über
// Folie, Etikett oder Protokoll; ein Profil legt je Dokumentart fest, welche Einheit gilt, welche Objekttypen und
// Eigenschaften erlaubt sind und welche Ausgaben es gibt. Neue Objektarten brauchen einen Eintrag hier und einen Zeichner.

// Einheiten der Zeichenfläche.
const (
	UnitPercent = "percent" // Prozent der Folie, Schrift in Prozent der Breite
	UnitMM      = "mm"      // Millimeter der Seite
)

// Eigenschaften, die ein Profil für Objekte freigeben kann (Schlüssel der Eigenschaften-Leiste).
const (
	PropFont    = "font"
	PropColor   = "fg"
	PropBg      = "bg"
	PropLineH   = "line"
	PropVAlign  = "valign"
	PropBorder  = "border"
	PropRadius  = "radius"
	PropOpacity = "opacity"
	PropRot     = "rot"
	PropRuns    = "runs"
	PropAsset   = "asset"
	PropZ       = "z"
	PropLock    = "locked"
	PropHidden  = "hidden"
	PropName    = "name"
)

// Profile: Einstellungen des Designers für eine Dokumentart.
type Profile struct {
	Kind     Kind
	Label    string
	Unit     string
	Elements []string // erlaubte Objekttypen
	Props    []string // erlaubte Eigenschaften
	Rotation []int    // erlaubte Drehungen in Grad (leer = keine Drehung)
	Outputs  []string
	// EditorActive: ist der neue Editor für diese Art schon aktiv? Paket 0: nirgends (Prüfseite); die Profilpakete 1 bis 5
	// stellen je Art um. Solange es false ist, bleibt der alte Editor der Weg zum Gestalten.
	EditorActive bool
}

var commonProps = []string{PropZ, PropLock, PropHidden, PropName}

// ProfileFor liefert das Profil einer Dokumentart (false: unbekannte Art).
func ProfileFor(k Kind) (Profile, bool) {
	info, ok := Info(k)
	if !ok {
		return Profile{}, false
	}
	p := Profile{Kind: k, Label: info.Label, Unit: UnitMM, Outputs: append([]string(nil), info.Outputs...)}
	p.Elements = ElementsFor(k)
	switch {
	case k == KindSlide:
		p.Unit = UnitPercent
		p.EditorActive = true // Paket 1 (0.82.344): „Eigene Folie“ wird im Designer gestaltet
		// Paket 2 (0.82.350): Daten-Objekte (Live, Messwert) und QR-Code stehen frei auf der Fläche
		p.Elements = append(append([]string(nil), p.Elements...), protocol.ElImage, protocol.ElLive, protocol.ElValue, protocol.ElQR)
		p.Props = append([]string{PropFont, PropColor, PropBg, PropLineH, PropVAlign, PropBorder, PropRadius, PropOpacity, PropRuns, PropAsset}, commonProps...)
	case IsLabel(k):
		// Paket 3 (0.82.353): Etiketten werden im gemeinsamen Designer gestaltet; dazu Barcode (Code 128), Linie und Kasten
		p.EditorActive = true
		p.Elements = append(append([]string(nil), p.Elements...), protocol.ElQR, protocol.ElBarcode)
		p.Rotation = []int{0, 90, 180, 270}
		p.Props = append([]string{PropFont, PropRot, PropAsset, PropBorder}, commonProps...)
	case IsFill(k):
		// Paket 4 (0.82.355): Ausfüllformulare werden im gemeinsamen Designer gestaltet (Eingabeobjekte in.* auf der Fläche)
		p.EditorActive = true
		p.Props = append([]string{PropFont, PropColor, PropBg, PropBorder, PropAsset}, commonProps...)
	default:
		// Paket 5 (0.82.356): Protokolle, Scheine, Schichtplan und Mails werden im gemeinsamen Designer gestaltet
		// (Zeichenfläche für Protokolle und Scheine; Planraster-Skizze und Mailtext für Plan und Mail).
		p.EditorActive = true
		p.Props = append([]string{PropFont, PropColor, PropBg, PropBorder, PropAsset}, commonProps...)
	}
	slices.Sort(p.Elements)
	p.Elements = slices.Compact(p.Elements)
	return p, true
}

// Gestaltungsweisen im Designer für Paket 5.
const (
	DesignCanvas = "canvas" // Zeichenfläche: Protokolle und Scheine
	DesignPlan   = "plan"   // Schichtplan: Planraster-Skizze mit Schaltern
	DesignMail   = "mail"   // Mail: Betreff und Text mit Variablen
)

// DesignKind: wie eine Art im Designer gestaltet wird (DesignCanvas, DesignPlan, DesignMail); leer bei Folie, Etikett und Formular.
func DesignKind(k Kind) string {
	info, ok := Info(k)
	switch {
	case !ok:
		return ""
	case info.Class == ClassProtocol || IsForm(k) || info.Class == ClassLetterhead:
		return DesignCanvas
	case info.Class == ClassShift:
		return DesignPlan
	case info.Class == ClassMail:
		return DesignMail
	}
	return ""
}

// Profiles: die Profile aller Dokumentarten (Arten des Programms plus Folie) in fester Reihenfolge.
func Profiles() []Profile {
	var out []Profile
	for _, k := range append(Kinds(), KindSlide) {
		if p, ok := ProfileFor(k); ok {
			out = append(out, p)
		}
	}
	return out
}

// Schriften des Designers (Schlüssel aus fester Liste, wie die Textfolie seit 0.82.331): Systemschriften und die
// mitgelieferten protocol.BundledFonts. Dazu kommen importierte Schriften mit einer Kennung nach ImportFontRe.
var FontKeys = []string{"system", "arial", "verdana", "serif", "mono", "inter", "roboto"}

// ImportFontRe: Schlüssel einer importierten Schrift (Tabelle design_fonts). Ob es sie gibt, prüft der Server beim Speichern.
var ImportFontRe = regexp.MustCompile(`^f[0-9a-f]{12}$`)

// ValidFont: bekannter Schlüssel oder Form einer importierten Schrift.
func ValidFont(k string) bool { return slices.Contains(FontKeys, k) || ImportFontRe.MatchString(k) }

// Absatzarten eines Textobjekts (kein HTML: die Wiedergabe baut DOM-Knoten selbst).
var ParaKinds = []string{"p", "h1", "h2", "li", "ol"}

// Anpassungen eines Bildobjekts.
var ImageFits = []string{"contain", "cover", "fill"}

// Senkrechte Ausrichtung.
var VAligns = []string{"top", "middle", "bottom"}

var (
	hexColorRe = regexp.MustCompile(`^#[0-9a-f]{6}$`)
	objIDRe    = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	assetIDRe  = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// Grenzen der neuen Felder.
const (
	maxRuns    = 200
	maxRunText = 2000
	maxNameLen = 80
	maxAltLen  = 200
	maxBorderW = 20
	maxRadius  = 50
	maxLineH   = 4.0
	minLineH   = 0.5
	maxZ       = 1000
)

// ValidColor: nur #rrggbb in Kleinbuchstaben.
func ValidColor(c string) bool { return hexColorRe.MatchString(c) }

// ValidAssetID: Kennung eines Bild-Assets (UUID).
func ValidAssetID(id string) bool { return assetIDRe.MatchString(id) }

// checkDesignerFields prüft die neuen, optionalen Felder eines Objekts gegen das Profil. Alles nur Zahlen, Werte aus fester Liste,
// #rrggbb oder Text, der nie als HTML oder CSS ausgegeben wird.
func checkDesignerFields(p Profile, e protocol.Element, path string, add func(string, string, ...any)) {
	props := func(key string) bool { return slices.Contains(p.Props, key) }
	if e.ID != "" && !objIDRe.MatchString(e.ID) {
		add(path+".id", "Die Kennung des Objekts ist ungültig.")
	}
	if e.Name != "" && (len([]rune(e.Name)) > maxNameLen || strings.ContainsAny(e.Name, "\x00\r\n")) {
		add(path+".name", "Der Objektname ist ungültig oder zu lang.")
	}
	if e.Z != 0 && (e.Z < -maxZ || e.Z > maxZ) {
		add(path+".z", "Die Ebene liegt außerhalb des erlaubten Bereichs.")
	}
	if e.Rot != 0 && !slices.Contains(p.Rotation, e.Rot) {
		add(path+".rot", "Diese Drehung ist für %s nicht erlaubt.", p.Label)
	}
	if e.Locked && !props(PropLock) {
		add(path+".locked", "Sperren ist hier nicht vorgesehen.")
	}
	s := e.Style
	for _, c := range []struct{ name, v string }{{"fg", s.Fg}, {"bg", s.Bg}, {"border_color", s.BorderColor}} {
		if c.v != "" && !ValidColor(c.v) {
			add(path+".style."+c.name, "Farben werden nur als #rrggbb angegeben.")
		}
	}
	if s.Font != "" && !ValidFont(s.Font) {
		add(path+".style.font", "Diese Schriftart gibt es nicht.")
	}
	if s.LineH != 0 && (s.LineH < minLineH || s.LineH > maxLineH) {
		add(path+".style.line", "Der Zeilenabstand liegt außerhalb des erlaubten Bereichs.")
	}
	if s.VAlign != "" && !slices.Contains(VAligns, s.VAlign) {
		add(path+".style.valign", "Unbekannte senkrechte Ausrichtung.")
	}
	if s.BorderW < 0 || s.BorderW > maxBorderW || s.Radius < 0 || s.Radius > maxRadius {
		add(path+".style", "Randbreite oder Ecken liegen außerhalb des erlaubten Bereichs.")
	}
	if s.Opacity < 0 || s.Opacity > 100 {
		add(path+".style.opacity", "Die Transparenz liegt zwischen 0 und 100.")
	}
	if (s.Fg != "" && !props(PropColor)) || (s.Bg != "" && !props(PropBg)) || (s.Font != "" && !props(PropFont)) ||
		(s.LineH != 0 && !props(PropLineH)) || (s.VAlign != "" && !props(PropVAlign)) ||
		((s.BorderW != 0 || s.BorderColor != "") && !props(PropBorder)) || (s.Radius != 0 && !props(PropRadius)) ||
		(s.Opacity != 0 && !props(PropOpacity)) {
		add(path+".style", "Diese Eigenschaft ist für %s nicht vorgesehen.", p.Label)
	}
	if len(e.Runs) > 0 {
		if !props(PropRuns) {
			add(path+".runs", "Gestalteter Text ist für %s nicht vorgesehen.", p.Label)
		}
		if e.Type != protocol.ElText {
			add(path+".runs", "Nur ein Textobjekt hat gestalteten Text.")
		}
		if len(e.Runs) > maxRuns {
			add(path+".runs", "Zu viele Textabschnitte (höchstens %d).", maxRuns)
		}
		for i, r := range e.Runs {
			rp := fmt.Sprintf("%s.runs[%d]", path, i)
			if len(r.Text) > maxRunText || strings.ContainsRune(r.Text, 0) {
				add(rp+".text", "Der Textabschnitt ist zu lang oder enthält ein unzulässiges Zeichen.")
			}
			if r.Para != "" && !slices.Contains(ParaKinds, r.Para) {
				add(rp+".para", "Unbekannte Absatzart.")
			}
			if r.Fg != "" && !ValidColor(r.Fg) || r.Hl != "" && !ValidColor(r.Hl) {
				add(rp, "Farben werden nur als #rrggbb angegeben.")
			}
			if r.Size < 0 || r.Size > 60 {
				add(rp+".size", "Die Schriftgröße liegt außerhalb des erlaubten Bereichs.")
			}
		}
	}
	if e.Asset != "" {
		if !props(PropAsset) || (e.Type != protocol.ElImage && e.Type != protocol.ElQR) {
			add(path+".asset", "Ein Bild ist für dieses Objekt nicht vorgesehen.")
		}
		if !ValidAssetID(e.Asset) {
			add(path+".asset", "Die Bildkennung ist ungültig.")
		}
	}
	if e.Fit != "" && !slices.Contains(ImageFits, e.Fit) {
		add(path+".fit", "Unbekannte Bildanpassung.")
	}
	if len(e.Alt) > maxAltLen || strings.ContainsRune(e.Alt, 0) {
		add(path+".alt", "Der Alternativtext ist zu lang.")
	}
}

// checkMasterDesign prüft Hintergrund und Standardschrift eines Masters.
func checkMasterDesign(m Master, path string, add func(string, string, ...any)) {
	if m.Bg != "" && !ValidColor(m.Bg) {
		add(path+".bg", "Farben werden nur als #rrggbb angegeben.")
	}
	if m.Fg != "" && !ValidColor(m.Fg) {
		add(path+".fg", "Farben werden nur als #rrggbb angegeben.")
	}
	if m.Font != "" && !ValidFont(m.Font) {
		add(path+".font", "Diese Schriftart gibt es nicht.")
	}
	if m.BgAsset != "" && !ValidAssetID(m.BgAsset) {
		add(path+".bg_asset", "Die Bildkennung ist ungültig.")
	}
}

// UsesDesignerFields: trägt die Definition irgendein Feld des gemeinsamen Designers? (Zähler „im neuen Format“ im Arbeitsplatz.)
func UsesDesignerFields(d Definition) bool {
	any := func(els []protocol.Element) bool {
		for _, e := range els {
			if e.ID != "" || e.Z != 0 || e.Locked || e.Name != "" || e.Rot != 0 || len(e.Runs) > 0 || e.Asset != "" || e.Fit != "" ||
				e.Style.Fg != "" || e.Style.Bg != "" || e.Style.Font != "" || e.Style.LineH != 0 || e.Style.VAlign != "" ||
				e.Style.BorderW != 0 || e.Style.Radius != 0 || e.Style.Opacity != 0 {
				return true
			}
		}
		return false
	}
	for _, m := range d.Masters {
		if m.Bg != "" || m.Fg != "" || m.Font != "" || m.BgAsset != "" || any(m.Header) || any(m.Footer) {
			return true
		}
	}
	for _, pg := range d.Pages {
		if any(pg.Body) {
			return true
		}
	}
	return false
}
