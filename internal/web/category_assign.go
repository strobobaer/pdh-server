package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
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
// Abteilungen mit „Tickets bearbeiten“ oder „Störungen bearbeiten“. Gruppen ohne
// Mitgliederliste (nur Kennung, Name, Abteilung).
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
	grows, err := h.db.Query(ctx, `SELECT g.id::text, g.name, COALESCE(g.department_id::text, ''), COALESCE(d.name, '')
		FROM user_groups g LEFT JOIN departments d ON d.id = g.department_id
		WHERE g.active ORDER BY lower(g.name)`)
	if err != nil {
		componentLog("kategorien").Error().Err(err).Msg("gruppen für die zuständigkeit laden")
		return users, nil
	}
	defer grows.Close()
	for grows.Next() {
		var g groupView
		if grows.Scan(&g.ID, &g.Name, &g.DepartmentID, &g.DepartmentName) == nil && allowed(g.DepartmentID) {
			groups = append(groups, g)
		}
	}
	return users, groups
}

// assignOptionSet: die Auswahllisten der Zuständigkeit, je Anfrage EINMAL gebaut.
type assignOptionSet struct {
	Groups, Users []syncOption
	in            map[string]string // Kennung -> Anzeigename (Gruppen und Personen)
}

func (s assignOptionSet) label(id string) (string, bool) {
	l, ok := s.in[id]
	return l, ok
}

// assignOptionSetFor baut die Listen aus assignOptions.
func (h *Handler) assignOptionSetFor(r *http.Request) assignOptionSet {
	users, groups := h.assignOptions(r)
	return newAssignOptionSet(users, groups)
}

func newAssignOptionSet(users []UserOption, groups []groupView) assignOptionSet {
	s := assignOptionSet{in: make(map[string]string, len(users)+len(groups))}
	for _, g := range groups {
		label := g.Name
		if g.DepartmentName != "" {
			label += " (" + g.DepartmentName + ")"
		}
		s.Groups = append(s.Groups, syncOption{Value: g.ID, Label: label})
		s.in[g.ID] = label
	}
	for _, u := range users {
		s.Users = append(s.Users, syncOption{Value: u.ID, Label: u.Name})
		s.in[u.ID] = u.Name
	}
	return s
}

// assignKind: Gruppe oder Person (für die Prüfung einer gewählten Kennung).
type assignKind int

const (
	assignGroup assignKind = iota
	assignUser
)

// mayAssign: darf die Person diese Gruppe bzw. Person wählen? Ein NEUER Wert
// (old false) muss vorhanden und aktiv sein und in einer Abteilung mit
// Bearbeiten-Recht liegen. Ein BISHERIGER Wert (old true) zählt nur nach seiner
// Abteilung – auch wenn die Person inzwischen ausgeschieden bzw. die Gruppe
// aufgelöst ist; gibt es ihn gar nicht mehr, darf er weg. Sonst ließe sich ein
// solches Feld nie mehr ändern. Leer ist immer erlaubt.
// assignQuerier: Pool oder Transaktion, über die mayAssign liest.
type assignQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// mayAssign liest über q (nil = Pool). Wer schon eine Transaktion mit Sperre
// hält (CategorySaveWeb), übergibt sie – sonst bräuchte die Prüfung eine
// zweite Verbindung des Pools.
func (h *Handler) mayAssign(ctx context.Context, q assignQuerier, r *http.Request, kind assignKind, id string, old bool, allowed func(string) bool) bool {
	if id == "" {
		return true
	}
	if q == nil {
		if h.db == nil {
			return old
		}
		q = h.db
	}
	if !bareUUIDRe.MatchString(id) {
		return old
	}
	table := "users"
	if kind == assignGroup {
		table = "user_groups"
	}
	sql := `SELECT COALESCE(department_id::text, ''), active FROM ` + table + ` WHERE id = $1::uuid`
	var dept string
	var active bool
	if err := q.QueryRow(ctx, sql, id).Scan(&dept, &active); err != nil {
		return old && errors.Is(err, pgx.ErrNoRows)
	}
	if !old && !active {
		return false
	}
	return allowed(dept)
}

// assignValues: Gruppe, Person und Verantwortliche ("" = keine).
type assignValues struct{ Group, User, Responsible string }

// assignFromForm liest die drei Auswahlen über die Feldnamen names; fehlt ein
// Feld im Formular, gilt der gespeicherte Wert (cur) – so verliert ein älteres
// oder schreibgeschütztes Formular nichts.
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
// Person den bisherigen Wert (nach seiner Abteilung, auch beim Leeren) und den
// neuen wählen dürfen. Unveränderte Felder – auch fremde – bleiben ohne Prüfung.
func (h *Handler) mayChangeAssign(ctx context.Context, q assignQuerier, r *http.Request, cur, next assignValues) bool {
	allowed := h.assignDeptAllowed(r)
	check := func(kind assignKind, old, nv string) bool {
		if old == nv {
			return true
		}
		return h.mayAssign(ctx, q, r, kind, old, true, allowed) && h.mayAssign(ctx, q, r, kind, nv, false, allowed)
	}
	return check(assignGroup, cur.Group, next.Group) && check(assignUser, cur.User, next.User) &&
		check(assignUser, cur.Responsible, next.Responsible)
}

// assignLabels: Anzeigenamen der Kennungen (Gruppen und Personen, auch
// inaktiver) in EINER Abfrage – für gespeicherte Werte außerhalb der Auswahl.
func (h *Handler) assignLabels(ctx context.Context, ids []string) map[string]string {
	out := map[string]string{}
	if h.db == nil || len(ids) == 0 {
		return out
	}
	var clean []string
	for _, id := range ids {
		if bareUUIDRe.MatchString(id) {
			clean = append(clean, id)
		}
	}
	if len(clean) == 0 {
		return out
	}
	rows, err := h.db.Query(ctx, `SELECT id::text, name FROM user_groups WHERE id = ANY($1::uuid[])
		UNION ALL SELECT id::text, trim(first_name || ' ' || last_name) FROM users WHERE id = ANY($1::uuid[])`, clean)
	if err != nil {
		componentLog("kategorien").Error().Err(err).Msg("namen der zuständigkeit laden")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if rows.Scan(&id, &name) == nil {
			out[id] = name
		}
	}
	return out
}

// assignPick: eine Auswahl im Formular. Ohne Lazy stehen alle Optionen darin;
// mit Lazy nur der gespeicherte Wert (ValueLabel) – die Liste (List: group|user)
// steht einmal je Seite und wird beim Aufklappen eingesetzt. Missing: der
// gespeicherte Wert steht nicht in der Auswahl der Person.
type assignPick struct {
	Name, Label, Value, ValueLabel, List string
	Missing, Lazy                        bool
	Options                              []syncOption
}

// assignPicks baut die drei Auswahlen einer Zeile. set: Listen der Anfrage
// (leer ohne Bearbeiten-Recht), labels: Namen gespeicherter Werte außerhalb der
// Listen (assignLabels), lazy: Optionen nicht je Zeile ausgeben.
func assignPicks(names [3]string, v assignValues, set assignOptionSet, labels map[string]string, lazy bool) []assignPick {
	mk := func(i int, label, val, list string, opts []syncOption) assignPick {
		p := assignPick{Name: names[i], Label: label, Value: val, List: list, Lazy: lazy}
		if !lazy {
			p.Options = opts
		}
		if val == "" {
			return p
		}
		if l, ok := set.label(val); ok {
			p.ValueLabel = l
			return p
		}
		p.ValueLabel = labels[val]
		if p.ValueLabel == "" {
			p.ValueLabel = syncMapUnknownLabel
		}
		p.Missing = set.in != nil // ohne Listen (nur lesen) kein Zusatz
		return p
	}
	return []assignPick{
		mk(0, "Zugewiesene Gruppe", v.Group, "group", set.Groups),
		mk(1, "Zugewiesene Person", v.User, "user", set.Users),
		mk(2, "Verantwortliche/r", v.Responsible, "user", set.Users),
	}
}

// assignMissingIDs: gespeicherte Werte, die nicht in den Listen stehen.
func assignMissingIDs(set assignOptionSet, vs ...assignValues) []string {
	var out []string
	for _, v := range vs {
		for _, id := range []string{v.Group, v.User, v.Responsible} {
			if _, ok := set.label(id); id != "" && !ok {
				out = append(out, id)
			}
		}
	}
	return out
}
