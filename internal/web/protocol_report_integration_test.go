//go:build integration

// Wochenbericht Vorgänge und Vorgangsplanung gegen die Datenbank: Sicht je Vorgang,
// Auszug, Recht für das ganze Unternehmen, Zeitplan, Widget und Seiten.
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/protocol"
)

type reportFixture struct {
	*protoEnv
	deptA, deptB, infraA, infraB, faultA, faultB string
	boss, clerk                                  string
}

func newReportFixture(t *testing.T) *reportFixture {
	t.Helper()
	e := newProtoEnv(t)
	f := &reportFixture{protoEnv: e, deptA: e.dept("RepA"), deptB: e.dept("RepB")}
	f.infraA, f.infraB = e.infra("RepAnlageA ", f.deptA, ""), e.infra("RepAnlageB ", f.deptB, "")
	f.boss = e.person("rboss", "", permFormsView, permFormsCreate, permFormsRelease, permFormsAdmin,
		"faults.view", "tickets.view", "maintenance.view", permSetupView, permDowntimeView)
	// darf nur in Abteilung A
	f.clerk = e.person("rclerk", f.deptA)
	for _, p := range []string{permFormsView, permFormsCreate, permFormsRelease, permFormsAdmin, "faults.view"} {
		e.grant(f.clerk, p, f.deptA, true)
	}
	e.warm()
	add := func(title, infra string) string {
		id := e.id(`INSERT INTO faults (title, description, infrastructure_id, created_by, status, detected_at, due_date)
			VALUES ($1, '', $2::uuid, $3::uuid, 'detected', now(), now() + interval '2 days') RETURNING id::text`, title+e.sfx, infra, f.boss)
		t.Cleanup(func() { e.exec(`DELETE FROM faults WHERE id = $1::uuid`, id) })
		return id
	}
	f.faultA, f.faultB = add("Lager heiss ", f.infraA), add("Band steht ", f.infraB)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM protocols WHERE created_by = ANY($1::uuid[]) AND state = 'draft'`, []string{f.boss, f.clerk})
		e.exec(`DELETE FROM doc_schedules WHERE created_by = ANY($1::uuid[])`, []string{f.boss, f.clerk})
	})
	return f
}

func (f *reportFixture) week(scope, id string) reportSel {
	today := listToday()
	monday := today.AddDate(0, 0, -((int(today.Weekday()) + 6) % 7))
	return reportSel{Kind: protocol.KindWeek, Scope: scope, ID: id, From: monday, To: monday.AddDate(0, 0, 6), Types: []string{"fault"}}
}

func (f *reportFixture) get(id string) *protocol.Protocol {
	f.t.Helper()
	p, err := f.h.protoStore().Get(f.ctx, id)
	f.must(err)
	return p
}

func (f *reportFixture) recordIDs(p *protocol.Protocol) []string {
	var out []string
	for _, x := range p.Records {
		out = append(out, x.ID)
	}
	return out
}

func tableText(p *protocol.Protocol, name string) string {
	var b strings.Builder
	for _, row := range p.Data.Tables[name].Rows {
		b.WriteString(row.Group)
		for _, v := range row.Cells {
			b.WriteString(" " + v)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func TestProtocolWeekReportSightIntegration(t *testing.T) {
	f := newReportFixture(t)
	clerk := func() *http.Request { return f.req(f.clerk, "POST", "/", url.Values{}) }
	boss := func() *http.Request { return f.req(f.boss, "POST", "/", url.Values{}) }

	if _, err := f.h.createReportProtocolBy(clerk(), f.week(scopeCompany, "")); err == nil {
		t.Error("ganzes Unternehmen ohne Recht überall erstellt")
	}
	if _, err := f.h.createReportProtocolBy(clerk(), f.week(scopeDepartment, f.deptB)); err == nil {
		t.Error("Bericht für fremde Abteilung erstellt")
	}
	id, err := f.h.createReportProtocolBy(clerk(), f.week(scopeDepartment, f.deptA))
	f.must(err)
	p := f.get(id)
	if got := f.recordIDs(p); !slices.Equal(got, []string{f.faultA}) || p.Partial {
		t.Fatalf("Abteilung A: %v Auszug %v", got, p.Partial)
	}
	if p.State != protocol.StateDraft || p.Kind != protocol.KindWeek || !strings.HasPrefix(p.Number, "WB") {
		t.Errorf("Kopf: %q %q %q", p.State, p.Kind, p.Number)
	}
	if got := tableText(p, "fault"); !strings.Contains(got, "Lager heiss") || strings.Contains(got, "Band steht") {
		t.Errorf("Liste: %q", got)
	}
	if p.Data.Fields["k_new"] != "1" || p.Data.Fields["k_open"] != "1" {
		t.Errorf("Kennzahlen: %v", p.Data.Fields)
	}

	// Bericht der Leitung mit beiden Abteilungen: wer nur A darf, sieht ihn nicht
	full, err := f.h.createReportProtocolBy(boss(), f.week(scopeCompany, ""))
	f.must(err)
	all := f.recordIDs(f.get(full))
	if !slices.Contains(all, f.faultA) || !slices.Contains(all, f.faultB) {
		t.Fatalf("Unternehmen: %v", all)
	}
	if _, err := f.h.protoLoad(clerk(), full); err == nil {
		t.Error("Bericht mit fremden Vorgängen sichtbar")
	}
	if _, err := f.h.protoLoad(clerk(), id); err != nil {
		t.Errorf("eigener Bericht unsichtbar: %v", err)
	}

	// freigeben und neu aufbauen
	f.must(f.h.releaseProtocol(clerk(), id))
	if p := f.get(id); p.State != protocol.StateReleased {
		t.Errorf("Stand: %q", p.State)
	}
	again, err := f.h.protoRebuild(boss(), f.get(full))
	f.must(err)
	if !slices.Contains(f.recordIDs(again), f.faultB) {
		t.Errorf("Neuaufbau: %v", f.recordIDs(again))
	}
}

// Recht zum Erstellen überall, Störungen aber nur in A: der Bericht ist ein Auszug.
func TestProtocolWeekReportPartialIntegration(t *testing.T) {
	f := newReportFixture(t)
	half := f.person("rhalf", "", permFormsView, permFormsCreate)
	f.grant(half, "faults.view", f.deptA, true)
	f.warm()
	t.Cleanup(func() { f.exec(`DELETE FROM protocols WHERE created_by = $1::uuid`, half) })
	id, err := f.h.createReportProtocolBy(f.req(half, "POST", "/", url.Values{}), f.week(scopeCompany, ""))
	f.must(err)
	p := f.get(id)
	got := f.recordIDs(p)
	if !p.Partial || !slices.Contains(got, f.faultA) || slices.Contains(got, f.faultB) {
		t.Fatalf("Auszug %v: %v", p.Partial, got)
	}
	if strings.Contains(tableText(p, "fault")+tableText(p, "top"), "RepAnlageB") {
		t.Error("fremde Anlage im Bericht")
	}
}

func TestProtocolPlanningIntegration(t *testing.T) {
	f := newReportFixture(t)
	today := listToday()
	taskID := f.id(`INSERT INTO tasks (title, infrastructure_id, created_by, status, due_date)
		VALUES ($1, $2::uuid, $3::uuid, 'open', $4::date + 2) RETURNING id::text`, "Riemen wechseln "+f.sfx, f.infraA, f.boss, today.Format("2006-01-02"))
	t.Cleanup(func() { f.exec(`DELETE FROM tasks WHERE id = $1::uuid`, taskID) })
	sel := reportSel{Kind: protocol.KindPlanning, Scope: scopeInfra, ID: f.infraA, From: today, To: today.AddDate(0, 0, 7), Types: []string{"task", "fault"}}
	past := sel
	past.From, past.To = today.AddDate(0, 0, -14), today.AddDate(0, 0, -7)
	if _, err := f.h.createReportProtocolBy(f.req(f.boss, "POST", "/", url.Values{}), past); err == nil {
		t.Error("Planung für die Vergangenheit erstellt")
	}
	id, err := f.h.createReportProtocolBy(f.req(f.boss, "POST", "/", url.Values{}), sel)
	f.must(err)
	p := f.get(id)
	for _, name := range []string{"days", "unassigned"} {
		if got := tableText(p, name); !strings.Contains(got, "Riemen wechseln") {
			t.Errorf("%s: %q", name, got)
		}
	}
	if !strings.HasPrefix(p.Number, "VP") || strings.Contains(tableText(p, "days"), "Band steht") {
		t.Errorf("Nummer %q, Tage %q", p.Number, tableText(p, "days"))
	}
}

func TestProtocolReportScheduleIntegration(t *testing.T) {
	f := newReportFixture(t)
	save := func(uid string, form url.Values) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		f.h.ProtocolScheduleSave(rec, f.req(uid, "POST", "/protocols/zeitplan", form))
		return rec
	}
	form := func(subject, period string) url.Values {
		return url.Values{"name": {"Woche " + f.sfx}, "active": {"1"}, "art": {"week"}, "subject": {subject},
			"department": {f.deptA}, "week_type": {"fault"}, "frequency": {"daily"}, "at_time": {"00:00"}, "period": {period}}
	}
	rules := func() int { return f.count(`SELECT count(*) FROM doc_schedules WHERE name = $1`, "Woche "+f.sfx) }
	save(f.boss, form("department", protocol.PeriodNextWeek))
	save(f.clerk, form("company", protocol.PeriodWeek))
	if rules() != 0 {
		t.Fatal("unzulässige Regel gespeichert")
	}
	if rec := save(f.clerk, form("department", protocol.PeriodWeek)); rec.Code != http.StatusSeeOther {
		t.Fatalf("Regel speichern: %d %s", rec.Code, rec.Body.String())
	}
	rule := f.id(`SELECT id::text FROM doc_schedules WHERE name = $1`, "Woche "+f.sfx)
	// Störung in die Vorwoche legen
	f.exec(`UPDATE faults SET detected_at = now() - interval '7 days', created_at = now() - interval '7 days' WHERE id = ANY($1::uuid[])`,
		[]string{f.faultA, f.faultB})
	f.exec(`UPDATE doc_schedules SET last_slot = now() - interval '3 days' WHERE id = $1::uuid`, rule)
	f.must(f.h.runProtocolSchedule(f.ctx, rule, time.Now()))
	made := f.count(`SELECT count(*) FROM protocols WHERE rule_id = $1::uuid`, rule)
	if made != 1 {
		t.Fatalf("Protokolle: %d (%s)", made, f.id(`SELECT last_result || ' ' || last_error FROM doc_schedules WHERE id = $1::uuid`, rule))
	}
	p := f.get(f.id(`SELECT id::text FROM protocols WHERE rule_id = $1::uuid`, rule))
	if got := f.recordIDs(p); !slices.Equal(got, []string{f.faultA}) || p.Kind != protocol.KindWeek {
		t.Errorf("Inhalt: %q %v", p.Kind, got)
	}
	// derselbe Zeitraum: kein zweites Protokoll
	f.exec(`UPDATE doc_schedules SET last_slot = now() - interval '3 days' WHERE id = $1::uuid`, rule)
	f.must(f.h.runProtocolSchedule(f.ctx, rule, time.Now()))
	if n := f.count(`SELECT count(*) FROM protocols WHERE rule_id = $1::uuid`, rule); n != 1 {
		t.Errorf("nach zweitem Lauf: %d", n)
	}
}

func TestProtocolReportWidgetAndPagesIntegration(t *testing.T) {
	f := newReportFixture(t)
	id, err := f.h.createReportProtocolBy(f.req(f.boss, "POST", "/", url.Values{}), f.week(scopeCompany, ""))
	f.must(err)
	number := f.get(id).Number
	titles := func(uid string) string {
		v, err := loadListProtocols(f.h, f.req(uid, "GET", "/", nil).Context(), uid, WidgetInstance{}, nil)
		f.must(err)
		var b strings.Builder
		for _, it := range v.([]listItem) {
			b.WriteString(it.URL + "\n")
		}
		return b.String()
	}
	if !strings.Contains(titles(f.boss), id) {
		t.Errorf("Widget ohne Entwurf: %q", titles(f.boss))
	}
	if strings.Contains(titles(f.clerk), id) {
		t.Error("Widget zeigt fremden Bericht")
	}
	nobody := f.person("rnix", "")
	f.warm()
	if got := titles(nobody); got != "" {
		t.Errorf("Widget ohne Recht: %q", got)
	}

	f.must(os.Chdir(f.cwd + "/../..")) // render liest web/templates relativ zum Arbeitsordner
	router := chi.NewRouter()
	router.Get("/protocols", f.h.ProtocolList)
	router.Get("/protocols/new", f.h.ProtocolNew)
	router.Get("/protocols/automatik", f.h.ProtocolAutomatik)
	router.Get("/protocols/zeitplan", f.h.ProtocolSchedules)
	router.Get("/protocols/trigger", f.h.ProtocolTriggers)
	router.Get("/protocols/{id}", f.h.ProtocolDetail)
	router.Get("/protocols/{id}/pdf", f.h.ProtocolPDF)
	page := func(path string) string {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, f.req(f.boss, "GET", path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	for i, frame := range []string{"new", "classic"} {
		f.exec(`UPDATE users SET ui_frame = $2 WHERE id = $1::uuid`, f.boss, frame)
		for path, want := range map[string]string{
			"/protocols":                  number,
			"/protocols/new?art=week":     `name="woche"`,
			"/protocols/new?art=planning": `name="range"`,
			"/protocols/automatik":        `name="users_week"`,
			"/protocols/zeitplan":         `name="week_type"`,
			"/protocols/trigger":          `value="week"`,
			"/protocols/" + id:            number,
		} {
			// neue Arten nur im neuen Rahmen anlegbar; vorhandene Berichte bleiben in beiden lesbar
			gated := strings.HasPrefix(want, "name=") || strings.HasPrefix(want, "value=")
			if got := strings.Contains(page(path), want); got != (i == 0 || !gated) {
				t.Errorf("%s %s: %s vorhanden = %v", frame, path, want, got)
			}
		}
		if pdf := page("/protocols/" + id + "/pdf"); !strings.HasPrefix(pdf, "%PDF") {
			t.Errorf("%s: kein PDF (%s)", frame, strconv.Quote(pdf[:min(len(pdf), 60)]))
		}
	}
}
