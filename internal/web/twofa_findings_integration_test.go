//go:build integration

// Zwei-Faktor-Anmeldung, Befunde der Prüfung vom 28.12.2026: je Befund ein fester Test.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TwoFactor ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/rbac"
	"pdh/internal/core/totp"
	"pdh/internal/core/users"
)

// limited: Kontext einer Anfrage, in der die Person ohne zweiten Faktor handelt.
func (f *tfaEnv) limited(uid string) context.Context {
	ctx, _ := withTFA(f.ctx)
	tfaLimit(ctx, uid)
	return ctx
}

func (f *tfaEnv) fails(uid string) string {
	return f.id(`SELECT fails::text FROM user_totp WHERE user_id = $1::uuid`, uid)
}

func (f *tfaEnv) noTOTPAdmin() {
	f.t.Helper()
	if ok, err := f.h.totpAdminExists(f.ctx, ""); err != nil || ok {
		f.t.Skip("weitere Administratoren mit zweitem Faktor in der Datenbank")
	}
}

// ── W1 ───────────────────────────────────────────────────────

// Die Schnittstelle liest mit den Rechten der Sitzung, nicht mit der vollen Rolle des Kontos.
func TestTwoFactorAPIReadsLimited(t *testing.T) {
	f := newTFAEnv(t)
	home, foreign := f.dept("ZZ-Heim"), f.dept("ZZ-Fremd")
	uid, login := authAccount(f.atEnv, "zz-api", "admin", "richtig", false)
	other, _ := authAccount(f.atEnv, "zz-api2", "admin", "richtig", false)
	f.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, uid, home)
	ticket := func(dept string) string {
		return f.id(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id)
			VALUES ($1, '', 'medium', 'open', $2::uuid, $3::uuid) RETURNING id::text`, "ZZ "+f.sfx, other, f.infra("ZZ-"+dept[:8], dept, ""))
	}
	own, alien := ticket(home), ticket(foreign)
	f.warm()
	f.enrol(other)
	api, _, status, msg := f.h.apiLoginCheck(insideReq(f.a.inR(4)), login, "richtig")
	if api == "" {
		t.Fatal(status, msg)
	}
	get := func(id string) int {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/tickets/"+id, nil)
		r.Header.Set("Authorization", "Bearer "+api)
		r.RemoteAddr = f.a.inR(4)
		rec := httptest.NewRecorder()
		f.h.TwoFactorMiddleware(f.h.APIDepartmentScope(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))).ServeHTTP(rec, r)
		return rec.Code
	}
	if a, b := get(own), get(alien); a != http.StatusOK || b != http.StatusOK {
		t.Fatalf("Regel aus: %d %d", a, b)
	}
	f.setSwitch("on")
	if a, b := get(own), get(alien); a != http.StatusOK || b != http.StatusForbidden {
		t.Errorf("Regel an: eigene %d, fremde Abteilung %d", a, b)
	}

	// Rolle nur über die Benutzer-ID geladen
	ctx := f.limited(uid)
	if role, err := f.h.roleOf(ctx, uid); err != nil || !rbac.IsLimited(role) {
		t.Errorf("roleOf: %q %v", role, err)
	}
	if u, err := f.h.loadPerson(ctx, uid); err != nil || !rbac.IsLimited(string(u.Role)) {
		t.Errorf("loadPerson: %v", err)
	}
	if u, err := f.h.loadAccount(ctx, uid); err != nil || u.Role != users.RoleAdmin {
		t.Errorf("loadAccount: %v", err)
	}
	if d, err := loadStatDirectory(f.h, ctx, uid, WidgetInstance{}, nil); err != nil || d.(statData).Value != "–" {
		t.Errorf("Kachel domainctl ohne zweiten Faktor: %+v %v", d, err)
	}
	if d, err := loadStatDirectory(f.h, f.ctx, uid, WidgetInstance{}, nil); err != nil || d.(statData).Value == "–" {
		t.Errorf("Kachel domainctl mit vollen Rechten: %+v %v", d, err)
	}
	profile := "00000000-0000-7000-8000-000000000001"
	if vis := f.h.syncVisibleForUID(ctx, uid); vis != nil && vis(profile) { // nil = nichts zeigen
		t.Error("Herkunft aus einem Fremdsystem ohne zweiten Faktor sichtbar")
	}
	if vis := f.h.syncVisibleForUID(f.ctx, uid); vis == nil || !vis(profile) {
		t.Error("Herkunft mit vollen Rechten nicht sichtbar")
	}
}

// ── W2, K4 ───────────────────────────────────────────────────

// sightSet: alles, was die Person in diesem Kontext mit dieser Rolle sieht, als Menge „Prüfung Gegenstand“.
func (f *tfaEnv) sightSet(ctx context.Context, uid, role string, recs map[string][]string, depts, plants []string) map[string]bool {
	f.t.Helper()
	h, out := f.h, map[string]bool{}
	add := func(ok bool, what ...string) {
		if ok {
			out[strings.Join(what, " ")] = true
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(context.WithValue(ctx, "user", &users.User{ID: uid, Role: users.Role(role), Active: true}))
	r = r.WithContext(adminActorCtx(r, getUser(r)))
	ctx = r.Context()
	subtree := map[string][]string{}
	in := func(all bool, roots []string, d string) bool { // Abteilung d in der Grenze (samt Unterabteilungen)
		if all || len(roots) == 0 {
			return all
		}
		key := strings.Join(roots, ",")
		sub, ok := subtree[key]
		if !ok {
			var err error
			sub, err = h.deptSubtree(ctx, roots)
			f.must(err)
			subtree[key] = sub
		}
		return slices.Contains(sub, d)
	}
	cs := h.constructionSightFor(ctx, uid, role)
	for i, p := range plants {
		add(!cs.Locked(p), "constructionSightFor", p)
		add(!h.constructionSight(r).Locked(p), "constructionSight", p)
		add(!h.constructionSightForUID(ctx, uid).Locked(p), "constructionSightForUID", p)
		add(h.downtimeSees(uid, role, []string{depts[i/2]}), "downtimeSees", p)
	}
	full, err := h.deptScopeForErr(ctx, uid, role)
	f.must(err)
	roleOnly, err := h.roleScopeForErr(ctx, uid, role)
	f.must(err)
	views, err := h.workViewsFor(ctx, uid, role)
	f.must(err)
	for ref, ids := range recs {
		sights := map[string]*idSight{
			"deptScopeForErr":  h.allowedIDsFor(ctx, full, ref),
			"deptScopeFor":     h.allowedIDsFor(ctx, h.deptScopeFor(ctx, uid, role), ref),
			"roleScopeForErr":  h.allowedIDsFor(ctx, roleOnly, ref),
			"requestScope":     h.allowedIDsFor(ctx, h.requestScope(r), ref),
			"requestRoleScope": h.allowedIDsFor(ctx, h.requestRoleScope(r), ref),
			"scopeForUserID":   h.allowedIDsFor(ctx, h.scopeForUserID(ctx, uid), ref),
		}
		for _, id := range ids {
			for name, s := range sights {
				add(s.OK(id), name, ref, id)
			}
			add(h.recordInScope(ctx, full, ref, id), "recordInScope", ref, id)
			add(!h.recordLocked(ctx, uid, role, ref, id), "recordLocked", ref, id)
			add(h.boardSees(ctx, uid, role, ref, id), "boardSees", ref, id)
			add(h.canViewRec(r, ref, id), "canViewRec", ref, id)
			if ref == "task" {
				add(h.budgetTaskSees(r, h.requestRoleScope(r), id), "budgetTaskSees", ref, id)
			}
			if h.recordInvolved(ctx, uid, ref, id) { // Beteiligung gilt nur innerhalb der Stammabteilungs-Grenze
				add(!h.gateSubject(uid, role) || !h.adminHomeRecordBlocked(ctx, uid, role, ref, id), "beteiligt", ref, id)
			}
			for _, p := range []string{"tickets.edit", "infrastructure.edit"} {
				add(h.recordPermFor(ctx, uid, role, p, ref, id), "recordPermFor", p, ref, id)
			}
		}
	}
	homes := h.adminHomeDepts(ctx, uid, role)
	shiftAll, shiftDepts, err := h.shiftPDFDepts(ctx, uid, role)
	f.must(err)
	for _, d := range depts {
		add(len(homes) == 0 || in(false, homes, d), "adminHomeDepts", d)
		add(shiftAll || slices.Contains(shiftDepts, d), "shiftPDFDepts", d)
		for kind := range workViewPerms {
			v, some := views[kind]
			add(!some || slices.Contains(v, d), "workViewsFor", kind, d)
		}
		for _, p := range []string{"tickets.view", "energy.view", "setup.view", "lab.view", "inventory.view", "system.manage_users"} {
			all, roots := h.scopeHome(r, p)
			add(in(all, roots, d), "scopeHome", p, d)
			all, roots, _ = h.viewMode(r, p)
			add(in(all, roots, d), "viewMode", p, d)
			all, roots, _, err = h.permScopeOf(ctx, getUser(r), p)
			f.must(err)
			add(in(all, roots, d), "permScopeOf", p, d)
		}
	}
	vis := h.syncProfileVisible(ctx, uid, role)
	add(vis != nil && vis("00000000-0000-7000-8000-000000000001"), "syncProfileVisible")
	perms, err := h.rbac.ListPermissions(ctx)
	f.must(err)
	for _, p := range perms {
		all, roots := h.rbac.Scope(uid, role, p.Key)
		for _, d := range depts {
			add(in(all, roots, d), "Scope", p.Key, d)
		}
	}
	return out
}

// Ohne zweiten Faktor sieht niemand mehr als mit – über alle Sichtfunktionen, auch bei Rollen mit eigener Abteilung
// und bei der Stammabteilungs-Grenze der Administratoren. Bei ausgeschalteter Regel ändert sich nichts.
func TestTwoFactorSightSubset(t *testing.T) {
	f := newTFAEnv(t)
	a, b, c := f.dept("ZZ-A"), f.dept("ZZ-B"), f.dept("ZZ-C")
	f.exec(`UPDATE departments SET parent_id = $2::uuid WHERE id = $1::uuid`, c, b)
	maker := f.user("zz-maker", "user", false)
	depts := []string{a, b, c}
	recs, plants := map[string][]string{}, []string{}
	del := func(table, id string) {
		t.Cleanup(func() { _, _ = f.pool.Exec(context.Background(), `DELETE FROM `+table+` WHERE id = $1::uuid`, id) })
	}

	// Personen: Rolle an Abteilung B gebunden (Stammabteilung A, B oder keine), Administratoren, einfache Rolle
	role := "zz_rolle_" + f.sfx
	rid := f.id(`INSERT INTO roles (key, label, level, department_id) VALUES ($1, $1, 10, $2::uuid) RETURNING id::text`, role, b)
	del("roles", rid)
	f.exec(`INSERT INTO role_permissions (role_id, permission_id) SELECT $1::uuid, id FROM permissions WHERE key NOT LIKE 'system.%'`, rid)
	person := func(name, role, home string) string {
		u := f.user(name, role, false)
		f.exec(`UPDATE users SET department_id = NULLIF($2, '')::uuid WHERE id = $1::uuid`, u, home)
		return u
	}
	people := map[string]string{
		"rolle-B-daheim-A": person("zz-p1", role, a), "rolle-B-daheim-B": person("zz-p2", role, b), "rolle-B-ohne": person("zz-p3", role, ""),
		"admin-A": person("zz-p4", "admin", a), "admin-ohne": person("zz-p5", "admin", ""), "user-A": person("zz-p6", "user", a),
	}
	project := f.id(`INSERT INTO projects (name, status, created_by) VALUES ($1, 'active', $2::uuid) RETURNING id::text`, "ZZ-Bau "+f.sfx, maker)
	del("projects", project)
	recs["project"] = []string{project}
	inserts := map[string]string{
		"ticket":           `INSERT INTO tickets (title, description, priority, status, infrastructure_id, created_by) VALUES ('ZZ', '', 'medium', 'open', $1::uuid, $2::uuid)`,
		"fault":            `INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by) VALUES ('ZZ', '', 'low', 'detected', $1::uuid, $2::uuid)`,
		"task":             `INSERT INTO tasks (title, status, infrastructure_id, created_by) VALUES ('ZZ', 'open', $1::uuid, $2::uuid)`,
		"maintenance_task": `INSERT INTO maintenance_tasks (title, priority, status, due_date, infrastructure_id, created_by) VALUES ('ZZ', 'low', 'open', now() + interval '1 day', $1::uuid, $2::uuid)`,
		"maintenance_plan": `INSERT INTO maintenance_plans (name, infrastructure_id, created_by) VALUES ('ZZ', $1::uuid, $2::uuid)`,
		"downtime":         `INSERT INTO downtimes (infrastructure_id, started_at, ended_at, created_by) VALUES ($1::uuid, now() - interval '2 hours', now() - interval '1 hour', $2::uuid)`,
		meterRef:           `INSERT INTO energy_meters (meter_key, name, infrastructure_id, created_by) VALUES (gen_random_uuid()::text, 'ZZ', $1::uuid, $2::uuid)`,
		labOrderRef:        `INSERT INTO lab_orders (title, status, infrastructure_id, created_by) VALUES ('ZZ', 'in_test', $1::uuid, $2::uuid)`,
		setupRef: `INSERT INTO setup_times (started_at, reason_id, origin, status, max_minutes, grace_minutes, infrastructure_id, created_by)
			VALUES (now(), (SELECT id FROM setup_reasons ORDER BY sort LIMIT 1), 'manual', 'running', 120, 15, $1::uuid, $2::uuid)`,
	}
	for i, d := range depts {
		p := f.infra("ZZ-P"+strconv.Itoa(i)+" ", d, "")
		q := f.infra("ZZ-Q"+strconv.Itoa(i)+" ", d, "") // im Bau
		plants = append(plants, p, q)
		for _, at := range []string{p, q} {
			for n, who := range []string{maker, people["rolle-B-daheim-A"], people["admin-A"]} {
				for ref, sql := range inserts {
					if n > 0 && ref != "ticket" && ref != "downtime" {
						continue // eigene Vorgänge der Personen: zwei Arten genügen (je Anlage läuft nur eine Rüstzeit)
					}
					id := f.id(sql+` RETURNING id::text`, at, who)
					del(scopeTables[ref].table, id)
					recs[ref] = append(recs[ref], id)
				}
			}
		}
		f.exec(`UPDATE infrastructure SET construction_project_id = $2::uuid, construction_since = now() WHERE id = $1::uuid`, q, project)
		t.Cleanup(func() {
			_, _ = f.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, q)
		})
	}
	f.warm()

	diff := func(x, y map[string]bool) []string {
		var out []string
		for k := range x {
			if !y[k] {
				out = append(out, k)
			}
		}
		sort.Strings(out)
		return out
	}
	for _, mode := range []string{"off", "on"} {
		f.setting(adminHomeSetting, mode)
		adminHomeModeCache.Lock()
		adminHomeModeCache.val = ""
		adminHomeModeCache.Unlock()
		for name, uid := range people {
			plain := f.id(`SELECT role::text FROM users WHERE id = $1::uuid`, uid)
			f.setSwitch("off")
			full := f.sightSet(f.ctx, uid, plain, recs, depts, plants)
			ctx := f.limited(uid)
			if got := f.h.limitRole(ctx, uid, plain); got != plain {
				t.Fatalf("%s: Regel aus, Rolle %q", name, got)
			}
			off := f.sightSet(ctx, uid, plain, recs, depts, plants)
			if d := append(diff(full, off), diff(off, full)...); len(d) > 0 {
				t.Errorf("%s (Stammabteilung %s): Regel aus ändert die Sicht: %s", name, mode, d[0])
			}
			f.setSwitch("on")
			ctx = f.limited(uid)
			marked := f.h.limitRole(ctx, uid, plain)
			if !rbac.IsLimited(marked) {
				t.Fatalf("%s: nicht beschränkt", name)
			}
			part := f.sightSet(ctx, uid, marked, recs, depts, plants)
			if d := diff(part, full); len(d) > 0 {
				t.Errorf("%s (Stammabteilung %s): ohne zweiten Faktor mehr Sicht als mit (%d), z. B. %s", name, mode, len(d), strings.Join(d[:min(3, len(d))], " | "))
			}
			t.Logf("%s (Stammabteilung %s): mit %d, ohne %d", name, mode, len(full), len(part))
			if len(part) > len(full) || (name == "admin-A" && len(part) == len(full)) {
				t.Errorf("%s: Beschränkung wirkt nicht (%d von %d)", name, len(part), len(full))
			}
		}
	}
	f.setSwitch("off")
}

// ── W3 ───────────────────────────────────────────────────────

// Am Spiegel: falsche Codes bremsen, ein Code gilt auch bei gleichzeitigen Anfragen nur einmal.
func TestTwoFactorMirrorBrake(t *testing.T) {
	f := newTFAEnv(t)
	uid, _ := authAccount(f.atEnv, "zz-spiegel", "admin", "richtig", false)
	secret, _ := f.enrol(uid)
	f.h.mirror = MirrorInfo{On: true}
	defer func() { f.h.mirror = MirrorInfo{} }()

	good := f.code(secret)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if res, err := f.h.totpCheck(f.ctx, uid, good, ""); err == nil && res.OK {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if ok != 1 {
		t.Errorf("derselbe Code gleichzeitig: %d mal angenommen", ok)
	}
	f.now = f.now.Add(time.Hour)
	var last totpResult
	for i := 0; i < throttleFreeFails+1; i++ {
		last, _ = f.h.totpCheck(f.ctx, uid, "000000", "")
	}
	if last.Wait <= 0 {
		t.Error("keine Wartezeit nach falschen Codes")
	}
	if res, _ := f.h.totpCheck(f.ctx, uid, f.code(secret), ""); res.OK {
		t.Error("am Spiegel keine Bremse")
	}
	f.now = f.now.Add(time.Hour)
	if res, err := f.h.totpCheck(f.ctx, uid, f.code(secret), ""); err != nil || !res.OK {
		t.Errorf("nach der Wartezeit abgelehnt: %+v %v", res, err)
	}
}

// Falsche Codes zählen auch am Absender – sonst probiert eine Adresse viele Konten durch.
func TestTwoFactorSenderBrake(t *testing.T) {
	f := newTFAEnv(t)
	uid, login := authAccount(f.atEnv, "zz-absender", "user", "richtig", false)
	secret, _ := f.enrol(uid)
	pending := setCookieValue(f.login(login), twoFACookie)
	post := func(code string) *httptest.ResponseRecorder {
		return f.serve(f.h.LoginTwoFactorPost, http.MethodPost, "/login/2fa", url.Values{"code": {code}}, pending)
	}
	skey := senderKeys(f.h.requestOrigin(insideReq(f.a.inR(3))))[0]
	post("000000")
	if n := f.id(`SELECT COALESCE((SELECT fails::text FROM auth_throttle WHERE key = $1), '0')`, skey); n != "1" {
		t.Errorf("Fehlversuch am Absender: %s", n)
	}
	for i := 0; i < senderLimit(skey); i++ { // andere Konten derselben Adresse
		_, _, err := f.h.authThrottle().FailBoth(f.ctx, "", []string{skey}, f.now)
		f.must(err)
	}
	if rec := post(f.code(secret)); setCookieValue(rec, "pdh_token") != nil {
		t.Error("gesperrter Absender kommt mit dem Code herein")
	}
	if n := f.fails(uid); n != "1" {
		t.Errorf("gesperrter Absender zählt am Konto weiter: %s", n)
	}
}

// ── C1 ───────────────────────────────────────────────────────

func (f *tfaEnv) changePassword(cookie *http.Cookie, pw string) *httptest.ResponseRecorder {
	return f.serve(f.h.LoginChangePost, http.MethodPost, "/login/change", url.Values{"password": {pw}, "password2": {pw}}, cookie)
}

// Pflichtwechsel: erst der Code, dann das neue Kennwort, danach keine zweite Frage.
func TestTwoFactorBeforePasswordChange(t *testing.T) {
	f := newTFAEnv(t)
	uid, login := authAccount(f.atEnv, "zz-wechsel", "user", "richtig", false)
	secret, _ := f.enrol(uid)
	f.exec(`UPDATE users SET must_change_password = true WHERE id = $1::uuid`, uid)
	hash := func() string { return f.id(`SELECT password_hash FROM users WHERE id = $1::uuid`, uid) }

	rec := f.login(login)
	pending := setCookieValue(rec, twoFACookie)
	if setCookieValue(rec, pwChangeCookie) != nil || pending == nil {
		t.Fatalf("Wechsel vor dem Code: %s", rec.Header().Get("Location"))
	}
	before := hash()
	// ein Wechsel-Token ohne Nachweis (vor dem Einrichten ausgestellt) ändert nichts
	u, err := f.h.loadAccount(f.ctx, uid)
	f.must(err)
	old, err := f.h.users.IssueToken(u, pwChangeTTL, map[string]interface{}{"scope": pwChangeScope})
	f.must(err)
	rec = f.changePassword(&http.Cookie{Name: pwChangeCookie, Value: old}, "Neu-Kennwort-2026!x")
	if hash() != before || setCookieValue(rec, "pdh_token") != nil || rec.Header().Get("Location") != "/login/2fa" {
		t.Fatalf("Kennwort ohne Code geändert: %v %s", hash() != before, rec.Header().Get("Location"))
	}
	rec = f.serve(f.h.LoginTwoFactorPost, http.MethodPost, "/login/2fa", url.Values{"code": {f.code(secret)}}, pending)
	change := setCookieValue(rec, pwChangeCookie)
	if setCookieValue(rec, "pdh_token") != nil || change == nil || !strings.HasPrefix(rec.Header().Get("Location"), "/login/change") {
		t.Fatalf("nach dem Code kein Wechsel: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	state := func() bool {
		r := httptest.NewRequest(http.MethodPost, "/login/change", nil)
		r.AddCookie(change)
		_, mfa, _ := f.h.pwChangeState(r)
		return mfa
	}
	if !state() {
		t.Error("Wechsel-Token ohne Nachweis des zweiten Schritts")
	}
	rec = f.changePassword(change, "Neu-Kennwort-2026!x")
	tok := setCookieValue(rec, "pdh_token")
	if hash() == before || tok == nil {
		t.Fatalf("Wechsel: %d %s", rec.Code, rec.Body.String())
	}
	if !f.h.parseSessionToken(tok.Value).mfa {
		t.Error("Sitzung nach Code und Wechsel ohne zweiten Faktor")
	}
	// wurde der zweite Faktor inzwischen zurückgesetzt, gilt der Nachweis nicht mehr
	f.must(ResetTwoFactor(f.ctx, f.pool, uid))
	if state() {
		t.Error("Nachweis überlebt das Zurücksetzen")
	}
}

// Pflicht-Einrichten mit fälligem Wechsel: erst einrichten, dann das neue Kennwort.
func TestTwoFactorEnrolBeforePasswordChange(t *testing.T) {
	f := newTFAEnv(t)
	f.noTOTPAdmin()
	uid, login := authAccount(f.atEnv, "zz-zwang2", "admin", "richtig", false)
	t.Cleanup(func() { f.setSwitch("off"); f.must(ResetTwoFactor(f.ctx, f.pool, uid)) })
	f.exec(`UPDATE users SET must_change_password = true WHERE id = $1::uuid`, uid)
	f.setSwitch("on")
	rec := f.login(login)
	pending := setCookieValue(rec, twoFACookie)
	if pending == nil || setCookieValue(rec, pwChangeCookie) != nil {
		t.Fatal("Wechsel ohne abgeschlossenen zweiten Schritt angeboten")
	}
	secret, err := f.h.totpPending(f.ctx, uid, false)
	f.must(err)
	rec = f.serve(f.h.LoginTwoFactorPost, http.MethodPost, "/login/2fa", url.Values{"code": {f.code(secret)}}, pending)
	if setCookieValue(rec, "pdh_token") != nil || setCookieValue(rec, pwChangeCookie) == nil || strings.Count(rec.Body.String(), "<code") < 10 ||
		!strings.Contains(rec.Body.String(), `href="/login/change`) {
		t.Fatalf("nach dem Einrichten: %d %s", rec.Code, rec.Body.String())
	}
}

// ── C2 ───────────────────────────────────────────────────────

// Zurücksetzen und Code-Prüfung sperren in derselben Reihenfolge: keine gegenseitige Blockade.
func TestTwoFactorResetLockOrder(t *testing.T) {
	f := newTFAEnv(t)
	uid, _ := authAccount(f.atEnv, "zz-sperre", "user", "richtig", false)
	f.enrol(uid)
	tx, err := f.pool.Begin(f.ctx) // wie totpCheck: erst user_totp, dann user_totp_backup
	f.must(err)
	defer tx.Rollback(f.ctx)
	_, err = tx.Exec(f.ctx, `SELECT 1 FROM user_totp WHERE user_id = $1::uuid FOR UPDATE`, uid)
	f.must(err)
	done := make(chan error, 1)
	go func() { done <- ResetTwoFactor(f.ctx, f.pool, uid) }()
	for i := 0; i < 100; i++ { // warten, bis das Zurücksetzen an der Sperre steht
		if f.id(`SELECT count(*)::text FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%user_totp%'`) != "0" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err = tx.Exec(f.ctx, `UPDATE user_totp_backup SET used_at = now() WHERE user_id = $1::uuid`, uid); err != nil {
		t.Errorf("Code-Prüfung blockiert: %v", err)
	}
	_ = tx.Commit(f.ctx)
	if err := <-done; err != nil {
		t.Errorf("Zurücksetzen: %v", err)
	}
}

// ── C3, K2 ───────────────────────────────────────────────────

// Jede Antwort mit Schlüssel oder Ersatzcodes ist nicht zwischenspeicherbar; der Schlüssel des Pflicht-Einrichtens ist
// bei jeder Anmeldung neu, gilt aber innerhalb derselben Anmeldung weiter.
func TestTwoFactorForcedSecret(t *testing.T) {
	f := newTFAEnv(t)
	f.noTOTPAdmin()
	uid, login := authAccount(f.atEnv, "zz-geheim", "admin", "richtig", false)
	t.Cleanup(func() { f.setSwitch("off"); f.must(ResetTwoFactor(f.ctx, f.pool, uid)) })
	f.setSwitch("on")
	seen, err := f.h.totpPending(f.ctx, uid, false) // früher angezeigt, nie bestätigt
	f.must(err)
	page := func(c *http.Cookie) *httptest.ResponseRecorder {
		return f.serve(f.h.LoginTwoFactorPage, http.MethodGet, "/login/2fa", nil, c)
	}
	post := func(c *http.Cookie, code string) *httptest.ResponseRecorder {
		return f.serve(f.h.LoginTwoFactorPost, http.MethodPost, "/login/2fa", url.Values{"code": {code}}, c)
	}
	first := setCookieValue(f.login(login), twoFACookie)
	s1, err := f.h.totpPending(f.ctx, uid, false)
	f.must(err)
	if string(s1) == string(seen) {
		t.Error("altes offenes Geheimnis wieder verwendet")
	}
	shown := groupSecret(totp.EncodeSecret(s1))
	if !strings.Contains(page(first).Body.String(), shown) {
		t.Fatal("Schlüssel nicht gezeigt")
	}
	rec := post(first, "000000") // falsch: derselbe Schlüssel bleibt, Antwort nicht speicherbar
	if !strings.Contains(rec.Body.String(), shown) || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Fehlerantwort: Schlüssel %v, Cache-Control %q", strings.Contains(rec.Body.String(), shown), rec.Header().Get("Cache-Control"))
	}
	second := setCookieValue(f.login(login), twoFACookie)
	s2, err := f.h.totpPending(f.ctx, uid, false)
	f.must(err)
	if strings.Contains(page(first).Body.String(), groupSecret(totp.EncodeSecret(s2))) {
		t.Error("die ältere Anmeldung zeigt den Schlüssel der neuen")
	}
	if rec = post(first, f.code(s2)); setCookieValue(rec, "pdh_token") != nil {
		t.Error("die ältere Anmeldung bestätigt den Schlüssel der neuen")
	}
	if rec = post(second, f.code(s2)); setCookieValue(rec, "pdh_token") == nil || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Einrichten: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
}

// Neues Kennwort: die offene Einrichtung verfällt, eine bestätigte bleibt.
func TestTwoFactorPasswordChangeDropsOpenSecret(t *testing.T) {
	f := newTFAEnv(t)
	uid, _ := authAccount(f.atEnv, "zz-offen", "user", "richtig", false)
	_, err := f.h.totpPending(f.ctx, uid, false)
	f.must(err)
	f.must(f.h.users.SetPassword(f.ctx, uid, "Neu-Kennwort-2026!x"))
	if n := f.id(`SELECT count(*)::text FROM user_totp WHERE user_id = $1::uuid`, uid); n != "0" {
		t.Error("offene Einrichtung überlebt den Kennwortwechsel")
	}
	f.enrol(uid)
	f.must(f.h.users.SetPassword(f.ctx, uid, "Neu-Kennwort-2027!x"))
	if has, _ := f.h.totpActive(f.ctx, uid); !has {
		t.Error("eingerichteter Faktor durch den Kennwortwechsel verloren")
	}
}

// ── W6 ───────────────────────────────────────────────────────

func TestTwoFactorNextcloudStart(t *testing.T) {
	f := newTFAEnv(t)
	t.Setenv("PDH_NEXTCLOUD_SSO_SECRET", "nc-test-geheim")
	with, _ := authAccount(f.atEnv, "zz-nc1", "admin", "richtig", false)
	without, _ := authAccount(f.atEnv, "zz-nc2", "admin", "richtig", false)
	secret, _ := f.enrol(with)
	f.exec(`UPDATE users SET nextcloud_user_id = 'zznc-' || id::text WHERE id = ANY($1::uuid[])`, []string{with, without})
	f.warm()
	start := func(uid string) *httptest.ResponseRecorder {
		user, ts := "zznc-"+uid, strconv.FormatInt(time.Now().Unix(), 10)
		q := url.Values{"user": {user}, "ts": {ts}, "sig": {signNextcloudSSO("nc-test-geheim", user, ts)}}
		return f.serve(f.h.NextcloudSSO, http.MethodGet, "/nextcloud/sso?"+q.Encode(), nil)
	}
	rec := start(without)
	tok := setCookieValue(rec, "pdh_token")
	if tok == nil {
		t.Fatalf("ohne zweiten Faktor: %d %s", rec.Code, rec.Body.String())
	}
	if _, all, _ := f.rights(tok, "system.manage_users"); !all {
		t.Error("Regel aus: Start aus Nextcloud unverändert")
	}
	f.setSwitch("on")
	if in, all, _ := f.rights(tok, "system.manage_users"); !in || all {
		t.Errorf("Start aus Nextcloud zählt als zweiter Faktor: in=%v all=%v", in, all)
	}
	s := f.h.parseSessionToken(tok.Value)
	if s.mfa || ssoJustNow(s) {
		t.Errorf("mfa=%v, frischer Nachweis=%v", s.mfa, ssoJustNow(s))
	}
	if !ssoJustNow(sessionTok{sso: "anbieter", iat: time.Now().Unix()}) {
		t.Error("echter Anbieter ist kein frischer Nachweis mehr")
	}
	rec = start(with)
	pending := setCookieValue(rec, twoFACookie)
	if setCookieValue(rec, "pdh_token") != nil || pending == nil {
		t.Fatalf("Konto mit zweitem Faktor ohne Code: %d", rec.Code)
	}
	rec = f.serve(f.h.LoginTwoFactorPost, http.MethodPost, "/login/2fa", url.Values{"code": {f.code(secret)}}, pending)
	if tok = setCookieValue(rec, "pdh_token"); tok == nil {
		t.Fatalf("nach dem Code: %d %s", rec.Code, rec.Body.String())
	}
	if s = f.h.parseSessionToken(tok.Value); !s.mfa || s.sso != "nextcloud" || time.Until(time.Unix(s.exp, 0)) > 24*time.Hour {
		t.Errorf("Sitzung nach dem Code: %+v", s)
	}
}

// ── W5, K5 ───────────────────────────────────────────────────

func (f *tfaEnv) reset(id string, vals url.Values, tok *http.Cookie) *httptest.ResponseRecorder {
	return f.asUser(func(w http.ResponseWriter, r *http.Request) {
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", id)
		f.h.TwoFactorResetUser(w, r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc)))
	}, "/zwei-faktor/zuruecksetzen/"+id, vals, tok)
}

func TestTwoFactorNoticesAndProof(t *testing.T) {
	f := newTFAEnv(t)
	var mu sync.Mutex
	notes := map[string][]string{}
	f.h.ssoPersonNoticeFn = func(uid, body string) { mu.Lock(); notes[uid] = append(notes[uid], body); mu.Unlock() }
	took := func(uid, word string) bool {
		mu.Lock()
		defer mu.Unlock()
		n := notes[uid]
		delete(notes, uid)
		return len(n) == 1 && strings.Contains(n[0], word)
	}
	chief, chiefLogin := authAccount(f.atEnv, "zz-chef5", "admin", "richtig", false)
	person, personLogin := authAccount(f.atEnv, "zz-pers5", "user", "richtig", false)
	f.warm()

	// einrichten über die Seite: Nachricht an die Person
	tok := f.session(personLogin, nil)
	rec := f.asUser(f.h.TwoFactorSetup, "/zwei-faktor/einrichten", url.Values{"password": {"richtig"}}, tok)
	_, rest, _ := strings.Cut(rec.Body.String(), `name="proof" value="`)
	proof, _, _ := strings.Cut(rest, `"`)
	secret, err := f.h.totpPending(f.ctx, person, false)
	f.must(err)
	t.Cleanup(func() { f.must(ResetTwoFactor(f.ctx, f.pool, person)) })
	rec = f.asUser(f.h.TwoFactorConfirm, "/zwei-faktor/bestaetigen", url.Values{"proof": {proof}, "code": {f.code(secret)}}, tok)
	if has, _ := f.h.totpActive(f.ctx, person); !has {
		t.Fatalf("nicht eingerichtet: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if !took(person, "eingerichtet") {
		t.Error("keine Nachricht beim Einrichten")
	}
	f.now = f.now.Add(time.Minute)

	// zurücksetzen und Regel ausschalten: nur mit frischem Nachweis
	cs, _ := f.enrol(chief)
	ct := f.session(chiefLogin, cs)
	f.asUser(f.h.TwoFactorSwitchSave, "/zwei-faktor/schalter", url.Values{"on": {"1"}}, ct)
	state := func() bool { f.h.twoFactorForget(); return f.h.twoFactorOn(f.ctx) }
	if !state() {
		t.Fatal("nicht eingeschaltet")
	}
	for _, bad := range []url.Values{{"on": {"0"}}, {"on": {"0"}, "proof": {"falsch"}}, {"on": {"0"}, "proof": {"000000"}}} {
		f.asUser(f.h.TwoFactorSwitchSave, "/zwei-faktor/schalter", bad, ct)
		if !state() {
			t.Errorf("ausgeschaltet mit %v", bad)
			f.setSwitch("on")
		}
	}
	f.reset(person, nil, ct)
	if has, _ := f.h.totpActive(f.ctx, person); !has {
		t.Fatal("zurückgesetzt ohne Nachweis")
	}
	f.reset(person, url.Values{"proof": {f.code(cs)}}, ct)
	if has, _ := f.h.totpActive(f.ctx, person); has {
		t.Fatal("nicht zurückgesetzt mit Code")
	}
	if !took(person, "zurückgesetzt") {
		t.Error("keine Nachricht beim Zurücksetzen")
	}
	f.asUser(f.h.TwoFactorSwitchSave, "/zwei-faktor/schalter", url.Values{"on": {"0"}, "proof": {"richtig"}}, ct)
	if state() {
		t.Fatal("nicht ausgeschaltet mit Kennwort")
	}
	// abschalten: Nachricht
	f.now = f.now.Add(time.Minute)
	f.asUser(f.h.TwoFactorDisable, "/zwei-faktor/abschalten", url.Values{"password": {"richtig"}, "code": {f.code(cs)}}, ct)
	if has, _ := f.h.totpActive(f.ctx, chief); has || !took(chief, "abgeschaltet") {
		t.Error("abschalten ohne Nachricht")
	}

	// einschalten: nur Administratoren, auch mit dem Recht „Security“
	sec, secLogin := authAccount(f.atEnv, "zz-sec5", "user", "richtig", false)
	f.grant(sec, permTwoFactorSwitch, "", true)
	f.warm()
	ss, _ := f.enrol(sec)
	f.asUser(f.h.TwoFactorSwitchSave, "/zwei-faktor/schalter", url.Values{"on": {"1"}}, f.session(secLogin, ss))
	if state() {
		t.Error("eingeschaltet von einer Person ohne Rolle Administrator")
	}
}

// ── K1 ───────────────────────────────────────────────────────

// Die Uhr des Servers ging einen Tag vor: danach gelten richtige Codes wieder, Sperren aus der Zukunft nicht.
func TestTwoFactorClockWasAhead(t *testing.T) {
	f := newTFAEnv(t)
	uid, _ := authAccount(f.atEnv, "zz-uhr", "user", "richtig", false)
	secret, _ := f.enrol(uid)
	real := f.now
	f.now = real.Add(24 * time.Hour)
	ahead := f.code(secret)
	if res, err := f.h.totpCheck(f.ctx, uid, ahead, ""); err != nil || !res.OK {
		t.Fatalf("%+v %v", res, err)
	}
	for i := 0; i < throttleFreeFails+1; i++ {
		_, _ = f.h.totpCheck(f.ctx, uid, "000000", "")
	}
	f.now = real
	code := f.code(secret)
	if res, err := f.h.totpCheck(f.ctx, uid, code, ""); err != nil || !res.OK {
		t.Errorf("richtiger Code nach dem Zurückstellen: %+v %v", res, err)
	}
	if res, _ := f.h.totpCheck(f.ctx, uid, code, ""); res.OK {
		t.Error("derselbe Code zweimal")
	}
	f.now = real.Add(24 * time.Hour)
	if res, _ := f.h.totpCheck(f.ctx, uid, ahead, ""); res.OK {
		t.Error("Code aus der vorgehenden Zeit gilt noch einmal")
	}
	// Notweg am Server
	f.setSwitch("on")
	f.must(TwoFactorOff(f.ctx, f.pool))
	f.h.twoFactorForget()
	if f.h.twoFactorOn(f.ctx) {
		t.Error("pdh 2fa-aus wirkt nicht")
	}
}

// ── K3, K6 ───────────────────────────────────────────────────

// Fertigmelde-Token und Messenger: beschränkt auch dort, wo nur die Benutzer-ID weitergereicht wird.
func TestTwoFactorBoardTokenAndMessenger(t *testing.T) {
	f := newTFAEnv(t)
	home := f.dept("ZZ-Heim")
	uid, _ := authAccount(f.atEnv, "zz-tafel", "admin", "richtig", false)
	f.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, uid, home)
	f.enrol(uid)
	f.warm()
	f.setSwitch("on")
	u, err := f.h.loadAccount(f.ctx, uid)
	f.must(err)
	tok, err := f.h.users.IssueToken(u, boardCompleteTTL, map[string]interface{}{"scope": boardCompleteScope, "ref": "ticket:x"})
	f.must(err)
	r := httptest.NewRequest(http.MethodGet, "/api/v1/material/ticket/x", nil) // kein Pfad des Tokens
	r.Header.Set("Authorization", "Bearer "+tok)
	f.h.TwoFactorMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if role, err := f.h.roleOf(r.Context(), uid); err != nil || !rbac.IsLimited(role) {
			t.Errorf("Fertigmelde-Token: %q %v", role, err)
		}
	})).ServeHTTP(httptest.NewRecorder(), r)

	ctx, role := f.h.messengerRole(f.ctx, uid, "admin")
	if !rbac.IsLimited(role) {
		t.Errorf("Messenger: %q", role)
	}
	if s := f.h.scopeForUserID(ctx, uid); s == nil || s.Views == nil {
		t.Errorf("Messenger: Sicht nur über die Benutzer-ID unbeschränkt: %+v", s)
	}
}

// Als „letzter Administrator mit zweitem Faktor“ zählt nur, wer sich auch anmelden kann.
func TestTwoFactorLastAdminCounts(t *testing.T) {
	f := newTFAEnv(t)
	f.noTOTPAdmin()
	uid, _ := authAccount(f.atEnv, "zz-echt", "admin", "richtig", false)
	f.enrol(uid)
	for name, set := range map[string]string{
		"system": `is_system_user = true`, "bot": `is_bot = true`, "abgelaufen": `is_external = true, valid_until = CURRENT_DATE - 1`,
	} {
		other, _ := authAccount(f.atEnv, "zz-n"+name, "admin", "richtig", false)
		f.enrol(other)
		f.exec(`UPDATE users SET `+set+` WHERE id = $1::uuid`, other)
	}
	if ok, err := f.h.totpAdminExists(f.ctx, uid); err != nil || ok {
		t.Errorf("zählt mit: %v %v", ok, err)
	}
	f.setSwitch("on")
	for _, q := range []string{
		`UPDATE users SET active = false WHERE id = $1::uuid`, `UPDATE users SET is_system_user = true WHERE id = $1::uuid`,
		`UPDATE users SET valid_until = CURRENT_DATE - 1, is_external = true WHERE id = $1::uuid`,
	} {
		if _, err := f.pool.Exec(f.ctx, q, uid); err == nil {
			t.Errorf("letzter Administrator: %s", q)
		}
	}
	if err := f.h.disableOwnTOTP(f.ctx, uid); err != errLastTOTPAdmin {
		t.Errorf("abschalten: %v", err)
	}
	f.setSwitch("off")
}
