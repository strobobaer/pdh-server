package web

// Die Gestaltung bis 0.82.496 – für die Prüfung, dass eigene Vorlagen ohne „kleinste Schrift“ unverändert drucken
// (TestLabelOutputsGolden), und als Gegenprobe der neuen Aufteilung (label_fit_test.go).

import (
	"encoding/json"
	"os"
	"testing"

	"pdh/internal/modules/document"
)

func oldLayouts(t *testing.T) map[string]labelLayout {
	t.Helper()
	raw, err := os.ReadFile("testdata/label_golden_layouts.json")
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]labelLayout
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// oldShipped: die Definitionen der mitgelieferten Vorlagen von 0.82.488 bis 0.82.496.
func oldShipped(t *testing.T) []document.Definition {
	t.Helper()
	raw, err := os.ReadFile("testdata/label_shipped_old.json")
	if err != nil {
		t.Fatal(err)
	}
	var out []document.Definition
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// defaultLabelLayout: entspricht der bisherigen festen Gestaltung.
func defaultLabelLayout(s labelSize) labelLayout {
	pad := 1.5
	q := s.H - 2*pad
	tx := pad + q + 1.5
	tw := s.W - tx - 2
	fs := func(c, n float64) float64 {
		if s.Compact {
			return c
		}
		return n
	}
	locH, nameH, rowH := fs(3.6, 4.4), fs(5.6, 6.8), fs(3.2, 3.8)
	pnY := s.H - pad - rowH - fs(2.6, 3.0)
	el := []labelElement{
		{Key: "qr", X: pad, Y: pad, W: q, H: q, Visible: true},
		{Key: "logo", X: s.W - 13.5, Y: 1.2, W: 12, H: 3.6, Visible: !s.Compact},
		{Key: "loc", X: tx, Y: pad, W: tw, H: locH, Size: fs(9, 11), Bold: true, Lines: 1, Line: true, Visible: true},
		{Key: "path", X: tx, Y: pad + locH + 0.3, W: tw, H: 2.6, Size: 5.5, Lines: 1, Visible: true},
		{Key: "infra", X: tx, Y: pnY - 2.6, W: tw, H: 2.4, Size: 5.5, Lines: 1, Visible: false},
		{Key: "name", X: tx, Y: pad + locH + 3.0, W: tw, H: nameH, Size: fs(7, 8.5), Bold: true, Lines: 2, Visible: true},
		{Key: "cat", X: tx, Y: pad + locH + 3.0 + nameH + 0.2, W: tw, H: 2.2, Size: 5.5, Lines: 1, Visible: !s.Compact},
		{Key: "pn", X: tx, Y: pnY, W: tw, H: fs(3.0, 3.6), Size: fs(8, 10), Bold: true, Mono: true, Lines: 2, Visible: true},
		{Key: "mf", X: tx, Y: s.H - pad - rowH + 0.4, W: tw * 0.62, H: rowH - 0.4, Size: fs(6, 7), Bold: true, Lines: 1, Visible: true},
		{Key: "min", X: tx + tw*0.62, Y: s.H - pad - rowH + 0.4, W: tw * 0.38, H: rowH - 0.4, Size: fs(6.5, 7.5), Bold: true, Align: "right", Lines: 1, Prefix: "Min ", Visible: true},
		{Key: "mpn", X: tx, Y: pnY - 2.6, W: tw, H: 2.4, Size: 6, Lines: 1, Visible: false},
		{Key: "ean", X: tx, Y: pnY - 2.6, W: tw, H: 2.4, Size: 6, Mono: true, Lines: 1, Visible: false},
		{Key: "text", X: tx, Y: pnY - 2.6, W: tw, H: 2.4, Size: 6, Lines: 1, Text: "Freitext", Visible: false},
	}
	for i := range el {
		el[i] = roundElement(el[i])
	}
	return labelLayout{Size: s.Key, Elements: el}
}
