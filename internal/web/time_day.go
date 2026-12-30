package web

// GET /time/day?d=JJJJ-MM-TT (0.82.142): eigene Zeiteinträge eines Tages mit Belegung und freien Lücken für das
// Fenster „Zeit manuell erfassen“ im neuen Rahmen. Belegung und Lücken kommen aus timecheck (Busy, FreeGaps) –
// dieselbe Regel wie Vorprüfung und Auslöser; der Server bleibt beim Buchen letzte Instanz. Kein Recht nötig:
// eigene Zeiten sieht man immer (wie /time). Minuten sind Wanduhr-Minuten des Ortstags (Europe/Berlin).

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"pdh/internal/core/timecheck"
	"pdh/internal/modules/timetracking"
)

type timeDayEntry struct {
	ID       string `json:"id"`
	From     string `json:"from"`
	To       string `json:"to"`
	FromMin  int    `json:"from_min"`
	ToMin    int    `json:"to_min"`
	Title    string `json:"title"`
	Kind     string `json:"kind"`
	Running  bool   `json:"running"`
	Terminal bool   `json:"terminal"`
	Pending  bool   `json:"pending"`
	By       string `json:"by"` // Vorschlag: wer die Zeit eingetragen hat
}

// timeDaySuggestion: eine unbestätigte Zeit (Fertigstellen-Assistent, „Wer war dabei“), gleich an welchem Tag.
type timeDaySuggestion struct {
	ID    string `json:"id"`
	Day   string `json:"day"`
	From  string `json:"from"`
	To    string `json:"to"`
	ToDay string `json:"to_day"` // nur, wenn das Ende auf einem anderen Tag liegt
	Title string `json:"title"`
	By    string `json:"by"`
}

type timeDayGap struct {
	From    string `json:"from"`
	To      string `json:"to"`
	FromMin int    `json:"from_min"`
	ToMin   int    `json:"to_min"`
	Min     int    `json:"min"`
}

type timeDayResp struct {
	Day     string         `json:"day"`
	Today   bool           `json:"today"`
	Now     string         `json:"now"`
	NowMin  int            `json:"now_min"`
	Axis    [2]int         `json:"axis"`
	Entries []timeDayEntry `json:"entries"`
	Busy    [][2]*int      `json:"busy"` // [von, bis|null] in Minuten ab Tagesbeginn, null = offen
	Free    []timeDayGap   `json:"free"`
	// DST: Tag mit Zeitumstellung (23 oder 25 Stunden). Wanduhr-Minuten sind dort nicht eindeutig: keine Belegung,
	// keine freien Lücken – die Einträge bleiben als Liste, Überschneidungen prüft der Server beim Buchen.
	DST bool `json:"dst"`
	// Activities: aktive Tätigkeiten für die Auswahl im Fenster (leer: kein Feld)
	Activities []activityGroup `json:"activities"`
	// Suggestions: alle eigenen unbestätigten Zeiten, neueste zuerst – zum Bestätigen oder Ablehnen
	Suggestions []timeDaySuggestion `json:"suggestions"`
}

const (
	timeDayAxisFrom = 6 * 60  // Zeitstrahl ab 06:00
	timeDayAxisTo   = 18 * 60 // bis 18:00
	timeDayMinGap   = 15 * time.Minute
)

// timeDaySQL: eigene Einträge, die in den Tag ragen (auch vom Vortag); leere und negative wie readBusy
// ausgenommen. Eine Variable, damit ein Test eine kaputte Abfrage einsetzen kann.
var timeDaySQL = `SELECT t.id::text, t.started_at, t.ended_at, COALESCE(t.description, ''), t.target_kind, t.ref_type::text, t.pending,
		COALESCE(i.type::text, ''), t.ref_id::text, COALESCE(t.gone_label, '')
	FROM time_entries t LEFT JOIN infrastructure i ON i.id = t.infrastructure_id
	WHERE t.user_id = $1::uuid AND t.started_at < $3::timestamptz AND COALESCE(t.ended_at, 'infinity') > $2::timestamptz
	  AND COALESCE(t.ended_at, 'infinity') > t.started_at
	ORDER BY t.started_at`

// timeDayBounds: Beginn und Ende des Ortstags von d in workLocation (23- und 25-Stunden-Tage stimmen).
func timeDayBounds(d time.Time) (start, end time.Time) {
	start = localDayStart(d.In(workLocation))
	return start, start.AddDate(0, 0, 1)
}

// timeDayIsDST: der Ortstag hat nicht 24 Stunden (Umstellung auf Sommer- bzw. Winterzeit).
func timeDayIsDST(start, end time.Time) bool { return end.Sub(start) != 24*time.Hour }

// timeDayMinute: Wanduhr-Minute von t im Tag [start, end) – davor 0, danach 1440.
func timeDayMinute(t, start, end time.Time) int {
	if t.Before(start) {
		return 0
	}
	if !t.Before(end) {
		return 24 * 60
	}
	l := t.In(workLocation)
	return l.Hour()*60 + l.Minute()
}

// timeDayMinuteUp: wie timeDayMinute, eine angefangene Minute zählt aber voll. Für das Ende einer Belegung und den
// Anfang einer Lücke: Gespeicherte Zeiten aus Start/Stopp tragen Sekunden (10:15:42) – „frei ab 10:15“ wäre falsch,
// der Server lehnt eine Buchung ab 10:15 mit einer Überschneidung ab.
func timeDayMinuteUp(t, start, end time.Time) int {
	if tt := t.Truncate(time.Minute); tt.Before(t) {
		t = tt.Add(time.Minute)
	}
	return timeDayMinute(t, start, end)
}

// timeDayGapsOf: freie Lücken in Wanduhr-Minuten. Anfang aufgerundet, Ende abgerundet (nie mehr als wirklich
// frei). Eine Lücke, deren Ende in Wanduhr-Minuten nicht nach dem Anfang liegt, fällt weg – das gibt es nur in der
// doppelten Stunde der Rückstellung auf Winterzeit oder bei Lücken unter einer Minute.
func timeDayGapsOf(free []timecheck.Interval, start, end time.Time) []timeDayGap {
	out := []timeDayGap{}
	for _, g := range free {
		f, t := timeDayMinuteUp(g.Start, start, end), timeDayMinute(g.End, start, end)
		if t <= f {
			continue
		}
		out = append(out, timeDayGap{From: timeDayClock(f), To: timeDayClock(t), FromMin: f, ToMin: t, Min: t - f})
	}
	return out
}

// timeDayClock: Minute als „HH:MM“ (1440 = „24:00“).
func timeDayClock(m int) string { return fmt.Sprintf("%02d:%02d", m/60, m%60) }

// timeDayAxis: 06:00–18:00 in Minuten, erweitert auf volle Stunden um die Einträge.
func timeDayAxis(entries []timeDayEntry) [2]int {
	a := [2]int{timeDayAxisFrom, timeDayAxisTo}
	for _, e := range entries {
		if e.FromMin < a[0] {
			a[0] = e.FromMin / 60 * 60
		}
		if e.ToMin > a[1] {
			a[1] = (e.ToMin + 59) / 60 * 60
		}
	}
	if a[1] > 24*60 {
		a[1] = 24 * 60
	}
	return a
}

// timeDayKind: Art eines Eintrags für das Fenster (deutsch, wird übersetzt): Vorgangsart, Anlage, Fuhrpark
// (Anlage mit Typ aus der Gruppe fleet), IT oder Sonstiges.
func timeDayKind(refType string, targetKind *string, infraType string) string {
	if targetKind != nil && *targetKind != "" {
		switch *targetKind {
		case timetracking.TargetPlant:
			if infraTypeGroup(infraType) == "fleet" {
				return "Fuhrpark"
			}
			return "Anlage"
		case timetracking.TargetITAsset:
			return "IT"
		}
		return "Sonstiges"
	}
	switch refType {
	case "fault", "ticket", "task", "maintenance":
		return timeRefLabel(timetracking.RefType(refType))
	case "project":
		return "Projekt"
	}
	return "Sonstiges"
}

// CompletionTimeDayWeb: GET /complete/{type}/{id}/time-day?d=JJJJ-MM-TT – der Tag für den Schritt „Zeit“ des Assistenten,
// wenn er mit dem Fertigmelde-Token (Terminal, Leitstand) läuft; eine Gerätesitzung hat keine eigenen Zeiten. Den Tag sieht
// nur, wer sich mit Karte oder Kennwort ausgewiesen hat. Eine bloß gewählte Person ist kein Nachweis: {"hidden":true}, die
// Seite sagt dann, dass erst beim Speichern geprüft wird.
func (h *Handler) CompletionTimeDayWeb(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.completionKind(w, r); !ok {
		return
	}
	c := h.boardCompleteClaims(r)
	if c == nil {
		timeJSONErr(w, http.StatusForbidden, tr(h.requestLang(r), uiError("Nicht für das Terminal.").Error()))
		return
	}
	picked, _ := c["picked"].(bool)
	if via, _ := c["tv"].(string); picked || via == vorgViaGewaehlt {
		writeJSON(w, http.StatusOK, map[string]bool{"hidden": true})
		return
	}
	h.timeDay(w, r, false)
}

// TimeDayWeb: GET /time/day?d=JJJJ-MM-TT – eigene Einträge, Belegung und freie Lücken des Tages (JSON).
func (h *Handler) TimeDayWeb(w http.ResponseWriter, r *http.Request) { h.timeDay(w, r, true) }

// timeDay: full = auch Tätigkeiten und Vorschläge anderer Tage (Fenster „Zeit manuell erfassen“).
func (h *Handler) timeDay(w http.ResponseWriter, r *http.Request, full bool) {
	u := getUser(r)
	lang := h.requestLang(r)
	if u == nil || u.ID == "" || u.IsSystemUser {
		timeJSONErr(w, http.StatusForbidden, tr(lang, uiError("Nicht für das Terminal.").Error()))
		return
	}
	now := time.Now().In(workLocation).Truncate(time.Minute)
	day := now
	if v := r.URL.Query().Get("d"); v != "" {
		d, err := time.ParseInLocation("2006-01-02", v, workLocation)
		if err != nil {
			timeJSONErr(w, http.StatusBadRequest, tr(lang, uiError("Das Datum ist ungültig.").Error()))
			return
		}
		day = d
	}
	start, end := timeDayBounds(day)
	todayStart, _ := timeDayBounds(now)
	if start.After(todayStart) {
		timeJSONErr(w, http.StatusBadRequest, tr(lang, uiError("Tage in der Zukunft lassen sich nicht buchen.").Error()))
		return
	}
	if h.db == nil {
		timeJSONErr(w, http.StatusServiceUnavailable, tr(lang, uiError("Daten nicht verfügbar").Error()))
		return
	}
	fail := func(err error, what string) {
		componentLog("zeit").Error().Err(err).Msg(what)
		timeJSONErr(w, http.StatusInternalServerError, tr(lang, uiError("Daten nicht verfügbar").Error()))
	}
	ctx := r.Context()
	today := start.Equal(todayStart)
	resp := timeDayResp{Day: start.Format("2006-01-02"), Today: today, Entries: []timeDayEntry{}, Busy: [][2]*int{}, Free: []timeDayGap{},
		Activities: []activityGroup{}, Suggestions: []timeDaySuggestion{}}
	if full {
		resp.Activities = h.activityGroups(ctx)
	}
	by := map[string]string{}
	if full && h.time != nil {
		pend, err := h.time.ListPending(ctx, u.ID)
		if err != nil {
			fail(err, "vorschläge lesen")
			return
		}
		h.maskTimeEntries(r, pend)
		for _, p := range pend {
			by[p.ID] = p.PendingFrom
			st := p.StartedAt.In(workLocation)
			to, toDay := "", ""
			if p.EndedAt != nil {
				end := p.EndedAt.In(workLocation)
				to = end.Format("15:04")
				if d := end.Format("2006-01-02"); d != st.Format("2006-01-02") {
					toDay = d
				}
			}
			resp.Suggestions = append(resp.Suggestions, timeDaySuggestion{ID: p.ID, Day: st.Format("2006-01-02"),
				From: st.Format("15:04"), To: to, ToDay: toDay, Title: p.DisplayTitle(), By: p.PendingFrom})
		}
	}
	if today {
		resp.NowMin = timeDayMinute(now, start, end)
		resp.Now = timeDayClock(resp.NowMin)
	}
	rows, err := h.db.Query(ctx, timeDaySQL, u.ID, start, end)
	if err != nil {
		fail(err, "tag lesen")
		return
	}
	type dayRow struct {
		te        timetracking.TimeEntry
		st        time.Time
		en        *time.Time
		infraType string
	}
	var read []*dayRow
	for rows.Next() {
		var (
			id, desc, refType, infraType, refID, gone string
			st                           time.Time
			en                           *time.Time
			target                       *string
			pending                      bool
		)
		if err := rows.Scan(&id, &st, &en, &desc, &target, &refType, &pending, &infraType, &refID, &gone); err != nil {
			rows.Close()
			fail(err, "tag lesen")
			return
		}
		read = append(read, &dayRow{st: st, en: en, infraType: infraType, te: timetracking.TimeEntry{ID: id, UserID: u.ID,
			Description: desc, TargetKind: target, Pending: pending, RefType: timetracking.RefType(refType), RefID: refID, Gone: gone}})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		fail(err, "tag lesen")
		return
	}
	var open []*timetracking.TimeEntry // unbestätigte: Sicht erst prüfen, wenn die Zeilen gelesen sind
	for _, x := range read {
		if x.te.Pending {
			open = append(open, &x.te)
		}
	}
	h.maskTimeEntries(r, open)
	for _, x := range read {
		te, st, en := x.te, x.st, x.en
		id, pending := te.ID, te.Pending
		e := timeDayEntry{ID: id, FromMin: timeDayMinute(st, start, end), Title: te.DisplayTitle(),
			Kind: tr(lang, timeDayKind(string(te.RefType), te.TargetKind, x.infraType)), Pending: pending}
		if pending {
			e.By = by[id]
		}
		stop := end
		if en != nil {
			stop = *en
		} else {
			e.Running = true
			if today {
				stop = now
			}
		}
		e.ToMin = timeDayMinuteUp(stop, start, end)
		e.From, e.To = timeDayClock(e.FromMin), timeDayClock(e.ToMin)
		resp.Entries = append(resp.Entries, e)
	}
	wrows, err := h.db.Query(ctx, `SELECT w.started_at, COALESCE(w.title, '') FROM work_sessions w
		WHERE w.user_id = $1::uuid AND w.ended_at IS NULL
		  AND w.started_at > clock_timestamp() - make_interval(secs => $2::float8) AND w.started_at < $3::timestamptz
		ORDER BY w.started_at`, u.ID, timecheck.StaleAfter.Seconds(), end)
	if err != nil {
		fail(err, "terminal-arbeit lesen")
		return
	}
	for wrows.Next() {
		var st time.Time
		var title string
		if err := wrows.Scan(&st, &title); err != nil {
			wrows.Close()
			fail(err, "terminal-arbeit lesen")
			return
		}
		stop := end
		if today {
			stop = now
		}
		e := timeDayEntry{FromMin: timeDayMinute(st, start, end), ToMin: timeDayMinute(stop, start, end), Title: title,
			Kind: tr(lang, "Terminal"), Running: true, Terminal: true}
		e.From, e.To = timeDayClock(e.FromMin), timeDayClock(e.ToMin)
		resp.Entries = append(resp.Entries, e)
	}
	wrows.Close()
	if err := wrows.Err(); err != nil {
		fail(err, "terminal-arbeit lesen")
		return
	}
	resp.Axis = timeDayAxis(resp.Entries)
	if timeDayIsDST(start, end) {
		resp.DST = true
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(resp)
		return
	}
	busy, err := timecheck.Busy(ctx, h.db, u.ID, start, end)
	if err != nil {
		fail(err, "belegung lesen")
		return
	}
	for _, b := range busy {
		from := timeDayMinute(b.Start, start, end)
		pair := [2]*int{&from, nil}
		if !b.Open {
			to := timeDayMinuteUp(b.End, start, end)
			pair[1] = &to
		}
		resp.Busy = append(resp.Busy, pair)
	}
	gFrom := time.Date(start.Year(), start.Month(), start.Day(), 0, resp.Axis[0], 0, 0, workLocation)
	gTo := time.Date(start.Year(), start.Month(), start.Day(), 0, resp.Axis[1], 0, 0, workLocation)
	if gTo.After(end) {
		gTo = end
	}
	if today && now.Before(gTo) {
		gTo = now
	}
	// Eine Lücke kann um 24:00 enden (to_min 1440); das Fenster bucht sie bis 00:00 des Folgetags.
	resp.Free = timeDayGapsOf(timecheck.FreeGaps(busy, gFrom, gTo, timeDayMinGap), start, end)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(resp)
}
