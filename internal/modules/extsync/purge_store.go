package extsync

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// DirPurge ist die Laufart „Importe löschen“ in sync_runs.
const DirPurge = "loeschen"

// Purge ist ein Protokolleintrag „Importe löschen“. Er hängt nicht am Profil und
// bleibt deshalb nach dessen Löschen lesbar.
type Purge struct {
	ID, ProfileID, ProfileName, UserID, UserName, Reason, Selection, BackupName, State, Message string
	Refetch                                                                                     bool
	Deleted, Kept                                                                               map[string]int // je Art
	StartedAt                                                                                   time.Time
	FinishedAt                                                                                  *time.Time
}

// PurgeItemRow ist ein Vorgang im Protokoll (Grundlage der CSV).
type PurgeItemRow struct{ Kind, RefID, ForeignKey, Title, Asset, Result, Reason string }

// StartPurge legt einen Protokolleintrag im Zustand „laufend“ an. Läuft schon einer,
// scheitert es am eindeutigen Index.
// HaltForPurge hält das Profil nach dem Löschen an: Hinweis, Testzeiten leer (neu testen, bevor es
// wieder scharf wird), bei refetch zusätzlich der Cursor leer (alles wird neu gelesen).
func (s *Store) HaltForPurge(ctx context.Context, id, note string, refetch bool) error {
	tag, err := s.db.Exec(ctx, `UPDATE sync_profiles SET state = $4, state_note = $2, test_dry_at = NULL, test_write_at = NULL,
		cursor = CASE WHEN $3 THEN '' ELSE cursor END, updated_at = now() WHERE id = $1::uuid`, id, note, refetch, StateHalted)
	if err != nil {
		return fmt.Errorf("abgleich: profil anhalten: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("abgleich: profil anhalten: %w", ErrNotFound)
	}
	return nil
}

func (s *Store) StartPurge(ctx context.Context, p Purge) (string, error) {
	// Ein hängender Eintrag (Absturz, Neustart) darf keinen neuen Auftrag sperren.
	if _, err := s.AbortPurges(ctx, PurgeStaleAfter, "Abgebrochen: der Auftrag hat sich nicht mehr gemeldet"); err != nil {
		return "", err
	}
	sel := p.Selection
	if sel == "" {
		sel = "{}"
	}
	var id string
	err := s.db.QueryRow(ctx, `INSERT INTO sync_purges (profile_id, profile_name, user_id, user_name, reason, selection,
			refetch, backup_name, state)
		VALUES ($1::uuid, $2, NULLIF($3,'')::uuid, $4, $5, $6::jsonb, $7, $8, 'laufend') RETURNING id::text`,
		p.ProfileID, p.ProfileName, p.UserID, p.UserName, p.Reason, sel, p.Refetch, p.BackupName).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("abgleich: löschprotokoll anlegen: %w", err)
	}
	return id, nil
}

// PurgeStaleAfter: so lange darf ein Auftrag höchstens „laufend“ sein (wie das Zeitlimit des Auftrags).
const PurgeStaleAfter = 2 * time.Hour

// AbortPurges setzt Einträge „laufend“, die vor mehr als olderThan begonnen haben, auf „abgebrochen“
// (0 = alle: der Aufrufer weiß, dass kein Auftrag mehr läuft). Liefert die Zahl.
func (s *Store) AbortPurges(ctx context.Context, olderThan time.Duration, message string) (int, error) {
	tag, err := s.db.Exec(ctx, `UPDATE sync_purges SET state = 'abgebrochen', message = $2, finished_at = now()
		WHERE state = 'laufend' AND started_at <= now() - make_interval(secs => $1::float8)`, olderThan.Seconds(), message)
	if err != nil {
		return 0, fmt.Errorf("abgleich: hängende löschaufträge: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// AbortPurge schließt einen noch laufenden Eintrag als fehlgeschlagen ab (nichts, wenn er schon fertig ist).
func (s *Store) AbortPurge(ctx context.Context, id, message string) error {
	if _, err := s.db.Exec(ctx, `UPDATE sync_purges SET state = 'fehlgeschlagen', message = $2, finished_at = now()
		WHERE id = $1::uuid AND state = 'laufend'`, id, message); err != nil {
		return fmt.Errorf("abgleich: löschprotokoll: %w", err)
	}
	return nil
}

// SetPurgeBackup merkt den Namen der Sicherung im Protokoll.
func (s *Store) SetPurgeBackup(ctx context.Context, id, name string) error {
	if _, err := s.db.Exec(ctx, `UPDATE sync_purges SET backup_name = $2 WHERE id = $1::uuid`, id, name); err != nil {
		return fmt.Errorf("abgleich: löschprotokoll: %w", err)
	}
	return nil
}

// FinishPurge schließt das Protokoll mit Zustand, Meldung und Zahlen je Art ab.
func (s *Store) FinishPurge(ctx context.Context, id, state, message string, deleted, kept map[string]int) error {
	if deleted == nil {
		deleted = map[string]int{}
	}
	if kept == nil {
		kept = map[string]int{}
	}
	d, err := json.Marshal(deleted)
	if err != nil {
		return err
	}
	k, err := json.Marshal(kept)
	if err != nil {
		return err
	}
	tag, err := s.db.Exec(ctx, `UPDATE sync_purges SET state = $2, message = $3, deleted = $4::jsonb, kept = $5::jsonb,
		finished_at = now() WHERE id = $1::uuid`, id, state, message, d, k)
	if err != nil {
		return fmt.Errorf("abgleich: löschprotokoll abschließen: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("abgleich: löschprotokoll abschließen: %w", ErrNotFound)
	}
	return nil
}

// AddPurgeItem schreibt einen Vorgang sofort ins Protokoll (ein Absturz verliert dann nichts).
func (s *Store) AddPurgeItem(ctx context.Context, purgeID string, it PurgeItemRow) error {
	if _, err := s.db.Exec(ctx, `INSERT INTO sync_purge_items (purge_id, kind, ref_id, foreign_key, title, asset, result, reason)
		VALUES ($1::uuid, $2, $3::uuid, $4, $5, $6, $7, $8)`,
		purgeID, it.Kind, it.RefID, it.ForeignKey, it.Title, it.Asset, it.Result, it.Reason); err != nil {
		return fmt.Errorf("abgleich: löschprotokoll: %w", err)
	}
	return nil
}

// AddPurgeItems hängt Vorgänge an das Protokoll.
func (s *Store) AddPurgeItems(ctx context.Context, purgeID string, items []PurgeItemRow) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("abgleich: löschprotokoll: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, it := range items {
		if _, err := tx.Exec(ctx, `INSERT INTO sync_purge_items (purge_id, kind, ref_id, foreign_key, title, asset, result, reason)
			VALUES ($1::uuid, $2, $3::uuid, $4, $5, $6, $7, $8)`,
			purgeID, it.Kind, it.RefID, it.ForeignKey, it.Title, it.Asset, it.Result, it.Reason); err != nil {
			return fmt.Errorf("abgleich: löschprotokoll: %w", err)
		}
	}
	return tx.Commit(ctx)
}

const purgeCols = `id::text, profile_id::text, profile_name, COALESCE(user_id::text,''), user_name, reason, selection::text,
	refetch, backup_name, state, message, deleted, kept, started_at, finished_at`

type purgeScanner interface{ Scan(dest ...any) error }

func scanPurge(r purgeScanner) (Purge, error) {
	var p Purge
	var d, k []byte
	if err := r.Scan(&p.ID, &p.ProfileID, &p.ProfileName, &p.UserID, &p.UserName, &p.Reason, &p.Selection,
		&p.Refetch, &p.BackupName, &p.State, &p.Message, &d, &k, &p.StartedAt, &p.FinishedAt); err != nil {
		return p, err
	}
	p.Deleted, p.Kept = map[string]int{}, map[string]int{}
	if len(d) > 0 {
		_ = json.Unmarshal(d, &p.Deleted)
	}
	if len(k) > 0 {
		_ = json.Unmarshal(k, &p.Kept)
	}
	return p, nil
}

// Purges liefert die Protokolle, neueste zuerst; profileID "" = alle Profile.
func (s *Store) Purges(ctx context.Context, profileID string, limit int) ([]Purge, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(ctx, `SELECT `+purgeCols+` FROM sync_purges WHERE ($1 = '' OR profile_id = NULLIF($1,'')::uuid)
		ORDER BY started_at DESC, id DESC LIMIT $2`, profileID, limit)
	if err != nil {
		return nil, fmt.Errorf("abgleich: löschprotokolle: %w", err)
	}
	defer rows.Close()
	var out []Purge
	for rows.Next() {
		p, err := scanPurge(rows)
		if err != nil {
			return nil, fmt.Errorf("abgleich: löschprotokolle: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PurgeByID liefert ein Protokoll.
func (s *Store) PurgeByID(ctx context.Context, id string) (*Purge, error) {
	p, err := scanPurge(s.db.QueryRow(ctx, `SELECT `+purgeCols+` FROM sync_purges WHERE id = $1::uuid`, id))
	if err != nil {
		return nil, fmt.Errorf("abgleich: löschprotokoll: %w", ErrNotFound)
	}
	return &p, nil
}

// PurgeItems liefert die Vorgänge eines Protokolls.
func (s *Store) PurgeItems(ctx context.Context, purgeID string) ([]PurgeItemRow, error) {
	rows, err := s.db.Query(ctx, `SELECT kind, ref_id::text, foreign_key, title, asset, result, reason
		FROM sync_purge_items WHERE purge_id = $1::uuid ORDER BY kind, foreign_key, id`, purgeID)
	if err != nil {
		return nil, fmt.Errorf("abgleich: löschprotokoll: %w", err)
	}
	defer rows.Close()
	var out []PurgeItemRow
	for rows.Next() {
		var it PurgeItemRow
		if err := rows.Scan(&it.Kind, &it.RefID, &it.ForeignKey, &it.Title, &it.Asset, &it.Result, &it.Reason); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}
