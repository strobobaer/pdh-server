package inventory

import (
	"reflect"
	"testing"
)

// TestStocktakeBookPairs: beim Buchen einer Inventur werden nur Zeilen geprüft, die eine
// Bewegung erzeugen (Teil gesetzt, gezählt, abweichend) – je Teil und Ort einmal.
func TestStocktakeBookPairs(t *testing.T) {
	p1, p2 := "p1", "p2"
	f := func(v float64) *float64 { return &v }
	items := []*StocktakeItem{
		{StorageNodeID: "n1", PartID: &p1, ExpectedQty: 3, CountedQty: f(2)}, // abweichend → prüfen
		{StorageNodeID: "n1", PartID: &p1, ExpectedQty: 3, CountedQty: f(1)}, // gleiches Paar nur einmal
		{StorageNodeID: "n2", PartID: &p2, ExpectedQty: 3, CountedQty: f(3)}, // gleich → keine Buchung
		{StorageNodeID: "n3", PartID: nil, ExpectedQty: 0, CountedQty: f(4)}, // Platzhalter ohne Teil
		{StorageNodeID: "n4", PartID: &p2, ExpectedQty: 1, CountedQty: nil},  // nicht gezählt
		{StorageNodeID: "n5", PartID: &p2, ExpectedQty: 0, CountedQty: f(5)}, // Zugang an n5
	}
	want := []PartAtNode{{PartID: "p1", NodeID: "n1"}, {PartID: "p2", NodeID: "n5"}}
	if got := StocktakeBookPairs(items); !reflect.DeepEqual(got, want) {
		t.Errorf("Paare %v, erwartet %v", got, want)
	}
}
