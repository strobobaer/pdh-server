//go:build integration

// KI-Zugang (MCP, 0.82.94) gegen die Labor-Datenbank: Protokoll auf /mcp-zugang nur mit
// mcp.admin überall; Aufräumen der nicht bestätigten Vorschläge.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MCPLog ./internal/web/
package web

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMCPLogPageIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	hu := mcpTestHandler(t, e) // beide vor dem Wechsel des Arbeitsverzeichnisses (Vorlagen)
	wd, err := os.Getwd()
	e.must(err)
	e.must(os.Chdir("../..")) // render liest web/templates/<seite>.gohtml
	t.Cleanup(func() { _ = os.Chdir(wd) })
	admin := e.user("mcp-logadmin", "admin", false)
	e.warm()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM mcp_calls WHERE user_id = $1::uuid`, admin)
	})
	tool := "zz_log_" + e.sfx
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO mcp_calls (user_id, tool, args, ok, result_ref, error, done_at)
		VALUES ($1::uuid, $2, '{"_hash":"GEHEIMERHASH","profile_id":"p1"}'::jsonb, false, 'sync:p1', $3, now())`,
		admin, tool, strings.Repeat("x", 400)); err != nil {
		t.Fatal(err)
	}
	u, err := h.userByID(e.ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	page := func(h *Handler, query string) string {
		req := httptest.NewRequest("GET", "/mcp-zugang"+query, nil)
		req = req.WithContext(context.WithValue(req.Context(), "user", u)) //nolint:staticcheck // Schlüssel wie getUser
		rec := httptest.NewRecorder()
		h.MCPAccessPage(rec, req)
		if rec.Code != 200 {
			t.Fatalf("GET /mcp-zugang%s: %d %s", query, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	out := page(h, "")
	if !strings.Contains(out, `id="mcp-log"`) || !strings.Contains(out, tool) || !strings.Contains(out, "sync:p1") {
		t.Fatal("Protokoll-Eintrag fehlt")
	}
	if strings.Contains(out, "GEHEIMERHASH") || strings.Contains(out, strings.Repeat("x", 200)) {
		t.Error("Argumente oder ungekürzter Fehlertext auf der Seite")
	}
	if out = page(h, "?werkzeug=gibt_es_nicht"); strings.Contains(out, tool) || !strings.Contains(out, "Filter aufheben") {
		t.Error("Filter nach Werkzeug")
	}
	if out = page(h, "?person="+admin+"&werkzeug="+tool); !strings.Contains(out, tool) {
		t.Error("Filter nach Person und Werkzeug")
	}
	// mcp.use ohne mcp.admin: Seite ja, Protokoll nein.
	hu.hasPermHook = mcpPermHook(permMCPUse)
	if out = page(hu, ""); strings.Contains(out, `id="mcp-log"`) || strings.Contains(out, tool) {
		t.Error("Protokoll ohne mcp.admin sichtbar")
	}
}

func TestMCPLogCleanupProposalsIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	owner := e.user("mcp-propclean", "admin", false)
	e.warm()
	ins := func(expiredDays int, applied bool) string {
		return e.id(`INSERT INTO mcp_proposals (kind, user_id, payload, created_at, expires_at, applied_at)
			VALUES ('fieldset', $1::uuid, '{}'::jsonb, now() - make_interval(days => $2 + 7), now() - make_interval(days => $2),
			        CASE WHEN $3 THEN now() - make_interval(days => $2) END) RETURNING id::text`, owner, expiredDays, applied)
	}
	old, oldApplied, recent := ins(31, false), ins(31, true), ins(5, false)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM mcp_proposals WHERE user_id = $1::uuid`, owner)
	})
	mcpCleanup.mu.Lock()
	mcpCleanup.last = time.Time{}
	mcpCleanup.mu.Unlock()
	h.mcpAuditCleanup(e.ctx)
	left := map[string]bool{}
	rows, err := e.pool.Query(e.ctx, `SELECT id::text FROM mcp_proposals WHERE user_id = $1::uuid`, owner)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		left[id] = true
	}
	rows.Close()
	if left[old] || !left[oldApplied] || !left[recent] {
		t.Errorf("aufgeräumt: alt=%v alt-angewendet=%v frisch=%v (erwartet false/true/true)", left[old], left[oldApplied], left[recent])
	}
}
