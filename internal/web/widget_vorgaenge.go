package web

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/urgency"
	"pdh/internal/core/vorgnr"
	"pdh/internal/modules/maintenance"
)

// Widget „Aktuelle Störungen“ (Type list_faults): im Einstellungsbereich (Config-Art „vorg“) wählt
// man genau EINE Vorgangsart (Störung, Wartung, Ticket, Aufgabe), ob der Zähler offener Vorgänge
// angezeigt wird und bis zu wie vielen Tagen im Voraus fällige Vorgänge erscheinen. Ohne Wahl gilt
// Störung (Altbestand unverändert). Die Karte heißt wie die Art und lässt sich in der Karte
// zwischen Liste, Kachel und Board umschalten (pdh.wv.<id> im Browser). Vorgänge mit Schweregrad
// hoch stehen zuerst (darin nach Fälligkeit, dann der älteste zuerst; Regel in internal/core/urgency) und tragen die Farbe aus Server-Einstellungen →
// Erscheinungsbild (highrow_style.go); ein Klick auf die Zeile klappt sie wie im Leitstand auf.

// wvLimit: so viele Vorgänge lädt der Server höchstens (die Karte zeigt, so viele Platz ist, und scrollt).
const wvLimit = 200

// wvDaysDefault: Vorgänge, die erst später als so viele Tage fällig sind, entfallen (0 = alle zeigen).
const wvDaysDefault = 14

// wvKind: eine wählbare Vorgangsart des Widgets.
type wvKind struct {
	Key      string // Wert in Config „art“
	Ref      string // Art der Abteilungsbegrenzung (sightSQL)
	Table    string
	Perm     string // Ansichtsrecht ("" = keines, wie bei „Mir zugewiesen“)
	URL      string // Detailseite (Präfix)
	Title    string // Titel der Karte (Quelltext deutsch)
	Statuses []string
	At       string // Zeitpunkt, nach dem sortiert wird
	Prio     string // Spalte der Dringlichkeit
	Icon     string // Art für recordIcon
}

var wvKinds = []wvKind{
	{"fault", "fault", "faults", "faults.view", "/faults/", "Aktuelle Störungen",
		[]string{"detected", "analyzing", "in_progress", "pending"}, "COALESCE(r.detected_at, r.created_at)", "r.severity", "fault"},
	{"maintenance", "maintenance_task", "maintenance_tasks", "maintenance.view", "/maintenance/tasks/", "Aktuelle Wartungen",
		[]string{"open", "in_progress", "pending"}, "r.created_at", "r.priority", "maintenance_task"},
	{"ticket", "ticket", "tickets", "tickets.view", "/tickets/", "Aktuelle Tickets",
		[]string{"open", "in_progress", "pending"}, "r.created_at", "r.priority", "ticket"},
	{"task", "task", "tasks", "", "/tasks/", "Aktuelle Aufgaben",
		[]string{"open", "in_progress", "pending"}, "r.created_at", "r.priority", "task"},
}

func wvKindByKey(k string) wvKind {
	for _, x := range wvKinds {
		if x.Key == strings.TrimSpace(k) {
			return x
		}
	}
	return wvKinds[0]
}

// widgetArt: die gewählte Art aus der Config; leer oder unbekannt = Störung.
func widgetArt(cfg map[string]string) string { return wvKindByKey(cfg["art"]).Key }

// widgetArtText: gespeicherte Form („fault“ = Vorgabe wird nicht gespeichert).
func widgetArtText(cfg map[string]string) string {
	if a := widgetArt(cfg); a != "fault" {
		return a
	}
	return ""
}

// widgetTitle: Titel der Karte nach der gewählten Art.
func widgetTitle(cfg map[string]string) string { return wvKindByKey(cfg["art"]).Title }

// widgetCounterOn: Zähler anzeigen (Vorgabe an; nur „0“ schaltet ab).
func widgetCounterOn(cfg map[string]string) bool { return cfg["zaehler"] != "0" }

// widgetDays: Zeitspanne der Fälligkeit aus der Config (leer/ungültig = 14 Tage, 0 = keine Begrenzung).
func widgetDays(cfg map[string]string) int {
	n, err := strconv.Atoi(strings.TrimSpace(cfg["tage"]))
	if err != nil || n < 0 || n > 365 {
		return wvDaysDefault
	}
	return n
}

// widgetDaysText: gespeicherte Form (die Vorgabe wird nicht gespeichert).
func widgetDaysText(cfg map[string]string) string {
	if n := widgetDays(cfg); n != wvDaysDefault {
		return strconv.Itoa(n)
	}
	return ""
}

// wvCol: eine Spalte des Boards (ein Status).
type wvCol struct {
	Title string
	Items []listItem
}

// widgetList: Inhalt des Widgets – Zeilen, Board-Spalten und die Zählzeile ("" = keine).
type widgetList struct {
	Items   []listItem
	Cols    []wvCol
	Counter string
}

// listRows / listCounter / listCols: für die Vorlage (Daten sind Zeilen oder widgetList).
func listRows(d any) []listItem {
	switch v := d.(type) {
	case widgetList:
		return v.Items
	case []listItem:
		return v
	}
	return nil
}

func listCounter(d any) string {
	if v, ok := d.(widgetList); ok {
		return v.Counter
	}
	return ""
}

func listCols(d any) []wvCol {
	if v, ok := d.(widgetList); ok {
		return v.Cols
	}
	return nil
}

// from: FROM/WHERE einer Art – nur offene Vorgänge; was erst später als days Tage fällig ist, entfällt
// (ohne Termin und Überfälliges bleibt sichtbar; days 0 = keine Begrenzung).
func (k wvKind) from(cond string, days int) string {
	in := "'" + strings.Join(k.Statuses, "','") + "'"
	due := ""
	if days > 0 {
		due = fmt.Sprintf(` AND (r.due_date IS NULL OR r.due_date::date <= CURRENT_DATE + %d)`, days)
	}
	return fmt.Sprintf(`FROM %s r LEFT JOIN infrastructure i ON i.id = r.infrastructure_id WHERE r.status::text IN (%s) AND r.archived_at IS NULL%s%s`, k.Table, in, due, cond)
}

// who: Zuständige (Person oder Gruppe, weitere als „+n“) wie in der Vorgangstafel.
func (k wvKind) who() string {
	return `COALESCE((SELECT au.first_name || ' ' || au.last_name FROM users au WHERE au.id = r.assigned_to),
		(SELECT g.name FROM user_groups g WHERE g.id = r.assigned_group_id), '') || ` + assigneeMoreSQL(k.Key, "r")
}

func loadListFaults(h *Handler, ctx context.Context, uid string, inst WidgetInstance, can func(string) bool) (any, error) {
	lang := ctxLang(ctx)
	k := wvKindByKey(inst.Config["art"])
	if can != nil && !can(k.Perm) {
		return widgetList{}, nil
	}
	days := widgetDays(inst.Config)
	cond, args := sightSQL(h.scopeForUserID(ctx, uid), k.Ref, "r", 0)
	// Dringlichkeit (internal/core/urgency): hoch/kritisch zuerst, dann Fälligkeit, dann Anlagedatum
	nr := "''"
	if art, ok := vorgnr.ArtOf(k.Key); ok {
		nr = vorgnr.SQL(art, "r")
	}
	rows, err := h.db.Query(ctx, fmt.Sprintf(`SELECT r.id::text, `+nr+`, r.title::text, r.status::text, %s::text, COALESCE(i.name, ''), %s, r.due_date::date,
		%s, COALESCE((SELECT a.action FROM global_dashboard_actions a WHERE a.ref_type = '%s' AND a.ref_id = r.id ORDER BY a.created_at DESC LIMIT 1), ''), %s
		%s ORDER BY %s LIMIT %d`,
		k.Prio, k.At, k.who(), k.Key, plannedColumn(k.Key, "r."), k.from(cond, days), urgency.OrderBy(k.Prio, "r.due_date", k.At, "r.id"), wvLimit), args...)
	if err != nil {
		return nil, err
	}
	type row struct {
		id, nr, title, status, prio, infra, who, last string
		at                                            time.Time
		due                                           *time.Time
		planned                                       bool
	}
	var got []row
	var waiting []string
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.nr, &r.title, &r.status, &r.prio, &r.infra, &r.at, &r.due, &r.who, &r.last, &r.planned); err != nil {
			rows.Close()
			return nil, err
		}
		if r.status == waitStatus {
			waiting = append(waiting, r.id)
		}
		got = append(got, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	marks := h.waitMarks(ctx, waiting)
	var paused map[string]maintenance.PauseInfo
	var late map[string]bool
	if k.Key == "maintenance" {
		paused = h.maintPaused(ctx, waiting)
		late = h.maintLate(ctx, waiting)
	}
	today := localDayStart(time.Now())
	// Fertigstellen: nur mit dem Recht der Art (der Abschluss-Assistent prüft je Vorgang noch einmal)
	// Wie im Leitstand (work_row_acts.go): ohne Recht bleibt der Knopf sichtbar, aber ausgegraut; „Zuweisen“
	// steht bei Vorgängen ohne Person und Gruppe.
	rowDone, rowAssign := rowBtnNone, rowBtnNone
	canAssign := false
	if ck, ok := completionKinds[k.Key]; ok {
		rowDone = rowBtnOff
		if can == nil || can(ck.DonePerm) || can(ck.EditPerm) {
			rowDone = rowBtnOn
		}
		canAssign = can == nil || can(ck.EditPerm)
	}
	var out []listItem
	for _, r := range got {
		sub := tr(lang, statusLabel(r.status)) + " · " + timeAgo(r.at)
		if until, ok := marks[r.id]; ok {
			text, _ := waitBadge(lang, until, time.Now())
			if p, ok := paused[r.id]; ok {
				text = pauseWaitText(maintPauseText(lang, p), text, until)
			}
			sub += " · " + text
		}
		if r.infra != "" {
			sub = r.infra + " · " + sub
		}
		it := listItem{Icon: recordIcon(k.Icon), Nr: r.nr, Title: r.title, Sub: sub, URL: k.URL + r.id, FeedKind: k.Key, FeedID: r.id, Status: r.status,
			Planned: r.planned, Who: r.who, Last: r.last, StatusText: tr(lang, statusLabel(r.status)), Infra: r.infra, RowDone: rowDone}
		if rowDone != rowBtnNone && r.who == "" {
			rowAssign = rowBtnOff
			if canAssign {
				rowAssign = rowBtnOn
			}
			it.RowAssign = rowAssign
		}
		if r.due != nil {
			it.Due, it.DueClass = r.due.Format("02.01."), "b-gray"
			if r.status != waitStatus || late[r.id] {
				if r.due.Before(today) {
					it.DueClass = "b-red"
				} else if r.due.Format("2006-01-02") == today.Format("2006-01-02") {
					it.DueClass = "b-amber"
				}
			}
		}
		it.Sev = sevRowClass(r.prio, false)
		if k.Key == "fault" {
			sev := tr(lang, severityWord(r.prio))
			it.Badge, it.BadgeClass = sev, severityClass(sev)
		} else if r.prio != "" {
			it.Badge, it.BadgeClass = tr(lang, priorityWord(r.prio)), priorityBadgeClass(r.prio)
		}
		if k.Key == "fault" || k.Key == "ticket" {
			it.refType, it.id = k.Key, r.id
		}
		out = append(out, it)
	}
	listOrigins(ctx, h, out, h.syncVisibleForUID(ctx, uid))
	res := widgetList{Items: out, Cols: wvBoardCols(lang, k, out)}
	if widgetCounterOn(inst.Config) {
		var n, planned int
		pl := plannedColumn(k.Key, "r.")
		if err := h.db.QueryRow(ctx, `SELECT COUNT(*) FILTER (WHERE NOT `+pl+`), COUNT(*) FILTER (WHERE `+pl+`) `+k.from(cond, days), args...).Scan(&n, &planned); err == nil {
			res.Counter = withPlanned(lang, tr(lang, "%d offen", n), planned)
		}
	}
	return res, nil
}

func priorityWord(p string) string {
	switch p {
	case "critical":
		return "Kritisch"
	case "high":
		return "Hoch"
	case "medium":
		return "Mittel"
	case "low":
		return "Niedrig"
	}
	return p
}

func priorityBadgeClass(p string) string {
	switch p {
	case "critical", "high":
		return "b-red"
	case "medium":
		return "b-amber"
	}
	return "b-gray"
}

// wvBoardCols: die Zeilen nach Status in Spalten (Reihenfolge der Status der Art).
func wvBoardCols(lang string, k wvKind, items []listItem) []wvCol {
	cols := make([]wvCol, len(k.Statuses))
	for i, s := range k.Statuses {
		cols[i].Title = tr(lang, statusLabel(s))
		for _, it := range items {
			if it.Status == s {
				cols[i].Items = append(cols[i].Items, it)
			}
		}
	}
	return cols
}
