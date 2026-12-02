package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/modules/extsync"
)

// Störungsregel im Schritt „Ziel“ (0.82.80): Formular lesen, Editor bauen,
// Seite zeigen.

func TestSyncRuleFromPrefix(t *testing.T) {
	form := url.Values{
		"r1_g0_c0_col": {"IstStoerung"}, "r1_g0_c0_op": {extsync.RuleTrue},
		"r1_g0_c1_col": {"nachschlag:GrundNr"}, "r1_g0_c1_op": {extsync.RuleIn},
		"r1_g0_c1_v": {"Ölmangel"}, "r1_g0_c1_more": {"Werkzeugbruch\r\n\r\n ölmangel "},
		"r1_g0_c2_col": {""}, "r1_g0_c2_op": {extsync.RuleTrue}, // leere Zeile zum Ergänzen
		"r1_g1_c0_col": {"Art"}, "r1_g1_c0_op": {extsync.RuleEmpty}, "r1_g1_c0_more": {"weg"},
		"r1_g2_c0_col": {""}, // leere Gruppe
	}
	r := httptest.NewRequest("POST", "/", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := r.ParseForm(); err != nil {
		t.Fatal(err)
	}
	rule := syncRuleFromPrefix(r, 1)
	if len(rule.Any) != 2 || len(rule.Any[0].All) != 2 || len(rule.Any[1].All) != 1 {
		t.Fatalf("Regel: %+v", rule)
	}
	if v := rule.Any[0].All[1].Values; len(v) != 2 || v[0] != "Ölmangel" || v[1] != "Werkzeugbruch" {
		t.Errorf("Werte (angekreuzt + Textfeld, ohne Doppelte): %q", v)
	}
	if rule.Any[1].All[0].Values != nil {
		t.Errorf("‚ist leer‘ ohne Werte: %q", rule.Any[1].All[0].Values)
	}
}

func TestSyncRuleEditView(t *testing.T) {
	table := syncTestTables()[0]
	lookups := []extsync.Lookup{{Label: "Grund", ForeignColumn: "GrundNr", Table: "Gruende", KeyColumn: "Nr", TextColumn: "Text"}}
	p := &extsync.Profile{RowRule: extsync.RowRule{Any: []extsync.RuleGroup{{All: []extsync.RuleCond{
		{Column: "Zustand", Op: extsync.RuleIn, Values: []string{"offen"}},
		{Column: "nachschlag:GrundNr", Op: extsync.RuleNotIn, Values: []string{"Reinigung"}},
		{Column: "Weg", Op: extsync.RuleTrue},
	}}}}}
	ev := syncRuleEdit(p, table, lookups)
	if len(ev.Rules) != 2 || !ev.Rules[1].Blank || ev.Order != "1,2" || ev.Default != extsync.RefTicket {
		t.Fatalf("eine Regel + eine leere erwartet: %+v", ev)
	}
	groups := ev.Rules[0].Groups
	if len(groups) != 2 || !groups[1].Blank {
		t.Fatalf("eine Gruppe + eine leere erwartet: %+v", groups)
	}
	if n := len(groups[0].Conds); n != 4 || !groups[0].Conds[3].Blank {
		t.Errorf("drei Bedingungen + eine leere erwartet: %d", n)
	}
	if len(ev.Unknown) != 1 || ev.Unknown[0] != "Weg" {
		t.Errorf("fehlende Spalte nicht gemeldet: %v", ev.Unknown)
	}
	if s := ev.Rules[0].Sentence; !strings.Contains(s, "Grund.Text ist keins von „Reinigung“") || !strings.HasPrefix(s, "Störmeldung, wenn ") {
		t.Errorf("Satz ohne Anzeigenamen der Nachschlagetabelle: %s", s)
	}
	// Ohne Regel: genau eine leere Regel mit einer leeren Gruppe zum Anlegen.
	ev = syncRuleEdit(&extsync.Profile{}, table, nil)
	if len(ev.Rules) != 1 || !ev.Rules[0].Blank || len(ev.Rules[0].Groups) != 1 || !ev.Rules[0].Groups[0].Blank || ev.Rules[0].Sentence != "" {
		t.Errorf("leere Regel: %+v", ev)
	}
}

func TestSyncTargetPageShowsRule(t *testing.T) {
	tmpl := loadTestTemplates(t)
	table := syncTestTables()[0]
	p := &extsync.Profile{ID: "11111111-1111-4111-8111-111111111111", Name: "ERP", TargetType: extsync.RefTicket,
		ConnectionID: "c1", SourceSchema: "dbo", SourceTable: "Meldungen", KeyColumns: []string{"Nr"},
		RowRule: extsync.RowRule{Any: []extsync.RuleGroup{{All: []extsync.RuleCond{
			{Column: "Zustand", Op: extsync.RuleIn, Values: []string{"Störung", "Ausfall"}}}}}}}
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	req := httptest.NewRequest("GET", "/sync/"+p.ID+"?tab=target", nil)
	for _, edit := range []bool{true, false} {
		d := SyncProfileData{P: p, Tab: "target", CanEdit: edit, TargetLabel: "Ticket", Target: h.syncTargetView(req, p, table, nil)}
		out := renderPage(t, tmpl, "sync_profile", d)
		if edit {
			for _, want := range []string{
				`<option value="column" selected>je nach Regel`,
				`name="r1_g0_c0_col"`, `<option value="Zustand" selected>`,
				`name="r1_g0_c0_v" value="Störung" checked`, `name="r1_g0_c0_v" value="Ausfall" checked`,
				`hx-get="/sync/` + p.ID + `/rule-values?n=1&amp;g=0&amp;c=0"`,
				`name="r1_g1_c0_col"`, "Weitere Gruppe (ODER)",
				// Spaltenwechsel lädt die Werte der neuen Spalte (alte Häkchen weg).
				`name="r1_g0_c0_col" class="form-input" hx-get="/sync/` + p.ID + `/rule-values?n=1&amp;g=0&amp;c=0" hx-trigger="change"`,
				"Störmeldung, wenn Zustand ist eins von „Störung“, „Ausfall“.",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("Ziel (bearbeiten) ohne %q", want)
				}
			}
		} else if !strings.Contains(out, "je Zeile: Störmeldung, wenn Zustand ist eins von") {
			t.Error("Ziel (nur ansehen) ohne Regel als Satz")
		}
	}
	// Antwort von „Werte aus der Quelle laden“.
	c, err := tmpl.Clone()
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	if err := c.ExecuteTemplate(&sb, "sync-rule-values", &syncRuleValuesView{R: 3, G: 1, C: 2,
		Values: []syncRuleValue{{Value: "A", On: true}, {Value: "B"}}, Note: "Werte aus den ersten 2000 Zeilen der Quelle."}); err != nil {
		t.Fatal(err)
	}
	out := sb.String()
	for _, want := range []string{`id="sy-rv-3-1-2"`, `name="r3_g1_c2_v" value="A" checked`, `name="r3_g1_c2_v" value="B" >`, "ersten 2000 Zeilen"} {
		if !strings.Contains(out, want) {
			t.Errorf("Werte-Liste ohne %q:\n%s", want, out)
		}
	}
}

func TestSyncDistinctValues(t *testing.T) {
	rows := []map[string]any{{"x": "b"}, {"x": "A"}, {"x": " a "}, {"x": nil}, {"x": true}, {"x": int64(7)}, {"x": ""}}
	got := syncDistinctValues(rows, "x", map[string]bool{"b": true})
	var s []string
	for _, v := range got {
		if v.On {
			s = append(s, v.Value+"*")
		} else {
			s = append(s, v.Value)
		}
	}
	if strings.Join(s, ",") != "1,7,A,b*" {
		t.Errorf("Werte: %v", s)
	}
}

// Nacharbeit 0.82.82: festes Ziel ohne Regel zeigt nur einen Hinweis; ohne
// gelesene Quelle steht eine Warnung über dem Editor.
func TestSyncRuleCardHints(t *testing.T) {
	tmpl := loadTestTemplates(t)
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	req := httptest.NewRequest("GET", "/sync/x?tab=target", nil)
	p := &extsync.Profile{ID: "11111111-1111-4111-8111-111111111111", Name: "ERP", TargetType: extsync.RefTicket, ConnectionID: "c1"}
	d := SyncProfileData{P: p, Tab: "target", CanEdit: true, Locked: true, TargetLabel: "Ticket", Target: h.syncTargetView(req, p, syncTestTables()[0], nil)}
	out := renderPage(t, tmpl, "sync_profile", d)
	// Mit Verknüpfungen bleibt die Regel-Liste bedienbar; gesperrt ist nur Ticket ↔ Störmeldung.
	if !strings.Contains(out, "lassen sich nicht mehr umstellen") || !strings.Contains(out, `name="r1_g0_c0_col"`) || strings.Contains(out, `name="target_kind" class="form-input" disabled`) {
		t.Error("festes Ziel: Hinweis fehlt oder Editor gesperrt")
	}
	d = SyncProfileData{P: p, Tab: "target", CanEdit: true, TargetLabel: "Ticket", Target: h.syncTargetView(req, p, nil, nil)}
	out = renderPage(t, tmpl, "sync_profile", d)
	if !strings.Contains(out, "Die Spalten der Quelle sind gerade nicht lesbar") || !strings.Contains(out, `name="r1_g0_c0_col"`) {
		t.Error("ohne Quelle: Warnung oder Editor fehlt")
	}
	d.Target = h.syncTargetView(req, p, syncTestTables()[0], nil)
	if out = renderPage(t, tmpl, "sync_profile", d); strings.Contains(out, "gerade nicht lesbar") {
		t.Error("Warnung trotz gelesener Quelle")
	}
}

// ── Regel-Liste je Zielart (0.82.101) ───────────────────────────────────

func TestSyncRulesFromForm(t *testing.T) {
	form := url.Values{
		"r1_kind": {extsync.RefFault}, "r1_g0_c0_col": {"Art"}, "r1_g0_c0_op": {extsync.RuleIn}, "r1_g0_c0_v": {"S"},
		"r2_kind": {extsync.RefSetup}, "r2_g0_c0_col": {"Art"}, "r2_g0_c0_op": {extsync.RuleIn}, "r2_g0_c0_more": {"R"},
		"r3_kind": {extsync.RefDowntime}, "r3_g0_c0_col": {""}, // ohne Bedingung: verworfen
		"r_order": {"2,1,3"}, "row_default": {extsync.RefTicket},
	}
	r := httptest.NewRequest("POST", "/", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := r.ParseForm(); err != nil {
		t.Fatal(err)
	}
	rules, def := syncRulesFromForm(r)
	if def != extsync.RefTicket {
		t.Errorf("Vorgabe-Art %q", def)
	}
	if len(rules) != 2 || rules[0].Kind != extsync.RefSetup || rules[1].Kind != extsync.RefFault {
		t.Fatalf("Reihenfolge laut r_order, Regel ohne Bedingung verworfen: %+v", rules)
	}
	if v := rules[0].Rule.Any[0].All[0].Values; len(v) != 1 || v[0] != "R" {
		t.Errorf("Werte der ersten Regel: %q", v)
	}
	// Ohne r_order: aufsteigend nach Nummer.
	form.Del("r_order")
	r = httptest.NewRequest("POST", "/", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_ = r.ParseForm()
	if rules, _ = syncRulesFromForm(r); len(rules) != 2 || rules[0].Kind != extsync.RefFault {
		t.Errorf("ohne r_order: %+v", rules)
	}
}

// Mit Verknüpfungen lässt sich der Regel-Modus einschalten und die Regeln
// ändern (die Sperre gilt nur noch für das Grundziel Ticket/Störmeldung).
func TestSyncTargetSaveWithLinks(t *testing.T) {
	h, connID := syncTestHandler(t, true)
	id := syncWithSource(t, h, connID)
	if _, err := h.db.Exec(context.Background(),
		`INSERT INTO sync_links (profile_id, foreign_key, ref_type) VALUES ($1, '["1"]', 'ticket')`, id); err != nil {
		t.Fatal(err)
	}
	post := func(form url.Values) string {
		t.Helper()
		return syncLocation(t, syncDo(h.SyncTargetWeb, "POST", "/sync/"+id+"/target-web", id, form, false))
	}
	form := url.Values{"target_kind": {"column"}, "row_default": {extsync.RefTicket},
		"r1_kind": {extsync.RefFault}, "r1_g0_c0_col": {"Zustand"}, "r1_g0_c0_op": {extsync.RuleIn}, "r1_g0_c0_v": {"Störung"},
		"r_order": {"1"}}
	loc := post(form)
	if !strings.Contains(loc, "notice=") || strings.Contains(loc, "kann nicht mehr") {
		t.Fatalf("Regel-Modus mit Verknüpfungen: %s", loc)
	}
	p := syncGet(t, h, id)
	if len(p.RowRules) != 1 || p.RowRules[0].Kind != extsync.RefFault || p.RowDefault != extsync.RefTicket {
		t.Fatalf("gespeichert: %+v / %q", p.RowRules, p.RowDefault)
	}
	// Regeln ändern: zweite Regel, Reihenfolge getauscht.
	form.Set("r2_kind", extsync.RefSetup)
	form.Set("r2_g0_c0_col", "Zustand")
	form.Set("r2_g0_c0_op", extsync.RuleIn)
	form.Set("r2_g0_c0_v", "Rüsten")
	form.Set("r_order", "2,1")
	if loc = post(form); !strings.Contains(loc, "notice=") {
		t.Fatalf("Regeln ändern: %s", loc)
	}
	p = syncGet(t, h, id)
	if len(p.RowRules) != 2 || p.RowRules[0].Kind != extsync.RefSetup {
		t.Fatalf("Reihenfolge nicht gespeichert: %+v", p.RowRules)
	}
	// Grundziel Ticket ↔ Störmeldung bleibt gesperrt, wenn es Verknüpfungen gibt (außerhalb des Regel-Modus).
	if loc = post(url.Values{"target_kind": {extsync.RefFault}}); !strings.Contains(loc, "kann nicht mehr") {
		t.Errorf("Abschalten mit Verknüpfungen: %s", loc)
	}
	// Unbekannte Spalte wird abgelehnt.
	bad := url.Values{"target_kind": {"column"}, "row_default": {extsync.RefTicket},
		"r1_kind": {extsync.RefFault}, "r1_g0_c0_col": {"Gibtsnicht"}, "r1_g0_c0_op": {extsync.RuleTrue}}
	if loc = post(bad); !strings.Contains(loc, "err=") {
		t.Errorf("unbekannte Spalte angenommen: %s", loc)
	}
}

func TestSyncRulePreviewFragment(t *testing.T) {
	h, connID := syncTestHandler(t, true)
	id := syncWithSource(t, h, connID)
	dialect, _ := extsync.DialectFor("mssql")
	h.syncReaderHook = func(context.Context, string) (syncReader, extsync.Dialect, map[string]string, error) {
		return &fakeSyncReader{tables: syncTestTables(), rows: []map[string]any{
			{"Nr": int64(1), "Zustand": "S"}, {"Nr": int64(2), "Zustand": "X"}}}, dialect, map[string]string{}, nil
	}
	q := url.Values{"target_kind": {"column"}, "row_default": {extsync.RefTicket}, "r_order": {"1"},
		"r1_kind": {extsync.RefFault}, "r1_g0_c0_col": {"Zustand"}, "r1_g0_c0_op": {extsync.RuleIn}, "r1_g0_c0_v": {"S"}}
	w := syncDo(h.SyncRulePreviewFragment, "GET", "/sync/"+id+"/rule-preview?"+q.Encode(), id, nil, true)
	body := w.Body.String()
	for _, want := range []string{"Diese Zeile wäre", "Störmeldung (Regel 1)", "Ticket (Vorgabe)"} {
		if !strings.Contains(body, want) {
			t.Errorf("Vorschau ohne %q:\n%s", want, body)
		}
	}
}

func TestSyncTargetPageShowsRuleList(t *testing.T) {
	tmpl := loadTestTemplates(t)
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	p := &extsync.Profile{ID: "11111111-1111-4111-8111-111111111111", Name: "ERP", TargetType: extsync.RefTicket,
		ConnectionID: "c1", SourceSchema: "dbo", SourceTable: "Meldungen", KeyColumns: []string{"Nr"},
		RowRules: []extsync.TargetRule{{Kind: extsync.RefSetup, Rule: extsync.RowRule{Any: []extsync.RuleGroup{{All: []extsync.RuleCond{
			{Column: "Zustand", Op: extsync.RuleIn, Values: []string{"Rüsten"}}}}}}}},
		RowDefault: extsync.RefClean}
	req := httptest.NewRequest("GET", "/sync/"+p.ID+"?tab=target", nil)
	d := SyncProfileData{P: p, Tab: "target", CanEdit: true, Locked: true, TargetLabel: "Ticket", Target: h.syncTargetView(req, p, syncTestTables()[0], nil)}
	out := renderPage(t, tmpl, "sync_profile", d)
	for _, want := range []string{`name="r1_kind"`, `name="r2_kind"`, `name="row_default"`, `name="r_order" value="1,2"`,
		`<option value="setup" selected>Rüstzeit`, `<option value="clean" selected>Ordnung &amp; Sauberkeit`,
		`name="r1_g0_c0_col"`, `rule-preview`, "Sonst"} {
		if !strings.Contains(out, want) {
			t.Errorf("Ziel ohne %q", want)
		}
	}
	for _, kind := range []string{"fault", "ticket", "setup", "clean", "downtime"} {
		if strings.Count(out, `<option value="`+kind+`"`) < 3 { // Vorgabe + zwei Regeln
			t.Errorf("Auswahl der Zielart ohne %q in jeder Regel", kind)
		}
	}
}

// Schlägt das Laden der Nachschlagetabellen fehl, meldet die Vorschau es, statt
// ohne aufgelöste Spalten falsche Arten zu zeigen.
func TestSyncRulePreviewLookupsError(t *testing.T) {
	h, connID := syncTestHandler(t, true)
	id := syncWithSource(t, h, connID)
	h.syncLookupsHook = func(context.Context, string) ([]extsync.Lookup, error) { return nil, errors.New("kaputt") }
	q := url.Values{"row_default": {extsync.RefTicket}}
	w := syncDo(h.SyncRulePreviewFragment, "GET", "/sync/"+id+"/rule-preview?"+q.Encode(), id, nil, true)
	if body := w.Body.String(); !strings.Contains(body, "Nachschlagetabellen nicht lesbar: kaputt") || strings.Contains(body, "(Vorgabe)") {
		t.Errorf("Vorschau ohne Fehlermeldung:\n%s", body)
	}
}
