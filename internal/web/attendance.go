package web

// PDH-Seite „Anwesenheit & Arbeitszeit“ (0.82.53): Anwesenheit (Kommen, Gehen, Pausen) und Arbeitszeit (Arbeit an
// Vorgängen und Anlagen) je Person und Tag, Korrekturen mit Verlauf und CSV-Export.
//
//	GET  /attendance                        Liste (?von=, ?bis=, ?person=)
//	GET  /attendance/export.csv             dieselbe Auswahl als CSV
//	POST /attendance/event                  Buchung nachtragen
//	POST /attendance/event/{id}/edit        Buchung ändern
//	POST /attendance/event/{id}/delete      Buchung löschen
//	POST /attendance/work/{id}/edit         Arbeitszeit ändern (Beginn, Ende)
//	POST /attendance/work/{id}/delete       Arbeitszeit löschen
//
// Rechte attendance.view / attendance.edit gelten je Person nach deren Abteilung (abteilungsbezogen, rbac.Scope).
// Jede Korrektur verlangt eine Begründung und steht in attendance_history – nichts geschieht still. Der Ablauf einer
// Korrektur wird mit derselben Zustandsprüfung wie am Terminal (attNext) geprüft.

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/timecheck"
	"pdh/internal/modules/timetracking"
	"pdh/pkg/database"
)

const (
	permAttendanceView = "attendance.view"
	permAttendanceEdit = "attendance.edit"
	attMaxDays         = 62
	attHistoryShow     = 100
	attWorkMax         = 24 * time.Hour
	attTimeFmt         = "02.01.2006 15:04"
	attInputFmt        = "2006-01-02T15:04"
)

var attViaLabel = map[string]string{vorgViaKarte: "mit Karte", vorgViaGewaehlt: "am Terminal gewählt", zeitViaPDH: "in PDH"}

// ---- Rechnen (rein) ----

type attEvent struct {
	ID, Kind, Via string
	At            time.Time
}

// attBlock: ein Anwesenheitsblock Kommen … Gehen.
type attBlock struct {
	Start, End time.Time
	PauseMin   int
	Open       bool // Gehen fehlt
}

// Net: Anwesenheit ohne Pausen in Minuten (offene Blöcke zählen nicht).
func (b attBlock) Net() int {
	if b.Open {
		return 0
	}
	return max(0, int(b.End.Sub(b.Start).Minutes())-b.PauseMin)
}

// attBlocks bildet die Blöcke aus den (nach Zeit geordneten) Buchungen; Unstimmiges wird nicht verworfen,
// sondern als offener Block sichtbar (Gehen fehlt).
func attBlocks(evs []attEvent) []attBlock {
	var out []attBlock
	var cur *attBlock
	var pauseAt time.Time
	inPause := false
	closeOpen := func() {
		if cur != nil {
			cur.Open = true
			out = append(out, *cur)
			cur, inPause = nil, false
		}
	}
	for _, e := range evs {
		switch e.Kind {
		case attKommen:
			closeOpen()
			cur = &attBlock{Start: e.At}
		case attPauseBegin:
			if cur != nil && !inPause {
				inPause, pauseAt = true, e.At
			}
		case attPauseEnde:
			if cur != nil && inPause {
				cur.PauseMin += int(e.At.Sub(pauseAt).Minutes())
				inPause = false
			}
		case attGehen:
			if cur != nil {
				if inPause {
					cur.PauseMin += int(e.At.Sub(pauseAt).Minutes())
				}
				cur.End = e.At
				out = append(out, *cur)
				cur, inPause = nil, false
			}
		}
	}
	closeOpen()
	return out
}

// attValidate prüft den Ablauf einer geordneten Folge ab dem Anfangszustand; "" = in Ordnung.
func attValidate(start attState, evs []attEvent) string {
	cur := start
	for _, e := range evs {
		next, msg := attNext(cur, e.Kind)
		if msg != "" {
			return attKindLabel[e.Kind] + " um " + e.At.In(workLocation).Format(attTimeFmt) + " passt nicht: " + msg
		}
		cur = next
	}
	return ""
}

func attSort(evs []attEvent) {
	sort.SliceStable(evs, func(i, j int) bool { return evs[i].At.Before(evs[j].At) })
}

// ---- Zugriff ----

// attPerson: Person mit Abteilung für die Rechteprüfung.
type attPerson struct{ ID, Name, Dept string }

// attCan: attendance.view/edit für die Person (Abteilung der Person, Bereich der Rolle bzw. Einzelberechtigung).
func (h *Handler) attCan(r *http.Request, perm, dept string) bool {
	u := getUser(r)
	if h.rbac == nil || u == nil {
		return false
	}
	var depts []string
	if dept != "" {
		depts = []string{dept}
	}
	return h.hasPermIn(r, perm, depts)
}

// attFixFrom: darf die Anfrage die Zeiten der Person korrigieren, und ab wann?
// Null-Zeit = alle (attendance.edit in ihrer Abteilung oder vorgesetzt); sonst nur die
// eigenen ab Monatsbeginn.
func (h *Handler) attFixFrom(r *http.Request, p attPerson, subs map[string]bool) (from time.Time, ok bool) {
	u := getUser(r)
	if u == nil {
		return time.Time{}, false
	}
	if subs[p.ID] || (h.hasPerm(r, permAttendanceEdit) && h.attCan(r, permAttendanceEdit, p.Dept)) {
		return time.Time{}, true
	}
	if p.ID == u.ID && h.hasPerm(r, permAttendanceOwn) {
		return correctMonthStart(), true
	}
	return time.Time{}, false
}

// attPeople: alle Personen, deren Zeiten die Anfrage sehen darf: mit attendance.view,
// die eigenen und die der Mitarbeitenden.
func (h *Handler) attPeople(r *http.Request) ([]attPerson, error) {
	rows, err := h.db.Query(r.Context(), `SELECT id::text, TRIM(first_name || ' ' || last_name), COALESCE(department_id::text, '') FROM users
		WHERE active AND NOT is_bot AND NOT is_system_user ORDER BY lower(last_name), lower(first_name), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	u := getUser(r)
	var subs map[string]bool
	own := h.hasPerm(r, permAttendanceOwn)
	if u != nil {
		subs = h.subordinateSet(r.Context(), u.ID)
	}
	var out []attPerson
	for rows.Next() {
		var p attPerson
		if err := rows.Scan(&p.ID, &p.Name, &p.Dept); err != nil {
			return nil, err
		}
		if (own && u != nil && p.ID == u.ID) || subs[p.ID] || h.attCan(r, permAttendanceView, p.Dept) {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

func attDenied(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	http.Error(w, "keine berechtigung", http.StatusForbidden)
}

// ---- Auswertung ----

type attEventView struct {
	ID, Kind, Label, Time, Input, Via string
}

type attWorkView struct {
	ID, What, Start, End, StartIn, EndIn, Via string
	Minutes                                   int
	Running, Forgotten                        bool
}

// attRow: eine Person an einem Tag.
type attRow struct {
	PersonID, Person, Day, DayKey string
	Kommen, Gehen                 string
	PauseMin, PresentMin, WorkMin int
	Open, Forgotten               bool
	Planned                       string // Soll laut Arbeitszeiten der Anlage, "" = keine Angabe
	Diff                          string
	Events                        []attEventView
	Works                         []attWorkView
	CanEdit                       bool
	plannedMin                    int
	hasPlanned                    bool
}

func (r attRow) PauseText() string   { return workDuration(r.PauseMin) }
func (r attRow) PresentText() string { return workDuration(r.PresentMin) }
func (r attRow) WorkText() string    { return workDuration(r.WorkMin) }

type attHistView struct{ Person, Subject, Action, Old, New, Reason, By, At string }

type attPage struct {
	BaseData
	From, To, Person string
	// Auswahl im Baum links (plan_tree.go): Abteilung oder Team, mit Name und Adresse zum Aufheben
	PersonDept, Team, Selection, SelectionClear string
	People                                      []attPerson
	Rows                                        []attRow
	Hist                                        []attHistView
	CanEdit                                     bool
	Fixable                                     []attPerson // Personen, für die ohne Tageszeile nachgetragen werden kann
	CSV                                         bool        // Export nur mit attendance.view (wie AttendanceCSV)
	Notice                                      string
	Kinds                                       []struct{ Key, Label string }
}

var attNotices = map[string]string{
	"ok": "Gespeichert – die Korrektur steht im Verlauf.", "reason": "Bitte eine Begründung eingeben.",
	"time": "Bitte eine gültige Zeit eingeben.", "kind": "Unbekannte Buchung.", "future": "Die Zeit liegt in der Zukunft.",
	"gone": "Der Eintrag existiert nicht mehr.", "running": "Laufende Arbeit kann erst nach dem Beenden korrigiert werden.",
	"order": "Das Ende liegt vor dem Beginn.", "long": "Eine Arbeitszeit darf höchstens 24 Stunden dauern.", "overlap": "Die Zeit überschneidet sich mit einer anderen Arbeit der Person.", "err": "Das hat nicht geklappt.",
	"month": msgOwnTimeMonth,
	"fit":   "Gespeichert – die Zeit wurde in die freie Lücke eingepasst: gebucht ist %s.", // %s: attFitNotice
	"same":  "Nichts geändert – Beginn und Ende sind gleich geblieben.",
}

func attRange(r *http.Request) (from, to time.Time) {
	today := listToday()
	return listDateRange(r.URL.Query(), today.AddDate(0, 0, -13), today, attMaxDays)
}

func (h *Handler) attLoad(r *http.Request, people []attPerson, from, to time.Time) ([]attRow, error) {
	ctx := r.Context()
	end := to.AddDate(0, 0, 1)
	ids := make([]string, len(people))
	pmap := map[string]attPerson{}
	for i, p := range people {
		ids[i], pmap[p.ID] = p.ID, p
	}
	var subs map[string]bool
	if u := getUser(r); u != nil {
		subs = h.subordinateSet(ctx, u.ID)
	}
	fixFrom := map[string]string{} // Person → erster korrigierbarer Tag ("" = alle)
	for _, p := range people {
		if f, ok := h.attFixFrom(r, p, subs); !ok {
			fixFrom[p.ID] = "9999"
		} else if !f.IsZero() {
			fixFrom[p.ID] = f.Format("2006-01-02")
		}
	}
	type key struct{ p, d string }
	rows := map[key]*attRow{}
	get := func(pid string, t time.Time) *attRow {
		d := t.In(workLocation).Format("2006-01-02")
		k := key{pid, d}
		if rows[k] == nil {
			pp := pmap[pid]
			rows[k] = &attRow{PersonID: pid, Person: pp.Name, DayKey: d, Day: t.In(workLocation).Format("02.01.2006"), CanEdit: d >= fixFrom[pid]}
		}
		return rows[k]
	}
	// Buchungen mit Vorlauf, damit ein Block über Mitternacht vollständig ist
	rs, err := h.db.Query(ctx, `SELECT id::text, user_id::text, kind, at, origin_via FROM attendance_events
		WHERE user_id = ANY($1::uuid[]) AND at >= $2 AND at < $3 ORDER BY user_id, at, created_at, id`, ids, from.AddDate(0, 0, -1), end.AddDate(0, 0, 1))
	if err != nil {
		return nil, err
	}
	per := map[string][]attEvent{}
	for rs.Next() {
		var pid string
		var e attEvent
		if err := rs.Scan(&e.ID, &pid, &e.Kind, &e.At, &e.Via); err != nil {
			rs.Close()
			return nil, err
		}
		per[pid] = append(per[pid], e)
		if !e.At.Before(from) && e.At.Before(end) {
			row := get(pid, e.At)
			row.Events = append(row.Events, attEventView{ID: e.ID, Kind: e.Kind, Label: attKindLabel[e.Kind], Time: e.At.In(workLocation).Format("15:04"),
				Input: e.At.In(workLocation).Format(attInputFmt), Via: attViaLabel[e.Via]})
		}
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return nil, err
	}
	attApplyBlocks(per, from, end, get)
	// Arbeit
	ws, err := h.db.Query(ctx, `SELECT id::text, user_id::text, ref_type, title, COALESCE(infrastructure_id::text, ''), started_at, ended_at, origin_via, forgotten, ref_id::text
		FROM work_sessions WHERE user_id = ANY($1::uuid[]) AND started_at >= $2 AND started_at < $3 ORDER BY started_at, id`, ids, from, end)
	if err != nil {
		return nil, err
	}
	use := map[key]map[string]int{}
	// Arbeit anderer Personen: Titel nur, wenn die Person den Vorgang sieht (time_titles.go)
	type foreignWork struct {
		row  *attRow
		i    int
		rt   string
		ref  timeRecRef
	}
	var foreign []foreignWork
	viewer := ""
	if u := getUser(r); u != nil {
		viewer = u.ID
	}
	for ws.Next() {
		var id, pid, rt, title, infra, via, refID string
		var st time.Time
		var forg bool
		var en *time.Time
		if err := ws.Scan(&id, &pid, &rt, &title, &infra, &st, &en, &via, &forg, &refID); err != nil {
			ws.Close()
			return nil, err
		}
		row := get(pid, st)
		wv := attWorkView{ID: id, What: zeitKindLabelWhat(rt, title), Start: st.In(workLocation).Format("15:04"), StartIn: st.In(workLocation).Format(attInputFmt), Via: attViaLabel[via], Running: en == nil}
		wv.Forgotten = forg
		row.Forgotten = row.Forgotten || forg
		if en != nil && forg {
			wv.End, wv.EndIn = en.In(workLocation).Format("15:04"), en.In(workLocation).Format(attInputFmt)
		} else if en != nil {
			wv.End, wv.EndIn = en.In(workLocation).Format("15:04"), en.In(workLocation).Format(attInputFmt)
			wv.Minutes = max(1, int(en.Sub(st).Minutes()))
			row.WorkMin += wv.Minutes
			k := key{pid, row.DayKey}
			if use[k] == nil {
				use[k] = map[string]int{}
			}
			if infra != "" {
				use[k][infra] += wv.Minutes
			}
		}
		if pid != viewer {
			foreign = append(foreign, foreignWork{row, len(row.Works), rt, timeRecRef{rt, refID}})
		}
		row.Works = append(row.Works, wv)
	}
	ws.Close()
	if err := ws.Err(); err != nil {
		return nil, err
	}
	refs := make([]timeRecRef, len(foreign))
	for i, f := range foreign {
		refs[i] = f.ref
	}
	hidden := h.hiddenTimeRefs(r, refs)
	gone := h.goneTimeRefs(r, hidden)
	for _, f := range foreign {
		if hidden[f.ref] {
			text := msgForeignRecord
			if gone[f.ref] {
				text = timetracking.GoneText
			}
			f.row.Works[f.i].What = zeitKindLabelWhat(f.rt, tr(h.requestLang(r), text))
		}
	}
	// Soll: Arbeitszeiten der Anlage, an der die Person an dem Tag am längsten gearbeitet hat (nur wo es Zeiten gibt)
	cache := map[string]*struct {
		has bool
		min int
	}{}
	for k, m := range use {
		best, bm := "", -1
		for infra, mn := range m {
			if mn > bm || (mn == bm && infra < best) {
				best, bm = infra, mn
			}
		}
		if best == "" {
			continue
		}
		ck := best + "|" + k.d
		c := cache[ck]
		if c == nil {
			c = &struct {
				has bool
				min int
			}{}
			cache[ck] = c
			if has, err := h.plantHasWorkTimes(ctx, best); err == nil && has {
				day, _ := time.ParseInLocation("2006-01-02", k.d, workLocation)
				if iv, err := h.plantWorkIntervals(ctx, best, day, day.AddDate(0, 0, 1)); err == nil {
					c.has, c.min = true, int(plannedWorkMinutes(iv))
				}
			}
		}
		if c.has {
			row := rows[k]
			row.hasPlanned, row.plannedMin = true, c.min
			row.Planned = workDuration(c.min)
			d := row.WorkMin - c.min
			sign := "+"
			if d < 0 {
				sign, d = "−", -d
			}
			row.Diff = sign + workDuration(d)
		}
	}
	out := make([]attRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, *row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DayKey != out[j].DayKey {
			return out[i].DayKey > out[j].DayKey
		}
		return strings.ToLower(out[i].Person) < strings.ToLower(out[j].Person)
	})
	return out, nil
}

// attApplyBlocks: Kommen, Gehen, Pause und Anwesenheit aus den Buchungen je Person in die
// Tageszeile des Blockbeginns eintragen.
func attApplyBlocks(per map[string][]attEvent, from, end time.Time, get func(string, time.Time) *attRow) {
	for pid, evs := range per {
		for _, b := range attBlocks(evs) {
			if b.Start.Before(from) || !b.Start.Before(end) {
				continue
			}
			row := get(pid, b.Start)
			row.Kommen = b.Start.In(workLocation).Format("15:04")
			row.PauseMin += b.PauseMin
			if b.Open {
				row.Open = true
				continue
			}
			row.Gehen = b.End.In(workLocation).Format("15:04")
			row.PresentMin += b.Net()
		}
	}
}

// attTreeRows: die Tage für die Blätter im Baum links (plan_tree.go). Nur Person, Tag,
// Kommen/Gehen, Arbeit und Hinweise - ohne Buchungsliste, Korrekturrecht, Verlauf und Soll, die
// attLoad nur für die angezeigten Personen rechnet. Sicht: people kommt aus attPeople.
func (h *Handler) attTreeRows(ctx context.Context, people []attPerson, from, to time.Time) ([]attRow, error) {
	end := to.AddDate(0, 0, 1)
	ids := make([]string, len(people))
	for i, p := range people {
		ids[i] = p.ID
	}
	type key struct{ p, d string }
	rows := map[key]*attRow{}
	get := func(pid string, t time.Time) *attRow {
		t = t.In(workLocation)
		k := key{pid, t.Format("2006-01-02")}
		if rows[k] == nil {
			rows[k] = &attRow{PersonID: pid, DayKey: k.d, Day: t.Format("02.01.2006")}
		}
		return rows[k]
	}
	rs, err := h.db.Query(ctx, `SELECT user_id::text, kind, at FROM attendance_events
		WHERE user_id = ANY($1::uuid[]) AND at >= $2 AND at < $3 ORDER BY user_id, at, created_at, id`, ids, from.AddDate(0, 0, -1), end.AddDate(0, 0, 1))
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	per := map[string][]attEvent{}
	for rs.Next() {
		var pid string
		var e attEvent
		if err := rs.Scan(&pid, &e.Kind, &e.At); err != nil {
			return nil, err
		}
		per[pid] = append(per[pid], e)
		if !e.At.Before(from) && e.At.Before(end) {
			get(pid, e.At)
		}
	}
	if err := rs.Err(); err != nil {
		return nil, err
	}
	attApplyBlocks(per, from, end, get)
	ws, err := h.db.Query(ctx, `SELECT user_id::text, started_at, ended_at, forgotten FROM work_sessions
		WHERE user_id = ANY($1::uuid[]) AND started_at >= $2 AND started_at < $3`, ids, from, end)
	if err != nil {
		return nil, err
	}
	defer ws.Close()
	for ws.Next() {
		var pid string
		var st time.Time
		var en *time.Time
		var forg bool
		if err := ws.Scan(&pid, &st, &en, &forg); err != nil {
			return nil, err
		}
		row := get(pid, st)
		row.Forgotten = row.Forgotten || forg
		if en != nil && !forg {
			row.WorkMin += max(1, int(en.Sub(st).Minutes()))
		}
	}
	if err := ws.Err(); err != nil {
		return nil, err
	}
	out := make([]attRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, *row)
	}
	return out, nil
}

func zeitKindLabelWhat(rt, title string) string {
	switch rt {
	case "plant":
		return "Anlage " + title
	case "it_asset":
		return "IT-Asset " + title
	case "other":
		return "Sonstiges: " + title
	}
	return zeitKindOf(rt).Label + ": " + title
}

// attHistory: Verlauf der Korrekturen der sichtbaren Personen.
func (h *Handler) attHistory(ctx context.Context, people []attPerson) ([]attHistView, error) {
	ids := make([]string, len(people))
	for i, p := range people {
		ids[i] = p.ID
	}
	rs, err := h.db.Query(ctx, `SELECT COALESCE(NULLIF(a.person_name, ''), TRIM(u.first_name || ' ' || u.last_name), ''), a.subject, a.action, a.old_text, a.new_text, a.reason,
			COALESCE(TRIM(b.first_name || ' ' || b.last_name), ''), a.changed_at
		FROM attendance_history a LEFT JOIN users u ON u.id = a.user_id LEFT JOIN users b ON b.id = a.changed_by
		WHERE a.user_id = ANY($1::uuid[]) ORDER BY a.changed_at DESC, a.id DESC LIMIT $2`, ids, attHistoryShow)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []attHistView
	for rs.Next() {
		var v attHistView
		var at time.Time
		if err := rs.Scan(&v.Person, &v.Subject, &v.Action, &v.Old, &v.New, &v.Reason, &v.By, &at); err != nil {
			return nil, err
		}
		v.Subject = map[string]string{"attendance": "Anwesenheit", "work": "Arbeitszeit"}[v.Subject]
		v.Action = map[string]string{"add": "nachgetragen", "edit": "geändert", "delete": "gelöscht"}[v.Action]
		v.At = at.In(workLocation).Format(attTimeFmt)
		out = append(out, v)
	}
	return out, rs.Err()
}

// attSelect: gewählte Personen (Filter ?person=) innerhalb des erlaubten Kreises.
func attSelect(people []attPerson, sel string) []attPerson {
	if sel == "" {
		return people
	}
	for _, p := range people {
		if p.ID == sel {
			return []attPerson{p}
		}
	}
	return nil
}

// AttendancePage: GET /attendance
func (h *Handler) AttendancePage(w http.ResponseWriter, r *http.Request) {
	if h.db == nil || getUser(r) == nil {
		attDenied(w, r)
		return
	}
	people, err := h.attPeople(r)
	if err != nil {
		componentLog("anwesenheit").Error().Err(err).Msg("personen laden")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	if len(people) == 0 && !h.hasPerm(r, permAttendanceView) {
		attDenied(w, r)
		return
	}
	from, to := attRange(r)
	d := attPage{BaseData: h.baseData(r, "attendance", "Anwesenheit & Arbeitszeit", "Personal"), People: people,
		From: from.Format("2006-01-02"), To: to.Format("2006-01-02"), Person: r.URL.Query().Get("person"), Notice: attNotices[r.URL.Query().Get("n")]}
	d.CSV = h.hasPerm(r, permAttendanceView)
	if r.URL.Query().Get("n") == "fit" {
		d.Notice = attFitNotice(h.requestLang(r), r.URL.Query().Get("fs"), r.URL.Query().Get("fe"))
	}
	for _, k := range attKinds {
		d.Kinds = append(d.Kinds, struct{ Key, Label string }{k, attKindLabel[k]})
	}
	q := r.URL.Query()
	_, sd, st := planSelectionFrom(q)
	if d.Person == "" {
		d.PersonDept, d.Team = sd, st
		sight := planSight{}
		for _, p := range people {
			sight.ids = append(sight.ids, p.ID)
		}
		d.Selection = h.planSelectionLabel(r.Context(), h.requestLang(r), sight, "", sd, st)
		d.SelectionClear = planNodeLink("/attendance", q, "", "")
	}
	shown, err := h.attNarrow(r.Context(), people, d.Person, d.PersonDept, d.Team)
	if err == nil {
		if len(shown) > 0 {
			d.Rows, err = h.attLoad(r, shown, from, to)
			if err == nil {
				d.Hist, err = h.attHistory(r.Context(), shown)
			}
		}
		// der Baum links zeigt alle sichtbaren Personen, mit eigener schlanker Abfrage
		h.attachAttendanceTree(r, &d.BaseData, people, from, to)
	}
	if err != nil {
		componentLog("anwesenheit").Error().Err(err).Msg("auswertung")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	subs := h.subordinateSet(r.Context(), getUser(r).ID)
	for _, p := range shown {
		if _, ok := h.attFixFrom(r, p, subs); ok {
			d.CanEdit = true
			d.Fixable = append(d.Fixable, p)
		}
	}
	h.render(w, "attendance", d)
}

// csvCell schützt vor Formeln in Tabellenprogrammen.
func csvCell(s string) string {
	if s != "" && strings.ContainsAny(s[:1], "=+-@\t\r") {
		return "'" + s
	}
	return s
}

// AttendanceCSV: GET /attendance/export.csv
func (h *Handler) AttendanceCSV(w http.ResponseWriter, r *http.Request) {
	if h.db == nil || !h.hasPerm(r, permAttendanceView) {
		attDenied(w, r)
		return
	}
	people, err := h.attPeople(r)
	if err != nil {
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	from, to := attRange(r)
	var rows []attRow
	_, sd, st := planSelectionFrom(r.URL.Query())
	shown, err := h.attNarrow(r.Context(), people, r.URL.Query().Get("person"), sd, st)
	if err != nil {
		componentLog("anwesenheit").Error().Err(err).Msg("export: auswahl")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	if len(shown) > 0 {
		if rows, err = h.attLoad(r, shown, from, to); err != nil {
			componentLog("anwesenheit").Error().Err(err).Msg("export")
			http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="anwesenheit_%s_%s.csv"`, from.Format("2006-01-02"), to.Format("2006-01-02")))
	_, _ = w.Write([]byte("\xEF\xBB\xBF"))
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	_ = cw.Write([]string{"Person", "Datum", "Kommen", "Gehen", "Pause (Min)", "Anwesenheit netto (Min)", "Arbeit (Min)", "Soll laut Arbeitszeiten (Min)", "Hinweis"})
	for _, row := range rows {
		soll, note := "", ""
		if row.hasPlanned {
			soll = strconv.Itoa(row.plannedMin)
		}
		if row.Open {
			note = "Gehen fehlt"
		}
		_ = cw.Write([]string{csvCell(row.Person), row.Day, row.Kommen, row.Gehen, strconv.Itoa(row.PauseMin), strconv.Itoa(row.PresentMin), strconv.Itoa(row.WorkMin), soll, note})
	}
	cw.Flush()
}

// ---- Korrekturen ----

func attBack(w http.ResponseWriter, r *http.Request, code string) {
	q := url.Values{"n": {code}}
	for _, k := range attBackKeys {
		if v := r.FormValue("back_" + k); v != "" {
			q.Set(k, v)
		}
	}
	http.Redirect(w, r, "/attendance?"+q.Encode(), http.StatusSeeOther)
}

// attBackKeys: Auswahl der Seite, die nach einer Korrektur erhalten bleibt (Felder back_…).
var attBackKeys = []string{"von", "bis", "person", planDeptParam, planKindTeam}

// attBackFit: wie attBack mit dem Hinweis „eingepasst“ und der gebuchten Strecke (Unix-Sekunden in fs/fe).
func attBackFit(w http.ResponseWriter, r *http.Request, s, e time.Time) {
	q := url.Values{"n": {"fit"}, "fs": {strconv.FormatInt(s.Unix(), 10)}, "fe": {strconv.FormatInt(e.Unix(), 10)}}
	for _, k := range attBackKeys {
		if v := r.FormValue("back_" + k); v != "" {
			q.Set(k, v)
		}
	}
	http.Redirect(w, r, "/attendance?"+q.Encode(), http.StatusSeeOther)
}

// attFitNotice: Satz „eingepasst“ mit der Strecke aus fs/fe (Unix-Sekunden, Eingaben von außen). Ungültige,
// vertauschte, zu lange oder unplausible Werte → der Satz von „ok“.
func attFitNotice(lang, fs, fe string) string {
	a, errA := strconv.ParseInt(fs, 10, 64)
	b, errB := strconv.ParseInt(fe, 10, 64)
	lo, hi := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).Unix(), time.Now().Add(24*time.Hour).Unix()
	if errA != nil || errB != nil || a < lo || b > hi || b <= a || time.Duration(b-a)*time.Second > attWorkMax {
		return attNotices["ok"]
	}
	e := time.Unix(b, 0)
	return tr(lang, attNotices["fit"], timeSpanText(lang, time.Unix(a, 0), &e))
}

func attParseTime(s string) (time.Time, bool) {
	t, err := time.ParseInLocation(attInputFmt, strings.TrimSpace(s), workLocation)
	return t, err == nil
}

func (h *Handler) attHist(ctx context.Context, tx pgx.Tx, user, subject, action, ref, oldT, newT, reason, by string) error {
	_, err := tx.Exec(ctx, `INSERT INTO attendance_history (user_id, person_name, subject, action, ref_id, old_text, new_text, reason, changed_by)
		VALUES ($1::uuid, COALESCE((SELECT TRIM(first_name || ' ' || last_name) FROM users WHERE id = $1::uuid), ''), $2, $3, NULLIF($4, '')::uuid, $5, $6, $7, $8::uuid)`, user, subject, action, ref, oldT, newT, reason, by)
	return err
}

func attEvText(kind string, at time.Time) string {
	return attKindLabel[kind] + " " + at.In(workLocation).Format(attTimeFmt)
}

// attDeptOf: Abteilung der Person.
func (h *Handler) attDeptOf(ctx context.Context, uid string) (string, bool) {
	var d string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid AND NOT is_bot AND NOT is_system_user`, uid).Scan(&d); err != nil {
		return "", false
	}
	return d, true
}

// attCheckSeq prüft die Folge der Buchungen um die geänderte Zeit herum (±3 Tage) nach der Änderung.
// skip: Kennung der Buchung, die entfällt oder ersetzt wird; add: neue oder geänderte Buchung (kann leer sein).
func (h *Handler) attCheckSeq(ctx context.Context, tx pgx.Tx, uid, skip string, add *attEvent, around time.Time) (string, error) {
	lo, hi := around.AddDate(0, 0, -3), around.AddDate(0, 0, 3)
	var prev *string
	var prevKind string
	err := tx.QueryRow(ctx, `SELECT kind FROM attendance_events WHERE user_id = $1::uuid AND at < $2 AND id <> COALESCE(NULLIF($3, '')::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
		ORDER BY at DESC, created_at DESC LIMIT 1`, uid, lo, skip).Scan(&prevKind)
	start := attAbwesend
	if err == nil {
		prev = &prevKind
		start = attStateOf(*prev, time.Now(), time.Now())
	} else if err != pgx.ErrNoRows {
		return "", err
	}
	rs, err := tx.Query(ctx, `SELECT id::text, kind, at FROM attendance_events WHERE user_id = $1::uuid AND at >= $2 AND at <= $3 AND id <> COALESCE(NULLIF($4, '')::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
		ORDER BY at, created_at, id`, uid, lo, hi, skip)
	if err != nil {
		return "", err
	}
	var evs []attEvent
	for rs.Next() {
		var e attEvent
		if err := rs.Scan(&e.ID, &e.Kind, &e.At); err != nil {
			rs.Close()
			return "", err
		}
		evs = append(evs, e)
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return "", err
	}
	if add != nil {
		evs = append(evs, *add)
	}
	attSort(evs)
	return attValidate(start, evs), nil
}

func attReason(r *http.Request) (string, bool) {
	s := strings.TrimSpace(r.FormValue("reason"))
	if len([]rune(s)) > 200 {
		s = string([]rune(s)[:200])
	}
	return s, s != ""
}

// attGate: Darf die Anfrage Zeiten der Person korrigieren? Liefert die Begründung und
// den frühesten erlaubten Zeitpunkt (Null = alle, sonst eigener laufender Monat).
func (h *Handler) attGate(w http.ResponseWriter, r *http.Request, uid string) (reason string, from time.Time, ok bool) {
	if h.db == nil || getUser(r) == nil {
		attDenied(w, r)
		return "", from, false
	}
	_ = r.ParseForm()
	dept, found := h.attDeptOf(r.Context(), uid)
	if !found {
		attDenied(w, r)
		return "", from, false
	}
	from, ok = h.attFixFrom(r, attPerson{ID: uid, Dept: dept}, h.subordinateSet(r.Context(), getUser(r).ID))
	if !ok {
		attDenied(w, r)
		return "", from, false
	}
	rs, okR := attReason(r)
	if !okR {
		attBack(w, r, "reason")
		return "", from, false
	}
	return rs, from, true
}

// attFail: Meldung zur ungültigen Folge als Seite (der Text gehört nicht in die Adresse).
func (h *Handler) attFail(w http.ResponseWriter, r *http.Request, msg string) {
	http.Error(w, msg, http.StatusUnprocessableEntity)
}

// AttendanceEventAdd: POST /attendance/event (user, kind, at, reason)
func (h *Handler) AttendanceEventAdd(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	uid := r.FormValue("user")
	if !uuidInPathRe.MatchString(uid) {
		attBack(w, r, "gone")
		return
	}
	reason, from, ok := h.attGate(w, r, uid)
	if !ok {
		return
	}
	kind := r.FormValue("kind")
	at, okT := attParseTime(r.FormValue("at"))
	if !attKindOK(kind) {
		attBack(w, r, "kind")
		return
	}
	if !okT {
		attBack(w, r, "time")
		return
	}
	if at.After(time.Now().Add(5 * time.Minute)) {
		attBack(w, r, "future")
		return
	}
	if at.Before(from) {
		attBack(w, r, "month")
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		attBack(w, r, "err")
		return
	}
	defer tx.Rollback(ctx)
	if err := timecheck.Lock(ctx, tx, uid); err != nil {
		attBack(w, r, "err")
		return
	}
	if msg, err := h.attCheckSeq(ctx, tx, uid, "", &attEvent{Kind: kind, At: at}, at); err != nil {
		attBack(w, r, "err")
		return
	} else if msg != "" {
		h.attFail(w, r, msg)
		return
	}
	var id string
	by := getUser(r).ID
	if err := tx.QueryRow(ctx, `INSERT INTO attendance_events (user_id, kind, at, origin_via, created_by) VALUES ($1::uuid, $2, $3, $4, $5::uuid) RETURNING id::text`,
		uid, kind, at, zeitViaPDH, by).Scan(&id); err != nil {
		attBack(w, r, "err")
		return
	}
	if err := h.attHist(ctx, tx, uid, "attendance", "add", id, "", attEvText(kind, at), reason, by); err != nil || tx.Commit(ctx) != nil {
		attBack(w, r, "err")
		return
	}
	attBack(w, r, "ok")
}

// attEventOf lädt eine Buchung.
func (h *Handler) attEventOf(ctx context.Context, tx pgx.Tx, id string) (uid, kind string, at time.Time, err error) {
	err = tx.QueryRow(ctx, `SELECT user_id::text, kind, at FROM attendance_events WHERE id = $1::uuid FOR UPDATE`, id).Scan(&uid, &kind, &at)
	return
}

// AttendanceEventEdit: POST /attendance/event/{id}/edit (kind, at, reason)
func (h *Handler) AttendanceEventEdit(w http.ResponseWriter, r *http.Request) {
	h.attEventChange(w, r, false)
}

// AttendanceEventDelete: POST /attendance/event/{id}/delete (reason)
func (h *Handler) AttendanceEventDelete(w http.ResponseWriter, r *http.Request) {
	h.attEventChange(w, r, true)
}

func (h *Handler) attEventChange(w http.ResponseWriter, r *http.Request, del bool) {
	id := chi.URLParam(r, "id")
	if h.db == nil || !uuidInPathRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	var owner string
	if err := h.db.QueryRow(r.Context(), `SELECT user_id::text FROM attendance_events WHERE id = $1::uuid`, id).Scan(&owner); err != nil {
		attDenied(w, r) // gleiche Antwort, ob der Eintrag existiert oder nicht
		return
	}
	reason, from, ok := h.attGate(w, r, owner)
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		attBack(w, r, "err")
		return
	}
	defer tx.Rollback(ctx)
	if err := timecheck.Lock(ctx, tx, owner); err != nil {
		attBack(w, r, "err")
		return
	}
	uid, kind, at, err := h.attEventOf(ctx, tx, id)
	if err != nil {
		attBack(w, r, "gone")
		return
	}
	by := getUser(r).ID
	if at.Before(from) {
		attBack(w, r, "month")
		return
	}
	if del {
		if msg, err := h.attCheckSeq(ctx, tx, uid, id, nil, at); err != nil {
			attBack(w, r, "err")
			return
		} else if msg != "" {
			h.attFail(w, r, "Löschen nicht möglich: "+msg)
			return
		}
		if _, err := tx.Exec(ctx, `DELETE FROM attendance_events WHERE id = $1::uuid`, id); err != nil {
			attBack(w, r, "err")
			return
		}
		if err := h.attHist(ctx, tx, uid, "attendance", "delete", id, attEvText(kind, at), "", reason, by); err != nil || tx.Commit(ctx) != nil {
			attBack(w, r, "err")
			return
		}
		attBack(w, r, "ok")
		return
	}
	nk := r.FormValue("kind")
	nat, okT := attParseTime(r.FormValue("at"))
	if !attKindOK(nk) {
		attBack(w, r, "kind")
		return
	}
	if !okT {
		attBack(w, r, "time")
		return
	}
	if nat.After(time.Now().Add(5 * time.Minute)) {
		attBack(w, r, "future")
		return
	}
	if nat.Before(from) {
		attBack(w, r, "month")
		return
	}
	if msg, err := h.attCheckSeq(ctx, tx, uid, id, &attEvent{ID: id, Kind: nk, At: nat}, nat); err != nil {
		attBack(w, r, "err")
		return
	} else if msg != "" {
		h.attFail(w, r, msg)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE attendance_events SET kind = $2, at = $3 WHERE id = $1::uuid`, id, nk, nat); err != nil {
		attBack(w, r, "err")
		return
	}
	if err := h.attHist(ctx, tx, uid, "attendance", "edit", id, attEvText(kind, at), attEvText(nk, nat), reason, by); err != nil || tx.Commit(ctx) != nil {
		attBack(w, r, "err")
		return
	}
	attBack(w, r, "ok")
}

// AttendanceWorkEdit: POST /attendance/work/{id}/edit (start, end, reason)
func (h *Handler) AttendanceWorkEdit(w http.ResponseWriter, r *http.Request) {
	h.attWorkChange(w, r, false)
}

// AttendanceWorkDelete: POST /attendance/work/{id}/delete (reason)
func (h *Handler) AttendanceWorkDelete(w http.ResponseWriter, r *http.Request) {
	h.attWorkChange(w, r, true)
}

func (h *Handler) attWorkChange(w http.ResponseWriter, r *http.Request, del bool) {
	id := chi.URLParam(r, "id")
	if h.db == nil || !uuidInPathRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	var owner string
	if err := h.db.QueryRow(ctx, `SELECT user_id::text FROM work_sessions WHERE id = $1::uuid`, id).Scan(&owner); err != nil {
		attDenied(w, r) // gleiche Antwort, ob der Eintrag existiert oder nicht
		return
	}
	reason, from, ok := h.attGate(w, r, owner)
	if !ok {
		return
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		attBack(w, r, "err")
		return
	}
	defer tx.Rollback(ctx)
	// Sperrreihenfolge (Zeit 1): erst die Person (wie Terminal und Zeiterfassung), dann die Zeile
	if err := timecheck.Lock(ctx, tx, owner); err != nil {
		attBack(w, r, "err")
		return
	}
	var rt, title, refID, infra, via, rowOwner string
	var st time.Time
	var en *time.Time
	var entry *string
	var forgotten, pending bool
	var assetID, activityID, text string
	if err := tx.QueryRow(ctx, `SELECT w.ref_type, w.title, w.ref_id::text, COALESCE(w.infrastructure_id::text, ''), w.started_at, w.ended_at, w.time_entry_id::text, w.forgotten, w.origin_via,
			COALESCE((SELECT t.pending FROM time_entries t WHERE t.id = w.time_entry_id), false),
			COALESCE(w.it_asset_id::text, ''), COALESCE(w.activity_id::text, ''), COALESCE(w.description, ''), w.user_id::text
		FROM work_sessions w WHERE w.id = $1::uuid FOR UPDATE OF w`, id).Scan(&rt, &title, &refID, &infra, &st, &en, &entry, &forgotten, &via, &pending, &assetID, &activityID, &text, &rowOwner); err != nil || rowOwner != owner {
		attBack(w, r, "gone")
		return
	}
	if st.Before(from) { // eigene Zeit aus einem früheren Monat
		attBack(w, r, "month")
		return
	}
	// Ablehnung der Schreibstelle (Überschneidung, Zukunft …): Seite mit dem Satz, nichts gespeichert; sonst nie
	// der Wortlaut der Datenbank
	timeFailed := func(err error) {
		var rf *database.Refusal
		if errors.As(database.Refused(err), &rf) {
			h.attFail(w, r, rf.Msg)
			return
		}
		componentLog("zeit").Error().Err(err).Msg("arbeitszeit korrigieren")
		attBack(w, r, "err")
	}
	tw := h.timeWriter()
	by := getUser(r).ID
	_ = via
	// Fremde Arbeitszeit an einer Anlage im Bau (Anlage der Buchung oder ihres Vorgangs): nur
	// Mitglieder – sonst wie ein unbekannter Eintrag (timeEntryLocked, time_list.go)
	if u := getUser(r); u == nil || (owner != u.ID && h.timeEntryLocked(r, timeEntryCur{UserID: owner, InfraID: infra, RefType: rt, RefID: refID})) {
		attDenied(w, r)
		return
	}
	if en == nil {
		attBack(w, r, "running")
		return
	}
	// Zeiteintrag am Vorgang: nur solange unbestätigt oder mit dem Recht am Vorgang (Abteilung der
	// Anlage, Bau-Sperre: recordPermFor) änderbar
	// Eigene Arbeitszeit des laufenden Monats korrigiert die Person selbst (wie unter /time).
	ownThisMonth := owner == by && !st.Before(correctMonthStart())
	if zeitTargetKind(rt) == "" && !ownThisMonth && (entry == nil || !pending) {
		u := getUser(r)
		if h.rbac == nil || u == nil || !h.recordPermFor(ctx, u.ID, string(u.Role), zeitKindOf(rt).EditPerm, rt, refID) {
			http.Error(w, "Diese Zeit gehört zu einem Vorgang und ist bestätigt – bitte direkt am Vorgang korrigieren (dort braucht es das Bearbeitungsrecht für den Vorgang).", http.StatusForbidden)
			return
		}
	}
	// Vorgang archiviert (Festlegung 8): nur wer fremde Zeiten in der Abteilung der Buchung
	// bearbeiten darf (mayEditOtherTime); den Grund verlangt attGate schon, er geht in den
	// Verlauf des Vorgangs (itemHist).
	if zeitTargetKind(rt) == "" && refID != "" && h.recordArchived(ctx, rt, refID) &&
		!h.mayEditOtherTime(r, timeEntryCur{UserID: owner, InfraID: infra, RefType: rt, RefID: refID}) {
		lang := h.requestLang(r)
		http.Error(w, tr(lang, "Archiviert – zuerst aus dem Archiv zurückholen.")+" "+
			tr(lang, "Zeitbuchungen archivierter Vorgänge ändert nur, wer fremde Zeiten bearbeiten darf."), http.StatusLocked)
		return
	}
	what := zeitKindLabelWhat(rt, title)
	oldT := fmt.Sprintf("%s, %s–%s", what, st.In(workLocation).Format(attTimeFmt), en.In(workLocation).Format("15:04"))
	if forgotten {
		oldT += " (vergessen)"
	}
	itemHist := func(action, newT string) {
		if zeitTargetKind(rt) != "" {
			return
		}
		msg := "Arbeitszeit in PDH " + action + ": " + oldT
		if newT != "" {
			msg += " → " + newT
		}
		h.vorgHistory(ctx, historyRef(rt), refID, "time", "Arbeitszeit", oldT, newT, msg+" – "+reason, by, zeitViaPDH, "PDH", []string{owner})
	}
	if del {
		if entry != nil {
			if _, err := tw.Delete(ctx, tx, *entry, owner); err != nil && !errors.Is(err, timecheck.ErrNotFound) {
				timeFailed(err)
				return
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM work_sessions WHERE id = $1::uuid`, id); err != nil {
			attBack(w, r, "err")
			return
		}
		if err := h.attHist(ctx, tx, owner, "work", "delete", id, oldT, "", reason, by); err != nil || tx.Commit(ctx) != nil {
			attBack(w, r, "err")
			return
		}
		itemHist("gelöscht", "")
		attBack(w, r, "ok")
		return
	}
	ns, ok1 := attParseTime(r.FormValue("start"))
	ne, ok2 := attParseTime(r.FormValue("end"))
	if !ok1 || !ok2 {
		attBack(w, r, "time")
		return
	}
	// Das Formular kennt nur Minuten (wie die Zeiterfassung, keepSameMinute): dieselbe Minute = unverändert, die
	// gespeicherten Sekunden bleiben. Bleiben beide Zeiten und ist nichts nachzubuchen (keine vergessene Arbeit, die
	// Buchung gibt es schon bzw. es ist keine Arbeit am Vorgang), ändert sich nichts – kein Einpassen, kein Verlauf.
	ksStart, ksEnd := keepSameMinute(ns, &ne, st, en)
	ns, ne = ksStart, *ksEnd
	if ns.Before(from) {
		attBack(w, r, "month")
		return
	}
	if ns.Equal(st) && ne.Equal(*en) && !forgotten && (entry != nil || zeitTargetKind(rt) != "") {
		attBack(w, r, "same")
		return
	}
	if !ne.After(ns) {
		attBack(w, r, "order")
		return
	}
	if ne.Sub(ns) > attWorkMax {
		attBack(w, r, "long")
		return
	}
	if ne.After(time.Now().Add(5 * time.Minute)) {
		attBack(w, r, "future")
		return
	}
	var clash bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_sessions WHERE user_id = $1::uuid AND id <> $2::uuid AND started_at < $4 AND COALESCE(ended_at, 'infinity'::timestamptz) > $3)`, owner, id, ns, ne).Scan(&clash); err != nil {
		attBack(w, r, "err")
		return
	}
	if clash {
		attBack(w, r, "overlap")
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE work_sessions SET started_at = $2, ended_at = $3, forgotten = false WHERE id = $1::uuid`, id, ns, ne); err != nil {
		attBack(w, r, "err")
		return
	}
	// Zeiten über die Schreibstelle (Zeit 1, 7b): eine Korrektur – überschneidet sich die Zeitbuchung, wird sie in
	// die längste freie Strecke eingepasst (FitEdit), ohne freie Lücke abgelehnt. Die Arbeitszeit (Sitzung) bleibt
	// wie eingegeben (Festlegung 8: deren Überschneidung mit anderer Arbeit prüft die Abfrage oben).
	// AllowMissingTarget: schon geleistete Arbeit darf auch auf eine gelöschte Aufgabe nachgetragen werden.
	opts := timecheck.Opts{Mode: timecheck.FitEdit, ActorID: by, AllowMissingTarget: true}
	var fitted *timecheck.Result // eingepasste Zeitbuchung (für den Hinweis mit der gebuchten Strecke)
	note := func(res timecheck.Result) {
		if res.Shortened && res.EndedAt != nil {
			fitted = &res
		}
	}
	create := func(e timecheck.Entry) (string, error) {
		res, err := tw.Create(ctx, tx, e, opts)
		if err == nil {
			note(res)
		}
		return res.ID, err
	}
	var newEntry string
	if entry != nil {
		res, err := tw.Change(ctx, tx, *entry, owner, timecheck.Change{StartedAt: ns, EndedAt: &ne}, opts)
		if err != nil && !errors.Is(err, timecheck.ErrNotFound) {
			timeFailed(err)
			return
		}
		if err == nil {
			note(res)
		}
	} else if tk := zeitTargetKind(rt); tk != "" {
		// Anlage, IT-Asset, Sonstiges: nur eine vergessene Sitzung, nun geprüft, bekommt jetzt ihren Zeiteintrag
		// (ältere Anlagen-Sitzungen ohne Buchung bleiben ohne)
		if forgotten {
			eid, err := create(timecheck.Entry{UserID: owner, RefType: "production", RefID: refID, Description: h.zeitSessionDescription(ctx, tk, refID, title, text),
				StartedAt: ns, EndedAt: &ne, InfrastructureID: infra, ITAssetID: assetID, TargetKind: tk, OriginVia: zeitViaPDH})
			if err != nil {
				timeFailed(err)
				return
			}
			if err := timecheck.SetActivity(ctx, tx, eid, activityID); err != nil {
				attBack(w, r, "err")
				return
			}
			newEntry = eid
		}
	} else {
		// vergessene (oder ohne Buchung beendete) Arbeit, nun geprüft: der Zeiteintrag am Vorgang entsteht jetzt
		eid, err := create(timecheck.Entry{UserID: owner, RefType: rt, RefID: refID,
			Description: "Arbeit am Terminal: " + zeitKindOf(rt).Label + ": " + title + " – in PDH geprüft und korrigiert",
			StartedAt:   ns, EndedAt: &ne, InfrastructureID: infra, OriginVia: zeitViaPDH})
		if err != nil {
			timeFailed(err)
			return
		}
		newEntry = eid
	}
	if newEntry != "" {
		if _, err := tx.Exec(ctx, `UPDATE work_sessions SET time_entry_id = $2::uuid WHERE id = $1::uuid`, id, newEntry); err != nil {
			attBack(w, r, "err")
			return
		}
	}
	newT := fmt.Sprintf("%s, %s–%s", what, ns.In(workLocation).Format(attTimeFmt), ne.In(workLocation).Format("15:04"))
	if fitted != nil { // die Arbeitszeit bleibt wie eingegeben, gebucht ist die eingepasste Strecke – beide Verläufe nennen sie
		newT += timeBookedSuffix(*fitted)
	}
	if err := h.attHist(ctx, tx, owner, "work", "edit", id, oldT, newT, reason, by); err != nil || tx.Commit(ctx) != nil {
		attBack(w, r, "err")
		return
	}
	itemHist("geändert", newT)
	if fitted != nil {
		attBackFit(w, r, fitted.StartedAt, *fitted.EndedAt)
		return
	}
	attBack(w, r, "ok")
}
