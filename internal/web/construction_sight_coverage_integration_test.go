//go:build integration

// Abdeckung aller Wege der Sicht auf Anlagen im Bau (Projektmodus B1, Aufgabe 12, Entwurf 4.8):
// eine Tabelle Weg × Person gegen die echte Wegkette (Wurzel-Router wie in cmd/server mit der
// Rechte-Sperre, dem Schreibnetz, APIDepartmentScope und den echten Routen des Web-Handlers).
// Personen: Admin, Nicht-Mitglied mit allen Rechten überall, zugewiesene Nicht-Mitglied-Person,
// Mitglied ohne und mit „Investitionen“ (Rolle der Abteilung B), Sonderrecht ohne Mitgliedschaft.
// Dazu der Tempo-Test (nur mit PDH_TEMPO=1): 10 000 Störungen, fünf Anlagen im Bau.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run TestConstructionSightCoverage
//
//	PDH_TEMPO=1 PDH_TEST_DSN=… go test -tags integration ./internal/web -run TestConstructionSightTempo -v
package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/shifts"
	"pdh/internal/core/storage"
	"pdh/internal/core/users"
	"pdh/internal/modules/checklists"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/inventory"
	"pdh/internal/modules/it"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/projects"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
	"pdh/internal/modules/timetracking"
)

// covApp: der echte Handler (NewHandler) mit der Wegkette des Servers.
type covApp struct {
	e    *b5Env
	h    *Handler
	root http.Handler
}

func newCovApp(t *testing.T, e *b5Env) *covApp {
	t.Helper()
	tmpl := loadTestTemplates(t) // vor dem Wechsel des Arbeitsverzeichnisses
	pool := e.pool
	itSvc := it.NewService(it.NewRepository(pool))
	h := NewHandler(pool, tmpl,
		users.NewService(users.NewRepository(pool), cpSecret, 1),
		shifts.NewService(shifts.NewRepository(pool)),
		storage.NewService(storage.NewRepository(pool)),
		infrastructure.NewService(infrastructure.NewRepository(pool)),
		tickets.NewService(tickets.NewRepository(pool)),
		faults.NewService(faults.NewRepository(pool), nil),
		maintenance.NewService(maintenance.NewRepository(pool)),
		inventory.NewService(inventory.NewRepository(pool)),
		itSvc,
		timetracking.NewService(timetracking.NewRepository(pool)),
		checklists.NewService(checklists.NewRepository(pool)),
		tasks.NewService(tasks.NewRepository(pool)),
		projects.NewService(projects.NewRepository(pool)),
		e.rb, cpSecret)
	t.Cleanup(h.closeStreams)
	infraH := infrastructure.NewHandler(infrastructure.NewService(infrastructure.NewRepository(pool)))
	infraH.ParentAllowed, infraH.LockParent, infraH.TreeFor = h.apiInfraParent, h.apiInfraLock, h.InfraAPITree
	infraH.ListFor, infraH.StatsFor = h.APIInfraList, h.APIInfraStats // wie GuardAPI (api_guard.go)
	r := chi.NewRouter()
	r.Use(chimw.Recoverer, NonCanonicalUUIDPathMiddleware, h.PermissionGateMiddleware, h.ConstructionWriteGuard,
		h.ConstructionForgetMiddleware, h.ArchivedWriteGuard)
	r.Route("/api/v1", func(r chi.Router) {
		r.Use(h.APIDepartmentScope)
		r.Mount("/faults", faults.NewHandler(faults.NewService(faults.NewRepository(pool), nil)).Routes(cpSecret))
		r.Mount("/infrastructure", infraH.Routes(cpSecret, e.rb.RequirePermission("infrastructure.edit")))
	})
	r.Mount("/", h.Routes())
	t.Chdir("../..") // Vorlagen und Dateien relativ zum Arbeitsordner
	return &covApp{e: e, h: h, root: r}
}

// covPerson: eine Person der Tabelle.
type covPerson struct {
	key, uid, role string
	out            bool // sieht Anlagen im Bau nicht (Nicht-Mitglied ohne Sonderrecht)
}

func (p covPerson) user() *users.User { return &users.User{ID: p.uid, Role: users.Role(p.role)} }

// covExpect: erwartete Antwort. code 0 = nicht geprüft, notCode: darf nicht dieser Code sein.
type covExpect struct {
	code, notCode int
	has, lacks    []string
	loc           string   // erwartetes Location (nur mit gesetztem Wert)
	echo          []string // Text, den die Seite nur zurückspielt (Formularfeld mit der aufgerufenen Kennung): vor „lacks“ entfernt
}

func (a *covApp) do(p covPerson, method, path string, body string, ctype string) *httptest.ResponseRecorder {
	tok := a.e.token(p.uid)
	var rd *strings.Reader
	if body != "" {
		rd = strings.NewReader(body)
	} else {
		rd = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, rd)
	req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
	if strings.HasPrefix(path, "/api/") {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if method != http.MethodGet {
		req.Header.Set("Accept", "application/json")
	}
	rec := httptest.NewRecorder()
	a.root.ServeHTTP(rec, req)
	return rec
}

func covCheck(rec *httptest.ResponseRecorder, w covExpect) string {
	var bad []string
	b := rec.Body.String()
	for _, e := range w.echo {
		b = strings.ReplaceAll(b, e, "")
	}
	if w.code != 0 && rec.Code != w.code {
		bad = append(bad, fmt.Sprintf("HTTP %d statt %d", rec.Code, w.code))
	}
	if w.notCode != 0 && rec.Code == w.notCode {
		bad = append(bad, fmt.Sprintf("HTTP %d (gesperrt)", rec.Code))
	}
	if w.loc != "" && rec.Header().Get("Location") != w.loc {
		bad = append(bad, fmt.Sprintf("Location %q statt %q", rec.Header().Get("Location"), w.loc))
	}
	// Etiketten verteilen lange Namen auf Zeilen: Umbrüche wie Leerzeichen lesen, damit auch die
	// Gegenprobe („lacks“) einen umbrochenen Namen findet.
	b = strings.Join(strings.Fields(b), " ")
	for _, s := range w.has {
		if !strings.Contains(b, s) {
			bad = append(bad, fmt.Sprintf("enthält %q nicht", s))
		}
	}
	for _, s := range w.lacks {
		if i := strings.Index(b, s); i >= 0 {
			bad = append(bad, fmt.Sprintf("enthält %q (…%s…)", s, b[max(0, i-60):min(len(b), i+len(s)+40)]))
		}
	}
	if len(bad) == 0 {
		return ""
	}
	return strings.Join(bad, "; ") + " – Antwort: " + strings.TrimSpace(b[:min(len(b), 160)])
}

func TestConstructionSightCoverage(t *testing.T) {
	e := newB5Env(t)
	deptB := e.dept("COVB")
	roleX := "covx" + e.sfx // Rolle ohne Abteilung
	roleB := "covb" + e.sfx // Rolle der Abteilung B
	e.exec(`INSERT INTO roles (key, label, level, department_id) VALUES ($1, 'COVB', 10, $2::uuid)`, roleB, deptB)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, roleB) })

	// Rechte überall: alles, was die Wege der Tabelle verlangen
	view := []string{"infrastructure.view", "faults.view", "tickets.view", "tasks.view", "maintenance.view",
		"it.view", permEnergyView, permESPView, "projects.view", "shifts.view"}
	edit := []string{"infrastructure.edit", "faults.edit", "faults.create", "tickets.edit", "it.edit"}
	mk := func(name, role string, edits bool) covPerson {
		uid := e.user(name, role, false)
		for _, p := range view {
			e.grant(uid, p, "", true)
		}
		if edits {
			for _, p := range edit {
				e.grant(uid, p, "", true)
			}
		}
		e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, uid)
		return covPerson{key: name, uid: uid, role: role}
	}
	mkB := func(name string, invest bool) covPerson { // Rolle Abteilung B: Bearbeiten nur dort
		p := mk(name, roleB, false)
		for _, perm := range edit {
			e.grant(p.uid, perm, deptB, true)
		}
		if invest {
			e.grant(p.uid, permInvest, "", true)
		}
		return p
	}
	admin := covPerson{key: "Admin", uid: e.user("covad", "admin", false), role: "admin"}
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, admin.uid)
	x := mk("covx", roleX, true)
	x.key, x.out = "Nicht-Mitglied", true
	z := mk("covz", roleX, true)
	z.key, z.out = "Zugewiesen", true
	mb := mkB("covmb", false)
	mb.key = "Mitglied"
	mi := mkB("covmi", true)
	mi.key = "Mitglied+Invest"
	sr := mk("covsr", roleX, true)
	sr.key = "Sonderrecht"
	e.grant(sr.uid, permConstruction, "", true)
	people := []covPerson{admin, x, z, mb, mi, sr}
	e.member(mb.uid)
	e.member(mi.uid)

	// Daten an der Presse (im Bau) und an der Halle (Gegenprobe)
	mark := "COV" + e.sfx
	sFault := e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, assigned_to)
		VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, "Störung "+mark, e.presse, e.creator, z.uid)
	hFault := e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by)
		VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid) RETURNING id::text`, "Hallenstörung "+mark, e.halle, e.creator)
	tk := e.id(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id, assigned_to, due_date)
		VALUES ($1, '', 'medium', 'open', $2::uuid, $3::uuid, $4::uuid, date_trunc('day', now()) + interval '12 hours') RETURNING id::text`,
		"Ticket "+mark, e.creator, e.presse, z.uid)
	mt := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, created_by, assigned_to)
		VALUES ($1, $2::uuid, 'low', 'open', date_trunc('day', now()) + interval '12 hours', $3::uuid, $4::uuid) RETURNING id::text`,
		"Wartung "+mark, e.presse, e.creator, z.uid)
	ob := e.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title, status, next_due, remind_days)
		VALUES ($1::uuid, 'inspection', $2, '', CURRENT_DATE, 30) RETURNING id::text`, e.presse, "Prüfpflicht "+mark)
	g := e.id(`INSERT INTO it_assets (name, type, status, created_by, infrastructure_id) VALUES ($1, 'server', 'active', $2::uuid, $3::uuid) RETURNING id::text`,
		"Gerät "+mark, e.creator, e.presse)
	meter := e.id(`INSERT INTO energy_meters (meter_key, name, infrastructure_id) VALUES ($1, $2, $3::uuid) RETURNING id::text`, "COV-"+e.sfx, "Zähler "+mark, e.presse)
	conn := e.id(`INSERT INTO import_export_connections (direction, kind, name, config, enabled) VALUES ('import', 'mqtt', $1, '{}', true) RETURNING id::text`, "COV Conn "+e.sfx)
	espSlug := "cov-" + e.sfx
	esp := e.id(`INSERT INTO esppdh_devices (slug, name, infrastructure_id, connection_id, board_key, mqtt_password_enc)
		VALUES ($1, $1, $2::uuid, $3::uuid, 'esp32dev', 'x') RETURNING id::text`, espSlug, e.presse, conn)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM esppdh_devices WHERE id = $1::uuid`, esp)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_export_connections WHERE id = $1::uuid`, conn)
		_, _ = e.pool.Exec(bg, `DELETE FROM energy_meters WHERE id = $1::uuid`, meter)
		_, _ = e.pool.Exec(bg, `DELETE FROM it_assets WHERE id = $1::uuid`, g)
		_, _ = e.pool.Exec(bg, `DELETE FROM infra_obligations WHERE id = $1::uuid`, ob)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = ANY($1::text[])`, []string{sFault, hFault, tk, mt, e.presse})
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, mt)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, tk)
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE id = ANY($1::uuid[]) OR title = 'COV neu '||$2`, []string{sFault, hFault}, e.sfx)
	})
	e.build()
	e.warm()
	a := newCovApp(t, e)
	a.h.forgetConstruction()

	name := func(id string) string { return e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, id) }
	linieN, presseN := name(e.linie), name(e.presse)
	const hinweis = "Diese Anlage ist im Bau"
	const imBau = "– Im Bau"

	// Wege über die Wegkette. want liefert je Person die erwartete Antwort.
	type way struct {
		name, method, path, body, ctype string
		want                            func(p covPerson) covExpect
	}
	inOut := func(in, out covExpect) func(p covPerson) covExpect {
		return func(p covPerson) covExpect {
			if p.out {
				return out
			}
			return in
		}
	}
	// IT-Gerät und Messstelle folgen nur Fachrecht und Abteilung (nicht der Mitgliedschaft): Personen mit
	// der Rolle der Abteilung B sehen das Gerät an der Presse (Abteilung A) wie ohne Projektmodus nicht.
	byDept := func(other covExpect, rest func(p covPerson) covExpect) func(p covPerson) covExpect {
		return func(p covPerson) covExpect {
			if p.role == roleB {
				return other
			}
			return rest(p)
		}
	}
	locked := covExpect{code: http.StatusForbidden, has: []string{msgConstructionLocked}}
	ways := []way{
		{name: "/infrastructure (Baum)", method: "GET", path: "/infrastructure",
			want: inOut(covExpect{code: 200, has: []string{presseN}}, covExpect{code: 200, lacks: []string{presseN}})},
		{name: "/infrastructure/{Linie}", method: "GET", path: "/infrastructure/" + e.linie,
			want: inOut(covExpect{code: 200, lacks: []string{hinweis}}, covExpect{code: 200, has: []string{hinweis}, lacks: []string{presseN}})},
		{name: "/infrastructure/{Presse}", method: "GET", path: "/infrastructure/" + e.presse,
			want: inOut(covExpect{code: 200}, covExpect{code: http.StatusFound, loc: "/infrastructure/" + e.linie})},
		{name: "/a/{Presse}", method: "GET", path: "/a/" + e.presse,
			want: inOut(covExpect{code: 200}, covExpect{code: http.StatusFound, loc: "/a/" + e.linie})},
		{name: "/infrastructure/{Linie}/history.csv", method: "GET", path: "/infrastructure/" + e.linie + "/history.csv",
			want: inOut(covExpect{code: 200}, locked)},
		{name: "/a/labels?infra=Halle&sub=1", method: "GET", path: "/a/labels?infra=" + e.halle + "&sub=1",
			want: inOut(covExpect{code: 200, has: []string{presseN}}, covExpect{code: 200, lacks: []string{presseN}})},
		// Etiketten direkt aufgerufen: Nicht-Mitglied bekommt weder Namen noch Kennung der Anlage im Bau
		{name: "/a/labels?infra=Presse", method: "GET", path: "/a/labels?infra=" + e.presse,
			want: inOut(covExpect{}, covExpect{lacks: []string{presseN, e.presse}, echo: []string{`value="` + e.presse + `"`}})},
		{name: "/a/labels?infra=Linie", method: "GET", path: "/a/labels?infra=" + e.linie,
			want: inOut(covExpect{}, covExpect{lacks: []string{presseN, e.presse}, echo: []string{`value="` + e.linie + `"`}})},
		{name: "/a/labels?it=Gerät an der Presse", method: "GET", path: "/a/labels?it=" + g,
			want: inOut(covExpect{}, covExpect{lacks: []string{presseN, e.presse}, echo: []string{`value="` + g + `"`}})},
		{name: "/api/v1/infrastructure/tree", method: "GET", path: "/api/v1/infrastructure/tree",
			want: inOut(covExpect{code: 200, has: []string{presseN}}, covExpect{code: 200, lacks: []string{presseN}})},
		{name: "/api/palette?q=Linie", method: "GET", path: "/api/palette?q=" + url.QueryEscape("B5 Linie "+e.sfx),
			want: inOut(covExpect{code: 200, has: []string{linieN}}, covExpect{code: 200, has: []string{linieN, "Im Bau"}, lacks: []string{presseN}})},
		{name: "/api/palette?q=Presse", method: "GET", path: "/api/palette?q=" + url.QueryEscape("B5 Presse "+e.sfx),
			want: inOut(covExpect{code: 200, has: []string{presseN}}, covExpect{code: 200, lacks: []string{presseN}})},
		{name: "/faults (Liste)", method: "GET", path: "/faults",
			want: inOut(covExpect{code: 200, has: []string{"Störung " + mark}}, covExpect{code: 200, lacks: []string{"Störung " + mark, presseN}})},
		{name: "/faults/{S}", method: "GET", path: "/faults/" + sFault,
			want: inOut(covExpect{code: 200}, locked)},
		{name: "/faults?tab=board (Board)", method: "GET", path: "/faults?tab=board",
			want: inOut(covExpect{code: 200, has: []string{"Störung " + mark}}, covExpect{code: 200, lacks: []string{"Störung " + mark, presseN}})},
		{name: "/faults?tab=items (Baum im neuen Rahmen)", method: "GET", path: "/faults?tab=items",
			want: inOut(covExpect{code: 200, has: []string{presseN}}, covExpect{code: 200, lacks: []string{"Störung " + mark, presseN}})},
		{name: "/calendar", method: "GET", path: "/calendar?show=obligation&show=maintenance&show=ticket&show=task&show=maintenance_planned&busy=0",
			want: inOut(covExpect{code: 200, has: []string{"Ticket " + mark}}, covExpect{code: 200, lacks: []string{"Ticket " + mark, "Wartung " + mark, "Prüfpflicht " + mark, presseN}})},
		{name: "/planner?tab=maintenance", method: "GET", path: "/planner?tab=maintenance",
			want: inOut(covExpect{code: 200, has: []string{"Wartung " + mark}}, covExpect{code: 200, lacks: []string{"Wartung " + mark, "Prüfpflicht " + mark, presseN}})},
		{name: "POST /api/v1/faults an Presse", method: "POST", path: "/api/v1/faults", ctype: "application/json",
			body: `{"title":"COV neu ` + e.sfx + `","description":"Förderband steht still","severity":"low","infrastructure_id":"` + e.presse + `"}`,
			// Anlegen prüft keine Abteilung des Ziels (Bestand, auch ohne Bau: siehe Gegenprobe unten)
			want: inOut(covExpect{code: http.StatusCreated}, locked)},
		{name: "POST /faults/{S}/analyze", method: "POST", path: "/faults/" + sFault + "/analyze",
			want: func(p covPerson) covExpect {
				switch {
				case p.out:
					return locked
				case p.key == "Mitglied":
					return covExpect{code: http.StatusForbidden, has: []string{"faults.edit"}}
				}
				return covExpect{notCode: http.StatusForbidden} // Sperre und Recht lassen durch
			}},
		// IT-Gerät und Messstelle: wer das Fachrecht hat, sieht sie; als Anlage nur „… – Im Bau“
		{name: "/it", method: "GET", path: "/it",
			want: byDept(covExpect{code: 200, lacks: []string{"Gerät " + mark, presseN}}, inOut(covExpect{code: 200, has: []string{"Gerät " + mark, presseN}}, covExpect{code: 200, has: []string{"Gerät " + mark, imBau}, lacks: []string{presseN}}))},
		{name: "/it/{G}", method: "GET", path: "/it/" + g,
			want: byDept(covExpect{code: http.StatusForbidden, has: []string{"anderen Abteilung"}, lacks: []string{msgConstructionLocked}}, inOut(covExpect{code: 200, has: []string{presseN}}, covExpect{code: 200, has: []string{"Gerät " + mark, imBau}, lacks: []string{presseN}}))},
		{name: "/energy/meters", method: "GET", path: "/energy/meters",
			want: byDept(covExpect{code: 200, lacks: []string{"Zähler " + mark, presseN}}, inOut(covExpect{code: 200, has: []string{"Zähler " + mark, presseN}}, covExpect{code: 200, has: []string{"Zähler " + mark, imBau}, lacks: []string{presseN}}))},
		// ESPPDH-Gerät: wie die Vorgänge
		{name: "/import/esppdh", method: "GET", path: "/import/esppdh",
			want: inOut(covExpect{code: 200, has: []string{espSlug}}, covExpect{code: 200, lacks: []string{espSlug, presseN}})},
	}
	for _, w := range ways {
		for _, p := range people {
			rec := a.do(p, w.method, w.path, w.body, w.ctype)
			if bad := covCheck(rec, w.want(p)); bad != "" {
				t.Errorf("%s · %s: %s", w.name, p.key, bad)
			}
		}
	}

	// Wege ohne HTTP-Antwort der Seite: Überblick „fällig“ und die Zähler der Startseite
	for _, p := range people {
		var due []string
		for _, o := range a.h.dueObligationsFor(withUser(httptest.NewRequest(http.MethodGet, "/infrastructure", nil), p.user())) {
			due = append(due, o.Title, o.InfraName)
		}
		all := strings.Join(due, "\n")
		if got := strings.Contains(all, "Prüfpflicht "+mark); got == p.out {
			t.Errorf("Überblick „fällig“ · %s: Prüfpflicht sichtbar = %v", p.key, got)
		}
		if p.out && strings.Contains(all, presseN) {
			t.Errorf("Überblick „fällig“ · %s: nennt die Presse", p.key)
		}
	}
	dueMaint := func(p covPerson) int {
		ctx := context.WithValue(context.Background(), "user", p.user())
		v, err := loadStatMaintenance(a.h, ctx, p.uid, WidgetInstance{}, nil)
		e.must(err)
		n, _ := strconv.Atoi(v.(statData).Value)
		return n
	}
	base := dueMaint(x)
	if n := dueMaint(z); n != base {
		t.Errorf("Zähler „Wartung fällig“: Zugewiesen %d, Nicht-Mitglied %d – die Zuweisung öffnet nichts", n, base)
	}
	for _, p := range []covPerson{admin, mb, mi, sr} {
		if n := dueMaint(p); n < base+1 {
			t.Errorf("Zähler „Wartung fällig“ · %s: %d, Nicht-Mitglied %d – der Auftrag an der Presse fehlt", p.key, n, base)
		}
	}
	// „Meine Aufgaben“ (zugewiesen): Ticket und Wartung der zugewiesenen Person zählen im Bau nicht
	myTasks := func(p covPerson) int {
		ctx := context.WithValue(context.Background(), "user", p.user())
		v, err := loadStatMyTasks(a.h, ctx, p.uid, WidgetInstance{}, nil)
		e.must(err)
		n, _ := strconv.Atoi(v.(statData).Value)
		return n
	}
	if n := myTasks(z); n != 0 {
		t.Errorf("Zähler „Meine Aufgaben“ · Zugewiesen: %d statt 0 (nur Vorgänge im Bau zugewiesen)", n)
	}

	// Gegenprobe: ohne Projektmodus sehen alle alles (die Wege sind nicht grundlos zu)
	e.exec(`UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, e.linie)
	a.h.forgetConstruction()
	for _, c := range []struct{ path, text string }{
		{"/faults", "Störung " + mark}, {"/infrastructure/" + e.presse, ""}, {"/faults/" + sFault, ""}, {"/planner?tab=maintenance", "Wartung " + mark},
	} {
		if bad := covCheck(a.do(x, "GET", c.path, "", ""), covExpect{code: 200, has: nz(c.text)}); bad != "" {
			t.Errorf("ohne Bau %s · Nicht-Mitglied: %s", c.path, bad)
		}
	}
	// … und die Abteilungsgrenzen, die nicht vom Bau kommen, bleiben: Rolle der Abteilung B sieht das IT-Gerät in A
	// nicht, legt aber (Bestand) an der Anlage in A eine Störung an
	if bad := covCheck(a.do(mb, "GET", "/it/"+g, "", ""), covExpect{code: http.StatusForbidden, has: []string{"anderen Abteilung"}}); bad != "" {
		t.Errorf("ohne Bau /it/{G} · Mitglied: %s", bad)
	}
	if bad := covCheck(a.do(mb, "POST", "/api/v1/faults", `{"title":"COV neu `+e.sfx+`","description":"Förderband steht still","severity":"low","infrastructure_id":"`+e.presse+`"}`, "application/json"), covExpect{code: http.StatusCreated}); bad != "" {
		t.Errorf("ohne Bau POST /api/v1/faults · Mitglied: %s", bad)
	}
}

func nz(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

// TestConstructionSightTempo: die Sicht auf Anlagen im Bau macht die Störungsliste einer Person mit
// Rechten überall höchstens 5 ms langsamer (Median aus 20 Abfragen). Nur mit PDH_TEMPO=1.
// Gemessen wird abwechselnd ohne und mit Anlagen im Bau (gleiche Daten, Schnappschuss vorher geladen,
// damit Schwankungen des Rechners beide Seiten gleich treffen). Von den 10 000 Störungen sind 300 offen (nur
// die zeichnet die Liste), die übrigen erledigt (sie gehen in die Zählungen und Abfragen ein). Sie
// liegen an 20 Anlagen außerhalb des Baus; die fünf Projekte im Bau (je eine Linie mit vier Unteranlagen)
// haben keine eigenen Störungen, damit in beiden Fällen gleich viele Zeilen ausgegeben werden – gemessen
// wird die Sicht (Sperrliste in der Abfrage, Schnappschuss), nicht die Zahl der gezeichneten Zeilen.
func TestConstructionSightTempo(t *testing.T) {
	if os.Getenv("PDH_TEMPO") != "1" {
		t.Skip("PDH_TEMPO=1 nicht gesetzt")
	}
	e := newB5Env(t)
	roleX := "covt" + e.sfx
	uid := e.user("covtx", roleX, false)
	for _, p := range []string{"infrastructure.view", "faults.view"} {
		e.grant(uid, p, "", true)
	}
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, uid)
	x := covPerson{key: "Nicht-Mitglied", uid: uid, role: roleX, out: true}
	e.warm()

	var linien, projs, frei []string
	for i := 0; i < 5; i++ {
		p := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, fmt.Sprintf("TP%d %s", i, e.sfx), e.creator)
		projs = append(projs, p)
		l := e.infra(fmt.Sprintf("TL%d ", i), "", e.halle)
		linien = append(linien, l)
		for j := 0; j < 4; j++ {
			e.infra(fmt.Sprintf("TU%d-%d ", i, j), "", l)
		}
	}
	for i := 0; i < 20; i++ {
		frei = append(frei, e.infra(fmt.Sprintf("TF%d ", i), "", e.halle))
	}
	e.exec(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by)
		SELECT 'TEMPO '||$1||' '||g, '', 'low', (CASE WHEN g <= 300 THEN 'detected' ELSE 'resolved' END)::fault_status, ($2::uuid[])[1 + g % cardinality($2::uuid[])], $3::uuid
		FROM generate_series(1, 10000) g`, e.sfx, frei, e.creator)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = ANY($1::uuid[])`, linien)
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE title LIKE 'TEMPO '||$1||' %'`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = ANY($1::uuid[])`, projs)
	})
	a := newCovApp(t, e)

	setBuild := func(on bool) {
		for i, l := range linien {
			if on {
				e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, projs[i], l)
			} else {
				e.exec(`UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, l)
			}
		}
		a.h.forgetConstruction()
		if _, err := a.h.constructionSnap(e.ctx); err != nil { // Schnappschuss laden, bevor die Zeit läuft
			t.Fatal(err)
		}
	}
	get := func() time.Duration {
		t0 := time.Now()
		rec := a.do(x, "GET", "/faults", "", "")
		d := time.Since(t0)
		if rec.Code != 200 {
			t.Fatalf("Störungsliste: HTTP %d", rec.Code)
		}
		return d
	}
	for _, on := range []bool{false, true} { // Aufwärmen
		setBuild(on)
		for i := 0; i < 3; i++ {
			get()
		}
	}
	var off, on []time.Duration
	for i := 0; i < 20; i++ {
		setBuild(false)
		off = append(off, get())
		setBuild(true)
		on = append(on, get())
	}
	med := func(ds []time.Duration) time.Duration {
		sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
		return (ds[9] + ds[10]) / 2
	}
	without, with := med(off), med(on)
	t.Logf("Störungsliste, Median aus 20: ohne Anlagen im Bau %v, mit 5 Projekten im Bau %v (Unterschied %v)", without, with, with-without)
	if with-without > 5*time.Millisecond {
		t.Errorf("mit Anlagen im Bau %v langsamer als ohne (%v statt %v), erlaubt 5 ms", with-without, with, without)
	}
}
