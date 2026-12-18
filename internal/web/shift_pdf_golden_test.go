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

// renderShiftPDFLegacyForGolden: Zeichner, dessen Ausgabe festgehalten ist.
func renderShiftPDFLegacyForGolden(d *shiftPDFDoc) ([]byte, error) { return renderShiftPDF(d) }
