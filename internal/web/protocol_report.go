package web

// Wochenbericht Vorgänge und Vorgangsplanung (Entwurf 2026-12-15, „Die fünf Arten“):
// Daten sammeln und Sicht prüfen. Eine Regel für beides – beim Erzeugen fällt heraus,
// was die erstellende Person nicht sehen darf, beim Öffnen wird dieselbe Prüfung für
// alle enthaltenen Vorgänge (protocol.Record) verlangt.

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/assignees"
	"pdh/internal/core/users"
	"pdh/internal/core/vorgnr"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/protocol"
)

// Bereiche eines Berichts (protocols.subject_type).
const (
	scopeCompany    = "company"
	scopeDepartment = "department"
	scopeInfra      = "infra"
)

// reportSel: Auswahl eines Berichts. From und To sind Tage in Firmenzeit.
type reportSel struct {
	Kind      protocol.Kind
	Scope, ID string
	From, To  time.Time
	Types     []string // leer = alle
}

const (
	recPlan       = "maintenance_plan" // geplanter Termin aus dem Jahresplan
	recObligation = "infra_obligation"
	// Cybersecurity-Pflicht: auch nach dem Löschen nur mit infrastructure.cyber
	recObligationCyber = "infra_obligation_cyber"

	protoMaxRecords = 2000
	reportMaxDays     = 92

	msgReportTooBig = protoRefusal("Zu viele Vorgänge. Bitte einen kleineren Bereich oder Zeitraum wählen.")
)

type reportType struct{ Key, Label, One string }

var (
	weekTypes = []reportType{{"fault", "Störungen", "Störung"}, {"ticket", "Tickets", "Ticket"}, {"task", "Aufgaben", "Aufgabe"},
		{"maintenance", "Wartung", "Wartung"}, {"setup", "Rüstzeiten", "Rüstzeit"}, {"downtime", "Stillstände", "Stillstand"}}
	planTypes = []reportType{{"maintenance", "Wartung", "Wartung"}, {"task", "Aufgaben", "Aufgabe"}, {"ticket", "Tickets", "Ticket"},
		{"fault", "Störungen", "Störung"}, {"obligation", "Prüfpflichten", "Prüfpflicht"}}
)

func reportTypesOf(k protocol.Kind) []reportType {
	if k == protocol.KindPlanning {
		return planTypes
	}
	return weekTypes
}

// pickTypes: die gewählten Arten in fester Reihenfolge; ohne gültige Wahl alle.
func pickTypes(k protocol.Kind, want []string) []reportType {
	all := reportTypesOf(k)
	var out []reportType
	for _, t := range all {
		if slices.Contains(want, t.Key) {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return all
	}
	return out
}

func typeKeys(list []reportType) []string {
	out := make([]string, len(list))
	for i, t := range list {
		out[i] = t.Key
	}
	return out
}

// workTable: die vier Vorgangsarten mit Termin und Zuständigen.
type workTable struct {
	table, ref, module, url string
	open                    []string
	created, done           string
}

var workTables = map[string]workTable{
	"fault": {"faults", "fault", "fault", "/faults/", []string{"detected", "analyzing", "in_progress", "pending"},
		"COALESCE(r.detected_at, r.created_at)", "COALESCE(r.resolved_at, r.updated_at)"},
	"ticket": {"tickets", "ticket", "ticket", "/tickets/", []string{"open", "in_progress", "pending"},
		"r.created_at", "COALESCE(r.resolved_at, r.updated_at)"},
	"task": {"tasks", "task", "task", "/tasks/", []string{"open", "in_progress", "pending"},
		"r.created_at", "COALESCE(r.resolved_at, r.updated_at)"},
	"maintenance": {"maintenance_tasks", "maintenance_task", "maintenance", "/maintenance/tasks/", []string{"open", "in_progress", "pending"},
		"r.created_at", "r.completed_at"},
}

var reportStatusNames = map[string]string{"detected": "Gemeldet", "analyzing": "Analyse", "in_progress": "In Arbeit",
	"pending": "Wartet", "open": "Offen", "resolved": "Gelöst", "closed": "Geschlossen", "done": "Erledigt"}

func reportStatus(s string) string {
	if n := reportStatusNames[s]; n != "" {
		return n
	}
	return s
}

// ── Sicht und Rechte je Vorgang ──────────────────────────────

var recordTables = map[string]struct {
	table, scope string
	perms        []string
}{
	"fault":            {"faults", "fault", []string{"faults.view"}},
	"ticket":           {"tickets", "ticket", []string{"tickets.view"}},
	"task":             {"tasks", "task", nil},
	"maintenance_task": {"maintenance_tasks", "maintenance_task", []string{"maintenance.view"}},
	recPlan:            {"maintenance_plans", recPlan, []string{"maintenance.view"}},
	setupRef:           {"setup_times", setupRef, []string{permSetupView}},
	"downtime":         {"downtimes", "downtime", []string{permDowntimeView, permDowntimeEdit}},
}

// reportCache: Ergebnisse der Sichtprüfung für die Dauer einer lesenden Anfrage (Liste,
// Widget) – dieselben Vorgänge stehen in vielen Berichten.
type reportCache struct {
	seen    map[protocol.Record]bool
	decided map[string]bool // Art, Anlage und Abteilungen: Recht bzw. Abteilungsgrenze
	sight   map[string]bool // Protokoll
}

type reportCacheKey struct{}

func newReportCache() *reportCache {
	return &reportCache{seen: map[protocol.Record]bool{}, decided: map[string]bool{}, sight: map[string]bool{}}
}

// withReportCache: nur für lesende Wege – nach einer Änderung muss neu geprüft werden.
func (h *Handler) withReportCache(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), reportCacheKey{}, newReportCache()))
}

func reportCacheOf(r *http.Request) *reportCache {
	if c, ok := r.Context().Value(reportCacheKey{}).(*reportCache); ok {
		return c
	}
	return newReportCache()
}

// reportPrewarm prüft die Vorgänge vieler Berichte in einem Zug. Ein Fehler zeigt sich
// bei der Prüfung je Bericht noch einmal und wird dort gemeldet.
func (h *Handler) reportPrewarm(r *http.Request, list []*protocol.Protocol) {
	var recs []protocol.Record
	for _, p := range list {
		if p.Kind.Report() || p.Kind == protocol.KindProject {
			recs = append(recs, p.Records...)
		}
	}
	if len(recs) > 0 {
		_, _ = h.recordsVisible(r, recs)
	}
}

// recordsVisible: welche dieser Vorgänge darf die Person sehen? Abteilung und
// Bau-Sperre (sightCond bzw. obligationSight) und das Ansichtsrecht der Art in den
// Abteilungen des Vorgangs; Beteiligte brauchen das Recht nicht (ein Administrator mit
// Stammabteilung nur innerhalb dieser). Ein gelöschter Vorgang zählt nach seiner
// festgehaltenen Anlage.
func (h *Handler) recordsVisible(r *http.Request, recs []protocol.Record) ([]bool, error) {
	cache := reportCacheOf(r)
	byType := map[string][]protocol.Record{}
	queued := map[protocol.Record]bool{}
	for _, x := range recs {
		if _, ok := cache.seen[x]; !ok && !queued[x] {
			queued[x] = true
			byType[x.RefType] = append(byType[x.RefType], x)
		}
	}
	for ref, list := range byType {
		var err error
		if ref == recObligation || ref == recObligationCyber {
			err = h.obligationsVisible(r, cache, ref, list)
		} else {
			err = h.workVisible(r, cache, ref, list)
		}
		if err != nil {
			return nil, err
		}
	}
	out := make([]bool, len(recs))
	for i, x := range recs {
		out[i] = cache.seen[x]
	}
	return out, nil
}

func recordIDsOf(list []protocol.Record) []string {
	out := make([]string, len(list))
	for i, x := range list {
		out[i] = x.ID
	}
	return out
}

// obligationsVisible: vorhandene Pflichten nach obligationSight; für gelöschte gilt
// dieselbe Regel an ihrer Anlage (Cybersecurity steht in der Art des Eintrags).
func (h *Handler) obligationsVisible(r *http.Request, cache *reportCache, ref string, list []protocol.Record) error {
	ctx := r.Context()
	cond, args, ok := h.obligationSight(r, "o", 1)
	if !ok {
		return nil
	}
	seen, err := h.idFlags(ctx, `SELECT o.id::text, COALESCE((`+cond+`), false) FROM infra_obligations o WHERE o.id = ANY($1::uuid[])`,
		append([]any{recordIDsOf(list)}, args...)...)
	if err != nil {
		return err
	}
	var infras []string
	for _, x := range list {
		if _, exists := seen[x.ID]; !exists && x.InfraID != "" {
			infras = append(infras, x.InfraID)
		}
	}
	kind := "inspection"
	if ref == recObligationCyber {
		kind = "cybersecurity"
	}
	atInfra := map[string]bool{}
	if len(infras) > 0 {
		if atInfra, err = h.idFlags(ctx, `SELECT o.infrastructure_id::text, COALESCE((`+cond+`), false)
			FROM (SELECT id AS infrastructure_id, '`+kind+`'::text AS kind FROM infrastructure WHERE id = ANY($1::uuid[])) o`,
			append([]any{infras}, args...)...); err != nil {
			return err
		}
	}
	scope := h.requestScope(r)
	for _, x := range list {
		v, exists := seen[x.ID]
		if !exists {
			var found bool
			if v, found = atInfra[x.InfraID]; !found {
				// auch die Anlage fehlt: nur wer keiner Grenze unterliegt und das Recht überall hat
				v = !h.constructionSight(r).Locked(x.InfraID) && (scope == nil || scope.All) &&
					h.stockPermAll(r, "infrastructure.view") && (ref != recObligationCyber || h.stockPermAll(r, permInfraCyber))
			}
		}
		cache.seen[x] = v
	}
	return nil
}

// workVisible: Vorgänge einer Art. Unbekannte Arten bleiben unsichtbar.
func (h *Handler) workVisible(r *http.Request, cache *reportCache, ref string, list []protocol.Record) error {
	t, known := recordTables[ref]
	if !known {
		return nil
	}
	ctx := r.Context()
	cs := h.constructionSight(r)
	scope := h.requestScope(r)
	u := getUser(r)
	ids := recordIDsOf(list)
	cond, args := sightCond(scope, t.scope, "r", 1)
	if cond == "" {
		cond = "true"
	}
	seen, err := h.idFlags(ctx, `SELECT r.id::text, COALESCE((`+cond+`), false) FROM `+t.table+` r WHERE r.id = ANY($1::uuid[])`,
		append([]any{ids}, args...)...)
	if err != nil {
		return err
	}

	// gelöschte Vorgänge: ihre Anlage muss in der Sicht liegen
	var gone []string
	for _, x := range list {
		if _, exists := seen[x.ID]; !exists && x.InfraID != "" {
			gone = append(gone, x.InfraID)
		}
	}
	infraCond, infraArgs := sightInfraCond(scope, "r", 1)
	goneSeen := map[string]bool{}
	if infraCond != "" && len(gone) > 0 {
		if goneSeen, err = h.idFlags(ctx, `SELECT r.infrastructure_id::text, COALESCE((`+infraCond+`), false)
			FROM (SELECT id AS infrastructure_id FROM infrastructure WHERE id = ANY($1::uuid[])) r`,
			append([]any{gone}, infraArgs...)...); err != nil {
			return err
		}
	}

	depts, batched := h.recordDepartmentsBatch(ctx, t.scope, ids)
	current, ok := h.recordInfraBatch(ctx, t.scope, ids)
	batched = batched && ok
	// gleiche Anlage und gleiche Abteilungen: dieselbe Antwort
	decide := func(what, id string, check func() bool) bool {
		if !batched || current[id] == "" {
			return check()
		}
		d := slices.Clone(depts[id])
		sort.Strings(d)
		key := what + "|" + ref + "|" + current[id] + "|" + strings.Join(d, ",")
		v, done := cache.decided[key]
		if !done {
			v = check()
			cache.decided[key] = v
		}
		return v
	}
	permAt := func(refType, id string) bool {
		for _, perm := range t.perms {
			if id == "" && h.stockPermAll(r, perm) || id != "" && h.hasPermRec(r, perm, refType, id) {
				return true
			}
		}
		return false
	}

	var others []protocol.Record // ohne Recht: vielleicht beteiligt
	for _, x := range list {
		visible, exists := seen[x.ID]
		switch {
		case exists && !visible:
		case !exists && (cs.Locked(x.InfraID) || x.InfraID == "" && scope != nil && !scope.All):
		case !exists && x.InfraID != "" && infraCond != "" && !goneSeen[x.InfraID]:
		case len(t.perms) == 0:
			cache.seen[x] = true
		case !exists:
			cache.seen[x] = permAt("infrastructure", x.InfraID)
		case decide("recht", x.ID, func() bool { return permAt(t.scope, x.ID) }):
			cache.seen[x] = true
		default:
			others = append(others, x)
		}
		if _, set := cache.seen[x]; !set {
			cache.seen[x] = false
		}
	}
	if len(others) == 0 {
		return nil
	}
	st, ok := scopeTables[t.scope]
	if !ok {
		return nil
	}
	involved, err := h.idFlags(ctx, `SELECT r.id::text, true FROM `+st.table+` r WHERE r.id = ANY($2::uuid[]) AND (`+st.people+`)`,
		u.ID, recordIDsOf(others))
	if err != nil {
		return err
	}
	for _, x := range others {
		// an einer Anlage im Bau nur Mitglieder; Administratoren nur innerhalb ihrer Grenze
		if !involved[x.ID] || cs.Locked(current[x.ID]) {
			continue
		}
		if u.Role.Base() == users.RoleAdmin && decide("grenze", x.ID, func() bool {
			return h.adminHomeRecordBlocked(ctx, u.ID, string(u.Role), t.scope, x.ID)
		}) {
			continue
		}
		cache.seen[x] = true
	}
	return nil
}

func (h *Handler) idFlags(ctx context.Context, sql string, args ...any) (map[string]bool, error) {
	rows, err := h.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	var id string
	var flag bool
	_, err = pgx.ForEachRow(rows, []any{&id, &flag}, func() error {
		out[id] = flag
		return nil
	})
	return out, err
}

// reportSight: darf die Person den ganzen Bericht sehen?
func (h *Handler) reportSight(r *http.Request, p *protocol.Protocol) (result bool) {
	cache := reportCacheOf(r)
	if v, ok := cache.sight[p.ID]; ok {
		return v
	}
	defer func() {
		if p.ID != "" {
			cache.sight[p.ID] = result
		}
	}()
	if p.SubjectType == scopeInfra {
		if h.constructionSight(r).Locked(p.SubjectID) || !h.canViewRec(r, "infrastructure", p.SubjectID) {
			return false
		}
	}
	seen, err := h.recordsVisible(r, p.Records)
	if err != nil {
		componentLog("protokolle").Warn().Err(err).Msg("sicht auf bericht prüfen")
		return false
	}
	return !slices.Contains(seen, false)
}

// reportResponsible: Abteilungsleitung des Bereichs (alle betroffenen Abteilungen).
func (h *Handler) reportResponsible(ctx context.Context, p *protocol.Protocol, uid string) (bool, error) {
	var sql string
	switch p.SubjectType {
	case scopeDepartment:
		sql = `SELECT EXISTS (SELECT 1 FROM departments WHERE id = $1::uuid AND manager_id = $2::uuid)`
	case scopeInfra:
		sql = `SELECT count(*) > 0 AND bool_and(d.manager_id IS NOT DISTINCT FROM $2::uuid)
			FROM infrastructure_department idp JOIN departments d ON d.id = idp.department_id WHERE idp.infrastructure_id = $1::uuid`
	default:
		return false, nil
	}
	var ok *bool
	if err := h.db.QueryRow(ctx, sql, p.SubjectID, uid).Scan(&ok); err != nil {
		return false, err
	}
	return ok != nil && *ok, nil
}

// reportScopeDepts: Abteilungen, die der gewählte Bereich selbst betrifft.
func (h *Handler) reportScopeDepts(ctx context.Context, scope, id string) ([]string, error) {
	switch scope {
	case scopeDepartment:
		return []string{id}, nil
	case scopeInfra:
		return h.recordDepartmentsErr(ctx, "infrastructure", id)
	case scopeProject:
		return h.recordDepartmentsErr(ctx, "project", id)
	}
	return nil, nil
}

// ── Sammeln ──────────────────────────────────────────────────

type reportItem struct {
	rec                     protocol.Record
	typ, number, title, who string
	status, url             string
	created                 time.Time
	done, start, end        *time.Time
	due                     string             // JJJJ-MM-TT, "" = ohne Termin
	people                  []assignees.Person // alle Zuständigen („Stunden je Person“)
	assigned                bool
	minutes                 int
	waiting                 bool // wartet: nicht überfällig (unterbrochene Wartung zählt)
}

// reportScopeSQL: Bedingung auf r (mit Platzhalter $n) für den Bereich. ref ist die Art der
// Vorgänge: ohne Anlage zählt die Abteilung jeder zuständigen Person, ohne Zuständige die der
// erstellenden ("" = nur über die Anlage).
func (h *Handler) reportScopeSQL(ctx context.Context, sel reportSel, infraExpr, ref string, args *[]any) (string, error) {
	switch sel.Scope {
	case scopeInfra:
		*args = append(*args, sel.ID)
		return fmt.Sprintf(` AND %s IN (WITH RECURSIVE t AS (SELECT id FROM infrastructure WHERE id = $%d::uuid
			UNION ALL SELECT i.id FROM infrastructure i JOIN t ON i.parent_id = t.id) SELECT id FROM t)`, infraExpr, len(*args)), nil
	case scopeDepartment:
		depts, err := h.deptSubtree(ctx, []string{sel.ID})
		if err != nil {
			return "", err
		}
		*args = append(*args, depts)
		n := len(*args)
		cond := fmt.Sprintf(`EXISTS (SELECT 1 FROM infrastructure_department sd WHERE sd.infrastructure_id = %s AND sd.department_id::text = ANY($%d::text[]))`, infraExpr, n)
		if ref != "" {
			// von den Zuständigen des Vorgangs aus, nicht über alle Personen der Abteilung
			cond += fmt.Sprintf(` OR %[1]s IS NULL AND EXISTS (SELECT 1 FROM record_assignees sa JOIN users su ON su.id = sa.user_id
					WHERE sa.ref_type = '%[3]s' AND sa.ref_id = r.id AND su.department_id::text = ANY($%[2]d::text[]))
				OR %[1]s IS NULL AND r.assigned_to IS NULL AND EXISTS (SELECT 1 FROM users su WHERE su.id = r.created_by AND su.department_id::text = ANY($%[2]d::text[]))`,
				infraExpr, n, assignees.Ref(ref))
		}
		return " AND (" + cond + ")", nil
	}
	return "", nil
}

// workItems: Störungen, Tickets, Aufgaben oder Wartungen des Bereichs. where zählt
// seine Platzhalter ab $1; args sind dessen Werte.
func (h *Handler) workItems(ctx context.Context, sel reportSel, typ, where string, args []any) ([]reportItem, error) {
	t := workTables[typ]
	open := "'" + strings.Join(t.open, "','") + "'"
	art, _ := vorgnr.ArtOf(t.module)
	join, minutes := "", "0"
	if typ == "maintenance" {
		join, minutes = " LEFT JOIN maintenance_plans mp ON mp.id = r.plan_id", "COALESCE(mp.estimated_min, 0)"
		where += " AND r.status::text <> 'skipped'"
	}
	scope, err := h.reportScopeSQL(ctx, sel, "r.infrastructure_id", t.ref, &args)
	if err != nil {
		return nil, err
	}
	rows, err := h.db.Query(ctx, `SELECT r.id::text, COALESCE(r.infrastructure_id::text, ''), `+vorgnr.SQL(art, "r")+`, r.title::text, r.status::text,
			COALESCE((SELECT au.first_name || ' ' || au.last_name FROM users au WHERE au.id = r.assigned_to),
				(SELECT g.name FROM user_groups g WHERE g.id = r.assigned_group_id), '') || `+assigneeMoreSQL(t.ref, "r")+`,
			r.assigned_to IS NOT NULL OR r.assigned_group_id IS NOT NULL, `+t.created+`,
			CASE WHEN r.status::text IN (`+open+`) THEN NULL ELSE `+t.done+` END,
			COALESCE(to_char(`+sqlPlanDayOf(typ, "r", "r.due_date")+`, 'YYYY-MM-DD'), ''), `+minutes+`, NOT `+sqlDueCounts(typ, "r")+`
		FROM `+t.table+` r`+join+`
		WHERE NOT (r.archived_at IS NOT NULL AND r.status::text IN (`+open+`))`+where+scope+`
		ORDER BY `+t.created+`, r.id LIMIT `+strconv.Itoa(protoMaxRecords+1), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []reportItem
	for rows.Next() {
		it := reportItem{typ: typ, rec: protocol.Record{RefType: t.ref}}
		if err := rows.Scan(&it.rec.ID, &it.rec.InfraID, &it.number, &it.title, &it.status, &it.who,
			&it.assigned, &it.created, &it.done, &it.due, &it.minutes, &it.waiting); err != nil {
			return nil, err
		}
		it.url = t.url + it.rec.ID
		out = append(out, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ids := make([]string, len(out))
	for i, it := range out {
		ids[i] = it.rec.ID
	}
	people, err := assignees.Load(ctx, h.db, t.ref, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].people = people[out[i].rec.ID]
	}
	return out, nil
}

// spanItems: Rüstzeiten bzw. Stillstände, die in [from, to) liefen.
func (h *Handler) spanItems(ctx context.Context, sel reportSel, typ string, from, to time.Time) ([]reportItem, error) {
	args := []any{from, to}
	scope, err := h.reportScopeSQL(ctx, sel, "r.infrastructure_id", "", &args)
	if err != nil {
		return nil, err
	}
	ref, table, number, title := "downtime", "downtimes", "''", "r.reason_name"
	if typ == "setup" {
		ref, table = setupRef, "setup_times"
		number, title = "r.number::text", "COALESCE(NULLIF(r.button_name, ''), (SELECT sr.name FROM setup_reasons sr WHERE sr.id = r.reason_id), '')"
	}
	rows, err := h.db.Query(ctx, `SELECT r.id::text, r.infrastructure_id::text, `+number+`, `+title+`, r.started_at, r.ended_at
		FROM `+table+` r WHERE r.started_at < $2 AND (r.ended_at IS NULL OR r.ended_at > $1) AND r.archived_at IS NULL`+scope+`
		ORDER BY r.started_at, r.id LIMIT `+strconv.Itoa(protoMaxRecords+1), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []reportItem
	for rows.Next() {
		it := reportItem{typ: typ, rec: protocol.Record{RefType: ref}}
		if err := rows.Scan(&it.rec.ID, &it.rec.InfraID, &it.number, &it.title, &it.start, &it.end); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// obligationItems: Prüfpflichten des Bereichs mit Termin bis to.
func (h *Handler) obligationItems(ctx context.Context, sel reportSel, to time.Time) ([]reportItem, error) {
	args := []any{to.Format("2006-01-02")}
	scope, err := h.reportScopeSQL(ctx, sel, "o.infrastructure_id", "", &args)
	if err != nil {
		return nil, err
	}
	rows, err := h.db.Query(ctx, `SELECT o.id::text, o.infrastructure_id::text, o.title, COALESCE(o.responsible_to::text, ''),
			COALESCE((SELECT TRIM(u.first_name || ' ' || u.last_name) FROM users u WHERE u.id = o.responsible_to), ''),
			to_char(o.next_due, 'YYYY-MM-DD'), o.kind = 'cybersecurity'
		FROM infra_obligations o JOIN infrastructure i ON i.id = o.infrastructure_id
		WHERE o.next_due <= $1::date AND i.active AND `+obligationNotSuperseded("o")+scope+`
		ORDER BY o.next_due, o.title LIMIT `+strconv.Itoa(protoMaxRecords+1), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []reportItem
	for rows.Next() {
		it := reportItem{typ: "obligation", rec: protocol.Record{RefType: recObligation}}
		var cyber bool
		var who assignees.Person
		if err := rows.Scan(&it.rec.ID, &it.rec.InfraID, &it.title, &who.ID, &who.Name, &it.due, &cyber); err != nil {
			return nil, err
		}
		if cyber {
			it.rec.RefType = recObligationCyber
		}
		if it.who, it.assigned = who.Name, who.ID != ""; it.assigned {
			it.people = []assignees.Person{who}
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// visitItems: geplante Wartungstermine aus dem Jahresplan.
func (h *Handler) visitItems(ctx context.Context, sel reportSel) ([]reportItem, error) {
	if h.maint == nil {
		return nil, nil
	}
	visits, err := h.maint.Repo().VisitsInRange(ctx, sel.From, sel.To, maintenance.VisitPlanned)
	if err != nil {
		return nil, err
	}
	var inScope map[string]bool
	if sel.Scope != scopeCompany {
		args := []any{}
		scope, err := h.reportScopeSQL(ctx, sel, "x.id", "", &args)
		if err != nil {
			return nil, err
		}
		if inScope, err = h.idFlags(ctx, `SELECT x.id::text, true FROM infrastructure x WHERE true`+scope, args...); err != nil {
			return nil, err
		}
	}
	var out []reportItem
	for _, v := range visits {
		if inScope != nil && !inScope[v.InfraID] {
			continue
		}
		it := reportItem{typ: "maintenance", rec: protocol.Record{RefType: recPlan, ID: v.PlanID, InfraID: v.InfraID},
			title: v.PlanName, due: v.Day.Format("2006-01-02"), minutes: v.EstimatedMin, people: v.Assignees}
		if resp := derefOr(v.ResponsibleTo, ""); len(it.people) == 0 && resp != "" {
			it.people = []assignees.Person{{ID: resp}} // Name in visitNames
		}
		it.assigned = len(it.people) > 0 || v.GroupName != ""
		out = append(out, it)
	}
	return out, h.visitNames(ctx, out, visits)
}

// visitNames: Zuständige der Termine („Anna +1“, sonst verantwortliche Person oder Gruppe).
func (h *Handler) visitNames(ctx context.Context, items []reportItem, visits []maintenance.Visit) error {
	var ids []string
	for _, it := range items {
		for _, p := range it.people {
			if p.Name == "" {
				ids = append(ids, p.ID)
			}
		}
	}
	names := map[string]string{}
	if len(ids) > 0 {
		rows, err := h.db.Query(ctx, `SELECT id::text, TRIM(first_name || ' ' || last_name) FROM users WHERE id = ANY($1::uuid[])`, ids)
		if err != nil {
			return err
		}
		var id, name string
		if _, err := pgx.ForEachRow(rows, []any{&id, &name}, func() error { names[id] = name; return nil }); err != nil {
			return err
		}
	}
	groups := map[string]string{}
	for _, v := range visits {
		if v.GroupName != "" {
			groups[v.PlanID] = v.GroupName
		}
	}
	for i := range items {
		for j, p := range items[i].people {
			if p.Name == "" {
				items[i].people[j].Name = names[p.ID]
			}
		}
		items[i].who = assigneeShort(items[i].people)
		if items[i].who == "" {
			items[i].who = groups[items[i].rec.ID]
		}
	}
	return nil
}

// ── Bericht erzeugen ─────────────────────────────────────────

// reportDraft: Bericht im Namen der Person der Anfrage – nur Vorgänge, die sie sehen
// darf. Fehlt etwas, trägt er „Auszug“.
func (h *Handler) reportDraft(r *http.Request, sel reportSel) (*protocol.Protocol, error) {
	ctx := r.Context()
	if !sel.Kind.Report() {
		return nil, protoRefusal("Bitte die Protokollart wählen.")
	}
	if sel.From.IsZero() || sel.To.Before(sel.From) || sel.To.Sub(sel.From) > reportMaxDays*24*time.Hour {
		return nil, protoRefusal("Bitte einen Zeitraum von höchstens drei Monaten wählen.")
	}
	subject, err := h.reportSubject(r, sel.Scope, sel.ID)
	if err != nil {
		return nil, err
	}
	if sel.Scope == scopeCompany {
		sel.ID = ""
		if !h.stockPermAll(r, permFormsCreate) {
			return nil, protoRefusal("Für das ganze Unternehmen brauchst du das Recht in allen Abteilungen.")
		}
	}
	types := pickTypes(sel.Kind, sel.Types)
	var items []reportItem
	if sel.Kind == protocol.KindWeek {
		items, err = h.weekItems(ctx, sel, types)
	} else {
		items, err = h.planItems(ctx, sel, types)
	}
	if err != nil {
		return nil, err
	}
	if len(items) > protoMaxRecords {
		return nil, msgReportTooBig
	}
	recs := make([]protocol.Record, len(items))
	for i, it := range items {
		recs[i] = it.rec
	}
	seen, err := h.recordsVisible(r, recs)
	if err != nil {
		return nil, err
	}
	p := &protocol.Protocol{Kind: sel.Kind, SubjectType: sel.Scope, SubjectID: sel.ID}
	if sel.Scope == scopeInfra {
		p.InfraID = sel.ID
	}
	var visible []reportItem
	have := map[protocol.Record]bool{}
	for i, it := range items {
		if !seen[i] {
			p.Partial = true
			continue
		}
		visible = append(visible, it)
		if !have[it.rec] {
			have[it.rec] = true
			p.Records = append(p.Records, it.rec)
		}
	}
	if err := h.reportDepts(ctx, p); err != nil {
		return nil, err
	}

	period := sel.From.Format("02.01.2006") + " – " + sel.To.Format("02.01.2006")
	p.Title = sel.Kind.Label() + " " + subject + " · " + period
	if sel.Kind == protocol.KindWeek {
		_, week := sel.From.ISOWeek()
		p.Title = fmt.Sprintf("KW %d · %s · %s", week, subject, period)
	}
	u := getUser(r)
	names := make([]string, len(types))
	for i, t := range types {
		names[i] = t.Label
	}
	d := protocol.Data{Fields: map[string]string{
		"title": p.Title, "period": period, "subject": subject, "types": strings.Join(typeKeys(types), ","),
		"types_text": strings.Join(names, ", "), "creator": userFullName(r), "date": time.Now().Format("02.01.2006"),
	}, Tables: map[string]protocol.Table{}}
	paths := infraPathByID(h.infraTreeFor(r))
	if sel.Kind == protocol.KindWeek {
		weekData(&d, sel, types, visible, paths, listToday())
	} else {
		planData(&d, visible, paths, listToday())
	}
	h.protoLetterhead(ctx, &d, u.ID, d.Fields["date"])
	p.Data = d
	p.OwnWork = []string{u.ID} // „selbst freigegeben“: das selbst erstellte Protokoll
	fy, fm, fd := sel.From.Date()
	ty, tm, td := sel.To.Date()
	from, to := time.Date(fy, fm, fd, 0, 0, 0, 0, time.UTC), time.Date(ty, tm, td, 0, 0, 0, 0, time.UTC)
	p.PeriodFrom, p.PeriodTo = &from, &to
	return p, nil
}

// reportSubject: Name des Bereichs; prüft, dass die Person ihn wählen darf.
func (h *Handler) reportSubject(r *http.Request, scope, id string) (string, error) {
	const choose = protoRefusal("Bitte Abteilung, Anlage oder das ganze Unternehmen wählen.")
	var sql string
	switch scope {
	case scopeCompany:
		return "Ganzes Unternehmen", nil
	case scopeDepartment:
		sql = `SELECT name FROM departments WHERE id = $1::uuid`
	case scopeInfra:
		sql = `SELECT name FROM infrastructure WHERE id = $1::uuid`
	default:
		return "", choose
	}
	if !isUUIDString(id) || scope == scopeInfra && (h.constructionSight(r).Locked(id) || !h.canViewRec(r, "infrastructure", id)) {
		return "", choose
	}
	var name string
	err := h.db.QueryRow(r.Context(), sql, id).Scan(&name)
	if err == pgx.ErrNoRows {
		return "", choose
	}
	return name, err
}

// reportDepts: die Abteilungsgruppen für die Protokoll-Rechte – der Bereich selbst und
// jeder enthaltene Vorgang (Recht in einer seiner Abteilungen).
func (h *Handler) reportDepts(ctx context.Context, p *protocol.Protocol) error {
	have := map[string]bool{}
	add := func(g []string) {
		if len(g) == 0 {
			return
		}
		g = slices.Clone(g)
		sort.Strings(g)
		if k := strings.Join(g, ","); !have[k] {
			have[k] = true
			p.DeptGroups = append(p.DeptGroups, g)
		}
	}
	own, err := h.reportScopeDepts(ctx, p.SubjectType, p.SubjectID)
	if err != nil {
		return err
	}
	add(own)
	var infras []string
	for _, x := range p.Records {
		if x.InfraID != "" && !slices.Contains(infras, x.InfraID) {
			infras = append(infras, x.InfraID)
		}
	}
	depts, ok := h.recordDepartmentsBatch(ctx, "infrastructure", infras)
	if !ok {
		return fmt.Errorf("abteilungen der anlagen nicht ladbar")
	}
	for _, id := range infras {
		add(depts[id])
	}
	return nil
}

// weekBounds: Beginn und (ausschließliches) Ende des Berichtszeitraums in Firmenzeit.
func weekBounds(sel reportSel) (time.Time, time.Time) {
	return sel.From, sel.To.AddDate(0, 0, 1)
}

func (h *Handler) weekItems(ctx context.Context, sel reportSel, types []reportType) ([]reportItem, error) {
	start, end := weekBounds(sel)
	var out []reportItem
	for _, t := range types {
		var list []reportItem
		var err error
		if t.Key == "setup" || t.Key == "downtime" {
			list, err = h.spanItems(ctx, sel, t.Key, start, end)
		} else {
			w := workTables[t.Key]
			where := fmt.Sprintf(` AND %[1]s < $2 AND (r.status::text IN ('%[2]s') OR %[3]s >= $1)`,
				w.created, strings.Join(w.open, "','"), w.done)
			if t.Key == "maintenance" {
				// künftige Aufträge stehen nicht im Wochenbericht: offen nur, was bis Wochenende fällig ist
				where = fmt.Sprintf(` AND (r.status::text IN ('%s') AND r.due_date < $2 AND %s < $2 OR r.completed_at >= $1 AND r.completed_at < $2)`,
					strings.Join(w.open, "','"), w.created)
			}
			list, err = h.workItems(ctx, sel, t.Key, where, []any{start, end})
		}
		if err != nil {
			return nil, err
		}
		out = append(out, list...)
		if len(out) > protoMaxRecords {
			return nil, msgReportTooBig
		}
	}
	return out, nil
}

// weekData: Kennzahlen und Listen. Bei der Wartung zählt als „neu“, was in der Woche
// fällig wurde.
func weekData(d *protocol.Data, sel reportSel, types []reportType, items []reportItem, paths map[string]string, now time.Time) {
	start, end := weekBounds(sel)
	// überfällig: Termin vor dem Stichtag (Ende der Woche, höchstens heute)
	cut := end.Format("2006-01-02")
	if today := now.Format("2006-01-02"); today < cut {
		cut = today
	}
	var isNew, done, open, overdue, downMin int
	faults := map[string]int{}
	for _, t := range types {
		d.Fields["has_"+t.Key] = "1"
		var rows []reportItem
		for _, it := range items {
			if it.typ == t.Key {
				rows = append(rows, it)
			}
		}
		table := protocol.Table{Empty: "Keine " + t.Label + " in diesem Zeitraum."}
		sort.SliceStable(rows, func(i, j int) bool { return paths[rows[i].rec.InfraID] < paths[rows[j].rec.InfraID] })
		for i, it := range rows {
			if i == 0 || rows[i-1].rec.InfraID != it.rec.InfraID {
				table.Rows = append(table.Rows, protocol.Row{Group: reportInfra(paths, it.rec.InfraID)})
			}
			if it.start != nil { // Rüstzeit, Stillstand
				a, b := *it.start, end
				status := "läuft"
				if it.end != nil {
					status = "beendet"
					if it.end.Before(b) {
						b = *it.end
					}
				}
				if now.Before(b) {
					b = now
				}
				if a.Before(start) {
					a = start
				}
				minutes := max(int(b.Sub(a).Minutes()), 0)
				if t.Key == "downtime" {
					downMin += minutes
				}
				title := it.title
				if it.number != "" {
					title = "#" + it.number + " " + title
				}
				table.Rows = append(table.Rows, protocol.Row{Cells: map[string]string{
					"start": it.start.In(time.Local).Format("02.01. 15:04"), "title": title, "duration": durationText(minutes), "status": status}})
				continue
			}
			due, parseErr := time.ParseInLocation("2006-01-02", it.due, start.Location())
			created := it.created
			if t.Key == "maintenance" {
				created = due
				if parseErr != nil {
					created = it.created
				}
			}
			if !created.Before(start) && created.Before(end) {
				isNew++
				if t.Key == "fault" {
					faults[it.rec.InfraID]++
				}
			}
			if it.done != nil && !it.done.Before(start) && it.done.Before(end) {
				done++
			}
			status := reportStatus(it.status)
			if it.done == nil || !it.done.Before(end) {
				open++
				if it.due != "" && it.due < cut && !it.waiting {
					overdue++
					status += " · überfällig"
				}
			}
			table.Rows = append(table.Rows, protocol.Row{Cells: map[string]string{
				"number": it.number, "title": it.title, "status": status, "who": it.who}})
		}
		d.Tables[t.Key] = table
	}
	d.Fields["k_new"], d.Fields["k_done"] = strconv.Itoa(isNew), strconv.Itoa(done)
	d.Fields["k_open"], d.Fields["k_overdue"] = strconv.Itoa(open), strconv.Itoa(overdue)
	d.Fields["k_downtime"] = "–"
	if d.Fields["has_downtime"] != "" {
		d.Fields["k_downtime"] = durationText(downMin)
	}
	var top []string
	for id := range faults {
		if id != "" {
			top = append(top, id)
		}
	}
	sort.Slice(top, func(i, j int) bool {
		if faults[top[i]] != faults[top[j]] {
			return faults[top[i]] > faults[top[j]]
		}
		return paths[top[i]] < paths[top[j]]
	})
	table := protocol.Table{}
	for _, id := range top[:min(len(top), 5)] {
		table.Rows = append(table.Rows, protocol.Row{Cells: map[string]string{"infra": reportInfra(paths, id), "count": strconv.Itoa(faults[id])}})
	}
	d.Tables["top"] = table
}

func reportInfra(paths map[string]string, id string) string {
	if p := paths[id]; p != "" {
		return p
	}
	return "Ohne Anlage"
}

// planItems: was im Zeitraum ansteht und was schon überfällig ist.
func (h *Handler) planItems(ctx context.Context, sel reportSel, types []reportType) ([]reportItem, error) {
	today := listToday().Format("2006-01-02")
	var out []reportItem
	for _, t := range types {
		var list []reportItem
		var err error
		switch t.Key {
		case "obligation":
			list, err = h.obligationItems(ctx, sel, sel.To)
			// vor dem Zeitraum, aber noch nicht überfällig: gehört nicht dazu
			first := sel.From.Format("2006-01-02")
			list = slices.DeleteFunc(list, func(it reportItem) bool { return it.due < first && it.due >= today })
		default:
			w := workTables[t.Key]
			day := sqlPlanDayOf(t.Key, "r", "r.due_date") + "::date"
			where := fmt.Sprintf(` AND r.status::text IN ('%[1]s') AND (%[2]s BETWEEN $1::date AND $2::date
				OR %[2]s < '%[4]s'::date AND %[3]s)`, strings.Join(w.open, "','"), day, sqlDueCounts(t.Key, "r"), today)
			list, err = h.workItems(ctx, sel, t.Key, where, []any{sel.From.Format("2006-01-02"), sel.To.Format("2006-01-02")})
			if err == nil && t.Key == "maintenance" {
				var visits []reportItem
				visits, err = h.visitItems(ctx, sel)
				list = append(list, visits...)
			}
		}
		if err != nil {
			return nil, err
		}
		out = append(out, list...)
		if len(out) > protoMaxRecords {
			return nil, msgReportTooBig
		}
	}
	return out, nil
}

func planData(d *protocol.Data, items []reportItem, paths map[string]string, now time.Time) {
	today := now.Format("2006-01-02")
	label := map[string]string{}
	for _, t := range planTypes {
		label[t.Key] = t.One
	}
	first := d.Fields["period"][:10]
	from := ""
	if t, err := time.Parse("02.01.2006", first); err == nil {
		from = t.Format("2006-01-02")
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].due != items[j].due {
			return items[i].due < items[j].due
		}
		return paths[items[i].rec.InfraID] < paths[items[j].rec.InfraID]
	})
	days := protocol.Table{Empty: "Nichts geplant."}
	unassigned := protocol.Table{Empty: "Alles ist zugewiesen."}
	overdue := protocol.Table{Empty: "Nichts ist überfällig."}
	type load struct {
		name           string
		count, minutes int
	}
	persons := map[string]*load{}
	last := ""
	for _, it := range items {
		title := it.title
		if it.number != "" {
			title = it.number + " · " + title
		}
		kind := label[it.typ]
		if it.rec.RefType == recPlan {
			kind += " (Jahresplan)"
		}
		cells := map[string]string{"date": isoDay(it.due), "kind": kind, "title": title, "infra": reportInfra(paths, it.rec.InfraID), "who": it.who}
		// geplante Termine in der Vergangenheit werden noch beauftragt, sie sind nicht überfällig
		if it.due < today && it.rec.RefType != recPlan && (it.due < from || from == "") {
			overdue.Rows = append(overdue.Rows, protocol.Row{Cells: cells})
			continue
		}
		if it.due < from {
			continue
		}
		if it.due != last {
			last = it.due
			head := isoDay(it.due)
			if t, err := time.Parse("2006-01-02", it.due); err == nil {
				head = protoWeekdayNames[(int(t.Weekday())+6)%7] + ", " + head
			}
			days.Rows = append(days.Rows, protocol.Row{Group: head})
		}
		if it.minutes > 0 {
			cells["duration"] = durationText(it.minutes)
		}
		days.Rows = append(days.Rows, protocol.Row{Cells: cells})
		if !it.assigned {
			unassigned.Rows = append(unassigned.Rows, protocol.Row{Cells: cells})
		}
		for _, p := range it.people { // bei jeder zuständigen Person
			l := persons[p.ID]
			if l == nil {
				l = &load{name: p.Name}
				persons[p.ID] = l
			}
			l.count++
			l.minutes += it.minutes
		}
	}
	var list []*load
	for _, l := range persons {
		list = append(list, l)
	}
	sort.Slice(list, func(i, j int) bool { return strings.ToLower(list[i].name) < strings.ToLower(list[j].name) })
	hours := protocol.Table{}
	for _, l := range list {
		hours.Rows = append(hours.Rows, protocol.Row{Cells: map[string]string{"person": l.name, "count": strconv.Itoa(l.count),
			"hours": strings.Replace(strconv.FormatFloat(float64(l.minutes)/60, 'f', 1, 64), ".", ",", 1) + " h"}})
	}
	d.Tables["days"], d.Tables["persons"], d.Tables["unassigned"], d.Tables["overdue"] = days, hours, unassigned, overdue
}

// loadListProtocols: Widget „Protokolle zur Freigabe“ – dieselbe Sicht und Regel wie
// die Liste; die neuesten Entwürfe zuerst.
func loadListProtocols(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permFormsView)
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	drafts, err := h.protoStore().List(ctx, protocol.Filter{State: protocol.StateDraft, Limit: protoScanLimit})
	if err != nil {
		return nil, err
	}
	lang := ctxLang(ctx)
	var out []listItem
	r = h.withReportCache(r)
	for i, p := range drafts {
		if len(out) == widgetRows {
			break
		}
		if i%40 == 0 {
			h.reportPrewarm(r, drafts[i:min(i+40, len(drafts))])
		}
		if !h.protoCanView(r, p) || h.protoReleaseDenied(r, p) != "" {
			continue
		}
		out = append(out, listItem{Icon: "ti-file-certificate", Title: p.Title,
			Sub: joinSub(protoNumber(p), tr(lang, p.Kind.Label()), p.CreatedAt.In(time.Local).Format("02.01. 15:04")),
			URL: "/protocols/" + p.ID, Badge: tr(lang, "Entwurf"), BadgeClass: "b-gray"})
	}
	return out, nil
}
