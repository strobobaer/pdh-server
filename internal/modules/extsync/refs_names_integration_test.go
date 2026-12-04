package extsync

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Fehler aus dem Dienstprotokoll (0.82.104): Text statt Kennung im Stillstandsgrund.

func refNameInfo() *TableInfo {
	info := fakeMeldungenInfo(true)
	for _, c := range []string{"Grund", "Anlage", "Kategorie", "Art"} {
		info.Columns = append(info.Columns, Column{Name: c, Type: "nvarchar", Nullable: true})
	}
	return info
}

func refNameMaps() []FieldMap {
	return append(stdMaps(RefFault),
		FieldMap{ForeignColumn: "Grund", PDHField: "downtime_reason_id", Direction: DirIn, Position: 4},
		FieldMap{ForeignColumn: "Anlage", PDHField: "infrastructure_id", Direction: DirIn, Position: 5},
		FieldMap{ForeignColumn: "Kategorie", PDHField: "category_id", Direction: DirIn, Position: 6})
}

func (f *inFix) refRow(nr int64, grund, anlage, kategorie any) {
	f.ff.put(map[string]any{"Nr": nr, "Titel": f.title(fmt.Sprintf("R%d", nr)), "Beschreibung": "x", "Prio": "hoch", "Zustand": "offen",
		"Grund": grund, "Anlage": anlage, "Kategorie": kategorie})
}

// Ohne eine einzige Zuordnungsliste ging der Text des Fremdsystems als Kennung in die
// Abfrage („ungültige Eingabesyntax für Typ uuid“), die Zeile scheiterte bei jedem Lauf.
func TestReasonNameInsteadOfID(t *testing.T) {
	f := newInFix(t, fixOpt{target: RefFault, info: refNameInfo(), maps: refNameMaps()})
	ctx := context.Background()
	pool := f.sf.pool
	name := "Stillstand Geplant " + f.tag
	twice := "Doppelt " + f.tag
	cat := "Kat " + f.tag
	var reason, catID string
	must(t, pool.QueryRow(ctx, `INSERT INTO downtime_reasons (key, name) VALUES ('a' || $1, $2) RETURNING id::text`, f.tag, name).Scan(&reason))
	_, err := pool.Exec(ctx, `INSERT INTO downtime_reasons (key, name) VALUES ('b' || $1, $2), ('c' || $1, $2)`, f.tag, twice)
	must(t, err)
	must(t, pool.QueryRow(ctx, `INSERT INTO categories (name) VALUES ($1) RETURNING id::text`, cat).Scan(&catID))
	t.Cleanup(func() {
		c := context.Background()
		cleanupProfileRecords(f.sf, f.p.ID)
		_, _ = pool.Exec(c, `DELETE FROM downtime_reasons WHERE key IN ('a' || $1, 'b' || $1, 'c' || $1)`, f.tag)
		_, _ = pool.Exec(c, `DELETE FROM categories WHERE id = $1::uuid`, catID)
	})
	get := func(nr int) (reason, infra string) {
		t.Helper()
		l := f.link(k(nr))
		if l.RefID == nil {
			t.Fatalf("Zeile %d nicht angelegt: %+v", nr, l)
		}
		must(t, pool.QueryRow(ctx, `SELECT COALESCE(downtime_reason_id::text, ''), COALESCE(infrastructure_id::text, '') FROM faults WHERE id = $1::uuid`, *l.RefID).Scan(&reason, &infra))
		return
	}
	f.refRow(1, strings.ToUpper(name), nil, cat) // eindeutiger Name, andere Schreibweise
	f.refRow(2, twice, nil, nil)                 // zweimal im Katalog
	f.refRow(3, "Unbekannt "+f.tag, "Presse "+f.tag, "Keine "+f.tag)
	f.refRow(4, nil, nil, nil)
	r := f.mustRun()
	if r.New != 4 {
		t.Fatalf("Lauf: %+v %+v", r, r.Errors)
	}
	if got, _ := get(1); got != reason {
		t.Errorf("Name nicht aufgelöst: %q, erwartet %q", got, reason)
	}
	if n := f.count(`SELECT count(*) FROM record_categories WHERE record_id = $1::uuid AND category_id = $2::uuid`, *f.link(k(1)).RefID, catID); n != 1 {
		t.Error("Kategorie nicht über den Namen aufgelöst")
	}
	for nr := 2; nr <= 4; nr++ {
		if got, infra := get(nr); got != "" || infra != "" {
			t.Errorf("Zeile %d: Grund %q, Anlage %q – erwartet leer", nr, got, infra)
		}
	}
	var msgs []string
	for _, e := range r.Errors {
		msgs = append(msgs, e.Message)
	}
	all := strings.Join(msgs, "\n")
	for _, want := range []string{"Stillstandsgrund „" + twice + "“ ist nicht zugeordnet", "Stillstandsgrund „Unbekannt " + f.tag + "“ ist nicht zugeordnet",
		"Anlage „Presse " + f.tag + "“ ist nicht zugeordnet", "Kategorie „Keine " + f.tag + "“ ist nicht zugeordnet"} {
		if !strings.Contains(all, want) {
			t.Errorf("Hinweis fehlt: %s\n%s", want, all)
		}
	}
	if strings.Contains(all, "uuid") || strings.Contains(all, "SQLSTATE") {
		t.Errorf("Datenbanktext im Protokoll: %s", all)
	}
	// Ändern einer verknüpften Zeile (so stand es im Protokoll) und danach Ruhe.
	f.ff.set(4, "Grund", name)
	f.mustRun()
	if got, _ := get(4); got != reason {
		t.Errorf("beim Ändern nicht aufgelöst: %q", got)
	}
	if r := f.mustRun(); r.Changed != 0 || len(r.Errors) != 0 {
		t.Errorf("Lauf danach: %+v %+v", r, r.Errors)
	}
	// Ein Listeneintrag geht vor dem Namen; zeigt er auf einen gelöschten Grund, zählt er nicht.
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindDowntimeReason, "77", "99999999-9999-4999-8999-999999999999"))
	f.refRow(5, "77", nil, nil)
	if r := f.mustRun(); r.New != 1 {
		t.Fatalf("Listeneintrag auf gelöschten Grund: %+v %+v", r, r.Errors)
	}
	if got, _ := get(5); got != "" {
		t.Errorf("Grund %q, erwartet leer", got)
	}
}

// Vorgabewert eines nicht zugeordneten Felds: ein Name wird aufgelöst, ein unbekannter entfällt.
func TestReasonNameAsDefault(t *testing.T) {
	for _, known := range []bool{true, false} {
		t.Run(fmt.Sprint(known), func(t *testing.T) {
			tag := fmt.Sprintf("%d", time.Now().UnixNano())
			f := newInFix(t, fixOpt{target: RefFault, defaults: map[string]string{"downtime_reason_id": "Vorgabe " + tag}})
			ctx := context.Background()
			want := ""
			if known {
				must(t, f.sf.pool.QueryRow(ctx, `INSERT INTO downtime_reasons (key, name) VALUES ($1, $2) RETURNING id::text`, tag, "Vorgabe "+tag).Scan(&want))
				t.Cleanup(func() {
					cleanupProfileRecords(f.sf, f.p.ID)
					_, _ = f.sf.pool.Exec(context.Background(), `DELETE FROM downtime_reasons WHERE key = $1`, tag)
				})
			}
			f.row(1, "V", "hoch", "offen")
			if r := f.mustRun(); r.New != 1 {
				t.Fatalf("Lauf: %+v", r)
			}
			var got string
			must(t, f.sf.pool.QueryRow(ctx, `SELECT COALESCE(downtime_reason_id::text, '') FROM faults WHERE id = $1::uuid`, *f.link(k(1)).RefID).Scan(&got))
			if got != want {
				t.Errorf("Grund %q, erwartet %q", got, want)
			}
		})
	}
}
