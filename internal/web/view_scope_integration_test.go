//go:build integration

// Ansichtsrecht in der Abteilung für Störungen, Tickets, Aufgaben und Wartung (view_scope.go).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ViewScope ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
)

type viewScopeEnv struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	rb   *rbac.Service
	h    *Handler
	sfx  string

	depA, depA1, depB       string
	infraA, infraB, infraNo string
	groupB                  string
	creator                 string
}

func newViewScopeEnv(t *testing.T) *viewScopeEnv {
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
	rb := rbac.NewService(rbac.NewRepository(pool))
	if err := rb.Warm(ctx); err != nil {
		t.Fatal(err)
	}
	us := users.NewService(users.NewRepository(pool), "test-secret", 1)
	e := &viewScopeEnv{t: t, ctx: ctx, pool: pool, rb: rb, h: &Handler{db: pool, rbac: rb, users: us, jwtSecret: "test-secret"},
		sfx: strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")}
	e.depA = e.one(`INSERT INTO departments (name) VALUES ('Sicht A '||$1::text) RETURNING id::text`, e.sfx)
	e.depA1 = e.one(`INSERT INTO departments (name, parent_id) VALUES ('Sicht A1 '||$1::text, $2::uuid) RETURNING id::text`, e.sfx, e.depA)
	e.depB = e.one(`INSERT INTO departments (name) VALUES ('Sicht B '||$1::text) RETURNING id::text`, e.sfx)
	e.infraA = e.one(`INSERT INTO infrastructure (name, type, department_id) VALUES ('Halle A '||$1::text, 'building', $2::uuid) RETURNING id::text`, e.sfx, e.depA1)
	e.infraB = e.one(`INSERT INTO infrastructure (name, type, department_id) VALUES ('Halle B '||$1::text, 'building', $2::uuid) RETURNING id::text`, e.sfx, e.depB)
	e.infraNo = e.one(`INSERT INTO infrastructure (name, type) VALUES ('Hof '||$1::text, 'building') RETURNING id::text`, e.sfx)
	e.groupB = e.one(`INSERT INTO user_groups (name, department_id) VALUES ('Gruppe B '||$1::text, $2::uuid) RETURNING id::text`, e.sfx, e.depB)
	e.creator = e.user("anleger", e.role("leer", ""))
	return e
}

func (e *viewScopeEnv) one(q string, args ...any) string {
	e.t.Helper()
	var v string
	if err := e.pool.QueryRow(e.ctx, q, args...).Scan(&v); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	return v
}

func (e *viewScopeEnv) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, q, args...); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

// role legt eine Rolle an; perms „recht“ (überall) oder „recht@<abteilung>“.
func (e *viewScopeEnv) role(name, dept string, perms ...string) string {
	e.t.Helper()
	key := name + e.sfx
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, $1, NULLIF($2,'')::uuid)`, key, dept)
	for _, p := range perms {
		perm, at, _ := strings.Cut(p, "@")
		e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id)
			SELECT r.id, p.id, NULLIF($3,'')::uuid FROM roles r, permissions p WHERE r.key = $1 AND p.key = $2`, key, perm, at)
	}
	if err := e.rb.RefreshCache(e.ctx); err != nil {
		e.t.Fatal(err)
	}
	return key
}

func (e *viewScopeEnv) user(name, role string) string {
	e.t.Helper()
	return e.one(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', $1, 'S', $2, '', '') RETURNING id::text`, name+e.sfx, role)
}

// records: je fünf Vorgänge der Tabelle – an A, an B, ohne Abteilung, ohne Anlage mit Gruppe B, ohne alles.
func (e *viewScopeEnv) records(kind string) map[string]string {
	e.t.Helper()
	q := map[string]string{
		"fault": `INSERT INTO faults (title, description, severity, status, created_by, infrastructure_id, assigned_group_id)
			VALUES ($1, '', 'medium', 'detected', $2::uuid, NULLIF($3,'')::uuid, NULLIF($4,'')::uuid) RETURNING id::text`,
		"ticket": `INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id, assigned_group_id)
			VALUES ($1, '', 'medium', 'open', $2::uuid, NULLIF($3,'')::uuid, NULLIF($4,'')::uuid) RETURNING id::text`,
		"task": `INSERT INTO tasks (title, description, priority, status, created_by, infrastructure_id, assigned_group_id)
			VALUES ($1, '', 'medium', 'open', $2::uuid, NULLIF($3,'')::uuid, NULLIF($4,'')::uuid) RETURNING id::text`,
		"maintenance_task": `INSERT INTO maintenance_tasks (title, description, priority, status, due_date, created_by, infrastructure_id, assigned_group_id)
			VALUES ($1, '', 'medium', 'open', NOW(), $2::uuid, NULLIF($3,'')::uuid, NULLIF($4,'')::uuid) RETURNING id::text`,
	}[kind]
	out := map[string]string{}
	for name, at := range map[string][2]string{
		"A": {e.infraA, ""}, "B": {e.infraB, ""}, "ohne": {e.infraNo, ""}, "grpB": {"", e.groupB}, "frei": {"", ""},
	} {
		if kind == "maintenance_task" && at[0] == "" { // Wartungsaufträge haben immer eine Anlage
			continue
		}
		out[name] = e.one(q, kind+" "+name+" "+e.sfx, e.creator, at[0], at[1])
	}
	return out
}

func (e *viewScopeEnv) request(uid, role, method, path string) *http.Request {
	u := &users.User{ID: uid, Role: users.Role(role), Active: true}
	return httptest.NewRequest(method, path, nil).WithContext(context.WithValue(e.ctx, "user", u))
}

// seen: welche der Datensätze die Person sieht – Liste und Einzelprüfungen müssen dasselbe ergeben.
func (e *viewScopeEnv) seen(uid, role, kind string, recs map[string]string) string {
	e.t.Helper()
	r := e.request(uid, role, http.MethodGet, "/x")
	list := e.h.scopeAllowedIDs(r, kind)
	s := e.h.requestScope(r)
	var out []string
	for name, id := range recs {
		ok := list.OK(id)
		if got := e.h.recordInScope(e.ctx, s, kind, id); got != ok {
			e.t.Errorf("%s %s: Liste %v, recordInScope %v", kind, name, ok, got)
		}
		if got := e.h.canViewRec(r, kind, id); got != ok {
			e.t.Errorf("%s %s: Liste %v, canViewRec %v", kind, name, ok, got)
		}
		if ok {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func TestViewScopeRule(t *testing.T) {
	e := newViewScopeEnv(t)
	kinds := map[string][2]string{ // Art: Ansichtsrecht, Bearbeiten-Recht
		"fault": {"faults.view", "faults.edit"}, "ticket": {"tickets.view", "tickets.edit"},
		"task": {"tasks.view", "tasks.edit"}, "maintenance_task": {"maintenance.view", "maintenance.edit"},
	}
	for kind, p := range kinds {
		view, edit := p[0], p[1]
		area := strings.SplitN(view, ".", 2)[0]
		recs := e.records(kind)
		check := func(name, role, want string, prepare ...func(uid string)) string {
			t.Helper()
			uid := e.user(kind+name, role)
			for _, f := range prepare {
				f(uid)
			}
			var exists []string
			for _, n := range strings.Split(want, ",") {
				if recs[n] != "" {
					exists = append(exists, n)
				}
			}
			want = strings.Join(exists, ",")
			if got := e.seen(uid, role, kind, recs); got != want {
				t.Errorf("%s %s: sieht %q, erwartet %q", kind, name, got, want)
			}
			return uid
		}
		override := func(perm string, granted bool, dept string) func(string) {
			return func(uid string) {
				e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
					SELECT $1::uuid, id, $3, NULLIF($4,'')::uuid FROM permissions WHERE key = $2`, uid, perm, granted, dept)
				if err := e.rb.RefreshCache(e.ctx); err != nil {
					t.Fatal(err)
				}
			}
		}
		all := "A,B,frei,grpB,ohne"
		check("admin", "admin", all)
		check("global", e.role(kind+"g", "", view), all)
		check("nurA", e.role(kind+"a", "", view+"@"+e.depA), "A,frei,ohne")
		check("nurB", e.role(kind+"b", "", view+"@"+e.depB), "B,frei,grpB,ohne")
		check("ohne", e.role(kind+"n", ""), "")
		check("bearbeiten", e.role(kind+"e", "", edit+"@"+e.depB), "B,frei,grpB,ohne")
		check("bereichsadmin", e.role(kind+"ba", "", area+".admin@"+e.depA), "A,frei,ohne")
		check("einzelrecht", e.role(kind+"o", ""), "B,frei,grpB,ohne", override(view, true, e.depB))
		check("verbot", e.role(kind+"v", "", view, edit), "", override(view, false, ""))
		// Die Abteilung der Rolle begrenzt zusätzlich (Weg A): sie kennt nur die Abteilung der Anlage
		check("rolleA", e.role(kind+"r", e.depA, view), "A,frei,grpB,ohne")
		check("rolleA-rechtB", e.role(kind+"rb", e.depA, view+"@"+e.depB), "frei,grpB,ohne")
		// beteiligt: immer, auch ohne Recht
		part := e.role(kind+"p", "")
		check("beteiligt", part, "B", func(uid string) {
			col := "assigned_to"
			if kind == "task" {
				col = "responsible_to"
			}
			e.exec(`UPDATE `+scopeTables[kind].table+` SET `+col+` = $1::uuid WHERE id = $2::uuid`, uid, recs["B"])
		})
	}
}

func TestViewScopeWays(t *testing.T) {
	e := newViewScopeEnv(t)
	f := e.records("fault")
	roleA := e.role("wege", "", "faults.view@"+e.depA)
	uid := e.user("wege", roleA)
	asA := func(method, path string) *http.Request { return e.request(uid, roleA, method, path) }

	// Web: Detail, Unterwege
	mw := e.h.DepartmentScopeMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	for path, want := range map[string]int{
		"/faults/" + f["A"]:                http.StatusTeapot,
		"/faults/" + f["B"]:                http.StatusForbidden,
		"/records/history/fault/" + f["B"]: http.StatusForbidden,
		"/attachments/fault/" + f["B"]:     http.StatusForbidden,
		"/faults/" + f["grpB"] + "/print":  http.StatusForbidden,
	} {
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, asA(http.MethodGet, path))
		if rec.Code != want {
			t.Errorf("%s: %d, erwartet %d", path, rec.Code, want)
		}
	}

	// Schnittstelle: Einzelabruf und Liste
	tok, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte("test-secret"))
	api := e.h.APIDepartmentScope(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": []map[string]string{{"id": f["A"]}, {"id": f["B"]}}})
	}))
	call := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		api.ServeHTTP(rec, r)
		return rec
	}
	if rec := call("/api/v1/faults"); !strings.Contains(rec.Body.String(), f["A"]) || strings.Contains(rec.Body.String(), f["B"]) {
		t.Errorf("API-Liste: %s", rec.Body)
	}
	if rec := call("/api/v1/faults/" + f["B"]); rec.Code != http.StatusForbidden {
		t.Errorf("API-Einzelabruf fremd: %d", rec.Code)
	}

	// Widget-Zahl und -Liste
	if _, err := loadStatFaults(e.h, e.ctx, uid, WidgetInstance{}, nil); err != nil {
		t.Fatal(err)
	}
	mine, err := loadListFaults(e.h, e.ctx, uid, WidgetInstance{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(mine); strings.Contains(string(b), f["B"]) {
		t.Errorf("Widget zeigt fremde Störung: %s", b)
	}

	// Anlagen-Historie und Reiter „Vorgänge“ der fremden Halle
	hreq := asA(http.MethodGet, "/infrastructure/"+e.infraB+"/history")
	hist, err := e.h.loadInfraHistory(e.ctx, hreq, e.infraB, parseInfraHistoryFilter(hreq), 50)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(hist); strings.Contains(string(b), f["B"]) {
		t.Errorf("Anlagen-Historie zeigt fremde Störung")
	}
	recs, err := e.h.loadInfraRecords(e.ctx, asA(http.MethodGet, "/infrastructure/"+e.infraB+"/records"), e.infraB)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(recs); strings.Contains(string(b), f["B"]) {
		t.Errorf("Reiter Vorgänge zeigt fremde Störung")
	}

	// Alarmseite
	if e.h.pushMayView(asA(http.MethodGet, "/push/alert/x"), pushAlertView{RefType: "fault", RefID: f["B"]}) {
		t.Error("Alarmseite: fremde Störung sichtbar")
	}
	if !e.h.pushMayView(asA(http.MethodGet, "/push/alert/x"), pushAlertView{RefType: "fault", RefID: f["A"]}) {
		t.Error("Alarmseite: eigene Abteilung nicht sichtbar")
	}
	if !e.h.pushMayView(asA(http.MethodGet, "/push/alert/x"), pushAlertView{RefType: "fault", RefID: f["B"], Recipient: true}) {
		t.Error("Alarmseite: Empfänger ausgesperrt")
	}

	// Zuweisen an eine Person ohne Ansichtsrecht bleibt möglich (sie wird damit beteiligt)
	target := e.user("ziel", e.role("zielrolle", ""))
	if !e.h.boardAssigneeOK(e.ctx, target, "fault", f["B"]) {
		t.Error("Zuweisen an Person ohne Ansichtsrecht abgelehnt")
	}

	// Gast ohne Anmeldung (Leitstand, Infobildschirm): unverändert
	if s := e.h.deptScopeFor(e.ctx, "", ""); s != nil && !e.h.recordInScope(e.ctx, s, "fault", f["B"]) {
		t.Error("Gast eingeschränkt")
	}

	// Datenbankfehler: nie „alles“
	dead, cancel := context.WithCancel(e.ctx)
	cancel()
	s, err := e.h.deptScopeForErr(dead, uid, roleA)
	if err == nil {
		t.Error("abgebrochener Kontext: kein Fehler")
	}
	if e.h.recordInScope(e.ctx, s, "fault", f["B"]) {
		t.Error("nach Ladefehler ist die fremde Störung sichtbar")
	}
}
