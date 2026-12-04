package extsync

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Zuordnungslisten in der Transaktion des Aufrufers (0.82.105): Der KI-Vorschlag legt
// Anlagen an und ändert die Liste zusammen – alles oder nichts.

// LockProfileTx liest das Profil und sperrt seine Zeile bis zum Ende der Transaktion.
// Solange ändert niemand das Profil, seine Feldzuordnung oder kommt mit einer neuen
// Nummer in die Listen (der Fremdschlüssel braucht die Zeile).
func LockProfileTx(ctx context.Context, tx pgx.Tx, id string) (*Profile, error) {
	p, err := scanProfile(tx.QueryRow(ctx, `SELECT `+profileCols+` FROM sync_profiles WHERE id = $1 FOR UPDATE`, id))
	if err != nil {
		return nil, notFound(err, "profil sperren")
	}
	return p, nil
}

// LockMapEntriesTx sperrt alle Einträge der Zuordnungslisten des Profils und liest sie.
// Vorher LockProfileTx.
func LockMapEntriesTx(ctx context.Context, tx pgx.Tx, profileID string) ([]MapEntry, error) {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM sync_map_entries WHERE profile_id = $1::uuid ORDER BY id FOR UPDATE`, profileID); err != nil {
		return nil, fmt.Errorf("abgleich: zuordnungslisten sperren: %w", err)
	}
	return listMapEntries(ctx, tx, profileID, "")
}

// MapTargetWrite: eine Nummer zeigt künftig auf TargetID.
type MapTargetWrite struct{ Kind, ForeignKey, TargetID string }

// SetMapTargetsTx schreibt die Ziele der genannten Nummern (fehlende werden ergänzt) und
// hat dieselbe Folge wie das Speichern der Zuordnungen im Profil: wieder Entwurf. Die
// Zuständigkeit der Einträge (Gruppe, Personen) und alle anderen Nummern bleiben.
func SetMapTargetsTx(ctx context.Context, tx pgx.Tx, profileID string, list []MapTargetWrite) error {
	if len(list) == 0 {
		return nil
	}
	for _, w := range list {
		if _, err := tx.Exec(ctx, `INSERT INTO sync_map_entries (profile_id, kind, foreign_key, target_id, seen_at)
			VALUES ($1::uuid, $2, $3, $4::uuid, now())
			ON CONFLICT (profile_id, kind, foreign_key) DO UPDATE
			SET target_id = EXCLUDED.target_id, seen_at = now(), updated_at = now()`,
			profileID, w.Kind, w.ForeignKey, w.TargetID); err != nil {
			return fmt.Errorf("abgleich: zuordnungsliste speichern: %w", err)
		}
	}
	return resetAfterMapsTx(ctx, tx, profileID)
}
