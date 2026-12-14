package inventory

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Storno einer Lagerbuchung (Inventur Paket A, B8, FE-37 bis FE-39): eine Gegenbuchung der Art
// „storno“ mit Grund, die auf die stornierte Zeile verweist (cancels_id, je Zeile höchstens einmal).
// Die stornierte Zeile bleibt stehen. Das Storno erbt Vorgangs- und Anlagenbezug und den Preis der
// Ursprungszeile; am Vorgang sinkt dadurch der Verbrauch (stock_consumption). Eine Umlagerung wird
// immer auf beiden Seiten storniert.

// ErrNotStornable: die Art der Buchung lässt kein Storno zu (FE-39).
var ErrNotStornable = errors.New("Diese Buchung lässt sich nicht stornieren (Reservierungen, Verbrauch, Zählungen, Stornos und Inventuren nicht).")

// ErrAlreadyStorniert: zu der Buchung gibt es schon ein Storno.
var ErrAlreadyStorniert = errors.New("Diese Buchung wurde bereits storniert.")

// ErrStornoBM: Ausgabe und Rückgabe der Betriebsmittelausgabe führen eine eigene offene Menge und
// Kosten je Person; ein Storno der Bewegung allein ließe sie stehen.
var ErrStornoBM = errors.New("Diese Buchung gehört zur Betriebsmittelausgabe und lässt sich nicht stornieren. Bitte über Rückgabe oder Ausgabe berichtigen.")

// ErrStornoReason: ohne Grund kein Storno.
var ErrStornoReason = errors.New("Für ein Storno ist ein Grund Pflicht")

// stornable: Arten, die sich einzeln stornieren lassen.
func stornable(t MovementType) bool {
	switch t {
	case MovementIn, MovementOut, MovementTransfer, MovementCorrect:
		return true
	}
	return false
}

// StornoOpts steuert Storno.
type StornoOpts struct {
	// AllowNegative: das Storno darf den Lagerplatz ins Minus bringen (die Rückfrage hat die
	// Person schon bestätigt). Sonst kommt *NegativeStockError.
	AllowNegative bool
	// Check prüft die zu stornierenden Zeilen vor dem Buchen (Rechte je Lagerort, Sichtbarkeit),
	// innerhalb der Transaktion; ein Fehler bricht ab.
	Check func(orig []*StockMovement) error
}

// Storno storniert die Buchung id (bei einer Umlagerung beide Seiten) und liefert die neuen
// Stornobuchungen. Fehler: ErrStornoReason, ErrNotStornable, ErrAlreadyStorniert,
// *AreaLockedError (Lagerort in einer laufenden Inventur), *NegativeStockError (Bestand reicht
// nicht und AllowNegative fehlt), sonst Text aus der Datenbank.
func (s *Service) Storno(ctx context.Context, id, reason, userID string, opts StornoOpts) ([]*StockMovement, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, ErrStornoReason
	}
	u, err := uuid.Parse(normID(id))
	if err != nil {
		return nil, errors.New("Buchung nicht gefunden")
	}
	id = u.String()

	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return nil, err
	}
	origs, err := loadStornoOrigs(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	for _, o := range origs {
		if !stornable(o.Type) {
			return nil, ErrNotStornable
		}
	}
	if opts.Check != nil {
		if err := opts.Check(origs); err != nil {
			return nil, err
		}
	}
	for _, o := range origs {
		var bm bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bm_issues WHERE movement_id = $1::uuid)`, o.ID).Scan(&bm); err != nil {
			return nil, err
		}
		if bm {
			return nil, ErrStornoBM
		}
	}
	// Teile in fester Reihenfolge sperren (wie überall: erst Teil, dann Lagerplatz)
	parts := map[string]bool{}
	for _, o := range origs {
		parts[o.PartID] = true
	}
	partList := make([]string, 0, len(parts))
	for p := range parts {
		partList = append(partList, p)
	}
	sort.Strings(partList)
	for _, p := range partList {
		if err := lockPart(ctx, tx, p); err != nil {
			return nil, err
		}
	}
	moves := make([]*StockMovement, 0, len(origs))
	for _, o := range origs {
		var done bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM stock_movements WHERE cancels_id = $1::uuid)`, o.ID).Scan(&done); err != nil {
			return nil, err
		}
		if done {
			return nil, ErrAlreadyStorniert
		}
		if err := busyTx(ctx, tx, o.StorageNodeID); err != nil {
			return nil, err
		}
		m := &StockMovement{
			PartID: o.PartID, Type: MovementStorno, StorageNodeID: o.StorageNodeID,
			Reference: "Storno von " + o.Reference, Reason: reason, CancelsID: o.ID, CreatedBy: userID,
			// Bezug erben (FE-37): der Vorgang sieht das Storno in seiner Materialliste
			FaultID: o.FaultID, TicketID: o.TicketID, MaintenanceTaskID: o.MaintenanceTaskID,
			TaskID: o.TaskID, InfrastructureID: o.InfrastructureID,
			NoNegative:  !opts.AllowNegative,
			stornoDelta: -(o.QtyAfter - o.QtyBefore),
			priceFixed:  true, UnitPrice: o.UnitPrice, PriceSource: o.PriceSource,
		}
		if m.UnitPrice != nil {
			m.PriceSource = "origin"
		} else {
			m.PriceSource = "none"
		}
		if strings.TrimSpace(o.Reference) == "" {
			m.Reference = "Storno"
		}
		moves = append(moves, m)
	}
	// an jedem (Teil, Ort) zuerst die Zugänge, dann die Abgänge (so wie bei der Umlagerung)
	sort.SliceStable(moves, func(a, b int) bool {
		x, y := moves[a], moves[b]
		if x.PartID != y.PartID {
			return x.PartID < y.PartID
		}
		if x.StorageNodeID != y.StorageNodeID {
			return x.StorageNodeID < y.StorageNodeID
		}
		return x.stornoDelta > y.stornoDelta
	})
	for _, m := range moves {
		if err := bookTx(ctx, tx, m); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	PublishBooked(moves...)
	return moves, nil
}

// loadStornoOrigs lädt die Zeile und – bei einer Umlagerung – die zweite Seite, gesperrt.
func loadStornoOrigs(ctx context.Context, tx pgx.Tx, id string) ([]*StockMovement, error) {
	rows, err := tx.Query(ctx, `
		SELECT sm.id::text, sm.part_id::text, sm.type::text, sm.qty::float8, sm.qty_before::float8, sm.qty_after::float8,
		       COALESCE(sm.storage_node_id::text, ''), COALESCE(sm.reference, ''),
		       COALESCE(sm.fault_id::text, ''), COALESCE(sm.ticket_id::text, ''), COALESCE(sm.maintenance_task_id::text, ''),
		       COALESCE(sm.task_id::text, ''), COALESCE(sm.infrastructure_id::text, ''), COALESCE(sm.transfer_id::text, ''),
		       sm.unit_price::float8
		  FROM stock_movements sm
		 WHERE sm.id = $1::uuid
		    OR (sm.transfer_id = (SELECT transfer_id FROM stock_movements WHERE id = $1::uuid)
		        AND sm.part_id = (SELECT part_id FROM stock_movements WHERE id = $1::uuid)
		        AND sm.qty = (SELECT qty FROM stock_movements WHERE id = $1::uuid)
		        AND sm.type::text <> (SELECT type::text FROM stock_movements WHERE id = $1::uuid)
		        AND NOT EXISTS (SELECT 1 FROM stock_movements c WHERE c.cancels_id = sm.id))
		 ORDER BY sm.id
		   FOR UPDATE OF sm`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*StockMovement
	for rows.Next() {
		m := &StockMovement{}
		var typ string
		if err := rows.Scan(&m.ID, &m.PartID, &typ, &m.Qty, &m.QtyBefore, &m.QtyAfter, &m.StorageNodeID, &m.Reference,
			&m.FaultID, &m.TicketID, &m.MaintenanceTaskID, &m.TaskID, &m.InfrastructureID, &m.TransferID, &m.UnitPrice); err != nil {
			return nil, err
		}
		m.Type = MovementType(typ)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errors.New("Buchung nicht gefunden")
	}
	// Umlagerung: die Gegenseite desselben Teils und derselben Menge – mehrere gleiche
	// Positionen einer Umbuchung stornieren sich der Reihe nach (die erste freie Gegenseite)
	if len(out) > 2 {
		first := out[0]
		for _, m := range out {
			if m.ID == id {
				first = m
			}
		}
		for _, m := range out {
			if m.ID != id {
				return []*StockMovement{first, m}, nil
			}
		}
	}
	return out, nil
}
