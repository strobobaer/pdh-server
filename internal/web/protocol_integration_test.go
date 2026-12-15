//go:build integration

// Protokollierung gegen die Datenbank: Automatik beim Wartungsabschluss, Freigeben
// (auch gleichzeitig), Sicht auf Zeitprotokolle, Versand, Zeitplan, Trigger, Seiten.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Protocol ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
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
		_, _ = pool.Exec(bg, `DELETE FROM protocol_schedules WHERE name LIKE '%' || $1`, base.sfx)
		_, _ = pool.Exec(bg, `DELETE FROM protocol_triggers WHERE name LIKE '%' || $1`, base.sfx)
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
	tech := e.person("ptech", "", "protocols.view", "protocols.create", "protocols.release", "protocols.send", "protocols.admin", "maintenance.view")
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
	if n := e.count(`SELECT count(*) FROM protocol_events WHERE task_id = $1::uuid`, taskID); n < 2 {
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
}

func TestProtocolAutomationOffIntegration(t *testing.T) {
	e := newProtoEnv(t)
	tech := e.person("poff", "", "maintenance.view", "protocols.create")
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
	all := []string{"protocols.view", "protocols.create", "protocols.release", "protocols.send", "protocols.admin"}
	boss := e.person("pzeitboss", depA, append(all, "timetracking.view_all")...)
	viewer := e.person("pzeitv", depA)
	for _, p := range []string{"protocols.view", "protocols.create", "timetracking.view_all"} {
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
	rule := e.id(`SELECT id::text FROM protocol_schedules WHERE name = $1`, "Tag "+e.sfx)
	made := func() int { return e.count(`SELECT count(*) FROM protocols WHERE rule_id = $1::uuid`, rule) }
	e.must(e.h.runProtocolSchedule(e.ctx, rule, time.Now()))
	if made() != 0 {
		t.Fatal("vergangener Termin nachgeholt")
	}
	e.exec(`UPDATE protocol_schedules SET last_slot = now() - interval '3 days' WHERE id = $1::uuid`, rule)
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
	e.exec(`UPDATE protocol_schedules SET last_slot = now() - interval '3 days' WHERE id = $1::uuid`, rule)
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, boss)
	e.h.runProtocolSchedules(e.ctx, time.Now())
	if made() != 1 {
		t.Fatal("Regel einer deaktivierten Person gelaufen")
	}
	if msg := e.id(`SELECT last_error FROM protocol_schedules WHERE id = $1::uuid`, rule); !strings.Contains(msg, "deaktiviert") {
		t.Errorf("Meldung: %q", msg)
	}
}

// Seiten rendern in beiden Rahmen ohne Vorlagenfehler.
func TestProtocolPagesRenderIntegration(t *testing.T) {
	e := newProtoEnv(t)
	perms := []string{"protocols.view", "protocols.create", "protocols.release", "protocols.send", "protocols.admin", "maintenance.view"}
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
	// Mehrere drucken: eines direkt als PDF
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, e.req(admin, "POST", "/protocols/bulk", url.Values{"action": {"print"}, "id": {p.ID}}))
	if rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), "%PDF") {
		t.Errorf("Drucken: %d", rec.Code)
	}
}
