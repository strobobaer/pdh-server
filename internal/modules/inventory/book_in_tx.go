package inventory

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// BookInTx bucht eine Bewegung in der Transaktion des Aufrufers – gleiche Prüfungen
// wie Book. Gedacht für den Abschluss eines Vorgangs: Eintrag aus der Merkliste
// nehmen, Lager buchen und Status setzen geschehen so ganz oder gar nicht (ein
// Absturz dazwischen verliert kein vorgemerktes Teil, ein paralleler Abschluss wartet
// auf die gesperrte Zeile). Das Ereignis „inventory.booked“ schickt der Aufrufer erst
// nach dem Commit mit PublishBooked.
func (s *Service) BookInTx(ctx context.Context, tx pgx.Tx, in *BookMovementInput, userID string) (*StockMovement, error) {
	return BookTx(ctx, tx, in, userID)
}

// BookTx: BookInTx ohne Service (Werkzeugarchiv, internal/core/tooling).
func BookTx(ctx context.Context, tx pgx.Tx, in *BookMovementInput, userID string) (*StockMovement, error) {
	if strings.TrimSpace(in.StorageNodeID) == "" {
		return nil, fmt.Errorf("Lagerort ist Pflicht")
	}
	in.PartID, in.StorageNodeID = normID(in.PartID), normID(in.StorageNodeID)
	// geteilte Inventursperre in der Transaktion des Aufrufers (gilt bis zu deren Ende)
	if err := busyTx(ctx, tx, in.StorageNodeID); err != nil {
		return nil, err
	}
	if err := checkMove(in); err != nil {
		return nil, err
	}
	m := moveOf(in, userID)
	if err := bookTx(ctx, tx, m); err != nil {
		return nil, err
	}
	return m, nil
}

// PublishBooked meldet mit BookInTx gebuchte Bewegungen nach dem Commit an den
// Add-in-Ereignis-Bus (wie Book).
func PublishBooked(moves ...*StockMovement) {
	if eventBus == nil {
		return
	}
	for _, m := range moves {
		if m != nil {
			eventBus.Publish("inventory.booked", bookedEvent(m))
		}
	}
}

// bookedEvent: Inhalt des Ereignisses „inventory.booked“. Die beiden Seiten einer Umbuchung
// tragen dieselbe transfer_id, sonst fehlt das Feld.
func bookedEvent(m *StockMovement) map[string]interface{} {
	ev := map[string]interface{}{
		"part_id": m.PartID, "type": string(m.Type), "qty": m.Qty,
		"qty_before": m.QtyBefore, "qty_after": m.QtyAfter,
		"storage_node_id": m.StorageNodeID, "created_by": m.CreatedBy,
	}
	if m.TransferID != "" {
		ev["transfer_id"] = m.TransferID
	}
	return ev
}
