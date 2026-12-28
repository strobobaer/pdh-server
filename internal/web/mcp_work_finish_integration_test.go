//go:build integration

package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"pdh/internal/modules/faults"
)

// work_finish gibt die wahre Rückmeldung des Assistenten weiter: gespeichert, aber nicht abgeschlossen (kein
// „Abgeschlossen“ in Antwort und Verlauf), und Warnungen eines gelungenen Abschlusses (Stillstandszeit).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MCPWorkFinishTruth ./internal/web/
func TestMCPWorkFinishTruthIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	h.faults = faults.NewService(faults.NewRepository(e.pool), nil)
	admin := e.user("mcp-fin", "admin", false)
	e.warm()
	infra := e.infra("Presse ", "", "")
	dropTrigger := func() {
		_, _ = e.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS zz_mcp_finish ON faults; DROP FUNCTION IF EXISTS zz_mcp_finish()`)
	}
	t.Cleanup(func() {
		bg := context.Background()
		dropTrigger()
		_, _ = e.pool.Exec(bg, `DELETE FROM downtimes WHERE infrastructure_id = $1::uuid`, infra)
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, admin)
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE created_by = $1::uuid`, admin)
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_calls WHERE user_id = $1::uuid`, admin)
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_proposals WHERE user_id = $1::uuid`, admin)
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_tokens WHERE user_id = $1::uuid`, admin)
	})
	t.Chdir("../..")
	key, _ := mcpNewSecret()
	e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, scope, expires_at)
		VALUES ($1::uuid, 'Testschlüssel', $2, 'pdhmcp_f', 'write', now() + interval '1 day')`, admin, mcpHash(key))
	type res struct {
		OK       bool
		Closed   *bool
		ID       string
		Stand    string
		Text     string
		Warning  string
		Proposal string `json:"time_proposal"`
	}
	call := func(tool string, args map[string]any) res {
		t.Helper()
		mcpResetRate()
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		rec := mcpCall(h, key, string(b))
		var resp struct {
			Result struct {
				Content []struct{ Text string } `json:"content"`
				IsError bool                    `json:"isError"`
			} `json:"result"`
		}
		var r res
		if json.Unmarshal(rec.Body.Bytes(), &resp) != nil || resp.Result.IsError || len(resp.Result.Content) == 0 ||
			json.Unmarshal([]byte(resp.Result.Content[0].Text), &r) != nil {
			t.Fatalf("%s: %s", tool, rec.Body.String())
		}
		return r
	}
	history := func(id string) (n int) {
		t.Helper()
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND message LIKE 'Abgeschlossen über den KI-Zugang%'`, id).Scan(&n))
		return n
	}
	status := func(id string) string { return e.id(`SELECT status::text FROM faults WHERE id = $1::uuid`, id) }

	// 1. Der Abschluss selbst scheitert, der Kommentar ist schon gespeichert; Zeit wird nicht vorgeschlagen
	f := call("work_create", map[string]any{"type": "fault", "title": "KI Abschluss", "description": "Test", "asset_id": infra, "priority": "high"})
	e.exec(`CREATE FUNCTION zz_mcp_finish() RETURNS trigger LANGUAGE plpgsql AS $f$ BEGIN RAISE EXCEPTION 'Gerade gesperrt' USING ERRCODE = 'P0001'; END $f$`)
	e.exec(`CREATE TRIGGER zz_mcp_finish BEFORE UPDATE OF status ON faults FOR EACH ROW WHEN (NEW.id = '` + f.ID + `' AND NEW.status::text = 'resolved') EXECUTE FUNCTION zz_mcp_finish()`)
	args := map[string]any{"type": "fault", "id": f.ID, "stand": f.Stand, "comment": "Sensor getauscht", "root_cause": "Verschleiß", "no_parts": true, "minutes": 15}
	r := call("work_finish", args)
	if r.OK || r.Closed == nil || *r.Closed || strings.Contains(r.Text, "Abgeschlossen") || !strings.Contains(r.Text, "Gerade gesperrt") || !strings.Contains(r.Text, "weder gebucht noch vorgeschlagen") || r.Proposal != "" {
		t.Errorf("gescheitert: %+v", r)
	}
	if closedStatus[status(f.ID)] || history(f.ID) != 0 {
		t.Errorf("gescheitert: Status %s, %d Einträge „Abgeschlossen“ im Verlauf", status(f.ID), history(f.ID))
	}
	// Mit dem neuen Stand gelingt der zweite Versuch; die Zeit wartet als Vorschlag, gebucht ist nichts
	dropTrigger()
	args["stand"] = r.Stand
	if r = call("work_finish", args); !r.OK || r.Closed == nil || !*r.Closed || r.Warning != "" || r.Proposal == "" || !strings.Contains(r.Text, "NICHT gebucht") {
		t.Errorf("wiederholt: %+v", r)
	}
	var minutes int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(sum(duration_min), 0)::int FROM time_entries WHERE ref_id = $1::uuid`, f.ID).Scan(&minutes))
	if !closedStatus[status(f.ID)] || history(f.ID) != 1 || minutes != 0 {
		t.Errorf("wiederholt: Status %s, Verlauf %d, %d min", status(f.ID), history(f.ID), minutes)
	}

	// 2. Abgeschlossen, aber die Stillstandszeit ging nicht (an der Anlage läuft schon eine): Warnung kommt an
	g := call("work_create", map[string]any{"type": "fault", "title": "KI Stillstand", "description": "Test", "asset_id": infra, "priority": "high"})
	e.exec(`DELETE FROM mcp_proposals WHERE user_id = $1::uuid`, admin)
	e.exec(`INSERT INTO downtimes (infrastructure_id, reason_name, started_at, origin) VALUES ($1::uuid, 'Läuft', now() - interval '1 hour', 'manual')`, infra)
	r = call("work_finish", map[string]any{"type": "fault", "id": g.ID, "stand": g.Stand, "comment": "Kabel ersetzt", "root_cause": "Bruch",
		"no_parts": true, "minutes": 10, "downtime_minutes": 30})
	if !r.OK || r.Closed == nil || !*r.Closed || r.Warning == "" || !strings.Contains(r.Text, r.Warning) || history(g.ID) != 1 || !closedStatus[status(g.ID)] {
		t.Errorf("Stillstand: %+v, Verlauf %d, Status %s", r, history(g.ID), status(g.ID))
	}
}
