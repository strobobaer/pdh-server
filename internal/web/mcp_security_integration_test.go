//go:build integration

// Sicherheitsprüfung KI-Zugang: Kommentar-Recht, Abteilungsgrenze des Administrators, offene Anfragen je
// Absender, Kennwortwechsel.
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/modules/faults"
	"pdh/internal/modules/tasks"
	"pdh/pkg/config"
)

// mcpToolCall: ein Werkzeug über /mcp mit Schlüssel; liefert Text und Fehlerkennzeichen.
func mcpToolCall(t *testing.T, h *Handler, key, tool string, args map[string]any) (string, bool) {
	t.Helper()
	mcpResetRate()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	rec := mcpCall(h, key, string(b))
	var resp struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
			IsError bool                    `json:"isError"`
		} `json:"result"`
		Error *mcpError `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Error != nil || len(resp.Result.Content) == 0 {
		return rec.Body.String(), true
	}
	return resp.Result.Content[0].Text, resp.Result.IsError
}

// mcpTestKey legt einen schreibenden Schlüssel an und räumt Zugänge und Protokoll wieder weg.
func (e *atEnv) mcpTestKey(uid string) string {
	k, err := mcpNewSecret()
	e.must(err)
	e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, scope, expires_at)
		VALUES ($1::uuid, 'Testschlüssel', $2, 'pdhmcp_w', 'write', now() + interval '1 day')`, uid, mcpHash(k))
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM mcp_calls WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM mcp_tokens WHERE user_id = $1::uuid`, uid)
	})
	return k
}

func TestMCPCommentNeedsCommentRightIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	h.tasks = tasks.NewService(tasks.NewRepository(e.pool))
	boss := e.user("mcp-cboss", "admin", false)
	uid := e.user("mcp-cread", "worker", false)
	// lesen ja, bearbeiten nein, an der Aufgabe nicht beteiligt
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted)
		SELECT $1::uuid, id, key <> 'tasks.edit' FROM permissions WHERE key IN ('mcp.use', 'mcp.work', 'tasks.view', 'tasks.edit')
		ON CONFLICT DO NOTHING`, uid)
	e.exec(`DELETE FROM role_permissions WHERE permission_id = (SELECT id FROM permissions WHERE key = 'tasks.edit')
		AND role_id = (SELECT id FROM roles WHERE key = 'worker')`)
	e.warm()
	task := e.id(`INSERT INTO tasks (title, created_by, responsible_to) VALUES ('KI Kommentar', $1::uuid, $1::uuid) RETURNING id::text`, boss)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM tasks WHERE id = $1::uuid`, task) })
	key := e.mcpTestKey(uid)
	t.Chdir("../..")
	if out, isErr := mcpToolCall(t, h, key, "work_comment", map[string]any{"type": "task", "id": task, "text": "darf nicht"}); !isErr {
		t.Errorf("Kommentar ohne Kommentar-Recht: %s", out)
	}
}

func TestMCPWorkAdminHomeBoundaryIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	h.faults = faults.NewService(faults.NewRepository(e.pool), nil)
	_, u, _, _, _, infB := e.adminHome(t)
	// Störung an einer Anlage der fremden Abteilung, die Person ist beteiligt.
	fault := e.id(`INSERT INTO faults (title, infrastructure_id, created_by, assigned_to) VALUES ('KI Grenze', $1::uuid, $2::uuid, $2::uuid) RETURNING id::text`, infB, u.ID)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM faults WHERE id = $1::uuid`, fault) })
	key := e.mcpTestKey(u.ID)
	t.Chdir("../..")
	stand := func(id string) string {
		v, err := h.mcpWorkStand(e.ctx, "fault", id)
		e.must(err)
		return v
	}
	closed := e.id(`INSERT INTO faults (title, infrastructure_id, created_by, assigned_to, status) VALUES ('KI Grenze zu', $1::uuid, $2::uuid, $2::uuid, 'resolved') RETURNING id::text`, infB, u.ID)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM faults WHERE id = $1::uuid`, closed) })
	for _, c := range []struct {
		tool, id string
		args     map[string]any
	}{
		{"work_action", fault, map[string]any{"text": "nein"}},
		{"work_comment", fault, map[string]any{"text": "nein"}},
		{"work_finish", fault, map[string]any{"comment": "nein", "no_parts": true, "root_cause": "nein"}},
		{"work_reopen", closed, map[string]any{}},
	} {
		c.args["type"], c.args["id"], c.args["stand"] = "fault", c.id, stand(c.id)
		if out, isErr := mcpToolCall(t, h, key, c.tool, c.args); !isErr || !strings.Contains(out, "keine Berechtigung") {
			t.Errorf("%s an der Abteilungsgrenze vorbei: %s", c.tool, out)
		}
	}
	// App: derselbe Prüfkern.
	r := withUser(httptest.NewRequest("GET", "/api/app/v1/work/fault/"+fault, nil), u)
	r = r.WithContext(withAdminActorWay(r.Context(), u.ID, "", adminWayApp, r.URL.Path))
	p, err := h.workCan(r, "fault", fault)
	e.must(err)
	if p.Access != appWorkForbidden {
		t.Errorf("App an der Abteilungsgrenze vorbei: %+v", p)
	}
}

func TestMCPPendingRequestsPerSenderIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	h.mailCfg = config.MailConfig{PublicURL: "https://pdh.example"}
	e.setting(keyMCPConnector, "1")
	e.exec(`DELETE FROM mcp_oauth_requests`)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM mcp_oauth_requests`) })
	t.Chdir("../..")
	authorize := "/oauth/authorize?" + url.Values{"response_type": {"code"}, "client_id": {"pdh-claude"}, "redirect_uri": {mcpTestRedirect},
		"state": {"xyz"}, "code_challenge": {strings.Repeat("a", 43)}, "code_challenge_method": {"S256"}}.Encode()
	ask := func(addr string) bool {
		mcpResetRate()
		req := httptest.NewRequest("GET", authorize, nil)
		req.RemoteAddr = addr
		rec := httptest.NewRecorder()
		h.MCPOAuthPublic(rec, req)
		return rec.Code == http.StatusFound && strings.Contains(rec.Header().Get("Location"), "anfrage=")
	}
	n := 0
	for i := 0; i < 40; i++ {
		if ask("198.51.100.7:4000") {
			n++
		}
	}
	if n != mcpMaxPendingSender {
		t.Errorf("ein Absender hält %d offene Anfragen", n)
	}
	if !ask("198.51.100.8:4000") {
		t.Error("ein anderer Absender ist mit ausgesperrt")
	}
	// IPv6: ein /64 ist ein Absender.
	for i := 0; i < mcpMaxPendingSender; i++ {
		ask("[2001:db8:1:2::1]:4000")
	}
	if ask("[2001:db8:1:2::ffff]:4000") {
		t.Error("zweite Adresse im selben /64 zählt nicht mit")
	}
}

// mcpTestConnection legt eine Verbindung mit Zugriffs-Token an, eine Stunde alt.
func (e *atEnv) mcpTestConnection(uid string) (id, access string) {
	access, err := mcpRandom(mcpAccessPrefix)
	e.must(err)
	id = e.id(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, scope, kind, client_id, created_at, expires_at)
		VALUES ($1::uuid, 'Claude', $2, 'connector', 'read', 'connector', 'pdh-claude', now() - interval '1 hour', now() + interval '1 day') RETURNING id::text`,
		uid, mcpHash("x"+access))
	e.exec(`INSERT INTO mcp_oauth_pairs (token_id, access_hash, refresh_hash, access_expires)
		VALUES ($1::uuid, $2, $3, now() + interval '1 hour')`, id, mcpHash(access), mcpHash("r"+access))
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM mcp_tokens WHERE user_id = $1::uuid`, uid)
	})
	return id, access
}

func TestMCPStaleConnectionIsRevokedIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	h.mailCfg = config.MailConfig{PublicURL: "https://pdh.example"}
	uid := e.user("mcp-stale", "admin", false)
	e.warm()
	e.setting(keyMCPConnector, "1")
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	revoked := func(id string) (b bool) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT revoked_at IS NOT NULL FROM mcp_tokens WHERE id = $1::uuid`, id).Scan(&b))
		return b
	}
	used, access := e.mcpTestConnection(uid)
	idle, _ := e.mcpTestConnection(uid)
	t.Chdir("../..")
	mcpResetRate()
	if rec := mcpCall(h, access, list); rec.Code != http.StatusOK {
		t.Fatalf("Verbindung: %d %s", rec.Code, rec.Body.String())
	}
	e.exec(`UPDATE users SET password_hash = 'neu' WHERE id = $1::uuid`, uid)
	if rec := mcpCall(h, access, list); rec.Code != http.StatusUnauthorized {
		t.Fatalf("nach Kennwortwechsel: %d", rec.Code)
	}
	if !revoked(used) {
		t.Error("abgelehnte Verbindung gilt in der Liste noch als gültig")
	}
	// Nie wieder benutzte Verbindungen: spätestens die Liste führt sie als zurückgezogen.
	tokens, err := h.listMCPTokens(e.ctx, uid)
	e.must(err)
	for _, tk := range tokens {
		if tk.ID == idle && tk.Revoked == nil {
			t.Error("unbenutzte Verbindung nach Kennwortwechsel nicht zurückgezogen")
		}
	}
}

func TestMCPPasswordChangeDueIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	h.mailCfg = config.MailConfig{PublicURL: "https://pdh.example"}
	uid := e.user("mcp-pwdue", "admin", false)
	e.warm()
	e.setting(keyMCPConnector, "1")
	key := e.mcpTestKey(uid)
	_, access := e.mcpTestConnection(uid)
	u, err := h.userByID(e.ctx, uid)
	e.must(err)
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	t.Chdir("../..")
	req := withUser(httptest.NewRequest("GET", "/oauth/consent", nil), u)
	if msg := h.mcpConsentBlock(req, u); msg != "" {
		t.Fatalf("vorher gesperrt: %s", msg)
	}
	e.must(h.users.SetMustChange(e.ctx, uid, true))
	if msg := h.mcpConsentBlock(req, u); !strings.Contains(msg, "Kennwort") {
		t.Errorf("Freigabe trotz fälligem Kennwortwechsel: %q", msg)
	}
	for name, k := range map[string]string{"Schlüssel": key, "Verbindung": access} {
		mcpResetRate()
		if rec := mcpCall(h, k, list); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s trotz fälligem Kennwortwechsel: %d", name, rec.Code)
		}
	}
}
