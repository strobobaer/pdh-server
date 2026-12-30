package inventory

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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

// ErrTransferAmbiguous: eine Umbuchung von vor dem Update (ohne Positionsnummer) mit mehreren
// gleichen Mengen desselben Teils – welche Gegenseite dazugehört, ist nicht zu erkennen.
var ErrTransferAmbiguous = errors.New("Diese Umbuchung enthält mehrere gleiche Mengen desselben Teils – welche Gegenbuchung dazugehört, ist nicht eindeutig. Bitte mit einer neuen Umbuchung zurückbuchen.")

// ErrAlreadyStorniert: zu der Buchung gibt es schon ein Storno.
var ErrAlreadyStorniert = errors.New("Diese Buchung wurde bereits storniert.")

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
	// Tooling: das Werkzeugarchiv nimmt seinen eigenen Schritt zurück. Alle anderen bekommen für dessen Buchungen
	// ErrToolingMove – sonst liefen Einsatz und Bestand auseinander.
	Tooling bool
}

// ErrToolingMove: die Buchung gehört zu einem Schritt des Werkzeugarchivs (tooling_stock_moves).
var ErrToolingMove = errors.New("Diese Buchung gehört zum Werkzeugarchiv. Bitte dort den Schritt zurücknehmen (Werkzeuge → Kleinteile oder Akte des Werkzeugs).")

// ErrToolingInUse: Der Bestand „im Einsatz“ folgt nur den Einsätzen (checkToolingInUse).
var ErrToolingInUse = errors.New("Diese Teile sind laut Werkzeugarchiv eingebaut. Bitte den Werkzeugwechsel buchen – im Lager lässt sich hier nur eine Abweichung zur eingebauten Menge berichtigen.")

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
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	moves, err := stornoTx(ctx, tx, u.String(), reason, userID, opts)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	PublishBooked(moves...)
	return moves, nil
}

// StornoInTx storniert wie Storno in der Transaktion des Aufrufers. Die Ereignisse schickt er nach dem Commit mit PublishBooked.
func StornoInTx(ctx context.Context, tx pgx.Tx, id, reason, userID string, opts StornoOpts) ([]*StockMovement, error) {
	if reason = strings.TrimSpace(reason); reason == "" {
		return nil, ErrStornoReason
	}
	return stornoTx(ctx, tx, normID(id), reason, userID, opts)
}

func stornoTx(ctx context.Context, tx pgx.Tx, id, reason, userID string, opts StornoOpts) ([]*StockMovement, error) {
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
	if !opts.Tooling { // vor den Sperren der Teile: Das Werkzeugarchiv sperrt erst das Teil, dann die Buchung
		var tooling bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tooling_stock_moves WHERE movement_id = $1::uuid)`, id).Scan(&tooling); err != nil {
			return nil, err
		}
		if tooling {
			return nil, ErrToolingMove
		}
	}
	if opts.Check != nil {
		if err := opts.Check(origs); err != nil {
			return nil, err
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
	if err := lockBMRows(ctx, tx, origs); err != nil {
		return nil, err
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
		m := counterMovement(o, reason, userID, opts.AllowNegative)
		m.tooling = opts.Tooling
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
	if err := markBMStorno(ctx, tx, moves); err != nil {
		return nil, err
	}
	return moves, nil
}

// counterMovement: die Gegenbuchung zur Zeile o.
func counterMovement(o *StockMovement, reason, userID string, allowNegative bool) *StockMovement {
	m := &StockMovement{
		PartID: o.PartID, Type: MovementStorno, StorageNodeID: o.StorageNodeID,
		Reference: "Storno von " + o.Reference, Reason: reason, CancelsID: o.ID, CreatedBy: userID,
		// Bezug erben (FE-37): der Vorgang sieht das Storno in seiner Materialliste
		FaultID: o.FaultID, TicketID: o.TicketID, MaintenanceTaskID: o.MaintenanceTaskID,
		TaskID: o.TaskID, InfrastructureID: o.InfrastructureID,
		NoNegative:  !allowNegative,
		stornoDelta: -(o.QtyAfter - o.QtyBefore),
		priceFixed:  true, UnitPrice: o.UnitPrice, PriceSource: "none",
	}
	if m.UnitPrice != nil {
		m.PriceSource = "origin"
	}
	return m
}

// ReverseStocktakeOpts steuert ReverseStocktake.
type ReverseStocktakeOpts struct {
	AllowNegative bool // wie StornoOpts.AllowNegative
	// Check prüft die Rechte an den Lagerorten der Inventur innerhalb der Transaktion; ein
	// Fehler bricht ab.
	Check func(nodeIDs []string) error
}

// ReverseStocktake storniert eine gebuchte Inventur als Ganzes (B8): alle ihre Abweichungen werden
// gegengebucht, die Inventur steht danach auf „storniert“ – eine Transaktion, ganz oder gar nicht.
// Nicht, solange an einem ihrer Lagerorte eine andere Inventur läuft, und nicht bei älteren
// Inventuren, deren Buchungen nicht zugeordnet sind (FE-33). Die Rechte prüft opts.Check.
func (s *Service) ReverseStocktake(ctx context.Context, sessionID, userID, reason string, opts ReverseStocktakeOpts) ([]*StockMovement, error) {
	reason, ok := stocktakeReason(reason)
	if !ok {
		return nil, stocktakeBad(fmt.Sprintf("zum Stornieren bitte einen Grund angeben (mindestens %d Zeichen)", stocktakeReasonMin))
	}
	if _, err := uuid.Parse(sessionID); err != nil {
		return nil, errStocktakeNotFound
	}
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return nil, err
	}
	var status StocktakeStatus
	var number string
	err = tx.QueryRow(ctx, `SELECT status::text, COALESCE(number, '') FROM inventory_sessions WHERE id = $1 FOR UPDATE`, sessionID).Scan(&status, &number)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, errStocktakeNotFound
	case err != nil:
		return nil, err
	case status == StocktakeReversed:
		return nil, &StocktakeError{http.StatusConflict, "die Inventur ist schon storniert"}
	case status != StocktakeBooked:
		return nil, &StocktakeError{http.StatusConflict, "nur eine gebuchte Inventur lässt sich stornieren"}
	}
	if opts.Check != nil {
		rows, err := tx.Query(ctx, `SELECT DISTINCT storage_node_id::text FROM inventory_session_items WHERE session_id = $1`, sessionID)
		if err != nil {
			return nil, err
		}
		nodes, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, err
		}
		if err := opts.Check(nodes); err != nil {
			return nil, err
		}
	}
	if err := checkReversalArea(ctx, tx, sessionID); err != nil {
		return nil, err
	}
	var unproven int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM inventory_session_items i
		WHERE i.session_id = $1 AND i.part_id IS NOT NULL AND i.counted_qty IS DISTINCT FROM i.expected_qty
		  AND NOT EXISTS (SELECT 1 FROM stock_movements m WHERE m.stocktake_id = i.session_id
		      AND m.part_id = i.part_id AND m.storage_node_id = i.storage_node_id AND m.type = 'inventory')`, sessionID).Scan(&unproven); err != nil {
		return nil, err
	}
	if unproven > 0 {
		return nil, &StocktakeError{http.StatusConflict, "diese ältere Inventur lässt sich nicht als Ganzes stornieren: ihre Buchungen sind nicht eindeutig zugeordnet – bitte über Korrekturbuchungen berichtigen"}
	}
	origs, err := stocktakeDifferences(ctx, tx, sessionID)
	if err != nil {
		return nil, err
	}
	moves := make([]*StockMovement, 0, len(origs))
	for _, o := range origs { // nach Teil sortiert: alle Teile vor dem ersten Lagerplatz
		if err := lockPart(ctx, tx, o.PartID); err != nil {
			return nil, err
		}
		m := counterMovement(o, reason, userID, opts.AllowNegative)
		m.Reference, m.StocktakeID = "Storno Inventur "+number, sessionID
		moves = append(moves, m)
	}
	if err := checkStocktakeLocked(ctx, tx, moves); err != nil {
		return nil, err
	}
	// Freigabe für den Auslöser: Inventurbuchungen storniert nur das Storno der ganzen Inventur
	if _, err := tx.Exec(ctx, `SELECT set_config('pdh.stocktake_reversal', $1, true)`, sessionID); err != nil {
		return nil, err
	}
	for _, m := range moves {
		if err := bookTx(ctx, tx, m); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE inventory_sessions SET status='reversed', reversed_by=$1, reversed_at=NOW(), reversed_reason=$3 WHERE id=$2`,
		userID, sessionID, reason); err != nil {
		return nil, err
	}
	if err := campaignSessionEnded(ctx, tx, sessionID, userID, "part_reversed", reason); err != nil {
		return nil, err
	}
	// „zuletzt gezählt“: die letzte noch gültige Inventur, sonst nie
	if _, err := tx.Exec(ctx, `UPDATE spare_part_stock s SET (last_counted_at, last_counted_session_id) = (
			SELECT x.booked_at, x.id FROM inventory_session_items i JOIN inventory_sessions x ON x.id = i.session_id
			WHERE i.part_id = s.part_id AND i.storage_node_id = s.storage_node_id AND x.status = 'booked'
			ORDER BY x.booked_at DESC LIMIT 1)
		WHERE s.last_counted_session_id = $1`, sessionID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	PublishBooked(moves...)
	return moves, nil
}

// checkReversalArea: an keinem Lagerort der Inventur läuft eine andere.
func checkReversalArea(ctx context.Context, tx pgx.Tx, sessionID string) error {
	rows, err := tx.Query(ctx, `SELECT node_id::text FROM inventory_session_nodes WHERE session_id = $1
		UNION SELECT storage_node_id::text FROM inventory_session_items WHERE session_id = $1`, sessionID)
	if err != nil {
		return err
	}
	nodes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, n := range nodes {
		err := busyTx(ctx, tx, n)
		var locked *AreaLockedError
		if errors.As(err, &locked) {
			return &StocktakeError{http.StatusConflict, locked.Error()}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// stocktakeDifferences: die noch nicht stornierten Inventurbuchungen der Inventur, gesperrt.
func stocktakeDifferences(ctx context.Context, tx pgx.Tx, sessionID string) ([]*StockMovement, error) {
	rows, err := tx.Query(ctx, `
		SELECT sm.id::text, sm.part_id::text, sm.qty_before::float8, sm.qty_after::float8, sm.storage_node_id::text,
		       COALESCE(sm.infrastructure_id::text, ''), sm.unit_price::float8
		  FROM stock_movements sm
		 WHERE sm.stocktake_id = $1 AND sm.type = 'inventory'
		   AND NOT EXISTS (SELECT 1 FROM stock_movements c WHERE c.cancels_id = sm.id)
		 ORDER BY sm.part_id, sm.storage_node_id, sm.id
		   FOR UPDATE OF sm`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*StockMovement
	for rows.Next() {
		m := &StockMovement{Type: MovementInventory}
		if err := rows.Scan(&m.ID, &m.PartID, &m.QtyBefore, &m.QtyAfter, &m.StorageNodeID, &m.InfrastructureID, &m.UnitPrice); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// loadStornoOrigs lädt die Zeile und – bei einer Umlagerung – die zweite Seite derselben
// Position, gesperrt.
func loadStornoOrigs(ctx context.Context, tx pgx.Tx, id string) ([]*StockMovement, error) {
	rows, err := tx.Query(ctx, `
		SELECT sm.id::text, sm.part_id::text, sm.type::text, sm.qty::float8, sm.qty_before::float8, sm.qty_after::float8,
		       COALESCE(sm.storage_node_id::text, ''), COALESCE(sm.reference, ''),
		       COALESCE(sm.fault_id::text, ''), COALESCE(sm.ticket_id::text, ''), COALESCE(sm.maintenance_task_id::text, ''),
		       COALESCE(sm.task_id::text, ''), COALESCE(sm.infrastructure_id::text, ''), COALESCE(sm.transfer_id::text, ''),
		       sm.unit_price::float8, COALESCE(sm.transfer_pos, 0),
		       EXISTS (SELECT 1 FROM stock_movements c WHERE c.cancels_id = sm.id)
		  FROM stock_movements sm
		  JOIN stock_movements x ON x.id = $1::uuid
		 WHERE sm.id = x.id
		    OR (sm.transfer_id = x.transfer_id AND sm.part_id = x.part_id AND sm.qty = x.qty
		        AND sm.transfer_pos IS NOT DISTINCT FROM x.transfer_pos AND sm.type::text <> x.type::text
		        AND NOT EXISTS (SELECT 1 FROM stock_movements c WHERE c.cancels_id = sm.id))
		 ORDER BY sm.id
		   FOR UPDATE OF sm`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var target *StockMovement
	var targetDone bool
	var others []*StockMovement
	for rows.Next() {
		m := &StockMovement{}
		var typ string
		var done bool
		if err := rows.Scan(&m.ID, &m.PartID, &typ, &m.Qty, &m.QtyBefore, &m.QtyAfter, &m.StorageNodeID, &m.Reference,
			&m.FaultID, &m.TicketID, &m.MaintenanceTaskID, &m.TaskID, &m.InfrastructureID, &m.TransferID, &m.UnitPrice,
			&m.TransferPos, &done); err != nil {
			return nil, err
		}
		m.Type = MovementType(typ)
		if m.ID == id {
			target, targetDone = m, done
		} else {
			others = append(others, m)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if target == nil {
		return nil, errors.New("Buchung nicht gefunden")
	}
	if len(others) == 0 {
		return []*StockMovement{target}, nil
	}
	// Alte Umbuchungen ohne Positionsnummer: mehrere mögliche Gegenseiten sind nur dann
	// gleichwertig, wenn Lagerort und Preis übereinstimmen
	if !targetDone {
		for _, o := range others[1:] {
			if o.StorageNodeID != others[0].StorageNodeID || !samePrice(o.UnitPrice, others[0].UnitPrice) {
				return nil, ErrTransferAmbiguous
			}
		}
	}
	return []*StockMovement{target, others[0]}, nil
}

func samePrice(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
