package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/modules/extsync"
)

// Störungsregel im Schritt „Ziel“ (0.82.80): Formular lesen, Editor bauen,
// Seite zeigen.

func TestSyncRuleFromForm(t *testing.T) {
	form := url.Values{
		"rg0_c0_col": {"IstStoerung"}, "rg0_c0_op": {extsync.RuleTrue},
		"rg0_c1_col": {"nachschlag:GrundNr"}, "rg0_c1_op": {extsync.RuleIn},
		"rg0_c1_v": {"Ölmangel"}, "rg0_c1_more": {"Werkzeugbruch\r\n\r\n ölmangel "},
		"rg0_c2_col": {""}, "rg0_c2_op": {extsync.RuleTrue}, // leere Zeile zum Ergänzen
		"rg1_c0_col": {"Art"}, "rg1_c0_op": {extsync.RuleEmpty}, "rg1_c0_more": {"weg"},
		"rg2_c0_col": {""}, // leere Gruppe
	}
	r := httptest.NewRequest("POST", "/", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := r.ParseForm(); err != nil {
		t.Fatal(err)
	}
	rule := syncRuleFromForm(r)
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
	if len(ev.Groups) != 2 || !ev.Groups[1].Blank {
		t.Fatalf("eine Gruppe + eine leere erwartet: %+v", ev.Groups)
	}
	if n := len(ev.Groups[0].Conds); n != 4 || !ev.Groups[0].Conds[3].Blank {
		t.Errorf("drei Bedingungen + eine leere erwartet: %d", n)
	}
	if len(ev.Unknown) != 1 || ev.Unknown[0] != "Weg" {
		t.Errorf("fehlende Spalte nicht gemeldet: %v", ev.Unknown)
	}
	if !strings.Contains(ev.Sentence, "Grund.Text ist keins von „Reinigung“") {
		t.Errorf("Satz ohne Anzeigenamen der Nachschlagetabelle: %s", ev.Sentence)
	}
	// Ohne Regel: genau eine leere Gruppe zum Anlegen.
	ev = syncRuleEdit(&extsync.Profile{}, table, nil)
	if len(ev.Groups) != 1 || !ev.Groups[0].Blank || ev.Sentence != "" {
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
				`name="rg0_c0_col"`, `<option value="Zustand" selected>`,
				`name="rg0_c0_v" value="Störung" checked`, `name="rg0_c0_v" value="Ausfall" checked`,
				`hx-get="/sync/` + p.ID + `/rule-values?g=0&amp;c=0"`,
				`name="rg1_c0_col"`, "Weitere Gruppe (ODER)",
				// Spaltenwechsel lädt die Werte der neuen Spalte (alte Häkchen weg).
				`name="rg0_c0_col" class="form-input" hx-get="/sync/` + p.ID + `/rule-values?g=0&amp;c=0" hx-trigger="change"`,
				"Störmeldung, wenn Zustand ist eins von „Störung“, „Ausfall“; sonst Ticket.",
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
	if err := c.ExecuteTemplate(&sb, "sync-rule-values", &syncRuleValuesView{G: 1, C: 2,
		Values: []syncRuleValue{{Value: "A", On: true}, {Value: "B"}}, Note: "Werte aus den ersten 2000 Zeilen der Quelle."}); err != nil {
		t.Fatal(err)
	}
	out := sb.String()
	for _, want := range []string{`id="sy-rv-1-2"`, `name="rg1_c2_v" value="A" checked`, `name="rg1_c2_v" value="B" >`, "ersten 2000 Zeilen"} {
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
	if !strings.Contains(out, "Eine Störungsregel lässt sich hier nicht mehr einschalten") || strings.Contains(out, `name="rg0_c0_col"`) {
		t.Error("festes Ziel: Hinweis fehlt oder Editor sichtbar")
	}
	d = SyncProfileData{P: p, Tab: "target", CanEdit: true, TargetLabel: "Ticket", Target: h.syncTargetView(req, p, nil, nil)}
	out = renderPage(t, tmpl, "sync_profile", d)
	if !strings.Contains(out, "Die Spalten der Quelle sind gerade nicht lesbar") || !strings.Contains(out, `name="rg0_c0_col"`) {
		t.Error("ohne Quelle: Warnung oder Editor fehlt")
	}
	d.Target = h.syncTargetView(req, p, syncTestTables()[0], nil)
	if out = renderPage(t, tmpl, "sync_profile", d); strings.Contains(out, "gerade nicht lesbar") {
		t.Error("Warnung trotz gelesener Quelle")
	}
}
