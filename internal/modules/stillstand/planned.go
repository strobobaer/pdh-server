package stillstand

// Geplanter Stillstand aus einem Vorgang (Wartung, Aufgabe; Migration 468): downtimes.planned_kind/planned_id.

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/timecheck"
)

// PlannedReasonName: Grund eines Stillstands, der aus einem Vorgang begonnen wird.
const PlannedReasonName = "Geplanter Stillstand"

// StartPlanned beginnt den Stillstand eines Vorgangs. Der Grund ist der Katalogeintrag „planned“, auch wenn er der
// Anlage nicht zugeordnet ist (ohne Katalogeintrag nur der Name). Läuft an der Anlage schon ein Stillstand, kommt
// ErrAlreadyRunning – es gibt nie einen zweiten offenen. Gibt es den Vorgang nicht (mehr), kommt *database.Refusal: Geprüft wird nach dem
// Schreiben, weil das Löschen von Vorgängen diese Tabelle sperrt (itdelete) – wer hier gewartet hat, sieht es dann.
func (s *Store) StartPlanned(ctx context.Context, infraID, kind, recordID, actorID, origin string) error {
	if origin != OriginManual {
		origin = OriginTerminal
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO downtimes (infrastructure_id, reason_id, reason_name, started_at, origin,
				planned_kind, planned_id, created_by)
			VALUES ($1::uuid, (SELECT id FROM downtime_reasons WHERE key = 'planned'),
				COALESCE((SELECT left(name, 80) FROM downtime_reasons WHERE key = 'planned'), $2), now(), $3, $4, $5::uuid, NULLIF($6, '')::uuid)`,
			infraID, PlannedReasonName, origin, kind, recordID, actorID); err != nil {
			return err
		}
		return timecheck.TargetGone(ctx, tx, kind, recordID)
	})
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return ErrAlreadyRunning
	}
	return err
}

// FinishPlanned beendet den laufenden Stillstand, der aus diesem Vorgang begonnen wurde.
func (s *Store) FinishPlanned(ctx context.Context, kind, recordID, actorID string) error {
	tag, err := s.DB.Exec(ctx, `UPDATE downtimes SET ended_at = GREATEST(now(), started_at + interval '1 second'), ended_by = NULLIF($3, '')::uuid
		 WHERE planned_kind = $1 AND planned_id = $2::uuid AND ended_at IS NULL AND archived_at IS NULL`, kind, recordID, actorID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotRunning
	}
	return nil
}
