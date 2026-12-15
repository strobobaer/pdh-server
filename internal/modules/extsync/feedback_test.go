package extsync

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/actionnote"
)

// Rückmeldung ins Fremdsystem (0.82.109): Angaben am Profil und ihre Prüfung.

// feedbackInfo: Meldungstabelle wie im Betrieb – Ja/Nein „Resolved“, Text
// „ResolvedBy“, Zeit „FaultEnd“, Bedingung „NeedsResolvement“.
func feedbackInfo() *TableInfo {
	info := setupInfo()
	info.Columns = append(info.Columns,
		Column{Name: "Resolved", Type: "bit"},
		Column{Name: "NeedsResolvement", Type: "bit"},
		Column{Name: "ResolvedBy", Type: "nvarchar", Nullable: true, MaxLen: 20},
		Column{Name: "FaultEnd", Type: "datetime2", Nullable: true},
		Column{Name: "Dauer", Type: "int", IsComputed: true},
		Column{Name: "Lfd", Type: "int", IsIdentity: true},
		Column{Name: "EndeZone", Type: "datetimeoffset", Nullable: true},
		Column{Name: "Stufe", Type: "int"},
		Column{Name: "StufeN", Type: "smallint", Nullable: true},
		Column{Name: "Menge", Type: "decimal"},
		Column{Name: "Notiz", Type: "ntext", Nullable: true})
	return info
}

func fullFeedback() *Feedback {
	return &Feedback{Close: true, DoneColumn: "Resolved", DoneValue: "1", OpenValue: "0",
		EndColumn: "FaultEnd", ByColumn: "ResolvedBy", Actions: true,
		Only: RowRule{Any: []RuleGroup{{All: []RuleCond{{Column: "NeedsResolvement", Op: RuleTrue}}}}}}
}

func feedbackProfile() *Profile {
	p := setupProfile()
	p.CommentTable = setupComments()
	p.Feedback = fullFeedback()
	return p
}

func TestCheckFeedback(t *testing.T) {
	const gibtsNicht = "Rückmeldung: Spalte ‚X‘ gibt es in ‚dbo.Meldungen‘ nicht"
	cases := []struct {
		name  string
		edit  func(p *Profile)
		maps  []FieldMap
		noWr  bool
		wants []string // genau diese Meldungen, in dieser Reihenfolge
	}{
		{name: "vollständig"},
		{name: "nie gespeichert", edit: func(p *Profile) { p.Feedback = nil }, noWr: true},
		{name: "ganz aus, auch ohne Schreiben", edit: func(p *Profile) { p.Feedback.Close, p.Feedback.Actions = false, false }, noWr: true},
		{name: "Schreiben nicht erlaubt", noWr: true,
			wants: []string{"Rückmeldung: Schreiben ist an der Verbindung nicht erlaubt"}},
		{name: "Erledigt unbekannt", edit: func(p *Profile) { p.Feedback.DoneColumn = "X" }, wants: []string{gibtsNicht}},
		{name: "Beendet am unbekannt", edit: func(p *Profile) { p.Feedback.EndColumn = "X" }, wants: []string{gibtsNicht}},
		{name: "Beendet von unbekannt", edit: func(p *Profile) { p.Feedback.ByColumn = "X" }, wants: []string{gibtsNicht}},
		{name: "Bedingung auf unbekannter Spalte", edit: func(p *Profile) { p.Feedback.Only.Any[0].All[0].Column = "X" }, wants: []string{gibtsNicht}},
		{name: "keine Spalte", edit: func(p *Profile) { p.Feedback.DoneColumn, p.Feedback.EndColumn, p.Feedback.ByColumn = "", "", "" },
			wants: []string{"Rückmeldung: wähle mindestens eine Spalte für Erledigt, Beendet am oder Beendet von"}},
		{name: "keine Spalte, nur Maßnahmen", edit: func(p *Profile) { p.Feedback = &Feedback{Actions: true} }},
		{name: "nur Beendet am", edit: func(p *Profile) { p.Feedback = &Feedback{Close: true, EndColumn: "FaultEnd"} }},
		{name: "nur Beendet von", edit: func(p *Profile) { p.Feedback = &Feedback{Close: true, ByColumn: "ResolvedBy"} }},
		{name: "Wert für erledigt fehlt", edit: func(p *Profile) { p.Feedback.DoneColumn, p.Feedback.DoneValue = "Zustand", " " },
			wants: []string{"Rückmeldung: Wert für erledigt fehlt"}},
		{name: "Werte gleich", edit: func(p *Profile) {
			p.Feedback.DoneColumn, p.Feedback.DoneValue, p.Feedback.OpenValue = "Zustand", "Fertig", " fertig "
		},
			wants: []string{"Rückmeldung: Wert für erledigt und Wert für offen sind gleich"}},
		{name: "Ja/Nein: gleich in anderer Schreibweise", edit: func(p *Profile) { p.Feedback.DoneValue, p.Feedback.OpenValue = "true", "1" },
			wants: []string{"Rückmeldung: Wert für erledigt und Wert für offen sind gleich"}},
		{name: "Ja/Nein: true und false", edit: func(p *Profile) { p.Feedback.DoneValue, p.Feedback.OpenValue = "True", "false" }},
		{name: "Ja/Nein: umgekehrt", edit: func(p *Profile) { p.Feedback.DoneValue, p.Feedback.OpenValue = "0", "1" }},
		{name: "Ja/Nein: fremder Wert", edit: func(p *Profile) { p.Feedback.DoneValue = "ja" },
			wants: []string{"Rückmeldung: Ja/Nein-Spalte ‚Resolved‘ nimmt nur 1, 0, true oder false"}},
		{name: "Ja/Nein: Wert für offen fehlt", edit: func(p *Profile) { p.Feedback.OpenValue = "" },
			wants: []string{"Rückmeldung: Ja/Nein-Spalte ‚Resolved‘ nimmt nur 1, 0, true oder false"}},
		{name: "Text: Wert für offen leer ist erlaubt", edit: func(p *Profile) {
			p.Feedback.DoneColumn, p.Feedback.DoneValue, p.Feedback.OpenValue = "Zustand", "fertig", ""
		}},
		{name: "doppelt gewählt", edit: func(p *Profile) {
			p.Feedback.DoneColumn, p.Feedback.DoneValue, p.Feedback.ByColumn = "Zustand", "fertig", "Zustand"
		},
			wants: []string{"Rückmeldung: Spalte ‚Zustand‘ ist doppelt gewählt"}},
		{name: "Schlüssel", edit: func(p *Profile) { p.Feedback.ByColumn = "MeldungNr" },
			wants: []string{"Rückmeldung: Spalte ‚MeldungNr‘ ist Schlüssel, berechnet oder Identität"}},
		{name: "berechnet", edit: func(p *Profile) { p.Feedback.ByColumn = "Dauer" },
			wants: []string{"Rückmeldung: Spalte ‚Dauer‘ ist Schlüssel, berechnet oder Identität"}},
		{name: "Identität", edit: func(p *Profile) { p.Feedback.ByColumn = "Lfd" },
			wants: []string{"Rückmeldung: Spalte ‚Lfd‘ ist Schlüssel, berechnet oder Identität"}},
		{name: "Bedingung auf dem Schlüssel ist erlaubt", edit: func(p *Profile) {
			p.Feedback.Only.Any[0].All[0] = RuleCond{Column: "MeldungNr", Op: RuleNotEmpty}
		}},
		{name: "geht schon hinaus", maps: []FieldMap{{ForeignColumn: "Resolved", PDHField: "status", Direction: DirOut}},
			wants: []string{"Rückmeldung: Spalte ‚Resolved‘ geht schon über die Zuordnungen hinaus"}},
		{name: "geht in beide Richtungen", maps: []FieldMap{{ForeignColumn: "FaultEnd", PDHField: "due_date", Direction: DirBoth}},
			wants: []string{"Rückmeldung: Spalte ‚FaultEnd‘ geht schon über die Zuordnungen hinaus"}},
		{name: "kommt nur herein", maps: []FieldMap{
			{ForeignColumn: "Resolved", PDHField: "status", Direction: DirIn},
			{ForeignColumn: "FaultEnd", PDHField: "closed_at", Direction: DirIn}}},
		{name: "Bedingungsspalte darf hinausgehen", maps: []FieldMap{{ForeignColumn: "NeedsResolvement", PDHField: "title", Direction: DirOut}}},
		{name: "Beendet am ohne Zeitspalte", edit: func(p *Profile) { p.Feedback.EndColumn = "Beschreibung" },
			wants: []string{"Rückmeldung: ‚Beendet am‘ braucht eine Datums- oder Zeitspalte"}},
		{name: "Beendet am mit Zone", edit: func(p *Profile) { p.Feedback.EndColumn = "EndeZone" }},
		{name: "Maßnahmen ohne Kommentartabelle", edit: func(p *Profile) { p.CommentTable = nil },
			wants: []string{"Rückmeldung: Maßnahmen brauchen eine Kommentartabelle"}},
		{name: "Beenden ohne Kommentartabelle", edit: func(p *Profile) { p.CommentTable, p.Feedback.Actions = nil, false }},
		{name: "Beenden aus: gemerkte Spalten zählen nicht", edit: func(p *Profile) { p.Feedback.Close, p.Feedback.DoneColumn = false, "X" }},
		// Zahlenspalte: Beide Werte sind Zahlen; „offen“ leer nur, wenn die Spalte NULL erlaubt.
		{name: "Zahl: Werte sind Zahlen", edit: func(p *Profile) {
			p.Feedback.DoneColumn, p.Feedback.DoneValue, p.Feedback.OpenValue = "Stufe", "5", "0"
		}},
		{name: "Zahl: mit Komma-Zahl", edit: func(p *Profile) {
			p.Feedback.DoneColumn, p.Feedback.DoneValue, p.Feedback.OpenValue = "Menge", "2.5", "-1"
		}},
		{name: "Zahl: erledigt ist keine Zahl", edit: func(p *Profile) {
			p.Feedback.DoneColumn, p.Feedback.DoneValue, p.Feedback.OpenValue = "Stufe", "ja", "0"
		},
			wants: []string{"Rückmeldung: Wert für erledigt ‚ja‘ ist keine Zahl – Spalte ‚Stufe‘ nimmt nur Zahlen"}},
		{name: "Zahl: offen ist keine Zahl", edit: func(p *Profile) {
			p.Feedback.DoneColumn, p.Feedback.DoneValue, p.Feedback.OpenValue = "Stufe", "5", "aus"
		},
			wants: []string{"Rückmeldung: Wert für offen ‚aus‘ ist keine Zahl – Spalte ‚Stufe‘ nimmt nur Zahlen"}},
		{name: "Zahl: Sonderwerte sind keine Zahlen", edit: func(p *Profile) {
			p.Feedback.DoneColumn, p.Feedback.DoneValue, p.Feedback.OpenValue = "Menge", "NaN", "0x10"
		},
			wants: []string{"Rückmeldung: Wert für erledigt ‚NaN‘ ist keine Zahl – Spalte ‚Menge‘ nimmt nur Zahlen",
				"Rückmeldung: Wert für offen ‚0x10‘ ist keine Zahl – Spalte ‚Menge‘ nimmt nur Zahlen"}},
		{name: "Zahl: offen leer, Spalte erlaubt NULL", edit: func(p *Profile) {
			p.Feedback.DoneColumn, p.Feedback.DoneValue, p.Feedback.OpenValue = "StufeN", "1", ""
		}},
		{name: "Zahl: offen leer, Spalte erlaubt kein NULL", edit: func(p *Profile) {
			p.Feedback.DoneColumn, p.Feedback.DoneValue, p.Feedback.OpenValue = "Stufe", "1", ""
		},
			wants: []string{"Rückmeldung: Wert für offen fehlt – Spalte ‚Stufe‘ erlaubt keinen leeren Wert"}},
		{name: "Zahl: gleich in anderer Schreibweise", edit: func(p *Profile) {
			p.Feedback.DoneColumn, p.Feedback.DoneValue, p.Feedback.OpenValue = "Stufe", "1", "1.0"
		},
			wants: []string{"Rückmeldung: Wert für erledigt und Wert für offen sind gleich"}},
		{name: "Beendet von: Text, auch lang", edit: func(p *Profile) { p.Feedback.ByColumn = "Notiz" }},
		{name: "Beendet von: Zahlenspalte", edit: func(p *Profile) { p.Feedback.ByColumn = "Stufe" },
			wants: []string{"Rückmeldung: ‚Beendet von‘ braucht eine Textspalte"}},
		{name: "Beendet von: Ja/Nein-Spalte", edit: func(p *Profile) { p.Feedback.ByColumn = "NeedsResolvement" },
			wants: []string{"Rückmeldung: ‚Beendet von‘ braucht eine Textspalte"}},
		{name: "Beendet von: Zeitspalte", edit: func(p *Profile) { p.Feedback.ByColumn = "Faellig" },
			wants: []string{"Rückmeldung: ‚Beendet von‘ braucht eine Textspalte"}},
		{name: "Bedingung ohne Werte", edit: func(p *Profile) { p.Feedback.Only.Any[0].All[0] = RuleCond{Column: "Prio", Op: RuleIn} },
			wants: []string{"Rückmeldung: ‚Nur wenn …‘ – Gruppe 1: Bei ‚Prio ist eins von‘ bitte mindestens einen Wert wählen"}},
		{name: "mehrere Befunde", edit: func(p *Profile) {
			p.Feedback.DoneValue, p.CommentTable = "", nil
			p.Feedback.DoneColumn = "Zustand"
			p.Feedback.EndColumn = "Titel"
		},
			wants: []string{"Rückmeldung: Wert für erledigt fehlt",
				"Rückmeldung: ‚Beendet am‘ braucht eine Datums- oder Zeitspalte",
				"Rückmeldung: Maßnahmen brauchen eine Kommentartabelle"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := feedbackProfile()
			if c.edit != nil {
				c.edit(p)
			}
			var got []string
			for _, e := range CheckFeedback(feedbackInfo(), p, c.maps, !c.noWr) {
				got = append(got, e.Message)
			}
			if !reflect.DeepEqual(got, c.wants) {
				t.Errorf("Befunde\n  %s\nerwartet\n  %s", strings.Join(got, "\n  "), strings.Join(c.wants, "\n  "))
			}
		})
	}
	if errs := CheckFeedback(nil, feedbackProfile(), nil, true); len(errs) != 1 {
		t.Errorf("ohne gelesenen Aufbau: %+v", errs)
	}
	if errs := CheckFeedback(nil, nil, nil, true); len(errs) != 0 {
		t.Errorf("ohne Profil: %+v", errs)
	}
}

// Schreibt das Profil nur über die Rückmeldung (keine hinausgehende Zuordnung, keine
// Maßnahmen), ist trotzdem der Schreibversuch nötig.
func TestNeedsWriteTestFeedback(t *testing.T) {
	inOnly := []FieldMap{{ForeignColumn: "Titel", PDHField: "title", Direction: DirIn}}
	for _, c := range []struct {
		name string
		fb   *Feedback
		ct   *CommentTable
		want bool
	}{
		{"nie gespeichert", nil, nil, false},
		{"alles aus", &Feedback{DoneColumn: "Resolved"}, nil, false},
		{"nur Beenden", &Feedback{Close: true, DoneColumn: "Resolved", DoneValue: "1"}, nil, true},
		{"Maßnahmen mit Kommentartabelle", &Feedback{Actions: true}, setupComments(), true},
		{"Maßnahmen ohne Kommentartabelle", &Feedback{Actions: true}, nil, false},
	} {
		p := setupProfile()
		p.Feedback, p.CommentTable = c.fb, c.ct
		if got := NeedsWriteTest(inOnly, p); got != c.want {
			t.Errorf("%s: %v, erwartet %v", c.name, got, c.want)
		}
	}
}

// Die Rückmeldung gehört zur Prüfung vor dem Scharfschalten (CheckMaps).
func TestCheckMapsIncludesFeedback(t *testing.T) {
	d := mustDialect(t)
	p := feedbackProfile()
	if errs := CheckMaps(d, feedbackInfo(), commentsWithResolving(), p, nil, true); len(errs) != 0 {
		t.Fatalf("vollständig: %+v", errs)
	}
	p.Feedback.DoneColumn = "X"
	errs := CheckMaps(d, feedbackInfo(), commentsWithResolving(), p, nil, true)
	if len(errs) != 1 || !strings.HasPrefix(errs[0].Message, "Rückmeldung: Spalte ‚X‘") {
		t.Fatalf("Befunde: %+v", errs)
	}
	p.Feedback = nil
	if errs := CheckMaps(d, feedbackInfo(), commentsWithResolving(), p, nil, true); len(errs) != 0 {
		t.Fatalf("ohne Rückmeldung: %+v", errs)
	}
}

func TestCheckCommentTableFeedbackColumn(t *testing.T) {
	info := commentsWithResolving()
	for col, want := range map[string]string{
		"":          "",
		"IstLsg":    "",
		"LsgZahl":   "",
		"Fehlt":     "Kommentare: Spalte ‚Fehlt‘ gibt es in ‚dbo.MeldungKommentare‘ nicht",
		"Verfasser": "Kommentare: Spalte ‚Verfasser‘ für ‚Lösung‘ ist keine Ja/Nein- oder Zahlenspalte",
		"Zeit":      "Kommentare: Spalte ‚Zeit‘ für ‚Lösung‘ ist keine Ja/Nein- oder Zahlenspalte",
		// Sonst stünde im Verweis auf die Meldung eine 0 oder 1.
		"MeldungNr": "Kommentare: Spalte ‚MeldungNr‘ ist doppelt gewählt",
		// Schlüssel, berechnete und fortlaufende Spalten schreibt das PDH nie.
		"Id":           "Kommentare: Spalte ‚Id‘ für ‚Lösung‘ ist Schlüssel, berechnet oder Identität",
		"LsgBerechnet": "Kommentare: Spalte ‚LsgBerechnet‘ für ‚Lösung‘ ist Schlüssel, berechnet oder Identität",
		"LsgLfd":       "Kommentare: Spalte ‚LsgLfd‘ für ‚Lösung‘ ist Schlüssel, berechnet oder Identität",
	} {
		p := setupProfile()
		p.Feedback = &Feedback{} // die Spalte gehört zum Schritt „Rückmeldung“ (B1)
		p.CommentTable = setupComments()
		p.CommentTable.ResolvingColumn = col
		var got []string
		for _, e := range CheckCommentTable(setupInfo(), info, p, true) {
			got = append(got, e.Message)
		}
		if strings.Join(got, " · ") != want {
			t.Errorf("Spalte %q: %q, erwartet %q", col, got, want)
		}
	}
}

func TestFeedbackKeepResolving(t *testing.T) {
	old := &CommentTable{Schema: "dbo", Table: "Kommentare", ResolvingColumn: "IstLsg"}
	for _, c := range []struct {
		name string
		ct   *CommentTable
		old  *CommentTable
		want string
	}{
		{"gleiche Tabelle", &CommentTable{Schema: "DBO", Table: "kommentare"}, old, "IstLsg"},
		{"andere Tabelle", &CommentTable{Schema: "dbo", Table: "Notizen"}, old, ""},
		{"anderes Schema", &CommentTable{Schema: "erp", Table: "Kommentare"}, old, ""},
		{"neu gewählt", &CommentTable{Schema: "dbo", Table: "Kommentare", ResolvingColumn: "Neu"}, old, "Neu"},
		{"vorher keine", &CommentTable{Schema: "dbo", Table: "Kommentare"}, nil, ""},
	} {
		if c.ct.KeepResolving(c.old); c.ct.ResolvingColumn != c.want {
			t.Errorf("%s: %q, erwartet %q", c.name, c.ct.ResolvingColumn, c.want)
		}
	}
	(*CommentTable)(nil).KeepResolving(old)
}

func commentsWithResolving() *TableInfo {
	info := kommentareInfo()
	info.Columns = append(info.Columns, Column{Name: "IstLsg", Type: "bit"}, Column{Name: "LsgZahl", Type: "tinyint", Nullable: true},
		Column{Name: "LsgBerechnet", Type: "bit", IsComputed: true}, Column{Name: "LsgLfd", Type: "int", IsIdentity: true},
		Column{Name: "LsgVersion", Type: "int", IsRowVersion: true})
	return info
}

func TestFeedbackColumnsAndActive(t *testing.T) {
	var none *Feedback
	if none.Active() || len(none.Columns()) != 0 {
		t.Error("nie gespeichert: weder aktiv noch Spalten")
	}
	for _, c := range []struct {
		f    Feedback
		want bool
	}{{Feedback{}, false}, {Feedback{Close: true}, true}, {Feedback{Actions: true}, true}} {
		if c.f.Active() != c.want {
			t.Errorf("%+v: Active = %v", c.f, c.f.Active())
		}
	}
	f := fullFeedback()
	f.Only.Any = append(f.Only.Any, RuleGroup{All: []RuleCond{{Column: "Resolved", Op: RuleFalse}, {Column: "Prio", Op: RuleNotEmpty}}})
	if got, want := f.Columns(), []string{"Resolved", "FaultEnd", "ResolvedBy", "NeedsResolvement", "Prio"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Spalten %v, erwartet %v", got, want)
	}
}

// Die Namen im JSON gehören zum gespeicherten Stand (Auslöser in Migration 253,
// Vorlagen, KI-Zugang) und dürfen sich nicht ändern.
func TestFeedbackJSON(t *testing.T) {
	b, err := json.Marshal(fullFeedback())
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"close":true,"done_column":"Resolved","done_value":"1","open_value":"0","end_column":"FaultEnd","by_column":"ResolvedBy",` +
		`"only":{"any":[{"all":[{"col":"NeedsResolvement","op":"true"}]}]},"actions":true}`
	if string(b) != want {
		t.Errorf("JSON %s\nerwartet %s", b, want)
	}
	if b, _ = json.Marshal(setupComments()); strings.Contains(string(b), "Resolving") {
		t.Errorf("ohne Spalte für Lösung muss das JSON gleich bleiben: %s", b)
	}
}

// Ohne gespeicherten Schritt „Rückmeldung“ bleibt der Fingerabdruck, wie er bis
// 0.82.106 war – sonst gälten offene KI-Vorschläge und Vorschauen nicht mehr.
func TestFeedbackFingerprint(t *testing.T) {
	base := func() *Profile {
		p := setupProfile()
		p.Name, p.IntervalMinutes, p.MaxNew = "Rueckmeldung", 5, 200
		return p
	}
	fp := func(p *Profile) string { return ProfileFingerprint(p, nil, nil) }
	p := base()
	if got := fp(p); got != "f15b9076310fc5ccbd842808e29b4310545cb2788d3a94d88dfd803b434d72fe" {
		t.Errorf("Profil ohne Rückmeldung hat einen anderen Fingerabdruck: %s", got)
	}
	p.CommentTable = setupComments()
	if got := fp(p); got != "0517491053edd05142f00d93e5558ff42cb93677b76d4123c13e22e03722e179" {
		t.Errorf("Profil mit Kommentartabelle hat einen anderen Fingerabdruck: %s", got)
	}
	plain := fp(p)
	at := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
	p.FeedbackFrom = &at
	if fp(p) != plain {
		t.Error("FeedbackFrom darf nicht eingehen")
	}
	// Ohne gespeicherte Rückmeldung zählt die Spalte für „Lösung“ nicht (B1), mit ihr schon.
	p.CommentTable.ResolvingColumn = "IstLsg"
	if fp(p) != plain {
		t.Error("Spalte für Lösung ändert ohne Rückmeldung den Fingerabdruck")
	}
	p.Feedback = &Feedback{}
	withFb := fp(p)
	p.CommentTable.ResolvingColumn = ""
	if fp(p) == withFb {
		t.Error("Spalte für Lösung ändert mit Rückmeldung den Fingerabdruck nicht")
	}

	p = base()
	p.Feedback = &Feedback{}
	if fp(p) == fp(base()) {
		t.Error("gespeicherter, ausgeschalteter Schritt ist etwas anderes als nie gespeichert")
	}
	p.Feedback = fullFeedback()
	f0 := fp(p)
	for name, change := range map[string]func(f *Feedback){
		"Close":      func(f *Feedback) { f.Close = false },
		"DoneColumn": func(f *Feedback) { f.DoneColumn = "Zustand" },
		"DoneValue":  func(f *Feedback) { f.DoneValue = "true" },
		"OpenValue":  func(f *Feedback) { f.OpenValue = "false" },
		"EndColumn":  func(f *Feedback) { f.EndColumn = "" },
		"ByColumn":   func(f *Feedback) { f.ByColumn = "" },
		"Only":       func(f *Feedback) { f.Only.Any[0].All[0].Op = RuleFalse },
		"Actions":    func(f *Feedback) { f.Actions = false },
	} {
		p.Feedback = fullFeedback()
		change(p.Feedback)
		if fp(p) == f0 {
			t.Errorf("%s ändert den Fingerabdruck nicht", name)
		}
	}
	p.Feedback = fullFeedback()
	if fp(p) != f0 {
		t.Error("Fingerabdruck nicht stabil")
	}
	// Jede Angabe der Rückmeldung muss oben vorkommen.
	if n := reflect.TypeOf(Feedback{}).NumField(); n != 8 {
		t.Errorf("Feedback hat %d Angaben – den Test oben ergänzen", n)
	}
}

// --- Werte und Vorbedingungen (Aufgabe 2) ---

func fbRow(resolved any, needs any, by any, end any) map[string]any {
	return map[string]any{"Resolved": resolved, "NeedsResolvement": needs, "ResolvedBy": by, "FaultEnd": end}
}

func fbRec() FeedbackRecord {
	return FeedbackRecord{Closed: true, ClosedAt: time.Date(2026, 12, 5, 9, 30, 15, 123, time.UTC),
		Resolution: "Motor getauscht", Actor: FeedbackActor{UserID: "u1", Name: "Anna Muster"}}
}

func TestPlanClose(t *testing.T) {
	d := &mssqlDialect{}
	info := feedbackInfo()
	berlin, _ := time.LoadLocation("Europe/Berlin")
	endText := "2026-12-05T10:30:15Z" // 09:30:15 UTC als Wanduhr in Berlin, auf Sekunden
	run := func(f *Feedback, row map[string]any, rec FeedbackRecord, st *CloseState) ClosePlan {
		t.Helper()
		pl, err := PlanClose(f, info, d, row, rec, st, berlin)
		if err != nil {
			t.Fatal(err)
		}
		return pl
	}
	t.Run("Bedingung falsch", func(t *testing.T) {
		pl := run(fullFeedback(), fbRow(false, false, nil, nil), fbRec(), nil)
		if pl.Skip != "condition" || len(pl.Set) != 0 {
			t.Fatalf("%+v", pl)
		}
	})
	t.Run("schon erledigt", func(t *testing.T) {
		pl := run(fullFeedback(), fbRow(true, true, nil, nil), fbRec(), nil)
		if pl.Skip != "already" || pl.Own {
			t.Fatalf("%+v", pl)
		}
	})
	t.Run("Phase sending mit gleichen Werten ist unser", func(t *testing.T) {
		st := &CloseState{Phase: "sending", Values: map[string]string{"Resolved": "1", "ResolvedBy": "Anna Muster", "FaultEnd": endText}, EndOwn: true}
		pl := run(fullFeedback(), fbRow(true, true, "Anna Muster", time.Date(2026, 12, 5, 10, 30, 15, 0, time.UTC)), fbRec(), st)
		if !pl.Own || pl.Skip != "" || len(pl.Set) != 0 {
			t.Fatalf("%+v", pl)
		}
	})
	t.Run("Phase sending mit abweichendem Wert ist already", func(t *testing.T) {
		st := &CloseState{Phase: "sending", Values: map[string]string{"Resolved": "1", "ResolvedBy": "Anna Muster"}}
		pl := run(fullFeedback(), fbRow(true, true, "Bert", nil), fbRec(), st)
		if pl.Own || pl.Skip != "already" {
			t.Fatalf("%+v", pl)
		}
	})
	t.Run("Ende schon gesetzt bleibt", func(t *testing.T) {
		pl := run(fullFeedback(), fbRow(false, true, nil, time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)), fbRec(), nil)
		if pl.EndOwn || pl.Set["FaultEnd"] != nil || pl.Set["Resolved"] != true || pl.Set["ResolvedBy"] != "Anna Muster" {
			t.Fatalf("%+v", pl)
		}
		if _, ok := pl.Text["FaultEnd"]; ok {
			t.Fatalf("Text: %+v", pl.Text)
		}
	})
	t.Run("Ende leer wird am Ort des Profils gesetzt", func(t *testing.T) {
		pl := run(fullFeedback(), fbRow(false, true, nil, nil), fbRec(), nil)
		if !pl.EndOwn {
			t.Fatalf("%+v", pl)
		}
		want := time.Date(2026, 12, 5, 10, 30, 15, 0, time.UTC)
		if got, ok := pl.Set["FaultEnd"].(time.Time); !ok || !got.Equal(want) {
			t.Fatalf("Ende: %#v", pl.Set["FaultEnd"])
		}
		if pl.Text["FaultEnd"] != endText || pl.Text["Resolved"] != "1" || pl.Text["ResolvedBy"] != "Anna Muster" {
			t.Fatalf("Text: %+v", pl.Text)
		}
	})
	t.Run("Verfasser wird gekürzt", func(t *testing.T) {
		rec := fbRec()
		rec.Actor.Name = "Maximilian Mustermann-Musterfrau"
		pl := run(fullFeedback(), fbRow(false, true, nil, nil), rec, nil)
		if got := pl.Set["ResolvedBy"].(string); len([]rune(got)) != 20 || pl.Text["ResolvedBy"] != got {
			t.Fatalf("%q / %q", got, pl.Text["ResolvedBy"])
		}
	})
	t.Run("Name leer ist PDH", func(t *testing.T) {
		rec := fbRec()
		rec.Actor.Name = "  "
		pl := run(fullFeedback(), fbRow(false, true, nil, nil), rec, nil)
		if pl.Set["ResolvedBy"] != "PDH" {
			t.Fatalf("%+v", pl.Set)
		}
	})
	t.Run("ohne Erledigt: Beendet am gesetzt heißt schon beendet", func(t *testing.T) {
		f := fullFeedback()
		f.DoneColumn, f.DoneValue, f.OpenValue = "", "", ""
		pl := run(f, fbRow(false, true, nil, time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)), fbRec(), nil)
		if pl.Skip != "already" {
			t.Fatalf("%+v", pl)
		}
		pl = run(f, fbRow(false, true, nil, nil), fbRec(), nil)
		if pl.Skip != "" || !pl.EndOwn {
			t.Fatalf("%+v", pl)
		}
	})
	t.Run("ohne Erledigt und Beendet am: Beendet von nicht leer heißt schon beendet", func(t *testing.T) {
		f := fullFeedback()
		f.DoneColumn, f.DoneValue, f.OpenValue, f.EndColumn = "", "", "", ""
		if pl := run(f, fbRow(false, true, "Bert", nil), fbRec(), nil); pl.Skip != "already" {
			t.Fatalf("%+v", pl)
		}
		if pl := run(f, fbRow(false, true, nil, nil), fbRec(), nil); pl.Skip != "" || pl.Set["ResolvedBy"] != "Anna Muster" {
			t.Fatalf("%+v", pl)
		}
	})
	t.Run("ohne Bedingung gilt immer", func(t *testing.T) {
		f := fullFeedback()
		f.Only = RowRule{}
		if pl := run(f, fbRow(false, false, nil, nil), fbRec(), nil); pl.Skip != "" {
			t.Fatalf("%+v", pl)
		}
	})
	t.Run("andere Erledigt-Werte zählen als nicht erledigt", func(t *testing.T) {
		if pl := run(fullFeedback(), fbRow(nil, true, nil, nil), fbRec(), nil); pl.Skip != "" {
			t.Fatalf("%+v", pl)
		}
	})
	t.Run("Spalte fehlt im Aufbau", func(t *testing.T) {
		f := fullFeedback()
		f.ByColumn = "Gibtsnicht"
		if _, err := PlanClose(f, info, d, fbRow(false, true, nil, nil), fbRec(), nil, berlin); err == nil {
			t.Fatal("Fehler erwartet")
		}
	})
}

// fbInfoWith: Aufbau mit geändertem Typ einer Spalte (Länge 0, NULL wie angegeben).
func fbInfoWith(name, typ string, nullable bool) *TableInfo {
	info := feedbackInfo()
	for i := range info.Columns {
		if info.Columns[i].Name == name {
			info.Columns[i] = Column{Name: name, Type: typ, Nullable: nullable}
		}
	}
	return info
}

// Fehlt der gelesenen Zeile eine Spalte, ist das nie „leer“.
func TestPlanNeedsWholeRow(t *testing.T) {
	d := &mssqlDialect{}
	st := &CloseState{Phase: "written", Values: map[string]string{"Resolved": "1"}}
	for _, col := range fullFeedback().Columns() {
		want := "Rückmeldung: Spalte ‚" + col + "‘ fehlt in der gelesenen Zeile"
		row := fbRow(true, true, "Anna Muster", nil)
		delete(row, col)
		if pl, err := PlanClose(fullFeedback(), feedbackInfo(), d, row, fbRec(), nil, time.UTC); err == nil || err.Error() != want || len(pl.Set) != 0 {
			t.Errorf("PlanClose ohne %s: %+v, %v", col, pl, err)
		}
		if set, err := PlanReopen(fullFeedback(), feedbackInfo(), d, row, st); err == nil || err.Error() != want || set != nil {
			t.Errorf("PlanReopen ohne %s: %v, %v", col, set, err)
		}
	}
}

// Ohne Zeitpunkt der Erledigung geht nie ein Datum hinaus.
func TestPlanCloseWithoutTime(t *testing.T) {
	d := &mssqlDialect{}
	rec := fbRec()
	rec.ClosedAt = time.Time{}
	pl, err := PlanClose(fullFeedback(), feedbackInfo(), d, fbRow(false, true, nil, nil), rec, nil, time.UTC)
	if err == nil || err.Error() != "Rückmeldung: Zeitpunkt der Erledigung fehlt" || len(pl.Set) != 0 {
		t.Errorf("mit Beendet am: %+v, %v", pl, err)
	}
	f := fullFeedback()
	f.EndColumn = ""
	pl, err = PlanClose(f, feedbackInfo(), d, fbRow(false, true, nil, nil), rec, nil, time.UTC)
	if err != nil || len(pl.Set) != 2 || pl.EndOwn {
		t.Errorf("ohne Beendet am: %+v, %v", pl, err)
	}
}

// „Beendet am“ in den übrigen Datums- und Zeitspalten: Wert, Textform und das
// Wiedererkennen der gelesenen Zelle.
func TestPlanCloseEndColumnTypes(t *testing.T) {
	d := &mssqlDialect{}
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	rec := fbRec()
	rec.ClosedAt = time.Date(2026, 12, 5, 23, 30, 45, 0, time.UTC) // in Berlin 6.12., 00:30:45
	for _, c := range []struct {
		typ  string
		set  any
		text string
		cell any // so liefert der Treiber die Spalte zurück
	}{
		{"smalldatetime", time.Date(2026, 12, 6, 0, 31, 0, 0, time.UTC), "2026-12-06T00:31:00Z", time.Date(2026, 12, 6, 0, 31, 0, 0, time.UTC)},
		{"date", time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC), "2026-12-06T00:00:00Z", time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)},
		{"datetimeoffset", "2026-12-05T23:30:45Z", "2026-12-05T23:30:45Z", time.Date(2026, 12, 6, 0, 30, 45, 0, berlin)},
	} {
		info := fbInfoWith("FaultEnd", c.typ, true)
		pl, err := PlanClose(fullFeedback(), info, d, fbRow(false, true, nil, nil), rec, nil, berlin)
		if err != nil || !pl.EndOwn || !reflect.DeepEqual(pl.Set["FaultEnd"], c.set) || pl.Text["FaultEnd"] != c.text {
			t.Errorf("%s: %#v / %q, %v", c.typ, pl.Set["FaultEnd"], pl.Text["FaultEnd"], err)
			continue
		}
		row := fbRow(true, true, "Anna Muster", c.cell)
		own, err := PlanClose(fullFeedback(), info, d, row, rec, &CloseState{Phase: "sending", Values: pl.Text, EndOwn: true}, berlin)
		if err != nil || !own.Own || !own.EndOwn {
			t.Errorf("%s: eigener Wert nicht erkannt: %+v, %v", c.typ, own, err)
		}
		set, err := PlanReopen(fullFeedback(), info, d, row, &CloseState{Phase: "written", Values: pl.Text, EndOwn: true})
		if v, ok := set["FaultEnd"]; err != nil || !ok || v != nil {
			t.Errorf("%s: Wiederöffnen %v, %v", c.typ, set, err)
		}
	}
}

// „Erledigt“ als Zahlen- und Textspalte, auch mit leerem Wert für offen.
func TestPlanDoneColumnTypes(t *testing.T) {
	d := &mssqlDialect{}
	for _, c := range []struct {
		name, typ  string
		nullable   bool
		done, open string
		offen      any // gelesene Zelle offen
		set        any
		cell       any // gelesene Zelle danach
		back       any
	}{
		{"Zahl", "int", false, "2", "0", int64(0), int64(2), int64(2), int64(0)},
		{"Dezimalzahl", "decimal", false, "2", "1.5", []byte("1.50"), int64(2), []byte("2.00"), 1.5},
		{"Text", "nvarchar", false, "fertig", "offen", "offen", "fertig", "Fertig ", "offen"},
		{"Text, offen leer", "nvarchar", true, "fertig", "", nil, "fertig", "fertig", nil},
		{"Text ohne NULL, offen leer", "nvarchar", false, "fertig", "", "", "fertig", "fertig", ""},
		{"Zahl, offen leer", "int", true, "2", "", nil, int64(2), int64(2), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			info := fbInfoWith("Resolved", c.typ, c.nullable)
			f := fullFeedback()
			f.DoneValue, f.OpenValue = c.done, c.open
			pl, err := PlanClose(f, info, d, fbRow(c.offen, true, nil, nil), fbRec(), nil, time.UTC)
			if err != nil || !reflect.DeepEqual(pl.Set["Resolved"], c.set) {
				t.Fatalf("beenden: %#v, %v", pl.Set["Resolved"], err)
			}
			if pl, err := PlanClose(f, info, d, fbRow(c.cell, true, nil, nil), fbRec(), nil, time.UTC); err != nil || pl.Skip != "already" {
				t.Errorf("schon erledigt: %+v, %v", pl, err)
			}
			set, err := PlanReopen(f, info, d, fbRow(c.cell, true, nil, nil), &CloseState{Phase: "written", Values: map[string]string{"Resolved": pl.Text["Resolved"]}})
			if v, ok := set["Resolved"]; err != nil || !ok || !reflect.DeepEqual(v, c.back) || len(set) != 1 {
				t.Errorf("wieder öffnen: %#v, %v", set, err)
			}
		})
	}
}

// Der Befehl ging vielleicht schon hinaus, inzwischen trifft die Bedingung nicht
// mehr zu: Trägt die Zeile unsere Werte, ist sie trotzdem unser.
func TestPlanCloseSendingConditionGone(t *testing.T) {
	d := &mssqlDialect{}
	st := &CloseState{Phase: "sending", Values: map[string]string{"Resolved": "1", "ResolvedBy": "Anna Muster"}}
	pl, err := PlanClose(fullFeedback(), feedbackInfo(), d, fbRow(true, false, "Anna Muster", nil), fbRec(), st, time.UTC)
	if err != nil || !pl.Own || pl.Skip != "" {
		t.Errorf("unsere Werte: %+v, %v", pl, err)
	}
	pl, err = PlanClose(fullFeedback(), feedbackInfo(), d, fbRow(false, false, nil, nil), fbRec(), st, time.UTC)
	if err != nil || pl.Own || pl.Skip != "condition" {
		t.Errorf("nie angekommen: %+v, %v", pl, err)
	}
}

// Ruling P5: Wurde die Einrichtung zwischen Beenden und Wiederöffnen geändert, ist das
// ein Fehler mit Klartext – nie eine halbe Rücknahme, nie still nichts.
func TestPlanReopenChangedSetup(t *testing.T) {
	d := &mssqlDialect{}
	row := fbRow(true, true, "Anna Muster", nil)
	st := &CloseState{Phase: "written", Values: map[string]string{"Resolved": "1", "ResolvedBy": "Anna Muster"}}
	f := fullFeedback()
	f.ByColumn = ""
	set, err := PlanReopen(f, feedbackInfo(), d, row, st)
	if err == nil || err.Error() != "Rückmeldung: Spalte ‚ResolvedBy‘ hat das PDH beim Beenden geschrieben, sie ist aber nicht mehr für Erledigt, Beendet am oder Beendet von gewählt" || set != nil {
		t.Errorf("abgewählt: %v, %v", set, err)
	}
	st.Values = map[string]string{"Resolved": "1", "Weg": "x"}
	set, err = PlanReopen(fullFeedback(), feedbackInfo(), d, row, st)
	if err == nil || err.Error() != "Rückmeldung: Spalte ‚Weg‘ gibt es in ‚dbo.Meldungen‘ nicht" || set != nil {
		t.Errorf("gelöscht: %v, %v", set, err)
	}
}

func TestPlanReopen(t *testing.T) {
	d := &mssqlDialect{}
	info := feedbackInfo()
	f := fullFeedback()
	written := &CloseState{Phase: "written", EndOwn: true,
		Values: map[string]string{"Resolved": "1", "ResolvedBy": "Anna Muster", "FaultEnd": "2026-12-05T10:30:15Z"}}
	endT := time.Date(2026, 12, 5, 10, 30, 15, 0, time.UTC)
	t.Run("nie beendet", func(t *testing.T) {
		set, err := PlanReopen(f, info, d, fbRow(true, true, "Anna Muster", endT), nil)
		if err != nil || len(set) != 0 {
			t.Fatalf("%v %v", set, err)
		}
	})
	t.Run("alles zurück", func(t *testing.T) {
		row := fbRow(true, true, "Anna Muster", endT)
		before := fmt.Sprint(row)
		set, err := PlanReopen(f, info, d, row, written)
		if err != nil {
			t.Fatal(err)
		}
		if set["Resolved"] != false || set["ResolvedBy"] != nil || set["FaultEnd"] != nil || len(set) != 3 {
			t.Fatalf("%#v", set)
		}
		if _, ok := set["ResolvedBy"]; !ok {
			t.Fatal("ResolvedBy muss auf NULL stehen")
		}
		if fmt.Sprint(row) != before {
			t.Fatal("Zeile verändert")
		}
	})
	t.Run("Ende nicht von uns", func(t *testing.T) {
		st := *written
		st.EndOwn = false
		set, err := PlanReopen(f, info, d, fbRow(true, true, "Anna Muster", endT), &st)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := set["FaultEnd"]; ok || len(set) != 2 {
			t.Fatalf("%#v", set)
		}
	})
	t.Run("jemand hat weitergearbeitet", func(t *testing.T) {
		set, err := PlanReopen(f, info, d, fbRow(true, true, "Bert", endT), written)
		if err != nil || len(set) != 0 {
			t.Fatalf("%v %v", set, err)
		}
	})
	t.Run("Spalte ohne NULL: leerer Text", func(t *testing.T) {
		inf := feedbackInfo()
		for i := range inf.Columns {
			if inf.Columns[i].Name == "ResolvedBy" {
				inf.Columns[i].Nullable = false
			}
		}
		set, err := PlanReopen(f, inf, d, fbRow(true, true, "Anna Muster", endT), written)
		if err != nil || set["ResolvedBy"] != "" {
			t.Fatalf("%#v %v", set, err)
		}
	})
	t.Run("Spalte fehlt im Aufbau", func(t *testing.T) {
		g := fullFeedback()
		g.EndColumn = "Gibtsnicht"
		if set, err := PlanReopen(g, info, d, fbRow(true, true, "Anna Muster", endT), written); err == nil || set != nil {
			t.Fatalf("%v %v", set, err)
		}
	})
}

// Der Lösungskommentar trägt den ganzen Verlauf: Zurückgehalten wird eine Maßnahme nur,
// wenn sie in einem Eintrag dieses Abschlusses steckt – im letzten oder in einem, den der
// vorige Lösungskommentar noch nicht enthielt.
func TestFoldsIntoClose(t *testing.T) {
	const a = "Motor getauscht"
	const two = a + "\n\n14.12.2026 08:00 Erika Muster: Lager getauscht"
	three := two + "\n\n14.12.2026 09:00 Erika Muster: " + a
	cases := []struct {
		action, res, prev string
		want              bool
	}{
		{a, a, "", true},
		{a, a, a, true}, // unverändert erneut beendet
		{"Lager getauscht", two, "", true},
		{"Lager getauscht", two, a, true},
		{a, two, "", true},                                       // noch nie gemeldet
		{a, two, a, false},                                       // schon früher gemeldet: neue Arbeit
		{"Lager getauscht", three, a, true},                      // dazwischen, noch nie gemeldet
		{"Lager getauscht\n\nBeteiligt: Anna", two, a, true},     // Zusatz des Assistenten
		{"Lager", two, a, true},                                  // Wortgrenze wie bisher
		{"Riemen gewechselt", two, "", false},                    // steht nirgends
		{"Muster", two, "", false},                               // der Name im Kopf zählt nicht
		{"Erst geprüft.\n\nDann getauscht.", "Erst geprüft.\n\nDann getauscht.", "", true},
		{a, "14.12.2026 08:00 Erika Muster: " + a, "", true},     // erster Eintrag mit Kopf
	}
	for _, c := range cases {
		if got := foldsIntoClose(c.action, c.res, c.prev); got != c.want {
			t.Errorf("foldsIntoClose(%q, %q, %q) = %v, will %v", c.action, c.res, c.prev, got, c.want)
		}
	}
}

func TestFoldsInto(t *testing.T) {
	cases := []struct {
		action, res string
		want        bool
	}{
		{"Motor getauscht", "Motor getauscht", true},
		{"  Motor\n getauscht ", "Motor getauscht", true},
		{"Motor", "Motor getauscht, Probelauf ok", true},
		{"Motor getauscht\n\nBeteiligt: Anna", "Motor getauscht", true},
		{"Motor getauscht\r\n\r\nBeteiligt: Anna", "Motor getauscht", true},
		{"Ok, Motor getauscht", "Ok", false},
		{"Motor getauscht, Probelauf", "Motor getauscht", false},
		{"Motor getauscht", "", false},
		{"", "Motor getauscht", false},
		{"", "", false},
		{"Etwas anderes", "Motor getauscht", false},
		// Leerraum in beiden Richtungen
		{"Motor  getauscht,\r\nProbelauf ok\n \nBeteiligt: Anna", "Motor getauscht, Probelauf ok", true},
		{"Motor getauscht\n\nBeteiligt: Anna", "Motor\ngetauscht", true},
		{"Erst geprüft.\n\nDann getauscht.\n\nBeteiligt: Anna", "Erst geprüft.\n\n\nDann getauscht.", true},
		{"Motor getauscht\nBeteiligt: Anna", "Motor getauscht", false},
		{"Motor getauscht bei Halle 3\n\nBeteiligt: Anna", "Motor getauscht", false},
		// Nur der Absatz „Beteiligt: …“ zählt als Zusatz, anderer Text ist eigene Arbeit.
		{"Ok\n\nRiemen zusätzlich gewechselt", "Ok", false},
		{"Ok\n\nRiemen gewechselt\n\nBeteiligt: Anna", "Ok", false},
		{"Ok\n\nBeteiligt: Anna\n\nRiemen gewechselt", "Ok", false},
		{"Ok\n\nBeteiligte Firma: Huber", "Ok", false},
		{"Ok\n\n\n  Beteiligt: Anna, Bernd\n", "Ok", true},
		// Ebenso der feste Zusatz vom Terminal, allein oder vor „Beteiligt:“.
		{actionnote.Append("Motor getauscht", actionnote.ViaTerminal, nil), "Motor getauscht", true},
		{actionnote.Append("Motor getauscht", actionnote.ViaTerminal, []string{"Anna"}), "Motor getauscht", true},
		{actionnote.Append("Ok\n\nRiemen gewechselt", actionnote.ViaTerminal, nil), "Ok", false},
		{actionnote.Append("Ok", actionnote.ViaTerminal, nil) + "\n\nRiemen gewechselt", "Ok", false},
		// nur an einer Wortgrenze
		{"Ok", "Okular getauscht", false},
		{"Ok", "Ok, Motor getauscht", true},
		{"Ok.", "Ok. Motor getauscht", true},
		{"Lager 1", "Lager 12 getauscht", false},
		{"Tür", "Türöffner getauscht", false},
	}
	for _, c := range cases {
		if got := foldsInto(c.action, c.res); got != c.want {
			t.Errorf("foldsInto(%q, %q) = %v, will %v", c.action, c.res, got, c.want)
		}
	}
}
