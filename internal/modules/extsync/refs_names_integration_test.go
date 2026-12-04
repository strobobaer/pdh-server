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

// Anlage und Kategorie, die eine Person an einem Import ohne zugeordnete Nummer gesetzt hat,
// bleiben – beim normalen Lauf und beim rückwirkenden Anwenden. Wechselt das Fremdsystem von
// einer zugeordneten auf eine unbekannte Nummer, entfällt die Angabe wie bisher.
func TestUnmappedNumberKeepsManualValue(t *testing.T) {
	f := newInFix(t, fixOpt{target: RefFault, info: refNameInfo(), maps: refNameMaps()})
	ctx := context.Background()
	pool := f.sf.pool
	var infra string
	must(t, pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "Hand "+f.tag).Scan(&infra))
	t.Cleanup(func() {
		cleanupProfileRecords(f.sf, f.p.ID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, infra)
	})
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAsset, "7", infra))
	f.refRow(1, nil, "4711", nil) // nicht zugeordnet
	f.refRow(2, nil, "7", nil)
	f.mustRun()
	id1, id2 := *f.link(k(1)).RefID, *f.link(k(2)).RefID
	f.pdhUpdate(id1, "infrastructure_id = $2::uuid", infra)
	get := func(id string) (v string) {
		t.Helper()
		must(t, pool.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, '') FROM faults WHERE id = $1::uuid`, id).Scan(&v))
		return
	}
	f.ff.set(1, "Titel", f.title("Neu"))
	f.mustRun()
	if get(id1) != infra {
		t.Error("normaler Lauf hat die von Hand gesetzte Anlage geleert")
	}
	f.pdhUpdate(id1, "infrastructure_id = $2::uuid", infra)
	if r := f.retroBoth(); r.Failed != 0 || get(id1) != infra || get(id2) != infra {
		t.Errorf("rückwirkend: Anlage %q und %q, erwartet %q (%s)", get(id1), get(id2), infra, sumKey(r))
	}
	f.ff.set(2, "Anlage", "4712")
	f.mustRun()
	if get(id2) != "" {
		t.Errorf("unbekannte statt zugeordneter Nummer: Anlage %q, erwartet leer", get(id2))
	}
}

// Leere Anlagen-Spalte, am Profil steht als Vorgabe die Nummer „2“ der Zuordnungsliste:
// Trockenlauf, Lauf und rückwirkendes Anwenden (auch auf automatisch Archiviertes) setzen die
// Anlage zu Nummer 2. Von Hand gesetzte Anlagen bleiben – auch wenn die Nummer beim Import
// noch gar nicht zugeordnet war.
func TestAssetDefaultNumberForEmptyColumn(t *testing.T) {
	f := newInFix(t, fixOpt{info: refNameInfo(), maps: append(stdMaps(RefTicket),
		FieldMap{ForeignColumn: "Anlage", PDHField: "infrastructure_id", Direction: DirIn, Position: 4})})
	ctx := context.Background()
	pool := f.sf.pool
	who := f.person()
	infra := map[string]string{}
	for _, n := range []string{"zwei", "sieben", "hand"} {
		var id string
		must(t, pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, n+" "+f.tag).Scan(&id))
		infra[n] = id
	}
	t.Cleanup(func() {
		cleanupProfileRecords(f.sf, f.p.ID)
		for _, id := range infra {
			_, _ = pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, id)
		}
	})
	asset := func(nr int) (v string) {
		t.Helper()
		must(t, pool.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, '') FROM tickets WHERE id = $1::uuid`, *f.link(k(nr)).RefID).Scan(&v))
		return
	}
	byHand := func(nr int) {
		id := *f.link(k(nr)).RefID
		f.pdhUpdate(id, "infrastructure_id = $2::uuid, updated_at = now()", infra["hand"])
		f.note("ticket", id, "update", "infrastructure_id", "hand", "Infrastruktur geändert", who)
	}
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAsset, "7", infra["sieben"]))
	// Vor der Vorgabe übernommen: 1 bis 3 leer, 4 mit Nummer 7, 5 mit noch unbekannter Nummer.
	for nr, col := range []any{nil, nil, nil, "7", "8"} {
		f.refRow(int64(nr+1), nil, col, nil)
		f.ff.set(nr+1, "Zustand", "erledigt")
	}
	f.mustRun()
	byHand(3)
	byHand(5)
	f.nightArchive("ticket", *f.link(k(2)).RefID, *f.link(k(3)).RefID, *f.link(k(5)).RefID)

	f.p.Defaults = map[string]string{"infrastructure_id": "2"}
	must(t, f.s.SaveProfile(ctx, f.p, systemUser))
	f.reload()
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAsset, "2", infra["zwei"]))
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAsset, "8", infra["sieben"]))
	for _, fd := range Fields(RefTicket) {
		if fd.Key == "infrastructure_id" {
			must(t, f.s.CheckRefDefault(ctx, f.p.ID, fd, "2")) // beim Speichern angenommen
		}
	}

	// Trockenlauf und Lauf: eine neue Zeile mit leerer Spalte.
	f.refRow(6, nil, nil, nil)
	_, previews, err := f.in.Run(ctx, f.p, f.maps, f.ff, f.d, RunOptions{Dry: true})
	must(t, err)
	found := false
	for _, pv := range previews {
		found = found || pv.ForeignKey == k(6) && pv.Values["infrastructure_id"] == infra["zwei"]
	}
	if !found {
		t.Errorf("Trockenlauf ohne die Anlage der Vorgabe: %+v", previews)
	}
	f.mustRun()
	if got := asset(6); got != infra["zwei"] {
		t.Errorf("Lauf: Anlage %q, erwartet Nummer 2", got)
	}

	r := f.retroBoth()
	if r.Failed != 0 || r.Retro.FromArchive != 1 || r.Retro.Reopened != 0 {
		t.Errorf("Ergebnis: %s", sumKey(r))
	}
	for nr, want := range map[int]string{1: "zwei", 2: "zwei", 3: "hand", 4: "sieben", 5: "hand", 6: "zwei"} {
		if got := asset(nr); got != infra[want] {
			t.Errorf("Zeile %d: Anlage %q, erwartet %s", nr, got, want)
		}
	}
	for _, nr := range []int{2, 3, 5} {
		if s := f.archState("ticket", *f.link(k(nr)).RefID); s.archivedAt == nil {
			t.Errorf("Zeile %d nicht mehr im Archiv", nr)
		}
	}
	if r := f.retroBoth(); r.Retro.FromArchive != 0 || r.Changed != 0 && asset(5) != infra["hand"] {
		t.Errorf("erneutes Anwenden: %s, Zeile 5 %q", sumKey(r), asset(5))
	}
	if asset(3) != infra["hand"] || asset(5) != infra["hand"] {
		t.Error("von Hand gesetzte Anlage beim zweiten Anwenden überschrieben")
	}
}
