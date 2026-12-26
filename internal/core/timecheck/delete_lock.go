package timecheck

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Zeiten und Terminal-Arbeit hängen ohne Fremdschlüssel am Vorgang. Wer einen Vorgang endgültig löscht, sperrt
// deshalb bis zum Ende seiner Transaktion diese Tabellen und prüft erst danach.

// lockWait: so lange wartet das Löschen auf laufende Buchungen.
const lockWait = 3 * time.Second

// LockForDelete sperrt tables (fester Text aus dem Code, kommagetrennt) gegen Schreiben: Was gerade schreibt,
// wird abgewartet (höchstens lockWait, sonst DeleteBusy) und von der Prüfung danach gesehen; wer auf das Löschen
// wartet, prüft nach dem Schreiben, ob es das Ziel noch gibt (TargetGone). Die Tabellen werden nie in der
// Warteschlange gesperrt (NOWAIT, alle oder keine, neuer Versuch): Buchungen schreiben sie in beiderlei
// Reihenfolge, ein wartendes Löschen verklemmte sich mit ihnen und Postgres bräche womöglich die Buchung ab.
// So verliert immer das Löschen.
func LockForDelete(ctx context.Context, tx pgx.Tx, tables string) error {
	for deadline := time.Now().Add(lockWait); ; {
		sp, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		_, err = sp.Exec(ctx, `LOCK TABLE `+tables+` IN SHARE ROW EXCLUSIVE MODE NOWAIT`)
		if err == nil {
			return sp.Commit(ctx) // die Sperren bleiben bis zum Ende von tx
		}
		if rb := sp.Rollback(ctx); rb != nil {
			return rb
		}
		if !DeleteBusy(err) || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// DeleteBusy: eine Sperre war nicht zu bekommen (es wird gerade gebucht) – nichts gelöscht.
func DeleteBusy(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (pg.Code == "55P03" || pg.Code == "40P01")
}
