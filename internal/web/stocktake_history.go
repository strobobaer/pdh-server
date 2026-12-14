package web

// Zählliste als Nachweis (Inventur Paket A, B4 und B6): je Zeile der Verlauf aller Zähleingaben und
// der Wert, je Lagerort und gesamt die Summen, darunter der Verlauf der Inventur.

import (
	"context"
	"slices"
	"strings"
	"time"

	"pdh/internal/modules/inventory"
)

// stocktakeEntry: eine Zähleingabe zu einer Zeile.
type stocktakeEntry struct {
	Text    string // „3 – Anna Muster, 03.12. 14:05“
	Recount bool   // nach der ersten Eingabe
	Changed bool   // andere Menge als davor
}

// stocktakeEvent: ein Eintrag im Verlauf der Inventur.
type stocktakeEvent struct {
	At, Who, What, Note string
	at                  time.Time
}

// stocktakeSumText: Summen eines Lagerorts bzw. der ganzen Inventur.
type stocktakeSum struct {
	ist, diff float64
	priced    int
	noPrice   int
}

func (s stocktakeSum) text(lang string) string {
	if s.priced == 0 && s.noPrice == 0 {
		return ""
	}
	var p []string
	if s.priced > 0 {
		p = append(p, tr(lang, "Wert gezählt %s", formatEuro(s.ist)), tr(lang, "Differenz %s", formatEuro(s.diff)))
	}
	if s.noPrice > 0 {
		p = append(p, tr(lang, "%d ohne Preis", s.noPrice))
	}
	return strings.Join(p, " · ")
}

// stocktakeValues ergänzt die Zählliste um Werte und den Verlauf je Zeile. Preis: nach dem Buchen
// der festgehaltene, solange offen der heutige Stammpreis. Abgebrochene Inventuren haben keinen Wert.
func (h *Handler) stocktakeValues(ctx context.Context, sessionID string, status inventory.StocktakeStatus, v *stocktakeView) error {
	lang := v.Lang
	rows, err := h.db.Query(ctx, `
		SELECT i.id::text, i.expected_qty::float8, i.counted_qty::float8,
		       CASE WHEN s.status::text = 'open' THEN CASE WHEN p.price > 0 THEN p.price END ELSE i.unit_price END::float8
		  FROM inventory_session_items i
		  JOIN inventory_sessions s ON s.id = i.session_id
		  LEFT JOIN spare_parts p ON p.id = i.part_id
		 WHERE i.session_id = $1::uuid AND i.part_id IS NOT NULL`, sessionID)
	if err != nil {
		return err
	}
	defer rows.Close()
	type value struct {
		expected       float64
		counted, price *float64
	}
	values := map[string]value{}
	for rows.Next() {
		var id string
		var x value
		if err := rows.Scan(&id, &x.expected, &x.counted, &x.price); err != nil {
			return err
		}
		values[id] = x
	}
	if err := rows.Err(); err != nil {
		return err
	}

	entries, err := h.db.Query(ctx, `
		SELECT e.item_id::text, e.counted_qty::float8, COALESCE(NULLIF(btrim(concat_ws(' ', u.first_name, u.last_name)), ''), u.username, ''), e.counted_at
		  FROM inventory_count_entries e LEFT JOIN users u ON u.id = e.counted_by
		 WHERE e.session_id = $1::uuid ORDER BY e.counted_at, e.id`, sessionID)
	if err != nil {
		return err
	}
	defer entries.Close()
	history := map[string][]stocktakeEntry{}
	last := map[string]float64{}
	for entries.Next() {
		var id, who string
		var qty float64
		var at time.Time
		if err := entries.Scan(&id, &qty, &who, &at); err != nil {
			return err
		}
		text := formatQty(qty) + " – "
		if who != "" {
			text += who + ", "
		}
		before, seen := last[id]
		history[id] = append(history[id], stocktakeEntry{Text: text + at.In(workLocation).Format("02.01. 15:04"),
			Recount: seen, Changed: seen && before != qty})
		last[id] = qty
	}
	if err := entries.Err(); err != nil {
		return err
	}

	var total stocktakeSum
	for g := range v.Groups {
		var sum stocktakeSum
		for i := range v.Groups[g].Rows {
			row := &v.Groups[g].Rows[i]
			row.History = history[row.ID]
			x, ok := values[row.ID]
			if !ok || status == inventory.StocktakeCancelled || row.Hidden {
				continue
			}
			if x.price == nil {
				if x.counted != nil && (*x.counted != x.expected || *x.counted != 0) {
					sum.noPrice++
					total.noPrice++
					row.Value = tr(lang, "ohne Preis")
				}
				continue
			}
			row.Value = tr(lang, "Preis %s", formatEuro(*x.price))
			if x.counted == nil {
				continue
			}
			ist, diff := *x.counted**x.price, (*x.counted-x.expected)**x.price
			row.Value += " · " + tr(lang, "Wert %s", formatEuro(ist))
			if diff != 0 {
				row.Value += " · " + tr(lang, "Differenz %s", formatEuro(diff))
			}
			for _, s := range []*stocktakeSum{&sum, &total} {
				s.ist, s.diff, s.priced = s.ist+ist, s.diff+diff, s.priced+1
			}
		}
		v.Groups[g].Sum = sum.text(lang)
	}
	v.Value = total.text(lang)
	return nil
}

// stocktakeHistory: Verlauf der Inventur; die Zähleingaben je Person zusammengefasst.
func (h *Handler) stocktakeHistory(ctx context.Context, lang, sessionID string) ([]stocktakeEvent, error) {
	const name = `COALESCE(NULLIF(btrim(concat_ws(' ', u.first_name, u.last_name)), ''), u.username, '')`
	stamp := func(t time.Time) string { return t.In(workLocation).Format(stocktakeTime) }
	var out []stocktakeEvent
	rows, err := h.db.Query(ctx, `SELECT e.kind, e.created_at, `+name+`, COALESCE(e.reason, ''), COALESCE(e.details->>'doc', '')
		  FROM inventory_session_events e LEFT JOIN users u ON u.id = e.user_id
		 WHERE e.session_id = $1::uuid AND e.kind <> 'counted' ORDER BY e.created_at, e.id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	labels := map[string]string{"created": "angelegt", "item_added": "Teil ergänzt", "confirmed": "Zählung bestätigt",
		"booked_unconfirmed": "ohne alle Bestätigungen gebucht", "booked": "gebucht", "cancelled": "abgebrochen",
		"reversed": "storniert", stocktakePrinted: "Original ausgegeben"}
	docs := map[string]string{stocktakeDocProtocol: "Protokoll", stocktakeDocReversal: "Storno-Nachtrag", stocktakeDocSigned: "unterschriebener Scan"}
	for rows.Next() {
		var kind, who, reason, doc string
		var at time.Time
		if err := rows.Scan(&kind, &at, &who, &reason, &doc); err != nil {
			return nil, err
		}
		what := kind
		if l := labels[kind]; l != "" {
			what = tr(lang, l)
		}
		if l := docs[doc]; l != "" {
			what += ": " + tr(lang, l)
		}
		out = append(out, stocktakeEvent{At: stamp(at), Who: who, What: what, Note: reason, at: at})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	counted, err := h.db.Query(ctx, `SELECT `+name+`, min(e.counted_at), max(e.counted_at), count(*)::int
		  FROM inventory_count_entries e LEFT JOIN users u ON u.id = e.counted_by
		 WHERE e.session_id = $1::uuid GROUP BY e.counted_by, u.first_name, u.last_name, u.username`, sessionID)
	if err != nil {
		return nil, err
	}
	defer counted.Close()
	for counted.Next() {
		var who string
		var from, to time.Time
		var n int
		if err := counted.Scan(&who, &from, &to, &n); err != nil {
			return nil, err
		}
		x := stocktakeEvent{At: stamp(from), Who: who, What: tr(lang, "gezählt (%d Eingaben)", n), at: from}
		if stamp(to) != x.At {
			x.Note = tr(lang, "zuletzt %s", stamp(to))
		}
		out = append(out, x)
	}
	if err := counted.Err(); err != nil {
		return nil, err
	}
	files, err := h.db.Query(ctx, `SELECT COALESCE(a.doc_kind, ''), a.created_at, `+name+`
		  FROM attachments a LEFT JOIN users u ON u.id = a.created_by
		 WHERE a.ref_type = $1 AND a.ref_id = $2::uuid`, refStocktake, sessionID)
	if err != nil {
		return nil, err
	}
	defer files.Close()
	for files.Next() {
		var doc, who string
		var at time.Time
		if err := files.Scan(&doc, &at, &who); err != nil {
			return nil, err
		}
		what := tr(lang, "Unterlage abgelegt")
		if l := docs[doc]; l != "" {
			what += ": " + tr(lang, l)
		}
		out = append(out, stocktakeEvent{At: stamp(at), Who: who, What: what, at: at})
	}
	if err := files.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(a, b stocktakeEvent) int { return a.at.Compare(b.at) })
	return out, nil
}

// stocktakeSigned: hängt ein unterschriebener Scan an der Inventur?
func (h *Handler) stocktakeSigned(ctx context.Context, sessionID string) (ok bool, err error) {
	err = h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid AND doc_kind = $3)`,
		refStocktake, sessionID, stocktakeDocSigned).Scan(&ok)
	return ok, err
}
