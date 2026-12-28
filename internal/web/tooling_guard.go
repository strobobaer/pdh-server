package web

import (
	"context"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
)

// Werkzeugarchiv: Rechte und Buchung gehören zusammen. Die Rechteprüfung fragt über h.db und darf deshalb nie in einer
// offenen Transaktion laufen (sonst wartet sie bei vollem Pool auf sich selbst). Stattdessen: Grundlage lesen, Rechte
// prüfen, in der Transaktion sperren und die Grundlage noch einmal lesen. Hat sich etwas geändert, wurde nichts gebucht.

// toolingBasis: wovon die Rechte einer Buchung abhängen.
type toolingBasis struct {
	places, items, nodes, infras []string
}

// read: Prüfwert über Anlage und Abteilungen der Einsatzstellen, Werkzeuge, Lagerorte und Anlagen.
func (b toolingBasis) read(ctx context.Context, q tooling.Querier) (string, error) {
	var s string
	err := q.QueryRow(ctx, `WITH p AS (SELECT id, infrastructure_id FROM tooling_places WHERE id::text = ANY($1)),
		i AS (SELECT i.id, i.department_id, i.storage_node_id, COALESCE((SELECT u.infrastructure_id FROM tooling_uses u WHERE u.item_id = i.id
			AND u.ended_at IS NULL AND u.voided_at IS NULL), i.last_infrastructure_id) AS infra FROM tooling_items i WHERE i.id::text = ANY($2)),
		x AS (SELECT 'p' || id || ' ' || infrastructure_id AS t FROM p
			UNION ALL SELECT 'i' || id || ' ' || COALESCE(department_id::text, '-') || ' ' || COALESCE(storage_node_id::text, '-') || ' ' || COALESCE(infra::text, '-') FROM i
			UNION ALL SELECT 'd' || item_id || ' ' || COALESCE(department_id::text, '-') FROM tooling_department WHERE item_id IN (SELECT id FROM i)
			UNION ALL SELECT 's' || storage_node_id || ' ' || COALESCE(department_id::text, '-') FROM storage_department WHERE storage_node_id::text = ANY($3)
			UNION ALL SELECT 'f' || infrastructure_id || ' ' || COALESCE(department_id::text, '-') FROM infrastructure_department
				WHERE infrastructure_id::text = ANY($4) OR infrastructure_id IN (SELECT infrastructure_id FROM p) OR infrastructure_id IN (SELECT infra FROM i))
		SELECT COALESCE(md5(string_agg(t, '|' ORDER BY t)), '') FROM x`,
		toolingIDs(b.places), toolingIDs(b.items), toolingIDs(b.nodes), toolingIDs(b.infras)).Scan(&s)
	return s, err
}

// toolingIDs: nie nil – ANY(NULL) träfe nichts, würde aber auch nichts vergleichen.
func toolingIDs(list []string) []string { return append([]string{}, list...) }

// lock sperrt in der Reihenfolge von internal/core/tooling: Einsatzstellen, dann Werkzeuge, jeweils nach Kennung.
func (b toolingBasis) lock(ctx context.Context, tx pgx.Tx) error {
	for _, x := range []struct {
		sql string
		ids []string
	}{{`SELECT 1 FROM tooling_places WHERE id::text = ANY($1) ORDER BY id FOR UPDATE`, b.places},
		{`SELECT 1 FROM tooling_items WHERE id::text = ANY($1) ORDER BY id FOR UPDATE`, b.items}} {
		if len(x.ids) == 0 {
			continue
		}
		if _, err := tx.Exec(ctx, x.sql, x.ids); err != nil {
			return err
		}
	}
	return nil
}

// toolingBook: Rechte prüfen (allowed, ohne Transaktion) und buchen (fn, unter den Sperren von b).
func (h *Handler) toolingBook(ctx context.Context, once func(context.Context, pgx.Tx) error, b toolingBasis, allowed func() error, fn func(pgx.Tx) error) error {
	before, err := b.read(ctx, h.db)
	if err != nil {
		return err
	}
	if err := allowed(); err != nil {
		return err
	}
	return h.toolingTx(ctx, once, func(tx pgx.Tx) error {
		if err := b.lock(ctx, tx); err != nil {
			return err
		}
		if now, err := b.read(ctx, tx); err != nil {
			return err
		} else if now != before {
			return tooling.ErrStale
		}
		return fn(tx)
	})
}
