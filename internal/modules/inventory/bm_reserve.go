package inventory

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// Betriebsmittelausgabe im Kiosk-Stil (0.82.141): Reservierung und Kostenstelle aus der Anlage.
//
// Eine Reservierung bucht die Menge sofort vom Lagerort ab (Bewegung „reserve“) und merkt sie in
// bm_reservations vor (die Ansicht spare_part_reservations zählt sie mit). Damit ist der Bestand am
// Lagerort überall die freie Menge. Abholen (BMBook mit BMItem.ReservationID) gibt die Menge zurück
// („unreserve“) und bucht sie als Ausgabe, Stornieren und Verfall buchen sie zurück. Sperren wie bei
// jeder Buchung: Inventursperre geteilt, dann Teile in fester Reihenfolge, dann Lagerplatz (bookTx).

// ErrBMNoCostCenter: weder eine Anlage noch eine Kostenstelle angegeben.
var ErrBMNoCostCenter = errors.New("Bitte eine Kostenstelle oder eine Anlage wählen")

// BMReservation: eine Reservierung für die Anzeige und Prüfung.
type BMReservation struct {
	ID, PartID, NodeID, BookNodeID, PersonID, Status string
	Qty                                  float64
	PickupOn                             time.Time
	CreatedBy                            string
}

// querier: Verbindung oder Transaktion.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// infraCostCenter: Kostenstelle der Anlage, sonst die der nächsten übergeordneten Anlage mit Kostenstelle
// (höchstens 50 Ebenen). "" = keine.
func infraCostCenter(ctx context.Context, q querier, infraID string) (string, error) {
	var cc string
	err := q.QueryRow(ctx, `WITH RECURSIVE up AS (
			SELECT id, parent_id, cost_center_id, 0 AS d FROM infrastructure WHERE id = $1::uuid
			UNION ALL
			SELECT p.id, p.parent_id, p.cost_center_id, up.d + 1 FROM infrastructure p JOIN up ON p.id = up.parent_id
			 WHERE up.cost_center_id IS NULL AND up.d < 50)
		SELECT cost_center_id::text FROM up WHERE cost_center_id IS NOT NULL ORDER BY d LIMIT 1`, infraID).Scan(&cc)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return cc, err
}

// InfraCostCenter: Kostenstelle einer Anlage mit Vererbung nach oben ("" = keine) – derselbe Weg wie bei
// der Ausgabe (BMBook), damit Anzeige und Buchung nie auseinanderlaufen.
func (s *Service) InfraCostCenter(ctx context.Context, infraID string) (string, error) {
	infraID = normID(infraID)
	if infraID == "" {
		return "", nil
	}
	return infraCostCenter(ctx, s.repo.db, infraID)
}

// BMReserve legt je Position eine Reservierung für eine Person an und bucht die Menge ab. Ein Fehler
// bricht alles ab. Gibt die Kennungen in der Reihenfolge der Positionen zurück.
func (s *Service) BMReserve(ctx context.Context, items []BMItem, personID string, pickupOn time.Time, actor string, claim func(ctx context.Context, tx pgx.Tx) error) ([]string, error) {
	if len(items) == 0 {
		return nil, errors.New("keine Position")
	}
	if len(items) > MaxBMItems {
		return nil, fmt.Errorf("höchstens %d Positionen je Buchung", MaxBMItems)
	}
	if normID(personID) == "" {
		return nil, errors.New("Person fehlt")
	}
	items = append([]BMItem(nil), items...)
	for i := range items {
		it := &items[i]
		it.PartID, it.NodeID, it.BookNodeID = normID(it.PartID), normID(it.NodeID), normID(it.BookNodeID)
		if it.PartID == "" || it.NodeID == "" {
			return nil, fmt.Errorf("Position %d: Teil und Ausgabestelle sind Pflicht", i+1)
		}
		if err := checkQty(it.Qty); err != nil {
			return nil, fmt.Errorf("Position %d: %w", i+1, err)
		}
		if it.Qty = roundQty(it.Qty); it.Qty <= 0 {
			return nil, fmt.Errorf("Position %d: Menge muss größer als 0 sein", i+1)
		}
	}
	order := make([]int, len(items))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		x, y := items[order[a]], items[order[b]]
		if x.PartID != y.PartID {
			return x.PartID < y.PartID
		}
		return x.NodeID < y.NodeID
	})
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if claim != nil {
		if err := claim(ctx, tx); err != nil {
			return nil, err
		}
	}
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return nil, err
	}
	var personName string
	if err := tx.QueryRow(ctx, `SELECT TRIM(first_name || ' ' || last_name) FROM users WHERE id = $1 AND active`, personID).Scan(&personName); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errors.New("Person nicht gefunden")
		}
		return nil, err
	}
	locked := map[string]bool{}
	for _, i := range order {
		if p := items[i].PartID; !locked[p] {
			locked[p] = true
			if err := lockPart(ctx, tx, p); err != nil {
				return nil, fmt.Errorf("Position %d: %w", i+1, err)
			}
		}
	}
	ids := make([]string, len(items))
	moves := make([]*StockMovement, 0, len(items))
	for _, i := range order {
		it := items[i]
		var isPoint, isLoc, active bool
		var partNo string
		err := tx.QueryRow(ctx, `SELECT n.issue_point AND n.active, n.type = 'lagerort', sp.active, sp.part_number
			FROM storage_nodes n, spare_parts sp WHERE n.id = $1 AND sp.id = $2 FOR SHARE OF n`, it.NodeID, it.PartID).Scan(&isPoint, &isLoc, &active, &partNo) // geteilte Sperre: „Ausgabestelle abschalten“ wartet darauf (FOR UPDATE)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("Position %d: Teil oder Ausgabestelle nicht gefunden", i+1)
		}
		if err != nil {
			return nil, err
		}
		fail := func(e error) error { return fmt.Errorf("Position %d (%s): %w", i+1, partNo, e) }
		if !isPoint {
			return nil, fail(ErrBMNotIssuePoint)
		}
		if !isLoc {
			return nil, fail(ErrBMNotLocation)
		}
		if !active {
			return nil, fail(errors.New("Das Teil ist nicht mehr aktiv"))
		}
		allocs, err := bmPickNodes(ctx, tx, bmPick{Mode: "out", Point: it.NodeID, Part: it.PartID, Requested: it.BookNodeID, Qty: it.Qty})
		if err != nil {
			return nil, fail(err)
		}
		for _, a := range allocs { // je Ort eine Reservierung (die Menge kann auf mehrere Orte verteilt sein)
			book := a.Node
			if busy, err := lockedTx(ctx, tx, book); err != nil {
				return nil, err
			} else if busy {
				return nil, fail(errors.New("dieser Lagerort ist aktuell durch eine laufende Inventur gesperrt"))
			}
			var id string
			if err := tx.QueryRow(ctx, `INSERT INTO bm_reservations (part_id, storage_node_id, book_node_id, person_id, qty, pickup_on, created_by)
				VALUES ($1, $2, $3, $4, $5, $6::date, $7) RETURNING id::text`, it.PartID, it.NodeID, book, personID, a.Qty, pickupOn.Format("2006-01-02"), actor).Scan(&id); err != nil {
				return nil, err
			}
			m := &StockMovement{PartID: it.PartID, Type: MovementReserve, Qty: a.Qty, StorageNodeID: book, CreatedBy: actor,
				NoNegative: true, ReservationID: id, Reference: "Reservierung für " + personName}
			if err := bookTx(ctx, tx, m); err != nil {
				return nil, fail(err)
			}
			if ids[i] == "" {
				ids[i] = id
			}
			moves = append(moves, m)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	for _, m := range moves {
		PublishBooked(m)
	}
	return ids, nil
}

// GetBMReservation liest eine Reservierung (nil, wenn es sie nicht gibt).
func (s *Service) GetBMReservation(ctx context.Context, id string) (*BMReservation, error) {
	r := &BMReservation{}
	err := s.repo.db.QueryRow(ctx, `SELECT id::text, part_id::text, storage_node_id::text, COALESCE(book_node_id, storage_node_id)::text, person_id::text, status, qty::float8, pickup_on, created_by::text
		FROM bm_reservations WHERE id = $1::uuid`, normID(id)).Scan(&r.ID, &r.PartID, &r.NodeID, &r.BookNodeID, &r.PersonID, &r.Status, &r.Qty, &r.PickupOn, &r.CreatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// BMCloseReservation storniert (status „cancelled“) oder lässt verfallen („expired“) eine offene
// Reservierung und bucht die Menge zurück. Eine schon geschlossene Reservierung ändert nichts (false).
func (s *Service) BMCloseReservation(ctx context.Context, id, status, actor string) (bool, error) {
	if status != "cancelled" && status != "expired" {
		return false, errors.New("unbekannter Status")
	}
	id = normID(id)
	r, err := s.GetBMReservation(ctx, id)
	if err != nil || r == nil || r.Status != "open" {
		return false, err
	}
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if err := lockStocktakeShared(ctx, tx); err != nil {
		return false, err
	}
	if err := lockPart(ctx, tx, r.PartID); err != nil { // Teil vor Reservierungszeile (wie die Abholung)
		return false, err
	}
	var qty float64
	err = tx.QueryRow(ctx, `UPDATE bm_reservations SET status = $2, closed_by = $3::uuid, closed_at = NOW()
		WHERE id = $1::uuid AND status = 'open' RETURNING qty::float8`, id, status, actor).Scan(&qty)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if busy, err := lockedTx(ctx, tx, r.BookNodeID); err != nil {
		return false, err
	} else if busy {
		return false, errors.New("dieser Lagerort ist aktuell durch eine laufende Inventur gesperrt")
	}
	m := &StockMovement{PartID: r.PartID, Type: MovementUnreserve, Qty: qty, StorageNodeID: r.BookNodeID, CreatedBy: actor,
		ReservationID: id, Reference: map[string]string{"cancelled": "Reservierung storniert", "expired": "Reservierung verfallen"}[status]}
	if err := bookTx(ctx, tx, m); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	PublishBooked(m)
	return true, nil
}

// BMExpireReservations lässt alle offenen Reservierungen verfallen, deren Abholtag vor before liegt.
// Eine Reservierung an einem Lagerort in Inventur bleibt für den nächsten Lauf liegen. Zahl der
// verfallenen Reservierungen; der erste Fehler eines Einzelfalls wird gemeldet, der Lauf geht weiter.
func (s *Service) BMExpireReservations(ctx context.Context, before time.Time) (int, error) {
	rows, err := s.repo.db.Query(ctx, `SELECT id::text, created_by::text FROM bm_reservations
		WHERE status = 'open' AND pickup_on < $1::date ORDER BY expire_failed_at NULLS FIRST, pickup_on, id LIMIT 500`, before.Format("2006-01-02"))
	if err != nil {
		return 0, err
	}
	type row struct{ id, by string }
	var list []row
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.id, &x.by); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	var first error
	for _, x := range list {
		ok, err := s.BMCloseReservation(ctx, x.id, "expired", x.by)
		if err != nil {
			if first == nil {
				first = err
			}
			// nicht jedes Mal bei denselben hängen: der fehlgeschlagene kommt im nächsten Lauf nach den anderen
			_, _ = s.repo.db.Exec(ctx, `UPDATE bm_reservations SET expire_failed_at = NOW() WHERE id = $1::uuid AND status = 'open'`, x.id)
		}
		if ok {
			n++
		}
	}
	return n, first
}
