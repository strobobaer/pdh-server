package extsync

import (
	"strings"
	"testing"
)

// Störungsregel (Entwurf 3.2, 0.82.79): Gruppen mit UND, untereinander ODER.
func TestRowRuleMatch(t *testing.T) {
	rule := RowRule{Any: []RuleGroup{
		{All: []RuleCond{
			{Column: "IstStoerung", Op: RuleTrue},
			{Column: "nachschlag:GrundNr", Op: RuleIn, Values: []string{"Ölmangel", "Werkzeugbruch"}},
		}},
		{All: []RuleCond{{Column: "Art", Op: RuleIn, Values: []string{"elektrisch"}}}},
	}}
	cases := []struct {
		name  string
		row   map[string]any
		want  bool
		group int
	}{
		{"Gruppe 1 trifft", map[string]any{"IstStoerung": true, "nachschlag:GrundNr": "werkzeugbruch"}, true, 1},
		{"Gruppe 1 nur halb", map[string]any{"IstStoerung": true, "nachschlag:GrundNr": "Reinigung"}, false, 0},
		{"Gruppe 2 trifft", map[string]any{"IstStoerung": false, "Art": " Elektrisch "}, true, 2},
		{"keine Gruppe", map[string]any{"IstStoerung": "nein", "Art": "mechanisch"}, false, 0},
		{"leere Zeile", map[string]any{}, false, 0},
		{"bit als Zahl", map[string]any{"IstStoerung": int64(1), "nachschlag:GrundNr": "Ölmangel"}, true, 1},
	}
	for _, c := range cases {
		ok, g := rule.Match(c.row)
		if ok != c.want || g != c.group {
			t.Errorf("%s: %v/%d, erwartet %v/%d", c.name, ok, g, c.want, c.group)
		}
	}
}

func TestRowRuleOps(t *testing.T) {
	row := map[string]any{"a": "ja", "b": "0", "c": "", "d": "Rüsten", "e": nil}
	cases := []struct {
		c    RuleCond
		want bool
	}{
		{RuleCond{Column: "a", Op: RuleTrue}, true},
		{RuleCond{Column: "a", Op: RuleFalse}, false},
		{RuleCond{Column: "b", Op: RuleFalse}, true},
		{RuleCond{Column: "c", Op: RuleEmpty}, true},
		{RuleCond{Column: "e", Op: RuleEmpty}, true},
		{RuleCond{Column: "fehlt", Op: RuleEmpty}, true},
		{RuleCond{Column: "d", Op: RuleNotEmpty}, true},
		{RuleCond{Column: "c", Op: RuleTrue}, false},
		{RuleCond{Column: "c", Op: RuleFalse}, false},
		{RuleCond{Column: "d", Op: RuleIn, Values: []string{"reinigung", "rüsten"}}, true},
		{RuleCond{Column: "d", Op: RuleNotIn, Values: []string{"reinigung", "rüsten"}}, false},
		{RuleCond{Column: "c", Op: RuleNotIn, Values: []string{"x"}}, true},
		{RuleCond{Column: "d", Op: "unbekannt"}, false},
		// „eins von“ vergleicht Text: „x“ trifft nicht „ja“ (Codex-Befund).
		{RuleCond{Column: "a", Op: RuleIn, Values: []string{"x", "1"}}, false},
		{RuleCond{Column: "a", Op: RuleNotIn, Values: []string{"x"}}, true},
		{RuleCond{Column: "a", Op: RuleIn, Values: []string{" JA "}}, true},
	}
	for _, c := range cases {
		if got := c.c.match(row); got != c.want {
			t.Errorf("%+v: %v, erwartet %v", c.c, got, c.want)
		}
	}
}

func TestRowRuleNormalizeAndJSON(t *testing.T) {
	in := RowRule{Any: []RuleGroup{
		{All: []RuleCond{{Column: " ", Op: RuleTrue}}},
		{All: []RuleCond{
			{Column: "Grund", Op: RuleIn, Values: []string{" Öl ", "öl", "", "Bruch"}},
			{Column: "Flag", Op: RuleTrue, Values: []string{"bleibt nicht"}},
		}},
	}}
	n := in.Normalize()
	if len(n.Any) != 1 || len(n.Any[0].All) != 2 {
		t.Fatalf("Normalize: %+v", n)
	}
	if v := n.Any[0].All[0].Values; len(v) != 2 || v[0] != "Öl" || v[1] != "Bruch" {
		t.Errorf("Werte: %q", v)
	}
	if n.Any[0].All[1].Values != nil {
		t.Errorf("Werte bei ‚ist wahr‘ müssen weg: %q", n.Any[0].All[1].Values)
	}
	b, err := marshalRowRule(in)
	if err != nil {
		t.Fatal(err)
	}
	back := parseRowRule(b)
	if back.Sentence(nil) != n.Sentence(nil) {
		t.Errorf("Rundreise: %q ≠ %q", back.Sentence(nil), n.Sentence(nil))
	}
	if b, _ := marshalRowRule(RowRule{}); b != nil {
		t.Errorf("leere Regel muss NULL sein: %s", b)
	}
	if !parseRowRule([]byte("kaputt")).Empty() || !parseRowRule(nil).Empty() {
		t.Error("unlesbar/leer muss leer ergeben")
	}
}

func TestRowRuleValidate(t *testing.T) {
	known := func(c string) bool { return c == "Grund" || c == "Flag" }
	ok := RowRule{Any: []RuleGroup{{All: []RuleCond{{Column: "Grund", Op: RuleIn, Values: []string{"Öl"}}, {Column: "Flag", Op: RuleTrue}}}}}
	if err := ok.Validate(known, nil); err != nil {
		t.Errorf("gültig: %v", err)
	}
	bad := map[string]RowRule{
		"Spalte unbekannt": {Any: []RuleGroup{{All: []RuleCond{{Column: "X", Op: RuleTrue}}}}},
		"Werte fehlen":     {Any: []RuleGroup{{All: []RuleCond{{Column: "Grund", Op: RuleIn}}}}},
		"Prüfung falsch":   {Any: []RuleGroup{{All: []RuleCond{{Column: "Grund", Op: "like"}}}}},
		"zu lang":          {Any: []RuleGroup{{All: []RuleCond{{Column: "Grund", Op: RuleIn, Values: []string{strings.Repeat("x", RuleMaxValLen+1)}}}}}},
	}
	var many RowRule
	for i := 0; i <= RuleMaxGroups; i++ {
		many.Any = append(many.Any, RuleGroup{All: []RuleCond{{Column: "Flag", Op: RuleTrue}}})
	}
	bad["zu viele Gruppen"] = many
	for name, r := range bad {
		if err := r.Validate(known, nil); err == nil {
			t.Errorf("%s: angenommen", name)
		}
	}
}

func TestRowRuleSentence(t *testing.T) {
	r := RowRule{Any: []RuleGroup{
		{All: []RuleCond{{Column: "IstStoerung", Op: RuleTrue}, {Column: "g", Op: RuleIn, Values: []string{"Öl", "Bruch"}}}},
		{All: []RuleCond{{Column: "Art", Op: RuleEmpty}}},
	}}
	name := func(c string) string {
		if c == "g" {
			return "Grund.Text"
		}
		return c
	}
	want := "Störmeldung, wenn (IstStoerung ist wahr und Grund.Text ist eins von „Öl“, „Bruch“) oder (Art ist leer); sonst Ticket."
	if got := r.Sentence(name); got != want {
		t.Errorf("Satz:\n %s\nerwartet\n %s", got, want)
	}
	one := RowRule{Any: []RuleGroup{{All: []RuleCond{{Column: "F", Op: RuleFalse}}}}}
	if got := one.Sentence(nil); got != "Störmeldung, wenn F ist falsch; sonst Ticket." {
		t.Errorf("eine Gruppe: %s", got)
	}
}

// Profile von 0.82.74 (Ja/Nein-Spalte und Wert) entscheiden unverändert.
func TestEffectiveRowRuleLegacy(t *testing.T) {
	cases := []struct {
		col, val string
		want     RuleCond
	}{
		{"ist", "", RuleCond{Column: "ist", Op: RuleTrue}},
		{"ist", "Ja", RuleCond{Column: "ist", Op: RuleTrue}},
		{"ist", "0", RuleCond{Column: "ist", Op: RuleFalse}},
		{"art", "Störung", RuleCond{Column: "art", Op: RuleIn, Values: []string{"Störung"}}},
	}
	for _, c := range cases {
		r := (&Profile{RowTargetColumn: c.col, RowTargetFaultValue: c.val}).EffectiveRowRule()
		if len(r.Any) != 1 || len(r.Any[0].All) != 1 {
			t.Fatalf("%s/%s: %+v", c.col, c.val, r)
		}
		got := r.Any[0].All[0]
		if got.Column != c.want.Column || got.Op != c.want.Op || strings.Join(got.Values, ",") != strings.Join(c.want.Values, ",") {
			t.Errorf("%s/%s: %+v, erwartet %+v", c.col, c.val, got, c.want)
		}
	}
	if (&Profile{}).PerRowTarget() {
		t.Error("ohne Spalte und Regel kein Ziel je Zeile")
	}
	// Eine gespeicherte Regel gilt vor der alten Spalte.
	p := &Profile{RowTargetColumn: "alt", RowRule: RowRule{Any: []RuleGroup{{All: []RuleCond{{Column: "neu", Op: RuleTrue}}}}}}
	if cols := p.EffectiveRowRule().Columns(); len(cols) != 1 || cols[0] != "neu" {
		t.Errorf("Regel vor Spalte: %v", cols)
	}
}
