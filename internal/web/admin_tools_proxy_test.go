package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/pkg/config"
)

func TestAdminToolProxy(t *testing.T) {
	var gotPath, gotScript, gotCookie string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotScript, gotCookie = r.URL.Path, r.Header.Get("X-Script-Name"), r.Header.Get("Cookie")
		if r.URL.Path == "/login" {
			http.Redirect(w, r, "/browser/", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer up.Close()
	t.Setenv("PDH_N8N_INTERNAL_URL", up.URL)
	t.Setenv("PDH_PGADMIN_INTERNAL_URL", up.URL)
	h := &Handler{}

	// n8n-Webhook ohne Anmeldung, Präfix weg, PDH-Cookie nicht weitergeben
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/n8n/webhook/abc", nil)
	req.Header.Set("Cookie", "pdh_token=x; n8n-auth=y")
	h.AdminToolProxy("n8n").ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || gotPath != "/webhook/abc" || gotCookie != "n8n-auth=y" {
		t.Errorf("Webhook: %d %q %q", rec.Code, gotPath, gotCookie)
	}

	// Editor ohne Sitzung → Anmeldung
	gotPath = ""
	rec = httptest.NewRecorder()
	h.AdminToolProxy("n8n").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/n8n/workflows", nil))
	if rec.Code != http.StatusFound || !strings.HasPrefix(rec.Header().Get("Location"), "/login?next=") || gotPath != "" {
		t.Errorf("ohne Anmeldung: %d %q (upstream %q)", rec.Code, rec.Header().Get("Location"), gotPath)
	}

	// pgAdmin: X-Script-Name, Weiterleitung bleibt unter /pgadmin/
	tool := adminTools[1]
	target := mustURL(t, up.URL)
	rec = httptest.NewRecorder()
	newPrefixProxy(target, tool, false, "").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/pgadmin/login", nil))
	if gotScript != "/pgadmin" || gotPath != "/login" || rec.Header().Get("Location") != "/pgadmin/browser/" {
		t.Errorf("pgAdmin: script %q path %q location %q", gotScript, gotPath, rec.Header().Get("Location"))
	}
	if len(enabledAdminTools()) != 2 {
		t.Error("eingerichtete Werkzeuge nicht erkannt")
	}
}

// W1 der Sicherheitsprüfung: Öffentliche Wege (n8n-Webhooks und -Formulare) laufen in einer Sandbox ohne den Ursprung
// des PDH; Formulare können trotzdem absenden (CORS nur für Origin „null“, ohne Anmeldedaten).
func TestAdminToolPublicSandbox(t *testing.T) {
	var gotMethod string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'self'")
		w.Header().Add("Set-Cookie", "pdh_token=untergeschoben; Path=/")
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		_, _ = w.Write([]byte("<form><script>fetch(location.href,{method:'POST'})</script></form>"))
	}))
	defer up.Close()
	t.Setenv("PDH_N8N_INTERNAL_URL", up.URL)
	h := &Handler{}
	serve := func(r *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.AdminToolProxy("n8n").ServeHTTP(rec, r)
		return rec
	}
	// Formular-Seite: Sandbox ohne allow-same-origin, die Policy des Werkzeugs bleibt, kein Cookie auf dem PDH-Ursprung
	rec := serve(httptest.NewRequest(http.MethodGet, "/n8n/form/abc", nil))
	csp := rec.Header().Values("Content-Security-Policy")
	if len(csp) != 2 || csp[1] != toolPublicCSP || !strings.Contains(csp[0], "frame-ancestors") {
		t.Fatalf("CSP der Formularseite: %q", csp)
	}
	if strings.Contains(toolPublicCSP, "allow-same-origin") || !strings.Contains(toolPublicCSP, "allow-scripts") || !strings.Contains(toolPublicCSP, "allow-forms") {
		t.Fatalf("Sandbox falsch: %s", toolPublicCSP)
	}
	if rec.Header().Get("Set-Cookie") != "" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("Cookie/nosniff: %q %q", rec.Header().Get("Set-Cookie"), rec.Header().Get("X-Content-Type-Options"))
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("CORS ohne Origin null")
	}
	// Absenden aus der Sandbox: Antwort lesbar für „null“, nie mit Anmeldedaten
	r := httptest.NewRequest(http.MethodPost, "/n8n/form/abc", strings.NewReader("a=1"))
	r.Header.Set("Origin", "null")
	rec = serve(r)
	if gotMethod != http.MethodPost || rec.Header().Get("Access-Control-Allow-Origin") != "null" || rec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Errorf("Absenden aus der Sandbox: %s %q %q", gotMethod, rec.Header().Get("Access-Control-Allow-Origin"), rec.Header().Get("Access-Control-Allow-Credentials"))
	}
	// Vorabfrage (x-auth-token) beantwortet das PDH selbst, nur für „null“
	gotMethod = ""
	r = httptest.NewRequest(http.MethodOptions, "/n8n/form/abc", nil)
	r.Header.Set("Origin", "null")
	r.Header.Set("Access-Control-Request-Method", "POST")
	r.Header.Set("Access-Control-Request-Headers", "x-auth-token")
	rec = serve(r)
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "null" || !strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "x-auth-token") || gotMethod != "" {
		t.Errorf("Vorabfrage: %d %v (upstream %q)", rec.Code, rec.Header(), gotMethod)
	}
	r = httptest.NewRequest(http.MethodOptions, "/n8n/form/abc", nil)
	r.Header.Set("Origin", "https://evil.example")
	r.Header.Set("Access-Control-Request-Method", "POST")
	if rec = serve(r); rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("Vorabfrage einer fremden Seite beantwortet")
	}
	// Webhook ebenso in der Sandbox
	if rec = serve(httptest.NewRequest(http.MethodPost, "/n8n/webhook/x", nil)); !strings.Contains(strings.Join(rec.Header().Values("Content-Security-Policy"), ";"), "sandbox") {
		t.Error("Webhook ohne Sandbox")
	}
	// Nicht-öffentliche Wege (Editor hinter der Anmeldung) bleiben ohne Sandbox
	rec = httptest.NewRecorder()
	newPrefixProxy(mustURL(t, up.URL), adminTools[0], false, "").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/n8n/home", nil))
	if strings.Contains(strings.Join(rec.Header().Values("Content-Security-Policy"), ";"), "sandbox") {
		t.Error("Editor in der Sandbox")
	}
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestServerConfigNextcloudAdminCard(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d := ServerConfigData{Groups: []envGroupView{{Key: "nextcloud"}}, NCAdmin: ncAdminView{Managed: true, User: "pdhNCadmin", Checked: "21.10.2026 08:00 – angemeldet", AgentReady: true, Configured: true, DefaultUser: "pdhNCadmin"}}
	d.Tab = "nextcloud"
	out := renderPage(t, tmpl, "server_config", d)
	for _, want := range []string{"PDH-Administrator in Nextcloud", `action="/admin/server-config/nextcloud/admin"`, `value="rotate"`, "zuletzt geprüft: 21.10.2026 08:00"} {
		if !strings.Contains(out, want) {
			t.Errorf("Server-Einstellungen enthalten %q nicht", want)
		}
	}
	// Der Hinweis auf die automatische Einrichtung steht nur, solange sie aussteht.
	hint := "richtet das PDH das Konto innerhalb von 15 Minuten selbst ein"
	if strings.Contains(out, hint) {
		t.Error("Hinweis auf die automatische Einrichtung trotz eingerichtetem Konto")
	}
	d.NCAdmin = ncAdminView{AgentReady: true, AutoPending: true, DefaultUser: "pdhNCadmin"}
	if out := renderPage(t, tmpl, "server_config", d); !strings.Contains(out, hint) {
		t.Error("Hinweis auf die automatische Einrichtung fehlt")
	}
}

func TestAgentTokenNotEditable(t *testing.T) {
	var sys envGroup
	for _, g := range envGroups {
		if g.Key == "system" {
			sys = g
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/server-config/save", strings.NewReader("PDH_UPDATE_AGENT_TOKEN=fremd&PDH_UPDATE_AGENT_URL=http://x&PDH_BACKUP_DIR=backups"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_ = req.ParseForm()
	upd, err := collectEnvUpdates(req, sys)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := upd["PDH_UPDATE_AGENT_TOKEN"]; ok {
		t.Error("Agent-Token darf nicht über die Server-Einstellungen gespeichert werden")
	}
	if _, ok := upd["PDH_UPDATE_AGENT_URL"]; ok {
		t.Error("Agent-Adresse darf nicht über die Server-Einstellungen gespeichert werden")
	}
	if !config.AgentKey("PDH_UPDATE_AGENT_TOKEN") || config.AgentKey("PDH_BACKUP_DIR") {
		t.Error("AgentKey falsch")
	}
}
