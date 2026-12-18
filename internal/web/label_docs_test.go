package web

// Gleichheitsnachweis Dokumenten-Designer D5: Etikettenvorlagen als Dokumente liefern dieselben Layouts wie
// die alte Tabelle und damit denselben ZPL-Text, dasselbe DYMO-XML und ein gleichwertiges PDF.

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"pdh/internal/modules/document"
)

// labelViaDocument: das Etikett so, wie es nach dem Speichern als Dokument wieder gelesen wird
// (Definition → JSON in der Datenbank → Definition → Vorlage).
func labelViaDocument(t *testing.T, tpl labelTemplate) labelTemplate {
	t.Helper()
	s := tpl.Size()
	def := labelDocDefinition(s, tpl.Layout().Elements)
	if problems := document.Validate(labelDocKind(tpl.Kind), def); len(problems) > 0 {
		t.Fatalf("%s %s: Definition nicht gültig: %v", tpl.Kind, s.Key, problems[0])
	}
	raw, err := json.Marshal(def)
	if err != nil {
		t.Fatal(err)
	}
	var back document.Definition
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	key, w, h, els := labelFromDefinition(back)
	return labelTemplate{ID: tpl.ID, Kind: tpl.Kind, Name: tpl.Name, SizeKey: key, W: w, H: h, Elements: els}
}

func countPDFPages(pdf []byte) int {
	return bytes.Count(pdf, []byte("/Type /Page\n")) + bytes.Count(pdf, []byte("/Type /Page/"))
}

func TestLabelDocumentEqualsLegacyOutput(t *testing.T) {
	// Eigene Größen haben SizeKey "" (wie im Designer gespeichert), nicht „custom“.
	custom, ok := labelSizeFor("", 70.5, 40)
	if !ok || custom.Key != "" {
		t.Fatalf("eigene Größe nicht gebildet: %+v", custom)
	}
	tall, ok := labelSizeFor("", 40, 90)
	if !ok {
		t.Fatal("hohe eigene Größe nicht gebildet")
	}
	sizes := append([]labelSize{custom, tall, kanbanLabelSize()}, labelSizes...)
	z := zebraSettingsFrom(map[string]string{"dpi": "203", "label_width_mm": "62", "label_height_mm": "29"})
	dymoT := dymoLabelTypeByKey("11354")
	checked := 0
	for _, k := range labelKinds {
		for _, s := range sizes {
			old := labelTemplate{ID: "x", Kind: k.Key, Name: "Test", SizeKey: s.Key, W: s.W, H: s.H, Elements: defaultKindLayout(k.Key, s).Elements}
			// alle Elemente einmal sichtbar machen: auch ausgeblendete (Hidden) müssen unverändert zurückkommen
			doc := labelViaDocument(t, old)
			if !reflect.DeepEqual(old.Layout().Elements, doc.Layout().Elements) {
				t.Fatalf("%s %s: Elemente nach dem Lesen aus dem Dokument anders", k.Key, s.Key)
			}
			if doc.Size() != old.Size() {
				t.Fatalf("%s %s: Größe anders: %+v gegen %+v", k.Key, s.Key, doc.Size(), old.Size())
			}
			for _, target := range []labelSize{s, labelSizeByKey("62x29")} {
				lo, ld := old.LayoutFor(target), doc.LayoutFor(target)
				if !reflect.DeepEqual(lo, ld) {
					t.Fatalf("%s %s→%s: Layout anders", k.Key, s.Key, target.Key)
				}
				it := testLabel
				it.Manufacturer = "SKF"
				it.Kind = k.Key
				if zo, zd := zplLayoutLabel(&lo, it, target, z, 2), zplLayoutLabel(&ld, it, target, z, 2); zo != zd {
					t.Fatalf("%s %s→%s: ZPL-Text anders", k.Key, s.Key, target.Key)
				}
				if do, dd := dymoLayoutLabel(&lo, it, target, dymoT, ""), dymoLayoutLabel(&ld, it, target, dymoT, ""); do != dd {
					t.Fatalf("%s %s→%s: DYMO-XML anders", k.Key, s.Key, target.Key)
				}
				po, err1 := labelsPDF([]labelItem{it}, target, 1, 0, true, labelLayouts{k.Key: &lo})
				pd, err2 := labelsPDF([]labelItem{it}, target, 1, 0, true, labelLayouts{k.Key: &ld})
				if err1 != nil || err2 != nil {
					t.Fatalf("%s %s→%s: PDF-Fehler %v %v", k.Key, s.Key, target.Key, err1, err2)
				}
				// fpdf schreibt Zeitstempel und Kennungen: kein Bytevergleich, sondern Seitenzahl und Länge
				if countPDFPages(po) != countPDFPages(pd) || countPDFPages(po) == 0 {
					t.Fatalf("%s %s→%s: Seitenzahl anders (%d gegen %d)", k.Key, s.Key, target.Key, countPDFPages(po), countPDFPages(pd))
				}
				if d := len(po) - len(pd); d > len(po)/50 || -d > len(po)/50 {
					t.Fatalf("%s %s→%s: PDF-Länge weicht ab (%d gegen %d)", k.Key, s.Key, target.Key, len(po), len(pd))
				}
				checked++
			}
		}
	}
	if checked < 4*2*3 {
		t.Fatalf("zu wenige Fälle geprüft: %d", checked)
	}
}

// Ein Layout mit ausgeblendeten Feldern, Freitext, Präfix und Zeichengrenze bleibt beim Hin und Her gleich.
func TestLabelDocumentRoundTripKeepsEveryField(t *testing.T) {
	s := labelSizeByKey("100x50")
	els := []labelElement{
		{Key: "qr", X: 2, Y: 2, W: 20, H: 20, Visible: true},
		{Key: "logo", X: 80, Y: 1.2, W: 12, H: 3.6, Visible: false},
		{Key: "text", X: 25, Y: 2, W: 60, H: 8, Size: 12, Bold: true, Mono: true, Align: "center", Max: 18, Lines: 3, Line: true, Prefix: "Nr. ", Text: "Freitext ä", Visible: true},
		{Key: "pn", X: 25, Y: 12, W: 60, H: 8, Size: 9.5, Align: "right", Lines: 1, Visible: false},
	}
	def := labelDocDefinition(s, els)
	if problems := document.Validate(labelDocKind("part"), def); len(problems) > 0 {
		t.Fatalf("Definition nicht gültig: %v", problems[0])
	}
	_, _, _, back := labelFromDefinition(def)
	if !reflect.DeepEqual(els, back) {
		t.Fatalf("Elemente nach dem Hin und Her anders:\n%+v\n%+v", els, back)
	}
	// Ein Etikett ist kein A4-Protokoll: außerhalb der Etikettengrenzen lehnt die Prüfung ab.
	big := labelDocDefinition(labelSize{Key: "custom", W: 400, H: 40}, els)
	if len(document.Validate(labelDocKind("part"), big)) == 0 {
		t.Error("zu breites Etikett wird nicht abgelehnt")
	}
}
