package web

import (
	"context"
	"fmt"
	"math/big"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
)

// Werkzeugauswertung: Laden (Paket 6). Geladen wird der ganze Verlauf der sichtbaren Werkzeuge und Kleinteile; Zeitraum, Anlage und
// Gruppen wendet tooling.Stats an, denn Standzeit und Lebensdauer reichen über den Zeitraum hinaus.

// toolingStatFilter: Filter und Gruppierung aus der Adresse.
type toolingStatFilter struct {
	Period                   chamberPeriod
	By                       string // hersteller, typ, art, anlage
	Kind, Maker, Model, Dept string
	Infra, Place             string
	under                    map[string]bool // Anlage samt Unteranlagen; nil = alle
	depts                    []string        // Abteilung samt Unterabteilungen; nil = alle
	noCosts                  bool            // Widget: Kosten und Schärfzeit nicht laden
}

// toolingStatNames: Beschriftungen zu den Kennungen.
type toolingStatNames struct {
	Kinds, Units, Makers, Reasons map[string]string
	Models                        map[string]string // zum Schlüssel der Gruppe „typ“
	kindAt, unitAt                map[string]int    // Reihenfolge
}

func toolingStatMap(list []partnerOption) (names map[string]string, at map[string]int) {
	names, at = map[string]string{}, map[string]int{}
	for i, o := range list {
		names[o.Value], at[o.Value] = o.Label, i
	}
	return names, at
}

// toolingStatLoad lädt alles, was die Person sehen darf, und rechnet.
func (h *Handler) toolingStatLoad(r *http.Request, sight stockScope, places toolingPlaces, f toolingStatFilter) (tooling.StatsOut, toolingStatNames, error) {
	var names toolingStatNames
	in := tooling.StatsIn{From: f.Period.From, To: f.Period.end(), Units: map[string][]string{}, GroupOf: toolingStatGroup(f.By)}
	if h.db == nil || sight.None() {
		return tooling.StatsOut{}, names, nil
	}
	if f.under != nil || f.Place != "" {
		in.Match = func(infra, place string) bool {
			return (f.under == nil || f.under[infra]) && (f.Place == "" || f.Place == place)
		}
	}
	ctx := r.Context()
	for _, step := range []func() error{
		func() error { return h.toolingStatNamesLoad(ctx, &names, in.Units) },
		func() error { return h.toolingStatItems(r, sight, f, &in) },
		func() error { return h.toolingStatParts(r, places, f, &in) },
	} {
		if err := step(); err != nil {
			return tooling.StatsOut{}, names, err
		}
	}
	toolingStatHide(&in, places)
	names.Models = map[string]string{}
	for _, t := range in.Items {
		names.Models[toolingStatGroup("typ")(t, "")] = t.Model
	}
	return tooling.Stats(in), names, nil
}

func (h *Handler) toolingStatNamesLoad(ctx context.Context, n *toolingStatNames, units map[string][]string) error {
	load := func(sql string) ([]partnerOption, error) {
		rows, err := h.db.Query(ctx, sql)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[partnerOption])
	}
	for _, x := range []struct {
		sql   string
		names *map[string]string
		at    *map[string]int
	}{
		{`SELECT id::text, name FROM tooling_kinds ORDER BY sort, lower(name), id`, &n.Kinds, &n.kindAt},
		{`SELECT id::text, COALESCE(NULLIF(short, ''), name) FROM tooling_units ORDER BY sort, lower(name), id`, &n.Units, &n.unitAt},
		{`SELECT id::text, name FROM tooling_reasons`, &n.Reasons, nil},
		{`SELECT id::text, name FROM business_partners WHERE id IN (SELECT manufacturer_id FROM tooling_items)
			OR id IN (SELECT s.manufacturer_id FROM spare_parts s JOIN tooling_parts t ON t.part_id = s.id) ORDER BY lower(name), id`, &n.Makers, nil},
	} {
		list, err := load(x.sql)
		if err != nil {
			return err
		}
		at := map[string]int{}
		if *x.names, at = toolingStatMap(list); x.at != nil {
			*x.at = at
		}
	}
	rows, err := h.db.Query(ctx, `SELECT kind_id::text, unit_id::text FROM tooling_kind_units`)
	if err != nil {
		return err
	}
	var kind, unit string
	_, err = pgx.ForEachRow(rows, []any{&kind, &unit}, func() error {
		units[kind] = append(units[kind], unit)
		return nil
	})
	return err
}

const toolingStatWhere = `($2 = '' OR i.kind_id::text = $2) AND ($3 = '' OR COALESCE(i.manufacturer_id::text, '` + toolingNoMaker + `') = $3)
	AND ($5::uuid[] IS NULL OR i.id IN (SELECT item_id FROM tooling_department WHERE department_id = ANY($5::uuid[])))`

func (h *Handler) toolingStatItems(r *http.Request, sight stockScope, f toolingStatFilter, in *tooling.StatsIn) error {
	ctx := r.Context()
	rows, err := h.db.Query(ctx, `SELECT i.id::text, i.kind_id::text, i.build, COALESCE(i.manufacturer_id::text, ''), TRIM(i.model_text), i.price::float8, i.start_sharpenings
		FROM tooling_items i WHERE `+toolingVisibleSQL("i", 1)+` AND `+toolingStatWhere+` AND ($4 = '' OR strpos(lower(i.model_text), lower($4)) > 0) ORDER BY i.id`,
		sight.Arg(), f.Kind, f.Maker, f.Model, f.depts)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (t tooling.StatItem, err error) {
		return t, row.Scan(&t.ID, &t.Kind, &t.Form, &t.Maker, &t.Model, &t.Price, &t.StartSharpenings)
	})
	if err != nil || len(items) == 0 {
		return err
	}
	ids, at := make([]string, len(items)), map[string]int{}
	for i, t := range items {
		ids[i], at[t.ID] = t.ID, i
	}
	costs, labor := map[string]bool{}, map[string]bool{}
	if !f.noCosts {
		labor = h.toolingPermBatch(r, toolingRef, ids, permToolingLabor)
		if costs, err = h.toolingCostIDs(r, ids); err != nil {
			return err
		}
	}
	rows, err = h.db.Query(ctx, `SELECT item_id::text, unit_id::text, start_value::float8 FROM tooling_item_units WHERE item_id = ANY($1::uuid[]) AND start_value IS NOT NULL`, ids)
	if err != nil {
		return err
	}
	var id, unit string
	var v float64
	if _, err := pgx.ForEachRow(rows, []any{&id, &unit, &v}, func() error {
		t := &items[at[id]]
		if t.Start == nil {
			t.Start = map[string]float64{}
		}
		t.Start[unit] = v
		return nil
	}); err != nil {
		return err
	}
	for i := range items {
		items[i].CostSeen, items[i].LaborSeen = costs[items[i].ID], labor[items[i].ID]
	}
	in.Items = append(in.Items, items...)
	if err := h.toolingStatUses(ctx, `u.item_id`, ids, in); err != nil {
		return err
	}
	return h.toolingStatEvents(ctx, ids, !f.noCosts, in)
}

// toolingStatUses: Einsätze mit ihren Endständen. col ist u.item_id oder u.part_id.
func (h *Handler) toolingStatUses(ctx context.Context, col string, ids []string, in *tooling.StatsIn) error {
	rows, err := h.db.Query(ctx, `SELECT u.id::text, `+col+`::text, u.infrastructure_id::text, u.place_id::text, u.parent_use_id IS NOT NULL, u.started_at, u.ended_at,
			u.unplanned, COALESCE(u.reason_id::text, '') FROM tooling_uses u WHERE `+col+` = ANY($1::uuid[]) AND u.voided_at IS NULL ORDER BY u.started_at, u.id`, ids)
	if err != nil {
		return err
	}
	at, base := map[string]int{}, len(in.Uses)
	var use string
	var u tooling.StatUse
	if _, err := pgx.ForEachRow(rows, []any{&use, &u.Item, &u.Infra, &u.Place, &u.Inside, &u.Start, &u.End, &u.Unplanned, &u.Reason}, func() error {
		at[use] = len(in.Uses)
		x := u
		x.Values = map[string]float64{}
		in.Uses = append(in.Uses, x)
		u.End = nil // sonst zeigt der nächste Einsatz auf denselben Wert
		return nil
	}); err != nil || len(in.Uses) == base {
		return err
	}
	// nur Endstände (tooling.finalValue): Ein Zwischenstand sagt nicht, wie viel es am Ende war
	rows, err = h.db.Query(ctx, `SELECT u.id::text, v.unit_id::text, v.value::float8 FROM tooling_uses u JOIN tooling_use_values v ON v.use_id = u.id AND v.noted_at = u.ended_at
		WHERE `+col+` = ANY($1::uuid[]) AND u.voided_at IS NULL`, ids)
	if err != nil {
		return err
	}
	var unit string
	var v float64
	_, err = pgx.ForEachRow(rows, []any{&use, &unit, &v}, func() error {
		if i, ok := at[use]; ok { // sonst seit der ersten Abfrage dazugekommen
			in.Uses[i].Values[unit] = v
		}
		return nil
	})
	return err
}

func (h *Handler) toolingStatEvents(ctx context.Context, ids []string, work bool, in *tooling.StatsIn) error {
	rows, err := h.db.Query(ctx, `SELECT e.item_id::text, e.action, e.happened_at, e.external, COALESCE(e.reason_id::text, ''), e.cost::float8,
			e.action = 'knives' AND (SELECT COUNT(DISTINCT o.action) FROM (SELECT main_event_id, action FROM tooling_events UNION ALL SELECT main_event_id, action FROM tooling_part_events) o
				WHERE o.main_event_id = e.id AND o.action IN ('load', 'unload')) = 2,
			COALESCE(o.id::text, ''), CASE WHEN o.id IS NOT NULL THEN GREATEST(0, (e.happened_at AT TIME ZONE $2::text)::date
				- ((CASE WHEN o.external THEN o.sent_at ELSE o.created_at END) AT TIME ZONE $2::text)::date) END
		FROM tooling_events e LEFT JOIN tooling_order_items x ON x.end_event_id = e.id LEFT JOIN tooling_orders o ON o.id = x.order_id
		WHERE e.item_id = ANY($1::uuid[]) AND e.undone_at IS NULL AND e.action IN ('sharpened', 'back_blunt', 'retire', 'knives')
		ORDER BY e.happened_at, e.seq`, ids, workLocation.String())
	if err != nil {
		return err
	}
	var e tooling.StatEvent
	var order string
	orders, base := map[int]string{}, len(in.Events)
	if _, err := pgx.ForEachRow(rows, []any{&e.Item, &e.Action, &e.At, &e.External, &e.Reason, &e.Cost, &e.Swap, &order, &e.Days}, func() error {
		x := e
		if x.Order = order != ""; x.Order && !x.External {
			orders[len(in.Events)] = order
		}
		in.Events = append(in.Events, x)
		e.Cost, e.Days = nil, nil
		return nil
	}); err != nil || !work || len(in.Events) == base || len(orders) == 0 {
		return err
	}
	booked, err := h.toolingOrderWork(ctx, orders)
	if err != nil {
		return err
	}
	for i, id := range orders {
		x := &in.Events[i]
		if w := booked[id]; w.min.Minutes > 0 {
			x.Timed, x.Minutes, x.Unrated = true, w.min.share(x.Item), w.unrated
			if slices.Contains(w.min.ids, x.Item) {
				x.Labor = new(big.Rat).Quo(w.euro, big.NewRat(int64(len(w.min.ids)), 1))
			}
		}
	}
	return nil
}

// toolingWork: Zeit eines Schärfauftrags im Haus und ihr Wert in Euro, genau. Die Minuten verteilt toolingOrderRow.share gleich auf
// die Werkzeuge, den Wert teilt die Auswertung genau durch ihre Zahl.
type toolingWork struct {
	min     toolingOrderRow
	euro    *big.Rat
	unrated int
}

// toolingOrderWork: gebuchte Zeit der Aufträge, bewertet wie im Projektbudget (Stundensatz der Kostenstelle am Tag der Buchung), aber
// nicht je Buchung auf Cent gerundet: Sonst weicht die Summe vieler kurzer Buchungen vom Nachrechnen ab.
func (h *Handler) toolingOrderWork(ctx context.Context, orders map[int]string) (map[string]toolingWork, error) {
	var ids []string
	for _, id := range orders {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	out := map[string]toolingWork{}
	rows, err := h.db.Query(ctx, `SELECT order_id::text, array_agg(item_id::text) FROM tooling_order_items WHERE order_id = ANY($1::uuid[]) AND result <> $2 GROUP BY order_id`, ids, tooling.ResUndone)
	if err != nil {
		return nil, err
	}
	var id string
	var items []string
	if _, err := pgx.ForEachRow(rows, []any{&id, &items}, func() error {
		own := slices.Clone(items)
		out[id] = toolingWork{min: toolingOrderRow{ids: own}}
		return nil
	}); err != nil {
		return nil, err
	}
	rate := func(cc string) string { return strings.ReplaceAll(budgetRateSQL(cc), "$4", "$2") }
	rows, err = h.db.Query(ctx, `SELECT o.id::text, SUM(te.duration_min)::int, COALESCE(SUM(te.duration_min * k.rate), 0)::text, COALESCE(SUM(te.duration_min) FILTER (WHERE k.rate IS NULL), 0)::int
		FROM `+timeTargetJoined+` JOIN tooling_orders o ON te.ref_type::text = 'task' AND te.ref_id = o.task_id
		LEFT JOIN LATERAL (SELECT COALESCE(`+rate("cc.id")+`, `+rate("cc.parent_id")+`) AS rate FROM cost_centers cc WHERE cc.id = `+timeCostCenterSQL+`) k ON true
		WHERE o.id = ANY($1::uuid[]) AND `+timeTargetDoneSQL+` GROUP BY o.id`, ids, workLocation.String())
	if err != nil {
		return nil, err
	}
	var min, unrated int
	var sum string // Minuten × Stundensatz; geteilt durch 60 wird erst hier, damit nichts verloren geht
	_, err = pgx.ForEachRow(rows, []any{&id, &min, &sum, &unrated}, func() error {
		euro, ok := new(big.Rat).SetString(sum)
		if !ok {
			return fmt.Errorf("Wert der Arbeitszeit %q", sum)
		}
		w := out[id]
		w.min.Minutes, w.euro, w.unrated = min, euro.Quo(euro, big.NewRat(60, 1)), unrated
		out[id] = w
		return nil
	})
	return out, err
}

// toolingStatParts: Kleinteile als Menge. Ihre Abteilungen sind wie bei den Rechten die der Lagerorte, an denen sie liegen.
func (h *Handler) toolingStatParts(r *http.Request, places toolingPlaces, f toolingStatFilter, in *tooling.StatsIn) error {
	ctx, seen := r.Context(), make([]string, 0, len(places.parts))
	for id := range places.parts {
		seen = append(seen, id)
	}
	if len(seen) == 0 {
		return nil
	}
	rows, err := h.db.Query(ctx, `SELECT s.id::text, t.kind_id::text, COALESCE(s.manufacturer_id::text, ''), s.name FROM tooling_parts t JOIN spare_parts s ON s.id = t.part_id
		WHERE s.id = ANY($1::uuid[]) AND ($2 = '' OR t.kind_id::text = $2) AND ($3 = '' OR COALESCE(s.manufacturer_id::text, '`+toolingNoMaker+`') = $3)
			AND ($4 = '' OR strpos(lower(s.name), lower($4)) > 0)
			AND ($5::uuid[] IS NULL OR s.id IN (SELECT part_id FROM spare_part_department WHERE department_id = ANY($5::uuid[]))) ORDER BY s.id`, seen, f.Kind, f.Maker, f.Model, f.depts)
	if err != nil {
		return err
	}
	parts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (t tooling.StatItem, err error) {
		t.Form = tooling.StatParts
		return t, row.Scan(&t.ID, &t.Kind, &t.Maker, &t.Model)
	})
	if err != nil || len(parts) == 0 {
		return err
	}
	ids := make([]string, len(parts))
	for i, t := range parts {
		ids[i] = t.ID
	}
	if err := h.toolingStatUses(ctx, `u.part_id`, ids, in); err != nil {
		return err
	}
	// Ein Schritt zählt als eine Position. Beim Ausbau und beim Messertausch am Kopf (unload) steht ein Grund nur dabei, wenn dabei Teile
	// ausgemustert wurden.
	rows, err = h.db.Query(ctx, `SELECT e.part_id::text, CASE WHEN e.action IN ('unmount', 'unload') THEN 'retire' ELSE e.action END, e.happened_at, COALESCE(e.before->>'from_role', '') = $2,
			COALESCE(e.reason_id::text, ''), e.cost::float8, COALESCE(u.infrastructure_id, e.infrastructure_id)::text, COALESCE(u.place_id::text, '')
		FROM tooling_part_events e LEFT JOIN tooling_uses u ON u.id = e.use_id
		WHERE e.part_id = ANY($1::uuid[]) AND e.undone_at IS NULL AND (e.action IN ('sharpened', 'back_blunt', 'retire') OR (e.action IN ('unmount', 'unload') AND e.qty_gone > 0 AND e.reason_id IS NOT NULL))
		ORDER BY e.happened_at, e.seq`, ids, tooling.RoleAway)
	if err != nil {
		return err
	}
	var e tooling.StatEvent
	var infra *string
	if _, err := pgx.ForEachRow(rows, []any{&e.Item, &e.Action, &e.At, &e.External, &e.Reason, &e.Cost, &infra, &e.Place}, func() error {
		x := e
		if infra != nil {
			x.Infra = *infra
		}
		in.Events = append(in.Events, x)
		e.Cost, infra = nil, nil
		return nil
	}); err != nil {
		return err
	}
	if !f.noCosts {
		costs, labor := h.toolingPartCosts(r, ids), h.toolingPermBatch(r, "part", ids, permToolingLabor)
		for i := range parts {
			parts[i].CostSeen, parts[i].LaborSeen = costs[parts[i].ID], labor[parts[i].ID]
		}
	}
	in.Items = append(in.Items, parts...)
	return nil
}

// toolingPartCosts: Kleinteile unter ids, deren Kosten die Person sehen darf – wie toolingPartCan. ids: sichtbare Teile (toolingPartsSeen).
func (h *Handler) toolingPartCosts(r *http.Request, ids []string) map[string]bool {
	return h.toolingPermBatch(r, "part", ids, permToolingSharpen, permToolingEdit)
}

// toolingPermBatch: Datensätze unter ids, an denen die Person eines der Rechte und dazu das Leserecht hat; wie hasPermRec, mit wenigen
// Abfragen. Ob sie den Datensatz sieht, hat der Aufrufer geprüft.
func (h *Handler) toolingPermBatch(r *http.Request, refType string, ids []string, perms ...string) map[string]bool {
	out, u := map[string]bool{}, getUser(r)
	perms = slices.DeleteFunc(slices.Clone(perms), func(p string) bool { return !h.toolingMay(r, p) })
	if u == nil || len(perms) == 0 || len(ids) == 0 {
		return out
	}
	check, ok := h.recordPermBatch(r.Context(), u.ID, string(u.Role), refType, ids)
	for _, id := range ids {
		for _, p := range perms {
			if ok && check(id, p) || !ok && h.hasPermRec(r, p, refType, id) {
				out[id] = true
			}
		}
	}
	return out
}

// toolingStatHide: Einsätze und Schritte an Anlagen, die die Person nicht sieht.
func toolingStatHide(in *tooling.StatsIn, places toolingPlaces) {
	for i := range in.Uses {
		in.Uses[i].Hidden = !places.sees(in.Uses[i].Infra)
	}
	for i := range in.Events {
		if e := &in.Events[i]; e.Infra != "" && !places.sees(e.Infra) {
			e.Infra, e.Place = tooling.StatHidden, ""
		}
	}
}

// toolingStatGroup: Schlüssel der Gruppe. Gleiche Typen verschiedener Hersteller bleiben getrennt.
func toolingStatGroup(by string) func(tooling.StatItem, string) string {
	switch by {
	case "typ":
		return func(t tooling.StatItem, _ string) string { return t.Maker + "|" + strings.ToLower(t.Model) }
	case "art":
		return func(t tooling.StatItem, _ string) string { return t.Kind }
	case "anlage":
		return func(_ tooling.StatItem, infra string) string { return infra }
	}
	return func(t tooling.StatItem, _ string) string { return t.Maker }
}
