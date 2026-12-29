package web

// Betriebliche Pflichten: Hinweis an neue Zuständige und Erinnerung vor der Frist, im Takt der Prüfpflichten
// (infra_obligations.go) – je Frist einmal im Vorlauf und einmal nach Ablauf, auch bei mehreren Servern.

import (
	"context"
	"fmt"
	"strings"

	"pdh/internal/core/assignees"
)

func (h *Handler) companyLink(id string) string {
	return strings.TrimRight(strings.TrimSpace(h.mailConfig().PublicURL), "/") + companyURL + "/" + id // ohne Eintrag: relativer Link
}

func (h *Handler) companyAssignedText(ctx context.Context, id string) string {
	name := "eine betriebliche Pflicht"
	var title, due string
	if err := h.db.QueryRow(ctx, `SELECT title, COALESCE(to_char(next_due, 'DD.MM.YYYY'), '') FROM legal_duties WHERE id = $1::uuid`, id).Scan(&title, &due); err == nil {
		name = "Betriebliche Pflicht „" + title + "“"
		if due != "" {
			name += ", fällig am " + due
		}
	}
	return "Du bist jetzt zuständig: " + name + ".\n" + h.companyLink(id)
}

// runCompanyReminders erinnert die Zuständigen, ohne Zuständige die Administratoren.
func (h *Handler) runCompanyReminders(ctx context.Context) (int, error) {
	today := listToday()
	rows, err := h.db.Query(ctx, legalDutySelect+` WHERE ld.scope = 'company' AND ld.ended_at IS NULL AND ld.next_due - ld.remind_days <= $1::date
		AND (CASE WHEN ld.next_due < $1::date THEN ld.overdue_reminded_due ELSE ld.reminded_due END) IS DISTINCT FROM ld.next_due
		ORDER BY ld.next_due, ld.id`, today.Format(dayISO))
	if err != nil {
		return 0, err
	}
	var list []legalDuty
	for rows.Next() {
		d, err := scanLegalDuty(rows)
		if err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	sent := 0
	for _, d := range list {
		// Empfänger zuerst: ohne Empfänger bleibt die Erinnerung offen und kommt im nächsten Lauf
		to, err := h.companyRecipients(ctx, d)
		if err != nil {
			return sent, err
		}
		if len(to) == 0 {
			continue
		}
		col, state := "reminded_due", d.DueState()
		if state == "overdue" {
			col = "overdue_reminded_due"
		}
		tag, err := h.db.Exec(ctx, `UPDATE legal_duties SET `+col+` = next_due
			WHERE id = $1::uuid AND ended_at IS NULL AND next_due = $2::date AND `+col+` IS DISTINCT FROM next_due`, d.ID, d.DueISO)
		if err != nil {
			return sent, err
		}
		if tag.RowsAffected() == 0 { // inzwischen erledigt, geändert oder vom anderen Server erinnert
			continue
		}
		h.systemNotify(ctx, to, companyReminderText(d)+"\n"+h.companyLink(d.ID))
		h.messengerNotify(ctx, msgEvDue, "", "", "legal_duty:"+d.ID+":"+state+":"+d.DueISO, to)
		sent++
	}
	return sent, nil
}

// companyRecipients: aktive Zuständige; gibt es keine, die Administratoren.
func (h *Handler) companyRecipients(ctx context.Context, d legalDuty) ([]string, error) {
	rows, err := h.db.Query(ctx, `SELECT id::text FROM users u WHERE u.active AND NOT u.is_bot AND EXISTS (SELECT 1 FROM record_assignees ra
		WHERE ra.ref_type = $1 AND ra.ref_id = $2::uuid AND ra.user_id = u.id)`, assignees.LegalDuty, d.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var to []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		to = append(to, id)
	}
	if err := rows.Err(); err != nil || len(to) > 0 {
		return to, err
	}
	return h.adminIDs(ctx), nil
}

func companyReminderText(d legalDuty) string {
	_, days := d.dueState()
	when := "ist heute fällig"
	switch {
	case days < 0:
		when = "ist seit " + d.DueText() + " überfällig"
	case days > 0:
		when = fmt.Sprintf("ist in %d Tagen fällig (%s)", days, d.DueText())
	}
	text := "🔔 " + d.KindLabel() + " „" + d.Title + "“ " + when + "."
	if d.WorkDay != "" {
		text += "\nArbeitstag davor: " + d.WorkDay
	}
	return text + "\nGrundlage: " + joinSub(d.SourceTitle, d.Paragraph)
}
