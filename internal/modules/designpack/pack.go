// Package designpack: das Dateiformat „PDH-Designpaket“ (JSON) zum Weitergeben von Folien, Bausteinen und Formatvorlagen
// zwischen zwei PDH. Es enthält nur Daten: keine Skripte, kein HTML, keine Verweise nach außen. Beim Lesen wird nichts
// geglaubt: unbekannte Felder, falsche Prüfsummen und alles über den Grenzen werden abgelehnt.
package designpack

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"  // Maße der Bilder
	_ "image/jpeg" // Maße der Bilder
	_ "image/png"  // Maße der Bilder
	"io"
	"slices"
	"strings"
	"unicode"

	_ "golang.org/x/image/webp" // Maße der Bilder

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// Schema: Kennung des Formats.
const Schema = "pdh-designpaket/1"

// Grenzen einer Datei.
const (
	MaxBytes      = 20 << 20 // ganze Datei
	MaxImages     = 20
	MaxImageBytes = 12 << 20   // alle Bilder zusammen
	MaxPixels     = 40_000_000 // je Bild, ausgepackt
	MaxBlocks     = 30
	MaxStyles     = 50
	MaxObjects    = 60 // je Baustein
	maxName       = 80
	maxDefItems   = 20_000 // Einträge der Folie; ebenso viele für alle Bausteine zusammen (document.Items)
)

// Meldungen für Anwender.
var (
	ErrSize     = errors.New("Die Datei ist leer oder größer als 20 MB.")
	ErrFormat   = errors.New("Das ist kein Designpaket des PDH.")
	ErrVersion  = errors.New("Dieses Designpaket stammt aus einer neueren Fassung des PDH.")
	ErrChecksum = errors.New("Die Prüfsumme stimmt nicht: Die Datei ist beschädigt oder wurde verändert.")
	ErrEmpty    = errors.New("Das Designpaket enthält nichts zum Übernehmen.")
	ErrImage    = errors.New("Ein Bild im Designpaket ist beschädigt, zu groß oder kein PNG, JPEG, GIF oder WebP.")
	ErrImageRef = errors.New("Das Designpaket verweist auf ein Bild, das nicht darin liegt.")
)

// Pack: Inhalt einer Datei. Template ist eine Folie; Bausteine und Formatvorlagen sind für die gemeinsame Bibliothek.
type Pack struct {
	Schema   string          `json:"schema"`
	Name     string          `json:"name"`
	Template json.RawMessage `json:"template,omitempty"`
	Blocks   []Block         `json:"blocks,omitempty"`
	Styles   []Style         `json:"styles,omitempty"`
	Images   []Image         `json:"images,omitempty"`
	Checksum string          `json:"checksum"`

	def *document.Definition
}

// Block: eine Gruppe von Objekten.
type Block struct {
	Name     string             `json:"name"`
	Elements []protocol.Element `json:"elements"`
	Images   []Image            `json:"images,omitempty"` // nur in der Bibliothek: der Baustein trägt seine Bilder selbst
}

// Style: Formatvorlage für ein Textobjekt.
type Style struct {
	Name  string         `json:"name"`
	Style protocol.Style `json:"style"`
}

// Image: ein Bild mit Prüfsumme; ID ist die Kennung, unter der die Objekte darauf zeigen.
type Image struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	SHA256 string `json:"sha256"`
	Data   []byte `json:"data"`
}

// NewImage: Bild mit Prüfsumme.
func NewImage(id, name string, data []byte) Image {
	s := sha256.Sum256(data)
	return Image{ID: id, Name: name, SHA256: hex.EncodeToString(s[:]), Data: data}
}

// Definition: die Folie der Datei (nil = keine). Erst nach Read oder Build gesetzt.
func (p *Pack) Definition() *document.Definition { return p.def }

// rawPack: die Datei, bevor ihr Inhalt ausgepackt ist. Die Felder heißen wie in Pack.
type rawPack struct {
	Schema   string          `json:"schema"`
	Name     string          `json:"name"`
	Template json.RawMessage `json:"template,omitempty"`
	Blocks   json.RawMessage `json:"blocks,omitempty"`
	Styles   json.RawMessage `json:"styles,omitempty"`
	Images   json.RawMessage `json:"images,omitempty"`
	Checksum string          `json:"checksum"`
}

// sum: Prüfsumme über die Datei ohne Leerraum und ohne das Feld checksum.
func (p rawPack) sum() (string, error) {
	p.Checksum = ""
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:]), nil
}

// Build prüft den Inhalt und schreibt die Datei.
func Build(name string, def *document.Definition, blocks []Block, styles []Style, images []Image) ([]byte, error) {
	p := Pack{Schema: Schema, Name: Clean(name), Blocks: blocks, Styles: styles, Images: images}
	if p.Name == "" {
		p.Name = "Folie"
	}
	if def != nil {
		raw, err := document.Canonical(*def)
		if err != nil {
			return nil, err
		}
		p.Template = raw
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	raw, err := p.seal()
	if err != nil {
		return nil, err
	}
	if _, err := Read(raw); err != nil { // was sich nicht wieder einlesen ließe, wird gar nicht erst ausgegeben
		return nil, err
	}
	return raw, nil
}

// seal schreibt die Datei mit Prüfsumme.
func (p Pack) seal() ([]byte, error) {
	p.Checksum = ""
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	var rp rawPack
	if err := json.Unmarshal(b, &rp); err != nil {
		return nil, err
	}
	if p.Checksum, err = rp.sum(); err != nil {
		return nil, err
	}
	return json.MarshalIndent(p, "", " ")
}

// strict liest genau einen JSON-Wert ohne unbekannte Felder.
func strict(raw []byte, to any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(to); err != nil {
		return ErrFormat
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) { // nichts dahinter
		return ErrFormat
	}
	return nil
}

var errTooMany = errors.New("Das Designpaket enthält zu viele Einträge.")

// Read liest und prüft eine Datei. Zuerst bleibt der Inhalt roh: Erst wenn Anzahl und Prüfsumme stimmen, wird er ausgepackt.
func Read(raw []byte) (*Pack, error) {
	if len(raw) == 0 || len(raw) > MaxBytes {
		return nil, ErrSize
	}
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	var probe struct {
		Schema string `json:"schema"`
	}
	if json.Unmarshal(raw, &probe) != nil || !strings.HasPrefix(probe.Schema, "pdh-designpaket/") {
		return nil, ErrFormat
	}
	if probe.Schema != Schema {
		return nil, ErrVersion
	}
	var rp rawPack
	if err := strict(raw, &rp); err != nil {
		return nil, err
	}
	// Bilder und Formatvorlagen: je Eintrag höchstens zwei verschachtelte Objekte und ein Listenglied
	for _, c := range []struct {
		raw json.RawMessage
		max int
	}{{rp.Template, maxDefItems}, {rp.Blocks, maxDefItems}, {rp.Styles, 4 * MaxStyles}, {rp.Images, 4 * MaxImages}} {
		if document.Items(c.raw) > c.max {
			return nil, errTooMany
		}
	}
	if want, err := rp.sum(); err != nil || rp.Checksum != want {
		return nil, ErrChecksum
	}
	p := Pack{Schema: rp.Schema, Name: rp.Name, Template: rp.Template, Checksum: rp.Checksum}
	for _, c := range []struct {
		raw json.RawMessage
		to  any
	}{{rp.Blocks, &p.Blocks}, {rp.Styles, &p.Styles}, {rp.Images, &p.Images}} {
		if len(c.raw) > 0 {
			if err := strict(c.raw, c.to); err != nil {
				return nil, err
			}
		}
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	return &p, nil
}

func (p *Pack) check() error {
	if p.Name = Clean(p.Name); p.Name == "" {
		return ErrFormat
	}
	if len(p.Template) == 0 && len(p.Blocks) == 0 && len(p.Styles) == 0 {
		return ErrEmpty
	}
	if len(p.Blocks) > MaxBlocks || len(p.Styles) > MaxStyles {
		return errors.New("Das Designpaket enthält zu viele Bausteine oder Formatvorlagen.")
	}
	ids, err := checkImages(p.Images)
	if err != nil {
		return err
	}
	if len(p.Template) > 0 {
		def, err := document.Decode(p.Template)
		if err != nil {
			return ErrFormat
		}
		if ps := document.Validate(document.KindSlide, def); len(ps) > 0 {
			return fmt.Errorf("Die Folie im Designpaket ist nicht gültig: %s", ps[0].Text)
		}
		if _, live := def.IsLiveSlide(); live {
			return errors.New("Eine Folie, die nur aus Daten besteht, lässt sich nicht übernehmen.")
		}
		if err := known(def.AssetIDs(), ids); err != nil {
			return err
		}
		p.def = &def
	}
	for i := range p.Blocks {
		if len(p.Blocks[i].Images) > 0 { // in der Datei liegen alle Bilder gemeinsam unter „images“
			return ErrFormat
		}
		if err := checkBlock(&p.Blocks[i], ids); err != nil {
			return err
		}
	}
	for i := range p.Styles {
		if err := checkStyle(&p.Styles[i]); err != nil {
			return err
		}
	}
	return nil
}

func known(refs, ids []string) error {
	for _, id := range refs {
		if !slices.Contains(ids, id) {
			return ErrImageRef
		}
	}
	return nil
}

func checkImages(list []Image) ([]string, error) {
	if len(list) > MaxImages {
		return nil, fmt.Errorf("Das Designpaket enthält mehr als %d Bilder.", MaxImages)
	}
	var ids []string
	total := 0
	for i := range list {
		im := &list[i]
		im.Name = Clean(im.Name)
		s := sha256.Sum256(im.Data)
		if !document.ValidAssetID(im.ID) || slices.Contains(ids, im.ID) || hex.EncodeToString(s[:]) != im.SHA256 {
			return nil, ErrImage
		}
		if _, err := document.AssetMime(im.Data); err != nil {
			return nil, ErrImage
		}
		c, _, err := image.DecodeConfig(bytes.NewReader(im.Data))
		if err != nil || c.Width < 1 || c.Height < 1 || c.Width > MaxPixels/c.Height {
			return nil, ErrImage
		}
		if total += len(im.Data); total > MaxImageBytes {
			return nil, errors.New("Die Bilder im Designpaket sind zusammen größer als 12 MB.")
		}
		ids = append(ids, im.ID)
	}
	return ids, nil
}

// wrap: Objekte als Folie, damit dieselbe Prüfung wie beim Speichern gilt.
func wrap(els []protocol.Element) document.Definition {
	d := document.SlideTemplateDefinition("blank", "x")
	d.Pages[0].Body = els
	return d
}

func checkBlock(b *Block, ids []string) error {
	if b.Name = Clean(b.Name); b.Name == "" {
		return errors.New("Ein Baustein hat keinen Namen.")
	}
	if len(b.Elements) == 0 || len(b.Elements) > MaxObjects {
		return fmt.Errorf("Der Baustein „%s“ ist leer oder hat mehr als %d Objekte.", b.Name, MaxObjects)
	}
	for _, e := range b.Elements {
		if DataElement(e) {
			return fmt.Errorf("Der Baustein „%s“ enthält ein Datenobjekt; das ist in Bausteinen nicht erlaubt.", b.Name)
		}
	}
	d := wrap(b.Elements)
	if ps := document.Validate(document.KindSlide, d); len(ps) > 0 {
		return fmt.Errorf("Der Baustein „%s“ ist nicht gültig: %s", b.Name, ps[0].Text)
	}
	return known(d.AssetIDs(), ids)
}

// DataElement: liest das Objekt beim Anzeigen Daten? Solche Objekte hängen an den Rechten der Person.
func DataElement(e protocol.Element) bool {
	return e.Type == protocol.ElLive || e.Type == protocol.ElValue || e.Live != nil || e.Value != nil
}

func checkStyle(s *Style) error {
	if s.Name = Clean(s.Name); s.Name == "" {
		return errors.New("Eine Formatvorlage hat keinen Namen.")
	}
	if s.Style = TextStyle(s.Style); s.Style == (protocol.Style{}) {
		return fmt.Errorf("Die Formatvorlage „%s“ ist leer.", s.Name)
	}
	e := protocol.Element{Type: protocol.ElText, ID: "a", W: 100, H: 20, Text: "x", Style: s.Style}
	if ps := document.Validate(document.KindSlide, wrap([]protocol.Element{e})); len(ps) > 0 {
		return fmt.Errorf("Die Formatvorlage „%s“ ist nicht gültig: %s", s.Name, ps[0].Text)
	}
	return nil
}

// TextStyle: nur die Angaben, die eine Formatvorlage trägt (Schrift, Größe, Farbe, Ausrichtung, Abstand).
func TextStyle(s protocol.Style) protocol.Style {
	return protocol.Style{Font: s.Font, Size: s.Size, Bold: s.Bold, Italic: s.Italic, Fg: s.Fg, Bg: s.Bg, Align: s.Align, LineH: s.LineH, VAlign: s.VAlign}
}

// Fonts: alle Schriftschlüssel der Datei.
func (p *Pack) Fonts() []string {
	var out []string
	if p.def != nil {
		out = DefinitionFonts(*p.def)
	}
	return compact(slices.Concat(out, BlockFonts(p.Blocks), StyleFonts(p.Styles)))
}

// DefinitionFonts: die Schriftschlüssel einer Definition, jeder einmal.
func DefinitionFonts(d document.Definition) []string { return d.Fonts() }

// BlockFonts und StyleFonts: die Schriften nur der übernommenen Teile.
func BlockFonts(list []Block) []string {
	var out []string
	for _, b := range list {
		out = append(out, wrap(b.Elements).Fonts()...)
	}
	return compact(out)
}

// StyleFonts: siehe BlockFonts.
func StyleFonts(list []Style) []string {
	var out []string
	for _, s := range list {
		out = append(out, s.Style.Font)
	}
	return compact(out)
}

func compact(l []string) []string {
	slices.Sort(l)
	l = slices.Compact(l)
	return slices.DeleteFunc(l, func(s string) bool { return s == "" })
}

// BlockFromSlide: der Inhalt einer Folie als Baustein, ohne Datenobjekte.
func BlockFromSlide(name string, d document.Definition) Block {
	b := Block{Name: Clean(name)}
	if len(d.Pages) > 0 {
		for _, e := range d.Pages[0].Body {
			if !DataElement(e) && len(b.Elements) < MaxObjects {
				b.Elements = append(b.Elements, e)
			}
		}
	}
	return b
}

// WithImages: der Baustein für die Bibliothek, samt der Bilder, auf die er zeigt.
func (b Block) WithImages(all []Image) Block {
	refs := wrap(b.Elements).AssetIDs()
	b.Images = nil
	for _, im := range all {
		if slices.Contains(refs, im.ID) {
			b.Images = append(b.Images, im)
		}
	}
	return b
}

// ReadBlock liest einen Baustein aus der Bibliothek und prüft ihn erneut.
func ReadBlock(raw []byte) (*Block, error) {
	var b Block
	if document.Items(raw) > maxDefItems {
		return nil, errTooMany
	}
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, ErrFormat
	}
	ids, err := checkImages(b.Images)
	if err != nil {
		return nil, err
	}
	if err := checkBlock(&b, ids); err != nil {
		return nil, err
	}
	return &b, nil
}

// Remap ersetzt die Bildkennungen der Objekte.
func (b *Block) Remap(m map[string]string) {
	d := wrap(b.Elements)
	d.RemapAssets(m)
	b.Elements = d.Pages[0].Body
}

// StylesFromSlide: die unterschiedlichen Textgestaltungen einer Folie, benannt nach dem Objekt.
func StylesFromSlide(d document.Definition) []Style {
	var out []Style
	if len(d.Pages) == 0 {
		return nil
	}
	for _, e := range d.Pages[0].Body {
		st := TextStyle(e.Style)
		if e.Type != protocol.ElText || st == (protocol.Style{}) || len(out) >= MaxStyles ||
			slices.ContainsFunc(out, func(x Style) bool { return x.Style == st }) {
			continue
		}
		base := Clean(e.Name)
		if base == "" {
			base = "Text"
		}
		name := base
		for n := 2; slices.ContainsFunc(out, func(x Style) bool { return x.Name == name }); n++ {
			name = fmt.Sprintf("%s %d", base, n)
		}
		out = append(out, Style{Name: name, Style: st})
	}
	return out
}

// Clean: Name ohne Steuerzeichen, gekürzt.
func Clean(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == unicode.ReplacementChar || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s))
	if r := []rune(s); len(r) > maxName {
		s = strings.TrimSpace(string(r[:maxName]))
	}
	return s
}
