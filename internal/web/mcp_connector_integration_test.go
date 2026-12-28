//go:build integration

// KI-Zugang: Verbinden über die Anmeldung (mcp_oauth.go) und die Vorgangs-Werkzeuge (mcp_work.go).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "MCPConnector|MCPWork" ./internal/web/
package web

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"pdh/internal/modules/faults"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
	"pdh/pkg/config"
)

const mcpTestRedirect = "https://claude.ai/api/mcp/auth_callback"

func mcpResetRate() {
	mcpRate.mu.Lock()
	mcpRate.win = map[string]*mcpWindow{}
	mcpRate.mu.Unlock()
}

func TestMCPConnectorIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	h.mailCfg = config.MailConfig{PublicURL: "https://pdh.example"}
	admin := e.user("mcp-con", "admin", false)
	hash, err := bcrypt.GenerateFromPassword([]byte("Kennwort-123!"), bcrypt.MinCost)
	e.must(err)
	e.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, admin, string(hash))
	e.warm()
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_calls WHERE user_id = $1::uuid`, admin)
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_tokens WHERE user_id = $1::uuid`, admin)
		_, _ = e.pool.Exec(bg, `DELETE FROM app_settings WHERE key = $1`, keyMCPConnector)
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_oauth_requests`)
	})
	t.Chdir("../..")
	u, err := h.userByID(e.ctx, admin)
	e.must(err)
	mcpResetRate()

	verifier := strings.Repeat("abcdefgh", 6)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	public := func(method, target string, form url.Values) *httptest.ResponseRecorder {
		var req *http.Request
		if form != nil {
			req = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			req = httptest.NewRequest(method, target, nil)
		}
		rec := httptest.NewRecorder()
		h.MCPOAuthPublic(rec, req)
		return rec
	}
	authorize := "/oauth/authorize?" + url.Values{"response_type": {"code"}, "client_id": {"pdh-claude"}, "redirect_uri": {mcpTestRedirect},
		"state": {"xyz"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}, "resource": {"https://pdh.example/mcp"}}.Encode()

	// Schalter aus: nichts da.
	if rec := public("GET", authorize, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("Schalter aus: %d", rec.Code)
	}
	e.exec(`INSERT INTO app_settings (key, value) VALUES ($1, '1') ON CONFLICT (key) DO UPDATE SET value = '1'`, keyMCPConnector)
	// Fremder Rücksprung: nie weiterleiten.
	if rec := public("GET", strings.Replace(authorize, "claude.ai", "evil.example", 1), nil); rec.Code != http.StatusBadRequest || rec.Header().Get("Location") != "" {
		t.Errorf("fremder Rücksprung: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	start := func() (string, *http.Cookie) {
		rec := public("GET", authorize, nil)
		loc, _ := url.Parse(rec.Header().Get("Location"))
		ref := loc.Query().Get("anfrage")
		if rec.Code != http.StatusFound || ref == "" || len(rec.Result().Cookies()) != 1 {
			t.Fatalf("authorize: %d %s", rec.Code, rec.Body.String())
		}
		return ref, rec.Result().Cookies()[0]
	}
	consent := func(form url.Values, c *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/oauth/consent", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if c != nil {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		h.MCPConsentWeb(rec, withUser(req, u))
		return rec
	}
	connect := func() {
		rec := httptest.NewRecorder()
		h.MCPConnectWeb(rec, withUser(httptest.NewRequest("POST", "/mcp-zugang/verbinden", nil), u))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "msg=window") {
			t.Fatalf("verbinden: %d %s", rec.Code, rec.Header().Get("Location"))
		}
	}

	ref, cookie := start()
	allow := url.Values{"anfrage": {ref}, "decision": {"allow"}, "password": {"Kennwort-123!"}, "write": {"1"}}
	// Ohne „Verbinden“ keine Freigabe.
	if rec := consent(allow, cookie); rec.Header().Get("Location") != "" || !strings.Contains(rec.Body.String(), "Verbinden") {
		t.Errorf("ohne Fenster: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	connect()
	// Fremder Browser (ohne Cookie) und falsches Kennwort.
	if rec := consent(allow, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("ohne Cookie: %d", rec.Code)
	}
	bad := url.Values{"anfrage": {ref}, "decision": {"allow"}, "password": {"falsch"}}
	if rec := consent(bad, cookie); rec.Code != http.StatusUnauthorized || rec.Header().Get("Location") != "" {
		t.Errorf("falsches Kennwort: %d", rec.Code)
	}
	rec := consent(allow, cookie)
	loc, _ := url.Parse(rec.Header().Get("Location"))
	code := loc.Query().Get("code")
	if rec.Code != http.StatusFound || code == "" || loc.Query().Get("state") != "xyz" || loc.Host != "claude.ai" {
		t.Fatalf("Freigabe: %d %s %.300s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	token := func(form url.Values) (int, map[string]any) {
		rec := public("POST", "/oauth/token", form)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	exchange := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {"pdh-claude"},
		"redirect_uri": {mcpTestRedirect}, "code_verifier": {strings.Repeat("x", 48)}}
	if c, out := token(exchange); c != http.StatusBadRequest || out["error"] != "invalid_grant" {
		t.Errorf("falscher PKCE-Wert: %d %v", c, out)
	}
	exchange.Set("code_verifier", verifier)
	c, out := token(exchange)
	access, _ := out["access_token"].(string)
	refresh, _ := out["refresh_token"].(string)
	if c != http.StatusOK || !strings.HasPrefix(access, mcpAccessPrefix) || out["scope"] != "write" {
		t.Fatalf("Token: %d %v", c, out)
	}
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if rec := mcpCall(h, access, list); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "work_create") {
		t.Errorf("tools/list mit Verbindung: %d %.200s", rec.Code, rec.Body.String())
	}
	if rec := mcpCall(h, refresh, list); rec.Code != http.StatusUnauthorized {
		t.Errorf("Erneuerungs-Token an /mcp: %d", rec.Code)
	}
	renew := func(tok string) (int, map[string]any) {
		return token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok}, "client_id": {"pdh-claude"}})
	}
	c, out = renew(refresh)
	access2, _ := out["access_token"].(string)
	if c != http.StatusOK || access2 == "" || access2 == access {
		t.Fatalf("erneuern: %d %v", c, out)
	}
	// Altes Erneuerungs-Token nach der Schonfrist: die ganze Verbindung endet.
	e.exec(`UPDATE mcp_oauth_pairs SET rotated_at = now() - interval '5 minutes' WHERE rotated_at IS NOT NULL`)
	if c, _ := renew(refresh); c != http.StatusBadRequest {
		t.Errorf("altes Token: %d", c)
	}
	if rec := mcpCall(h, access2, list); rec.Code != http.StatusUnauthorized {
		t.Errorf("nach Diebstahl: %d", rec.Code)
	}

	// Zweite Verbindung: Code zweimal, Schalter aus, gesperrte Person.
	grant := func() (string, url.Values) {
		ref, cookie := start()
		connect()
		rec := consent(url.Values{"anfrage": {ref}, "decision": {"allow"}, "password": {"Kennwort-123!"}}, cookie)
		loc, _ := url.Parse(rec.Header().Get("Location"))
		f := url.Values{"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")}, "client_id": {"pdh-claude"},
			"redirect_uri": {mcpTestRedirect}, "code_verifier": {verifier}}
		c, out := token(f)
		if c != http.StatusOK || out["scope"] != "read" {
			t.Fatalf("zweite Verbindung: %d %v", c, out)
		}
		return out["access_token"].(string), f
	}
	ro, used := grant()
	if rec := mcpCall(h, ro, list); strings.Contains(rec.Body.String(), "work_create") {
		t.Error("nur lesen sieht work_create")
	}
	if c, _ := token(used); c != http.StatusBadRequest {
		t.Errorf("Code zweimal: %d", c)
	}
	if rec := mcpCall(h, ro, list); rec.Code != http.StatusUnauthorized {
		t.Errorf("nach doppeltem Code: %d", rec.Code)
	}
	off, _ := grant()
	e.exec(`UPDATE app_settings SET value = '0' WHERE key = $1`, keyMCPConnector)
	if rec := mcpCall(h, off, list); rec.Code != http.StatusUnauthorized {
		t.Errorf("Schalter aus: %d", rec.Code)
	}
	e.exec(`UPDATE app_settings SET value = '1' WHERE key = $1`, keyMCPConnector)
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, admin)
	if rec := mcpCall(h, off, list); rec.Code != http.StatusUnauthorized {
		t.Errorf("gesperrte Person: %d", rec.Code)
	}
	e.exec(`UPDATE users SET active = true WHERE id = $1::uuid`, admin)
}

func TestMCPWorkIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	h.tickets = tickets.NewService(tickets.NewRepository(e.pool))
	h.tasks = tasks.NewService(tasks.NewRepository(e.pool))
	h.faults = faults.NewService(faults.NewRepository(e.pool), nil)
	admin := e.user("mcp-work", "admin", false)
	viewer := e.user("mcp-workv", "viewer", false)
	// Betrachter mit den Rechten des KI-Zugangs: die Rolle allein darf trotzdem nichts schreiben.
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted)
		SELECT $1::uuid, id, true FROM permissions WHERE key IN ('mcp.use', 'mcp.work')`, viewer)
	e.warm()
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM tasks WHERE created_by = $1::uuid`, admin)
		for _, uid := range []string{admin, viewer} {
			_, _ = e.pool.Exec(bg, `DELETE FROM mcp_calls WHERE user_id = $1::uuid`, uid)
			_, _ = e.pool.Exec(bg, `DELETE FROM mcp_tokens WHERE user_id = $1::uuid`, uid)
		}
	})
	t.Chdir("../..")
	key := func(uid string) string {
		k, _ := mcpNewSecret()
		e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, scope, expires_at)
			VALUES ($1::uuid, 'Testschlüssel', $2, 'pdhmcp_w', 'write', now() + interval '1 day')`, uid, mcpHash(k))
		return k
	}
	ak, vk := key(admin), key(viewer)
	call := func(k, tool string, args map[string]any) (string, bool) {
		t.Helper()
		mcpResetRate()
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		rec := mcpCall(h, k, string(b))
		var resp struct {
			Result struct {
				Content []struct{ Text string } `json:"content"`
				IsError bool                    `json:"isError"`
			} `json:"result"`
			Error *mcpError `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%s: %s", tool, rec.Body.String())
		}
		if resp.Error != nil || len(resp.Result.Content) == 0 {
			return rec.Body.String(), true
		}
		return resp.Result.Content[0].Text, resp.Result.IsError
	}
	type res struct{ ID, Stand string }
	ok := func(tool string, args map[string]any) res {
		t.Helper()
		out, isErr := call(ak, tool, args)
		var r res
		if isErr || json.Unmarshal([]byte(out), &r) != nil {
			t.Fatalf("%s: %s", tool, out)
		}
		return r
	}
	if out, isErr := call(vk, "work_create", map[string]any{"type": "ticket", "title": "nein"}); !isErr {
		t.Errorf("Betrachter legt an: %s", out)
	}
	if out, isErr := call(ak, "work_options", map[string]any{}); isErr || !strings.Contains(out, "priorities") {
		t.Errorf("work_options: %s", out)
	}
	infra := e.infra("Presse ", "", "")
	for i, kind := range mcpWorkKinds {
		c := ok("work_create", map[string]any{"type": kind, "title": "KI " + kind, "description": "Test", "asset_id": infra, "priority": "high", "due_date": "2027-01-15"})
		if c.ID == "" || c.Stand == "" {
			t.Fatalf("%s: %+v", kind, c)
		}
		out, isErr := call(ak, "get_record", map[string]any{"type": kind, "id": c.ID})
		m := regexp.MustCompile(`stand: (\S+)`).FindStringSubmatch(out)
		if isErr || m == nil || m[1] != c.Stand {
			t.Errorf("%s get_record: %v %s", kind, m, out)
		}
		u := ok("work_update", map[string]any{"type": kind, "id": c.ID, "stand": c.Stand, "status": "in_progress", "assignees": []string{admin}})
		if out, isErr := call(ak, "work_update", map[string]any{"type": kind, "id": c.ID, "stand": c.Stand, "due_date": "2027-02-01"}); !isErr || !strings.Contains(out, "inzwischen geändert") {
			t.Errorf("%s alter Stand: %s", kind, out)
		}
		if out, isErr := call(vk, "work_action", map[string]any{"type": kind, "id": c.ID, "text": "nein"}); !isErr {
			t.Errorf("%s Betrachter Maßnahme: %s", kind, out)
		}
		a := ok("work_action", map[string]any{"type": kind, "id": c.ID, "text": "Sensor getauscht"})
		if a.Stand == u.Stand {
			t.Errorf("%s: Stand nach Maßnahme unverändert", kind)
		}
		if kind != "task" {
			a = ok("work_comment", map[string]any{"type": kind, "id": c.ID, "text": "Kommentar"})
			if out, isErr := call(ak, "work_update", map[string]any{"type": kind, "id": c.ID, "stand": a.Stand, "title": "neu"}); !isErr {
				t.Errorf("%s Titel: %s", kind, out)
			}
		} else {
			a = ok("work_update", map[string]any{"type": kind, "id": c.ID, "stand": a.Stand, "title": "KI Aufgabe neu"})
			var title, desc string
			e.must(e.pool.QueryRow(e.ctx, `SELECT title, description FROM tasks WHERE id = $1::uuid`, c.ID).Scan(&title, &desc))
			if title != "KI Aufgabe neu" || desc != "Test" {
				t.Errorf("Aufgabe: %q %q", title, desc)
			}
		}
		if out, isErr := call(ak, "work_finish", map[string]any{"type": kind, "id": c.ID, "stand": a.Stand, "comment": "erledigt", "root_cause": "Verschleiß"}); !isErr {
			t.Errorf("%s ohne Zeit/Material: %s", kind, out)
		}
		f := ok("work_finish", map[string]any{"type": kind, "id": c.ID, "stand": a.Stand, "comment": "erledigt", "root_cause": "Verschleiß", "no_parts": true, "minutes": 15})
		var status string
		var minutes, hist int
		e.must(e.pool.QueryRow(e.ctx, `SELECT status::text FROM `+completionKinds[kind].Table+` WHERE id = $1::uuid`, c.ID).Scan(&status))
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(sum(duration_min), 0)::int FROM time_entries WHERE ref_id = $1::uuid AND user_id = $2::uuid`, c.ID, admin).Scan(&minutes))
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND message LIKE '%über den KI-Zugang (Testschlüssel)%'`, c.ID).Scan(&hist))
		var wait int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM mcp_proposals WHERE user_id = $1::uuid AND kind = 'time' AND link_ref = $2`, admin, kind+":"+c.ID).Scan(&wait))
		e.exec(`DELETE FROM mcp_proposals WHERE user_id = $1::uuid`, admin) // Platz für den nächsten Vorgang
		if !closedStatus[status] || minutes != 0 || wait != 1 || hist < 4 {
			t.Errorf("%s abgeschlossen: %s %d Min, %d Verlauf", kind, status, minutes, hist)
		}
		if out, isErr := call(ak, "work_update", map[string]any{"type": kind, "id": c.ID, "stand": f.Stand, "due_date": "2027-02-01"}); !isErr {
			t.Errorf("%s abgeschlossen geändert: %s", kind, out)
		}
		ok("work_reopen", map[string]any{"type": kind, "id": c.ID, "stand": f.Stand})
		e.must(e.pool.QueryRow(e.ctx, `SELECT status::text FROM `+completionKinds[kind].Table+` WHERE id = $1::uuid`, c.ID).Scan(&status))
		if closedStatus[status] {
			t.Errorf("%s nicht wieder offen: %s", kind, status)
		}
		if kind != "task" {
			var origin string
			e.must(e.pool.QueryRow(e.ctx, `SELECT origin FROM `+completionKinds[kind].Table+` WHERE id = $1::uuid`, c.ID).Scan(&origin))
			if origin != "ki" {
				t.Errorf("%s Herkunft %q", kind, origin)
			}
		}
		// archiviert ist immer auch abgeschlossen (offene Vorgänge holt ein Auslöser aus dem Archiv)
		e.exec(`UPDATE `+completionKinds[kind].Table+` SET status = 'resolved', archived_at = now() WHERE id = $1::uuid`, c.ID)
		if out, isErr := call(ak, "work_action", map[string]any{"type": kind, "id": c.ID, "text": "zu spät"}); !isErr {
			t.Errorf("%s archiviert: %s", kind, out)
		}
		// Die nächste Art bucht wieder Zeit – sonst überschneidet sie sich mit dieser (richtigerweise).
		e.exec(`UPDATE time_entries SET started_at = started_at - make_interval(hours => $2), ended_at = ended_at - make_interval(hours => $2) WHERE ref_id = $1::uuid`, c.ID, 2*(i+1))
	}
}
