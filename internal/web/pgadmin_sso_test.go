package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// pgadminUpstream: Attrappe von pgAdmin; merkt sich die Kopfzeilen der letzten Anfrage.
func pgadminUpstream(t *testing.T) (*httptest.Server, *http.Header, *int) {
	t.Helper()
	var got http.Header
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		n++
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, &got, &n
}

// forged: Kopfzeilen, mit denen ein Browser eine Anmeldung vortäuschen will (auch mit Unterstrich statt Bindestrich,
// den WSGI genauso liest).
func pgadminForged(r *http.Request) {
	for _, k := range []string{"X-PDH-Remote-User", "X_PDH_Remote_User", "x-pdh-remote-user", "Remote-User", "REMOTE_USER",
		"X-Remote-User", "X-Forwarded-User", "X-Auth-Request-User", "X-PDH-Other"} {
		r.Header[k] = []string{"admin"}
	}
}

func pgadminHandler(user *users.User) *Handler {
	h := &Handler{}
	h.toolUserHook = func(*http.Request) *users.User { return user }
	return h
}

func pgadminLeaked(got http.Header) []string {
	var out []string
	for k := range got {
		n := pgadminNormHeader(k)
		if strings.Contains(n, "REMOTE_USER") || strings.Contains(n, "FORWARDED_USER") || strings.Contains(n, "AUTH_REQUEST_USER") || strings.HasPrefix(n, "X_PDH_") {
			out = append(out, k)
		}
	}
	return out
}

func TestPgadminProxySetsHeaderOnlyWhenOnAndAdmin(t *testing.T) {
	up, got, calls := pgadminUpstream(t)
	t.Setenv("PDH_PGADMIN_INTERNAL_URL", up.URL) // 127.0.0.1
	admin := &users.User{ID: "u1", Username: "michael", Role: users.RoleAdmin}
	serve := func(h *Handler) *httptest.ResponseRecorder {
		*got = nil
		req := httptest.NewRequest(http.MethodGet, "/pgadmin/browser/", nil)
		pgadminForged(req)
		rec := httptest.NewRecorder()
		h.AdminToolProxy("pgadmin").ServeHTTP(rec, req)
		return rec
	}

	// Schalter aus (Vorgabe): gefälschte Kopfzeilen entfernt, keine eigene gesetzt
	h := pgadminHandler(admin)
	if rec := serve(h); rec.Code != http.StatusOK || len(pgadminLeaked(*got)) != 0 {
		t.Fatalf("aus: %d, durchgelassen: %v", rec.Code, pgadminLeaked(*got))
	}

	// Schalter an, Administrator: genau eine Kopfzeile mit dem PDH-Namen
	if err := h.setUpdateSetting(t.Context(), pgadminSSOSetting, "1"); err != nil {
		t.Fatal(err)
	}
	if rec := serve(h); rec.Code != http.StatusOK {
		t.Fatalf("an: %d", rec.Code)
	}
	if v := (*got).Values(pgadminSSOHeader); len(v) != 1 || v[0] != "michael" {
		t.Errorf("Kopfzeile = %v, erwartet [michael]", v)
	}
	if l := pgadminLeaked(*got); len(l) != 1 || !strings.EqualFold(l[0], pgadminSSOHeader) {
		t.Errorf("außer der eigenen Kopfzeile kam durch: %v", l)
	}
	if (*got).Get("X-Script-Name") != "/pgadmin" {
		t.Error("X-Script-Name fehlt")
	}

	// an, aber kein Administrator: wie bisher abgewiesen, pgAdmin wird nicht erreicht
	*calls = 0
	h2 := pgadminHandler(&users.User{ID: "u2", Username: "anna", Role: users.Role("user")})
	_ = h2.setUpdateSetting(t.Context(), pgadminSSOSetting, "1")
	if rec := serve(h2); rec.Code != http.StatusForbidden || *calls != 0 {
		t.Errorf("Nicht-Administrator: %d, Aufrufe %d", rec.Code, *calls)
	}

	// an, aber ungültiger Benutzername: 403, pgAdmin wird nicht erreicht
	for _, bad := range []string{"", "anna müller", "a b", "x\r\nX-Evil: 1", "ä", strings.Repeat("a", pgadminSSOMaxName+1), "a/b", "a:b"} {
		h3 := pgadminHandler(&users.User{ID: "u3", Username: bad, Role: users.RoleAdmin})
		_ = h3.setUpdateSetting(t.Context(), pgadminSSOSetting, "1")
		if rec := serve(h3); rec.Code != http.StatusForbidden || *calls != 0 {
			t.Errorf("Name %q: %d, Aufrufe %d", bad, rec.Code, *calls)
		}
	}

	// keine Sitzung: Anmeldung, pgAdmin wird nicht erreicht
	h4 := pgadminHandler(nil)
	_ = h4.setUpdateSetting(t.Context(), pgadminSSOSetting, "1")
	if rec := serve(h4); rec.Code != http.StatusFound || *calls != 0 {
		t.Errorf("ohne Sitzung: %d, Aufrufe %d", rec.Code, *calls)
	}

	// an, aber pgAdmin nicht über Loopback angebunden: keine Kopfzeile (das Einschalten ist dann gesperrt)
	t.Setenv("PDH_PGADMIN_INTERNAL_URL", "http://10.1.2.3:5050")
	if h.pgadminSSOOn(t.Context()) {
		t.Error("Schalter wirkt trotz Nicht-Loopback-Adresse")
	}
}

// Auch bei einem fremden Werkzeug (n8n) und ohne Schalter wird nie eine Kopfzeile aus dem Browser zu einer Anmeldung
// an pgAdmin: newPrefixProxy setzt sie nur für pgAdmin.
func TestPgadminHeaderOnlyForPgadmin(t *testing.T) {
	up, got, _ := pgadminUpstream(t)
	rec := httptest.NewRecorder()
	newPrefixProxy(mustURL(t, up.URL), adminTools[0], false, "michael").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/n8n/home", nil))
	if (*got).Get(pgadminSSOHeader) != "" {
		t.Error("n8n bekommt die pgAdmin-Kopfzeile")
	}
}

func TestPgadminSSOName(t *testing.T) {
	ok := []string{"michael", "m.strobl", "m_strobl-2", "michael@strobl-home.net", "A1"}
	for _, n := range ok {
		if got, good := pgadminSSOName(&users.User{Username: n}); !good || got != n {
			t.Errorf("%q abgelehnt", n)
		}
	}
	bad := []string{"", " ", "a b", "ä", "a\x00b", "a\nb", "a,b", "a;b", "a/b", "a\\b", "a'b", "a\"b", strings.Repeat("x", 65)}
	for _, n := range bad {
		if _, good := pgadminSSOName(&users.User{Username: n}); good {
			t.Errorf("%q angenommen", n)
		}
	}
	if _, good := pgadminSSOName(nil); good {
		t.Error("nil angenommen")
	}
}

func TestPgadminStripIdentityNormalized(t *testing.T) {
	h := http.Header{}
	for _, k := range []string{"X-PDH-Remote-User", "X_PDH_Remote_User", "REMOTE_USER", "Remote-User", "X-Forwarded-User", "X_Forwarded_Email", "X-PDH-Anything"} {
		h[k] = []string{"x"}
	}
	h.Set("Accept", "text/html")
	h.Set("X-Forwarded-For", "1.2.3.4")
	pgadminStripIdentity(h)
	if len(h) != 2 || h.Get("Accept") == "" || h.Get("X-Forwarded-For") == "" {
		t.Errorf("übrig: %v", h)
	}
}

func TestPgadminLoopbackURL(t *testing.T) {
	for raw, want := range map[string]bool{
		"http://127.0.0.1:5050": true, "http://127.5.5.5:80": true, "http://localhost:5050/": true, "http://[::1]:5050": true,
		"http://10.0.0.5:5050": false, "http://0.0.0.0:5050": false, "http://pgadmin.local:5050": false, "http://192.168.1.4": false,
		"": false, "kein url": false, "http://": false,
	} {
		if got, _ := pgadminLoopbackURL(raw); got != want {
			t.Errorf("%q: %v, erwartet %v", raw, got, want)
		}
	}
	if _, p := pgadminLoopbackURL("http://127.0.0.1:5050"); p != "5050" {
		t.Errorf("Port %q", p)
	}
	if _, p := pgadminLoopbackURL("http://127.0.0.1"); p != "80" {
		t.Errorf("Standardport %q", p)
	}
}

func pgadminCardHandler(t *testing.T, deny ...string) *Handler {
	t.Helper()
	h := mwHandler(deny...)
	h.tmpl = loadTestTemplates(t)
	h.osAllHook = func(r *http.Request, perm string) bool { return h.hasPerm(r, perm) }
	h.pgadminProbeHook = func(string) string { return "" }
	return h
}

func TestPgadminSSOSwitch(t *testing.T) {
	t.Setenv("PDH_PGADMIN_INTERNAL_URL", "http://127.0.0.1:5050")
	post := func(h *Handler, on string) (*httptest.ResponseRecorder, string) {
		return cfdPost(h.PgadminSSOSaveWeb, "/admin/server-config/pgadmin-sso", url.Values{"on": {on}})
	}

	// Standard aus
	h := pgadminCardHandler(t)
	if h.pgadminSSOOn(t.Context()) {
		t.Fatal("Vorgabe ist nicht aus")
	}
	rec, body := cfdPost(h.PgadminSSOCardWeb, "/admin/server-config/pgadmin-sso/card", nil)
	cfdHas(t, "Karte", body, "pgAdmin-Anmeldung über das PDH", `hx-post="/admin/server-config/pgadmin-sso"`, "X-PDH-Remote-User", "HTTP_X_PDH_REMOTE_USER")
	_ = rec

	// einschalten, ausschalten
	if rec, body = post(h, "1"); rec.Code != http.StatusOK || !h.pgadminSSOOn(t.Context()) {
		t.Fatalf("einschalten: %d %q", rec.Code, body)
	}
	cfdHas(t, "an", body, "checked", "ist an.")
	if rec, body = post(h, ""); rec.Code != http.StatusOK || h.pgadminSSOOn(t.Context()) {
		t.Fatalf("ausschalten: %d %q", rec.Code, body)
	}

	// pgAdmin antwortet auch an einer anderen Adresse: Einschalten abgelehnt, Zustand bleibt aus
	h.pgadminProbeHook = func(string) string { return "192.168.1.5" }
	_, body = post(h, "1")
	cfdHas(t, "Probe", body, "192.168.1.5", "disabled")
	if h.pgadminSSOOn(t.Context()) {
		t.Error("trotz offener Adresse eingeschaltet")
	}

	// Nicht-Loopback-Adresse: abgelehnt
	h.pgadminProbeHook = func(string) string { return "" }
	t.Setenv("PDH_PGADMIN_INTERNAL_URL", "http://10.1.2.3:5050")
	_, body = post(h, "1")
	cfdHas(t, "Nicht-Loopback", body, "Loopback-Adresse")
	if h.pgadminSSOOn(t.Context()) {
		t.Error("trotz Nicht-Loopback eingeschaltet")
	}
	// war er an und die Anbindung wird unsicher: wirkt nicht mehr, Ausschalten geht weiter
	t.Setenv("PDH_PGADMIN_INTERNAL_URL", "http://127.0.0.1:5050")
	post(h, "1")
	t.Setenv("PDH_PGADMIN_INTERNAL_URL", "http://10.1.2.3:5050")
	if h.pgadminSSOOn(t.Context()) {
		t.Error("wirkt trotz unsicherer Anbindung")
	}
	post(h, "")
	t.Setenv("PDH_PGADMIN_INTERNAL_URL", "")
	_, body = post(h, "1")
	cfdHas(t, "nicht eingerichtet", body, "nicht eingerichtet")

	// ohne das Recht: 403, Karte leer, nichts geändert
	t.Setenv("PDH_PGADMIN_INTERNAL_URL", "http://127.0.0.1:5050")
	h2 := pgadminCardHandler(t, permPgadminSSO)
	if rec, _ = post(h2, "1"); rec.Code != http.StatusForbidden || h2.pgadminSSOOn(t.Context()) {
		t.Errorf("ohne Recht: %d", rec.Code)
	}
	if rec, body = cfdPost(h2.PgadminSSOCardWeb, "/admin/server-config/pgadmin-sso/card", nil); rec.Code != http.StatusOK || strings.TrimSpace(body) != "" {
		t.Errorf("Karte ohne Recht: %d %q", rec.Code, body)
	}
	// Recht nur in einer Abteilung (nicht überall): ebenso
	h3 := pgadminCardHandler(t)
	h3.osAllHook = func(*http.Request, string) bool { return false }
	if rec, _ = post(h3, "1"); rec.Code != http.StatusForbidden {
		t.Errorf("Recht nur in einer Abteilung: %d", rec.Code)
	}
}

func TestPgadminSSOGateAndRoutes(t *testing.T) {
	_, perm, refType, _, ok := matchGate("POST", "/admin/server-config/pgadmin-sso")
	if !ok || perm != permPgadminSSO || refType != gateEverywhere {
		t.Errorf("Gate %q %q %v", perm, refType, ok)
	}
	got := map[string]bool{}
	_ = chi.Walk((&Handler{}).Routes(), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if strings.Contains(route, "pgadmin-sso") {
			got[method+" "+route] = true
		}
		return nil
	})
	if len(got) != 2 || !got["GET /admin/server-config/pgadmin-sso/card"] || !got["POST /admin/server-config/pgadmin-sso"] {
		t.Errorf("Wege: %v", got)
	}
}

// Das Skript setzt dieselbe Kopfzeile und denselben Umgebungsnamen wie der Go-Code; die Syntax prüft bash -n (nicht unter Windows:
// dort kann „bash“ das WSL-bash sein).
func TestPgadminScriptMatchesGo(t *testing.T) {
	raw, err := os.ReadFile("../../scripts/reset-pdh-pgadmin.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, want := range []string{pgadminSSOEnv, "--webserver-auth", "--no-webserver-auth", "AUTHENTICATION_SOURCES", "WEBSERVER_REMOTE_USER", "PGADMIN_LISTEN_ADDRESS"} {
		if !strings.Contains(s, want) {
			t.Errorf("Skript enthält %q nicht", want)
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	if out, err := exec.Command("bash", "-n", "../../scripts/reset-pdh-pgadmin.sh").CombinedOutput(); err != nil {
		t.Errorf("bash -n: %v %s", err, out)
	}
}
