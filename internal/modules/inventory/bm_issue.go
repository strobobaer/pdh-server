package inventory

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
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
	// ReservationID (nur Ausgabe): die Position holt diese offene Reservierung der Person ab. Deren
	// Menge geht erst zurück ins Lager und wird dann als Ausgabe gebucht (Menge der Position ≤ oder > reserviert).
	ReservationID string
	// BookNodeID: Unterort der Ausgabestelle (Regal, Fach, Platz), an dem gebucht wird; leer = automatisch
	// (Ausgabe: Ort mit dem meisten Bestand, Rückgabe: Ort der letzten Ausgabe, sonst der Lagerort selbst).
	BookNodeID string
	// Rückgabedatum (nur Ausgabe eines Rückgabeartikels, „2006-01-02“): DueSet false = Vorgabe aus der
	// Leihdauer des Teils; DueSet mit leerem DueOn = ohne Datum.
	DueOn  string
	DueSet bool
	// DueConfirmed: das Datum wurde nach der Rückfrage „freier Tag“ bestätigt und bleibt.
	DueConfirmed bool
}

// BMTarget: für wen und worauf ausgegeben wird.
type BMTarget struct {
	PersonID, CostCenterID, InfraID string
	Notes                           string
	// Today: heutiger Tag für Vorgabe und Prüfung des Rückgabedatums (leer = jetzt).
	Today time.Time
}

// MaxBMItems: so viele Positionen nimmt eine Ausgabe höchstens an.
const MaxBMItems = 50

// ErrBMNotIssuePoint: der Lagerort ist keine Ausgabestelle.
var ErrBMNotIssuePoint = errors.New("Der Lagerort ist keine Ausgabestelle")

// BMResult: je Position die Bewegung und die Kosten.
type BMResult struct {
	Move *StockMovement
	Cost float64
	// CostCenterID: die gebuchte Kostenstelle (bei der Ausgabe aus der Anlage gezogen, sonst die gewählte).
	CostCenterID string
	// More: weitere Bewegungen, wenn die Menge auf mehrere Orte verteilt wurde (Move ist die erste).
	More []*StockMovement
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
		return nil, ErrBMNoCostCenter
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
	today := tg.Today
	if today.IsZero() {
		today = time.Now()
	}
	for i, it := range items {
		if kind != BMIssue || !it.DueSet || it.DueOn == "" {
			continue
		}
		d, err := time.Parse("2006-01-02", it.DueOn)
		if err != nil {
			return nil, fmt.Errorf("Position %d: %w", i+1, ErrBMDueDate)
		}
		if err := checkDue(d, today); err != nil {
			return nil, fmt.Errorf("Position %d: %w", i+1, err)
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
	if kind == BMIssue {
		// Kostenstelle aus der Anlage (eigene, sonst die nächste übergeordnete); die Anlage geht vor einer
		// von Hand gewählten Kostenstelle. Hat die Anlage keine, bleibt die Handwahl (optional). Fehler nur ohne Anlage UND ohne Kostenstelle.
		if tg.InfraID != "" {
			cc, err := infraCostCenter(ctx, tx, normID(tg.InfraID))
			if err != nil {
				return nil, err
			}
			if cc != "" {
				tg.CostCenterID = cc
			}
		}
		if tg.CostCenterID == "" && normID(tg.InfraID) == "" {
			return nil, ErrBMNoCostCenter
		}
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
		var returnCost, returnValue float64
		var loanDays int
		var isPoint, isLoc, active, returnable bool
		var price float64
		var partNo string
		err := tx.QueryRow(ctx, `SELECT n.issue_point AND n.active, n.type = 'lagerort', sp.active, sp.returnable, sp.price::float8, sp.part_number, COALESCE(sp.loan_days, 0)
			FROM storage_nodes n, spare_parts sp WHERE n.id = $1 AND sp.id = $2`, it.NodeID, it.PartID).Scan(&isPoint, &isLoc, &active, &returnable, &price, &partNo, &loanDays)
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
		m := &StockMovement{PartID: it.PartID, Qty: it.Qty, CreatedBy: actor, Notes: tg.Notes, InfrastructureID: tg.InfraID}
		var pickNode string // Ort der Reservierung (bei Abholung)
		if kind == BMIssue && it.ReservationID != "" {
			// Abholung: erst die reservierte Menge zurückbuchen, dann als Ausgabe buchen (Bewegungen bleiben nachvollziehbar)
			var rq float64
			err := tx.QueryRow(ctx, `UPDATE bm_reservations SET status = 'picked', closed_by = $5::uuid, closed_at = NOW()
				WHERE id = $1::uuid AND status = 'open' AND person_id = $2::uuid AND part_id = $3::uuid AND storage_node_id = $4::uuid
				RETURNING qty::float8, COALESCE(book_node_id, storage_node_id)::text`, normID(it.ReservationID), tg.PersonID, it.PartID, it.NodeID, actor).Scan(&rq, &pickNode)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, fail(errors.New("Die Reservierung gibt es nicht mehr oder gehört einer anderen Person"))
			}
			if err != nil {
				return nil, err
			}
			if err := busyTx(ctx, tx, pickNode); err != nil {
				return nil, fail(err)
			}
			um := &StockMovement{PartID: it.PartID, Type: MovementUnreserve, Qty: rq, StorageNodeID: pickNode, CreatedBy: actor,
				ReservationID: normID(it.ReservationID), Reference: "Reservierung abgeholt von " + personName}
			if err := bookTx(ctx, tx, um); err != nil {
				return nil, fail(err)
			}
		}
		// Ort der Buchung: gewählter oder automatisch bestimmter Unterort der Ausgabestelle
		pick := bmPick{Mode: "out", Point: it.NodeID, Part: it.PartID, Requested: it.BookNodeID, Prefer: pickNode, Qty: it.Qty}
		if kind == BMReturn {
			pick.Mode, pick.Person, pick.CostCenter, pick.Infra = "in", tg.PersonID, it.CostCenterID, it.InfraID
			// die Ausgaben der Person dürfen sich bis zum Ende der Buchung nicht ändern (Orte der Rückgabe, offene Menge)
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "bm:"+tg.PersonID+":"+it.PartID); err != nil {
				return nil, err
			}
		}
		allocs, err := bmPickNodes(ctx, tx, pick)
		if err != nil {
			return nil, fail(err)
		}
		for _, a := range allocs {
			if err := busyTx(ctx, tx, a.Node); err != nil {
				return nil, fail(err)
			}
		}
		if kind == BMIssue {
			m.Type, m.NoNegative = MovementOut, true
			m.Reference = "Ausgabe an " + personName
		} else {
			if it.CostCenterID == "" && it.InfraID == "" {
				return nil, fail(errors.New("Bitte den Verwendungsort der Ausgabe wählen (Kostenstelle oder Anlage)"))
			}
			// Offene Menge je Ausgabestelle, Person, Teil und Verwendungsort; die Rückgabe zehrt die
			// ältesten Ausgaben dieser Stelle und dieses Verwendungsorts auf und kostet deren Preis.
			c, value, open, loan, err := bmReturnCost(ctx, tx, tg.PersonID, it)
			if err != nil {
				return nil, err
			}
			// offene Leihen bleiben rückgebbar, auch wenn das Teil inzwischen Hilfsmittel ist
			if !returnable && !loan {
				return nil, fail(errors.New("Das Teil ist kein Rückgabeartikel"))
			}
			if it.Qty > roundQty(open) {
				return nil, fail(fmt.Errorf("%s hat nur noch %s ausgegeben (Rückgabe zu hoch)", personName, fmtQty(roundQty(math.Max(open, 0)))))
			}
			returnCost, returnValue = c, value
			m.Type = MovementIn
			m.InfrastructureID = it.InfraID
			m.Reference = "Rückgabe von " + personName
		}
		cost, cc, infra, unit := roundMoney(it.Qty*price), tg.CostCenterID, tg.InfraID, price
		moveUnit := price
		lend := kind == BMIssue && returnable // Leihe: Kosten erst bei Bruch oder Schwund
		due := ""
		if lend {
			cost = 0
			switch {
			case it.DueSet:
				due = it.DueOn
			case loanDays > 0:
				due = today.AddDate(0, 0, loanDays).Format("2006-01-02")
			}
		}
		if kind == BMReturn {
			// Gutschrift zum Preis der zurückgenommenen Ausgaben, am Verwendungsort der Ausgabe
			cost, cc, infra = -returnCost, it.CostCenterID, it.InfraID
			unit = roundMoney(returnCost / it.Qty)
			moveUnit = roundMoney(returnValue / it.Qty) // Bestandswert: zum Preis der Ausgabe, auch ohne Gutschrift
		}
		// Der Preis steht vor dem Buchen fest (FE-22): Preis der Ausgabe bzw. der zurückgenommenen Ausgaben
		if moveUnit > 0 {
			p := moveUnit
			m.UnitPrice, m.PriceSource = &p, "issue"
		} else {
			m.PriceSource = "none"
		}
		// je Ort eine Bewegung und eine Zeile; die Kosten der Teilmengen ergeben genau die Gesamtkosten
		var doneCost float64
		for ai, a := range allocs {
			mm := *m
			mm.Qty, mm.StorageNodeID = a.Qty, a.Node
			part := cost
			if len(allocs) > 1 {
				if ai == len(allocs)-1 {
					part = roundMoney(cost - doneCost)
				} else {
					part = roundMoney(cost * a.Qty / it.Qty)
				}
			}
			doneCost += part
			if err := bookTx(ctx, tx, &mm); err != nil {
				return nil, fail(err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO bm_issues (movement_id, kind, part_id, storage_node_id, person_id, cost_center_id, infrastructure_id, qty, unit_price, cost, created_by)
				VALUES ($1, $2, $3, $4, $5, NULLIF($6, '')::uuid, NULLIF($7, '')::uuid, $8, $9, $10, $11)`,
				mm.ID, string(kind), it.PartID, it.NodeID, tg.PersonID, cc, infra, a.Qty, unit, part, actor); err != nil {
				return nil, err
			}
			if lend {
				if _, err := tx.Exec(ctx, `INSERT INTO bm_loans (movement_id, due_on) VALUES ($1, NULLIF($2, '')::date)`, mm.ID, due); err != nil {
					return nil, err
				}
				// an einen Arbeitstag (duedate); ein bestätigtes Datum bleibt
				if it.DueConfirmed && due != "" {
					day, err := time.ParseInLocation("2006-01-02", due, duedate.Location)
					if err != nil {
						return nil, err
					}
					if err := duedate.Confirm(ctx, tx, duedate.Loan, mm.ID, day, actor); err != nil {
						return nil, err
					}
				} else {
					duedate.Apply(ctx, tx, duedate.Loan, mm.ID, true)
				}
			}
			if ai == 0 {
				res[i] = BMResult{Move: &mm, Cost: cost, CostCenterID: cc}
			} else {
				res[i].More = append(res[i].More, &mm)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	for _, r := range res {
		PublishBooked(r.Move)
		for _, mm := range r.More {
			PublishBooked(mm)
		}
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
			var ok, loc bool
			if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT issue_point AND active FROM storage_nodes WHERE id = $1), false),
				COALESCE((SELECT type = 'lagerort' FROM storage_nodes WHERE id = $1), false)`, normID(it.NodeID)).Scan(&ok, &loc); err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("Position %d: %w", i+1, ErrBMNotIssuePoint)
			}
			if !loc {
				return fmt.Errorf("Position %d: %w", i+1, ErrBMNotLocation)
			}
			mode := "out"
			if in {
				mode = "in"
			}
			al, err := bmPickNodes(ctx, tx, bmPick{Mode: mode, Point: normID(it.NodeID), Part: normID(it.PartID), Requested: it.BookNodeID, Qty: roundQty(it.Qty)})
			if err != nil {
				return fmt.Errorf("Position %d: %w", i+1, err)
			}
			if len(al) > 1 {
				return fmt.Errorf("Position %d: Die Menge liegt an mehreren Orten – bitte den Ort wählen oder je Ort buchen", i+1)
			}
			book[i].Move.StorageNodeID = al[0].Node
		}
		return nil
	}})
	return err
}

// bmReturnCost: offene Menge einer Person für ein Teil an einem Verwendungsort einer Ausgabestelle und
// die Kosten (Gutschrift) sowie der Bestandswert der nächsten it.Qty Stück: die ältesten Ausgaben werden zuerst
// zurückgenommen, jede zu ihrem Preis (gebuchte Kosten durch Menge; Leihen kosteten nichts). Stornierte und
// berichtigte Zeilen zählen nicht, Ausbuchungen mindern ihre Ausgabe. loan: unter den offenen ist eine Leihe.
// Gerechnet wird exakt (big.Rat, Mengen auf Tausendstel normalisiert): die Gutschrift je Ausgabeposten ist
// round(Preis × (vorher zurück + diese)) − round(Preis × vorher zurück); alle Gutschriften zusammen
// übersteigen nie die Kosten der Ausgabe.
func bmReturnCost(ctx context.Context, tx pgx.Tx, person string, it BMItem) (cost, value, open float64, loan bool, err error) {
	groups, err := bmGroups(ctx, tx, `x.person_id = $1 AND x.part_id = $2 AND x.storage_node_id = $5::uuid
		  AND x.cost_center_id IS NOT DISTINCT FROM NULLIF($3, '')::uuid AND x.infrastructure_id IS NOT DISTINCT FROM NULLIF($4, '')::uuid`,
		person, it.PartID, it.CostCenterID, it.InfraID, it.NodeID)
	if err != nil {
		return 0, 0, 0, false, err
	}
	need := normQtyRat(new(big.Rat).SetFloat64(it.Qty))
	total, worth := new(big.Int), new(big.Int)
	openR := new(big.Rat)
	for _, g := range groups { // höchstens eine Gruppe
		over := new(big.Rat).Set(g.returned)
		for _, l := range g.lots {
			over.Sub(over, l.used)
			q := new(big.Rat).Sub(l.rest(), l.used)
			openR.Add(openR, q)
			if l.loan && q.Sign() > 0 {
				loan = true
			}
			if q.Sign() <= 0 || need.Sign() <= 0 {
				continue
			}
			d := ratMin(need, q)
			after := new(big.Rat).Add(l.used, d)
			total.Add(total, new(big.Int).Sub(ratCents(new(big.Rat).Mul(after, l.price)), ratCents(new(big.Rat).Mul(l.used, l.price))))
			worth.Add(worth, new(big.Int).Sub(ratCents(new(big.Rat).Mul(after, l.value)), ratCents(new(big.Rat).Mul(l.used, l.value))))
			need = new(big.Rat).Sub(need, d)
		}
		openR.Sub(openR, over) // mehr zurück als ausgegeben (Altbestand) mindert die offene Menge
	}
	o, _ := openR.Float64()
	return float64(total.Int64()) / 100, float64(worth.Int64()) / 100, o, loan, nil
}

// normQtyRat: Menge auf Tausendstel gerundet (wie gespeichert).
func normQtyRat(q *big.Rat) *big.Rat {
	x := new(big.Rat).Mul(q, big.NewRat(1000, 1))
	n := ratFloorHalf(x)
	return new(big.Rat).SetFrac(n, big.NewInt(1000))
}

// ratCents: Betrag in ganzen Cent, kaufmännisch gerundet.
func ratCents(v *big.Rat) *big.Int { return ratFloorHalf(new(big.Rat).Mul(v, big.NewRat(100, 1))) }

// ratFloorHalf: x auf die nächste ganze Zahl runden (Hälften nach oben, für negative Werte nicht benötigt).
func ratFloorHalf(x *big.Rat) *big.Int {
	y := new(big.Rat).Add(x, big.NewRat(1, 2))
	return new(big.Int).Div(y.Num(), y.Denom())
}

func ratMin(a, b *big.Rat) *big.Rat {
	if a.Cmp(b) <= 0 {
		return new(big.Rat).Set(a)
	}
	return new(big.Rat).Set(b)
}
func roundMoney(v float64) float64 { return math.Round(v*100) / 100 }
