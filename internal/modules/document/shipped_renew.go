package document

// Neue Gestaltung mitgelieferter Vorlagen: Beim Update ziehen unveränderte frühere Auslieferungen nach, geänderte bleiben unberührt.

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// revKey: eigener Merker für den Stand der Gestaltung; der Merker settingKey sagt weiter nur, ob die Vorlage angelegt wurde.
func (x Shipped) revKey() string { return x.settingKey() + ".rev" }

func shippedRev(ctx context.Context, q Q, x Shipped) (int, error) {
	var v string
	err := q.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, x.revKey()).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return 1, nil
	}
	n, _ := strconv.Atoi(v)
	return max(1, n), err
}

// renewShipped gibt der Vorlage einmal je Stand die neue Gestaltung als neue Revision – nur, wenn ihr Inhalt noch genau eine frühere
// Auslieferung ist, sie noch den mitgelieferten Namen trägt, niemand sie freigegeben hat und kein Entwurf offen ist. Geänderte,
// umbenannte, ausgeblendete und gelöschte Vorlagen bleiben, wie sie sind; eine unveränderte zieht auch als Standard mit. Zu EnsureShipped gehört dieselbe Sperre: Zwei Server starten nacheinander durch.
func renewShipped(ctx context.Context, s Store, x Shipped) error {
	if x.Rev <= 1 {
		return nil
	}
	if have, err := shippedRev(ctx, s.DB, x); err != nil || have >= x.Rev {
		return err
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('document-ensure-shipped'))`); err != nil {
		return err
	}
	if have, err := shippedRev(ctx, tx, x); err != nil || have >= x.Rev {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT d.id::text, d.updated_at FROM documents d JOIN document_revisions r ON r.id = d.current_revision_id
		WHERE d.kind = $1 AND d.scope = 'company' AND d.archived_at IS NULL AND r.fingerprint = ANY($2::text[])
		  AND r.released_by IS NULL AND r.change_note = $3
		  AND starts_with(d.name, $5::text) AND substr(d.name, length($5::text) + 1) ~ '^( \(mitgeliefert [0-9]+\))?$' -- Zusatz aus createShipped
		  AND COALESCE((r.definition->'format'->>'w')::numeric > (r.definition->'format'->>'h')::numeric, false) = $4
		  AND NOT EXISTS (SELECT 1 FROM document_revisions o WHERE o.document_id = d.id AND o.state IN ('draft', 'review'))
		ORDER BY d.id FOR UPDATE OF d`, string(x.Kind), x.Old, ShippedNote, x.Landscape, x.Name)
	if err != nil {
		return err
	}
	type doc struct {
		id  string
		upd time.Time
	}
	docs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (d doc, err error) {
		err = r.Scan(&d.id, &d.upd)
		return
	})
	if err != nil {
		return err
	}
	for _, d := range docs {
		if _, err := s.ReviseReleased(ctx, tx, d.id, x.Def, d.upd, ShippedNote, Actor{Name: "System"}); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value) VALUES ($1, $2) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`,
		x.revKey(), strconv.Itoa(x.Rev)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
