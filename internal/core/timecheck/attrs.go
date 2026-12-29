package timecheck

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// Execer: Pool, Verbindung oder Transaktion von pgx.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func nullIfEmpty(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}

// SetActivity setzt die Tätigkeit einer Buchung und leitet die Kostenstelle ab
// (SQL von setTimeActivityQ, internal/web/costcenters_web.go, unverändert).
func SetActivity(ctx context.Context, q Execer, id, activityID string) error {
	_, err := q.Exec(ctx, `UPDATE time_entries te SET activity_id = $2::uuid,
		cost_center_id = COALESCE((SELECT cost_center_id FROM cost_activities WHERE id = $2::uuid),
		                          (SELECT cost_center_id FROM infrastructure WHERE id = te.infrastructure_id))
		WHERE te.id = $1::uuid`, id, nullIfEmpty(activityID))
	return err
}

// SetInfra setzt die Anlage einer Buchung und leitet die Kostenstelle ab (SQL des früheren
// applyTimeInfraQ aus internal/web/handler.go, unverändert). Bei einer Buchung auf eine Anlage zeigt
// auch der Bezug (ref_id) auf sie; die Kostenstelle folgt nur dort, wo sie schon so ermittelt wurde
// (Tätigkeit gesetzt oder Zeit ohne Vorgang), sonst bleibt sie.
func SetInfra(ctx context.Context, q Execer, id, infraID string) error {
	_, err := q.Exec(ctx, `UPDATE time_entries te SET
		infrastructure_id = $2::uuid,
		ref_id = CASE WHEN te.target_kind = 'plant' AND $2::uuid IS NOT NULL THEN $2::uuid ELSE te.ref_id END,
		cost_center_id = CASE WHEN te.activity_id IS NOT NULL OR te.target_kind IS NOT NULL
			THEN COALESCE((SELECT cost_center_id FROM cost_activities WHERE id = te.activity_id),
			              (SELECT cost_center_id FROM infrastructure WHERE id = $2::uuid))
			ELSE te.cost_center_id END
		WHERE te.id = $1::uuid`, id, nullIfEmpty(infraID))
	return err
}

// OpenText merkt eine Buchung vor: Den Text dazu trägt die Person selbst nach (Team-Gerät). Die Zeit zählt trotzdem.
func OpenText(ctx context.Context, q Execer, id string) error {
	_, err := q.Exec(ctx, `UPDATE time_entries SET text_open = true WHERE id = $1::uuid`, id)
	return err
}

// FillText trägt den fehlenden Text einer eigenen Buchung nach: Er kommt hinter das Ziel, bei „Sonstiges“ steht er
// allein. Zeiten bleiben unberührt, deshalb gilt hier weder die Monatsgrenze noch die Überschneidung.
// ErrNotFound: fremd, gelöscht oder schon nachgetragen.
func FillText(ctx context.Context, q Execer, id, userID, text string) error {
	tag, err := q.Exec(ctx, `UPDATE time_entries SET text_open = false,
		description = CASE WHEN target_kind = 'other' OR COALESCE(description, '') = '' THEN $3 ELSE description || ' – ' || $3 END
		WHERE id = $1::uuid AND user_id = $2::uuid AND text_open`, id, userID, text)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
