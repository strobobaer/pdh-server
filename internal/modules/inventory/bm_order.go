package inventory

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Betriebsmittel-Bestellung (0.82.455, Entwurf 2026-12-09-betriebsmittelausgabe, Teil 3): Umbuchungsauftrag
// Bezugslager → Terminal-Lager (bm_orders, bm_order_items).
//
//	pending   wartet auf „Freigeben“ (Schalter „Freigabe nötig“), nichts reserviert
//	released  freigegeben: im Bezugslager reserviert, so viel dort frei ist (reserved_qty)
//	booked    umgebucht (Transfer), genau einmal
//	cancelled storniert, die Reservierung ist zurückgebucht
//
// Alles Buchen läuft über bookTx bzw. Transfer. Sperrreihenfolge: Bestellsperre des Ziels bzw. Auftragszeile,
// Inventursperre, Teile sortiert, Bestandszeilen.

// Status eines Auftrags.
const (
	BMOrderPending   = "pending"
	BMOrderReleased  = "released"
	BMOrderBooked    = "booked"
	BMOrderCancelled = "cancelled"
)

var (
	// ErrBMOrderState: der Auftrag ist nicht (mehr) in dem Zustand, den die Aktion braucht.
	ErrBMOrderState = errors.New("Der Auftrag wurde inzwischen bearbeitet. Bitte die Liste neu laden.")
	// ErrBMNoStore: das Ziel ist kein Terminal-Lager mit Bezugslager.
	ErrBMNoStore = errors.New("Für dieses Lager ist kein Bezugslager (Zentrallager) eingetragen.")
	// ErrBMOrderNodeRight: an einem Ort der Buchung fehlt das Recht.
	ErrBMOrderNodeRight = errors.New("Für einen der betroffenen Lagerorte fehlt das Recht zum Buchen")
)

// BMOrderShortError: beim Umbuchen reicht der Bestand im Bezugslager nicht.
type BMOrderShortError struct {
	Number  string
	Missing float64
}

func (e *BMOrderShortError) Error() string {
	return "Nicht genug Bestand im Bezugslager: von " + e.Number + " fehlen " + fmtQty(e.Missing)
}

// BMOrderLine: eine Position einer neuen Bestellung.
type BMOrderLine struct {
	PartID string
	Qty    float64
}

// BMOrderNew: eine neue Bestellung. Das Bezugslager kommt immer aus dem Terminal-Lager (bm_stores).
type BMOrderNew struct {
	Target, Origin, Note string // Origin: terminal, manual
	RequestedBy          string
	Lines                []BMOrderLine
}

// BMOrderResult: Kennung und Status des angelegten Auftrags ("" = keiner nötig).
type BMOrderResult struct {
	ID, Status string
}

// bmOrderLock: je Terminal-Lager legt nur eine Transaktion gleichzeitig einen Auftrag an.
func bmOrderLock(ctx context.Context, tx pgx.Tx, target string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('bm_order:' || $1::text))`, target)
	return err
}

// BMCreateOrder legt eine Bestellung an. Ohne „Freigabe nötig“ wird im Bezugslager sofort reserviert.
// systemUser steht als Buchender, wenn niemand bestellt.
func (s *Service) BMCreateOrder(ctx context.Context, in BMOrderNew, systemUser string, claim func(ctx context.Context, tx pgx.Tx) error) (BMOrderResult, error) {
	var res BMOrderResult
	if in.Origin != "terminal" && in.Origin != "manual" {
		return res, errors.New("unbekannte Herkunft")
	}
	if len(in.Lines) == 0 {
		return res, errors.New("keine Position")
	}
	if len(in.Lines) > MaxBMItems {
		return res, fmt.Errorf("höchstens %d Positionen je Bestellung", MaxBMItems)
	}
	in.Target = normID(in.Target)
	sum := map[string]float64{}
	for i, l := range in.Lines {
		id := normID(l.PartID)
		if id == "" {
			return res, fmt.Errorf("Position %d: Teil ist Pflicht", i+1)
		}
		if err := checkQty(l.Qty); err != nil {
			return res, fmt.Errorf("Position %d: %w", i+1, err)
		}
		if l.Qty = roundQty(l.Qty); l.Qty <= 0 {
			return res, fmt.Errorf("Position %d: Menge muss größer als 0 sein", i+1)
		}
		sum[id] = roundQty(sum[id] + l.Qty)
	}
	lines := make([]BMOrderLine, 0, len(sum))
	for p, q := range sum {
		lines = append(lines, BMOrderLine{p, q})
	}
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx)
	if claim != nil {
		if err := claim(ctx, tx); err != nil {
			return res, err
		}
	}
	if err := bmOrderLock(ctx, tx, in.Target); err != nil {
		return res, err
	}
	res, err = bmInsertOrder(ctx, tx, in.Target, in.Origin, in.Note, in.RequestedBy, systemUser, lines, false)
	if err != nil {
		return BMOrderResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return BMOrderResult{}, err
	}
	return res, nil
}

// bmInsertOrder legt Auftrag und Positionen an (Aufrufer hält bmOrderLock).
func bmInsertOrder(ctx context.Context, tx pgx.Tx, target, origin, note, requestedBy, systemUser string, lines []BMOrderLine, auto bool) (BMOrderResult, error) {
	var res BMOrderResult
	var source string
	var approval bool
	// KEY SHARE: „Terminal-Lager aufheben“ (FOR UPDATE) wartet und sieht danach den offenen Auftrag
	err := tx.QueryRow(ctx, `SELECT s.source_node_id::text, s.approval_required FROM bm_stores s
		JOIN storage_nodes src ON src.id = s.source_node_id AND src.active AND src.issue_point
		JOIN storage_nodes t ON t.id = s.storage_node_id AND t.active
		WHERE s.storage_node_id = $1::uuid FOR KEY SHARE OF s`, target).Scan(&source, &approval)
	if errors.Is(err, pgx.ErrNoRows) {
		return res, ErrBMNoStore
	}
	if err != nil {
		return res, err
	}
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return res, err
	}
	sort.Slice(lines, func(i, j int) bool { return lines[i].PartID < lines[j].PartID })
	for _, l := range lines {
		if err := lockPart(ctx, tx, l.PartID); err != nil {
			return res, err
		}
	}
	res.Status = BMOrderReleased
	if approval {
		res.Status = BMOrderPending
	}
	if err := tx.QueryRow(ctx, `INSERT INTO bm_orders (source_node_id, target_node_id, status, origin, note, requested_by)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, NULLIF($6, '')::uuid) RETURNING id::text`,
		source, target, res.Status, origin, strings.TrimSpace(note), requestedBy).Scan(&res.ID); err != nil {
		return res, err
	}
	for _, l := range lines {
		tag, err := tx.Exec(ctx, `INSERT INTO bm_order_items (order_id, part_id, qty, target_node_id, is_auto)
			SELECT $1::uuid, id, $3, $4::uuid, $5 FROM spare_parts WHERE id = $2::uuid AND active`, res.ID, l.PartID, l.Qty, target, auto)
		if err != nil {
			return res, err
		}
		if tag.RowsAffected() == 0 {
			return res, errors.New("Das Teil gibt es nicht oder es ist nicht mehr aktiv")
		}
	}
	if !approval {
		actor := requestedBy
		if actor == "" {
			actor = systemUser
		}
		if err := bmOrderReserve(ctx, tx, res.ID, source, target, actor); err != nil {
			return res, err
		}
	}
	return res, nil
}

// bmFree: freie Orte des Bezugslagers für ein Teil (größter Bestand zuerst), ohne den Zweig des Ziels und ohne
// Orte in laufender Inventur. Zweiter Wert: was fehlt.
func bmFree(ctx context.Context, q rowsQuerier, source, target, part string, need float64) ([]bmAlloc, float64, error) {
	ctx = WithBMExcluded(ctx, []string{target})
	rows, err := q.Query(ctx, BMSubtree(ctx)+` SELECT s.storage_node_id::text, s.qty::float8 FROM spare_part_stock s JOIN sub ON sub.id = s.storage_node_id
		WHERE s.part_id = $2::uuid AND s.qty > 0 AND pdh_open_stocktake_for(s.storage_node_id) IS NULL
		ORDER BY s.qty DESC, sub.d, s.storage_node_id`, source, part)
	if err != nil {
		return nil, need, err
	}
	defer rows.Close()
	var out []bmAlloc
	for rows.Next() {
		var a bmAlloc
		if err := rows.Scan(&a.Node, &a.Qty); err != nil {
			return nil, need, err
		}
		if need <= 0 {
			continue
		}
		if a.Qty > need {
			a.Qty = need
		}
		a.Qty = roundQty(a.Qty)
		need = roundQty(need - a.Qty)
		out = append(out, a)
	}
	return out, need, rows.Err()
}

type bmOrderItem struct {
	id, part      string
	qty, reserved float64
}

func bmOrderItems(ctx context.Context, q rowsQuerier, order string) ([]bmOrderItem, error) {
	rows, err := q.Query(ctx, `SELECT id::text, part_id::text, qty::float8, reserved_qty::float8 FROM bm_order_items WHERE order_id = $1::uuid ORDER BY part_id`, order)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []bmOrderItem
	for rows.Next() {
		var x bmOrderItem
		if err := rows.Scan(&x.id, &x.part, &x.qty, &x.reserved); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// bmLockOrderParts: Inventursperre, dann die Teile des Auftrags in fester Reihenfolge.
func bmLockOrderParts(ctx context.Context, tx pgx.Tx, items []bmOrderItem) error {
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return err
	}
	for _, it := range items { // nach Teil sortiert (bmOrderItems)
		if err := lockPart(ctx, tx, it.part); err != nil {
			return err
		}
	}
	return nil
}

// bmOrderReserve reserviert je Position, was im Bezugslager frei ist (Teile sind gesperrt).
func bmOrderReserve(ctx context.Context, tx pgx.Tx, order, source, target, actor string) error {
	items, err := bmOrderItems(ctx, tx, order)
	if err != nil {
		return err
	}
	for _, it := range items {
		al, _, err := bmFree(ctx, tx, source, target, it.part, roundQty(it.qty-it.reserved))
		if err != nil {
			return err
		}
		got := it.reserved
		for _, a := range al {
			if err := busyTx(ctx, tx, a.Node); err != nil {
				return err
			}
			var id string
			if err := tx.QueryRow(ctx, `INSERT INTO bm_order_reservations (item_id, node_id, qty) VALUES ($1::uuid, $2::uuid, $3) RETURNING id::text`,
				it.id, a.Node, a.Qty).Scan(&id); err != nil {
				return err
			}
			m := &StockMovement{PartID: it.part, Type: MovementReserve, Qty: a.Qty, StorageNodeID: a.Node, CreatedBy: actor,
				NoNegative: true, ReservationID: id, Reference: "Betriebsmittel-Bestellung"}
			if err := bookTx(ctx, tx, m); err != nil {
				return err
			}
			got = roundQty(got + a.Qty)
		}
		if _, err := tx.Exec(ctx, `UPDATE bm_order_items SET reserved_qty = $2 WHERE id = $1::uuid`, it.id, got); err != nil {
			return err
		}
	}
	return nil
}

// bmOrderRow sperrt die Auftragszeile und liest sie.
func bmOrderRow(ctx context.Context, tx pgx.Tx, id string) (source, target, status string, err error) {
	err = tx.QueryRow(ctx, `SELECT source_node_id::text, target_node_id::text, status FROM bm_orders WHERE id = $1::uuid FOR UPDATE`, id).Scan(&source, &target, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrBMOrderState
	}
	return
}

// BMApproveOrder gibt einen wartenden Auftrag frei und reserviert.
func (s *Service) BMApproveOrder(ctx context.Context, id, actor string) error {
	id = normID(id)
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	source, target, status, err := bmOrderRow(ctx, tx, id)
	if err != nil {
		return err
	}
	if status != BMOrderPending {
		return ErrBMOrderState
	}
	items, err := bmOrderItems(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := bmLockOrderParts(ctx, tx, items); err != nil {
		return err
	}
	if err := bmOrderReserve(ctx, tx, id, source, target, actor); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE bm_orders SET status = 'released', approved_by = $2::uuid, approved_at = NOW() WHERE id = $1::uuid`, id, actor); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type bmOrderRes struct {
	id, part, node string
	qty            float64
}

func bmOrderReservations(ctx context.Context, q rowsQuerier, order string) ([]bmOrderRes, error) {
	rows, err := q.Query(ctx, `SELECT r.id::text, i.part_id::text, r.node_id::text, r.qty::float8 FROM bm_order_reservations r
		JOIN bm_order_items i ON i.id = r.item_id WHERE i.order_id = $1::uuid ORDER BY i.part_id, r.node_id, r.id`, order)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []bmOrderRes
	for rows.Next() {
		var x bmOrderRes
		if err := rows.Scan(&x.id, &x.part, &x.node, &x.qty); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// bmOrderRelease bucht alle Reservierungen des Auftrags zurück und entfernt ihre Zeilen (Teile sind gesperrt).
func bmOrderRelease(ctx context.Context, tx pgx.Tx, order string, res []bmOrderRes, actor, reference string) error {
	for _, x := range res {
		if err := busyTx(ctx, tx, x.node); err != nil {
			return err
		}
		m := &StockMovement{PartID: x.part, Type: MovementUnreserve, Qty: x.qty, StorageNodeID: x.node, CreatedBy: actor,
			ReservationID: x.id, Reference: reference}
		if err := bookTx(ctx, tx, m); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `DELETE FROM bm_order_reservations WHERE item_id IN (SELECT id FROM bm_order_items WHERE order_id = $1::uuid)`, order)
	return err
}

// BMCancelOrder storniert einen offenen Auftrag und gibt die reservierte Menge frei.
func (s *Service) BMCancelOrder(ctx context.Context, id, actor string) error {
	id = normID(id)
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, _, status, err := bmOrderRow(ctx, tx, id)
	if err != nil {
		return err
	}
	if status != BMOrderPending && status != BMOrderReleased {
		return ErrBMOrderState
	}
	items, err := bmOrderItems(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := bmLockOrderParts(ctx, tx, items); err != nil {
		return err
	}
	res, err := bmOrderReservations(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := bmOrderRelease(ctx, tx, id, res, actor, "Bestellung storniert"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE bm_order_items SET is_open = false, reserved_qty = 0 WHERE order_id = $1::uuid`, id); err != nil {
		return err
	}
	// clock_timestamp: die Automatik vergleicht mit späteren Bewegungen am Terminal-Lager
	if _, err := tx.Exec(ctx, `UPDATE bm_orders SET status = 'cancelled', closed_by = $2::uuid, closed_at = clock_timestamp() WHERE id = $1::uuid`, id, actor); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// BMBookOrder bucht einen freigegebenen Auftrag um (Reservierung zurück, dann Transfer – eine Transaktion,
// genau einmal). Fehlt Reserviertes, wird der Rest jetzt aus dem freien Bestand genommen; reicht er nicht,
// wird nichts gebucht. may prüft jeden belasteten Ort.
func (s *Service) BMBookOrder(ctx context.Context, id, actor string, may func(node string) (bool, error)) error {
	id = normID(id)
	var source, target, status string
	err := s.repo.db.QueryRow(ctx, `SELECT source_node_id::text, target_node_id::text, status FROM bm_orders WHERE id = $1::uuid`, id).Scan(&source, &target, &status)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && status != BMOrderReleased) {
		return ErrBMOrderState
	}
	if err != nil {
		return err
	}
	items, err := bmOrderItems(ctx, s.repo.db, id)
	if err != nil {
		return err
	}
	res, err := bmOrderReservations(ctx, s.repo.db, id)
	if err != nil {
		return err
	}
	var moves []TransferItem
	for _, x := range res {
		moves = append(moves, TransferItem{PartID: x.part, FromNodeID: x.node, ToNodeID: target, Qty: x.qty})
	}
	for _, it := range items {
		missing := roundQty(it.qty - it.reserved)
		if missing <= 0 {
			continue
		}
		al, left, err := bmFree(ctx, s.repo.db, source, target, it.part, missing)
		if err != nil {
			return err
		}
		if left > 0 {
			short := &BMOrderShortError{Missing: left}
			_ = s.repo.db.QueryRow(ctx, `SELECT part_number FROM spare_parts WHERE id = $1::uuid`, it.part).Scan(&short.Number)
			return short
		}
		for _, a := range al {
			moves = append(moves, TransferItem{PartID: it.part, FromNodeID: a.Node, ToNodeID: target, Qty: a.Qty})
		}
	}
	for _, m := range moves {
		ok, err := may(m.FromNodeID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrBMOrderNodeRight
		}
	}
	_, _, err = s.Transfer(ctx, moves, actor, TransferOpts{Reference: "Betriebsmittel-Bestellung", MaxItems: len(moves),
		Claim: func(ctx context.Context, tx pgx.Tx) error {
			_, _, status, err := bmOrderRow(ctx, tx, id)
			if err != nil {
				return err
			}
			if status != BMOrderReleased {
				return ErrBMOrderState
			}
			if err := bmLockOrderParts(ctx, tx, items); err != nil {
				return err
			}
			return bmOrderRelease(ctx, tx, id, res, actor, "Bestellung wird umgebucht")
		},
		Done: func(ctx context.Context, tx pgx.Tx, transferID string) error {
			if _, err := tx.Exec(ctx, `UPDATE bm_order_items SET is_open = false, reserved_qty = 0 WHERE order_id = $1::uuid`, id); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE bm_orders SET status = 'booked', closed_by = $2::uuid, closed_at = clock_timestamp(), transfer_id = $3::uuid WHERE id = $1::uuid`,
				id, actor, transferID)
			return err
		}})
	return err
}

// BMAutoOrder prüft Mindest- und Höchstbestand eines Terminal-Lagers: Fällt Bestand (samt Unterorten) plus
// offene Aufträge unter den Mindestbestand, entsteht ein Auftrag bis zum Höchstbestand. Nie zwei offene
// Automatik-Aufträge je Artikel und Lager (Sperre je Lager, dazu der eindeutige Index aus Migration 270).
// Ein stornierter Automatik-Auftrag kommt erst wieder, wenn sich danach am Terminal-Lager etwas bewegt hat
// oder die Mengen neu gespeichert wurden. Leeres Ergebnis: nichts zu bestellen.
func (s *Service) BMAutoOrder(ctx context.Context, target, systemUser string) (BMOrderResult, error) {
	var res BMOrderResult
	target = normID(target)
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx)
	if err := bmOrderLock(ctx, tx, target); err != nil {
		return res, err
	}
	// eine Anweisung: Bestand und offene Aufträge aus demselben Stand (eine Umbuchung zählt nie doppelt)
	rows, err := tx.Query(ctx, BMSubtree(ctx)+`
		SELECT x.part_id::text, (x.max_qty - x.have)::float8 FROM (
		SELECT l.part_id, l.min_qty, l.max_qty,
			COALESCE((SELECT SUM(s.qty) FROM spare_part_stock s WHERE s.part_id = l.part_id AND s.storage_node_id IN (SELECT id FROM sub)), 0)
			+ COALESCE((SELECT SUM(i.qty) FROM bm_order_items i WHERE i.is_open AND i.part_id = l.part_id AND i.target_node_id = l.storage_node_id), 0) AS have
		FROM storage_part_levels l JOIN bm_stores st ON st.storage_node_id = l.storage_node_id AND st.source_node_id IS NOT NULL
		JOIN spare_parts sp ON sp.id = l.part_id AND sp.active
		WHERE l.storage_node_id = $1::uuid
		  AND NOT EXISTS (SELECT 1 FROM bm_order_items i WHERE i.is_open AND i.is_auto AND i.part_id = l.part_id AND i.target_node_id = l.storage_node_id)
		  AND NOT EXISTS (SELECT 1 FROM bm_order_items i JOIN bm_orders o ON o.id = i.order_id
		        WHERE i.is_auto AND i.part_id = l.part_id AND i.target_node_id = l.storage_node_id AND o.status = 'cancelled' AND o.closed_at >= l.updated_at
		          AND NOT EXISTS (SELECT 1 FROM stock_movements m WHERE m.part_id = l.part_id AND m.storage_node_id IN (SELECT id FROM sub) AND m.created_at > o.closed_at))
		) x WHERE x.have < x.min_qty ORDER BY x.part_id LIMIT `+fmt.Sprint(MaxBMItems), target)
	if err != nil {
		return res, err
	}
	var lines []BMOrderLine
	for rows.Next() {
		var l BMOrderLine
		if err := rows.Scan(&l.PartID, &l.Qty); err != nil {
			rows.Close()
			return res, err
		}
		lines = append(lines, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}
	if len(lines) == 0 {
		return res, nil
	}
	res, err = bmInsertOrder(ctx, tx, target, "auto", "", "", systemUser, lines, true)
	if errors.Is(err, ErrBMNoStore) {
		return BMOrderResult{}, nil
	}
	if err != nil {
		return BMOrderResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return BMOrderResult{}, err
	}
	return res, nil
}
