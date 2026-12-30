//go:build integration

package web

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/itdelete"
	"pdh/internal/core/users"
	"pdh/internal/modules/it"
	"pdh/internal/modules/it/netsync"
	"pdh/internal/modules/timetracking"
)

// itdWeb: die Fixture des Löschkerns (itdFx) mit Seiten, Anmeldung und Kennwort.
type itdWeb struct {
	*itdFx
	mux     *chi.Mux
	backups int
	fail    error // Sicherung schlägt fehl
}

const itdPassword = "Loesch-Kennwort-4711"

func newITDWeb(t *testing.T) *itdWeb {
	f := &itdWeb{itdFx: newITDFx(t)}
	f.h.infra = infrastructure.NewService(infrastructure.NewRepository(f.pool))
	f.h.it = it.NewService(it.NewRepository(f.pool))
	f.h.itDelBackupHook = func(context.Context, string, bool) (string, error) { f.backups++; return "test.zip", f.fail }
	hash, err := users.HashPassword(itdPassword)
	f.must(err)
	f.exec(`UPDATE users SET password_hash = $2, ui_frame = 'new' WHERE id = $1::uuid`, f.boss.ID, hash)
	f.boss, err = f.h.loadPerson(t.Context(), f.boss.ID)
	f.must(err)
	m := chi.NewRouter()
	m.Post("/it/{id}/delete-web", f.h.ITDeleteWeb)
	m.Post("/it/{id}/unmark-web", f.h.ITUnmarkWeb)
	m.Get("/it/{id}", f.h.ITDetail)
	m.Get("/it", f.h.ITPage)
	m.Get("/it/net", f.h.ITNetPage)
	m.Get("/it/loeschungen", f.h.ITDeletionsPage)
	m.Post("/it/loeschungen", f.h.ITDeletionNewWeb)
	m.Get("/it/loeschungen/{did}", f.h.ITDeletionPage)
	m.Post("/it/loeschungen/{did}/start", f.h.ITDeletionStartWeb)
	m.Post("/it/loeschungen/{did}/mark", f.h.ITDeletionMarkWeb)
	m.Post("/it/loeschungen/{did}/stop", f.h.ITDeletionStopWeb)
	m.Post("/it/net/blocked/{bid}/allow", f.h.ITNetAllowWeb)
	f.mux = m
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = f.pool.Exec(ctx, `DELETE FROM it_deletions WHERE user_id = $1::uuid`, f.boss.ID)
		_, _ = f.pool.Exec(ctx, `DELETE FROM it_net_blocked WHERE name LIKE $1`, f.name+"%")
	})
	return f
}

func (f *itdWeb) call(u *users.User, method, path string, form url.Values) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	r.RemoteAddr = "198.51.100.77:40000" // eigene Adresse: die Anmeldebremse zählt falsche Kennwörter anderer Tests mit
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	f.login(r, u)
	ctx := withAdminActor(context.WithValue(r.Context(), "user", u), u.ID, "")
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r.WithContext(ctx))
	return w
}

// preview öffnet die Übersicht und liefert ihre Adresse.
func (f *itdWeb) preview(form url.Values, asset string) string {
	f.t.Helper()
	path := "/it/loeschungen"
	if asset != "" {
		path = "/it/" + asset + "/delete-web"
	}
	w := f.call(f.boss, "POST", path, form)
	if to := w.Header().Get("Location"); w.Code == http.StatusSeeOther && strings.HasPrefix(to, "/it/loeschungen/") {
		return to
	}
	f.t.Fatalf("Übersicht: %d %s", w.Code, w.Body.String())
	return ""
}

func (f *itdWeb) confirm(page, what string, form url.Values) *httptest.ResponseRecorder {
	f.t.Helper()
	v := url.Values{"reason": {"Test"}, "password": {itdPassword}}
	maps.Copy(v, form)
	return f.call(f.boss, "POST", page+"/"+what, v)
}

func (f *itdWeb) wait(page string) (state string) {
	f.t.Helper()
	for range 300 {
		state = f.id(`SELECT state FROM it_deletions WHERE id = $1::uuid`, page[strings.LastIndex(page, "/")+1:])
		f.h.itDelMu.Lock()
		busy := f.h.itDelCurrent != ""
		f.h.itDelMu.Unlock()
		if state != "laeuft" && !busy {
			return state
		}
		time.Sleep(50 * time.Millisecond)
	}
	f.t.Fatal("Auftrag endet nicht")
	return state
}

func (f *itdWeb) assets(ids ...string) int {
	f.t.Helper()
	return itCount(f.t, f.pool, `SELECT count(*) FROM it_assets WHERE id = ANY($1::uuid[])`, ids)
}

func (f *itdWeb) row(page, asset string) string {
	return f.id(`SELECT state || ': ' || why FROM it_deletion_assets WHERE deletion_id = $1::uuid AND asset_id = $2::uuid`, page[strings.LastIndex(page, "/")+1:], asset)
}

func TestITDeletionSingle(t *testing.T) {
	f := newITDWeb(t)
	ticket := f.rec("ticket", "weg", f.infraA)
	keep := f.rec("task", "bleibt", f.infraB)
	// Zeit direkt am Gerät: ohne Vorgang, target_kind it_asset
	f.exec(`UPDATE time_entries SET target_kind = 'it_asset', it_asset_id = $2::uuid WHERE id = $1::uuid`, f.book("production", f.asset, 45, f.infraA), f.asset)
	f.exec(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, created_by) VALUES ('it_asset', $1::uuid, 'a.txt', 'it/a.txt', 'text/plain', $2::uuid)`, f.asset, f.creator)
	f.exec(`UPDATE it_assets SET net_source = 'itdtest', net_external_id = $2, net_role = 'device', mac_address = '02:00:00:00:00:01' WHERE id = $1::uuid`, f.asset, f.name)
	sums, stats := f.sums(), f.stats()

	if w := f.call(f.worker, "POST", "/it/"+f.asset+"/delete-web", nil); w.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", w.Code)
	}
	page := f.preview(nil, f.asset)
	if f.assets(f.asset) != 1 {
		t.Fatal("die Übersicht hat schon gelöscht")
	}
	body := f.call(f.boss, "GET", page, nil).Body.String()
	// infraB liegt in einer fremden Abteilung: nur die Anzahl, kein Titel, nichts zu bestätigen
	if !strings.Contains(body, "Vorgänge anderer Abteilungen: 1") || strings.Contains(body, f.name+" bleibt") || strings.Contains(body, "Endgültig löschen") {
		t.Errorf("fremde Abteilung: %s", between(body, `id="idl"`, "</section>"))
	}
	if w := f.confirm(page, "start", nil); w.Code != http.StatusSeeOther || f.wait(page) != "fertig" || f.assets(f.asset) != 1 || !strings.HasPrefix(f.row(page, f.asset), "bleibt") {
		t.Errorf("Löschen trotz fremdem Vorgang: %d %s", w.Code, f.row(page, f.asset))
	}
	if itCount(t, f.pool, `SELECT count(*) FROM tickets WHERE id = $1::uuid`, ticket) != 1 {
		t.Fatal("Vorgang gelöscht, obwohl das Gerät ganz stehen bleibt")
	}
	// Recht jetzt überall: der Vorgang bleibt, nur das Gerät wird gelöst
	f.give(f.boss, "it.admin", "")
	page = f.preview(nil, f.asset)
	body = f.call(f.boss, "GET", page, nil).Body.String()
	for _, s := range []string{f.name + " weg", f.name + " bleibt", "gehört zu einer anderen Anlage", "Endgültig löschen", itDelDue(time.Now()).Format("02.01.2006")} {
		if !strings.Contains(body, s) {
			t.Errorf("Übersicht ohne %q", s)
		}
	}
	for name, c := range map[string]url.Values{"ohne Grund": {"reason": {" "}}, "falsches Kennwort": {"password": {"falsch"}}, "ohne Kennwort": {"password": {""}}} {
		if w := f.confirm(page, "start", c); w.Code != http.StatusUnprocessableEntity || f.assets(f.asset) != 1 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	// Doppelt absenden: genau ein Auftrag
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); f.confirm(page, "start", nil) }()
	}
	wg.Wait()
	if st := f.wait(page); st != "fertig" || f.assets(f.asset) != 0 {
		t.Fatalf("Löschen: %s, %s", st, f.row(page, f.asset))
	}
	if n := itCount(t, f.pool, `SELECT count(*) FROM record_history WHERE ref_type = 'it_asset' AND ref_id = $1::uuid AND action = 'deleted'`, f.asset); n != 1 {
		t.Errorf("%d Einträge im Verlauf", n)
	}
	if itCount(t, f.pool, `SELECT count(*) FROM tasks WHERE id = $1::uuid AND it_asset_id IS NULL AND archived_at IS NULL`, keep) != 1 {
		t.Error("Vorgang der anderen Anlage nicht behalten")
	}
	if n := itCount(t, f.pool, `SELECT count(*) FROM time_entries WHERE ref_id = $1::uuid AND gone_label = $2`, f.asset, f.name); n != 1 {
		t.Error("Zeit am Gerät ohne Vermerk")
	}
	if n := itCount(t, f.pool, `SELECT count(*) FROM attachments WHERE ref_id = $1::uuid`, f.asset); n != 0 {
		t.Error("Datei am Gerät ist noch da")
	}
	if after := f.sums(); !maps.Equal(sums, after) {
		t.Errorf("Summen verändert:\nvorher  %v\nnachher %v", sums, after)
	}
	if f.stats() != stats {
		t.Error("Grafana-Sicht verändert")
	}
	if f.backups != 0 {
		t.Error("Sicherung für ein einzelnes Gerät")
	}
	if body := f.call(f.boss, "GET", page, nil).Body.String(); !strings.Contains(body, "1 von 1") || !strings.Contains(body, "Gelöscht") {
		t.Error("Ergebnis fehlt auf der Seite")
	}
	if body := f.call(f.boss, "GET", "/it/loeschungen", nil).Body.String(); !strings.Contains(body, page) {
		t.Error("Auftrag fehlt im Protokoll")
	}

	// Netzwerksuche: gesperrt, bis jemand wieder zulässt
	store := &netsync.Store{DB: f.pool, SystemUserID: pdhSystemUserID}
	snap := netsync.Snapshot{Devices: []netsync.Device{{ExternalID: f.name, Name: f.name + " neu", MAC: "02:00:00:00:00:01", State: "online"}}}
	apply := func() int {
		_, err := store.Apply(t.Context(), "itdtest", snap, time.Now())
		f.must(err)
		return itCount(t, f.pool, `SELECT count(*) FROM it_assets WHERE net_source = 'itdtest' AND net_external_id = $1`, f.name)
	}
	if apply() != 0 {
		t.Error("die Netzwerksuche hat das gelöschte Gerät wieder angelegt")
	}
	block := f.id(`SELECT id::text FROM it_net_blocked WHERE external_id = $1`, f.name)
	if w := f.call(f.worker, "POST", "/it/net/blocked/"+block+"/allow", nil); w.Code != http.StatusForbidden || apply() != 0 {
		t.Errorf("Zulassen ohne it.netsync: %d", w.Code)
	}
	if body := f.call(f.boss, "GET", "/it/net", nil).Body.String(); !strings.Contains(body, "/it/net/blocked/"+block+"/allow") {
		t.Error("Sperrliste fehlt auf der Seite")
	}
	if w := f.call(f.boss, "POST", "/it/net/blocked/"+block+"/allow", nil); w.Code != http.StatusSeeOther || apply() != 1 {
		t.Errorf("nach „Wieder zulassen“ nicht angelegt: %d", w.Code)
	}
}

func TestITDeletionChangedAndRunning(t *testing.T) {
	f := newITDWeb(t)
	f.rec("ticket", "a", f.infraA)
	page := f.preview(nil, f.asset)
	fresh := f.rec("ticket", "neu", f.infraA) // nach der Übersicht
	f.confirm(page, "start", nil)
	if f.wait(page); f.assets(f.asset) != 1 || !strings.Contains(f.row(page, f.asset), "Seit der Übersicht geändert") {
		t.Errorf("neuer Vorgang nach der Übersicht: %s", f.row(page, f.asset))
	}
	// Arbeit läuft: nichts wird angefasst
	s := f.id(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at) VALUES ($1::uuid, 'ticket', $2::uuid, $3, now()) RETURNING id::text`, f.worker.ID, fresh, f.name)
	page = f.preview(nil, f.asset)
	f.confirm(page, "start", nil)
	if f.wait(page); f.assets(f.asset) != 1 || itCount(t, f.pool, `SELECT count(*) FROM tickets WHERE it_asset_id = $1::uuid`, f.asset) != 2 {
		t.Errorf("laufende Arbeit: %s", f.row(page, f.asset))
	}
	f.exec(`DELETE FROM work_sessions WHERE id = $1::uuid`, s)
	// Recht zwischen Übersicht und Start entzogen
	page = f.preview(nil, f.asset)
	f.exec(`DELETE FROM role_permissions WHERE role_id = (SELECT id FROM roles WHERE key = $1) AND permission_id = (SELECT id FROM permissions WHERE key = 'it.admin')`, string(f.boss.Role))
	f.must(f.rb.Warm(t.Context()))
	if w := f.confirm(page, "start", nil); w.Code != http.StatusForbidden || f.assets(f.asset) != 1 {
		t.Errorf("ohne Recht gestartet: %d", w.Code)
	}
	// … und während des Laufs
	did := page[strings.LastIndex(page, "/")+1:]
	f.must(f.h.itDelClaim(t.Context(), did, f.boss.ID, "x"))
	f.h.itDelRun(t.Context(), did, itDelActor{uid: f.boss.ID, role: string(f.boss.Role)}, nil)
	if f.assets(f.asset) != 1 || !strings.Contains(f.row(page, f.asset), itDelWhyDenied) {
		t.Errorf("Lauf ohne Recht: %s", f.row(page, f.asset))
	}
}

func TestITDeletionAll(t *testing.T) {
	f := newITDWeb(t)
	cat := "itd" + f.sfx
	f.exec(`INSERT INTO it_asset_categories (key, name) VALUES ($1, $1)`, cat)
	defer f.exec(`DELETE FROM it_asset_categories WHERE key = $1`, cat)
	defer f.exec(`UPDATE it_assets SET type = 'server' WHERE type = $1`, cat)
	ids := []string{f.asset}
	for i := range 11 {
		ids = append(ids, f.device(fmt.Sprintf("-%02d", i), f.infraA))
	}
	foreign := f.device("-fremd", f.infraB)
	f.exec(`UPDATE it_assets SET type = $2 WHERE id = ANY($1::uuid[])`, append([]string{foreign}, ids...), cat)
	for i := range 4 {
		f.rec("ticket", fmt.Sprintf("v%d", i), f.infraA)
	}
	page := f.preview(url.Values{"all": {"1"}, "type": {cat}}, "")
	if n := itCount(t, f.pool, `SELECT count(*) FROM it_deletion_assets WHERE deletion_id = $1::uuid`, page[strings.LastIndex(page, "/")+1:]); n != len(ids) {
		t.Fatalf("%d Geräte in der Übersicht statt %d", n, len(ids))
	}
	late := f.device("-spät", f.infraA)
	f.exec(`UPDATE it_assets SET type = $2 WHERE id = $1::uuid`, late, cat)
	for _, n := range []string{"", "11", "13"} {
		if w := f.confirm(page, "start", url.Values{"count": {n}}); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("Anzahl %q: %d", n, w.Code)
		}
	}
	// Ohne Sicherung kein Löschen
	f.fail = errors.New("Platte voll")
	f.confirm(page, "start", url.Values{"count": {"12"}})
	if st := f.wait(page); st != "fehlgeschlagen" || f.assets(ids...) != len(ids) {
		t.Fatalf("Sicherung fehlgeschlagen: %s, %d Geräte", st, f.assets(ids...))
	}
	f.fail = nil
	// Anhalten nach dem zweiten Vorgang
	page = f.preview(url.Values{"ids": ids}, "")
	seen := 0
	restore := itdelete.SetBeforeWrite(func(itdelete.Record) {
		if seen++; seen == 2 {
			f.beside(`UPDATE it_deletions SET stop_requested = true WHERE id = $1::uuid`, page[strings.LastIndex(page, "/")+1:])
		}
	})
	f.confirm(page, "start", nil)
	st := f.wait(page)
	restore()
	if st != "abgebrochen" || f.assets(ids...) != len(ids) || !strings.HasPrefix(f.row(page, f.asset), "teilweise") ||
		itCount(t, f.pool, `SELECT count(*) FROM tickets WHERE it_asset_id = $1::uuid`, f.asset) != 2 {
		t.Fatalf("Anhalten: %s, %s", st, f.row(page, f.asset))
	}
	if n := itCount(t, f.pool, `SELECT count(*) FROM it_deletion_items i JOIN it_deletion_assets a ON a.id = i.deletion_asset_id WHERE a.deletion_id = $1::uuid AND i.done`, page[strings.LastIndex(page, "/")+1:]); n != 2 {
		t.Errorf("%d Vorgänge als erledigt vermerkt", n)
	}
	// Abbruch durch Neustart: „läuft“ ohne Auftrag im Speicher
	page = f.preview(url.Values{"ids": ids}, "")
	f.exec(`UPDATE it_deletions SET state = 'laeuft' WHERE id = $1::uuid`, page[strings.LastIndex(page, "/")+1:])
	if body := f.call(f.boss, "GET", page, nil).Body.String(); !strings.Contains(body, "abgebrochen") || !strings.Contains(body, "Neu prüfen") {
		t.Error("nach dem Neustart nicht auf „abgebrochen“")
	}
	// Rest
	page = f.preview(url.Values{"ids": append([]string{foreign}, ids...)}, "")
	f.backups = 0
	f.confirm(page, "start", nil)
	if st := f.wait(page); st != "fertig" || f.assets(ids...) != 0 || f.assets(foreign, late) != 2 || f.backups != 1 {
		t.Errorf("Rest: %s, noch %d, fremd/spät %d, Sicherungen %d", st, f.assets(ids...), f.assets(foreign, late), f.backups)
	}
}

func TestITDeletionMarks(t *testing.T) {
	f := newITDWeb(t)
	f.exec(`UPDATE it_assets SET status = 'maintenance' WHERE id = $1::uuid`, f.asset)
	f.rec("ticket", "v1", f.infraA)
	now := time.Now()
	at := func(days int) time.Time { return now.AddDate(0, 0, days).Add(time.Duration(days) * time.Minute) } // je Tag etwas mehr als 24 Stunden
	run := func(days int) {
		t.Helper()
		f.must(f.h.runITDeletionMarks(t.Context(), at(days)))
	}
	mark := func() {
		t.Helper()
		page := f.preview(nil, f.asset)
		if w := f.confirm(page, "mark", url.Values{"password": {"falsch"}}); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("Vormerken ohne Kennwort: %d", w.Code)
		}
		if w := f.confirm(page, "mark", nil); w.Code != http.StatusSeeOther {
			t.Fatalf("Vormerken: %d %s", w.Code, w.Body.String())
		}
	}
	got := func(col string) string {
		return f.id(`SELECT COALESCE(`+col+`::text, '') FROM it_deletion_marks WHERE asset_id = $1::uuid`, f.asset)
	}
	told := func(part string) int {
		return itCount(t, f.pool, `SELECT count(*) FROM chat_messages m JOIN chat_members c ON c.conversation_id = m.conversation_id AND c.user_id = $4::uuid
			WHERE m.user_id = $1::uuid AND m.body LIKE '%' || $2 || '%' AND m.body LIKE '%' || $3 || '%'`, pdhSystemUserID, f.name, part, f.boss.ID)
	}
	status := func() string { return f.id(`SELECT status::text FROM it_assets WHERE id = $1::uuid`, f.asset) }

	mark()
	if status() != "retired" || got("due_on") != itDelDay(now.AddDate(0, 0, 30)) {
		t.Fatalf("Status %s, fällig %s", status(), got("due_on"))
	}
	if body := f.call(f.boss, "GET", "/it/"+f.asset, nil).Body.String(); !strings.Contains(body, "Wird frühestens am "+itDelDue(now).Format("02.01.2006")+" gelöscht; Nachweise werden archiviert, gemeinsame Vorgänge bleiben.") {
		t.Error("Kennzeichen am Gerät fehlt")
	}
	// Aufheben: alter Status zurück
	if w := f.call(f.boss, "POST", "/it/"+f.asset+"/unmark-web", nil); w.Code != http.StatusSeeOther || status() != "maintenance" {
		t.Errorf("Aufheben: %d %s", w.Code, status())
	}
	mark()
	run(20)
	if got("told7_on") != "" {
		t.Error("Bescheid zu früh")
	}
	run(23)
	run(23)
	if got("told7_on") == "" || told("wird frühestens am "+itDelDue(now).Format("02.01.2006")+" gelöscht. Nachweise werden archiviert") != 1 {
		t.Errorf("Bescheid 7 Tage vorher: %d", told("wird frühestens am"))
	}
	// Server war am Vortag aus: erst Bescheid, dann einen Tag warten
	run(31)
	if f.assets(f.asset) != 1 || got("told1_on") != itDelDay(at(31)) || told(at(32).In(workLocation).Format("02.01.2006")) != 1 {
		t.Fatal("ohne Bescheid vom Vortag gelöscht oder falsches Datum genannt")
	}
	// neuer Vorgang seit der Vormerkung
	f.rec("ticket", "v2", f.infraA)
	run(32)
	if f.assets(f.asset) != 1 || got("needs_confirm") != "true" || told("neue Vorgänge") != 1 {
		t.Fatalf("neuer Vorgang: %s", got("hold"))
	}
	run(33)
	if f.assets(f.asset) != 1 || told("neue Vorgänge") != 1 {
		t.Error("ohne neue Bestätigung weitergemacht")
	}
	// neu vormerken, Arbeit läuft: einmal melden, am nächsten Tag wieder versuchen
	mark()
	ready := func() { f.markReady(f.asset) }
	ready()
	s := f.id(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at) SELECT $1::uuid, 'ticket', id, $2, now() FROM tickets WHERE it_asset_id = $3::uuid LIMIT 1 RETURNING id::text`, f.worker.ID, f.name, f.asset)
	run(0)
	run(1)
	if f.assets(f.asset) != 1 || got("needs_confirm") != "false" || told("nächste Versuch") != 1 {
		t.Errorf("laufende Arbeit: %s, %d Meldungen", got("hold"), told("nächste Versuch"))
	}
	f.exec(`DELETE FROM work_sessions WHERE id = $1::uuid`, s)
	// ohne Sicherung kein Löschen; am selben Tag kein zweiter Versuch
	ready()
	f.fail, f.backups = errors.New("Platte voll"), 0
	run(0)
	run(0)
	if f.assets(f.asset) != 1 || f.backups != 1 || !strings.Contains(got("hold"), "Sicherung") {
		t.Errorf("Sicherung: %d Versuche, %s", f.backups, got("hold"))
	}
	f.fail = nil
	// Konto gesperrt
	ready()
	f.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, f.boss.ID)
	run(0)
	if f.assets(f.asset) != 1 || got("needs_confirm") != "true" {
		t.Error("mit gesperrtem Konto gelöscht")
	}
	f.exec(`UPDATE users SET active = true WHERE id = $1::uuid`, f.boss.ID)
	// wieder in Betrieb genommen: die Vormerkung ist weg
	mark()
	f.must(f.h.it.UpdateStatus(t.Context(), f.asset, "active"))
	if itCount(t, f.pool, `SELECT count(*) FROM it_deletion_marks WHERE asset_id = $1::uuid`, f.asset) != 0 || status() != "active" {
		t.Error("Vormerkung überlebt „Aktiv“")
	}
	// mitten im Lauf aufgehoben
	mark()
	ready()
	f.h.itDelBackupHook = func(ctx context.Context, _ string, _ bool) (string, error) {
		_, err := f.pool.Exec(ctx, `DELETE FROM it_deletion_marks WHERE asset_id = $1::uuid`, f.asset)
		return "test.zip", err
	}
	run(0)
	if f.assets(f.asset) != 1 || itCount(t, f.pool, `SELECT count(*) FROM tickets WHERE it_asset_id = $1::uuid`, f.asset) != 2 {
		t.Fatal("nach dem Aufheben gelöscht")
	}
	f.h.itDelBackupHook = func(context.Context, string, bool) (string, error) { f.backups++; return "test.zip", nil }
	// und jetzt wirklich
	mark()
	ready()
	f.backups = 0
	before := f.total(f.sums())
	run(0)
	if f.assets(f.asset) != 0 || f.backups != 1 || told("Automatisch gelöscht") != 1 {
		t.Fatalf("automatisches Löschen: %d Geräte, %d Sicherungen, %d Meldungen", f.assets(f.asset), f.backups, told("Automatisch gelöscht"))
	}
	if n := f.total(f.sums()); n != before {
		t.Errorf("%d Minuten nach dem Löschen, vorher %d", n, before)
	}
	if body := f.call(f.boss, "GET", "/it/loeschungen", nil).Body.String(); !strings.Contains(body, "automatisch, vorgemerkt von") {
		t.Error("Protokoll ohne „automatisch, vorgemerkt von“")
	}
}

// give: weiteres Recht für die Rolle.
func (f *itdWeb) give(u *users.User, perm, dept string) {
	f.t.Helper()
	f.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id) SELECT r.id, p.id, NULLIF($3::text, '')::uuid FROM roles r, permissions p WHERE r.key = $1 AND p.key = $2
		ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = EXCLUDED.department_id`, string(u.Role), perm, dept)
	f.must(f.rb.Warm(f.t.Context()))
}

func (f *itdWeb) total(m map[string]int) (n int) {
	for _, v := range m {
		n += v
	}
	return n
}

// Der letzte Schritt kommt mit einer einzigen Verbindung aus und lehnt einen veralteten Stand ab.
func TestITDeleteTxSingleConnection(t *testing.T) {
	f := newITDWeb(t)
	cfg, err := pgxpool.ParseConfig(os.Getenv("PDH_TEST_DSN"))
	f.must(err)
	cfg.MaxConns = 1
	single, err := pgxpool.NewWithConfig(t.Context(), cfg)
	f.must(err)
	defer single.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	stand, err := itdelete.AssetStand(ctx, f.pool, f.asset)
	f.must(err)
	try := func(s itDeleteScope) error {
		return pgx.BeginFunc(ctx, single, func(tx pgx.Tx) error {
			_, err := itDeleteTx(ctx, tx, f.asset, f.boss, s, stand, nil)
			return err
		})
	}
	if err := try(itDeleteScope{infra: f.infraB}); !errors.Is(err, errITDeleteMoved) {
		t.Errorf("veralteter Stand: %v", err)
	}
	depts, infra, err := f.h.recordScopeErr(t.Context(), "it_asset", f.asset)
	f.must(err)
	id := f.rec("ticket", "da", f.infraA)
	var stay *itdelete.Stay
	if err := try(itDeleteScope{depts, infra}); !errors.As(err, &stay) {
		t.Errorf("mit Vorgang gelöscht: %v", err)
	}
	f.exec(`UPDATE tickets SET it_asset_id = NULL WHERE id = $1::uuid`, id)
	if err := try(itDeleteScope{depts, infra}); err != nil || f.assets(f.asset) != 0 {
		t.Errorf("Löschen über eine Verbindung: %v", err)
	}
}

// Vormerkungen aus der Zeit vor dem Update stehen in deletion_requests – der Tageslauf fasst sie nie an.
func TestITDeletionIgnoresOldRequests(t *testing.T) {
	f := newITDWeb(t)
	ticket := f.rec("ticket", "alt", f.infraA)
	f.exec(`INSERT INTO deletion_requests (module, record_id, title, requested_by, requested_at) VALUES ('it_asset', $1::uuid, $2, $3::uuid, now() - interval '90 days')`, f.asset, f.name, f.boss.ID)
	f.exec(`UPDATE it_assets SET status = 'retired' WHERE id = $1::uuid`, f.asset)
	for _, days := range []int{0, 1, 31, 400} {
		f.must(f.h.runITDeletionMarks(t.Context(), time.Now().AddDate(0, 0, days)))
	}
	if f.assets(f.asset) != 1 || itCount(t, f.pool, `SELECT count(*) FROM tickets WHERE id = $1::uuid`, ticket) != 1 ||
		itCount(t, f.pool, `SELECT count(*) FROM deletion_requests WHERE record_id = $1::uuid AND status = 'pending'`, f.asset) != 1 || f.backups != 0 {
		t.Error("alte Vormerkung angefasst")
	}
	f.exec(`UPDATE deletion_requests SET status = 'cancelled' WHERE record_id = $1::uuid`, f.asset)
}

// Der Name des gelöschten Geräts steht an fremden Buchungen nur mit „IT-Assets ansehen“ an der Anlage der Buchung.
func TestITDeletionTimeNote(t *testing.T) {
	f := newITDWeb(t)
	ticket := f.rec("ticket", "zeit", f.infraA)
	page := f.preview(nil, f.asset)
	f.confirm(page, "start", nil)
	if f.wait(page); f.assets(f.asset) != 0 {
		t.Fatal(f.row(page, f.asset))
	}
	entry := f.id(`SELECT id::text FROM time_entries WHERE ref_id = $1::uuid`, ticket)
	other := f.person("vf_itdo", f.role("vf_itdor", map[string]string{"it.view": f.deptB}))
	for _, c := range []struct {
		name string
		u    *users.User
		see  bool
	}{{"Bereichsadministrator", f.boss, true}, {"andere Abteilung", other, false}, {"gebuchte Person", f.worker, true}} {
		e := &timetracking.TimeEntry{ID: entry, UserID: f.worker.ID, RefType: "ticket", RefID: ticket, Gone: f.name, Description: f.name}
		r := httptest.NewRequest("GET", "/time", nil)
		r = r.WithContext(withAdminActor(context.WithValue(r.Context(), "user", c.u), c.u.ID, ""))
		f.h.maskTimeEntries(r, []*timetracking.TimeEntry{e})
		if got := strings.Contains(e.Description+e.Gone, f.name); got != c.see {
			t.Errorf("%s: Name sichtbar %v, erwartet %v (%q)", c.name, got, c.see, e.Description)
		}
	}
}
