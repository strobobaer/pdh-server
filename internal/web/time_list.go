package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"pdh/internal/modules/timetracking"
)

// Seite „Zeitbuchungen“ (Entwurf 2026-11-30-vorlagen-buchung 4.2), GET /time:
// Baustein Liste mit freiem Zeitraum, Filtern (Person, Team, Abteilung, Anlage mit
// Unteranlagen, Ziel, Kostenstelle, Tätigkeit, Herkunft), Reitern Alle / Läuft /
// Unbestätigt / Vergessen, Summen je Gruppe und Person und Export als CSV.
//
// Sichtbar sind (in der Abfrage, nicht erst in der Anzeige):
//   - die eigenen Zeiten,
//   - mit „Zeiten aller sehen“ (timetracking.view_all) überall alle,
//   - mit dem Recht nur in Abteilungen die Zeiten dieser Abteilungen samt
//     Unterabteilungen – Abteilung einer Buchung wie timeEntryDepts: über die
//     Anlage, ohne Anlage die der Person; Buchungen ohne Abteilung gelten für alle
//     mit dem Recht (wie beim Ändern, mayEditOtherTime),
//   - für Vorgesetzte die Zeiten ihrer Unterstellten.
//
// Fremde Buchungen an einer Anlage im Bau sehen nur Mitglieder des Projekts (Sperrteil der
// Sichtregel, timeFilter.conds); eigene Buchungen immer, Buchungen ohne Anlage wie bisher.

const (
	timeTimelineMaxDays = 62 // längere Zeiträume ohne Zeitstrahl (sonst zehntausende Spalten)
	timeMaxDays         = 366
	timeShowLimit       = 2000
	timeCSVLimit        = 50000
)

// timeTabDefs: Filter-Reiter. „Läuft“ gilt ohne Zeitraum (eine gestern gestartete
// Zeit läuft noch), „Vergessen“ zeigt vergessene Arbeit vom Terminal (work_sessions).
var timeTabDefs = []struct{ Key, Label, Icon string }{
	{"laeuft", "Läuft", "ti-player-play"},
	{"unbestaetigt", "Unbestätigt", "ti-clock-exclamation"},
	{"vergessen", "Vergessen", "ti-alarm-off"},
}

// timeTargets: Auswahl „Ziel“ – Ziele ohne Vorgang und die Vorgangsarten.
var timeTargets = []partnerOption{
	{Value: "plant", Label: "Anlage"}, {Value: "it_asset", Label: "IT-Asset"}, {Value: "other", Label: "Sonstiges"},
	{Value: "fault", Label: "Störung"}, {Value: "ticket", Label: "Ticket"}, {Value: "task", Label: "Aufgabe"},
	{Value: "maintenance", Label: "Wartung"}, {Value: "project", Label: "Projekt"}, {Value: "production", Label: "Produktion"},
}

// timeOrigins: Auswahl „Herkunft“ (time_entries.origin_via: leer = PDH, terminal_* = Terminal, ki = vorgeschlagen
// vom KI-Zugang, bestätigt von der Person).
var timeOrigins = []partnerOption{{Value: "pdh", Label: "PDH"}, {Value: "terminal", Label: "Terminal"}, {Value: mcpOriginVia, Label: "KI-Zugang"}}

func optionKnown(opts []partnerOption, v string) bool {
	for _, o := range opts {
		if o.Value == v {
			return true
		}
	}
	return false
}

// timeOriginLabel: Herkunft einer Buchung für Anzeige und Export.
func timeOriginLabel(via string) string {
	if strings.HasPrefix(via, "terminal") {
		return "Terminal"
	}
	if via == mcpOriginVia {
		return "KI-Zugang"
	}
	return "PDH"
}

// timeFilter: gelesene Auswahl samt Sichtbarkeit.
type timeFilter struct {
	from, to                                           time.Time
	preset                                             string // today, week, month oder leer (frei)
	tab                                                string
	person, team, dept, infra, target, cc, act, origin string
	// pdept: Abteilung der Person (Baum links, ?personenabteilung=, plan_tree.go) - nicht die der Buchung
	pdept                     string
	pdeptIDs                  []string
	infraIDs, deptIDs         []string
	it, recKind, recID, group string // IT-Gerät, Vorgang (Art, Kennung), Typgruppe der Anlage

	uid     string
	viewAll bool       // Zeiten aller überall
	deps    []string   // Zeiten aller in diesen Abteilungen (samt Unterabteilungen)
	subs    []string   // Unterstellte
	sight   *deptScope // Bau-Sperre (nil = keine): fremde Buchungen an gesperrten Anlagen ausgeblendet
	// lockRecs: Kennungen der Vorgänge an gesperrten Anlagen samt diesen Anlagen (Ziel „plant“),
	// einmal je Aufruf geladen (timeLockRecs); nil = nicht geladen → Menge in SQL (timeRecLockSQL)
	lockRecs []string
	// viewer: die Anfrage (timeScope) – für die Titel fremder Vorgänge (time_titles.go); nil = alle
	// Titel verbergen, die nicht die eigenen wären
	viewer *http.Request
}

// others: sieht die Person überhaupt fremde Zeiten?
func (f timeFilter) others() bool { return f.viewAll || len(f.deps) > 0 || len(f.subs) > 0 }

// timePreset: Zeitraum der Schnellwahl Heute / Diese Woche / Dieser Monat.
func timePreset(key string, today time.Time) (from, to time.Time, ok bool) {
	switch key {
	case "today":
		return today, today, true
	case "week":
		wd := int(today.Weekday())
		if wd == 0 {
			wd = 7
		}
		from = today.AddDate(0, 0, 1-wd)
		return from, from.AddDate(0, 0, 6), true
	case "month":
		from = time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, today.Location())
		return from, from.AddDate(0, 1, -1), true
	}
	return time.Time{}, time.Time{}, false
}

// timeFilterFrom liest die Auswahl. Ohne von/bis gilt die Schnellwahl ?range=
// (Vorgabe heute); ungültige Kennungen fallen weg.
func timeFilterFrom(q url.Values, nodes []InfraNodeView) timeFilter {
	today := listToday()
	f := timeFilter{tab: q.Get("tab")}
	defFrom, defTo := today, today
	f.preset = "today"
	if p := q.Get("range"); p != "" {
		if a, b, ok := timePreset(p, today); ok {
			defFrom, defTo, f.preset = a, b, p
		}
	}
	if q.Get("von") != "" || q.Get("bis") != "" {
		f.preset = ""
	}
	f.from, f.to = listDateRange(q, defFrom, defTo, timeMaxDays)
	if f.preset == "" {
		for _, p := range []string{"today", "week", "month"} {
			if a, b, _ := timePreset(p, today); a.Equal(f.from) && b.Equal(f.to) {
				f.preset = p
			}
		}
	}
	person := q.Get("person")
	if person == "" {
		person = q.Get("user") // alte Adressen /time?user=
	}
	for _, p := range []struct {
		dst *string
		val string
	}{{&f.person, person}, {&f.team, q.Get("team")}, {&f.dept, q.Get("abteilung")}, {&f.infra, q.Get("anlage")},
		{&f.cc, q.Get("kostenstelle")}, {&f.act, q.Get("taetigkeit")}} {
		if isUUIDString(p.val) {
			*p.dst = p.val
		}
	}
	if _, d, _ := planSelectionFrom(q); d != "" && f.person == "" {
		f.pdept = d // eine gewählte Person geht vor
	}
	if v := q.Get("ziel"); optionKnown(timeTargets, v) {
		f.target = v
	}
	if v := q.Get("herkunft"); optionKnown(timeOrigins, v) {
		f.origin = v
	}
	if v := q.Get("it"); isUUIDString(v) {
		f.it = v
	}
	if kind, id, ok := strings.Cut(q.Get("vorgang"), ":"); ok && isUUIDString(id) {
		if _, known := timeTargetRecKinds[kind]; known {
			f.recKind, f.recID = kind, id
		}
	}
	if g := q.Get("typgruppe"); g == "fleet" || g == "pressure" || g == "building" {
		f.group = g
	}
	known := false
	for _, d := range timeTabDefs {
		known = known || d.Key == f.tab
	}
	if !known {
		f.tab = ""
	}
	if f.infra != "" {
		if q.Get("ohne_unter") == "1" {
			f.infraIDs = []string{f.infra} // ohne Unteranlagen (Link aus dem Reiter der Anlage)
		} else {
			for id := range infraSubtreeIDs(nodes, f.infra) {
				f.infraIDs = append(f.infraIDs, id)
			}
		}
	}
	return f
}

// timeScope: Sichtbarkeit für die angemeldete Person.
func (h *Handler) timeScope(r *http.Request, f *timeFilter) error {
	ctx := r.Context()
	u := getUser(r)
	f.uid, f.viewer = u.ID, r
	// nur der Sperrteil zählt: die Abteilung regelt hier „Zeiten aller sehen“ selbst
	if s := h.requestScope(r); s != nil && (s.Broken || len(s.Blocked) > 0) {
		f.sight = s
		if !s.Broken {
			// gesperrte Vorgänge einmal vorab: als feste Liste schätzt die Datenbank die Auswahl
			// richtig und schlägt je Buchung per Hash nach; scheitert das Laden, gilt dieselbe
			// Menge als Unterabfrage (gleiches Ergebnis, nur langsamer)
			if recs, err := h.timeLockRecs(ctx, s.Blocked); err != nil {
				log.Warn().Err(err).Msg("zeitbuchungen: Vorgänge an Anlagen im Bau nicht geladen – Sperre über Unterabfrage")
			} else {
				f.lockRecs = recs
			}
		}
	}
	if h.hasPerm(r, "timetracking.view_all") {
		if lim := h.adminHomeLimit(r); h.actorIsAdmin(r) && len(lim) > 0 { // Stammabteilung des Administrators
			f.deps = lim
		} else if h.actorIsAdmin(r) {
			f.viewAll = true
		} else if h.rbac == nil { // ohne Rechtedienst keine fremden Abteilungen (fail-closed)
		} else if all, roots := h.rbac.Scope(u.ID, string(u.Role), "timetracking.view_all"); all {
			f.viewAll = true
		} else {
			deps, err := h.deptSubtree(ctx, roots)
			if err != nil {
				return err
			}
			f.deps = deps
		}
	}
	if !f.viewAll && h.users != nil {
		subs, err := h.users.SubordinateIDs(ctx, u.ID)
		if err != nil {
			return err
		}
		f.subs = subs
	}
	if f.dept != "" {
		ids, err := h.deptSubtree(ctx, []string{f.dept})
		if err != nil {
			return err
		}
		f.deptIDs = ids
	}
	if f.pdept != "" && f.pdept != planDeptNone {
		ids, err := h.deptSubtree(ctx, []string{f.pdept})
		if err != nil {
			return err
		}
		f.pdeptIDs = nonNilStrings(ids)
		if !f.viewAll {
			// nur eine Abteilung, die auch im Baum steht: sonst verriete die Liste, ob eine
			// sichtbare Person unter einer verborgenen Abteilung hängt
			name, err := h.planNameable(ctx, planSight{ids: append([]string{f.uid}, f.subs...), deps: f.deps}, f.pdept, "")
			if err != nil {
				return err
			}
			if name == "" {
				f.pdeptIDs = []string{}
			}
		}
	}
	return nil
}

// timeDeptCond: liegt die Buchung (Alias a, Person u) in einer der Abteilungen $p?
// loose = Buchungen ohne Abteilung zählen mit (Sichtbarkeit), sonst nicht (Filter).
func timeDeptCond(a string, p int, loose bool) string {
	none1, none2 := "", ""
	if loose {
		none1 = fmt.Sprintf("NOT EXISTS (SELECT 1 FROM infrastructure_department idp WHERE idp.infrastructure_id = %s.infrastructure_id) OR ", a)
		none2 = "u.department_id IS NULL OR "
	}
	return fmt.Sprintf(`(CASE WHEN %[1]s.infrastructure_id IS NOT NULL THEN (%[3]sEXISTS (SELECT 1 FROM infrastructure_department idp
		WHERE idp.infrastructure_id = %[1]s.infrastructure_id AND idp.department_id::text = ANY($%[2]d::text[])))
		ELSE (%[4]su.department_id::text = ANY($%[2]d::text[])) END)`, a, p, none1, none2)
}

// conds: Bedingungen für Alias a (te = time_entries, w = work_sessions); args läuft weiter.
func (f timeFilter) conds(a string, args *[]any, entries bool) []string {
	var out []string
	add := func(cond string, v any) {
		*args = append(*args, v)
		out = append(out, strings.ReplaceAll(cond, "$?", "$"+strconv.Itoa(len(*args))))
	}
	if !f.viewAll || f.sight != nil {
		// eigene immer; fremde (Abteilung, Unterstellte, überall) nur, wenn ihre Anlage nicht im
		// Bau gesperrt ist – Sperrteil der zentralen Sichtregel (sightLockCond) an der Anlage der
		// Buchung, dieselbe Anlage, aus der auch ihre Abteilung kommt (timeEntryDepts)
		*args = append(*args, f.uid)
		own := fmt.Sprintf("%s.user_id = $%d::uuid", a, len(*args))
		var others []string
		if f.viewAll {
			others = []string{"TRUE"}
		}
		if !f.viewAll && len(f.subs) > 0 {
			*args = append(*args, f.subs)
			others = append(others, fmt.Sprintf("%s.user_id::text = ANY($%d::text[])", a, len(*args)))
		}
		if !f.viewAll && len(f.deps) > 0 {
			*args = append(*args, f.deps)
			others = append(others, timeDeptCond(a, len(*args), true))
		}
		if len(others) == 0 {
			out = append(out, "("+own+")")
		} else {
			oth := "(" + strings.Join(others, " OR ") + ")"
			if lock, la := sightLockCond(f.sight, a, len(*args)); lock != "" {
				*args = append(*args, la...)
				oth = "(" + oth + " AND " + lock + ")"
			}
			// dazu die Anlage des Vorgangs der Buchung: Buchungen aus dem Fertigstellen-Assistenten,
			// dem Board und „Zeit starten“ tragen keine eigene Anlage, aber den Vorgangstitel
			if lock, la := timeRecLockSQL(f.sight, f.lockRecs, a, len(*args)); lock != "" {
				*args = append(*args, la...)
				oth = "(" + oth + " AND " + lock + ")"
			}
			out = append(out, "("+own+" OR "+oth+")")
		}
	}
	if f.person != "" {
		add(a+".user_id = $?::uuid", f.person)
	}
	if f.team != "" {
		add(a+".user_id IN (SELECT gm.user_id FROM user_group_members gm WHERE gm.group_id = $?::uuid)", f.team)
	}
	if f.dept != "" {
		*args = append(*args, f.deptIDs)
		out = append(out, timeDeptCond(a, len(*args), false))
	}
	if f.pdept != "" {
		out = append(out, f.personDeptCond(a, args))
	}
	if f.infra != "" {
		if entries {
			// auch Buchungen an Vorgängen dieser Anlagen, die selbst keine Anlage tragen
			*args = append(*args, f.infraIDs)
			p := len(*args)
			*args = append(*args, f.infraIDs)
			out = append(out, fmt.Sprintf(`(%[1]s.infrastructure_id::text = ANY($%[2]d::text[]) OR (%[1]s.infrastructure_id IS NULL
				AND %[3]s))`, a, p, timeRecInSQL(a, p+1)))
		} else {
			add(a+".infrastructure_id::text = ANY($?::text[])", f.infraIDs)
		}
	}
	switch f.origin {
	case "pdh":
		out = append(out, a+".origin_via NOT LIKE 'terminal%' AND "+a+".origin_via <> '"+mcpOriginVia+"'")
	case mcpOriginVia:
		out = append(out, a+".origin_via = '"+mcpOriginVia+"'")
	case "terminal":
		out = append(out, a+".origin_via LIKE 'terminal%'")
	}
	if !entries {
		return out
	}
	if f.target != "" {
		if f.target == "plant" || f.target == "it_asset" || f.target == "other" {
			add("te.target_kind = $?", f.target)
		} else {
			add("COALESCE(te.target_kind, '') = '' AND te.ref_type::text = $?", f.target)
		}
	}
	if f.it != "" {
		add("(te.it_asset_id = $?::uuid AND te.target_kind = 'it_asset')", f.it)
	}
	if f.recKind != "" {
		*args = append(*args, timeTargetRecKinds[f.recKind].RefType)
		kp := len(*args)
		*args = append(*args, f.recID)
		out = append(out, fmt.Sprintf("(te.ref_type::text = $%d AND te.ref_id = $%d::uuid)", kp, kp+1))
	}
	if f.group != "" {
		add("COALESCE(te.infrastructure_id, "+timeRecInfraSQL("te")+") IN (SELECT ig.id FROM infrastructure ig WHERE ig.type::text = ANY($?::text[]))", strings.Fields(infraGroupTypes(f.group)))
	}
	if f.cc != "" {
		add(timeCostCenterSQL+"::text = $?", f.cc)
	}
	if f.act != "" {
		add("te.activity_id = $?::uuid", f.act)
	}
	return out
}

const timeListSelect = `SELECT te.id, te.user_id, te.ref_type, te.ref_id, COALESCE(te.description, ''),
	       te.started_at, te.ended_at, te.duration_min, te.created_at,
	       te.infrastructure_id, COALESCE(i.name, ''), TRIM(u.first_name || ' ' || u.last_name),
	       te.pending, COALESCE(pf.first_name || ' ' || pf.last_name, ''), te.target_kind, te.it_asset_id, COALESCE(te.gone_label, ''),
	       te.origin_via, ` + timeRecArchivedSQL + `, COALESCE(a.id::text, ''), COALESCE(TRIM(a.number || ' ' || a.name), '')
	  FROM time_entries te
	  JOIN users u ON u.id = te.user_id
	  LEFT JOIN infrastructure i ON i.id = te.infrastructure_id
	  LEFT JOIN users pf ON pf.id = te.pending_from
	  LEFT JOIN cost_activities a ON a.id = te.activity_id`

// timeListRow: Buchung samt Herkunft, Tätigkeit und ob die Person sie ändern darf.
type timeListRow struct {
	e              *timetracking.TimeEntry
	origin         string
	actID, actName string
	edit           bool
	archived       bool // Vorgang archiviert: Ändern nur mit Grund (Festlegung 8)
	masked         bool // Titel eines Vorgangs, den die Person nicht sieht (time_titles.go)
}

// timeRefInfra: woher die Anlage des Ziels einer Buchung kommt, je ref_type – alle Werte von
// time_entries.ref_type (Enum time_ref_type) und work_sessions.ref_type (Prüfregel
// work_sessions_ref_type_check); TestTimeRefInfraCoversAllKinds hält die Liste gegen die
// Datenbank fest. table = Tabelle des Vorgangs (Spalte infrastructure_id), self = ref_id ist selbst
// die Anlage, beides leer = über das Ziel keine Anlage, die der Bau-Sperre folgt. Unbekannte Arten
// gelten wie eine Buchung ohne Anlage.
var timeRefInfra = []struct {
	ref, table string
	self       bool
}{
	{ref: "ticket", table: "tickets"},
	{ref: "fault", table: "faults"},
	{ref: "task", table: "tasks"},
	{ref: "maintenance", table: "maintenance_tasks"},
	{ref: "plant", self: true}, // Arbeit an einer Anlage: ref_id ist die Anlage
	{ref: "project"},           // Projekt: von der Bau-Sperre ausgenommen (constructionExempt)
	{ref: "it_asset"},          // IT-Gerät: ausgenommen (constructionExempt, Entscheidung 05.12.2026)
	{ref: "production"},        // Anlage, IT-Gerät oder Sonstiges: die Anlage steht in der Buchung selbst
	{ref: "other"},             // Sonstiges ohne Ziel
}

// timeRecInfraSQL: Anlage des Ziels der Buchung mit Alias a (NULL = keine). Ist der Vorgang samt IT-Asset
// gelöscht, gilt die beim Löschen festgehaltene Anlage (nur time_entries, Alias te).
func timeRecInfraSQL(a string) string {
	var b strings.Builder
	b.WriteString("CASE " + a + ".ref_type::text")
	for _, k := range timeRefInfra {
		switch {
		case k.self:
			b.WriteString(" WHEN '" + k.ref + "' THEN " + a + ".ref_id")
		case k.table != "":
			b.WriteString(" WHEN '" + k.ref + "' THEN (SELECT x.infrastructure_id FROM " + k.table + " x WHERE x.id = " + a + ".ref_id)")
		}
	}
	b.WriteString(" END")
	if a == "te" {
		return "COALESCE(" + b.String() + ", te.gone_infrastructure_id)"
	}
	return b.String()
}

// timeRecInSQL: gehört der Vorgang der Buchung (Alias a) zu einer Anlage der Liste $p? Auch über die Anlage eines
// gelöschten Vorgangs (gone_infrastructure_id, nur te).
func timeRecInSQL(a string, p int) string {
	in := fmt.Sprintf("(%[1]s.ref_type::text, %[1]s.ref_id) IN (%[2]s)", a, strings.Join(timeRecLockSets(p), " UNION ALL "))
	if a != "te" {
		return in
	}
	return fmt.Sprintf("(%s OR te.gone_infrastructure_id = ANY($%d::uuid[]))", in, p)
}

// timeRecLockSets: je Art mit Anlage die Auswahl (Art, Kennung) der gesperrten Ziele; $%[1]d =
// Sperrliste der Anlagen.
func timeRecLockSets(p int) []string {
	var sets []string
	for _, k := range timeRefInfra {
		switch {
		case k.self:
			sets = append(sets, fmt.Sprintf("SELECT '%s'::text, b FROM unnest($%d::uuid[]) b", k.ref, p))
		case k.table != "":
			sets = append(sets, fmt.Sprintf("SELECT '%s'::text, x.id FROM %s x WHERE x.infrastructure_id = ANY($%d::uuid[])", k.ref, k.table, p))
		}
	}
	return sets
}

// timeRecKindsSQL: Liste der Arten, deren Ziel eine Anlage hat ('ticket', 'fault', …).
func timeRecKindsSQL() string {
	var ks []string
	for _, k := range timeRefInfra {
		if k.self || k.table != "" {
			ks = append(ks, "'"+k.ref+"'")
		}
	}
	return strings.Join(ks, ", ")
}

// timeLockRecs: Kennungen der gesperrten Ziele (Vorgänge an den Anlagen in blocked und diese
// Anlagen selbst) – einmal je Aufruf für timeRecLockSQL.
func (h *Handler) timeLockRecs(ctx context.Context, blocked []string) ([]string, error) {
	if h.db == nil {
		return nil, errors.New("keine Datenbank")
	}
	rows, err := h.db.Query(ctx, "SELECT DISTINCT s.id::text FROM ("+strings.Join(timeRecLockSets(1), " UNION ALL ")+") s(k, id)", blocked)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// timeRecLockSQL: Sperrteil der Bau-Sperre über die Anlage des Vorgangs der Buchung (Alias a),
// Platzhalter ab $n+1.
//   - recs geladen (timeLockRecs): feste Liste der gesperrten Ziele – die Datenbank schätzt die
//     Auswahl an der Spalte ref_id richtig (die Liste bleibt beim Blättern ein Index-Lauf mit
//     frühem Ende) und schlägt je Buchung per Hash nach. Die Art muss eine mit Anlage sein.
//   - recs nil: dieselbe Menge (Art, Kennung) als Unterabfrage, einmal gebildet (Hash).
//   - kein ladbarer Stand (Broken): sightLockExpr über timeRecInfraSQL – jede Buchung, deren
//     Vorgang eine Anlage hat, ist gesperrt.
func timeRecLockSQL(s *deptScope, recs []string, a string, n int) (string, []any) {
	if s == nil || s.Broken || len(s.Blocked) == 0 {
		return sightLockExpr(s, timeRecInfraSQL(a), n)
	}
	// gelöschter Vorgang: seine Anlage steht an der Buchung
	gone := func(p int) string {
		if a != "te" {
			return ""
		}
		return fmt.Sprintf(" AND (te.gone_infrastructure_id IS NULL OR te.gone_infrastructure_id <> ALL($%d::uuid[]))", p)
	}
	if recs != nil {
		cond := fmt.Sprintf("(%[1]s.ref_type::text NOT IN (%[2]s) OR %[1]s.ref_id IS NULL OR %[1]s.ref_id <> ALL($%[3]d::uuid[]))",
			a, timeRecKindsSQL(), n+1)
		if g := gone(n + 2); g != "" {
			return "(" + cond + g + ")", []any{recs, s.Blocked}
		}
		return cond, []any{recs}
	}
	// ref_id NULL trifft nie einen Vorgang: NOT IN liefert dann NULL → sichtbar
	return fmt.Sprintf("(COALESCE((%[1]s.ref_type::text, %[1]s.ref_id) NOT IN (%[2]s), true)%[3]s)", a,
		strings.Join(timeRecLockSets(n+1), " UNION ALL "), gone(n+1)), []any{s.Blocked}
}

// timeEntryLocked: ist eine fremde Buchung für die angemeldete Person wegen einer Anlage im Bau
// gesperrt – an der Anlage der Buchung oder an der Anlage ihres Vorgangs? Dieselbe Regel wie in der
// Liste (sightLockExpr über die eigene Anlage und über timeRecInfraSQL). Stand oder Anlage nicht
// ladbar: gesperrt. Ohne Datenbank gibt es keine Anlagen im Bau (wie deptScopeForErr). Wer die
// Buchung selbst gebucht hat, fragt hier nicht (die Aufrufer prüfen das vorher).
func (h *Handler) timeEntryLocked(r *http.Request, cur timeEntryCur) bool {
	if h.db == nil {
		return false
	}
	cs := h.constructionSight(r)
	if !cs.Active() {
		return false
	}
	s := &deptScope{All: true, Blocked: idList(cs.Blocked), Broken: cs.Broken}
	own, a1 := sightLockExpr(s, "te.infrastructure_id", 4)
	rec, a2 := sightLockExpr(s, timeRecInfraSQL("te"), 4+len(a1))
	if own == "" || rec == "" {
		return false
	}
	args := append([]any{nullID(cur.InfraID), cur.RefType, nullID(cur.RefID), nullID(cur.GoneInfraID)}, a1...)
	args = append(args, a2...)
	var visible bool
	err := h.db.QueryRow(r.Context(), `SELECT (`+own+`) AND (`+rec+`)
		  FROM (SELECT $1::uuid AS infrastructure_id, $2::text AS ref_type, $3::uuid AS ref_id, $4::uuid AS gone_infrastructure_id) te`, args...).Scan(&visible)
	if err != nil {
		componentLog("zeit").Error().Err(err).Msg("bau-sperre der buchung prüfen")
		return true
	}
	return !visible
}

// timeRecArchivedSQL: ist der Vorgang der Buchung te archiviert?
const timeRecArchivedSQL = `COALESCE(CASE te.ref_type::text
		WHEN 'ticket' THEN (SELECT x.archived_at IS NOT NULL FROM tickets x WHERE x.id = te.ref_id)
		WHEN 'fault' THEN (SELECT x.archived_at IS NOT NULL FROM faults x WHERE x.id = te.ref_id)
		WHEN 'task' THEN (SELECT x.archived_at IS NOT NULL FROM tasks x WHERE x.id = te.ref_id)
		WHEN 'maintenance' THEN (SELECT x.archived_at IS NOT NULL FROM maintenance_tasks x WHERE x.id = te.ref_id) END, false)`

// listWhere: Bedingungen der Liste samt Reiter ($1/$2 = Zeitraum; „Läuft“ ohne Zeitraum).
func (f timeFilter) listWhere(args *[]any) []string {
	where := []string{"te.started_at >= $1 AND te.started_at < $2"}
	switch f.tab {
	case "laeuft":
		where = []string{"te.ended_at IS NULL AND $1::timestamptz IS NOT NULL AND $2::timestamptz IS NOT NULL"}
	case "unbestaetigt":
		where = append(where, "te.pending")
	}
	return append(where, f.conds("te", args, true)...)
}

// editExpr: darf die Person die Buchung ändern? Eigene im laufenden Monat; ältere und
// fremde nur als Vorgesetzte oder mit „Zeiten aller sehen“ in der Abteilung der Buchung
// (wie mayEditOtherTime und ownTimeLocked).
func (f timeFilter) editExpr(args *[]any) string {
	if f.viewAll {
		return "true"
	}
	*args = append(*args, f.uid, correctMonthStart())
	conds := []string{fmt.Sprintf("(te.user_id = $%d::uuid AND te.started_at >= $%d)", len(*args)-1, len(*args))}
	if len(f.subs) > 0 {
		*args = append(*args, f.subs)
		conds = append(conds, fmt.Sprintf("te.user_id::text = ANY($%d::text[])", len(*args)))
	}
	if len(f.deps) > 0 {
		*args = append(*args, f.deps)
		conds = append(conds, timeDeptCond("te", len(*args), true))
	}
	return "(" + strings.Join(conds, " OR ") + ")"
}

// loadTimeList: Buchungen der Auswahl, neueste zuerst (limit+1 = „mehr da?“).
func (h *Handler) loadTimeList(ctx context.Context, f timeFilter, limit int) ([]timeListRow, error) {
	args := []any{f.from, f.to.AddDate(0, 0, 1)}
	where := f.listWhere(&args)
	edit := f.editExpr(&args)
	args = append(args, limit)
	sel := strings.Replace(timeListSelect, "COALESCE(TRIM(a.number || ' ' || a.name), '')",
		"COALESCE(TRIM(a.number || ' ' || a.name), ''), "+edit, 1)
	rows, err := h.db.Query(ctx, sel+" WHERE "+strings.Join(where, " AND ")+
		" ORDER BY te.started_at DESC, te.id DESC LIMIT $"+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []timeListRow
	for rows.Next() {
		e := &timetracking.TimeEntry{}
		var r timeListRow
		if err := rows.Scan(&e.ID, &e.UserID, &e.RefType, &e.RefID, &e.Description,
			&e.StartedAt, &e.EndedAt, &e.DurationMin, &e.CreatedAt,
			&e.InfrastructureID, &e.InfraName, &e.UserName, &e.Pending, &e.PendingFrom, &e.TargetKind, &e.ITAssetID, &e.Gone,
			&r.origin, &r.archived, &r.actID, &r.actName, &r.edit); err != nil {
			return nil, err
		}
		r.e = e
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	h.maskTimeRows(f.viewer, out)
	return out, nil
}

// timeSums: Summen über ALLE Buchungen der Auswahl (nicht nur die gezeigten): je Person
// nach Benutzer-ID, beendete und bestätigte Buchungen; zusammen in Minuten.
func (h *Handler) timeSums(ctx context.Context, f timeFilter) (total int, people []TimePersonSum, err error) {
	args := []any{f.from, f.to.AddDate(0, 0, 1)}
	where := f.listWhere(&args)
	rows, err := h.db.Query(ctx, `SELECT te.user_id::text, TRIM(u.first_name || ' ' || u.last_name),
		COUNT(*) FILTER (WHERE te.duration_min IS NOT NULL AND NOT te.pending),
		COALESCE(SUM(te.duration_min) FILTER (WHERE te.duration_min IS NOT NULL AND NOT te.pending), 0)
		FROM time_entries te JOIN users u ON u.id = te.user_id LEFT JOIN infrastructure i ON i.id = te.infrastructure_id
		LEFT JOIN cost_activities a ON a.id = te.activity_id
		WHERE `+strings.Join(where, " AND ")+` GROUP BY te.user_id, u.first_name, u.last_name`, args...)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p TimePersonSum
		var id string
		if err := rows.Scan(&id, &p.Name, &p.Count, &p.min); err != nil {
			return 0, nil, err
		}
		p.Sum, p.id = durationText(p.min), id
		total += p.min
		people = append(people, p)
	}
	sort.Slice(people, func(i, j int) bool {
		if people[i].min != people[j].min {
			return people[i].min > people[j].min
		}
		return people[i].Name < people[j].Name
	})
	return total, people, rows.Err()
}

// timeTabCounts: Anzahl je Reiter unter derselben Auswahl: alle, läuft, unbestätigt, vergessen.
func (h *Handler) timeTabCounts(ctx context.Context, f timeFilter) (all, running, pending, forgotten int) {
	args := []any{f.from, f.to.AddDate(0, 0, 1)}
	conds := f.conds("te", &args, true)
	extra := ""
	if len(conds) > 0 {
		extra = " AND " + strings.Join(conds, " AND ")
	}
	if err := h.db.QueryRow(ctx, `SELECT COUNT(*) FILTER (WHERE te.started_at >= $1 AND te.started_at < $2),
		COUNT(*) FILTER (WHERE te.ended_at IS NULL),
		COUNT(*) FILTER (WHERE te.started_at >= $1 AND te.started_at < $2 AND te.pending)
		FROM time_entries te JOIN users u ON u.id = te.user_id LEFT JOIN infrastructure i ON i.id = te.infrastructure_id
		LEFT JOIN cost_activities a ON a.id = te.activity_id
		WHERE ((te.started_at >= $1 AND te.started_at < $2) OR te.ended_at IS NULL)`+extra, args...).Scan(&all, &running, &pending); err != nil {
		componentLog("zeit").Warn().Err(err).Msg("zeitbuchungen zählen")
	}
	if f.target != "" || f.cc != "" || f.act != "" { // vergessene Arbeit kennt diese Felder nicht
		return all, running, pending, 0
	}
	wargs := []any{f.from, f.to.AddDate(0, 0, 1)}
	wc := f.conds("w", &wargs, false)
	wextra := ""
	if len(wc) > 0 {
		wextra = " AND " + strings.Join(wc, " AND ")
	}
	if err := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM work_sessions w JOIN users u ON u.id = w.user_id
		WHERE w.forgotten AND w.started_at >= $1 AND w.started_at < $2`+wextra, wargs...).Scan(&forgotten); err != nil {
		componentLog("zeit").Warn().Err(err).Msg("vergessene arbeit zählen")
	}
	return all, running, pending, forgotten
}

// TimeForgottenRow: vergessene Arbeit vom Terminal (am Terminal ohne Zeiteintrag
// geschlossen, work_sessions.forgotten) – zur Prüfung unter „Anwesenheit & Arbeitszeit“.
type TimeForgottenRow struct {
	ID, UserID, UserName, Kind, Title, InfraID, InfraName, Started, Day string
	FixURL                                                              string
}

func (h *Handler) loadTimeForgotten(ctx context.Context, f timeFilter, limit int) ([]TimeForgottenRow, error) {
	if f.target != "" || f.cc != "" || f.act != "" {
		return nil, nil
	}
	args := []any{f.from, f.to.AddDate(0, 0, 1)}
	where := append([]string{"w.forgotten AND w.started_at >= $1 AND w.started_at < $2"}, f.conds("w", &args, false)...)
	args = append(args, limit)
	rows, err := h.db.Query(ctx, `SELECT w.id::text, w.user_id::text, TRIM(u.first_name || ' ' || u.last_name), w.ref_type, w.title,
		COALESCE(w.infrastructure_id::text, ''), COALESCE(i.name, ''), w.started_at, w.ref_id::text
		FROM work_sessions w JOIN users u ON u.id = w.user_id LEFT JOIN infrastructure i ON i.id = w.infrastructure_id
		WHERE `+strings.Join(where, " AND ")+` ORDER BY w.started_at DESC LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TimeForgottenRow
	var refs []timeRecRef
	for rows.Next() {
		var x TimeForgottenRow
		var st time.Time
		var ref string
		if err := rows.Scan(&x.ID, &x.UserID, &x.UserName, &x.Kind, &x.Title, &x.InfraID, &x.InfraName, &st, &ref); err != nil {
			return nil, err
		}
		loc := st.In(workLocation)
		x.Started, x.Day = loc.Format("02.01.2006 15:04"), loc.Format("2006-01-02")
		out, refs = append(out, x), append(refs, timeRecRef{x.Kind, ref})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	var foreign []timeRecRef
	for i := range out {
		if out[i].UserID != f.uid {
			foreign = append(foreign, refs[i])
		}
	}
	if len(foreign) > 0 && f.viewer != nil {
		hidden := h.hiddenTimeRefs(f.viewer, foreign)
		for i := range out {
			if out[i].UserID != f.uid && hidden[refs[i]] {
				out[i].Title = tr(h.requestLang(f.viewer), msgForeignRecord)
			}
		}
	}
	return out, nil
}

// TimePersonSum: Summe je Person im Filter (Count = beendete, bestätigte Buchungen).
type TimePersonSum struct {
	Name, Sum string
	Count     int
	min       int
	id        string
	Split     *TimeSplitView // während der Produktion / produktionsfrei / gewertet
}

// TimeTracking: GET /time – Zeitbuchungen.
func (h *Handler) TimeTracking(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := getUser(r)
	q := r.URL.Query()
	nodes := h.infraTreeFor(r)
	f := timeFilterFrom(q, nodes)
	if err := h.timeScope(r, &f); err != nil {
		componentLog("zeit").Error().Err(err).Msg("sichtbarkeit der zeitbuchungen")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	infraPaths := infraPathByID(nodes)

	switch q.Get("export") {
	case "csv":
		h.timeCSV(w, r, f, infraPaths)
		return
	case "monat":
		h.timeMonthCSV(w, r, f)
		return
	}

	today := listToday()
	timelineFrom := f.from // Beginn des Zeitstrahls (im Reiter „Läuft“ ggf. früher)
	d := TimePageData{
		BaseData:     h.baseData(r, "time", "Zeitbuchungen", "Zeitraum"),
		TodayStr:     today.Format("02.01.2006"),
		IsAdmin:      f.others(),
		FilterUser:   f.person,
		FilterRange:  f.preset,
		FilterRaster: q.Get("raster"),
		RangeFromISO: f.from.Format("2006-01-02T15:04:05"),
		RangeToISO:   f.to.AddDate(0, 0, 1).Format("2006-01-02T15:04:05"),
		From:         f.from.Format("2006-01-02"),
		To:           f.to.Format("2006-01-02"),
		RangeLabel:   f.from.Format("02.01.2006") + " – " + f.to.Format("02.01.2006"),
		Tab:          f.tab,
		Grouped:      q.Get("gruppe") != "keine",
		Filter: TimeFilterView{Person: f.person, Team: f.team, Dept: f.dept, Infra: f.infra, Target: f.target,
			CostCenter: f.cc, Activity: f.act, Origin: f.origin},
		Targets: timeTargets, Origins: timeOrigins,
		CanAttendance: h.hasPerm(r, permAttendanceView),
	}
	if d.FilterRaster == "" {
		d.FilterRaster = "day"
	}
	for _, p := range []string{"today", "week", "month"} {
		a, b, _ := timePreset(p, today)
		d.Presets = append(d.Presets, TimePreset{Key: p, URL: listURL("/time", q, map[string]string{"von": a.Format("2006-01-02"),
			"bis": b.Format("2006-01-02"), "range": "", "export": ""}), Active: f.preset == p})
	}
	ws, _, _ := timePreset("week", today)
	d.WeekStr = ws.Format("02.01.") + " - " + ws.AddDate(0, 0, 6).Format("02.01.")
	d.Filter.InfraLabel = workInfraLabel(nodes, f.infra, nil)
	d.Filter.PersonDept = f.pdept
	if sp, sd, st := planSelectionFrom(q); sp == "" && (sd != "" || (st != "" && d.NewFrame)) {
		sight := planSight{all: f.viewAll, ids: append([]string{f.uid}, f.subs...), deps: f.deps}
		d.Selection = h.planSelectionLabel(ctx, d.Lang, sight, sp, sd, st)
		d.SelectionClear = planNodeLink("/time", q, "", "")
	}
	h.timeFilterOptions(ctx, r, f, &d)

	all, running, pending, forgotten := h.timeTabCounts(ctx, f)
	base := url.Values{}
	for k, v := range q {
		if k != "tab" && k != "export" {
			base[k] = v
		}
	}
	d.Tabs = []ListTab{{Key: "", Label: "Alle", Icon: "ti-list", URL: listURL("/time", base, nil), Count: all, Active: f.tab == ""}}
	for i, t := range timeTabDefs {
		d.Tabs = append(d.Tabs, ListTab{Key: t.Key, Label: t.Label, Icon: t.Icon, URL: listURL("/time", base, map[string]string{"tab": t.Key}),
			Count: []int{running, pending, forgotten}[i], Active: f.tab == t.Key})
	}

	if f.tab == "vergessen" {
		rows, err := h.loadTimeForgotten(ctx, f, timeShowLimit)
		if err != nil {
			componentLog("zeit").Error().Err(err).Msg("vergessene arbeit laden")
			d.Error = "Die vergessene Arbeit konnte nicht geladen werden."
		}
		for i := range rows {
			rows[i].InfraName = firstNonEmpty(infraPaths[rows[i].InfraID], rows[i].InfraName)
			if d.CanAttendance {
				rows[i].FixURL = "/attendance?" + url.Values{"person": {rows[i].UserID}, "von": {rows[i].Day}, "bis": {rows[i].Day}}.Encode()
			}
		}
		d.Forgotten = rows
	} else {
		rows, err := h.loadTimeList(ctx, f, timeShowLimit+1)
		if err != nil {
			componentLog("zeit").Error().Err(err).Msg("zeitbuchungen laden")
			d.Error = "Die Zeitbuchungen konnten nicht geladen werden."
		}
		if len(rows) > timeShowLimit {
			rows, d.Capped = rows[:timeShowLimit], true
		}
		// Aufteilung nach Produktionszeit über dieselbe Auswahl wie die Summen; schlägt sie fehl, fehlt nur sie
		splitArgs := []any{f.from, f.to.AddDate(0, 0, 1)}
		splits, splitErr := h.loadTimeSplits(ctx, nil, f.listWhere(&splitArgs), splitArgs)
		if splitErr != nil {
			componentLog("zeit").Warn().Err(splitErr).Msg("zeitbuchungen nach produktionszeit teilen")
		}
		factors := h.timeFactors(ctx)
		for _, row := range rows {
			v := timeEntryView(row.e)
			if d.NewFrame {
				v.setKind(row.e)
			}
			v.CanEdit = row.edit // der Server prüft beim Ändern noch einmal (mayEditOtherTime)
			v.RecArchived = row.archived
			if row.masked { // nur Anzeige: leer beim Ändern heißt „Text bleibt“
				v.Description, v.Masked = "", true
			}
			v.Mine = row.e.UserID == u.ID
			v.ActivityID, v.ActivityName = row.actID, row.actName
			v.Origin = timeOriginLabel(row.origin)
			v.InfraPath = firstNonEmpty(infraPaths[v.InfraID], v.InfraName)
			if row.e.DurationMin != nil && !row.e.Pending { // Unbestätigtes zählt nicht in den Summen
				v.minutes = *row.e.DurationMin
			}
			if s, ok := splits.ByID[v.ID]; ok {
				if s.FreeMin() > 0 {
					v.SplitFree = durationText(s.FreeMin())
				}
				if w := s.weighted(factors); w != s.Total() {
					v.SplitWeighted = durationText(w)
				}
			}
			d.Entries = append(d.Entries, v)
			if v.Running && v.Mine && d.Running == nil {
				running := v
				d.Running = &running
			}
		}
		total, people, err := h.timeSums(ctx, f)
		if err != nil {
			componentLog("zeit").Error().Err(err).Msg("summen der zeitbuchungen")
			d.Error = "Die Summen konnten nicht berechnet werden – die Liste ist vollständig, die Summen fehlen."
			total, people = 0, nil
		}
		d.TotalStr = durationText(total)
		if err != nil {
			d.TotalStr = "–" // keine Nullsumme vortäuschen
		}
		if d.IsAdmin {
			d.PersonSums = people
		}
		if err == nil && splitErr == nil && total > 0 {
			d.TotalSplit = splitView(splits.Total, factors)
			for i := range d.PersonSums {
				d.PersonSums[i].Split = splitView(splits.ByUser[d.PersonSums[i].id], factors)
			}
		}
		if d.Capped && d.Grouped {
			d.GroupSumsPartial = true
		}
		if f.tab == "laeuft" { // Zeitstrahl ab dem frühesten Beginn der laufenden Zeiten
			for _, row := range rows {
				if st := row.e.StartedAt.In(workLocation); st.Before(timelineFrom) {
					timelineFrom = time.Date(st.Year(), st.Month(), st.Day(), 0, 0, 0, 0, workLocation)
					d.RangeFromISO = timelineFrom.Format("2006-01-02T15:04:05")
				}
			}
		}
		if d.Grouped {
			d.Groups = groupRowsByInfra(d.Entries, func(v TimeEntryView) (string, string) { return v.InfraID, v.InfraName }, nodes)
			for i := range d.Groups {
				sum := 0
				var part timeSplit
				for _, it := range d.Groups[i].Items {
					sum += it.minutes
					part.add(splits.ByID[it.ID])
				}
				d.Groups[i].Sum = durationText(sum)
				if part.FreeMin() > 0 {
					d.Groups[i].Sum += " · " + tr(d.Lang, "produktionsfrei") + " " + durationText(part.FreeMin()) +
						" · " + tr(d.Lang, "gewertet") + " " + durationText(part.weighted(factors))
				}
				if d.Groups[i].Key != "" {
					d.Groups[i].URL = listURL("/time", q, map[string]string{"anlage": d.Groups[i].Key, "export": ""})
				}
			}
		}
	}
	info := fmt.Sprintf(tr(d.Lang, "%d Buchungen vom %s bis %s · zusammen %s"), len(d.Entries), f.from.Format("02.01.2006"), f.to.Format("02.01.2006"), d.TotalStr)
	switch f.tab {
	case "laeuft":
		info = fmt.Sprintf(tr(d.Lang, "%d laufende Zeiten (unabhängig vom Zeitraum)"), len(d.Entries))
	case "vergessen":
		info = fmt.Sprintf(tr(d.Lang, "%d vergessene Arbeiten vom Terminal – ohne Zeitbuchung geschlossen, bitte prüfen"), len(d.Forgotten))
	}
	if d.Capped {
		info += " · " + fmt.Sprintf(tr(d.Lang, "es werden die neuesten %d gezeigt – Filter enger stellen oder exportieren"), timeShowLimit)
	}
	exportURL := listURL("/time", q, map[string]string{"export": "csv"})
	d.Tools = listToolsFor(&d.BaseData, "/time", q, d.Grouped, f.tab != "vergessen", exportURL, info)
	if f.tab == "" {
		d.Tools.MonthURL = listURL("/time", q, map[string]string{"export": "monat"})
	}

	// „Einträge heute“: eigene Buchungen von heute – unabhängig von Zeitraum, Reiter und Filter
	_ = h.db.QueryRow(ctx, `SELECT COUNT(*) FROM time_entries WHERE user_id = $1::uuid AND started_at >= $2 AND started_at < $3`,
		u.ID, today, today.AddDate(0, 0, 1)).Scan(&d.TodayCount)
	d.TimelineOff = f.to.Sub(timelineFrom) > timeTimelineMaxDays*24*time.Hour
	if pend, err := h.time.ListPending(ctx, u.ID); err == nil {
		hidden := h.maskTimeEntries(r, pend)
		for _, e := range pend {
			v := timeEntryView(e)
			if hidden[e.ID] { // nur Anzeige: leer beim Ändern heißt „Text bleibt“
				v.Description, v.Masked = "", true
			}
			if d.NewFrame {
				v.setKind(e)
			}
			v.Mine = true
			d.PendingEntries = append(d.PendingEntries, v)
		}
	}
	h.timeTextOpen(r, &d)
	if d.Running == nil {
		if run, err := h.time.GetRunning(ctx, u.ID); err == nil && run != nil {
			v := timeEntryView(run)
			if d.NewFrame {
				v.setKind(run)
			}
			d.Running = &v
		}
	}
	var ids []string
	for _, e := range d.PendingEntries {
		ids = append(ids, e.ID)
	}
	if d.Running != nil {
		ids = append(ids, d.Running.ID)
	}
	acts := h.timeActivityNames(ctx, ids)
	for i := range d.PendingEntries {
		d.PendingEntries[i].ActivityID, d.PendingEntries[i].ActivityName = acts[d.PendingEntries[i].ID][0], acts[d.PendingEntries[i].ID][1]
	}
	if d.Running != nil && d.Running.ActivityName == "" {
		d.Running.ActivityID, d.Running.ActivityName = acts[d.Running.ID][0], acts[d.Running.ID][1]
	}
	h.attachTimeTree(r, &d.BaseData, f, d.Tabs)
	if v := d.PlanTree; v != nil && v.View == "tree" && r.URL.Query().Get("baum") != "1" && len(d.PendingEntries)+len(d.TextOpen) > 0 {
		v.View = "list" // Handy: Was zu bestätigen oder nachzutragen ist, steht über der Liste und läge sonst hinter dem Baum
	}
	h.render(w, "timetracking", d)
}

// timeFilterOptions: Auswahllisten der Filter – Personen nur so weit sichtbar.
func (h *Handler) timeFilterOptions(ctx context.Context, r *http.Request, f timeFilter, d *TimePageData) {
	d.Activities = h.activityGroups(ctx)
	if h.db == nil {
		return
	}
	if d.IsAdmin {
		opts := h.userOptions(ctx)
		if f.viewAll || len(f.deps) > 0 {
			d.Users = opts
		} else {
			allowed := map[string]bool{f.uid: true}
			for _, id := range f.subs {
				allowed[id] = true
			}
			for _, o := range opts {
				if allowed[o.ID] {
					d.Users = append(d.Users, o)
				}
			}
		}
		d.Teams = h.plannerGroupOptions(ctx)
		d.Depts = h.plannerDeptOptions(ctx)
	}
	d.CostCenters = h.simpleOptions(ctx, `SELECT id::text, TRIM(number || ' ' || name) FROM cost_centers WHERE active ORDER BY number, name`)
}

// timeCSV: die gefilterte Liste als CSV (ohne Reiter „Vergessen“ – dort gibt es keine Buchungen).
func (h *Handler) timeCSV(w http.ResponseWriter, r *http.Request, f timeFilter, infraPaths map[string]string) {
	if f.tab == "vergessen" {
		fg, err := h.loadTimeForgotten(r.Context(), f, timeCSVLimit+1)
		if err != nil {
			componentLog("zeit").Error().Err(err).Msg("vergessene arbeit exportieren")
			http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
			return
		}
		if len(fg) > timeCSVLimit {
			http.Error(w, fmt.Sprintf("Mehr als %d Einträge – bitte den Zeitraum oder Filter enger stellen und erneut exportieren.", timeCSVLimit), http.StatusRequestEntityTooLarge)
			return
		}
		recs := make([][]string, 0, len(fg))
		for _, x := range fg {
			recs = append(recs, []string{x.Started, x.UserName, x.Title, firstNonEmpty(infraPaths[x.InfraID], x.InfraName)})
		}
		writeListCSV(w, fmt.Sprintf("vergessene_arbeit_%s_%s.csv", f.from.Format("2006-01-02"), f.to.Format("2006-01-02")),
			[]string{"Beginn", "Person", "Arbeit", "Anlage"}, recs)
		return
	}
	rows, err := h.loadTimeList(r.Context(), f, timeCSVLimit+1)
	if err != nil {
		componentLog("zeit").Error().Err(err).Msg("zeitbuchungen exportieren")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	if len(rows) > timeCSVLimit {
		http.Error(w, fmt.Sprintf("Mehr als %d Zeitbuchungen – bitte den Zeitraum oder Filter enger stellen und erneut exportieren.", timeCSVLimit), http.StatusRequestEntityTooLarge)
		return
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.e.ID)
	}
	ccLabels, err := h.loadTimeCostCenterLabels(r.Context(), ids)
	if err != nil {
		componentLog("zeit").Error().Err(err).Msg("kostenstellen der zeitbuchungen laden")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	splits, err := h.loadTimeSplits(r.Context(), nil, []string{"te.id = ANY($1::uuid[])"}, []any{ids})
	if err != nil {
		componentLog("zeit").Error().Err(err).Msg("zeitbuchungen nach produktionszeit teilen")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	factors := h.timeFactors(r.Context())
	recs := make([][]string, 0, len(rows))
	for _, row := range rows {
		recs = append(recs, append(timeCSVRecord(row, infraPaths, ccLabels[row.e.ID]), timeSplitCSVCells(splits.ByID, row.e.ID, factors)...))
	}
	writeListCSV(w, fmt.Sprintf("zeitbuchungen_%s_%s.csv", f.from.Format("2006-01-02"), f.to.Format("2006-01-02")),
		append(append([]string{}, timeCSVHead...), timeSplitCSVHead...), recs)
}

// timeCSVHead: Spalten des Exports der Zeitbuchungen. „Kostenstelle“ steht als „Nummer Name“ da,
// getrennt von der Anlage (vorher „Anlage / Kostenstelle“ mit nur dem Anlagenpfad).
var timeCSVHead = []string{"Datum", "Beginn", "Ende", "Dauer (Min)", "Person", "Art", "Beschreibung", "Anlage", "Kostenstelle", "Tätigkeit", "Herkunft", "Unbestätigt"}

// timeCSVRecord: eine Zeile des Exports; ccLabel = „Nummer Name“ der Kostenstelle, leer = ohne Kostenstelle.
func timeCSVRecord(row timeListRow, infraPaths map[string]string, ccLabel string) []string {
	e := row.e
	st := e.StartedAt.In(workLocation)
	end, dur := "", ""
	if e.EndedAt != nil {
		end = e.EndedAt.In(workLocation).Format("15:04")
	}
	if e.DurationMin != nil {
		dur = strconv.Itoa(*e.DurationMin)
	}
	pend := ""
	if e.Pending {
		pend = "ja"
	}
	if ccLabel == "" {
		ccLabel = timeNoCostCenter
	}
	infra := firstNonEmpty(infraPaths[derefStr(e.InfrastructureID)], e.InfraName)
	return []string{st.Format("2006-01-02"), st.Format("15:04"), end, dur, e.UserName, timeEntryTypeLabel(e),
		e.DisplayTitle(), infra, ccLabel, row.actName, timeOriginLabel(row.origin), pend}
}

// loadTimeCostCenterLabels: „Nummer Name“ der Kostenstelle je Buchung nach der einen Regel
// timeCostCenterSQL (wie Filter, Summe und Monatsauswertung). Buchungen ohne Kostenstelle fehlen.
func (h *Handler) loadTimeCostCenterLabels(ctx context.Context, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := h.db.Query(ctx, `SELECT te.id::text, TRIM(cc.number || ' ' || cc.name)
		FROM time_entries te JOIN cost_centers cc ON cc.id = `+timeCostCenterSQL+`
		WHERE te.id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, label string
		if err := rows.Scan(&id, &label); err != nil {
			return nil, err
		}
		out[id] = label
	}
	return out, rows.Err()
}

// setKind: Art-Symbol des Vorgangs hinter der Buchung (neuer Rahmen, gedämpft – eine Zeitbuchung
// ist Vergangenheit, die Priorität von heute färbt sie nicht, F6). Buchungen ohne Vorgang
// (Anlage, IT-Asset, Sonstiges) bekommen keines.
func (v *TimeEntryView) setKind(e *timetracking.TimeEntry) {
	if m := timeKindModule(string(e.RefType), targetKindText(e)); m != "" {
		v.KindIcon = recordIcon(m)
	}
}
