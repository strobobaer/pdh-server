package extsync

import (
	"context"
	"fmt"
	"time"
)

// Kommt ein Kommentar aus dem Fremdsystem? Jeder genau einmal (Entwurf 3.7).
//
// Der Merker steht in sync_comment_imports (Migration 230): je Verknüpfung und
// Kommentarschlüssel höchstens eine Zeile. Er wird VOR dem Eintrag ins PDH
// gesetzt und danach um die Kennung des PDH-Kommentars ergänzt; scheitert der
// Eintrag, wird er wieder entfernt, damit der nächste Lauf ihn nachholt. So
// entsteht bei einem Abbruch zwischen Vormerkung und Eintrag höchstens kein
// doppelter Kommentar – lieber einer weniger als zwei.

// CommentImport ist ein übernommener Kommentar (eine Zeile in sync_comment_imports).
type CommentImport struct {
	LinkID, Key string
	// Target: wohin der Kommentar ging (comment | action | cause).
	Target string
	// TextHash: Prüfwert des Inhalts beim letzten Übernehmen (leer bei Zeilen vor 0.82.101).
	TextHash     string
	Body, Author string
	At           *time.Time
	// CommentID: Kennung des Eintrags (Kommentar, Maßnahme bzw. Verlaufseintrag);
	// leer bei Ursachen und solange der Eintrag läuft.
	CommentID string
}

// ClaimCommentImport merkt einen Kommentar als im Eintrag begriffen vor – samt
// Ziel, Prüfwert, Text, Verfasser und Zeit (aus diesen Zeilen setzt der Abgleich
// die Ursache zusammen). already = true: er wurde schon einmal eingelesen.
func (s *Store) ClaimCommentImport(ctx context.Context, profileID, linkID string, c ImportedComment, target string) (already bool, err error) {
	tag, err := s.db.Exec(ctx, `INSERT INTO sync_comment_imports (profile_id, link_id, comment_key, target, text_hash, body, author, commented_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8) ON CONFLICT (link_id, comment_key) DO NOTHING`,
		profileID, linkID, c.Key, target, commentTextHash(c), c.Text, c.Author, commentAt(c))
	if err != nil {
		return false, fmt.Errorf("abgleich: Kommentar vormerken: %w", err)
	}
	return tag.RowsAffected() == 0, nil
}

// commentAt: die Zeit des Kommentars für die Datenbank (nil = keine).
func commentAt(c ImportedComment) any {
	if !c.AtOK || c.At.IsZero() {
		return nil
	}
	return c.At
}

// CommentImports liefert die übernommenen Kommentare dieser Verknüpfungen
// (Verknüpfung → Kommentarschlüssel → Zeile) – eine Abfrage je Seite.
func (s *Store) CommentImports(ctx context.Context, linkIDs []string) (map[string]map[string]*CommentImport, error) {
	out := map[string]map[string]*CommentImport{}
	if len(linkIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.Query(ctx, `SELECT link_id::text, comment_key, target, text_hash, body, author, commented_at,
			COALESCE(comment_id::text, '')
		FROM sync_comment_imports WHERE link_id = ANY($1::uuid[])`, linkIDs)
	if err != nil {
		return nil, fmt.Errorf("abgleich: übernommene Kommentare lesen: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ci CommentImport
		if err := rows.Scan(&ci.LinkID, &ci.Key, &ci.Target, &ci.TextHash, &ci.Body, &ci.Author, &ci.At, &ci.CommentID); err != nil {
			return nil, fmt.Errorf("abgleich: übernommene Kommentare lesen: %w", err)
		}
		if out[ci.LinkID] == nil {
			out[ci.LinkID] = map[string]*CommentImport{}
		}
		out[ci.LinkID][ci.Key] = &ci
	}
	return out, rows.Err()
}

// SetCommentImport schreibt Ziel und Inhalt eines übernommenen Kommentars (vor
// dem Ändern bzw. Verschieben des Eintrags: die Ursache wird aus diesen Zeilen
// zusammengesetzt). Mit dem alten Stand (RestoreCommentImport) wird zurückgesetzt,
// wenn der Eintrag scheitert.
func (s *Store) SetCommentImport(ctx context.Context, linkID string, c ImportedComment, target string) error {
	if _, err := s.db.Exec(ctx, `UPDATE sync_comment_imports SET target = $3, text_hash = $4, body = $5, author = $6, commented_at = $7
		WHERE link_id = $1::uuid AND comment_key = $2`, linkID, c.Key, target, commentTextHash(c), c.Text, c.Author, commentAt(c)); err != nil {
		return fmt.Errorf("abgleich: Kommentar vermerken: %w", err)
	}
	return nil
}

// RestoreCommentImport setzt eine Zeile auf den vorher gelesenen Stand zurück.
func (s *Store) RestoreCommentImport(ctx context.Context, ci *CommentImport) error {
	if ci == nil {
		return nil
	}
	if _, err := s.db.Exec(ctx, `UPDATE sync_comment_imports SET target = $3, text_hash = $4, body = $5, author = $6, commented_at = $7
		WHERE link_id = $1::uuid AND comment_key = $2`, ci.LinkID, ci.Key, ci.Target, ci.TextHash, ci.Body, ci.Author, ci.At); err != nil {
		return fmt.Errorf("abgleich: Kommentar zurücksetzen: %w", err)
	}
	return nil
}

// FinishCommentImport trägt die Kennung des eingetragenen PDH-Eintrags nach.
// Fehlt sie (Ursache, oder der Dienst liefert keine), bleibt die Vormerkung ohne
// Kennung stehen – der Kommentar gilt trotzdem als eingelesen.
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

// SentCommentTexts liefert je Verknüpfung die Texte der Kommentare, die das PDH
// ins Fremdsystem geschrieben hat oder vielleicht geschrieben hat (Warteliste,
// Art comment, mit Sendemarke) – eine Abfrage je Seite. Maßnahmen und der
// Lösungskommentar der Rückmeldung zählen mit; eine zurückgehaltene Maßnahme hat
// keine Sendemarke und zählt nicht.
func (s *Store) SentCommentTexts(ctx context.Context, linkIDs []string) (map[string][]string, error) {
	out := map[string][]string{}
	if len(linkIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.Query(ctx, `SELECT link_id::text, COALESCE(payload->>'text', '') FROM sync_outbox
		WHERE link_id = ANY($1::uuid[]) AND kind = 'comment' AND sending_at IS NOT NULL`, linkIDs)
	if err != nil {
		return nil, fmt.Errorf("abgleich: gesendete Kommentare lesen: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, text string
		if err := rows.Scan(&id, &text); err != nil {
			return nil, err
		}
		if text != "" {
			out[id] = append(out[id], text)
		}
	}
	return out, rows.Err()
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

// CommentLinks: die nächsten Verknüpfungen mit Datensatz nach der Kennung after
// (leer = von vorn), für den Kommentar-Durchlauf. Verschwundene Datensätze
// (LinkErrRecordGone oder gelöscht) fehlen.
func (s *Store) CommentLinks(ctx context.Context, profileID, after string, limit int) ([]Link, error) {
	rows, err := s.db.Query(ctx, `SELECT `+linkCols+` FROM sync_links l
		WHERE l.profile_id = $1::uuid AND l.ref_id IS NOT NULL AND l.last_error <> $2 AND l.last_error <> $5
		  AND ($3 = '' OR l.id > NULLIF($3, '')::uuid)
		  AND (l.ref_type <> 'ticket' OR EXISTS (SELECT 1 FROM tickets x WHERE x.id = l.ref_id))
		  AND (l.ref_type <> 'fault' OR EXISTS (SELECT 1 FROM faults x WHERE x.id = l.ref_id))
		ORDER BY l.id LIMIT $4`, profileID, LinkErrRecordGone, after, limit, LinkErrPurged)
	if err != nil {
		return nil, fmt.Errorf("abgleich: Verknüpfungen lesen: %w", err)
	}
	defer rows.Close()
	var out []Link
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			return nil, fmt.Errorf("abgleich: Verknüpfungen lesen: %w", err)
		}
		out = append(out, *l)
	}
	return out, rows.Err()
}
