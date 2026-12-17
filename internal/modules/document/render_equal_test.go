package document

import (
	"bytes"
	"reflect"
	"testing"
	"time"

	"pdh/internal/modules/protocol"
)

// Gleichheitsnachweis (Entwurf 15, D1b): Die Vorlage, die aus Revision 1 eines Dokuments kommt, ist
// dieselbe wie die mitgelieferte Protokoll-Vorlage (strukturgleich) und erzeugt dieselben PDF: gleiche
// Seitenzahl und gleiche Länge in allen Ständen und bei Daten über mehrere Seiten.
//
// „Byte für Byte“ ist mit dem PDF-Zeichner nicht zu haben: fpdf ordnet Schriftobjekte und deren Namen
// bei jedem Lauf anders (Go-Map; zwei Läufe mit derselben Vorlage sind schon nicht gleich). Beweisen lässt
// sich deshalb die Gleichheit der Vorlage selbst; das gespeicherte PDF hält pdf_sha256 byteweise fest.
func TestProtocolRenderEqualViaDocument(t *testing.T) {
	for _, k := range []protocol.Kind{protocol.KindMaintenance, protocol.KindTime} {
		old := protocol.Builtin(k)
		back, err := FromProtocolTemplate(old).ProtocolTemplate(old.Key, k, old.Name)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(old, back) {
			t.Fatalf("%s: die Vorlage aus der Revision ist nicht gleich der mitgelieferten", k)
		}
		src := "checklist"
		if k == protocol.KindTime {
			src = "times"
		}
		for _, rows := range []int{0, 3, 120} {
			data := protocol.Data{Fields: map[string]string{"title": "Presse 1", "date": "01.02.2027", "infra": "Halle › Presse", "executor": "Tim Technik"},
				Tables: map[string]protocol.Table{}}
			tb := protocol.Table{Empty: "Nichts erfasst."}
			for i := 0; i < rows; i++ {
				tb.Rows = append(tb.Rows, protocol.Row{Cells: map[string]string{"nr": "1", "label": "Ölstand prüfen", "result": "erledigt", "rating": "i. O.", "date": "01.02.", "ref": "Wartung"}, Tone: "ok"})
			}
			data.Tables[src] = tb
			for _, s := range []protocol.Stamp{
				{Draft: true, Number: "WP-2027-0001", Version: 1},
				{Number: "WP-2027-0001", Version: 2, ReleasedBy: "Max Muster", ReleasedAt: time.Date(2027, 2, 1, 10, 0, 0, 0, time.UTC)},
				{Number: "WP-2027-0001", Version: 1, Partial: true, SelfReleased: true, ReleasedBy: "Max Muster", ReleasedAt: time.Date(2027, 2, 1, 10, 0, 0, 0, time.UTC)},
			} {
				a, err := protocol.Render(old, data, s)
				if err != nil {
					t.Fatal(err)
				}
				b, err := protocol.Render(back, data, s)
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Count(a, []byte("/Type /Page\n")) != bytes.Count(b, []byte("/Type /Page\n")) || abs(len(a)-len(b)) > 64 {
					t.Fatalf("%s, %d Zeilen, %+v: PDF weicht ab (%d / %d Byte)", k, rows, s, len(a), len(b))
				}
			}
		}
	}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
