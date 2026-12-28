package web

// Gleichheitsnachweis des Schichtplan-PDF (Dokumenten-Designer D7): Die Ausgabe über das Dokument
// (Sonderobjekt „Planraster“) zeichnet dasselbe wie der Zeichner vor D7. Festgehalten sind die Prüfsummen der
// entpackten Seiteninhalte (nicht der ganzen Datei: die Verdichtung der Schriftobjekte kann je Go-Fassung
// abweichen) für A4 und A3 mit 1 bis 8 Wochen. Die Datei testdata/shift_pdf_golden.txt entstand mit dem
// Zeichner von 0.82.266 (vor D7).
//   PDH_SHIFT_GOLDEN_UPDATE=1 PDH_SHIFT_GOLDEN_OLD_RENDERER=1 go test ./internal/web -run TestShiftPDFGolden
//   (nur mit dem Zeichner von vor D7, Commit 470aab83; die Fälle mit Logo und Auswahl wurden dort erzeugt)

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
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
// shiftGoldenCases: Format und Wochen der Prüfung; Personenzahl so, dass auch Folgeseiten vorkommen. Dazu je ein
// Fall mit Logo und mit Auswahl (Gruppe, Plan, Modell). Die Stempelzeit der Stichproben hat eine feste Zone.
func shiftGoldenCases(t *testing.T) (names []string, docs []*shiftPDFDoc) {
	t.Helper()
	logo := filepath.Join(t.TempDir(), "logo.png")
	if err := os.WriteFile(logo, testPNG(t, 300, 100), 0o644); err != nil {
		t.Fatal(err)
	}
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
	withLogo := shiftPDFSample(9, 2, false)
	withLogo.Logo = logo
	withFilter := shiftPDFSample(9, 2, true)
	withFilter.Logo = logo
	withFilter.Group, withFilter.Plan, withFilter.Model = "Gruppe Süd", "Plan Winter 2026", "Dreischicht"
	withFilter.Dept = "Instandhaltung"
	names = append(names, "a4-2w-logo", "a3-2w-logo-auswahl")
	docs = append(docs, withLogo, withFilter)
	return names, docs
}

const shiftGoldenFile = "testdata/shift_pdf_golden.txt"

func TestShiftPDFGolden(t *testing.T) {
	names, docs := shiftGoldenCases(t)
	got := map[string]string{}
	for i, d := range docs {
		data, err := renderShiftPDFLegacyForGolden(d)
		if err != nil {
			t.Fatal(err)
		}
		got[names[i]] = shiftPDFContentHash(t, data)
	}
	if os.Getenv("PDH_SHIFT_GOLDEN_UPDATE") == "1" {
		// Die Festhaltung muss vom Zeichner vor D7 (Commit 470aab83) stammen. Wer sie mit dem neuen Zeichner
		// überschreibt, hebt den Gleichheitsnachweis auf – deshalb nur mit ausdrücklicher Bestätigung.
		if os.Getenv("PDH_SHIFT_GOLDEN_OLD_RENDERER") != "1" {
			t.Fatal("Festhaltung nicht überschrieben: nur mit dem Zeichner von vor D7 (Commit 470aab83) und PDH_SHIFT_GOLDEN_OLD_RENDERER=1")
		}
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

// Der Planer-Dialog schickt „Wie im Dokument“ als leeres Format: dann gilt das Format des Dokuments (A3), ein
// ausdrücklich gewähltes A4 überschreibt es. Die Vorlage des Dialogs muss die leere Wahl als erste anbieten.
func TestShiftFormatFromForm(t *testing.T) {
	plan := func(f document.Format) *document.Definition {
		d := document.Reformat(document.DefaultShiftDefinition(), f)
		return &d
	}
	for _, c := range []struct {
		query string
		doc   *document.Definition
		want  string
	}{
		{"from=2026-12-21&format=", plan(document.FormatA3Landscape), "a3"},
		{"from=2026-12-21", plan(document.FormatA3Landscape), "a3"},
		{"from=2026-12-21&format=", plan(document.FormatA4Landscape), "a4"},
		{"from=2026-12-21&format=", plan(document.A4Portrait), "a4p"},
		{"from=2026-12-21&format=", nil, "a4"},
		{"from=2026-12-21&format=a4", plan(document.FormatA3Landscape), "a4"},
		{"from=2026-12-21&format=a4", plan(document.A4Portrait), "a4"},
		{"from=2026-12-21&format=a4p", plan(document.FormatA3Landscape), "a4p"},
		{"from=2026-12-21&format=a3", nil, "a3"},
	} {
		u, err := url.ParseQuery(c.query)
		if err != nil {
			t.Fatal(err)
		}
		if got := shiftFormat(u.Get("format"), c.doc); got != c.want {
			t.Errorf("%q (Dokument %+v): %v, erwartet %v", c.query, c.doc, got, c.want)
		}
	}
	raw, err := os.ReadFile("../../web/templates/planner.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `name="format"><option value="">`) {
		t.Error("Planer-Dialog: erste Formatwahl ist nicht „Wie im Dokument“ (leer)")
	}
	if !strings.Contains(string(raw), `<option value="a4p">A4 hoch</option>`) {
		t.Error("Planer-Dialog: „A4 hoch“ fehlt")
	}
}