package extsync

import (
	"context"
	"errors"
	"testing"
)

// ── Attrappen für das Nachschlagen ───────────────────────────────────────

// lookupDialect kann Nachschlagen: SelectLookup legt die gesuchten Nummern in
// Stmt.Args ab, die Attrappe der Fremddatenbank beantwortet sie.
type lookupDialect struct{ fakeDialect }

func (lookupDialect) SelectLookup(_ *TableInfo, keyCol, textCol string, keys []string) (Stmt, error) {
	return Stmt{SQL: "lookup", Args: []any{keyCol, textCol, keys}}, nil
}

// lookupForeign beantwortet Describe und die Nachschlage-Abfrage.
type lookupForeign struct {
	info  *TableInfo
	texts map[string]string // Nummer -> Text
	asked int
}

func (f *lookupForeign) Describe(context.Context, string, string) (*TableInfo, error) {
	if f.info == nil {
		return nil, errors.New("attrappe: Tabelle fehlt")
	}
	return f.info, nil
}

func (f *lookupForeign) Query(_ context.Context, st Stmt) ([]map[string]any, error) {
	if st.SQL != "lookup" {
		return nil, errors.New("attrappe: unerwarteter Befehl " + st.SQL)
	}
	f.asked++
	keys, _ := st.Args[2].([]string)
	var out []map[string]any
	for _, k := range keys {
		if text, ok := f.texts[k]; ok {
			out = append(out, map[string]any{lookupKeyAlias: k, lookupTextAlias: text})
		}
	}
	return out, nil
}

func (f *lookupForeign) Exec(context.Context, Stmt) (int64, error) {
	return 0, errors.New("attrappe: nie schreiben")
}

// ── Nachschlagen ─────────────────────────────────────────────────────────

func TestLookupFieldKeyAndDisplayName(t *testing.T) {
	l := Lookup{ForeignColumn: "anlage_nr", Table: "Anlagen", TextColumn: "Bezeichnung"}
	if got, want := l.FieldKey(), LookupFieldPrefix+"anlage_nr"; got != want {
		t.Errorf("FieldKey %q, erwartet %q", got, want)
	}
	if got, want := l.DisplayName(), "Anlagen.Bezeichnung"; got != want {
		t.Errorf("DisplayName %q, erwartet %q", got, want)
	}
	l.Label = "Anlage"
	if got, want := l.DisplayName(), "Anlage.Bezeichnung"; got != want {
		t.Errorf("DisplayName mit Bezeichnung %q, erwartet %q", got, want)
	}
	l.TextColumn = ""
	if got := l.DisplayName(); got != "Anlage." {
		t.Errorf("DisplayName ohne Textspalte %q", got)
	}
}

func TestResolveLookupsSetsTextsAndReportsMissing(t *testing.T) {
	foreign := &lookupForeign{
		info:  &TableInfo{Schema: "dbo", Name: "Anlagen"},
		texts: map[string]string{"7": "Presse 7", "9": "Presse 9"},
	}
	lookups := []Lookup{{ForeignColumn: "anlage_nr", Schema: "dbo", Table: "Anlagen", KeyColumn: "Nr", TextColumn: "Bezeichnung"}}
	rows := []map[string]any{
		{"Nr": int64(1), "anlage_nr": int64(7)},
		{"Nr": int64(2), "anlage_nr": int64(9)},
		{"Nr": int64(3), "anlage_nr": int64(7)}, // dieselbe Nummer: keine zweite Abfrage
		{"Nr": int64(4), "anlage_nr": int64(11)},
		{"Nr": int64(5)},
	}
	missing, err := ResolveLookups(context.Background(), foreign, lookupDialect{}, lookups, rows)
	if err != nil {
		t.Fatal(err)
	}
	if foreign.asked != 1 {
		t.Errorf("%d Abfragen, erwartet 1 (eine Abfrage je Nachschlagetabelle und Seite)", foreign.asked)
	}
	for i, want := range map[int]string{0: "Presse 7", 1: "Presse 9", 2: "Presse 7"} {
		if got := rows[i][LookupFieldPrefix+"anlage_nr"]; got != want {
			t.Errorf("Zeile %d: Text %v, erwartet %q", i, got, want)
		}
	}
	if _, ok := rows[3][LookupFieldPrefix+"anlage_nr"]; ok {
		t.Error("Nummer ohne Eintrag bekam einen Text")
	}
	if _, ok := rows[4][LookupFieldPrefix+"anlage_nr"]; ok {
		t.Error("Zeile ohne Nummer bekam einen Text")
	}
	if len(missing) != 1 || missing[0] != "Anlagen.Bezeichnung 11" {
		t.Errorf("fehlende Nummern %v, erwartet [Anlagen.Bezeichnung 11]", missing)
	}
}

func TestResolveLookupsWithoutLookupSupport(t *testing.T) {
	foreign := &lookupForeign{info: &TableInfo{Schema: "dbo", Name: "Anlagen"}}
	lookups := []Lookup{{ForeignColumn: "anlage_nr", Schema: "dbo", Table: "Anlagen", KeyColumn: "Nr", TextColumn: "Text"}}
	_, err := ResolveLookups(context.Background(), foreign, fakeDialect{}, lookups, []map[string]any{{"anlage_nr": int64(7)}})
	if err == nil {
		t.Fatal("Dialekt ohne Nachschlagen wurde angenommen")
	}
}

func TestResolveLookupsNothingToDo(t *testing.T) {
	foreign := &lookupForeign{}
	if missing, err := ResolveLookups(context.Background(), foreign, lookupDialect{}, nil, []map[string]any{{"a": 1}}); err != nil || missing != nil {
		t.Errorf("ohne Nachschlagetabellen: %v %v", missing, err)
	}
	lookups := []Lookup{{ForeignColumn: "anlage_nr"}}
	if missing, err := ResolveLookups(context.Background(), foreign, lookupDialect{}, lookups, nil); err != nil || missing != nil {
		t.Errorf("ohne Zeilen: %v %v", missing, err)
	}
	if foreign.asked != 0 {
		t.Errorf("%d Abfragen ohne Arbeit", foreign.asked)
	}
}

// ── Ziel je Zeile ────────────────────────────────────────────────────────

func TestRowTargetDecision(t *testing.T) {
	cases := []struct {
		name   string
		p      *Profile
		row    map[string]any
		want   string
		perRow bool
	}{
		{"ohne Spalte: Ziel des Profils", &Profile{TargetType: RefTicket}, map[string]any{"ist_stoerung": true}, RefTicket, false},
		{"Spalte true: Störung", &Profile{TargetType: RefTicket, RowTargetColumn: "ist_stoerung", RowTargetFaultValue: "true"},
			map[string]any{"ist_stoerung": true}, RefFault, true},
		{"Spalte false: Ticket", &Profile{TargetType: RefFault, RowTargetColumn: "ist_stoerung", RowTargetFaultValue: "true"},
			map[string]any{"ist_stoerung": false}, RefTicket, true},
		{"Spalte leer: Ticket", &Profile{TargetType: RefFault, RowTargetColumn: "ist_stoerung", RowTargetFaultValue: "ja"},
			map[string]any{"ist_stoerung": ""}, RefTicket, true},
		{"Spalte fehlt: Ticket", &Profile{TargetType: RefFault, RowTargetColumn: "ist_stoerung", RowTargetFaultValue: "ja"},
			map[string]any{}, RefTicket, true},
		{"Groß/Klein und Leerzeichen egal", &Profile{TargetType: RefTicket, RowTargetColumn: "art", RowTargetFaultValue: "Störung"},
			map[string]any{"art": "  stÖrung "}, RefFault, true},
		{"ohne Wert gilt true", &Profile{TargetType: RefTicket, RowTargetColumn: "ist_stoerung"},
			map[string]any{"ist_stoerung": []byte("TRUE")}, RefFault, true},
	}
	for _, c := range cases {
		rules, def := c.p.EffectiveRules()
		r := &inboundRun{p: c.p, perRow: c.perRow, rules: rules, def: def}
		if got, _, _ := r.rowTarget(c.row); got != c.want {
			t.Errorf("%s: %q, erwartet %q", c.name, got, c.want)
		}
	}
}

func TestKeepRowFieldsDropsForeignTargetFields(t *testing.T) {
	maps := []FieldMap{
		{PDHField: "title", ForeignColumn: "Titel", Direction: DirIn},
		{PDHField: "priority", ForeignColumn: "Prio", Direction: DirIn},
		{PDHField: "severity", ForeignColumn: "Schwere", Direction: DirIn},
	}
	got := keepRowFields(maps, Fields(RefTicket))
	if len(got) != 2 || got[0].PDHField != "title" || got[1].PDHField != "priority" {
		t.Errorf("Feldsatz Ticket: %+v", got)
	}
	got = keepRowFields(maps, Fields(RefFault))
	if len(got) != 2 || got[0].PDHField != "title" || got[1].PDHField != "severity" {
		t.Errorf("Feldsatz Störung: %+v", got)
	}
}

func TestCheckRowTarget(t *testing.T) {
	table := &TableInfo{Schema: "dbo", Name: "Meldungen", Columns: []Column{
		{Name: "Nr", Type: "int", IsKey: true},
		{Name: "ist_stoerung", Type: "bit"},
	}}
	if err := CheckRowTarget(table, &Profile{}); err != nil {
		t.Errorf("ohne Spalte: %v", err)
	}
	if err := CheckRowTarget(table, &Profile{RowTargetColumn: "ist_stoerung", RowTargetFaultValue: "true"}); err != nil {
		t.Errorf("gültig: %v", err)
	}
	for name, p := range map[string]*Profile{
		"Spalte unbekannt":  {RowTargetColumn: "Gibtsnicht", RowTargetFaultValue: "true"},
		"Tabelle unbekannt": {RowTargetColumn: "ist_stoerung", RowTargetFaultValue: "true"},
	} {
		tab := table
		if name == "Tabelle unbekannt" {
			tab = nil
		}
		if err := CheckRowTarget(tab, p); err == nil {
			t.Errorf("%s: angenommen", name)
		}
	}
	if err := CheckRowTarget(table, nil); err == nil {
		t.Error("Profil nil: angenommen")
	}
}

func TestCheckFieldsUnitesBothTargets(t *testing.T) {
	plain := &Profile{TargetType: RefTicket}
	if got := CheckFields(plain); len(got) != len(Fields(RefTicket)) {
		t.Errorf("ohne Ziel je Zeile %d Felder, erwartet %d", len(got), len(Fields(RefTicket)))
	}
	perRow := &Profile{TargetType: RefTicket, RowTargetColumn: "ist_stoerung", RowTargetFaultValue: "true"}
	keys := map[string]bool{}
	for _, f := range CheckFields(perRow) {
		keys[f.Key] = true
	}
	for _, want := range []string{"title", "priority", "severity", "status", "reporter_name"} {
		if !keys[want] {
			t.Errorf("Feld %q fehlt bei „Ziel je Zeile“", want)
		}
	}
	if len(CheckFields(nil)) != 0 {
		t.Error("Profil nil liefert Felder")
	}
}

func TestNormalizeStatusAndFinal(t *testing.T) {
	if normalizeStatus("closed") != "resolved" || normalizeStatus("open") != "open" {
		t.Error("closed muss als resolved gelten")
	}
	if !isFinalStatus("resolved") || !isFinalStatus("closed") || isFinalStatus("open") {
		t.Error("Endzustände falsch")
	}
}
