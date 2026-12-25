package web

// Übersicht der Benutzerverwaltung (0.82.415): Widgets für /uebersicht/benutzer und die
// Startseite. Alle prüfen „Benutzer verwalten“ und lesen über dieselben Quellen wie die
// Benutzerliste (users.List, peopleSight) – sie zählen nie mehr Personen, als die Liste zeigt.

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"pdh/internal/core/users"
)

// overviewUsersKey: Schlüssel der Übersicht (/uebersicht/benutzer). Kein Bereich der Leiste –
// die Seite gehört zum Bereich Verwaltung.
const overviewUsersKey = "benutzer"

const overviewUsersURL = "/uebersicht/" + overviewUsersKey

const permUsersManage = "system.manage_users"

// userOverviewRow: eine Person, wie die Widgets sie zählen.
type userOverviewRow struct {
	ID, Name, DeptID, Role string
	Active, System         bool
	Seen                   *time.Time // zuletzt im PDH angemeldet; nil = nie
}

// userOverviewRows: die Personen, die die Benutzerliste der angemeldeten Person zeigt (ohne die
// technischen Konten PDH-System und Gast). ok = false: kein Recht.
func (h *Handler) userOverviewRows(ctx context.Context, uid string) (rows []userOverviewRow, ok bool, err error) {
	r, err := h.areaRequest(ctx, uid, permUsersManage)
	if r == nil || err != nil || h.users == nil {
		return nil, false, err
	}
	all, ids := h.peopleSight(r)
	list, err := h.users.List(ctx)
	if err != nil {
		return nil, false, err
	}
	depts, err := h.userDepartmentIDs(ctx)
	if err != nil {
		return nil, false, err
	}
	seen := map[string]time.Time{}
	q, err := h.db.Query(ctx, `SELECT id::text, last_seen_at FROM users WHERE last_seen_at IS NOT NULL`)
	if err != nil {
		return nil, false, err
	}
	defer q.Close()
	for q.Next() {
		var id string
		var at time.Time
		if err := q.Scan(&id, &at); err != nil {
			return nil, false, err
		}
		seen[id] = at
	}
	if err := q.Err(); err != nil {
		return nil, false, err
	}
	return userRowsFrom(list, depts, seen, all, ids), true, nil
}

// userRowsFrom: die Zeilen aus den Quellen, nach Namen sortiert und auf die Sicht beschränkt.
func userRowsFrom(list []*users.User, depts map[string]string, seen map[string]time.Time, all bool, ids map[string]bool) []userOverviewRow {
	var out []userOverviewRow
	for _, u := range list {
		if u.ID == pdhSystemUserID || u.ID == pdhGuestUserID || (!all && !ids[u.ID]) {
			continue
		}
		row := userOverviewRow{ID: u.ID, Name: strings.TrimSpace(u.FirstName + " " + u.LastName), DeptID: depts[u.ID],
			Role: string(u.Role), Active: u.Active, System: u.IsSystemUser}
		if at, ok := seen[u.ID]; ok {
			row.Seen = &at
		}
		out = append(out, row)
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// userOpenReasons: was an einem aktiven Konto einer Person noch fehlt (Gerätekonten zählen nicht).
func userOpenReasons(u userOverviewRow, roles map[string]string, lang string) []string {
	if !u.Active || u.System {
		return nil
	}
	var out []string
	if u.DeptID == "" {
		out = append(out, tr(lang, "Ohne Abteilung"))
	}
	if u.Role == "" || (len(roles) > 0 && roles[u.Role] == "") {
		out = append(out, tr(lang, "Ohne Rolle"))
	}
	if u.Seen == nil {
		out = append(out, tr(lang, "Nie angemeldet"))
	}
	return out
}

func userURL(id string) string { return "/users/" + url.PathEscape(id) }

func loadStatUsers(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	rows, ok, err := h.userOverviewRows(ctx, uid)
	if !ok || err != nil {
		return statNone("/users"), err
	}
	active := 0
	for _, u := range rows {
		if u.Active {
			active++
		}
	}
	return statData{Value: fmt.Sprint(active), Sub: tr(ctxLang(ctx), "%d deaktiviert", len(rows)-active), Color: "blue", URL: "/users?inactive=1"}, nil
}

func loadStatUsersNever(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	rows, ok, err := h.userOverviewRows(ctx, uid)
	if !ok || err != nil {
		return statNone("/users"), err
	}
	never, total := 0, 0
	for _, u := range rows {
		if u.Active && !u.System {
			total++
			if u.Seen == nil {
				never++
			}
		}
	}
	return statData{Value: fmt.Sprint(never), Sub: tr(ctxLang(ctx), "von %d aktiven Personen", total), Color: "amber", URL: "/users"}, nil
}

// loadListUsersOpen: aktive Personen ohne Abteilung, ohne Rolle oder nie angemeldet.
func loadListUsersOpen(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	rows, ok, err := h.userOverviewRows(ctx, uid)
	if !ok || err != nil {
		return []listItem(nil), err
	}
	lang, roles := ctxLang(ctx), h.roleLabelMap(ctx)
	var out []listItem
	for _, u := range rows {
		if why := userOpenReasons(u, roles, lang); len(why) > 0 {
			out = append(out, listItem{Icon: "ti-user-question", Title: u.Name, Sub: joinSub(why...), URL: userURL(u.ID)})
		}
	}
	return out, nil
}

// loadListUsersRecent: die zuletzt angemeldeten Personen.
func loadListUsersRecent(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	rows, ok, err := h.userOverviewRows(ctx, uid)
	if !ok || err != nil {
		return []listItem(nil), err
	}
	rows = slices.DeleteFunc(rows, func(u userOverviewRow) bool { return u.Seen == nil || !u.Active || u.System })
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Seen.After(*rows[j].Seen) })
	roles := h.roleLabelMap(ctx)
	var out []listItem
	for _, u := range rows[:min(len(rows), 8)] {
		out = append(out, listItem{Icon: "ti-user-check", Title: u.Name, Sub: joinSub(u.Seen.Local().Format("02.01.2006 15:04"), roles[u.Role]), URL: userURL(u.ID)})
	}
	return out, nil
}

// userGroupItems: Zeilen „Name – Anzahl“, die größte Gruppe zuerst.
func userGroupItems(count map[string]int, name func(string) string, link func(string) string, icon string) []listItem {
	keys := make([]string, 0, len(count))
	for k := range count {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if count[keys[i]] != count[keys[j]] {
			return count[keys[i]] > count[keys[j]]
		}
		return strings.ToLower(name(keys[i])) < strings.ToLower(name(keys[j]))
	})
	var out []listItem
	for _, k := range keys {
		out = append(out, listItem{Icon: icon, Title: name(k), URL: link(k), Badge: fmt.Sprint(count[k]), BadgeClass: "b-gray"})
	}
	return out
}

func loadListUsersDept(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	rows, ok, err := h.userOverviewRows(ctx, uid)
	if !ok || err != nil {
		return []listItem(nil), err
	}
	names := map[string]string{}
	for _, d := range h.loadDepartments(ctx) {
		names[d.ID] = d.Name
	}
	count := map[string]int{}
	for _, u := range rows {
		if u.Active {
			id := u.DeptID
			if names[id] == "" {
				id = peopleNoneID
			}
			count[id]++
		}
	}
	names[peopleNoneID] = tr(ctxLang(ctx), "Ohne Abteilung")
	return userGroupItems(count, func(id string) string { return names[id] },
		func(id string) string { return "/users?abteilung=" + url.QueryEscape(id) }, "ti-users-group"), nil
}

func loadListUsersRole(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	rows, ok, err := h.userOverviewRows(ctx, uid)
	if !ok || err != nil {
		return []listItem(nil), err
	}
	labels := h.roleLabelMap(ctx)
	count := map[string]int{}
	for _, u := range rows {
		if u.Active {
			count[u.Role]++
		}
	}
	name := func(k string) string {
		if l := labels[k]; l != "" {
			return l
		}
		if k == "" {
			return tr(ctxLang(ctx), "Ohne Rolle")
		}
		return k
	}
	return userGroupItems(count, name, func(k string) string { return "/users?role=" + url.QueryEscape(k) }, "ti-shield-lock"), nil
}
