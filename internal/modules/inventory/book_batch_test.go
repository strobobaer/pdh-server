package inventory

import "testing"

// Kennungen werden klein und ohne Leerzeichen gebucht – sonst sperren zwei Mehrfachbuchungen mit
// unterschiedlicher Schreibweise dieselben Zeilen in anderer Reihenfolge.
func TestNormalizeItem(t *testing.T) {
	mv := &BookMovementInput{PartID: " AA0E8400-E29B-41D4-A716-446655440000 ", StorageNodeID: "BB0E8400-E29B-41D4-A716-446655440000"}
	rs := &ReserveInput{PartID: "CC0E8400-E29B-41D4-A716-446655440000\t", StorageNodeID: " dd0e8400-e29b-41d4-a716-446655440000"}
	normalizeItem(BatchItem{Move: mv})
	normalizeItem(BatchItem{Reserve: rs})
	if mv.PartID != "aa0e8400-e29b-41d4-a716-446655440000" || mv.StorageNodeID != "bb0e8400-e29b-41d4-a716-446655440000" {
		t.Errorf("Buchung: %q %q", mv.PartID, mv.StorageNodeID)
	}
	if rs.PartID != "cc0e8400-e29b-41d4-a716-446655440000" || rs.StorageNodeID != "dd0e8400-e29b-41d4-a716-446655440000" {
		t.Errorf("Reservierung: %q %q", rs.PartID, rs.StorageNodeID)
	}
}
