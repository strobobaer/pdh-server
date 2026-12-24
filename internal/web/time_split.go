package web

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Zeitbuchungen nach Produktionszeit (Entwurf 2026-12-24-produktionszeit, Punkt 3): Jede Buchung wird
// beim Lesen geteilt in „während der Produktion“ und „produktionsfrei“ (werktags, Samstag, Sonntag,
// Feiertag samt Betriebsruhe). Anlage: die der Buchung, sonst die des Vorgangs, sonst die Vorgabe.
// Gespeichert wird nichts, gebuchte Zeiten bleiben unverändert. Die Faktoren wirken nur auf die
// gewerteten Stunden der Auswertungen, nie auf Zeitkonto und Anwesenheit.

const timeFactorsKey = "time_factors"

// Arten produktionsfreier Zeit (Index in timeSplit.Free und timeFactors). Ein Feiertag am Wochenende
// zählt als Feiertag.
const (
	freeWorkday = iota
	freeSaturday
	freeSunday
	freeHoliday
	freeKinds
)

const timeFactorMax = 1000

// timeFactors: Faktor in Prozent je Art produktionsfreier Zeit.
type timeFactors [freeKinds]int

var defaultTimeFactors = timeFactors{100, 100, 100, 100}

var errTimeFactor = errors.New("Jeder Faktor muss eine ganze Zahl zwischen 0 und 1000 Prozent sein.")

func parseTimeFactors(raw ...string) (timeFactors, error) {
	var f timeFactors
	if len(raw) != freeKinds {
		return f, errTimeFactor
	}
	for i, s := range raw {
		n, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "%")))
		if err != nil || n < 0 || n > timeFactorMax {
			return f, errTimeFactor
		}
		f[i] = n
	}
	return f, nil
}

// timeSplit: gebuchte Minuten einer Buchung oder Summe.
type timeSplit struct {
	Prod int
	Free [freeKinds]int
}

func (s *timeSplit) add(o timeSplit) {
	s.Prod += o.Prod
	for i, n := range o.Free {
		s.Free[i] += n
	}
}

// FreeMin: produktionsfreie Minuten.
func (s timeSplit) FreeMin() int {
	n := 0
	for _, x := range s.Free {
		n += x
	}
	return n
}

// Total: gebuchte Minuten.
func (s timeSplit) Total() int { return s.Prod + s.FreeMin() }

// weighted: gewertete Minuten, erst am Ende gerundet.
func (s timeSplit) weighted(f timeFactors) int {
	c := s.Prod * 100
	for i, n := range s.Free {
		c += n * f[i]
	}
	return (c + 50) / 100
}

// splitBooking teilt die gebuchten Minuten der Buchung [start, end]. p braucht Kalender und Vorgabe
// (withCalendar). Weichen die gebuchten Minuten von der Spanne ab (Sekunden, Kürzungen), wird anteilig
// verteilt, damit die Teile immer genau die gebuchte Zeit ergeben.
func splitBooking(p *workPlan, start, end time.Time, minutes int, loc *time.Location) timeSplit {
	var out timeSplit
	if minutes <= 0 {
		return out
	}
	if !end.After(start) {
		end = start.Add(time.Duration(minutes) * time.Minute)
	}
	// [0] = während der Produktion, [1+Art] = produktionsfrei
	var raw [1 + freeKinds]float64
	prod := p.intervals(start, end, loc)
	for from := start; from.Before(end); {
		y, m, d := from.In(loc).Date()
		to := time.Date(y, m, d+1, 0, 0, 0, 0, loc)
		if to.After(end) {
			to = end
		}
		in := workOverlapMinutes(prod, from, to)
		raw[0] += in
		kind := freeWorkday
		day := time.Date(y, m, d, 12, 0, 0, 0, loc)
		if _, ok := p.Free[day.Format("2006-01-02")]; ok {
			kind = freeHoliday
		} else if day.Weekday() == time.Saturday {
			kind = freeSaturday
		} else if day.Weekday() == time.Sunday {
			kind = freeSunday
		}
		raw[1+kind] += to.Sub(from).Minutes() - in
		from = to
	}
	// Größte Reste: ganze Minuten, zusammen genau minutes
	scale := float64(minutes) / end.Sub(start).Minutes()
	var whole [1 + freeKinds]int
	rest, order := minutes, make([]int, len(raw))
	for i := range raw {
		raw[i] *= scale
		whole[i] = int(math.Floor(raw[i] + 1e-9))
		rest -= whole[i]
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return raw[order[a]]-float64(whole[order[a]]) > raw[order[b]]-float64(whole[order[b]])
	})
	for i := 0; i < rest && i < len(order); i++ {
		whole[order[i]]++
	}
	out.Prod = whole[0]
	copy(out.Free[:], whole[1:])
	return out
}

// timeBooking: was die Aufteilung von einer Buchung braucht. Infra "" = ohne Anlage (Vorgabe).
type timeBooking struct {
	Infra   string
	Start   time.Time
	End     *time.Time
	Minutes int
}

// splitBookings teilt die Buchungen; die Pläne werden je Anlage einmal geladen.
func (h *Handler) splitBookings(ctx context.Context, list []timeBooking) ([]timeSplit, error) {
	if len(list) == 0 {
		return nil, nil
	}
	end := func(b timeBooking) time.Time {
		if b.End != nil {
			return *b.End
		}
		return b.Start.Add(time.Duration(b.Minutes) * time.Minute)
	}
	from, to := list[0].Start, end(list[0])
	seen := map[string]bool{"": true}
	var ids []string
	for _, b := range list {
		if b.Start.Before(from) {
			from = b.Start
		}
		if e := end(b); e.After(to) {
			to = e
		}
		if !seen[b.Infra] {
			seen[b.Infra], ids = true, append(ids, b.Infra)
		}
	}
	plans, err := h.loadWorkPlans(ctx, ids)
	if err != nil {
		return nil, err
	}
	plans[""] = &workPlan{}
	h.applyCalendar(ctx, plans, from.In(workLocation), to.In(workLocation))
	out := make([]timeSplit, len(list))
	for i, b := range list {
		out[i] = splitBooking(plans[b.Infra], b.Start, end(b), b.Minutes, workLocation)
	}
	return out, nil
}

// timeBookingInfraSQL: Anlage der Buchung te – die eigene, sonst die des Vorgangs ('' = keine).
func timeBookingInfraSQL() string {
	return "COALESCE(COALESCE(te.infrastructure_id, " + timeRecInfraSQL("te") + ")::text, '')"
}

// timeSplits: Aufteilung je Buchung, je Person (Benutzer-ID) und zusammen.
type timeSplits struct {
	ByID, ByUser map[string]timeSplit
	Total        timeSplit
}

// loadTimeSplits: Aufteilung der zählenden Buchungen (beendet und bestätigt) zu den Bedingungen
// where – dieselben Bedingungen wie die Summe daneben, damit beide dieselben Buchungen meinen.
func (h *Handler) loadTimeSplits(ctx context.Context, q timeQuerier, where []string, args []any) (timeSplits, error) {
	s := timeSplits{ByID: map[string]timeSplit{}, ByUser: map[string]timeSplit{}}
	if q == nil {
		q = h.db
	}
	rows, err := q.Query(ctx, `SELECT te.id::text, te.user_id::text, `+timeBookingInfraSQL()+`, te.started_at, te.ended_at, te.duration_min
		FROM `+timeTargetJoined+` WHERE `+strings.Join(where, " AND ")+` AND te.duration_min IS NOT NULL AND NOT te.pending`, args...)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	var list []timeBooking
	var ids, users []string
	for rows.Next() {
		var id, user string
		var b timeBooking
		if err := rows.Scan(&id, &user, &b.Infra, &b.Start, &b.End, &b.Minutes); err != nil {
			return s, err
		}
		list, ids, users = append(list, b), append(ids, id), append(users, user)
	}
	if err := rows.Err(); err != nil {
		return s, err
	}
	rows.Close() // die Pläne laden unten über den Pool
	parts, err := h.splitBookings(ctx, list)
	if err != nil {
		return s, err
	}
	for i, p := range parts {
		s.ByID[ids[i]] = p
		u := s.ByUser[users[i]]
		u.add(p)
		s.ByUser[users[i]] = u
		s.Total.add(p)
	}
	return s, nil
}

// timeRowSplits: Aufteilung der gezeigten bzw. exportierten Zeilen.
func (h *Handler) timeRowSplits(ctx context.Context, rows []timeListRow) (timeSplits, error) {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.e.ID)
	}
	return h.loadTimeSplits(ctx, nil, []string{"te.id = ANY($1::uuid[])"}, []any{ids})
}

func (h *Handler) timeFactors(ctx context.Context) timeFactors {
	if h.db == nil {
		return defaultTimeFactors
	}
	var v string
	if err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, timeFactorsKey).Scan(&v); err != nil {
		if !isNoRows(err) {
			componentLog("zeit").Warn().Err(err).Msg("faktoren der zeiterfassung lesen")
		}
		return defaultTimeFactors
	}
	f, err := parseTimeFactors(strings.Split(v, "|")...)
	if err != nil {
		return defaultTimeFactors
	}
	return f
}

// TimeSplitView: die Aufteilung als Text für die Anzeige.
type TimeSplitView struct{ Prod, Free, Weighted string }

func splitView(s timeSplit, f timeFactors) *TimeSplitView {
	return &TimeSplitView{Prod: durationText(s.Prod), Free: durationText(s.FreeMin()), Weighted: durationText(s.weighted(f))}
}

// timeSplitCSVHead: angehängte Spalten der Exporte in Minuten.
var timeSplitCSVHead = []string{"Während Produktion (Min)", "Produktionsfrei (Min)", "Gewertet (Min)"}

// timeSplitCSVCells: leer, wenn die Buchung nicht zählt (läuft, unbestätigt).
func timeSplitCSVCells(m map[string]timeSplit, id string, f timeFactors) []string {
	s, ok := m[id]
	if !ok {
		return []string{"", "", ""}
	}
	return []string{strconv.Itoa(s.Prod), strconv.Itoa(s.FreeMin()), strconv.Itoa(s.weighted(f))}
}

// TimeFactorsSettingsWeb: POST /core/settings/time-factors-web – Faktoren für produktionsfreie Zeit,
// firmenweit; nur mit dem Recht „Zeiterfassung verwalten“.
func (h *Handler) TimeFactorsSettingsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.coreTimeAdmin(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	back := func(msg string) {
		http.Redirect(w, r, coreSettingsBack(r, "/core/settings?abschnitt=zeiterfassung&notice="+url.QueryEscape(msg)+"#time-factors"), http.StatusSeeOther)
	}
	f, err := parseTimeFactors(r.FormValue("factor_workday"), r.FormValue("factor_saturday"), r.FormValue("factor_sunday"), r.FormValue("factor_holiday"))
	if err != nil {
		back(err.Error())
		return
	}
	v := make([]string, len(f))
	for i, n := range f {
		v[i] = strconv.Itoa(n)
	}
	if err := h.setUpdateSetting(r.Context(), timeFactorsKey, strings.Join(v, "|")); err != nil {
		componentLog("zeit").Error().Err(err).Msg("faktoren der zeiterfassung speichern")
		back("Die Faktoren konnten nicht gespeichert werden.")
		return
	}
	back("Zeiterfassung: Einstellung gespeichert.")
}
