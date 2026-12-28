package protocol

// Erweiterung des Zeichners für Dokumente (Dokumenten-Designer D1b): ISO-Dokumentkopf, Änderungshistorie,
// Seitenzahl und Datum als Elemente. Der Weg der Protokolle ohne DocStamp bleibt unverändert.

import (
	"strconv"
	"strings"
	"time"
)

// Elementarten des Dokument-Zeichners.
const (
	ElDocHeader  = "docheader"  // ISO-Kopf (Style.Align "compact" = einzeilig)
	ElHistory    = "history"    // Änderungshistorie aus DocStamp.History
	ElPageNumber = "pagenumber" // „Seite x von y“
	ElDate       = "date"       // Datum der Freigabe (sonst heute)
)

// HistoryRow: eine Zeile der Änderungshistorie.
type HistoryRow struct {
	Rev    int
	At     time.Time
	Author string
	Note   string
}

// DocStamp: Angaben des Dokuments, die der Kopf und die Historie zeigen.
type DocStamp struct {
	Number, Name string
	Revision     int
	State, Scope string // Stand der Revision, Ebene (Anzeigetexte)
	CreatedBy    string
	ReviewedBy   string
	ValidFrom    time.Time
	ReleasedBy   string
	ReleasedAt   time.Time
	History      []HistoryRow
}

// RenderOptions: feste Erzeugungszeit (Tests, Nachweis), sonst die jetzige.
type RenderOptions struct {
	CreationDate time.Time
	trace        func(page int, x, y float64, text string) // Tests: jede gezeichnete Textzeile
}

func dateText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(time.Local).Format("02.01.2006")
}

// docFields: Platzhalter {doc_number}, {doc_name}, {doc_rev}, {doc_state}, {doc_created}, {doc_reviewed}, {doc_released},
// {doc_valid_from}, {doc_scope}, {today} (Katalog in internal/modules/document/validate.go).
func (r *renderer) docFields() {
	r.fields["today"] = time.Now().In(time.Local).Format("02.01.2006")
	d := r.s.Doc
	if d == nil {
		return
	}
	r.fields["doc_number"], r.fields["doc_name"] = d.Number, d.Name
	r.fields["doc_rev"] = strconv.Itoa(d.Revision)
	r.fields["doc_state"], r.fields["doc_scope"] = d.State, d.Scope
	r.fields["doc_created"], r.fields["doc_reviewed"], r.fields["doc_released"] = d.CreatedBy, d.ReviewedBy, d.ReleasedBy
	r.fields["doc_valid_from"] = dateText(d.ValidFrom)
}

func (r *renderer) docHeader(e Element, x, y float64) {
	d := r.s.Doc
	if d == nil {
		return
	}
	title := cleanWith(hasGoOrFallback, d.Name) // die Schrift wird erst unten gewählt
	left := "Dok.-Nr. " + d.Number + " · Revision " + strconv.Itoa(d.Revision)
	page := "Seite " + r.fields["page"] + " von {nb}"
	if e.Style.Align == "compact" {
		lh := r.setStyle(Style{Size: 11, Bold: true}, true)
		r.cell(x, y, e.W*0.6, lh, title, "L")
		r.setStyle(Style{Size: 8, Gray: 90}, false)
		r.cell(x+e.W*0.6, y, e.W*0.4, 4, left, "R")
		r.cell(x+e.W*0.6, y+4, e.W*0.4, 4, page, "R")
		r.hline(x, y+max(e.H, 9)-0.5, e.W, 150)
		return
	}
	h := max(e.H, 16)
	r.pdf.SetDrawColor(120, 120, 120)
	r.pdf.Rect(x, y, e.W, h, "D")
	c1, c2 := e.W*0.5, e.W*0.78
	r.pdf.Line(x+c1, y, x+c1, y+h)
	r.pdf.Line(x+c2, y, x+c2, y+h)
	r.pdf.Line(x, y+h/2, x+e.W, y+h/2)
	r.setStyle(Style{Size: 11, Bold: true}, true)
	r.cell(x+2, y+1.5, c1-4, 5, title, "L")
	r.setStyle(Style{Size: 8, Gray: 70}, false)
	r.cell(x+2, y+h/2+1.5, c1-4, 4, "Gültig ab "+dateText(d.ValidFrom), "L")
	r.cell(x+c1+2, y+1.5, c2-c1-4, 4, "Dok.-Nr. "+d.Number, "L")
	r.cell(x+c1+2, y+h/2+1.5, c2-c1-4, 4, "Revision "+strconv.Itoa(d.Revision), "L")
	r.cell(x+c2+2, y+1.5, e.W-c2-4, 4, page, "L")
	if d.ReleasedBy != "" {
		r.cell(x+c2+2, y+h/2+1.5, e.W-c2-4, 4, r.clean(d.ReleasedBy), "L")
	}
}

func (r *renderer) history(e Element, x, y float64) {
	d := r.s.Doc
	if d == nil || len(d.History) == 0 {
		return
	}
	lh := r.setStyle(Style{Size: 8}, false)
	rows := int(max(e.H, lh*2)/lh) - 1 // Kopfzeile abgezogen
	if rows < 1 {
		rows = 1
	}
	hist := d.History
	if len(hist) > rows {
		hist = hist[len(hist)-rows:] // die jüngsten
	}
	r.setStyle(Style{Size: 8, Bold: true}, true)
	r.cell(x, y, 12, lh, "Rev.", "L")
	r.cell(x+12, y, 24, lh, "Datum", "L")
	r.cell(x+36, y, 40, lh, "Bearbeiter", "L")
	r.cell(x+76, y, e.W-76, lh, "Änderung", "L")
	r.hline(x, y+lh, e.W, 170)
	r.setStyle(Style{Size: 8}, false)
	for i, h := range hist {
		yy := y + float64(i+1)*lh + 0.6
		r.cell(x, yy, 12, lh, strconv.Itoa(h.Rev), "L")
		r.cell(x+12, yy, 24, lh, dateText(h.At), "L")
		r.cell(x+36, yy, 40, lh, r.clean(h.Author), "L")
		line := r.clean(strings.ReplaceAll(h.Note, "\n", " "))
		if w := e.W - 76; r.pdf.GetStringWidth(line) > w {
			ws := r.wrap(line, w)
			line = ws[0] + "…"
		}
		r.cell(x+76, yy, e.W-76, lh, line, "L")
	}
}

// SampleData: Beispieldaten für die Vorschau einer Vorlage (rows Tabellenzeilen).
func SampleData(kind Kind, rows int) Data {
	d := Data{Fields: map[string]string{"title": "Presse 1", "date": "01.02.2027", "infra": "Halle › Presse", "executor": "Tim Technik"},
		Tables: map[string]Table{}}
	src := "checklist"
	if kind == KindTime {
		src = "times"
	}
	t := Table{Empty: "Nichts erfasst."}
	for i := 0; i < rows; i++ {
		t.Rows = append(t.Rows, Row{Cells: map[string]string{"nr": "1", "label": "Ölstand prüfen", "result": "erledigt", "rating": "i. O.", "date": "01.02.", "ref": "Wartung"}, Tone: "ok"})
	}
	d.Tables[src] = t
	return d
}
