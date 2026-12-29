//go:build integration

package web

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/itdelete"
	"pdh/internal/core/timecheck"
	"pdh/internal/core/users"
	"pdh/internal/modules/attachments"
	"pdh/pkg/database"
	"pdh/pkg/testdb"
)

// itdFx: ein IT-Asset an Anlage A mit Vorgängen in jeder Lage (Entwurf it-assets-loeschen, Abschnitt 2 und 3).
type itdFx struct {
	*kvpEnv
	name, asset     string
	worker, boss    *users.User
	part, doc       string
	ccA, ccB, ccRec string
	n               int
}

func newITDFx(t *testing.T) *itdFx {
	f := &itdFx{kvpEnv: newKVPEnv(t)}
	f.name = "ITD" + f.sfx
	f.boss = f.person("vf_itdb", f.role("vf_itdbr", map[string]string{"it.view": f.deptA, "it.edit": f.deptA, "it.admin": f.deptA}))
	f.worker = f.person("vf_itdw", f.role("vf_itdwr", nil))
	cc := func(s string) string {
		return f.id(`INSERT INTO cost_centers (number, name, created_by) VALUES ($1, $1, $2::uuid) RETURNING id::text`, s+f.sfx, f.creator)
	}
	f.ccA, f.ccB, f.ccRec = cc("KA"), cc("KB"), cc("KR")
	f.exec(`UPDATE infrastructure SET cost_center_id = $2::uuid WHERE id = $1::uuid`, f.infraA, f.ccA)
	f.exec(`UPDATE infrastructure SET cost_center_id = $2::uuid WHERE id = $1::uuid`, f.infraB, f.ccB)
	f.part = f.id(`INSERT INTO spare_parts (part_number, name, unit, stock_qty, min_qty, created_by) VALUES ($1, $1, 'Stück', 5, 0, $2::uuid) RETURNING id::text`, f.name, f.creator)
	f.asset = f.device("", f.infraA)
	t.Cleanup(f.clean)
	return f
}

// clean räumt auf, auch was sonst unveränderlich ist (nur eigene Zeilen).
func (f *itdFx) clean() {
	ctx := context.Background()
	like := f.name + "%"
	recs := `(SELECT id FROM tickets WHERE title LIKE $1 UNION ALL SELECT id FROM faults WHERE title LIKE $1 UNION ALL SELECT id FROM tasks WHERE title LIKE $1 UNION ALL SELECT id FROM maintenance_tasks WHERE title LIKE $1)`
	_ = testdb.PurgeStock(ctx, f.pool, testdb.Scope{Parts: []string{f.part}})
	for _, q := range []string{
		`DELETE FROM form_instances WHERE ref_label LIKE $1`, `DELETE FROM documents WHERE name LIKE $1`,
		`DELETE FROM protocol_entries WHERE protocol_id IN (SELECT id FROM protocols WHERE number LIKE $1)`, `DELETE FROM protocols WHERE number LIKE $1`,
		`DELETE FROM attachments WHERE ref_id IN ` + recs, `DELETE FROM record_history WHERE ref_id IN ` + recs,
		`DELETE FROM time_entries WHERE description LIKE $1`, `DELETE FROM work_sessions WHERE title LIKE $1`,
		`DELETE FROM tickets WHERE title LIKE $1`, `DELETE FROM faults WHERE title LIKE $1`, `DELETE FROM tasks WHERE title LIKE $1`,
		`DELETE FROM maintenance_tasks WHERE title LIKE $1`, `DELETE FROM maintenance_plans WHERE name LIKE $1`, `DELETE FROM it_assets WHERE name LIKE $1`,
		`DELETE FROM spare_parts WHERE part_number LIKE $1`,
	} {
		if err := testdb.ExecFrozen(ctx, f.pool, q, like); err != nil {
			f.t.Logf("aufräumen: %v", err)
		}
	}
	_, _ = f.pool.Exec(ctx, `UPDATE infrastructure SET cost_center_id = NULL WHERE id IN ($1::uuid, $2::uuid)`, f.infraA, f.infraB)
	_, _ = f.pool.Exec(ctx, `DELETE FROM cost_centers WHERE id = ANY($1::uuid[])`, []string{f.ccA, f.ccB, f.ccRec})
}

func (f *itdFx) device(label, infra string) string {
	return f.id(`INSERT INTO it_assets (name, type, status, infrastructure_id, created_by) VALUES ($1, 'server', 'active', NULLIF($2::text, '')::uuid, $3::uuid) RETURNING id::text`, f.name+label, infra, f.creator)
}

func (f *itdFx) as() itdelete.Asset {
	return itdelete.Asset{ID: f.asset, Name: f.name, InfraID: f.infraA}
}

var itdTable = map[string]string{"ticket": "tickets", "fault": "faults", "task": "tasks", "maintenance_task": "maintenance_tasks"}

func itdRef(kind string) string {
	if kind == "maintenance_task" {
		return "maintenance"
	}
	return kind
}

// rec: Vorgang am Gerät mit 60+n Minuten gebuchter Zeit.
func (f *itdFx) rec(kind, label, infra string) string {
	f.t.Helper()
	f.n++
	col, val := "", ""
	if kind == "maintenance_task" {
		col, val = ", due_date", ", CURRENT_DATE"
	}
	id := f.id(`INSERT INTO `+itdTable[kind]+` (title, infrastructure_id, created_by, it_asset_id`+col+`) VALUES ($1, NULLIF($2::text, '')::uuid, $3::uuid, $4::uuid`+val+`) RETURNING id::text`,
		f.name+" "+label, infra, f.creator, f.asset)
	f.book(itdRef(kind), id, 60+f.n, "")
	return id
}

func (f *itdFx) book(ref, id string, min int, infra string) string {
	f.t.Helper()
	f.n++
	from := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC).AddDate(0, 0, -f.n)
	return f.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, infrastructure_id)
		VALUES ($1::uuid, $2::time_ref_type, $3::uuid, $4, $5, $6, $7, NULLIF($8::text, '')::uuid) RETURNING id::text`,
		f.worker.ID, ref, id, f.name, from, from.Add(time.Duration(min)*time.Minute), min, infra)
}

// frozen: Zeilen, die sonst nur über ihre Module entstehen.
func (f *itdFx) frozen(q string, args ...any) {
	f.t.Helper()
	f.must(testdb.ExecFrozen(context.Background(), f.pool, q, args...))
}

func (f *itdFx) movement(col, id string) {
	f.frozen(`INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, created_by, `+col+`) VALUES ($1::uuid, 'out', 1, 5, 4, $2::uuid, $3::uuid)`, f.part, f.creator, id)
}

func (f *itdFx) form(kind, id string) string {
	if f.doc == "" {
		f.doc = f.id(`INSERT INTO documents (kind, name, doc_number, scope) VALUES ('form_fill', $1, $1, 'company') RETURNING id::text`, f.name)
	}
	return f.id(`INSERT INTO form_instances (document_id, revision, doc_fingerprint, definition, created_by, ref_kind, ref_art, ref_id, ref_label)
		VALUES ($1::uuid, 1, repeat('a', 64), '{}', $2::uuid, 'record', $3, $4::uuid, $5) RETURNING id::text`, f.doc, f.creator, kind, id, f.name)
}

func (f *itdFx) protocolEntry(ref, id string) {
	p := f.id(`INSERT INTO protocols (kind, number, template, data) VALUES ('time', $1, '{}', '{}') RETURNING id::text`, fmt.Sprintf("%s-%d", f.name, f.n))
	f.exec(`INSERT INTO protocol_entries (protocol_id, entry_id, user_id, ref_type, ref_id) SELECT $1::uuid, id, user_id, $2, ref_id FROM time_entries WHERE ref_id = $3::uuid LIMIT 1`, p, ref, id)
}

// sums: Minuten je Person, Monat, Anlage, Kostenstelle, Tätigkeit und Projekt – mit den Bausteinen der Auswertung.
func (f *itdFx) sums() map[string]int {
	f.t.Helper()
	rows, err := f.pool.Query(context.Background(), `SELECT te.user_id::text || '|' || to_char(te.started_at, 'YYYY-MM') || '|' ||
		COALESCE(te.infrastructure_id::text, (`+timeRecInfraSQL("te")+`)::text, '-') || '|' || COALESCE((`+timeCostCenterSQL+`)::text, '-') || '|' ||
		COALESCE(te.activity_id::text, '-') || '|' || COALESCE((SELECT t.project_id::text FROM tasks t WHERE te.ref_type::text = 'task' AND t.id = te.ref_id), '-'),
		sum(te.duration_min)::int FROM time_entries te WHERE te.description = $1 GROUP BY 1`, f.name)
	f.must(err)
	out := map[string]int{}
	var k string
	var n int
	_, err = pgx.ForEachRow(rows, []any{&k, &n}, func() error { out[k] = n; return nil })
	f.must(err)
	return out
}

// stats: dieselben Buchungen in den Grafana-Sichten.
func (f *itdFx) stats() string {
	return f.id(`SELECT COALESCE(string_agg(x, E'\n' ORDER BY x), '') FROM (SELECT d::text AS x FROM stat.time_daily d UNION ALL SELECT w::text FROM stat.time_weekly w) y`)
}

func (f *itdFx) records() map[string]itdelete.Record {
	f.t.Helper()
	list, err := itdelete.Records(context.Background(), f.pool, f.as())
	f.must(err)
	out := map[string]itdelete.Record{}
	for _, r := range list {
		out[r.ID] = r
	}
	return out
}

// resolve löst einen Vorgang auf; plan = die ganze Übersicht (ohne Angabe: der jetzige Stand).
func (f *itdFx) resolve(r itdelete.Record, plan ...itdelete.Record) error {
	f.t.Helper()
	if plan == nil {
		plan = slices.Collect(maps.Values(f.records()))
	}
	_, _, err := itdelete.Resolve(context.Background(), f.pool, f.as(), r, plan, f.boss.ID, nil)
	return err
}

func TestITDeleteResolve(t *testing.T) {
	f := newITDFx(t)
	type want struct{ outcome, why, kind string }
	expect := map[string]want{}
	add := func(kind, label, infra, outcome, why string) string {
		id := f.rec(kind, label, infra)
		expect[id] = want{outcome, why, kind}
		return id
	}
	stockCol := map[string]string{"ticket": "ticket_id", "fault": "fault_id", "task": "task_id", "maintenance_task": "maintenance_task_id"}
	for _, kind := range []string{"ticket", "fault", "task", "maintenance_task"} {
		add(kind, "schlicht", f.infraA, itdelete.Delete, "")
		if kind != "maintenance_task" { // Wartungsaufträge haben immer eine Anlage
			add(kind, "ohne Anlage", "", itdelete.Delete, "")
		}
		add(kind, "andere Anlage", f.infraB, itdelete.Keep, itdelete.WhyPlant)
		f.movement(stockCol[kind], add(kind, "Lager", f.infraA, itdelete.Archive, itdelete.WhyStock))
		form := f.form(kind, add(kind, "Formular", f.infraA, itdelete.Archive, itdelete.WhyForm))
		f.frozen(`UPDATE form_instances SET state = 'submitted', answers_fp = repeat('b', 64), submitted_at = now(), submitted_by = created_by WHERE id = $1::uuid`, form)
		f.form(kind, add(kind, "Entwurf", f.infraA, itdelete.Delete, ""))
		f.protocolEntry(itdRef(kind), add(kind, "Protokoll", f.infraA, itdelete.Archive, itdelete.WhyProtocol))
	}
	// Kostenstelle am Vorgang, Buchung mit eigener Anlage
	cc := add("ticket", "eigene Kostenstelle", f.infraA, itdelete.Delete, "")
	f.exec(`UPDATE tickets SET cost_center_id = $2::uuid WHERE id = $1::uuid`, cc, f.ccRec)
	f.book("ticket", cc, 33, f.infraB)
	// woanders zu Hause
	f.exec(`UPDATE tickets SET plant_stopped = true WHERE id = $1::uuid`, add("ticket", "Stillstand", f.infraA, itdelete.Keep, itdelete.WhyDowntime))
	f.exec(`UPDATE faults SET plant_stopped = true WHERE id = $1::uuid`, add("fault", "Stillstand", f.infraA, itdelete.Keep, itdelete.WhyDowntime))
	project := f.project(f.infraA, "")
	f.exec(`UPDATE tasks SET project_id = $2::uuid WHERE id = $1::uuid`, add("task", "Projekt", f.infraA, itdelete.Keep, itdelete.WhyProject), project)
	plan := f.id(`INSERT INTO maintenance_plans (name, infrastructure_id, created_by) VALUES ($1, $2::uuid, $3::uuid) RETURNING id::text`, f.name, f.infraA, f.creator)
	f.exec(`UPDATE maintenance_tasks SET plan_id = $2::uuid WHERE id = $1::uuid`, add("maintenance_task", "Plan", f.infraA, itdelete.Keep, itdelete.WhyPlan), plan)
	// Verknüpfter Partner ohne das Gerät: beide bleiben, die Verknüpfung auch
	linked := add("ticket", "Partner", f.infraA, itdelete.Keep, itdelete.WhyLinked)
	partner := f.id(`INSERT INTO faults (title, infrastructure_id, created_by, linked_ticket_id) VALUES ($1, $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, f.name+" fremd", f.infraB, f.creator, linked)
	// Kommentare und Dateien des gelöschten Vorgangs gehen
	files := add("ticket", "Datei", f.infraA, itdelete.Delete, "")
	f.exec(`INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($1::uuid, $2::uuid, 'x')`, files, f.creator)
	f.exec(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, created_by) VALUES ('ticket', $1::uuid, 'a.txt', 'tickets/a.txt', 'text/plain', $2::uuid)`, files, f.creator)
	// Arbeit läuft
	run := add("ticket", "läuft", f.infraA, itdelete.Blocked, itdelete.WhyRunning)
	session := f.id(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at) VALUES ($1::uuid, 'ticket', $2::uuid, $3, now()) RETURNING id::text`, f.worker.ID, run, f.name)

	got := f.records()
	if len(got) != len(expect) {
		t.Fatalf("%d Vorgänge, erwartet %d", len(got), len(expect))
	}
	for id, w := range expect {
		if g := got[id]; g.Outcome != w.outcome || g.Why != w.why || g.Kind != w.kind || g.Times < 1 || g.Minutes < 60 || g.Number == "" {
			t.Errorf("%s: %+v, erwartet %+v", g.Title, g, w)
		}
	}
	if got[files].Files != 1 {
		t.Errorf("Dateien: %d", got[files].Files)
	}

	sums, stats, moves := f.sums(), f.stats(), itCount(t, f.pool, `SELECT count(*) FROM stock_movements WHERE part_id = $1::uuid`, f.part)
	var stay *itdelete.Stay
	if err := f.resolve(got[run]); !errors.As(err, &stay) {
		t.Errorf("laufende Arbeit: %v", err)
	}
	// Ergebnis inzwischen anders als in der Übersicht: nichts tun
	stale := got[cc]
	stale.Outcome = itdelete.Archive
	if err := f.resolve(stale); !errors.As(err, &stay) || stay.Later {
		t.Errorf("veraltete Übersicht: %v", err)
	}
	f.exec(`DELETE FROM work_sessions WHERE id = $1::uuid`, session)
	for id := range expect {
		if id == run {
			continue
		}
		if err := f.resolve(got[id]); err != nil {
			t.Errorf("%s (%s): %v", got[id].Title, expect[id].kind, err)
		}
	}
	for id, w := range expect {
		if id == run {
			continue
		}
		table, name := itdTable[w.kind], got[id].Title+" ("+w.kind+")"
		n := itCount(t, f.pool, `SELECT count(*) FROM `+table+` WHERE id = $1::uuid`, id)
		times := itCount(t, f.pool, `SELECT count(*) FROM time_entries WHERE ref_id = $1::uuid`, id)
		marked := itCount(t, f.pool, `SELECT count(*) FROM time_entries WHERE ref_id = $1::uuid AND gone_label = $2`, id, f.name)
		if times != got[id].Times {
			t.Errorf("%s: %d Zeiten statt %d", name, times, got[id].Times)
		}
		switch w.outcome {
		case itdelete.Delete:
			if n != 0 || marked != times {
				t.Errorf("%s: steht noch (%d), %d von %d Zeiten vermerkt", name, n, marked, times)
			}
			if err := timecheck.TargetGone(t.Context(), f.pool, itdRef(w.kind), id); err == nil {
				t.Errorf("%s: Buchen auf den gelöschten Vorgang möglich", name)
			}
			var gone *database.Refusal
			if err := attachments.NewRepository(f.pool).Save(t.Context(), &attachments.Attachment{RefType: w.kind, RefID: id, Filename: "x", Filepath: "x/x", Mimetype: "text/plain", CreatedBy: f.creator}); !errors.As(err, &gone) {
				t.Errorf("%s: Datei am gelöschten Vorgang: %v", name, err)
			}
		case itdelete.Archive:
			if itCount(t, f.pool, `SELECT count(*) FROM `+table+` WHERE id = $1::uuid AND archived_at IS NOT NULL AND it_asset_id IS NULL AND status::text IN ('closed', 'skipped')`, id) != 1 || marked != 0 {
				t.Errorf("%s: nicht archiviert oder Zeit vermerkt", name)
			}
		case itdelete.Keep:
			if itCount(t, f.pool, `SELECT count(*) FROM `+table+` WHERE id = $1::uuid AND archived_at IS NULL AND it_asset_id IS NULL AND status::text NOT IN ('closed', 'skipped', 'done', 'resolved')`, id) != 1 || marked != 0 {
				t.Errorf("%s: nicht unverändert behalten", name)
			}
		}
		if w.outcome != itdelete.Delete && itCount(t, f.pool, `SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND message LIKE '%' || $2 || '%gelöscht%'`, id, f.name) != 1 {
			t.Errorf("%s: kein Eintrag im Verlauf", name)
		}
	}
	if after := f.sums(); !maps.Equal(sums, after) {
		t.Errorf("Summen verändert:\nvorher  %v\nnachher %v", sums, after)
	}
	if after := f.stats(); after != stats {
		t.Error("Grafana-Sicht verändert")
	}
	if n := itCount(t, f.pool, `SELECT count(*) FROM stock_movements WHERE part_id = $1::uuid`, f.part); n != moves {
		t.Errorf("Lagerbewegungen %d statt %d", n, moves)
	}
	if itCount(t, f.pool, `SELECT count(*) FROM faults WHERE id = $1::uuid AND linked_ticket_id = $2::uuid`, partner, linked) != 1 {
		t.Error("Verknüpfung zum Partner verloren")
	}
	if n := itCount(t, f.pool, `SELECT (SELECT count(*) FROM ticket_comments WHERE ticket_id = $1::uuid) + (SELECT count(*) FROM attachments WHERE ref_id = $1::uuid)`, files); n != 0 {
		t.Errorf("%d Reste am gelöschten Ticket", n)
	}
	if n := itCount(t, f.pool, `SELECT count(*) FROM form_instances WHERE ref_label = $1`, f.name); n != 4 {
		t.Errorf("Formulare: %d statt der 4 abgegebenen", n)
	}
}

// Gleichzeitig buchen: entweder die Buchung oder das Löschen, nie eine Zeit ohne Vermerk.
func TestITDeleteResolveRace(t *testing.T) {
	f := newITDFx(t)
	ids := []string{f.rec("ticket", "r1", f.infraA), f.rec("task", "r2", f.infraA)}
	recs := f.records()
	start := func(ctx context.Context, tx pgx.Tx, ref, id string) error {
		if err := timecheck.Lock(ctx, tx, f.worker.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at) VALUES ($1::uuid, $2, $3::uuid, $4, now())`, f.worker.ID, ref, id, f.name); err != nil {
			return err
		}
		return timecheck.TargetGone(ctx, tx, ref, id)
	}
	// Buchung mitten im Löschen: Die Sperren halten sie auf, danach lehnt TargetGone ab
	for _, id := range ids {
		booked := make(chan error, 1)
		restore := itdelete.SetBeforeWrite(func(itdelete.Record) {
			go func() {
				ctx := context.Background()
				booked <- pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error { return start(ctx, tx, itdRef(recs[id].Kind), id) })
			}()
			time.Sleep(200 * time.Millisecond)
		})
		err := f.resolve(recs[id])
		restore()
		if err != nil {
			t.Fatal(err)
		}
		if err := <-booked; err == nil {
			t.Error("Buchung auf gelöschten Vorgang angenommen")
		}
	}
	// Buchung zuerst: Eine offene Transaktion hält die Person – das Löschen gibt nach kurzer Zeit auf
	id := f.rec("fault", "r3", f.infraA)
	rec := f.records()[id]
	tx, err := f.pool.Begin(t.Context())
	f.must(err)
	f.must(start(t.Context(), tx, "fault", id))
	var stay *itdelete.Stay
	if err := f.resolve(rec); !errors.As(err, &stay) || !stay.Later {
		t.Errorf("Löschen neben offener Buchung: %v", err)
	}
	f.must(tx.Commit(t.Context()))
	if err := f.resolve(rec); !errors.As(err, &stay) {
		t.Errorf("Löschen mit laufender Arbeit: %v", err)
	}
	if n := itCount(t, f.pool, `SELECT count(*) FROM faults WHERE id = $1::uuid AND it_asset_id IS NOT NULL`, id); n != 1 {
		t.Error("Störung verändert")
	}
	if n := itCount(t, f.pool, `SELECT count(*) FROM time_entries te WHERE description = $1 AND gone_label IS NULL AND NOT EXISTS (SELECT 1 FROM faults x WHERE x.id = te.ref_id)`, f.name); n != 0 {
		t.Errorf("%d Zeiten zeigen ins Leere", n)
	}
}

// Jede Vorgangsart, die auf ein IT-Asset zeigt, kennt der Löschkern.
func TestITDeleteKindsComplete(t *testing.T) {
	have := itdelete.Tables()
	for _, ref := range itDeleteRefs {
		if strings.HasPrefix(ref.cond, "it_asset_id") && !slices.Contains(have, ref.table) && ref.table != "time_entries" && ref.table != "work_sessions" {
			t.Errorf("%s fehlt im Löschkern", ref.table)
		}
	}
}
