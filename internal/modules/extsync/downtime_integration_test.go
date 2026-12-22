package extsync

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// Ein Stillstand aus dem Abgleich endet mit der Störung (Migration 391): Liefert das Fremdsystem
// kein Ende, bleibt er nicht auf „läuft“ stehen, wenn die Störung erledigt wird.
func TestFaultDowntimeEndsWithFault(t *testing.T) {
	info := fakeMeldungenInfo(true)
	info.Columns = append(info.Columns,
		Column{Name: "AnlageNr", Type: "int", Nullable: true},
		Column{Name: "Beginn", Type: "datetimeoffset", Nullable: true})
	maps := []FieldMap{
		{ForeignColumn: "Titel", PDHField: "title", Direction: DirIn, Position: 0},
		{ForeignColumn: "Prio", PDHField: "severity", Direction: DirIn, Translate: stdTranslatePrio, Position: 1},
		{ForeignColumn: "AnlageNr", PDHField: "infrastructure_id", Direction: DirIn, Position: 2},
		{ForeignColumn: "Beginn", PDHField: "downtime_start", Direction: DirIn, Position: 3},
		{ForeignColumn: "Beschreibung", PDHField: "description", Direction: DirIn, Position: 4},
	}
	f := newInFix(t, fixOpt{target: RefFault, info: info, maps: maps})
	ctx := context.Background()
	pool := f.sf.pool
	var infra string
	must(t, pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "Stillstand Ende "+f.tag).Scan(&infra))
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM downtimes WHERE infrastructure_id = $1::uuid`, infra)
		cleanupProfileRecords(f.sf, f.p.ID)
		_, _ = pool.Exec(c, `DELETE FROM infrastructure WHERE id = $1::uuid`, infra)
	})
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAsset, "7", infra))
	begin := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	f.ff.put(map[string]any{"Nr": int64(1), "Titel": "Läuft " + f.tag, "Prio": "hoch", "Zustand": "offen",
		"AnlageNr": int64(7), "Beginn": begin, "Beschreibung": "Anlage im Stillstand"})
	if r := f.run(RunOptions{}); r.New != 1 || r.Failed != 0 {
		t.Fatalf("Lauf: %+v", r)
	}
	id, _, _, _, _ := f.rec(k(1))
	open := func() int {
		return f.count(`SELECT count(*) FROM downtimes WHERE fault_id = $1 AND ended_at IS NULL`, id)
	}
	if open() != 1 {
		t.Fatalf("der Stillstand sollte laufen")
	}
	_, err := pool.Exec(ctx, `UPDATE faults SET status = 'resolved', resolved_at = now() WHERE id = $1::uuid`, id)
	must(t, err)
	if open() != 0 {
		t.Errorf("der Stillstand läuft weiter, obwohl die Störung erledigt ist")
	}
}

// Stillstand aus dem Abgleich (Entwurf 3.5, 0.82.81): Beginn und Ende der
// Fremdzeile landen als Eintrag in downtimes an der Anlage der Störmeldung,
// mit Grund aus der Zuordnungsliste; Änderungen werden nachgeführt, nie doppelt.
func TestInboundFaultDowntime(t *testing.T) {
	info := fakeMeldungenInfo(true)
	info.Columns = append(info.Columns,
		Column{Name: "AnlageNr", Type: "int", Nullable: true},
		Column{Name: "GrundNr", Type: "int", Nullable: true},
		Column{Name: "Beginn", Type: "datetimeoffset", Nullable: true},
		Column{Name: "Ende", Type: "datetimeoffset", Nullable: true})
	maps := []FieldMap{
		{ForeignColumn: "Titel", PDHField: "title", Direction: DirIn, Position: 0},
		{ForeignColumn: "Prio", PDHField: "severity", Direction: DirIn, Translate: stdTranslatePrio, Position: 1},
		{ForeignColumn: "AnlageNr", PDHField: "infrastructure_id", Direction: DirIn, Position: 2},
		{ForeignColumn: "GrundNr", PDHField: "downtime_reason_id", Direction: DirIn, Position: 3},
		{ForeignColumn: "Beginn", PDHField: "downtime_start", Direction: DirIn, Position: 4},
		{ForeignColumn: "Ende", PDHField: "downtime_end", Direction: DirIn, Position: 5},
		{ForeignColumn: "Beschreibung", PDHField: "description", Direction: DirIn, Position: 6},
	}
	f := newInFix(t, fixOpt{target: RefFault, info: info, maps: maps})
	ctx := context.Background()
	pool := f.sf.pool
	var infra, infra2, reason string
	must(t, pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "Stillstand A "+f.tag).Scan(&infra))
	must(t, pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "Stillstand B "+f.tag).Scan(&infra2))
	must(t, pool.QueryRow(ctx, `INSERT INTO downtime_reasons (key, name, sort) VALUES ($1, $2, 99) RETURNING id::text`,
		"oel-"+f.tag, "Ölmangel "+f.tag).Scan(&reason))
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM downtimes WHERE infrastructure_id IN ($1::uuid, $2::uuid)`, infra, infra2)
		cleanupProfileRecords(f.sf, f.p.ID)
		_, _ = pool.Exec(c, `DELETE FROM infrastructure WHERE id IN ($1::uuid, $2::uuid)`, infra, infra2)
		_, _ = pool.Exec(c, `DELETE FROM downtime_reasons WHERE id = $1::uuid`, reason)
	})
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAsset, "7", infra))
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAsset, "8", infra2))
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindDowntimeReason, "3", reason))

	begin := time.Date(2026, 11, 30, 6, 0, 0, 0, time.UTC)
	put := func(nr int64, titel string, anlage any, beginn, ende any) {
		f.ff.put(map[string]any{"Nr": nr, "Titel": titel + " " + f.tag, "Prio": "hoch", "Zustand": "offen",
			"AnlageNr": anlage, "GrundNr": int64(3), "Beginn": beginn, "Ende": ende,
			"Beschreibung": "Anlage im Stillstand"})
	}
	put(1, "Mit Stillstand", int64(7), begin, nil)          // läuft noch
	put(2, "Ohne Beginn", int64(7), nil, nil)               // kein Stillstand
	put(3, "Ohne Anlage", nil, begin, begin.Add(time.Hour)) // Vermerk statt Stillstand
	r := f.run(RunOptions{})
	if r.New != 3 || r.Failed != 0 {
		t.Fatalf("Lauf: %+v", r)
	}
	type dt struct {
		infra, reason, name, origin string
		start                       time.Time
		end                         *time.Time
	}
	read := func(key string) (dt, bool) {
		t.Helper()
		id, _, _, _, _ := f.rec(key)
		var d dt
		err := pool.QueryRow(ctx, `SELECT infrastructure_id::text, COALESCE(reason_id::text, ''), reason_name, origin, started_at, ended_at
			FROM downtimes WHERE fault_id = $1`, id).Scan(&d.infra, &d.reason, &d.name, &d.origin, &d.start, &d.end)
		if err != nil {
			return d, false
		}
		return d, true
	}
	d, ok := read(k(1))
	if !ok || d.infra != infra || d.reason != reason || d.name != "Ölmangel "+f.tag || d.origin != "sync" ||
		!d.start.Equal(begin) || d.end != nil {
		t.Fatalf("Stillstand Zeile 1: %v %+v", ok, d)
	}
	if _, ok := read(k(2)); ok {
		t.Error("Zeile ohne Beginn hat einen Stillstand")
	}
	if _, ok := read(k(3)); ok {
		t.Error("Zeile ohne Anlage hat einen Stillstand")
	}
	id3, _, _, _, _ := f.rec(k(3))
	if n := f.count(`SELECT count(*) FROM record_history WHERE ref_type = 'fault' AND ref_id = $1 AND message = $2`,
		id3, noteDowntimeNoAsset); n != 1 {
		t.Errorf("Vermerk ohne Anlage: %d", n)
	}

	// Ende kommt später: derselbe Eintrag wird nachgeführt, kein zweiter.
	f.ff.set(1, "Ende", begin.Add(90*time.Minute))
	r = f.run(RunOptions{})
	if r.Failed != 0 || r.Changed != 1 {
		t.Fatalf("Lauf mit Ende: %+v", r)
	}
	d, _ = read(k(1))
	if d.end == nil || !d.end.Equal(begin.Add(90*time.Minute)) {
		t.Fatalf("Ende nicht nachgeführt: %+v", d)
	}
	id1, _, _, _, _ := f.rec(k(1))
	if n := f.count(`SELECT count(*) FROM downtimes WHERE fault_id = $1`, id1); n != 1 {
		t.Fatalf("%d Stillstände zur Störmeldung", n)
	}

	// An Anlage B läuft schon ein Stillstand (Terminal): kein zweiter laufender,
	// Vermerk am Verlauf, die Störmeldung selbst kommt trotzdem.
	_, err := pool.Exec(ctx, `INSERT INTO downtimes (infrastructure_id, reason_name, started_at, origin) VALUES ($1::uuid, 'Terminal', now(), 'terminal')`, infra2)
	must(t, err)
	put(4, "Zweiter laufend", int64(8), begin, nil)
	r = f.run(RunOptions{})
	if r.Failed != 0 || r.New != 1 {
		t.Fatalf("Lauf bei laufendem Stillstand: %+v", r)
	}
	if _, ok := read(k(4)); ok {
		t.Error("zweiter laufender Stillstand an derselben Anlage angelegt")
	}
	id4, title4, _, _, _ := f.rec(k(4))
	if title4 != f.title("Zweiter laufend") {
		t.Errorf("Störmeldung nicht angelegt: %q", title4)
	}
	if n := f.count(`SELECT count(*) FROM record_history WHERE ref_type = 'fault' AND ref_id = $1 AND message = $2`,
		id4, noteDowntimeRunning); n != 1 {
		t.Errorf("Vermerk laufender Stillstand: %d", n)
	}

	// Nachholen: Der Terminal-Stillstand an B endet, die Zeile ändert sich im
	// Fremdsystem – jetzt wird der Stillstand der Störmeldung erfasst.
	_, err = pool.Exec(ctx, `UPDATE downtimes SET ended_at = now() + interval '1 second' WHERE infrastructure_id = $1::uuid AND fault_id IS NULL`, infra2)
	must(t, err)
	f.ff.set(4, "Titel", "Zweiter laufend neu "+f.tag)
	r = f.run(RunOptions{})
	if r.Failed != 0 {
		t.Fatalf("Lauf Nachholen: %+v", r)
	}
	if d, ok := read(k(4)); !ok || d.infra != infra2 || !d.start.Equal(begin) {
		t.Errorf("Stillstand nicht nachgeholt: %v %+v", ok, d)
	}

	// Am Terminal beendet, Fremdsystem kennt kein Ende: der nächste Lauf öffnet
	// den Stillstand nicht wieder.
	put(6, "Am Terminal beendet", int64(7), begin.Add(2*time.Hour), nil)
	r = f.run(RunOptions{})
	if r.Failed != 0 {
		t.Fatalf("Lauf Zeile 6: %+v", r)
	}
	id6, _, _, _, _ := f.rec(k(6))
	_, err = pool.Exec(ctx, `UPDATE downtimes SET ended_at = started_at + interval '30 minutes' WHERE fault_id = $1`, id6)
	must(t, err)
	f.ff.set(6, "Titel", "Am Terminal beendet neu "+f.tag)
	r = f.run(RunOptions{})
	if r.Failed != 0 {
		t.Fatalf("Lauf nach Terminal-Ende: %+v", r)
	}
	if d, _ := read(k(6)); d.end == nil || !d.end.Equal(begin.Add(150*time.Minute)) {
		t.Errorf("am Terminal gesetztes Ende verloren: %+v", d)
	}
	// Beginn hinter das vorhandene Ende verschoben, ohne neues Ende: bleibt beendet.
	f.ff.set(6, "Beginn", begin.Add(10*time.Hour))
	r = f.run(RunOptions{})
	if r.Failed != 0 {
		t.Fatalf("Lauf Beginn hinter Ende: %+v", r)
	}
	if d, _ := read(k(6)); d.end == nil || !d.start.Before(*d.end) {
		t.Errorf("Stillstand wieder geöffnet oder ungültig: %+v", d)
	}
	// Archiviert: wird nicht mehr geändert und nicht neu angelegt.
	_, err = pool.Exec(ctx, `UPDATE downtimes SET archived_at = now() WHERE fault_id = $1`, id6)
	must(t, err)
	f.ff.set(6, "Ende", begin.Add(11*time.Hour))
	r = f.run(RunOptions{})
	if r.Failed != 0 {
		t.Fatalf("Lauf archiviert: %+v", r)
	}
	var n int
	var end time.Time
	must(t, pool.QueryRow(ctx, `SELECT count(*), max(ended_at) FROM downtimes WHERE fault_id = $1`, id6).Scan(&n, &end))
	if n != 1 || !end.Equal(begin.Add(150*time.Minute)) {
		t.Errorf("archivierter Stillstand geändert: %d Einträge, Ende %v", n, end)
	}
	// Zeile 6: das Ende aus dem Fremdsystem verliert schon nach der Konfliktregel (am
	// Terminal gesetzt) – am archivierten Stillstand änderte sich nichts, also kein Vermerk.
	if n := f.count(`SELECT count(*) FROM record_history WHERE ref_type = 'fault' AND ref_id = $1 AND message = $2`,
		id6, NoteArchivedSkipped); n != 0 {
		t.Errorf("Vermerk ohne Abweichung: %d", n)
	}
	// Zeile 1: Stillstand archiviert, das Fremdsystem verlängert das Ende – nicht übernommen,
	// aber nicht stumm: ein Vermerk an der Störmeldung, auch nach einem weiteren Lauf nur einmal.
	_, err = pool.Exec(ctx, `UPDATE downtimes SET archived_at = now() WHERE fault_id = $1`, id1)
	must(t, err)
	f.ff.set(1, "Ende", begin.Add(100*time.Minute))
	for run := 0; run < 2; run++ {
		if r = f.run(RunOptions{}); r.Failed != 0 {
			t.Fatalf("Lauf %d archiviert: %+v", run, r)
		}
	}
	if d, _ := read(k(1)); d.end == nil || !d.end.Equal(begin.Add(90*time.Minute)) {
		t.Errorf("archivierter Stillstand von Zeile 1 geändert: %+v", d)
	}
	if n := f.count(`SELECT count(*) FROM record_history WHERE ref_type = 'fault' AND ref_id = $1 AND message = $2`,
		id1, NoteArchivedSkipped); n != 1 {
		t.Errorf("Vermerk archivierter Stillstand: %d, erwartet 1", n)
	}

	// Wechsel auf eine Anlage mit laufendem Stillstand scheitert; ein späterer
	// Lauf, der nur den Titel ändert, holt Anlage und neuen Beginn nach – nicht
	// die alten Zeiten der Stillstandszeile.
	var infra3 string
	must(t, pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "Stillstand C "+f.tag).Scan(&infra3))
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM downtimes WHERE infrastructure_id = $1::uuid`, infra3)
		_, _ = pool.Exec(c, `DELETE FROM infrastructure WHERE id = $1::uuid`, infra3)
	})
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAsset, "9", infra3))
	_, err = pool.Exec(ctx, `INSERT INTO downtimes (infrastructure_id, reason_name, started_at, origin) VALUES ($1::uuid, 'Terminal', now(), 'terminal')`, infra3)
	must(t, err)
	// Zeile 6 ist beendet, Anlage A frei: Zeile 7 läuft an A.
	put(7, "Wechsel", int64(7), begin.Add(3*time.Hour), nil)
	r = f.run(RunOptions{})
	if r.Failed != 0 {
		t.Fatalf("Lauf Zeile 7: %+v", r)
	}
	f.ff.set(7, "AnlageNr", int64(9))
	f.ff.set(7, "Beginn", begin.Add(3*time.Hour+30*time.Minute))
	r = f.run(RunOptions{})
	if r.Failed != 0 {
		t.Fatalf("Lauf Wechsel: %+v", r)
	}
	if d, _ := read(k(7)); d.infra != infra {
		t.Errorf("Wechsel trotz laufendem Stillstand übernommen: %+v", d)
	}
	_, err = pool.Exec(ctx, `UPDATE downtimes SET ended_at = now() + interval '1 second' WHERE infrastructure_id = $1::uuid AND fault_id IS NULL`, infra3)
	must(t, err)
	f.ff.set(7, "Titel", "Wechsel neu "+f.tag)
	r = f.run(RunOptions{})
	if r.Failed != 0 {
		t.Fatalf("Lauf nach Wechsel: %+v", r)
	}
	if d, _ := read(k(7)); d.infra != infra3 || !d.start.Equal(begin.Add(3*time.Hour+30*time.Minute)) {
		t.Errorf("Soll nach gescheitertem Wechsel nicht nachgeholt: %+v", d)
	}

	// Ende vor dem Beginn: Ende wird nicht übernommen (Vermerk), Beginn bleibt.
	put(5, "Ende falsch", int64(7), begin.Add(5*time.Hour), begin.Add(4*time.Hour))
	f.ff.set(1, "Titel", fmt.Sprintf("Mit Stillstand neu %s", f.tag))
	r = f.run(RunOptions{})
	if r.Failed != 0 {
		t.Fatalf("Lauf Ende falsch: %+v", r)
	}
	d, ok = read(k(5))
	if !ok || d.end != nil || !d.start.Equal(begin.Add(5*time.Hour)) {
		t.Errorf("Ende vor Beginn: %v %+v", ok, d)
	}

	// Ohne Stillstandswort in Beschreibung und Kommentar entsteht kein Stillstand;
	// nennt die Beschreibung später das Wort, holt der nächste Lauf ihn nach.
	// (Anlage B: der laufende Stillstand von Zeile 4 wird vorher beendet.)
	_, err = pool.Exec(ctx, `UPDATE downtimes SET ended_at = started_at + interval '1 minute' WHERE fault_id = $1::uuid`, id4)
	must(t, err)
	put(8, "Ohne Wort", int64(8), begin.Add(20*time.Hour), nil)
	f.ff.set(8, "Beschreibung", "Klimagerät defekt")
	if r = f.run(RunOptions{}); r.Failed != 0 {
		t.Fatalf("Lauf Zeile 8: %+v", r)
	}
	if _, ok := read(k(8)); ok {
		t.Error("Stillstand ohne Stillstandswort angelegt")
	}
	f.ff.set(8, "Beschreibung", "Klimagerät defekt, Anlage steht still")
	if r = f.run(RunOptions{}); r.Failed != 0 {
		t.Fatalf("Lauf Zeile 8 mit Wort: %+v", r)
	}
	if _, ok := read(k(8)); !ok {
		t.Error("Stillstand mit Stillstandswort nicht angelegt")
	}
}
