//go:build integration

// Schnittstelle domainctl ↔ PDH (0.82.463, Entwurf 2026-12-27-domainctl-schnittstelle-design.md, „Tests“ 1–8).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Directory ./internal/web/
// Die Datenbank wird geteilt: kein Test nimmt an, allein zu sein.
package web

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/pkg/middleware"
	"github.com/jackc/pgx/v5"
)

type dirEnv struct {
	*srEnv
	key, ip string
	router  http.Handler
}

// newDirEnv: Schnittstelle eingeschaltet, mit Schlüssel, hinter den allgemeinen Prüfungen des Servers.
func newDirEnv(t *testing.T) *dirEnv {
	e := &dirEnv{srEnv: newSREnv(t), ip: fmt.Sprintf("10.%d.%d.%d", rand.IntN(250), rand.IntN(250), 1+rand.IntN(250))}
	e.peopleHandler()
	e.h.jwtSecret = "test-secret"
	e.h.authNetsFn = func(context.Context) authNetConfig { return authNetConfig{} }
	key, err := e.h.directoryNewKey(e.ctx)
	e.must(err)
	e.key = key
	e.must(e.h.setUpdateSetting(e.ctx, keyDirectoryOn, "1"))
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key IN ($1, $2, $3)`, keyDirectoryOn, keyDirectoryKey, keyDirectoryKeyAt)
	})
	e.router = e.newRouter()
	return e
}

func (e *dirEnv) newRouter() http.Handler {
	rt := chi.NewRouter()
	rt.Use(e.h.SecurityMiddleware, e.h.MirrorMiddleware, e.h.PermissionGateMiddleware)
	rt.Mount("/api/directory/v1", e.h.DirectoryAPI())
	rt.With(middleware.Auth("test-secret")).Get("/api/v1/users", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return rt
}

type dirCall struct {
	method, path, key, body, remote string
	plain                           bool // ohne HTTPS
	header                          map[string]string
}

func (e *dirEnv) do(c dirCall) *httptest.ResponseRecorder {
	r := httptest.NewRequest(c.method, "/api/directory/v1"+c.path, strings.NewReader(c.body))
	if strings.HasPrefix(c.path, "/api/") {
		r = httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
	}
	if c.remote == "" {
		c.remote = e.ip + ":40000"
	}
	r.RemoteAddr = c.remote
	r.TLS = &tls.ConnectionState{}
	if c.plain {
		r.TLS = nil
	}
	if c.key != "" {
		r.Header.Set("Authorization", "Bearer "+c.key)
	}
	if c.body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, v := range c.header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, r)
	return w
}

// call: Aufruf mit richtigem Schlüssel; stand = If-Match.
func (e *dirEnv) call(method, path, body, stand string) (int, map[string]any) {
	e.t.Helper()
	c := dirCall{method: method, path: path, key: e.key, body: body}
	if stand != "" {
		c.header = map[string]string{"If-Match": `"` + stand + `"`}
	}
	w := e.do(c)
	out := map[string]any{}
	if w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			e.t.Fatalf("%s %s: kein JSON (%d): %s", method, path, w.Code, w.Body.String())
		}
	}
	return w.Code, out
}

// member: Person der Rolle viewer/… mit E-Mail; Rückgabe ID.
func (e *dirEnv) member(name, role string) string {
	e.t.Helper()
	id := e.user(name, role, false)
	e.cleanDir(id)
	return id
}

func (e *dirEnv) cleanDir(id string) {
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_type = 'user' AND ref_id = $1::uuid`, id)
		_, _ = e.pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, id)
	})
}

func (e *dirEnv) brief(id string) map[string]any {
	e.t.Helper()
	code, out := e.call("GET", "/stand", "", "")
	if code != http.StatusOK {
		e.t.Fatalf("stand: %d %v", code, out)
	}
	for _, u := range out["benutzer"].([]any) {
		if m := u.(map[string]any); m["id"] == id {
			return m
		}
	}
	return nil
}

func kennung() string {
	return fmt.Sprintf("%08x-%04x-4%03x-8%03x-%012x", rand.Uint32(), rand.IntN(1<<16), rand.IntN(1<<12), rand.IntN(1<<12), rand.Int64N(1<<47))
}

// link: verknüpft und liefert den neuen Stand.
func (e *dirEnv) link(id string) string {
	e.t.Helper()
	code, out := e.call("PUT", "/benutzer/"+id+"/verknuepfung", `{"kennung":"`+kennung()+`"}`, "")
	if code != http.StatusOK {
		e.t.Fatalf("verknüpfen: %d %v", code, out)
	}
	return out["stand"].(string)
}

// row: der für die Schnittstelle wichtige Zustand in der Datenbank (ein Vergleichswert).
func (e *dirEnv) row(id string) string {
	e.t.Helper()
	return e.id(`SELECT concat_ws('|', username, first_name, last_name, COALESCE(email,''), role, active, directory_copy, directory_lock,
		(SELECT COALESCE(string_agg(group_id::text, ',' ORDER BY group_id::text), '') FROM user_group_members WHERE user_id = u.id),
		COALESCE((SELECT kennung FROM directory_links WHERE user_id = u.id), '')) FROM users u WHERE id = $1::uuid`, id)
}

func (e *dirEnv) newCopy(prefix string) (map[string]any, string) {
	e.t.Helper()
	konto := prefix + e.sfx
	k := kennung()
	code, out := e.call("POST", "/benutzer", `{"kennung":"`+k+`","konto":"`+konto+`","vorname":"Kopie","nachname":"Person","mail":"`+konto+`@firma.test"}`, "")
	if code != http.StatusCreated {
		e.t.Fatalf("anlegen: %d %v", code, out)
	}
	e.cleanDir(out["id"].(string))
	return out, k
}

// Test 1: falscher, alter oder fehlender Schlüssel, Abgleich aus, Schlüssel an anderen Adressen.
func TestDirectoryKeyAndSwitch(t *testing.T) {
	e := newDirEnv(t)
	for name, c := range map[string]dirCall{
		"fehlt":   {method: "GET", path: "/stand"},
		"falsch":  {method: "GET", path: "/stand", key: "pdhd_falsch"},
		"basic":   {method: "GET", path: "/stand", header: map[string]string{"Authorization": "Basic " + e.key}},
		"schreib": {method: "POST", path: "/benutzer", body: `{}`, key: "pdhd_falsch"},
	} {
		if w := e.do(c); w.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
	w := e.do(dirCall{method: "GET", path: "/stand", key: e.key})
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("richtiger Schlüssel: %d %v", w.Code, w.Header())
	}
	for _, bad := range []string{"password", "card_uid", "rfid", "phone", "$2a$"} {
		if strings.Contains(w.Body.String(), bad) {
			t.Errorf("Antwort enthält %q", bad)
		}
	}
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatal("ETag fehlt")
	}
	if got := e.id(`SELECT value FROM app_settings WHERE key = $1`, keyDirectoryKey); got != directoryKeyHash(e.key) {
		t.Fatal("gespeichert wird nur die SHA-256-Summe")
	}
	// der Schlüssel gilt nirgends sonst
	if w := e.do(dirCall{method: "GET", path: "/api/v1/users", key: e.key}); w.Code != http.StatusUnauthorized {
		t.Errorf("Schlüssel an /api/v1: %d", w.Code)
	}
	old := e.key
	key, err := e.h.directoryNewKey(e.ctx)
	e.must(err)
	if w := e.do(dirCall{method: "GET", path: "/stand", key: old}); w.Code != http.StatusUnauthorized {
		t.Errorf("alter Schlüssel: %d", w.Code)
	}
	e.key = key
	if w := e.do(dirCall{method: "GET", path: "/stand", key: key}); w.Code != http.StatusOK {
		t.Errorf("neuer Schlüssel: %d", w.Code)
	}
	if w := e.do(dirCall{method: "GET", path: "/gibtesnicht", key: key}); w.Code != http.StatusNotFound {
		t.Errorf("unbekannte Adresse: %d", w.Code)
	}
	// Abgleich aus: alles 404, auch ohne Schlüssel und bei unbekannten Wegen
	e.must(e.h.setUpdateSetting(e.ctx, keyDirectoryOn, "0"))
	for _, c := range []dirCall{{method: "GET", path: "/stand", key: key}, {method: "GET", path: "/stand"},
		{method: "POST", path: "/benutzer", key: key, body: `{}`}, {method: "DELETE", path: "/stand"}} {
		if w := e.do(c); w.Code != http.StatusNotFound {
			t.Errorf("aus: %s %s → %d", c.method, c.path, w.Code)
		}
	}
}

func TestDirectoryThrottle(t *testing.T) {
	e := newDirEnv(t)
	var last int
	for i := 0; i < senderMaxFails+1; i++ {
		last = e.do(dirCall{method: "GET", path: "/stand", key: "pdhd_falsch"}).Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("nach vielen falschen Schlüsseln: %d", last)
	}
	if w := e.do(dirCall{method: "GET", path: "/stand", key: e.key}); w.Code != http.StatusTooManyRequests {
		t.Errorf("gesperrte Adresse mit richtigem Schlüssel: %d", w.Code)
	}
}

// Test 7: aus dem Internet oder über den Cloudflare-Tunnel 404, aus dem eigenen Netz und über Tailscale erlaubt.
func TestDirectoryOrigin(t *testing.T) {
	e := newDirEnv(t)
	proxy := func(from string, extra ...string) dirCall {
		h := map[string]string{"X-Forwarded-For": from, "X-Real-IP": from, "X-Forwarded-Proto": "https"}
		for i := 0; i+1 < len(extra); i += 2 {
			h[extra[i]] = extra[i+1]
		}
		return dirCall{method: "GET", path: "/stand", key: e.key, remote: "127.0.0.1:5000", plain: true, header: h}
	}
	cases := map[string]struct {
		c    dirCall
		want int
	}{
		"Internet":             {dirCall{method: "GET", path: "/stand", key: e.key, remote: "203.0.113.5:1"}, 404},
		"Cloudflare":           {proxy("203.0.113.5", "CF-Connecting-IP", "203.0.113.5"), 404},
		"ohne HTTPS":           {dirCall{method: "GET", path: "/stand", key: e.key, plain: true}, 404},
		"Server selbst":        {dirCall{method: "GET", path: "/stand", key: e.key, remote: "127.0.0.1:5000"}, 404},
		"gefälschte Kopfzeile": {dirCall{method: "GET", path: "/stand", key: e.key, remote: "203.0.113.5:1", header: map[string]string{"X-Forwarded-For": "192.168.0.5"}}, 404},
		"eigenes Netz":         {dirCall{method: "GET", path: "/stand", key: e.key}, 200},
		"eigener Proxy":        {proxy("192.168.4.4"), 200},
		"Tailscale":            {dirCall{method: "GET", path: "/stand", key: e.key, remote: "100.99.1.2:1"}, 200},
	}
	for name, c := range cases {
		if w := e.do(c.c); w.Code != c.want {
			t.Errorf("%s: %d, erwartet %d", name, w.Code, c.want)
		}
	}
}

// Test 2 und 8: geschützte Benutzer und Rollen.
func TestDirectoryProtected(t *testing.T) {
	e := newDirEnv(t)
	roleKey := "dirbk" + e.sfx
	e.exec(`INSERT INTO roles (key, label, level) VALUES ($1, $1, 10)`, roleKey)
	e.exec(`INSERT INTO role_permissions (role_id, permission_id) SELECT r.id, p.id FROM roles r, permissions p WHERE r.key = $1 AND p.key = 'system.backup'`, roleKey)
	coreRole := "dircs" + e.sfx
	d := e.dept("DIRD")
	e.exec(`INSERT INTO roles (key, label, level) VALUES ($1, $1, 10)`, coreRole)
	e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id) SELECT r.id, p.id, $2::uuid FROM roles r, permissions p WHERE r.key = $1 AND p.key = 'system.server_config'`, coreRole, d)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE users SET role = 'viewer' WHERE role IN ($1, $2)`, roleKey, coreRole)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key IN ($1, $2)`, roleKey, coreRole)
	})

	plain := e.member("dirpl", "viewer")
	single := e.member("dirsg", "viewer") // Einzelrecht in einer Abteilung
	e.grant(single, "users.private_data", d, true)
	extra := e.member("direx", "viewer")
	e.exec(`UPDATE users SET extra_role = 'keyuser' WHERE id = $1::uuid`, extra)
	protected := map[string]string{
		"Administrator": e.member("dirad", "admin"), "Sicherungsrecht": e.member("dirbu", roleKey),
		"Core-Einstellungen in Abteilung": e.member("dircu", coreRole), "Einzelrecht": single, "Zusatzrolle": extra,
	}
	for name, id := range protected {
		u := e.brief(id)
		if u == nil || u["geschuetzt"] != true {
			t.Errorf("%s: nicht geschützt: %v", name, u)
			continue
		}
		before := e.row(id)
		stand := u["stand"].(string)
		for _, c := range [][3]string{
			{"PATCH", "/benutzer/" + id, `{"vorname":"Neu"}`},
			{"PATCH", "/benutzer/" + id, `{"gesperrt":true}`},
			{"PUT", "/benutzer/" + id + "/verknuepfung", `{"kennung":"` + kennung() + `"}`},
			{"DELETE", "/benutzer/" + id + "/verknuepfung", ""},
		} {
			if code, out := e.call(c[0], c[1], c[2], stand); code != http.StatusForbidden {
				t.Errorf("%s: %s %s → %d %v", name, c[0], c[1], code, out)
			}
		}
		// auch wenn das Konto früher verknüpft wurde
		e.exec(`INSERT INTO directory_links (user_id, kennung) VALUES ($1::uuid, $2)`, id, kennung())
		before = e.row(id)
		if code, _ := e.call("PATCH", "/benutzer/"+id, `{"gesperrt":true}`, e.brief(id)["stand"].(string)); code != http.StatusForbidden {
			t.Errorf("%s verknüpft: %d", name, code)
		}
		if got := e.row(id); got != before {
			t.Errorf("%s verändert: %s → %s", name, before, got)
		}
	}
	// geschützte Rollen nicht vergebbar
	stand := e.link(plain)
	before := e.row(plain)
	for _, role := range []string{"admin", roleKey, coreRole} {
		if code, out := e.call("PATCH", "/benutzer/"+plain, `{"rolle":"`+role+`"}`, stand); code != http.StatusForbidden || out["feld"] != "rolle" {
			t.Errorf("Rolle %s: %d %v", role, code, out)
		}
	}
	if got := e.row(plain); got != before {
		t.Errorf("Person verändert: %s", got)
	}
	code, out := e.call("GET", "/stand", "", "")
	if code != 200 {
		t.Fatal(code)
	}
	seen := 0
	for _, r := range out["rollen"].([]any) {
		m := r.(map[string]any)
		switch m["key"] {
		case "admin", roleKey, coreRole:
			seen++
			if m["geschuetzt"] != true {
				t.Errorf("Rolle %v nicht geschützt", m["key"])
			}
		case "viewer", "technician", "worker":
			if m["geschuetzt"] != false {
				t.Errorf("Rolle %v geschützt – dann könnte die Schnittstelle niemanden pflegen", m["key"])
			}
		}
	}
	if seen != 3 {
		t.Errorf("Rollen fehlen: %d", seen)
	}
}

// Test 3: eine Kopie kann sich auf keinem Weg anmelden; Sperren und Aufheben ergibt wieder eine Kopie.
func TestDirectoryCopy(t *testing.T) {
	e := newDirEnv(t)
	u, k := e.newCopy("dircp")
	id := u["id"].(string)
	konto := u["konto"].(string)
	if u["zustand"] != "kopie" || u["kennung"] != k || u["geschuetzt"] != false || u["rolle"] == "admin" {
		t.Fatalf("Kopie: %v", u)
	}
	// gleiche Kennung noch einmal: vorhandener Stand, kein zweites Konto
	code, again := e.call("POST", "/benutzer", `{"kennung":"`+strings.ToUpper(k)+`","konto":"`+konto+`x","vorname":"A","nachname":"B"}`, "")
	if code != http.StatusOK || again["id"] != id {
		t.Errorf("gleiche Kennung: %d %v", code, again)
	}
	for field, body := range map[string]string{
		"konto": `{"kennung":"` + kennung() + `","konto":"` + strings.ToUpper(konto) + `","vorname":"A","nachname":"B"}`,
		"mail":  `{"kennung":"` + kennung() + `","konto":"` + konto + `y","vorname":"A","nachname":"B","mail":"` + strings.ToUpper(konto) + `@firma.test"}`,
	} {
		if code, out := e.call("POST", "/benutzer", body, ""); code != http.StatusConflict || out["feld"] != field {
			t.Errorf("doppelt %s: %d %v", field, code, out)
		}
	}
	// Karte und Passwort setzen: die Anmeldung muss trotzdem scheitern
	hash, err := users.HashPassword("Geheim-12345!")
	e.must(err)
	card := "DIRC" + e.sfx
	e.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, id, string(hash))
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2))`, id, card)
	noLogin := func(stage string) {
		t.Helper()
		if _, err := e.h.users.Authenticate(e.ctx, konto, "Geheim-12345!"); err == nil {
			t.Errorf("%s: Anmeldung mit Passwort", stage)
		}
		if _, _, err := e.h.users.LoginByRFID(e.ctx, card); err == nil {
			t.Errorf("%s: Anmeldung mit Karte", stage)
		}
		if _, err := e.h.users.GetByID(e.ctx, id); err == nil { // Grundlage von Sitzung, SSO, Terminal
			t.Errorf("%s: als aktives Konto ladbar", stage)
		}
		if _, err := e.h.users.GetByIdentifier(e.ctx, konto+"@firma.test"); err == nil { // Passwort vergessen, SSO
			t.Errorf("%s: per E-Mail auffindbar", stage)
		}
		if _, err := e.pool.Exec(e.ctx, `UPDATE users SET active = true WHERE id = $1::uuid`, id); err == nil {
			t.Fatalf("%s: nebenbei aktiviert", stage)
		}
	}
	noLogin("kopie")
	// Nextcloud: die Kopie ist als Kopie geladen, legt nichts an und wird nicht gesperrt
	ncID := "nc" + e.sfx
	e.exec(`UPDATE users SET nextcloud_user_id = $2 WHERE id = $1::uuid`, id, ncID)
	load := func() ncPerson {
		t.Helper()
		people, _, err := e.h.ncSyncLoad(e.ctx)
		e.must(err)
		for _, p := range people {
			if p.ID == id {
				return p
			}
		}
		t.Fatal("Kopie fehlt beim Abgleich")
		return ncPerson{}
	}
	if p := load(); !p.Copy || p.Release || p.Active {
		t.Errorf("Abgleich: %+v", p)
	}
	// Sperren, Aufheben: wieder Kopie, nie aktiv
	code, out := e.call("PATCH", "/benutzer/"+id, `{"gesperrt":true}`, e.brief(id)["stand"].(string))
	if code != 200 || out["zustand"] != "gesperrt" {
		t.Fatalf("sperren: %d %v", code, out)
	}
	if p := load(); p.Copy || p.Active {
		t.Errorf("gesperrte Kopie muss in Nextcloud gesperrt werden: %+v", p)
	}
	noLogin("gesperrt")
	code, out = e.call("PATCH", "/benutzer/"+id, `{"gesperrt":false}`, out["stand"].(string))
	if code != 200 || out["zustand"] != "kopie" {
		t.Fatalf("aufheben: %d %v", code, out)
	}
	if p := load(); !p.Copy || !p.Release {
		t.Errorf("Nextcloud-Konto muss einmal freigegeben werden: %+v", p)
	}
	noLogin("wieder kopie")
}

// Test 4: veralteter Stand → 412, nichts geändert.
func TestDirectoryStand(t *testing.T) {
	e := newDirEnv(t)
	id := e.member("dirst", "viewer")
	old := e.link(id)
	e.exec(`UPDATE users SET first_name = 'Anders' WHERE id = $1::uuid`, id)
	before := e.row(id)
	for _, stand := range []string{old, "", "*"} {
		if code, out := e.call("PATCH", "/benutzer/"+id, `{"vorname":"Neu","gesperrt":true}`, stand); code != http.StatusPreconditionFailed {
			t.Errorf("Stand %q: %d %v", stand, code, out)
		}
	}
	if got := e.row(id); got != before {
		t.Errorf("trotz 412 geändert: %s", got)
	}
	// ein Fehler in einem Feld ändert auch die anderen nicht
	cur := e.brief(id)["stand"].(string)
	for _, body := range []string{`{"vorname":"Neu","rolle":"gibtsnicht"}`, `{"vorname":"Neu","gruppen":["00000000-0000-4000-8000-000000000999"]}`,
		`{"vorname":"Neu","konto":"x"}`, `{"vorname":"Neu","passwort":"x"}`, `{"vorname":""}`, `{"mail":"kein"}`} {
		if code, out := e.call("PATCH", "/benutzer/"+id, body, cur); code < 400 || code >= 500 {
			t.Errorf("%s: %d %v", body, code, out)
		}
	}
	if got := e.row(id); got != before {
		t.Errorf("trotz Fehler geändert: %s", got)
	}
	// Gegenprobe: mit aktuellem Stand geht alles, mit Protokoll; ETag → 304
	gid := e.id(`INSERT INTO user_groups (name) VALUES ('DirG' || $1::text) RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM user_groups WHERE id = $1::uuid`, gid) })
	code, out := e.call("PATCH", "/benutzer/"+id, `{"vorname":"Neu","nachname":"Name","mail":"neu`+e.sfx+`@firma.test","rolle":"worker","gruppen":["`+gid+`"]}`, cur)
	if code != 200 || out["vorname"] != "Neu" || out["rolle"] != "worker" || out["zustand"] != "aktiv" {
		t.Fatalf("ändern: %d %v", code, out)
	}
	for _, field := range []string{"first_name", "last_name", "email", "role", "groups"} {
		n := e.id(`SELECT count(*)::text FROM record_history WHERE ref_type = 'user' AND ref_id = $1::uuid AND field_name = $2 AND message LIKE 'domainctl:%'`, id, field)
		if n != "1" {
			t.Errorf("Protokoll %s: %s", field, n)
		}
	}
	if v := e.id(`SELECT concat(old_value, '>', new_value) FROM record_history WHERE ref_type = 'user' AND ref_id = $1::uuid AND field_name = 'first_name'`, id); v != "Anders>Neu" {
		t.Errorf("alt/neu: %s", v)
	}
	w := e.do(dirCall{method: "GET", path: "/stand", key: e.key})
	etag := w.Header().Get("ETag")
	if w := e.do(dirCall{method: "GET", path: "/stand", key: e.key, header: map[string]string{"If-None-Match": etag}}); w.Code != http.StatusNotModified && w.Code != http.StatusOK {
		t.Errorf("If-None-Match: %d", w.Code)
	}
	// nur verknüpfte Benutzer
	other := e.member("dirnl", "viewer")
	if code, out := e.call("PATCH", "/benutzer/"+other, `{"vorname":"Neu"}`, e.brief(other)["stand"].(string)); code != http.StatusForbidden {
		t.Errorf("nicht verknüpft: %d %v", code, out)
	}
	// Verknüpfung: beide Seiten eindeutig
	k := e.brief(id)["kennung"].(string)
	if code, _ := e.call("PUT", "/benutzer/"+other+"/verknuepfung", `{"kennung":"`+k+`"}`, ""); code != http.StatusConflict {
		t.Errorf("Kennung schon vergeben: %d", code)
	}
	if code, _ := e.call("PUT", "/benutzer/"+id+"/verknuepfung", `{"kennung":"`+kennung()+`"}`, ""); code != http.StatusConflict {
		t.Errorf("Konto schon verknüpft: %d", code)
	}
	if code, out := e.call("DELETE", "/benutzer/"+id+"/verknuepfung", "", ""); code != 200 || out["kennung"] != "" {
		t.Errorf("lösen: %d %v", code, out)
	}
}

// Test 5: Sperren beendet eine offene Sitzung; Aufheben hebt nur Sperren der Schnittstelle auf.
func TestDirectoryLockEndsSessions(t *testing.T) {
	e := newDirEnv(t)
	id := e.member("dirlk", "viewer")
	stand := e.link(id)
	u, err := e.h.users.GetByID(e.ctx, id)
	e.must(err)
	token, err := e.h.users.IssueToken(u, e.h.users.TokenTTL(), nil)
	e.must(err)
	session := func() bool {
		r := httptest.NewRequest("GET", "/", nil)
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: token})
		return e.h.sessionUser(r) != nil
	}
	if !session() {
		t.Fatal("Sitzung vor dem Sperren ungültig")
	}
	e.exec(`INSERT INTO login_devices (user_id, token_hash, expires_at) VALUES ($1::uuid, $2, NOW() + interval '1 day')`, id, "dir"+e.sfx)
	time.Sleep(1100 * time.Millisecond) // Sitzungen gelten sekundengenau (Migration 404)
	code, out := e.call("PATCH", "/benutzer/"+id, `{"gesperrt":true}`, stand)
	if code != 200 || out["zustand"] != "gesperrt" {
		t.Fatalf("sperren: %d %v", code, out)
	}
	if session() {
		t.Error("Sitzung gilt nach dem Sperren weiter")
	}
	if n := e.id(`SELECT count(*)::text FROM login_devices WHERE user_id = $1::uuid`, id); n != "0" {
		t.Errorf("gemerkte Geräte: %s", n)
	}
	code, out = e.call("PATCH", "/benutzer/"+id, `{"gesperrt":false}`, out["stand"].(string))
	if code != 200 || out["zustand"] != "aktiv" {
		t.Fatalf("aufheben: %d %v", code, out)
	}
	if session() {
		t.Error("die alte Sitzung lebt nach dem Aufheben wieder auf")
	}
	// im PDH gesperrt: die Schnittstelle hebt das nicht auf
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, id)
	if code, _ := e.call("PATCH", "/benutzer/"+id, `{"gesperrt":false}`, e.brief(id)["stand"].(string)); code != http.StatusForbidden {
		t.Errorf("Sperre des PDH aufgehoben: %d", code)
	}
	if got := e.row(id); !strings.Contains(got, "|f|f|") {
		t.Errorf("Zustand: %s", got)
	}
}

// Test 6: am Spiegel Lesen ja, Schreiben 503.
// Während die Schnittstelle schreibt, darf niemand Rechte ändern: sonst gälte die Schutzprüfung von vorher.
func TestDirectoryRightsFrozenWhileWriting(t *testing.T) {
	e := newDirEnv(t)
	err := e.h.directoryTx(e.ctx, func(pgx.Tx) error {
		for _, table := range []string{"role_permissions", "user_permissions"} {
			other, err := e.pool.Begin(e.ctx)
			if err != nil {
				return err
			}
			_, err = other.Exec(e.ctx, `SET LOCAL lock_timeout = '500ms'`)
			if err == nil {
				_, err = other.Exec(e.ctx, `DELETE FROM `+table+` WHERE FALSE`)
			}
			_ = other.Rollback(e.ctx)
			if err == nil {
				t.Errorf("%s ließ sich während des Schreibens ändern", table)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDirectoryMirror(t *testing.T) {
	e := newDirEnv(t)
	id := e.member("dirmr", "viewer")
	stand := e.link(id)
	before := e.row(id)
	e.h.SetMirror(MirrorInfo{On: true})
	t.Cleanup(func() { e.h.SetMirror(MirrorInfo{}) })
	code, out := e.call("GET", "/stand", "", "")
	if code != 200 || out["schreibbar"] != false {
		t.Fatalf("lesen am Spiegel: %d %v", code, out["schreibbar"])
	}
	for _, c := range [][3]string{
		{"POST", "/benutzer", `{"kennung":"` + kennung() + `","konto":"dirmrx","vorname":"A","nachname":"B"}`},
		{"PATCH", "/benutzer/" + id, `{"vorname":"Neu"}`},
		{"PUT", "/benutzer/" + id + "/verknuepfung", `{"kennung":"` + kennung() + `"}`},
		{"DELETE", "/benutzer/" + id + "/verknuepfung", ""},
	} {
		if code, out := e.call(c[0], c[1], c[2], stand); code != http.StatusServiceUnavailable {
			t.Errorf("%s %s am Spiegel: %d %v", c[0], c[1], code, out)
		}
	}
	if got := e.row(id); got != before {
		t.Errorf("am Spiegel geändert: %s", got)
	}
}

// Freischalten: nur in der Benutzerverwaltung, mit Rolle; danach aktiv.
func TestDirectoryActivate(t *testing.T) {
	e := newDirEnv(t)
	e.inRepoRoot()
	u, _ := e.newCopy("dirak")
	id := u["id"].(string)
	e.exec(`INSERT INTO roles (key, label, level) VALUES ($1, $1, 90)`, e.role) // Rang wie eine Verwaltungsrolle
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE users SET role = 'viewer' WHERE role = $1`, e.role)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, e.role)
	})
	admin := e.member("dirboss", e.role)
	e.grant(admin, "system.manage_users", "", true)
	lay := e.member("dirlay", e.role)
	e.warm()
	post := func(uid string, form url.Values) int {
		return e.serve("/users/{id}/freischalten", e.h.DirectoryActivateWeb, e.req("POST", "/users/"+id+"/freischalten", uid, form)).Code
	}
	if c := post(lay, url.Values{"role": {"viewer"}}); c != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", c)
	}
	if c := post(admin, url.Values{"role": {"admin"}}); c != http.StatusForbidden {
		t.Errorf("Administrator nur durch Administratoren: %d", c)
	}
	if got := e.row(id); !strings.Contains(got, "|f|t|") {
		t.Fatalf("schon verändert: %s", got)
	}
	if c := post(admin, url.Values{"role": {"viewer"}, "nextcloud": {"neu"}}); c != http.StatusSeeOther {
		t.Fatalf("freischalten: %d", c)
	}
	if got := e.row(id); !strings.Contains(got, "|viewer|t|f|") {
		t.Errorf("nach dem Freischalten: %s", got)
	}
	// Gegenprobe zu Test 3: als freigeschaltetes Konto funktionieren dieselben Anmeldewege
	hash, err := users.HashPassword("Geheim-12345!")
	e.must(err)
	e.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, id, string(hash))
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2))`, id, "DIRA"+e.sfx)
	if _, err := e.h.users.Authenticate(e.ctx, u["konto"].(string), "Geheim-12345!"); err != nil {
		t.Errorf("Anmeldung mit Passwort: %v", err)
	}
	if _, _, err := e.h.users.LoginByRFID(e.ctx, "DIRA"+e.sfx); err != nil {
		t.Errorf("Anmeldung mit Karte: %v", err)
	}
}
