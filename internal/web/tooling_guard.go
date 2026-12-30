package web

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
)

// Werkzeugarchiv: Rechte und Buchung gehören zusammen. Die Rechteprüfung fragt über h.db und darf deshalb nie in einer
// offenen Transaktion laufen (sonst wartet sie bei vollem Pool auf sich selbst). Stattdessen: Grundlage lesen, Rechte
// prüfen, in der Transaktion sperren und die Grundlage noch einmal lesen. Hat sich etwas geändert, wurde nichts gebucht.

// toolingBasis: wovon die Rechte einer Buchung abhängen.
type toolingBasis struct {
	places, items, nodes, infras []string
	parts                        []string // Kleinteile, deren Bestand sich mitändert
	stock                        bool     // ändert das Lager: geteilte Inventursperre zuerst (parts ≠ leer genügt)
}

// read: Prüfwert über Anlage und Abteilungen der Einsatzstellen, Werkzeuge, Lagerorte und Anlagen; dazu der laufende Einsatz: Wurde ein
// Werkzeug vor den Sperren eingebaut, fehlt die Sperre seiner Einsatzstelle, und die Buchung muss neu beginnen.
func (b toolingBasis) read(ctx context.Context, q tooling.Querier) (string, error) {
	var s string
	err := q.QueryRow(ctx, `WITH p AS (SELECT id, infrastructure_id FROM tooling_places WHERE id::text = ANY($1)),
		i AS (SELECT i.id, i.department_id, i.storage_node_id, COALESCE((SELECT u.infrastructure_id FROM tooling_uses u WHERE u.item_id = i.id
			AND u.ended_at IS NULL AND u.voided_at IS NULL), i.last_infrastructure_id) AS infra FROM tooling_items i WHERE i.id::text = ANY($2)),
		x AS (SELECT 'p' || id || ' ' || infrastructure_id AS t FROM p
			UNION ALL SELECT 'i' || id || ' ' || COALESCE(department_id::text, '-') || ' ' || COALESCE(storage_node_id::text, '-') || ' ' || COALESCE(infra::text, '-') FROM i
			UNION ALL SELECT 'k' || id || ' ' || parent_id FROM tooling_items WHERE parent_id IN (SELECT id FROM i) OR (parent_id IS NOT NULL AND id IN (SELECT id FROM i))
			UNION ALL SELECT 'u' || id || ' ' || place_id FROM tooling_uses WHERE item_id IN (SELECT id FROM i) AND ended_at IS NULL AND voided_at IS NULL
			UNION ALL SELECT 'd' || item_id || ' ' || COALESCE(department_id::text, '-') FROM tooling_department WHERE item_id IN (SELECT id FROM i)
			UNION ALL SELECT 's' || storage_node_id || ' ' || COALESCE(department_id::text, '-') FROM storage_department WHERE storage_node_id::text = ANY($3)
			UNION ALL SELECT 'f' || infrastructure_id || ' ' || COALESCE(department_id::text, '-') FROM infrastructure_department
				WHERE infrastructure_id::text = ANY($4) OR infrastructure_id IN (SELECT infrastructure_id FROM p) OR infrastructure_id IN (SELECT infra FROM i)
			UNION ALL SELECT 't' || part_id || ' ' || COALESCE(department_id::text, '-') FROM spare_part_department WHERE part_id::text = ANY($5)
			UNION ALL SELECT 'o' || o.id || ' ' || x.item_id || ' ' || COALESCE(o.task_id::text, '-') FROM tooling_order_items x JOIN tooling_orders o ON o.id = x.order_id
				WHERE x.item_id IN (SELECT id FROM i) AND x.result = 'open')
		SELECT COALESCE(md5(string_agg(t, '|' ORDER BY t)), '') FROM x`,
		toolingIDs(b.places), toolingIDs(b.items), toolingIDs(b.nodes), toolingIDs(b.infras), toolingIDs(b.parts)).Scan(&s)
	return s, err
}

// toolingIDs: nie nil – ANY(NULL) träfe nichts, würde aber auch nichts vergleichen.
func toolingIDs(list []string) []string { return append([]string{}, list...) }

// lock sperrt in der Reihenfolge von internal/core/tooling: die geteilte Inventursperre (nur wenn das Lager mitbucht), Anlagen und Lagerorte samt übergeordneten (FOR SHARE: bis zum Ende
// der Buchung kein Umhängen und kein Stilllegen), dann Einsatzstellen, die Aufgaben dazu (tooling.LockTasks) und Werkzeuge, jeweils nach Kennung. Auch die Anlage der
// Einsatzstelle und Einsatzort und Lagerort der Werkzeuge gehören dazu; wechseln sie beim Warten, fällt das beim erneuten
// Lesen der Grundlage auf.
func (b toolingBasis) lock(ctx context.Context, tx pgx.Tx) error {
	if b.stock || len(b.parts) > 0 {
		if err := tooling.LockStockFirst(ctx, tx); err != nil {
			return err
		}
	}
	const up = `WITH RECURSIVE up AS (SELECT x.id, x.parent_id FROM %[1]s x WHERE x.id::text = ANY($1) OR %[2]s
		UNION SELECT p.id, p.parent_id FROM %[1]s p JOIN up ON p.id = up.parent_id)
		SELECT 1 FROM %[1]s WHERE id IN (SELECT id FROM up) ORDER BY id FOR SHARE`
	if _, err := tx.Exec(ctx, fmt.Sprintf(up, "infrastructure", `x.id IN (SELECT infrastructure_id FROM tooling_places WHERE id::text = ANY($2))
		OR x.id IN (SELECT COALESCE((SELECT u.infrastructure_id FROM tooling_uses u WHERE u.item_id = i.id AND u.ended_at IS NULL AND u.voided_at IS NULL),
			i.last_infrastructure_id) FROM tooling_items i WHERE i.id::text = ANY($3))`), toolingIDs(b.infras), toolingIDs(b.places), toolingIDs(b.items)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf(up, "storage_nodes", `x.id IN (SELECT storage_node_id FROM tooling_items WHERE id::text = ANY($2))`),
		toolingIDs(b.nodes), toolingIDs(b.items)); err != nil {
		return err
	}
	rows := func(sql string, ids []string) error {
		if len(ids) == 0 {
			return nil
		}
		_, err := tx.Exec(ctx, sql, ids)
		return err
	}
	if err := rows(`SELECT 1 FROM tooling_places WHERE id::text = ANY($1) ORDER BY id FOR UPDATE`, b.places); err != nil {
		return err
	}
	if err := tooling.LockTasks(ctx, tx, b.places, b.items); err != nil {
		return err
	}
	return rows(`SELECT 1 FROM tooling_items WHERE id::text = ANY($1) ORDER BY id FOR UPDATE`, b.items)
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
