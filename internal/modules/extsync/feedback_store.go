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

// Rückmeldung ins Fremdsystem (0.82.107): was dafür in der eigenen Datenbank gelesen
// und gemerkt wird. Der Ablauf steht in feedback_out.go.

// Stand der Rückmeldung an der Verknüpfung (CloseState.Phase).
const (
	closeSending = "sending" // der Befehl geht jetzt hinaus, vielleicht ist er es schon
	closeWritten = "written" // steht im Fremdsystem
)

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
}

// FeedbackRecord liest, was das Beenden vom Vorgang braucht. Beendet ist er, solange
// closed_seen_at steht (Migration 251). Person:
//
//   - Ticket und Störung: jüngster Verlaufseintrag, der den Status auf gelöst oder
//     geschlossen setzt, ab der Erledigung (zehn Sekunden Luft davor). Ältere Einträge
//     gehören zu einem früheren Abschluss.
//   - Rüstzeit und Ordnung & Sauberkeit: wer zuletzt geändert hat. War das der Abgleich,
//     zählt der Verlauf des Beendens: Er ändert auch Rüstzeiten, die eine Person beendet hat.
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
	var auto bool
	err := s.db.QueryRow(ctx, `SELECT x.seen, x.at, x.resolution, x.who::text, x.label, x.auto, h.who::text
		FROM (SELECT r.id, r.closed_seen_at, `+cols+` FROM `+table+` r WHERE r.id = $1::uuid)
			AS x(id, seen, at, resolution, who, label, auto)
		LEFT JOIN LATERAL (SELECT rh.created_by AS who FROM record_history rh
			WHERE rh.ref_type = $2 AND rh.ref_id = x.id AND rh.field_name = 'status' AND rh.new_value = ANY($3::text[])
			  AND rh.created_at >= x.seen - interval '10 seconds'
			ORDER BY rh.created_at DESC, rh.id DESC LIMIT 1) h ON true`, id, historyRef(refType), final).
		Scan(&seen, &at, &rec.Resolution, &user, &label, &auto, &histUser)
	if err != nil {
		return FeedbackRecord{}, notFound(err, "vorgang für die Rückmeldung lesen")
	}
	if seen == nil {
		return rec, nil
	}
	rec.Closed, rec.ClosedAt = true, *seen
	if at != nil {
		rec.ClosedAt = *at
	}
	if user == nil || (*user == systemUser && histUser != nil) {
		user = histUser
	}
	if user != nil {
		rec.Actor.UserID = *user
		err := s.db.QueryRow(ctx, `SELECT TRIM(COALESCE(first_name, '') || ' ' || COALESCE(last_name, '')) FROM users WHERE id = $1::uuid`,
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
func (s *Store) BeginClose(ctx context.Context, linkID string, st CloseState) error {
	st.Phase = closeSending
	b, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("abgleich: rückmeldung merken: %w", err)
	}
	return s.execLink(ctx, "rückmeldung merken", `UPDATE sync_links SET close_state = $2::jsonb, updated_at = now() WHERE id = $1`, linkID, b)
}

// FinishClose hält das Beenden fest, sobald es im Fremdsystem steht – in EINER
// Transaktion: Stand „written“, die Ausgangswerte der geschriebenen Felder (feldweise,
// wie UpdateLinkWritten) und der Lösungskommentar in der Warteliste (nil = keiner). So
// gibt es je Abschluss genau einen: Ist derselbe Eintrag schon festgehalten, geschieht
// nichts. Leere st.Values: es bleiben die Werte aus BeginClose.
func (s *Store) FinishClose(ctx context.Context, linkID string, st CloseState, written map[string]string, comment *CommentPayload) error {
	fail := func(err error) error { return fmt.Errorf("abgleich: rückmeldung festhalten: %w", err) }
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var curState, curWritten []byte
	if err := tx.QueryRow(ctx, `SELECT close_state, written_values FROM sync_links WHERE id = $1 FOR UPDATE`, linkID).Scan(&curState, &curWritten); err != nil {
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
	st.Phase = closeWritten
	m, err := decodeMap(curWritten)
	if err != nil {
		return fail(err)
	}
	for k, v := range written {
		m[k] = v
	}
	b, err := json.Marshal(st)
	if err != nil {
		return fail(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE sync_links SET close_state = $2::jsonb, written_values = $3::jsonb, updated_at = now() WHERE id = $1`,
		linkID, b, encodeMap(m)); err != nil {
		return fail(err)
	}
	if comment != nil {
		c, err := json.Marshal(comment)
		if err != nil {
			return fail(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO sync_outbox (link_id, kind, payload) VALUES ($1, $2, $3::jsonb)`, linkID, KindComment, c); err != nil {
			return fail(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(err)
	}
	return nil
}

// ClearClose vergisst den Stand der Rückmeldung (wieder geöffnet, oder der Befehl ist
// sicher nicht angekommen).
func (s *Store) ClearClose(ctx context.Context, linkID string) error {
	return s.execLink(ctx, "rückmeldung zurücksetzen", `UPDATE sync_links SET close_state = NULL, updated_at = now() WHERE id = $1`, linkID)
}

// HasOpenFeedback nennt die Verknüpfungen, deren Beenden oder Wiederöffnen noch auf den
// Weg ins Fremdsystem wartet – eine Abfrage je Seite.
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
// solange ein Beenden derselben Verknüpfung wartet und die Maßnahme noch nie (auch
// nicht vielleicht) gesendet wurde.
func (s *Store) foldAction(ctx context.Context, itemID int64) (bool, error) {
	tag, err := s.db.Exec(ctx, `UPDATE sync_outbox o SET payload = o.payload || '{"folded": true}'
		WHERE o.id = $1 AND o.done_at IS NULL AND o.sending_at IS NULL
		  AND EXISTS (SELECT 1 FROM sync_outbox c WHERE c.link_id = o.link_id AND c.kind = 'close' AND c.done_at IS NULL)`, itemID)
	if err != nil {
		return false, fmt.Errorf("abgleich: maßnahme zurückhalten: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// releaseActions stellt die zu diesem Beenden zurückgehaltenen Maßnahmen wieder ein, als
// gewöhnliche Kommentare: Es gibt keinen Lösungskommentar, der sie enthält. Zu diesem
// Beenden gehören die Einträge seit dem vorigen. Ohne die Angabe „Maßnahme“ werden sie
// nicht noch einmal zurückgehalten; eine Wiederholung findet nichts mehr.
func (s *Store) releaseActions(ctx context.Context, linkID string, closeID int64) error {
	if _, err := s.db.Exec(ctx, `UPDATE sync_outbox SET payload = payload - 'folded' - 'action', done_at = NULL, last_error = '', next_try_at = now()
		WHERE link_id = $1::uuid AND kind = 'comment' AND payload->>'folded' = 'true' AND done_at IS NOT NULL AND sending_at IS NULL
		  AND id < $2 AND id > COALESCE((SELECT max(c.id) FROM sync_outbox c WHERE c.link_id = $1::uuid AND c.kind = 'close' AND c.id < $2), 0)`,
		linkID, closeID); err != nil {
		return fmt.Errorf("abgleich: zurückgehaltene Maßnahmen einstellen: %w", err)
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
