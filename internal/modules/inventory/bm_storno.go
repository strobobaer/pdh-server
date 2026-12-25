package inventory

import (
	"context"
	"errors"
	"sort"

	"github.com/jackc/pgx/v5"
)

// Storno von Ausgabe und Rückgabe der Betriebsmittelausgabe: die Zeile in bm_issues bleibt stehen
// und bekommt die Gegenbuchung eingetragen; sie zählt dann in keiner Menge und keiner Kostensumme
// (Sicht bm_issues_valid).

// ErrStornoBMReturned: ohne die Ausgabe wäre mehr zurückgegeben als ausgegeben.
var ErrStornoBMReturned = errors.New("Von dieser Ausgabe ist schon etwas zurückgegeben – bitte erst die Rückgabe stornieren.")

// lockBMRows nimmt für die betroffenen Ausgaben die Sperre von BMBook (Person und Teil), in fester
// Reihenfolge und nach den Teilesperren.
func lockBMRows(ctx context.Context, tx pgx.Tx, origs []*StockMovement) error {
	ids := make([]string, len(origs))
	for i, o := range origs {
		ids[i] = o.ID
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT person_id::text, part_id::text FROM bm_issues
		WHERE movement_id = ANY($1::uuid[]) AND superseded_at IS NULL`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var person, part string
		if err := rows.Scan(&person, &part); err != nil {
			return err
		}
		keys = append(keys, "bm:"+person+":"+part)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, k); err != nil {
			return err
		}
	}
	return nil
}

// markBMStorno kennzeichnet die Zeilen der stornierten Bewegungen und lehnt ab, wenn danach bei einer
// Person mehr zurückgegeben als ausgegeben wäre (je Ausgabestelle, Teil und Verwendungsort).
func markBMStorno(ctx context.Context, tx pgx.Tx, moves []*StockMovement) error {
	type group struct{ person, part, point, kst, infra string }
	var issued []group
	ids := make([]string, len(moves))
	for i, m := range moves {
		ids[i] = m.CancelsID
	}
	if has, err := bmHasLoss(ctx, tx, ids); err != nil {
		return err
	} else if has {
		return ErrBMHasLoss
	}
	for _, m := range moves {
		var g group
		var kind string
		err := tx.QueryRow(ctx, `UPDATE bm_issues SET storno_movement_id = $2::uuid
			WHERE movement_id = $1::uuid AND superseded_at IS NULL
			RETURNING kind, person_id::text, part_id::text, storage_node_id::text,
				COALESCE(cost_center_id::text, ''), COALESCE(infrastructure_id::text, '')`, m.CancelsID, m.ID).
			Scan(&kind, &g.person, &g.part, &g.point, &g.kst, &g.infra)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // keine Betriebsmittelausgabe
		}
		if err != nil {
			return err
		}
		if kind == string(BMIssue) {
			issued = append(issued, g)
		}
	}
	for _, g := range issued {
		var short bool
		if err := tx.QueryRow(ctx, `SELECT COALESCE(SUM(CASE kind WHEN 'issue' THEN qty ELSE -qty END), 0) < 0 FROM bm_issues_valid
			WHERE person_id = $1::uuid AND part_id = $2::uuid AND storage_node_id = $3::uuid
			  AND cost_center_id IS NOT DISTINCT FROM NULLIF($4, '')::uuid AND infrastructure_id IS NOT DISTINCT FROM NULLIF($5, '')::uuid`,
			g.person, g.part, g.point, g.kst, g.infra).Scan(&short); err != nil {
			return err
		}
		if short {
			return ErrStornoBMReturned
		}
	}
	return nil
}
