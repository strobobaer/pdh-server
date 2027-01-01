package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
)

// Übersicht aller Anlagen (/uebersicht/anlagen, 0.82.438): Ampelzahlen und auffälligste Anlagen.
//
// Gezählt wird jede Anlage einmal, mit ihren Unteranlagen und Geräten (wie eine Karte der
// Schnellübersicht, Ampelregel watchStats.State). Gebäude, Gebäudeteile, Ordner und Linien sind
// Orte: Sie zählen nur mit, wenn an ihnen selbst etwas offen ist. Eine Trockenkammer zählt immer
// für sich. Jeder Vorgang zählt damit genau einmal.
//
// Sicht: Anlagen mit infrastructure.view bzw. .edit in ihrer Abteilung (Stammabteilung der
// Administratoren über permScopeOf), ohne gesperrte Anlagen im Bau. Vorgänge färben nur, wenn die
// Person sie auf deren Seiten sehen darf (sightSQL und Recht je Datensatz, recordPermBatch).

const overviewPlantsURL = "/uebersicht/anlagen"

// plantPlaceTypes: Orte, keine Anlagen.
var plantPlaceTypes = map[string]bool{"building": true, "building_part": true, "group": true, "line": true}

// plantUnit: eine gezählte Anlage.
type plantUnit struct {
	ID, Name, Path, Type, TypeLabel, TypeIcon string
	Place                                     bool // Ort mit eigenem Befund
	Down                                      bool // laufender Stillstand
	watchStats
	HandshakeStopped int
}

func (u plantUnit) state() string {
	s := u.watchStats
	s.HandshakeDown = u.HandshakeStopped
	return s.State()
}

type plantOverview struct {
	Units                          []plantUnit
	Total, Red, Amber, Green, Down int
	CanDown                        bool // die Person sieht Stillstände
}

// idsIn: die Anlagen eines Zustands ("rot", "gelb", "gruen", "stillstand"); ok = false: unbekannter Filter.
func (o plantOverview) idsIn(state string) (map[string]bool, bool) {
	want := map[string]string{"rot": "red", "gelb": "amber", "gruen": "green", "stillstand": ""}
	c, ok := want[state]
	if !ok {
		return nil, false
	}
	out := map[string]bool{}
	for _, u := range o.Units {
		if (c != "" && u.state() == c) || (c == "" && u.Down) {
			out[u.ID] = true
		}
	}
	return out, true
}

// plantSight: die Anlagen, die eine Person in Zahlen und Listen sieht, je mit der gezählten Anlage.
type plantSight struct {
	nodes map[string]InfraNodeView // sichtbare Knoten
	path  map[string]string
	unit  map[string]string // Knoten -> gezählte Anlage
	order []string          // Baumreihenfolge
}

func (s plantSight) ids() []string { return s.order }

// infraScopeAllowed: welche der Anlagen liegen in einer Abteilung, in der die Person eines der Rechte
// hat? Anlagen ohne Abteilung: wer eines der Rechte irgendwo hat (wie obligationSightOf).
func (h *Handler) infraScopeAllowed(ctx context.Context, u *users.User, ids []string, perms ...string) (map[string]bool, error) {
	out := map[string]bool{}
	all, deps, ok, err := h.permScopeOf(ctx, u, perms...)
	if err != nil || !ok || len(ids) == 0 {
		return out, err
	}
	if all {
		for _, id := range ids {
			out[id] = true
		}
		return out, nil
	}
	// einmal über die Sicht infrastructure_department statt zweimal je Anlage
	rows, err := h.db.Query(ctx, `SELECT infrastructure_id::text, COALESCE(bool_or(department_id::text = ANY($2::text[])), false)
		FROM infrastructure_department WHERE infrastructure_id = ANY($1::uuid[]) GROUP BY infrastructure_id`, ids, deps)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for _, id := range ids {
		out[id] = true // Anlagen ohne Abteilung: stehen nicht in der Sicht
	}
	for rows.Next() {
		var id string
		var in bool
		if err := rows.Scan(&id, &in); err != nil {
			return nil, err
		}
		if !in {
			delete(out, id)
		}
	}
	return out, rows.Err()
}

// plantSightFor baut die Sicht. also: weitere Rechte, von denen je Anlage zusätzlich eines gelten
// muss (Statistik). unitOf entscheidet, welche Knoten eigene Anlagen sind: (Typ, schon in einer).
func (h *Handler) plantSightFor(r *http.Request, unitOf func(typ string, inUnit bool) bool, also ...string) (plantSight, error) {
	ctx := r.Context()
	s := plantSight{nodes: map[string]InfraNodeView{}, path: map[string]string{}, unit: map[string]string{}}
	tree, err := h.infraTreeForErr(r)
	if err != nil {
		return s, err
	}
	cs := h.constructionSight(r)
	var all []string
	walkInfra(tree, "", func(n InfraNodeView, _ string) {
		if !n.Locked && !cs.Locked(n.ID) {
			all = append(all, n.ID)
		}
	})
	u := getUser(r)
	allowed, err := h.infraScopeAllowed(ctx, u, all, "infrastructure.view", "infrastructure.edit")
	if err != nil {
		return s, err
	}
	// Mitglieder mit „Investitionen“ haben an ihrer Anlage im Bau keine Abteilungsgrenze (wie hasPermRec)
	var open []string
	for _, id := range all {
		if cs.Open[id] {
			open = append(open, id)
		}
	}
	member := h.recordRights(r, "infrastructure", open, "infrastructure.view", "infrastructure.edit")
	for id := range member {
		allowed[id] = true
	}
	if len(also) > 0 {
		extra, err := h.infraScopeAllowed(ctx, u, all, also...)
		if err != nil {
			return s, err
		}
		memberAlso := h.recordRights(r, "infrastructure", open, also...)
		for id := range allowed {
			if member[id] && memberAlso[id] {
				continue
			}
			if !extra[id] || (member[id] && !memberAlso[id]) {
				delete(allowed, id)
			}
		}
	}
	var walk func(nodes []InfraNodeView, prefix, unit string)
	walk = func(nodes []InfraNodeView, prefix, unit string) {
		for _, n := range nodes {
			if n.Locked || cs.Locked(n.ID) {
				continue
			}
			path := n.Name
			if prefix != "" {
				path = prefix + " › " + n.Name
			}
			next := ""
			if allowed[n.ID] {
				next = unit
				if unitOf(n.Type, unit != "") {
					next = n.ID
				}
				s.nodes[n.ID], s.path[n.ID] = n, path
				s.order = append(s.order, n.ID)
				if next != "" {
					s.unit[n.ID] = next
				}
			}
			walk(n.Children, path, next)
		}
	}
	walk(tree, "", "")
	return s, nil
}

// plantUnitRule: Anlagen samt Unteranlagen; Trockenkammern immer für sich, Orte nie.
func plantUnitRule(typ string, inUnit bool) bool {
	return typ == chamberType || (!inUnit && !plantPlaceTypes[typ])
}

// Vorgänge, deren Recht je Datensatz zählt: Quelle der Ampel, Abfrage der offenen Kandidaten.
type plantSource struct {
	ref, alias, table, open string
	perms                   []string
}

var plantSources = map[string]plantSource{
	"fault": {"fault", "wf", "faults", `status IN ('detected','analyzing','in_progress','pending') AND archived_at IS NULL`,
		[]string{"faults.view", "faults.edit", "faults.resolve"}},
	"maintenance": {"maintenance_task", "wm", "maintenance_tasks", `(status::text IN ('open','in_progress') OR {unterbrochen}) AND archived_at IS NULL AND due_date < {heute}`,
		[]string{"maintenance.view", "maintenance.edit", "maintenance.complete"}},
	"ticket": {"ticket", "wt", "tickets", `status::text IN ('open','in_progress','pending') AND archived_at IS NULL`,
		[]string{"tickets.view", "tickets.edit", "tickets.resolve"}},
	"task": {"task", "wa", "tasks", `status::text IN ('open','in_progress','pending') AND archived_at IS NULL`,
		[]string{"tasks.view", "tasks.edit"}},
}

func (h *Handler) hasAnyPerm(r *http.Request, perms ...string) bool {
	return slices.ContainsFunc(perms, func(p string) bool { return h.hasPerm(r, p) })
}

// recordRights: die Kennungen, an denen die Person eines der Rechte hat – gesammelt geprüft.
func (h *Handler) recordRights(r *http.Request, ref string, ids []string, perms ...string) map[string]bool {
	out := map[string]bool{}
	if len(ids) == 0 {
		return out
	}
	// Störung, Ticket, Aufgabe, Wartung: dieselbe Menge wie die Listen (view_scope.go) – auch beteiligt ohne Recht
	if _, work := workViewPerms[ref]; work {
		return h.sightIDs(r.Context(), h.requestScope(r), ref, ids)
	}
	u := getUser(r)
	check, ok := h.recordPermBatch(r.Context(), u.ID, string(u.Role), ref, ids)
	for _, id := range ids {
		for _, p := range perms {
			if (ok && check(id, p)) || (!ok && h.hasPermRec(r, p, ref, id)) {
				out[id] = true
				break
			}
		}
	}
	return out
}

// sightIDs: welche der Vorgänge die Sicht zeigt, in einer Abfrage; bei einem Fehler keiner.
func (h *Handler) sightIDs(ctx context.Context, s *deptScope, ref string, ids []string) map[string]bool {
	out := map[string]bool{}
	cond, args := sightSQL(s, ref, "r", 1)
	rows, err := h.db.Query(ctx, `SELECT r.id::text FROM `+scopeTables[ref].table+` r WHERE r.id = ANY($1::uuid[])`+cond,
		append([]any{ids}, args...)...)
	if err == nil {
		var seen []string
		if seen, err = pgx.CollectRows(rows, pgx.RowTo[string]); err == nil {
			for _, id := range seen {
				out[id] = true
			}
		}
	}
	if err != nil {
		componentLog("rechte").Error().Err(err).Str("art", ref).Msg("sicht auf vorgänge zählen")
	}
	return out
}

// plantOpen: die offenen Vorgänge einer Quelle an den Knoten. Tickets samt denen der Meldungen an der
// Anlage (infra_nok_tickets), auch wenn das Ticket inzwischen woanders liegt – wie im Aggregat.
func (h *Handler) plantOpen(ctx context.Context, src plantSource, nodes []string) ([]string, error) {
	q := `SELECT id::text FROM ` + src.table + ` ` + src.alias + ` WHERE infrastructure_id = ANY($1::uuid[]) AND ` + strings.NewReplacer("{heute}", sqlDayStart(0), "{unterbrochen}", sqlMaintLate(src.alias)).Replace(src.open)
	if src.ref == "ticket" {
		q += ` UNION SELECT y.id::text FROM infra_nok_tickets x JOIN tickets y ON y.id = x.ticket_id
			WHERE x.kind = '' AND x.infrastructure_id = ANY($1::uuid[])
			  AND y.status::text IN ('open','in_progress','pending') AND y.archived_at IS NULL`
	}
	rows, err := h.db.Query(ctx, q, nodes)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// plantAllowed: die Vorgänge, die zählen dürfen (Positivliste); ohne Recht keiner.
func (h *Handler) plantAllowed(r *http.Request, src plantSource, nodes []string) ([]string, error) {
	out := []string{}
	ids, err := h.plantOpen(r.Context(), src, nodes)
	if err != nil {
		return nil, err
	}
	may := h.recordRights(r, src.ref, ids, src.perms...)
	for _, id := range ids {
		if may[id] {
			out = append(out, id)
		}
	}
	return out, nil
}

// plantCond: Bedingung für eine Quelle der Ampel ab Platzhalter len(*args)+1: Sicht wie die Liste und
// nur die freigegebenen Datensätze.
func plantCond(sc *deptScope, src plantSource, alias string, allowed []string, args *[]any) string {
	cond, a := sightSQL(sc, src.ref, alias, len(*args))
	*args = append(append(*args, a...), allowed)
	return cond + fmt.Sprintf(" AND %s.id = ANY($%d::uuid[])", alias, len(*args))
}

// plantStats: die Ampelzahlen je gezählter Anlage (eine Abfrage für alle).
func (h *Handler) plantStats(r *http.Request, s plantSight) (map[string]watchStats, error) {
	out := map[string]watchStats{}
	var roots, ids []string
	for _, id := range s.ids() {
		u := s.unit[id]
		if u == "" {
			u = id // Ort: für sich
		}
		roots, ids = append(roots, u), append(ids, id)
	}
	if len(ids) == 0 {
		return out, nil
	}
	ctx := r.Context()
	sc := h.requestScope(r)
	args := []any{roots, ids}
	var c watchStatsCond
	for _, q := range []struct {
		key     string
		aliases []string
		out     []*string
	}{{"fault", []string{"wf"}, []*string{&c.Fault}}, {"maintenance", []string{"wm"}, []*string{&c.Maint}},
		{"ticket", []string{"wt", "y"}, []*string{&c.Ticket, &c.Nok}}, {"task", []string{"wa"}, []*string{&c.Task}}} {
		src := plantSources[q.key]
		allowed, err := h.plantAllowed(r, src, ids)
		if err != nil {
			return nil, err
		}
		for i, alias := range q.aliases {
			*q.out[i] = plantCond(sc, src, alias, allowed, &args)
		}
	}
	if h.seesArea(r, setupRef) {
		v, a := sightSQL(sc, setupRef, "ws", len(args))
		c.Setup, args = v, append(args, a...)
	} else {
		c.Setup = " AND FALSE"
	}
	if v, a, ok := h.obligationSight(r, "wo", len(args)); ok {
		c.Oblig, args = " AND "+v, append(args, a...)
	} else {
		c.Oblig = " AND FALSE"
	}
	c.Lab = " AND FALSE"
	if h.hasPerm(r, permLabView) {
		sight, err := h.labSight(r)
		if err != nil {
			return nil, err
		}
		args = append(args, sight.Arg())
		c.Lab = " AND " + labOrderVisibleSQL("wl", len(args))
		if v, a := sightLockCond(h.labLockScope(r), "wl", len(args)); v != "" {
			c.Lab, args = c.Lab+" AND "+v, append(args, a...)
		}
	}
	rows, err := h.db.Query(ctx, watchStatsSQL(`WITH sub AS (SELECT * FROM unnest($1::uuid[], $2::uuid[]) AS t(root, id))`, c), args...)
	if err != nil {
		return nil, err
	}
	scanWatchStats(rows, out)
	return out, rows.Err()
}

// plantDown: die Anlagen aus ids mit laufendem Stillstand (Sicht wie in der Liste).
func (h *Handler) plantDown(ctx context.Context, ids []string, scope *deptScope) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	lock, args := sightSQL(scope, "downtime", "t", 1)
	rows, err := h.db.Query(ctx, `SELECT DISTINCT t.infrastructure_id::text FROM downtimes t
		WHERE t.infrastructure_id = ANY($1::uuid[]) AND t.ended_at IS NULL AND t.archived_at IS NULL`+lock,
		append([]any{ids}, args...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// plantStopped: stehende Lebenszeichen je gezählter Anlage, jedes einmal (eine Anlage kann unter
// mehreren obersten Knoten hängen: sichtbar, verborgen, wieder sichtbar).
func plantStopped(cards map[string]cardHandshakes, visible map[string]InfraNodeView, unitID func(string) string) map[string]int {
	out := map[string]int{}
	seen := map[string]bool{}
	for _, c := range cards {
		for _, hs := range c.list {
			if _, ok := visible[hs.infra]; ok && hs.Stopped && !seen[hs.ID] {
				seen[hs.ID] = true
				out[unitID(hs.infra)]++
			}
		}
	}
	return out
}

// plantOverviewFor: die Übersicht für die angemeldete Person.
func (h *Handler) plantOverviewFor(r *http.Request) (plantOverview, error) {
	var o plantOverview
	if h.db == nil || !h.canViewInfra(r) {
		return o, nil
	}
	ctx := r.Context()
	s, err := h.plantSightFor(r, plantUnitRule)
	if err != nil {
		return o, err
	}
	stats, err := h.plantStats(r, s)
	if err != nil {
		return o, err
	}
	unitID := func(node string) string {
		if u := s.unit[node]; u != "" {
			return u
		}
		return node
	}
	// Lebenszeichen, die stehen (wie die Karten der Schnellübersicht): einmal über die obersten Knoten
	var stopped map[string]int
	var tops []string
	for _, id := range s.ids() {
		if _, ok := s.nodes[s.nodes[id].ParentID]; !ok {
			tops = append(tops, id)
		}
	}
	stopped = plantStopped(h.watchHandshakesFor(ctx, tops, h.constructionSight(r)), s.nodes, unitID)
	down := map[string]bool{}
	u := getUser(r)
	dr, dids, scope, err := h.downtimeSightIDs(ctx, u.ID)
	if err != nil {
		return o, err
	}
	if o.CanDown = dr != nil; o.CanDown {
		dids = slices.DeleteFunc(dids, func(id string) bool { _, ok := s.nodes[id]; return !ok })
		running, err := h.plantDown(ctx, dids, scope)
		if err != nil {
			return o, err
		}
		for _, id := range running {
			down[unitID(id)] = true
		}
	}
	for _, id := range s.ids() {
		if unitID(id) != id {
			continue
		}
		n := s.nodes[id]
		x := plantUnit{ID: id, Name: n.Name, Path: s.path[id], Type: n.Type, TypeLabel: n.TypeLabel, TypeIcon: n.TypeIcon,
			Place: s.unit[id] == "", watchStats: stats[id], HandshakeStopped: stopped[id], Down: down[id]}
		if x.Place && x.state() == "green" && !x.Down {
			continue
		}
		o.Units = append(o.Units, x)
		o.Total++
		switch x.state() {
		case "red":
			o.Red++
		case "amber":
			o.Amber++
		default:
			o.Green++
		}
		if x.Down {
			o.Down++
		}
	}
	return o, nil
}

// ── Widgets ──

type plantStateData struct {
	Total, Red, Amber, Green, Down int
	CanDown                        bool
	Links                          bool // Zahlen verweisen auf die gefilterte Liste (nur neuer Rahmen)
}

func loadStatPlantState(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, "infrastructure.view|infrastructure.edit")
	if r == nil || err != nil {
		return (*plantStateData)(nil), err
	}
	o, err := h.plantOverviewFor(r)
	if err != nil {
		return nil, err
	}
	// der klassische Rahmen kennt den Filter ?zustand= nicht
	links := h.frameFor(ctx, h.userUIFrame(ctx, uid))
	return &plantStateData{Total: o.Total, Red: o.Red, Amber: o.Amber, Green: o.Green, Down: o.Down, CanDown: o.CanDown, Links: links}, nil
}

// plantScore: Reihenfolge „auffälligste zuerst“.
func plantScore(u plantUnit) int {
	n := u.Faults + u.Tickets + u.Tasks + u.Setups + u.Reported + u.NOK + u.MaintOverdue + u.ObligOverdue + u.HandshakeStopped
	n += 3 * (u.Critical + u.CriticalTickets)
	if u.state() == "red" {
		n += 100000
	}
	if u.Down {
		n += 50000
	}
	return n
}

// plantWhy: was an der Anlage offen ist, in Worten (die Farbe steht nie allein).
func plantWhy(u plantUnit, lang string) string {
	var out []string
	add := func(n int, one, many string) {
		if n > 0 {
			out = append(out, countText(lang, n, one, many))
		}
	}
	add(u.Faults, "Störung", "Störungen")
	add(u.Tickets, "Ticket", "Tickets")
	add(u.Tasks, "Aufgabe", "Aufgaben")
	add(u.NOK, "Bauteil nOK", "Bauteile nOK")
	add(u.Reported, "nOK-Meldung", "nOK-Meldungen")
	add(u.MaintOverdue, "Wartung überfällig", "Wartungen überfällig")
	add(u.ObligOverdue, "Prüfung überfällig", "Prüfungen überfällig")
	add(u.Setups, "Rüstzeit läuft", "Rüstzeiten laufen")
	add(u.HandshakeStopped, "Lebenszeichen fehlt", "Lebenszeichen fehlen")
	if u.Down {
		out = append(out, tr(lang, "Stillstand"))
	}
	return strings.Join(out, " · ")
}

func loadListPlantHot(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, "infrastructure.view|infrastructure.edit")
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	o, err := h.plantOverviewFor(r)
	if err != nil {
		return nil, err
	}
	hot := slices.DeleteFunc(o.Units, func(u plantUnit) bool { return u.state() == "green" && !u.Down })
	sort.SliceStable(hot, func(i, j int) bool { return plantScore(hot[i]) > plantScore(hot[j]) })
	lang := ctxLang(ctx)
	var out []listItem
	for _, u := range hot[:min(len(hot), widgetRows)] {
		badge, class := tr(lang, "gelb"), "b-amber"
		switch u.state() {
		case "red":
			badge, class = tr(lang, "rot"), "b-red"
		case "green":
			badge, class = tr(lang, "steht"), "b-gray"
		}
		out = append(out, listItem{Icon: u.TypeIcon, Title: u.Name, Sub: plantWhy(u, lang), URL: "/infrastructure/" + u.ID, Badge: badge, BadgeClass: class})
	}
	return out, nil
}

// plantStateLabel: Überschrift der gefilterten Anlagenliste.
var plantStateLabel = map[string]string{"rot": "Anlagen auf Rot", "gelb": "Anlagen auf Gelb", "gruen": "Anlagen auf Grün", "stillstand": "Anlagen im Stillstand"}
