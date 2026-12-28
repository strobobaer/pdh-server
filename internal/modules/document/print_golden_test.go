package document

// Vergleich Seite für Seite (Designer-Umzug Paket 4): Alle mitgelieferten Vorlagen und die Testvorlagen drucken wie vor der
// Umstellung der Druckbreite auf das Format. testdata/print_pages.golden entstand mit dem Stand 0.82.465, also VOR der Änderung;
// festgehalten sind je Seite Maß und Prüfsumme des entpackten Seiteninhalts.
// Neu schreiben nur bewusst mit PDH_PRINT_GOLDEN_UPDATE=1 (und den Unterschied im Commit nennen).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"

	"pdh/internal/modules/protocol"
)

const printGoldenFile = "testdata/print_pages.golden"

type printCase struct {
	name string
	kind Kind
	def  Definition
	data protocol.Data
}

// printPages: je Seite Maß (mm) und Prüfsumme des Inhalts.
func printPages(t *testing.T, pdf []byte) []string {
	t.Helper()
	conf := model.NewDefaultConfiguration()
	dims, err := api.PageDims(context.Background(), bytes.NewReader(pdf), conf)
	if err != nil {
		t.Fatal(err)
	}
	pages := make([]string, len(dims))
	err = api.ExtractContent(context.Background(), bytes.NewReader(pdf), nil, func(r io.Reader, n int) error {
		b, err := io.ReadAll(r)
		sum := sha256.Sum256(b)
		pages[n-1] = fmt.Sprintf("%.0fx%.0f %s", dims[n-1].Width/72*25.4, dims[n-1].Height/72*25.4, hex.EncodeToString(sum[:])[:24])
		return err
	}, conf)
	if err != nil {
		t.Fatal(err)
	}
	return pages
}

func printSample(k protocol.Kind, rows int) protocol.Data {
	d := protocol.Data{Fields: map[string]string{"title": "Presse 1", "date": "01.02.2027", "infra": "Halle › Presse", "executor": "Tim Technik",
		"company_line": "Muster Werke GmbH", "company_address": "Industriestraße 5 · 86150 Augsburg", "legal_line": "Muster Werke GmbH · HRB 1",
		"head_title": "Ausdruck", "notes": "Bemerkung mit einem längeren Text, der über die Breite der Seite hinausgeht und deshalb umbrochen werden muss, damit alles lesbar bleibt."},
		Tables: map[string]protocol.Table{}}
	for _, e := range protocol.Builtin(k).Body {
		if e.When != "" && d.Fields[e.When] == "" {
			d.Fields[e.When] = "ja"
		}
		if e.Source == "" {
			continue
		}
		tb := protocol.Table{Empty: "Nichts erfasst."}
		for i := 0; i < rows; i++ {
			cells := map[string]string{}
			for _, c := range e.Columns {
				cells[c.Key] = "Wert " + c.Key + " mit etwas mehr Text"
			}
			tb.Rows = append(tb.Rows, protocol.Row{Cells: cells, Tone: "ok"})
		}
		d.Tables[e.Source] = tb
	}
	return d
}

// printCases: mitgelieferte Vorlagen je Kopfstil und Zeilenzahl, dazu Testvorlagen mit mehreren Seiten, Gestaltungen,
// Wiederholbereich, Eingabefeldern und fehlendem Format.
func printCases() []printCase {
	var out []printCase
	add := func(name string, k Kind, def Definition, data protocol.Data) {
		out = append(out, printCase{name, k, def, data})
	}
	styles := []string{HeaderOff, HeaderISO, HeaderCompact}
	for _, k := range []protocol.Kind{protocol.KindMaintenance, protocol.KindTime, protocol.KindWeek, protocol.KindPlanning, protocol.KindProject} {
		for _, st := range styles {
			for _, rows := range []int{0, 3, 70} {
				def := FromProtocolTemplate(protocol.Builtin(k))
				def.Header.Style = st
				add(fmt.Sprintf("%s-%s-%d", k, st, rows), Kind(k), def, printSample(k, rows))
			}
		}
	}
	for _, k := range formKindOrder {
		for _, st := range styles {
			for _, rows := range []int{0, 3, 70} {
				def := FromProtocolTemplate(kinds[k].Builtin())
				def.Header.Style = st
				add(fmt.Sprintf("%s-%s-%d", k, st, rows), k, def, kinds[k].Sample(rows))
			}
		}
	}
	add("form.fill-vorgabe", KindFormFill, DefaultFillDefinition(), kinds[KindFormFill].Sample(0))
	fill := DefaultFillDefinition()
	fill.Header.Style = HeaderCompact
	fill.Pages = append(fill.Pages, Page{Master: standardMaster, Body: []protocol.Element{
		{Type: protocol.ElInChoice, W: 90, H: 17, Input: &protocol.Input{Key: "auswahl", Label: "Auswahl", Options: []string{"Ja", "Nein"}}},
		{Type: protocol.ElInSign, X: 90, W: 90, H: 24, Input: &protocol.Input{Key: "unterschrift", Label: "Unterschrift"}},
	}})
	add("form.fill-zwei-seiten", KindFormFill, fill, kinds[KindFormFill].Sample(0))

	two := twoPageDef()
	two.AllPages = true
	two.HeadMode, two.FootMode = protocol.FrameOwn, protocol.FrameOwn
	for _, st := range styles {
		d := two
		d.Header.Style = st
		add("zwei-gestaltungen-"+st, KindProtocolMaintenance, d, printSample(protocol.KindMaintenance, 3))
	}
	add("firmenkopf-gestaltung", KindFormWork, Definition{Schema: 1, Format: A4Portrait, HeadMode: protocol.FrameOwn, FootMode: protocol.FrameOwn,
		Header: HeaderSpec{Style: HeaderISO}, Masters: []Master{FirmenkopfMaster()},
		Pages: []Page{{Master: MasterFirmenkopf, Body: []protocol.Element{{Type: protocol.ElText, Text: "Inhalt", W: 180, H: 6}}}}}, kinds[KindFormWork].Sample(1))
	rep := repeatDef(protocol.Element{Type: protocol.ElRepeat, Source: "checklist", W: 85, H: 20, Cols: 2, Gap: 5},
		protocol.Element{Type: protocol.ElText, Text: "{label}: {result}", W: 60, H: 5},
		protocol.Element{Type: protocol.ElField, Text: "Bewertung", Field: "rating", Y: 6, W: 60, H: 5})
	rep.Header.Style = HeaderISO
	add("wiederholbereich", KindProtocolMaintenance, rep, printSample(protocol.KindMaintenance, 30))
	bare := FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))
	bare.Format = Format{}
	bare.Header.Style = HeaderISO
	add("ohne-format", KindProtocolMaintenance, bare, printSample(protocol.KindMaintenance, 3))
	return out
}

func printLines(t *testing.T) []string {
	t.Helper()
	at := time.Date(2027, 2, 1, 10, 0, 0, 0, time.UTC)
	stamps := map[string]protocol.Stamp{
		"entwurf": {Draft: true, Number: "WP-2027-0001", Version: 1},
		"frei": {Number: "WP-2027-0001", Version: 2, ReleasedBy: "Max Muster", ReleasedAt: at, AsOf: at,
			Doc: &protocol.DocStamp{Number: "FB-0001", Name: "Vorlage", Revision: 2, State: "Freigegeben", Scope: "Firma", CreatedBy: "Erika Muster",
				ReviewedBy: "Max Muster", ReleasedBy: "Max Muster", ReleasedAt: at, ValidFrom: at}},
	}
	var out []string
	for _, c := range printCases() {
		tpl, err := c.def.ProtocolTemplate("k", protocol.Kind(c.kind), "Vorlage")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		for _, head := range []string{"ohne", "firmenkopf"} {
			x := tpl
			if head == "firmenkopf" {
				x = tpl.WithLetterhead(DefaultLetterhead(KindLetterheadPortrait).Letterhead())
			}
			for _, sn := range []string{"entwurf", "frei"} {
				pdf, err := protocol.RenderWith(x, c.data, stamps[sn], protocol.RenderOptions{CreationDate: at})
				if err != nil {
					t.Fatalf("%s: %v", c.name, err)
				}
				for i, p := range printPages(t, pdf) {
					out = append(out, fmt.Sprintf("%s/%s/%s seite %d %s", c.name, head, sn, i+1, p))
				}
			}
			raw, err := json.Marshal(protocol.Office(x, c.data, stamps["frei"]))
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(raw)
			out = append(out, fmt.Sprintf("%s/%s/office %s", c.name, head, hex.EncodeToString(sum[:])[:24]))
		}
	}
	return out
}

func TestPrintPagesGolden(t *testing.T) {
	got := printLines(t)
	if os.Getenv("PDH_PRINT_GOLDEN_UPDATE") == "1" {
		if err := os.WriteFile(printGoldenFile, []byte(strings.Join(got, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(printGoldenFile)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(raw), "\r\n", "\n")), "\n")
	if len(got) != len(want) {
		t.Errorf("%d Seiten statt %d", len(got), len(want))
	}
	bad := 0
	for i := 0; i < min(len(got), len(want)); i++ {
		if got[i] != want[i] {
			t.Errorf("weicht ab:\n  erwartet %s\n  erhalten %s", want[i], got[i])
			if bad++; bad > 10 {
				t.FailNow()
			}
		}
	}
}
