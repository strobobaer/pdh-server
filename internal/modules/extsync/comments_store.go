package extsync

import (
	"context"
	"fmt"
)

// Kommt ein Kommentar aus dem Fremdsystem? Jeder genau einmal (Entwurf 3.7).
//
// Der Merker steht in sync_comment_imports (Migration 230): je Verknüpfung und
// Kommentarschlüssel höchstens eine Zeile. Er wird VOR dem Eintrag ins PDH
// gesetzt und danach um die Kennung des PDH-Kommentars ergänzt; scheitert der
// Eintrag, wird er wieder entfernt, damit der nächste Lauf ihn nachholt. So
// entsteht bei einem Abbruch zwischen Vormerkung und Eintrag höchstens kein
// doppelter Kommentar – lieber einer weniger als zwei.

// ClaimCommentImport merkt einen Kommentar als im Eintrag begriffen vor.
// already = true: er wurde schon einmal eingelesen (nichts mehr tun).
func (s *Store) ClaimCommentImport(ctx context.Context, profileID, linkID, commentKey string) (already bool, err error) {
	tag, err := s.db.Exec(ctx, `INSERT INTO sync_comment_imports (profile_id, link_id, comment_key)
		VALUES ($1::uuid, $2::uuid, $3) ON CONFLICT (link_id, comment_key) DO NOTHING`,
		profileID, linkID, commentKey)
	if err != nil {
		return false, fmt.Errorf("abgleich: Kommentar vormerken: %w", err)
	}
	return tag.RowsAffected() == 0, nil
}

// FinishCommentImport trägt die Kennung des eingetragenen PDH-Kommentars nach.
// Fehlt sie (der Dienst liefert keine), bleibt die Vormerkung ohne Kennung
// stehen – der Kommentar gilt trotzdem als eingelesen.
func (s *Store) FinishCommentImport(ctx context.Context, linkID, commentKey, commentID string) error {
	var id any
	if commentID != "" {
		id = commentID
	}
	if _, err := s.db.Exec(ctx, `UPDATE sync_comment_imports SET comment_id = $3::uuid
		WHERE link_id = $1::uuid AND comment_key = $2`, linkID, commentKey, id); err != nil {
		return fmt.Errorf("abgleich: Kommentar nachtragen: %w", err)
	}
	return nil
}

// ReleaseCommentImport nimmt eine Vormerkung zurück, weil der Eintrag ins PDH
// gescheitert ist. Der nächste Lauf holt den Kommentar nach.
func (s *Store) ReleaseCommentImport(ctx context.Context, linkID, commentKey string) error {
	if _, err := s.db.Exec(ctx, `DELETE FROM sync_comment_imports
		WHERE link_id = $1::uuid AND comment_key = $2`, linkID, commentKey); err != nil {
		return fmt.Errorf("abgleich: Kommentar-Vormerkung löschen: %w", err)
	}
	return nil
}

// LinksForKeys liefert die Verknüpfungen eines Profils zu diesen Fremdschlüsseln
// – eine Abfrage je Seite, damit die Kommentare einer Seite ohne Abfrage je
// Zeile zugeordnet werden können.
func (s *Store) LinksForKeys(ctx context.Context, profileID string, foreignKeys []string) (map[string]*Link, error) {
	out := map[string]*Link{}
	if len(foreignKeys) == 0 {
		return out, nil
	}
	rows, err := s.db.Query(ctx, `SELECT id::text, profile_id::text, foreign_key, ref_type,
			COALESCE(ref_id::text, ''), seen_mark, seen_values, written_values, last_error
		FROM sync_links WHERE profile_id = $1::uuid AND foreign_key = ANY($2::text[])`,
		profileID, foreignKeys)
	if err != nil {
		return nil, fmt.Errorf("abgleich: Verknüpfungen lesen: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var l Link
		var refID, seen, written string
		if err := rows.Scan(&l.ID, &l.ProfileID, &l.ForeignKey, &l.RefType, &refID,
			&l.SeenMark, &seen, &written, &l.LastError); err != nil {
			return nil, err
		}
		if refID != "" {
			l.RefID = &refID
		}
		l.SeenValues, _ = decodeMap([]byte(seen))
		l.WrittenValues, _ = decodeMap([]byte(written))
		out[l.ForeignKey] = &l
	}
	return out, rows.Err()
}
