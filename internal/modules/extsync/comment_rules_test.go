package extsync

import (
	"strings"
	"testing"
	"time"
)

// Kommentar-Regeln (0.82.101, Entwurf Abschnitt 7): erste passende Regel
// bestimmt das Ziel, sonst Kommentar.

func artRule(target string, vals ...string) CommentRule {
	return CommentRule{Target: target, Rule: RowRule{Any: []RuleGroup{{All: []RuleCond{{Column: "Art", Op: RuleIn, Values: vals}}}}}}
}

func TestMatchCommentRules(t *testing.T) {
	rules := []CommentRule{artRule(CommentToAction, "M"), artRule(CommentToCause, "U")}
	for art, want := range map[any]string{"M": CommentToAction, " m ": CommentToAction, "U": CommentToCause, "": CommentToComment, nil: CommentToComment, "X": CommentToComment} {
		if got := MatchComment(rules, map[string]any{"Art": art}); got != want {
			t.Errorf("Art=%v: %q, erwartet %q", art, got, want)
		}
	}
	if got := MatchComment(nil, map[string]any{"Art": "M"}); got != CommentToComment {
		t.Errorf("ohne Regeln: %q", got)
	}
	// Die erste passende Regel gewinnt.
	two := []CommentRule{artRule(CommentToCause, "M"), artRule(CommentToAction, "M")}
	if got := MatchComment(two, map[string]any{"Art": "M"}); got != CommentToCause {
		t.Errorf("erste Regel: %q", got)
	}
	// Rüstzeit, Ordnung & Sauberkeit, Stillstand: alles Kommentar (Verlauf).
	for _, k := range []string{RefSetup, RefClean, RefDowntime} {
		if got := EffectiveCommentTarget(k, CommentToAction); got != CommentToComment {
			t.Errorf("%s: %q", k, got)
		}
	}
	if got := EffectiveCommentTarget(RefTicket, CommentToCause); got != CommentToCause {
		t.Errorf("Ticket: %q", got)
	}
}

func TestValidateCommentRules(t *testing.T) {
	known := func(c string) bool { return c == "Art" }
	ok := NormalizeCommentRules([]CommentRule{artRule(" action ", "M")})
	if err := ValidateCommentRules(ok, known, nil); err != nil {
		t.Fatalf("gültige Regel abgelehnt: %v", err)
	}
	for name, rules := range map[string][]CommentRule{
		"unbekanntes Ziel":   {artRule("ticket", "M")},
		"ohne Bedingung":     {{Target: CommentToAction}},
		"unbekannte Spalte":  {{Target: CommentToAction, Rule: RowRule{Any: []RuleGroup{{All: []RuleCond{{Column: "Typ", Op: RuleNotEmpty}}}}}}},
		"Nachschlagetabelle": {{Target: CommentToAction, Rule: RowRule{Any: []RuleGroup{{All: []RuleCond{{Column: LookupFieldPrefix + "Art", Op: RuleNotEmpty}}}}}}},
	} {
		if err := ValidateCommentRules(NormalizeCommentRules(rules), known, nil); err == nil {
			t.Errorf("%s: nicht abgelehnt", name)
		}
	}
	if cols := CommentRuleColumns([]CommentRule{artRule(CommentToAction, "M"), artRule(CommentToCause, "U")}); len(cols) != 1 || cols[0] != "Art" {
		t.Errorf("Spalten: %v", cols)
	}
}

func TestComposeCause(t *testing.T) {
	loc := time.FixedZone("X", 3600)
	a := time.Date(2026, 11, 20, 7, 0, 0, 0, time.UTC)
	b := time.Date(2026, 11, 21, 8, 30, 0, 0, time.UTC)
	got := ComposeCause("Lager defekt", []CauseEntry{{Author: "Meier", Text: "Welle gebrochen", At: &a}, {Text: "Öl fehlt", At: &b}, {Author: "Huber", Text: "ohne Zeit"}}, loc)
	want := "Lager defekt\n\n" + CauseSeparator + "\nMeier, 20.11.2026 08:00: Welle gebrochen\n21.11.2026 09:30: Öl fehlt\nHuber: ohne Zeit"
	if got != want {
		t.Fatalf("Ursache:\n%q\nerwartet\n%q", got, want)
	}
	hand, foreign := SplitCause(got)
	if hand != "Lager defekt" || !strings.HasPrefix(foreign, "Meier,") {
		t.Fatalf("Zerlegen: %q / %q", hand, foreign)
	}
	if ComposeCause("  von Hand ", nil, loc) != "von Hand" {
		t.Error("ohne übernommene Ursachen bleibt nur der Teil von Hand")
	}
	if c := ComposeCause("", []CauseEntry{{Text: "nur fremd"}}, loc); c != CauseSeparator+"\nnur fremd" {
		t.Errorf("ohne Teil von Hand: %q", c)
	}
	if j := JoinCause("Neu", foreign); j != "Neu\n\n"+CauseSeparator+"\n"+foreign {
		t.Errorf("JoinCause: %q", j)
	}
	if h, f := SplitCause("nur Hand"); h != "nur Hand" || f != "" {
		t.Errorf("ohne Trennzeile: %q / %q", h, f)
	}
}

// Die Regel-Spalten liest SelectComments mit (eine Abfrage je Seite).
func TestSelectCommentsReadsRuleColumns(t *testing.T) {
	info := kommentarInfo(true)
	info.Columns = append(info.Columns, Column{Name: "Art", Type: "nvarchar", Nullable: true})
	st, err := (&mssqlDialect{}).SelectComments(info, kommentarTabelle(), []string{"1"}, []string{"Art"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(st.SQL, "[Art]") {
		t.Fatalf("Regelspalte fehlt: %s", st.SQL)
	}
	if _, err := (&mssqlDialect{}).SelectComments(info, kommentarTabelle(), []string{"1"}, []string{"Fehlt"}); err == nil {
		t.Fatal("unbekannte Regelspalte nicht abgelehnt")
	}
	rows := CommentRows(info, kommentarTabelle(), time.UTC, []map[string]any{{"MeldungNr": int64(1), "Text": "x", "Art": "M", "Id": int64(4)}})
	if len(rows) != 1 || MatchComment([]CommentRule{artRule(CommentToAction, "M")}, rows[0].Row) != CommentToAction {
		t.Fatalf("Zeile für die Regeln fehlt: %+v", rows)
	}
}

// Vorlagen tragen die Kommentar-Regeln mit (nur zusammen mit der Kommentartabelle).
func TestTemplateCommentRules(t *testing.T) {
	ok := `{"target_type":"fault","source":{"table":"x","key_columns":["a"]},
		"comment_table":{"table":"K","fk_column":"Nr","text_column":"Text"},
		"comment_rules":[{"target":"action","rule":{"any":[{"all":[{"col":"Art","op":"in","vals":["M"]}]}]}}]}`
	tp, err := ParseTemplate([]byte(ok))
	if err != nil {
		t.Fatal(err)
	}
	if len(tp.CommentRules) != 1 || tp.CommentRules[0].Target != CommentToAction {
		t.Fatalf("Regeln: %+v", tp.CommentRules)
	}
	for name, raw := range map[string]string{
		"ohne Tabelle": `{"target_type":"fault","source":{"table":"x","key_columns":["a"]},"comment_rules":[{"target":"action","rule":{"any":[{"all":[{"col":"Art","op":"not_empty"}]}]}}]}`,
		"Ziel":         `{"target_type":"fault","source":{"table":"x","key_columns":["a"]},"comment_table":{"table":"K","fk_column":"Nr","text_column":"Text"},"comment_rules":[{"target":"loeschen","rule":{"any":[{"all":[{"col":"Art","op":"not_empty"}]}]}}]}`,
	} {
		if _, err := ParseTemplate([]byte(raw)); err == nil {
			t.Errorf("%s: angenommen", name)
		}
	}
	p := &Profile{TargetType: RefFault, CommentTable: kommentarTabelle(), CommentRules: []CommentRule{artRule(CommentToCause, "U")}}
	tpl := TemplateFromProfile(p, nil, nil)
	if len(tpl.CommentRules) != 1 || tpl.CommentRules[0].Target != CommentToCause {
		t.Fatalf("aus dem Profil: %+v", tpl.CommentRules)
	}
}

// Schlusskorrektur C-1: die Trennzeile zählt nur als eigene Zeile – mitten im
// Satz von Hand bleibt der Satz stehen.
func TestSplitCauseSeparatorOwnLine(t *testing.T) {
	inline := "Lager laut Notiz „" + CauseSeparator + "“ geprüft\nzweite Zeile"
	if h, f := SplitCause(inline); h != inline || f != "" {
		t.Fatalf("Trenner im Satz: %q / %q", h, f)
	}
	full := JoinCause(inline, "Meier: Welle")
	if h, f := SplitCause(full); h != inline || f != "Meier: Welle" {
		t.Fatalf("mit Trennzeile: %q / %q", h, f)
	}
	if h, f := SplitCause("Hand\r\n\r\n" + CauseSeparator + "\r\nfremd"); h != "Hand" || f != "fremd" {
		t.Fatalf("CRLF: %q / %q", h, f)
	}
}

// Zusatzrunde (Codex): steht die Trennzeile selbst als Zeile in einer
// übernommenen Ursache, wird sie dort unkenntlich gemacht – die einzige
// Trennzeile ist die von ComposeCause, nichts vom Fremdtext wird Handtext.
func TestComposeCauseMasksSeparatorInForeign(t *testing.T) {
	text := "Zeile eins\n" + CauseSeparator + "\nZeile drei"
	got := ComposeCause("Von Hand", []CauseEntry{{Author: "Meier", Text: text}}, time.UTC)
	hand, foreign := SplitCause(got)
	if hand != "Von Hand" || !strings.Contains(foreign, "Zeile eins") || !strings.Contains(foreign, "Zeile drei") {
		t.Fatalf("Zerlegen: %q / %q", hand, foreign)
	}
	if strings.Count(got, CauseSeparator) != 1 {
		t.Fatalf("Trennzeile %d-mal: %q", strings.Count(got, CauseSeparator), got)
	}
	if h, f := SplitCause(JoinCause("Neu", foreign)); h != "Neu" || f != foreign {
		t.Fatalf("Rundlauf: %q / %q", h, f)
	}
}

// Letzte Runde (Codex): auch der Kopf (Verfasser) einer Ursachenzeile kann die
// Trennzeile nicht einschleusen – maskiert wird die ganze Zeile.
func TestCauseLineMasksWholeLine(t *testing.T) {
	line := CauseLine(CauseEntry{Author: "Meier\n" + CauseSeparator, Text: "Welle"}, time.UTC)
	for _, l := range strings.Split(line, "\n") {
		if strings.TrimSpace(l) == CauseSeparator {
			t.Fatalf("Trennzeile im Kopf: %q", line)
		}
	}
	got := ComposeCause("Hand", []CauseEntry{{Author: CauseSeparator + "\nMeier", Text: "Welle"}}, time.UTC)
	if h, f := SplitCause(got); h != "Hand" || !strings.Contains(f, "Welle") {
		t.Fatalf("Zerlegen: %q / %q", h, f)
	}
}
