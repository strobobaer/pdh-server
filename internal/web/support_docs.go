package web

// Vertrag und Haftungsausschluss zur Seite Verwaltung → Support (support.go). Die Texte
// liegen unverändert unter support_docs/ und sind ins Programm eingebettet. Ein kleiner
// Leser für genau diese Auszeichnung (Überschriften, Absätze, nummerierte Listen, eine
// Tabelle, Fettdruck) liefert dieselben Blöcke für Bildschirm, Druck und PDF. Beim Vertrag
// steht der Betrieb aus den Firmenstammdaten als Kunde drin; was fehlt, bleibt eine Leerzeile.

import (
	"bytes"
	_ "embed"
	"html/template"
	"strconv"
	"strings"
	"time"
)

//go:embed support_docs/supportvertrag.md
var supportContractMD string

//go:embed support_docs/haftungsausschluss.md
var supportDisclaimerMD string

// supportCustomerField: das Feld des Kunden in der Vertragsvorlage.
const supportCustomerField = "[Firma, Anschrift, vertreten durch]"

const supportBlank = "______________________"

type supportRun struct {
	Text string
	Bold bool
}

// supportBlock: Kind = h1 | h2 | p | ol | table. Items: bei Überschrift und Absatz ein
// Eintrag, bei Listen je Punkt einer; Rows: Tabelle (erste Zeile = Kopf).
type supportBlock struct {
	Kind  string
	Items [][]supportRun
	Rows  [][][]supportRun
}

type supportDoc struct{ Key, Title, md string }

var supportDocs = []supportDoc{
	{"vertrag", "Supportvertrag", supportContractMD},
	{"haftung", "Nutzungshinweis und Haftungsausschluss", supportDisclaimerMD},
}

func supportDocByKey(key string) (supportDoc, bool) {
	for _, d := range supportDocs {
		if d.Key == key {
			return d, true
		}
	}
	return supportDoc{}, false
}

// blocks: die Vorlage mit den Angaben des Betriebs. Eingesetzt wird erst nach dem Lesen der
// Auszeichnung – Zeichen im Firmennamen bleiben gewöhnlicher Text.
func (d supportDoc) blocks(p companyProfile) []supportBlock {
	out := parseSupportDoc(d.md)
	line := supportCustomerLine(p)
	for _, b := range out {
		for _, item := range b.Items {
			for i := range item {
				item[i].Text = strings.ReplaceAll(item[i].Text, supportCustomerField, line)
			}
		}
	}
	return out
}

// supportCustomerLine: „Firma, Anschrift, vertreten durch …“.
func supportCustomerLine(p companyProfile) string {
	join := func(parts ...string) string {
		var out []string
		for _, s := range parts {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return strings.Join(out, ", ")
	}
	name := join(p.Name, p.NameAddition)
	if name == "" {
		name = supportBlank + " (Firma)"
	}
	country := p.Country
	if strings.EqualFold(strings.TrimSpace(country), "Deutschland") {
		country = ""
	}
	addr := join(p.Street, strings.TrimSpace(p.PostalCode+" "+p.City))
	if addr == "" {
		addr = supportBlank + " (Anschrift)"
	} else {
		addr = join(addr, country)
	}
	boss := strings.TrimSpace(p.Management)
	if boss == "" {
		boss = supportBlank
	}
	return name + ", " + addr + ", vertreten durch " + boss
}

// supportListMarker: Länge von „1. “ am Zeilenanfang, sonst 0.
func supportListMarker(s string) int {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 || !strings.HasPrefix(s[i:], ". ") {
		return 0
	}
	return i + 2
}

// supportRuns: Fettdruck (**…**) in Abschnitte zerlegen.
func supportRuns(s string) []supportRun {
	var out []supportRun
	for i, part := range strings.Split(s, "**") {
		if part != "" {
			out = append(out, supportRun{Text: part, Bold: i%2 == 1})
		}
	}
	return out
}

func parseSupportDoc(md string) []supportBlock {
	var out []supportBlock
	var para []string  // Zeilen des offenen Absatzes
	var items []string // Punkte der offenen Liste
	var rows [][][]supportRun
	flush := func() {
		if len(para) > 0 {
			out = append(out, supportBlock{Kind: "p", Items: [][]supportRun{supportRuns(strings.Join(para, " "))}})
			para = nil
		}
		if len(items) > 0 {
			b := supportBlock{Kind: "ol"}
			for _, it := range items {
				b.Items = append(b.Items, supportRuns(it))
			}
			out = append(out, b)
			items = nil
		}
		if len(rows) > 0 {
			out = append(out, supportBlock{Kind: "table", Rows: rows})
			rows = nil
		}
	}
	for _, raw := range strings.Split(strings.ReplaceAll(md, "\r", ""), "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "## "), strings.HasPrefix(line, "# "):
			flush()
			kind, text := "h1", strings.TrimPrefix(line, "# ")
			if strings.HasPrefix(line, "## ") {
				kind, text = "h2", strings.TrimPrefix(line, "## ")
			}
			out = append(out, supportBlock{Kind: kind, Items: [][]supportRun{supportRuns(text)}})
		case strings.HasPrefix(line, "|"):
			if len(rows) == 0 {
				flush()
			}
			if strings.Trim(line, "|-: ") == "" {
				continue // Trennzeile unter dem Kopf
			}
			var row [][]supportRun
			for _, c := range strings.Split(strings.Trim(line, "|"), "|") {
				row = append(row, supportRuns(strings.TrimSpace(c)))
			}
			rows = append(rows, row)
		case supportListMarker(line) > 0 && len(para) == 0:
			if len(items) == 0 {
				flush()
			}
			items = append(items, line[supportListMarker(line):])
		case len(items) > 0 && strings.HasPrefix(raw, " "):
			items[len(items)-1] += " " + line // Fortsetzung eines Listenpunkts
		default:
			if len(items) > 0 || len(rows) > 0 {
				flush()
			}
			para = append(para, line)
		}
	}
	flush()
	return out
}

var supportDocTmpl = template.Must(template.New("support-doc").Parse(
	`{{define "runs"}}{{range .}}{{if .Bold}}<b>{{.Text}}</b>{{else}}{{.Text}}{{end}}{{end}}{{end -}}
{{range .}}{{if eq .Kind "h1"}}<h3 class="sp-h1">{{range .Items}}{{template "runs" .}}{{end}}</h3>
{{else if eq .Kind "h2"}}<h4>{{range .Items}}{{template "runs" .}}{{end}}</h4>
{{else if eq .Kind "p"}}<p>{{range .Items}}{{template "runs" .}}{{end}}</p>
{{else if eq .Kind "ol"}}<ol>{{range .Items}}<li>{{template "runs" .}}</li>{{end}}</ol>
{{else if eq .Kind "table"}}<div class="sp-tbl"><table>{{range $i, $r := .Rows}}<tr>{{range $r}}{{if eq $i 0}}<th>{{template "runs" .}}</th>{{else}}<td>{{template "runs" .}}</td>{{end}}{{end}}</tr>{{end}}</table></div>
{{end}}{{end}}`))

// supportDocHTML: die Blöcke als maskiertes HTML (Seite und Druckansicht).
func supportDocHTML(blocks []supportBlock) template.HTML {
	var b bytes.Buffer
	if err := supportDocTmpl.Execute(&b, blocks); err != nil {
		componentLog("support").Error().Err(err).Msg("dokument aufbauen")
		return ""
	}
	return template.HTML(b.String()) //nolint:gosec // aus html/template, alle Werte maskiert
}

// ── PDF ─────────────────────────────────────────────────────

// supportPDFText: wie stPDFText; das Ankreuzkästchen der Stufentabelle hat in der
// eingebauten Schrift nur als □ eine Glyphe.
func supportPDFText(s string) string { return stPDFText(strings.ReplaceAll(s, "☐", "□")) }

const supportPDFFooter = 14.0

// supportDocPDF: A4 hoch, Schrift wie beim Inventur-Protokoll (stocktake_pdf.go).
func supportDocPDF(title string, blocks []supportBlock, stamp time.Time) ([]byte, error) {
	p := newSTPDF("P", stamp, supportPDFFooter)
	p.SetTitle(title, true)
	p.SetFooterFunc(func() {
		p.SetY(-supportPDFFooter)
		p.font("", 8)
		p.SetX(stMargin)
		p.CellFormat(p.w, 5, supportPDFText(title+" · PDH – Seite ")+strconv.Itoa(p.PageNo())+" von {nb}", "", 0, "R", false, 0, "")
	})
	p.AddPage()
	for _, b := range blocks {
		switch b.Kind {
		case "h1":
			p.richText(b.Items[0], stMargin, p.w, 14, 6.5, true)
			p.Ln(3)
		case "h2":
			p.need(20, nil) // Überschrift nicht allein unten auf der Seite
			p.Ln(1.5)
			p.richText(b.Items[0], stMargin, p.w, 11.5, 5.5, true)
			p.Ln(1.5)
		case "p":
			p.richText(b.Items[0], stMargin, p.w, 10, 5, false)
			p.Ln(2.5)
		case "ol":
			for i, it := range b.Items {
				p.need(5, nil)
				p.font("", 10)
				p.SetX(stMargin)
				p.CellFormat(7, 5, strconv.Itoa(i+1)+".", "", 0, "L", false, 0, "")
				p.richText(it, stMargin+7, p.w-7, 10, 5, false)
				p.Ln(0.8)
			}
			p.Ln(1.7)
		case "table":
			p.docTable(b.Rows)
		}
	}
	var out bytes.Buffer
	if err := p.Output(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// supportSplitWide: ein Wort, das breiter als die Spalte ist, in passende Stücke teilen.
func supportSplitWide(w string, width float64, measure func(string) float64) []string {
	var out []string
	part := ""
	for _, c := range w {
		if part != "" && measure(part+string(c)) > width {
			out = append(out, part)
			part = ""
		}
		part += string(c)
	}
	return append(out, part)
}

// richText: Fließtext mit Fettdruck in der Spalte ab x, Umbruch an Wortgrenzen.
func (p *stPDF) richText(runs []supportRun, x, width, size, lh float64, bold bool) {
	type word struct {
		text  string
		bold  bool
		space bool // Leerzeichen davor
	}
	var words []word
	space := false
	for _, r := range runs {
		t := supportPDFText(r.Text)
		for i, w := range strings.Split(t, " ") {
			if i > 0 {
				space = true
			}
			if w != "" {
				b := bold || r.Bold
				p.font(map[bool]string{true: "B"}[b], size)
				for _, part := range supportSplitWide(w, width, p.GetStringWidth) {
					words = append(words, word{part, b, space})
					space = false
				}
			}
		}
	}
	used := 0.0
	p.need(lh, nil)
	p.SetX(x)
	for _, w := range words {
		style := ""
		if w.bold {
			style = "B"
		}
		p.font(style, size)
		gap := 0.0
		if w.space && used > 0 {
			gap = p.GetStringWidth(" ")
		}
		ww := p.GetStringWidth(w.text)
		if used > 0 && used+gap+ww > width {
			p.Ln(lh)
			p.need(lh, nil)
			used, gap = 0, 0
		}
		p.SetXY(x+used+gap, p.GetY())
		margin := p.GetCellMargin()
		p.SetCellMargin(0)
		p.CellFormat(ww, lh, w.text, "", 0, "L", false, 0, "")
		p.SetCellMargin(margin)
		used += gap + ww
	}
	p.Ln(lh)
}

// docTable: die Stufentabelle (vier Spalten; sonst gleich breit).
func (p *stPDF) docTable(rows [][][]supportRun) {
	if len(rows) == 0 {
		return
	}
	text := func(c []supportRun) string {
		var b strings.Builder
		for _, r := range c {
			b.WriteString(r.Text)
		}
		return supportPDFText(b.String())
	}
	n := len(rows[0])
	cols := make([]stColumn, n)
	for i := range cols {
		cols[i] = stColumn{Title: text(rows[0][i]), W: p.w / float64(n)}
	}
	if n == 4 {
		for i, share := range []float64{0.17, 0.17, 0.39, 0.27} {
			cols[i].W = p.w * share
		}
	}
	head := func() { p.tableHead(cols) }
	p.need(6.5+float64(len(rows))*8, nil)
	head()
	for _, r := range rows[1:] {
		cells := make([]string, n)
		for i := 0; i < n && i < len(r); i++ {
			cells[i] = text(r[i])
		}
		p.row(cols, cells, "", 0, head)
	}
	p.Ln(3)
}
