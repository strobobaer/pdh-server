//go:build integration

// KI-Zugang (MCP, 0.82.94): Fremddatenbank über den Endpunkt – Verbindung aus der
// PDH-Datenbank, Labor-SQL-Server (PDH_TEST_MSSQL_DSN), Protokoll ohne SQL-Text.
// Aufruf: PDH_TEST_DSN=… PDH_TEST_MSSQL_DSN=… go test -tags integration -run MCPDBEndpoint ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMCPDBEndpointIntegration(t *testing.T) {
	cfg := labMssqlConfig(t)
	cfg["use_tls"] = "false"
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	admin := e.user("mcp-dbadmin", "admin", false)
	e.warm()
	raw, _ := json.Marshal(cfg)
	connID := e.id(`INSERT INTO import_export_connections (direction, kind, name, config) VALUES ('import', 'mssql', $1, $2::jsonb) RETURNING id::text`,
		"MCP Labor "+e.sfx, string(raw))
	off := e.id(`INSERT INTO import_export_connections (direction, kind, name, config, enabled) VALUES ('import', 'mssql', $1, $2::jsonb, false) RETURNING id::text`,
		"MCP Labor aus "+e.sfx, string(raw))
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_calls WHERE user_id = $1::uuid`, admin)
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_tokens WHERE user_id = $1::uuid`, admin)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_export_connections WHERE id IN ($1::uuid, $2::uuid)`, connID, off)
	})
	u, err := h.userByID(e.ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	ru := httptest.NewRequest("POST", "/mcp", nil)
	ru = ru.WithContext(context.WithValue(ru.Context(), "user", u))
	if !h.hasPerm(ru, permMCPReadExternal) || !h.hasPerm(ru, "import.read") {
		t.Fatal("admin ohne mcp.read_external/import.read")
	}
	key, _ := mcpNewSecret()
	e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, expires_at) VALUES ($1::uuid, 'db', $2, 'pdhmcp_d', now() + interval '1 day')`, admin, mcpHash(key))

	list := mcpCall(h, key, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`).Body.String()
	for _, n := range []string{"db_tables", "db_describe", "db_preview", "db_distinct", "db_query"} {
		if !strings.Contains(list, `"name":"`+n+`"`) {
			t.Errorf("%s fehlt in tools/list", n)
		}
	}
	call := func(tool string, args any) (string, bool) {
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		rec := mcpCall(h, key, string(b))
		var resp struct {
			Result struct {
				Content []struct{ Text string } `json:"content"`
				IsError bool                    `json:"isError"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || len(resp.Result.Content) == 0 {
			t.Fatalf("Antwort: %s", rec.Body.String())
		}
		return resp.Result.Content[0].Text, resp.Result.IsError
	}

	if out, isErr := call("db_tables", map[string]any{"connection_id": connID}); isErr || !strings.Contains(out, "erp.Artikel") || strings.Contains(out, cfg["password"]) {
		t.Errorf("db_tables: %s", out)
	}
	if out, isErr := call("db_preview", map[string]any{"connection_id": connID, "table": "erp.Artikel", "limit": 2}); isErr || !strings.Contains(out, "Lager 6204") {
		t.Errorf("db_preview: %s", out)
	}
	if out, isErr := call("db_tables", map[string]any{"connection_id": off}); !isErr || !strings.Contains(out, "deaktiviert") {
		t.Errorf("deaktivierte Verbindung: %s", out)
	}
	if out, isErr := call("db_tables", map[string]any{"connection_id": "00000000-0000-4000-8000-000000000000"}); !isErr || !strings.Contains(out, "nicht gefunden") {
		t.Errorf("unbekannte Verbindung: %s", out)
	}
	const secretSQL = "SELECT TOP 1 Bezeichnung AS kontroll_text FROM erp.Artikel"
	if out, isErr := call("db_query", map[string]any{"connection_id": connID, "sql": secretSQL}); !isErr || !strings.Contains(out, "gesperrt") {
		t.Errorf("db_query mit Schreib-Anmeldung: %s", out)
	}

	// Protokoll: jeder Aufruf an die Fremddatenbank, ohne SQL-Text, mit Verbindung als Bezug.
	var n int
	var args, ref string
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*), COALESCE(max(args::text), ''), COALESCE(max(result_ref), '') FROM mcp_calls
		WHERE user_id = $1::uuid AND tool = 'db_query'`, admin).Scan(&n, &args, &ref))
	if n != 1 || strings.Contains(args, "kontroll_text") || !strings.Contains(args, connID) || ref != "connection:"+connID {
		t.Errorf("Protokoll db_query: %d %s %q", n, args, ref)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM mcp_calls WHERE user_id = $1::uuid AND tool LIKE 'db\_%'`, admin).Scan(&n))
	if n != 5 {
		t.Errorf("Protokoll: %d Aufrufe, erwartet 5", n)
	}
	// Ergebnisse (Zeilen aus dem Fremdsystem) bleiben nie im Protokoll.
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM mcp_calls WHERE user_id = $1::uuid AND tool LIKE 'db\_%' AND result <> ''`, admin).Scan(&n))
	if n != 0 {
		t.Errorf("Protokoll enthält %d Ergebnisse von db_*", n)
	}
}
