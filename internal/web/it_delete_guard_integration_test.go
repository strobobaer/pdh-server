//go:build integration

package web

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/itdelete"
	"pdh/internal/core/users"
	"pdh/internal/modules/it/netsync"
	"pdh/internal/modules/timetracking"
)

// Prüfung nach der ersten Fassung (Entwurf it-assets-loeschen, Abschnitt 11): Gelöscht wird nur, was die bestätigte Übersicht gezeigt hat.

// beside ändert etwas neben der laufenden Transaktion: Hält sie die Zeile, wartet es daneben und kommt gleich nach ihr dran.
func (f *itdFx) beside(q string, args ...any) {
	done := make(chan error, 1)
	go func() { _, err := f.pool.Exec(context.Background(), q, args...); done <- err }()
	f.t.Cleanup(func() {
		if err := <-done; err != nil {
			f.t.Errorf("Änderung daneben: %v", err)
		}
	})
	time.Sleep(300 * time.Millisecond)
}

func (f *itdFx) attach(ref, id, name string) {
	f.t.Helper()
	f.exec(itdAttach, ref, id, name, f.creator)
}

const itdAttach = `INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, created_by) VALUES ($1, $2::uuid, $3::text, 'x/' || $3::text, 'text/plain', $4::uuid)`

func (f *itdFx) exists(kind, id string) bool {
	f.t.Helper()
	return itCount(f.t, f.pool, `SELECT count(*) FROM `+itdTable[kind]+` WHERE id = $1::uuid`, id) == 1
}

// Zwischen Übersicht und Löschen geändert: Der Vorgang bleibt stehen.
func TestITDeleteChangedRecordStays(t *testing.T) {
	f := newITDFx(t)
	other := f.id(`INSERT INTO it_assets (name, type, status, infrastructure_id, created_by) VALUES ($1, 'server', 'active', $2::uuid, $3::uuid) RETURNING id::text`, f.name+" anderes", f.infraA, f.creator)
	for name, change := range map[string]func(id string){
		"neue Datei": func(id string) { f.attach("ticket", id, "bericht.pdf") },
		"neue Zeit":  func(id string) { f.book("ticket", id, 15, "") },
		"Kommentar": func(id string) {
			f.exec(`INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($1::uuid, $2::uuid, 'wichtig')`, id, f.creator)
		},
		"anderer Text":   func(id string) { f.exec(`UPDATE tickets SET description = 'neu' WHERE id = $1::uuid`, id) },
		"anderer Status": func(id string) { f.exec(`UPDATE tickets SET status = 'closed' WHERE id = $1::uuid`, id) },
		"Verknüpfung davon": func(id string) {
			task := f.id(`INSERT INTO tasks (title, infrastructure_id, created_by, it_asset_id) VALUES ($1, $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, f.name+" fremd", f.infraA, f.creator, other)
			f.exec(`UPDATE tickets SET linked_task_id = $2::uuid WHERE id = $1::uuid`, id, task)
		},
		"Verknüpfung dorthin": func(id string) {
			f.exec(`INSERT INTO faults (title, infrastructure_id, created_by, it_asset_id, linked_ticket_id) VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5::uuid)`, f.name+" fremd", f.infraA, f.creator, other, id)
		},
		"neuer Vorgang am Gerät": func(string) { f.rec("task", "dazu", f.infraA) },
		"Gerät umgezogen": func(string) {
			f.exec(`UPDATE it_assets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, f.asset, f.infraB)
		},
	} {
		id := f.rec("ticket", name, f.infraA)
		all := f.records()
		change(id)
		var plan []itdelete.Record
		for _, r := range all {
			plan = append(plan, r)
		}
		var stay *itdelete.Stay
		if err := f.resolve(all[id], plan...); !errors.As(err, &stay) || !f.exists("ticket", id) {
			t.Errorf("%s: %v, steht noch %v", name, err, f.exists("ticket", id))
		}
		f.exec(`UPDATE it_assets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, f.asset, f.infraA)
	}
}

// Ein Formular, das nach der Nachweisprüfung abgegeben oder begonnen wird, wartet – es verschwindet nie samt Vorgang.
func TestITDeleteProofDuringDelete(t *testing.T) {
	f := newITDFx(t)
	ctx := context.Background()
	for name, write := range map[string]func(tx pgx.Tx, id, form string) error{
		"Entwurf abgegeben": func(tx pgx.Tx, _, form string) error {
			_, err := tx.Exec(ctx, `UPDATE form_instances SET state = 'submitted', answers_fp = repeat('b', 64), submitted_at = now(), submitted_by = created_by WHERE id = $1::uuid`, form)
			return err
		},
		"Protokoll erstellt": func(tx pgx.Tx, id, _ string) error {
			_, err := tx.Exec(ctx, `WITH p AS (INSERT INTO protocols (kind, number, template, data) VALUES ('time', $1, '{}', '{}') RETURNING id)
				INSERT INTO protocol_entries (protocol_id, entry_id, user_id, ref_type, ref_id) SELECT p.id, te.id, te.user_id, 'ticket', te.ref_id FROM p, time_entries te WHERE te.ref_id = $2::uuid`, f.name+"-spät", id)
			return err
		},
	} {
		id := f.rec("ticket", name, f.infraA)
		form := f.form("ticket", id)
		var late error
		restore := itdelete.SetBeforeWrite(func(itdelete.Record) {
			late = pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '300ms'`); err != nil {
					return err
				}
				return write(tx, id, form)
			})
		})
		err := f.resolve(f.records()[id])
		restore()
		if err != nil {
			t.Fatal(err)
		}
		var pg *pgconn.PgError
		if late == nil && !f.exists("ticket", id) {
			t.Errorf("%s: Nachweis zeigt auf einen gelöschten Vorgang", name)
		} else if late != nil && (!errors.As(late, &pg) || pg.Code != "55P03") {
			t.Errorf("%s: %v", name, late)
		}
	}
}

// Was sonst als Nachweis zählt oder woanders gebraucht wird.
func TestITDeleteOutcomes(t *testing.T) {
	f := newITDFx(t)
	expect := map[string][2]string{}
	add := func(kind, label, outcome, why string) string {
		id := f.rec(kind, label, f.infraA)
		expect[id] = [2]string{outcome, why}
		return id
	}
	other := f.id(`INSERT INTO it_assets (name, type, status, infrastructure_id, created_by) VALUES ($1, 'server', 'active', $2::uuid, $3::uuid) RETURNING id::text`, f.name+" anderes", f.infraA, f.creator)
	away := func(table string) string {
		return f.id(`INSERT INTO `+table+` (title, infrastructure_id, created_by, it_asset_id) VALUES ($1, $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, f.name+" fremd", f.infraA, f.creator, other)
	}
	step := func(id, set string) {
		f.exec(`INSERT INTO maintenance_task_steps (task_id, label, item_type, required, sort_order) VALUES ($1::uuid, 'Filter', 'checkbox', true, 1)`, id)
		if set != "" {
			f.exec(`UPDATE maintenance_task_steps SET `+set+` WHERE task_id = $1::uuid`, id)
		}
	}
	// Prüfpunkte und Messwerte
	step(add("maintenance_task", "Schritt leer", itdelete.Delete, ""), "")
	step(add("maintenance_task", "Schritt erledigt", itdelete.Archive, "pruefpunkte"), "done = true")
	step(add("maintenance_task", "Schritt geprüft", itdelete.Archive, "pruefpunkte"), "checked_at = now()")
	set := f.id(`INSERT INTO field_sets (name, module) VALUES ($1, 'infrastructure') RETURNING id::text`, f.name)
	field := f.id(`INSERT INTO field_defs (field_set_id, name) VALUES ($1::uuid, 'Zähler') RETURNING id::text`, set)
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = f.pool.Exec(ctx, `DELETE FROM asset_readings WHERE field_id = $1::uuid`, field)
		_, _ = f.pool.Exec(ctx, `DELETE FROM field_sets WHERE id = $1::uuid`, set)
		_, _ = f.pool.Exec(ctx, `DELETE FROM infra_components WHERE infrastructure_id = $1::uuid`, f.infraA)
		_, _ = f.pool.Exec(ctx, `DELETE FROM downtimes WHERE infrastructure_id = $1::uuid`, f.infraA)
	})
	f.exec(`INSERT INTO asset_readings (infrastructure_id, field_id, value, task_id) VALUES ($1::uuid, $2::uuid, '5', $3::uuid)`, f.infraA, field, add("maintenance_task", "Messwert", itdelete.Archive, "pruefpunkte"))
	// Protokollentwurf: am erledigten Auftrag ein Nachweis, am offenen nicht
	draft := func(id string) {
		f.exec(`INSERT INTO protocols (kind, number, template, data, task_id) VALUES ('maintenance', $1, '{}', '{}', $2::uuid)`, f.name+"-"+id[24:], id)
	}
	draft(add("maintenance_task", "Entwurf offen", itdelete.Delete, ""))
	done := add("maintenance_task", "Entwurf erledigt", itdelete.Archive, itdelete.WhyProtocol)
	f.exec(`UPDATE maintenance_tasks SET status = 'done', completed_at = now() WHERE id = $1::uuid`, done)
	draft(done)
	// geplanter Stillstand
	planned := func(kind, id string) {
		f.exec(`INSERT INTO downtimes (infrastructure_id, started_at, ended_at, created_by, planned_kind, planned_id, origin) VALUES ($1::uuid, now() - interval '2 hours', now() - interval '1 hour', $2::uuid, $3, $4::uuid, 'manual')`, f.infraA, f.creator, kind, id)
	}
	planned("task", add("task", "Stillstand", itdelete.Keep, itdelete.WhyDowntime))
	planned("maintenance", add("maintenance_task", "Stillstand", itdelete.Keep, itdelete.WhyDowntime))
	f.exec(`UPDATE tasks SET stop_from = now() + interval '3 days', stop_to = now() + interval '4 days' WHERE id = $1::uuid`, add("task", "Stillstand geplant", itdelete.Keep, itdelete.WhyDowntime))
	// Aufgabe hinter einem Schärfauftrag des Werkzeugarchivs
	sharpen := add("task", "Schärfauftrag", itdelete.Keep, itdelete.WhyModule)
	f.exec(`INSERT INTO tooling_orders (task_id, sent_at) VALUES ($1::uuid, now())`, sharpen)
	t.Cleanup(func() { _, _ = f.pool.Exec(context.Background(), `DELETE FROM tooling_orders WHERE task_id = $1::uuid`, sharpen) })
	// Freigabe eines Bauteils in der Schnellübersicht
	f.exec(`INSERT INTO infra_components (infrastructure_id, kind, position, ok_ticket_id) VALUES ($1::uuid, 'motor', 1, $2::uuid)`, f.infraA, add("ticket", "Bauteil", itdelete.Keep, itdelete.WhyModule))
	// Verknüpfungen: nach außen und von außen bleibt der Vorgang; am selben Gerät gehen beide, außer einer bleibt
	f.exec(`UPDATE tickets SET linked_task_id = $2::uuid WHERE id = $1::uuid`, add("ticket", "nach außen", itdelete.Keep, "verknuepft"), away("tasks"))
	f.exec(`UPDATE tickets SET linked_task_id = $2::uuid WHERE id = $1::uuid`, away("tickets"), add("task", "von außen", itdelete.Keep, "verknuepft"))
	f.exec(`UPDATE tickets SET linked_fault_id = $2::uuid WHERE id = $1::uuid`, add("ticket", "Paar 1", itdelete.Delete, ""), add("fault", "Paar 2", itdelete.Delete, ""))
	stock := add("fault", "Nachweis", itdelete.Archive, itdelete.WhyStock)
	f.movement("fault_id", stock)
	f.exec(`UPDATE tickets SET linked_fault_id = $2::uuid WHERE id = $1::uuid`, add("ticket", "am Nachweis", itdelete.Keep, "verknuepft"), stock)

	got := f.records()
	for id, w := range expect {
		if g := got[id]; g.Outcome != w[0] || g.Why != w[1] {
			t.Errorf("%s %s: %s %q, erwartet %s %q", g.Kind, g.Title, g.Outcome, g.Why, w[0], w[1])
		}
	}
	if t.Failed() {
		return
	}
	// In jeder Reihenfolge wie angezeigt aufgelöst
	var plan []itdelete.Record
	for _, r := range got {
		plan = append(plan, r)
	}
	slices.SortFunc(plan, func(a, b itdelete.Record) int { return strings.Compare(b.ID, a.ID) })
	for _, r := range plan {
		if err := f.resolve(r, plan...); err != nil {
			t.Errorf("%s: %v", r.Title, err)
		}
		if f.exists(r.Kind, r.ID) == (r.Outcome == itdelete.Delete) {
			t.Errorf("%s: %s nicht umgesetzt", r.Title, r.Outcome)
		}
	}
	if n := itCount(t, f.pool, `SELECT count(*) FROM tickets WHERE title LIKE $1 AND (linked_task_id IS NOT NULL OR linked_fault_id IS NOT NULL)`, f.name+"%"); n != 3 {
		t.Errorf("%d Verknüpfungen stehen noch, erwartet 3", n)
	}
}

// Mitten im Lauf: Nach dem ersten Vorgang ändert sich etwas – der zweite und das Gerät bleiben.
func TestITDeletionChangeDuringRun(t *testing.T) {
	for _, c := range []struct {
		name   string
		single bool // nur ein Vorgang: Die Änderung kommt vor dem letzten Schritt am Gerät
		change func(f *itdWeb, did string)
	}{
		{"Gerät in andere Abteilung", false, func(f *itdWeb, _ string) {
			f.beside(`UPDATE it_assets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, f.asset, f.infraB)
		}},
		{"fremder Vorgang", false, func(f *itdWeb, _ string) {
			f.beside(`INSERT INTO tickets (title, infrastructure_id, created_by, it_asset_id) VALUES ($1, $2::uuid, $3::uuid, $4::uuid)`, f.name+" fremd", f.infraB, f.creator, f.asset)
		}},
		{"Recht entzogen", false, func(f *itdWeb, _ string) {
			_, _ = f.pool.Exec(context.Background(), `DELETE FROM role_permissions WHERE role_id = (SELECT id FROM roles WHERE key = $1) AND permission_id = (SELECT id FROM permissions WHERE key = 'it.admin')`, string(f.boss.Role))
			_ = f.rb.Warm(context.Background())
		}},
		{"Datei am Gerät", true, func(f *itdWeb, _ string) { f.beside(itdAttach, "it_asset", f.asset, "neu.pdf", f.creator) }},
		{"Anhalten vor dem Gerät", true, func(f *itdWeb, did string) {
			f.beside(`UPDATE it_deletions SET stop_requested = true WHERE id = $1::uuid`, did)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newITDWeb(t)
			want := 0
			f.rec("ticket", "eins", f.infraA)
			if !c.single {
				f.rec("ticket", "zwei", f.infraA)
				want = 1
			}
			page := f.preview(nil, f.asset)
			did := page[strings.LastIndex(page, "/")+1:]
			var once sync.Once
			restore := itdelete.SetBeforeWrite(func(itdelete.Record) { once.Do(func() { c.change(f, did) }) })
			defer restore()
			f.confirm(page, "start", nil)
			f.wait(page)
			if n := itCount(t, f.pool, `SELECT count(*) FROM tickets WHERE title LIKE $1`, f.name+" %i%"); f.assets(f.asset) != 1 || n != want {
				t.Errorf("Gerät %d, Vorgänge %d statt %d: %s", f.assets(f.asset), n, want, f.row(page, f.asset))
			}
			if s := f.row(page, f.asset); !strings.HasPrefix(s, "teilweise") {
				t.Errorf("Protokoll: %s", s)
			}
		})
	}
}

// Text, Status, Kommentare und Dateien gehören zur Übersicht (Fingerabdruck).
func TestITDeletionPreviewStand(t *testing.T) {
	f := newITDWeb(t)
	id := f.rec("ticket", "a", f.infraA)
	page := f.preview(nil, f.asset)
	f.exec(`INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($1::uuid, $2::uuid, 'bitte aufheben')`, id, f.creator)
	f.confirm(page, "start", nil)
	if f.wait(page); !f.exists("ticket", id) || f.assets(f.asset) != 1 {
		t.Error("trotz neuem Kommentar gelöscht")
	}
}

// Vorgemerkt: Was sich danach ändert, muss neu bestätigt werden; Zuständige und Fristen nicht.
func TestITDeletionMarkNeedsNewConfirm(t *testing.T) {
	f := newITDWeb(t)
	id := f.rec("ticket", "v1", f.infraA)
	kept := f.rec("ticket", "v2", f.infraA)
	f.exec(`UPDATE tickets SET plant_stopped = true WHERE id = $1::uuid`, kept)
	mark := func() {
		page := f.preview(nil, f.asset)
		if w := f.confirm(page, "mark", nil); w.Code != 303 {
			t.Fatalf("Vormerken: %d %s", w.Code, w.Body.String())
		}
		f.exec(`UPDATE it_deletion_marks SET due_on = $2::date, told1_on = $3::date WHERE asset_id = $1::uuid`, f.asset, itDelDay(time.Now()), itDelDay(time.Now().AddDate(0, 0, -1)))
	}
	for _, c := range []struct {
		name   string
		change func()
	}{
		{"Kommentar", func() {
			f.exec(`INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($1::uuid, $2::uuid, 'x')`, id, f.creator)
		}},
		{"Status", func() { f.exec(`UPDATE tickets SET status = 'in_progress' WHERE id = $1::uuid`, id) }},
		{"Datei am Vorgang", func() { f.attach("ticket", id, "a.pdf") }},
		{"Zeit am Vorgang", func() { f.book("ticket", id, 20, "") }},
		{"Datei am Gerät", func() { f.attach("it_asset", f.asset, "b.pdf") }},
		{"Zeit am Gerät", func() {
			f.exec(`UPDATE time_entries SET target_kind = 'it_asset', it_asset_id = $2::uuid WHERE id = $1::uuid`, f.book("production", f.asset, 45, f.infraA), f.asset)
		}},
		{"behalten wird archiviert", func() {
			f.exec(`UPDATE tickets SET plant_stopped = false WHERE id = $1::uuid`, kept)
			f.movement("ticket_id", kept)
		}},
	} {
		mark()
		c.change()
		f.must(f.h.runITDeletionMarks(t.Context(), time.Now()))
		if f.assets(f.asset) != 1 {
			t.Fatalf("%s: ohne neue Bestätigung gelöscht", c.name)
		}
		if f.id(`SELECT needs_confirm::text FROM it_deletion_marks WHERE asset_id = $1::uuid`, f.asset) != "true" {
			t.Errorf("%s: keine neue Bestätigung verlangt", c.name)
		}
	}
	mark()
	f.exec(`UPDATE tickets SET assigned_to = $2::uuid WHERE id = $1::uuid`, id, f.worker.ID)
	f.must(f.h.runITDeletionMarks(t.Context(), time.Now()))
	if f.assets(f.asset) != 0 {
		t.Errorf("Zuständige geändert: %s", f.id(`SELECT hold FROM it_deletion_marks WHERE asset_id = $1::uuid`, f.asset))
	}
}

// Zwei Server sehen gleichzeitig nach: ein Bescheid.
func TestITDeletionTellOnce(t *testing.T) {
	f := newITDWeb(t)
	f.confirm(f.preview(nil, f.asset), "mark", nil)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = f.h.runITDeletionMarks(context.Background(), time.Now().AddDate(0, 0, 24))
		}()
	}
	wg.Wait()
	if n := itCount(t, f.pool, `SELECT count(*) FROM chat_messages m JOIN chat_members c ON c.conversation_id = m.conversation_id AND c.user_id = $2::uuid WHERE m.user_id = $1::uuid AND m.body LIKE '%' || $3 || '%'`, pdhSystemUserID, f.boss.ID, f.name); n != 1 {
		t.Errorf("%d Bescheide", n)
	}
}

// Vormerken und Löschen sperren erst das Gerät, dann die Vormerkung. Aufheben und Statuswechsel ebenso, sonst verklemmten sie sich.
func TestITDeletionMarkLockOrder(t *testing.T) {
	f := newITDWeb(t)
	ctx := context.Background()
	for name, other := range map[string]func() string{
		"Aufheben": func() string { return f.call(f.boss, "POST", "/it/"+f.asset+"/unmark-web", nil).Body.String() },
		"Status": func() string {
			if err := f.h.it.UpdateStatus(ctx, f.asset, "active"); err != nil {
				return err.Error()
			}
			return ""
		},
	} {
		f.confirm(f.preview(nil, f.asset), "mark", nil)
		done := make(chan string, 1)
		err := pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT 1 FROM it_assets WHERE id = $1::uuid FOR UPDATE`, f.asset); err != nil {
				return err
			}
			go func() { done <- other() }()
			time.Sleep(300 * time.Millisecond)
			if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '500ms'`); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `SELECT 1 FROM it_deletion_marks WHERE asset_id = $1::uuid FOR UPDATE`, f.asset)
			return err
		})
		if s := <-done; err != nil || strings.Contains(s, "deadlock") {
			t.Errorf("%s hält die Vormerkung vor dem Gerät: %v %s", name, err, s)
		}
		if n := itCount(t, f.pool, `SELECT count(*) FROM it_deletion_marks WHERE asset_id = $1::uuid`, f.asset); n != 0 {
			t.Errorf("%s: Vormerkung steht noch", name)
		}
	}
}

// Nach dem Löschen sieht niemand mehr als vorher: Text nach dem Recht am Vorgang, Gerätename nach dem Recht am Gerät.
func TestITDeletionTimeSight(t *testing.T) {
	f := newITDWeb(t)
	ticket := f.rec("ticket", "geheim", f.infraA)
	entry := f.book("ticket", ticket, 30, f.infraB) // Buchung mit eigener Anlage in der anderen Abteilung
	other := f.person("vf_itdo", f.role("vf_itdor", map[string]string{"it.view": f.deptB, "tickets.view": f.deptB}))
	itOnly := f.person("vf_itdi", f.role("vf_itdir", map[string]string{"it.view": f.deptA, "tickets.view": f.deptB}))
	show := func(u *users.User, gone string) string {
		e := &timetracking.TimeEntry{ID: entry, UserID: f.worker.ID, RefType: "ticket", RefID: ticket, Gone: gone, Description: "Titel geheim"}
		r := httptest.NewRequest("GET", "/time", nil)
		r = r.WithContext(withAdminActor(context.WithValue(r.Context(), "user", u), u.ID, ""))
		f.h.maskTimeEntries(r, []*timetracking.TimeEntry{e})
		return e.Description + "|" + e.Gone
	}
	for _, u := range []*users.User{other, itOnly} {
		if s := show(u, ""); strings.Contains(s, "geheim") {
			t.Fatalf("schon vorher sichtbar: %s", s)
		}
	}
	page := f.preview(nil, f.asset)
	f.confirm(page, "start", nil)
	if f.wait(page); f.assets(f.asset) != 0 {
		t.Fatal(f.row(page, f.asset))
	}
	if s := show(other, f.name); strings.Contains(s, "geheim") || strings.Contains(s, f.name) {
		t.Errorf("andere Abteilung sieht %q", s)
	}
	if s := show(itOnly, f.name); strings.Contains(s, "geheim") || !strings.Contains(s, f.name) {
		t.Errorf("nur „IT-Assets ansehen“ sieht %q", s)
	}
	if s := show(f.worker, f.name); !strings.Contains(s, "geheim") {
		t.Errorf("gebuchte Person sieht %q", s)
	}
}

// Übersicht und Vermerk meinen dieselben Buchungen: Die eines behaltenen Vorgangs bleibt ohne Vermerk, auch wenn sie das Gerät nennt.
func TestITDeletionSameTimes(t *testing.T) {
	f := newITDWeb(t)
	kept := f.rec("ticket", "bleibt", f.infraA)
	f.exec(`UPDATE tickets SET plant_stopped = true WHERE id = $1::uuid`, kept)
	f.exec(`UPDATE time_entries SET it_asset_id = $2::uuid WHERE ref_id = $1::uuid`, kept, f.asset)
	f.exec(`UPDATE time_entries SET target_kind = 'it_asset', it_asset_id = $2::uuid WHERE id = $1::uuid`, f.book("production", f.asset, 45, f.infraA), f.asset)
	page := f.preview(nil, f.asset)
	shown := itCount(t, f.pool, `SELECT times FROM it_deletion_assets WHERE deletion_id = $1::uuid`, page[strings.LastIndex(page, "/")+1:])
	f.confirm(page, "start", nil)
	if f.wait(page); f.assets(f.asset) != 0 {
		t.Fatal(f.row(page, f.asset))
	}
	if n := itCount(t, f.pool, `SELECT count(*) FROM time_entries WHERE description = $1 AND gone_label IS NOT NULL`, f.name); n != shown || shown != 1 {
		t.Errorf("%d Buchungen vermerkt, %d angezeigt", n, shown)
	}
}

// Teilweise gelöscht: Die Summe nennt genau, was erledigt ist. Die Übersicht nennt die Dateien je Vorgang.
func TestITDeletionPartialSums(t *testing.T) {
	f := newITDWeb(t)
	f.attach("ticket", f.rec("ticket", "eins", f.infraA), "eins.pdf")
	f.attach("ticket", f.rec("ticket", "zwei", f.infraA), "zwei.pdf")
	f.attach("it_asset", f.asset, "gerät.pdf")
	page := f.preview(nil, f.asset)
	did := page[strings.LastIndex(page, "/")+1:]
	if body := f.call(f.boss, "GET", page, nil).Body.String(); !strings.Contains(body, "Prüfberichte") || strings.Count(body, "Dateien: 1") != 2 {
		t.Error("Übersicht ohne Dateien je Vorgang oder Hinweis auf Prüfberichte")
	}
	var once sync.Once
	restore := itdelete.SetBeforeWrite(func(itdelete.Record) {
		once.Do(func() { f.beside(`UPDATE it_deletions SET stop_requested = true WHERE id = $1::uuid`, did) })
	})
	defer restore()
	f.confirm(page, "start", nil)
	f.wait(page)
	r := httptest.NewRequest("GET", page, nil)
	d, err := f.h.itDelLoad(r.WithContext(withAdminActor(context.WithValue(r.Context(), "user", f.boss), f.boss.ID, "")), did)
	f.must(err)
	if d.Sum.Times != 1 || d.Sum.Files != 1 || d.Sum.Duration == workDuration(0) {
		t.Errorf("Summe nach teilweisem Löschen: %+v", d.Sum)
	}
}

// Von Hand angelegt, ohne Quelle: gesperrt über die MAC, bis jemand zulässt – auch wenn ein anderes Gerät dieselbe MAC trägt.
func TestITDeletionBlocksManualDevice(t *testing.T) {
	f := newITDWeb(t)
	const mac = "02:00:00:00:77:01"
	f.exec(`UPDATE it_assets SET mac_address = '02-00-00-00-77-01' WHERE id = $1::uuid`, f.asset)
	page := f.preview(nil, f.asset)
	f.confirm(page, "start", nil)
	if f.wait(page); f.assets(f.asset) != 0 {
		t.Fatal(f.row(page, f.asset))
	}
	store := &netsync.Store{DB: f.pool, SystemUserID: pdhSystemUserID}
	apply := func() int {
		_, err := store.Apply(t.Context(), "itdhand", netsync.Snapshot{Devices: []netsync.Device{{ExternalID: f.name, Name: f.name + " neu", MAC: mac, State: "online"}}}, time.Now())
		f.must(err)
		return itCount(t, f.pool, `SELECT count(*) FROM it_assets WHERE net_source = 'itdhand' AND name LIKE $1`, f.name+"%")
	}
	if apply() != 0 {
		t.Fatal("von Hand angelegtes Gerät nach dem Löschen wieder angelegt")
	}
	hand := f.device("-hand", f.infraA)
	f.exec(`UPDATE it_assets SET mac_address = $2, status = 'retired' WHERE id = $1::uuid`, hand, mac)
	apply()
	if itCount(t, f.pool, `SELECT count(*) FROM it_net_blocked WHERE name = $1`, f.name) != 1 {
		t.Error("die Sperre ging ohne „Wieder zulassen“ auf")
	}
	f.exec(`DELETE FROM it_assets WHERE id = $1::uuid`, hand)
	block := f.id(`SELECT id::text FROM it_net_blocked WHERE name = $1`, f.name)
	if w := f.call(f.boss, "POST", "/it/net/blocked/"+block+"/allow", nil); w.Code != 303 || apply() != 1 {
		t.Errorf("nach „Wieder zulassen“ nicht angelegt: %d", w.Code)
	}
}

// Ein SNMP-Ziel, das schon aus war, schaltet „Wieder zulassen“ nicht ein.
func TestITDeletionAllowKeepsTargetOff(t *testing.T) {
	f := newITDWeb(t)
	profile := f.id(`INSERT INTO it_snmp_profiles (name) VALUES ($1) RETURNING id::text`, f.name)
	t.Cleanup(func() {
		_, _ = f.pool.Exec(context.Background(), `DELETE FROM it_snmp_targets WHERE profile_id = $1::uuid`, profile)
		_, _ = f.pool.Exec(context.Background(), `DELETE FROM it_snmp_profiles WHERE id = $1::uuid`, profile)
	})
	for i, on := range []bool{false, true} {
		dev := f.device([]string{"-aus", "-an"}[i], f.infraA)
		target := f.id(`INSERT INTO it_snmp_targets (host, profile_id, enabled) VALUES ($1, $2::uuid, $3) RETURNING id::text`, f.name+dev[30:], profile, on)
		f.exec(`UPDATE it_assets SET net_source = 'snmp', net_external_id = $2 WHERE id = $1::uuid`, dev, target)
		page := f.preview(url.Values{}, dev)
		f.confirm(page, "start", nil)
		if f.wait(page); f.assets(dev) != 0 {
			t.Fatal(f.row(page, dev))
		}
		enabled := func() string { return f.id(`SELECT enabled::text FROM it_snmp_targets WHERE id = $1::uuid`, target) }
		if enabled() != "false" {
			t.Error("Ziel nach dem Löschen noch an")
		}
		f.call(f.boss, "POST", "/it/net/blocked/"+f.id(`SELECT id::text FROM it_net_blocked WHERE external_id = $1`, target)+"/allow", nil)
		if got := enabled() == "true"; got != on {
			t.Errorf("Ziel vorher an: %v, nach „Wieder zulassen“ an: %v", on, got)
		}
	}
}

// Ein Protokoll-PDF landet nicht an einem gelöschten Auftrag.
func TestProtoAttachmentNeedsTarget(t *testing.T) {
	f := newITDFx(t)
	gone := f.id(`SELECT pdh_uuid_v7()::text`)
	if _, _, err := f.h.protoWriteAttachment(t.Context(), "maintenance_task", gone, gone, "p.pdf", "", f.creator, "2026-12-29", []byte("x")); err == nil {
		t.Error("PDF am gelöschten Auftrag abgelegt")
	}
	if n := itCount(t, f.pool, `SELECT count(*) FROM attachments WHERE ref_id = $1::uuid`, gone); n != 0 {
		t.Error("Anhang ohne Auftrag")
	}
}
