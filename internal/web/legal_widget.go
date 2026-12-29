package web

import (
	"context"
	"net/http"
	"strconv"
	"time"
)

// loadListLegal: Widget „Rechtskataster“ – zuerst fällige betriebliche Pflichten und Prüfpflichten nach Frist (Sicht wie an der Anlage), dann
// Vorschriften mit offenem Vorschlag oder Pflichten nach einer Änderung, zuletzt immer die Zahl der noch nicht bewerteten.
func loadListLegal(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permLegalView+"|"+permLegalEdit)
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	sight, err := h.companySightFor(r)
	if err != nil {
		return nil, err
	}
	seen, args := sight.duties("ld", 1)
	rows, err := h.db.Query(ctx, `SELECT s.id::text, s.title, s.citation, x.open, x.duties
		FROM legal_sources s CROSS JOIN LATERAL (SELECT
			EXISTS (SELECT 1 FROM legal_proposals p WHERE p.source_id = s.id AND p.status = 'open') AS open,
			(SELECT count(*) FROM legal_duties ld WHERE ld.source_id = s.id AND ld.ended_at IS NULL AND `+legalDutyChangedSQL+` AND `+seen+`) AS duties) x
		WHERE x.open OR x.duties > 0 ORDER BY s.title LIMIT `+strconv.Itoa(widgetRows), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	lang := ctxLang(ctx)
	var out []listItem
	for rows.Next() {
		var id, title, citation string
		var open bool
		var duties int
		if err := rows.Scan(&id, &title, &citation, &open, &duties); err != nil {
			return nil, err
		}
		it := listItem{Icon: "ti-scale", Title: title, Sub: citation, URL: legalURL + "?id=" + id, Badge: tr(lang, "Vorschlag offen"), BadgeClass: "b-amber"}
		if duties > 0 {
			it.Badge = tr(lang, "Pflicht prüfen") + ": " + strconv.Itoa(duties)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	due, err := h.legalDueItems(r, lang)
	if err != nil {
		return nil, err
	}
	company, err := h.companyDueItems(r, lang)
	if err != nil {
		return nil, err
	}
	out = append(mergeDue(company, due), out...)
	var unrated int
	if err := h.db.QueryRow(ctx, `SELECT count(*) FROM legal_sources WHERE applies = 'open'`).Scan(&unrated); err != nil {
		return nil, err
	}
	if unrated == 0 {
		return out[:min(len(out), widgetRows)], nil
	}
	return append(out[:min(len(out), widgetRows-1)], listItem{Icon: "ti-help-circle", Title: tr(lang, "Vorschriften noch nicht bewertet"),
		URL: legalURL + "?gilt=open", Badge: strconv.Itoa(unrated), BadgeClass: "b-gray"}), nil
}

// legalDueItems: überfällige und bald fällige Prüfpflichten mit Verknüpfung zum Kataster; es zählt der Ortstag.
func (h *Handler) legalDueItems(r *http.Request, lang string) ([]dueListItem, error) {
	cond, args, ok := h.obligationSight(r, "o", 1)
	if !ok {
		return nil, nil
	}
	rows, err := h.db.Query(r.Context(), `SELECT o.infrastructure_id::text, COALESCE(i.name, ''), o.title, o.next_due, o.next_due < $1::date
		FROM infra_obligations o JOIN infrastructure i ON i.id = o.infrastructure_id
		WHERE o.legal_duty_id IS NOT NULL AND o.next_due - o.remind_days <= $1::date AND i.active AND `+obligationNotSuperseded("o")+` AND `+cond+`
		ORDER BY o.next_due, o.title LIMIT `+strconv.Itoa(widgetRows), append([]any{listToday().Format("2006-01-02")}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []dueListItem
	for rows.Next() {
		var infra, plant, title string
		var due time.Time
		var overdue bool
		if err := rows.Scan(&infra, &plant, &title, &due, &overdue); err != nil {
			return nil, err
		}
		it := listItem{Icon: "ti-clipboard-check", Title: title, Sub: plant, URL: "/infrastructure/" + infra + "?tab=checks", Badge: due.Format("02.01.2006"), BadgeClass: "b-amber"}
		if overdue {
			it.BadgeClass = "b-red"
		}
		out = append(out, dueListItem{it, due.Format(dayISO)})
	}
	return out, rows.Err()
}
