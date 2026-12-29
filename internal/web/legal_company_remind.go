package web

// Betriebliche Pflichten: Hinweis an neue Zuständige und Erinnerung vor der Frist, im Takt der Prüfpflichten
// (infra_obligations.go) – je Frist einmal im Vorlauf und einmal nach Ablauf, auch bei mehreren Servern.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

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

// companyRemindCond: laufende Pflicht im Vorlauf oder überfällig, an diese Frist noch nicht erinnert ($1 = heute).
const companyRemindCond = `ld.scope = 'company' AND ld.ended_at IS NULL AND ld.next_due - ld.remind_days <= $1::date
	AND (CASE WHEN ld.next_due < $1::date THEN ld.overdue_reminded_due ELSE ld.reminded_due END) IS DISTINCT FROM ld.next_due`

// runCompanyReminders erinnert die Zuständigen, ohne Zuständige die Administratoren.
func (h *Handler) runCompanyReminders(ctx context.Context) (int, error) {
	today := listToday().Format(dayISO)
	rows, err := h.db.Query(ctx, `SELECT ld.id::text FROM legal_duties ld WHERE `+companyRemindCond+` ORDER BY ld.next_due, ld.id`, today)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	admins := h.adminIDs(ctx)
	sent := 0
	for _, id := range ids {
		d, to, err := h.claimCompanyReminder(ctx, id, today, admins)
		if err != nil {
			return sent, err
		}
		if len(to) == 0 {
			continue
		}
		h.systemNotify(ctx, to, companyReminderText(d)+"\n"+h.companyLink(d.ID))
		h.messengerNotify(ctx, msgEvDue, "", "", "legal_duty:"+d.ID+":"+d.DueState()+":"+d.DueISO, to)
		sent++
	}
	return sent, nil
}

// claimCompanyReminder sperrt die Pflicht, liest sie samt Empfängern neu und merkt sich die Erinnerung. Ohne Empfänger ist
// nichts zu senden: inzwischen erledigt, geändert, vom anderen Server erinnert – oder es gibt niemanden, dann bleibt sie offen.
func (h *Handler) claimCompanyReminder(ctx context.Context, id, today string, admins []string) (d legalDuty, to []string, err error) {
	err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		var one int
		err := tx.QueryRow(ctx, `SELECT 1 FROM legal_duties ld WHERE ld.id = $2::uuid AND `+companyRemindCond+` FOR UPDATE`, today, id).Scan(&one)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// neue Anweisung nach der Sperre: sieht auch einen eben gespeicherten Wechsel der Zuständigen
		if d, err = scanLegalDuty(tx.QueryRow(ctx, legalDutySelect+` WHERE ld.id = $1::uuid`, id)); err != nil {
			return err
		}
		if to, err = assignees.Active(ctx, tx, companyRef, id); err != nil {
			return err
		}
		if len(to) == 0 {
			to = admins
		}
		if len(to) == 0 {
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE legal_duties SET reminded_due = CASE WHEN $2::bool THEN reminded_due ELSE next_due END,
			overdue_reminded_due = CASE WHEN $2::bool THEN next_due ELSE overdue_reminded_due END WHERE id = $1::uuid`, id, d.DueState() == "overdue")
		return err
	})
	if err != nil {
		to = nil
	}
	return d, to, err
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
