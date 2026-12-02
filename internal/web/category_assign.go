package web

import (
	"context"
	"net/http"
	"strings"
)

// Zuständigkeit nach Kategorie (0.82.101, Entwurf Abschnitt 4, Festlegung 10):
// An einer Kategorie (Seite Kategorien) und an einem Eintrag der Zuordnungsliste
// „Kategorie“ eines Abgleich-Profils stehen optional eine Gruppe, eine Person und
// eine Verantwortliche. Zur Auswahl stehen nur Personen und Gruppen aus
// Abteilungen, in denen die Person „Tickets bearbeiten“ oder „Störungen
// bearbeiten“ hat; mit dem Recht überall alle. Ausgewertet wird beim Anlegen
// (Abgleich: extsync/assign.go) und vom Auslöser an record_categories
// (Migration 245).

// assignPerms: Bearbeiten-Rechte der Arten mit Zuständigkeit.
var assignPerms = []string{"tickets.edit", "faults.edit"}

// assignDeptAllowed liefert die Prüfung „darf Personen/Gruppen dieser Abteilung
// zuweisen“ ("" = ohne Abteilung: nur mit dem Recht überall). Die Antwort wird je
// Abteilung einmal bestimmt.
func (h *Handler) assignDeptAllowed(r *http.Request) func(dept string) bool {
	seen := map[string]bool{}
	return func(dept string) bool {
		if ok, done := seen[dept]; done {
			return ok
		}
		ok := false
		switch {
		case h.hasPermHook != nil: // nur Tests: kein Rechtedienst für Abteilungen
			ok = h.hasPermHook(r, assignPerms[0]) || h.hasPermHook(r, assignPerms[1])
		case h.rbac == nil:
			ok = true
		default:
			u := getUser(r)
			for _, perm := range assignPerms {
				all, depts := h.rbac.Scope(u.ID, string(u.Role), perm)
				if all || (dept != "" && len(depts) > 0 && h.rbac.HasPermissionInDepartment(u.ID, string(u.Role), perm, []string{dept})) {
					ok = true
					break
				}
			}
		}
		seen[dept] = ok
		return ok
	}
}

// assignOptions: Personen und Gruppen, die die Person als Zuständigkeit an einer
// Kategorie (bzw. einem Listeneintrag) wählen darf – nur aktive, nur aus
// Abteilungen mit „Tickets bearbeiten“ oder „Störungen bearbeiten“.
func (h *Handler) assignOptions(r *http.Request) (users []UserOption, groups []groupView) {
	if h.db == nil {
		return nil, nil
	}
	ctx := r.Context()
	allowed := h.assignDeptAllowed(r)
	// Ohne Recht überall kommen Personen ohne Abteilung nicht in Frage.
	where := "active"
	if !allowed("") {
		where += " AND department_id IS NOT NULL"
	}
	rows, err := h.db.Query(ctx, `SELECT id::text, trim(first_name || ' ' || last_name), COALESCE(department_id::text, '')
		FROM users WHERE `+where+` ORDER BY lower(last_name), lower(first_name)`)
	if err != nil {
		componentLog("kategorien").Error().Err(err).Msg("personen für die zuständigkeit laden")
	} else {
		for rows.Next() {
			var o UserOption
			var dept string
			if rows.Scan(&o.ID, &o.Name, &dept) == nil && allowed(dept) {
				users = append(users, o)
			}
		}
		rows.Close()
	}
	for _, g := range h.loadGroups(ctx) {
		if allowed(g.DepartmentID) {
			groups = append(groups, g)
		}
	}
	return users, groups
}

// assignKind: Gruppe oder Person (für die Prüfung einer gewählten Kennung).
type assignKind int

const (
	assignGroup assignKind = iota
	assignUser
)

// mayAssign: darf die Person diese Gruppe bzw. Person wählen (vorhanden, aktiv,
// Abteilung mit Bearbeiten-Recht)? Leer ist immer erlaubt.
func (h *Handler) mayAssign(ctx context.Context, r *http.Request, kind assignKind, id string, allowed func(string) bool) bool {
	if id == "" {
		return true
	}
	if !bareUUIDRe.MatchString(id) || h.db == nil {
		return false
	}
	q := `SELECT COALESCE(department_id::text, '') FROM users WHERE id = $1::uuid AND active`
	if kind == assignGroup {
		q = `SELECT COALESCE(department_id::text, '') FROM user_groups WHERE id = $1::uuid AND active`
	}
	var dept string
	if err := h.db.QueryRow(ctx, q, id).Scan(&dept); err != nil {
		return false
	}
	return allowed(dept)
}

// assignValues: Gruppe, Person und Verantwortliche ("" = keine).
type assignValues struct{ Group, User, Responsible string }

// assignFromForm liest die drei Auswahlen (Präfix prefix, z. B. "" oder
// "m_ag_…") über die Namen names; fehlt ein Feld im Formular, gilt der
// gespeicherte Wert (cur) – so verliert ein älteres Formular nichts.
func assignFromForm(r *http.Request, names [3]string, cur assignValues) assignValues {
	out := cur
	for i, p := range []*string{&out.Group, &out.User, &out.Responsible} {
		if _, ok := r.Form[names[i]]; ok {
			*p = strings.TrimSpace(r.FormValue(names[i]))
		}
	}
	return out
}

// mayChangeAssign prüft eine geänderte Zuständigkeit: je geändertem Feld muss die
// Person den bisherigen Wert (auch beim Leeren) und den neuen wählen dürfen.
// Unveränderte Felder – auch fremde – bleiben ohne Prüfung.
func (h *Handler) mayChangeAssign(ctx context.Context, r *http.Request, cur, next assignValues) bool {
	allowed := h.assignDeptAllowed(r)
	check := func(kind assignKind, old, nv string) bool {
		if old == nv {
			return true
		}
		return h.mayAssign(ctx, r, kind, old, allowed) && h.mayAssign(ctx, r, kind, nv, allowed)
	}
	return check(assignGroup, cur.Group, next.Group) && check(assignUser, cur.User, next.User) &&
		check(assignUser, cur.Responsible, next.Responsible)
}

// assignNames: Anzeigenamen der Kennungen (auch inaktiver), für gespeicherte
// Werte, die nicht in der Auswahl stehen.
func (h *Handler) assignNames(ctx context.Context, v assignValues) (group, user, responsible string) {
	if h.db == nil {
		return "", "", ""
	}
	_ = h.db.QueryRow(ctx, `SELECT
			COALESCE((SELECT name FROM user_groups WHERE id = NULLIF($1, '')::uuid), ''),
			COALESCE((SELECT trim(first_name || ' ' || last_name) FROM users WHERE id = NULLIF($2, '')::uuid), ''),
			COALESCE((SELECT trim(first_name || ' ' || last_name) FROM users WHERE id = NULLIF($3, '')::uuid), '')`,
		v.Group, v.User, v.Responsible).Scan(&group, &user, &responsible)
	return
}

// assignPick: eine Auswahl im Formular samt Liste und gespeichertem Wert, der
// nicht in der Liste steht (Missing, Label).
type assignPick struct {
	Name, Label, Value, MissingLabel string
	Missing                          bool
	Options                          []syncOption
}

// assignPicks baut die drei Auswahlen. names: Feldnamen, v: gespeicherte Werte.
func (h *Handler) assignPicks(ctx context.Context, names [3]string, v assignValues, users []UserOption, groups []groupView) []assignPick {
	gopts := make([]syncOption, 0, len(groups))
	for _, g := range groups {
		label := g.Name
		if g.DepartmentName != "" {
			label += " (" + g.DepartmentName + ")"
		}
		gopts = append(gopts, syncOption{Value: g.ID, Label: label})
	}
	uopts := make([]syncOption, 0, len(users))
	for _, u := range users {
		uopts = append(uopts, syncOption{Value: u.ID, Label: u.Name})
	}
	gn, un, rn := "", "", ""
	missing := func(val string, opts []syncOption) bool {
		if val == "" {
			return false
		}
		_, in := syncOptionFind(opts, val)
		return !in
	}
	if missing(v.Group, gopts) || missing(v.User, uopts) || missing(v.Responsible, uopts) {
		gn, un, rn = h.assignNames(ctx, v)
	}
	mk := func(i int, label, val, name string, opts []syncOption) assignPick {
		p := assignPick{Name: names[i], Label: label, Value: val, Options: opts}
		if missing(val, opts) {
			p.Missing, p.MissingLabel = true, name
			if p.MissingLabel == "" {
				p.MissingLabel = syncMapUnknownLabel
			}
		}
		return p
	}
	return []assignPick{
		mk(0, "Zugewiesene Gruppe", v.Group, gn, gopts),
		mk(1, "Zugewiesene Person", v.User, un, uopts),
		mk(2, "Verantwortliche/r", v.Responsible, rn, uopts),
	}
}
