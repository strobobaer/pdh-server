//go:build integration

// Sicherheitspaket 5b, Korrekturrunde nach der unabhängigen Prüfung:
// W1 auth_at (frische Sitzung bleibt nicht frisch), W2 veraltete Tokens bei Rechte-Sperre und Änderungsverfolgung,
// W3 Systembenutzer an allen Wegen, W4 stilles Anheben des Hashs behält gemerkte Geräte.
package web

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"

	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
)

func reqWithCookies(method, path string, form url.Values, cookies ...*http.Cookie) *http.Request {
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	return req
}

// W1: „Alle Anmeldungen beenden“ am eigenen Konto macht aus einer alten Sitzung keine frische.
func TestEndSessionsKeepsOriginalAuthTime(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	uid := e.user("authat", "worker", false)
	hash, err := bcrypt.GenerateFromPassword([]byte("Richtig-2026!x"), bcrypt.MinCost)
	e.must(err)
	e.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, uid, string(hash))
	e.exec(`UPDATE users SET tokens_valid_after = NULL WHERE id = $1::uuid`, uid)
	self, err := h.users.GetByID(e.ctx, uid)
	e.must(err)
	call := func(tok string, form url.Values) *httptest.ResponseRecorder {
		rt := chi.NewRouter()
		rt.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), "user", self)))
			})
		})
		rt.Post("/users/{id}/end-sessions", h.UserEndSessionsWeb)
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, reqWithCookies("POST", "/users/"+uid+"/end-sessions", form, &http.Cookie{Name: sessionCookieName, Value: tok}))
		return rec
	}
	oldTok := epochToken(t, uid, 30*time.Minute, jwt.MapClaims{"amr": "pwd", "n": "alt"})
	// ohne Kennwort: abgewiesen, nichts beendet
	if rec := call(oldTok, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("alte Sitzung ohne Kennwort: HTTP %d, erwartet 403", rec.Code)
	}
	if cur, _ := h.users.GetByID(e.ctx, uid); cur.TokensValidAfter != nil {
		t.Fatal("abgewiesener Aufruf hat Sitzungen beendet")
	}
	// falsches Kennwort: ebenso
	if rec := call(oldTok, url.Values{"reauth_password": {"falsch"}}); rec.Code != http.StatusForbidden {
		t.Fatalf("falsches Kennwort: HTTP %d, erwartet 403", rec.Code)
	}
	// richtiges Kennwort: beendet, aber die Ersatzsitzung bleibt „alt“ (auth_at = Ausstellung der alten)
	rec := call(oldTok, url.Values{"reauth_password": {"Richtig-2026!x"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("richtiges Kennwort: HTTP %d %s", rec.Code, rec.Body.String())
	}
	var fresh string
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName {
			fresh = c.Value
		}
	}
	if fresh == "" {
		t.Fatal("keine Ersatzsitzung")
	}
	s := h.parseSessionToken(fresh)
	if s.authAt <= 0 || time.Now().Unix()-s.authAt < 25*60 {
		t.Fatalf("auth_at %d: nicht der Zeitpunkt der alten Anmeldung", s.authAt)
	}
	if h.freshLogin(reqWithCookies("GET", "/", nil, &http.Cookie{Name: sessionCookieName, Value: fresh}), self) {
		t.Fatal("die Ersatzsitzung gilt als frisch angemeldet (SSO-Bestätigung ausgehebelt)")
	}
	// Gegenprobe: eine wirklich frische Sitzung darf ohne Kennwort beenden und bleibt frisch
	freshTok := epochToken(t, uid, 20*time.Second, jwt.MapClaims{"amr": "pwd", "n": "frisch"})
	if rec := call(freshTok, nil); rec.Code != http.StatusOK {
		t.Fatalf("frische Sitzung: HTTP %d %s", rec.Code, rec.Body.String())
	}
}

// W2: Veraltete Tokens gelten auch für die Rechte-Sperre und die Änderungsverfolgung nicht als Person.
func TestStaleTokenIsNoActor(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	uid := e.user("staleactor", "worker", false)
	old := epochToken(t, uid, 30*time.Second, jwt.MapClaims{"n": "alt"})
	e.exec(`UPDATE users SET password_hash = 'neu-' || random()::text WHERE id = $1::uuid`, uid) // beendet das alte Token
	fresh := epochToken(t, uid, 0, jwt.MapClaims{"n": "neu"})
	if sub, present := h.webActor(reqWithToken(old)); sub != "" || !present {
		t.Errorf("webActor mit veraltetem Token: %q, %v – erwartet keine Person bei vorhandenen Anmeldedaten", sub, present)
	}
	if sub, _ := h.webActor(reqWithToken(fresh)); sub != uid {
		t.Errorf("webActor mit neuem Token: %q", sub)
	}
	api := func(tok string) string {
		req := httptest.NewRequest("POST", "/api/v1/faults", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		sub, _ := h.apiActor(req)
		return sub
	}
	h.apiAcc = apiAccounts{}
	if sub := api(old); sub != "" {
		t.Errorf("apiActor mit veraltetem Token: %q", sub)
	}
	if sub := api(fresh); sub != uid {
		t.Errorf("apiActor mit neuem Token: %q", sub)
	}
	// K2: Leitstand-Token (Fertigmeldung) einer Person, deren Kennwort danach geändert wurde
	mk := func(age time.Duration) *http.Request {
		tok := epochToken(t, uid, age, jwt.MapClaims{"scope": boardCompleteScope, "ref": "ticket:" + uid})
		req := httptest.NewRequest("POST", "/complete/ticket/"+uid, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		return req
	}
	if u := h.boardCompleteUser(mk(0)); u == nil {
		t.Error("Leitstand-Token nach der Änderung ausgestellt: keine Person")
	}
	if u := h.boardCompleteUser(mk(10 * time.Minute)); u != nil {
		t.Error("Leitstand-Token vor der Kennwortänderung gilt noch")
	}
	if sub, present := h.webActor(mk(10 * time.Minute)); sub != "" || !present {
		t.Errorf("webActor mit veraltetem Leitstand-Token: %q, %v", sub, present)
	}
}

// W3: Alle Schreibwege unter /users/{id}/… und die Geräte-Wege lehnen einen Systembenutzer als Ziel ab, wenn
// die Person „Benutzer verwalten“ und „Rollen verwalten“ mit höherem Rang hat, aber nicht users.system.
func TestSystemUserWriteRoutesNeedUsersSystem(t *testing.T) {
	e := newATEnv(t)
	mgr := e.user("sysrtmgr", "manager", false)
	term := e.user("sysrtterm", "worker", true)
	for _, k := range []string{"system.manage_users", "system.manage_roles"} {
		e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
			SELECT $1::uuid, id, true, NULL FROM permissions WHERE key = $2 ON CONFLICT DO NOTHING`, mgr, k)
	}
	h := e.saverH()
	h.rbac = rbac.NewService(rbac.NewRepository(e.pool))
	e.must(h.rbac.RefreshCache(e.ctx))
	actor, err := h.users.GetByID(e.ctx, mgr)
	e.must(err)
	rq := httptest.NewRequest("POST", "/x", nil).WithContext(context.WithValue(context.Background(), "user", actor))
	if !h.canManageUsers(rq) || !h.outranksRole(rq, "worker") || h.mayManageSystemUsers(rq) {
		t.Skipf("Voraussetzung: manage_users=%v outranks=%v system=%v", h.canManageUsers(rq), h.outranksRole(rq, "worker"), h.mayManageSystemUsers(rq))
	}
	type route struct {
		method, pattern string
		fn              http.HandlerFunc
		form            url.Values
	}
	dev := "00000000-0000-0000-0000-000000000001"
	routes := []route{
		{"POST", "/users/{id}/sso/unlink", h.SSOUserUnlink, url.Values{"provider": {"x"}}},
		{"POST", "/users/{id}/sso/expected", h.SSOUserExpected, url.Values{"provider": {"x"}, "identifier": {"a@b.c"}}},
		{"POST", "/users/{id}/password-change", h.UserRequirePasswordChangeWeb, url.Values{"on": {"1"}}},
		{"POST", "/users/{id}/end-sessions", h.UserEndSessionsWeb, nil},
		{"POST", "/users/{id}/terminal-pin", h.UserTerminalPINWeb, url.Values{"action": {"set"}, "pin": {"1234"}}},
		{"POST", "/users/{id}/nextcloud-account", h.UserNextcloudAccountWeb, url.Values{"action": {"create"}}},
		{"POST", "/users/{id}/nextcloud-password", h.UserNextcloudPasswordWeb, nil},
		{"POST", "/users/{id}/master", h.UserMasterSaveWeb, url.Values{"first_name": {"X"}}},
		{"POST", "/users/{id}/qualifications", h.UserQualificationSaveWeb, url.Values{"name": {"X"}}},
		{"POST", "/users/{id}/groups", h.UserGroupsSaveWeb, url.Values{"group": {"x"}}},
		{"POST", "/users/{id}/terminal-code", h.TerminalPairCodeWeb, nil},
		{"POST", "/users/{id}/terminal-test", h.TerminalTestSwitchWeb, url.Values{"on": {"1"}}},
		{"POST", "/users/{id}/devices/{dev}/revoke", h.TerminalDeviceRevokeWeb, nil},
		{"POST", "/users/{id}/devices/{dev}/delete", h.TerminalDeviceDeleteWeb, nil},
		{"POST", "/users/{id}/external", h.UserExternalSaveWeb, url.Values{"first_name": {"X"}}},
		{"POST", "/users/{id}/role-web", h.UserRoleWeb, url.Values{"role": {"viewer"}}},
		{"DELETE", "/users/{id}/deactivate-web", h.UserDeactivateWeb, nil},
		{"POST", "/users/{id}/permissions", h.UserPermissionSetWeb, url.Values{"permission_id": {"x"}, "mode": {"allow"}}},
		{"GET", "/users/{id}/permissions", h.UserPermissionsWeb, nil},
		{"POST", "/users/save-web", h.UserSaveWeb, url.Values{"user_id": {term}, "username": {"x"}, "first_name": {"X"}, "last_name": {"Y"}, "role": {"worker"}, "is_system_user": {"on"}}},
	}
	// Vollständigkeit: jeder Schreibweg /users/{id}/… in handler.go steht in der Liste oder ist begründet ausgenommen
	src, err := os.ReadFile("handler.go")
	e.must(err)
	exempt := map[string]string{
		"/users/me/password":                      "eigenes Kennwort: braucht das jetzige Kennwort",
		"/users/me/change-notifications":          "eigene Einstellung",
		"/users/external/save-web":                "legt nur Zeitarbeitskräfte an, nie Systembenutzer",
		"/users/{id}/avatar":                      "Profilbild, kein Anmeldedatum",
		"/users/{id}/private":                     "Privatdaten: Recht users.private_data, kein Anmeldedatum",
		"/users/{id}/qualifications/{qid}/delete": "wie /qualifications: Verwaltung des Kontos oder Vorgesetzte (userAccess)",
		"/users/{id}/mail-notifications":          "mayManageAccount (user_mail.go)",
		"/users/{id}/test-mail":                   "mayManageAccount (user_mail.go)",
		"/users/{id}/cards":                       "Karte anlernen: Handler lehnt Systembenutzer selbst ab (CardAddWeb, user_cards.go)",
		"/users/{id}/extra-role":                  "Zusatzrolle: Handler lehnt Systembenutzer selbst ab (extraTargetOK, extra_role.go)",
		"/users/{id}/freischalten":                "nur Kopien aus domainctl; Systembenutzer schließt der Handler selbst aus (directoryCopyOf, directory_admin.go)",
		"/users/{id}/sperre-aufheben":              "nur von domainctl gesperrte Konten; Systembenutzer führt die Schnittstelle nicht, sonst nur Administratoren (DirectoryUnlockWeb, directory_admin.go)",
		"/users/{id}/domainctl-verknuepfung-loesen": "nur geschützte verknüpfte Konten, beide Rechte überall; Systembenutzer sind nie verknüpft (directory_admin.go)",
	}
	have := map[string]bool{}
	for _, rt := range routes {
		have[rt.pattern] = true
	}
	for _, m := range regexp.MustCompile(`r\.(?:Post|Delete|Put|Patch)\("(/users/[^"]+)"`).FindAllStringSubmatch(string(src), -1) {
		if !have[m[1]] && exempt[m[1]] == "" && m[1] != "/users/save-web" {
			t.Errorf("Schreibweg %s steht weder im Wächter noch in der Ausnahmeliste – bitte auf Systembenutzer prüfen", m[1])
		}
	}
	snapshot := func() string {
		return e.id(`SELECT concat_ws('|', password_hash, role::text, active::text, is_system_user::text, (SELECT count(*) FROM user_cards WHERE user_id = u.id)::text, coalesce(tokens_valid_after::text,''), first_name,
			(SELECT count(*) FROM user_permissions WHERE user_id = u.id)::text) FROM users u WHERE id = $1::uuid`, term)
	}
	before := snapshot()
	for _, rt := range routes {
		rt := rt
		t.Run(rt.method+" "+rt.pattern, func(t *testing.T) {
			r := chi.NewRouter()
			r.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					next.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), "user", actor)))
				})
			})
			r.Method(rt.method, rt.pattern, rt.fn)
			path := strings.NewReplacer("{id}", term, "{dev}", dev).Replace(rt.pattern)
			rec := httptest.NewRecorder()
			func() {
				defer func() {
					if p := recover(); p != nil {
						t.Errorf("Absturz vor der Rechteprüfung: %v", p)
					}
				}()
				req := reqWithCookies(rt.method, path, rt.form)
				if rt.pattern == "/users/save-web" { // dieses Formular sendet multipart/form-data
					var buf bytes.Buffer
					mw := multipart.NewWriter(&buf)
					for k, vs := range rt.form {
						for _, v := range vs {
							_ = mw.WriteField(k, v)
						}
					}
					_ = mw.Close()
					req = httptest.NewRequest(rt.method, path, &buf)
					req.Header.Set("Content-Type", mw.FormDataContentType())
				}
				r.ServeHTTP(rec, req)
			}()
			loc := rec.Header().Get("Location")
			refused := rec.Code == http.StatusForbidden || rec.Code == http.StatusNotFound ||
				((rec.Code == http.StatusFound || rec.Code == http.StatusSeeOther) && (strings.Contains(loc, "note=") || strings.Contains(loc, "err=")))
			if !refused {
				t.Errorf("HTTP %d (Ort %q): der Weg ließ eine Person ohne users.system an den Systembenutzer", rec.Code, loc)
			}
		})
	}
	if after := snapshot(); after != before {
		t.Errorf("der Systembenutzer wurde verändert:\nvorher  %s\nnachher %s", before, after)
	}
}

// W4: Das stille Anheben des Hashs bei der Anmeldung behält gemerkte Geräte und die pausierte Schoner-Zeile;
// ein echter Kennwortwechsel vergisst sie weiter.
func TestRehashKeepsRememberedDevices(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	uid := e.user("rehashdev", "worker", false)
	low, err := bcrypt.GenerateFromPassword([]byte("Richtig-2026!"), bcrypt.MinCost)
	e.must(err)
	e.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, uid, string(low))
	addDev := func(hash string, paused bool) {
		e.exec(`INSERT INTO login_devices (user_id, token_hash, label, paused, expires_at) VALUES ($1::uuid, $2, 'Test', $3, now() + interval '1 day')`, uid, hash, paused)
	}
	count := func() string { return e.id(`SELECT count(*)::text FROM login_devices WHERE user_id = $1::uuid`, uid) }
	addDev("hash-a-"+e.sfx, false)
	addDev("hash-b-"+e.sfx, true) // Bildschirmschoner läuft an diesem Gerät
	u, err := h.users.GetByID(e.ctx, uid)
	e.must(err)
	h.rehashPassword(e.ctx, u, "Richtig-2026!")
	cur, err := h.users.GetByID(e.ctx, uid)
	e.must(err)
	if c, _ := bcrypt.Cost([]byte(cur.PasswordHash)); c != users.PasswordCost {
		t.Fatalf("Hash nicht angehoben: Kosten %d", c)
	}
	if n := count(); n != "2" {
		t.Errorf("Anheben des Hashs hat gemerkte Geräte gelöscht: %s von 2 übrig", n)
	}
	if p := e.id(`SELECT count(*)::text FROM login_devices WHERE user_id = $1::uuid AND paused`, uid); p != "1" {
		t.Errorf("die pausierte Schoner-Zeile ist weg: %s", p)
	}
	// Gegenprobe: ein anderes Kennwort vergisst alle Geräte
	e.exec(`UPDATE users SET password_hash = 'anderes-' || random()::text WHERE id = $1::uuid`, uid)
	if n := count(); n != "0" {
		t.Errorf("Kennwortwechsel hat die gemerkten Geräte nicht vergessen: %s", n)
	}
}

// K3: Wechsel in einen Systembenutzer und Kartentausch beenden Anmeldungen; ein unveränderter Wert nicht.
func TestSessionEpochSystemFlagAndCard(t *testing.T) {
	e := newATEnv(t)
	uid := e.user("epochflag", "worker", false)
	e.exec(`UPDATE users SET tokens_valid_after = NULL WHERE id = $1::uuid`, uid)
	valid := func() string {
		return e.id(`SELECT coalesce(tokens_valid_after::text, '') FROM users WHERE id = $1::uuid`, uid)
	}
	e.exec(`UPDATE users SET is_system_user = false, first_name = 'Gleich' WHERE id = $1::uuid`, uid)
	if v := valid(); v != "" {
		t.Fatalf("unveränderte Werte beenden Anmeldungen: %s", v)
	}
	// Eine Karte anlernen beendet nichts, eine Karte löschen schon (Auslöser pdh_card_deleted, Migration 429)
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash('AA11BB22' || $2))`, uid, e.sfx)
	if v := valid(); v != "" {
		t.Fatalf("Anlernen einer Karte beendet Anmeldungen: %s", v)
	}
	e.exec(`DELETE FROM user_cards WHERE user_id = $1::uuid`, uid)
	if valid() == "" {
		t.Error("Löschen einer Karte beendet keine Anmeldungen")
	}
	e.exec(`UPDATE users SET tokens_valid_after = NULL WHERE id = $1::uuid`, uid)
	e.exec(`UPDATE users SET is_system_user = true WHERE id = $1::uuid`, uid)
	if valid() == "" {
		t.Error("Wechsel in einen Systembenutzer beendet keine Anmeldungen")
	}
}

// K6: Die Seitenleiste zeigt „Statistik“ nur mit dem Recht überall.
func TestStatisticsForUserOnlyEverywhere(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	h.rbac = rbac.NewService(rbac.NewRepository(e.pool))
	every := e.user("statall", "worker", false)
	scoped := e.user("statdept", "worker", false)
	none := e.user("statnone", "worker", false)
	dept := e.id(`INSERT INTO departments (name) VALUES ('Stat-' || $1::text) RETURNING id::text`, e.sfx)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM user_permissions WHERE user_id IN ($1::uuid, $2::uuid)`, every, scoped)
		_, _ = e.pool.Exec(bg, `DELETE FROM departments WHERE id = $1::uuid`, dept)
	})
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id) SELECT $1::uuid, id, true, NULL FROM permissions WHERE key = 'statistics.view'`, every)
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id) SELECT $1::uuid, id, true, $2::uuid FROM permissions WHERE key = 'statistics.view'`, scoped, dept)
	e.must(h.rbac.RefreshCache(e.ctx))
	get := func(id string) *users.User {
		u, err := h.users.GetByID(e.ctx, id)
		e.must(err)
		return u
	}
	if !h.statisticsForUser(get(every)) {
		t.Error("Recht überall: Statistik fehlt")
	}
	if h.statisticsForUser(get(scoped)) {
		t.Error("Recht nur in einer Abteilung: Statistik wird gezeigt")
	}
	if h.statisticsForUser(get(none)) {
		t.Error("ohne Recht: Statistik wird gezeigt")
	}
}
