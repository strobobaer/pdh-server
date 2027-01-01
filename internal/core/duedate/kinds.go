package duedate

import (
	"context"
	"strings"

	"pdh/internal/core/assignees"
)

// Arten mit dieser Regel. Störungen sind bewusst nicht dabei.
const (
	Ticket      = "ticket"
	Task        = "task"
	Maintenance = "maintenance_task"
	// Plan: nur für den von Hand bestätigten „nächsten Termin“ eines Wartungsplans.
	Plan = "maintenance_plan"

	// Paket 2
	Obligation      = "obligation" // Prüfpflicht, Wechselfrist (Schläuche), Gefährdungsbeurteilung …
	Gauge           = "gauge"
	Loan            = "bm_loan" // Kennung: Lagerbewegung der Ausgabe
	Milestone       = "milestone"
	KVP             = "kvp"          // Umsetzung bis
	KVPFeedback     = "kvp_feedback" // Rückmeldung bis
	KVPAction       = "kvp_action"
	Document        = "ms_document"    // nächste Überprüfung
	Tooling         = "tooling_use"    // Werkzeugwechsel nach Tagen (Werkzeugarchiv)
	ToolingReturn   = "tooling_return" // erwartete Rückkehr vom Schärfdienst
	LegalDuty       = "legal_duty"     // betriebliche Pflicht ohne Anlage (Rechtskataster)
	LabOrder        = "lab_order"      // Prüfauftrag im Labor
	WaitTicket      = "wait_ticket"    // Wiedervorlage
	WaitTask        = "wait_task"
	WaitMaintenance = "wait_maintenance"
)

// allKinds: Reihenfolge der Läufe.
var allKinds = []string{Ticket, Task, Maintenance, Obligation, Gauge, Loan, Milestone, KVP, KVPFeedback, KVPAction, Document, Tooling,
	ToolingReturn, LegalDuty, LabOrder, WaitTicket, WaitTask, WaitMaintenance}

func paket1(refType string) bool {
	return refType == Ticket || refType == Task || refType == Maintenance
}

// kind beschreibt, wo die Fälligkeit einer Art steht. Alle SQL-Ausdrücke gelten über die Zeile x.
type kind struct {
	table string
	key   string // Schlüsselspalte ("" = id)
	due   string // Ausdruck der Fälligkeit ("" = x.due_date)
	write string // SET-Teil mit $2 ("" = due_date)
	cols  []string
	// derived: due ist eine Frist, die unverändert bleibt; der Arbeitstag davor steht nur in due_shifts.
	derived                                  bool
	open, exempt, external, manual, deadline string // leer = nie
	people                                   string // liefert die zuständige Person zu $1
	assignees                                string // Art der Zuständigen (statt people)
	history                                  string // liefert (ref_type, ref_id) zu $1; leer = ohne Verlauf
	dateOnly                                 bool   // die Spalte ist DATE
}

func (k kind) keyColumn() string {
	if k.key != "" {
		return k.key
	}
	return "id"
}

func (k kind) dueExpr() string {
	if k.due != "" {
		return k.due
	}
	return "x.due_date"
}

// columns: geänderte Spalten (für die Warteschlange der Änderungshinweise).
func (k kind) columns() []string {
	if k.cols != nil {
		return k.cols
	}
	return []string{"due_date", "planned_for", "upcoming_from"}
}

// field: Feldname im Verlauf.
func (k kind) field() string {
	if k.cols != nil {
		return k.cols[0]
	}
	if k.derived {
		return "Termin"
	}
	return "due_date"
}

func orFalse(s string) string {
	if s == "" {
		return "false"
	}
	return s
}

const openStates = `x.status::text IN ('open','in_progress','pending') AND x.archived_at IS NULL`

const waiting = `x.status::text = 'pending' AND x.archived_at IS NULL`

// runningStop: zu diesem Vorgang läuft gerade ein Stillstand.
const runningStop = `EXISTS (SELECT 1 FROM downtimes d WHERE d.planned_id = x.id AND d.ended_at IS NULL AND d.archived_at IS NULL)`

const (
	ticketExempt = `x.plant_stopped OR ` + runningStop
	workExempt   = `x.stop_from IS NOT NULL OR ` + runningStop
	ticketSync   = `EXISTS (SELECT 1 FROM sync_links l WHERE l.ref_type = 'ticket' AND l.ref_id = x.id)`
	maintPerson  = `SELECT assigned_to FROM maintenance_tasks WHERE id = $1::uuid`
)

func selfHistory(refType string) string { return `SELECT '` + refType + `'::text, $1::uuid` }

func waitKind(table, exempt, external, ref string) kind {
	k := kind{table: table, due: "x.wait_until", write: `wait_until = $2, updated_at = now()`, cols: []string{"wait_until"},
		open: waiting, exempt: exempt, external: external, manual: "true", history: selfHistory(ref), dateOnly: true}
	if ref == Maintenance {
		k.people = maintPerson
	} else {
		k.assignees = ref
	}
	return k
}

var kinds = map[string]kind{
	Ticket: {table: "tickets", open: openStates, exempt: ticketExempt, external: ticketSync,
		assignees: Ticket, history: selfHistory(Ticket)},
	// Kalibrieraufgaben folgen der Frist des Messmittels (Gauge)
	Task: {table: "tasks", open: openStates, dateOnly: true, exempt: workExempt,
		external:  `EXISTS (SELECT 1 FROM gauges g WHERE g.calib_task_id = x.id)`,
		assignees: Task, history: selfHistory(Task)},
	// Aufträge aus einer Prüfpflicht rücken nie hinter ihren Termin
	Maintenance: {table: "maintenance_tasks", open: openStates, exempt: workExempt, manual: "x.due_manual",
		deadline: "x.obligation_id IS NOT NULL", people: maintPerson, history: selfHistory(Maintenance)},

	Obligation: {table: "infra_obligations", due: "x.next_due", derived: true, dateOnly: true,
		open:   `x.status <> 'superseded' AND EXISTS (SELECT 1 FROM infrastructure i WHERE i.id = x.infrastructure_id AND i.active)`,
		people: `SELECT responsible_to FROM infra_obligations WHERE id = $1::uuid`,
		// Cybersecurity steht nicht im Verlauf der Anlage (eigenes Recht)
		history: `SELECT 'infrastructure'::text, infrastructure_id FROM infra_obligations WHERE id = $1::uuid AND kind <> 'cybersecurity'`},
	Gauge: {table: "gauges", due: "x.next_due", derived: true, dateOnly: true,
		open:    `x.active AND x.hidden_at IS NULL AND x.status <> 'retired'`,
		people:  `SELECT responsible_to FROM gauges WHERE id = $1::uuid`,
		history: selfHistory(Gauge)},
	Tooling: {table: "tooling_uses", due: "x.due_on", derived: true, dateOnly: true,
		open: `x.ended_at IS NULL AND x.voided_at IS NULL`,
		people: `SELECT COALESCE(p.responsible_to, CASE WHEN p.responsible_group_id IS NULL THEN k.responsible_to END) FROM tooling_uses u
			JOIN tooling_places p ON p.id = u.place_id JOIN tooling_kinds k ON k.id = p.kind_id WHERE u.id = $1::uuid`,
		history: `SELECT 'tooling'::text, item_id FROM tooling_uses WHERE id = $1::uuid AND item_id IS NOT NULL`},
	// Von Hand eingetragen: nie von selbst verlegt. Offen, solange noch ein Werkzeug außer Haus ist
	ToolingReturn: {table: "tooling_orders", due: "x.expected_on", dateOnly: true,
		write: `expected_on = $2, updated_at = now()`, cols: []string{"expected_on"},
		open:   `x.external AND x.cancelled_at IS NULL AND EXISTS (SELECT 1 FROM tooling_order_items o WHERE o.order_id = x.id AND o.result = 'open')`,
		manual: "true", people: `SELECT created_by FROM tooling_orders WHERE id = $1::uuid`},
	LegalDuty: {table: "legal_duties", due: "x.next_due", derived: true, dateOnly: true,
		open: `x.scope = 'company' AND x.ended_at IS NULL`, assignees: assignees.LegalDuty, history: selfHistory(LegalDuty)},
	// Zuständig ist eine Gruppe bzw. Abteilung, keine Person: Abwesenheiten zählen nicht
	LabOrder: {table: "lab_orders", due: "x.due_on", dateOnly: true,
		write: `due_on = $2, updated_at = now()`, cols: []string{"due_on"},
		open:   `x.status NOT IN ('done', 'rejected')`,
		people: `SELECT NULL::uuid WHERE $1::uuid IS NOT NULL`, history: selfHistory(LabOrder)},
	Loan: {table: "bm_loans", key: "movement_id", due: "x.due_on", dateOnly: true,
		write: `due_on = $2, reminded_for = NULL, overdue_on = NULL`, cols: []string{"due_on"},
		open:   `EXISTS (SELECT 1 FROM bm_issues i WHERE i.movement_id = x.movement_id AND i.kind = 'issue' AND i.storno_movement_id IS NULL AND i.superseded_at IS NULL)`,
		manual: "x.extended_at IS NOT NULL",
		people: `SELECT person_id FROM bm_issues WHERE movement_id = $1::uuid AND kind = 'issue' AND superseded_at IS NULL LIMIT 1`},
	Milestone: {table: "project_milestones", due: "COALESCE(x.forecast_date, x.planned_date)", dateOnly: true,
		write: `forecast_date = CASE WHEN forecast_date IS NULL THEN NULL ELSE $2::date END,
			planned_date = CASE WHEN forecast_date IS NULL THEN $2::date ELSE planned_date END, updated_at = now()`,
		cols: []string{"forecast_date", "planned_date"},
		open: `x.reached_date IS NULL AND x.status NOT IN ('reached', 'dropped') AND x.archived_at IS NULL
			AND EXISTS (SELECT 1 FROM projects p WHERE p.id = x.project_id AND p.status <> 'completed')`,
		manual: "true", people: `SELECT responsible_id FROM project_milestones WHERE id = $1::uuid`,
		history: `SELECT 'project'::text, project_id FROM project_milestones WHERE id = $1::uuid`},
	KVP: {table: "kvp_ideas", dateOnly: true, cols: []string{"due_date"},
		open: `x.status IN ('plan', 'do', 'check', 'act') AND x.archived_at IS NULL`, manual: "true",
		people: `SELECT responsible_to FROM kvp_ideas WHERE id = $1::uuid`, history: selfHistory("kvp")},
	KVPFeedback: {table: "kvp_ideas", due: "x.feedback_due", dateOnly: true,
		write: `feedback_due = $2, updated_at = now()`, cols: []string{"feedback_due"},
		open:    `x.status IN ('submitted', 'review') AND x.archived_at IS NULL`,
		people:  `SELECT reviewer_id FROM kvp_ideas WHERE id = $1::uuid`,
		history: selfHistory("kvp")},
	KVPAction: {table: "kvp_actions", dateOnly: true, write: `due_date = $2`, cols: []string{"due_date"},
		open: `x.done_at IS NULL AND EXISTS (SELECT 1 FROM kvp_ideas k WHERE k.id = x.idea_id AND k.archived_at IS NULL
			AND k.status NOT IN ('done', 'rejected'))`,
		manual: "true", people: `SELECT responsible_id FROM kvp_actions WHERE id = $1::uuid`,
		history: `SELECT 'kvp'::text, idea_id FROM kvp_actions WHERE id = $1::uuid`},
	Document: {table: "ms_documents", due: "x.next_review", dateOnly: true,
		write: `next_review = $2, updated_at = now()`, cols: []string{"next_review"},
		open: `x.withdrawn_at IS NULL`, people: `SELECT owner_id FROM ms_documents WHERE id = $1::uuid`,
		history: selfHistory(Document)},

	WaitTicket:      waitKind("tickets", ticketExempt, ticketSync, Ticket),
	WaitTask:        waitKind("tasks", workExempt, "", Task),
	WaitMaintenance: waitKind("maintenance_tasks", workExempt, "", Maintenance),
}

// openChecks: zusätzliche Prüfung „noch offen“, die nur das Modul selbst kennt (offene Menge einer Leihe).
var openChecks = map[string]func(context.Context, Querier, string) (bool, error){}

// SetOpenCheck meldet die Prüfung eines Moduls an (in init).
func SetOpenCheck(refType string, check func(context.Context, Querier, string) (bool, error)) {
	openChecks[refType] = check
}

// Supported: für diese Art gilt die Regel.
func Supported(refType string) bool { _, ok := kinds[refType]; return ok }

// Derived: die Frist bleibt, nur der Termin davor wird verlegt.
func Derived(refType string) bool { return kinds[refType].derived }

// Table: Tabelle und Schlüsselspalte einer Art.
func Table(refType string) (table, key string) {
	k := kinds[refType]
	return k.table, k.keyColumn()
}

// DaySQL: der Kalendertag der Fälligkeit (Ortszeit) des Vorgangs <alias>, unabhängig von der Zone der Sitzung.
func DaySQL(refType, alias string) string {
	k := kinds[refType]
	expr := strings.ReplaceAll(k.dueExpr(), "x.", alias+".")
	if k.dateOnly {
		return expr
	}
	return "pdh_local_day(" + expr + ")"
}

// ValidSQL: Bedingung „Eintrag s aus due_shifts passt noch zum Vorgang <alias>“.
func ValidSQL(refType, shift, alias string) string {
	day := shift + ".set_day"
	if Derived(refType) {
		day = shift + ".planned_day"
	}
	return day + " = " + DaySQL(refType, alias)
}

// OpenSQL: Bedingung „Vorgang <alias> ist offen und nicht archiviert“.
func OpenSQL(refType, alias string) string {
	return strings.ReplaceAll(kinds[refType].open, "x.", alias+".")
}
