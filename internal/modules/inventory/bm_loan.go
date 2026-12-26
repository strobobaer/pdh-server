package inventory

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
)

// Leihen (Rückgabedatum, 0.82.413, Entwurf 2026-12-25-rueckgabedatum): eine Ausgabe eines
// Rückgabeartikels hat eine Zeile in bm_loans (zur Lagerbewegung) mit dem Rückgabedatum und kostet
// bei der Ausgabe nichts. Offen ist je Ausgabe: Menge − Ausbuchungen dieser Ausgabe − Rückgaben
// (älteste Ausgabe zuerst, je Person, Teil, Ausgabestelle und Verwendungsort). Bruch oder Schwund
// ist eine Zeile „loss“ in bm_issues ohne Lagerbewegung (der Bestand ist schon abgegangen).

// MaxLoanDays: so weit darf ein Rückgabedatum höchstens in der Zukunft liegen.
const MaxLoanDays = 730

var (
	// ErrBMHasLoss: an der Ausgabe hängt eine Ausbuchung.
	ErrBMHasLoss = errors.New("Von dieser Ausgabe ist etwas als Bruch oder Schwund ausgebucht – bitte zuerst das Ausbuchen aufheben.")
	// ErrBMLoanGone: die Leihe gibt es nicht (mehr) oder es ist nichts offen.
	ErrBMLoanGone = errors.New("Von dieser Leihe ist nichts mehr offen.")
	// ErrBMDueDate: Datum liegt in der Vergangenheit oder zu weit in der Zukunft.
	ErrBMDueDate = fmt.Errorf("Das Rückgabedatum muss zwischen heute und in %d Tagen liegen.", MaxLoanDays)
)

// BMLot: eine noch offene Leihe (eine Ausgabe-Bewegung).
type BMLot struct {
	MovementID, PersonID, PartID, NodeID, CostCenterID, InfraID string
	Qty, Open, Price                                            float64
	At                                                          time.Time
	DueOn, RemindedFor, OverdueOn                               *time.Time
}

// BMLoanFilter schränkt BMOpenLoans ein; leere Felder gelten nicht. Nodes == nil: alle Stellen.
type BMLoanFilter struct {
	Nodes                  []string
	Person, Part, Movement string
}

type rowsQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// Für die Fälligkeiten an Arbeitstagen: eine Leihe ist offen, solange von der Ausgabe noch etwas fehlt.
func init() {
	duedate.SetOpenCheck(duedate.Loan, func(ctx context.Context, q duedate.Querier, id string) (bool, error) {
		lots, err := bmOpenLots(ctx, q, BMLoanFilter{Movement: id})
		return len(lots) > 0, err
	})
}

// bmLot: eine Ausgabe in der Verrechnung.
type bmLot struct {
	move      string
	qty, lost *big.Rat
	used      *big.Rat // durch Rückgaben verbraucht
	price     *big.Rat // gebuchte Kosten je Stück (Leihe: 0)
	value     *big.Rat // Preis je Stück (Bestandswert)
	loan      bool
	BMLot
}

type bmGroup struct {
	lots     []*bmLot
	returned *big.Rat
}

// rest: Menge der Ausgabe nach Ausbuchungen.
func (l *bmLot) rest() *big.Rat {
	r := new(big.Rat).Sub(l.qty, l.lost)
	if r.Sign() < 0 {
		return new(big.Rat)
	}
	return r
}

// bmGroups liest die gültigen Zeilen (cond auf den Alias x) und verrechnet die Rückgaben, je Gruppe die
// Ausgaben in zeitlicher Reihenfolge.
func bmGroups(ctx context.Context, q rowsQuerier, cond string, args ...any) (map[string]*bmGroup, error) {
	rows, err := q.Query(ctx, `SELECT x.kind, COALESCE(x.movement_id::text, ''), COALESCE(x.loss_of::text, ''), x.person_id::text, x.part_id::text,
			x.storage_node_id::text, COALESCE(x.cost_center_id::text, ''), COALESCE(x.infrastructure_id::text, ''),
			x.qty::text, x.unit_price::text, x.cost::text, x.created_at, l.movement_id IS NOT NULL, l.due_on, l.reminded_for, l.overdue_on
		FROM bm_issues x LEFT JOIN bm_loans l ON l.movement_id = x.movement_id
		WHERE x.storno_movement_id IS NULL AND x.superseded_at IS NULL AND `+cond+`
		ORDER BY x.created_at, x.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := map[string]*bmGroup{}
	lost := map[string]*big.Rat{}
	for rows.Next() {
		var kind, move, lossOf, qs, us, cs string
		l := &bmLot{lost: new(big.Rat), used: new(big.Rat)}
		if err := rows.Scan(&kind, &move, &lossOf, &l.PersonID, &l.PartID, &l.NodeID, &l.CostCenterID, &l.InfraID,
			&qs, &us, &cs, &l.At, &l.loan, &l.DueOn, &l.RemindedFor, &l.OverdueOn); err != nil {
			return nil, err
		}
		qty, ok1 := new(big.Rat).SetString(qs)
		unit, ok2 := new(big.Rat).SetString(us)
		cost, ok3 := new(big.Rat).SetString(cs)
		if !ok1 || !ok2 || !ok3 {
			return nil, errors.New("ungültige Menge oder Preis in der Ausgabe")
		}
		qty = normQtyRat(qty)
		key := strings.Join([]string{l.PersonID, l.PartID, l.NodeID, l.CostCenterID, l.InfraID}, "|")
		g := groups[key]
		if g == nil {
			g = &bmGroup{returned: new(big.Rat)}
			groups[key] = g
		}
		switch kind {
		case "issue":
			// Preis je Stück aus den gebuchten Kosten der Zeile: die volle Rücknahme schreibt genau sie gut
			l.move, l.MovementID, l.qty, l.price = move, move, qty, new(big.Rat)
			if qty.Sign() > 0 {
				l.price.Quo(cost, qty)
			}
			l.value = l.price
			if l.loan {
				l.value = unit
			}
			l.Price, _ = unit.Float64()
			l.Qty, _ = qty.Float64()
			g.lots = append(g.lots, l)
		case "loss":
			if lost[lossOf] == nil {
				lost[lossOf] = new(big.Rat)
			}
			lost[lossOf].Add(lost[lossOf], qty)
		default:
			g.returned.Add(g.returned, qty)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, g := range groups {
		left := new(big.Rat).Set(g.returned)
		for _, l := range g.lots {
			if x := lost[l.move]; x != nil {
				l.lost = x
			}
			if left.Sign() > 0 {
				l.used = ratMin(left, l.rest())
				left.Sub(left, l.used)
			}
		}
	}
	return groups, nil
}

// bmOpenLots: offene Leihen nach Filter.
func bmOpenLots(ctx context.Context, q rowsQuerier, f BMLoanFilter) ([]BMLot, error) {
	if f.Nodes != nil && len(f.Nodes) == 0 {
		return nil, nil
	}
	var args []any
	var sub, outer []string
	add := func(col string, v any, cast string) {
		args = append(args, v)
		op := "= $%d::" + cast
		if cast == "uuid[]" {
			op = "= ANY($%d::uuid[])"
		}
		sub = append(sub, "i."+col+" "+fmt.Sprintf(op, len(args)))
		outer = append(outer, "x."+col+" "+fmt.Sprintf(op, len(args)))
	}
	if f.Nodes != nil {
		add("storage_node_id", f.Nodes, "uuid[]")
	}
	if f.Person != "" {
		add("person_id", normID(f.Person), "uuid")
	}
	if f.Part != "" {
		add("part_id", normID(f.Part), "uuid")
	}
	if f.Movement != "" { // die ganze Gruppe der Bewegung (für die Verrechnung), Auswahl unten
		args = append(args, normID(f.Movement))
		sub = append(sub, fmt.Sprintf("i.movement_id = $%d::uuid", len(args)))
	}
	cond := "(x.person_id, x.part_id) IN (SELECT i.person_id, i.part_id FROM bm_issues i JOIN bm_loans bl ON bl.movement_id = i.movement_id"
	if len(sub) > 0 {
		cond += " WHERE " + strings.Join(sub, " AND ")
	}
	cond += ")"
	if len(outer) > 0 {
		cond += " AND " + strings.Join(outer, " AND ")
	}
	groups, err := bmGroups(ctx, q, cond, args...)
	if err != nil {
		return nil, err
	}
	var out []BMLot
	for _, g := range groups {
		for _, l := range g.lots {
			open := new(big.Rat).Sub(l.rest(), l.used)
			if !l.loan || open.Sign() <= 0 || (f.Movement != "" && l.move != normID(f.Movement)) {
				continue
			}
			l.Open, _ = open.Float64()
			out = append(out, l.BMLot)
		}
	}
	sort.Slice(out, func(i, j int) bool { // fällige zuerst, ohne Datum zuletzt
		a, b := out[i], out[j]
		if (a.DueOn == nil) != (b.DueOn == nil) {
			return a.DueOn != nil
		}
		if a.DueOn != nil && !a.DueOn.Equal(*b.DueOn) {
			return a.DueOn.Before(*b.DueOn)
		}
		if !a.At.Equal(b.At) {
			return a.At.Before(b.At)
		}
		return a.MovementID < b.MovementID
	})
	return out, nil
}

// BMOpenLoans: offene Leihen (Ausgabestelle, Person, Teil oder eine Bewegung).
func (s *Service) BMOpenLoans(ctx context.Context, f BMLoanFilter) ([]BMLot, error) {
	return bmOpenLots(ctx, s.repo.db, f)
}

// bmLockLoan sperrt wie Rückgabe und Storno (Teil, dann Person und Teil) und liefert die offene Leihe.
func bmLockLoan(ctx context.Context, tx pgx.Tx, movement string) (*BMLot, error) {
	if _, err := uuid.Parse(normID(movement)); err != nil {
		return nil, ErrBMLoanGone
	}
	var person, part string
	err := tx.QueryRow(ctx, `SELECT x.person_id::text, x.part_id::text FROM bm_issues_valid x JOIN bm_loans l ON l.movement_id = x.movement_id
		WHERE x.movement_id = $1::uuid`, normID(movement)).Scan(&person, &part)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrBMLoanGone
	}
	if err != nil {
		return nil, err
	}
	if err := lockPart(ctx, tx, part); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "bm:"+person+":"+part); err != nil {
		return nil, err
	}
	lots, err := bmOpenLots(ctx, tx, BMLoanFilter{Movement: movement})
	if err != nil {
		return nil, err
	}
	if len(lots) != 1 {
		return nil, ErrBMLoanGone
	}
	return &lots[0], nil
}

// BMLoss bucht qty einer Leihe als Bruch oder Schwund aus; charge: Kosten (Menge × Preis der Ausgabe) auf
// die Person und den Verwendungsort der Ausgabe. check (freiwillig) prüft die Zuständigkeit unter der Sperre.
func (s *Service) BMLoss(ctx context.Context, movement string, qty float64, charge bool, note, actor string,
	claim func(ctx context.Context, tx pgx.Tx) error, check func(lot BMLot) error) (float64, error) {
	if err := checkQty(qty); err != nil {
		return 0, err
	}
	if qty = roundQty(qty); qty <= 0 {
		return 0, errors.New("Menge muss größer als 0 sein")
	}
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if claim != nil {
		if err := claim(ctx, tx); err != nil {
			return 0, err
		}
	}
	lot, err := bmLockLoan(ctx, tx, movement)
	if err != nil {
		return 0, err
	}
	if check != nil {
		if err := check(*lot); err != nil {
			return 0, err
		}
	}
	if qty > roundQty(lot.Open) {
		return 0, fmt.Errorf("Es sind nur noch %s offen.", fmtQty(roundQty(lot.Open)))
	}
	var cost float64
	if charge {
		cost = roundMoney(qty * lot.Price)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO bm_issues (kind, loss_of, part_id, storage_node_id, person_id, cost_center_id, infrastructure_id,
			qty, unit_price, cost, loss_charged, loss_note, created_by)
		VALUES ('loss', $1::uuid, $2, $3, $4, NULLIF($5, '')::uuid, NULLIF($6, '')::uuid, $7, $8, $9, $10, NULLIF($11, ''), $12)`,
		lot.MovementID, lot.PartID, lot.NodeID, lot.PersonID, lot.CostCenterID, lot.InfraID, qty, lot.Price, cost, charge, strings.TrimSpace(note), actor); err != nil {
		return 0, err
	}
	return cost, tx.Commit(ctx)
}

// BMLossRevoke hebt eine Ausbuchung auf: die Zeile bleibt stehen und zählt nicht mehr.
func (s *Service) BMLossRevoke(ctx context.Context, issueID, reason, actor string, check func(lot BMLot) error) error {
	if strings.TrimSpace(reason) == "" {
		return errors.New("Zum Aufheben ist ein Grund Pflicht")
	}
	if _, err := uuid.Parse(normID(issueID)); err != nil {
		return ErrBMCorrectGone
	}
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var lot BMLot
	err = tx.QueryRow(ctx, `SELECT loss_of::text, person_id::text, part_id::text, storage_node_id::text FROM bm_issues
		WHERE id = $1::uuid AND kind = 'loss' AND superseded_at IS NULL`, normID(issueID)).Scan(&lot.MovementID, &lot.PersonID, &lot.PartID, &lot.NodeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrBMCorrectGone
	}
	if err != nil {
		return err
	}
	if err := lockPart(ctx, tx, lot.PartID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "bm:"+lot.PersonID+":"+lot.PartID); err != nil {
		return err
	}
	if check != nil {
		if err := check(lot); err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE bm_issues SET superseded_at = NOW(), superseded_by = $2::uuid, superseded_reason = $3
		WHERE id = $1::uuid AND superseded_at IS NULL`, normID(issueID), actor, strings.TrimSpace(reason))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrBMCorrectGone
	}
	// die wieder offene Menge wird neu gemeldet, wenn die Leihe überfällig ist
	if _, err := tx.Exec(ctx, `UPDATE bm_loans SET overdue_on = NULL WHERE movement_id = $1::uuid`, lot.MovementID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// checkDue: Rückgabedatum zwischen heute und heute + MaxLoanDays (Kalendertage).
func checkDue(due, today time.Time) error {
	d, t := due.Format("2006-01-02"), today.Format("2006-01-02")
	if d < t || d > today.AddDate(0, 0, MaxLoanDays).Format("2006-01-02") {
		return ErrBMDueDate
	}
	return nil
}

// BMExtend setzt das Rückgabedatum einer offenen Leihe neu.
// after läuft in derselben Transaktion, nachdem das Datum geschrieben ist.
func (s *Service) BMExtend(ctx context.Context, movement string, due time.Time, actor string, today time.Time,
	after ...func(context.Context, pgx.Tx) error) error {
	if err := checkDue(due, today); err != nil {
		return err
	}
	tx, err := s.repo.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := bmLockLoan(ctx, tx, movement); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE bm_loans SET due_on = $2::date, reminded_for = NULL, overdue_on = NULL, extended_by = $3::uuid, extended_at = NOW()
		WHERE movement_id = $1::uuid`, normID(movement), due.Format("2006-01-02"), actor); err != nil {
		return err
	}
	for _, fn := range after {
		if err := fn(ctx, tx); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// bmHasLoss: hängt an einer der Bewegungen eine gültige Ausbuchung?
func bmHasLoss(ctx context.Context, tx pgx.Tx, moves []string) (bool, error) {
	var has bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bm_issues WHERE loss_of = ANY($1::uuid[]) AND superseded_at IS NULL)`, moves).Scan(&has)
	return has, err
}
