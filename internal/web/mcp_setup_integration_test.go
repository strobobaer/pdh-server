//go:build integration

package web

// KI-Zugang „Einrichten“ gegen die echte Datenbank: Haken und Recht, direkte Änderungen mit
// „Zurücknehmen“, Vorschläge und die Abteilungsgrenze.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/maintenance"
)

func TestMCPSetupIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	h.maint = maintenance.NewService(maintenance.NewRepository(e.pool))
	admin := e.user("mcp-setup", "admin", false)
	viewer := e.user("mcp-setupv", "viewer", false)
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted)
		SELECT $1::uuid, id, true FROM permissions WHERE key IN ('mcp.use', 'mcp.setup', 'maintenance.edit')`, viewer)
	e.warm()
	t.Chdir("../..")
	infra := e.infra("Einrichtpresse ", "", "")
	suffix := infra[len(infra)-6:]
	t.Cleanup(func() {
		bg := context.Background()
		for _, q := range []string{
			`DELETE FROM mcp_setup_changes WHERE user_id = ANY($1::uuid[])`, `DELETE FROM mcp_proposals WHERE user_id = ANY($1::uuid[])`,
			`DELETE FROM mcp_calls WHERE user_id = ANY($1::uuid[])`, `DELETE FROM mcp_tokens WHERE user_id = ANY($1::uuid[])`,
		} {
			_, _ = e.pool.Exec(bg, q, []string{admin, viewer})
		}
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE plan_id IN (SELECT id FROM maintenance_plans WHERE infrastructure_id = $1::uuid)`, infra)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_plans WHERE infrastructure_id = $1::uuid`, infra)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_checklist_templates WHERE name LIKE '%' || $1`, suffix)
		_, _ = e.pool.Exec(bg, `DELETE FROM categories WHERE name LIKE '%' || $1`, suffix)
	})

	key := func(uid string, setup bool) string {
		k := e.mcpTestKey(uid)
		e.exec(`UPDATE mcp_tokens SET setup = $2 WHERE token_hash = $1`, mcpHash(k), setup)
		return k
	}
	ak, plain, vk := key(admin, true), key(admin, false), key(viewer, true)
	call := func(k, tool string, args map[string]any) (string, bool) { return mcpToolCall(t, h, k, tool, args) }

	// Ohne Haken: weder sichtbar noch aufrufbar.
	list := mcpCall(h, plain, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`).Body.String()
	if strings.Contains(list, `"name":"setup_`) {
		t.Errorf("ohne Haken sichtbar: %s", list)
	}
	if out, isErr := call(plain, "setup_areas", nil); !isErr || !strings.Contains(out, "Einrichten") {
		t.Errorf("ohne Haken: %s", out)
	}
	if out, isErr := call(ak, "setup_areas", nil); isErr || !strings.Contains(out, "wartungsplaene") || !strings.Contains(out, "archivtage") {
		t.Fatalf("setup_areas: %s", out)
	}

	type res struct {
		ID, Stand, URL string
		Values         map[string]any
	}
	ok := func(tool string, args map[string]any) res {
		t.Helper()
		out, isErr := call(ak, tool, args)
		var r res
		if isErr || json.Unmarshal([]byte(out), &r) != nil {
			t.Fatalf("%s %v: %s", tool, args["area"], out)
		}
		return r
	}
	refused := func(k, tool string, args map[string]any, want string) {
		t.Helper()
		if out, isErr := call(k, tool, args); !isErr || !strings.Contains(out, want) {
			t.Errorf("%s %v: erwartet Ablehnung mit %q, war %s", tool, args, want, out)
		}
	}
	// „Zurücknehmen“ über die Route der Seite.
	web := func(uid string, handler func(http.ResponseWriter, *http.Request), id string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		u, err := h.userByID(e.ctx, uid)
		e.must(err)
		req := httptest.NewRequest("POST", "/x", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", id)
		req = withUser(req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc)), u)
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec
	}
	lastChange := func(area, record string) string {
		var id string
		e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM mcp_setup_changes WHERE area = $1 AND record_id = $2 ORDER BY created_at DESC, id DESC LIMIT 1`, area, record).Scan(&id))
		return id
	}
	count := func(q string, args ...any) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
		return n
	}

	// Checklistenvorlage: anlegen, veralteter Stand, ändern, zurücknehmen.
	c := ok("setup_change", map[string]any{"area": "checklisten", "values": map[string]any{"name": "KI Liste " + suffix,
		"items": []any{map[string]any{"label": "Öl prüfen", "item_type": "checkbox"}, map[string]any{"label": "Druck", "item_type": "number", "unit": "bar", "min_value": 5.0}}}})
	items, _ := c.Values["items"].([]any)
	if c.ID == "" || len(items) != 2 {
		t.Fatalf("angelegt: %+v", c)
	}
	first := items[0].(map[string]any)
	refused(ak, "setup_change", map[string]any{"area": "checklisten", "id": c.ID, "values": map[string]any{"name": "ohne Stand"}}, "stand")
	refused(ak, "setup_change", map[string]any{"area": "checklisten", "id": c.ID, "stand": "0000", "values": map[string]any{"name": "alt"}}, "inzwischen")
	refused(ak, "setup_change", map[string]any{"area": "checklisten", "id": c.ID, "stand": c.Stand, "values": map[string]any{"password": "x"}}, "Unbekanntes Feld")
	u := ok("setup_change", map[string]any{"area": "checklisten", "id": c.ID, "stand": c.Stand,
		"values": map[string]any{"items": []any{map[string]any{"id": first["id"], "label": "Ölstand prüfen"}}}})
	if got, _ := u.Values["items"].([]any); len(got) != 1 || got[0].(map[string]any)["item_type"] != "checkbox" {
		t.Errorf("geändert: %+v", u.Values)
	}
	change := lastChange("checklisten", c.ID)
	if rec := web(viewer, h.MCPSetupUndoWeb, change, nil); rec.Code != http.StatusForbidden {
		t.Errorf("Betrachter nimmt zurück: %d", rec.Code)
	}
	if rec := web(admin, h.MCPSetupUndoWeb, change, nil); rec.Code != http.StatusSeeOther {
		t.Errorf("zurücknehmen: %d %s", rec.Code, rec.Body.String())
	}
	after := ok("setup_get", map[string]any{"area": "checklisten", "id": c.ID})
	if after.Stand != c.Stand {
		t.Errorf("nach dem Zurücknehmen: %+v statt %+v", after.Values, c.Values)
	}

	// Kategorie: nach einer weiteren Änderung wird nicht mehr zurückgenommen.
	k := ok("setup_change", map[string]any{"area": "kategorien", "values": map[string]any{"name": "KI Kat " + suffix}})
	ok("setup_change", map[string]any{"area": "kategorien", "id": k.ID, "stand": k.Stand, "values": map[string]any{"color": "#112233"}})
	change = lastChange("kategorien", k.ID)
	e.exec(`UPDATE categories SET sort_order = 7 WHERE id = $1::uuid`, k.ID)
	if rec := web(admin, h.MCPSetupUndoWeb, change, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Reihenfolge") {
		t.Errorf("trotz Änderung zurückgenommen: %d", rec.Code)
	}
	if n := count(`SELECT count(*) FROM categories WHERE id = $1::uuid AND color = '#112233'`, k.ID); n != 1 {
		t.Error("Farbe verloren")
	}
	refused(ak, "setup_change", map[string]any{"area": "kategorien", "values": map[string]any{"name": "KI Kat " + suffix}}, "gibt es bereits")

	// Wartungsplan: ausgeschaltet angelegt, Einschalten nur als Vorschlag.
	p := ok("setup_change", map[string]any{"area": "wartungsplaene", "values": map[string]any{"name": "KI Plan " + suffix, "type": "preventive",
		"priority": "medium", "infrastructure_id": infra, "interval_unit": "month", "interval_count": 1, "schedule_mode": maintenance.ScheduleFixed,
		"checklists": []any{map[string]any{"template_id": c.ID}}}})
	if p.Values["active"] != false {
		t.Fatalf("neuer Plan eingeschaltet: %+v", p.Values)
	}
	if n := count(`SELECT count(*) FROM maintenance_tasks WHERE plan_id = $1::uuid`, p.ID); n != 0 {
		t.Errorf("ausgeschalteter Plan hat %d Aufträge", n)
	}
	refused(ak, "setup_change", map[string]any{"area": "wartungsplaene", "id": p.ID, "stand": p.Stand, "values": map[string]any{"active": true}}, "Vorschlag")
	prop := ok("setup_propose", map[string]any{"area": "wartungsplaene", "id": p.ID, "stand": p.Stand, "values": map[string]any{"active": true}})
	pid := strings.TrimPrefix(prop.URL, "/ki-vorschlag/")
	if n := count(`SELECT count(*) FROM maintenance_plans WHERE id = $1::uuid AND active`, p.ID); n != 0 {
		t.Fatal("Vorschlag hat geschaltet")
	}
	if rec := web(viewer, h.MCPSetupApplyWeb, pid, url.Values{"field": {"active"}}); rec.Code == http.StatusSeeOther {
		t.Error("Betrachter übernimmt den Vorschlag")
	}
	if rec := web(admin, h.MCPSetupApplyWeb, pid, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("nichts angehakt: %d", rec.Code)
	}
	if rec := web(admin, h.MCPSetupApplyWeb, pid, url.Values{"field": {"active"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("übernehmen: %d %s", rec.Code, rec.Body.String())
	}
	if n := count(`SELECT count(*) FROM maintenance_plans WHERE id = $1::uuid AND active`, p.ID); n != 1 {
		t.Error("nicht eingeschaltet")
	}
	if rec := web(admin, h.MCPSetupApplyWeb, pid, url.Values{"field": {"active"}}); rec.Code != http.StatusConflict {
		t.Errorf("zweimal übernommen: %d", rec.Code)
	}
	// Die Vorlage steht jetzt am Plan: ihr Anlegen lässt sich nicht mehr zurücknehmen.
	var createList string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM mcp_setup_changes WHERE area = 'checklisten' AND record_id = $1 AND created`, c.ID).Scan(&createList))
	if rec := web(admin, h.MCPSetupUndoWeb, createList, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Wartungsplan") {
		t.Errorf("benutzte Vorlage entfernt: %d", rec.Code)
	}

	// Kataloge und Fristen.
	for _, a := range []string{"ruestgruende", "stillstandsgruende"} {
		g := ok("setup_change", map[string]any{"area": a, "values": map[string]any{"name": "KI " + suffix}})
		if rec := web(admin, h.MCPSetupUndoWeb, lastChange(a, g.ID), nil); rec.Code != http.StatusSeeOther {
			t.Errorf("%s zurücknehmen: %d %s", a, rec.Code, rec.Body.String())
		}
		if off := ok("setup_get", map[string]any{"area": a, "id": g.ID}); off.Values["active"] != false {
			t.Errorf("%s nicht ausgeschaltet: %+v", a, off.Values)
		}
		defer func(a, id string) {
			table := map[string]string{"ruestgruende": "setup_reasons", "stillstandsgruende": "downtime_reasons"}[a]
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM `+table+` WHERE id = $1::uuid`, id)
		}(a, g.ID)
	}
	txt := ok("setup_change", map[string]any{"area": "meldetexte", "values": map[string]any{"text": "KI Text " + suffix}})
	if rec := web(admin, h.MCPSetupUndoWeb, lastChange("meldetexte", txt.ID), nil); rec.Code != http.StatusSeeOther {
		t.Errorf("meldetext zurücknehmen: %d %s", rec.Code, rec.Body.String())
	}
	if n := count(`SELECT count(*) FROM easy_report_texts WHERE id = $1::uuid`, txt.ID); n != 0 {
		t.Error("unbenutzter Meldetext nicht entfernt")
	}
	due := ok("setup_get", map[string]any{"area": "fristen"})
	ok("setup_change", map[string]any{"area": "fristen", "stand": due.Stand, "values": map[string]any{"task": 17}})
	if rec := web(admin, h.MCPSetupUndoWeb, lastChange("fristen", ""), nil); rec.Code != http.StatusSeeOther {
		t.Errorf("fristen zurücknehmen: %d %s", rec.Code, rec.Body.String())
	}
	if now := ok("setup_get", map[string]any{"area": "fristen"}); now.Stand != due.Stand {
		t.Errorf("fristen: %+v statt %+v", now.Values, due.Values)
	}
	arch := ok("setup_get", map[string]any{"area": "archivtage"})
	refused(ak, "setup_change", map[string]any{"area": "archivtage", "stand": arch.Stand, "values": map[string]any{"task": 33}}, "Vorschlag")
	ok("setup_propose", map[string]any{"area": "archivtage", "stand": arch.Stand, "values": map[string]any{"task": 33}})
	if now := ok("setup_get", map[string]any{"area": "archivtage"}); now.Stand != arch.Stand {
		t.Error("Archivtage ohne Übernahme geändert")
	}

	// Betrachter: trotz Haken und Recht wird nichts geschrieben.
	refused(vk, "setup_change", map[string]any{"area": "checklisten", "values": map[string]any{"name": "nein " + suffix}}, "Betrachter")
	// Ohne Recht der Seite: Bereich gibt es nicht.
	refused(vk, "setup_change", map[string]any{"area": "kategorien", "values": map[string]any{"name": "nein " + suffix}}, "Bereich")

	// Seiten rendern.
	u2, err := h.userByID(e.ctx, admin)
	e.must(err)
	req := withUser(httptest.NewRequest("GET", "/mcp-zugang?bereich=aenderungen", nil), u2)
	changes, err := h.listSetupChanges(req)
	e.must(err)
	if len(changes) < 6 {
		t.Errorf("%d Änderungen gelistet", len(changes))
	}
}
