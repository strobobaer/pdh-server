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
	if strings.TrimSpace(in.StorageNodeID) == "" {
		return nil, fmt.Errorf("lagerort ist pflicht")
	}
	var locked bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM inventory_session_items isi
			JOIN inventory_sessions s ON isi.session_id = s.id
			WHERE isi.storage_node_id = $1 AND s.status = 'open'
		)`, in.StorageNodeID).Scan(&locked); err != nil {
		return nil, err
	}
	if locked {
		return nil, fmt.Errorf("dieser lagerort ist aktuell durch eine laufende inventur gesperrt")
	}
	if in.Type == MovementReserve || in.Type == MovementUnreserve {
		return nil, fmt.Errorf("reservierungen werden über den vorgang gebucht")
	}
	if (in.Type == MovementIn || in.Type == MovementOut) && in.Qty <= 0 {
		return nil, fmt.Errorf("menge muss größer als 0 sein")
	}
	if (in.Type == MovementCorrect || in.Type == MovementInventory) && in.Qty < 0 {
		return nil, fmt.Errorf("menge darf nicht negativ sein")
	}
	m := &StockMovement{
		PartID: in.PartID, Type: in.Type, Qty: in.Qty, StorageNodeID: in.StorageNodeID,
		Reference: in.Reference, Notes: in.Notes, FaultID: in.FaultID, TicketID: in.TicketID,
		MaintenanceTaskID: in.MaintenanceTaskID, TaskID: in.TaskID, InfrastructureID: in.InfrastructureID,
		NoNegative: in.NoNegative, CreatedBy: userID,
	}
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
		if m == nil {
			continue
		}
		eventBus.Publish("inventory.booked", map[string]interface{}{
			"part_id": m.PartID, "type": string(m.Type), "qty": m.Qty,
			"qty_before": m.QtyBefore, "qty_after": m.QtyAfter,
			"storage_node_id": m.StorageNodeID, "created_by": m.CreatedBy,
		})
	}
}
