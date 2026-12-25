//go:build integration

// Geplanter Stillstand bei Wartung und Aufgabe (planned_stop.go, Migration 468): Zeitraum setzen, Abfrage beim
// Arbeitsbeginn und nach dem Abschluss, kein zweiter offener Stillstand je Anlage, Rechte je Abteilung.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestPlannedStop ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

type psEnv struct {
	*matEnv
	web http.Handler
}

func newPSEnv(t *testing.T) *psEnv {
	e := &psEnv{matEnv: newMatEnv(t)}
	r := chi.NewRouter()
	r.Use(NonCanonicalUUIDPathMiddleware, e.h.PermissionGateMiddleware, e.h.ArchivedWriteGuard)
	e.h.plannedStopRoutes(r.With(e.h.authMiddleware, e.h.DepartmentScopeMiddleware))
	e.web = r
	return e
}

func (e *psEnv) call(uid, method, path string, form url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if uid != "" {
		req.AddCookie(e.cookie(uid))
	}
	w := httptest.NewRecorder()
	e.web.ServeHTTP(w, req)
	return w
}

// ask: offene Fragen als „phase:kennung“.
func (e *psEnv) ask(uid, ref string) []string {
	e.t.Helper()
	path := "/planned-stop/ask"
	if ref != "" {
		path += "?ref=" + url.QueryEscape(ref)
	}
	w := e.call(uid, http.MethodGet, path, nil)
	if w.Code != http.StatusOK {
		e.t.Fatalf("ask: HTTP %d %s", w.Code, w.Body.String())
	}
	var out struct {
		Questions []plannedStopQuestion `json:"questions"`
	}
	e.must(json.Unmarshal(w.Body.Bytes(), &out))
	got := []string{}
	for _, q := range out.Questions {
		got = append(got, q.Phase+":"+q.ID)
	}
	return got
}

func psHas(list []string, want string) bool {
	for _, x := range list {
		if x == want {
			return true
		}
	}
	return false
}

func (e *psEnv) period(uid, kind, id string, hours int) int {
	e.t.Helper()
	from := time.Now().Add(-time.Hour)
	f := url.Values{"on": {"1"}, "from": {from.Format("2006-01-02T15:04")}, "to": {from.Add(time.Duration(hours) * time.Hour).Format("2006-01-02T15:04")}}
	return e.call(uid, http.MethodPost, "/planned-stop/"+kind+"/"+id+"/period", f).Code
}

func (e *psEnv) answer(uid, kind, id, phase, answer string) int {
	e.t.Helper()
	return e.call(uid, http.MethodPost, "/planned-stop/"+kind+"/"+id+"/"+phase, url.Values{"answer": {answer}}).Code
}

// open: offene Stillstände der Anlage; planned = davon geplant.
func (e *psEnv) open(infra string) (n, planned int) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*), count(*) FILTER (WHERE planned) FROM downtimes WHERE infrastructure_id = $1::uuid AND ended_at IS NULL`, infra).Scan(&n, &planned))
	return
}

func (e *psEnv) work(uid, timeRef, id string) {
	e.t.Helper()
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at) VALUES ($1::uuid, $2, $3::uuid, 'Test', now() - interval '5 minutes')`, uid, timeRef, id)
}

func TestPlannedStopFlow(t *testing.T) {
	e := newPSEnv(t)
	for _, k := range []matKind{matKinds[2], matKinds[3]} {
		t.Run(k.typ, func(t *testing.T) {
			e.t = t
			plant := e.plant("PS-"+k.typ+" ", e.dA)
			mod := map[string]string{"task": "tasks", "maintenance": "maintenance"}[k.typ]
			rights := []string{mod + ".view@" + e.dA, mod + ".edit@" + e.dA, "downtime.edit@" + e.dA}
			worker := e.person("psw"+k.typ, rights...)
			other := e.person("pso"+k.typ, rights...)
			noRight := e.person("psn"+k.typ, mod+".view@"+e.dA, mod+".edit@"+e.dA)
			foreign := e.person("psf"+k.typ, mod+".view@"+e.dB, mod+".edit@"+e.dB, "downtime.edit@"+e.dB)
			e.warm()
			id := e.record(k, plant, "")
			ref := k.typ + "/" + id
			e.work(worker, k.typ, id)

			if got := e.ask(worker, ""); psHas(got, "start:"+id) {
				t.Fatalf("ohne Zeitraum gefragt: %v", got)
			}
			if code := e.period(foreign, k.typ, id, 4); code == http.StatusOK {
				t.Fatalf("fremde Abteilung darf den Zeitraum setzen")
			}
			bad := url.Values{"on": {"1"}, "from": {"2026-01-02T10:00"}, "to": {"2026-01-02T09:00"}}
			if w := e.call(worker, http.MethodPost, "/planned-stop/"+k.typ+"/"+id+"/period", bad); w.Code != http.StatusBadRequest {
				t.Errorf("Ende vor Beginn: HTTP %d", w.Code)
			}
			if code := e.period(worker, k.typ, id, 4); code != http.StatusOK {
				t.Fatalf("Zeitraum setzen: HTTP %d", code)
			}
			if got := e.ask(worker, ""); !psHas(got, "start:"+id) {
				t.Fatalf("Arbeitsbeginn ohne Frage: %v", got)
			}
			if got := e.ask(noRight, ref); len(got) != 0 {
				t.Errorf("ohne downtime.edit gefragt: %v", got)
			}
			if got := e.ask(foreign, ref); len(got) != 0 {
				t.Errorf("fremde Abteilung gefragt: %v", got)
			}
			for name, uid := range map[string]string{"ohne Recht": noRight, "fremd": foreign, "ohne Anmeldung": ""} {
				if code := e.answer(uid, k.typ, id, "start", "yes"); code == http.StatusOK {
					t.Errorf("%s: Antwort angenommen", name)
				}
			}
			if n, _ := e.open(plant); n != 0 {
				t.Fatalf("Stillstand ohne Recht angelegt")
			}
			// „Nein“ gilt nur für die Person und legt nichts an
			if code := e.answer(other, k.typ, id, "start", "no"); code != http.StatusOK {
				t.Fatalf("Nein: HTTP %d", code)
			}
			if got := e.ask(other, ref); len(got) != 0 {
				t.Errorf("nach Nein noch gefragt: %v", got)
			}
			// gleicher Zeitraum: bleibt gemerkt; neu geplant: es wird wieder gefragt
			if code := e.period(worker, k.typ, id, 6); code != http.StatusOK {
				t.Fatalf("Zeitraum ändern: HTTP %d", code)
			}
			if got := e.ask(other, ref); !psHas(got, "start:"+id) {
				t.Errorf("neuer Zeitraum ohne Frage: %v", got)
			}
			if got := e.ask(worker, ref); !psHas(got, "start:"+id) {
				t.Errorf("Nein einer anderen Person unterdrückt die Frage: %v", got)
			}
			if code := e.answer(worker, k.typ, id, "start", "yes"); code != http.StatusOK {
				t.Fatalf("Ja: HTTP %d", code)
			}
			if n, p := e.open(plant); n != 1 || p != 1 {
				t.Fatalf("offen %d, geplant %d, erwartet 1/1", n, p)
			}
			// ein zweites Ja und ein zweiter Vorgang an derselben Anlage legen keinen zweiten an
			if code := e.answer(worker, k.typ, id, "start", "yes"); code != http.StatusOK {
				t.Errorf("zweites Ja: HTTP %d", code)
			}
			second := e.record(k, plant, "")
			e.period(worker, k.typ, second, 2)
			e.work(other, k.typ, second)
			if got := e.ask(other, ""); psHas(got, "start:"+second) {
				t.Errorf("trotz laufendem Stillstand gefragt: %v", got)
			}
			if code := e.answer(worker, k.typ, second, "start", "yes"); code != http.StatusOK {
				t.Errorf("Ja bei laufendem Stillstand darf nicht scheitern: HTTP %d", code)
			}
			if n, _ := e.open(plant); n != 1 {
				t.Fatalf("offene Stillstände: %d", n)
			}
			// ein fremder Vorgang beendet den Stillstand nicht
			e.answer(worker, k.typ, second, "end", "yes")
			if n, _ := e.open(plant); n != 1 {
				t.Fatalf("fremder Vorgang hat den Stillstand beendet")
			}
			if got := e.ask(worker, ref); len(got) != 0 {
				t.Errorf("laufende Arbeit: %v", got)
			}
			// Abschluss – egal auf welchem Weg
			e.exec(`UPDATE time_entries SET ended_at = now(), duration_min = 5 WHERE ref_id = $1::uuid`, id)
			e.exec(`UPDATE `+k.table+` SET status = $2 WHERE id = $1::uuid`, id, k.closed)
			if got := e.ask(worker, ""); !psHas(got, "end:"+id) {
				t.Fatalf("Abschluss ohne Frage: %v", got)
			}
			if got := e.ask(other, ""); psHas(got, "end:"+id) {
				t.Errorf("Unbeteiligte außerhalb der Detailseite gefragt: %v", got)
			}
			if code := e.answer(other, k.typ, id, "end", "no"); code != http.StatusOK {
				t.Fatalf("Nein: HTTP %d", code)
			}
			if n, _ := e.open(plant); n != 1 {
				t.Fatalf("Nein hat beendet")
			}
			if code := e.answer(worker, k.typ, id, "end", "yes"); code != http.StatusOK {
				t.Fatalf("läuft wieder: HTTP %d", code)
			}
			if n, _ := e.open(plant); n != 0 {
				t.Fatalf("Stillstand läuft noch")
			}
			if got := e.ask(worker, ref); len(got) != 0 {
				t.Errorf("nach dem Ende: %v", got)
			}
		})
	}
}

func TestPlannedStopDerivedFlagAndListing(t *testing.T) {
	e := newPSEnv(t)
	parent := e.plant("PS-Halle ", e.dA)
	child := e.plant("PS-Presse ", e.dA)
	e.exec(`UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, child, parent)
	for _, key := range []string{"planned", "breakdown"} {
		e.exec(`INSERT INTO downtimes (infrastructure_id, reason_id, started_at, ended_at)
			SELECT $1::uuid, id, now() - interval '2 hours', now() - interval '1 hour' FROM downtime_reasons WHERE key = $2`, child, key)
	}
	var planned, total int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FILTER (WHERE planned), count(*) FROM downtimes WHERE infrastructure_id = $1::uuid`, child).Scan(&planned, &total))
	if planned != 1 || total != 2 {
		t.Errorf("Kennzeichen aus dem Grund: %d von %d", planned, total)
	}
	var viewPlanned int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM stat.downtimes_planned WHERE planned AND asset_name = (SELECT name FROM infrastructure WHERE id = $1::uuid)`, child).Scan(&viewPlanned))
	if viewPlanned != 1 {
		t.Errorf("stat.downtimes_planned: %d", viewPlanned)
	}
	id := e.record(matKinds[3], child, "")
	old := e.record(matKinds[2], child, "")
	e.exec(`UPDATE maintenance_tasks SET stop_from = now() + interval '1 day', stop_to = now() + interval '2 days' WHERE id = $1::uuid`, id)
	e.exec(`UPDATE tasks SET stop_from = now() - interval '9 days', stop_to = now() - interval '8 days' WHERE id = $1::uuid`, old)
	list, err := e.h.plannedStops(e.ctx, []string{parent, child}, time.Now(), time.Now().AddDate(1, 0, 0))
	e.must(err)
	if len(list) != 1 || list[0].ID != id || list[0].Kind != "maintenance" {
		t.Errorf("kommende geplante Stillstände: %+v", list)
	}
}

func TestPlannedStopCard(t *testing.T) {
	tmpl := loadTestTemplates(t)
	var b strings.Builder
	c, err := tmpl.Clone()
	if err != nil {
		t.Fatal(err)
	}
	c = bindLang(c, "de")
	if err := c.ExecuteTemplate(&b, "planned-stop-card", &plannedStopView{Ref: "task/x", Base: "/planned-stop/task/x", Has: true, HasInfra: true, MayEdit: true, MayStart: true, Range: "01.01.2027 08:00 – 12:00"}); err != nil {
		t.Fatal(err)
	}
	if err := c.ExecuteTemplate(&b, "planned-stop-list", []plannedStopEntry{{Kind: "maintenance", ID: "y", Title: "Generalüberholung", InfraName: "Presse", From: time.Now(), To: time.Now().Add(time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`data-planstop-ref="task/x"`, `action="/planned-stop/task/x/start"`, `action="/planned-stop/task/x/period"`, `href="/maintenance/tasks/y"`, "Generalüberholung"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("Karte ohne %q", want)
		}
	}
}

func TestPlannedStopTerminal(t *testing.T) {
	e := newATEnv(t)
	plant := e.infra("PSTerm", "", "")
	term := e.user("psterm", "terminal", true)
	person := e.user("psperson", "terminal", false)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, term, plant)
	task := e.id(`INSERT INTO tasks (title, infrastructure_id, created_by, stop_from, stop_to)
		VALUES ('PS Terminalaufgabe', $1::uuid, $2::uuid, now(), now() + interval '2 hours') RETURNING id::text`, plant, person)
	e.t.Cleanup(func() {
		bg := context.Background()
		e.pool.Exec(bg, `DELETE FROM downtimes WHERE infrastructure_id = $1::uuid`, plant)
		e.pool.Exec(bg, `DELETE FROM tasks WHERE id = $1::uuid`, task)
	})
	e.exec(`UPDATE tasks SET status = 'in_progress' WHERE id = $1::uuid`, task)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), "test-secret", 1), jwtSecret: "test-geheim", tmpl: loadTestTemplates(t)}
	terminalTemplatePath = "../../web/templates/terminal.gohtml"
	r := chi.NewRouter()
	h.terminalRoutes(r)
	tu := &users.User{ID: term, Role: users.Role("terminal"), IsSystemUser: true}
	do := func(device bool, method, target string, form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if device {
			req.AddCookie(testDeviceCookie(h, term))
		}
		req = req.WithContext(context.WithValue(req.Context(), "user", tu))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	answer := url.Values{"kind": {"task"}, "id": {task}, "phase": {"start"}, "answer": {"yes"}}
	if page := do(true, "GET", "/terminal/info", nil).Body.String(); !strings.Contains(page, "Steht die Anlage jetzt?") {
		t.Fatalf("Terminal ohne Frage:\n%s", page)
	}
	if code := do(false, "POST", "/terminal/geplanter-stillstand", answer).Code; code != http.StatusForbidden {
		t.Errorf("ohne Gerätesitzung: %d", code)
	}
	if code := do(true, "POST", "/terminal/geplanter-stillstand", answer).Code; code != http.StatusSeeOther {
		t.Fatalf("Ja am Terminal: %d", code)
	}
	var origin string
	e.must(e.pool.QueryRow(e.ctx, `SELECT origin FROM downtimes WHERE planned_id = $1::uuid AND planned AND ended_at IS NULL`, task).Scan(&origin))
	if origin != "terminal" {
		t.Errorf("Herkunft %q", origin)
	}
	e.exec(`UPDATE tasks SET status = 'resolved' WHERE id = $1::uuid`, task)
	if page := do(true, "GET", "/terminal/info", nil).Body.String(); !strings.Contains(page, "Läuft sie wieder?") {
		t.Fatal("Terminal fragt nach dem Abschluss nicht")
	}
	answer.Set("phase", "end")
	if code := do(true, "POST", "/terminal/geplanter-stillstand", answer).Code; code != http.StatusSeeOther {
		t.Fatalf("läuft wieder: %d", code)
	}
	var open int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM downtimes WHERE planned_id = $1::uuid AND ended_at IS NULL`, task).Scan(&open))
	if open != 0 {
		t.Error("Stillstand läuft noch")
	}
}

// Widget „Geplante Stillstände“: nur mit Stillstandsrecht an der Anlage UND Sicht auf den Vorgang; laufende
// sind kenntlich, auch im Widget „Laufende Stillstände“.
func TestPlannedStopWidget(t *testing.T) {
	e := newPSEnv(t)
	k := matKinds[3] // Wartung
	plant := e.plant("PS-Widget ", e.dA)
	worker := e.person("pswdg", "maintenance.view@"+e.dA, "maintenance.edit@"+e.dA, "downtime.edit@"+e.dA)
	noRecord := e.person("pswdn", "downtime.view@"+e.dA)
	noDowntime := e.person("pswdd", "maintenance.view@"+e.dA)
	foreign := e.person("pswdf", "maintenance.view@"+e.dB, "downtime.view@"+e.dB)
	e.warm()
	id := e.record(k, plant, "")
	if code := e.period(worker, k.typ, id, 4); code != http.StatusOK {
		t.Fatalf("Zeitraum setzen: HTTP %d", code)
	}
	list := func(load func(*Handler, context.Context, string, WidgetInstance, func(string) bool) (any, error), uid, url string) (out []listItem) {
		t.Helper()
		var role string
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(role::text, '') FROM users WHERE id = $1::uuid`, uid).Scan(&role))
		ctx := context.WithValue(e.ctx, "user", &users.User{ID: uid, Role: users.Role(role), Active: true})
		v, err := load(e.h, ctx, uid, WidgetInstance{}, nil)
		e.must(err)
		items, _ := v.([]listItem)
		for _, it := range items {
			if strings.Contains(it.URL, url) {
				out = append(out, it)
			}
		}
		return out
	}
	got := list(loadListPlannedStops, worker, id)
	if len(got) != 1 || got[0].Badge != "Zeitraum läuft" || !strings.Contains(got[0].Sub, "PS-Widget") {
		t.Fatalf("geplant: %+v", got)
	}
	for name, uid := range map[string]string{"ohne Vorgangsrecht": noRecord, "ohne Stillstandsrecht": noDowntime, "fremde Abteilung": foreign} {
		if got := list(loadListPlannedStops, uid, id); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if code := e.answer(worker, k.typ, id, "start", "yes"); code != http.StatusOK {
		t.Fatalf("Stillstand beginnen: HTTP %d", code)
	}
	// überzogen: Zeitraum vorbei, die Anlage steht noch
	e.exec(`UPDATE maintenance_tasks SET stop_from = now() - interval '3 hours', stop_to = now() - interval '1 hour' WHERE id = $1::uuid`, id)
	if got := list(loadListPlannedStops, worker, id); len(got) != 1 || got[0].Badge != "Steht" || got[0].BadgeClass != "b-red" {
		t.Errorf("laufend: %+v", got)
	}
	var dt string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM downtimes WHERE planned_id = $1::uuid`, id).Scan(&dt))
	if got := list(loadListDowntimes, worker, dt); len(got) != 1 || !strings.HasSuffix(got[0].Sub, "Geplant") {
		t.Errorf("Laufende Stillstände ohne Kennzeichen: %+v", got)
	}
}
