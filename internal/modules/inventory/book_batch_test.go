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

// Ereignis „inventory.booked“: beide Seiten einer Umbuchung tragen transfer_id, andere Buchungen nicht.
func TestBookedEventTransferID(t *testing.T) {
	plain := bookedEvent(&StockMovement{PartID: "p", Type: MovementIn, Qty: 2, StorageNodeID: "n", CreatedBy: "u"})
	if _, has := plain["transfer_id"]; has || plain["part_id"] != "p" || plain["type"] != "in" || plain["storage_node_id"] != "n" {
		t.Errorf("Buchung ohne Umbuchung: %v", plain)
	}
	if ev := bookedEvent(&StockMovement{PartID: "p", Type: MovementTransfer, TransferID: "t1"}); ev["transfer_id"] != "t1" {
		t.Errorf("Umbuchung: %v", ev)
	}
}
