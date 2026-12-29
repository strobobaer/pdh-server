//go:build integration

package web

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/itdelete"
	"pdh/internal/modules/stillstand"
	"pdh/pkg/database"
)

// Prüfung unmittelbar vor dem Schreiben (Entwurf it-assets-loeschen, zweite Nachbesserung).

func (f *itdFx) attachAs(ref, id, name, mime string) {
	f.t.Helper()
	f.exec(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, created_by) VALUES ($1, $2::uuid, $3::text, 'x/' || md5($3::text), $4, $5::uuid)`, ref, id, name, mime, f.creator)
}

// Ein verknüpfter Vorgang am selben Gerät ändert sich nach der Übersicht: Der andere wird nicht mehr gelöscht.
func TestITDeleteLinkedPartnerChanged(t *testing.T) {
	f := newITDFx(t)
	for name, c := range map[string]struct {
		linked bool // schon in der Übersicht verknüpft
		infra  string
		change func(ticket, fault string)
	}{
		"nachträglich mit einem bleibenden verknüpft": {false, f.infraB, func(a, b string) {
			f.exec(`UPDATE faults SET linked_ticket_id = $2::uuid WHERE id = $1::uuid`, b, a)
		}},
		"Material am verknüpften gebucht": {true, f.infraA, func(_, b string) { f.movement("fault_id", b) }},
		"Kommentar am verknüpften": {true, f.infraA, func(_, b string) {
			f.exec(`INSERT INTO fault_comments (fault_id, user_id, text) VALUES ($1::uuid, $2::uuid, 'x')`, b, f.creator)
		}},
		"Arbeit am verknüpften": {true, f.infraA, func(_, b string) {
			f.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at) VALUES ($1::uuid, 'fault', $2::uuid, $3, now())`, f.worker.ID, b, f.name)
		}},
	} {
		a, b := f.rec("ticket", name+" a", f.infraA), f.rec("fault", name+" b", c.infra)
		if c.linked {
			f.exec(`UPDATE faults SET linked_ticket_id = $2::uuid WHERE id = $1::uuid`, b, a)
		}
		all := f.records()
		if all[a].Outcome != itdelete.Delete {
			t.Fatalf("%s: Übersicht %s", name, all[a].Outcome)
		}
		var plan []itdelete.Record
		for _, r := range all {
			plan = append(plan, r)
		}
		c.change(a, b)
		var stay *itdelete.Stay
		if err := f.resolve(all[a], plan...); !errors.As(err, &stay) || !f.exists("ticket", a) {
			t.Errorf("%s: %v, Ticket steht noch %v", name, err, f.exists("ticket", a))
		}
		f.exec(`DELETE FROM work_sessions WHERE ref_id = $1::uuid`, b)
	}
}

// Die Zeile des verknüpften Vorgangs ist bis zum Ende gesperrt: Er ändert sich nicht zwischen Prüfung und Löschen.
func TestITDeleteLocksPartner(t *testing.T) {
	f := newITDFx(t)
	ctx := t.Context()
	a, b := f.rec("ticket", "a", f.infraA), f.rec("fault", "b", f.infraA)
	f.exec(`UPDATE faults SET linked_ticket_id = $2::uuid WHERE id = $1::uuid`, b, a)
	var late error
	defer itdelete.SetBeforeWrite(func(itdelete.Record) {
		_, late = f.pool.Exec(ctx, `SELECT 1 FROM faults WHERE id = $1::uuid FOR NO KEY UPDATE NOWAIT`, b)
	})()
	f.must(f.resolve(f.records()[a]))
	var pg *pgconn.PgError
	if !errors.As(late, &pg) || pg.Code != "55P03" {
		t.Errorf("verknüpfter Vorgang nicht gesperrt: %v", late)
	}
	if f.exists("ticket", a) || !f.exists("fault", b) {
		t.Error("falsch gelöscht")
	}
}

// PDF und Office am Vorgang: archivieren (Entscheidung 29.12.2026). Bilder und andere Dateien zählen nicht.
func TestITDeleteFilesArchive(t *testing.T) {
	f := newITDFx(t)
	expect := map[string]string{}
	add := func(kind, name, mime, outcome string) string {
		id := f.rec(kind, name+" "+mime, f.infraA)
		f.attachAs(kind, id, name, mime)
		expect[id] = outcome
		return id
	}
	for _, name := range []string{"a.pdf", "PRÜFUNG.PDF", "a.doc", "a.docx", "a.xls", "a.Xlsx", "a.ppt", "a.pptx", "a.odt", "a.ods", "a.odp"} {
		add("ticket", name, "application/octet-stream", itdelete.Archive)
	}
	for _, mime := range []string{"application/pdf", "Application/PDF; charset=binary", "application/msword", "application/vnd.ms-excel", "application/vnd.ms-powerpoint",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document", "application/vnd.oasis.opendocument.spreadsheet"} {
		add("ticket", "ohne Endung", mime, itdelete.Archive)
	}
	for name, mime := range map[string]string{"foto.jpg": "image/jpeg", "pdf.png": "image/png", "a.pdf.txt": "text/plain"} {
		add("ticket", name, mime, itdelete.Delete)
	}
	for _, kind := range []string{"fault", "task", "maintenance_task"} {
		add(kind, "bericht.pdf", "application/pdf", itdelete.Archive)
		add(kind, "bild.jpg", "image/jpeg", itdelete.Delete)
	}
	step := f.rec("maintenance_task", "Schritt", f.infraA)
	f.attachAs("maint_check_result", f.id(`INSERT INTO maintenance_task_steps (task_id, label, item_type, required, sort_order) VALUES ($1::uuid, 'x', 'checkbox', false, 1) RETURNING id::text`, step), "messung.pdf", "application/pdf")
	expect[step] = itdelete.Archive
	// verknüpft mit einem, der wegen seiner PDF bleibt
	pdf, partner := add("ticket", "paar.pdf", "application/pdf", itdelete.Archive), f.rec("fault", "Partner", f.infraA)
	f.exec(`UPDATE faults SET linked_ticket_id = $2::uuid WHERE id = $1::uuid`, partner, pdf)
	expect[partner] = itdelete.Keep

	got := f.records()
	var plan []itdelete.Record
	for _, r := range got {
		plan = append(plan, r)
	}
	for id, want := range expect {
		r := got[id]
		if r.Outcome != want || want == itdelete.Archive && r.Why != itdelete.WhyFiles {
			t.Errorf("%s: %s %q, erwartet %s", r.Title, r.Outcome, r.Why, want)
			continue
		}
		if err := f.resolve(r, plan...); err != nil {
			t.Errorf("%s: %v", r.Title, err)
		}
		if n := itCount(t, f.pool, `SELECT count(*) FROM attachments WHERE ref_id = $1::uuid`, id); want == itdelete.Archive && id != step && n != 1 {
			t.Errorf("%s: Datei am archivierten Vorgang fehlt", r.Title)
		}
		if f.exists(r.Kind, id) == (want == itdelete.Delete) {
			t.Errorf("%s: %s nicht umgesetzt", r.Title, want)
		}
	}
	if !strings.Contains(itdelete.ReasonText(itdelete.WhyFiles), "enthält Dateien") {
		t.Error("Grund ohne Text")
	}
}

// Während des Laufs kommt eine PDF an den nächsten Vorgang: Er bleibt samt Datei, das Gerät auch.
func TestITDeletionPDFDuringRun(t *testing.T) {
	f := newITDWeb(t)
	f.rec("ticket", "eins", f.infraA)
	second := f.rec("ticket", "zwei", f.infraA)
	page := f.preview(nil, f.asset)
	var once sync.Once
	defer itdelete.SetBeforeWrite(func(itdelete.Record) {
		once.Do(func() { f.beside(itdAttach, "ticket", second, "prüfbericht.pdf", f.creator) })
	})()
	f.confirm(page, "start", nil)
	f.wait(page)
	if !f.exists("ticket", second) || f.assets(f.asset) != 1 || itCount(t, f.pool, `SELECT count(*) FROM attachments WHERE ref_id = $1::uuid`, second) != 1 {
		t.Errorf("trotz neuer PDF gelöscht: %s", f.row(page, f.asset))
	}
	// Neue Übersicht nennt den Grund
	if body := f.call(f.boss, "GET", f.preview(nil, f.asset), nil).Body.String(); !strings.Contains(body, "enthält Dateien") {
		t.Error("Übersicht ohne „enthält Dateien“")
	}
}

// Vorgemerkt und danach an eine andere Anlage gehängt: neu bestätigen, auch ohne Vorgänge. Alte Vormerkungen ohne Angabe ebenso.
func TestITDeletionMarkMoved(t *testing.T) {
	for name, c := range map[string]struct {
		rec    bool
		change func(f *itdWeb)
	}{
		"ohne Vorgang": {false, func(f *itdWeb) {
			f.exec(`UPDATE it_assets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, f.asset, f.infraB)
		}},
		"mit Vorgang": {true, func(f *itdWeb) {
			f.exec(`UPDATE it_assets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, f.asset, f.infraB)
		}},
		"alte Vormerkung": {false, func(f *itdWeb) {
			f.exec(`UPDATE it_deletion_marks SET confirmed = confirmed - 'scope' WHERE asset_id = $1::uuid`, f.asset)
		}},
		"unlesbare Bestätigung": {false, func(f *itdWeb) {
			f.exec(`UPDATE it_deletion_marks SET confirmed = '[]' WHERE asset_id = $1::uuid`, f.asset)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newITDWeb(t)
			f.give(f.boss, "it.admin", "")
			if c.rec {
				f.rec("ticket", "v", f.infraA)
			}
			f.confirm(f.preview(nil, f.asset), "mark", nil)
			f.markReady(f.asset)
			c.change(f)
			f.must(f.h.runITDeletionMarks(t.Context(), time.Now()))
			if f.assets(f.asset) != 1 {
				t.Error("Gerät gelöscht")
			} else if f.id(`SELECT needs_confirm::text FROM it_deletion_marks WHERE asset_id = $1::uuid`, f.asset) != "true" {
				t.Error("keine neue Bestätigung verlangt")
			}
		})
	}
}

// markReady: fällig, Bescheid von vorgestern.
func (f *itdWeb) markReady(asset string) {
	f.t.Helper()
	now := time.Now()
	f.exec(`UPDATE it_deletion_marks SET due_on = $2::date, told1_on = $3::date, told1_at = $4, last_try = NULL WHERE asset_id = $1::uuid`, asset, itDelDay(now), itDelDay(now.AddDate(0, 0, -2)), now.Add(-48*time.Hour))
}

// Zwischen dem letzten Bescheid und dem Löschen liegen mindestens 24 Stunden, nicht nur ein Datumswechsel.
func TestITDeletionFullDayNotice(t *testing.T) {
	f := newITDWeb(t)
	now := time.Now()
	f.confirm(f.preview(nil, f.asset), "mark", nil)
	f.markReady(f.asset)
	for _, told := range []any{now.Add(-23 * time.Hour), nil} {
		f.exec(`UPDATE it_deletion_marks SET told1_at = $2 WHERE asset_id = $1::uuid`, f.asset, told)
		f.must(f.h.dropITDeletionMarks(t.Context(), now))
		if f.assets(f.asset) != 1 {
			t.Fatalf("Bescheid %v: gelöscht", told)
		}
	}
	f.exec(`UPDATE it_deletion_marks SET told1_at = $2 WHERE asset_id = $1::uuid`, f.asset, now.Add(-24*time.Hour-time.Minute))
	f.must(f.h.dropITDeletionMarks(t.Context(), now))
	if f.assets(f.asset) != 0 {
		t.Error("nach 24 Stunden nicht gelöscht")
	}
}

// Jede Versandreservierung hat ihre Kennung: Wer sie verloren hat, verschickt nichts mehr und setzt die des Nachfolgers nicht zurück.
func TestITDeletionTellClaim(t *testing.T) {
	f := newITDWeb(t)
	ctx, now := t.Context(), time.Now()
	f.confirm(f.preview(nil, f.asset), "mark", nil)
	list, err := f.h.itDelDueMarks(ctx, `m.due_on >= $1::date`, itDelDay(now))
	f.must(err)
	m := list[slices.IndexFunc(list, func(m *itDelDueMark) bool { return m.asset == f.asset })]
	claim := func() string {
		id, err := f.h.itDelTellClaim(ctx, m, "told1_on")
		f.must(err)
		return id
	}
	holds := func(id string) bool {
		ok, err := f.h.itDelTellHolds(ctx, m, id)
		f.must(err)
		return ok
	}
	first := claim()
	if first == "" || claim() != "" || !holds(first) {
		t.Fatal("Reservierung nicht eindeutig")
	}
	f.exec(`UPDATE it_deletion_marks SET telling_until = now() - interval '1 second' WHERE asset_id = $1::uuid`, f.asset)
	second := claim()
	if second == "" || holds(first) || !holds(second) {
		t.Fatal("abgelaufene Reservierung nicht übernommen")
	}
	f.must(f.h.itDelTellDone(ctx, m, first, "told1_on", true, now))
	if s := f.id(`SELECT concat_ws('|', told1_on, telling_id) FROM it_deletion_marks WHERE asset_id = $1::uuid`, f.asset); s != second {
		t.Errorf("fremde Reservierung verändert: %q", s)
	}
	f.must(f.h.itDelTellDone(ctx, m, second, "told1_on", true, now))
	if s := f.id(`SELECT (told1_on IS NOT NULL AND told1_at IS NOT NULL AND telling_id IS NULL AND telling_until IS NULL)::text FROM it_deletion_marks WHERE asset_id = $1::uuid`, f.asset); s != "true" {
		t.Error("Bescheid nicht vermerkt")
	}
	if id, err := f.h.itDelTellClaim(ctx, m, "told7_on"); err != nil || id != "" {
		t.Errorf("Erinnerung nach dem letzten Bescheid noch reserviert: %q %v", id, err)
	}
	f.exec(`UPDATE it_deletion_marks SET told1_on = NULL WHERE asset_id = $1::uuid`, f.asset)
	third := claim()
	f.call(f.boss, "POST", "/it/"+f.asset+"/unmark-web", nil)
	if third == "" || holds(third) {
		t.Error("nach dem Aufheben würde noch verschickt")
	}
}

// „Neu prüfen“ nach „Alle gefilterten“ bleibt „alle“: Anzahl eintippen und Pflichtsicherung.
func TestITDeletionAgainKeepsMode(t *testing.T) {
	f := newITDWeb(t)
	page := f.preview(nil, f.asset)
	did := page[strings.LastIndex(page, "/")+1:]
	f.exec(`UPDATE it_deletions SET mode = 'alle', filter = 'Server', expires_at = now() - interval '1 minute' WHERE id = $1::uuid`, did)
	if body := f.call(f.boss, "GET", page, nil).Body.String(); !strings.Contains(body, `name="from" value="`+did+`"`) {
		t.Error("„Neu prüfen“ nennt den alten Auftrag nicht")
	}
	page = f.preview(url.Values{"ids": {f.asset}, "from": {did}}, "")
	if s := f.id(`SELECT mode || '|' || filter FROM it_deletions WHERE id = $1::uuid`, page[strings.LastIndex(page, "/")+1:]); s != "alle|Server" {
		t.Errorf("Art des Auftrags: %s", s)
	}
	if w := f.confirm(page, "start", nil); w.Code != 422 {
		t.Errorf("ohne Anzahl gestartet: %d", w.Code)
	}
	f.confirm(page, "start", url.Values{"count": {"1"}})
	if f.wait(page); f.assets(f.asset) != 0 || f.backups != 1 {
		t.Errorf("%d Sicherungen, %s", f.backups, f.row(page, f.asset))
	}
}

// Panik und Hänger beenden den Auftrag, nicht den Server; danach geht ein neuer.
func TestITDeletionPanicAndHang(t *testing.T) {
	f := newITDWeb(t)
	max, grace := itDelRunMax, itDelRunGrace
	defer func() { itDelRunMax, itDelRunGrace = max, grace }()
	release := make(chan struct{})
	for _, c := range []struct {
		name string
		hook func(context.Context, string, bool) (string, error)
	}{
		{"Panik", func(context.Context, string, bool) (string, error) { panic("Absturz") }},
		{"Hänger", func(ctx context.Context, _ string, _ bool) (string, error) { <-ctx.Done(); return "", ctx.Err() }},
		{"Hänger ohne Abbruch", func(context.Context, string, bool) (string, error) { <-release; return "test.zip", nil }},
	} {
		if c.name != "Panik" {
			itDelRunMax, itDelRunGrace = 300*time.Millisecond, 100*time.Millisecond
		}
		f.h.itDelBackupHook = c.hook
		page := f.preview(nil, f.asset)
		f.exec(`UPDATE it_deletions SET mode = 'alle' WHERE id = $1::uuid`, page[strings.LastIndex(page, "/")+1:])
		f.confirm(page, "start", url.Values{"count": {"1"}})
		if st := f.wait(page); st != "fehlgeschlagen" || f.assets(f.asset) != 1 {
			t.Errorf("%s: %s", c.name, st)
		}
	}
	close(release) // der hängende Lauf wacht auf: Sein Auftrag ist beendet, er löscht nichts mehr
	time.Sleep(500 * time.Millisecond)
	if f.assets(f.asset) != 1 {
		t.Error("nach dem Abbruch weitergelöscht")
	}
	itDelRunMax, itDelRunGrace = max, grace
	page := f.preview(nil, f.asset)
	f.confirm(page, "start", nil)
	if f.wait(page); f.assets(f.asset) != 0 {
		t.Errorf("danach kein neuer Auftrag möglich: %s", f.row(page, f.asset))
	}
}

// Auch im Tageslauf beendet eine Panik nicht den Server.
func TestITDelGuard(t *testing.T) {
	if err := itDelGuard(func() error { panic("Absturz") }); err == nil {
		t.Error("Panik verschluckt")
	}
	if err := itDelGuard(func() error { return nil }); err != nil {
		t.Error(err)
	}
}

// Ein Fehler an einem Gerät hält die übrigen derselben Person nicht auf.
func TestITDeletionMarksOneError(t *testing.T) {
	f := newITDWeb(t)
	bad := f.device("-kaputt", f.infraA)
	page := f.preview(url.Values{"ids": {f.asset, bad}}, "")
	f.confirm(page, "mark", nil)
	f.markReady(f.asset)
	f.markReady(bad)
	f.exec(`UPDATE it_deletion_marks SET due_on = due_on - 1 WHERE asset_id = $1::uuid`, bad) // kommt zuerst dran
	f.attach("it_asset", bad, "neu.jpg")
	f.exec(`CREATE OR REPLACE FUNCTION itd_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.needs_confirm THEN RAISE EXCEPTION 'Testfehler'; END IF; RETURN NEW; END $$`)
	f.exec(`CREATE OR REPLACE TRIGGER itd_fail BEFORE UPDATE ON it_deletion_marks FOR EACH ROW EXECUTE FUNCTION itd_fail()`)
	err := f.h.dropITDeletionMarks(t.Context(), time.Now())
	f.exec(`DROP FUNCTION itd_fail() CASCADE`)
	if err == nil {
		t.Error("Fehler verschwiegen")
	}
	if f.assets(bad) != 1 || f.assets(f.asset) != 0 {
		t.Errorf("fehlerhaftes %d, anderes %d", f.assets(bad), f.assets(f.asset))
	}
}

// Ein geplanter Stillstand beginnt nicht an einem Vorgang, den es nicht mehr gibt, und wartet, solange gelöscht wird.
func TestITDeletePlannedDowntime(t *testing.T) {
	f := newITDFx(t)
	ctx := t.Context()
	st := stillstand.NewStore(f.pool)
	for _, kind := range []string{"task", "maintenance_task"} {
		id := f.rec(kind, "geplant", f.infraA)
		var late error
		restore := itdelete.SetBeforeWrite(func(itdelete.Record) {
			late = pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '300ms'`); err != nil {
					return err
				}
				return stillstand.NewStore(tx).StartPlanned(ctx, f.infraA, itdRef(kind), id, f.creator, stillstand.OriginManual)
			})
		})
		err := f.resolve(f.records()[id])
		restore()
		f.must(err)
		var pg *pgconn.PgError
		if !errors.As(late, &pg) || pg.Code != "55P03" {
			t.Errorf("%s: Stillstand während des Löschens: %v", kind, late)
		}
		if err := st.StartPlanned(ctx, f.infraA, itdRef(kind), id, f.creator, stillstand.OriginManual); !database.IsRefusal(err) {
			t.Errorf("%s: Stillstand am gelöschten Vorgang: %v", kind, err)
		}
		if n := itCount(t, f.pool, `SELECT count(*) FROM downtimes WHERE planned_id = $1::uuid`, id); n != 0 {
			t.Errorf("%s: %d Stillstände ohne Vorgang", kind, n)
		}
	}
}
