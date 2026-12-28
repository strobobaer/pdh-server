package web

// Hinweis „Wiedervorlage fällig“: stündlich, einmal je Termin (Spalte wait_notified), nur im
// PDH (Direktnachricht), nicht am Spiegel und nicht in der Wartung. Wer ihn bekommt, steht
// allein in waitRecipients.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/assignees"
)

const (
	waitJobEvery = time.Hour
	waitJobBatch = 500
)

// StartWaitReminders: erster Lauf kurz nach dem Start, danach stündlich.
func (h *Handler) StartWaitReminders(ctx context.Context) {
	if h.db == nil {
		return
	}
	go func() {
		t := time.NewTimer(2 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				runCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				h.waitTick(runCtx)
				cancel()
				t.Reset(waitJobEvery)
			}
		}
	}()
}

// waitTick: ein Lauf; am Spiegel und in der Wartung ausgelassen.
func (h *Handler) waitTick(ctx context.Context) {
	if !h.maintSkip("wiedervorlage") {
		h.waitNotifyDue(ctx)
	}
}

// waitRecipients: alle Zuständigen, sonst die verantwortliche Person, sonst
// die Gruppe – nur aktive Personen. Einzige Stelle für „wen erinnert die Wiedervorlage“.
func (h *Handler) waitRecipients(ctx context.Context, kind, id string) ([]string, error) {
	k, ok := workKinds[kind]
	if !ok || !waitKinds[kind] {
		return nil, nil
	}
	assigned := `SELECT x.assigned_to FROM ` + k.Table + ` x WHERE x.id = $1::uuid`
	if assignees.Supported(kind) { // Aufgabe, Ticket, Störung, Wartung: alle Zuständigen (kind ist eine feste Art)
		assigned = `SELECT a.user_id FROM record_assignees a WHERE a.ref_type = '` + assignees.Ref(kind) + `' AND a.ref_id = $1::uuid`
	}
	for _, who := range []string{
		assigned,
		`SELECT x.responsible_to FROM ` + k.Table + ` x WHERE x.id = $1::uuid`,
		`SELECT m.user_id FROM ` + k.Table + ` x JOIN user_group_members m ON m.group_id = x.assigned_group_id WHERE x.id = $1::uuid`,
	} {
		rows, err := h.db.Query(ctx, `SELECT id::text FROM users WHERE active AND NOT is_bot AND NOT is_system_user AND id IN (`+who+`)`, id)
		if err != nil {
			return nil, err
		}
		var ids []string
		for rows.Next() {
			var uid string
			if err := rows.Scan(&uid); err != nil {
				rows.Close()
				return nil, err
			}
			ids = append(ids, uid)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if len(ids) > 0 {
			return ids, nil
		}
	}
	return nil, nil
}

type waitDueRecord struct{ id, title, reason string }

// waitNotifyDue: alle erreichten Termine, zu denen noch kein Hinweis ging.
func (h *Handler) waitNotifyDue(ctx context.Context) {
	log := componentLog("wiedervorlage")
	for _, kind := range []string{"fault", "ticket", "task", "maintenance"} {
		k := workKinds[kind]
		rows, err := h.db.Query(ctx, `SELECT id::text, title, COALESCE(wait_reason, '') FROM `+k.Table+`
			WHERE status::text = 'pending' AND archived_at IS NULL AND wait_until <= $1::date
			  AND wait_notified IS DISTINCT FROM wait_until ORDER BY wait_until, id LIMIT $2`, localDate(time.Now()), waitJobBatch)
		if err != nil {
			log.Warn().Err(err).Str("art", kind).Msg("fällige wiedervorlagen lesen")
			continue
		}
		var due []waitDueRecord
		for rows.Next() {
			var d waitDueRecord
			if rows.Scan(&d.id, &d.title, &d.reason) == nil {
				due = append(due, d)
			}
		}
		rows.Close()
		for _, d := range due {
			to, err := h.waitRecipients(ctx, kind, d.id)
			if err != nil {
				log.Warn().Err(err).Str("art", kind).Str("id", d.id).Msg("empfänger lesen")
				continue // nächster Lauf
			}
			// Sicht bei Anlagen im Bau vor dem Vormerken: ein Ladefehler verliert keinen Hinweis
			to, err = h.constructionRecipientsErr(ctx, historyRef(kind), d.id, to)
			if err != nil {
				log.Warn().Err(err).Str("art", kind).Str("id", d.id).Msg("empfänger bei anlagen im bau")
				continue // nächster Lauf
			}
			claimed, err := h.waitClaim(ctx, k.Table, d.id)
			if err != nil {
				log.Warn().Err(err).Str("art", kind).Str("id", d.id).Msg("hinweis vormerken")
				continue
			}
			if !claimed {
				continue
			}
			if len(to) == 0 {
				continue // niemand zugewiesen: nur die Marke
			}
			body := fmt.Sprintf("⌛ Wiedervorlage fällig: %s **%s**", k.Label, d.title)
			if d.reason != "" {
				body += " – " + d.reason
			}
			h.systemNotify(ctx, to, body+"\n"+k.Detail+d.id)
			h.messengerNotify(ctx, msgEvDue, historyRef(kind), d.id, localDate(time.Now()).Format("2006-01-02"), to)
		}
	}
}

// waitClaim merkt den Hinweis zum jetzigen Termin vor (still, ohne Änderungshinweis);
// false, wenn ein anderer Lauf schneller war oder sich der Termin geändert hat.
func (h *Handler) waitClaim(ctx context.Context, table, id string) (bool, error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('pdh.sync_silent', '1', true)`); err != nil {
		return false, err
	}
	var got string
	err = tx.QueryRow(ctx, `UPDATE `+table+` SET wait_notified = wait_until
		WHERE id = $1::uuid AND status::text = 'pending' AND archived_at IS NULL AND wait_until <= $2::date
		  AND wait_notified IS DISTINCT FROM wait_until RETURNING id::text`, id, localDate(time.Now())).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}
