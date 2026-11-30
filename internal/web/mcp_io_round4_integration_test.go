//go:build integration

// KI-Zugang (MCP, 0.82.94), Codex Runde 4 Teil b (B2): io_mappings_create (Export)
// prüft import.read je Zeile unmittelbar vor dem Schreiben – mit der Anlage, die der
// Importwert dann hat, nicht einmal vorab für den ganzen Stapel.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MCPIORound4 ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestMCPIORound4ExportReadPerRow(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	uid := e.user("mcp-io-r4", "viewer", false)
	dA, dB := e.dept("IOR4-A"), e.dept("IOR4-B")
	iA, iB := e.infra("IOR4-Anlage-A", dA, ""), e.infra("IOR4-Anlage-B", dB, "")
	for _, p := range []string{permMCPUse, permMCPWrite, "export.read", "export.write"} {
		e.grant(uid, p, "", true)
	}
	e.grant(uid, "import.read", dA, true)
	imp := e.id(`INSERT INTO import_export_connections (direction, kind, name, config, enabled)
		VALUES ('import', 'excel', $1, '{}'::jsonb, false) RETURNING id::text`, "IOR4 Excel "+e.sfx)
	exp := e.id(`INSERT INTO import_export_connections (direction, kind, name, config, enabled)
		VALUES ('export', 'csv', $1, '{}'::jsonb, false) RETURNING id::text`, "IOR4 Csv "+e.sfx)
	e.exec(`INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name, last_value, last_received_at)
		VALUES ($1::uuid, 'R4a', $2::uuid, $3, '1', now()), ($1::uuid, 'R4b', $2::uuid, $4, '2', now())`,
		imp, iA, "IOR4 Wert 1 "+e.sfx, "IOR4 Wert 2 "+e.sfx)
	t.Cleanup(func() {
		mcpIOBeforeRowHook = nil
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM export_mappings WHERE connection_id = $1::uuid`, exp)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_mappings WHERE connection_id = $1::uuid`, imp)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_export_connections WHERE id = ANY($1::uuid[])`, []string{imp, exp})
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_calls WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_tokens WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM user_permissions WHERE user_id = $1::uuid`, uid)
	})
	e.warm()
	wkey, _ := mcpNewSecret()
	e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, scope, expires_at) VALUES ($1::uuid, 'w', $2, 'pdhmcp_r4w', 'write', now() + interval '1 day')`, uid, mcpHash(wkey))
	var id1, id2 string
	if err := e.pool.QueryRow(context.Background(), `SELECT
		(SELECT id::text FROM import_mappings WHERE connection_id = $1::uuid AND source_ref = 'R4a'),
		(SELECT id::text FROM import_mappings WHERE connection_id = $1::uuid AND source_ref = 'R4b')`, imp).Scan(&id1, &id2); err != nil {
		t.Fatal(err)
	}
	// Nach der ersten Zeile hängt jemand den zweiten Importwert an eine Anlage, die die
	// Person nicht sehen darf (nach einer Prüfung vorab wäre er schon durch).
	mcpIOBeforeRowHook = func(row int) {
		if row == 1 {
			e.exec(`UPDATE import_mappings SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id2, iB)
		}
	}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "io_mappings_create",
		"arguments": map[string]any{"connection_id": exp, "rows": []map[string]any{
			{"import_mapping_id": id1, "field_name": "R4_1_" + e.sfx},
			{"import_mapping_id": id2, "field_name": "R4_2_" + e.sfx},
		}}}})
	rec := mcpCall(h, wkey, string(b))
	var resp struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
			IsError bool                    `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || len(resp.Result.Content) == 0 || resp.Result.IsError {
		t.Fatalf("io_mappings_create: %s", rec.Body.String())
	}
	out := resp.Result.Content[0].Text
	var r struct {
		Angelegt  int   `json:"angelegt"`
		Zeilen    []int `json:"angelegte_zeilen"`
		Abgelehnt []struct {
			Zeile int    `json:"zeile"`
			Grund string `json:"grund"`
		} `json:"abgelehnt"`
	}
	if json.Unmarshal([]byte(out), &r) != nil {
		t.Fatalf("Antwort: %s", out)
	}
	if r.Angelegt != 1 || len(r.Zeilen) != 1 || r.Zeilen[0] != 0 || len(r.Abgelehnt) != 1 ||
		r.Abgelehnt[0].Zeile != 1 || !strings.Contains(r.Abgelehnt[0].Grund, "nicht sehen") {
		t.Errorf("Prüfung je Zeile: %s", out)
	}
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM export_mappings WHERE connection_id = $1::uuid AND import_mapping_id = $2::uuid`, exp, id2).Scan(&n); err != nil || n != 0 {
		t.Errorf("umgehängter Importwert exportiert: %d (%v)", n, err)
	}
}
