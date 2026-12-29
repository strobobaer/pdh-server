//go:build integration

// Protokollierung gegen die Datenbank: Automatik beim Wartungsabschluss, Freigeben
// (auch gleichzeitig), Sicht auf Zeitprotokolle, Versand, Zeitplan, Trigger, Seiten.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Protocol ./internal/web/
package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/protocol"
	"pdh/pkg/config"
	"pdh/pkg/database"
)

type protoEnv struct {
	*atEnv
	h     *Handler
	cwd   string
	mu    sync.Mutex
	mails [][]byte
	to    [][]string
}

func newProtoEnv(t *testing.T) *protoEnv {
	t.Helper()
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	base := &atEnv{t: t, ctx: ctx, pool: pool, sfx: strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")}
	base.must(database.RunMigrations(ctx, pool, "../../migrations"))
	base.rb = rbac.NewService(rbac.NewRepository(pool))
	tmpl := loadTestTemplates(t)
	e := &protoEnv{atEnv: base}
	e.h = &Handler{db: pool, rbac: base.rb, users: users.NewService(users.NewRepository(pool), "test-secret", 1),
		maint: maintenance.NewService(maintenance.NewRepository(pool)), jwtSecret: "test-secret", tmpl: tmpl,
		infra: infrastructure.NewService(infrastructure.NewRepository(pool))}
	e.h.ConfigureMail(config.MailConfig{Transport: "smtp", Host: "smtp.invalid", From: "pdh@firma.de"})
	e.h.mailRawSMTPFn = func(_ string, to []string, raw []byte) error {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.mails, e.to = append(e.mails, raw), append(e.to, to)
		return nil
	}
	// Anhänge landen unter uploads/ im Arbeitsverzeichnis
	cwd, _ := os.Getwd()
	e.cwd = cwd
	base.must(os.Chdir(t.TempDir()))
	t.Cleanup(func() { _ = os.Chdir(cwd) })
	// Regeln dieses Laufs verschwinden wieder, damit sie spätere Läufe nicht stören
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM doc_schedules WHERE name LIKE '%' || $1`, base.sfx)
		_, _ = pool.Exec(bg, `DELETE FROM doc_triggers WHERE name LIKE '%' || $1`, base.sfx)
	})
	return e
}

func (e *protoEnv) person(name, dept string, perms ...string) string {
	e.t.Helper()
	uid := e.user(name, "ptest", false)
	e.exec(`UPDATE users SET email = username || '@firma.de', department_id = NULLIF($2,'')::uuid WHERE id = $1::uuid`, uid, dept)
	for _, p := range perms {
		e.grant(uid, p, "", true)
	}
	return uid
}

func (e *protoEnv) req(uid, method, target string, form url.Values) *http.Request {
	e.t.Helper()
	u, err := e.h.userByID(e.ctx, uid)
	e.must(err)
	var r *http.Request
	if form != nil {
		r = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	return r.WithContext(context.WithValue(r.Context(), "user", u))
}

// task legt einen abgeschlossenen Wartungsauftrag an einer eigenen Anlage an.
func (e *protoEnv) task(by string) (taskID, infraID string) {
	e.t.Helper()
	infraID = e.infra("Presse ", "", "")
	planID, err := e.h.maint.CreatePlan(e.ctx, &maintenance.PlanInput{Name: "Plan " + e.sfx, Type: "inspection", InfrastructureID: infraID,
		IntervalUnit: maintenance.UnitMonth, IntervalCount: 1, NextDueAt: time.Now().Format("2006-01-02")}, by)
	e.must(err)
	taskID = e.id(`SELECT id::text FROM maintenance_tasks WHERE plan_id = $1::uuid LIMIT 1`, planID)
	e.exec(`UPDATE maintenance_tasks SET status = 'done', completed_at = now() WHERE id = $1::uuid`, taskID)
	return taskID, infraID
}

func (e *protoEnv) protocols(taskID string) []*protocol.Protocol {
	e.t.Helper()
	list, err := e.h.protoStore().List(e.ctx, protocol.Filter{TaskID: taskID})
	e.must(err)
	return list
}

func (e *protoEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

func (e *protoEnv) pdfs(refType, refID string) []string {
	e.t.Helper()
	rows, err := e.pool.Query(e.ctx, `SELECT id::text FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid AND mimetype = 'application/pdf'`, refType, refID)
	e.must(err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		e.must(rows.Scan(&id))
		out = append(out, id)
	}
	return out
}

func TestProtocolMaintenanceIntegration(t *testing.T) {
	e := newProtoEnv(t)
	tech := e.person("ptech", "", permFormsView, permFormsCreate, permFormsRelease, permFormsAdmin, "maintenance.view")
	stranger := e.person("pfremd", "")
	e.warm()
	e.setting(settingProtoAutoMaint, "1")
	taskID, infraID := e.task(tech)

	e.h.saveMaintenanceProtocol(e.ctx, taskID, tech)
	list := e.protocols(taskID)
	if len(list) != 1 || list[0].State != protocol.StateDraft {
		t.Fatalf("Entwurf: %+v", list)
	}
	p := list[0]
	if got := e.id(`SELECT COALESCE(completed_by::text,'') FROM maintenance_tasks WHERE id = $1::uuid`, taskID); got != tech {
		t.Errorf("completed_by = %q", got)
	}
	if a, b := e.pdfs("maintenance_task", taskID), e.pdfs("infrastructure", infraID); len(a) != 1 || len(b) != 1 {
		t.Fatalf("Anhänge: %v %v", a, b)
	}
	// erneuter Abschluss mit offenem Entwurf: derselbe Eintrag, nichts doppelt
	e.h.saveMaintenanceProtocol(e.ctx, taskID, tech)
	if n := len(e.protocols(taskID)); n != 1 {
		t.Fatalf("nach zweitem Abschluss %d Protokolle", n)
	}
	if a := e.pdfs("maintenance_task", taskID); len(a) != 1 {
		t.Fatalf("Anhänge am Auftrag: %d", len(a))
	}

	r := e.req(tech, "GET", "/protocols", nil)
	if _, err := e.h.protoLoad(e.req(stranger, "GET", "/", nil), p.ID); err == nil {
		t.Error("ohne Recht sichtbar")
	}
	if err := e.h.sendProtocolBy(r, p.ID, nil, []string{"a@firma.de"}); err == nil {
		t.Error("Entwurf verschickt")
	}

	// gleichzeitiges Freigeben: genau einmal
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = e.h.releaseProtocol(e.req(tech, "POST", "/", url.Values{}), p.ID)
		}()
	}
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("gleichzeitig freigegeben: %v / %v", errs[0], errs[1])
	}
	p, err := e.h.protoStore().Get(e.ctx, p.ID)
	e.must(err)
	if p.State != protocol.StateReleased || !p.SelfReleased {
		t.Fatalf("Stand %q selbst %v", p.State, p.SelfReleased)
	}
	released := e.pdfs("maintenance_task", taskID)
	if len(released) != 1 || len(e.pdfs("infrastructure", infraID)) != 1 {
		t.Fatalf("Anhänge nach Freigabe: %v", released)
	}
	if err := e.h.deleteProtocol(r, p.ID); err == nil {
		t.Error("freigegebenes Protokoll gelöscht")
	}
	if n := e.count(`SELECT count(*) FROM doc_events WHERE task_id = $1::uuid`, taskID); n < 2 {
		t.Errorf("Ereignisse: %d", n)
	}

	// Versand mit PDF im Anhang
	if err := e.h.sendProtocolBy(r, p.ID, []string{tech}, []string{"a@firma.de, b@firma.de"}); err != nil {
		t.Fatal(err)
	}
	if len(e.mails) != 1 || len(e.to[0]) != 3 || !strings.Contains(string(e.mails[0]), "application/pdf") {
		t.Fatalf("Mails: %d %v", len(e.mails), e.to)
	}
	sends, err := e.h.protoStore().Sends(e.ctx, p.ID)
	e.must(err)
	if len(sends) != 1 || sends[0].State != "sent" {
		t.Fatalf("Versandverlauf: %+v", sends)
	}

	// erneuter Abschluss nach Freigabe: neue Fassung, das freigegebene PDF bleibt liegen
	e.h.saveMaintenanceProtocol(e.ctx, taskID, tech)
	list = e.protocols(taskID)
	if len(list) != 2 {
		t.Fatalf("Fassungen: %d", len(list))
	}
	for _, x := range list {
		if x.State == protocol.StateDraft && (x.Version != 2 || x.Number != p.Number) {
			t.Errorf("neue Fassung: %s / %d", x.Number, x.Version)
		}
	}
	after := e.pdfs("maintenance_task", taskID)
	if len(after) != 1 || after[0] != released[0] {
		t.Errorf("Anhang des freigegebenen ersetzt: %v -> %v", released, after)
	}

	// Fassung 2 freigegeben; eine verspätete Veröffentlichung von Fassung 1 verdrängt sie nicht
	for _, x := range list {
		if x.State == protocol.StateDraft {
			e.must(e.h.releaseProtocol(e.req(tech, "POST", "/", url.Values{}), x.ID))
		}
	}
	second := e.pdfs("maintenance_task", taskID)
	_, data, err := e.h.protoStore().PDF(e.ctx, p.ID)
	e.must(err)
	e.h.protoPublishReleased(e.ctx, p, data, tech)
	if again := e.pdfs("maintenance_task", taskID); len(second) != 1 || len(again) != 1 || again[0] != second[0] {
		t.Errorf("alte Fassung verdrängt die neue: %v -> %v", second, again)
	}
}

func TestProtocolAutomationOffIntegration(t *testing.T) {
	e := newProtoEnv(t)
	tech := e.person("poff", "", "maintenance.view", permFormsCreate)
	e.warm()
	e.setting(settingProtoAutoMaint, "0")
	taskID, infraID := e.task(tech)
	e.h.saveMaintenanceProtocol(e.ctx, taskID, tech)
	if n := len(e.protocols(taskID)); n != 0 {
		t.Fatalf("Protokoll trotz abgeschalteter Automatik: %d", n)
	}
	if a := e.pdfs("infrastructure", infraID); len(a) != 0 {
		t.Fatalf("PDF trotz abgeschalteter Automatik: %d", len(a))
	}
}

func TestProtocolTimeSightAndRulesIntegration(t *testing.T) {
	e := newProtoEnv(t)
	depA, depB := e.dept("ProtoA "), e.dept("ProtoB ")
	pa, pb := e.person("pzeita", depA), e.person("pzeitb", depB)
	all := []string{permFormsView, permFormsCreate, permFormsRelease, permFormsAdmin}
	boss := e.person("pzeitboss", depA, append(all, "timetracking.view_all")...)
	viewer := e.person("pzeitv", depA)
	for _, p := range []string{permFormsView, permFormsCreate, "timetracking.view_all"} {
		e.grant(viewer, p, depA, true)
	}
	e.warm()
	group := e.id(`INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, "PGruppe "+e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM user_groups WHERE id = $1::uuid`, group) })
	e.exec(`INSERT INTO user_group_members (group_id, user_id) VALUES ($1::uuid, $2::uuid), ($1::uuid, $3::uuid)`, group, pa, pb)
	for _, uid := range []string{pa, pb} {
		e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min)
			VALUES ($1::uuid, 'fault', pdh_uuid_v7(), 'Arbeit', date_trunc('day', now()) - interval '1 day' + interval '8 hours',
				date_trunc('day', now()) - interval '1 day' + interval '9 hours', 60)`, uid)
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE user_id = $1::uuid`, uid)
		})
	}
	today := listToday()
	sel := timeSel{Subject: "group", ID: group, From: today.AddDate(0, 0, -1), To: today.AddDate(0, 0, -1)}

	// nur Abteilung A sichtbar: Auszug; fremde Abteilung direkt: nichts
	id, err := e.h.createTimeProtocolBy(e.req(viewer, "POST", "/", url.Values{}), sel)
	e.must(err)
	part, err := e.h.protoStore().Get(e.ctx, id)
	e.must(err)
	if !part.Partial || len(part.Persons) != 1 || part.Persons[0] != pa {
		t.Fatalf("Auszug: partial=%v personen=%v", part.Partial, part.Persons)
	}
	if _, err := e.h.createTimeProtocolBy(e.req(viewer, "POST", "/", url.Values{}), timeSel{Subject: "person", ID: pb, From: sel.From, To: sel.To}); err == nil {
		t.Error("fremde Zeiten protokolliert")
	}
	// eigene Sicht ohne alles: eigene Zeiten dürfen angesehen werden, fremde nicht
	full, err := e.h.createTimeProtocolBy(e.req(boss, "POST", "/", url.Values{}), sel)
	e.must(err)
	if _, err := e.h.protoLoad(e.req(viewer, "GET", "/", nil), full); err == nil {
		t.Error("Protokoll über zwei Abteilungen mit Recht in einer sichtbar")
	}
	if _, err := e.h.protoLoad(e.req(pb, "GET", "/", nil), full); err == nil {
		t.Error("Protokoll mit fremden Zeiten für Mitarbeiter sichtbar")
	}
	// Vorgesetzte dürfen freigeben – auch ohne Protokollrecht
	e.exec(`UPDATE users SET manager_id = $2::uuid WHERE id = $1::uuid`, pa, pb)
	p, err := e.h.protoStore().Get(e.ctx, id)
	e.must(err)
	if !e.h.protoResponsible(e.ctx, p, pb) {
		t.Error("Vorgesetzte nicht verantwortlich")
	}
	// System- und Terminalsitzung: nie freigeben
	sys := e.req(boss, "POST", "/", url.Values{})
	sys.AddCookie(&http.Cookie{Name: "pdh_return_token", Value: "x"})
	if err := e.h.releaseProtocol(sys, full); err == nil {
		t.Error("übernommene Sitzung gibt frei")
	}
	// laufende Buchung sperrt die Freigabe
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at) VALUES ($1::uuid, 'fault', pdh_uuid_v7(), date_trunc('day', now()) - interval '4 hours')`, pa)
	if err := e.h.releaseProtocol(e.req(boss, "POST", "/", url.Values{}), full); err == nil {
		t.Error("Freigabe trotz laufender Buchung")
	}
	e.exec(`DELETE FROM time_entries WHERE user_id = $1::uuid AND ended_at IS NULL`, pa)
	e.must(e.h.releaseProtocol(e.req(boss, "POST", "/", url.Values{}), full))

	// Trigger „freigegeben → senden“: genau einmal, auch bei zwei Läufen
	rec := httptest.NewRecorder()
	e.h.ProtocolTriggerSave(rec, e.req(boss, "POST", "/protocols/trigger", url.Values{"name": {"Senden " + e.sfx}, "active": {"1"},
		"event": {eventReleased}, "kind": {"time"}, "addresses": {"ziel" + e.sfx + "@firma.de"}}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("Trigger speichern: %d %s", rec.Code, rec.Body.String())
	}
	second, err := e.h.createTimeProtocolBy(e.req(boss, "POST", "/", url.Values{}), sel)
	e.must(err)
	e.must(e.h.releaseProtocol(e.req(boss, "POST", "/", url.Values{}), second))
	e.h.runProtocolEvents(e.ctx)
	e.h.runProtocolEvents(e.ctx)
	mine := 0
	for _, to := range e.to {
		if len(to) == 1 && to[0] == "ziel"+e.sfx+"@firma.de" {
			mine++
		}
	}
	if mine != 1 {
		t.Fatalf("Trigger-Versand: %d Mails", mine)
	}

	// Zeitplan: kein Nachholen, gleichzeitige Läufe erzeugen ein Protokoll
	rec = httptest.NewRecorder()
	e.h.ProtocolScheduleSave(rec, e.req(boss, "POST", "/protocols/zeitplan", url.Values{"name": {"Tag " + e.sfx}, "active": {"1"},
		"subject": {"group"}, "group": {group}, "frequency": {"daily"}, "at_time": {"00:00"}, "period": {"prev_day"}}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("Regel speichern: %d %s", rec.Code, rec.Body.String())
	}
	rule := e.id(`SELECT id::text FROM doc_schedules WHERE name = $1`, "Tag "+e.sfx)
	made := func() int { return e.count(`SELECT count(*) FROM protocols WHERE rule_id = $1::uuid`, rule) }
	e.must(e.h.runProtocolSchedule(e.ctx, rule, time.Now()))
	if made() != 0 {
		t.Fatal("vergangener Termin nachgeholt")
	}
	e.exec(`UPDATE doc_schedules SET last_slot = now() - interval '3 days' WHERE id = $1::uuid`, rule)
	// Mirror und Wartung: nichts
	e.h.mirror = MirrorInfo{On: true}
	e.h.protoTick(e.ctx)
	e.h.mirror = MirrorInfo{}
	if made() != 0 {
		t.Fatal("Zeitplan am Spiegel gelaufen")
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := e.h.runProtocolSchedule(e.ctx, rule, time.Now()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	e.must(e.h.runProtocolSchedule(e.ctx, rule, time.Now()))
	if made() != 1 {
		t.Fatalf("Zeitplan erzeugte %d Protokolle", made())
	}
	// deaktivierte Person: Regel ruht mit Meldung
	e.exec(`UPDATE doc_schedules SET last_slot = now() - interval '3 days' WHERE id = $1::uuid`, rule)
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, boss)
	e.h.runProtocolSchedules(e.ctx, time.Now())
	if made() != 1 {
		t.Fatal("Regel einer deaktivierten Person gelaufen")
	}
	if msg := e.id(`SELECT last_error FROM doc_schedules WHERE id = $1::uuid`, rule); !strings.Contains(msg, "deaktiviert") {
		t.Errorf("Meldung: %q", msg)
	}
}

// released legt ein freigegebenes Wartungsprotokoll an.
func (e *protoEnv) released(uid string) (*protocol.Protocol, string) {
	e.t.Helper()
	taskID, _ := e.task(uid)
	e.h.saveMaintenanceProtocol(e.ctx, taskID, uid)
	id := e.protocols(taskID)[0].ID
	e.must(e.h.releaseProtocol(e.req(uid, "POST", "/", url.Values{}), id))
	p, err := e.h.protoStore().Get(e.ctx, id)
	e.must(err)
	return p, taskID
}

func (e *protoEnv) trigger(uid string, form url.Values) int {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.h.ProtocolTriggerSave(rec, e.req(uid, "POST", "/protocols/trigger", form))
	return rec.Code
}

func (e *protoEnv) mailsTo(addr string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, to := range e.to {
		for _, a := range to {
			if strings.EqualFold(a, addr) {
				n++
			}
		}
	}
	return n
}

// quiet: Regeln und offene Ereignisse früherer Läufe stören die Zählungen nicht.
func (e *protoEnv) quiet() {
	e.exec(`UPDATE doc_triggers SET active = false`)
	e.exec(`UPDATE doc_events SET done_at = now() WHERE done_at IS NULL`)
}

var protoAllPerms = []string{permFormsView, permFormsCreate, permFormsRelease, permFormsAdmin, "maintenance.view"}

// Senden: höchstens einmal – unklares Ergebnis wird nie wiederholt, parallele und
// doppelte Aufträge ergeben eine Mail, Trigger nur mit Senderecht.
func TestProtocolSendOnceIntegration(t *testing.T) {
	e := newProtoEnv(t)
	boss := e.person("psboss", "", protoAllPerms...)
	nosend := e.person("psohne", "", permFormsView, permFormsAdmin, "maintenance.view")
	e.grant(nosend, "forms.create", "", false) // Verbot gilt auch gegen den Bereichsadministrator
	e.warm()
	e.quiet()
	e.setting(settingProtoAutoMaint, "1")

	ziel := "einmal" + e.sfx + "@firma.de"
	form := func(name, addr string) url.Values {
		return url.Values{"name": {name + e.sfx}, "active": {"1"}, "event": {eventReleased}, "addresses": {addr}}
	}
	if code := e.trigger(nosend, form("Ohne ", ziel)); code == http.StatusSeeOther {
		t.Error("Versand-Trigger ohne Senderecht gespeichert")
	}
	e.quiet()
	for _, n := range []string{"A ", "B "} {
		if code := e.trigger(boss, form(n, ziel)); code != http.StatusSeeOther {
			t.Fatalf("Trigger %s: %d", n, code)
		}
	}
	p, _ := e.released(boss)
	e.h.runProtocolEvents(e.ctx)
	if n := e.mailsTo(ziel); n != 1 {
		t.Fatalf("zwei Trigger, gleicher Empfänger: %d Mails", n)
	}

	// Regel einer Person ohne Senderecht: nichts geht raus
	e.exec(`UPDATE doc_triggers SET created_by = $1::uuid WHERE name LIKE '%' || $2`, nosend, e.sfx)
	e.released(boss)
	e.h.runProtocolEvents(e.ctx)
	if n := e.mailsTo(ziel); n != 1 {
		t.Fatalf("Trigger ohne Senderecht: %d Mails", n)
	}
	e.quiet()

	// Regel-Person ohne Protokollsicht bzw. ohne Verwaltung im Geltungsbereich: nichts geht raus
	noview := e.person("pssicht", "", permFormsAdmin, "forms.create", "maintenance.view")
	e.grant(noview, permFormsView, "", false)
	dep := e.dept("ProtoS ")
	partly := e.person("pstlw", dep, permFormsView, "forms.create", "maintenance.view")
	e.grant(partly, permFormsAdmin, dep, true)
	e.warm()
	for i, owner := range []string{noview, partly} {
		addr := "nie" + string(rune('a'+i)) + e.sfx + "@firma.de"
		if code := e.trigger(boss, form("N ", addr)); code != http.StatusSeeOther {
			t.Fatalf("Trigger: %d", code)
		}
		e.exec(`UPDATE doc_triggers SET created_by = $1::uuid WHERE name LIKE '%' || $2 AND active`, owner, e.sfx)
		_, task := e.released(boss)
		if owner == partly { // Anlage in der eigenen Abteilung: die Regel selbst bleibt ungefiltert
			e.exec(`UPDATE infrastructure SET department_id = $2::uuid WHERE id = (SELECT infrastructure_id FROM maintenance_tasks WHERE id = $1::uuid)`, task, dep)
		}
		e.h.runProtocolEvents(e.ctx)
		if n := e.mailsTo(addr); n != 0 {
			t.Errorf("Regel-Person %d: %d Mails", i, n)
		}
		e.quiet()
	}

	// parallele Sendungen von Hand: eine Mail
	ok := e.h.mailRawSMTPFn
	gate := make(chan struct{})
	e.h.mailRawSMTPFn = func(from string, to []string, raw []byte) error {
		<-gate
		return ok(from, to, raw)
	}
	errs := make(chan error, 3)
	for range 3 {
		r := e.req(boss, "POST", "/", url.Values{})
		go func() {
			errs <- e.h.sendProtocolBy(r, p.ID, nil, []string{"parallel" + e.sfx + "@firma.de"})
		}()
	}
	for range 2 { // die abgelehnten kommen zurück, während die erste noch sendet
		select {
		case err := <-errs:
			if err == nil {
				t.Error("parallel zweimal verschickt")
			}
		case <-time.After(5 * time.Second):
			t.Error("paralleler Versand nicht abgewiesen")
		}
	}
	close(gate)
	if err := <-errs; err != nil {
		t.Error(err)
	}
	e.h.mailRawSMTPFn = ok
	if n := e.mailsTo("parallel" + e.sfx + "@firma.de"); n != 1 {
		t.Errorf("parallel: %d Mails", n)
	}

	// Sammelaktion mit doppelter Kennung
	tmp, _ := os.Getwd()
	e.must(os.Chdir(e.cwd + "/../.."))
	e.h.ProtocolBulk(httptest.NewRecorder(), e.req(boss, "POST", "/protocols/bulk", url.Values{"action": {"send"}, "id": {p.ID, strings.ToUpper(p.ID)},
		"addresses": {"doppelt" + e.sfx + "@firma.de"}}))
	e.must(os.Chdir(tmp))
	if n := e.mailsTo("doppelt" + e.sfx + "@firma.de"); n != 1 {
		t.Errorf("doppelte Kennung: %d Mails", n)
	}

	// unklares Ergebnis: vermerkt, der Trigger wiederholt nicht
	if code := e.trigger(boss, form("U ", "unklar"+e.sfx+"@firma.de")); code != http.StatusSeeOther {
		t.Fatalf("Trigger: %d", code)
	}
	attempts := 0
	e.h.mailRawSMTPFn = func(string, []string, []byte) error {
		attempts++
		return &mailUnclearError{errors.New("i/o timeout")}
	}
	p2, _ := e.released(boss)
	e.h.runProtocolEvents(e.ctx)
	e.exec(`UPDATE doc_event_runs SET updated_at = now() - interval '1 hour'`)
	e.h.runProtocolEvents(e.ctx)
	if attempts != 1 {
		t.Errorf("unklarer Versand %d-mal versucht", attempts)
	}
	sends, err := e.h.protoStore().Sends(e.ctx, p2.ID)
	e.must(err)
	if len(sends) != 1 || sends[0].State != "unclear" {
		t.Errorf("Versandverlauf: %+v", sends)
	}
	e.quiet()

	// Wartungssperre bzw. Spiegel mitten im Lauf: danach geht nichts mehr raus
	for _, n := range []string{"s1", "s2"} {
		if code := e.trigger(boss, form(n+" ", n+e.sfx+"@firma.de")); code != http.StatusSeeOther {
			t.Fatalf("Trigger %s: %d", n, code)
		}
	}
	sent := 0
	e.h.mailRawSMTPFn = func(string, []string, []byte) error {
		sent++
		e.h.mirror = MirrorInfo{On: true}
		return nil
	}
	e.released(boss)
	e.h.runProtocolEvents(e.ctx)
	if sent != 1 {
		t.Errorf("nach dem Umschalten weiter verschickt: %d", sent)
	}
	e.h.mirror = MirrorInfo{}
	e.h.runProtocolEvents(e.ctx)
	if sent != 2 {
		t.Errorf("zurückgestellter Versand nicht nachgeholt: %d", sent)
	}
}

// Gelöschte Quelldaten weiten die Sicht nicht aus; Ereignisse bleiben erhalten.
func TestProtocolSourceGoneIntegration(t *testing.T) {
	e := newProtoEnv(t)
	dep := e.dept("ProtoW ")
	tech := e.person("pqtech", "", protoAllPerms...)
	local := e.person("pqlokal", dep, "maintenance.view")
	e.grant(local, permFormsView, dep, true)
	leader := e.person("pqzeit", "", append([]string{"timetracking.view_all"}, protoAllPerms...)...)
	viewer := e.person("pqsicht", dep)
	for _, p := range []string{permFormsView, permFormsCreate, "timetracking.view_all"} {
		e.grant(viewer, p, dep, true)
	}
	mate := e.person("pqkoll", dep)
	e.warm()
	e.quiet()
	e.setting(settingProtoAutoMaint, "1")

	// Entwurf löschen: das Ereignis „Wartung abgeschlossen“ bleibt
	draftTask, _ := e.task(tech)
	e.h.saveMaintenanceProtocol(e.ctx, draftTask, tech)
	e.must(e.h.deleteProtocol(e.req(tech, "POST", "/", url.Values{}), e.protocols(draftTask)[0].ID))
	if n := e.count(`SELECT count(*) FROM doc_events WHERE task_id = $1::uuid AND done_at IS NULL`, draftTask); n != 1 {
		t.Errorf("Ereignis nach dem Löschen des Entwurfs: %d", n)
	}

	p, taskID := e.released(tech)
	e.exec(`DELETE FROM maintenance_tasks WHERE id = $1::uuid`, taskID)
	for _, step := range []string{"Auftrag gelöscht", "Anlage gelöscht"} {
		if _, err := e.h.protoLoad(e.req(local, "GET", "/", nil), p.ID); err == nil {
			t.Errorf("%s: mit Recht nur in einer Abteilung sichtbar", step)
		}
		if _, err := e.h.protoLoad(e.req(tech, "GET", "/", nil), p.ID); err != nil {
			t.Errorf("%s: mit Recht überall unsichtbar: %v", step, err)
		}
		e.exec(`UPDATE protocols SET infrastructure_id = NULL WHERE id = $1::uuid`, p.ID)
	}

	// Zeitprotokoll: Buchung einer Person, die es nicht mehr gibt
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'fault', pdh_uuid_v7(), date_trunc('day', now()) - interval '16 hours', date_trunc('day', now()) - interval '15 hours', 60)`, mate)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE user_id = $1::uuid`, mate) })
	day := listToday().AddDate(0, 0, -1)
	id, err := e.h.createTimeProtocolBy(e.req(leader, "POST", "/", url.Values{}), timeSel{Subject: "person", ID: mate, From: day, To: day})
	e.must(err)
	if _, err := e.h.protoLoad(e.req(viewer, "GET", "/", nil), id); err != nil {
		t.Fatalf("vorher unsichtbar: %v", err)
	}
	e.exec(`UPDATE protocol_entries SET user_id = pdh_uuid_v7() WHERE protocol_id = $1::uuid`, id)
	if _, err := e.h.protoLoad(e.req(viewer, "GET", "/", nil), id); err == nil {
		t.Error("Buchung einer unbekannten Person sichtbar")
	}

	// neu erzeugt zwischen Lesen und Löschen: der neue Stand wird nicht gelöscht
	stale, err := e.h.protoStore().Get(e.ctx, id)
	e.must(err)
	e.exec(`UPDATE protocols SET generated_at = clock_timestamp() WHERE id = $1::uuid`, id)
	if _, _, err := e.h.protoStore().Delete(e.ctx, id, stale.GeneratedAt); err != protocol.ErrNotDraft {
		t.Errorf("veralteter Stand gelöscht: %v", err)
	}
}

// Regeln: Rechte zur Laufzeit und Abteilungsgrenzen.
func TestProtocolRuleRightsIntegration(t *testing.T) {
	e := newProtoEnv(t)
	depA, depB := e.dept("ProtoRA "), e.dept("ProtoRB ")
	admin := e.person("prboss", "", append([]string{"timetracking.view_all"}, protoAllPerms...)...)
	blind := e.person("prblind", "", permFormsRelease) // ohne Wartung ansehen
	local := e.person("prlokal", depA, "maintenance.view")
	e.grant(local, permFormsAdmin, depA, true)
	resp := e.person("prresp", "")
	releaser := e.person("prfrei", "", "maintenance.view", permFormsRelease)
	worker := e.person("prwork", depA)
	e.warm()
	e.quiet()

	// Trigger mit Abteilung A auf einer Anlage der Abteilung B: A allein reicht nicht
	infraB := e.infra("Fremd ", depB, "")
	rule := e.id(`INSERT INTO doc_triggers (name, event, action, infrastructure_id, department_id, created_by)
		VALUES ($1, 'maintenance_completed', 'notify_releasers', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`,
		"Grenze "+e.sfx, infraB, depA, admin)
	if _, _, err := e.h.mayTriggerRule(e.req(local, "POST", "/", url.Values{}), rule); err == nil {
		t.Error("Regel auf fremder Anlage änderbar")
	}

	// Freigeber: Recht in der Abteilung der Anlage oder verantwortlich
	taskID, taskInfra := e.task(admin)
	e.exec(`UPDATE infrastructure SET department_id = $2::uuid WHERE id = $1::uuid`, taskInfra, depA)
	e.exec(`UPDATE maintenance_tasks SET responsible_to = $2::uuid WHERE id = $1::uuid`, taskID, resp)
	got, err := e.h.protoReleasers(e.ctx, taskID)
	e.must(err)
	if !slices.Contains(got, releaser) || !slices.Contains(got, resp) || slices.Contains(got, blind) {
		t.Errorf("Freigeber: %v (berechtigt %s, verantwortlich %s, ohne Sicht %s)", got, releaser, resp, blind)
	}

	// Zeitplan: täglich + Vormonat ergibt ein Protokoll je Monat; Recht entzogen: ruht
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'fault', pdh_uuid_v7(), '2026-03-10 08:00+01', '2026-03-10 09:00+01', 60)`, worker)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE user_id = $1::uuid`, worker) })
	sched := e.id(`INSERT INTO doc_schedules (name, frequency, at_time, period, subject_type, subject_id, created_by, last_slot)
		VALUES ($1, 'daily', '00:00', 'prev_month', 'person', $2::uuid, $3::uuid, '2026-04-01') RETURNING id::text`,
		"Monat "+e.sfx, worker, admin)
	made := func() int { return e.count(`SELECT count(*) FROM protocols WHERE rule_id = $1::uuid`, sched) }
	e.must(e.h.runProtocolSchedule(e.ctx, sched, time.Date(2026, 4, 3, 12, 0, 0, 0, time.Local)))
	e.must(e.h.runProtocolSchedule(e.ctx, sched, time.Date(2026, 4, 4, 12, 0, 0, 0, time.Local)))
	if made() != 1 {
		t.Errorf("gleicher Zeitraum %d-mal", made())
	}
	e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid AND permission_id IN (SELECT id FROM permissions WHERE key = 'forms.admin')`, admin)
	e.warm()
	e.exec(`UPDATE doc_schedules SET period = 'prev_day', last_slot = '2026-03-09' WHERE id = $1::uuid`, sched)
	err = e.h.runProtocolSchedule(e.ctx, sched, time.Date(2026, 3, 11, 12, 0, 0, 0, time.Local))
	if err == nil || made() != 1 {
		t.Errorf("Regel ohne Verwaltungsrecht gelaufen: %v, %d", err, made())
	}
}

// Seiten rendern in beiden Rahmen ohne Vorlagenfehler.
func TestProtocolPagesRenderIntegration(t *testing.T) {
	e := newProtoEnv(t)
	perms := []string{permFormsView, permFormsCreate, permFormsRelease, permFormsAdmin, "maintenance.view"}
	admin := e.person("pseite", "", perms...)
	e.warm()
	e.setting(settingProtoAutoMaint, "1")
	taskID, _ := e.task(admin)
	e.h.saveMaintenanceProtocol(e.ctx, taskID, admin)
	p := e.protocols(taskID)[0]

	e.must(os.Chdir(e.cwd + "/../..")) // render liest web/templates relativ zum Arbeitsordner
	router := chi.NewRouter()
	router.Get("/protocols", e.h.ProtocolList)
	router.Get("/protocols/new", e.h.ProtocolNew)
	router.Get("/protocols/automatik", e.h.ProtocolAutomatik)
	router.Get("/protocols/zeitplan", e.h.ProtocolSchedules)
	router.Get("/protocols/trigger", e.h.ProtocolTriggers)
	router.Get("/protocols/{id}", e.h.ProtocolDetail)
	router.Get("/protocols/{id}/pdf", e.h.ProtocolPDF)
	router.Post("/protocols/bulk", e.h.ProtocolBulk)
	e.h.printRoute(router, "/protocols/druck", e.h.ProtocolBulkPrint)
	for _, frame := range []string{"classic", "new"} {
		e.exec(`UPDATE users SET ui_frame = $2 WHERE id = $1::uuid`, admin, frame)
		for path, want := range map[string]string{
			"/protocols":                  p.Number,
			"/protocols/new":              "task_id",
			"/protocols/new?art=time":     `name="subject"`,
			"/protocols/automatik":        "auto_maintenance",
			"/protocols/zeitplan":         "monthday",
			"/protocols/trigger":          "infrastructure_id",
			"/protocols/" + p.ID:          p.Number,
			"/protocols/" + p.ID + "/pdf": "%PDF",
		} {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, e.req(admin, "GET", path, nil))
			body := rec.Body.String()
			if path == "/protocols/new" && want == "task_id" { // Auftrag hat schon ein Protokoll
				want = p.Number
			}
			if rec.Code != 200 || !strings.Contains(body, want) {
				t.Errorf("%s %s: %d, %q fehlt (%d Zeichen) %.200s", frame, path, rec.Code, want, len(body), body)
			}
			if !strings.Contains(path, "pdf") && !strings.Contains(body, "</html>") {
				t.Errorf("%s %s: Seite unvollständig", frame, path)
			}
			if frame == "new" && !strings.Contains(path, "pdf") && !strings.Contains(body, "Protokollierung") {
				t.Errorf("%s: Reiter Protokollierung fehlt", path)
			}
		}
	}
	// Auswahl drucken: führt in die Vorschau, mehrere in einer Datei oder einzeln als ZIP
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, e.req(admin, "POST", "/protocols/bulk", url.Values{"action": {"print"}, "id": {p.ID}}))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/protocols/druck?id="+p.ID {
		t.Errorf("Drucken: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	task2, _ := e.task(admin)
	e.h.saveMaintenanceProtocol(e.ctx, task2, admin)
	both := "/protocols/druck?id=" + p.ID + "&id=" + e.protocols(task2)[0].ID
	for path, head := range map[string]string{"/protocols/druck?id=" + p.ID: "%PDF", both: "%PDF", both + "&einzeln=1": "PK"} {
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, e.req(admin, "GET", path, nil))
		if rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), head) {
			t.Errorf("%s: %d %.200s", path, rec.Code, rec.Body)
		}
	}
	req := e.req(admin, "GET", both, nil)
	req.Header.Set("Accept", "text/html")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if body := rec.Body.String(); rec.Code != 200 || !strings.Contains(body, "Einzeln speichern (ZIP)") || !strings.Contains(body, "data-pp-save") {
		t.Errorf("Vorschau der Auswahl: %d %.300s", rec.Code, body)
	}
}

// Ansehen darf ein Protokoll, wer es öffnen darf; Drucken, Speichern und Word nur mit „Formulare drucken“. Die Auswahl
// hat eine Obergrenze.
func TestProtocolPrintNeedsRight(t *testing.T) {
	e := newProtoEnv(t)
	admin := e.user("pr-admin", "admin", false)
	reader := e.person("pr-lesen", "", permFormsView, "maintenance.view")
	e.warm()
	e.setting(settingProtoAutoMaint, "1")
	taskID, _ := e.task(admin)
	e.h.saveMaintenanceProtocol(e.ctx, taskID, admin)
	id := e.protocols(taskID)[0].ID
	e.must(os.Chdir(e.cwd + "/../.."))
	router := chi.NewRouter()
	e.h.printRoute(router, "/protocols/{id}/pdf", e.h.ProtocolPDF)
	e.h.printRoute(router, "/protocols/druck", e.h.ProtocolBulkPrint)
	do := func(uid, method, target string, form url.Values) *httptest.ResponseRecorder {
		req := e.req(uid, method, target, form)
		if method == "GET" {
			req.Header.Set("Accept", "text/html")
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	path := "/protocols/" + id + "/pdf"
	for uid, may := range map[string]bool{admin: true, reader: false} {
		w := do(uid, "GET", path, nil)
		html := w.Body.String()
		if w.Code != http.StatusOK || strings.Contains(html, "data-pp-save") != may || strings.Contains(html, "data-pp-print") != may || !strings.Contains(html, "data-pp-cancel") {
			t.Errorf("Vorschau (darf drucken: %v): %d", may, w.Code)
		}
		want := map[bool]int{true: http.StatusOK, false: http.StatusForbidden}[may]
		if w := do(uid, "POST", path+"/drucken", url.Values{"job": {newPrintJob()}, "ziel": {"datei"}, "stand": {standRe.FindStringSubmatch(html)[1]}}); w.Code != want {
			t.Errorf("Speichern (darf: %v): %d %.200s", may, w.Code, w.Body)
		}
		if w := do(uid, "GET", path+"?"+officeParam+"="+officeWord, nil); w.Code != want {
			t.Errorf("Word (darf: %v): %d %.200s", may, w.Code, w.Body)
		}
	}
	// Word und Excel im Menüband: ohne das Recht ausgegraut mit Grund
	for why, off := range map[string]bool{"": false, string(errProtoNoPrint): true} {
		b := &BaseData{Lang: "de", Page: "protocols", Proto: &protoFrame{View: "detail", ID: id, PrintWhy: why}}
		n := 0
		for _, g := range protocolTab(b).Groups {
			for _, it := range g.Items {
				if it.Key == "proto-"+officeWord || it.Key == "proto-"+officeExcel {
					n++
					if (it.Why != "") != off || (it.Href == "") != off {
						t.Errorf("%s (ausgegraut: %v): %+v", it.Key, off, it)
					}
				}
			}
		}
		if n != 2 {
			t.Errorf("%d Tasten für Word und Excel", n)
		}
	}
	old := protoBulkBytes
	defer func() { protoBulkBytes = old }()
	protoBulkBytes = 10
	if w := do(admin, "GET", "/protocols/druck?id="+id, nil); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("zu große Auswahl: %d", w.Code)
	}
}
