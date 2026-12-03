package inventory

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/storage"
)

// Buchungskern für mehrere Positionen (Seite „Material buchen“, 0.82.97, und Lieferschein):
// alle Positionen – Buchungen und Reservierungen – in einer Transaktion, ganz oder gar nicht.
// Die Positionen werden nach Teil und Lagerort sortiert gebucht, damit zwei gleichzeitige
// Mehrfachbuchungen die Bestandszeilen in derselben Reihenfolge sperren (sonst Verklemmung).
// Die Inventursperre wird in der Transaktion geprüft.

// ReserveInput: eine Reservierung an einem Vorgang oder einer Anlage (wie Reserve).
type ReserveInput struct {
	Kind, RefID, PartID, StorageNodeID string
	Qty                                float64
}

// BatchItem: eine Position – genau eines von Move und Reserve.
type BatchItem struct {
	Move    *BookMovementInput
	Reserve *ReserveInput
}

func (it BatchItem) key() (string, string) {
	if it.Reserve != nil {
		return it.Reserve.PartID, it.Reserve.StorageNodeID
	}
	return it.Move.PartID, it.Move.StorageNodeID
}

// normID: Kennungen klein und ohne Leerzeichen – die Sperrreihenfolge (Sortierung nach Teil
// und Lagerort) muss für dieselbe Kennung in jeder Schreibweise gleich sein.
func normID(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// normalizeItem vereinheitlicht Teil und Lagerort einer Position (über die Zeiger, also in
// der Eingabe des Aufrufers).
func normalizeItem(it BatchItem) {
	if it.Move != nil {
		it.Move.PartID, it.Move.StorageNodeID = normID(it.Move.PartID), normID(it.Move.StorageNodeID)
	}
	if it.Reserve != nil {
		it.Reserve.PartID, it.Reserve.StorageNodeID = normID(it.Reserve.PartID), normID(it.Reserve.StorageNodeID)
	}
}

// BatchResult: Ergebnis je Position in der Reihenfolge der Eingabe.
type BatchResult struct {
	Move          *StockMovement
	ReservationID string
}

// MaxQty: größte Menge einer Position (schützt vor Scannercodes im Mengenfeld und Unsinn).
const MaxQty = 1_000_000

// checkQty: endliche Zahl, nicht größer als MaxQty.
func checkQty(q float64) error {
	if math.IsNaN(q) || math.IsInf(q, 0) || math.Abs(q) > MaxQty {
		return fmt.Errorf("menge ungültig (höchstens %d)", MaxQty)
	}
	return nil
}

// lockPart sperrt das Teil (erste Sperre jeder Buchung, siehe bookTx).
func lockPart(ctx context.Context, tx pgx.Tx, partID string) error {
	var x int
	err := tx.QueryRow(ctx, `SELECT 1 FROM spare_parts WHERE id = $1 FOR UPDATE`, partID).Scan(&x)
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("ersatzteil nicht gefunden")
	}
	return err
}

// errOneSidedTransfer: Umlagerungen bucht nur Transfer (Quelle und Ziel zusammen). Bis 0.82.102
// buchte die Art „transfer“ über Book und BookBatch nur die Quelle ab.
var errOneSidedTransfer = errors.New("umlagerungen brauchen quell- und ziel-lagerort (umbuchen)")

// checkMove: Prüfungen für Book, BookInTx-Aufrufer über Book und BookBatch (ohne Inventursperre,
// die prüft die Transaktion).
func checkMove(in *BookMovementInput) error {
	if strings.TrimSpace(in.PartID) == "" || strings.TrimSpace(in.StorageNodeID) == "" {
		return fmt.Errorf("lagerort ist pflicht")
	}
	if err := checkQty(in.Qty); err != nil {
		return err
	}
	if in.Type == MovementReserve || in.Type == MovementUnreserve {
		return fmt.Errorf("reservierungen werden über den vorgang gebucht")
	}
	switch in.Type {
	case MovementTransfer:
		return errOneSidedTransfer
	case MovementIn, MovementOut:
		if in.Qty <= 0 {
			return fmt.Errorf("menge muss größer als 0 sein")
		}
	case MovementCorrect, MovementInventory:
		if in.Qty < 0 {
			return fmt.Errorf("menge darf nicht negativ sein")
		}
	default:
		return fmt.Errorf("unbekannte buchungsart %q", string(in.Type))
	}
	return nil
}

func checkReserve(in *ReserveInput) error {
	if _, err := kindOf(in.Kind); err != nil {
		return err
	}
	if in.PartID == "" || in.StorageNodeID == "" {
		return errors.New("ersatzteil und lagerort sind pflicht")
	}
	if in.RefID == "" {
		return errors.New("vorgang ist pflicht")
	}
	if err := checkQty(in.Qty); err != nil {
		return err
	}
	if in.Qty <= 0 {
		return errors.New("menge muss größer als 0 sein")
	}
	return nil
}

// stocktakeLockName: Name der gemeinsamen Sperre zwischen Buchungen und Inventurstart.
// Jede Buchung nimmt sie in ihrer Transaktion geteilt (lockedTx, vor der Inventurprüfung),
// der Inventurstart exklusiv (CreateStocktakeSession). So kann keine Inventur zwischen der
// Prüfung „Lagerort in laufender Inventur?“ und dem Commit einer Buchung beginnen: der
// Inventurstart wartet auf laufende Buchungen, eine Buchung nach dem Start sieht die Inventur.
const stocktakeLockName = storage.StocktakeLockName

// lockStocktakeShared nimmt die Inventursperre geteilt (mehrfach in derselben Transaktion
// unschädlich). Vor den Zeilensperren der Buchung nehmen, sonst kann der Inventurstart
// (exklusiv, legt Zeilen mit Verweis auf das Teil an) mit ihr verklemmen.
func lockStocktakeShared(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(hashtext($1))`, stocktakeLockName)
	return err
}

// lockedTx: liegt der Lagerort in einer laufenden Inventur? Nimmt zuerst die geteilte
// Inventursperre (siehe stocktakeLockName).
func lockedTx(ctx context.Context, tx pgx.Tx, node string) (bool, error) {
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return false, err
	}
	var locked bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM inventory_session_items isi
			JOIN inventory_sessions s ON isi.session_id = s.id
			WHERE isi.storage_node_id = $1 AND s.status = 'open'
		)`, node).Scan(&locked)
	return locked, err
}

// BookBatchOpts: Zusätze für BookBatchWith.
type BookBatchOpts struct {
	// BeforeBook läuft als Erstes in der Buchungstransaktion (vor Inventursperre und
	// Zeilensperren), z. B. um eine Einmal-Kennung einzutragen. Ein Fehler bricht die ganze
	// Buchung ab und wird unverändert zurückgegeben.
	BeforeBook func(ctx context.Context, tx pgx.Tx) error
}

// BookBatch bucht alle Positionen in einer Transaktion. Fehlertexte nennen die Position
// („position 2: …“) in der Reihenfolge der Eingabe. Das Ereignis „inventory.booked“ geht
// nach dem Commit für jede Bewegung hinaus (wie Book und Reserve).
func (s *Service) BookBatch(ctx context.Context, items []BatchItem, userID string) ([]BatchResult, error) {
	return s.BookBatchWith(ctx, items, userID, BookBatchOpts{})
}

// BookBatchWith: wie BookBatch, mit Zusätzen (BookBatchOpts).
func (s *Service) BookBatchWith(ctx context.Context, items []BatchItem, userID string, opts BookBatchOpts) ([]BatchResult, error) {
	if len(items) == 0 {
		return nil, errors.New("keine position")
	}
	for _, it := range items {
		normalizeItem(it)
	}
	for i, it := range items {
		var err error
		switch {
		case (it.Move == nil) == (it.Reserve == nil):
			err = errors.New("ungültige position")
		case it.Move != nil:
			err = checkMove(it.Move)
		default:
			err = checkReserve(it.Reserve)
		}
		if err != nil {
			return nil, fmt.Errorf("position %d: %w", i+1, err)
		}
	}
	order := make([]int, len(items))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		pa, na := items[order[a]].key()
		pb, nb := items[order[b]].key()
		if pa != pb {
			return pa < pb
		}
		return na < nb
	})
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if opts.BeforeBook != nil {
		if err := opts.BeforeBook(ctx, tx); err != nil {
			return nil, err
		}
	}
	// Inventursperre vor allen Zeilensperren (siehe lockStocktakeShared)
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return nil, err
	}
	// alle Teile vorab in fester Reihenfolge sperren (bookTx sperrt Teil vor Lagerplatz)
	locked := map[string]bool{}
	for _, i := range order {
		if p, _ := items[i].key(); !locked[p] {
			locked[p] = true
			if err := lockPart(ctx, tx, p); err != nil {
				return nil, fmt.Errorf("position %d: %w", i+1, err)
			}
		}
	}
	res := make([]BatchResult, len(items))
	for _, i := range order {
		it := items[i]
		_, node := it.key()
		locked, err := lockedTx(ctx, tx, node)
		if err != nil {
			return nil, err
		}
		if locked {
			return nil, fmt.Errorf("position %d: dieser lagerort ist aktuell durch eine laufende inventur gesperrt", i+1)
		}
		if it.Reserve != nil {
			id, m, err := reserveTx(ctx, tx, it.Reserve, userID)
			if err != nil {
				return nil, fmt.Errorf("position %d: %w", i+1, err)
			}
			res[i] = BatchResult{Move: m, ReservationID: id}
			continue
		}
		in := it.Move
		m := &StockMovement{
			PartID: in.PartID, Type: in.Type, Qty: in.Qty, StorageNodeID: in.StorageNodeID,
			Reference: in.Reference, Notes: in.Notes, FaultID: in.FaultID, TicketID: in.TicketID,
			MaintenanceTaskID: in.MaintenanceTaskID, TaskID: in.TaskID, InfrastructureID: in.InfrastructureID,
			NoNegative: in.NoNegative, CreatedBy: userID,
		}
		if err := bookTx(ctx, tx, m); err != nil {
			return nil, fmt.Errorf("position %d: %w", i+1, err)
		}
		res[i] = BatchResult{Move: m}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	for _, r := range res {
		PublishBooked(r.Move)
	}
	return res, nil
}

// reserveTx: Reservierung in der Transaktion des Aufrufers – Bestand frei prüfen, Eintrag in
// der Merkliste des Vorgangs, Bewegung „reserve“.
func reserveTx(ctx context.Context, tx pgx.Tx, in *ReserveInput, userID string) (string, *StockMovement, error) {
	k, err := kindOf(in.Kind)
	if err != nil {
		return "", nil, err
	}
	if err := lockPart(ctx, tx, in.PartID); err != nil { // Teil vor Lagerplatz (wie bookTx)
		return "", nil, err
	}
	var free float64
	err = tx.QueryRow(ctx, `SELECT qty::float8 FROM spare_part_stock WHERE part_id=$1 AND storage_node_id=$2 FOR UPDATE`,
		in.PartID, in.StorageNodeID).Scan(&free)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", nil, err
	}
	if free < in.Qty {
		return "", nil, fmt.Errorf("nicht genug bestand am lagerort (frei: %s)", fmtQty(free))
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO `+k.table+` (id, `+k.refCol+`, part_id, storage_node_id, qty, created_by, reserved)
		VALUES (pdh_uuid_v7(), $1, $2, $3, $4, $5, true) RETURNING id`,
		in.RefID, in.PartID, in.StorageNodeID, in.Qty, userID).Scan(&id); err != nil {
		return "", nil, err
	}
	m := &StockMovement{PartID: in.PartID, Type: MovementReserve, Qty: in.Qty, StorageNodeID: in.StorageNodeID,
		Reference: "Reservierung " + k.label + " " + in.RefID, CreatedBy: userID, ReservationID: id}
	switch in.Kind {
	case "fault":
		m.FaultID = in.RefID
	case "ticket":
		m.TicketID = in.RefID
	case "task":
		m.TaskID = in.RefID
	case "maintenance_task":
		m.MaintenanceTaskID = in.RefID
	case "infrastructure":
		m.InfrastructureID = in.RefID
	}
	if err := bookTx(ctx, tx, m); err != nil {
		return "", nil, err
	}
	return id, m, nil
}
