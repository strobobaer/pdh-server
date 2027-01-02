package document

// Profil „Mail-Signatur“ (Entwurf Folien-Designer, Abschnitt 5c b): die Fußzeile der PDH-Mails aus Bausteinen. Sie steht im
// Dokument „Mail: Absender und Fußzeile“ (mail.general). Fehlt sie, gilt wie bisher die automatische Fußzeile aus den
// Firmenstammdaten. Gespeichert werden nur Bausteine mit Werten aus festen Listen, nie HTML.

import (
	"fmt"
	"html"
	"slices"
	"strings"
)

// Bausteine der Signatur.
const (
	SigContact = "contact" // Ansprechpartner: die Person, die die Mail auslöst
	SigCompany = "company" // Firmenname mit Zusatz
	SigAddress = "address"
	SigReach   = "reach" // Telefon, E-Mail und Website der Firma
	SigLegal   = "legal" // Pflichtangaben
	SigLogo    = "logo"
	SigText    = "text" // eigener Text mit Variablen
	SigLine    = "line"
)

// SignatureBlocks: alle Bausteine in der Reihenfolge der Auswahl.
var SignatureBlocks = []string{SigContact, SigCompany, SigAddress, SigReach, SigLegal, SigLogo, SigText, SigLine}

// SignatureContactFields: Angaben zum Ansprechpartner neben dem Namen, in fester Reihenfolge.
var SignatureContactFields = []string{"title", "phone", "mobile", "email"}

// SignatureFonts: Schriften, die Mailprogramme mitbringen (leer = Schrift der Mail).
var SignatureFonts = map[string]string{"": "", "arial": "Arial,sans-serif", "calibri": "Calibri,Arial,sans-serif",
	"verdana": "Verdana,sans-serif", "georgia": "Georgia,serif"}

// SignatureAligns: Ausrichtungen eines Bausteins (leer = links).
var SignatureAligns = map[string]string{"": "", "C": "center", "R": "right"}

// SignatureVars: Variablen eigener Texte. Die ersten vier heißen wie in den Microsoft-365-Signaturen.
var SignatureVars = []string{"Firma", "Firmenanschrift", "Firmentelefon", "Website", "Firmenmail"}

// SignatureBlock: ein Baustein. Maße in Pixeln; 0 = Vorgabe.
type SignatureBlock struct {
	Type   string   `json:"type"`
	Text   string   `json:"text,omitempty"`   // eigener Text; beim Ansprechpartner der Vorsatz
	Fields []string `json:"fields,omitempty"` // nur Ansprechpartner
	Stack  bool     `json:"stack,omitempty"`  // nur Ansprechpartner: jede Angabe in eine eigene Zeile
	Width  int      `json:"width,omitempty"`  // nur Logo
	Size   int      `json:"size,omitempty"`
	Bold   bool     `json:"bold,omitempty"`
	Color  string   `json:"color,omitempty"`
	Align  string   `json:"align,omitempty"`
	Space  int      `json:"space,omitempty"` // Abstand nach oben
}

// SignatureSpec: die Signatur aus Bausteinen.
type SignatureSpec struct {
	Font   string           `json:"font,omitempty"`
	Blocks []SignatureBlock `json:"blocks"`
}

// Grenzen der Signatur.
const (
	maxSigBlocks  = 20
	maxSigText    = 500
	minSigSize    = 8
	maxSigSize    = 24
	minSigLogo    = 40
	MaxSigLogo    = 400
	maxSigSpace   = 40
	sigLogoWidth  = 140
	sigFontSize   = 12
	sigLineColor  = "#dddddd"
	sigTextColor  = "#888888"
	sigOuterStyle = "margin-top:20px;line-height:1.5"
)

// DefaultSignature: Ausgangspunkt beim Umstellen auf eine eigene Signatur – dieselben Angaben wie die automatische Fußzeile.
func DefaultSignature() SignatureSpec {
	return SignatureSpec{Blocks: []SignatureBlock{
		{Type: SigLine, Color: sigLineColor},
		{Type: SigContact, Text: "Ansprechpartner:", Fields: slices.Clone(SignatureContactFields), Size: sigFontSize, Color: sigTextColor, Space: 10},
		{Type: SigCompany, Bold: true, Size: sigFontSize, Color: sigTextColor},
		{Type: SigAddress, Size: sigFontSize, Color: sigTextColor},
		{Type: SigReach, Size: sigFontSize, Color: sigTextColor},
		{Type: SigLegal, Size: sigFontSize, Color: sigTextColor},
	}}
}

// Normalized: Texte getrimmt, Farben klein; was der Baustein nicht kennt, entfällt.
func (s SignatureSpec) Normalized() SignatureSpec {
	out := SignatureSpec{Font: s.Font, Blocks: make([]SignatureBlock, 0, len(s.Blocks))}
	for _, b := range s.Blocks {
		n := SignatureBlock{Type: b.Type, Color: strings.ToLower(strings.TrimSpace(b.Color)), Space: b.Space}
		switch b.Type {
		case SigLine:
		case SigLogo:
			n.Color, n.Width, n.Align = "", b.Width, b.Align
		default:
			n.Size, n.Bold, n.Align = b.Size, b.Bold, b.Align
		}
		if b.Type == SigText || b.Type == SigContact {
			n.Text = strings.TrimSpace(strings.ReplaceAll(b.Text, "\r", ""))
		}
		if b.Type == SigContact {
			n.Stack = b.Stack
			for _, f := range SignatureContactFields {
				if slices.Contains(b.Fields, f) {
					n.Fields = append(n.Fields, f)
				}
			}
		}
		out.Blocks = append(out.Blocks, n)
	}
	return out
}

// Has: gibt es einen Baustein dieser Art?
func (s SignatureSpec) Has(typ string) bool {
	return slices.ContainsFunc(s.Blocks, func(b SignatureBlock) bool { return b.Type == typ })
}

func (s *SignatureSpec) equal(o *SignatureSpec) bool {
	if s == nil || o == nil {
		return s == o
	}
	return s.Font == o.Font && slices.EqualFunc(s.Blocks, o.Blocks, func(a, b SignatureBlock) bool {
		return a.Type == b.Type && a.Text == b.Text && slices.Equal(a.Fields, b.Fields) && a.Stack == b.Stack && a.Width == b.Width &&
			a.Size == b.Size && a.Bold == b.Bold && a.Color == b.Color && a.Align == b.Align && a.Space == b.Space
	})
}

func validateSignature(k Kind, s *SignatureSpec, add func(string, string, ...any)) {
	if s == nil {
		return
	}
	if k != KindMailGeneral {
		add("mail.signature", "Die Signatur steht nur im Dokument „Mail: Absender und Fußzeile“.")
		return
	}
	if _, ok := SignatureFonts[s.Font]; !ok {
		add("mail.signature.font", "Diese Schriftart gibt es nicht.")
	}
	if len(s.Blocks) == 0 {
		add("mail.signature", "Die eigene Signatur hat keinen Baustein.")
	}
	if len(s.Blocks) > maxSigBlocks {
		add("mail.signature", "Höchstens %d Bausteine.", maxSigBlocks)
	}
	logos := 0
	for i, b := range s.Blocks {
		path := fmt.Sprintf("mail.signature.blocks[%d]", i)
		if !slices.Contains(SignatureBlocks, b.Type) {
			add(path, "Den Baustein „%s“ gibt es nicht.", b.Type)
			continue
		}
		if b.Type == SigLogo {
			logos++
		}
		if b.Type == SigText && strings.TrimSpace(b.Text) == "" {
			add(path+".text", "Der eigene Text ist leer.")
		}
		if len([]rune(b.Text)) > maxSigText || strings.ContainsRune(b.Text, 0) {
			add(path+".text", "Der Text ist zu lang oder enthält ein unzulässiges Zeichen (höchstens %d Zeichen).", maxSigText)
		}
		if b.Type == SigText {
			for _, v := range mailVarRe.FindAllStringSubmatch(b.Text, -1) {
				if !slices.Contains(SignatureVars, v[1]) {
					add(path+".text", "Die Variable {%s} gibt es in der Signatur nicht.", v[1])
				}
			}
		}
		for _, f := range b.Fields {
			if !slices.Contains(SignatureContactFields, f) {
				add(path+".fields", "Die Angabe „%s“ gibt es beim Ansprechpartner nicht.", f)
			}
		}
		if b.Color != "" && !ValidColor(b.Color) {
			add(path+".color", "Farben werden nur als #rrggbb angegeben.")
		}
		if _, ok := SignatureAligns[b.Align]; !ok {
			add(path+".align", "Unbekannte Ausrichtung.")
		}
		if b.Size != 0 && (b.Size < minSigSize || b.Size > maxSigSize) || b.Width != 0 && (b.Width < minSigLogo || b.Width > MaxSigLogo) ||
			b.Space < 0 || b.Space > maxSigSpace {
			add(path, "Größe oder Abstand liegen außerhalb des erlaubten Bereichs.")
		}
	}
	if logos > 1 {
		add("mail.signature", "Das Logo steht höchstens einmal in der Signatur.")
	}
}

// SignaturePerson: der Ansprechpartner.
type SignaturePerson struct{ Name, Title, Phone, Mobile, Email string }

// SignatureData: die Werte der Bausteine. LogoSrc ist die Quelle des Bilds (cid: in der Mail, data: in der Vorschau); leer = ohne Logo.
type SignatureData struct {
	Person                                                  *SignaturePerson
	Company, Addition, Address, Phone, Mail, Website, Legal string
	LogoSrc                                                 string
}

// RenderSignature: HTML der Signatur. Alle Werte werden als Text maskiert, Farben und Maße geprüft (auch ein noch ungeprüfter
// Entwurf ist in der Vorschau harmlos). Bausteine ohne Wert entfallen; bleibt außer Linien nichts übrig, ist das Ergebnis leer.
func RenderSignature(s SignatureSpec, d SignatureData) string {
	var b strings.Builder
	content := false
	for _, blk := range s.Blocks {
		if blk.Type == SigLine {
			color := sigLineColor
			if ValidColor(blk.Color) {
				color = blk.Color
			}
			fmt.Fprintf(&b, `<div style="border-top:1px solid %s;margin-top:%dpx;font-size:1px;line-height:1px">&nbsp;</div>`, color, within(blk.Space, 0, maxSigSpace))
			continue
		}
		inner := sigInner(blk, d)
		if inner == "" {
			continue
		}
		content = true
		b.WriteString(`<div` + sigStyle(blk) + `>` + inner + `</div>`)
	}
	if !content {
		return ""
	}
	style := sigOuterStyle
	if f := SignatureFonts[s.Font]; f != "" {
		style += ";font-family:" + f
	}
	return `<div style="` + style + `">` + b.String() + `</div>`
}

func within(v, lo, hi int) int { return max(lo, min(v, hi)) }

func sigStyle(b SignatureBlock) string {
	var st []string
	if b.Space > 0 {
		st = append(st, fmt.Sprintf("margin-top:%dpx", within(b.Space, 0, maxSigSpace)))
	}
	if b.Size != 0 {
		st = append(st, fmt.Sprintf("font-size:%dpx", within(b.Size, minSigSize, maxSigSize)))
	}
	if b.Bold {
		st = append(st, "font-weight:bold")
	}
	if ValidColor(b.Color) {
		st = append(st, "color:"+b.Color)
	}
	if a := SignatureAligns[b.Align]; a != "" {
		st = append(st, "text-align:"+a)
	}
	if len(st) == 0 {
		return ""
	}
	return ` style="` + strings.Join(st, ";") + `"`
}

// sigLabelled: „Tel. 123“, leer ohne Wert.
func sigLabelled(label, v string) string {
	if v = strings.TrimSpace(v); v == "" {
		return ""
	}
	return label + v
}

// sigJoin verbindet die nicht leeren Teile und maskiert sie.
func sigJoin(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, html.EscapeString(p))
		}
	}
	return strings.Join(out, sep)
}

func sigInner(b SignatureBlock, d SignatureData) string {
	const dot = " · "
	switch b.Type {
	case SigContact:
		if d.Person == nil || strings.TrimSpace(d.Person.Name) == "" {
			return ""
		}
		p := d.Person
		parts := []string{strings.TrimSpace(b.Text + " " + p.Name)}
		for _, f := range SignatureContactFields {
			if slices.Contains(b.Fields, f) {
				parts = append(parts, map[string]string{"title": p.Title, "phone": sigLabelled("Tel. ", p.Phone),
					"mobile": sigLabelled("Mobil ", p.Mobile), "email": p.Email}[f])
			}
		}
		if b.Stack {
			return sigJoin("<br>", parts...)
		}
		return sigJoin(dot, parts...)
	case SigCompany:
		if strings.TrimSpace(d.Company) == "" {
			return ""
		}
		return sigJoin(dot, d.Company, d.Addition)
	case SigAddress:
		return sigJoin(dot, d.Address)
	case SigReach:
		return sigJoin(dot, sigLabelled("Tel. ", d.Phone), d.Mail, d.Website)
	case SigLegal:
		return sigJoin(dot, d.Legal)
	case SigLogo:
		if d.LogoSrc == "" {
			return ""
		}
		w := b.Width
		if w == 0 {
			w = sigLogoWidth
		}
		return fmt.Sprintf(`<img src="%s" width="%d" alt="%s" style="border:0;height:auto;max-width:100%%">`, html.EscapeString(d.LogoSrc),
			within(w, minSigLogo, MaxSigLogo), html.EscapeString(d.Company))
	case SigText:
		text := ExpandMail(b.Text, map[string]string{"Firma": d.Company, "Firmenanschrift": d.Address, "Firmentelefon": d.Phone, "Website": d.Website, "Firmenmail": d.Mail})
		if strings.TrimSpace(text) == "" {
			return ""
		}
		return strings.ReplaceAll(html.EscapeString(strings.TrimSpace(text)), "\n", "<br>")
	}
	return ""
}
