package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
)

// Knopf „Tailnet-Zugang einrichten“ (tailnet_setup.go): Agent als Testserver, ohne Datenbank.

type tsSetupEnv struct {
	h     *Handler
	perms map[string]bool
	mu    sync.Mutex
	calls []string
	reply string
}

func newTSSetupEnv(t *testing.T) *tsSetupEnv {
	t.Helper()
	e := &tsSetupEnv{reply: `{"ok":true,"state":"done","name":"pdh.t-1.ts.net"}`,
		perms: map[string]bool{permNetwork: true, "system.server_config": true, "system.manage_users": true}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		e.mu.Lock()
		defer e.mu.Unlock()
		e.calls = append(e.calls, r.Method+" "+r.URL.Path+" "+strings.TrimSpace(string(body)))
		io.WriteString(w, e.reply)
	}))
	t.Cleanup(srv.Close)
	fakeTailscale(t, map[string]string{
		"status --json --peers=false": `{"BackendState":"Running","Self":{"DNSName":"pdh.t-1.ts.net."}}`,
		"serve status --json":         `{}`,
	}, nil)
	resetTailnetCache()
	t.Cleanup(resetTailnetCache)
	t.Setenv("PDH_SERVER_PORT", "8090")
	e.h = &Handler{tmpl: loadTestTemplates(t), rbac: rbac.NewService(nil), updateAgentURL: srv.URL, updateAgentToken: "tok"}
	e.h.hasPermHook = func(_ *http.Request, p string) bool { return e.perms[p] }
	return e
}

func (e *tsSetupEnv) post(role users.Role, form url.Values, site string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, tailnetSetupPath, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if site != "" {
		req.Header.Set("Sec-Fetch-Site", site)
	}
	req = withUserCtx(req, &users.User{ID: "u-1", FirstName: "Ada", Role: role})
	rec := httptest.NewRecorder()
	e.h.TailnetSetupWeb(rec, req)
	return rec
}

func (e *tsSetupEnv) savedName() string {
	return e.h.getUpdateSetting(context.Background(), keyTerminalTailnetPrefix+e.h.dataNetServerName(), "")
}

func TestTailnetSetupRunsAgentAndSavesName(t *testing.T) {
	e := newTSSetupEnv(t)
	rec := e.post(users.RoleAdmin, url.Values{}, "same-origin")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != tailnetPath+"?n=setup" {
		t.Fatalf("%d %s %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if len(e.calls) != 1 || e.calls[0] != `POST /v1/tailscale/serve {"confirm":"","port":8090}` {
		t.Fatalf("Aufrufe: %q", e.calls)
	}
	if got := e.savedName(); got != "https://pdh.t-1.ts.net" {
		t.Errorf("Name: %q", got)
	}
}

// Ein von Hand eingetragener Name bleibt; ohne „Benutzer verwalten“ wird keiner geschrieben.
func TestTailnetSetupKeepsManualName(t *testing.T) {
	e := newTSSetupEnv(t)
	key := keyTerminalTailnetPrefix + e.h.dataNetServerName()
	_ = e.h.setUpdateSetting(context.Background(), key, "https://anders.t-1.ts.net")
	if loc := e.post(users.RoleAdmin, url.Values{}, "").Header().Get("Location"); loc != tailnetPath+"?n=setup-kept" || e.savedName() != "https://anders.t-1.ts.net" {
		t.Errorf("behalten: %s %q", loc, e.savedName())
	}
	_ = e.h.setUpdateSetting(context.Background(), key, "")
	e.perms["system.manage_users"] = false
	if loc := e.post(users.RoleAdmin, url.Values{}, "").Header().Get("Location"); loc != tailnetPath+"?n=setup-noname" || e.savedName() != "" {
		t.Errorf("ohne Recht: %s %q", loc, e.savedName())
	}
}

func TestTailnetSetupRefused(t *testing.T) {
	e := newTSSetupEnv(t)
	if rec := e.post(users.RoleViewer, url.Values{}, ""); rec.Code != http.StatusForbidden {
		t.Errorf("kein Administrator: %d", rec.Code)
	}
	if rec := e.post(users.RoleAdmin, url.Values{}, "cross-site"); rec.Code != http.StatusForbidden {
		t.Errorf("fremde Seite: %d", rec.Code)
	}
	e.perms["system.server_config"] = false
	if rec := e.post(users.RoleAdmin, url.Values{}, ""); rec.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", rec.Code)
	}
	if len(e.calls) != 0 {
		t.Errorf("Agent trotz Ablehnung gefragt: %q", e.calls)
	}
}

func TestTailnetSetupRibbonAndWidget(t *testing.T) {
	why := ""
	b := &BaseData{Page: "tailnet", Lang: "de", TailnetSetup: &why}
	acts := pageActionsByPage(b)
	if len(acts.Band) != 1 || acts.Band[0].Items[0].Post != tailnetSetupPath || acts.Band[0].Items[0].Confirm == "" || acts.Band[0].Items[0].Why != "" {
		t.Fatalf("Menüband: %+v", acts.Band)
	}
	why = "nur Administratoren"
	if it := pageActionsByPage(b).Band[0].Items[0]; it.Why != why {
		t.Errorf("ausgegraut: %+v", it)
	}
	for _, d := range widgetDefs {
		if d.Type == "stat_tailnet" {
			if d.Perm != permNetwork {
				t.Errorf("Recht: %q", d.Perm)
			}
			return
		}
	}
	t.Error("Widget fehlt")
}

func TestTailnetWidgetState(t *testing.T) {
	ours := tailnetLocal{Installed: true, Readable: true, LoggedIn: true, ServeKnown: true, ServeHTTPS: true, ServeToPDH: true, Name: "pdh.t-1.ts.net"}
	funnel := ours
	funnel.Funnel = true
	for _, c := range []struct {
		l     tailnetLocal
		value string
		alert bool
	}{
		{ours, "eingerichtet", false},
		{funnel, "Funnel an", true},
		{tailnetLocal{Installed: true, Readable: true, LoggedIn: true, ServeKnown: true}, "nicht eingerichtet", false},
		{tailnetLocal{Installed: true, Readable: true}, "nicht angemeldet", true},
		{tailnetLocal{Problem: tnMissing}, "nicht installiert", false},
		{tailnetLocal{Installed: true, Problem: tnDown}, "nicht lesbar", true},
	} {
		if got := tailnetStat("de", c.l); got.Value != c.value || got.Alert != c.alert || got.URL != tailnetPath {
			t.Errorf("%+v: %+v", c.l, got)
		}
	}
}
