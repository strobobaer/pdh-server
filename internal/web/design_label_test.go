package web

import (
	"strings"
	"testing"
)

func TestQRPathData(t *testing.T) {
	d, n, ok := qrPathData("https://pdh.example/p/1")
	if !ok || n < 21+8 || !strings.HasPrefix(d, "M") || !strings.Contains(d, "h") {
		t.Fatalf("qrPathData: ok=%v n=%d d=%.20q", ok, n, d)
	}
}

func TestLabelPreviewProfiles(t *testing.T) {
	s := labelSize{W: 62, H: 29}
	l := labelLayout{Elements: []labelElement{
		{Key: "pn", X: 1, Y: 1, W: 40, H: 3, Size: 3, Visible: true},
		{Key: labelKeyBarcode, ID: "b1", Src: "ÄÖ", X: 1, Y: 5, W: 30, H: 8, Visible: true},
		{Key: labelKeyLine, ID: "l1", X: 50, Y: 1, W: 20, H: 0.3, Th: 0.3, Visible: true, Rot: 90},
	}}
	ps := labelPreviewProfiles("de", l, s, labelItem{PartNumber: "PJJ123C", Name: "Schraube", URL: "https://pdh.example/p/1"})
	if len(ps) != 4 {
		t.Fatalf("Profile: %d", len(ps))
	}
	ids := map[string]labelPreviewProfile{}
	for _, p := range ps {
		ids[p.ID] = p
	}
	for _, id := range []string{"pdf", "zpl203", "zpl300", "dymo"} {
		if _, ok := ids[id]; !ok {
			t.Errorf("Profil %s fehlt", id)
		}
	}
	if !strings.Contains(ids["zpl203"].Code, "^XA") {
		t.Errorf("ZPL-Code: %.20q", ids["zpl203"].Code)
	}
	all := strings.Join(ids["pdf"].Hints, "|")
	if !strings.Contains(all, "Code 128") {
		t.Errorf("ungültiger Barcode ohne Hinweis: %v", ids["pdf"].Hints)
	}
	if !strings.Contains(strings.Join(ids["zpl203"].Hints, "|"), "Schrift nur") {
		t.Errorf("kleine Schrift ohne Hinweis: %v", ids["zpl203"].Hints)
	}
	if !strings.Contains(strings.Join(ids["pdf"].Hints, "|"), "Rand") {
		t.Errorf("Element außerhalb ohne Hinweis: %v", ids["pdf"].Hints)
	}
	if !strings.Contains(strings.Join(ids["dymo"].Hints, "|"), "DYMO") {
		t.Errorf("Drehung ohne DYMO-Hinweis: %v", ids["dymo"].Hints)
	}
}

func TestClipCode(t *testing.T) {
	long := strings.Repeat("x", labelPreviewCodeMax+50)
	if got := clipCode(long); len([]rune(got)) > labelPreviewCodeMax+3 || !strings.HasSuffix(got, "…") {
		t.Errorf("clipCode: %d", len(got))
	}
	if clipCode("kurz") != "kurz" {
		t.Error("kurz verändert")
	}
}

// Die Zeichenfläche bietet auch die A4-Bögen an.
func TestDesignLabelSizesContainSheets(t *testing.T) {
	got := map[any]bool{}
	for _, s := range designLabelSizes() {
		got[s["key"]] = true
	}
	for _, k := range []string{"62x29", "a4-70x37", "a4-105x42", "a4-70x42"} {
		if !got[k] {
			t.Errorf("%s fehlt", k)
		}
	}
}

// Abgeschnittene Texte stehen in der Prüfung; die schmalen Etiketten 29 × 62 schneiden ihre Beispielwerte nicht ab.
func TestLabelPreviewReportsCutText(t *testing.T) {
	s := labelSize{W: 29, H: 62}
	cut := func(e labelElement) map[string]bool {
		out := map[string]bool{}
		e.X, e.Y, e.H, e.Visible = 1, 1, 3.4, true
		for _, p := range labelPreviewProfiles("de", labelLayout{Elements: []labelElement{e}}, s, labelItem{PartNumber: "4711-6205-2RSH-C3", MinQty: "4", Unit: "Stück", URL: "https://x/1"}) {
			out[p.ID] = strings.Contains(strings.Join(p.Hints, "|"), "abgeschnitten")
		}
		return out
	}
	if got := cut(labelElement{Key: "min", W: 9.9, Size: 7.5, Bold: true, Prefix: "Min ", Lines: 1}); !got["pdf"] {
		t.Errorf("Mindestmenge: %v", got)
	}
	if got := cut(labelElement{Key: "pn", W: 26, Size: 10, Bold: true, Mono: true, Lines: 1}); !got["pdf"] || got["dymo"] {
		t.Errorf("Teilenummer: %v", got)
	}
	if got := cut(labelElement{Key: "pn", W: 8, Size: 14, Lines: 1}); !got["zpl203"] || !got["zpl300"] {
		t.Errorf("Zebra: %v", got)
	}
	if got := cut(labelElement{Key: "pn", W: 27, Size: 7, Mono: true, Lines: 1}); got["pdf"] || got["zpl203"] {
		t.Errorf("passt, trotzdem gemeldet: %v", got)
	}
	// Feste Zeilen zählen einzeln: eine zu lange neben einer kurzen wird abgeschnitten, auch wenn die Summe in zwei Zeilen passt.
	if got := cut(labelElement{Key: labelKeyXText, Text: "Nur Originalteile\nA", W: 20, Size: 8, Lines: 1}); !got["zpl203"] || !got["zpl300"] {
		t.Errorf("Zebra, zwei Zeilen: %v", got)
	}
	if got := cut(labelElement{Key: labelKeyXText, Text: "Presse 3\nHalle 1", W: 20, Size: 8, Lines: 1}); got["zpl203"] || got["zpl300"] {
		t.Errorf("Zebra, zwei kurze Zeilen gemeldet: %v", got)
	}
	for _, k := range labelKinds {
		_, hoch := shippedLabelSizes(k.Key)
		if hoch.W > 40 { // Kanban-Karte
			continue
		}
		vals := map[string]string{}
		for _, f := range labelFieldsFor(k.Key) {
			vals[f.Key] = f.Sample
		}
		for _, size := range []labelSize{hoch} {
			l := defaultKindLayout(k.Key, size)
			l.sanitizeFor(k.Key, size)
			for _, h := range labelPreviewProfiles("de", l, size, labelItem{Kind: k.Key, URL: "https://x/1", Values: vals})[0].Hints {
				t.Errorf("%s %s: %s", k.Key, size.Label, h)
			}
		}
	}
}
