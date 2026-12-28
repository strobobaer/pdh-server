package web

// Vergleich Seite für Seite des Schichtplans mit Firmenkopf (Designer-Umzug Paket 4, festgehalten mit dem Stand 0.82.465 vor „A4 hoch“).
// Ergänzt TestShiftPDFGolden (Pläne ohne Firmenkopf). Neu schreiben nur bewusst mit PDH_SHIFT_FRAME_GOLDEN_UPDATE=1.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

func shiftFrameSample(kind document.Kind) *shiftFrame {
	return &shiftFrame{Letterhead: document.DefaultLetterhead(kind).Letterhead(), Number: "FB-0003",
		Data: protocol.Data{Fields: map[string]string{"company_line": "Muster Werke GmbH", "company_address": "Industriestraße 5 · 86150 Augsburg",
			"legal_line": "Muster Werke GmbH · HRB 1", "created_line": "Erstellt von Jürgen Öz"}, Images: map[string]string{}}}
}

func TestShiftPDFFrameGolden(t *testing.T) {
	const file = "testdata/shift_pdf_frame.golden"
	var got []string
	for _, a3 := range []bool{false, true} {
		for _, persons := range []int{9, 150} {
			for _, mode := range []string{protocol.FrameCompany, protocol.FrameOwn, protocol.FrameNone} {
				d := shiftPDFSample(persons, 2, a3)
				d.Frame = shiftFrameSample(document.KindLetterheadLandscape)
				d.Frame.HeadMode, d.Frame.FootMode = mode, mode
				pdf, err := renderShiftPDF(d)
				if err != nil {
					t.Fatal(err)
				}
				raw, err := json.Marshal(shiftOfficeDoc(d, shiftDocTemplateDefault))
				if err != nil {
					t.Fatal(err)
				}
				sum := sha256.Sum256(raw)
				got = append(got, fmt.Sprintf("a3=%v-%d-%s %s %s", a3, persons, mode, shiftPDFContentHash(t, pdf), hex.EncodeToString(sum[:])[:24]))
			}
		}
	}
	if os.Getenv("PDH_SHIFT_FRAME_GOLDEN_UPDATE") == "1" {
		if err := os.WriteFile(file, []byte(strings.Join(got, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(raw), "\r\n", "\n")), "\n")
	for i, g := range got {
		if i >= len(want) || want[i] != g {
			t.Errorf("Schichtplan mit Firmenkopf weicht ab: %s", g)
		}
	}
}
