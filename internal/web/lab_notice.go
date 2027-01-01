package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// Labor: Nachrichten zum Ablauf eines Prüfauftrags. Der Schritt vermerkt die Nachricht in seiner Transaktion (lab_notices);
// verschickt wird nach dem Commit. Bricht der Versand ab, macht der Lauf der Auslöser weiter. Je Person wird vor dem Senden
// eingetragen, dass sie die Nachricht hat (lab_notice_sent): Niemand bekommt sie zweimal. Nachrichten gehen nur an Personen,
// die den Auftrag sehen dürfen; einzige Ausnahme ist die Antwort an den Antragsteller (ohne Verweis und ohne Anlage).

const (
	labNoticeWait  = time.Minute      // so lange gehört eine neue Nachricht dem Schritt, der sie vermerkt hat
	labNoticeLease = 10 * time.Minute // danach gilt ein begonnener Versand als abgebrochen
	labNoticeAge   = "7 days"         // Älteres wird nicht mehr nachgeholt
)

// labNoticeAdd vermerkt eine Nachricht (kind wie in Migration 741). actor bekommt sie selbst nicht.
func labNoticeAdd(ctx context.Context, tx pgx.Tx, order, kind, actor string) error {
	_, err := tx.Exec(ctx, `INSERT INTO lab_notices (order_id, kind, actor_id) VALUES ($1::uuid, $2, NULLIF($3,'')::uuid)`, order, kind, actor)
	return err
}

// labSent: je Art der Zusatz für die Meldung auf der Seite.
type labSent map[string]string

// Ask: Zusatz nach „Probe angefordert“.
func (s labSent) Ask() string {
	if text, ok := s["ask"]; ok {
		return text
	}
	return " – die Nachricht geht in Kürze hinaus"
}

type labNotice struct{ ID, Order, Kind, Actor string }

// labSendNotices verschickt die vermerkten Nachrichten eines Auftrags; order leer = alle liegengebliebenen (Lauf).
// Unabhängig von der Anfrage: Wer die Seite schließt, bricht den Versand nicht ab.
func (h *Handler) labSendNotices(order string) labSent {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out := labSent{}
	fail := func(err error, text string) { componentLog("labor").Error().Err(err).Msg(text) }
	if order == "" {
		if _, err := h.db.Exec(ctx, `DELETE FROM lab_notices WHERE created_at < NOW() - $1::text::interval`, labNoticeAge); err != nil {
			fail(err, "alte nachrichten entfernen")
		}
	}
	for range 200 {
		var n labNotice
		err := h.db.QueryRow(ctx, `UPDATE lab_notices SET started_at = NOW() WHERE id = (SELECT id FROM lab_notices
				WHERE CASE WHEN $1::text = '' THEN created_at < NOW() - make_interval(secs => $2::float8) ELSE order_id::text = $1::text END
					AND (started_at IS NULL OR started_at < NOW() - make_interval(secs => $3::float8))
				ORDER BY created_at, id LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING id::text, order_id::text, kind, COALESCE(actor_id::text, '')`, order, labNoticeWait.Seconds(), labNoticeLease.Seconds()).
			Scan(&n.ID, &n.Order, &n.Kind, &n.Actor)
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			fail(err, "nachrichten laden")
			break
		}
		text, err := h.labNoticeSend(ctx, n)
		if err != nil { // bleibt liegen, der Lauf versucht es nach der Frist noch einmal
			fail(err, "nachricht verschicken")
			continue
		}
		out[n.Kind] = text
	}
	return out
}

// labNoticeSend verschickt eine Nachricht, schreibt den Verlauf und streicht den Vermerk. Was sich inzwischen erledigt hat
// (Probe schon da, Ergebnis wieder offen), fällt weg.
func (h *Handler) labNoticeSend(ctx context.Context, n labNotice) (string, error) {
	f, err := loadLabFlow(ctx, h.db, n.Order)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil // gelöscht, samt Vermerk
	}
	if err != nil {
		return "", err
	}
	head := joinSub(f.Number, f.Title)
	var to labTarget
	var extra []string
	var text string
	tail := func(*http.Request) (string, error) { return "", nil } // was nicht jeder Empfänger sehen darf
	valid := true
	switch n.Kind {
	case "applied":
		valid = f.Status == "applied"
		to, text = labTarget{Group: f.LabGroup}, "Prüfung beantragt: "+head+labLine(f.Reason)+"\nBitte im Labor annehmen oder ablehnen."
	case "accepted":
		extra, text = []string{f.AppliedBy}, "Dein Antrag ist angenommen: "+head
	case "declined":
		valid = f.Status == "rejected"
		extra, text = []string{f.AppliedBy}, "Prüfung abgelehnt: "+head+labLine("Grund: "+f.RejectReason)
	case "ask":
		valid = f.Status == "requested"
		if to = f.Sample; to.Empty() { // niemand festgelegt: wenigstens das Labor weiß davon
			to = labTarget{Group: f.LabGroup}
		}
		text = "Probe angefordert: " + head
		tail = func(r *http.Request) (string, error) {
			reason, err := h.labReasonFor(r, f)
			return labLine(reason) + "\nBitte die Probe ins Labor bringen und im Auftrag „Probe geliefert“ melden.", err
		}
	case "delivered":
		valid = f.Status == "delivered"
		to, text = labTarget{Group: f.LabGroup}, "Probe geliefert: "+head+"\nDie Prüfung kann beginnen."
	case "nok":
		valid = f.Status == "done" && f.Result == "nok"
		to, text = labTarget{Group: f.LabGroup}, "Prüfung n.i.O.: "+head
		var open []string // laufende Nachprüfungen der Reihe: nur, wer eine davon sehen darf, erfährt davon
		if f.RecheckOpen {
			if open, err = h.labFamilyOpen(ctx, n.Order); err != nil {
				return "", err
			}
		}
		tail = func(r *http.Request) (string, error) {
			if slices.ContainsFunc(open, func(id string) bool { return h.labCan(r, permLabView, id) }) {
				return "\nEine Nachprüfung ist angefordert.", nil
			}
			return "", nil
		}
		if f.InfraID != "" && valid {
			var resp string
			if err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) (err error) {
				resp, err = nokAssignee(ctx, tx, f.InfraID)
				return err
			}); err != nil {
				return "", err
			}
			extra = append(extra, resp)
		}
	}
	if !valid {
		_, err := h.db.Exec(ctx, `DELETE FROM lab_notices WHERE id = $1::uuid`, n.ID)
		return "", err
	}
	if err := h.labNotify(ctx, n, f, to, extra, text, tail); err != nil {
		return "", err
	}
	var count int
	if err := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM lab_notice_sent WHERE notice_id = $1::uuid`, n.ID).Scan(&count); err != nil {
		return "", err
	}
	action, hist, page := "", "", ""
	switch n.Kind {
	case "applied":
		if count == 0 {
			page = ". Am Prüfplan ist keine Laborgruppe erreichbar – bitte dem Labor selbst Bescheid geben"
		}
	case "nok":
		action, hist = "notified", "n.i.O. gemeldet"
	case "ask":
		action, hist = "requested", "Probe angefordert"
		name := h.labTargetName(ctx, "de", f.Sample)
		switch {
		case f.Sample.Empty():
			page = " – es ist niemand festgelegt, der die Probe bringt. Bitte selbst Bescheid geben"
		case count == 0:
			page = " – niemand aus „" + name + "“ kann den Auftrag sehen, es ging keine Nachricht hinaus"
		default:
			page = fmt.Sprintf(" bei %s (%d Personen benachrichtigt)", name, count)
		}
		if name != "" {
			hist += " bei " + name
		}
	}
	return page, pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM lab_notices WHERE id = $1::uuid`, n.ID)
		if err != nil || tag.RowsAffected() == 0 || action == "" {
			return err
		}
		return writeHistory(ctx, tx, labOrderRef, n.Order, action, "", "", "", fmt.Sprintf("%s (%d Personen benachrichtigt)", hist, count), n.Actor)
	})
}

// labFamilyOpen: die offenen anderen Aufträge derselben Reihe.
func (h *Handler) labFamilyOpen(ctx context.Context, id string) ([]string, error) {
	rows, err := h.db.Query(ctx, `SELECT x.id::text FROM lab_orders o JOIN lab_orders x ON `+labFamilySQL("o", "x")+`
		WHERE o.id = $1::uuid AND x.status NOT IN ('done', 'rejected')`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// labNotify schickt text (samt tail für diesen Empfänger, Anlage und Verweis) an die Mitglieder von to und an extra – nur an aktive Personen, die den
// Auftrag sehen dürfen, nie an die handelnde. Den Namen der Anlage bekommt nur, wer die Anlage sieht. Der Antragsteller
// erfährt Annahme und Ablehnung seines Antrags immer; ohne Recht am Auftrag nur diesen Text.
func (h *Handler) labNotify(ctx context.Context, n labNotice, f labFlowRec, to labTarget, extra []string, text string, tail func(*http.Request) (string, error)) error {
	ids, err := labTargetMembers(ctx, h.db, to)
	if err != nil {
		return err
	}
	infra := ""
	if f.InfraID != "" {
		if err := h.db.QueryRow(ctx, `SELECT name FROM infrastructure WHERE id = $1::uuid`, f.InfraID).Scan(&infra); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	answer := n.Kind == "accepted" || n.Kind == "declined"
	for _, uid := range uniqueStrings(append(slices.Clone(ids), extra...)) {
		if uid == "" || uid == n.Actor {
			continue
		}
		r, ok := h.toolingAsUser(ctx, uid)
		if !ok {
			continue
		}
		body := text
		switch {
		case h.labCan(r, permLabView, n.Order):
			more, err := tail(r)
			if err != nil {
				return err
			}
			body += more
			if infra != "" && h.canViewRec(r, "infrastructure", f.InfraID) {
				body += "\nAnlage: " + infra
			}
			body += "\n/lab/" + n.Order
		case !answer || uid != f.AppliedBy:
			continue
		}
		tag, err := h.db.Exec(ctx, `INSERT INTO lab_notice_sent (notice_id, user_id) SELECT $1::uuid, u.id FROM users u
			WHERE u.id = $2::uuid AND u.active AND NOT u.is_bot ON CONFLICT DO NOTHING`, n.ID, uid)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			h.systemNotify(ctx, []string{uid}, body)
		}
	}
	return nil
}
