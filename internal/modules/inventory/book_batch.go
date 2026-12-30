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
		return fmt.Errorf("Menge ungültig (höchstens %d)", MaxQty)
	}
	return nil
}

// lockPart sperrt das Teil (erste Sperre jeder Buchung, siehe bookTx).
func lockPart(ctx context.Context, tx pgx.Tx, partID string) error {
	var x int
	err := tx.QueryRow(ctx, `SELECT 1 FROM spare_parts WHERE id = $1 FOR UPDATE`, partID).Scan(&x)
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("Ersatzteil nicht gefunden")
	}
	return err
}

// errOneSidedTransfer: Umlagerungen bucht nur Transfer (Quelle und Ziel zusammen). Bis 0.82.102
// buchte die Art „transfer“ über Book und BookBatch nur die Quelle ab.
var errOneSidedTransfer = errors.New("Umlagerungen brauchen Quell- und Ziel-Lagerort (umbuchen)")

// ErrReasonRequired: eine Korrektur braucht einen Grund (Migration 282, FE-31).
var ErrReasonRequired = errors.New("Für eine Korrektur ist ein Grund Pflicht")

// ErrInventoryViaList: die Buchungsart „Inventur“ entsteht nur beim Buchen einer Zählliste (FE-29).
var ErrInventoryViaList = errors.New("Inventurbuchungen nur über die Zählliste")

// moveOf macht aus einer Eingabe die Bewegung für bookTx.
func moveOf(in *BookMovementInput, userID string) *StockMovement {
	return &StockMovement{
		PartID: in.PartID, Type: in.Type, Qty: in.Qty, StorageNodeID: in.StorageNodeID,
		Reference: in.Reference, Notes: in.Notes, Reason: in.Reason, FaultID: in.FaultID, TicketID: in.TicketID,
		MaintenanceTaskID: in.MaintenanceTaskID, TaskID: in.TaskID, InfrastructureID: in.InfrastructureID,
		NoNegative: in.NoNegative, CreatedBy: userID, tooling: in.Tooling,
	}
}

// checkMove: Prüfungen für Book, BookInTx-Aufrufer über Book und BookBatch (ohne Inventursperre,
// die prüft die Transaktion).
func checkMove(in *BookMovementInput) error {
	if strings.TrimSpace(in.PartID) == "" || strings.TrimSpace(in.StorageNodeID) == "" {
		return fmt.Errorf("Lagerort ist Pflicht")
	}
	if err := checkQty(in.Qty); err != nil {
		return err
	}
	if in.Type == MovementReserve || in.Type == MovementUnreserve {
		return fmt.Errorf("Reservierungen werden über den Vorgang gebucht")
	}
	switch in.Type {
	case MovementTransfer:
		return errOneSidedTransfer
	case MovementIn, MovementOut:
		if in.Qty <= 0 {
			return fmt.Errorf("Menge muss größer als 0 sein")
		}
	case MovementCorrect:
		if in.Qty < 0 {
			return fmt.Errorf("Menge darf nicht negativ sein")
		}
		if strings.TrimSpace(in.Reason) == "" {
			return ErrReasonRequired
		}
	case MovementInventory, MovementCount:
		return ErrInventoryViaList
	case MovementConsume, MovementStorno:
		return fmt.Errorf("Verbrauch und Storno werden über den Vorgang bzw. die Lagerbewegungen gebucht")
	default:
		return fmt.Errorf("unbekannte Buchungsart %q", string(in.Type))
	}
	return nil
}

func checkReserve(in *ReserveInput) error {
	if _, err := kindOf(in.Kind); err != nil {
		return err
	}
	if in.PartID == "" || in.StorageNodeID == "" {
		return errors.New("Ersatzteil und Lagerort sind Pflicht")
	}
	if in.RefID == "" {
		return errors.New("Vorgang ist Pflicht")
	}
	if err := checkQty(in.Qty); err != nil {
		return err
	}
	if in.Qty <= 0 {
		return errors.New("Menge muss größer als 0 sein")
	}
	return nil
}

// stocktakeLockName: Name der gemeinsamen Sperre zwischen Buchungen und Inventurstart.
// Jede Buchung nimmt sie in ihrer Transaktion geteilt (busyTx, vor der Inventurprüfung),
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

// LockStock nimmt die Sperren einer Buchung vorab, in derselben Reihenfolge wie BookBatchWith und Transfer:
// Inventursperre geteilt, dann die Teile sortiert. Für Prüfungen in BeforeBook bzw. Claim, die den Bestand oder
// vorhandene Buchungen lesen – danach ändert sie bis zum Commit niemand mehr.
func LockStock(ctx context.Context, tx pgx.Tx, parts []string) error {
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return err
	}
	list := make([]string, len(parts))
	for i, p := range parts {
		list[i] = normID(p)
	}
	sort.Strings(list)
	for i, p := range list {
		if i > 0 && p == list[i-1] {
			continue
		}
		if err := lockPart(ctx, tx, p); err != nil {
			return err
		}
	}
	return nil
}

// AreaLockedError: der Lagerort liegt im Bereich einer offenen Inventur (er selbst oder ein
// Oberort gehört dazu) – gebucht wird erst nach dem Buchen oder Abbrechen der Inventur.
type AreaLockedError struct{ Node, Number string }

func (e *AreaLockedError) Error() string {
	return "Am Lagerort „" + e.Node + "“ läuft die Inventur " + e.Number + " – bitte erst buchen oder abbrechen."
}

// busyTx: liegt der Lagerort im Bereich einer laufenden Inventur (B9: der ganze Bereich, auch leere
// Oberorte und neue Unterorte)? Ja: *AreaLockedError. Nimmt zuerst die geteilte Inventursperre
// (siehe stocktakeLockName). Die Datenbank prüft dasselbe noch einmal (Auslöser 282).
func busyTx(ctx context.Context, tx pgx.Tx, node string) error {
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return err
	}
	e := &AreaLockedError{}
	err := tx.QueryRow(ctx, `
		SELECT s.number, COALESCE(n.name, '')
		  FROM inventory_sessions s, storage_nodes n
		 WHERE s.id = pdh_open_stocktake_for($1::uuid) AND n.id = $1::uuid`, node).Scan(&e.Number, &e.Node)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return e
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
		return nil, errors.New("keine Position")
	}
	for _, it := range items {
		normalizeItem(it)
	}
	for i, it := range items {
		var err error
		switch {
		case (it.Move == nil) == (it.Reserve == nil):
			err = errors.New("ungültige Position")
		case it.Move != nil:
			err = checkMove(it.Move)
		default:
			err = checkReserve(it.Reserve)
		}
		if err != nil {
			return nil, fmt.Errorf("Position %d: %w", i+1, err)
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
	// Reservieren geht nur am offenen Vorgang, und er bleibt es bis zum Commit (wie Reserve). Der Vorgang steht in
	// der Sperrreihenfolge vor Inventursperre und Teil (lockOpenRecord); mehrere in fester Reihenfolge.
	if i, err := lockReserveRecords(ctx, tx, items); err != nil {
		return nil, fmt.Errorf("Position %d: %w", i+1, err)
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
				return nil, fmt.Errorf("Position %d: %w", i+1, err)
			}
		}
	}
	res := make([]BatchResult, len(items))
	for _, i := range order {
		it := items[i]
		_, node := it.key()
		if err := busyTx(ctx, tx, node); err != nil {
			return nil, fmt.Errorf("Position %d: %w", i+1, err)
		}
		if it.Reserve != nil {
			id, m, err := reserveTx(ctx, tx, it.Reserve, userID)
			if err != nil {
				return nil, fmt.Errorf("Position %d: %w", i+1, err)
			}
			res[i] = BatchResult{Move: m, ReservationID: id}
			continue
		}
		in := it.Move
		m := moveOf(in, userID)
		if err := bookTx(ctx, tx, m); err != nil {
			return nil, fmt.Errorf("Position %d: %w", i+1, err)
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

// lockReserveRecords sperrt die Vorgänge aller Reservierungen (lockOpenRecord). Bei einem Fehler die Nummer der
// Position, zu der er gehört.
func lockReserveRecords(ctx context.Context, tx pgx.Tx, items []BatchItem) (int, error) {
	var order []int
	for i, it := range items {
		if it.Reserve != nil {
			order = append(order, i)
		}
	}
	key := func(i int) string { return items[i].Reserve.Kind + ":" + normID(items[i].Reserve.RefID) }
	sort.SliceStable(order, func(a, b int) bool { return key(order[a]) < key(order[b]) })
	for n, i := range order {
		if n > 0 && key(i) == key(order[n-1]) {
			continue
		}
		if err := lockOpenRecord(ctx, tx, items[i].Reserve.Kind, items[i].Reserve.RefID); err != nil {
			return i, err
		}
	}
	return 0, nil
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
		return "", nil, fmt.Errorf("nicht genug Bestand am Lagerort (frei: %s)", fmtQty(free))
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO `+k.table+` (id, `+k.refCol+`, part_id, storage_node_id, qty, created_by, reserved)
		VALUES (pdh_uuid_v7(), $1, $2, $3, $4, $5, true) RETURNING id`,
		in.RefID, in.PartID, in.StorageNodeID, in.Qty, userID).Scan(&id); err != nil {
		return "", nil, err
	}
	m := &StockMovement{PartID: in.PartID, Type: MovementReserve, Qty: in.Qty, StorageNodeID: in.StorageNodeID,
		Reference: "Reservierung " + k.label + " " + in.RefID, CreatedBy: userID, ReservationID: id}
	setRef(m, in.Kind, in.RefID)
	if err := bookTx(ctx, tx, m); err != nil {
		return "", nil, err
	}
	return id, m, nil
}
