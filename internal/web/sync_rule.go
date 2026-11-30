package web

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"pdh/internal/modules/extsync"
)

// Störungsregel im Schritt „Ziel“ (Entwurf 3.2, 0.82.80): Gruppen mit UND,
// Gruppen untereinander mit ODER. Das Formular zeigt die vorhandenen Gruppen und
// Bedingungen und je eine leere zum Ergänzen; Felder heißen rg<G>_c<C>_….

// syncRuleCondView ist eine Bedingung im Formular.
type syncRuleCondView struct {
	G, C        int
	Column, Op  string
	Values      []string
	NeedsValues bool
	Blank       bool // leere Zeile zum Ergänzen
	// Chosen: die gewählten Werte als angekreuzte Felder (Vorlage sync-rule-values).
	Chosen *syncRuleValuesView
}

// syncRuleGroupView ist eine Gruppe im Formular (N ab 1).
type syncRuleGroupView struct {
	N, G  int
	Conds []syncRuleCondView
	Blank bool
}

// syncRuleEditView: Daten des Regel-Editors.
type syncRuleEditView struct {
	Groups   []syncRuleGroupView
	Columns  []syncOption // Spalten der Quelle und aufgelöste Nachschlagetabellen
	Ops      []syncOption
	Sentence string
	Unknown  []string // Spalten der Regel, die es in der Quelle nicht (mehr) gibt
	// NoSource: der Aufbau der Quelle ist nicht gelesen (Datenbank nicht
	// erreichbar oder nur Ansicht) – die Auswahl kennt dann keine Spalten.
	NoSource bool
}

func syncRuleField(g, c int, part string) string { return fmt.Sprintf("rg%d_c%d_%s", g, c, part) }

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

// syncRuleEdit baut den Editor aus der geltenden Regel des Profils.
func syncRuleEdit(p *extsync.Profile, table *extsync.TableInfo, lookups []extsync.Lookup) *syncRuleEditView {
	rule := p.EffectiveRowRule()
	ev := &syncRuleEditView{Columns: syncRuleColumns(table, lookups), NoSource: table == nil}
	for _, o := range extsync.RuleOps {
		ev.Ops = append(ev.Ops, syncOption{Value: o.Value, Label: o.Label})
	}
	known := map[string]bool{}
	for _, c := range ev.Columns {
		known[c.Value] = true
	}
	name := syncRuleNamer(lookups)
	ev.Sentence = rule.Sentence(name)
	for _, col := range rule.Columns() {
		if known[col] {
			continue
		}
		if table != nil {
			ev.Unknown = append(ev.Unknown, name(col))
		}
		// Damit die Auswahl den gespeicherten Wert zeigt, bleibt er wählbar.
		label := name(col)
		if table != nil {
			label += " (fehlt in der Quelle)"
		}
		ev.Columns = append(ev.Columns, syncOption{Value: col, Label: label})
		known[col] = true
	}
	for gi, g := range rule.Any {
		gv := syncRuleGroupView{N: gi + 1, G: gi}
		for ci, c := range g.All {
			cv := syncRuleCondView{G: gi, C: ci, Column: c.Column, Op: c.Op,
				Values: c.Values, NeedsValues: extsync.RuleOpNeedsValues(c.Op)}
			cv.Chosen = &syncRuleValuesView{G: gi, C: ci, Initial: true, Selected: len(c.Values)}
			for _, s := range c.Values {
				cv.Chosen.Values = append(cv.Chosen.Values, syncRuleValue{Value: s, On: true})
			}
			gv.Conds = append(gv.Conds, cv)
		}
		if len(g.All) < extsync.RuleMaxConds {
			gv.Conds = append(gv.Conds, syncRuleCondView{G: gi, C: len(g.All), Op: extsync.RuleTrue, Blank: true,
				Chosen: &syncRuleValuesView{G: gi, C: len(g.All), Initial: true}})
		}
		ev.Groups = append(ev.Groups, gv)
	}
	if len(rule.Any) < extsync.RuleMaxGroups {
		gi := len(rule.Any)
		ev.Groups = append(ev.Groups, syncRuleGroupView{N: gi + 1, G: gi, Blank: true,
			Conds: []syncRuleCondView{{G: gi, C: 0, Op: extsync.RuleTrue, Blank: true,
				Chosen: &syncRuleValuesView{G: gi, C: 0, Initial: true}}}})
	}
	return ev
}

// syncRuleFromForm liest die Regel aus dem Formular. Werte einer Bedingung
// kommen aus den angekreuzten Feldern (rg…_v) und den Zeilen des Textfelds
// (rg…_more); leere Bedingungen und Gruppen fallen weg (Normalize).
func syncRuleFromForm(r *http.Request) extsync.RowRule {
	var rule extsync.RowRule
	for g := 0; g < extsync.RuleMaxGroups; g++ {
		var grp extsync.RuleGroup
		for c := 0; c < extsync.RuleMaxConds; c++ {
			col := strings.TrimSpace(r.FormValue(syncRuleField(g, c, "col")))
			if col == "" {
				continue
			}
			cond := extsync.RuleCond{Column: col, Op: strings.TrimSpace(r.FormValue(syncRuleField(g, c, "op")))}
			cond.Values = append(cond.Values, r.Form[syncRuleField(g, c, "v")]...)
			for _, line := range strings.Split(r.FormValue(syncRuleField(g, c, "more")), "\n") {
				cond.Values = append(cond.Values, strings.TrimSpace(line))
			}
			grp.All = append(grp.All, cond)
		}
		rule.Any = append(rule.Any, grp)
	}
	return rule.Normalize()
}

// So viele Zeilen liest „Werte laden“ höchstens, so viele verschiedene Werte
// zeigt es an.
const (
	syncRuleValuesRows = 2000
	syncRuleValuesShow = 80
)

// syncRuleValuesView: Werte zum Ankreuzen für eine Bedingung.
type syncRuleValuesView struct {
	G, C     int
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

// SyncRuleValuesFragment: GET /sync/{id}/rule-values?g=&c=&rg…_col=&rg…_v=… –
// die vorkommenden Werte einer Spalte zum Ankreuzen. Bei einer aufgelösten
// Spalte die Texte der Nachschlagetabelle, sonst die Werte der ersten Zeilen
// der Quelle (mit Filter). Schon gewählte Werte bleiben angekreuzt.
func (h *Handler) SyncRuleValuesFragment(w http.ResponseWriter, r *http.Request) {
	p, ok := h.syncProfile(w, r, permSyncEdit)
	if !ok {
		return
	}
	q := r.URL.Query()
	g, _ := strconv.Atoi(q.Get("g"))
	c, _ := strconv.Atoi(q.Get("c"))
	g = min(max(g, 0), extsync.RuleMaxGroups-1)
	c = min(max(c, 0), extsync.RuleMaxConds-1)
	v := &syncRuleValuesView{G: g, C: c}
	chosen := map[string]bool{}
	var keep []string
	for _, s := range q[syncRuleField(g, c, "v")] {
		if s = strings.TrimSpace(s); s != "" && !chosen[strings.ToLower(s)] {
			chosen[strings.ToLower(s)] = true
			keep = append(keep, s)
		}
	}
	h.syncRuleValues(r, p, q.Get(syncRuleField(g, c, "col")), v, chosen)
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
