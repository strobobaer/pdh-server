package web

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"pdh/internal/core/listsort"
	"pdh/internal/core/vorgnr"
)

// Anlagen-Historie der Infrastruktur-Stammkarte: fuehrt Stoerungen,
// Tickets, Aufgaben, Wartungsauftraege, Projekte, deren Massnahmen, die
// darueber verbrauchten Ersatzteile und die Anlagen-Kommentare zu einer
// gemeinsamen Zeitleiste zusammen - filterbar nach Modul, Zeitraum,
// Status und Freitext, optional inklusive aller Unteranlagen.

// infraHistoryModule beschreibt ein Modul der Anlagen-Historie
// (Filter-Chip, Icon, Beschriftung).
type infraHistoryModule struct {
	Key   string
	Label string
	icon  string // fest nur für Module ohne Vorgangsart (Icon() nimmt sonst das Register)
	Dot   string
}

var infraHistoryModules = []infraHistoryModule{
	{"fault", "Störungen", "", "d-red"},
	{"ticket", "Tickets", "", "d-amber"},
	{"task", "Aufgaben", "", "d-blue"},
	{"maintenance", "Wartung", "", "d-green"},
	{"project", "Projekte", "", "d-blue"},
	{setupRef, "Rüstzeiten", "", "d-blue"},
	{"action", "Maßnahmen", "ti-list-check", "d-blue"},
	{"part", "Ersatzteile", "ti-package", "d-amber"},
	{"comment", "Kommentare", "ti-message", "d-blue"},
	{"lab", "Laborprüfungen", "ti-flask", "d-blue"}, // nur neuer Rahmen (lab_nok.go)
}

// Icon: Vorgangsarten zeigen ihr Symbol aus dem Register (recordIcon), die übrigen Module das feste.
func (m infraHistoryModule) Icon() string {
	if _, ok := recordKindDefOf(m.Key); ok {
		return recordIcon(m.Key)
	}
	return m.icon
}

func infraHistoryModuleByKey(key string) (infraHistoryModule, bool) {
	for _, m := range infraHistoryModules {
		if m.Key == key {
			return m, true
		}
	}
	return infraHistoryModule{}, false
}

// Bezugstypen, auf die ein Anlagen-Kommentar verweisen darf, mit
// Tabelle, Titelspalte und Detail-URL.
var infraCommentRefTypes = map[string]struct {
	Table, TitleCol, URLPrefix, Label string
}{
	"fault":            {"faults", "title", "/faults/", "Störung"},
	"ticket":           {"tickets", "title", "/tickets/", "Ticket"},
	"task":             {"tasks", "title", "/tasks/", "Aufgabe"},
	"maintenance_task": {"maintenance_tasks", "title", "/maintenance/tasks/", "Wartung"},
	"project":          {"projects", "name", "/projects/", "Projekt"},
}

const (
	infraHistoryPageLimit   = 200
	infraHistoryExportLimit = 10000
)

// infraHistoryGroupLimit: Für „Häufigste zuerst“ und „Gleiches zusammen“ wird über die gefilterte
// Menge gerechnet, nicht nur über die ersten Zeilen der Seite (Variable, damit Tests sie senken können).
var infraHistoryGroupLimit = 2000

// infraHistoryFilter sind die Filterparameter der Anlagen-Historie
// (aus der Query-String des Filterformulars).
type infraHistoryFilter struct {
	Modules         []string
	Query           string
	From            *time.Time
	To              *time.Time
	FromValue       string
	ToValue         string
	State           string // "" | open | closed
	IncludeChildren bool
	// Sort: Sortierart der Zeitleiste (leer = neueste zuerst, so auch beim CSV-Export).
	Sort listsort.Mode
}

func parseInfraHistoryFilter(r *http.Request) infraHistoryFilter {
	q := r.URL.Query()
	f := infraHistoryFilter{
		Query: strings.TrimSpace(q.Get("q")),
		State: q.Get("state"),
		// Beim ersten Laden (ohne Formular) Unteranlagen standardmaessig
		// einbeziehen; danach entscheidet die Checkbox.
		IncludeChildren: q.Get("children") == "1" || q.Get("filtered") == "",
	}
	if f.State != "open" && f.State != "closed" {
		f.State = ""
	}
	for _, m := range q["module"] {
		if _, ok := infraHistoryModuleByKey(m); ok {
			f.Modules = append(f.Modules, m)
		}
	}
	if len(f.Modules) == 0 && q.Get("filtered") == "" {
		for _, m := range infraHistoryModules {
			f.Modules = append(f.Modules, m.Key)
		}
	}
	if t, err := time.Parse("2006-01-02", q.Get("from")); err == nil {
		f.From, f.FromValue = &t, q.Get("from")
	}
	if t, err := time.Parse("2006-01-02", q.Get("to")); err == nil {
		f.To, f.ToValue = &t, q.Get("to")
	}
	return f
}

func (f infraHistoryFilter) HasModule(key string) bool {
	for _, m := range f.Modules {
		if m == key {
			return true
		}
	}
	return false
}

// likePattern maskiert LIKE-Platzhalter, damit "%"/"_" im Suchtext
// woertlich gesucht werden.
func likePattern(s string) string {
	s = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
	return "%" + s + "%"
}

// infraScopeCTE ist die rekursive Anlagen-Auswahl: die Anlage selbst und
// - wenn $2 true ist - alle Unteranlagen.
const infraScopeCTE = `
	scope AS (
		SELECT id FROM infrastructure WHERE id = $1::uuid
		UNION ALL
		SELECT i.id FROM infrastructure i JOIN scope s ON i.parent_id = s.id WHERE $2::bool
	)`

// infraHistoryTreeCTE: CTE „free“ der Historie – die Anlage samt ALLEN Unteranlagen (unabhängig vom
// Schalter „Unteranlagen“), soweit ohne Abteilung oder in einer erlaubten Abteilung der Rolle
// ($pDeps). Grundlage der Abteilungsgrenze (recScopeAt) für Vorgänge, Maßnahmen, Teile und
// Kommentare mit Bezug – wie im Reiter „Vorgänge“, in der Abfrage statt danach in Go.
func infraHistoryTreeCTE(pDeps int) string {
	return `
	tree AS (
		SELECT id FROM infrastructure WHERE id = $1::uuid
		UNION ALL
		SELECT i.id FROM infrastructure i JOIN tree s ON i.parent_id = s.id
	),
	free AS MATERIALIZED (SELECT id FROM tree WHERE id::text = ANY($` + strconv.Itoa(pDeps) + `::text[]))`
}

// histPeople: „an diesem Vorgang beteiligt“ für den Alias ($pUser = Benutzer; Mitglieder des Projekts
// zählen mit, wie in der Sicht der Listen).
func histPeople(kind, alias string, pUser int) string {
	// geklammert: die Kette besteht aus OR-Zweigen, ein folgendes AND gilt für alle
	return "(" + scopePeople(scopeTables[kind], alias, pUser) + ")"
}

// histInlineCond: dieselbe Sicht für Abfragen, die ihre Platzhalter selbst vergeben: $pUser Benutzer,
// $pUser+1 sichtbare Anlagen, $pUser+2 nicht gesperrte Anlagen (nur bei eingeschränkter Rolle).
func histInlineCond(sc *deptScope, kind, alias string, pUser int) string {
	return withView(sc, kind, alias, fmt.Sprintf("(%[1]s.infrastructure_id::text = ANY($%[2]d::text[]) OR (%[3]s AND (%[1]s.infrastructure_id IS NULL OR %[1]s.infrastructure_id::text = ANY($%[4]d::text[]))))",
		alias, pUser+1, histPeople(kind, alias, pUser), pUser+2))
}

// withView: hängt an cond das Ansichtsrecht in der Abteilung des Vorgangs an (view_scope.go).
func withView(sc *deptScope, kind, alias, cond string) string {
	view := sc.viewCond(kind, alias)
	if view == "" {
		return cond
	}
	return "(" + cond + " AND " + view + ")"
}

// recScopeAt: Sicht der Rolle auf einen Vorgang der Art kind unter alias – dieselbe Regel wie
// sightCond (Abteilung, Mitglied, Bau-Sperre), aber je Anlage vorab gerechnet (infraHistorySightOf):
// $pUser Benutzer, $pScoped eingeschränkt ja/nein, $pScoped+1 gesperrt nicht (Anlagen, die nicht im Bau
// gesperrt sind); „free“ = Anlagen des Baums, die die Person sieht (vis). Beteiligung hebt die Bau-Sperre
// nie auf. Ohne Einschränkung lässt „NOT $eingeschränkt“ alles durch.
func recScopeAt(sc *deptScope, kind, alias string, pUser, pScoped int) string {
	return withView(sc, kind, alias, fmt.Sprintf("(NOT $%d::bool OR %s.infrastructure_id IN (SELECT id FROM free) OR (%s AND (%s.infrastructure_id IS NULL OR %s.infrastructure_id::text = ANY($%d::text[]))))",
		pScoped, alias, histPeople(kind, alias, pUser), alias, alias, pScoped+1))
}

// infraHistoryScope: Abteilungsgrenze der Rolle für einen Vorgang der Art kind unter alias
// ($p Benutzer, $p+1 Abteilungen, $p+2 eingeschränkt; CTE „free“ aus infraHistoryTreeCTE).
// Aufgaben heißen hier „tk“: „ta“ steht in scopeTables schon für task_assignees.
func infraHistoryScope(sc *deptScope, kind, alias string, p int) string {
	return recScopeAt(sc, kind, alias, p, p+2)
}

// infraCommentRefJoins: der Vorgang, auf den ein Anlagen-Kommentar zeigt (Alias c), je Art.
const infraCommentRefJoins = `
		LEFT JOIN faults cf ON c.ref_type = 'fault' AND cf.id = c.ref_id
		LEFT JOIN tickets ct ON c.ref_type = 'ticket' AND ct.id = c.ref_id
		LEFT JOIN tasks cta ON c.ref_type = 'task' AND cta.id = c.ref_id
		LEFT JOIN maintenance_tasks cm ON c.ref_type = 'maintenance_task' AND cm.id = c.ref_id
		LEFT JOIN projects cp ON c.ref_type = 'project' AND cp.id = c.ref_id
		LEFT JOIN setup_times cs ON c.ref_type IN ('setup', 'clean') AND cs.id = c.ref_id
		LEFT JOIN downtimes cdt ON c.ref_type = 'downtime' AND cdt.id = c.ref_id`

// infraCommentScopeSQL: Abteilungsgrenze für einen Kommentar – mit Bezug gilt die Grenze des
// Vorgangs (ein nicht mehr vorhandener Vorgang verbirgt nichts, wie recordInScope), ohne Bezug
// ist er frei. Unbekannte Arten verbirgt schon die Spalte kinds.
func infraCommentScopeSQL(sight *deptScope, p int) string {
	ref := func(kind, alias string) string {
		return `(` + alias + `.id IS NULL OR ` + infraHistoryScope(sight, kind, alias, p) + `)`
	}
	return `(CASE c.ref_type
			WHEN 'fault' THEN ` + ref("fault", "cf") + `
			WHEN 'ticket' THEN ` + ref("ticket", "ct") + `
			WHEN 'task' THEN ` + ref("task", "cta") + `
			WHEN 'maintenance_task' THEN ` + ref("maintenance_task", "cm") + `
			WHEN 'project' THEN ` + ref("project", "cp") + `
			WHEN 'setup' THEN ` + ref(setupRef, "cs") + `
			WHEN 'clean' THEN ` + ref(setupRef, "cs") + `
			WHEN 'downtime' THEN ` + ref("downtime", "cdt") + `
			ELSE true END)`
}

// infraStockMovesSQL sind alle Lagerbewegungen, die ueber einen Vorgang
// (Stoerung/Ticket/Aufgabe/Wartung) einer Anlage im Scope zugeordnet sind – nur, wenn jeder
// beteiligte Vorgang die Abteilungsgrenze durchlässt (Platzhalter ab $p wie infraHistoryScope).
// Entnahmen zaehlen positiv, Rueckbuchungen ('in') negativ.
func infraStockMovesSQL(vs *deptScope, p int) string {
	return `
	moves AS (
		SELECT sm.id, sm.part_id, sm.created_at, sm.created_by,
		       ` + consumedSQL + ` AS net_qty,
		       COALESCE(f.infrastructure_id, t.infrastructure_id, tk.infrastructure_id, m.infrastructure_id) AS infra_id,
		       COALESCE('Störung: ' || ` + vorgnr.SQLTitle(vorgnr.Stoerung, "f", "f.title") + `, 'Ticket: ' || ` + vorgnr.SQLTitle(vorgnr.Ticket, "t", "t.title") + `,
		                'Aufgabe: ' || ` + vorgnr.SQLTitle(vorgnr.Aufgabe, "tk", "tk.title") + `, 'Wartung: ' || ` + vorgnr.SQLTitle(vorgnr.Wartung, "m", "m.title") + `, '') AS parent_title,
		       COALESCE(sm.fault_id, sm.ticket_id, sm.task_id, sm.maintenance_task_id) AS record_id,
			       array_remove(ARRAY[CASE WHEN sm.fault_id IS NOT NULL THEN 'fault' END,
			                          CASE WHEN sm.ticket_id IS NOT NULL THEN 'ticket' END,
			                          CASE WHEN sm.task_id IS NOT NULL THEN 'task' END,
			                          CASE WHEN sm.maintenance_task_id IS NOT NULL THEN 'maintenance_task' END], NULL)::text[] AS kinds
		FROM stock_movements sm
		LEFT JOIN faults f ON f.id = sm.fault_id
		LEFT JOIN tickets t ON t.id = sm.ticket_id
		LEFT JOIN tasks tk ON tk.id = sm.task_id
		LEFT JOIN maintenance_tasks m ON m.id = sm.maintenance_task_id
		WHERE sm.type IN ` + consumedTypesSQL + `
		  AND COALESCE(f.infrastructure_id, t.infrastructure_id, tk.infrastructure_id, m.infrastructure_id) IN (SELECT id FROM scope)
		  AND (sm.fault_id IS NULL OR ` + infraHistoryScope(vs, "fault", "f", p) + `)
		  AND (sm.ticket_id IS NULL OR ` + infraHistoryScope(vs, "ticket", "t", p) + `)
		  AND (sm.task_id IS NULL OR ` + infraHistoryScope(vs, "task", "tk", p) + `)
		  AND (sm.maintenance_task_id IS NULL OR ` + infraHistoryScope(vs, "maintenance_task", "m", p) + `)
	)`
}

// infraHistoryScopeP: erster Platzhalter der Abteilungsgrenze in der Historien-Abfrage
// ($7 Benutzer, $8 sichtbare Anlagen, $9 eingeschränkt, $10 nicht gesperrte Anlagen); die Modulliste der Liste folgt als $11.
const infraHistoryScopeP = 7

// infraHistoryBaseSQLAt liefert alle Historien-Eintraege (ohne Modulfilter)
// als CTE "filtered". Parameter: $1 Anlage, $2 Unteranlagen, $3 Suche,
// $4 von, $5 bis, $6 Status, $p–$p+3 Sicht der Rolle (infraHistorySight.scopeArgs).
// Jede Teilabfrage trägt die Grenze ihres Quell-Vorgangs – Zähler, Liste, Seitengrenze, CSV und
// Ersatzteil-Auswertung zählen damit nur, was die Person sehen darf. hidden (nicht sichtbare
// Projekte) und allowed (Arten mit Ansichtsrecht) stehen als geprüfte Literale in der Abfrage.
func infraHistoryBaseSQLAt(vs *deptScope, p int, hidden, allowed []string) string {
	sc := func(kind, alias string) string { return ` AND ` + infraHistoryScope(vs, kind, alias, p) }
	hiddenLit := infraHiddenProjectsLiteral(hidden)
	return `
WITH RECURSIVE` + infraScopeCTE + `,` + infraHistoryTreeCTE(p+1) + `,` + infraStockMovesSQL(vs, p) + `,
	entries AS (
		SELECT 'fault'::text AS module, f.id::text AS id, f.title::text AS title,
		       COALESCE(f.description, '') || ' ' || COALESCE(f.resolution, '') || ' ' || COALESCE(f.root_cause, '') AS body,
		       f.status::text AS status, f.created_at AS occurred_at, f.resolved_at AS closed_at,
		       '/faults/' || f.id AS url, f.created_by AS author_id, f.infrastructure_id AS infra_id,
		       ''::text AS parent_title, NULL::numeric AS qty, ''::text AS unit, false AS pinned,
			       ARRAY['fault']::text[] AS kinds, ` + vorgnr.SQL(vorgnr.Stoerung, "f") + ` AS nr
		FROM faults f WHERE f.infrastructure_id IN (SELECT id FROM scope)` + sc("fault", "f") + `
		UNION ALL
		SELECT 'ticket', t.id::text, t.title, COALESCE(t.description, '') || ' ' || COALESCE(t.resolution, ''),
		       t.status::text, t.created_at, t.resolved_at, '/tickets/' || t.id, t.created_by, t.infrastructure_id,
		       '', NULL, '', false, ARRAY['ticket']::text[], ` + vorgnr.SQL(vorgnr.Ticket, "t") + `
		FROM tickets t WHERE t.infrastructure_id IN (SELECT id FROM scope)` + sc("ticket", "t") + `
		UNION ALL
		SELECT 'task', tk.id::text, tk.title, COALESCE(tk.description, '') || ' ' || COALESCE(tk.resolution, ''),
		       tk.status, tk.created_at, tk.resolved_at, '/tasks/' || tk.id, tk.created_by, tk.infrastructure_id,
		       COALESCE('Projekt: ' || ` + vorgnr.SQLTitle(vorgnr.Projekt, "p", "p.name") + `, ''), NULL, '', false, ARRAY['task']::text[], ` + vorgnr.SQL(vorgnr.Aufgabe, "tk") + `
		FROM tasks tk LEFT JOIN projects p ON p.id = tk.project_id
		       AND NOT (p.id::text = ANY(` + hiddenLit + `)) AND ` + infraHistoryProjNameScope(p) + `
		WHERE tk.infrastructure_id IN (SELECT id FROM scope)` + sc("task", "tk") + `
		UNION ALL
		SELECT 'maintenance', m.id::text, m.title, COALESCE(m.description, '') || ' ' || COALESCE(m.notes, ''),
		       m.status::text, COALESCE(m.completed_at, m.due_date), m.completed_at, '/maintenance/tasks/' || m.id,
		       m.created_by, m.infrastructure_id, COALESCE('Plan: ' || mp.name, ''), NULL, '', false, ARRAY['maintenance_task']::text[], ` + vorgnr.SQL(vorgnr.Wartung, "m") + `
		FROM maintenance_tasks m LEFT JOIN maintenance_plans mp ON mp.id = m.plan_id
		WHERE m.infrastructure_id IN (SELECT id FROM scope)` + sc("maintenance_task", "m") + `
		UNION ALL
		SELECT 'project', p.id::text, p.name, COALESCE(p.description, ''),
		       p.status, p.created_at, CASE WHEN p.status = 'completed' THEN p.updated_at END, '/projects/' || p.id,
		       p.created_by, p.infrastructure_id, '', NULL, '', false, ARRAY['project']::text[], ` + vorgnr.SQL(vorgnr.Projekt, "p") + `
		FROM projects p WHERE p.infrastructure_id IN (SELECT id FROM scope)
		  AND NOT (p.id::text = ANY(` + hiddenLit + `))` + sc("project", "p") + `
		UNION ALL
		SELECT 'setup', s.id::text, ` + setupTitleSQL + `, COALESCE(s.note, '') || ' ' || sr.name,
		       s.status, s.started_at, s.ended_at, '/setup/' || s.id, s.created_by, s.infrastructure_id,
		       '', NULL, '', false, ARRAY['setup']::text[], ''
		FROM setup_times s JOIN setup_reasons sr ON sr.id = s.reason_id
		WHERE s.infrastructure_id IN (SELECT id FROM scope)` + sc(setupRef, "s") + `
		UNION ALL
		SELECT 'action', a.id::text, f.title, a.description, '', a.created_at, NULL, '/faults/' || f.id,
		       a.created_by, f.infrastructure_id, 'Störung', NULL, '', false, ARRAY['fault']::text[], ` + vorgnr.SQL(vorgnr.Stoerung, "f") + `
		FROM fault_actions a JOIN faults f ON f.id = a.fault_id WHERE f.infrastructure_id IN (SELECT id FROM scope)` + sc("fault", "f") + `
		UNION ALL
		SELECT 'action', a.id::text, t.title, a.description, '', a.created_at, NULL, '/tickets/' || t.id,
		       a.created_by, t.infrastructure_id, 'Ticket', NULL, '', false, ARRAY['ticket']::text[], ` + vorgnr.SQL(vorgnr.Ticket, "t") + `
		FROM ticket_actions a JOIN tickets t ON t.id = a.ticket_id WHERE t.infrastructure_id IN (SELECT id FROM scope)` + sc("ticket", "t") + `
		UNION ALL
		SELECT 'action', a.id::text, tk.title, a.description, '', a.created_at, NULL, '/tasks/' || tk.id,
		       a.created_by, tk.infrastructure_id, 'Aufgabe', NULL, '', false, ARRAY['task']::text[], ` + vorgnr.SQL(vorgnr.Aufgabe, "tk") + `
		FROM task_actions a JOIN tasks tk ON tk.id = a.task_id WHERE tk.infrastructure_id IN (SELECT id FROM scope)` + sc("task", "tk") + `
		UNION ALL
		SELECT 'action', a.id::text, m.title, a.description, '', a.created_at, NULL, '/maintenance/tasks/' || m.id,
		       a.created_by, m.infrastructure_id, 'Wartung', NULL, '', false, ARRAY['maintenance_task']::text[], ` + vorgnr.SQL(vorgnr.Wartung, "m") + `
		FROM maintenance_task_actions a JOIN maintenance_tasks m ON m.id = a.task_id WHERE m.infrastructure_id IN (SELECT id FROM scope)` + sc("maintenance_task", "m") + `
		UNION ALL
		SELECT 'part', mv.id::text, sp.part_number || ' · ' || sp.name,
		       COALESCE(sp.manufacturer, '') || ' ' || COALESCE(sp.manufacturer_part, ''),
		       '', mv.created_at, NULL, '/inventory/' || sp.id, mv.created_by, mv.infra_id,
		       mv.parent_title, mv.net_qty, sp.unit, false, mv.kinds, ''
		FROM moves mv JOIN spare_parts sp ON sp.id = mv.part_id
		UNION ALL
		SELECT 'lab', lo.id::text, lo.number || ' · ' || lo.title, lo.plan_name || ' ' || lo.charge,
		       'lab_' || CASE WHEN lo.status = 'done' THEN COALESCE(lo.result, '') ELSE lo.status END, lo.created_at, lo.evaluated_at, '/lab/' || lo.id,
		       lo.created_by, lo.infrastructure_id, '', NULL, '', false, ARRAY['lab_order']::text[]
		FROM lab_orders lo WHERE lo.infrastructure_id IN (SELECT id FROM scope) AND ` + labHistoryCond(allowed) + `
		  AND (NOT $` + strconv.Itoa(p+2) + `::bool OR lo.infrastructure_id::text = ANY($` + strconv.Itoa(p+3) + `::text[]))
		UNION ALL
		SELECT 'comment', c.id::text, '', c.text, '', c.created_at, NULL,
		       COALESCE(CASE c.ref_type
		         WHEN 'fault' THEN '/faults/' || c.ref_id
		         WHEN 'ticket' THEN '/tickets/' || c.ref_id
		         WHEN 'task' THEN '/tasks/' || c.ref_id
		         WHEN 'maintenance_task' THEN '/maintenance/tasks/' || c.ref_id
		         WHEN 'project' THEN '/projects/' || c.ref_id
		         END, ''),
		       c.created_by, c.infrastructure_id,
		       COALESCE('Störung: ' || ` + vorgnr.SQLTitle(vorgnr.Stoerung, "cf", "cf.title") + `, 'Ticket: ' || ` + vorgnr.SQLTitle(vorgnr.Ticket, "ct", "ct.title") + `, 'Aufgabe: ' || ` + vorgnr.SQLTitle(vorgnr.Aufgabe, "cta", "cta.title") + `,
		                'Wartung: ' || ` + vorgnr.SQLTitle(vorgnr.Wartung, "cm", "cm.title") + `, 'Projekt: ' || ` + vorgnr.SQLTitle(vorgnr.Projekt, "cp", "cp.name") + `, ''),
		       NULL, '', c.pinned, ` + infraCommentKindsSQL + `, ''
		FROM infrastructure_comments c` + infraCommentRefJoins + `
		WHERE c.infrastructure_id IN (SELECT id FROM scope) AND ` + infraCommentVisibleSQL(vs, allowed, hidden, p) + `
	),
	filtered AS (
		SELECT e.module, e.id, e.title, e.body, e.status, e.occurred_at, e.closed_at, e.url,
		       COALESCE(NULLIF(TRIM(COALESCE(u.first_name, '') || ' ' || COALESCE(u.last_name, '')), ''), 'System') AS author,
		       COALESCE(e.author_id::text, '') AS author_id,
		       e.infra_id::text AS infra_id, COALESCE(i.name, '') AS infra_name,
		       e.parent_title, e.qty, e.unit, e.pinned, e.kinds, e.nr
		FROM entries e
		LEFT JOIN users u ON u.id = e.author_id
		LEFT JOIN infrastructure i ON i.id = e.infra_id
		WHERE ($3::text = '' OR (e.nr || ' ' || e.title || ' ' || e.body || ' ' || e.parent_title || ' ' ||
		        COALESCE(u.first_name, '') || ' ' || COALESCE(u.last_name, '') || ' ' || COALESCE(i.name, '')) ILIKE $3::text)
		  AND ($4::date IS NULL OR e.occurred_at >= $4::date)
		  AND ($5::date IS NULL OR e.occurred_at < $5::date + 1)
		  AND ($6::text = ''
		       OR e.module NOT IN ('fault', 'ticket', 'task', 'maintenance', 'project', 'setup', 'lab')
		       OR (($6::text = 'closed') = (e.status IN ('resolved', 'closed', 'done', 'skipped', 'completed', 'fault', 'lab_ok', 'lab_nok', 'lab_rejected'))))
		  AND e.kinds <@ ` + infraKindsLiteral(allowed) + `
	)`
}

// infraHistoryModuleKind: die Art der vorgangsbezogenen Module (wie in infraRecordViewPerm).
var infraHistoryModuleKind = map[string]string{"fault": "fault", "ticket": "ticket", "task": "task", "maintenance": "maintenance_task", setupRef: "setup", "lab": labOrderRef}

// infraHiddenProjectsLiteral: die nicht sichtbaren Projekte als SQL-Liste (nie NULL, leer =
// ARRAY[]). Die IDs stammen aus der Datenbank und werden trotzdem als UUID geprüft; eine ungültige
// wird übersprungen.
func infraHiddenProjectsLiteral(hidden []string) string {
	q := make([]string, 0, len(hidden))
	for _, id := range hidden {
		if bareUUIDRe.MatchString(id) {
			q = append(q, `'`+id+`'`)
		}
	}
	return `ARRAY[` + strings.Join(q, ",") + `]::text[]`
}

// infraCommentVisibleSQL: Ein Anlagen-Kommentar c steht für die Person in der Historie – die eine
// Bedingung für Liste, angeheftete Kommentare und das Ändern (infraCommentModerate), damit Anzeige
// und Änderbarkeit nicht auseinanderlaufen. Art des Bezugs mit Ansichtsrecht (ohne Bezug frei),
// Projekt nicht verborgen, Abteilungsgrenze der Rolle über den Anlagenbaum (infraCommentScopeSQL;
// ein gelöschter Vorgang verbirgt nichts). Jeder Teil ist NULL-fest: ein freier Kommentar
// (ref_type und ref_id NULL) ist nie wegen NULL verborgen, eine unbestimmte Abteilungsgrenze
// (Vorgang ohne Anlage) gilt als „nicht sichtbar“. Braucht infraCommentRefJoins und die CTE free
// (infraHistoryTreeCTE(p+1)); $p Benutzer, $p+1 Abteilungen, $p+2 eingeschränkt.
func infraCommentVisibleSQL(vs *deptScope, allowed, hidden []string, p int) string {
	// auch ein freier Kommentar (ohne Bezug) an einer Unteranlage im Bau bleibt Nicht-Mitgliedern
	// verborgen: die Anlage des Kommentars muss zu den nicht gesperrten gehören ($p+2 eingeschränkt,
	// $p+3 nicht gesperrt – wie in recScopeAt)
	return `(` + infraCommentKindsSQL + ` <@ ` + infraKindsLiteral(allowed) + `
		  AND NOT (COALESCE(c.ref_type, '') = 'project' AND COALESCE(c.ref_id::text, '') = ANY(` + infraHiddenProjectsLiteral(hidden) + `))
		  AND (NOT $` + strconv.Itoa(p+2) + `::bool OR c.infrastructure_id::text = ANY($` + strconv.Itoa(p+3) + `::text[]))
		  AND COALESCE(` + infraCommentScopeSQL(vs, p) + `, false))`
}

// infraHistoryProjNameScope: Abteilungsgrenze der Rolle für das Projekt einer Aufgabe – dieselbe
// Regel wie recordInScope (Abteilung der Projekt-Anlage oder beteiligt), unabhängig davon, ob die
// Projekt-Anlage im Baum der aufgerufenen Anlage liegt ($p Benutzer, $p+1 Abteilungen,
// $p+2 eingeschränkt).
func infraHistoryProjNameScope(p int) string {
	return fmt.Sprintf(`(NOT $%[1]d::bool OR p.infrastructure_id::text = ANY($%[2]d::text[]) OR (%[3]s AND (p.infrastructure_id IS NULL OR p.infrastructure_id::text = ANY($%[4]d::text[]))))`,
		p+2, p+1, histPeople("project", "p", p), p+3)
}

// infraCommentKindsSQL: die Art des Vorgangs, auf den ein Anlagen-Kommentar zeigt, aus der Quelle
// (ref_type), nie aus der Anzeige-Adresse. Ein freier Kommentar ohne Bezug hat keine Art; ein
// Bezug mit leerer Art gilt als „?“ und ist damit unbekannt (verborgen).
const infraCommentKindsSQL = `CASE
			         WHEN COALESCE(c.ref_type, '') = '' AND c.ref_id IS NULL THEN ARRAY[]::text[]
			         WHEN COALESCE(c.ref_type, '') = '' THEN ARRAY['?']::text[]
			         ELSE ARRAY[c.ref_type]::text[] END`

// infraHistorySQL: die Historien-Abfrage ohne die Projekte, die hidden (Projekt-IDs) nennt – als
// Eintrag, als Bezug eines Kommentars und als Projektname einer Aufgabe –, und ohne alles, dessen
// Quelle zu einer Art gehört, die nicht in allowed steht (Spalte kinds jeder Teilabfrage). So
// zählen Zähler, Seitengrenze und Gruppen nur Sichtbares.
func infraHistorySQL(vs *deptScope, hidden, allowed []string) string {
	return infraHistoryBaseSQLAt(vs, infraHistoryScopeP, hidden, allowed)
}

// infraKindsLiteral: die erlaubten Arten als SQL-Liste; die Werte stammen nur aus festen Namen.
func infraKindsLiteral(kinds []string) string {
	q := make([]string, 0, len(kinds))
	for _, k := range kinds {
		if _, ok := infraRecordViewPerm[k]; ok || k == "project" || k == "clean" || k == labOrderRef {
			q = append(q, `'`+k+`'`)
		}
	}
	return `ARRAY[` + strings.Join(q, ",") + `]::text[]`
}

// infraHistoryAllowedKinds: die Arten, die die Person in der Historie sehen darf – dieselbe Regel
// wie im Reiter „Vorgänge“ der Anlage (infraRecordKindsVisible). Projekte regelt hiddenProjectIDs;
// „clean“ (Ordnung & Sauberkeit) teilt sich das Recht mit der Rüstzeit. Alles andere ist verborgen.
func (h *Handler) infraHistoryAllowedKinds(r *http.Request, infraID string) []string {
	visible := h.infraRecordKindsVisible(r, infraID)
	out := []string{"project"}
	for k := range infraRecordViewPerm {
		if visible[k] {
			out = append(out, k)
		}
	}
	if visible["setup"] {
		out = append(out, "clean")
	}
	out = append(out, h.labHistoryKinds(r)...)
	sort.Strings(out)
	return out
}

// infraHistoryPartsHide: die Ersatzteil-Auswertung lässt Teile weg, die über Vorgänge einer nicht
// erlaubten Art gebucht wurden (Spalte kinds der Lagerbewegung, aus den Vorgangsspalten).
func infraHistoryPartsHide(allowed []string) string {
	return ` AND mv.kinds <@ ` + infraKindsLiteral(allowed)
}

// hiddenProjectIDs: alle Projekte, die die Person nicht sehen darf (bei Recht
// überall: keine). Bei einem Fehler wird mit dem Fehler abgebrochen, damit die
// Historie nie ungefiltert erscheint.
func (h *Handler) hiddenProjectIDs(r *http.Request) ([]string, error) {
	all, _, hidden, err := h.viewIDs(r, "project")
	if all || err != nil {
		return nil, err
	}
	return hidden, nil
}

// InfraHistoryEntry ist ein Eintrag der Anlagen-Zeitleiste.
type InfraHistoryEntry struct {
	Module      string
	ModuleLabel string
	Icon        string
	Dot         string
	ID          string
	Title       string
	Nr          string // Vorgangsnummer („ST-0012“), bei Maßnahmen die des Vorgangs; getrennt vom Titel, damit Gleiches gleich bleibt
	Body        string
	StatusLabel string
	StatusClass string
	OccurredAt  time.Time
	DateLabel   string
	ClosedLabel string
	DetailURL   string
	Author      string
	AuthorID    string
	InfraID     string
	InfraName   string
	FromChild   bool
	ParentTitle string
	QtyLabel    string
	Pinned      bool
	CanEdit     bool
	Guest       bool
}

// InfraPartUsage ist eine Zeile der Ersatzteil-Auswertung einer Anlage.
type InfraPartUsage struct {
	PartID     string
	PartNumber string
	Name       string
	Unit       string
	QtyLabel   string
	Records    int
	LastUsed   string
	CostLabel  string
}

type infraHistoryModuleCount struct {
	infraHistoryModule
	Count  int
	Active bool
}

// InfraHistoryGroup ist eine Gruppe gleicher Einträge („Häufigste zuerst“,
// „Gleiches zusammen“). Mit einem Eintrag wird sie als gewöhnliche Zeile gezeigt.
type InfraHistoryGroup struct {
	Label   string
	Count   int
	Last    string
	Entries []InfraHistoryEntry
}

// InfraHistoryResult ist das Datenmodell des Historien-Fragments.
type InfraHistoryResult struct {
	InfraID    string
	Filter     infraHistoryFilter
	Modules    []infraHistoryModuleCount
	Pinned     []InfraHistoryEntry
	Entries    []InfraHistoryEntry
	Groups     []InfraHistoryGroup // nur in den gruppierenden Sortierarten
	Total      int
	Truncated  bool // Seite zeigt nicht alle (neueste bzw. älteste Zeilen)
	Capped     bool // beim Gruppieren zählten nur die neuesten Cap Einträge
	Cap        int
	Parts      []InfraPartUsage
	PartsCost  string
	ExportURL  string
	IsFiltered bool
	Bar        SortBar
	Lang       string
}

// Language: Sprache für die Vorlagenfunktion t beim Ausgeben.
func (r *InfraHistoryResult) Language() string { return r.Lang }

// infraHistoryItems: die Sortiereinträge zu den Zeilen (gleiche Reihenfolge).
func infraHistoryItems(entries []InfraHistoryEntry) []listsort.Item {
	items := make([]listsort.Item, len(entries))
	for i, e := range entries {
		person := ""
		if e.AuthorID != "" { // ohne Benutzer („System“) steht der Eintrag bei „Nach Person“ am Ende
			person = e.Author
		}
		items[i] = listsort.Item{At: e.OccurredAt, Key: infraHistoryKey(e), Label: infraHistoryLabel(e), Person: person, Kind: e.ModuleLabel}
	}
	return items
}

// infraHistoryOrdered: die Zeilen in der Reihenfolge der Sortierart (ohne Gruppen).
func infraHistoryOrdered(entries []InfraHistoryEntry, mode listsort.Mode) []InfraHistoryEntry {
	out := make([]InfraHistoryEntry, 0, len(entries))
	for _, i := range listsort.Order(infraHistoryItems(entries), mode) {
		out = append(out, entries[i])
	}
	return out
}

// infraHistoryGroups: gleiche Einträge zu Gruppen zusammengefasst.
func infraHistoryGroups(entries []InfraHistoryEntry, mode listsort.Mode) []InfraHistoryGroup {
	var out []InfraHistoryGroup
	for _, g := range listsort.Groups(infraHistoryItems(entries), mode) {
		grp := InfraHistoryGroup{Label: g.Label, Count: g.Count, Last: g.Last.Local().Format("02.01.2006")}
		for _, i := range g.Idx {
			grp.Entries = append(grp.Entries, entries[i])
		}
		// „Maßnahme · “ nur, wenn die ganze Gruppe aus Maßnahmen besteht (Maßnahme und Kommentar
		// gleichen Textes landen in einer Gruppe).
		if allInfraActions(grp.Entries) && grp.Label != grp.Entries[0].ModuleLabel {
			grp.Label = "Maßnahme · " + grp.Label
		}
		out = append(out, grp)
	}
	return out
}

// allInfraActions: wahr, wenn jeder Eintrag eine Maßnahme ist.
func allInfraActions(es []InfraHistoryEntry) bool {
	for _, e := range es {
		if e.Module != "action" {
			return false
		}
	}
	return len(es) > 0
}

// infraHistoryKey: „gleich“ heißt gleicher Wortschlüssel. Bei Maßnahmen,
// Kommentaren und Lagerbewegungen zählt der Text mit, sonst nur der Titel.
func infraHistoryKey(e InfraHistoryEntry) string {
	switch e.Module {
	case "action", "comment":
		// Der eigene Text ist der Text; der Titel ist der des Vorgangs, an dem er hängt.
		// So zeigt „Häufigste zuerst“, was an dieser Anlage über Vorgänge hinweg wiederkehrt.
		if k := listsort.Key(e.Body); k != "" {
			return k
		}
		return listsort.Key(e.Title)
	case "part":
		return listsort.Key(e.Title + " " + e.Body)
	}
	return listsort.Key(e.Title)
}

// infraHistoryLabel: Gruppentitel, wahr für jeden Eintrag der Gruppe (der
// Schlüssel enthält den Titel bzw. Text, nicht aber die Art des Bezugs).
func infraHistoryLabel(e InfraHistoryEntry) string {
	var l string
	switch e.Module {
	case "comment", "action":
		l = groupTitle(e.Body)
	default:
		l = groupTitle(e.Title)
	}
	if strings.TrimSpace(l) == "" {
		return e.ModuleLabel
	}
	return l
}

func (f infraHistoryFilter) args(infraID string) []interface{} {
	search := ""
	if f.Query != "" {
		search = likePattern(f.Query)
	}
	var from, to interface{}
	if f.From != nil {
		from = *f.From
	}
	if f.To != nil {
		to = *f.To
	}
	return []interface{}{infraID, f.IncludeChildren, search, from, to, f.State}
}

func (h *Handler) canModerateInfraComment(r *http.Request, authorID string) bool {
	u := getUser(r)
	if u.ID != "" && u.ID == authorID {
		return true
	}
	return h.rbac != nil && h.rbac.HasPermissionForUser(u.ID, string(u.Role), "system.manage_users")
}

func formatQty(v float64) string {
	s := strconv.FormatFloat(v, 'f', 3, 64)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return strings.Replace(s, ".", ",", 1)
}

func formatEuro(v float64) string {
	return strings.Replace(strconv.FormatFloat(v, 'f', 2, 64), ".", ",", 1) + " €"
}

// loadInfraHistory fuehrt die Historien-Abfrage aus (limit <= 0: ohne
// Modul-Zaehler und Ersatzteil-Auswertung, fuer den Export).
func (h *Handler) loadInfraHistory(ctx context.Context, r *http.Request, infraID string, f infraHistoryFilter, limit int) (*InfraHistoryResult, error) {
	return h.loadInfraHistoryFor(ctx, r, infraID, f, limit, h.infraHistorySightOf(r, infraID))
}

// loadInfraHistoryFor: wie loadInfraHistory mit schon gebildeter Sicht. Ansichtsrecht der Arten,
// nicht sichtbare Projekte und die Abteilungsgrenze der Rolle wirken alle in der Abfrage – Zähler,
// Seitengrenze, Gruppen, CSV und Ersatzteile zählen nur Sichtbares. Ist die Sicht nicht lesbar,
// wird mit dem Fehler abgebrochen (nie ungefiltert).
func (h *Handler) loadInfraHistoryFor(ctx context.Context, r *http.Request, infraID string, f infraHistoryFilter, limit int, sight infraHistorySight) (*InfraHistoryResult, error) {
	if sight.err != nil {
		componentLog("rechte").Error().Err(sight.err).Msg("anlagen-historie: sicht laden")
		return nil, sight.err
	}
	res := &InfraHistoryResult{InfraID: infraID, Filter: f}
	args := append(f.args(infraID), sight.scopeArgs()...)
	allowed := sight.allowed
	baseSQL := infraHistorySQL(sight.scope, sight.hidden, allowed)

	// Modul-Zaehler (ohne Modulfilter, damit die Chips zeigen, was es gibt); ein Lesefehler bricht ab
	counts := map[string]int{}
	rows, err := h.db.Query(ctx, baseSQL+` SELECT module, COUNT(*) FROM filtered GROUP BY module`, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var m string
		var n int
		if err := rows.Scan(&m, &n); err != nil {
			rows.Close()
			return nil, err
		}
		counts[m] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Art ohne Ansichtsrecht: kein Filter-Chip (dieselbe Regel wie die Haken der Anlagenseite)
	for _, m := range infraHistoryModulesFor(allowed, h.infraHistoryProjectsShown(r, infraID, sight)) {
		res.Modules = append(res.Modules, infraHistoryModuleCount{m, counts[m.Key], f.HasModule(m.Key)})
		if f.HasModule(m.Key) {
			res.Total += counts[m.Key]
		}
	}

	// Sortierart: der Export bleibt immer nach Datum (neueste zuerst).
	mode := f.Sort
	if mode == "" || limit <= 0 {
		mode = listsort.Newest
	}
	fetch := limit
	if fetch <= 0 {
		fetch = infraHistoryExportLimit
	} else if mode.Grouped() {
		fetch = infraHistoryGroupLimit
	}
	// „Älteste zuerst“ sortiert in der Datenbank, damit wirklich die ältesten
	// erscheinen; ORDER BY kommt nur aus diesen festen Bausteinen.
	orderBy := "occurred_at DESC, id DESC"
	if mode == listsort.Oldest {
		orderBy = "occurred_at ASC, id ASC"
	}
	listArgs := append(args, f.Modules)
	lrows, err := h.db.Query(ctx, baseSQL+fmt.Sprintf(`
		SELECT module, id, title, body, status, occurred_at, closed_at, url, author, author_id,
		       infra_id, infra_name, parent_title, qty::float8, unit, pinned, nr
		FROM filtered WHERE module = ANY($%d::text[])
		ORDER BY %s LIMIT %d`, len(listArgs), orderBy, fetch), listArgs...)
	if err != nil {
		return nil, err
	}
	defer lrows.Close()
	for lrows.Next() {
		var e InfraHistoryEntry
		var status, authorID, unit string
		var closedAt *time.Time
		var qty *float64
		if err := lrows.Scan(&e.Module, &e.ID, &e.Title, &e.Body, &status, &e.OccurredAt, &closedAt,
			&e.DetailURL, &e.Author, &authorID, &e.InfraID, &e.InfraName, &e.ParentTitle, &qty, &unit, &e.Pinned, &e.Nr); err != nil {
			return nil, err
		}
		e.AuthorID = authorID
		if mod, ok := infraHistoryModuleByKey(e.Module); ok {
			e.ModuleLabel, e.Icon, e.Dot = mod.Label, mod.Icon(), mod.Dot
		}
		e.Body = strings.TrimSpace(e.Body)
		if status != "" {
			e.StatusLabel, e.StatusClass = statusLabel(status), statusClass(status)
			if e.Module == setupRef {
				e.StatusLabel = setupStatusText(status)
			} else if e.Module == "lab" {
				e.StatusLabel, e.StatusClass = labHistoryStatus(status)
			}
		}
		e.DateLabel = e.OccurredAt.Local().Format("02.01.2006 15:04")
		if closedAt != nil {
			e.ClosedLabel = closedAt.Local().Format("02.01.2006")
		}
		e.FromChild = e.InfraID != infraID
		if qty != nil {
			e.QtyLabel = formatQty(*qty) + " " + unit
		}
		if e.Module == "comment" {
			e.CanEdit = h.canModerateInfraComment(r, authorID)
		}
		res.Entries = append(res.Entries, e)
	}
	if err := lrows.Err(); err != nil {
		return nil, err
	}
	lrows.Close()
	// Meldungen von Gästen über den Leitstand-Link: Autor "Gast" mit Kennzeichen.
	if guests := h.infraGuestActions(ctx, res.Entries); len(guests) > 0 { // Herkunft nur aus der Spalte origin
		for i := range res.Entries {
			if guests[res.Entries[i].ID] {
				res.Entries[i].Guest = true
				res.Entries[i].Author = "Gast"
			}
		}
	}
	if limit <= 0 {
		return res, nil
	}
	// Gezählt und gruppiert wird, was die Abfrage (samt Abteilungsgrenze) liefert.
	if more := res.Total > len(res.Entries); mode.Grouped() {
		res.Capped, res.Cap = more, infraHistoryGroupLimit
		res.Groups = infraHistoryGroups(res.Entries, mode)
	} else {
		res.Truncated = more
		if mode == listsort.Person || mode == listsort.Kind {
			res.Entries = infraHistoryOrdered(res.Entries, mode)
		}
	}

	// Angeheftete Kommentare - unabhaengig von Filtern immer sichtbar, mit derselben Bedingung wie
	// die Liste und das Ändern (infraCommentVisibleSQL; $2–$4 Abteilungsgrenze)
	pinArgs := append([]any{infraID}, sight.scopeArgs()...)
	prow, err := h.db.Query(ctx, `
		WITH RECURSIVE`+infraHistoryTreeCTE(3)+`
		SELECT c.id::text, c.text, c.created_at, COALESCE(c.created_by::text, ''),
		       COALESCE(NULLIF(TRIM(COALESCE(u.first_name, '') || ' ' || COALESCE(u.last_name, '')), ''), 'System')
		FROM infrastructure_comments c LEFT JOIN users u ON u.id = c.created_by`+infraCommentRefJoins+`
		WHERE c.infrastructure_id = $1 AND c.pinned AND `+infraCommentVisibleSQL(sight.scope, allowed, sight.hidden, 2)+`
		ORDER BY c.created_at DESC`, pinArgs...)
	if err != nil {
		return nil, err
	}
	// Ein Lesefehler bricht ab: nie eine halbe Liste der angehefteten Kommentare
	for prow.Next() {
		var e InfraHistoryEntry
		var authorID string
		if err := prow.Scan(&e.ID, &e.Body, &e.OccurredAt, &authorID, &e.Author); err != nil {
			prow.Close()
			return nil, err
		}
		e.Module, e.Pinned = "comment", true
		e.DateLabel = e.OccurredAt.Local().Format("02.01.2006 15:04")
		e.CanEdit = h.canModerateInfraComment(r, authorID)
		res.Pinned = append(res.Pinned, e)
	}
	prow.Close()
	if err := prow.Err(); err != nil {
		return nil, err
	}

	// Ersatzteil-Auswertung (gleicher Scope, Zeitraum, Suchtext und Abteilungsgrenze $6–$8)
	search, from, to := args[2], args[3], args[4]
	partArgs := append([]any{infraID, f.IncludeChildren, search, from, to}, sight.scopeArgs()...)
	prows, err := h.db.Query(ctx, `
		WITH RECURSIVE`+infraScopeCTE+`,`+infraHistoryTreeCTE(7)+`,`+infraStockMovesSQL(sight.scope, 6)+`
		SELECT sp.id::text, sp.part_number, sp.name, sp.unit,
		       SUM(mv.net_qty)::float8, COUNT(DISTINCT mv.record_id), MAX(mv.created_at),
		       (SUM(mv.net_qty) * sp.price)::float8
		FROM moves mv JOIN spare_parts sp ON sp.id = mv.part_id
		WHERE ($3::text = '' OR (sp.part_number || ' ' || sp.name || ' ' || COALESCE(sp.manufacturer, '') || ' ' ||
		        COALESCE(sp.manufacturer_part, '') || ' ' || mv.parent_title) ILIKE $3::text)
		  AND ($4::date IS NULL OR mv.created_at >= $4::date)
		  AND ($5::date IS NULL OR mv.created_at < $5::date + 1)`+infraHistoryPartsHide(allowed)+`
		GROUP BY sp.id, sp.part_number, sp.name, sp.unit, sp.price
		HAVING SUM(mv.net_qty) <> 0
		ORDER BY MAX(mv.created_at) DESC`, partArgs...)
	if err != nil {
		return nil, err
	}
	// Ein Lesefehler bricht ab: nie eine halbe Auswertung mit falscher Summe
	var total float64
	for prows.Next() {
		var p InfraPartUsage
		var qty, cost float64
		var last time.Time
		if err := prows.Scan(&p.PartID, &p.PartNumber, &p.Name, &p.Unit, &qty, &p.Records, &last, &cost); err != nil {
			prows.Close()
			return nil, err
		}
		p.QtyLabel = formatQty(qty)
		p.LastUsed = last.Local().Format("02.01.2006")
		p.CostLabel = formatEuro(cost)
		total += cost
		res.Parts = append(res.Parts, p)
	}
	prows.Close()
	if err := prows.Err(); err != nil {
		return nil, err
	}
	res.PartsCost = formatEuro(total)
	return res, nil
}

// InfraHistoryWeb liefert das Historien-Fragment (htmx) der Stammkarte.
func (h *Handler) InfraHistoryWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canViewInfra(r) {
		infraForbidden(w)
		return
	}
	id := chi.URLParam(r, "id")
	f := parseInfraHistoryFilter(r)
	f.Sort = h.sortMode(r, "timeline")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if h.db == nil {
		fmt.Fprint(w, `<div style="color:var(--red);font-size:12px">Keine Datenbank</div>`)
		return
	}
	res, err := h.loadInfraHistory(r.Context(), r, id, f, infraHistoryPageLimit)
	if err != nil {
		componentLog("anlagen").Error().Err(err).Str("anlage", id).Msg("anlagen-historie laden")
		fmt.Fprintf(w, `<div style="color:var(--red);font-size:12px">%s</div>`, esc(h.errText(r, err)))
		return
	}
	// Export und Sortier-Leiste behalten alle Filter; die Sortierart setzt die Leiste selbst.
	q := r.URL.Query()
	q.Del("ls_timeline")
	exportQuery := r.URL.Query()
	exportQuery.Del("ls_timeline")
	exportQuery.Set("filtered", "1")
	res.ExportURL = fmt.Sprintf("/infrastructure/%s/history.csv?%s", id, exportQuery.Encode())
	res.IsFiltered = f.Query != "" || f.From != nil || f.To != nil || f.State != ""
	for _, m := range res.Modules { // gefiltert: ein sichtbares Modul ist abgewählt
		if !m.Active {
			res.IsFiltered = true
		}
	}
	res.Lang = h.requestLang(r)
	res.Bar = h.sortBar(r, "timeline", f.Sort, r.URL.Path+"?"+q.Encode(), "#ih-res")
	h.renderFragment(w, "infra-history-results", res)
}

// InfraHistoryCSV exportiert die gefilterte Anlagen-Historie als CSV
// (Semikolon-getrennt, UTF-8 mit BOM fuer Excel).
func (h *Handler) InfraHistoryCSV(w http.ResponseWriter, r *http.Request) {
	if !h.canViewInfra(r) {
		infraForbidden(w)
		return
	}
	id := chi.URLParam(r, "id")
	if h.db == nil {
		http.Error(w, "Keine Datenbank", http.StatusServiceUnavailable)
		return
	}
	res, err := h.loadInfraHistory(r.Context(), r, id, parseInfraHistoryFilter(r), 0)
	if err != nil {
		componentLog("anlagen").Error().Err(err).Str("anlage", id).Msg("anlagen-historie: csv")
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	name := "anlage"
	if node, err := h.infra.GetByID(r.Context(), id); err == nil && node != nil {
		name = node.Name
	}
	filename := fmt.Sprintf("historie_%s_%s.csv", sanitizeFilename(name), time.Now().Format("20060102"))
	// Eine Regel für alle Listen-Exporte: Zellen, die in Excel eine Formel einleiten würden (= + - @),
	// bekommen ein ' davor (writeListCSV). Autor „Gast“ und die Herkunft kommen aus loadInfraHistory.
	rows := make([][]string, 0, len(res.Entries))
	for _, e := range res.Entries {
		origin := ""
		if e.Guest { // Maßnahme eines Gastes über den Link des Leitstands (Entwurf Lesebereich, Abschnitt 5)
			origin = "über Link, ohne Anmeldung"
		}
		rows = append(rows, []string{e.DateLabel, e.ModuleLabel, e.InfraName, e.Nr, e.Title, e.ParentTitle, e.StatusLabel,
			e.ClosedLabel, e.QtyLabel, e.Body, e.Author, origin})
	}
	writeListCSV(w, filename, []string{"Datum", "Modul", "Anlage", "Nummer", "Titel", "Bezug", "Status", "Abgeschlossen", "Menge", "Text", "Benutzer", "Herkunft"}, rows)
}

func sanitizeFilename(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "anlage"
	}
	return b.String()
}

// ── Sicht der Anlagen-Historie für Filter, Zähler und Bezug eines Kommentars (0.82.114) ──

// infraHistoryDerivedKinds: die Arten, aus denen Maßnahmen und Teile stammen – diese Module
// erscheinen, wenn mindestens eine davon erlaubt ist. Kommentare ohne Bezug gehören zu keiner Art
// und bleiben immer.
var infraHistoryDerivedKinds = []string{"fault", "ticket", "task", "maintenance_task"}

// infraHistoryModulesFor: die Module der Historie, die die Person sehen darf – eine Regel für die
// Filter-Haken der Anlagenseite und die Zähler im Fragment. allowed: infraHistoryAllowedKinds;
// projects: infraHistoryProjectsShown. Ein unbekanntes Modul erscheint nicht.
func infraHistoryModulesFor(allowed []string, projects bool) []infraHistoryModule {
	out := make([]infraHistoryModule, 0, len(infraHistoryModules))
	for _, m := range infraHistoryModules {
		ok := false
		switch m.Key {
		case "project":
			ok = projects
		case "comment":
			ok = true
		case "action", "part":
			for _, k := range infraHistoryDerivedKinds {
				ok = ok || containsStr(allowed, k)
			}
		default:
			if k, known := infraHistoryModuleKind[m.Key]; known {
				ok = containsStr(allowed, k)
			}
		}
		if ok {
			out = append(out, m)
		}
	}
	return out
}

// infraHistoryProjectsShown: Haken und Zähler „Projekte“ nur mit projects.view (überall oder in
// einer Abteilung – wie die Arten über hasPerm) oder wenn an der Anlage samt Unteranlagen ein
// Projekt liegt, das die Person sieht (beteiligt: nicht in hidden, hiddenProjectIDs) und das die
// Abteilungsgrenze der Rolle durchlässt (Sichtregel wie recordInScope). Bei einem Fehler: nein.
func (h *Handler) infraHistoryProjectsShown(r *http.Request, infraID string, sight infraHistorySight) bool {
	if sight.err != nil {
		return false
	}
	if sight.projectsAll {
		return true
	}
	if h.db == nil {
		return false
	}
	q := `WITH RECURSIVE` + infraScopeCTE + `
		SELECT EXISTS (SELECT 1 FROM projects p WHERE p.infrastructure_id IN (SELECT id FROM scope)
		   AND NOT (p.id::text = ANY($3::text[]))`
	args := []any{infraID, true, nonNilStrings(sight.hidden)}
	if sight.scope.limitsSight() {
		q += ` AND ` + histInlineCond(sight.scope, "project", "p", 4)
		args = append(args, sight.scope.UserID, nonNilStrings(sight.vis), nonNilStrings(sight.unlocked))
	}
	var ok bool
	if err := h.db.QueryRow(r.Context(), q+`)`, args...).Scan(&ok); err != nil {
		componentLog("rechte").Error().Err(err).Str("anlage", infraID).Msg("anlagen-historie: sichtbare projekte")
		return false
	}
	return ok
}

// infraHistoryPageModules: Filter-Haken der Anlagen-Historie auf der Anlagenseite – dieselbe
// Regel wie die Zähler im Fragment (loadInfraHistory). Ist die Sicht nicht lesbar: nur die Haken,
// die zu keiner Art gehören (freie Kommentare).
func (h *Handler) infraHistoryPageModules(r *http.Request, infraID string, sight infraHistorySight) []infraHistoryModule {
	if sight.err != nil {
		return infraHistoryModulesFor(nil, false)
	}
	return infraHistoryModulesFor(sight.allowed, h.infraHistoryProjectsShown(r, infraID, sight))
}

// infraHistorySight: welche Vorgänge die Person in der Anlagen-Historie sieht – einmal je Aufruf
// gebildet und an Historie, Filter-Haken und Bezugsauswahl gereicht: Arten mit Ansichtsrecht
// (infraHistoryAllowedKinds), nicht sichtbare Projekte (hiddenProjectIDs) und die
// Abteilungsgrenze der Rolle (deptScopeForErr). err: nicht lesbar – dann nichts zeigen bzw.
// ablehnen, nie „keine Einschränkung“.
type infraHistorySight struct {
	allowed     []string
	hidden      []string   // nicht sichtbare Projekte, nie nil
	projectsAll bool       // projects.view (überall oder in einer Abteilung, wie die Arten)
	scope       *deptScope // nil = Rolle nicht eingeschränkt
	vis         []string   // Anlagen, die die Person sieht (nur mit scope)
	unlocked    []string   // Anlagen, die nicht für sie gesperrt sind (nur mit scope)
	err         error
}

// infraHistorySightOf: die Sicht der angemeldeten Person (die Routen verlangen eine Anmeldung;
// ohne Person gelten Rechte und Abteilung wie bisher in loadInfraHistory).
func (h *Handler) infraHistorySightOf(r *http.Request, infraID string) infraHistorySight {
	uid, role := "", ""
	if u := getUser(r); u != nil {
		uid, role = u.ID, string(u.Role)
	}
	hidden, err := h.hiddenProjectIDs(r)
	if err != nil {
		return infraHistorySight{err: err}
	}
	scope, err := h.deptScopeForErr(r.Context(), uid, role)
	if err != nil {
		return infraHistorySight{err: err}
	}
	sight := infraHistorySight{allowed: h.infraHistoryAllowedKinds(r, infraID), hidden: nonNilStrings(hidden),
		projectsAll: h.mayViewAny(r, "project"), scope: scope}
	if scope.limitsSight() { // Anlagenmengen nur, wenn die Sicht Anlagen ausblendet
		if sight.vis, sight.unlocked, err = h.infraSightSets(r.Context(), scope); err != nil {
			return infraHistorySight{err: err}
		}
	}
	return sight
}

// scopeArgs: die Platzhalter der Sicht (recScopeAt): Benutzer, sichtbare Anlagen (nie nil), eingeschränkt
// ja/nein, nicht gesperrte Anlagen (nie nil). Ohne Einschränkung lässt „NOT $eingeschränkt“ alles durch.
func (s infraHistorySight) scopeArgs() []any {
	if !s.scope.limitsSight() {
		return []any{"00000000-0000-0000-0000-000000000000", []string{}, false, []string{}}
	}
	return []any{s.scope.UserID, nonNilStrings(s.vis), true, nonNilStrings(s.unlocked)}
}

// infraSightSets: die Anlagen, die die Person sieht (Abteilung, Mitglied, nicht gesperrt: sightInfraCond)
// und die nicht gesperrten (sightLockCond) – einmal je Aufruf, wie infraRecordsCTE.
func (h *Handler) infraSightSets(ctx context.Context, sc *deptScope) (vis, unlocked []string, err error) {
	one := func(cond string, args []any) ([]string, error) {
		if cond == "" {
			cond = "TRUE"
		}
		rows, err := h.db.Query(ctx, `SELECT x.infrastructure_id::text FROM (SELECT id AS infrastructure_id FROM infrastructure) x WHERE `+cond, args...)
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
	vc, va := sightInfraCond(sc, "x", 0)
	if vis, err = one(vc, va); err != nil {
		return nil, nil, err
	}
	lc, la := sightLockCond(sc, "x", 0)
	unlocked, err = one(lc, la)
	return vis, unlocked, err
}

// nonNilStrings: pgx schickt eine nil-Liste als NULL; „= ANY(NULL)“ wäre nie wahr.
func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// InfraCommentRefOption ist ein waehlbarer Bezug fuer einen Anlagen-Kommentar.
type InfraCommentRefOption struct {
	Value string // "<ref_type>:<id>"
	Label string
}

// infraCommentRefSources: je Art die Zeilen der Anlage ($1) für die Auswahl der Bezüge.
var infraCommentRefSources = []struct{ kind, sql string }{
	{"fault", `SELECT 'fault', r.id::text, ` + vorgnr.SQLTitle(vorgnr.Stoerung, "r", "r.title") + `, r.created_at FROM faults r WHERE r.infrastructure_id = $1::uuid`},
	{"ticket", `SELECT 'ticket', r.id::text, ` + vorgnr.SQLTitle(vorgnr.Ticket, "r", "r.title") + `, r.created_at FROM tickets r WHERE r.infrastructure_id = $1::uuid`},
	{"task", `SELECT 'task', r.id::text, ` + vorgnr.SQLTitle(vorgnr.Aufgabe, "r", "r.title") + `, r.created_at FROM tasks r WHERE r.infrastructure_id = $1::uuid`},
	{"maintenance_task", `SELECT 'maintenance_task', r.id::text, ` + vorgnr.SQLTitle(vorgnr.Wartung, "r", "r.title") + `, COALESCE(r.completed_at, r.due_date) FROM maintenance_tasks r WHERE r.infrastructure_id = $1::uuid`},
	{"project", `SELECT 'project', r.id::text, ` + vorgnr.SQLTitle(vorgnr.Projekt, "r", "r.name") + `, r.created_at FROM projects r WHERE r.infrastructure_id = $1::uuid`},
}

// infraCommentRefSQL: die jüngsten 100 Vorgänge der Anlage, die die Sicht zeigt – gefiltert in der
// Abfrage, damit verborgene Vorgänge die Grenze nicht aufbrauchen. Platzhalter und Werte entstehen
// zusammen ($1 Anlage, danach nur, was gebraucht wird: nicht sichtbare Projekte, Benutzer und
// Abteilungen der Rolle). ok=false: keine erlaubte Art – dann gibt es nichts abzufragen.
func infraCommentRefSQL(infraID string, sight infraHistorySight) (q string, args []any, ok bool) {
	args = []any{infraID}
	arg := func(v any) int { args = append(args, v); return len(args) }
	pUser := 0
	var parts []string
	for _, s := range infraCommentRefSources {
		if !containsStr(sight.allowed, s.kind) {
			continue
		}
		part := s.sql
		if s.kind == "project" {
			part += fmt.Sprintf(` AND NOT (r.id::text = ANY($%d::text[]))`, arg(nonNilStrings(sight.hidden)))
		}
		if v := sight.scope.viewCond(s.kind, "r"); !sight.scope.limitsSight() {
			if v != "" {
				part += ` AND ` + v
			}
		} else {
			if pUser == 0 {
				pUser = arg(sight.scope.UserID)
				arg(nonNilStrings(sight.vis))
				arg(nonNilStrings(sight.unlocked))
			}
			part += ` AND ` + histInlineCond(sight.scope, s.kind, "r", pUser)
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return "", nil, false
	}
	return `SELECT ref_type, id, title FROM (` + strings.Join(parts, "\n\t\tUNION ALL ") +
		`) x (ref_type, id, title, at) ORDER BY at DESC LIMIT 100`, args, true
}

// infraCommentRefOptions listet die juengsten Vorgaenge der Anlage als moegliche Bezuege eines
// Kommentars – nur die, die die Person auch in der Anlagen-Historie sieht (dieselbe Sicht wie
// Historie und Filter-Haken). Bei einem Fehler der Rechteprüfung keine Einträge.
func (h *Handler) infraCommentRefOptions(r *http.Request, infraID string, sight infraHistorySight) []InfraCommentRefOption {
	ctx := r.Context()
	if h.db == nil {
		return nil
	}
	if sight.err != nil {
		componentLog("rechte").Error().Err(sight.err).Msg("anlagen-kommentar: sicht für bezüge")
		return nil
	}
	q, args, ok := infraCommentRefSQL(infraID, sight)
	if !ok {
		return nil
	}
	rows, err := h.db.Query(ctx, q, args...)
	if err != nil {
		componentLog("anlagen").Error().Err(err).Str("anlage", infraID).Msg("anlagen-kommentar: bezüge laden")
		return nil
	}
	defer rows.Close()
	var list []InfraCommentRefOption
	for rows.Next() {
		var refType, id, title string
		if err := rows.Scan(&refType, &id, &title); err != nil {
			componentLog("anlagen").Error().Err(err).Str("anlage", infraID).Msg("anlagen-kommentar: bezüge lesen")
			return nil
		}
		list = append(list, InfraCommentRefOption{
			Value: refType + ":" + id,
			Label: infraCommentRefTypes[refType].Label + ": " + title,
		})
	}
	if err := rows.Err(); err != nil {
		componentLog("anlagen").Error().Err(err).Str("anlage", infraID).Msg("anlagen-kommentar: bezüge lesen")
		return nil
	}
	return list
}

// msgInfraRefRejected: die eine Antwort für jeden abgelehnten Bezug eines Anlagen-Kommentars – ohne
// Sicht, aus einer fremden Abteilung, unbekannt, an einer anderen Anlage oder bei einem Fehler. So
// verrät die Antwort nicht, ob es den Vorgang gibt oder wo er liegt.
const msgInfraRefRejected = "Diesen Vorgang kannst du hier nicht als Bezug wählen."

// parseInfraCommentRef prueft einen Bezug "<ref_type>:<id>" und stellt
// sicher, dass der Vorgang zur Anlage (oder einer Unteranlage) gehoert und
// die Person ihn sehen darf – Art mit Ansichtsrecht, Projekte mit Ansichtsrecht oder beteiligt,
// Abteilungsgrenze der Rolle –, alles in einer Abfrage (infraCommentRefCheckSQL). Die Kennung wird
// vorher als UUID gelesen und einheitlich geschrieben; jede Ablehnung danach hat denselben Text.
func (h *Handler) parseInfraCommentRef(r *http.Request, infraID, raw string) (refType, refID interface{}, err error) {
	ctx := r.Context()
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil, nil
	}
	parts := strings.SplitN(raw, ":", 2)
	def, ok := infraCommentRefTypes[parts[0]]
	if len(parts) != 2 || !ok {
		return nil, nil, fmt.Errorf("ungültiger Bezug")
	}
	id, perr := uuid.Parse(strings.TrimSpace(parts[1]))
	if perr != nil {
		return nil, nil, fmt.Errorf("ungültiger Bezug")
	}
	kind, rid := parts[0], id.String()
	reject := fmt.Errorf("%s", msgInfraRefRejected)
	sight := h.infraHistorySightOf(r, infraID)
	if sight.err != nil {
		componentLog("rechte").Error().Err(sight.err).Msg("anlagen-kommentar: sicht für den bezug")
		return nil, nil, reject
	}
	if !containsStr(sight.allowed, kind) {
		return nil, nil, reject
	}
	q, args := infraCommentRefCheckSQL(def.Table, kind, infraID, rid, sight)
	var exists bool
	if err := h.db.QueryRow(ctx, q, args...).Scan(&exists); err != nil {
		componentLog("anlagen").Error().Err(err).Str("anlage", infraID).Msg("anlagen-kommentar: bezug prüfen")
		return nil, nil, reject
	}
	if !exists {
		return nil, nil, reject
	}
	return kind, rid, nil
}

// infraCommentRefCheckSQL: eine Abfrage für alles, was einen Bezug zulässt – den Vorgang gibt es,
// er liegt an der Anlage oder einer Unteranlage, ein Projekt ist nicht verborgen (projects.view
// oder beteiligt, hiddenProjectIDs) und er liegt in der Abteilungsgrenze der Rolle (Sichtregel wie
// recordInScope). Ein unbekannter und ein nicht sichtbarer Vorgang nehmen so denselben Weg mit
// derselben Zahl an Abfragen ($1 Anlage, $2 Unteranlagen, $3 Vorgang, danach nur, was gebraucht wird).
func infraCommentRefCheckSQL(table, kind, infraID, rid string, sight infraHistorySight) (string, []any) {
	args := []any{infraID, true, rid}
	arg := func(v any) int { args = append(args, v); return len(args) }
	q := `WITH RECURSIVE` + infraScopeCTE + `
		SELECT EXISTS (SELECT 1 FROM ` + table + ` r WHERE r.id = $3::uuid AND r.infrastructure_id IN (SELECT id FROM scope)`
	if kind == "project" {
		q += fmt.Sprintf(` AND NOT (r.id::text = ANY($%d::text[]))`, arg(nonNilStrings(sight.hidden)))
	}
	if v := sight.scope.viewCond(kind, "r"); !sight.scope.limitsSight() {
		if v != "" {
			q += ` AND ` + v
		}
	} else {
		pu := arg(sight.scope.UserID)
		arg(nonNilStrings(sight.vis))
		arg(nonNilStrings(sight.unlocked))
		q += ` AND ` + histInlineCond(sight.scope, kind, "r", pu)
	}
	return q + `)`, args
}

func infraHistoryRefresh(w http.ResponseWriter) {
	w.Header().Set("HX-Trigger", "infra-history-refresh")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
}

func infraCommentError(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("HX-Retarget", "#infra-comment-result")
	w.Header().Set("HX-Reswap", "innerHTML")
	fmt.Fprintf(w, `<div style="color:var(--red);font-size:12px">%s</div>`, esc(msg))
}

// InfraCommentAddWeb legt einen Kommentar an der Anlage an.
func (h *Handler) InfraCommentAddWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canViewInfra(r) {
		infraForbidden(w)
		return
	}
	id := chi.URLParam(r, "id")
	r.ParseForm()
	text := strings.TrimSpace(r.FormValue("text"))
	if text == "" {
		infraCommentError(w, "Kommentar ist leer")
		return
	}
	refType, refID, err := h.parseInfraCommentRef(r, id, r.FormValue("ref"))
	if err != nil {
		infraCommentError(w, err.Error())
		return
	}
	u := getUser(r)
	if _, err := h.db.Exec(r.Context(), `
		INSERT INTO infrastructure_comments (infrastructure_id, ref_type, ref_id, text, pinned, created_by)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		id, refType, refID, text, r.FormValue("pinned") == "on", nullID(u.ID)); err != nil {
		componentLog("anlagen").Error().Err(err).Str("anlage", id).Msg("anlagen-kommentar speichern")
		// Meldung statt leerer Antwort: das Formular behält den Text, die Statusleiste nennt den Grund.
		infraCommentError(w, h.errText(r, err))
		return
	}
	infraHistoryRefresh(w)
	fmt.Fprint(w, `<div style="color:var(--green);font-size:12px"><i class="ti ti-check"></i> Kommentar gespeichert</div>`)
}

// InfraCommentEditWeb aendert den Text eines Kommentars.
func (h *Handler) InfraCommentEditWeb(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	text := strings.TrimSpace(r.FormValue("text"))
	if text == "" {
		http.Error(w, "Kommentar ist leer", http.StatusBadRequest)
		return
	}
	h.infraCommentModerate(w, r, func(arg func(any) int) string {
		return fmt.Sprintf(`UPDATE infrastructure_comments SET text = $%d, edited_at = NOW(), updated_at = NOW()`, arg(text))
	})
}

// InfraCommentPinWeb heftet einen Kommentar an bzw. loest ihn.
func (h *Handler) InfraCommentPinWeb(w http.ResponseWriter, r *http.Request) {
	h.infraCommentModerate(w, r, func(func(any) int) string {
		return `UPDATE infrastructure_comments SET pinned = NOT pinned, updated_at = NOW()`
	})
}

// InfraCommentDeleteWeb loescht einen Kommentar (Ersteller oder Admin).
func (h *Handler) InfraCommentDeleteWeb(w http.ResponseWriter, r *http.Request) {
	h.infraCommentModerate(w, r, func(func(any) int) string { return `DELETE FROM infrastructure_comments` })
}

// infraCommentModerate: Bearbeiten, Anheften und Löschen eines Anlagen-Kommentars in einer
// Schreib-Abfrage, die selbst prüft: Kommentar an dieser Anlage, Ersteller oder
// system.manage_users (canModerateInfraComment) und: der Kommentar steht für die Person in der
// Historie dieser Anlage – dieselbe Bedingung wie die Anzeige (infraCommentVisibleSQL), auch für
// den Ersteller. Unbekannt, ungültig, nicht sichtbar, nicht berechtigt oder ein Fehler der
// Datenbank geben dieselbe Antwort (403, gleicher Text, kein HX-Trigger); so verrät sie nicht, ob
// es den Kommentar gibt oder worauf er zeigt.
func (h *Handler) infraCommentModerate(w http.ResponseWriter, r *http.Request, head func(arg func(any) int) string) {
	deny := func() { http.Error(w, "Keine Berechtigung", http.StatusForbidden) }
	infraID, err1 := uuid.Parse(chi.URLParam(r, "id"))
	commentID, err2 := uuid.Parse(chi.URLParam(r, "commentId"))
	if err1 != nil || err2 != nil || h.db == nil {
		deny()
		return
	}
	sight := h.infraHistorySightOf(r, infraID.String())
	if sight.err != nil {
		componentLog("rechte").Error().Err(sight.err).Msg("anlagen-kommentar ändern: sicht")
		deny()
		return
	}
	uid, all := "", false
	if u := getUser(r); u != nil {
		uid = u.ID
		all = h.rbac != nil && h.rbac.HasPermissionForUser(u.ID, string(u.Role), "system.manage_users")
	}
	// $1 Anlage (Baum der Historie), $2 Kommentar, $3/$4 Verfasser bzw. Moderator,
	// $5–$7 Abteilungsgrenze wie in der Anzeige, danach der Wert der Änderung.
	args := append([]any{infraID.String(), commentID.String(), uid, all}, sight.scopeArgs()...)
	arg := func(v any) int { args = append(args, v); return len(args) }
	q := `WITH RECURSIVE` + infraHistoryTreeCTE(6) + `
		` + head(arg) + `
		WHERE id = $2::uuid AND infrastructure_id = $1::uuid
		  AND ($4::bool OR (created_by IS NOT NULL AND created_by::text = $3::text AND $3::text <> ''))
		  AND EXISTS (SELECT 1 FROM infrastructure_comments c` + infraCommentRefJoins + `
		              WHERE c.id = $2::uuid AND ` + infraCommentVisibleSQL(sight.scope, sight.allowed, sight.hidden, 5) + `)`
	tag, err := h.db.Exec(r.Context(), q, args...)
	if err != nil {
		// nach außen wie eine Ablehnung (verschließend); der Grund steht im Protokoll
		componentLog("anlagen").Error().Err(err).Str("anlage", infraID.String()).Msg("anlagen-kommentar ändern")
		deny()
		return
	}
	if tag.RowsAffected() == 0 {
		deny()
		return
	}
	infraHistoryRefresh(w)
}

// infraGuestActions: welche Massnahmen der Eintraege stammen von einem Gast ueber den Link (origin).
func (h *Handler) infraGuestActions(ctx context.Context, es []InfraHistoryEntry) map[string]bool {
	out := map[string]bool{}
	var ids []string
	for _, e := range es {
		if e.Module == "action" && bareUUIDRe.MatchString(e.ID) {
			ids = append(ids, e.ID)
		}
	}
	if len(ids) == 0 || h.db == nil {
		return out
	}
	for _, at := range workActionTables {
		rows, err := h.db.Query(ctx, `SELECT id::text FROM `+at[0]+` WHERE id = ANY($1::uuid[]) AND origin = $2`, ids, feedOriginGuest)
		if err != nil {
			continue
		}
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				out[id] = true
			}
		}
		rows.Close()
	}
	return out
}