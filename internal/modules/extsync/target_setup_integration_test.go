package extsync

import (
	"context"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/ruesten"
	"pdh/internal/modules/stillstand"
)

// Rüstzeit, Ordnung & Sauberkeit und Stillstand als Ziel des Abgleichs
// (0.82.101, Festlegungen 2, 4, 5, 6): die Regel-Liste entscheidet je Zeile,
// Anlage und Rüstgrund kommen aus den Zuordnungslisten, der Beginn aus einer
// Spalte (sonst aus dem Anlagedatum der Zeile).

// kindFix ist ein Profil im Regel-Modus: Art R → Rüstzeit, O → Ordnung &
// Sauberkeit, D → Stillstand, sonst Ticket. Anlage 7 und Rüstgrund 3 sind
// zugeordnet, ebenso Stillstandsgrund 5.
type kindFix struct {
	*inFix
	infra, setupReason, dtReason string
}

func kindInfo() *TableInfo {
	info := fakeMeldungenInfo(true)
	info.Columns = append(info.Columns,
		Column{Name: "Art", Type: "nvarchar", Nullable: true},
		Column{Name: "AnlageNr", Type: "int", Nullable: true},
		Column{Name: "GrundNr", Type: "int", Nullable: true},
		Column{Name: "StGrundNr", Type: "int", Nullable: true},
		Column{Name: "Melder", Type: "nvarchar", Nullable: true},
		Column{Name: "Beginn", Type: "datetimeoffset", Nullable: true},
		Column{Name: "Erstellt", Type: "datetimeoffset", Nullable: true})
	return info
}

func kindMaps() []FieldMap {
	return []FieldMap{
		{ForeignColumn: "Titel", PDHField: "title", Direction: DirIn, Position: 0},
		{ForeignColumn: "Beschreibung", PDHField: "description", Direction: DirIn, Position: 1},
		{ForeignColumn: "Prio", PDHField: "priority", Direction: DirIn, Translate: stdTranslatePrio, Position: 2},
		{ForeignColumn: "AnlageNr", PDHField: "infrastructure_id", Direction: DirIn, Position: 3},
		{ForeignColumn: "GrundNr", PDHField: "setup_reason_id", Direction: DirIn, Position: 4},
		{ForeignColumn: "StGrundNr", PDHField: "downtime_reason_id", Direction: DirIn, Position: 5},
		{ForeignColumn: "Melder", PDHField: "reporter_name", Direction: DirIn, Position: 6},
		{ForeignColumn: "Beginn", PDHField: "started_at", Direction: DirIn, Position: 7},
	}
}

func newKindFix(t *testing.T, createdCol string) *kindFix {
	return newKindFixWith(t, createdCol, kindInfo(), kindMaps())
}

func newKindFixWith(t *testing.T, createdCol string, info *TableInfo, maps []FieldMap) *kindFix {
	t.Helper()
	f := newInFix(t, fixOpt{target: RefTicket, info: info, maps: maps, createdCol: createdCol})
	ctx := context.Background()
	pool := f.sf.pool
	f.p.RowRules = []TargetRule{
		{Kind: RefSetup, Rule: ruleIn("Art", "R")},
		{Kind: RefClean, Rule: ruleIn("Art", "O")},
		{Kind: RefDowntime, Rule: ruleIn("Art", "D")},
	}
	f.p.RowDefault = RefTicket
	must(t, f.s.SaveProfile(ctx, f.p, systemUser))
	f.reload()
	f.in.Targets[RefSetup] = NewSetupTarget(pool, ruesten.NewStore(pool), RefSetup)
	f.in.Targets[RefClean] = NewSetupTarget(pool, ruesten.NewStore(pool), RefClean)
	f.in.Targets[RefDowntime] = NewDowntimeTarget(pool, stillstand.NewStore(pool))
	kf := &kindFix{inFix: f}
	must(t, pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`,
		"Ziel-Anlage "+f.tag).Scan(&kf.infra))
	must(t, pool.QueryRow(ctx, `INSERT INTO setup_reasons (key, name, grp, sort) VALUES ($1, $2, 'setup', 99) RETURNING id::text`,
		"fmt-"+f.tag, "Formatwechsel "+f.tag).Scan(&kf.setupReason))
	must(t, pool.QueryRow(ctx, `INSERT INTO downtime_reasons (key, name, sort) VALUES ($1, $2, 99) RETURNING id::text`,
		"luft-"+f.tag, "Luftmangel "+f.tag).Scan(&kf.dtReason))
	t.Cleanup(func() {
		c := context.Background()
		cleanupProfileRecords(f.sf, f.p.ID)
		_, _ = pool.Exec(c, `DELETE FROM record_history WHERE ref_type = 'setup' AND ref_id IN (SELECT id FROM setup_times WHERE infrastructure_id = $1::uuid)`, kf.infra)
		_, _ = pool.Exec(c, `DELETE FROM setup_times WHERE infrastructure_id = $1::uuid`, kf.infra)
		_, _ = pool.Exec(c, `DELETE FROM downtimes WHERE infrastructure_id = $1::uuid`, kf.infra)
		_, _ = pool.Exec(c, `DELETE FROM infrastructure WHERE id = $1::uuid`, kf.infra)
		_, _ = pool.Exec(c, `DELETE FROM setup_reasons WHERE id = $1::uuid`, kf.setupReason)
		_, _ = pool.Exec(c, `DELETE FROM downtime_reasons WHERE id = $1::uuid`, kf.dtReason)
	})
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAsset, "7", kf.infra))
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindSetupReason, "3", kf.setupReason))
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindDowntimeReason, "5", kf.dtReason))
	return kf
}

// put legt eine Zeile an; nil-Werte bleiben leer.
func (f *kindFix) put(nr int64, art string, anlage, grund any, beginn any) {
	f.ff.put(map[string]any{"Nr": nr, "Titel": "Zeile " + f.tag, "Beschreibung": "Text " + art, "Prio": "hoch",
		"Zustand": "offen", "Art": art, "AnlageNr": anlage, "GrundNr": grund, "StGrundNr": int64(5),
		"Melder": "Huber", "Beginn": beginn})
}

type setupRow struct {
	infra, reason, reasonKey, origin, kind, status, note, operator string
	start                                                         time.Time
}

func (f *kindFix) setupRec(key string) (setupRow, string) {
	f.t.Helper()
	l := f.link(key)
	if l.RefID == nil {
		f.t.Fatalf("Verknüpfung %s ohne Datensatz: %+v", key, l)
	}
	var s setupRow
	must(f.t, f.sf.pool.QueryRow(context.Background(), `SELECT s.infrastructure_id::text, s.reason_id::text, r.key, s.origin,
			s.kind, s.status, s.note, s.operator_name, s.started_at
		FROM setup_times s JOIN setup_reasons r ON r.id = s.reason_id WHERE s.id = $1::uuid`, *l.RefID).
		Scan(&s.infra, &s.reason, &s.reasonKey, &s.origin, &s.kind, &s.status, &s.note, &s.operator, &s.start))
	return s, *l.RefID
}

func TestInboundSetupTarget(t *testing.T) {
	f := newKindFix(t, "")
	begin := time.Date(2026, 12, 1, 6, 30, 0, 0, time.UTC)
	f.put(1, "R", int64(7), int64(3), begin)
	r := f.run(RunOptions{})
	if r.New != 1 || r.Failed != 0 {
		t.Fatalf("Lauf: %+v", r)
	}
	if l := f.link(k(1)); l.RefType != RefSetup || l.LastError != "" {
		t.Fatalf("Verknüpfung: %+v", l)
	}
	s, id := f.setupRec(k(1))
	if s.infra != f.infra || s.reason != f.setupReason || s.origin != "sync" || s.kind != "setup" ||
		s.status != "running" || !s.start.Equal(begin) || s.operator != "Huber" {
		t.Fatalf("Rüstzeit: %+v", s)
	}
	if !strings.HasPrefix(s.note, "Zeile "+f.tag) || !strings.Contains(s.note, "Text R") {
		t.Errorf("Vermerk %q: Titel davor, dann Beschreibung", s.note)
	}
	if n := f.count(`SELECT count(*) FROM record_history WHERE ref_type = 'setup' AND ref_id = $1 AND action = 'sync_origin'`, id); n != 1 {
		t.Errorf("Herkunftseintrag: %d", n)
	}
	// Unverändert: kein Abgleich, kein Widerspruch.
	if r = f.run(RunOptions{}); r.New != 0 || r.Changed != 0 || r.Failed != 0 {
		t.Fatalf("zweiter Lauf: %+v", r)
	}
	// Beschreibung und Beginn ändern sich im Fremdsystem: übernommen.
	f.ff.set(1, "Beschreibung", "Neuer Text")
	f.ff.set(1, "Beginn", begin.Add(15*time.Minute))
	if r = f.run(RunOptions{}); r.Changed != 1 || r.Failed != 0 {
		t.Fatalf("Lauf mit Änderung: %+v", r)
	}
	s, _ = f.setupRec(k(1))
	if !strings.Contains(s.note, "Neuer Text") || !strings.HasPrefix(s.note, "Zeile "+f.tag) || !s.start.Equal(begin.Add(15*time.Minute)) {
		t.Errorf("Änderung nicht übernommen: %+v", s)
	}
	if n := f.count(`SELECT count(*) FROM record_history WHERE ref_type = 'setup' AND ref_id = $1 AND message LIKE '%nicht übernommen%'`, id); n != 0 {
		t.Errorf("%d Widerspruchsvermerke", n)
	}
	if r = f.run(RunOptions{}); r.Changed != 0 || r.Failed != 0 {
		t.Fatalf("Lauf danach: %+v", r)
	}
	// Kommentar aus dem Fremdsystem: Verlaufseintrag.
	cid, err := f.in.Targets[RefSetup].AddImported(context.Background(), id, ImportedComment{Text: "Werkzeug fehlt", Author: "Meier"}, CommentToAction, systemUser)
	must(t, err)
	if cid == "" || f.count(`SELECT count(*) FROM record_history WHERE ref_type = 'setup' AND ref_id = $1 AND message = $2`,
		id, "Kommentar aus dem Fremdsystem: Meier: Werkzeug fehlt") != 1 {
		t.Errorf("Kommentar nicht im Verlauf (%q)", cid)
	}
	if got, found, err := f.in.Targets[RefSetup].FindOrigin(context.Background(), f.p.ID, k(1)); err != nil || !found || got != id {
		t.Errorf("FindOrigin: %q %v %v", got, found, err)
	}
}

func TestInboundCleanTarget(t *testing.T) {
	f := newKindFix(t, "")
	begin := time.Date(2026, 12, 1, 7, 0, 0, 0, time.UTC)
	// Rüstgrund 3 ist zugeordnet, gilt aber nicht für Ordnung & Sauberkeit.
	f.put(1, "O", int64(7), int64(3), begin)
	r := f.run(RunOptions{})
	if r.New != 1 || r.Failed != 0 {
		t.Fatalf("Lauf: %+v", r)
	}
	if l := f.link(k(1)); l.RefType != RefClean {
		t.Fatalf("Verknüpfung: %+v", l)
	}
	s, _ := f.setupRec(k(1))
	if s.kind != "clean" || s.reasonKey != ruesten.ReasonCleanDefault || s.origin != "sync" || !s.start.Equal(begin) {
		t.Fatalf("Ordnung & Sauberkeit: %+v", s)
	}
	if r = f.run(RunOptions{}); r.Changed != 0 || r.Failed != 0 {
		t.Fatalf("zweiter Lauf: %+v", r)
	}
	// Eine Rüstzeit an derselben Anlage läuft daneben (je Art höchstens eine).
	f.put(2, "R", int64(7), int64(3), begin)
	if r = f.run(RunOptions{}); r.New != 1 || r.Failed != 0 {
		t.Fatalf("Rüstzeit neben Ordnung & Sauberkeit: %+v", r)
	}
}

func TestInboundSetupMissingRequired(t *testing.T) {
	f := newKindFix(t, "Erstellt")
	begin := time.Now().UTC().Truncate(time.Second)
	f.put(1, "R", int64(99), int64(3), begin) // Anlage 99 nicht zugeordnet
	f.put(2, "R", int64(7), int64(44), begin) // Rüstgrund 44 nicht zugeordnet
	f.put(3, "R", int64(7), int64(3), nil)    // ohne Beginn und ohne Anlagedatum
	f.put(4, "O", int64(7), nil, nil)         // ohne Beginn, Anlagedatum als Rückfall
	f.ff.set(4, "Erstellt", begin.Add(-time.Minute))
	r := f.run(RunOptions{})
	if r.New != 1 || r.Failed != 3 {
		t.Fatalf("Lauf: %+v", r)
	}
	wantErr := map[string]string{k(1): "Anlage fehlt", k(2): "Rüstgrund fehlt", k(3): "Beginn fehlt"}
	for key, w := range wantErr {
		l := f.link(key)
		if l.RefID != nil || !strings.Contains(l.LastError, w) {
			t.Errorf("%s: %+v, erwartet Fehler %q", key, l, w)
		}
	}
	if s, _ := f.setupRec(k(4)); !s.start.Equal(begin.Add(-time.Minute)) || s.kind != "clean" {
		t.Errorf("Beginn aus dem Anlagedatum: %+v", s)
	}
	if n := f.count(`SELECT count(*) FROM setup_times WHERE infrastructure_id = $1::uuid`, f.infra); n != 1 {
		t.Fatalf("%d Rüstzeiten trotz fehlender Angaben", n)
	}
	// Nach der Zuordnung legt der nächste Lauf an (Wiederholung der Verknüpfungen).
	ctx := context.Background()
	pool := f.sf.pool
	var other string
	must(t, pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`,
		"Zweite Anlage "+f.tag).Scan(&other))
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM record_history WHERE ref_type = 'setup' AND ref_id IN (SELECT id FROM setup_times WHERE infrastructure_id = $1::uuid)`, other)
		_, _ = pool.Exec(c, `DELETE FROM setup_times WHERE infrastructure_id = $1::uuid`, other)
		_, _ = pool.Exec(c, `DELETE FROM infrastructure WHERE id = $1::uuid`, other)
	})
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAsset, "99", other))
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindSetupReason, "44", f.setupReason))
	r = f.run(RunOptions{})
	// Zeilen 1 und 2 legen an; Zeile 3 hat weiter keinen Beginn.
	if r.New != 2 || r.Failed != 1 {
		t.Fatalf("Lauf nach Zuordnung: %+v", r)
	}
	for _, key := range []string{k(1), k(2)} {
		if l := f.link(key); l.RefID == nil || l.LastError != "" {
			t.Errorf("%s nach Zuordnung: %+v", key, l)
		}
	}
	if s, _ := f.setupRec(k(1)); s.infra != other {
		t.Errorf("Zeile 1 an Anlage %s", s.infra)
	}
	// Probelauf nennt die fehlenden Angaben ebenfalls.
	f.put(5, "R", int64(98), int64(3), begin)
	_, prev, err := f.in.Run(ctx, f.p, f.maps, f.ff, f.d, RunOptions{Dry: true})
	must(t, err)
	found := false
	for _, pv := range prev {
		if pv.ForeignKey == k(5) {
			found = len(pv.Errors) == 1 && strings.Contains(pv.Errors[0].Message, "Anlage fehlt") && pv.Target == RefSetup
		}
	}
	if !found {
		t.Errorf("Probelauf Zeile 5 ohne Fehler „Anlage fehlt“: %+v", prev)
	}
}

func TestInboundSetupRunningConflict(t *testing.T) {
	f := newKindFix(t, "")
	ctx := context.Background()
	pool := f.sf.pool
	// Am Terminal läuft schon eine Rüstzeit an der Anlage.
	var running string
	must(t, pool.QueryRow(ctx, `INSERT INTO setup_times (infrastructure_id, started_at, reason_id, origin, status, max_minutes, grace_minutes)
		VALUES ($1::uuid, now() - interval '10 minutes', $2::uuid, 'easy', 'running', 60, 5) RETURNING id::text`,
		f.infra, f.setupReason).Scan(&running))
	begin := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	f.put(1, "R", int64(7), int64(3), begin)
	r := f.run(RunOptions{})
	if r.New != 0 || r.Failed != 1 {
		t.Fatalf("Lauf: %+v", r)
	}
	if l := f.link(k(1)); l.RefID != nil || !strings.Contains(l.LastError, "läuft schon") {
		t.Fatalf("Verknüpfung: %+v", l)
	}
	if n := f.count(`SELECT count(*) FROM setup_times WHERE infrastructure_id = $1::uuid AND origin = 'sync'`, f.infra); n != 0 {
		t.Fatalf("%d Rüstzeiten aus dem Abgleich trotz laufender", n)
	}
	// Die laufende endet: der nächste Lauf legt an.
	_, err := pool.Exec(ctx, `UPDATE setup_times SET status = 'done', ended_at = now() WHERE id = $1::uuid`, running)
	must(t, err)
	if r = f.run(RunOptions{}); r.New != 1 || r.Failed != 0 {
		t.Fatalf("Lauf nach Ende: %+v", r)
	}
	if s, _ := f.setupRec(k(1)); s.origin != "sync" || !s.start.Equal(begin) {
		t.Errorf("Rüstzeit: %+v", s)
	}
}

// Widerspruch an Ordnung & Sauberkeit: der Vermerk „nicht übernommen“ steht im
// Verlauf der Rüstzeit (ref_type setup), nicht unter „clean“ (Fix-Runde 1).
func TestInboundCleanConflictNoteRef(t *testing.T) {
	f := newKindFix(t, "")
	ctx := context.Background()
	begin := time.Date(2026, 12, 1, 7, 0, 0, 0, time.UTC)
	f.put(1, "O", int64(7), nil, begin)
	if r := f.run(RunOptions{}); r.New != 1 || r.Failed != 0 {
		t.Fatalf("Lauf: %+v", r)
	}
	_, id := f.setupRec(k(1))
	// Im PDH von Hand geändert, danach auch im Fremdsystem anders: PDH gewinnt.
	_, err := f.sf.pool.Exec(ctx, `UPDATE setup_times SET started_at = $2 WHERE id = $1::uuid`, id, begin.Add(5*time.Minute))
	must(t, err)
	f.ff.set(1, "Beginn", begin.Add(20*time.Minute))
	if r := f.run(RunOptions{}); r.Changed != 1 || r.Failed != 0 {
		t.Fatalf("Lauf mit Widerspruch: %+v", r)
	}
	if n := f.count(`SELECT count(*) FROM record_history WHERE ref_type = 'setup' AND ref_id = $1 AND message LIKE '%nicht übernommen%'`, id); n != 1 {
		t.Errorf("%d Widerspruchsvermerke unter setup", n)
	}
	if n := f.count(`SELECT count(*) FROM record_history WHERE ref_type = 'clean' AND ref_id = $1`, id); n != 0 {
		t.Errorf("%d Verlaufseinträge unter clean", n)
	}
	if n := f.outbox(); n != 0 {
		t.Errorf("%d Wartelisteneinträge für Ordnung & Sauberkeit", n)
	}
}
