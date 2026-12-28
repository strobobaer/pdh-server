//go:build integration

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/modules/faults"
	"pdh/internal/modules/inventory"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
	"pdh/internal/modules/timetracking"
	"pdh/pkg/testdb"
)

// kiEnv: Labor für die Bereiche Wartung, Material und Zeiten des KI-Zugangs – Dienste, eine Person mit
// Schreibschlüssel, eine Anlage. Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run KIRest ./internal/web/
type kiEnv struct {
	*atEnv
	h     *Handler
	me    string
	key   string
	infra string
	users []string
	parts []string
}

func newKIEnv(t *testing.T, role string) *kiEnv {
	t.Helper()
	e := newATEnv(t)
	k := &kiEnv{atEnv: e, h: mcpTestHandler(t, e)}
	k.h.faults = faults.NewService(faults.NewRepository(e.pool), nil)
	k.h.tickets = tickets.NewService(tickets.NewRepository(e.pool))
	k.h.tasks = tasks.NewService(tasks.NewRepository(e.pool))
	k.h.maint = maintenance.NewService(maintenance.NewRepository(e.pool))
	k.h.inv = inventory.NewService(inventory.NewRepository(e.pool))
	faults.SetInventoryService(k.h.inv)
	maintenance.SetInventoryService(k.h.inv)
	k.h.time = timetracking.NewService(timetracking.NewRepository(e.pool))
	k.me = k.person("ki-ich", role)
	k.infra = e.infra("KI Presse ", "", "")
	t.Cleanup(k.clean)
	t.Chdir("../..")
	k.key = k.token(k.me)
	e.warm()
	return k
}

func (k *kiEnv) person(name, role string) string {
	id := k.user(name, role, false)
	k.users = append(k.users, id)
	return id
}

func (k *kiEnv) token(uid string) string {
	k.t.Helper()
	key, err := mcpNewSecret()
	k.must(err)
	k.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, scope, expires_at)
		VALUES ($1::uuid, 'Testschlüssel', $2, 'pdhmcp_r', 'write', now() + interval '1 day')`, uid, mcpHash(key))
	return key
}

func (k *kiEnv) clean() {
	bg := context.Background()
	for _, q := range []string{
		`DELETE FROM mcp_proposals WHERE user_id = ANY($1::uuid[])`,
		`DELETE FROM mcp_calls WHERE user_id = ANY($1::uuid[])`,
		`DELETE FROM mcp_tokens WHERE user_id = ANY($1::uuid[])`,
		`DELETE FROM time_entries WHERE user_id = ANY($1::uuid[])`,
	} {
		_, _ = k.pool.Exec(bg, q, k.users)
	}
	if len(k.parts) > 0 {
		_ = testdb.PurgeStock(bg, k.pool, testdb.Scope{Parts: k.parts})
	}
	_, _ = k.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE infrastructure_id = $1::uuid`, k.infra)
	_, _ = k.pool.Exec(bg, `DELETE FROM faults WHERE infrastructure_id = $1::uuid`, k.infra)
	_, _ = k.pool.Exec(bg, `DELETE FROM tasks WHERE created_by = ANY($1::uuid[])`, k.users)
}

// raw: Text des Werkzeugergebnisses und ob es ein Fehler ist.
func (k *kiEnv) raw(key, tool string, args map[string]any) (string, bool) {
	k.t.Helper()
	mcpResetRate()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	rec := mcpCall(k.h, key, string(b))
	var resp struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
			IsError bool                    `json:"isError"`
		} `json:"result"`
		Error *mcpError `json:"error"`
	}
	k.must(json.Unmarshal(rec.Body.Bytes(), &resp))
	if resp.Error != nil {
		return resp.Error.Message, true
	}
	if len(resp.Result.Content) == 0 {
		k.t.Fatalf("%s: %s", tool, rec.Body.String())
	}
	return resp.Result.Content[0].Text, resp.Result.IsError
}

func (k *kiEnv) ok(tool string, args map[string]any) map[string]any {
	k.t.Helper()
	text, isErr := k.raw(k.key, tool, args)
	out := map[string]any{}
	if isErr || json.Unmarshal([]byte(text), &out) != nil {
		k.t.Fatalf("%s: %s", tool, text)
	}
	return out
}

func (k *kiEnv) fails(tool string, args map[string]any, want string) string {
	k.t.Helper()
	text, isErr := k.raw(k.key, tool, args)
	if !isErr || !strings.Contains(text, want) {
		k.t.Fatalf("%s: Fehler mit „%s“ erwartet, kam (%v): %s", tool, want, isErr, text)
	}
	return text
}

func (k *kiEnv) stand(typ, id string) string {
	k.t.Helper()
	s, err := k.h.mcpWorkStand(k.ctx, typ, id)
	k.must(err)
	return s
}

func (k *kiEnv) count(q string, args ...any) (n int) {
	k.t.Helper()
	k.must(k.pool.QueryRow(k.ctx, q, args...).Scan(&n))
	return n
}

// part: Teil mit Bestand an einem neuen Lagerort (dept "" = ohne Abteilung).
func (k *kiEnv) part(name, dept string, qty float64) (part, node string) {
	k.t.Helper()
	part = k.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('KI-' || $1::text || $2::text, $1::text, 'Stk', $3::uuid) RETURNING id::text`, name, k.sfx, k.me)
	node = k.id(`INSERT INTO storage_nodes (name, type, created_by, department_id) VALUES ('Regal ' || $1::text || $2::text, 'regal', $3::uuid, NULLIF($4, '')::uuid) RETURNING id::text`, name, k.sfx, k.me, dept)
	k.parts = append(k.parts, part)
	if qty > 0 {
		_, err := k.h.inv.Book(k.ctx, &inventory.BookMovementInput{PartID: part, Type: inventory.MovementIn, Qty: qty, StorageNodeID: node}, k.me)
		k.must(err)
	}
	return part, node
}

func (k *kiEnv) fault(title string) string {
	k.t.Helper()
	return k.ok("work_create", map[string]any{"type": "fault", "title": title, "asset_id": k.infra})["id"].(string)
}

// Reserviertes Material wird vor dem Abschluss genannt und nur mit Zustimmung verbraucht.
func TestKIRestReservedMaterial(t *testing.T) {
	k := newKIEnv(t, "admin")
	part, node := k.part("Lager 6205", "", 5)
	id := k.fault("Lager defekt")
	_, err := k.h.inv.Reserve(k.ctx, "fault", id, part, node, 2, k.me)
	k.must(err)
	args := map[string]any{"type": "fault", "id": id, "stand": k.stand("fault", id), "comment": "Lager getauscht", "root_cause": "Verschleiß", "minutes": 5}
	k.fails("work_finish", args, "2 Stk Lager 6205")
	args["no_parts"] = true
	k.fails("work_finish", args, "use_reserved")
	if n := k.count(`SELECT count(*) FROM mcp_calls WHERE user_id = $1::uuid AND error LIKE '%Lager 6205%'`, k.me); n != 0 {
		t.Error("Teilename steht im KI-Protokoll")
	}
	delete(args, "no_parts")
	args["use_reserved"] = true
	// Eine weitere Reservierung ändert den Stand: die Zustimmung gilt nur für das Gehörte
	_, err = k.h.inv.Reserve(k.ctx, "fault", id, part, node, 1, k.me)
	k.must(err)
	k.fails("work_finish", args, "inzwischen geändert")
	args["stand"] = k.stand("fault", id)
	if out := k.ok("work_finish", args); out["closed"] != true {
		t.Fatalf("nicht abgeschlossen: %v", out)
	}
	if n := k.count(`SELECT count(*) FROM stock_movements WHERE fault_id = $1::uuid AND type::text = 'consume'`, id); n != 2 {
		t.Errorf("Verbrauch: %d Bewegungen", n)
	}
	// ohne Reservierung passt use_reserved nicht
	id = k.fault("Ohne Material")
	k.fails("work_finish", map[string]any{"type": "fault", "id": id, "stand": k.stand("fault", id), "comment": "Nichts nötig", "root_cause": "x", "minutes": 5, "use_reserved": true}, "kein Material reserviert")
}

// area schaltet einen Bereich ein; am Testende wieder aus.
func (k *kiEnv) area(keys ...string) {
	k.t.Helper()
	for _, a := range keys {
		k.exec(`INSERT INTO app_settings (key, value) VALUES ($1, '1') ON CONFLICT (key) DO UPDATE SET value = '1'`, mcpAreaKeyPrefix+a)
	}
	k.t.Cleanup(func() {
		_, _ = k.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key LIKE 'mcp.area.%'`)
	})
}

// tools: Namen der Werkzeuge, die ein Schlüssel sieht.
func (k *kiEnv) tools(key string) string {
	k.t.Helper()
	mcpResetRate()
	return mcpCall(k.h, key, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`).Body.String()
}

// TestKIRestAreaSwitches: ab Werk aus, der Aufruf nennt den Schalter, umschalten darf nur die Verwaltung.
func TestKIRestAreaSwitches(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.exec(`DELETE FROM app_settings WHERE key LIKE 'mcp.area.%'`)
	mcpTestRegister(t, mcpTool{Name: "zz_area_probe", Description: "Probe", Write: true, WritePerm: permMCPMaint, Area: mcpAreaMaint, NeedID: true,
		Schema: map[string]any{"type": "object", "properties": map[string]any{}},
		Run:    func(*Handler, *http.Request, json.RawMessage) (string, error) { return `{"ok":true}`, nil }})

	if strings.Contains(k.tools(k.key), "zz_area_probe") {
		t.Fatal("ausgeschalteter Bereich steht in der Werkzeugliste")
	}
	k.fails("zz_area_probe", map[string]any{"request_id": "a1"}, "Der Bereich „Wartung“ ist für den KI-Zugang ausgeschaltet")

	post := func(uid, area, on string, origin bool) int {
		u, err := k.h.userByID(k.ctx, uid)
		k.must(err)
		req := httptest.NewRequest("POST", "/mcp-zugang/bereich", strings.NewReader("area="+area+"&on="+on))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin {
			req.Header.Set("Sec-Fetch-Site", "cross-site")
		}
		rec := httptest.NewRecorder()
		k.h.MCPAreaSwitchWeb(rec, req.WithContext(context.WithValue(req.Context(), "user", u)))
		return rec.Code
	}
	fremd := k.person("ki-ohne", "technician")
	if c := post(fremd, "maintenance", "1", false); c != 403 {
		t.Fatalf("ohne mcp.admin: %d", c)
	}
	if c := post(k.me, "maintenance", "1", true); c != 403 {
		t.Fatalf("fremde Seite: %d", c)
	}
	if c := post(k.me, "alles", "1", false); c != 403 {
		t.Fatalf("unbekannter Bereich: %d", c)
	}
	k.area() // räumt auf
	if c := post(k.me, "maintenance", "1", false); c != 303 || !k.h.mcpAreaOn(k.ctx, "maintenance") || k.h.mcpAreaOn(k.ctx, "time") {
		t.Fatalf("einschalten: %d", c)
	}
	if !strings.Contains(k.tools(k.key), "zz_area_probe") {
		t.Fatal("eingeschalteter Bereich fehlt in der Werkzeugliste")
	}
	k.fails("zz_area_probe", map[string]any{}, "request_id")
	k.ok("zz_area_probe", map[string]any{"request_id": "a2"})
	if c := post(k.me, "maintenance", "", false); c != 303 || k.h.mcpAreaOn(k.ctx, "maintenance") {
		t.Fatalf("ausschalten: %d", c)
	}
	k.fails("zz_area_probe", map[string]any{"request_id": "a3"}, "ausgeschaltet")
}
