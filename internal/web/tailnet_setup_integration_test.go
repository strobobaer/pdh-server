//go:build integration

package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Seite Tailnet nach „Tailnet-Zugang einrichten“: Rückfrage bei fremder Einstellung, Freischalt-Link,
// Fehlertext und die Taste im Menüband – ganze Seite im neuen Rahmen.
func TestTailnetSetupPageIntegration(t *testing.T) {
	e := newATEnv(t)
	uid := e.user("tsa", "admin", false)
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1`, uid)
	e.warm()
	reply := ""
	var last string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		last = string(body)
		io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	fakeTailscale(t, map[string]string{
		"status --json --peers=false": `{"BackendState":"Running","Self":{"DNSName":"pdh.t-1.ts.net."}}`,
		"serve status --json":         `{}`,
	}, nil)
	resetTailnetCache()
	t.Cleanup(resetTailnetCache)
	tmpl := loadTestTemplates(t)
	t.Chdir("../..") // render liest web/templates relativ zum Arbeitsordner
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), "test-secret", 1),
		jwtSecret: "test-geheim", tmpl: tmpl, updateAgentURL: srv.URL, updateAgentToken: "tok"}
	admin := &users.User{ID: uid, Role: users.RoleAdmin}
	post := func(form url.Values) string {
		req := withUser(httptest.NewRequest("POST", tailnetSetupPath, strings.NewReader(form.Encode())), admin)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.TailnetSetupWeb(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	get := httptest.NewRecorder()
	h.TailnetPage(get, withUser(httptest.NewRequest("GET", tailnetPath, nil), admin))
	for _, want := range []string{`id="tn-setup"`, `class="ribbon-form" method="POST" action="/admin/network/tailnet/einrichten"`} {
		if !strings.Contains(get.Body.String(), want) {
			t.Errorf("Seite, fehlt: %q (%d)", want, get.Code)
		}
	}

	reply = `{"ok":false,"kind":"confirm","error":"belegt","token":"abc123","current":["https Port 443 → http://127.0.0.1:3000"]}`
	out := post(url.Values{})
	for _, want := range []string{"http://127.0.0.1:3000", `name="confirm" value="abc123"`, "Ersetzen und auf das PDH zeigen"} {
		if !strings.Contains(out, want) {
			t.Errorf("Rückfrage, fehlt: %q", want)
		}
	}
	post(url.Values{"confirm": {"abc123"}})
	if !strings.Contains(last, `"confirm":"abc123"`) {
		t.Errorf("Kennung fehlt: %s", last)
	}

	reply = `{"ok":false,"kind":"enable","error":"https ist noch nicht freigeschaltet","url":"https://login.tailscale.com/f/serve?node=n1"}`
	if !strings.Contains(post(url.Values{}), `href="https://login.tailscale.com/f/serve?node=n1"`) {
		t.Error("Freischalt-Link fehlt")
	}
	reply = `{"ok":false,"kind":"enable","error":"nein","url":"https://evil.example/"}`
	if strings.Contains(post(url.Values{}), "evil.example") {
		t.Error("fremder Link übernommen")
	}
	reply = `{"ok":false,"error":"tailscale antwortet nicht"}`
	if !strings.Contains(post(url.Values{}), "tailscale antwortet nicht") {
		t.Error("Fehlertext fehlt")
	}
}
