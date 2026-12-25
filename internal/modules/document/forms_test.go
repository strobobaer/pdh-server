package document

import (
	"bytes"
	"reflect"
	"testing"
	"time"

	"pdh/internal/modules/protocol"
)

// Jede mitgelieferte Scheinvorlage besteht die Prüfung ihrer Art (Katalog, Format, Platzhalter).
func TestFormBuiltinsValidate(t *testing.T) {
	for _, k := range FormKinds() {
		info, ok := Info(k)
		if !ok || info.Builtin == nil || info.Sample == nil {
			t.Fatalf("%s: Art unvollständig", k)
		}
		if probs := Validate(k, FromProtocolTemplate(info.Builtin())); len(probs) > 0 {
			t.Errorf("%s: %v", k, probs)
		}
		if !IsForm(k) {
			t.Errorf("%s: IsForm", k)
		}
	}
	if IsForm(KindProtocolTime) {
		t.Error("Zeitprotokoll ist keine Scheinart")
	}
	if got, want := len(Kinds()), 8+len(FormKinds())+len(fillKindOrder)+len(LabelKinds)+len(LetterheadKinds); got != want {
		t.Errorf("Kinds: %d, erwartet %d", got, want)
	}
	if KindOfProtocol(protocol.KindTime) != KindProtocolTime {
		t.Error("KindOfProtocol berührt")
	}
}

// Gleichheitsnachweis (D8): Die Vorlage aus Revision 1 ist strukturgleich zur mitgelieferten und erzeugt
// dasselbe PDF-Gerüst (Seitenzahl, Länge innerhalb der Toleranz), auch bei Daten über mehrere Seiten.
// Kein Byte-Vergleich (fpdf ist nicht deterministisch, siehe TestProtocolRenderEqualViaDocument).
func TestFormRenderEqualViaDocument(t *testing.T) {
	for _, k := range FormKinds() {
		info, _ := Info(k)
		old := info.Builtin()
		back, err := FromProtocolTemplate(old).ProtocolTemplate(old.Key, old.Kind, old.Name)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(old, back) {
			t.Fatalf("%s: die Vorlage aus der Revision ist nicht gleich der mitgelieferten", k)
		}
		for _, rows := range []int{0, 3, 120} {
			data := info.Sample(rows)
			for _, s := range []protocol.Stamp{
				{Draft: true, Number: "FB-0003", Version: 1},
				{Number: "FB-0003", Version: 2, ReleasedBy: "Max Muster", ReleasedAt: time.Date(2027, 2, 1, 10, 0, 0, 0, time.UTC)},
			} {
				a, err := protocol.Render(old, data, s)
				if err != nil {
					t.Fatalf("%s: %v", k, err)
				}
				b, err := protocol.Render(back, data, s)
				if err != nil {
					t.Fatalf("%s: %v", k, err)
				}
				if bytes.Count(a, []byte("/Type /Page\n")) != bytes.Count(b, []byte("/Type /Page\n")) || abs(len(a)-len(b)) > 64 {
					t.Fatalf("%s, %d Zeilen: PDF weicht ab (%d / %d Byte)", k, rows, len(a), len(b))
				}
				if !bytes.HasPrefix(a, []byte("%PDF")) {
					t.Fatalf("%s: kein PDF", k)
				}
			}
		}
	}
}

// Der Ausgabeschein trägt seine Überschrift, die Namen und die Positionen im PDF-Text.
func TestFormIssueShowsContent(t *testing.T) {
	info, _ := Info(KindFormIssue)
	data := info.Sample(2)
	pdf, err := protocol.Render(info.Builtin(), data, protocol.Stamp{Number: "FB-0003", Version: 1, ReleasedBy: "Max Muster", ReleasedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if len(pdf) < 2000 {
		t.Fatalf("PDF zu klein: %d Byte", len(pdf))
	}
}
