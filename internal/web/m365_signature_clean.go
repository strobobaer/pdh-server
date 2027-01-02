package web

// Fremdes Signatur-HTML (Exchange-Regel, Outlook-Datei, anderes Werkzeug) für die Übernahme säubern. Erlaubt ist nur, was in
// den Listen steht; alles andere fällt weg und wird genannt. Nichts davon wird ausgeführt oder nachgeladen.

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const (
	sigImportMaxRaw   = 1 << 20  // Eingabe je Signatur
	sigImportMaxClean = 40 << 10 // gesäubert gespeichert
	sigImportMaxData  = 16 << 10 // eingebettetes Bild (data:)
	sigImportMaxStyle = 4 << 10  // style-Angabe oder eine CSS-Regel
	sigImportMaxRules = 16 << 10 // alle übernommenen CSS-Regeln zusammen
	sigImportMaxDepth = 200      // offene Elemente
)

var sigTags = wordSet("a b strong i em u s strike sub sup small big p br div span font hr table thead tbody tfoot tr td th colgroup col caption ul ol li img h1 h2 h3 h4 h5 h6 blockquote center pre address")

// sigDropTags fallen samt Inhalt weg; andere unbekannte Elemente verlieren nur ihre Hülle.
var sigDropTags = wordSet("script style title iframe frame frameset object embed applet input button select textarea svg math template noscript audio video link meta base xml")

var sigAttrs = wordSet("href src alt title width height align valign border cellpadding cellspacing bgcolor color face size colspan rowspan dir style")

var sigStyles = wordSet("color background background-color font font-family font-size font-style font-weight font-variant line-height letter-spacing white-space text-align text-decoration text-transform text-indent vertical-align width height max-width min-width " +
	"margin margin-top margin-right margin-bottom margin-left padding padding-top padding-right padding-bottom padding-left border border-top border-right border-bottom border-left border-collapse border-spacing border-color border-style border-width border-radius")

var (
	sigLinkRe     = regexp.MustCompile(`(?i)^(https?://|mailto:|tel:)[^\s<>"]+$`)
	sigImgWebRe   = regexp.MustCompile(`(?i)^https?://[^\s<>"]+$`)
	sigImgDataRe  = regexp.MustCompile(`^data:image/(png|jpeg|gif);base64,[A-Za-z0-9+/=\s]+$`)
	sigStyleBadRe = regexp.MustCompile(`(?i)url\s*\(|expression|javascript|image-set|var\s*\(|[\\@<>{}]|/\*`)
	sigRuleRe     = regexp.MustCompile(`(?s)([^{}]+)\{([^{}]*)\}`)
	sigCommentRe  = regexp.MustCompile(`(?s)/\*.*?\*/|<!--|-->`)
	sigSelectorRe = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9]*)?(?:\.([A-Za-z_][\w-]*))?$`)
	sigBlankRe    = regexp.MustCompile(`\s*\n\s*`)
)

func wordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// decodeSignatureFile: Outlook speichert je nach Version UTF-8, UTF-16 oder Windows-1252.
func decodeSignatureFile(raw []byte) (string, error) {
	out := raw
	if !utf8.Valid(raw) {
		enc, _, _ := charset.DetermineEncoding(raw, "text/html")
		var err error
		if out, err = enc.NewDecoder().Bytes(raw); err != nil {
			return "", errors.New("Die Datei lässt sich nicht lesen")
		}
	}
	out = bytes.TrimPrefix(out, []byte("\uFEFF"))
	if bytes.IndexByte(out, 0) >= 0 {
		return "", errors.New("Die Datei ist keine HTML-Datei")
	}
	return string(out), nil
}

type sigClassRule struct{ tag, class, style string }

var errSigTooBig = fmt.Errorf("Die Signatur ist auch gesäubert zu groß (höchstens %d KB)", sigImportMaxClean>>10)

// sigCleaner liest Stück für Stück und schreibt nur Erlaubtes. Bewusst ohne HTML-Baum: Der kann aus einer kleinen Eingabe
// ein Vielfaches an Speicher machen. Ausgabe, offene Elemente und CSS-Regeln sind begrenzt.
type sigCleaner struct {
	out       strings.Builder
	open      []string // geschriebene, noch offene Elemente
	rules     []sigClassRule
	ruleBytes int
	active    bool // Skripte, Ereignisse, eingebettete Inhalte
	lostImgs  int
	webImgs   map[string]string
	insecure  bool
	badLinks  int
}

// cleanSignatureHTML liefert das gesäuberte HTML und Hinweise, was wegfiel oder zu beachten ist.
func cleanSignatureHTML(src string) (string, []string, error) {
	if len(src) > sigImportMaxRaw {
		return "", nil, fmt.Errorf("Die Signatur ist zu groß (höchstens %d KB)", sigImportMaxRaw>>10)
	}
	c := &sigCleaner{webImgs: map[string]string{}}
	c.collectStyles(src)
	if err := c.run(src); err != nil {
		return "", nil, err
	}
	out := strings.TrimSpace(sigBlankRe.ReplaceAllString(c.out.String(), "\n"))
	var notes []string
	if c.active {
		notes = append(notes, "Skripte und eingebettete Inhalte wurden entfernt.")
	}
	if c.badLinks > 0 {
		notes = append(notes, "Links mit unzulässiger Adresse wurden entfernt; der Text bleibt.")
	}
	if c.lostImgs > 0 {
		notes = append(notes, fmt.Sprintf("%d Bild(er) fehlen: Sie liegen nur auf dem bisherigen Rechner, in der Mail oder sind zu groß.", c.lostImgs))
	}
	if len(c.webImgs) > 0 {
		hosts := sortedKeys(c.webImgs)
		if len(hosts) > 10 {
			hosts = append(hosts[:10], "…")
		}
		n := "Bilder werden von fremden Adressen geladen (" + strings.Join(hosts, ", ") + "); die Vorschau hier lädt sie nicht."
		if c.insecure {
			n += " Mindestens eines kommt ohne Verschlüsselung (http)."
		}
		notes = append(notes, n)
	}
	if out == "" {
		return "", notes, errors.New("Die Signatur enthält keinen übernehmbaren Inhalt")
	}
	return out, notes, nil
}

// collectStyles liest einfache Regeln (p, .Klasse, p.Klasse) aus <style>: Outlook legt dort Schrift und Abstände ab.
func (c *sigCleaner) collectStyles(src string) {
	z := html.NewTokenizer(strings.NewReader(src))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return
		case html.StartTagToken:
			if name, _ := z.TagName(); string(name) != "style" || z.Next() != html.TextToken {
				continue
			}
			css := sigCommentRe.ReplaceAllString(string(z.Raw()), "")
			for _, m := range sigRuleRe.FindAllStringSubmatch(css, 500) {
				if len(m[2]) > sigImportMaxStyle {
					continue
				}
				style := cleanSignatureStyle(m[2])
				if style == "" {
					continue
				}
				for _, sel := range strings.Split(m[1], ",") {
					p := sigSelectorRe.FindStringSubmatch(strings.TrimSpace(sel))
					if p == nil || p[1] == "" && p[2] == "" {
						continue
					}
					if len(c.rules) >= 200 || c.ruleBytes+len(style) > sigImportMaxRules {
						return
					}
					c.ruleBytes += len(style)
					c.rules = append(c.rules, sigClassRule{strings.ToLower(p[1]), p[2], style})
				}
			}
		}
	}
}

// cleanSignatureStyle: nur erlaubte Eigenschaften, nie etwas, das nachlädt.
func cleanSignatureStyle(s string) string {
	var out []string
	for _, d := range splitOutsideQuotes(s) {
		k, v, ok := strings.Cut(d, ":")
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.Join(strings.Fields(strings.ReplaceAll(v, `"`, `'`)), " ")
		if !ok || v == "" || len(v) > 200 || !sigStyles[k] || sigStyleBadRe.MatchString(v) || strings.Count(v, "'")%2 != 0 {
			continue
		}
		out = append(out, k+":"+v)
	}
	return strings.Join(out, ";")
}

func splitOutsideQuotes(s string) []string {
	var out []string
	var quote rune
	start := 0
	for i, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == ';':
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// sigVoidTags haben keinen Inhalt.
var sigVoidTags = wordSet("br hr img col input embed frame link meta base")

// sigCloses: Ein neues Element beendet ein offenes gleicher Ebene (fehlende Endmarken, z. B. <li>a<li>b); gesucht wird nur
// bis zum umgebenden Element.
var sigCloses = map[string]struct{ close, until map[string]bool }{
	"p":  {wordSet("p"), wordSet("table td th li div blockquote")},
	"li": {wordSet("li"), wordSet("ul ol")},
	"td": {wordSet("td th"), wordSet("tr table")},
	"th": {wordSet("td th"), wordSet("tr table")},
	"tr": {wordSet("tr"), wordSet("table")},
}

func (c *sigCleaner) write(s string) error {
	if c.out.Len()+len(s) > sigImportMaxClean {
		return errSigTooBig
	}
	c.out.WriteString(s)
	return nil
}

// closeTo schließt alles ab Stelle i.
func (c *sigCleaner) closeTo(i int) error {
	for len(c.open) > i {
		if err := c.write("</" + c.open[len(c.open)-1] + ">"); err != nil {
			return err
		}
		c.open = c.open[:len(c.open)-1]
	}
	return nil
}

func (c *sigCleaner) run(src string) error {
	z := html.NewTokenizer(strings.NewReader(src))
	skip, depth := "", 0 // Element, dessen Inhalt gerade wegfällt
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken: // Ende der Eingabe
			return c.closeTo(0)
		case html.TextToken:
			if skip == "" {
				if len(z.Raw()) > 6*sigImportMaxClean {
					return errSigTooBig
				}
				if err := c.write(html.EscapeString(string(z.Text()))); err != nil {
					return err
				}
			}
			continue
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
		default: // Kommentare (auch bedingte von Word), Dokumenttyp
			continue
		}
		name, more := z.TagName()
		tag := string(name)
		if skip != "" {
			if tag == skip {
				if tt == html.EndTagToken {
					depth--
				} else if tt == html.StartTagToken {
					depth++
				}
				if depth == 0 {
					skip = ""
				}
			}
			continue
		}
		if tt == html.EndTagToken {
			if i := slices.Index(c.open, tag); i >= 0 {
				for i = len(c.open) - 1; c.open[i] != tag; i-- {
					if c.open[i] == "table" { // eine Endmarke in der Tabelle schließt nichts außerhalb
						i = -1
						break
					}
				}
				if i >= 0 {
					if err := c.closeTo(i); err != nil {
						return err
					}
				}
			}
			continue
		}
		if sigDropTags[tag] {
			switch tag {
			case "style", "title", "meta", "link", "base", "xml":
			default:
				c.active = true
			}
			if !sigVoidTags[tag] && tt == html.StartTagToken {
				skip, depth = tag, 1
			}
			continue
		}
		attrs := c.element(z, tag, more)
		if attrs == nil {
			continue
		}
		if cl, ok := sigCloses[tag]; ok {
			for i := len(c.open) - 1; i >= 0 && !cl.until[c.open[i]]; i-- {
				if cl.close[c.open[i]] {
					if err := c.closeTo(i); err != nil {
						return err
					}
					break
				}
			}
		}
		if err := c.write("<" + tag + *attrs + ">"); err != nil {
			return err
		}
		if !sigVoidTags[tag] {
			if len(c.open) >= sigImportMaxDepth {
				return errors.New("Die Signatur ist zu tief verschachtelt")
			}
			c.open = append(c.open, tag)
		}
	}
}

// element liest die Attribute und gibt die erlaubten zurück; nil: nur die Hülle fällt weg, der Inhalt bleibt.
func (c *sigCleaner) element(z *html.Tokenizer, tag string, more bool) *string {
	attrs := map[string]string{}
	var order []string
	class := ""
	for more {
		var key, val []byte
		key, val, more = z.TagAttr()
		k := string(key)
		if strings.HasPrefix(k, "on") {
			c.active = true
		}
		if k == "class" && len(val) <= 1000 {
			class = string(val)
		}
		if _, dup := attrs[k]; dup || !sigAttrs[k] || len(val) > sigImportMaxStyle && k != "src" || len(val) > sigImportMaxData {
			continue
		}
		attrs[k] = string(val)
		order = append(order, k)
	}
	if !sigTags[tag] {
		return nil
	}
	switch tag {
	case "a":
		v, ok := attrs["href"]
		if v = strings.TrimSpace(v); !sigLinkRe.MatchString(v) { // auch Sprungmarken von Word
			if ok && v != "" {
				c.badLinks++
			}
			return nil
		}
		attrs["href"] = v
		delete(attrs, "src")
	case "img":
		v := strings.TrimSpace(attrs["src"])
		switch {
		case sigImgWebRe.MatchString(v):
			lower := strings.ToLower(v)
			host, _, _ := strings.Cut(strings.SplitN(lower, "//", 2)[1], "/")
			c.webImgs[truncateRunes(host, 100)] = ""
			c.insecure = c.insecure || strings.HasPrefix(lower, "http:")
		case sigImgDataRe.MatchString(v):
		default:
			c.lostImgs++
			return nil
		}
		attrs["src"] = v
		delete(attrs, "href")
	default:
		delete(attrs, "href")
		delete(attrs, "src")
	}
	if style := c.styleFor(tag, class, attrs["style"]); style != "" {
		if _, ok := attrs["style"]; !ok {
			order = append(order, "style")
		}
		attrs["style"] = style
	} else {
		delete(attrs, "style")
	}
	var b strings.Builder
	for _, k := range order {
		if v, ok := attrs[k]; ok {
			b.WriteString(" " + k + `="` + html.EscapeString(v) + `"`)
		}
	}
	out := b.String()
	return &out
}

// styleFor: Angaben aus <style> zuerst, dann die des Elements – sie gehen vor.
func (c *sigCleaner) styleFor(tag, class, own string) string {
	var parts []string
	classes := wordSet(class)
	for pass := 0; pass < 2; pass++ { // Element vor Klasse: die genauere Regel gewinnt
		for _, r := range c.rules {
			if (r.class != "") == (pass == 1) && (r.tag == "" || r.tag == tag) && (r.class == "" || classes[r.class]) {
				parts = append(parts, r.style)
			}
		}
	}
	parts = append(parts, cleanSignatureStyle(own))
	vals := map[string]string{}
	var order []string
	for _, d := range splitOutsideQuotes(strings.Join(parts, ";")) {
		k, v, ok := strings.Cut(d, ":")
		if !ok {
			continue
		}
		if _, seen := vals[k]; seen { // spätere Angabe nach hinten, damit „margin“ ein früheres „margin-top“ überdeckt
			for i, o := range order {
				if o == k {
					order = append(order[:i], order[i+1:]...)
					break
				}
			}
		}
		vals[k] = v
		order = append(order, k)
	}
	for i, k := range order {
		order[i] = k + ":" + vals[k]
	}
	return strings.Join(order, ";")
}
