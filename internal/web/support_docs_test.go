package web

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func supportPlain(blocks []supportBlock) string {
	var b strings.Builder
	add := func(runs []supportRun) {
		for _, r := range runs {
			b.WriteString(r.Text)
		}
		b.WriteByte(' ')
	}
	for _, bl := range blocks {
		for _, it := range bl.Items {
			add(it)
		}
		for _, row := range bl.Rows {
			for _, c := range row {
				add(c)
			}
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// Die Vorlagen werden unverändert eingebettet: jedes Wort der Quelle steht in der
// Ausgabe (außer den Zeichen der Auszeichnung und dem Kundenfeld).
func TestSupportDocsKeepSourceText(t *testing.T) {
	for _, d := range supportDocs {
		got := supportPlain(parseSupportDoc(d.md))
		for _, line := range strings.Split(strings.ReplaceAll(d.md, "\r", ""), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "|---") {
				continue
			}
			line = strings.TrimLeft(line, "# ")
			if n := supportListMarker(line); n > 0 {
				line = line[n:]
			}
			line = strings.ReplaceAll(strings.ReplaceAll(line, "**", ""), "|", " ")
			for _, w := range strings.Fields(line) {
				if !strings.Contains(got, w) {
					t.Errorf("%s: Wort %q fehlt", d.Key, w)
				}
			}
		}
	}
}

func TestSupportDocsContent(t *testing.T) {
	all := supportDocs[0].md + supportDocs[1].md
	for _, want := range []string{"Strobl-Elektrotechnik e.K.", "Am Vogelherd 7A, 86920 Denklingen", "HRA 16703", "**Der Anbieter übernimmt keine Haftung**"} {
		if !strings.Contains(all, want) {
			t.Errorf("Vorlage ohne %q", want)
		}
	}
	for _, old := range []string{"Staudenweg", "Finning", "Strobl - "} {
		if strings.Contains(all, old) {
			t.Errorf("Vorlage mit altem Stand %q", old)
		}
	}
	blocks := parseSupportDoc(supportDocs[0].md)
	var tables, lists, h2 int
	for _, b := range blocks {
		switch b.Kind {
		case "table":
			tables++
			if len(b.Rows) != 4 || len(b.Rows[0]) != 4 {
				t.Errorf("Stufentabelle: %d Zeilen", len(b.Rows))
			}
		case "ol":
			lists++
		case "h2":
			h2++
		}
	}
	if tables != 1 || h2 != 9 || lists < 6 {
		t.Errorf("Gliederung: Tabellen %d, Abschnitte %d, Listen %d", tables, h2, lists)
	}
}

func TestSupportCustomerFill(t *testing.T) {
	full := companyProfile{Name: "Muster GmbH", NameAddition: "Werk Süd", Street: "Weg 1", PostalCode: "12345", City: "Ort", Country: "Deutschland", Management: "Erika Muster"}
	if got := supportCustomerLine(full); got != "Muster GmbH, Werk Süd, Weg 1, 12345 Ort, vertreten durch Erika Muster" {
		t.Errorf("voll: %q", got)
	}
	blank := "______________________"
	if got, want := supportCustomerLine(companyProfile{}), blank+" (Firma), "+blank+" (Anschrift), vertreten durch "+blank; got != want {
		t.Errorf("leer: %q", got)
	}
	if got := supportCustomerLine(companyProfile{Name: "Muster GmbH", Country: "Österreich", City: "Wels"}); got != "Muster GmbH, Wels, Österreich, vertreten durch "+blank {
		t.Errorf("teilweise: %q", got)
	}
	d, _ := supportDocByKey("vertrag")
	p := supportPlain(d.blocks(full))
	if !strings.Contains(p, "Muster GmbH, Werk Süd, Weg 1") || strings.Contains(p, "[Firma, Anschrift") {
		t.Error("Kunde nicht ausgefüllt")
	}
	if !strings.Contains(p, "USt-IdNr. [________]") {
		t.Error("offenes Feld des Anbieters verändert")
	}
	if _, ok := supportDocByKey("../etc"); ok {
		t.Error("unbekanntes Dokument")
	}
}

// Firmenangaben sind Text: keine Auszeichnung, kein HTML.
func TestSupportDocHTMLEscapes(t *testing.T) {
	d, _ := supportDocByKey("vertrag")
	out := string(supportDocHTML(d.blocks(companyProfile{Name: `<script>**x** | y`})))
	if strings.Contains(out, "<script>") || !strings.Contains(out, "&lt;script&gt;**x** | y") {
		t.Error("Firmenname nicht maskiert")
	}
	for _, want := range []string{"<table", "<ol>", "<b>Strobl-Elektrotechnik e.K.</b>", "§ 6 Haftung"} {
		if !strings.Contains(out, want) {
			t.Errorf("HTML ohne %q", want)
		}
	}
}

func TestSupportDocPDF(t *testing.T) {
	for _, d := range supportDocs {
		blocks := d.blocks(companyProfile{Name: "Muster GmbH"})
		raw, err := supportDocPDF(d.Title, blocks, time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC))
		if err != nil || !bytes.HasPrefix(raw, []byte("%PDF")) || len(raw) < 5000 {
			t.Fatalf("%s: %v, %d Byte", d.Key, err, len(raw))
		}
		// Zeichen ohne Glyphe würden als „?“ erscheinen
		src := supportPlain(blocks)
		if got := supportPDFText(src); strings.Count(got, "?") != strings.Count(src, "?") {
			t.Errorf("%s: Zeichen ohne Glyphe: %s", d.Key, got)
		}
	}
}

// Ein Wort ohne Leerzeichen darf im PDF nicht über den Rand laufen.
func TestSupportSplitWide(t *testing.T) {
	width := func(s string) float64 { return float64(len([]rune(s))) }
	got := supportSplitWide("Äbcdefg", 3, width)
	if strings.Join(got, "|") != "Äbc|def|g" {
		t.Errorf("%q", got)
	}
	if got := supportSplitWide("ab", 3, width); len(got) != 1 || got[0] != "ab" {
		t.Errorf("%q", got)
	}
}
