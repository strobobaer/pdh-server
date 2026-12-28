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
//     Rückgaben zählen mit dem mittleren Entnahmepreis desselben Teils im Projekt (die Lagerbuchung bleibt).
//
// Arbeitszeit wird mit dem Stundensatz bewertet, der am Ortstag des Buchungsbeginns galt
// (cost_center_rates). Reiter und Widgets rechnen mit denselben Abfragen (budgetTimeFrom,
// budgetMaterialCTE): der Reiter Zeile für Zeile, die Widgets gebündelt über alle Projekte.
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
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
)

const (
	permBudgetView = "projects.budget_view"
	permBudgetEdit = "projects.budget_edit"

	budgetRowsShown  = 200            // Einzelbuchungen je Liste; der Rest steht als Summe darunter
	budgetParseMax   = 99999999999999 // numeric(14,2) in Cent
	budgetMoneyMax   = 99999999999    // je Eingabe 999.999.999,99 € – so läuft auch keine Summe über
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
	if err != nil || v > budgetParseMax {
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

// budgetPctHigher: ist a der höhere Anteil? -1 (Plan 0 und trotzdem Kosten) steht über allen.
func budgetPctHigher(a, b int) bool {
	if a < 0 || b < 0 {
		return a < 0 && b >= 0
	}
	return a > b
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
// Datensatz braucht die Summe kein eigenes Leserecht für die Aufgabe. s = roleScope der Anfrage.
func (h *Handler) budgetTaskSees(r *http.Request, s *deptScope, id string) bool {
	u := getUser(r)
	if u == nil || h.recordLocked(r.Context(), u.ID, string(u.Role), "task", id) {
		return false
	}
	if s != nil && !h.recordInScope(r.Context(), s, "task", id) {
		return false
	}
	return u.Role.Base() != users.RoleAdmin || !h.adminHomeRecordBlocked(r.Context(), u.ID, string(u.Role), "task", id)
}

// budgetTaskReadable: darf die Person die Aufgabe selbst ansehen (wie bei der Wartung in overhaulSees)?
// Nur dann steht ihr Titel an einer Buchung; der Betrag zählt unabhängig davon.
func (h *Handler) budgetTaskReadable(r *http.Request, id string) bool {
	if !h.canViewRec(r, "task", id) {
		return false
	}
	for _, p := range apiWorkViewPerms["task"] {
		if h.mayOnRecord(r, p, "task", id) {
			return true
		}
	}
	return h.recordInvolved(r.Context(), getUser(r).ID, "task", id)
}

// ── Rechnen ──

type budgetTime struct {
	At                time.Time
	Min               int
	Cents             *int64 // nil = ohne Stundensatz
	Person, Text, Ref string
	RefTitle, RefID   string
	UserID            string // wer gebucht hat
	Visible           bool   // Einzelzeile darf gezeigt werden
}

type budgetMaterial struct {
	At                    time.Time
	Part, Unit, Qty, User string
	Cents                 *int64 // nil = ohne Preis
	Ref, RefTitle, TaskID string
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
	Stand                            string // Fassung des Plans ("" = noch keiner), gegen gleichzeitiges Ändern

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
		if row.Plan == nil || budgetRank[level] > budgetRank[row.Level] || (level == row.Level && budgetPctHigher(pct, row.Pct)) {
			row.Pct = pct
		}
		row.Level = budgetWorst(row.Level, level)
	}
	return row
}

// unrated: gebuchte Stunden ohne Stundensatz – der Hinweis steht neben der Ampel.
func (c *budgetCalc) unrated() bool { return c.RatedMin < c.Minutes }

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
		case row.Level == level && budgetPctHigher(row.Pct, pct):
			pct = row.Pct
		}
	}
	return level, pct
}

// planned: hat das Projekt überhaupt einen Plan?
func (c *budgetCalc) planned() bool {
	return c.totalRow().Plan != nil || c.PlanHours != nil
}

// budgetTargets: was je Projekt zählt (parallele Listen für unnest in den Abfragen). stamps: Ablage des
// Datensatzes, als seine Rechte geprüft wurden (budgetStampSQL; Projektbuchungen "").
type budgetTargets struct{ projects, kinds, refs, stamps []string }

func (t *budgetTargets) add(project, kind, ref, stamp string) {
	t.projects, t.kinds, t.refs, t.stamps = append(t.projects, project), append(t.kinds, kind), append(t.refs, ref), append(t.stamps, stamp)
}

// budgetStampSQL: wovon die Sicht auf eine Aufgabe oder Wartung x abhängt (Anlage und Abteilungen).
// Als Liste, damit ein leeres Feld nicht an die Stelle eines anderen rückt.
const budgetStampSQL = `jsonb_build_array(x.infrastructure_id, to_jsonb(x)->>'department_id',
	(SELECT to_jsonb(i)->>'department_id' FROM infrastructure i WHERE i.id = x.infrastructure_id))::text`

// budgetStill: behält nur Ziele, die im Stand der Abfrage noch so liegen wie bei der Rechteprüfung.
func budgetStill(ctx context.Context, tx pgx.Tx, t budgetTargets, calcs map[string]*budgetCalc) (budgetTargets, error) {
	var out budgetTargets
	rows, err := tx.Query(ctx, `SELECT CASE tg.kind
			WHEN 'task' THEN (SELECT `+budgetStampSQL+` FROM tasks x WHERE x.id = tg.ref_id AND x.project_id = tg.project_id)
			WHEN 'maintenance' THEN (SELECT `+budgetStampSQL+` FROM maintenance_tasks x
				JOIN projects pr ON pr.overhaul_task_id = x.id AND pr.id = tg.project_id WHERE x.id = tg.ref_id)
			ELSE '' END
		FROM unnest($1::uuid[], $2::text[], $3::uuid[]) WITH ORDINALITY AS tg(project_id, kind, ref_id, n) ORDER BY tg.n`,
		t.projects, t.kinds, t.refs)
	if err != nil {
		return out, err
	}
	now, err := pgx.CollectRows(rows, pgx.RowTo[*string])
	if err != nil {
		return out, err
	}
	for i, stamp := range now {
		switch {
		case stamp != nil && *stamp == t.stamps[i]:
			out.add(t.projects[i], t.kinds[i], t.refs[i], t.stamps[i])
		case t.kinds[i] == "maintenance":
			calcs[t.projects[i]].HiddenMaint = true
		}
	}
	return out, nil
}

const budgetTargetsSQL = `unnest($1::uuid[], $2::text[], $3::uuid[]) AS tg(project_id, kind, ref_id)`

// budgetAfterPrepare: Testhaken zwischen Rechteprüfung und Rechnen.
var budgetAfterPrepare = func() {}

// budgetPrepare: Ziele aller Projekte – erst die Rechte, dann rechnen. Gemeinsames wird nur einmal geladen.
func (h *Handler) budgetPrepare(r *http.Request, ids []string) (map[string]*budgetCalc, budgetTargets, error) {
	ctx := r.Context()
	var t budgetTargets
	if h.db == nil || getUser(r) == nil {
		return nil, t, errors.New("keine Datenbank")
	}
	calcs := map[string]*budgetCalc{}
	for _, id := range ids {
		calcs[id] = &budgetCalc{}
		t.add(id, "project", id, "")
	}
	rows, err := h.db.Query(ctx, `SELECT pr.id::text, x.id::text, `+budgetStampSQL+` FROM projects pr
		JOIN maintenance_tasks x ON x.id = pr.overhaul_task_id WHERE pr.id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, t, err
	}
	peers, err := pgx.CollectRows(rows, budgetPair)
	if err != nil {
		return nil, t, err
	}
	for _, p := range peers {
		if h.overhaulSees(r, overhaulMaint, p[1]) {
			t.add(p[0], "maintenance", p[1], p[2])
		} else if c := calcs[p[0]]; c != nil {
			c.HiddenMaint = true
		}
	}
	rows, err = h.db.Query(ctx, `SELECT x.project_id::text, x.id::text, `+budgetStampSQL+` FROM tasks x WHERE x.project_id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, t, err
	}
	tasks, err := pgx.CollectRows(rows, budgetPair)
	if err != nil {
		return nil, t, err
	}
	scope := h.requestRoleScope(r) // ohne Ansichtsrecht: die Summe zählt jede Aufgabe des Projekts
	for _, task := range tasks {
		if h.budgetTaskSees(r, scope, task[1]) {
			t.add(task[0], "task", task[1], task[2])
		}
	}
	budgetAfterPrepare()
	return calcs, t, nil
}

func budgetPair(row pgx.CollectableRow) (p [3]string, err error) {
	err = row.Scan(&p[0], &p[1], &p[2])
	return
}

// budgetRead: alle Abfragen in einem Stand der Datenbank.
func (h *Handler) budgetRead(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := h.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	return fn(tx)
}

// loadBudget: Plan und Ist mit den Einzelbuchungen (Reiter). Die Sicht auf das Projekt prüft der Aufrufer.
func (h *Handler) loadBudget(r *http.Request, id string) (*budgetCalc, error) {
	ctx := r.Context()
	calcs, targets, err := h.budgetPrepare(r, []string{id})
	if err != nil {
		return nil, err
	}
	c, u := calcs[id], getUser(r)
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
	err = h.budgetRead(ctx, func(tx pgx.Tx) error {
		if err := budgetPlanLoad(ctx, tx, calcs); err != nil {
			return err
		}
		if err := budgetCostList(ctx, tx, id, c); err != nil {
			return err
		}
		targets, err := budgetStill(ctx, tx, targets, calcs)
		if err != nil {
			return err
		}
		if err := budgetTimeLoad(ctx, tx, tf, targets, c); err != nil {
			return fmt.Errorf("zeiten: %w", err)
		}
		if err := budgetMaterialLoad(ctx, tx, mf, u.ID, targets, c); err != nil {
			return fmt.Errorf("material: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	readable := map[string]bool{}
	title := func(task, title string) string {
		ok, seen := readable[task]
		if !seen {
			ok = task != "" && h.budgetTaskReadable(r, task)
			readable[task] = ok
		}
		if !ok {
			return ""
		}
		return title
	}
	var foreign []timeRecRef
	for _, t := range c.Time {
		if t.UserID != u.ID {
			foreign = append(foreign, timeRecRef{t.Ref, t.RefID})
		}
	}
	hidden := h.hiddenTimeRefs(r, foreign)
	for i, t := range c.Time {
		if t.Ref == "task" {
			c.Time[i].RefTitle = title(t.RefID, t.RefTitle)
		}
		if t.UserID != u.ID && hidden[timeRecRef{t.Ref, t.RefID}] { // Text = Titel des Vorgangs
			c.Time[i].Text, c.Time[i].RefTitle = tr(h.requestLang(r), msgForeignRecord), ""
		}
	}
	for i, m := range c.Materials {
		c.Materials[i].RefTitle = title(m.TaskID, m.RefTitle)
	}
	return c, nil
}

// budgetSums: Summen ohne Einzelbuchungen für die Widgets. Scheitert das Bündel, wird je Projekt gerechnet;
// was dann noch scheitert, fehlt in der Antwort (protokolliert, der Aufrufer kennzeichnet es).
func (h *Handler) budgetSums(r *http.Request, ids []string) map[string]*budgetCalc {
	if len(ids) == 0 {
		return nil
	}
	calcs, err := h.budgetSumBatch(r, ids)
	if err == nil {
		return calcs
	}
	if len(ids) == 1 {
		componentLog("budget").Error().Err(err).Str("projekt", ids[0]).Msg("budget summen")
		return nil
	}
	out := map[string]*budgetCalc{}
	for _, id := range ids {
		if c := h.budgetSums(r, []string{id})[id]; c != nil {
			out[id] = c
		}
	}
	return out
}

func (h *Handler) budgetSumBatch(r *http.Request, ids []string) (map[string]*budgetCalc, error) {
	ctx := r.Context()
	calcs, t, err := h.budgetPrepare(r, ids)
	if err != nil {
		return nil, err
	}
	err = h.budgetRead(ctx, func(tx pgx.Tx) error {
		if err := budgetPlanLoad(ctx, tx, calcs); err != nil {
			return err
		}
		t, err := budgetStill(ctx, tx, t, calcs)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT tg.project_id::text, sum(te.duration_min)::int,
				COALESCE(sum(te.duration_min) FILTER (WHERE k.rate IS NOT NULL), 0)::int, COALESCE(sum(`+budgetTimeCents+`), 0)::bigint
			`+budgetTimeFrom()+` GROUP BY 1`, t.projects, t.kinds, t.refs, workLocation.String())
		if err != nil {
			return fmt.Errorf("zeiten: %w", err)
		}
		var id string
		var min, rated int
		var cents int64
		if _, err := pgx.ForEachRow(rows, []any{&id, &min, &rated, &cents}, func() error {
			calcs[id].Minutes, calcs[id].RatedMin, calcs[id].Labor = min, rated, cents
			return nil
		}); err != nil {
			return fmt.Errorf("zeiten: %w", err)
		}
		rows, err = tx.Query(ctx, budgetMaterialCTE+` SELECT project_id::text, COALESCE(sum(`+centsCol("amount")+`), 0)::bigint,
				count(*) FILTER (WHERE amount IS NULL)::int FROM val GROUP BY 1`, t.projects, t.kinds, t.refs)
		if err != nil {
			return fmt.Errorf("material: %w", err)
		}
		var unpriced int
		if _, err := pgx.ForEachRow(rows, []any{&id, &cents, &unpriced}, func() error {
			calcs[id].Material, calcs[id].Unpriced = cents, unpriced
			return nil
		}); err != nil {
			return fmt.Errorf("material: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return calcs, nil
}

// centsCol: numeric-Spalte als ganze Hundertstel.
func centsCol(expr string) string { return "round((" + expr + ") * 100)::bigint" }

// budgetPlanLoad: Plan, Firmen und die Summen der von Hand erfassten Kosten aller Projekte in calcs.
func budgetPlanLoad(ctx context.Context, tx pgx.Tx, calcs map[string]*budgetCalc) error {
	ids := make([]string, 0, len(calcs))
	for id := range calcs {
		ids = append(ids, id)
	}
	var id string
	var material, labor, hours, other *int64
	var stand string
	rows, err := tx.Query(ctx, `SELECT project_id::text, `+centsCol("material_plan")+`, `+centsCol("labor_plan")+`, `+centsCol("labor_hours")+`, `+centsCol("other_plan")+`,
		`+budgetStandSQL+` FROM project_budgets WHERE project_id = ANY($1::uuid[])`, ids)
	if err != nil {
		return err
	}
	if _, err := pgx.ForEachRow(rows, []any{&id, &material, &labor, &hours, &other, &stand}, func() error {
		c := calcs[id]
		// eigene Zeiger je Zeile: ForEachRow verwendet die Variablen weiter
		c.PlanMaterial, c.PlanLabor, c.PlanHours, c.PlanOther, c.Stand = budgetCopy(material), budgetCopy(labor), budgetCopy(hours), budgetCopy(other), stand
		return nil
	}); err != nil {
		return err
	}
	rows, err = tx.Query(ctx, `SELECT x.project_id::text, p.id::text, p.name, `+centsCol("f.plan")+`, COALESCE(`+centsCol("k.ist")+`, 0)
		FROM (SELECT project_id, partner_id FROM project_budget_firms WHERE project_id = ANY($1::uuid[])
		      UNION SELECT project_id, partner_id FROM project_budget_costs WHERE project_id = ANY($1::uuid[]) AND kind = 'external' AND removed_at IS NULL) x
		JOIN business_partners p ON p.id = x.partner_id
		LEFT JOIN project_budget_firms f ON f.project_id = x.project_id AND f.partner_id = x.partner_id
		LEFT JOIN LATERAL (SELECT sum(amount) AS ist FROM project_budget_costs
			WHERE project_id = x.project_id AND kind = 'external' AND removed_at IS NULL AND partner_id = x.partner_id) k ON true
		ORDER BY lower(p.name), p.id`, ids)
	if err != nil {
		return err
	}
	var f budgetFirm
	var plan *int64
	if _, err := pgx.ForEachRow(rows, []any{&id, &f.ID, &f.Name, &plan, &f.Ist}, func() error {
		f.Plan = budgetCopy(plan)
		calcs[id].Firms = append(calcs[id].Firms, f)
		return nil
	}); err != nil {
		return err
	}
	var kind string
	var sum int64
	rows, err = tx.Query(ctx, `SELECT project_id::text, kind, `+centsCol("sum(amount)")+` FROM project_budget_costs
		WHERE project_id = ANY($1::uuid[]) AND removed_at IS NULL GROUP BY 1, 2`, ids)
	if err != nil {
		return err
	}
	_, err = pgx.ForEachRow(rows, []any{&id, &kind, &sum}, func() error {
		if kind == budgetExternal {
			calcs[id].External = sum
		} else {
			calcs[id].Other = sum
		}
		return nil
	})
	return err
}

func budgetCopy(v *int64) *int64 {
	if v == nil {
		return nil
	}
	x := *v
	return &x
}

// budgetStandSQL: Fassung des Plans als Zahl, unabhängig von der Zeitzone der Verbindung.
const budgetStandSQL = `(extract(epoch FROM updated_at) * 1000000)::bigint::text`

// budgetCostList: die von Hand erfassten Kosten für die Liste.
func budgetCostList(ctx context.Context, tx pgx.Tx, id string, c *budgetCalc) error {
	rows, err := tx.Query(ctx, `SELECT k.id::text, k.kind, COALESCE(k.partner_id::text, ''), COALESCE(p.name, ''), k.note,
			COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''), k.cost_date, `+centsCol("k.amount")+`
		FROM project_budget_costs k
		LEFT JOIN business_partners p ON p.id = k.partner_id
		LEFT JOIN users u ON u.id = k.created_by
		WHERE k.project_id = $1::uuid AND k.removed_at IS NULL ORDER BY k.cost_date DESC, k.created_at DESC`, id)
	if err != nil {
		return err
	}
	c.Costs, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (k budgetCost, err error) {
		err = row.Scan(&k.ID, &k.Kind, &k.PartnerID, &k.Partner, &k.Note, &k.By, &k.Date, &k.Cents)
		return
	})
	return err
}

// budgetTimeCents: Betrag je Buchung, je Buchung gerundet.
var budgetTimeCents = centsCol("round(te.duration_min * k.rate / 60, 2)")

// budgetRateSQL: Satz einer Kostenstelle (Ausdruck id) am Tag der Buchung.
func budgetRateSQL(id string) string {
	return `(SELECT cr.rate FROM cost_center_rates cr WHERE cr.cost_center_id = ` + id + ` AND cr.removed_at IS NULL
		AND cr.valid_from <= (te.started_at AT TIME ZONE $4::text)::date ORDER BY cr.valid_from DESC LIMIT 1)`
}

// budgetTimeFrom: die Zeitbuchungen der Ziele mit ihrem Satz k.rate ($1–$3 Ziele, $4 Zeitzone). Kostenstelle
// der Buchung (timeCostCenterSQL, sonst die des Projekts); eine Unterstelle ohne eigenen Satz an diesem Tag
// nimmt den ihrer Hauptkostenstelle.
func budgetTimeFrom() string {
	return `FROM ` + timeTargetJoined + `
		JOIN ` + budgetTargetsSQL + ` ON te.ref_id = tg.ref_id AND te.ref_type::text = tg.kind
		LEFT JOIN LATERAL (SELECT COALESCE(` + budgetRateSQL("cc.id") + `, ` + budgetRateSQL("cc.parent_id") + `) AS rate FROM cost_centers cc
			WHERE cc.id = COALESCE(` + timeCostCenterSQL + `, (SELECT pr.cost_center_id FROM projects pr WHERE pr.id = tg.project_id))) k ON true
		WHERE ` + timeTargetDoneSQL
}

func budgetTimeLoad(ctx context.Context, tx pgx.Tx, f timeFilter, t budgetTargets, c *budgetCalc) error {
	args := []any{t.projects, t.kinds, t.refs, workLocation.String()}
	vis := "TRUE"
	if conds := f.conds("te", &args, true); len(conds) > 0 {
		vis = "(" + strings.Join(conds, " AND ") + ")"
	}
	rows, err := tx.Query(ctx, `SELECT te.started_at, te.duration_min, `+budgetTimeCents+`,
			TRIM(u.first_name || ' ' || u.last_name), COALESCE(te.description, ''), te.ref_type::text,
			COALESCE(CASE te.ref_type::text WHEN 'task' THEN (SELECT x.title FROM tasks x WHERE x.id = te.ref_id) END, ''),
			COALESCE(`+vis+`, false), te.ref_id::text, te.user_id::text
		`+budgetTimeFrom()+`
		ORDER BY te.started_at DESC, te.id DESC`, args...)
	if err != nil {
		return err
	}
	if c.Time, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (t budgetTime, err error) {
		err = row.Scan(&t.At, &t.Min, &t.Cents, &t.Person, &t.Text, &t.Ref, &t.RefTitle, &t.Visible, &t.RefID, &t.UserID)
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

// budgetMaterialCTE: Verbrauch der Ziele ($1–$3) als val(project_id, id, qty, amount; amount NULL = ohne
// Preis). Jede Bewegung zählt je Projekt einmal. Ein Storno zählt wie sein Original. Rückgaben ('in') zählen
// mit dem mittleren Preis der nicht stornierten Entnahmen desselben Teils im Projekt – sonst würde das Ist
// nach einer Preisänderung falsch oder negativ. Die Lagerbuchungen bleiben, wie sie sind.
var budgetMaterialCTE = `WITH tg AS (SELECT * FROM ` + budgetTargetsSQL + `),
	hit AS (SELECT tg.project_id, sm.id FROM tg JOIN stock_movements sm ON sm.maintenance_task_id = tg.ref_id WHERE tg.kind = 'maintenance'
		UNION SELECT tg.project_id, sm.id FROM tg JOIN stock_movements sm ON sm.task_id = tg.ref_id WHERE tg.kind = 'task'),
	mv AS (SELECT hit.project_id, sm.id, sm.part_id, sm.unit_price, ` + consumedSQL + ` AS qty,
			COALESCE(o.type, sm.type)::text AS kind,
			sm.cancels_id IS NULL AND NOT EXISTS (SELECT 1 FROM stock_movements x WHERE x.cancels_id = sm.id) AS live
		FROM hit JOIN stock_movements sm ON sm.id = hit.id
		LEFT JOIN stock_movements o ON o.id = sm.cancels_id
		WHERE sm.type::text IN ` + consumedTypesSQL + `),
	mid AS (SELECT project_id, part_id, count(*) AS n,
			sum(qty) FILTER (WHERE unit_price IS NOT NULL) AS q, sum(qty * unit_price) FILTER (WHERE unit_price IS NOT NULL) AS v
		FROM mv WHERE live AND kind IN ('out', 'consume') GROUP BY 1, 2),
	val AS (SELECT mv.project_id, mv.id, mv.qty,
			CASE WHEN mv.kind = 'in' AND mid.n > 0 THEN CASE WHEN mid.q > 0 THEN round(mv.qty * mid.v / mid.q, 2) END
			ELSE round(mv.qty * mv.unit_price, 2) END AS amount
		FROM mv LEFT JOIN mid USING (project_id, part_id))`

func budgetMaterialLoad(ctx context.Context, tx pgx.Tx, mf movesFilter, uid string, t budgetTargets, c *budgetCalc) error {
	// nur Parameter, die das SQL auch nennt – sonst lehnt die Datenbank die Abfrage ab
	args := []any{t.projects, t.kinds, t.refs}
	vis := "TRUE"
	switch {
	case mf.scopeAll:
	case mf.ownOnly:
		args = append(args, uid)
		vis = "sm.created_by = $4::uuid"
	default:
		args = append(args, uid, mf.deps)
		eff := `COALESCE(sm.infrastructure_id, (SELECT x.infrastructure_id FROM maintenance_tasks x WHERE x.id = sm.maintenance_task_id),
			(SELECT x.infrastructure_id FROM tasks x WHERE x.id = sm.task_id))`
		vis = movesSightSQL("sm.created_by", eff, "sm.storage_node_id", 4, 5)
	}
	rows, err := tx.Query(ctx, budgetMaterialCTE+` SELECT sm.created_at, sp.part_number || ' · ' || sp.name, COALESCE(sp.unit, ''), val.qty::float8,
			COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''), `+centsCol("val.amount")+`,
			CASE WHEN EXISTS (SELECT 1 FROM tg WHERE tg.kind = 'maintenance' AND tg.ref_id = sm.maintenance_task_id) THEN 'maintenance' ELSE 'task' END,
			COALESCE((SELECT x.title FROM tasks x WHERE x.id = sm.task_id), ''), COALESCE((`+vis+`), false), COALESCE(sm.task_id::text, '')
		FROM val
		JOIN stock_movements sm ON sm.id = val.id
		JOIN spare_parts sp ON sp.id = sm.part_id
		LEFT JOIN users u ON u.id = sm.created_by
		ORDER BY sm.created_at DESC, sm.id DESC`, args...)
	if err != nil {
		return err
	}
	if c.Materials, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (m budgetMaterial, err error) {
		var qty float64 // Menge nur zur Anzeige, gerechnet wird in der Datenbank
		err = row.Scan(&m.At, &m.Part, &m.Unit, &qty, &m.User, &m.Cents, &m.Ref, &m.RefTitle, &m.Visible, &m.TaskID)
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
	Total, Head         budgetLine
	NoRate              bool // Hinweis neben der Kopf-Ampel
	Stand               string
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
	// Kopf wie die Widgets: die schlimmste Ampel, nicht nur die der Gesamtsumme
	level, pct := c.worst()
	v.Head = budgetLineOf(lang, "", budgetRow{Level: level, Pct: pct})
	v.Stand, v.NoRate = c.Stand, c.unrated()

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
			if title == "" {
				return tr(lang, "Aufgabe")
			}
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

// errBudgetStale: der Plan wurde seit dem Laden des Formulars geändert.
var errBudgetStale = errors.New("plan inzwischen geändert")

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
		case errors.Is(err, errBudgetStale):
			fail(http.StatusConflict, "Der Plan wurde inzwischen geändert. Nicht gespeichert, deine Eingaben bleiben stehen. Bitte die Seite neu laden, vergleichen und erneut speichern.")
			return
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
	if err == nil && v != nil && *v > max && max == budgetMoneyMax {
		return nil, budgetInput{"Der Betrag ist zu groß (höchstens 999.999.999,99 €)."}
	}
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
		if f.name == "hours" && v != nil && *v == 1 { // 0,01 h ist weniger als eine Minute
			return "", budgetInput{"Bitte mindestens 0,02 Stunden eingeben (eine Minute) oder das Feld leer lassen."}
		}
		args = append(args, decimalArg(v))
		cols = append(cols, f.column)
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Gleiche Sperrreihenfolge wie beim Zusammenführen von Firmen (MergeTx): erst die Firmen, dann der Plan.
	partners := slices.Sorted(maps.Keys(firms))
	rows, err := tx.Query(ctx, `SELECT merged_into_id IS NOT NULL FROM business_partners WHERE id = ANY($1::uuid[])
		ORDER BY id FOR KEY SHARE`, partners)
	if err != nil {
		return "", err
	}
	merged, err := pgx.CollectRows(rows, pgx.RowTo[bool])
	if err != nil {
		return "", err
	}
	if slices.Contains(merged, true) {
		return "", errBudgetStale
	}
	// nacheinander je Projekt, dann die Fassung vergleichen: nichts still überschreiben
	var stand string
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('pdh_budget:' || $1, 0))`, id); err != nil {
		return "", err
	}
	err = tx.QueryRow(ctx, `SELECT `+budgetStandSQL+` FROM project_budgets WHERE project_id = $1::uuid FOR UPDATE`, id).Scan(&stand)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if stand != r.PostForm.Get("stand") {
		return "", errBudgetStale
	}
	names, vals, sets := "", "", ""
	for i, col := range cols {
		names += ", " + col
		vals += fmt.Sprintf(", $%d::text::numeric", i+3)
		sets += ", " + col + " = EXCLUDED." + col
	}
	if _, err := tx.Exec(ctx, `INSERT INTO project_budgets (project_id, updated_by`+names+`) VALUES ($1::uuid, $2::uuid`+vals+`)
		ON CONFLICT (project_id) DO UPDATE SET updated_by = EXCLUDED.updated_by, updated_at = clock_timestamp()`+sets, args...); err != nil {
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

// loadListBudget: Widget „Budget über Plan“ – offene Projekte ab 80 %, rote zuerst. Was sich nicht rechnen
// lässt, steht gekennzeichnet oben.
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
	var seen []overhaulRec
	var ids []string
	for _, p := range all { // ohne LIMIT: erst die Rechte, dann kürzen
		if h.budgetSees(r, p.ID) {
			seen, ids = append(seen, p), append(ids, p.ID)
		}
	}
	sums := h.budgetSums(r, ids)
	lang := ctxLang(ctx)
	type entry struct {
		it        listItem
		rank, pct int
	}
	var list []entry
	for _, p := range seen {
		it := listItem{Icon: recordIcon("project"), Title: overhaulLabel(overhaulProject, p), URL: "/projects/" + p.ID + "?tab=budget"}
		sub := tr(lang, projectStatusLabel(p.Status))
		c := sums[p.ID]
		if c == nil {
			it.Sub = joinSub(sub, tr(lang, "Budget konnte nicht berechnet werden"))
			it.Badge, it.BadgeClass = "?", "b-gray"
			list = append(list, entry{it, len(budgetRank), 0})
			continue
		}
		level, pct := c.worst()
		if level != "warn" && level != "over" {
			continue
		}
		if total := c.totalRow(); total.Plan != nil {
			sub = joinSub(sub, formatCents(total.Ist)+" / "+formatCents(*total.Plan))
		}
		if c.unrated() {
			sub = joinSub(sub, tr(lang, "Stundensatz fehlt"))
		}
		it.Sub = sub
		it.Badge, it.BadgeClass = budgetBadge(lang, level, pct)
		list = append(list, entry{it, budgetRank[level], pct})
	}
	slices.SortStableFunc(list, func(a, b entry) int {
		switch {
		case a.rank != b.rank:
			return b.rank - a.rank
		case budgetPctHigher(a.pct, b.pct):
			return -1
		case budgetPctHigher(b.pct, a.pct):
			return 1
		}
		return 0
	})
	var out []listItem
	for _, e := range list[:min(len(list), widgetRows)] {
		out = append(out, e.it)
	}
	return out, nil
}

// budgetLights: Ampeln für das Widget „Generalüberholungen“, gebündelt. Ohne Recht oder Plan fehlt der Eintrag.
func (h *Handler) budgetLights(r *http.Request, lang string, ids []string) map[string]string {
	var seen []string
	for _, id := range ids {
		if h.budgetSees(r, id) {
			seen = append(seen, id)
		}
	}
	sums := h.budgetSums(r, seen)
	out := map[string]string{}
	color := map[string]string{"ok": "grün", "warn": "gelb", "over": "rot", "open": "unvollständig"}
	for _, id := range seen {
		c := sums[id]
		if c == nil {
			out[id] = tr(lang, "Budget konnte nicht berechnet werden")
			continue
		}
		level, pct := c.worst()
		if !c.planned() || level == "" {
			continue
		}
		s := tr(lang, "Budget") + " " + tr(lang, color[level])
		if pct >= 0 && level != "open" {
			s += " " + strconv.Itoa(pct) + " %"
		}
		if c.unrated() {
			s += " · " + tr(lang, "Stundensatz fehlt")
		}
		out[id] = s
	}
	return out
}
