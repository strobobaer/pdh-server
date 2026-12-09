package inventory

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Betriebsmittelausgabe, Teil 1 (0.82.136, Entwurf 2026-12-09-betriebsmittelausgabe): Ausgabe an
// eine Person mit Kostenstelle oder Anlage, Rückgabe nur bei Rücknahme-Artikeln und nur bis zur
// offenen Menge. Je Position eine Lagerbewegung („out“ bzw. „in“) und eine Zeile in bm_issues,
// alles in einer Transaktion, ganz oder gar nicht.

// BMKind: Art einer Ausgabe-Zeile.
type BMKind string

const (
	BMIssue  BMKind = "issue"
	BMReturn BMKind = "return"
)

// BMItem: eine Position.
type BMItem struct {
	PartID, NodeID string
	Qty            float64
	// Verwendungsort einer Rückgabe (Kostenstelle und/oder Anlage der offenen Ausgabe); bei der Ausgabe
	// gilt BMTarget.
	CostCenterID, InfraID string
}

// BMTarget: für wen und worauf ausgegeben wird.
type BMTarget struct {
	PersonID, CostCenterID, InfraID string
	Notes                           string
}

// MaxBMItems: so viele Positionen nimmt eine Ausgabe höchstens an.
const MaxBMItems = 50

// ErrBMNotIssuePoint: der Lagerort ist keine Ausgabestelle.
var ErrBMNotIssuePoint = errors.New("Der Lagerort ist keine Ausgabestelle")

// BMResult: je Position die Bewegung und die Kosten.
type BMResult struct {
	Move *StockMovement
	Cost float64
}

// BMBook gibt aus oder nimmt zurück. claim (freiwillig) läuft als Erstes in der Transaktion
// (Einmal-Kennung). Ein Fehler bricht alles ab.
func (s *Service) BMBook(ctx context.Context, kind BMKind, items []BMItem, tg BMTarget, actor string, claim func(ctx context.Context, tx pgx.Tx) error) ([]BMResult, error) {
	if kind != BMIssue && kind != BMReturn {
		return nil, errors.New("unbekannte Art")
	}
	if len(items) == 0 {
		return nil, errors.New("keine Position")
	}
	if len(items) > MaxBMItems {
		return nil, fmt.Errorf("höchstens %d Positionen je Buchung", MaxBMItems)
	}
	if strings.TrimSpace(tg.PersonID) == "" {
		return nil, errors.New("Person fehlt")
	}
	if kind == BMIssue && tg.CostCenterID == "" && tg.InfraID == "" {
		return nil, errors.New("Kostenstelle oder Anlage fehlt")
	}
	items = append([]BMItem(nil), items...)
	for i := range items {
		it := &items[i]
		it.PartID, it.NodeID = normID(it.PartID), normID(it.NodeID)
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
	if err := tx.QueryRow(ctx, `SELECT TRIM(first_name || ' ' || last_name) FROM users WHERE id = $1 AND active`, tg.PersonID).Scan(&personName); err != nil {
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
	res := make([]BMResult, len(items))
	for _, i := range order {
		it := items[i]
		var returnCost float64
		var isPoint, active, returnable bool
		var price float64
		var partNo string
		err := tx.QueryRow(ctx, `SELECT n.issue_point AND n.active, sp.active, sp.returnable, sp.price::float8, sp.part_number
			FROM storage_nodes n, spare_parts sp WHERE n.id = $1 AND sp.id = $2`, it.NodeID, it.PartID).Scan(&isPoint, &active, &returnable, &price, &partNo)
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
		if !active {
			return nil, fail(errors.New("Das Teil ist nicht mehr aktiv"))
		}
		if busy, err := lockedTx(ctx, tx, it.NodeID); err != nil {
			return nil, err
		} else if busy {
			return nil, fail(errors.New("dieser Lagerort ist aktuell durch eine laufende Inventur gesperrt"))
		}
		m := &StockMovement{PartID: it.PartID, Qty: it.Qty, StorageNodeID: it.NodeID, CreatedBy: actor, Notes: tg.Notes, InfrastructureID: tg.InfraID}
		if kind == BMIssue {
			m.Type, m.NoNegative = MovementOut, true
			m.Reference = "Ausgabe an " + personName
		} else {
			if !returnable {
				return nil, fail(errors.New("Das Teil ist kein Rücknahme-Artikel"))
			}
			if it.CostCenterID == "" && it.InfraID == "" {
				return nil, fail(errors.New("Bitte den Verwendungsort der Ausgabe wählen (Kostenstelle oder Anlage)"))
			}
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "bm:"+tg.PersonID+":"+it.PartID); err != nil {
				return nil, err
			}
			// Offene Menge je Ausgabestelle, Person, Teil und Verwendungsort; die Rückgabe zehrt die
			// ältesten Ausgaben dieser Stelle und dieses Verwendungsorts auf und kostet deren Preis.
			c, open, err := bmReturnCost(ctx, tx, tg.PersonID, it)
			if err != nil {
				return nil, err
			}
			if it.Qty > roundQty(open) {
				return nil, fail(fmt.Errorf("%s hat nur noch %s ausgegeben (Rückgabe zu hoch)", personName, fmtQty(roundQty(math.Max(open, 0)))))
			}
			returnCost = c
			m.Type = MovementIn
			m.InfrastructureID = it.InfraID
			m.Reference = "Rückgabe von " + personName
		}
		if err := bookTx(ctx, tx, m); err != nil {
			return nil, fail(err)
		}
		cost, cc, infra, unit := roundMoney(it.Qty*price), tg.CostCenterID, tg.InfraID, price
		if kind == BMReturn {
			// Gutschrift zum Preis der zurückgenommenen Ausgaben, am Verwendungsort der Ausgabe
			cost, cc, infra = -returnCost, it.CostCenterID, it.InfraID
			unit = roundMoney(returnCost / it.Qty)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO bm_issues (movement_id, kind, part_id, storage_node_id, person_id, cost_center_id, infrastructure_id, qty, unit_price, cost, created_by)
				VALUES ($1, $2, $3, $4, $5, NULLIF($6, '')::uuid, NULLIF($7, '')::uuid, $8, $9, $10, $11)`,
			m.ID, string(kind), it.PartID, it.NodeID, tg.PersonID, cc, infra, it.Qty, unit, cost, actor); err != nil {
			return nil, err
		}
		res[i] = BMResult{Move: m, Cost: cost}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	for _, r := range res {
		PublishBooked(r.Move)
	}
	return res, nil
}

// BMStockMove: Zugang oder Abgang an einer Ausgabestelle ohne Person (Wareneingang, Bruch, Schwund).
func (s *Service) BMStockMove(ctx context.Context, in bool, items []BMItem, notes, actor string, claim func(ctx context.Context, tx pgx.Tx) error) error {
	if len(items) == 0 || len(items) > MaxBMItems {
		return errors.New("Positionen fehlen oder sind zu viele")
	}
	typ := MovementOut
	if in {
		typ = MovementIn
	}
	book := make([]BatchItem, len(items))
	for i, it := range items {
		book[i] = BatchItem{Move: &BookMovementInput{PartID: it.PartID, StorageNodeID: it.NodeID, Qty: roundQty(it.Qty), Type: typ,
			Reference: "Ausgabestelle", Notes: notes, NoNegative: !in}}
	}
	_, err := s.BookBatchWith(ctx, book, actor, BookBatchOpts{BeforeBook: func(ctx context.Context, tx pgx.Tx) error {
		if claim != nil {
			if err := claim(ctx, tx); err != nil {
				return err
			}
		}
		for i, it := range items {
			var ok bool
			if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT issue_point AND active FROM storage_nodes WHERE id = $1), false)`, normID(it.NodeID)).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("Position %d: %w", i+1, ErrBMNotIssuePoint)
			}
		}
		return nil
	}})
	return err
}

// bmReturnCost: offene Menge einer Person für ein Teil an einem Verwendungsort einer Ausgabestelle und
// die Kosten der nächsten it.Qty Stück: die ältesten Ausgaben werden zuerst zurückgenommen, jede zu ihrem Preis.
func bmReturnCost(ctx context.Context, tx pgx.Tx, person string, it BMItem) (cost, open float64, err error) {
	rows, err := tx.Query(ctx, `SELECT kind, qty::float8, unit_price::float8 FROM bm_issues
		WHERE person_id = $1 AND part_id = $2 AND storage_node_id = $5::uuid
		  AND cost_center_id IS NOT DISTINCT FROM NULLIF($3, '')::uuid AND infrastructure_id IS NOT DISTINCT FROM NULLIF($4, '')::uuid
		ORDER BY created_at, id`, person, it.PartID, it.CostCenterID, it.InfraID, it.NodeID)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	type lot struct{ qty, price float64 }
	var lots []lot
	var returned float64
	for rows.Next() {
		var k string
		var q, p float64
		if err := rows.Scan(&k, &q, &p); err != nil {
			return 0, 0, err
		}
		if k == "issue" {
			lots = append(lots, lot{q, p})
			open += q
		} else {
			returned += q
			open -= q
		}
	}
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	skip, need := returned, it.Qty
	for _, l := range lots {
		q, before := l.qty, 0.0
		if skip > 0 {
			d := math.Min(skip, q)
			skip, q, before = skip-d, q-d, d
		}
		if q <= 0 || need <= 0 {
			continue
		}
		d := math.Min(need, q)
		// kumulativ gerundet: Ausgabe minus alle Teilrückgaben ergibt genau 0
		cost += roundMoney(roundQty(before+d)*l.price) - roundMoney(before*l.price)
		need -= d
	}
	return roundMoney(cost), open, nil
}

func roundMoney(v float64) float64 { return math.Round(v*100) / 100 }
