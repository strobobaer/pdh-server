package web

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Widget „Aktuelle Störungen“ (Type list_faults): im Einstellungsbereich (Config-Art „vorg“) wählt
// man genau EINE Vorgangsart (Störung, Wartung, Ticket, Aufgabe) und ob der Zähler offener Vorgänge
// angezeigt wird. Ohne Wahl gilt Störung (Altbestand unverändert). Die Karte heißt wie die Art und
// lässt sich in der Karte zwischen Liste, Kachel und Board umschalten (pdh.wv.<id> im Browser).

// wvLimit: so viele Vorgänge lädt der Server höchstens (die Karte zeigt, so viele Platz ist, und scrollt).
const wvLimit = 200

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

func (k wvKind) from(cond string) string {
	in := "'" + strings.Join(k.Statuses, "','") + "'"
	return fmt.Sprintf(`FROM %s r LEFT JOIN infrastructure i ON i.id = r.infrastructure_id WHERE r.status::text IN (%s) AND r.archived_at IS NULL%s`, k.Table, in, cond)
}

func loadListFaults(h *Handler, ctx context.Context, uid string, inst WidgetInstance, can func(string) bool) (any, error) {
	lang := ctxLang(ctx)
	k := wvKindByKey(inst.Config["art"])
	if can != nil && !can(k.Perm) {
		return widgetList{}, nil
	}
	cond, args := sightSQL(h.scopeForUserID(ctx, uid), k.Ref, "r", 0)
	rows, err := h.db.Query(ctx, fmt.Sprintf(`SELECT r.id::text, r.title::text, r.status::text, %s::text, COALESCE(i.name, ''), %s, r.due_date::date
		%s ORDER BY %s DESC LIMIT %d`, k.Prio, k.At, k.from(cond), k.At, wvLimit), args...)
	if err != nil {
		return nil, err
	}
	type row struct {
		id, title, status, prio, infra string
		at                             time.Time
		due                            *time.Time
	}
	var got []row
	var waiting []string
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.title, &r.status, &r.prio, &r.infra, &r.at, &r.due); err != nil {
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
	today := localDayStart(time.Now())
	var out []listItem
	for _, r := range got {
		sub := tr(lang, statusLabel(r.status)) + " · " + timeAgo(r.at)
		if until, ok := marks[r.id]; ok {
			text, _ := waitBadge(lang, until, time.Now())
			sub += " · " + text
		}
		if r.infra != "" {
			sub = r.infra + " · " + sub
		}
		it := listItem{Icon: recordIcon(k.Icon), Title: r.title, Sub: sub, URL: k.URL + r.id, FeedKind: k.Key, FeedID: r.id, Status: r.status}
		switch {
		case k.Key == "fault":
			sev := tr(lang, severityWord(r.prio))
			it.Badge, it.BadgeClass = sev, severityClass(sev)
		case r.due != nil && r.status != waitStatus:
			if r.due.Before(today) {
				it.Badge, it.BadgeClass = tr(lang, "überfällig"), "b-red"
			} else if r.due.Format("2006-01-02") == today.Format("2006-01-02") {
				it.Badge, it.BadgeClass = tr(lang, "heute"), "b-amber"
			}
		}
		if k.Key == "fault" || k.Key == "ticket" {
			it.refType, it.id = k.Key, r.id
		}
		out = append(out, it)
	}
	listOrigins(ctx, h, out, h.syncVisibleForUID(ctx, uid))
	res := widgetList{Items: out, Cols: wvBoardCols(lang, k, out)}
	if widgetCounterOn(inst.Config) {
		var n int
		if err := h.db.QueryRow(ctx, `SELECT COUNT(*) `+k.from(cond), args...).Scan(&n); err == nil {
			res.Counter = tr(lang, "%d offen", n)
		}
	}
	return res, nil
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
