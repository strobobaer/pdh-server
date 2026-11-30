package extsync

import (
	"context"
	"testing"
	"time"
)

// „Werte aus der Quelle laden“ (Störungsregel, 0.82.80) liest genau eine Spalte
// über SelectRows – hier gegen den echten Labor-SQL-Server: mit und ohne Filter,
// die Spalte kommt unter ihrem Namen zurück, die Schlüsselspalte muss dafür
// nicht mitgelesen werden.
func TestRuleValuesSelectOneColumnLab(t *testing.T) {
	db := openLab(t)
	d := mustDialect(t)
	ctx := context.Background()
	ti, err := d.Describe(ctx, db, "dbo", "Meldungen")
	if err != nil {
		t.Fatal(err)
	}
	f := NewSQLForeign(db, d, 30*time.Second)
	for _, filter := range []string{"", "Prio = 'hoch'"} {
		st, err := d.SelectRows(ti, []string{"Zustand"}, []string{"MeldungNr"}, "", changeKindNone, "", filter, 0, 2000)
		if err != nil {
			t.Fatalf("Filter %q: %v", filter, err)
		}
		rows, err := f.Query(ctx, st)
		if err != nil {
			t.Fatalf("Filter %q: Abfrage %v\n%s", filter, err, st.SQL)
		}
		if len(rows) == 0 {
			t.Fatalf("Filter %q: keine Zeilen", filter)
		}
		for _, r := range rows {
			if _, ok := r["Zustand"]; !ok {
				t.Fatalf("Filter %q: Spalte Zustand fehlt in %v", filter, r)
			}
		}
	}
}
