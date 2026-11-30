//go:build integration

// KI-Zugang (MCP, 0.82.94): Import/Export-Werkzeuge gegen die Labor-Datenbank –
// Kennwörter geschwärzt, Anlagenbaum nach Abteilung, Zuordnungen anlegen mit
// Abteilungsprüfung, Dubletten, Herkunft in der Notiz, Protokoll, keine Efficio-Felder
// und keine berechneten Werte.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MCPIO ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestMCPIOIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	uid := e.user("mcp-io", "viewer", false)
	dA, dB := e.dept("IO-A"), e.dept("IO-B")
	iA, iB := e.infra("IO-Anlage-A", dA, ""), e.infra("IO-Anlage-B", dB, "")
	for _, p := range []string{permMCPUse, permMCPWrite, "import.read", "export.read", "export.write"} {
		e.grant(uid, p, "", true)
	}
	e.grant(uid, "import.write", dA, true) // nur Abteilung A
	secret := "Io-Geheim-" + e.sfx
	conn := e.id(`INSERT INTO import_export_connections (direction, kind, name, config, enabled)
		VALUES ('import', 'excel', $1, jsonb_build_object('password', $2::text, 'source_path', 'C:/fehlt.xlsx'), false) RETURNING id::text`, "IO Excel "+e.sfx, secret)
	eff := e.id(`INSERT INTO import_export_connections (direction, kind, name, config, enabled)
		VALUES ('export', 'efficio', $1, '{}'::jsonb, false) RETURNING id::text`, "IO Efficio "+e.sfx)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM import_mappings WHERE connection_id = $1::uuid`, conn)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_export_connections WHERE id = ANY($1::uuid[])`, []string{conn, eff})
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_calls WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_tokens WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM user_permissions WHERE user_id = $1::uuid`, uid)
	})
	e.warm()

	rkey, _ := mcpNewSecret()
	wkey, _ := mcpNewSecret()
	e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, expires_at) VALUES ($1::uuid, 'r', $2, 'pdhmcp_ior', now() + interval '1 day')`, uid, mcpHash(rkey))
	e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, scope, expires_at) VALUES ($1::uuid, 'w', $2, 'pdhmcp_iow', 'write', now() + interval '1 day')`, uid, mcpHash(wkey))

	call := func(key, tool string, args any) (string, bool) {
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
		out := resp.Result.Content[0].Text
		if strings.Contains(out, secret) {
			t.Errorf("%s gibt das Kennwort aus: %s", tool, out)
		}
		return out, resp.Result.IsError
	}

	if out, isErr := call(rkey, "io_connections", map[string]any{"direction": "import"}); isErr || !strings.Contains(out, conn) || strings.Contains(out, eff) {
		t.Errorf("io_connections: %s", out)
	}
	if out, isErr := call(rkey, "io_connection_info", map[string]any{"connection_id": conn}); isErr || !strings.Contains(out, "gesetzt") {
		t.Errorf("io_connection_info: %s", out)
	}
	if out, isErr := call(rkey, "io_connection_info", map[string]any{"connection_id": "00000000-0000-0000-0000-000000000000"}); !isErr || !strings.Contains(out, "gibt es nicht") {
		t.Errorf("unbekannte Verbindung: %s", out)
	}

	// Anlagenbaum: beide sichtbar (import.read überall), zuordnen nur in Abteilung A.
	out, _ := call(rkey, "io_asset_tree", map[string]any{"query": e.sfx})
	var tree struct {
		Anlagen []struct {
			ID       string `json:"infrastructure_id"`
			Zuordnen bool   `json:"zuordnen"`
		} `json:"anlagen"`
	}
	if err := json.Unmarshal([]byte(out), &tree); err != nil {
		t.Fatalf("io_asset_tree: %s", out)
	}
	got := map[string]bool{}
	for _, a := range tree.Anlagen {
		got[a.ID] = a.Zuordnen
	}
	if z, ok := got[iA]; !ok || !z {
		t.Errorf("Anlage A: %s", out)
	}
	if z, ok := got[iB]; !ok || z {
		t.Errorf("Anlage B: %s", out)
	}

	rows := []map[string]any{
		{"source_ref": "Spalte1", "infrastructure_id": iA, "name": "Temperatur A", "unit": "°C", "note": "Vorlauf"},
		{"source_ref": "Spalte2", "infrastructure_id": iB, "name": "Temperatur B"},
		{"source_ref": "Spalte1", "infrastructure_id": iA, "name": "Temperatur A"},
		{"source_ref": "Spalte3", "infrastructure_id": "keine-id", "name": "Kaputt"},
	}
	// Nur-lesen-Schlüssel: das Werkzeug gibt es nicht.
	if _, isErr := call(rkey, "io_mappings_create", map[string]any{"connection_id": conn, "rows": rows}); !isErr {
		t.Error("Nur-lesen-Schlüssel legt an")
	}
	rid := "io-" + e.sfx
	out, isErr := call(wkey, "io_mappings_create", map[string]any{"connection_id": conn, "rows": rows, "request_id": rid})
	var res struct {
		Angelegt  int `json:"angelegt"`
		Vorhanden int `json:"schon_vorhanden"`
		Abgelehnt []struct {
			Zeile int    `json:"zeile"`
			Grund string `json:"grund"`
		} `json:"abgelehnt"`
	}
	if isErr || json.Unmarshal([]byte(out), &res) != nil || res.Angelegt != 1 || res.Vorhanden != 1 || len(res.Abgelehnt) != 2 {
		t.Fatalf("io_mappings_create: %s", out)
	}
	reasons := map[int]string{}
	for _, p := range res.Abgelehnt {
		reasons[p.Zeile] = p.Grund
	}
	if reasons[1] != errAssetDenied || !strings.Contains(reasons[3], "keine ID") {
		t.Errorf("Gründe: %v", reasons)
	}
	var n int
	var note string
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*), COALESCE(max(note), '') FROM import_mappings WHERE connection_id = $1::uuid`, conn).Scan(&n, &note))
	if n != 1 || note != "Vorlauf · Einheit °C · über KI-Zugang (Schlüssel pdhmcp_iow)" {
		t.Errorf("angelegt: %d %q", n, note)
	}
	// Gleiche request_id: nichts doppelt, gleiches Ergebnis.
	if again, _ := call(wkey, "io_mappings_create", map[string]any{"connection_id": conn, "rows": rows, "request_id": rid}); again != out {
		t.Errorf("Wiederholung: %s", again)
	}
	var ref, args string
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*), COALESCE(max(result_ref), ''), COALESCE(max(args::text), '') FROM mcp_calls
		WHERE user_id = $1::uuid AND tool = 'io_mappings_create' AND ok`, uid).Scan(&n, &ref, &args))
	if n != 1 || ref != "import_connection:"+conn || strings.Contains(args, "Temperatur") {
		t.Errorf("Protokoll: %d %q %s", n, ref, args)
	}

	// Vorhandene Zuordnung erscheint in io_mappings, nicht mehr als offener Quellwert.
	if out, _ := call(rkey, "io_mappings", map[string]any{"connection_id": conn}); !strings.Contains(out, "Temperatur A") {
		t.Errorf("io_mappings: %s", out)
	}

	// Efficio und berechnete Werte: nie.
	if out, isErr := call(wkey, "io_mappings_create", map[string]any{"connection_id": eff, "rows": []map[string]any{{"import_mapping_id": iA, "field_name": "Feld"}}}); !isErr || !strings.Contains(out, "Efficio") {
		t.Errorf("Efficio: %s", out)
	}
	calcID := e.id(`SELECT id::text FROM import_export_connections WHERE kind = 'calc' LIMIT 1`)
	if out, isErr := call(wkey, "io_mappings_create", map[string]any{"connection_id": calcID, "rows": rows[:1]}); !isErr || !strings.Contains(out, "Berechnete Werte") {
		t.Errorf("Berechnete Werte: %s", out)
	}
	if out, isErr := call(rkey, "calc_values", map[string]any{}); isErr || !strings.Contains(out, "berechnete_werte") {
		t.Errorf("calc_values: %s", out)
	}
	// Gespeicherte Quellwerte (ohne live) – kein Zugriff auf die Datei.
	if out, isErr := call(rkey, "io_source_values", map[string]any{"connection_id": conn}); isErr || !strings.Contains(out, `"quelle":"gespeichert"`) {
		t.Errorf("io_source_values: %s", out)
	}
}
