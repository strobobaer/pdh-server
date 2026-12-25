package web

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Monatsauswertung der Zeitbuchungen (GET /time?export=monat): Stunden je Monat, Mitarbeiter und
// Kostenstelle als CSV. Filter und Sicht sind die der Liste (listWhere); gezählt wird wie in der
// Summe (timeSums): beendete und bestätigte Buchungen. Die Kostenstelle folgt derselben Regel wie
// Filter und Kostenstellen-Seite (timeCostCenterSQL, time_costcenter.go). Der Monat ist der des Beginns in Ortszeit.

const timeNoCostCenter = "ohne Kostenstelle"

// timeMonthEntry: eine zählende Buchung.
type timeMonthEntry struct {
	userID, name, personnel string
	ccID, ccNumber, ccName  string // ccID "" = ohne Kostenstelle
	started                 time.Time
	minutes                 int
	split                   timeSplit
}

var timeMonthHead = []string{"Monat", "Mitarbeiter", "Personalnummer", "Kostenstelle", "Bezeichnung", "Stunden",
	"Während Produktion", "Produktionsfrei", "Gewertet"}

// decimalHours: Minuten als Stunden mit Komma und zwei Stellen (kaufmännisch gerundet).
func decimalHours(min int) string {
	c := (min*100 + 30) / 60
	return fmt.Sprintf("%d,%02d", c/100, c%100)
}

// timeMonthRecords fasst die Buchungen zusammen. entries kommen in der Reihenfolge Mitarbeiter,
// Kostenstelle (ohne zuletzt); die stabile Sortierung nach Monat behält sie bei. Alle Summen
// werden aus Minuten gebildet und erst bei der Ausgabe gerundet.
func timeMonthRecords(entries []timeMonthEntry, loc *time.Location, factors timeFactors) [][]string {
	hours := func(min int, s timeSplit) []string {
		return []string{decimalHours(min), decimalHours(s.Prod), decimalHours(s.FreeMin()), decimalHours(s.weighted(factors))}
	}
	type key struct{ month, user, cc string }
	type row struct {
		k key
		e timeMonthEntry
	}
	idx := map[key]int{}
	var rows []row
	total := 0
	var totalSplit timeSplit
	for _, e := range entries {
		k := key{e.started.In(loc).Format("2006-01"), e.userID, e.ccID}
		total += e.minutes
		totalSplit.add(e.split)
		if i, ok := idx[k]; ok {
			rows[i].e.minutes += e.minutes
			rows[i].e.split.add(e.split)
			continue
		}
		idx[k] = len(rows)
		rows = append(rows, row{k, e})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].k.month < rows[j].k.month })
	out := make([][]string, 0, len(rows)*2+1)
	sum := 0
	var sumSplit timeSplit
	for i, r := range rows {
		number, name := r.e.ccNumber, r.e.ccName
		if r.e.ccID == "" {
			number, name = "", timeNoCostCenter
		}
		out = append(out, append([]string{r.k.month, r.e.name, r.e.personnel, number, name}, hours(r.e.minutes, r.e.split)...))
		sum += r.e.minutes
		sumSplit.add(r.e.split)
		if i+1 == len(rows) || rows[i+1].k.month != r.k.month || rows[i+1].k.user != r.k.user {
			out = append(out, append([]string{r.k.month, r.e.name, r.e.personnel, "", "Summe"}, hours(sum, sumSplit)...))
			sum, sumSplit = 0, timeSplit{}
		}
	}
	return append(out, append([]string{"", "Gesamtsumme", "", "", ""}, hours(total, totalSplit)...))
}

// loadTimeMonth: alle zählenden Buchungen der Auswahl (ohne Grenze – ausgegeben wird nur die Summe).
func (h *Handler) loadTimeMonth(ctx context.Context, f timeFilter) ([]timeMonthEntry, error) {
	args := []any{f.from, f.to.AddDate(0, 0, 1)}
	where := append(f.listWhere(&args), "te.duration_min IS NOT NULL", "NOT te.pending")
	rows, err := h.db.Query(ctx, `SELECT te.user_id::text,
		COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), u.username), COALESCE(u.personnel_no, ''),
		COALESCE(cc.id::text, ''), COALESCE(cc.number, ''), COALESCE(cc.name, ''), te.started_at, te.duration_min,
		te.ended_at, `+timeBookingInfraSQL()+`
		FROM time_entries te JOIN users u ON u.id = te.user_id LEFT JOIN infrastructure i ON i.id = te.infrastructure_id
		LEFT JOIN cost_activities a ON a.id = te.activity_id
		LEFT JOIN cost_centers cc ON cc.id = `+timeCostCenterSQL+`
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY 2, te.user_id, cc.number NULLS LAST, cc.id, te.started_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []timeMonthEntry
	var bookings []timeBooking
	for rows.Next() {
		var e timeMonthEntry
		var b timeBooking
		if err := rows.Scan(&e.userID, &e.name, &e.personnel, &e.ccID, &e.ccNumber, &e.ccName, &e.started, &e.minutes, &b.End, &b.Infra); err != nil {
			return nil, err
		}
		b.Start, b.Minutes = e.started, e.minutes
		out, bookings = append(out, e), append(bookings, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	parts, err := h.splitBookings(ctx, bookings)
	if err != nil {
		return nil, err
	}
	for i := range parts {
		out[i].split = parts[i]
	}
	return out, nil
}

// timeMonthCSV: die Monatsauswertung als Download. Reiter gelten nicht: „Läuft“, „Unbestätigt“
// und „Vergessen“ enthalten nichts, was zählt.
func (h *Handler) timeMonthCSV(w http.ResponseWriter, r *http.Request, f timeFilter) {
	f.tab = ""
	entries, err := h.loadTimeMonth(r.Context(), f)
	if err != nil {
		componentLog("zeit").Error().Err(err).Msg("monatsauswertung exportieren")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	writeListCSV(w, fmt.Sprintf("zeiten_monatsauswertung_%s_%s.csv", f.from.Format("2006-01-02"), f.to.Format("2006-01-02")),
		timeMonthHead, timeMonthRecords(entries, workLocation, h.timeFactors(r.Context())))
}
