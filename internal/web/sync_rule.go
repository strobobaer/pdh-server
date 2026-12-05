package web

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"pdh/internal/modules/extsync"
)

// Regel-Liste im Schritt „Ziel“ (Entwurf 3.2, 0.82.80; Liste je Zielart seit
// 0.82.101): je Regel eine Zielart und Gruppen mit UND, Gruppen untereinander
// mit ODER. Das Formular zeigt die vorhandenen Regeln samt Gruppen und
// Bedingungen und je eine leere zum Ergänzen; Felder heißen
// r<N>_kind und r<N>_g<G>_c<C>_…, die Reihenfolge steht in r_order.

// syncRuleCondView ist eine Bedingung im Formular.
type syncRuleCondView struct {
	R, G, C     int
	Column, Op  string
	Values      []string
	NeedsValues bool
	Blank       bool // leere Zeile zum Ergänzen
	// Chosen: die gewählten Werte als angekreuzte Felder (Vorlage sync-rule-values).
	Chosen *syncRuleValuesView
}

// syncRuleGroupView ist eine Gruppe im Formular (N ab 1).
type syncRuleGroupView struct {
	R, N, G int
	Conds   []syncRuleCondView
	Blank   bool
}

// syncRuleCardView ist eine Regel der Liste (R = Formularnummer ab 1).
type syncRuleCardView struct {
	R        int
	Kind     string
	Groups   []syncRuleGroupView
	Sentence string // „Rüstzeit, wenn …“
	Blank    bool   // leere Regel zum Ergänzen
}

// syncRuleEditView: Daten des Regel-Editors.
type syncRuleEditView struct {
	Rules   []syncRuleCardView
	Order   string       // Regelnummern in Reihenfolge, kommagetrennt (r_order)
	Default string       // Vorgabe-Art („Sonst“)
	Kinds   []syncOption // alle Zielarten
	Columns []syncOption // Spalten der Quelle und aufgelöste Nachschlagetabellen
	Ops     []syncOption
	Unknown []string // Spalten der Regeln, die es in der Quelle nicht (mehr) gibt
	// NoSource: der Aufbau der Quelle ist nicht gelesen (Datenbank nicht
	// erreichbar oder nur Ansicht) – die Auswahl kennt dann keine Spalten.
	NoSource bool
	// ValuesSrc: woher „Werte aus der Quelle laden“ liest ("" = Quelle,
	// "comments" = Kommentartabelle, Reiter „Kommentare“).
	ValuesSrc string
	// Single: genau eine Bedingung ohne Zielart und Umordnen („Nur wenn …“ im
	// Schritt „Rückmeldung“, Felder r1_…).
	Single bool
}

func syncRuleField(r, g, c int, part string) string {
	return fmt.Sprintf("r%d_g%d_c%d_%s", r, g, c, part)
}

// syncRuleColumns: Spalten der Quelle und virtuelle Spalten der Nachschlagetabellen.
func syncRuleColumns(table *extsync.TableInfo, lookups []extsync.Lookup) []syncOption {
	var out []syncOption
	if table != nil {
		for _, c := range table.Columns {
			out = append(out, syncOption{Value: c.Name, Label: c.Name})
		}
	}
	for _, l := range lookups {
		out = append(out, syncOption{Value: l.FieldKey(), Label: "aufgelöst: " + l.DisplayName()})
	}
	return out
}

// syncRuleNamer liefert den Anzeigenamen einer Spalte der Regel.
func syncRuleNamer(lookups []extsync.Lookup) func(string) string {
	names := map[string]string{}
	for _, l := range lookups {
		names[l.FieldKey()] = l.DisplayName()
	}
	return func(col string) string {
		if n, ok := names[col]; ok {
			return n
		}
		return col
	}
}

// syncKindOptions: alle Zielarten zur Auswahl.
func syncKindOptions() []syncOption {
	out := make([]syncOption, 0, len(extsync.TargetKinds))
	for _, k := range extsync.TargetKinds {
		out = append(out, syncOption{Value: k, Label: extsync.TargetKindLabel(k)})
	}
	return out
}

// syncRuleGroups baut die Gruppen einer Regel samt leerer Gruppe/Bedingung.
func syncRuleGroups(r int, rule extsync.RowRule) []syncRuleGroupView {
	var out []syncRuleGroupView
	for gi, g := range rule.Any {
		gv := syncRuleGroupView{R: r, N: gi + 1, G: gi}
		for ci, c := range g.All {
			cv := syncRuleCondView{R: r, G: gi, C: ci, Column: c.Column, Op: c.Op,
				Values: c.Values, NeedsValues: extsync.RuleOpNeedsValues(c.Op)}
			cv.Chosen = &syncRuleValuesView{R: r, G: gi, C: ci, Initial: true, Selected: len(c.Values)}
			for _, s := range c.Values {
				cv.Chosen.Values = append(cv.Chosen.Values, syncRuleValue{Value: s, On: true})
			}
			gv.Conds = append(gv.Conds, cv)
		}
		if len(g.All) < extsync.RuleMaxConds {
			gv.Conds = append(gv.Conds, syncRuleCondView{R: r, G: gi, C: len(g.All), Op: extsync.RuleTrue, Blank: true,
				Chosen: &syncRuleValuesView{R: r, G: gi, C: len(g.All), Initial: true}})
		}
		out = append(out, gv)
	}
	if len(rule.Any) < extsync.RuleMaxGroups {
		gi := len(rule.Any)
		out = append(out, syncRuleGroupView{R: r, N: gi + 1, G: gi, Blank: true,
			Conds: []syncRuleCondView{{R: r, G: gi, C: 0, Op: extsync.RuleTrue, Blank: true,
				Chosen: &syncRuleValuesView{R: r, G: gi, C: 0, Initial: true}}}})
	}
	return out
}

// syncRuleEdit baut den Editor aus der geltenden Regel-Liste des Profils.
func syncRuleEdit(p *extsync.Profile, table *extsync.TableInfo, lookups []extsync.Lookup) *syncRuleEditView {
	rules, def := p.EffectiveRules()
	ev := &syncRuleEditView{Columns: syncRuleColumns(table, lookups), NoSource: table == nil,
		Kinds: syncKindOptions(), Default: def}
	if ev.Default == "" {
		ev.Default = extsync.RefTicket
	}
	syncRuleCards(ev, rules, table != nil, syncRuleNamer(lookups), extsync.RefFault, extsync.MaxTargetRules,
		func(kind string) string { return extsync.TargetKindLabel(kind) })
	return ev
}

// syncRuleCards füllt die Karten des Editors (je Regel eine, dazu eine leere zum
// Ergänzen) samt Reihenfolge und den Spalten, die es nicht (mehr) gibt.
// described: die Spalten sind gelesen (sonst keine Warnung „fehlt“).
func syncRuleCards(ev *syncRuleEditView, rules []extsync.TargetRule, described bool, name func(string) string, blankKind string, max int, label func(string) string) {
	for _, o := range extsync.RuleOps {
		ev.Ops = append(ev.Ops, syncOption{Value: o.Value, Label: o.Label})
	}
	known := map[string]bool{}
	for _, c := range ev.Columns {
		known[c.Value] = true
	}
	var order []string
	for i, tr := range rules {
		n := i + 1
		order = append(order, strconv.Itoa(n))
		card := syncRuleCardView{R: n, Kind: tr.Kind, Groups: syncRuleGroups(n, tr.Rule)}
		if cond := tr.Rule.Condition(name); cond != "" {
			card.Sentence = label(tr.Kind) + ", wenn " + cond + "."
		}
		ev.Rules = append(ev.Rules, card)
		for _, col := range tr.Rule.Columns() {
			if known[col] {
				continue
			}
			if described {
				ev.Unknown = append(ev.Unknown, name(col))
			}
			// Damit die Auswahl den gespeicherten Wert zeigt, bleibt er wählbar.
			lbl := name(col)
			if described {
				lbl += " (fehlt in der Quelle)"
			}
			ev.Columns = append(ev.Columns, syncOption{Value: col, Label: lbl})
			known[col] = true
		}
	}
	if len(rules) < max {
		n := len(rules) + 1
		order = append(order, strconv.Itoa(n))
		ev.Rules = append(ev.Rules, syncRuleCardView{R: n, Kind: blankKind, Blank: true,
			Groups: syncRuleGroups(n, extsync.RowRule{})})
	}
	ev.Order = strings.Join(order, ",")
}

// syncRuleFromPrefix liest die Bedingungen der Regel r aus dem Formular. Werte
// einer Bedingung kommen aus den angekreuzten Feldern (r…_v) und den Zeilen des
// Textfelds (r…_more); leere Bedingungen und Gruppen fallen weg (Normalize).
func syncRuleFromPrefix(r *http.Request, n int) extsync.RowRule {
	var rule extsync.RowRule
	for g := 0; g < extsync.RuleMaxGroups; g++ {
		var grp extsync.RuleGroup
		for c := 0; c < extsync.RuleMaxConds; c++ {
			col := strings.TrimSpace(r.FormValue(syncRuleField(n, g, c, "col")))
			if col == "" {
				continue
			}
			cond := extsync.RuleCond{Column: col, Op: strings.TrimSpace(r.FormValue(syncRuleField(n, g, c, "op")))}
			cond.Values = append(cond.Values, r.Form[syncRuleField(n, g, c, "v")]...)
			for _, line := range strings.Split(r.FormValue(syncRuleField(n, g, c, "more")), "\n") {
				cond.Values = append(cond.Values, strings.TrimSpace(line))
			}
			grp.All = append(grp.All, cond)
		}
		rule.Any = append(rule.Any, grp)
	}
	return rule.Normalize()
}

// syncRulesFromForm liest die Regel-Liste und die Vorgabe-Art aus dem Formular.
// Die Reihenfolge steht in r_order (Regelnummern, kommagetrennt; fehlende
// Nummern fallen weg, nicht genannte werden hinten angehängt); Regeln ohne
// Bedingung fallen weg.
func syncRulesFromForm(r *http.Request) ([]extsync.TargetRule, string) {
	_ = r.ParseForm()
	var nums []int
	seen := map[int]bool{}
	add := func(n int) {
		if n >= 1 && n <= extsync.MaxTargetRules+1 && !seen[n] {
			seen[n] = true
			nums = append(nums, n)
		}
	}
	for _, f := range strings.Split(r.FormValue("r_order"), ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(f)); err == nil {
			add(n)
		}
	}
	for n := 1; n <= extsync.MaxTargetRules+1; n++ {
		add(n)
	}
	var rules []extsync.TargetRule
	for _, n := range nums {
		rule := syncRuleFromPrefix(r, n)
		if rule.Empty() {
			continue
		}
		rules = append(rules, extsync.TargetRule{Kind: strings.TrimSpace(r.FormValue(fmt.Sprintf("r%d_kind", n))), Rule: rule})
	}
	return rules, strings.TrimSpace(r.FormValue("row_default"))
}

// So viele Zeilen liest „Werte laden“ höchstens, so viele verschiedene Werte
// zeigt es an.
const (
	syncRuleValuesRows = 2000
	syncRuleValuesShow = 80
)

// syncRuleValuesView: Werte zum Ankreuzen für eine Bedingung.
type syncRuleValuesView struct {
	R, G, C  int
	Values   []syncRuleValue
	Err      string
	Note     string
	Selected int
	// Initial: erste Anzeige im Formular (ohne „Keine Werte gefunden“).
	Initial bool
}

type syncRuleValue struct {
	Value string
	On    bool
}

// SyncRuleValuesFragment: GET /sync/{id}/rule-values?n=&g=&c=&r<N>_g<G>_c<C>_col=&…_v=… –
// die vorkommenden Werte einer Spalte zum Ankreuzen. Bei einer aufgelösten
// Spalte die Texte der Nachschlagetabelle, sonst die Werte der ersten Zeilen
// der Quelle (mit Filter). Schon gewählte Werte bleiben angekreuzt.
func (h *Handler) SyncRuleValuesFragment(w http.ResponseWriter, r *http.Request) {
	p, ok := h.syncProfile(w, r, permSyncEdit)
	if !ok {
		return
	}
	q := r.URL.Query()
	n, _ := strconv.Atoi(q.Get("n"))
	g, _ := strconv.Atoi(q.Get("g"))
	c, _ := strconv.Atoi(q.Get("c"))
	n = min(max(n, 1), extsync.MaxTargetRules+1)
	g = min(max(g, 0), extsync.RuleMaxGroups-1)
	c = min(max(c, 0), extsync.RuleMaxConds-1)
	v := &syncRuleValuesView{R: n, G: g, C: c}
	chosen := map[string]bool{}
	var keep []string
	for _, s := range q[syncRuleField(n, g, c, "v")] {
		if s = strings.TrimSpace(s); s != "" && !chosen[strings.ToLower(s)] {
			chosen[strings.ToLower(s)] = true
			keep = append(keep, s)
		}
	}
	if q.Get("src") == "comments" {
		h.syncCommentRuleValues(r, p, q.Get(syncRuleField(n, g, c, "col")), v, chosen)
	} else {
		h.syncRuleValues(r, p, q.Get(syncRuleField(n, g, c, "col")), v, chosen)
	}
	// Gewählte Werte, die unter den gelesenen nicht vorkommen, bleiben vorn stehen.
	seen := map[string]bool{}
	for _, x := range v.Values {
		seen[strings.ToLower(x.Value)] = true
	}
	var lead []syncRuleValue
	for _, s := range keep {
		if !seen[strings.ToLower(s)] {
			lead = append(lead, syncRuleValue{Value: s, On: true})
		}
	}
	v.Values = append(lead, v.Values...)
	for _, x := range v.Values {
		if x.On {
			v.Selected++
		}
	}
	h.syncFragment(w, "sync-rule-values", v)
}

// syncRuleValues liest die Werte der Spalte col in v (Fehler in v.Err).
func (h *Handler) syncRuleValues(r *http.Request, p *extsync.Profile, col string, v *syncRuleValuesView, chosen map[string]bool) {
	col = strings.TrimSpace(col)
	if col == "" {
		v.Err = "Bitte zuerst eine Spalte wählen."
		return
	}
	if p.SourceTable == "" {
		v.Err = "Bitte zuerst im Schritt Quelle eine Tabelle wählen."
		return
	}
	ctx := r.Context()
	rd, d, _, closeFn, err := h.syncOpenReader(ctx, p.ConnectionID)
	defer closeFn()
	if err != nil {
		v.Err = err.Error()
		return
	}
	var rows []map[string]any
	readCol := col
	if strings.HasPrefix(col, extsync.LookupFieldPrefix) {
		lookups, err := h.syncStore().Lookups(ctx, p.ID)
		if err != nil {
			v.Err = "Nachschlagetabellen nicht lesbar."
			return
		}
		var lk *extsync.Lookup
		for i := range lookups {
			if lookups[i].FieldKey() == col {
				lk = &lookups[i]
			}
		}
		if lk == nil {
			v.Err = "Diese Nachschlagetabelle gibt es im Profil nicht (mehr)."
			return
		}
		lt, err := rd.Describe(ctx, lk.Schema, lk.Table)
		if err != nil {
			v.Err = fmt.Sprintf("Tabelle %s nicht lesbar: %v", syncTableKey(lk.Schema, lk.Table), err)
			return
		}
		st, err := d.SelectRows(lt, []string{lk.TextColumn}, []string{lk.KeyColumn}, "", "none", "", "", 0, syncRuleValuesRows)
		if err != nil {
			v.Err = err.Error()
			return
		}
		if rows, err = rd.Query(ctx, st); err != nil {
			v.Err = "Werte nicht lesbar: " + err.Error()
			return
		}
		readCol = lk.TextColumn
		v.Note = "Texte aus der Nachschlagetabelle " + syncTableKey(lk.Schema, lk.Table) + "."
	} else {
		t, err := rd.Describe(ctx, p.SourceSchema, p.SourceTable)
		if err != nil {
			v.Err = fmt.Sprintf("Tabelle %s nicht lesbar: %v", syncTableKey(p.SourceSchema, p.SourceTable), err)
			return
		}
		keys := p.KeyColumns
		if len(keys) == 0 && len(t.UniqueKeys) > 0 {
			keys = t.UniqueKeys[0]
		}
		if len(keys) == 0 {
			v.Err = "Ohne Schlüsselspalten lassen sich keine Zeilen lesen."
			return
		}
		st, err := d.SelectRows(t, []string{col}, keys, "", "none", "", p.FilterSQL, 0, syncRuleValuesRows)
		if err != nil {
			v.Err = err.Error()
			return
		}
		if rows, err = rd.Query(ctx, st); err != nil {
			v.Err = "Werte nicht lesbar: " + err.Error()
			return
		}
		v.Note = fmt.Sprintf("Werte aus den ersten %d Zeilen der Quelle.", syncRuleValuesRows)
	}
	v.Values = syncDistinctValues(rows, readCol, chosen)
	if len(v.Values) == 0 {
		v.Note += " Keine Werte gefunden – Werte lassen sich unten von Hand eintragen."
	}
}

// syncDistinctValues: verschiedene, nicht leere Werte der Spalte (ohne
// Groß/Klein), alphabetisch, höchstens syncRuleValuesShow.
func syncDistinctValues(rows []map[string]any, col string, chosen map[string]bool) []syncRuleValue {
	seen := map[string]bool{}
	var vals []string
	for _, row := range rows {
		s := strings.TrimSpace(syncPlainText(row[col]))
		k := strings.ToLower(s)
		if s == "" || seen[k] {
			continue
		}
		seen[k] = true
		vals = append(vals, s)
	}
	sort.Slice(vals, func(i, j int) bool { return strings.ToLower(vals[i]) < strings.ToLower(vals[j]) })
	if len(vals) > syncRuleValuesShow {
		vals = vals[:syncRuleValuesShow]
	}
	out := make([]syncRuleValue, len(vals))
	for i, s := range vals {
		out[i] = syncRuleValue{Value: s, On: chosen[strings.ToLower(s)]}
	}
	return out
}

// syncPlainText: Wert der Fremddatenbank als Text, wie die Regel ihn vergleicht
// (bit als 1/0, Zahlen ohne Exponent).
func syncPlainText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case bool:
		if x {
			return "1"
		}
		return "0"
	case []byte:
		return string(x)
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

// syncRulePreviewRow: eine Beispielzeile der Vorschau.
type syncRulePreviewRow struct {
	Key   string
	Label string // „Störmeldung (Regel 1)“ oder „Ticket (Vorgabe)“
	Kind  string
}

// syncRulePreviewRows wendet die Regel-Liste auf gelesene Zeilen an.
func syncRulePreviewRows(rows []map[string]any, keys []string, rules []extsync.TargetRule, def string) []syncRulePreviewRow {
	out := make([]syncRulePreviewRow, 0, len(rows))
	for _, row := range rows {
		var parts []string
		for _, k := range keys {
			parts = append(parts, syncPlainText(row[k]))
		}
		kind, n, _ := extsync.MatchTarget(rules, def, row)
		label := extsync.TargetKindLabel(kind)
		if n > 0 {
			label += " (Regel " + strconv.Itoa(n) + ")"
		} else {
			label += " (Vorgabe)"
		}
		out = append(out, syncRulePreviewRow{Key: strings.Join(parts, " / "), Label: label, Kind: kind})
	}
	return out
}

// SyncRulePreviewFragment: GET /sync/{id}/rule-preview?… – liest bis zu 20 Zeilen
// der Quelle (wie die Beispielzeilen) und zeigt je Zeile, welche Art sie nach den
// Regeln aus dem Formular wäre. Nichts wird gespeichert.
func (h *Handler) SyncRulePreviewFragment(w http.ResponseWriter, r *http.Request) {
	p, ok := h.syncProfile(w, r, permSyncEdit)
	if !ok {
		return
	}
	fail := func(msg string) { h.syncFragment(w, "sync-rule-preview", map[string]any{"Err": msg}) }
	rules, def := syncRulesFromForm(r)
	if def == "" {
		def = p.TargetType
	}
	if err := extsync.ValidateTargetRules(rules, def, nil, nil); err != nil {
		fail(err.Error())
		return
	}
	if p.SourceTable == "" {
		fail("Bitte zuerst im Schritt Quelle eine Tabelle wählen.")
		return
	}
	ctx := r.Context()
	rd, d, _, closeFn, err := h.syncOpenReader(ctx, p.ConnectionID)
	defer closeFn()
	if err != nil {
		fail(err.Error())
		return
	}
	t, err := rd.Describe(ctx, p.SourceSchema, p.SourceTable)
	if err != nil {
		fail(fmt.Sprintf("Tabelle %s nicht lesbar: %v", syncTableKey(p.SourceSchema, p.SourceTable), err))
		return
	}
	keys := p.KeyColumns
	if len(keys) == 0 && len(t.UniqueKeys) > 0 {
		keys = t.UniqueKeys[0]
	}
	if len(keys) == 0 {
		fail("Ohne Schlüsselspalten lassen sich keine Zeilen lesen.")
		return
	}
	cols := make([]string, 0, len(t.Columns))
	for _, c := range t.Columns {
		cols = append(cols, c.Name)
	}
	st, err := d.SelectRows(t, cols, keys, "", "none", "", p.FilterSQL, 0, syncSampleRows)
	if err != nil {
		fail(err.Error())
		return
	}
	rows, err := rd.Query(ctx, st)
	if err != nil {
		fail("Zeilen nicht lesbar: " + err.Error())
		return
	}
	// Aufgelöste Spalten (Nachschlagetabellen) sind für die Regeln vorhanden wie im Lauf;
	// ein Fehler beim Laden wird gemeldet, sonst zeigte die Vorschau falsche Arten.
	var lookups []extsync.Lookup
	var lerr error
	if h.syncLookupsHook != nil {
		lookups, lerr = h.syncLookupsHook(ctx, p.ID)
	} else {
		lookups, lerr = h.syncStore().Lookups(ctx, p.ID)
	}
	if lerr != nil {
		fail("Nachschlagetabellen nicht lesbar: " + lerr.Error())
		return
	}
	if sr, ok := rd.(*sqlSyncReader); ok && len(lookups) > 0 {
		if _, rerr := extsync.ResolveLookups(ctx, sr.f, d, lookups, rows); rerr != nil {
			fail("Nachschlagetabellen nicht lesbar: " + rerr.Error())
			return
		}
	}
	h.syncFragment(w, "sync-rule-preview", map[string]any{"Rows": syncRulePreviewRows(rows, keys, rules, def)})
}
