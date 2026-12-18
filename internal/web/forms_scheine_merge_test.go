package web

import "testing"

// Rückgabe 2×X für Kostenstelle A und 3×X für Kostenstelle B: zwei Zeilen; gleiches Ziel wird summiert.
func TestBMMergePositions(t *testing.T) {
	rows, sums := bmMergePositions([]bmPos{
		{part: "x", node: "n", cc: "A", qty: 2},
		{part: "x", node: "n", cc: "B", qty: 3},
		{part: "x", node: "n", cc: "A", qty: 1},
		{part: "x", node: "n", cc: "A", infra: "i1", qty: 4},
		{part: "y", node: "n", cc: "A", qty: 5},
	})
	if len(rows) != 4 {
		t.Fatalf("%d Zeilen statt 4", len(rows))
	}
	want := []float64{3, 3, 4, 5}
	for i, w := range want {
		if sums[i] != w {
			t.Errorf("Zeile %d: Summe %v statt %v", i+1, sums[i], w)
		}
	}
}