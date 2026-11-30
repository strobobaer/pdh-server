//go:build integration

// KI-Zugang (MCP, 0.82.94), Codex Runde 1 Teil b: io_connections zählt nur Zuordnungen
// sichtbarer Anlagen; io_suggest_mappings (Export) zeigt nur Importwerte, die die Person
// mit import.read sehen darf; io_mappings_create hört auf, sobald die Wartung beginnt.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MCPIOCodex ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestMCPIOCodexIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	uid := e.user("mcp-io-cx", "viewer", false)
	dA, dB := e.dept("IOC-A"), e.dept("IOC-B")
	iA, iB := e.infra("IOC-Anlage-A", dA, ""), e.infra("IOC-Anlage-B", dB, "")
	// Rolle „viewer“ ohne Import/Export-Rechte: import.read und import.write nur in A,
	// Export überall.
	for _, p := range []string{permMCPUse, permMCPWrite, "export.read", "export.write"} {
		e.grant(uid, p, "", true)
	}
	e.grant(uid, "import.read", dA, true)
	e.grant(uid, "import.write", dA, true)
	imp := e.id(`INSERT INTO import_export_connections (direction, kind, name, config, enabled)
		VALUES ('import', 'excel', $1, '{}'::jsonb, false) RETURNING id::text`, "IOC Excel "+e.sfx)
	exp := e.id(`INSERT INTO import_export_connections (direction, kind, name, config, enabled)
		VALUES ('export', 'csv', $1, '{}'::jsonb, false) RETURNING id::text`, "IOC Csv "+e.sfx)
	valA, valB := "WertA-"+e.sfx, "WertB-"+e.sfx
	e.exec(`INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name, last_value, last_received_at)
		VALUES ($1::uuid, 'SpA', $2::uuid, $3, $4, now()), ($1::uuid, 'SpB', $5::uuid, $6, $7, now())`,
		imp, iA, "IOC Temperatur A "+e.sfx, valA, iB, "IOC Temperatur B "+e.sfx, valB)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM export_mappings WHERE connection_id = $1::uuid`, exp)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_mappings WHERE connection_id = $1::uuid`, imp)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_export_connections WHERE id = ANY($1::uuid[])`, []string{imp, exp})
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_calls WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_tokens WHERE user_id = $1::uuid`, uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM user_permissions WHERE user_id = $1::uuid`, uid)
	})
	e.warm()
	rkey, _ := mcpNewSecret()
	wkey, _ := mcpNewSecret()
	e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, expires_at) VALUES ($1::uuid, 'r', $2, 'pdhmcp_icr', now() + interval '1 day')`, uid, mcpHash(rkey))
	e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, scope, expires_at) VALUES ($1::uuid, 'w', $2, 'pdhmcp_icw', 'write', now() + interval '1 day')`, uid, mcpHash(wkey))

	call := func(hh *Handler, key, tool string, args any) (string, bool) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		rec := mcpCall(hh, key, string(b))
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

	// 2: Zahl der Zuordnungen nur über Anlagen der Abteilung A.
	out, isErr := call(h, rkey, "io_connections", map[string]any{"direction": "import"})
	var conns struct {
		Verbindungen []struct {
			ID          string `json:"connection_id"`
			Zuordnungen int    `json:"zuordnungen"`
		} `json:"verbindungen"`
	}
	if isErr || json.Unmarshal([]byte(out), &conns) != nil {
		t.Fatalf("io_connections: %s", out)
	}
	found := false
	for _, c := range conns.Verbindungen {
		if c.ID == imp {
			found = true
			if c.Zuordnungen != 1 {
				t.Errorf("io_connections zählt fremde Zuordnungen mit: %d statt 1", c.Zuordnungen)
			}
		}
	}
	if !found {
		t.Errorf("io_connections ohne die Verbindung: %s", out)
	}

	// 1: Export-Vorschläge nur mit Importwerten, die die Person sehen darf.
	out, isErr = call(h, rkey, "io_suggest_mappings", map[string]any{"connection_id": exp})
	if isErr || !strings.Contains(out, "Temperatur A") {
		t.Errorf("io_suggest_mappings ohne eigenen Wert: %s", out)
	}
	if strings.Contains(out, valB) || strings.Contains(out, "Temperatur B") {
		t.Errorf("io_suggest_mappings zeigt Importwerte ohne import.read: %s", out)
	}

	// 3: Wartung beginnt nach der ersten Zeile – keine weitere Zeile, Ergebnis nennt beide Teile.
	hm := mcpTestHandler(t, e)
	first := true
	hm.assetGuardHook = func(r *http.Request, perm, infraID string) bool {
		ok := hm.hasPermRec(r, perm, "infrastructure", infraID)
		if perm == "import.write" && first {
			first = false
			hm.mlock.mu.Lock()
			hm.mlock.locked = true
			hm.mlock.mu.Unlock()
		}
		return ok
	}
	rows := []map[string]any{
		{"source_ref": "Cx1-" + e.sfx, "infrastructure_id": iA, "name": "IOC Neu 1"},
		{"source_ref": "Cx2-" + e.sfx, "infrastructure_id": iA, "name": "IOC Neu 2"},
		{"source_ref": "Cx3-" + e.sfx, "infrastructure_id": iA, "name": "IOC Neu 3"},
	}
	out, isErr = call(hm, wkey, "io_mappings_create", map[string]any{"connection_id": imp, "rows": rows})
	var res struct {
		Angelegt int    `json:"angelegt"`
		Zeilen   []int  `json:"angelegte_zeilen"`
		Offen    []int  `json:"nicht_bearbeitet"`
		Abbruch  string `json:"abgebrochen"`
	}
	if isErr || json.Unmarshal([]byte(out), &res) != nil {
		t.Fatalf("io_mappings_create: %s", out)
	}
	if res.Angelegt != 1 || len(res.Zeilen) != 1 || res.Zeilen[0] != 0 || len(res.Offen) != 2 || res.Offen[0] != 1 || res.Abbruch == "" {
		t.Errorf("Abbruch bei Wartung: %s", out)
	}
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM import_mappings WHERE connection_id = $1::uuid AND source_ref LIKE 'Cx%'`, imp).Scan(&n); err != nil || n != 1 {
		t.Errorf("nach Beginn der Wartung angelegt: %d Zeilen (%v)", n, err)
	}
	// Wartung läuft schon: nichts angelegt, Fehler.
	if out, isErr := call(hm, wkey, "io_mappings_create", map[string]any{"connection_id": imp, "rows": rows[1:]}); !isErr || !strings.Contains(out, "Wartung") {
		t.Errorf("bei laufender Wartung: %s", out)
	}

	// Runde 2 (B2): Export mit direkt angegebener import_mapping_id – nur Importwerte,
	// die die Person mit import.read sehen darf (B liegt außerhalb ihrer Abteilung).
	var idA, idB string
	if err := e.pool.QueryRow(context.Background(), `SELECT
		(SELECT id::text FROM import_mappings WHERE connection_id = $1::uuid AND source_ref = 'SpA'),
		(SELECT id::text FROM import_mappings WHERE connection_id = $1::uuid AND source_ref = 'SpB')`, imp).Scan(&idA, &idB); err != nil {
		t.Fatal(err)
	}
	out, isErr = call(h, wkey, "io_mappings_create", map[string]any{"connection_id": exp, "rows": []map[string]any{
		{"import_mapping_id": idB, "field_name": "IOC_B_" + e.sfx},
		{"import_mapping_id": idA, "field_name": "IOC_A_" + e.sfx},
	}})
	var exr struct {
		Angelegt  int   `json:"angelegt"`
		Zeilen    []int `json:"angelegte_zeilen"`
		Abgelehnt []struct {
			Zeile int    `json:"zeile"`
			Grund string `json:"grund"`
		} `json:"abgelehnt"`
	}
	if isErr || json.Unmarshal([]byte(out), &exr) != nil {
		t.Fatalf("io_mappings_create Export: %s", out)
	}
	if exr.Angelegt != 1 || len(exr.Zeilen) != 1 || exr.Zeilen[0] != 1 || len(exr.Abgelehnt) != 1 ||
		exr.Abgelehnt[0].Zeile != 0 || !strings.Contains(exr.Abgelehnt[0].Grund, "nicht sehen") {
		t.Errorf("Export mit fremdem Importwert: %s", out)
	}
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM export_mappings WHERE connection_id = $1::uuid AND import_mapping_id = $2::uuid`, exp, idB).Scan(&n); err != nil || n != 0 {
		t.Errorf("fremder Importwert exportiert: %d (%v)", n, err)
	}

	// Runde 3 (B1): dieselbe ID in Großbuchstaben – wird genauso abgelehnt, nicht als
	// „unbekannt“ an den Schreibhelfer durchgereicht.
	out, isErr = call(h, wkey, "io_mappings_create", map[string]any{"connection_id": strings.ToUpper(exp), "rows": []map[string]any{
		{"import_mapping_id": strings.ToUpper(idB), "field_name": "IOC_BU_" + e.sfx},
	}})
	exr.Angelegt, exr.Zeilen, exr.Abgelehnt = 0, nil, nil
	if isErr || json.Unmarshal([]byte(out), &exr) != nil {
		t.Fatalf("io_mappings_create Export (Großbuchstaben): %s", out)
	}
	if exr.Angelegt != 0 || len(exr.Abgelehnt) != 1 || !strings.Contains(exr.Abgelehnt[0].Grund, "nicht sehen") {
		t.Errorf("Export mit fremdem Importwert in Großbuchstaben: %s", out)
	}
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM export_mappings WHERE connection_id = $1::uuid AND import_mapping_id = $2::uuid`, exp, idB).Scan(&n); err != nil || n != 0 {
		t.Errorf("fremder Importwert (Großbuchstaben) exportiert: %d (%v)", n, err)
	}
	// Eine Anlage in Großbuchstaben gilt als dieselbe Anlage (A darf, B nicht).
	out, isErr = call(h, wkey, "io_mappings_create", map[string]any{"connection_id": imp, "rows": []map[string]any{
		{"source_ref": "CxU-A-" + e.sfx, "infrastructure_id": strings.ToUpper(iA), "name": "IOC Groß A"},
		{"source_ref": "CxU-B-" + e.sfx, "infrastructure_id": strings.ToUpper(iB), "name": "IOC Groß B"},
	}})
	exr.Angelegt, exr.Zeilen, exr.Abgelehnt = 0, nil, nil
	if isErr || json.Unmarshal([]byte(out), &exr) != nil {
		t.Fatalf("io_mappings_create Import (Großbuchstaben): %s", out)
	}
	if exr.Angelegt != 1 || len(exr.Zeilen) != 1 || exr.Zeilen[0] != 0 || len(exr.Abgelehnt) != 1 || exr.Abgelehnt[0].Zeile != 1 {
		t.Errorf("Import mit Anlagen in Großbuchstaben: %s", out)
	}
}
