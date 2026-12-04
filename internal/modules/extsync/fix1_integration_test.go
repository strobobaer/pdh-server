package extsync

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Korrekturrunde 0.82.104: Befunde der unabhängigen Prüfungen zum rückwirkenden Anwenden.

// plants legt Anlagen an (Name → Kennung) und räumt sie samt Zeiten wieder auf.
func (f *inFix) plants(names ...string) map[string]string {
	f.t.Helper()
	ctx := context.Background()
	out := map[string]string{}
	for _, n := range names {
		var id string
		must(f.t, f.sf.pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, n+" "+f.tag).Scan(&id))
		out[n] = id
	}
	f.t.Cleanup(func() {
		cleanupProfileRecords(f.sf, f.p.ID)
		for _, id := range out {
			for _, q := range []string{`DELETE FROM downtimes WHERE infrastructure_id = $1::uuid`, `DELETE FROM setup_times WHERE infrastructure_id = $1::uuid`,
				`DELETE FROM infrastructure WHERE id = $1::uuid`} {
				_, _ = f.sf.pool.Exec(context.Background(), q, id)
			}
		}
	})
	return out
}

func (f *inFix) setDefaults(d map[string]string) {
	f.t.Helper()
	f.p.Defaults = d
	must(f.t, f.s.SaveProfile(context.Background(), f.p, systemUser))
	f.reload()
}

// 1 (W1): Beim Umwandeln gelten die von Hand gesetzte Anlage und Kategorie auch am neuen
// Vorgang – mit leerer Spalte und Vorgabe „2“, offen im Bestand und aus dem Archiv.
func TestConvertKeepsManualAssetAndCategory(t *testing.T) {
	for _, from := range []string{RefTicket, RefFault} {
		for _, archived := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/Archiv %v", from, archived), func(t *testing.T) {
				f := newKindFix(t, "")
				f.cleanupMoved()
				ctx := context.Background()
				pool := f.sf.pool
				who := f.person()
				pl := f.plants("zwei", "hand")
				cats := map[string]string{}
				for _, n := range []string{"fremd", "hand"} {
					var id string
					must(t, pool.QueryRow(ctx, `INSERT INTO categories (name, assign_user_id) VALUES ($1, CASE WHEN $2 = 'fremd' THEN $3::uuid END) RETURNING id::text`,
						"K-"+n+" "+f.tag, n, who).Scan(&id))
					cats[n] = id
				}
				t.Cleanup(func() {
					cleanupProfileRecords(f.sf, f.p.ID)
					_, _ = pool.Exec(context.Background(), `DELETE FROM categories WHERE id = ANY($1::uuid[])`, []string{cats["fremd"], cats["hand"]})
				})
				f.ff.info.Columns = append(f.ff.info.Columns, Column{Name: "Ende", Type: "datetimeoffset", Nullable: true}, Column{Name: "Kat", Type: "nvarchar", Nullable: true})
				f.p.RowRules = append(f.p.RowRules, TargetRule{Kind: RefFault, Rule: ruleIn("Art", "S")})
				must(t, f.s.SaveProfile(ctx, f.p, systemUser))
				maps := append(kindMaps(), FieldMap{ForeignColumn: "Prio", PDHField: "severity", Direction: DirIn, Translate: stdTranslatePrio, Position: 8},
					FieldMap{ForeignColumn: "Ende", PDHField: "closed_at", Direction: DirIn, Position: 9})
				f.setMaps(maps)
				b := time.Date(2026, 9, 1, 6, 0, 0, 0, time.UTC)
				art := map[string]string{RefTicket: "T", RefFault: "S"}[from]
				// 1 bis 3: von Hand geändert, 4 bis 6: nicht.
				for nr := int64(1); nr <= 6; nr++ {
					f.put(nr, art, nil, int64(3), b.Add(time.Duration(nr)*time.Hour))
					f.ff.set(nr, "Ende", b.Add(time.Duration(nr)*time.Hour+30*time.Minute))
					f.ff.set(nr, "Kat", "K-fremd "+f.tag)
				}
				f.mustRun()
				var ids []string
				for nr := 1; nr <= 6; nr++ {
					id := *f.link(k(nr)).RefID
					ids = append(ids, id)
					if nr > 3 {
						continue
					}
					_, err := pool.Exec(ctx, `UPDATE `+from+`s SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, pl["hand"])
					must(t, err)
					_, err = pool.Exec(ctx, `INSERT INTO record_categories (module, record_id, category_id) VALUES ($1, $2::uuid, $3::uuid)`, from, id, cats["hand"])
					must(t, err)
					f.note(from, id, "update", "infrastructure_id", "hand", "Infrastruktur geändert", who)
					f.note(from, id, "category", "category", "#K-hand", "Kategorie hinzugefügt", who)
				}
				if archived {
					f.nightArchive(from, ids...)
				}
				must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAsset, "2", pl["zwei"]))
				f.setDefaults(map[string]string{"infrastructure_id": "2"})
				f.setMaps(append(maps, FieldMap{ForeignColumn: "Kat", PDHField: "category_id", Direction: DirIn, Position: 10}))
				for nr, a := range []string{"R", "O", "D", "R", "O", "D"} {
					f.quiet(nr+1, "Art", a)
				}
				r := f.retroBoth()
				if r.Failed != 0 || r.Retro.Converted() != 6 || r.Retro.BlockedTotal() != 0 {
					t.Fatalf("Ergebnis: %s %+v", sumKey(r), r.Errors)
				}
				for nr := 1; nr <= 6; nr++ {
					l := f.link(k(nr))
					table, hist := "setup_times", "setup"
					if l.RefType == RefDowntime {
						table, hist = "downtimes", "downtime"
					}
					wantPlant, wantCat := pl["hand"], cats["hand"]
					if nr > 3 {
						wantPlant, wantCat = pl["zwei"], cats["fremd"]
					}
					var infra, cat string
					var arch bool
					must(t, pool.QueryRow(ctx, `SELECT x.infrastructure_id::text, x.archived_at IS NOT NULL,
						COALESCE((SELECT string_agg(c.category_id::text, ',') FROM record_categories c WHERE c.module = $2 AND c.record_id = x.id), '')
						FROM `+table+` x WHERE x.id = $1::uuid`, *l.RefID, hist).Scan(&infra, &arch, &cat))
					if infra != wantPlant || cat != wantCat || arch != archived {
						t.Errorf("Zeile %d (%s): Anlage von Hand %v, Kategorie von Hand %v, Archiv %v", nr, l.RefType, infra == pl["hand"], cat == cats["hand"], arch)
					}
				}
				if r := f.retroBoth(); r.Retro.Converted() != 0 || r.Retro.FromArchive != 0 || r.Failed != 0 {
					t.Errorf("erneutes Anwenden: %s", sumKey(r))
				}
			})
		}
	}
}

// 3 (W4): Erst jetzt zugeordnete Felder überschreiben nicht, was eine Person laut Verlauf
// gesetzt hat – Lösung und Ende (mit dem Abschluss), Termin. Ohne Person gilt das Fremdsystem.
func TestNewlyMappedFieldsKeepManualValues(t *testing.T) {
	for _, retro := range []bool{false, true} {
		t.Run(map[bool]string{false: "normaler Lauf", true: "rückwirkend"}[retro], func(t *testing.T) {
			info := closedInfo()
			info.Columns = append(info.Columns, Column{Name: "Loesung", Type: "nvarchar", Nullable: true})
			f := newInFix(t, fixOpt{info: info, maps: stdMaps(RefTicket)[:3]}) // Status nicht zugeordnet
			ctx := context.Background()
			who := f.person()
			foreignEnd := time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)
			handEnd, handDue := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC), time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
			for nr := int64(1); nr <= 2; nr++ {
				f.endRow(nr, fmt.Sprintf("N%d", nr), "offen", foreignEnd)
				f.ff.set(nr, "Loesung", "aus dem Fremdsystem")
				f.ff.set(nr, "Faellig", foreignEnd)
			}
			f.mustRun()
			id1, _, _, _, _ := f.rec(k(1))
			id2, _, _, _, _ := f.rec(k(2))
			f.pdhUpdate(id1, "status = 'resolved', resolved_at = $2, resolution = 'Lager getauscht', root_cause = 'Verschleiß', due_date = $3", handEnd, handDue)
			f.note("ticket", id1, "resolved", "status", "resolved", "Ticket gelöst", who)
			f.note("ticket", id1, "update", "due_date", "24.12.2026", "Fälligkeit im Kalender verschoben", who)
			f.setMaps(append(stdMaps(RefTicket)[:3],
				FieldMap{ForeignColumn: "Ende", PDHField: "closed_at", Direction: DirIn, Position: 4},
				FieldMap{ForeignColumn: "Loesung", PDHField: "resolution", Direction: DirIn, Position: 5},
				FieldMap{ForeignColumn: "Faellig", PDHField: "due_date", Direction: DirIn, Position: 6}))
			if retro {
				f.retroBoth()
			} else {
				f.ff.set(1, "Titel", f.title("neu"))
				f.ff.set(2, "Titel", f.title("neu"))
				f.mustRun()
			}
			check := func(id, wantRes string, wantEnd, wantDue time.Time) {
				t.Helper()
				var res string
				var end, due *time.Time
				must(t, f.sf.pool.QueryRow(ctx, `SELECT COALESCE(resolution, ''), resolved_at, due_date FROM tickets WHERE id = $1::uuid`, id).Scan(&res, &end, &due))
				if res != wantRes || !sameInstant(end, wantEnd) || !sameInstant(due, wantDue) {
					t.Errorf("Lösung %q, Ende %v, Termin %v – erwartet %q, %v, %v", res, end, due, wantRes, wantEnd, wantDue)
				}
			}
			check(id1, "Lager getauscht", handEnd, handDue)
			check(id2, "aus dem Fremdsystem", foreignEnd, foreignEnd)
		})
	}
}

// 4 (Codex): Historie richtet sich nach dem Ende aus dem Fremdsystem, nicht nach einem im PDH
// von Hand korrigierten; ein unlesbarer Wert gilt als nicht da.
func TestHistoryUsesForeignEnd(t *testing.T) {
	f := newClosedFix(t)
	ctx := context.Background()
	cutoff := time.Now().Add(-20 * 24 * time.Hour).Truncate(time.Second).UTC()
	f.cutoffAt(cutoff)
	before, after := cutoff.Add(-20*24*time.Hour), cutoff.Add(5*24*time.Hour)
	f.endRow(1, "vorher beendet, danach korrigiert", "erledigt", before)
	f.endRow(2, "danach beendet, davor korrigiert", "erledigt", after)
	f.mustRun()
	id1, _, _, _, _ := f.rec(k(1))
	id2, _, _, _, _ := f.rec(k(2))
	f.pdhUpdate(id1, "resolved_at = $2", after)
	f.pdhUpdate(id2, "resolved_at = $2", before)
	if !f.dueArchive("ticket", id1, 10, time.Now()) {
		t.Error("im Fremdsystem vor dem Stichtag beendet: keine Historie")
	}
	if f.dueArchive("ticket", id2, 10, time.Now()) {
		t.Error("im Fremdsystem nach dem Stichtag beendet: als Historie archiviert")
	}
	for _, bad := range []string{"kaputt", "2026-13-45T99:00:00Z", "0000-00-00T00:00:00Z"} {
		_, err := f.sf.pool.Exec(ctx, `UPDATE sync_links SET seen_values = seen_values || jsonb_build_object('closed_at', $2::text) WHERE profile_id = $1::uuid`, f.p.ID, bad)
		must(t, err)
		if f.dueArchive("ticket", id1, 10, time.Now()) || !f.dueArchive("ticket", id2, 10, time.Now()) {
			t.Errorf("unlesbares Ende %q: es gilt das Ende im PDH", bad)
		}
	}
}

// 6 (Codex): Beendet eine frühere Zeile die laufende Zeit einer Anlage, kann eine spätere
// dort wieder laufen – auch in der Vorschau. In umgekehrter Reihenfolge nicht.
func TestRetroPreviewFreedPlant(t *testing.T) {
	for _, art := range []string{"R", "O", "D"} {
		for _, endFirst := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/erst beenden %v", art, endFirst), func(t *testing.T) {
				f := newKindFix(t, "")
				f.ff.info.Columns = append(f.ff.info.Columns, Column{Name: "Ende", Type: "datetimeoffset", Nullable: true})
				f.setMaps(append(kindMaps(), FieldMap{ForeignColumn: "Ende", PDHField: "closed_at", Direction: DirIn, Position: 8}))
				b := time.Date(2026, 9, 1, 6, 0, 0, 0, time.UTC)
				running, ended := 1, 2
				if !endFirst {
					running, ended = 2, 1
				}
				for nr := 1; nr <= 2; nr++ {
					f.put(int64(nr), art, int64(7), int64(3), b.Add(time.Duration(nr)*time.Hour))
				}
				f.quiet(ended, "Ende", b.Add(time.Duration(ended)*time.Hour+30*time.Minute))
				f.mustRun()
				f.quiet(running, "Ende", b.Add(time.Duration(running)*time.Hour+10*time.Minute))
				f.quiet(ended, "Ende", nil)
				r := f.retroBoth()
				wantFailed, wantReopened := 0, 1
				if !endFirst { // die zweite liefe, solange die erste noch läuft
					wantFailed, wantReopened = 1, 0
				}
				if r.Failed != wantFailed || r.Retro.Reopened != wantReopened || r.Retro.Closed != 1 {
					t.Errorf("Ergebnis: %s %+v", sumKey(r), r.Errors)
				}
			})
		}
	}
}

// Dasselbe, wenn die erste Zeile durch das Umwandeln oder eine andere Anlage Platz macht.
func TestRetroPreviewFreedByConvertOrMove(t *testing.T) {
	for _, how := range []string{"umgewandelt", "andere Anlage"} {
		t.Run(how, func(t *testing.T) {
			f := newKindFix(t, "")
			f.cleanupMoved()
			ctx := context.Background()
			pl := f.plants("neu")
			must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAsset, "8", pl["neu"]))
			f.ff.info.Columns = append(f.ff.info.Columns, Column{Name: "Ende", Type: "datetimeoffset", Nullable: true})
			f.setMaps(append(kindMaps(), FieldMap{ForeignColumn: "Ende", PDHField: "closed_at", Direction: DirIn, Position: 8}))
			b := time.Date(2026, 9, 1, 6, 0, 0, 0, time.UTC)
			f.put(1, "D", int64(7), int64(3), b)
			f.put(2, "D", int64(7), int64(3), b.Add(time.Hour))
			f.ff.set(2, "Ende", b.Add(2*time.Hour))
			f.mustRun()
			if how == "umgewandelt" {
				f.quiet(1, "Art", "T")
			} else {
				f.quiet(1, "AnlageNr", int64(8))
			}
			f.quiet(2, "Ende", nil)
			if r := f.retroBoth(); r.Failed != 0 || r.Retro.Reopened != 1 {
				t.Errorf("Ergebnis: %s %+v", sumKey(r), r.Errors)
			}
		})
	}
}

// 7 (W2): Nur „Anlagenteil“ zugeordnet – das rückwirkende Anwenden berichtigt die Anlage, und
// die Vorgabe an „Anlage“ gilt bei leerer Spalte. Von Hand gesetzte Anlagen bleiben.
func TestRetroOnlyAssetPartMapped(t *testing.T) {
	f := newInFix(t, fixOpt{info: refNameInfo(), maps: append(stdMaps(RefTicket),
		FieldMap{ForeignColumn: "Anlage", PDHField: "asset_part_id", Direction: DirIn, Position: 4})})
	ctx := context.Background()
	who := f.person()
	pl := f.plants("alt", "neu", "zwei", "hand")
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAssetPart, "5", pl["alt"]))
	f.refRow(1, nil, "5", nil)
	f.refRow(2, nil, nil, nil)
	f.refRow(3, nil, nil, nil)
	f.refRow(4, nil, "5", nil)
	f.mustRun()
	asset := func(nr int) (v string) {
		t.Helper()
		must(t, f.sf.pool.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, '') FROM tickets WHERE id = $1::uuid`, *f.link(k(nr)).RefID).Scan(&v))
		return
	}
	for _, nr := range []int{3, 4} {
		id := *f.link(k(nr)).RefID
		f.pdhUpdate(id, "infrastructure_id = $2::uuid", pl["hand"])
		f.note("ticket", id, "update", "infrastructure_id", "hand", "Infrastruktur geändert", who)
	}
	// Ohne Vorgabe ist eine leere Spalte keine Angabe.
	if r := f.retroBoth(); r.Failed != 0 || asset(1) != pl["alt"] || asset(2) != "" || asset(3) != pl["hand"] {
		t.Fatalf("ohne Vorgabe: %s (%q %q %q)", sumKey(r), asset(1), asset(2), asset(3))
	}
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAssetPart, "5", pl["neu"]))
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAsset, "2", pl["zwei"]))
	f.setDefaults(map[string]string{"infrastructure_id": "2"})
	if r := f.retroBoth(); r.Failed != 0 {
		t.Fatalf("Ergebnis: %s", sumKey(r))
	}
	for nr, want := range map[int]string{1: "neu", 2: "zwei", 3: "hand", 4: "hand"} {
		if asset(nr) != pl[want] {
			t.Errorf("Zeile %d: Anlage %q, erwartet %s", nr, asset(nr), want)
		}
	}
	if r := f.mustRun(); r.Changed != 0 {
		t.Errorf("normaler Lauf danach ändert %d", r.Changed)
	}
}

// 8: Ein Datenbankfehler beim Herausheben aus dem Archiv trifft nur die eine Zeile, der
// Auftrag läuft weiter, und das Protokoll zeigt keinen Datenbanktext.
func TestRetroLiftErrorFailsOnlyRow(t *testing.T) {
	f := newClosedFix(t)
	ctx := context.Background()
	f.endRow(1, "A", "offen", wrongEnd)
	f.endRow(2, "B", "offen", wrongEnd)
	f.mustRun()
	id1, _, _, _, _ := f.rec(k(1))
	id2, _, _, _, _ := f.rec(k(2))
	f.nightArchive("ticket", id1, id2)
	fn := "pdh_test_lift_" + f.tag
	_, err := f.sf.pool.Exec(ctx, `CREATE FUNCTION `+fn+`() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'geheimer Datenbanktext'; END $$ LANGUAGE plpgsql;
		CREATE TRIGGER `+fn+` BEFORE UPDATE ON tickets FOR EACH ROW WHEN (OLD.id = '`+id1+`' AND OLD.archived_at IS NOT NULL AND NEW.archived_at IS NULL) EXECUTE FUNCTION `+fn+`()`)
	must(t, err)
	t.Cleanup(func() {
		_, _ = f.sf.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+fn+` CASCADE`)
	})
	f.setMaps(stdMaps(RefTicket))
	r := f.retroBoth()
	if r.Failed != 1 || r.Retro.Reopened != 1 || r.Retro.Unarchived != 1 {
		t.Fatalf("Ergebnis: %s", sumKey(r))
	}
	for _, e := range r.Errors {
		if strings.Contains(e.Message, "geheim") || strings.Contains(e.Message, "SQLSTATE") {
			t.Errorf("Datenbanktext im Protokoll: %s", e.Message)
		}
	}
	if c := f.ticketClose(id1); !c.archived || c.status != "resolved" {
		t.Errorf("Zeile 1: %+v", c)
	}
	if c := f.ticketClose(id2); c.archived || c.status != "open" {
		t.Errorf("Zeile 2: %+v", c)
	}
	if l := f.link(k(1)); !strings.Contains(l.LastError, "Archiv") {
		t.Errorf("Fehler an der Verknüpfung: %q", l.LastError)
	}
}
