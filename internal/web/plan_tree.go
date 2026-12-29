package web

// Baum der Personen und Teams links auf den Planungsseiten (0.82.181, Entwurf
// docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md, Abschnitt 3.1; Paket 1a
// „Planung: Zeiten“): Zeitbuchungen und Anwesenheit, später Kalender, Planer und Schichten.
//
//	Abteilungen (wie im Personenbaum) → Personen → Einträge (Buchungen, Tage, später Termine)
//	Teams → Personen → Einträge
//
// buildPlanTree ist der Baustein ohne Datenbank: Er bekommt die Personen, die gezeigt werden,
// und je Person die Blätter. Wer was sehen darf, entscheidet allein die Seite – der Baum zeigt
// nie mehr als die Liste daneben. Abteilung und Team einer Person erscheinen nur, wenn die
// angemeldete Person ohnehin für sie zuständig ist (InScope); sonst steht sie unter „Weitere
// Personen“. Gezeichnet wird mit dem gemeinsamen Baum (tree_frame.go, widgets/work_tree.gohtml),
// nur im neuen Rahmen.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	planDeptNone   = "ohne" // ?personenabteilung=ohne: Personen ohne Abteilung
	planDeptParam  = "personenabteilung"
	planLeafLimit  = 20   // Einträge je Person im Baum, der Rest steht in der Liste
	planLeafMax    = 5000 // so viele Einträge zählt der Baum, darüber ohne Zahlen
	planNodeNone   = "d:ohne"
	planNodeOther  = "d:weitere"
	planNodeTeams  = "teams"
	planKindPerson = "person"
	planKindTeam   = "team"
)

// planPerson: eine Person im Baum.
type planPerson struct {
	ID, Name, DeptID string
	TeamIDs          []string
	// InScope: Abteilung und Teams dürfen gezeigt werden.
	InScope, Active bool
}

type planTeam struct{ ID, Name string }

// planTreeInput: Eingaben des Bausteins. Depts in Baumreihenfolge, People nach Namen sortiert.
// URL liefert die Adresse eines Knotens: kind = planKindPerson, planKindTeam oder planDeptParam.
type planTreeInput struct {
	Depts                       []deptView
	Teams                       []planTeam
	People                      []planPerson
	Leaves                      map[string][]treeLeaf
	SelPerson, SelDept, SelTeam string
	URL                         func(kind, id string) string
	NoCounts                    bool
	Lang                        string
}

// buildPlanTree baut Knoten und Gesamtzahl; Art, Adresse und Kopf setzt die Seite.
func buildPlanTree(in planTreeInput) treeView {
	lang := in.Lang
	a := treeAssembleInput{Leaves: map[string][]treeLeaf{}, Keep: map[string]bool{}, Mark: map[string]bool{},
		LeafLimit: planLeafLimit, NoCounts: in.NoCounts}
	urls := map[string]string{}
	node := func(id, parent, name, icon, href string) {
		a.Nodes = append(a.Nodes, treeFlat{ID: id, ParentID: parent, Name: name, Path: name, Icon: icon})
		urls[id] = href
	}
	href := func(kind, id string) string {
		if in.URL == nil {
			return ""
		}
		return in.URL(kind, id)
	}
	known := map[string]bool{}
	for _, d := range in.Depts {
		known[d.ID] = true
		parent := ""
		if d.ParentID != "" {
			parent = "d:" + d.ParentID
		}
		node("d:"+d.ID, parent, d.Name, "ti-sitemap", href(planDeptParam, d.ID))
	}
	person := func(id, parent string, p planPerson) {
		node(id, parent, p.Name, "ti-user", href(planKindPerson, p.ID))
		a.Keep[id] = true
		a.Leaves[id] = in.Leaves[p.ID]
		if p.ID == in.SelPerson {
			a.Mark[id] = true
		}
	}
	var none, other []planPerson
	for _, p := range in.People {
		switch {
		case !p.InScope:
			other = append(other, p)
		case p.DeptID != "" && known[p.DeptID]:
			person("u:"+p.ID, "d:"+p.DeptID, p)
		default:
			none = append(none, p)
		}
	}
	group := func(id, name, icon, link string, members []planPerson) {
		if len(members) == 0 {
			return
		}
		node(id, "", name, icon, link)
		for _, p := range members {
			person("u:"+p.ID, id, p)
		}
	}
	group(planNodeNone, tr(lang, "Ohne Abteilung"), "ti-user-question", href(planDeptParam, planDeptNone), none)
	group(planNodeOther, tr(lang, "Weitere Personen"), "ti-users", "", other)

	members := map[string][]planPerson{}
	for _, p := range in.People {
		if !p.InScope {
			continue
		}
		for _, t := range p.TeamIDs {
			members[t] = append(members[t], p)
		}
	}
	root := false
	for _, t := range in.Teams {
		if len(members[t.ID]) == 0 {
			continue
		}
		if !root {
			node(planNodeTeams, "", tr(lang, "Teams"), "ti-users-group", "")
			root = true
		}
		id := "g:" + t.ID
		node(id, planNodeTeams, t.Name, "ti-users-group", href(planKindTeam, t.ID))
		if t.ID == in.SelTeam {
			a.Mark[id] = true
		}
		for _, p := range members[t.ID] {
			person(id+":"+p.ID, id, p)
		}
	}
	if in.SelDept == planDeptNone {
		a.Mark[planNodeNone] = true
	} else if in.SelDept != "" {
		a.Mark["d:"+in.SelDept] = true
	}
	a.NodeURL = func(id string) string { return urls[id] }

	v := treeView{FilterNodes: true, Multi: true, NoCounts: in.NoCounts}
	v.Nodes, _, v.Total = assembleTree(a)
	switch {
	case in.SelPerson != "":
		v.Infra = "u:" + in.SelPerson
	case in.SelTeam != "":
		v.Infra = "g:" + in.SelTeam
	case in.SelDept != "":
		v.Infra = "d:" + in.SelDept
	}
	return v
}

// planTreeView: was am Handy zuerst zu sehen ist – der Baum oder die Liste. ?baum=1 (Ziel von
// „Zurück“) zeigt immer den Baum; bei nur einer Person gibt es nichts auszuwählen.
func planTreeView(q url.Values, people int) string {
	if q.Get("baum") == "1" {
		return "tree"
	}
	for k := range q {
		if k != "bereich" {
			return "list"
		}
	}
	if people <= 1 {
		return "list"
	}
	return "tree"
}

// planNodeLink: Adresse der Seite mit genau einer Baum-Auswahl (kind "" = keine); Zeitraum und
// übrige Filter bleiben.
func planNodeLink(path string, q url.Values, kind, id string) string {
	set := map[string]string{planKindPerson: "", "user": "", planKindTeam: "", planDeptParam: "",
		"export": "", "baum": "", "open": "", "n": "", "fs": "", "fe": ""}
	if kind != "" {
		set[kind] = id
	}
	return listURL(path, q, set)
}

// planTreeWanted: Baum nur im neuen Rahmen und für angemeldete Personen – nicht am Terminal des
// Systembenutzers, nicht in der Kurzsitzung am Leitstand, nicht eingebettet, nicht für
// HTMX-Teilantworten (wie attachPeopleTree).
func planTreeWanted(r *http.Request, b *BaseData) bool {
	if b == nil || !b.NewFrame || b.IsSystemUser || b.IsBoardVisit || isBoardVisit(r) {
		return false
	}
	if u := getUser(r); u == nil || u.ID == "" || u.IsSystemUser {
		return false
	}
	return r.URL.Query().Get("embed") != "1" && r.Header.Get("HX-Request") != "true"
}

// planDirectory: alle Personen samt Teams; die Seite wählt daraus, wen sie zeigt.
type planDirectory struct {
	people []planPerson    // nach Namen sortiert, InScope noch nicht gesetzt
	person map[string]bool // ohne Terminals und Bots, aktiv
	teams  []planTeam
}

func (h *Handler) planDirectoryLoad(ctx context.Context) (planDirectory, error) {
	d := planDirectory{person: map[string]bool{}}
	rows, err := h.db.Query(ctx, `SELECT id::text, TRIM(first_name || ' ' || last_name), COALESCE(department_id::text, ''),
		active, active AND NOT is_bot AND NOT is_system_user FROM users ORDER BY lower(last_name), lower(first_name), id`)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	at := map[string]int{}
	for rows.Next() {
		var p planPerson
		var regular bool
		if err := rows.Scan(&p.ID, &p.Name, &p.DeptID, &p.Active, &regular); err != nil {
			return d, err
		}
		at[p.ID] = len(d.people)
		d.people = append(d.people, p)
		if regular {
			d.person[p.ID] = true
		}
	}
	if err := rows.Err(); err != nil {
		return d, err
	}
	gr, err := h.db.Query(ctx, `SELECT g.id::text, g.name, m.user_id::text FROM user_groups g
		JOIN user_group_members m ON m.group_id = g.id WHERE g.active ORDER BY lower(g.name), g.id`)
	if err != nil {
		return d, err
	}
	defer gr.Close()
	seen := map[string]bool{}
	for gr.Next() {
		var id, name, uid string
		if err := gr.Scan(&id, &name, &uid); err != nil {
			return d, err
		}
		if !seen[id] {
			seen[id] = true
			d.teams = append(d.teams, planTeam{ID: id, Name: name})
		}
		if i, ok := at[uid]; ok {
			d.people[i].TeamIDs = append(d.people[i].TeamIDs, id)
		}
	}
	return d, gr.Err()
}

// planDepts: die Abteilungen des Baums – nur die der sichtbar zugeordneten Personen und, mit
// Blick auf alle, deren übergeordnete (sonst ohne die Namen fremder Abteilungen, peopleShownDepts).
func (h *Handler) planDepts(ctx context.Context, people []planPerson, all bool) []deptView {
	depts := h.loadDepartments(ctx)
	if all {
		return depts // leere Abteilungen fallen beim Aufbau weg
	}
	rows := make([]peopleRow, 0, len(people))
	for _, p := range people {
		if p.InScope {
			rows = append(rows, peopleRow{ID: p.ID, DeptID: p.DeptID})
		}
	}
	return peopleShownDepts(depts, rows, false)
}

// planTreeHead: Angaben des Baumkopfs und die Auswahl aus der Adresse.
func planTreeHead(v *treeView, kind, path, label, rootIcon string, q url.Values, people int) {
	v.Kind, v.Base, v.Plural, v.TreeLabel = kind, path, label, label
	v.ListURL = planNodeLink(path, q, "", "")
	v.View = planTreeView(q, people)
	v.BackURL = listURL(path, q, map[string]string{"baum": "1", "export": "", "open": ""})
}

// planSelectionFrom: die Baum-Auswahl der Adresse (nur gültige Kennungen).
func planSelectionFrom(q url.Values) (person, dept, team string) {
	if v := q.Get(planKindPerson); isUUIDString(v) {
		person = v
	}
	if v := q.Get(planKindTeam); isUUIDString(v) {
		team = v
	}
	if v := q.Get(planDeptParam); v == planDeptNone || isUUIDString(v) {
		dept = v
	}
	return person, dept, team
}

// ── Zeitbuchungen ───────────────────────────────────────

// attachTimeTree: Baum der Seite /time. f ist die Auswahl der Seite samt Sicht (timeScope); der
// Baum lässt Person, Team und Personen-Abteilung weg, damit man weiter wählen kann. tabs werden
// zur Ansicht-Auswahl im Baumkopf.
func (h *Handler) attachTimeTree(r *http.Request, b *BaseData, f timeFilter, tabs []ListTab) {
	if h.db == nil || !planTreeWanted(r, b) {
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	tf := f
	tf.person, tf.team, tf.pdept = "", "", ""
	dir, err := h.planDirectoryLoad(ctx)
	if err != nil {
		componentLog("zeit").Error().Err(err).Msg("personenbaum: personen")
		return
	}
	inScope := func(p planPerson) bool {
		if f.viewAll || p.ID == f.uid || slices.Contains(f.subs, p.ID) {
			return true
		}
		return p.DeptID != "" && slices.Contains(f.deps, p.DeptID)
	}
	link := func(uid, anchor string) string {
		u := planNodeLink("/time", q, planKindPerson, uid)
		if anchor != "" {
			u += "#entry-" + anchor
		}
		return u
	}
	leaves := map[string][]treeLeaf{}
	names := map[string]string{}
	n, capped := 0, false
	if f.tab == "vergessen" {
		rows, err := h.loadTimeForgotten(ctx, tf, planLeafMax+1)
		if err != nil {
			componentLog("zeit").Error().Err(err).Msg("personenbaum: vergessene arbeit")
			return
		}
		if len(rows) > planLeafMax {
			rows, capped = rows[:planLeafMax], true
		}
		for _, x := range rows {
			names[x.UserID] = x.UserName
			leaves[x.UserID] = append(leaves[x.UserID], treeLeaf{ID: x.ID, Title: x.Title, Note: x.Started,
				Icon: "ti-alarm-off", IconTone: "warn", URL: link(x.UserID, "")})
		}
		n = len(rows)
	} else {
		rows, err := h.loadTimeList(ctx, tf, planLeafMax+1)
		if err != nil {
			componentLog("zeit").Error().Err(err).Msg("personenbaum: zeitbuchungen")
			return
		}
		if len(rows) > planLeafMax {
			rows, capped = rows[:planLeafMax], true
		}
		for _, row := range rows {
			v := timeEntryView(row.e)
			l := treeLeaf{ID: v.ID, Title: v.Title, Note: v.StartedStr, Icon: "ti-clock", IconTone: "muted", URL: link(row.e.UserID, v.ID)}
			switch {
			case v.Running:
				l.StatusLabel, l.StatusTone = tr(b.Lang, "läuft"), "accent"
			case v.Pending:
				l.Note += " · " + tr(b.Lang, v.DurationStr)
				l.StatusLabel, l.StatusTone = tr(b.Lang, "Unbestätigt"), "warn"
			default:
				l.Note += " · " + tr(b.Lang, v.DurationStr)
			}
			names[row.e.UserID] = row.e.UserName
			leaves[row.e.UserID] = append(leaves[row.e.UserID], l)
		}
		n = len(rows)
	}
	var people []planPerson
	for _, p := range dir.people {
		p.InScope = inScope(p)
		// ohne Buchung nur, für wen die Person zuständig ist (eigene, Unterstellte, Abteilung)
		if len(leaves[p.ID]) == 0 && !(p.ID == f.uid || (p.InScope && dir.person[p.ID])) {
			continue
		}
		if p.Name == "" {
			p.Name = names[p.ID]
		}
		people = append(people, p)
	}
	selPerson, selDept, selTeam := planSelectionFrom(q)
	if selPerson == "" && isUUIDString(q.Get("user")) {
		selPerson = q.Get("user")
	}
	v := buildPlanTree(planTreeInput{Depts: h.planDepts(ctx, people, f.viewAll), Teams: dir.teams, People: people,
		Leaves: leaves, SelPerson: selPerson, SelDept: selDept, SelTeam: selTeam, NoCounts: capped, Lang: b.Lang,
		URL: func(kind, id string) string { return planNodeLink("/time", q, kind, id) }})
	planTreeHead(&v, "time", "/time", tr(b.Lang, "Personen und Teams"), "ti-users", q, len(people))
	v.RootLabel, v.RootIcon = tr(b.Lang, "Alle Personen"), "ti-users"
	v.Summary = fmt.Sprintf(tr(b.Lang, "%d Buchungen · %d Personen"), n, len(people))
	if capped {
		v.Summary = fmt.Sprintf(tr(b.Lang, "nur die neuesten %d Buchungen · %d Personen"), n, len(people))
	}
	for _, t := range tabs {
		v.Chips = append(v.Chips, workChip{Key: t.Key, Label: tr(b.Lang, t.Label), URL: t.URL, Count: t.Count, Active: t.Active})
	}
	b.PlanTree = &v
	b.Ribbon = ribbonFor(b) // baseData hat das Band ohne Baum gebaut (Seite anordnen braucht ihn)
}

// timePersonDeptCond: gehört die Person der Buchung zur gewählten Abteilung des Baums
// (?personenabteilung=)? Ohne Blick auf alle zählen nur Personen, deren Abteilung die
// angemeldete Person ohnehin kennt (eigene, Unterstellte, Abteilung mit „Zeiten aller sehen“) –
// sonst ließe sich die Abteilung fremder Personen erraten.
func (f timeFilter) personDeptCond(a string, args *[]any) string {
	cond := "pu.department_id IS NULL"
	if f.pdept != planDeptNone {
		*args = append(*args, f.pdeptIDs)
		cond = fmt.Sprintf("pu.department_id::text = ANY($%d::text[])", len(*args))
	}
	if !f.viewAll {
		*args = append(*args, f.uid, nonNilStrings(f.subs), nonNilStrings(f.deps))
		p := len(*args)
		cond += fmt.Sprintf(" AND (pu.id = $%d::uuid OR pu.id::text = ANY($%d::text[]) OR pu.department_id::text = ANY($%d::text[]))", p-2, p-1, p)
	}
	return a + ".user_id IN (SELECT pu.id FROM users pu WHERE " + cond + ")"
}

// ── Anwesenheit ─────────────────────────────────────────

// attNarrow: die gewählten Personen innerhalb des erlaubten Kreises (people) – eine Person,
// sonst ein Team, sonst eine Abteilung samt Unterabteilungen; ohne Auswahl alle.
func (h *Handler) attNarrow(ctx context.Context, people []attPerson, person, dept, team string) ([]attPerson, error) {
	if person != "" {
		return attSelect(people, person), nil
	}
	keep := map[string]bool{}
	switch {
	case isUUIDString(team):
		rows, err := h.db.Query(ctx, `SELECT m.user_id::text FROM user_group_members m
			JOIN user_groups g ON g.id = m.group_id AND g.active WHERE m.group_id = $1::uuid`, team)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			keep[id] = true
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	case dept == planDeptNone:
		for _, p := range people {
			keep[p.ID] = p.Dept == ""
		}
	case isUUIDString(dept):
		// nur eine Abteilung, die auch im Baum steht (mit einer sichtbaren Person)
		if !slices.ContainsFunc(people, func(p attPerson) bool { return p.Dept == dept }) {
			return nil, nil
		}
		ids, err := h.deptSubtree(ctx, []string{dept})
		if err != nil {
			return nil, err
		}
		for _, p := range people {
			keep[p.ID] = p.Dept != "" && slices.Contains(ids, p.Dept)
		}
	default:
		return people, nil
	}
	var out []attPerson
	for _, p := range people {
		if keep[p.ID] {
			out = append(out, p)
		}
	}
	return out, nil
}

// attachAttendanceTree: Baum der Seite /attendance. people sind alle Personen, deren Zeiten die
// Anfrage sehen darf (attPeople); die Blätter sind ihre Tage im Zeitraum (attTreeRows).
func (h *Handler) attachAttendanceTree(r *http.Request, b *BaseData, people []attPerson, from, to time.Time) {
	if h.db == nil || !planTreeWanted(r, b) || len(people) == 0 {
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	dir, err := h.planDirectoryLoad(ctx)
	if err != nil {
		componentLog("anwesenheit").Error().Err(err).Msg("personenbaum: personen")
		return
	}
	rows, err := h.attTreeRows(ctx, people, from, to)
	if err != nil {
		componentLog("anwesenheit").Error().Err(err).Msg("personenbaum: tage")
		return
	}
	visible := map[string]bool{}
	for _, p := range people {
		visible[p.ID] = true
	}
	var shown []planPerson
	for _, p := range dir.people {
		if visible[p.ID] {
			p.InScope = true // wer die Zeiten sieht, ist für die Person zuständig
			shown = append(shown, p)
		}
	}
	leaves := map[string][]treeLeaf{}
	for _, row := range rows {
		l := treeLeaf{ID: row.PersonID + ":" + row.DayKey, Title: row.Day, Icon: "ti-clock-check", IconTone: "muted",
			URL: planNodeLink("/attendance", q, planKindPerson, row.PersonID) + "#tag-" + row.DayKey + "-" + row.PersonID}
		var note []string
		if row.Kommen != "" {
			note = append(note, row.Kommen+"–"+row.Gehen)
		}
		if row.WorkMin > 0 {
			note = append(note, tr(b.Lang, "Arbeit")+" "+row.WorkText())
		}
		l.Note = strings.Join(note, " · ")
		switch {
		case row.Open:
			l.StatusLabel, l.StatusTone = tr(b.Lang, "Gehen fehlt"), "warn"
		case row.Forgotten:
			l.StatusLabel, l.StatusTone = tr(b.Lang, "prüfen"), "warn"
		}
		leaves[row.PersonID] = append(leaves[row.PersonID], l)
	}
	for _, ls := range leaves {
		sort.SliceStable(ls, func(i, j int) bool { return ls[i].ID > ls[j].ID }) // neuester Tag zuerst
	}
	selPerson, selDept, selTeam := planSelectionFrom(q)
	v := buildPlanTree(planTreeInput{Depts: h.planDepts(ctx, shown, false), Teams: dir.teams, People: shown, Leaves: leaves,
		SelPerson: selPerson, SelDept: selDept, SelTeam: selTeam, Lang: b.Lang,
		URL: func(kind, id string) string { return planNodeLink("/attendance", q, kind, id) }})
	planTreeHead(&v, "attendance", "/attendance", tr(b.Lang, "Personen und Teams"), "ti-users", q, len(shown))
	v.RootLabel, v.RootIcon = tr(b.Lang, "Alle Personen"), "ti-users"
	v.Summary = fmt.Sprintf(tr(b.Lang, "%d Tage · %d Personen"), len(rows), len(shown))
	b.PlanTree = &v
	b.Ribbon = ribbonFor(b) // baseData hat das Band ohne Baum gebaut (Seite anordnen braucht ihn)
}

// planSight: wessen Abteilung und Team genannt werden dürfen – mit Blick auf alle jede, sonst
// nur die der Personen ids und der Abteilungen deps.
type planSight struct {
	all       bool
	ids, deps []string
}

// planNameable: der Name der Abteilung bzw. des Teams, wenn sie auch im Baum dieser Sicht
// stünde, sonst "" – eine geratene Kennung verriete sonst Namen und Zugehörigkeit fremder
// Abteilungen. Prüfung und Name in einer Abfrage.
func (h *Handler) planNameable(ctx context.Context, s planSight, dept, team string) (string, error) {
	var sql, id string
	switch {
	case team != "":
		id, sql = team, `SELECT g.name FROM user_groups g WHERE g.id = $1::uuid AND g.active
			AND ($2 OR EXISTS (SELECT 1 FROM user_group_members m JOIN users u ON u.id = m.user_id
				WHERE m.group_id = g.id AND (u.id::text = ANY($3::text[]) OR u.department_id::text = ANY($4::text[]))))`
	case dept != "":
		id, sql = dept, `SELECT d.name FROM departments d WHERE d.id = $1::uuid
			AND ($2 OR EXISTS (SELECT 1 FROM users u WHERE u.department_id = d.id
				AND (u.id::text = ANY($3::text[]) OR u.department_id::text = ANY($4::text[]))))`
	default:
		return "", nil
	}
	name := ""
	err := h.db.QueryRow(ctx, sql, id, s.all, nonNilStrings(s.ids), nonNilStrings(s.deps)).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// planSelectionLabel: gewählte Abteilung und Team für den Hinweis über der Liste ("" = keine
// solche Auswahl; eine Person zeigt das Feld „Person“). Den Namen nennt er nur im Rahmen der
// Sicht; sonst bleibt die Art stehen, damit man die Auswahl aufheben kann.
func (h *Handler) planSelectionLabel(ctx context.Context, lang string, sight planSight, person, dept, team string) string {
	if person != "" || h.db == nil {
		return ""
	}
	part := func(kind, dept, team string) string {
		label := tr(lang, kind)
		name, err := h.planNameable(ctx, sight, dept, team)
		if err != nil {
			componentLog("planung").Error().Err(err).Msg("personenbaum: auswahl benennen")
		} else if name != "" {
			label += ": " + name
		}
		return label
	}
	var parts []string
	if team != "" {
		parts = append(parts, part("Team", "", team))
	}
	if dept == planDeptNone {
		parts = append(parts, tr(lang, "Ohne Abteilung"))
	} else if dept != "" {
		parts = append(parts, part("Personen der Abteilung", dept, ""))
	}
	return strings.Join(parts, " · ")
}
