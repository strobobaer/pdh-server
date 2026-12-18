package web

// Gleichheitsnachweis des Schichtplan-PDF (Dokumenten-Designer D7): Die Ausgabe über das Dokument
// (Sonderobjekt „Planraster“) zeichnet dasselbe wie der Zeichner vor D7. Festgehalten sind die Prüfsummen der
// entpackten Seiteninhalte (nicht der ganzen Datei: die Verdichtung der Schriftobjekte kann je Go-Fassung
// abweichen) für A4 und A3 mit 1 bis 8 Wochen. Die Datei testdata/shift_pdf_golden.txt entstand mit dem
// Zeichner von 0.82.266 (vor D7).
//   PDH_SHIFT_GOLDEN_UPDATE=1 go test ./internal/web -run TestShiftPDFGolden   (nur mit unverändertem Zeichner)

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"

	"pdh/internal/modules/document"
)

// shiftPDFContentHash: Prüfsumme über den entpackten Inhalt aller Seiten (Seitenzahl vorn).
func shiftPDFContentHash(t *testing.T, data []byte) string {
	t.Helper()
	pages := map[int][]byte{}
	err := api.ExtractContent(context.Background(), bytes.NewReader(data), nil, func(r io.Reader, page int) error {
		b, err := io.ReadAll(r)
		pages[page] = b
		return err
	}, model.NewDefaultConfiguration())
	if err != nil {
		t.Fatal(err)
	}
	nums := make([]int, 0, len(pages))
	for n := range pages {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	h := sha256.New()
	for _, n := range nums {
		fmt.Fprintf(h, "%d:%d|", n, len(pages[n]))
		h.Write(pages[n])
	}
	return fmt.Sprintf("%d:%s", len(nums), hex.EncodeToString(h.Sum(nil))[:24])
}
// shiftGoldenCases: Format und Wochen der Prüfung; Personenzahl so, dass auch Folgeseiten vorkommen.
func shiftGoldenCases() (names []string, docs []*shiftPDFDoc) {
	for _, a3 := range []bool{false, true} {
		for weeks := 1; weeks <= 8; weeks++ {
			size := "a4"
			if a3 {
				size = "a3"
			}
			names = append(names, fmt.Sprintf("%s-%dw", size, weeks))
			docs = append(docs, shiftPDFSample(9, weeks, a3))
		}
	}
	names = append(names, "a4-1w-folgeseiten", "a3-3w-viel")
	docs = append(docs, shiftPDFSample(150, 1, false), shiftPDFSample(60, 3, true))
	return names, docs
}

const shiftGoldenFile = "testdata/shift_pdf_golden.txt"

func TestShiftPDFGolden(t *testing.T) {
	names, docs := shiftGoldenCases()
	got := map[string]string{}
	for i, d := range docs {
		data, err := renderShiftPDFLegacyForGolden(d)
		if err != nil {
			t.Fatal(err)
		}
		got[names[i]] = shiftPDFContentHash(t, data)
	}
	if os.Getenv("PDH_SHIFT_GOLDEN_UPDATE") == "1" {
		var b strings.Builder
		for _, n := range names {
			fmt.Fprintf(&b, "%s %s\n", n, got[n])
		}
		if err := os.WriteFile(shiftGoldenFile, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(shiftGoldenFile)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 {
			want[f[0]] = f[1]
		}
	}
	for _, n := range names {
		if got[n] != want[n] {
			t.Errorf("%s: Inhalt weicht ab: %s, festgehalten %s", n, got[n], want[n])
		}
	}
}

// renderShiftPDFLegacyForGolden: zeichnet über den Weg des Dokuments – mitgelieferte Definition, kanonisch
// gespeichert, wieder gelesen, Vorlage daraus. Die festgehaltenen Hashes stammen vom Zeichner vor D7.
func renderShiftPDFLegacyForGolden(d *shiftPDFDoc) ([]byte, error) {
	raw, err := document.Canonical(document.DefaultShiftDefinition())
	if err != nil {
		return nil, err
	}
	def, err := document.Decode(raw)
	if err != nil {
		return nil, err
	}
	return renderShiftPDFWith(d, shiftDocTemplateFromPlan(*def.Plan))
}

// Die Vorlage der mitgelieferten Definition ist die Vorgabe des Zeichners; der Zeichner mit Vorgabe
// liefert dieselben Bytes wie der Weg über das Dokument.
func TestShiftTemplateDefaultFromDocument(t *testing.T) {
	raw, _ := document.Canonical(document.DefaultShiftDefinition())
	def, err := document.Decode(raw)
	if err != nil || def.Plan == nil {
		t.Fatal(err)
	}
	if got := shiftDocTemplateFromPlan(*def.Plan); got != shiftDocTemplateDefault {
		t.Fatalf("Vorlage weicht ab: %+v", got)
	}
	a, _ := renderShiftPDF(shiftPDFSample(9, 2, true))
	b, _ := renderShiftPDFLegacyForGolden(shiftPDFSample(9, 2, true))
	if !bytes.Equal(a, b) {
		t.Fatal("Ausgabe über das Dokument weicht vom Zeichner mit Vorgabe ab")
	}
}

// Eine geänderte Vorlage verändert das PDF (Legende, Titel, Seitenzahl, Kopf).
func TestShiftTemplateChangesOutput(t *testing.T) {
	base, _ := renderShiftPDF(shiftPDFSample(9, 1, false))
	for name, mod := range map[string]func(*shiftDocTemplate){
		"titel":   func(x *shiftDocTemplate) { x.Title = "Dienstplan" },
		"legende": func(x *shiftDocTemplate) { x.LegendUnder, x.LegendVacation = false, false },
		"seiten":  func(x *shiftDocTemplate) { x.PageNumbers = false },
		"kopf":    func(x *shiftDocTemplate) { x.Company, x.Address, x.Stand, x.Filters, x.Responsible = false, false, false, false, false },
		"fuss":    func(x *shiftDocTemplate) { x.Legal = false },
	} {
		tpl := shiftDocTemplateDefault
		mod(&tpl)
		got, err := renderShiftPDFWith(shiftPDFSample(9, 1, false), tpl)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(base, got) {
			t.Errorf("%s: Ausgabe unverändert", name)
		}
	}
}
