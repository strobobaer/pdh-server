package extsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Rückmeldung ins Fremdsystem (0.82.109): was dafür in der eigenen Datenbank gelesen
// und gemerkt wird. Der Ablauf steht in feedback_out.go.

// Stand der Rückmeldung an der Verknüpfung (CloseState.Phase).
const (
	closeSending = "sending" // der Befehl geht jetzt hinaus, vielleicht ist er es schon
	closeWritten = "written" // steht im Fremdsystem
)

// noteFeedbackOff steht an Einträgen der Rückmeldung, die beim Ausschalten verworfen wurden.
const noteFeedbackOff = "Rückmeldung ausgeschaltet – nicht gesendet"

// discardFeedbackTx verwirft beim Ausschalten der Rückmeldung (in der Transaktion des
// Speicherns) alle noch offenen Einträge der Rückmeldung an den Verknüpfungen des Profils:
// Beenden, Wiederöffnen, Maßnahmen und Lösungskommentare. Sie gelten als erledigt (mit
// Vermerk) – so hängt nichts, und nach erneutem Einschalten geht nichts Altes hinaus.
// Gewöhnliche Kommentare und Feldänderungen bleiben. Ein Eintrag, den ein Lauf gerade in
// diesem Augenblick sendet, kann noch hinausgehen.
func discardFeedbackTx(ctx context.Context, tx pgx.Tx, profileID string) error {
	if _, err := tx.Exec(ctx, `UPDATE sync_outbox o SET done_at = now(), last_error = $2
		FROM sync_links l
		WHERE l.id = o.link_id AND l.profile_id = $1 AND o.done_at IS NULL
		  AND (o.kind IN ('close', 'reopen')
		       OR (o.kind = 'comment' AND (o.payload->>'action' = 'true' OR o.payload->>'resolving' = 'true'
		                                   OR o.payload->>'released' = 'true')))`,
		profileID, noteFeedbackOff); err != nil {
		return fmt.Errorf("abgleich: rückmeldung verwerfen: %w", err)
	}
	// Zurückgehaltene Maßnahmen (schon erledigt) verlieren ihre Marke: Kein späteres
	// Beenden nach dem Wiedereinschalten stellt sie wieder ein (releaseActions).
	if _, err := tx.Exec(ctx, `UPDATE sync_outbox o SET payload = o.payload - 'folded'
		FROM sync_links l
		WHERE l.id = o.link_id AND l.profile_id = $1 AND o.kind = 'comment' AND o.payload->>'folded' = 'true'`,
		profileID); err != nil {
		return fmt.Errorf("abgleich: rückmeldung verwerfen: %w", err)
	}
	return nil
}

// CommentPayload ist der Inhalt eines Eintrags „comment“: aus den Auslösern
// pdh_sync_enqueue (Kommentar) und pdh_sync_feedback_action (Maßnahme) oder als
// Lösungskommentar aus Store.FinishClose.
type CommentPayload struct {
	Text      *string `json:"text"`
	UserID    *string `json:"user_id"`
	CreatedAt *string `json:"created_at"`
	// Author: Verfasser ohne Benutzerkonto (Kürzel vom Terminal).
	Author    string `json:"author,omitempty"`
	Action    bool   `json:"action,omitempty"`    // Maßnahme
	Resolving bool   `json:"resolving,omitempty"` // Lösungstext beim Beenden
	// Folded: zurückgehalten, weil der Lösungskommentar sie schon enthält.
	Folded bool `json:"folded,omitempty"`
	// Released: eine zurückgehaltene Maßnahme, die als gewöhnlicher Kommentar wieder
	// eingestellt ist – sie gehört weiter zur Rückmeldung (Ausschalten verwirft sie).
	Released bool `json:"released,omitempty"`
}

// FeedbackRecord liest, was das Beenden vom Vorgang braucht. Beendet ist er, solange
// closed_seen_at steht (Migration 251). Person:
//
//   - Ticket, Störung, Rüstzeit und Ordnung & Sauberkeit: der Verlaufseintrag des Beendens,
//     also der mit einem beendeten Status, der der Erledigung zeitlich am nächsten liegt
//     (höchstens zehn Sekunden davor). Ein späteres „gelöst → geschlossen“ zählt nicht,
//     ältere Einträge gehören zu einem früheren Abschluss.
//   - Rüstzeit und Ordnung & Sauberkeit ohne solchen Eintrag (Ende von Hand gesetzt): wer
//     zuletzt geändert hat.
//   - Stillstand: wer ihn beendet hat. Ohne Benutzerkonto jeweils das Kürzel.
//
// System: vom Systembenutzer des Abgleichs beendet, oder eine Rüstzeit, die die
// Überwachung nach der Höchstdauer auf „Störung“ gestellt hat. ErrNotFound, wenn es
// den Vorgang nicht mehr gibt.
func (s *Store) FeedbackRecord(ctx context.Context, refType, id, systemUser string) (FeedbackRecord, error) {
	var table, cols string
	final := []string{"resolved", "closed"}
	switch refType {
	case RefTicket:
		table, cols = "tickets", `r.resolved_at, COALESCE(r.resolution, ''), NULL::uuid, '', false`
	case RefFault:
		table, cols = "faults", `r.resolved_at, COALESCE(r.resolution, ''), NULL::uuid, '', false`
	case RefSetup, RefClean:
		table, cols = "setup_times", `r.ended_at, r.note, r.updated_by, r.operator_name, r.status = 'fault'`
		final = []string{"done"}
	case RefDowntime:
		table, cols = "downtimes", `r.ended_at, r.note, r.ended_by, r.actor_name, false`
	default:
		return FeedbackRecord{}, fmt.Errorf("Ziel %q ist unbekannt", refType)
	}
	var seen, at *time.Time
	var user, histUser *string
	var rec FeedbackRecord
	var label string
	var auto, inHistory bool
	q := connOf(ctx, s.db)
	err := q.QueryRow(ctx, `SELECT x.seen, x.at, x.resolution, x.who::text, x.label, x.auto, h.who::text, h.found IS NOT NULL
		FROM (SELECT r.id, r.closed_seen_at, `+cols+` FROM `+table+` r WHERE r.id = $1::uuid)
			AS x(id, seen, at, resolution, who, label, auto)
		LEFT JOIN LATERAL (SELECT rh.created_by AS who, true AS found FROM record_history rh
			WHERE rh.ref_type = $2 AND rh.ref_id = x.id AND rh.field_name = 'status' AND rh.new_value = ANY($3::text[])
			  AND rh.created_at >= x.seen - interval '10 seconds'
			ORDER BY abs(extract(epoch FROM rh.created_at - x.seen)), rh.id LIMIT 1) h ON true`, id, historyRef(refType), final).
		Scan(&seen, &at, &rec.Resolution, &user, &label, &auto, &histUser, &inHistory)
	if err != nil {
		return FeedbackRecord{}, notFound(err, "vorgang für die Rückmeldung lesen")
	}
	if seen == nil {
		return rec, nil
	}
	rec.Closed, rec.Seen, rec.ClosedAt = true, *seen, *seen
	if at != nil {
		rec.ClosedAt = *at
	}
	if inHistory {
		user = histUser // leer: am Terminal ohne Benutzerkonto beendet, dann gilt das Kürzel
	}
	if user != nil {
		rec.Actor.UserID = *user
		err := q.QueryRow(ctx, `SELECT TRIM(COALESCE(first_name, '') || ' ' || COALESCE(last_name, '')) FROM users WHERE id = $1::uuid`,
			*user).Scan(&rec.Actor.Name)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return FeedbackRecord{}, fmt.Errorf("abgleich: person der Rückmeldung lesen: %w", err)
		}
	}
	if rec.Actor.Name == "" {
		rec.Actor.Name = strings.TrimSpace(label)
	}
	rec.System = auto || (systemUser != "" && rec.Actor.UserID == systemUser)
	return rec, nil
}

// BeginClose merkt VOR dem Befehl, was jetzt in die Fremdzeile geschrieben wird. Bricht
// der Versuch danach ab, erkennt der nächste die Zeile daran als eigene (PlanClose).
// ok = false: Derselbe Eintrag ist schon festgehalten (oder die Verknüpfung ist weg) –
// nichts gemerkt, und es darf nichts geschrieben werden.
func (s *Store) BeginClose(ctx context.Context, linkID string, st CloseState) (ok bool, err error) {
	st.Phase = closeSending
	b, err := json.Marshal(st)
	if err != nil {
		return false, fmt.Errorf("abgleich: rückmeldung merken: %w", err)
	}
	tag, err := s.db.Exec(ctx, `UPDATE sync_links SET close_state = $2::jsonb, updated_at = now() WHERE id = $1
		AND (close_state->>'phase' = $3 AND (close_state->>'item_id')::bigint = $4) IS NOT TRUE`, linkID, b, closeWritten, st.ItemID)
	if err != nil {
		return false, fmt.Errorf("abgleich: rückmeldung merken: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// FinishClose hält das Beenden fest, sobald es im Fremdsystem steht – in EINER
// Transaktion: Stand „written“, die gesehenen Werte und die Ausgangswerte der
// geschriebenen Felder (agreedValues, feldweise wie UpdateLinkWritten) und der
// Lösungskommentar in der Warteliste (nil = keiner).
// Zurückgehaltene Maßnahmen, die er nicht enthält, gehen wieder in die Warteliste: Die
// Lösung kann sich seit dem Zurückhalten geändert haben. So gibt es je Abschluss genau
// einen Lösungskommentar: Ist derselbe Eintrag schon festgehalten, geschieht nichts.
// Leere st.Values: es bleiben die Werte aus BeginClose.
//
// Die Änderungsmarke ist danach leer (auch nach FinishReopen): Der nächste Lauf vergleicht
// die Zeile immer. Ohne Änderungsspalte ist die Marke eine Prüfsumme – macht dort jemand
// vorher alles rückgängig, sähe die Zeile sonst unverändert aus.
func (s *Store) FinishClose(ctx context.Context, linkID string, st CloseState, seen, written map[string]string, comment *CommentPayload) error {
	fail := func(err error) error { return fmt.Errorf("abgleich: rückmeldung festhalten: %w", err) }
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var curState []byte
	if err := tx.QueryRow(ctx, `SELECT close_state FROM sync_links WHERE id = $1 FOR UPDATE`, linkID).Scan(&curState); err != nil {
		return notFound(err, "rückmeldung festhalten")
	}
	cur, err := parseCloseState(curState)
	if err != nil {
		return fail(err)
	}
	if cur != nil {
		if cur.Phase == closeWritten && cur.ItemID == st.ItemID {
			return nil
		}
		if len(st.Values) == 0 {
			st.Values, st.EndOwn = cur.Values, cur.EndOwn
		}
	}
	st.Phase, st.Comment = closeWritten, nil
	b, err := json.Marshal(st)
	if err != nil {
		return fail(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE sync_links SET close_state = $2::jsonb, seen_values = seen_values || $3::jsonb,
		seen_mark = '', written_values = written_values || $4::jsonb, updated_at = now() WHERE id = $1`,
		linkID, b, encodeMap(seen), encodeMap(written)); err != nil {
		return fail(err)
	}
	resolving := ""
	if comment != nil {
		if comment.Text != nil {
			resolving = *comment.Text
		}
		c, err := json.Marshal(comment)
		if err != nil {
			return fail(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO sync_outbox (link_id, kind, payload) VALUES ($1, $2, $3::jsonb)`, linkID, KindComment, c); err != nil {
			return fail(err)
		}
	}
	if err := s.releaseActions(ctx, tx, linkID, st.ItemID, resolving); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(err)
	}
	return nil
}

// FinishReopen hält das Wiederöffnen fest: kein Stand der Rückmeldung mehr, und die
// Ausgangswerte der Felder fields gelten nicht weiter – sonst hielte ein späterer Lauf das
// Beenden durch jemanden im Fremdsystem für das eigene von früher. seen und written
// (feldweise): was danach gilt (agreedValues).
func (s *Store) FinishReopen(ctx context.Context, linkID string, fields []string, seen, written map[string]string) error {
	return s.execLink(ctx, "wiederöffnen festhalten", `UPDATE sync_links SET close_state = NULL, seen_values = seen_values || $3::jsonb,
		seen_mark = '', written_values = (written_values - COALESCE($2::text[], '{}')) || $4::jsonb, updated_at = now() WHERE id = $1`,
		linkID, fields, encodeMap(seen), encodeMap(written))
}

// ClearClose vergisst den Stand eines Versuchs, der sicher nicht angekommen ist.
func (s *Store) ClearClose(ctx context.Context, linkID string) error {
	return s.execLink(ctx, "rückmeldung zurücksetzen", `UPDATE sync_links SET close_state = NULL, updated_at = now() WHERE id = $1`, linkID)
}

// ResetClose stellt nach einem Befehl, der sicher keine Zeile geändert hat, den Stand vor
// BeginClose wieder her (prev nil = nie zurückgemeldet) – nur, solange der Stand noch der
// „sending“ des Eintrags itemID ist.
func (s *Store) ResetClose(ctx context.Context, linkID string, itemID int64, prev *CloseState) error {
	var state any // NULL
	if prev != nil {
		b, err := json.Marshal(prev)
		if err != nil {
			return fmt.Errorf("abgleich: rückmeldung zurücksetzen: %w", err)
		}
		state = string(b)
	}
	return s.execLink(ctx, "rückmeldung zurücksetzen", `UPDATE sync_links SET close_state = $2::jsonb, updated_at = now() WHERE id = $1
		AND close_state->>'phase' = $3 AND (close_state->>'item_id')::bigint = $4`, linkID, state, closeSending, itemID)
}

// supersedeClose: Der Eintrag itemID gehört zu einem früheren Abschluss, ein späteres Beenden
// derselben Verknüpfung wartet noch. Er wird als „überholt“ gekennzeichnet; seine zurückgehaltenen
// Maßnahmen gehören damit zum späteren Beenden (releaseActions). ok = false: Es wartet kein
// späteres Beenden – dann gibt der Aufrufer die Maßnahmen selbst frei.
func (s *Store) supersedeClose(ctx context.Context, itemID int64) (ok bool, err error) {
	tag, err := s.db.Exec(ctx, `UPDATE sync_outbox o SET payload = o.payload || '{"superseded": true}'
		WHERE o.id = $1 AND EXISTS (SELECT 1 FROM sync_outbox c WHERE c.link_id = o.link_id AND c.kind = 'close'
		  AND c.id > o.id AND c.done_at IS NULL)`, itemID)
	if err != nil {
		return false, fmt.Errorf("abgleich: überholtes Beenden kennzeichnen: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// HasOpenFeedback nennt die Verknüpfungen, deren Beenden oder Wiederöffnen noch auf den
// Weg ins Fremdsystem wartet. Der hereinkommende Lauf fragt nur für Zeilen, deren
// Entscheidung Status oder Ende berührt (holdClose).
func (s *Store) HasOpenFeedback(ctx context.Context, linkIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(linkIDs) == 0 {
		return out, nil
	}
	rows, err := connOf(ctx, s.db).Query(ctx, `SELECT DISTINCT link_id::text FROM sync_outbox
		WHERE link_id = ANY($1::uuid[]) AND done_at IS NULL AND kind IN ('close', 'reopen')`, linkIDs)
	if err != nil {
		return nil, fmt.Errorf("abgleich: offene Rückmeldungen lesen: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("abgleich: offene Rückmeldungen lesen: %w", err)
		}
		out[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("abgleich: offene Rückmeldungen lesen: %w", err)
	}
	return out, nil
}

// foldAction hält eine Maßnahme zurück, deren Text der Lösungskommentar mitbringt: nur
// solange das Beenden wartet, zu dem sie gehört, und die Maßnahme noch nie (auch nicht
// vielleicht) gesendet wurde. Dazu gehört sie, wenn es das nächste Beenden NACH ihr in der
// Warteliste ist (Kennung): Nur dessen Freigabe (releaseActions) findet sie wieder. Ein
// Beenden vor ihr hält sie nie zurück.
func (s *Store) foldAction(ctx context.Context, itemID int64) (bool, error) {
	tag, err := s.db.Exec(ctx, `UPDATE sync_outbox o SET payload = o.payload || '{"folded": true}'
		WHERE o.id = $1 AND o.done_at IS NULL AND o.sending_at IS NULL
		  AND (SELECT c.done_at IS NULL FROM sync_outbox c WHERE c.link_id = o.link_id AND c.kind = 'close' AND c.id > o.id
		       ORDER BY c.id LIMIT 1) IS TRUE`, itemID)
	if err != nil {
		return false, fmt.Errorf("abgleich: maßnahme zurückhalten: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// actionSent: Steckt die Maßnahme itemID schon in einem Lösungskommentar, der nach ihr
// entstanden ist? Ein älterer gehört zu einem früheren Abschluss. Dazwischen muss ein
// Beenden liegen: Eine Maßnahme am schon erledigten Vorgang gehört zu keinem Abschluss,
// auch wenn der Lösungskommentar erst nach ihr eingestellt wurde.
func (s *Store) actionSent(ctx context.Context, itemID int64, text string) (bool, error) {
	// prevs: je Lösungskommentar der davor ("" = keiner), siehe foldsIntoClose.
	var sent, prevs []string
	err := s.db.QueryRow(ctx, `WITH o AS (SELECT id, link_id FROM sync_outbox WHERE id = $1),
		  res AS (SELECT r.id, COALESCE(r.payload->>'text', '') AS text,
		      COALESCE(lag(r.payload->>'text') OVER (ORDER BY r.id), '') AS prev
		    FROM sync_outbox r JOIN o ON r.link_id = o.link_id WHERE r.kind = 'comment' AND r.payload->>'resolving' = 'true'),
		  hit AS (SELECT res.* FROM res, o WHERE res.id > o.id AND EXISTS (SELECT 1 FROM sync_outbox c
		      WHERE c.link_id = o.link_id AND c.kind = 'close' AND c.id > o.id AND c.id < res.id))
		SELECT ARRAY(SELECT text FROM hit ORDER BY id), ARRAY(SELECT prev FROM hit ORDER BY id)`, itemID).Scan(&sent, &prevs)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("abgleich: lösungskommentare lesen: %w", err)
	}
	for i, r := range sent {
		if foldsIntoClose(text, r, prevs[i]) {
			return true, nil
		}
	}
	return false, nil
}

// releaseActions stellt die zu diesem Beenden zurückgehaltenen Maßnahmen wieder ein, die
// der Lösungskommentar mit dem Text resolving nicht enthält ("" = es gibt keinen), als
// gewöhnliche Kommentare. Zu diesem Beenden gehören die Einträge seit dem vorigen, das nicht
// überholt ist (supersedeClose: dessen Maßnahmen gehören zum späteren Beenden). Ohne die
// Angabe „Maßnahme“ werden sie nicht noch einmal zurückgehalten; eine Wiederholung findet
// nichts mehr. Sind Maßnahmen inzwischen ausgeschaltet, bleibt alles, wie es ist.
func (s *Store) releaseActions(ctx context.Context, q dbConn, linkID string, closeID int64, resolving string) error {
	fail := func(err error) error {
		return fmt.Errorf("abgleich: zurückgehaltene Maßnahmen einstellen: %w", err)
	}
	rows, err := q.Query(ctx, `SELECT o.id, COALESCE(o.payload->>'text', '') FROM sync_outbox o
		JOIN sync_links l ON l.id = o.link_id JOIN sync_profiles p ON p.id = l.profile_id AND p.feedback->>'actions' = 'true'
		WHERE o.link_id = $1::uuid AND o.kind = 'comment' AND o.payload->>'folded' = 'true' AND o.done_at IS NOT NULL AND o.sending_at IS NULL
		  AND o.id < $2 AND o.id > COALESCE((SELECT max(c.id) FROM sync_outbox c WHERE c.link_id = $1::uuid AND c.kind = 'close' AND c.id < $2
		      AND c.payload->>'superseded' IS DISTINCT FROM 'true'), 0)`,
		linkID, closeID)
	if err != nil {
		return fail(err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		var text string
		if err := rows.Scan(&id, &text); err != nil {
			return fail(err)
		}
		// Was irgendwo im Lösungskommentar steht, ist damit angekommen.
		if !foldsIntoClose(text, resolving, "") {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return fail(err)
	}
	if len(ids) == 0 {
		return nil
	}
	if _, err := q.Exec(ctx, `UPDATE sync_outbox SET payload = (payload - 'folded' - 'action') || '{"released": true}'::jsonb,
		done_at = NULL, last_error = '', next_try_at = now()
		WHERE id = ANY($1) AND payload->>'folded' = 'true'`, ids); err != nil {
		return fail(err)
	}
	return nil
}

// lastResolving ist der Text des jüngsten Lösungskommentars der Verknüpfung ("" = keiner).
func (s *Store) lastResolving(ctx context.Context, linkID string) (string, error) {
	var text string
	err := s.db.QueryRow(ctx, `SELECT COALESCE(payload->>'text', '') FROM sync_outbox
		WHERE link_id = $1::uuid AND kind = 'comment' AND payload->>'resolving' = 'true' ORDER BY id DESC LIMIT 1`, linkID).Scan(&text)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("abgleich: lösungskommentar lesen: %w", err)
	}
	return text, nil
}
