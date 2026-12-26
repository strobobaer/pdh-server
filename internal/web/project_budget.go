package web

// Generalüberholung Teil 2: Projektbudget (0.82.430, Migrationen 482/483, Entwurf
// 2026-12-25-generalueberholung-design.md).
//
// Jedes Projekt hat einen Reiter „Budget“: Plan von Hand, Ist für Material und Arbeitszeit aus den
// Buchungen, für Fremdfirmen und Sonstiges von Hand. Geldbeträge sind ganze Cent (int64); gerundet wird je
// Buchung in der Datenbank (numeric), damit Summe und Einzelzeilen zusammenpassen.
//
// Was zählt – jede Buchung genau einmal, weil Summe und Zeilen aus derselben Abfrage kommen:
//   - Zeit: beendete, bestätigte Buchungen am Projekt, an seinen Aufgaben und an der verbundenen Wartung.
//   - Material: Verbrauch (consumedSQL/consumedTypesSQL: Entnahme, Rückgabe, Storno, verbrauchte
//     Reservierung) an der verbundenen Wartung und an den Aufgaben. Eine offene Reservierung zählt nicht.
//
// Sicht: Wartung und Aufgaben, die die Person nicht sehen darf, zählen nicht mit – auch nicht in der Summe,
// sonst verriete die Differenz ihren Inhalt. Fehlt so die Wartung, ist das Ist als unvollständig
// gekennzeichnet und die Ampel nie grün (dass es eine Wartung gibt, darf man wissen). Verborgene Aufgaben
// fehlen ohne Hinweis (wie die Unteranlagen in timeVisibleScope); ein fester Satz sagt das.
//
//	GET  /projects/{id}/budget                     Fragment des Reiters
//	POST /projects/{id}/budget                     Plan speichern
//	POST /projects/{id}/budget/costs               Kosten erfassen
//	POST /projects/{id}/budget/costs/{cost}/remove Kosten streichen

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

const (
	permBudgetView = "projects.budget_view"
	permBudgetEdit = "projects.budget_edit"

	budgetRowsShown  = 200            // Einzelbuchungen je Liste; der Rest steht als Summe darunter
	budgetMoneyMax   = 99999999999999 // numeric(14,2) in Cent
	budgetHoursMax   = 999999999      // numeric(9,2) in Hundertstelstunden
	costRateMaxCents = 9999999999     // numeric(10,2) in Cent

	budgetExternal = "external"
	budgetOther    = "other"
)

// ── Zahlen ──

var budgetNumberRe = regexp.MustCompile(`^(?:(\d{1,3}(?:\.\d{3})+|\d+)(?:,(\d{1,2}))?|(\d+)\.(\d{1,2}))$`)

var errBudgetNumber = errors.New("ungültige Zahl")

// parseCents: Eingabe („1.234,56“, „1234.5“, „12 €“) als Hundertstel; nil = leer. Negative und mehr als
// zwei Nachkommastellen werden abgelehnt.
func parseCents(s string) (*int64, error) {
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "€"))
	if s == "" {
		return nil, nil
	}
	m := budgetNumberRe.FindStringSubmatch(s)
	if m == nil {
		return nil, errBudgetNumber
	}
	whole, frac := m[1], m[2]
	if whole == "" {
		whole, frac = m[3], m[4]
	}
	whole = strings.ReplaceAll(whole, ".", "")
	for len(frac) < 2 {
		frac += "0"
	}
	v, err := strconv.ParseInt(whole+frac, 10, 64)
	if err != nil || v > budgetMoneyMax {
		return nil, errBudgetNumber
	}
	return &v, nil
}

// centsDecimal: Hundertstel als „1234.56“ für numeric-Spalten.
func centsDecimal(v int64) string {
	sign := ""
	if v < 0 {
		sign, v = "-", -v
	}
	return fmt.Sprintf("%s%d.%02d", sign, v/100, v%100)
}

// centsInput: Wert eines Eingabefelds („1234,50“).
func centsInput(v int64) string { return strings.Replace(centsDecimal(v), ".", ",", 1) }

// formatCents: Anzeige mit Tausenderpunkt („1.234,56 €“).
func formatCents(v int64) string {
	s := centsInput(v)
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	whole, frac, _ := strings.Cut(s, ",")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "." + whole[i:]
	}
	return sign + whole + "," + frac + " €"
}

// ── Ampel ──

// budgetLevel: "" ohne Plan, sonst ok | warn (ab 80 %) | over (ab 100 %) | open (Ist unvollständig und
// noch unter 80 % – nie grün). pct abgerundet; -1 = Plan 0 und trotzdem Kosten.
func budgetLevel(plan *int64, ist int64, incomplete bool) (string, int) {
	if plan == nil {
		return "", 0
	}
	pct := 0
	switch {
	case *plan > 0:
		if ist > 0 {
			pct = int(ist * 100 / *plan)
		}
	case ist > 0:
		return "over", -1
	}
	switch {
	case *plan > 0 && ist >= *plan:
		return "over", pct
	case *plan > 0 && ist*100 >= *plan*80:
		return "warn", pct
	case incomplete:
		return "open", pct
	}
	return "ok", pct
}

var budgetRank = map[string]int{"": 0, "ok": 1, "open": 2, "warn": 3, "over": 4}

func budgetWorst(a, b string) string {
	if budgetRank[b] > budgetRank[a] {
		return b
	}
	return a
}

var budgetLevels = map[string]struct{ Text, Class string }{
	"ok": {"im Rahmen", "b-green"}, "warn": {"ab 80 %", "b-amber"}, "over": {"ab 100 %", "b-red"}, "open": {"unvollständig", "b-gray"},
}

// ── Sicht und Rechte ──

// budgetSees: Projekt sehen (wie die Detailseite samt Abteilungsgrenze) und „Budget sehen“ dort.
func (h *Handler) budgetSees(r *http.Request, id string) bool {
	return isUUIDString(id) && h.overhaulSees(r, overhaulProject, id) && h.hasPermRec(r, permBudgetView, "project", id)
}

func (h *Handler) budgetMay(r *http.Request, id string) bool {
	return h.budgetSees(r, id) && h.hasPermRec(r, permBudgetEdit, "project", id)
}

// budgetTaskSees: die harten Grenzen an einer Projektaufgabe (Bau-Sperre, Abteilung). Wie die Zeiten am
// Datensatz braucht die Summe kein eigenes Leserecht für die Aufgabe.
func (h *Handler) budgetTaskSees(r *http.Request, id string) bool {
	u := getUser(r)
	if u == nil || h.recordLocked(r.Context(), u.ID, string(u.Role), "task", id) {
		return false
	}
	if s := h.requestScope(r); s != nil && !h.recordInScope(r.Context(), s, "task", id) {
		return false
	}
	return string(u.Role) != "admin" || !h.adminHomeRecordBlocked(r.Context(), u.ID, string(u.Role), "task", id)
}

// ── Rechnen ──

type budgetTime struct {
	At                time.Time
	Min               int
	Cents             *int64 // nil = ohne Stundensatz
	Person, Text, Ref string
	RefTitle          string
	Visible           bool // Einzelzeile darf gezeigt werden
}

type budgetMaterial struct {
	At                    time.Time
	Part, Unit, Qty, User string
	Cents                 *int64 // nil = ohne Preis
	Ref, RefTitle         string
	Visible               bool
}

type budgetCost struct {
	ID, Kind, PartnerID, Partner, Note, By string
	Date                                   time.Time
	Cents                                  int64
}

type budgetFirm struct {
	ID, Name string
	Plan     *int64
	Ist      int64
}

// budgetCalc: Plan und Ist eines Projekts, so wie die Person es sehen darf.
type budgetCalc struct {
	PlanMaterial, PlanLabor, PlanHours, PlanOther *int64 // PlanHours in Hundertstelstunden

	Material, Labor, External, Other int64
	Unpriced, Minutes, RatedMin      int
	HiddenMaint                      bool

	Firms     []budgetFirm
	Costs     []budgetCost
	Time      []budgetTime
	Materials []budgetMaterial
}

// budgetRow: eine Kostenart mit Ampel.
type budgetRow struct {
	Plan       *int64
	Ist        int64
	Level      string
	Pct        int
	Incomplete bool
}

func newBudgetRow(plan *int64, ist int64, incomplete bool) budgetRow {
	level, pct := budgetLevel(plan, ist, incomplete)
	return budgetRow{Plan: plan, Ist: ist, Level: level, Pct: pct, Incomplete: incomplete}
}

func (c *budgetCalc) materialRow() budgetRow {
	return newBudgetRow(c.PlanMaterial, c.Material, c.HiddenMaint || c.Unpriced > 0)
}

// laborRow: die schlimmere Ampel aus Geld und Stunden.
func (c *budgetCalc) laborRow() budgetRow {
	row := newBudgetRow(c.PlanLabor, c.Labor, c.HiddenMaint || c.RatedMin < c.Minutes)
	if c.PlanHours != nil {
		plan := *c.PlanHours * 60
		level, pct := budgetLevel(&plan, int64(c.Minutes)*100, c.HiddenMaint)
		if row.Plan == nil || budgetRank[level] > budgetRank[row.Level] {
			row.Pct = pct
		}
		row.Level = budgetWorst(row.Level, level)
	}
	return row
}

// planFirms: Summe der Pläne je Firma (nil = keine geplant).
func (c *budgetCalc) planFirms() *int64 {
	var sum *int64
	for _, f := range c.Firms {
		if f.Plan != nil {
			if sum == nil {
				sum = new(int64)
			}
			*sum += *f.Plan
		}
	}
	return sum
}

func (c *budgetCalc) externalRow() budgetRow { return newBudgetRow(c.planFirms(), c.External, false) }
func (c *budgetCalc) otherRow() budgetRow    { return newBudgetRow(c.PlanOther, c.Other, false) }

// totalRow: alle Pläne gegen alle Kosten – auch Kosten einer Art ohne Plan verbrauchen das Budget.
func (c *budgetCalc) totalRow() budgetRow {
	var plan *int64
	for _, p := range []*int64{c.PlanMaterial, c.PlanLabor, c.planFirms(), c.PlanOther} {
		if p != nil {
			if plan == nil {
				plan = new(int64)
			}
			*plan += *p
		}
	}
	return newBudgetRow(plan, c.Material+c.Labor+c.External+c.Other, c.HiddenMaint || c.Unpriced > 0 || c.RatedMin < c.Minutes)
}

// worst: Ampel des Projekts (Gesamt, Kostenarten und Firmen) und der höchste Anteil, der sie auslöst.
func (c *budgetCalc) worst() (level string, pct int) {
	rows := []budgetRow{c.totalRow(), c.materialRow(), c.laborRow(), c.externalRow(), c.otherRow()}
	for _, f := range c.Firms {
		rows = append(rows, newBudgetRow(f.Plan, f.Ist, false))
	}
	for _, row := range rows {
		switch {
		case budgetRank[row.Level] > budgetRank[level]:
			level, pct = row.Level, row.Pct
		case row.Level == level && row.Pct > pct:
			pct = row.Pct
		}
	}
	return level, pct
}

// planned: hat das Projekt überhaupt einen Plan?
func (c *budgetCalc) planned() bool {
	return c.totalRow().Plan != nil || c.PlanHours != nil
}

// loadBudget: Plan und Ist in einem Stand der Datenbank. Die Sicht auf das Projekt prüft der Aufrufer.
func (h *Handler) loadBudget(r *http.Request, id string) (*budgetCalc, error) {
	ctx := r.Context()
	u := getUser(r)
	if h.db == nil || u == nil {
		return nil, errors.New("keine Datenbank")
	}
	c := &budgetCalc{}

	// Ziele: erst die Rechte, dann rechnen
	maint, err := h.overhaulPeer(ctx, overhaulProject, id)
	if err != nil {
		return nil, err
	}
	if maint != "" && !h.overhaulSees(r, overhaulMaint, maint) {
		maint, c.HiddenMaint = "", true
	}
	rows, err := h.db.Query(ctx, `SELECT id::text FROM tasks WHERE project_id = $1::uuid`, id)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	tasks := []string{}
	for _, t := range all {
		if h.budgetTaskSees(r, t) {
			tasks = append(tasks, t)
		}
	}
	// Einzelbuchungen anderer: Zeiten wie in /time, Material wie in den Lagerbewegungen
	var tf timeFilter
	if err := h.timeScope(r, &tf); err != nil {
		return nil, err
	}
	mf := movesFilter{ownOnly: true}
	if h.hasPerm(r, "inventory.view") {
		mf.ownOnly = false
		if err := h.movesScope(r, &mf); err != nil {
			return nil, err
		}
	}

	tx, err := h.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := budgetPlanLoad(ctx, tx, id, c); err != nil {
		return nil, err
	}
	if err := budgetTimeLoad(ctx, tx, tf, id, maint, tasks, c); err != nil {
		return nil, fmt.Errorf("zeiten: %w", err)
	}
	if err := budgetMaterialLoad(ctx, tx, mf, u.ID, maint, tasks, c); err != nil {
		return nil, fmt.Errorf("material: %w", err)
	}
	return c, nil
}

// centsCol: numeric-Spalte als ganze Hundertstel.
func centsCol(expr string) string { return "round((" + expr + ") * 100)::bigint" }

func budgetPlanLoad(ctx context.Context, tx pgx.Tx, id string, c *budgetCalc) error {
	err := tx.QueryRow(ctx, `SELECT `+centsCol("material_plan")+`, `+centsCol("labor_plan")+`, `+centsCol("labor_hours")+`, `+centsCol("other_plan")+`
		FROM project_budgets WHERE project_id = $1::uuid`, id).Scan(&c.PlanMaterial, &c.PlanLabor, &c.PlanHours, &c.PlanOther)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT p.id::text, p.name, `+centsCol("f.plan")+`, COALESCE(`+centsCol("k.ist")+`, 0)
		FROM (SELECT partner_id FROM project_budget_firms WHERE project_id = $1::uuid
		      UNION SELECT partner_id FROM project_budget_costs WHERE project_id = $1::uuid AND kind = 'external' AND removed_at IS NULL) x
		JOIN business_partners p ON p.id = x.partner_id
		LEFT JOIN project_budget_firms f ON f.project_id = $1::uuid AND f.partner_id = x.partner_id
		LEFT JOIN LATERAL (SELECT sum(amount) AS ist FROM project_budget_costs
			WHERE project_id = $1::uuid AND kind = 'external' AND removed_at IS NULL AND partner_id = x.partner_id) k ON true
		ORDER BY lower(p.name), p.id`, id)
	if err != nil {
		return err
	}
	if c.Firms, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (f budgetFirm, err error) {
		err = row.Scan(&f.ID, &f.Name, &f.Plan, &f.Ist)
		return
	}); err != nil {
		return err
	}
	rows, err = tx.Query(ctx, `SELECT k.id::text, k.kind, COALESCE(k.partner_id::text, ''), COALESCE(p.name, ''), k.note,
			COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''), k.cost_date, `+centsCol("k.amount")+`
		FROM project_budget_costs k
		LEFT JOIN business_partners p ON p.id = k.partner_id
		LEFT JOIN users u ON u.id = k.created_by
		WHERE k.project_id = $1::uuid AND k.removed_at IS NULL ORDER BY k.cost_date DESC, k.created_at DESC`, id)
	if err != nil {
		return err
	}
	if c.Costs, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (k budgetCost, err error) {
		err = row.Scan(&k.ID, &k.Kind, &k.PartnerID, &k.Partner, &k.Note, &k.By, &k.Date, &k.Cents)
		return
	}); err != nil {
		return err
	}
	for _, k := range c.Costs {
		if k.Kind == budgetExternal {
			c.External += k.Cents
		} else {
			c.Other += k.Cents
		}
	}
	return nil
}

// budgetTimeLoad: Stundensatz der Kostenstelle der Buchung (timeCostCenterSQL, sonst die des Projekts);
// eine Unterstelle ohne eigenen Satz nimmt den ihrer Hauptkostenstelle.
func budgetTimeLoad(ctx context.Context, tx pgx.Tx, f timeFilter, project, maint string, tasks []string, c *budgetCalc) error {
	args := []any{project, tasks, maint}
	vis := "TRUE"
	if conds := f.conds("te", &args, true); len(conds) > 0 {
		vis = "(" + strings.Join(conds, " AND ") + ")"
	}
	rows, err := tx.Query(ctx, `SELECT te.started_at, te.duration_min, `+centsCol("round(te.duration_min * k.rate / 60, 2)")+`,
			TRIM(u.first_name || ' ' || u.last_name), COALESCE(te.description, ''), te.ref_type::text,
			COALESCE(CASE te.ref_type::text WHEN 'task' THEN (SELECT x.title FROM tasks x WHERE x.id = te.ref_id) END, ''),
			COALESCE(`+vis+`, false)
		FROM `+timeTargetJoined+`
		LEFT JOIN LATERAL (SELECT COALESCE(cc.hourly_rate, up.hourly_rate) AS rate FROM cost_centers cc
			LEFT JOIN cost_centers up ON up.id = cc.parent_id
			WHERE cc.id = COALESCE(`+timeCostCenterSQL+`, (SELECT pr.cost_center_id FROM projects pr WHERE pr.id = $1::uuid))) k ON true
		WHERE `+timeTargetDoneSQL+` AND ((te.ref_type::text = 'project' AND te.ref_id = $1::uuid)
			OR (te.ref_type::text = 'task' AND te.ref_id = ANY($2::uuid[]))
			OR (te.ref_type::text = 'maintenance' AND te.ref_id = NULLIF($3, '')::uuid))
		ORDER BY te.started_at DESC, te.id DESC`, args...)
	if err != nil {
		return err
	}
	if c.Time, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (t budgetTime, err error) {
		err = row.Scan(&t.At, &t.Min, &t.Cents, &t.Person, &t.Text, &t.Ref, &t.RefTitle, &t.Visible)
		return
	}); err != nil {
		return err
	}
	for _, t := range c.Time {
		c.Minutes += t.Min
		if t.Cents != nil {
			c.RatedMin += t.Min
			c.Labor += *t.Cents
		}
	}
	return nil
}

func budgetMaterialLoad(ctx context.Context, tx pgx.Tx, mf movesFilter, uid, maint string, tasks []string, c *budgetCalc) error {
	args := []any{maint, tasks, uid}
	vis := "sm.created_by = $3::uuid"
	switch {
	case mf.scopeAll:
		vis = "TRUE"
	case !mf.ownOnly:
		args = append(args, mf.deps)
		eff := `COALESCE(sm.infrastructure_id, (SELECT x.infrastructure_id FROM maintenance_tasks x WHERE x.id = sm.maintenance_task_id),
			(SELECT x.infrastructure_id FROM tasks x WHERE x.id = sm.task_id))`
		vis = movesSightSQL("sm.created_by", eff, "sm.storage_node_id", 3, 4)
	}
	rows, err := tx.Query(ctx, `SELECT sm.created_at, sp.part_number || ' · ' || sp.name, COALESCE(sp.unit, ''), `+consumedSQL+`::float8,
			COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''), `+centsCol("round("+consumedSQL+" * sm.unit_price, 2)")+`,
			CASE WHEN sm.maintenance_task_id = NULLIF($1, '')::uuid THEN 'maintenance' ELSE 'task' END,
			COALESCE((SELECT x.title FROM tasks x WHERE x.id = sm.task_id), ''), COALESCE((`+vis+`), false)
		FROM stock_movements sm
		JOIN spare_parts sp ON sp.id = sm.part_id
		LEFT JOIN users u ON u.id = sm.created_by
		WHERE sm.type::text IN `+consumedTypesSQL+`
		  AND (sm.maintenance_task_id = NULLIF($1, '')::uuid OR sm.task_id = ANY($2::uuid[]))
		ORDER BY sm.created_at DESC, sm.id DESC`, args...)
	if err != nil {
		return err
	}
	if c.Materials, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (m budgetMaterial, err error) {
		var qty float64 // Menge nur zur Anzeige, gerechnet wird in der Datenbank
		err = row.Scan(&m.At, &m.Part, &m.Unit, &qty, &m.User, &m.Cents, &m.Ref, &m.RefTitle, &m.Visible)
		m.Qty = formatQty(qty)
		return
	}); err != nil {
		return err
	}
	for _, m := range c.Materials {
		if m.Cents == nil {
			c.Unpriced++
		} else {
			c.Material += *m.Cents
		}
	}
	return nil
}

// ── Anzeige ──

type budgetLine struct {
	Label, Plan, Ist, Hours, PlanHours, Note string
	Level, LevelText, Class, Pct             string
	Sub                                      bool // Zeile einer Firma
}

type budgetEntry struct{ Date, Who, What, Ref, Amount, Cents, ID string }

type budgetFirmInput struct{ ID, Name, Plan string }

// budgetView: Daten des Fragments „budget-box“.
type budgetView struct {
	Lang, ID, Action    string
	Failed, MayEdit     bool
	Saved               string
	HiddenMaint         bool
	Unpriced            int
	UnratedHours        string
	Lines               []budgetLine
	Total               budgetLine
	Material, Labor     string // Eingabefelder
	Hours, Other, Today string
	Firms               []budgetFirmInput
	Partners            []partnerOption
	Costs, Time, Parts  []budgetEntry
	TimeRest, PartsRest string
}

// Language für die Übersetzung im Fragment.
func (v *budgetView) Language() string { return v.Lang }

func budgetLineOf(lang, label string, row budgetRow) budgetLine {
	l := budgetLine{Label: label, Ist: formatCents(row.Ist), Level: row.Level}
	if row.Plan != nil {
		l.Plan = formatCents(*row.Plan)
	}
	if s, ok := budgetLevels[row.Level]; ok {
		l.LevelText, l.Class = tr(lang, s.Text), s.Class
		if row.Pct >= 0 && (row.Plan != nil || row.Pct > 0) {
			l.Pct = strconv.Itoa(row.Pct) + " %"
		}
	}
	return l
}

func budgetHours(min int) string {
	if min == 0 {
		return "0 h"
	}
	return strings.Replace(strconv.FormatFloat(float64(min)/60, 'f', 2, 64), ".", ",", 1) + " h"
}

func budgetOptional(v *int64) string {
	if v == nil {
		return ""
	}
	return centsInput(*v)
}

func (h *Handler) budgetViewFor(r *http.Request, id string) *budgetView {
	lang := h.requestLang(r)
	v := &budgetView{Lang: lang, ID: id, Action: "/projects/" + id + "/budget", Today: time.Now().In(workLocation).Format(dayISO)}
	c, err := h.loadBudget(r, id)
	if err != nil {
		componentLog("budget").Error().Err(err).Str("projekt", id).Msg("budget laden")
		v.Failed = true
		return v
	}
	v.MayEdit = h.budgetMay(r, id)
	v.HiddenMaint, v.Unpriced = c.HiddenMaint, c.Unpriced
	if c.RatedMin < c.Minutes {
		v.UnratedHours = budgetHours(c.Minutes - c.RatedMin)
	}

	v.Lines = append(v.Lines, budgetLineOf(lang, tr(lang, "Material"), c.materialRow()))
	labor := budgetLineOf(lang, tr(lang, "Eigene Arbeitszeit"), c.laborRow())
	labor.Hours = budgetHours(c.Minutes)
	if c.PlanHours != nil {
		labor.PlanHours = budgetHours(int(*c.PlanHours * 60 / 100))
	}
	if c.Minutes > 0 && c.RatedMin == 0 {
		labor.Ist = "" // ohne Stundensatz nur Stunden
	}
	v.Lines = append(v.Lines, labor, budgetLineOf(lang, tr(lang, "Fremdfirmen"), c.externalRow()))
	for _, f := range c.Firms {
		l := budgetLineOf(lang, f.Name, newBudgetRow(f.Plan, f.Ist, false))
		l.Sub = true
		v.Lines = append(v.Lines, l)
		v.Firms = append(v.Firms, budgetFirmInput{ID: f.ID, Name: f.Name, Plan: budgetOptional(f.Plan)})
	}
	v.Lines = append(v.Lines, budgetLineOf(lang, tr(lang, "Sonstiges"), c.otherRow()))
	v.Total = budgetLineOf(lang, tr(lang, "Gesamt"), c.totalRow())

	v.Material, v.Labor, v.Hours, v.Other = budgetOptional(c.PlanMaterial), budgetOptional(c.PlanLabor), budgetOptional(c.PlanHours), budgetOptional(c.PlanOther)
	if v.MayEdit {
		rows, err := h.db.Query(r.Context(), `SELECT id::text, name FROM business_partners WHERE active AND merged_into_id IS NULL ORDER BY lower(name), id`)
		if err == nil {
			v.Partners, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (o partnerOption, err error) {
				err = row.Scan(&o.Value, &o.Label)
				return
			})
		}
		if err != nil {
			componentLog("budget").Warn().Err(err).Msg("firmen laden")
		}
	}
	for _, k := range c.Costs {
		who := tr(lang, "Sonstiges")
		if k.Kind == budgetExternal {
			who = k.Partner
		}
		v.Costs = append(v.Costs, budgetEntry{ID: k.ID, Date: k.Date.Format("02.01.2006"), Who: who, What: k.Note, Ref: k.By, Cents: formatCents(k.Cents)})
	}
	ref := func(kind, title string) string {
		switch kind {
		case "maintenance":
			return tr(lang, "Wartung")
		case "task":
			return tr(lang, "Aufgabe") + ": " + title
		}
		return tr(lang, "Projekt")
	}
	// Zeilen nur, was die Person einzeln sehen darf; alles Übrige steht als Rest darunter
	restMin, restCents, restN := c.Minutes, c.Labor, 0
	for _, t := range c.Time {
		if !t.Visible || len(v.Time) >= budgetRowsShown {
			restN++
			continue
		}
		e := budgetEntry{Date: t.At.In(workLocation).Format("02.01.2006"), Who: t.Person, What: t.Text, Ref: ref(t.Ref, t.RefTitle), Amount: budgetHours(t.Min)}
		if t.Cents != nil {
			e.Cents = formatCents(*t.Cents)
			restCents -= *t.Cents
		}
		restMin -= t.Min
		v.Time = append(v.Time, e)
	}
	if restN > 0 {
		v.TimeRest = budgetHours(restMin) + " · " + formatCents(restCents)
	}
	restCents, restN = c.Material, 0
	for _, m := range c.Materials {
		if !m.Visible || len(v.Parts) >= budgetRowsShown {
			restN++
			continue
		}
		e := budgetEntry{Date: m.At.In(workLocation).Format("02.01.2006"), Who: m.User, What: m.Part, Ref: ref(m.Ref, m.RefTitle), Amount: strings.TrimSpace(m.Qty + " " + m.Unit)}
		if m.Cents != nil {
			e.Cents = formatCents(*m.Cents)
			restCents -= *m.Cents
		}
		v.Parts = append(v.Parts, e)
	}
	if restN > 0 {
		v.PartsRest = formatCents(restCents)
	}
	return v
}

// ── Wege ──

func (h *Handler) budgetRoutes(r chi.Router) {
	r.Get("/projects/{id}/budget", h.budgetFragment)
	r.Post("/projects/{id}/budget", h.budgetWrite(h.budgetSavePlan))
	r.Post("/projects/{id}/budget/costs", h.budgetWrite(h.budgetAddCost))
	r.Post("/projects/{id}/budget/costs/{cost}/remove", h.budgetWrite(h.budgetRemoveCost))
}

func (h *Handler) budgetFragment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.budgetSees(r, id) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung"), http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "budget-box", h.budgetViewFor(r, id))
}

// budgetFail: Meldung unter dem Reiter; das Fragment mit den Eingaben bleibt stehen.
func budgetFail(w http.ResponseWriter, r *http.Request, status int, msg string) {
	w.Header().Set("HX-Retarget", "#budget-msg")
	w.Header().Set("HX-Reswap", "innerHTML")
	overhaulFail(w, r, status, msg)
}

// budgetInput: Eingabefehler mit Meldung für die Person.
type budgetInput struct{ msg string }

func (e budgetInput) Error() string { return e.msg }

// budgetWrite: gemeinsame Prüfungen; fn liefert die Erfolgsmeldung. Die Antwort ist das frische Fragment,
// die Seite bleibt an derselben Stelle.
func (h *Handler) budgetWrite(fn func(r *http.Request, id, uid string) (string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		lang := h.requestLang(r)
		id := chi.URLParam(r, "id")
		u := getUser(r)
		fail := func(status int, msg string) { budgetFail(w, r, status, tr(lang, msg)) }
		switch {
		case h.db == nil || u == nil || !isUUIDString(id):
			fail(http.StatusNotFound, "Vorgang nicht gefunden.")
			return
		case h.Mirror().On:
			fail(http.StatusConflict, "Dieser Server ist der Spiegel – nur lesen. Änderungen bitte am aktiven Server.")
			return
		case h.MaintLocked():
			fail(http.StatusServiceUnavailable, "Wartung läuft – bitte später erneut versuchen.")
			return
		case !h.budgetMay(r, id):
			fail(http.StatusForbidden, "Keine Berechtigung: Zum Ändern braucht es „Projekte: Budget bearbeiten“.")
			return
		}
		saved, err := fn(r, id, u.ID)
		var bad budgetInput
		switch {
		case errors.As(err, &bad):
			fail(http.StatusBadRequest, bad.msg)
			return
		case err != nil:
			componentLog("budget").Error().Err(err).Str("projekt", id).Msg("budget speichern")
			fail(http.StatusInternalServerError, "Nicht gespeichert – bitte später erneut versuchen.")
			return
		}
		v := h.budgetViewFor(r, id)
		v.Saved = tr(lang, saved)
		h.renderFragment(w, "budget-box", v)
	}
}

// budgetField: Feld des Formulars als Hundertstel (nil = leer).
func budgetField(r *http.Request, name string, max int64) (*int64, error) {
	v, err := parseCents(r.PostForm.Get(name))
	if err != nil || (v != nil && *v > max) {
		return nil, budgetInput{"Bitte eine Zahl ab 0 mit höchstens zwei Nachkommastellen eingeben, zum Beispiel 1234,50."}
	}
	return v, nil
}

func decimalArg(v *int64) *string {
	if v == nil {
		return nil
	}
	s := centsDecimal(*v)
	return &s
}

// budgetSavePlan: nur Felder, die das Formular mitschickt. „firm_<Kennung>“ leer = Plan der Firma entfällt.
func (h *Handler) budgetSavePlan(r *http.Request, id, uid string) (string, error) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		return "", budgetInput{"Ungültige Eingabe."}
	}
	firms := map[string]*int64{}
	for key := range r.PostForm {
		partner, ok := strings.CutPrefix(key, "firm_")
		if !ok {
			continue
		}
		if !isUUIDString(partner) {
			return "", budgetInput{"Ungültige Eingabe."}
		}
		v, err := budgetField(r, key, budgetMoneyMax)
		if err != nil {
			return "", err
		}
		firms[partner] = v
	}
	added, addedPlan := strings.TrimSpace(r.PostForm.Get("new_firm")), (*int64)(nil)
	if added != "" || strings.TrimSpace(r.PostForm.Get("new_firm_plan")) != "" {
		v, err := budgetField(r, "new_firm_plan", budgetMoneyMax)
		if err != nil {
			return "", err
		}
		if !isUUIDString(added) || v == nil {
			return "", budgetInput{"Für eine neue Fremdfirma bitte Firma und Plan angeben."}
		}
		addedPlan = v
		firms[added] = addedPlan
	}
	type field struct {
		name, column string
		max          int64
	}
	var cols []string
	args := []any{id, uid}
	for _, f := range []field{{"material", "material_plan", budgetMoneyMax}, {"labor", "labor_plan", budgetMoneyMax},
		{"hours", "labor_hours", budgetHoursMax}, {"other", "other_plan", budgetMoneyMax}} {
		if !r.PostForm.Has(f.name) {
			continue
		}
		v, err := budgetField(r, f.name, f.max)
		if err != nil {
			return "", err
		}
		args = append(args, decimalArg(v))
		cols = append(cols, f.column)
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	names, vals, sets := "", "", ""
	for i, col := range cols {
		names += ", " + col
		vals += fmt.Sprintf(", $%d::text::numeric", i+3)
		sets += ", " + col + " = EXCLUDED." + col
	}
	if _, err := tx.Exec(ctx, `INSERT INTO project_budgets (project_id, updated_by`+names+`) VALUES ($1::uuid, $2::uuid`+vals+`)
		ON CONFLICT (project_id) DO UPDATE SET updated_by = EXCLUDED.updated_by, updated_at = now()`+sets, args...); err != nil {
		return "", err
	}
	for partner, v := range firms {
		if v == nil {
			_, err = tx.Exec(ctx, `DELETE FROM project_budget_firms WHERE project_id = $1::uuid AND partner_id = $2::uuid`, id, partner)
		} else {
			var tag interface{ RowsAffected() int64 }
			tag, err = tx.Exec(ctx, `INSERT INTO project_budget_firms (project_id, partner_id, plan)
				SELECT $1::uuid, p.id, $3::text::numeric FROM business_partners p WHERE p.id = $2::uuid
				ON CONFLICT (project_id, partner_id) DO UPDATE SET plan = EXCLUDED.plan`, id, partner, centsDecimal(*v))
			if err == nil && tag.RowsAffected() == 0 {
				return "", budgetInput{"Firma nicht gefunden."}
			}
		}
		if err != nil {
			return "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	h.addHistory(ctx, "project", id, "update", "budget", "", "", "Budgetplan geändert", uid)
	return "Gespeichert", nil
}

func (h *Handler) budgetAddCost(r *http.Request, id, uid string) (string, error) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		return "", budgetInput{"Ungültige Eingabe."}
	}
	kind, partner := r.PostForm.Get("kind"), strings.TrimSpace(r.PostForm.Get("partner_id"))
	note := strings.TrimSpace(r.PostForm.Get("note"))
	amount, err := budgetField(r, "amount", budgetMoneyMax)
	if err != nil {
		return "", err
	}
	day, derr := time.Parse(dayISO, r.PostForm.Get("date"))
	switch {
	case kind != budgetExternal && kind != budgetOther:
		return "", budgetInput{"Ungültige Eingabe."}
	case kind == budgetExternal && !isUUIDString(partner):
		return "", budgetInput{"Bei Fremdfirmen bitte die Firma wählen."}
	case amount == nil || *amount == 0:
		return "", budgetInput{"Bitte den Betrag eingeben."}
	case derr != nil || day.Year() < 2000 || day.Year() > 2100:
		return "", budgetInput{"Bitte das Datum eingeben."}
	case len([]rune(note)) > 500:
		return "", budgetInput{"Die Notiz ist zu lang (höchstens 500 Zeichen)."}
	}
	if kind == budgetOther {
		partner = ""
	}
	tag, err := h.db.Exec(ctx, `INSERT INTO project_budget_costs (project_id, kind, partner_id, cost_date, amount, note, created_by)
		SELECT $1::uuid, $2::text, NULLIF($3, '')::uuid, $4::date, $5::text::numeric, $6::text, $7::uuid
		WHERE $3 = '' OR EXISTS (SELECT 1 FROM business_partners WHERE id = NULLIF($3, '')::uuid)`,
		id, kind, partner, day, centsDecimal(*amount), note, uid)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return "", budgetInput{"Firma nicht gefunden."}
	}
	h.addHistory(ctx, "project", id, "update", "budget", "", "", "Kosten im Budget erfasst", uid)
	return "Kosten erfasst", nil
}

func (h *Handler) budgetRemoveCost(r *http.Request, id, uid string) (string, error) {
	ctx := r.Context()
	cost := chi.URLParam(r, "cost")
	if !isUUIDString(cost) {
		return "", budgetInput{"Ungültige Eingabe."}
	}
	tag, err := h.db.Exec(ctx, `UPDATE project_budget_costs SET removed_at = now(), removed_by = $3::uuid
		WHERE id = $1::uuid AND project_id = $2::uuid AND removed_at IS NULL`, cost, id, uid)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return "", budgetInput{"Inzwischen geändert – bitte neu laden"}
	}
	h.addHistory(ctx, "project", id, "update", "budget", "", "", "Kosten im Budget gestrichen", uid)
	return "Kosten gestrichen", nil
}

// ── Widgets ──

// budgetBadge: kurzer Stand „112 %“ bzw. „unvollständig“.
func budgetBadge(lang, level string, pct int) (string, string) {
	s := budgetLevels[level]
	text := strconv.Itoa(pct) + " %"
	if pct < 0 || level == "open" {
		text = tr(lang, s.Text)
	}
	return text, s.Class
}

// loadListBudget: Widget „Budget über Plan“ – offene Projekte ab 80 %, rote zuerst.
func loadListBudget(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permBudgetView)
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	rows, err := h.db.Query(ctx, `SELECT p.id::text, p.number, p.name, p.status::text FROM projects p
		WHERE p.status <> 'completed' AND (EXISTS (SELECT 1 FROM project_budgets b WHERE b.project_id = p.id)
			OR EXISTS (SELECT 1 FROM project_budget_firms f WHERE f.project_id = p.id)) ORDER BY p.number`)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (p overhaulRec, err error) {
		err = row.Scan(&p.ID, &p.Number, &p.Title, &p.Status)
		return
	})
	if err != nil {
		return nil, err
	}
	lang := ctxLang(ctx)
	type entry struct {
		it        listItem
		rank, pct int
	}
	var list []entry
	for _, p := range all { // ohne LIMIT: erst die Rechte, dann kürzen
		if !h.budgetSees(r, p.ID) {
			continue
		}
		c, err := h.loadBudget(r, p.ID)
		if err != nil {
			return nil, err
		}
		level, pct := c.worst()
		if level != "warn" && level != "over" {
			continue
		}
		total := c.totalRow()
		sub := tr(lang, projectStatusLabel(p.Status))
		if total.Plan != nil {
			sub = joinSub(sub, formatCents(total.Ist)+" / "+formatCents(*total.Plan))
		}
		it := listItem{Icon: recordIcon("project"), Title: overhaulLabel(overhaulProject, p), Sub: sub, URL: "/projects/" + p.ID + "?tab=budget"}
		it.Badge, it.BadgeClass = budgetBadge(lang, level, pct)
		list = append(list, entry{it, budgetRank[level], pct})
	}
	slices.SortStableFunc(list, func(a, b entry) int {
		if a.rank != b.rank {
			return b.rank - a.rank
		}
		return b.pct - a.pct
	})
	var out []listItem
	for _, e := range list[:min(len(list), widgetRows)] {
		out = append(out, e.it)
	}
	return out, nil
}

// budgetLight: Ampel eines Projekts für das Widget „Generalüberholungen“ ("" = kein Recht oder kein Plan).
func (h *Handler) budgetLight(r *http.Request, lang, id string) string {
	if !h.budgetSees(r, id) {
		return ""
	}
	c, err := h.loadBudget(r, id)
	if err != nil {
		componentLog("budget").Warn().Err(err).Str("projekt", id).Msg("ampel laden")
		return ""
	}
	level, pct := c.worst()
	if !c.planned() || level == "" {
		return ""
	}
	color := map[string]string{"ok": "grün", "warn": "gelb", "over": "rot", "open": "unvollständig"}[level]
	s := tr(lang, "Budget") + " " + tr(lang, color)
	if pct >= 0 && level != "open" {
		s += " " + strconv.Itoa(pct) + " %"
	}
	return s
}
