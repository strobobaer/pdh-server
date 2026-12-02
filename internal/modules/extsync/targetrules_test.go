package extsync

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func ruleIn(col string, vals ...string) RowRule {
	return RowRule{Any: []RuleGroup{{All: []RuleCond{{Column: col, Op: RuleIn, Values: vals}}}}}
}

func TestMatchTargetFirstWins(t *testing.T) {
	rs := []TargetRule{
		{Kind: RefFault, Rule: ruleIn("Art", "S")},
		{Kind: RefSetup, Rule: ruleIn("Art", "S", "R")},
	}
	k, n, _ := MatchTarget(rs, RefTicket, map[string]any{"Art": "S"})
	if k != RefFault || n != 1 {
		t.Fatal(k, n)
	}
	k, n, _ = MatchTarget(rs, RefTicket, map[string]any{"Art": "R"})
	if k != RefSetup || n != 2 {
		t.Fatal(k, n)
	}
	k, n, _ = MatchTarget(rs, RefTicket, map[string]any{"Art": "X"})
	if k != RefTicket || n != 0 {
		t.Fatal(k, n)
	}
	// Gruppe wird mitgeliefert: zweite Gruppe der ersten Regel.
	rs2 := []TargetRule{{Kind: RefClean, Rule: RowRule{Any: []RuleGroup{
		{All: []RuleCond{{Column: "Art", Op: RuleIn, Values: []string{"A"}}}},
		{All: []RuleCond{{Column: "Art", Op: RuleIn, Values: []string{"B"}}}},
	}}}}
	k, n, g := MatchTarget(rs2, RefTicket, map[string]any{"Art": "B"})
	if k != RefClean || n != 1 || g != 2 {
		t.Fatal(k, n, g)
	}
	// Regel ohne Bedingung trifft nie.
	k, n, _ = MatchTarget([]TargetRule{{Kind: RefFault}}, RefTicket, map[string]any{"Art": "S"})
	if k != RefTicket || n != 0 {
		t.Fatal(k, n)
	}
}

func TestEffectiveRulesLegacy(t *testing.T) {
	p := &Profile{TargetType: RefTicket, RowTargetColumn: "IstStoerung", RowTargetFaultValue: ""}
	rules, def := p.EffectiveRules()
	want := []TargetRule{{Kind: RefFault, Rule: legacyRowRule("IstStoerung", "")}}
	if def != RefTicket || !reflect.DeepEqual(rules, want) {
		t.Fatalf("Ja/Nein-Spalte: %+v %q", rules, def)
	}
	if !p.PerRowTarget() {
		t.Fatal("Ja/Nein-Spalte: PerRowTarget")
	}

	r := ruleIn("Grund", "Ölmangel")
	p = &Profile{TargetType: RefFault, RowRule: r}
	rules, def = p.EffectiveRules()
	if def != RefTicket || !reflect.DeepEqual(rules, []TargetRule{{Kind: RefFault, Rule: r}}) {
		t.Fatalf("Störungsregel: %+v %q", rules, def)
	}

	p = &Profile{TargetType: RefFault}
	rules, def = p.EffectiveRules()
	if rules != nil || def != "" || p.PerRowTarget() {
		t.Fatalf("ohne Regel: %+v %q", rules, def)
	}

	// Neue Angaben gehen den alten vor.
	p = &Profile{TargetType: RefTicket, RowTargetColumn: "IstStoerung",
		RowRules: []TargetRule{{Kind: RefSetup, Rule: r}}, RowDefault: RefClean}
	rules, def = p.EffectiveRules()
	if def != RefClean || len(rules) != 1 || rules[0].Kind != RefSetup {
		t.Fatalf("Regel-Liste: %+v %q", rules, def)
	}
	// Nur Vorgabe-Art, keine Regel: Regel-Modus an.
	p = &Profile{TargetType: RefTicket, RowDefault: RefDowntime}
	rules, def = p.EffectiveRules()
	if def != RefDowntime || len(rules) != 0 || !p.PerRowTarget() {
		t.Fatalf("nur Vorgabe: %+v %q", rules, def)
	}
	var nilP *Profile
	if r, d := nilP.EffectiveRules(); r != nil || d != "" {
		t.Fatal("nil-Profil")
	}
}

func TestValidateTargetRules(t *testing.T) {
	ok := []TargetRule{{Kind: RefFault, Rule: ruleIn("Art", "S")}}
	if err := ValidateTargetRules(ok, RefTicket, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := ValidateTargetRules(nil, RefSetup, nil, nil); err != nil {
		t.Fatalf("nur Vorgabe: %v", err)
	}
	if err := ValidateTargetRules(nil, "", nil, nil); err != nil {
		t.Fatalf("Regel-Modus aus: %v", err)
	}
	if err := ValidateTargetRules([]TargetRule{{Kind: "wartung", Rule: ruleIn("Art", "S")}}, RefTicket, nil, nil); err == nil {
		t.Fatal("unbekannte Art angenommen")
	}
	if err := ValidateTargetRules(ok, "wartung", nil, nil); err == nil {
		t.Fatal("unbekannte Vorgabe-Art angenommen")
	}
	many := make([]TargetRule, MaxTargetRules+1)
	for i := range many {
		many[i] = TargetRule{Kind: RefFault, Rule: ruleIn("Art", "S")}
	}
	if err := ValidateTargetRules(many, RefTicket, nil, nil); err == nil {
		t.Fatal("zu viele Regeln angenommen")
	}
	empty := []TargetRule{{Kind: RefFault, Rule: ruleIn("Art", "S")}, {Kind: RefSetup}}
	if err := ValidateTargetRules(empty, RefTicket, nil, nil); err == nil || err.Error() != "Regel 2 hat keine Bedingung" {
		t.Fatalf("Regel ohne Bedingung: %v", err)
	}
	if err := ValidateTargetRules(ok, "", nil, nil); err == nil {
		t.Fatal("Regeln ohne Vorgabe-Art angenommen")
	}
	known := func(c string) bool { return c == "Art" }
	name := func(c string) string { return "„" + c + "“" }
	bad := []TargetRule{{Kind: RefFault, Rule: ruleIn("Gibtsnicht", "S")}}
	err := ValidateTargetRules(bad, RefTicket, known, name)
	if err == nil || !strings.Contains(err.Error(), "Gibtsnicht") || !strings.Contains(err.Error(), "Regel 1") {
		t.Fatalf("unbekannte Spalte: %v", err)
	}
}

func TestRuleKinds(t *testing.T) {
	rs := []TargetRule{
		{Kind: RefFault, Rule: ruleIn("Art", "S")},
		{Kind: RefTicket, Rule: ruleIn("Art", "T")},
		{Kind: RefFault, Rule: ruleIn("Art", "U")},
		{Kind: RefSetup, Rule: ruleIn("Art", "R")},
	}
	got := RuleKinds(rs, RefTicket)
	if want := []string{RefTicket, RefFault, RefSetup}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if got := RuleKinds(nil, RefDowntime); !reflect.DeepEqual(got, []string{RefDowntime}) {
		t.Fatal(got)
	}
	if got := RuleKinds(nil, ""); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestTargetKindLabel(t *testing.T) {
	for k, want := range map[string]string{RefFault: "Störmeldung", RefTicket: "Ticket", RefSetup: "Rüstzeit",
		RefClean: "Ordnung & Sauberkeit", RefDowntime: "Stillstand", "x": "x"} {
		if got := TargetKindLabel(k); got != want {
			t.Errorf("%s: %q", k, got)
		}
	}
	if len(TargetKinds) != 5 {
		t.Fatal(TargetKinds)
	}
}

func TestCheckFieldsRuleKinds(t *testing.T) {
	// Profilziel Störung, Regeln mit Ticket: beide Feldsätze, Störung zuerst.
	p := &Profile{TargetType: RefFault, RowRules: []TargetRule{{Kind: RefTicket, Rule: ruleIn("Art", "T")}}, RowDefault: RefFault}
	fs := CheckFields(p)
	idx := fieldIndex(fs)
	for _, k := range []string{"severity", "priority", "downtime_reason_id"} {
		if _, ok := idx[k]; !ok {
			t.Fatalf("Feld %s fehlt", k)
		}
	}
	if fs[2].Key != "severity" {
		t.Fatalf("Profilziel nicht zuerst: %s", fs[2].Key)
	}
	// Nur Ticket in den Regeln, Profilziel Ticket: nur Ticket-Felder.
	p = &Profile{TargetType: RefTicket, RowDefault: RefTicket}
	if _, ok := fieldIndex(CheckFields(p))["severity"]; ok {
		t.Fatal("Störungsfeld bei reinem Ticket-Regelmodus")
	}
}

func TestTargetRulesRoundTrip(t *testing.T) {
	rs := []TargetRule{{Kind: RefFault, Rule: RowRule{Any: []RuleGroup{{All: []RuleCond{{Column: " Art ", Op: RuleIn, Values: []string{"S", "s", ""}}}}}}}}
	b, err := marshalTargetRules(rs)
	if err != nil || b == nil {
		t.Fatal(err)
	}
	got := parseTargetRules(b)
	if len(got) != 1 || got[0].Kind != RefFault || got[0].Rule.Any[0].All[0].Column != "Art" || len(got[0].Rule.Any[0].All[0].Values) != 1 {
		t.Fatalf("%+v", got)
	}
	if b, _ := marshalTargetRules(nil); b != nil {
		t.Fatal("leer muss NULL sein")
	}
	if got := parseTargetRules([]byte("kaputt")); got != nil {
		t.Fatal("unlesbar muss leer sein")
	}
}

// Rüstzeiten, Ordnung & Sauberkeit und Stillstände werden nie hinausgeschrieben
// (Festlegung 14): der Eintrag ist erledigt, das Fremdsystem bleibt unberührt.
func TestOutboundSkipsInboundOnlyKinds(t *testing.T) {
	for _, kind := range []string{RefSetup, RefClean, RefDowntime} {
		ff := newFakeForeign(fakeMeldungenInfo(true))
		o := &Outbound{Store: &Store{}}
		p := &Profile{ID: "p", TargetType: RefTicket, KeyColumns: []string{"Nr"}}
		link := &Link{ID: "l", ProfileID: "p", ForeignKey: `["1"]`, RefType: kind}
		item := OutboxItem{LinkID: "l", Kind: KindUpdate, Payload: []byte(`{"fields":{"title":"x"}}`)}
		res, err := o.Process(context.Background(), item, link, p, nil, ff, fakeDialect{}, true)
		if err != nil || !res.Done {
			t.Fatalf("%s: %+v %v", kind, res, err)
		}
		if ff.queries != 0 || ff.execs != 0 {
			t.Fatalf("%s: Fremdsystem angefasst (%d Abfragen, %d Befehle)", kind, ff.queries, ff.execs)
		}
	}
}
