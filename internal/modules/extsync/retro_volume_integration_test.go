package extsync

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"
)

// Hauptweg auf dem Server (Entscheidung vom 04.12.2026): Alle Importe bleiben und werden
// mit „Auf alle bisherigen Importe anwenden“ richtig zugeordnet – mehrere hundert gemischte,
// automatisch archivierte Tickets: Art, Anlage, Kategorie, Zuständigkeit, Priorität und
// Enddatum. Still, Vorschau = Ausführung, nach einem Abbruch einfach noch einmal.
// Menge mit PDH_TEST_RETRO_ROWS (Vorgabe 300).
func TestRetroManyArchived(t *testing.T) {
	rows := 300
	if v, err := strconv.Atoi(os.Getenv("PDH_TEST_RETRO_ROWS")); err == nil && v >= 100 {
		rows = v
	}
	f := newKindFix(t, "")
	f.cleanupMoved()
	ctx := context.Background()
	pool := f.sf.pool
	who := f.person()
	// Zweite Anlage und eine Kategorie mit Zuständigkeit.
	var infra2, cat string
	must(t, pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "Zweite "+f.tag).Scan(&infra2))
	must(t, pool.QueryRow(ctx, `INSERT INTO categories (name, assign_user_id) VALUES ($1, $2::uuid) RETURNING id::text`, "K "+f.tag, who).Scan(&cat))
	t.Cleanup(func() {
		c := context.Background()
		cleanupProfileRecords(f.sf, f.p.ID)
		for _, q := range []string{`DELETE FROM downtimes WHERE infrastructure_id = $1::uuid`, `DELETE FROM setup_times WHERE infrastructure_id = $1::uuid`,
			`DELETE FROM infrastructure WHERE id = $1::uuid`} {
			_, _ = pool.Exec(c, q, infra2)
		}
		_, _ = pool.Exec(c, `DELETE FROM categories WHERE id = $1::uuid`, cat)
	})
	f.ff.info.Columns = append(f.ff.info.Columns, Column{Name: "Ende", Type: "datetimeoffset", Nullable: true}, Column{Name: "Kat", Type: "nvarchar", Nullable: true})
	maps := func(prio string, full bool) []FieldMap {
		m := kindMaps()
		m[2].Translate = map[string]string{"hoch": prio}
		m = append(m, FieldMap{ForeignColumn: "Prio", PDHField: "severity", Direction: DirIn, Translate: map[string]string{"hoch": prio}, Position: 8},
			FieldMap{ForeignColumn: "Ende", PDHField: "closed_at", Direction: DirIn, Position: 9})
		if full {
			m = append(m, FieldMap{ForeignColumn: "Kat", PDHField: "category_id", Direction: DirIn, Position: 10})
		}
		return m
	}
	f.p.RowRules = append(f.p.RowRules, TargetRule{Kind: RefFault, Rule: ruleIn("Art", "S")})
	f.p.MaxNew = rows + 1
	must(t, f.s.SaveProfile(ctx, f.p, systemUser))
	f.setMaps(maps("low", false))
	base := time.Date(2026, 9, 1, 6, 0, 0, 0, time.UTC)
	for nr := 1; nr <= rows; nr++ {
		start := base.Add(time.Duration(nr) * time.Minute)
		f.put(int64(nr), "T", int64(7), int64(3), start)
		f.quiet(nr, "Titel", f.title(fmt.Sprintf("M%d", nr)))
		f.quiet(nr, "Ende", start.Add(30*time.Minute))
		f.quiet(nr, "Kat", "K "+f.tag)
	}
	if r := f.mustRun(); r.New != rows {
		t.Fatalf("Import: %+v", r)
	}
	old := map[int]string{}
	var ids []string
	for nr := 1; nr <= rows; nr++ {
		old[nr] = *f.link(k(nr)).RefID
		ids = append(ids, old[nr])
	}
	// Einige haben Personen bearbeitet: Maßnahme und Kommentar, geänderter Titel.
	tx, err := pool.Begin(ctx)
	must(t, err)
	_, err = tx.Exec(ctx, `SELECT set_config('pdh.sync_origin', '1', true), set_config('pdh.sync_silent', '1', true)`)
	must(t, err)
	touched, retitled := 0, 0
	for nr := 3; nr <= rows; nr += 3 {
		touched++
		_, err = tx.Exec(ctx, `INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($1::uuid, $2::uuid, 'Kommentar ' || $3)`, old[nr], who, f.tag)
		must(t, err)
		_, err = tx.Exec(ctx, `INSERT INTO ticket_actions (ticket_id, created_by, description) VALUES ($1::uuid, $2::uuid, 'Maßnahme ' || $3)`, old[nr], who, f.tag)
		must(t, err)
	}
	for nr := 10; nr <= rows; nr += 10 { // bleiben Tickets
		retitled++
		_, err = tx.Exec(ctx, `UPDATE tickets SET title = 'Von Hand ' || $2 WHERE id = $1::uuid`, old[nr], f.tag)
		must(t, err)
	}
	must(t, tx.Commit(ctx))
	f.nightArchive("ticket", ids...)
	st := f.archState("ticket", old[1])
	// Zwei hat eine Person ins Archiv gelegt.
	_, err = pool.Exec(ctx, `UPDATE tickets SET archived_by = $2::uuid WHERE id = ANY($1::uuid[])`, []string{old[1], old[2]}, who)
	must(t, err)

	// Jetzt richtig zuordnen: Art nach Regel, andere Anlage, Kategorie, Priorität, Ende.
	kindOf := func(nr int) string { return []string{RefTicket, RefFault, RefSetup, RefClean, RefDowntime}[nr%5] }
	artOf := map[string]string{RefTicket: "T", RefFault: "S", RefSetup: "R", RefClean: "O", RefDowntime: "D"}
	want, convert := map[string]int{}, 0
	for nr := 1; nr <= rows; nr++ {
		f.quiet(nr, "Art", artOf[kindOf(nr)])
		f.quiet(nr, "Ende", base.Add(time.Duration(nr)*time.Minute+45*time.Minute))
		if nr%10 == 0 {
			f.quiet(nr, "Titel", f.title("Fremd geändert"))
		}
		if nr > 2 {
			want[kindOf(nr)]++
			if kindOf(nr) != RefTicket {
				convert++
			}
		}
	}
	must(t, f.s.SetMapEntry(ctx, f.p.ID, KindAsset, "7", infra2))
	f.setMaps(maps("high", true))
	f.clearQueue(ids)
	outbox := f.outbox()

	start := time.Now()
	dry := f.retro(true)
	dryTime := time.Since(start)
	if d := dry.Retro; d.Converted() != convert || d.FromArchive != rows-2 || d.Reopened != 0 || d.Unarchived != 0 || d.BlockedTotal() != 2 || dry.Failed != 0 {
		t.Fatalf("Vorschau: %s", sumKey(dry))
	}
	// Abbruch mittendrin: was fertig ist, bleibt fertig, der Rest ist unverändert im Archiv.
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if _, err := f.in.Retro(cctx, f.p, f.maps, f.ff, f.d, false, func(done, total int) {
		if done == rows/2 {
			cancel()
		}
	}); err == nil {
		t.Fatal("Abbruch nicht gemeldet")
	}
	if n := f.count(`SELECT (SELECT count(*) FROM tickets WHERE archived_at IS NOT NULL AND id = ANY($1::uuid[]))
			+ (SELECT count(*) FROM faults WHERE archived_at IS NOT NULL AND id = ANY($1::uuid[]))
			+ (SELECT count(*) FROM setup_times WHERE archived_at IS NOT NULL AND id = ANY($1::uuid[]))
			+ (SELECT count(*) FROM downtimes WHERE archived_at IS NOT NULL AND id = ANY($1::uuid[]))`, f.refIDs()); n != rows {
		t.Fatalf("nach dem Abbruch %d von %d im Archiv", n, rows)
	}
	half := f.count(`SELECT count(*) FROM sync_links WHERE profile_id = $1::uuid AND ref_type <> 'ticket'`, f.p.ID)
	if half == 0 || half >= convert {
		t.Fatalf("Abbruch nicht mittendrin: %d umgestellt", half)
	}
	start = time.Now()
	rest := f.retro(false)
	t.Logf("%d Vorgänge: Vorschau %v (%.1f ms je Vorgang), zweite Hälfte der Ausführung %v", rows, dryTime.Round(time.Millisecond),
		float64(dryTime.Milliseconds())/float64(rows), time.Since(start).Round(time.Millisecond))
	if rest.Failed != 0 || rest.Retro.Converted()+half != convert {
		t.Fatalf("Vorschau %s\nRest (%d vorher) %s\n%+v", sumKey(dry), half, sumKey(rest), rest.Errors)
	}

	// Je Art: richtige Art und Anlage, berichtigtes Ende, Kategorie, Herkunft und weiter im
	// Archiv wie vorher; Ticket und Störmeldung auch Priorität und Zuständigkeit.
	for kind, n := range want {
		table, hist, cond := kind+"s", kind, `x.status::text = 'resolved' AND x.assigned_to = '`+who+`' AND x.priority::text = 'high' AND x.resolved_at`
		switch kind {
		case RefFault:
			cond = `x.status::text = 'resolved' AND x.assigned_to = '` + who + `' AND x.severity::text = 'high' AND x.resolved_at`
		case RefSetup, RefClean:
			table, hist, cond = "setup_times", "setup", `x.kind = '`+kind+`' AND x.ended_at`
		case RefDowntime:
			cond = `x.ended_at`
		}
		got := f.count(`SELECT count(*) FROM sync_links l JOIN `+table+` x ON x.id = l.ref_id
			WHERE l.profile_id = $1::uuid AND l.ref_type = $2 AND x.infrastructure_id = $3::uuid AND x.archived_at = $4 AND x.archived_by = $5::uuid
			  AND x.closed_seen_at IS NOT NULL AND x.closed_seen_at < x.archived_at
			  AND `+cond+` = $6::timestamptz + make_interval(mins => (l.foreign_key::jsonb->>0)::int)
			  AND EXISTS (SELECT 1 FROM record_categories c WHERE c.module = $7 AND c.record_id = x.id AND c.category_id = $8::uuid)
			  AND EXISTS (SELECT 1 FROM record_history h WHERE h.ref_type = $7 AND h.ref_id = x.id AND h.action = 'sync_origin')`,
			f.p.ID, kind, infra2, st.archivedAt, systemUser, base.Add(45*time.Minute), hist, cat)
		if got != n {
			t.Errorf("%s: %d richtig zugeordnet, erwartet %d", kind, got, n)
		}
	}
	// Einträge der Personen: als Kommentar und Maßnahme oder (Rüstzeit, Stillstand) im Verlauf.
	for _, c := range []struct{ word, col, tables string }{{"Kommentar ", "text", "comments"}, {"Maßnahme ", "description", "actions"}} {
		n := f.count(`SELECT (SELECT count(*) FROM ticket_`+c.tables+` WHERE `+c.col+` = $1) + (SELECT count(*) FROM fault_`+c.tables+` WHERE `+c.col+` = $1)
			+ (SELECT count(*) FROM record_history WHERE new_value = $1)`, c.word+f.tag)
		if n != touched {
			t.Errorf("%s: %d von %d erhalten", c.word, n, touched)
		}
	}
	if n := f.count(`SELECT count(*) FROM tickets WHERE title = $1`, "Von Hand "+f.tag); n != retitled {
		t.Errorf("von Hand geänderte Titel: %d von %d (bei Widerspruch gilt der PDH-Wert)", n, retitled)
	}
	if n := f.count(`SELECT count(*) FROM record_moved WHERE old_id = ANY($1::uuid[])`, ids); n != convert {
		t.Errorf("%d Weiterleitungen, erwartet %d", n, convert)
	}
	if n := f.count(`SELECT count(*) FROM tickets WHERE id = ANY($1::uuid[]) AND archived_by = $2::uuid AND infrastructure_id = $3::uuid`,
		[]string{old[1], old[2]}, who, f.infra); n != 2 {
		t.Errorf("von Hand Archiviertes verändert (%d von 2 gleich)", n)
	}
	all := append(ids, f.refIDs()...)
	if f.queued(all) != 0 || f.outbox() != outbox {
		t.Errorf("Hinweise %d, Warteliste %d → %d", f.queued(all), outbox, f.outbox())
	}
	// Noch einmal: nichts mehr zu tun.
	if r := f.retroBoth(); r.Retro.Converted() != 0 || r.Retro.FromArchive != 0 || r.Retro.Closed != 0 || r.Failed != 0 {
		t.Errorf("erneutes Anwenden: %s", sumKey(r))
	}
}
