package extsync

import (
	"encoding/json"
	"strings"
	"testing"
)

// Übertragbare Vorlagen (0.82.94): Format, Prüfung, Anwenden auf ein Profil.

func tplTable() *TableInfo {
	return &TableInfo{Schema: "dbo", Name: "Meldungen", UniqueKeys: [][]string{{"Nr"}}, Columns: []Column{
		{Name: "Nr", Type: "int", IsKey: true}, {Name: "Titel", Type: "nvarchar", MaxLen: 200},
		{Name: "Prio", Type: "nvarchar", MaxLen: 10}, {Name: "AnlageNr", Type: "int"}, {Name: "RV", Type: "timestamp", IsRowVersion: true},
	}}
}

func TestParseTemplateValidates(t *testing.T) {
	ok := `{"target_type":"fault","source":{"table":"meldungen","key_columns":["nr"],"change_kind":"rowversion","change_column":"rv"},
		"lookups":[{"label":"Anlage","column":"AnlageNr","table":"Anlagen","key_column":"Nr","text_column":"Name"}],
		"maps":[{"field":"title","column":"Titel"},{"field":"severity","column":"Prio","translate":{"hoch":"HIGH"}},
		        {"field":"description","column":"nachschlag:AnlageNr"}],
		"defaults":{"status":"Detected"},"map_entries":[{"kind":"asset","foreign_key":"7","target":"Werk › Halle 1"}]}`
	tp, err := ParseTemplate([]byte(ok))
	if err != nil {
		t.Fatal(err)
	}
	if tp.Format != TemplateFormat || tp.Maps[0].Direction != DirIn || tp.Defaults["status"] != "detected" || tp.Source.ChangeKind != "rowversion" {
		t.Errorf("ergänzt/aufgeräumt: %+v", tp)
	}
	bad := map[string]string{
		"unbekannte Angabe":    `{"target_type":"ticket","source":{"table":"x","key_columns":["a"]},"direktion":"x"}`,
		"Zielart":              `{"target_type":"auftrag","source":{"table":"x","key_columns":["a"]}}`,
		"Schlüssel":            `{"target_type":"ticket","source":{"table":"x"}}`,
		"Feld":                 `{"target_type":"ticket","source":{"table":"x","key_columns":["a"]},"maps":[{"field":"severity","column":"P"}]}`,
		"Richtung":             `{"target_type":"ticket","source":{"table":"x","key_columns":["a"]},"maps":[{"field":"title","column":"T","direction":"rein"}]}`,
		"fester Wert hinaus":   `{"target_type":"ticket","source":{"table":"x","key_columns":["a"]},"maps":[{"field":"title","fixed":"X","direction":"beides"}]}`,
		"Übersetzung":          `{"target_type":"ticket","source":{"table":"x","key_columns":["a"]},"maps":[{"field":"priority","column":"P","translate":{"a":"sofort"}}]}`,
		"Nachschlagen fehlt":   `{"target_type":"ticket","source":{"table":"x","key_columns":["a"]},"maps":[{"field":"title","column":"nachschlag:Z"}]}`,
		"Filter":               `{"target_type":"ticket","source":{"table":"x","key_columns":["a"]},"filter_sql":"1=1; DROP TABLE x"}`,
		"Regel":                `{"target_type":"ticket","source":{"table":"x","key_columns":["a"]},"row_rule":{"any":[{"all":[{"col":"S","op":"gleich"}]}]}}`,
		"Liste":                `{"target_type":"ticket","source":{"table":"x","key_columns":["a"]},"map_entries":[{"kind":"lieferant","foreign_key":"1"}]}`,
		"Zeitzone":             `{"target_type":"ticket","source":{"table":"x","key_columns":["a"]},"time_zone":"Mars/Olymp"}`,
		"Änderung ohne Spalte": `{"target_type":"ticket","source":{"table":"x","key_columns":["a"],"change_kind":"timestamp"}}`,
		"Takt":                 `{"target_type":"ticket","source":{"table":"x","key_columns":["a"]},"interval_minutes":1}`,
	}
	for name, raw := range bad {
		if _, err := ParseTemplate([]byte(raw)); err == nil {
			t.Errorf("%s: angenommen", name)
		}
	}
	// Mit Störungsregel darf auch ein Ticket-Feld zugeordnet werden (Ziel je Zeile).
	if _, err := ParseTemplate([]byte(`{"target_type":"fault","source":{"table":"x","key_columns":["a"]},
		"row_rule":{"any":[{"all":[{"col":"IstStoerung","op":"true"}]}]},"maps":[{"field":"priority","column":"P"}]}`)); err != nil {
		t.Errorf("Regel mit Ticket-Feld: %v", err)
	}
}

func TestTemplateApplyAndRoundTrip(t *testing.T) {
	src := tplTable()
	tp, err := ParseTemplate([]byte(`{"target_type":"fault","source":{"table":"meldungen","key_columns":["nr"],"change_kind":"rowversion","change_column":"rv"},
		"row_rule":{"any":[{"all":[{"col":"prio","op":"in","vals":["hoch"]}]}]},"maps":[{"field":"title","column":"titel"},{"field":"severity","column":"PRIO","direction":"beides"}],
		"max_new":50,"filter_sql":"Prio IS NOT NULL"}`))
	if err != nil {
		t.Fatal(err)
	}
	p := &Profile{Name: "x", MaxNew: DefaultMaxNew}
	tp.ApplyToProfile(p, src)
	if p.SourceTable != "Meldungen" || p.KeyColumns[0] != "Nr" || p.ChangeColumn != "RV" || p.MaxNew != 50 || p.RowRule.Any[0].All[0].Column != "Prio" {
		t.Errorf("Profil: %+v", p)
	}
	maps := tp.FieldMaps(src)
	if maps[0].ForeignColumn != "Titel" || maps[1].ForeignColumn != "Prio" || maps[1].Direction != DirBoth {
		t.Errorf("Zuordnungen: %+v", maps)
	}
	back := TemplateFromProfile(p, nil, maps)
	if err := back.Validate(); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(back)
	for _, want := range []string{`"table":"Meldungen"`, `"field":"severity"`, `"direction":"beides"`, `"filter_sql":"Prio IS NOT NULL"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("Rückweg ohne %s: %s", want, b)
		}
	}
	for _, bad := range []string{`"id"`, `"connection_id"`, `"department_id"`, `"profile_id"`} {
		if strings.Contains(string(b), bad) {
			t.Errorf("Vorlage enthält Kennung %s: %s", bad, b)
		}
	}
}

func TestFindTable(t *testing.T) {
	tables := []TableInfo{{Schema: "dbo", Name: "Meldungen"}, {Schema: "erp", Name: "Meldungen"}, {Schema: "erp", Name: "Artikel"}}
	if got, err := FindTable(tables, "", "artikel"); err != nil || got.Schema != "erp" {
		t.Errorf("ohne Schema eindeutig: %v %v", got, err)
	}
	if _, err := FindTable(tables, "", "Meldungen"); err == nil || !strings.Contains(err.Error(), "mehrdeutig") {
		t.Errorf("mehrdeutig: %v", err)
	}
	if got, err := FindTable(tables, "ERP", "meldungen"); err != nil || got.Schema != "erp" {
		t.Errorf("mit Schema: %v %v", got, err)
	}
	if _, err := FindTable(tables, "dbo", "Gibtsnicht"); err == nil {
		t.Error("fehlende Tabelle gefunden")
	}
}
