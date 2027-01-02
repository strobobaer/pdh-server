package web

// Fremdes Signatur-HTML (Exchange-Regel, Outlook-Datei, anderes Werkzeug) für die Übernahme säubern. Erlaubt ist nur, was in
// den Listen steht; alles andere fällt weg und wird genannt. Nichts davon wird ausgeführt oder nachgeladen.

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const (
	sigImportMaxRaw   = 1 << 20  // Eingabe je Signatur
	sigImportMaxClean = 40 << 10 // gesäubert gespeichert
	sigImportMaxData  = 16 << 10 // eingebettetes Bild (data:)
)

var sigTags = wordSet("a b strong i em u s strike sub sup small big p br div span font hr table thead tbody tfoot tr td th colgroup col caption ul ol li img h1 h2 h3 h4 h5 h6 blockquote center pre address")

// sigDropTags fallen samt Inhalt weg; andere unbekannte Elemente verlieren nur ihre Hülle.
var sigDropTags = wordSet("script style title head iframe frame frameset object embed applet input button select textarea svg math template noscript audio video link meta base xml")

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

type sigCleaner struct {
	out      strings.Builder
	rules    []sigClassRule
	active   bool // Skripte, Ereignisse, eingebettete Inhalte
	lostImgs int
	webImgs  map[string]string
	insecure bool
	badLinks int
}

// cleanSignatureHTML liefert das gesäuberte HTML und Hinweise, was wegfiel oder zu beachten ist.
func cleanSignatureHTML(src string) (string, []string, error) {
	if len(src) > sigImportMaxRaw {
		return "", nil, fmt.Errorf("Die Signatur ist zu groß (höchstens %d KB)", sigImportMaxRaw>>10)
	}
	doc, err := html.Parse(strings.NewReader(src))
	if err != nil {
		return "", nil, errors.New("Das HTML der Signatur lässt sich nicht lesen")
	}
	c := &sigCleaner{webImgs: map[string]string{}}
	c.collectStyles(doc)
	c.node(doc)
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
		n := "Bilder werden von fremden Adressen geladen (" + strings.Join(sortedKeys(c.webImgs), ", ") + "); die Vorschau hier lädt sie nicht."
		if c.insecure {
			n += " Mindestens eines kommt ohne Verschlüsselung (http)."
		}
		notes = append(notes, n)
	}
	if len(out) > sigImportMaxClean {
		return "", notes, fmt.Errorf("Die Signatur ist auch gesäubert zu groß (%d von höchstens %d KB)", len(out)>>10, sigImportMaxClean>>10)
	}
	if out == "" {
		return "", notes, errors.New("Die Signatur enthält keinen übernehmbaren Inhalt")
	}
	return out, notes, nil
}

// collectStyles liest einfache Regeln (p, .Klasse, p.Klasse) aus <style>: Outlook legt dort Schrift und Abstände ab.
func (c *sigCleaner) collectStyles(n *html.Node) {
	if n.Type == html.ElementNode && n.Data == "style" && n.FirstChild != nil {
		css := sigCommentRe.ReplaceAllString(n.FirstChild.Data, "")
		for _, m := range sigRuleRe.FindAllStringSubmatch(css, 500) {
			style := cleanSignatureStyle(m[2])
			if style == "" {
				continue
			}
			for _, sel := range strings.Split(m[1], ",") {
				p := sigSelectorRe.FindStringSubmatch(strings.TrimSpace(sel))
				if p != nil && (p[1] != "" || p[2] != "") && len(c.rules) < 200 {
					c.rules = append(c.rules, sigClassRule{strings.ToLower(p[1]), p[2], style})
				}
			}
		}
	}
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		c.collectStyles(k)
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

func (c *sigCleaner) children(n *html.Node) {
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		c.node(k)
	}
}

func (c *sigCleaner) node(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		c.out.WriteString(html.EscapeString(n.Data))
		return
	case html.DocumentNode:
		c.children(n)
		return
	case html.ElementNode:
	default: // Kommentare (auch bedingte von Word), Dokumenttyp
		return
	}
	tag := strings.ToLower(n.Data)
	if sigDropTags[tag] {
		switch tag {
		case "style", "title", "head", "meta", "link", "base", "xml":
		default:
			c.active = true
		}
		return
	}
	if n.Namespace != "" || !sigTags[tag] {
		c.children(n)
		return
	}
	attrs := map[string]string{}
	var order []string
	class := ""
	for _, a := range n.Attr {
		k := strings.ToLower(a.Key)
		if strings.HasPrefix(k, "on") {
			c.active = true
		}
		if k == "class" {
			class = a.Val
		}
		if _, dup := attrs[k]; dup || a.Namespace != "" || !sigAttrs[k] || len(a.Val) > sigImportMaxData+64 && k != "src" {
			continue
		}
		attrs[k] = a.Val
		order = append(order, k)
	}
	if style := c.styleFor(tag, class, attrs["style"]); style != "" {
		if _, ok := attrs["style"]; !ok {
			order = append(order, "style")
		}
		attrs["style"] = style
	} else {
		delete(attrs, "style")
	}
	switch tag {
	case "a":
		if v, ok := attrs["href"]; ok {
			if v = strings.TrimSpace(v); !sigLinkRe.MatchString(v) {
				if v != "" {
					c.badLinks++
				}
				c.children(n)
				return
			}
			attrs["href"] = v
		} else { // Sprungmarken von Word
			c.children(n)
			return
		}
		delete(attrs, "src")
	case "img":
		v := strings.TrimSpace(attrs["src"])
		switch {
		case sigImgWebRe.MatchString(v):
			lower := strings.ToLower(v)
			host, _, _ := strings.Cut(strings.SplitN(lower, "//", 2)[1], "/")
			c.webImgs[host] = host
			c.insecure = c.insecure || strings.HasPrefix(lower, "http:")
		case len(v) <= sigImportMaxData && sigImgDataRe.MatchString(v):
		default:
			c.lostImgs++
			return
		}
		attrs["src"] = v
		delete(attrs, "href")
	default:
		delete(attrs, "href")
		delete(attrs, "src")
	}
	c.out.WriteString("<" + tag)
	for _, k := range order {
		if v, ok := attrs[k]; ok {
			c.out.WriteString(" " + k + `="` + html.EscapeString(v) + `"`)
		}
	}
	c.out.WriteString(">")
	switch tag {
	case "br", "hr", "img", "col":
		return
	}
	c.children(n)
	c.out.WriteString("</" + tag + ">")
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
