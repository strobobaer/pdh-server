package masterdata

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Group ist ein Vorschlag möglicher Dubletten: Einträge mit gleichem Namen (ohne Rechtsform
// und Satzzeichen) bzw. gleicher USt-IdNr. Der erste Eintrag ist der empfohlene zum Behalten
// (aktiv, meiste Verweise, ältester).
type Group struct {
	Reason  string  `json:"reason"`
	Entries []Entry `json:"entries"`
}

// LogEntry ist eine Zeile des Protokolls.
type LogEntry struct {
	ID, Kind, SourceID, SourceLabel, TargetID, TargetLabel, Reason, By string
	At                                                                 time.Time
	Moved, Kept                                                        map[string]int
	Dropped                                                            int
	Filled                                                             []string
}

// MovedTotal: Summe der umgehängten Verweise.
func (l LogEntry) MovedTotal() int {
	n := 0
	for _, v := range l.Moved {
		n += v
	}
	return n
}

// KeptTotal: Summe der Verweise, die festgeschrieben beim alten Eintrag blieben.
func (l LogEntry) KeptTotal() int {
	n := 0
	for _, v := range l.Kept {
		n += v
	}
	return n
}

func readTx(ctx context.Context, pool *pgxpool.Pool, f func(tx pgx.Tx) error) error {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nur lesen
	return f(tx)
}

// Preview berechnet die Vorschau ohne etwas zu ändern.
func PreviewPool(ctx context.Context, pool *pgxpool.Pool, kind Kind, src, dst string) (*Preview, error) {
	var p *Preview
	err := readTx(ctx, pool, func(tx pgx.Tx) error {
		var e error
		p, e = PreviewTx(ctx, tx, kind, src, dst)
		return e
	})
	return p, err
}

// usesOf zählt alle Verweise je Eintrag (für die Empfehlung, welcher bleibt).
func usesOf(ctx context.Context, tx pgx.Tx, kind Kind, ids []string) (map[string]int, error) {
	out := map[string]int{}
	if len(ids) == 0 {
		return out, nil
	}
	rs, err := refs(ctx, tx, kind)
	if err != nil {
		return nil, err
	}
	var parts []string
	for _, r := range rs {
		if r.Table == kind.table() && r.Column == "merged_into_id" {
			continue
		}
		sel := "SELECT s." + ident(r.Column) + "::text AS id FROM " + ident(r.Table) + " s WHERE s." + ident(r.Column) + " = ANY($1::uuid[])"
		if r.TypeCol != "" {
			sel += " AND s." + ident(r.TypeCol) + " = '" + strings.ReplaceAll(r.TypeVal, "'", "''") + "'"
		}
		parts = append(parts, sel)
	}
	rows, err := tx.Query(ctx, `SELECT id, count(*) FROM (`+strings.Join(parts, " UNION ALL ")+`) u GROUP BY id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// Suggestions liefert Gruppen möglicher Dubletten (höchstens limit Gruppen).
func Suggestions(ctx context.Context, pool *pgxpool.Pool, kind Kind, limit int) ([]Group, error) {
	var groups []Group
	err := readTx(ctx, pool, func(tx pgx.Tx) error {
		q := `
			SELECT reason, ids FROM (
				SELECT 'Gleicher Name' AS reason, array_agg(id::text ORDER BY active DESC, created_at, id) AS ids, min(name) AS sortkey
				  FROM business_partners WHERE merged_into_id IS NULL AND pdh_master_key(name) <> ''
				 GROUP BY pdh_master_key(name) HAVING count(*) > 1
				UNION ALL
				SELECT 'Gleiche USt-IdNr.', array_agg(id::text ORDER BY active DESC, created_at, id), min(name)
				  FROM business_partners WHERE merged_into_id IS NULL AND vat_id <> ''
				 GROUP BY vat_id HAVING count(*) > 1 AND count(DISTINCT pdh_master_key(name)) > 1
			) g ORDER BY sortkey LIMIT $1`
		if kind == CostCenter {
			q = `
				SELECT 'Gleicher Name', array_agg(id::text ORDER BY active DESC, created_at, id)
				  FROM cost_centers WHERE merged_into_id IS NULL AND pdh_master_norm(name) <> ''
				 GROUP BY pdh_master_norm(name) HAVING count(*) > 1
				 ORDER BY min(name) LIMIT $1`
		}
		rows, err := tx.Query(ctx, q, limit)
		if err != nil {
			return err
		}
		var raw []struct {
			reason string
			ids    []string
		}
		for rows.Next() {
			var g struct {
				reason string
				ids    []string
			}
			if err := rows.Scan(&g.reason, &g.ids); err != nil {
				rows.Close()
				return err
			}
			raw = append(raw, g)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var all []string
		for _, g := range raw {
			all = append(all, g.ids...)
		}
		uses, err := usesOf(ctx, tx, kind, all)
		if err != nil {
			return err
		}
		for _, g := range raw {
			grp := Group{Reason: g.reason}
			for _, id := range g.ids {
				e, _, err := load(ctx, tx, kind, id, false)
				if err != nil {
					return err
				}
				e.Uses = uses[id]
				grp.Entries = append(grp.Entries, e)
			}
			// Empfehlung zum Behalten: aktiv, dann meiste Verweise (Reihenfolge sonst wie gelesen)
			best := 0
			for i, e := range grp.Entries {
				b := grp.Entries[best]
				if (e.Active && !b.Active) || (e.Active == b.Active && e.Uses > b.Uses) {
					best = i
				}
			}
			if best > 0 {
				grp.Entries[0], grp.Entries[best] = grp.Entries[best], grp.Entries[0]
			}
			groups = append(groups, grp)
		}
		return nil
	})
	return groups, err
}

// Entries listet alle nicht zusammengeführten Einträge (für die Auswahl von Hand).
func Entries(ctx context.Context, pool *pgxpool.Pool, kind Kind) ([]Entry, error) {
	q := `SELECT id::text, name || CASE WHEN partner_no <> '' THEN ' (' || partner_no || ')' ELSE '' END, active
	        FROM business_partners WHERE merged_into_id IS NULL ORDER BY lower(name), partner_no`
	if kind == CostCenter {
		q = `SELECT id::text, number || ' – ' || name, active FROM cost_centers WHERE merged_into_id IS NULL ORDER BY number`
	}
	rows, err := pool.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.ID, &e.Label, &e.Active); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Log liefert die letzten Zusammenführungen.
func Log(ctx context.Context, pool *pgxpool.Pool, limit int) ([]LogEntry, error) {
	rows, err := pool.Query(ctx, `
		SELECT id::text, kind, source_id::text, source_label, target_id::text, target_label, reason,
		       created_by_name, created_at, moved, kept, jsonb_array_length(dropped), filled
		  FROM master_data_merges ORDER BY created_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LogEntry
	for rows.Next() {
		var l LogEntry
		var moved, kept, filled []byte
		if err := rows.Scan(&l.ID, &l.Kind, &l.SourceID, &l.SourceLabel, &l.TargetID, &l.TargetLabel, &l.Reason,
			&l.By, &l.At, &moved, &kept, &l.Dropped, &filled); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(moved, &l.Moved)
		_ = json.Unmarshal(kept, &l.Kept)
		_ = json.Unmarshal(filled, &l.Filled)
		out = append(out, l)
	}
	return out, rows.Err()
}

// MergedInto: in welchen Eintrag eine Dublette zusammengeführt wurde ("" = nicht zusammengeführt),
// samt dessen Anzeigenamen.
func MergedInto(ctx context.Context, pool *pgxpool.Pool, kind Kind, id string) (string, string, error) {
	q := `SELECT COALESCE(t.id::text, ''), COALESCE(t.name, '') FROM business_partners s
	        LEFT JOIN business_partners t ON t.id = s.merged_into_id WHERE s.id = $1::uuid`
	if kind == CostCenter {
		q = `SELECT COALESCE(t.id::text, ''), COALESCE(t.number || ' – ' || t.name, '') FROM cost_centers s
		       LEFT JOIN cost_centers t ON t.id = s.merged_into_id WHERE s.id = $1::uuid`
	}
	var tid, tname string
	err := pool.QueryRow(ctx, q, id).Scan(&tid, &tname)
	if err == pgx.ErrNoRows {
		return "", "", nil
	}
	return tid, tname, err
}
