//go:build integration

// KI-Zugang (MCP, 0.82.91) gegen die Labor-Datenbank: Schlüssel anlegen über die Seite,
// Protokoll über /mcp, Abweisung ohne Recht, nach Zurückziehen, nach Ablauf und bei
// gesperrtem Benutzer.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MCP ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

func mcpTestHandler(t *testing.T, e *atEnv) *Handler {
	mcpOpenMonth(t, func(a time.Time) time.Time { return monthStart(a).AddDate(0, -1, 0) })
	return &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), "test-secret", 1), jwtSecret: "test-geheim", tmpl: loadTestTemplates(t)}
}

func mcpCall(h *Handler, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:5000"
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	rec := httptest.NewRecorder()
	h.MCPServe(rec, req)
	return rec
}

func TestMCPEndToEndIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	h2 := mcpTestHandler(t, e) // vor dem Ordnerwechsel (Vorlagen)
	admin := e.user("mcp-admin", "admin", false)
	viewer := e.user("mcp-viewer", "viewer", false)
	e.warm()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM mcp_tokens WHERE user_id = ANY($1::uuid[])`, []string{admin, viewer})
	})
	u, err := h.userByID(e.ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	// Anlegen über die Seite: Schlüssel steht einmal in der Antwort, gespeichert nur der Hash.
	t.Chdir("../..") // render liest web/templates/… relativ zum Arbeitsordner
	form := url.Values{"name": {"Test Claude"}, "days": {"30"}}
	req := httptest.NewRequest("POST", "/mcp-zugang", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(context.WithValue(req.Context(), "user", u))
	rec := httptest.NewRecorder()
	h.MCPTokenCreateWeb(rec, req)
	key := regexp.MustCompile(`pdhmcp_[A-Za-z0-9_-]{40,}`).FindString(rec.Body.String())
	if rec.Code != http.StatusOK || key == "" {
		t.Fatalf("Anlegen: %d, kein Schlüssel in der Seite: %.300s", rec.Code, rec.Body.String())
	}
	var stored int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM mcp_tokens WHERE user_id = $1::uuid AND token_hash = $2 AND expires_at < now() + interval '31 days'`, admin, mcpHash(key)).Scan(&stored))
	if stored != 1 {
		t.Fatalf("gespeichert: %d", stored)
	}

	rec = mcpCall(h, key, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	var resp struct {
		Result map[string]any `json:"result"`
		Error  *mcpError      `json:"error"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &resp) != nil || resp.Result["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize: %d %s", rec.Code, rec.Body.String())
	}
	if rec = mcpCall(h, key, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); rec.Code != http.StatusAccepted {
		t.Errorf("Mitteilung: %d", rec.Code)
	}
	rec = mcpCall(h, key, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if !strings.Contains(rec.Body.String(), `"name":"search"`) || !strings.Contains(rec.Body.String(), `"readOnlyHint":true`) {
		t.Errorf("tools/list: %s", rec.Body.String())
	}
	for _, call := range []string{
		`{"name":"search","arguments":{"query":"zz-mcp-nichts-zu-finden"}}`,
		`{"name":"list_records","arguments":{"type":"fault","status":"open","limit":3}}`,
		`{"name":"due_maintenance","arguments":{"days":7}}`,
	} {
		rec = mcpCall(h, key, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":`+call+`}`)
		resp.Result, resp.Error = nil, nil
		if json.Unmarshal(rec.Body.Bytes(), &resp) != nil || resp.Error != nil || resp.Result["isError"] != false {
			t.Errorf("tools/call %s: %s", call, rec.Body.String())
		}
	}
	var used bool
	e.must(e.pool.QueryRow(e.ctx, `SELECT last_used_at IS NOT NULL FROM mcp_tokens WHERE token_hash = $1`, mcpHash(key)).Scan(&used))
	if !used {
		t.Error("zuletzt genutzt nicht gesetzt")
	}

	// Falscher Schlüssel, Rolle ohne Recht, abgelaufen, gesperrter Benutzer, zurückgezogen.
	if rec = mcpCall(h, key+"x", `{"jsonrpc":"2.0","id":1,"method":"ping"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("falscher Schlüssel: %d", rec.Code)
	}
	vkey, _ := mcpNewSecret()
	e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, expires_at) VALUES ($1::uuid, 'v', $2, 'pdhmcp_v', now() + interval '1 day')`, viewer, mcpHash(vkey))
	if rec = mcpCall(h, vkey, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); rec.Code != http.StatusForbidden {
		t.Errorf("ohne mcp.use: %d", rec.Code)
	}
	okey, _ := mcpNewSecret()
	e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, created_at, expires_at) VALUES ($1::uuid, 'alt', $2, 'pdhmcp_o', now() - interval '2 days', now() - interval '1 day')`, admin, mcpHash(okey))
	if rec = mcpCall(h, okey, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("abgelaufen: %d", rec.Code)
	}
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, admin)
	if rec = mcpCall(h, key, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("gesperrter Benutzer: %d", rec.Code)
	}
	e.exec(`UPDATE users SET active = true WHERE id = $1::uuid`, admin)

	var id string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM mcp_tokens WHERE token_hash = $1`, mcpHash(key)).Scan(&id))
	// Fremder Schlüssel: ohne mcp.admin nicht zurückziehbar.
	vu, _ := h.userByID(e.ctx, viewer)
	h2.hasPermHook = func(r *http.Request, p string) bool { return p == permMCPUse }
	req = httptest.NewRequest("POST", "/mcp-zugang/"+id+"/revoke", nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", vu))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", id)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rec = httptest.NewRecorder()
	h2.MCPTokenRevokeWeb(rec, req)
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "msg=unknown") {
		t.Errorf("fremder Schlüssel zurückgezogen: %q", loc)
	}
	req = httptest.NewRequest("POST", "/mcp-zugang/"+id+"/revoke", nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", u))
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rec = httptest.NewRecorder()
	h.MCPTokenRevokeWeb(rec, req)
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "msg=revoked") {
		t.Errorf("eigener Schlüssel: %q", loc)
	}
	if rec = mcpCall(h, key, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("zurückgezogen: %d", rec.Code)
	}
}
