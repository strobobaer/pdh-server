//go:build integration

// KI-Zugang (MCP, 0.82.94): Lesewerkzeuge mit Werten (io_mappings, io_export_sources,
// calc_inputs, calc_values, import_values) liefern nur Anlagen der Abteilungen, in
// denen die Person das Fachrecht hat – nicht alles, sobald sie es irgendwo hat.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MCPIODept ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestMCPIODeptFilterIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	uid := e.user("mcp-io-dept", "viewer", false)
	dA, dB := e.dept("IOD-A"), e.dept("IOD-B")
	iA, iB := e.infra("IOD-Anlage-A", dA, ""), e.infra("IOD-Anlage-B", dB, "")
	// Rolle „viewer“ hat import.read/export.read nicht – nur die Einzelrechte in A.
	e.grant(uid, permMCPUse, "", true)
	e.grant(uid, "import.read", dA, true)
	e.grant(uid, "export.read", dA, true)
	imp := e.id(`INSERT INTO import_export_connections (direction, kind, name, config, enabled)
		VALUES ('import', 'excel', $1, '{}'::jsonb, false) RETURNING id::text`, "IOD Excel "+e.sfx)
	exp := e.id(`INSERT INTO import_export_connections (direction, kind, name, config, enabled)
		VALUES ('export', 'csv', $1, '{}'::jsonb, false) RETURNING id::text`, "IOD Csv "+e.sfx)
	valA := "WertA-" + e.sfx
	valB := "WertB-" + e.sfx
	e.exec(`INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name, last_value, last_received_at)
		VALUES ($1::uuid, 'SpA', $2::uuid, $3, $4, now()), ($1::uuid, 'SpB', $5::uuid, $6, $7, now())`,
		imp, iA, "IOD Temperatur A "+e.sfx, valA, iB, "IOD Temperatur B "+e.sfx, valB)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM import_mappings WHERE connection_id = $1::uuid`, imp)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_export_connections WHERE id = ANY($1::uuid[])`, []string{imp, exp})
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_calls WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_tokens WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM user_permissions WHERE user_id = $1::uuid`, uid)
	})
	e.warm()
	key, _ := mcpNewSecret()
	e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, expires_at) VALUES ($1::uuid, 'r', $2, 'pdhmcp_iod', now() + interval '1 day')`, uid, mcpHash(key))

	call := func(tool string, args any) (string, bool) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		rec := mcpCall(h, key, string(b))
		var resp struct {
			Result struct {
				Content []struct{ Text string } `json:"content"`
				IsError bool                    `json:"isError"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || len(resp.Result.Content) == 0 {
			t.Fatalf("%s: %s", tool, rec.Body.String())
		}
		return resp.Result.Content[0].Text, resp.Result.IsError
	}
	check := func(tool string, args any) {
		t.Helper()
		out, isErr := call(tool, args)
		if isErr || !strings.Contains(out, valA) && !strings.Contains(out, "Temperatur A") {
			t.Errorf("%s ohne Wert der eigenen Abteilung: %s", tool, out)
		}
		if strings.Contains(out, valB) || strings.Contains(out, "Temperatur B") {
			t.Errorf("%s gibt Werte der fremden Abteilung aus: %s", tool, out)
		}
	}
	check("io_mappings", map[string]any{"connection_id": imp})
	check("io_export_sources", map[string]any{"connection_id": exp, "query": e.sfx})
	check("calc_inputs", map[string]any{"query": e.sfx})
	check("import_values", map[string]any{"query": e.sfx})
}
