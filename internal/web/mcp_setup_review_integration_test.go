//go:build integration

package web

// „Einrichten“, Nachprüfung: alles oder nichts, gleichzeitige Änderungen über die Fachseite,
// Abteilungsgrenze bei Stationen und Verlauf, Vorschläge und Rücknahme-Rechte.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/maintenance"
	"pdh/pkg/appsettings"
)

func TestMCPSetupReviewIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	h.maint = maintenance.NewService(maintenance.NewRepository(e.pool))
	admin := e.user("mcp-rev", "admin", false)
	deptA, deptB := e.dept("KI A "), e.dept("KI B ")
	infraA, infraB := e.infra("KI Anlage A ", deptA, ""), e.infra("KI Anlage B ", deptB, "")
	local, catalog, editor := e.user("mcp-reva", "worker", false), e.user("mcp-revd", "worker", false), e.user("mcp-reve", "worker", false)
	for _, p := range []string{"mcp.use", "mcp.setup"} {
		e.grant(local, p, "", true)
		e.grant(editor, p, "", true)
		e.grant(catalog, p, "", true)
	}
	e.grant(local, "maintenance.edit", deptA, true)
	e.grant(editor, "maintenance.edit", "", true)
	e.grant(catalog, "downtime.edit", "", true)
	e.warm()
	t.Chdir("../..")
	sfx := e.sfx
	users := []string{admin, local, catalog, editor}
	keys := []string{appsettings.ArchiveDaysKeys["task"], appsettings.ArchiveDaysKeys["downtime"]}
	t.Cleanup(func() {
		bg := context.Background()
		for _, q := range []string{
			`DELETE FROM mcp_setup_changes WHERE user_id = ANY($1::uuid[])`, `DELETE FROM mcp_proposals WHERE user_id = ANY($1::uuid[])`,
			`DELETE FROM mcp_calls WHERE user_id = ANY($1::uuid[])`, `DELETE FROM mcp_tokens WHERE user_id = ANY($1::uuid[])`,
		} {
			_, _ = e.pool.Exec(bg, q, users)
		}
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_tasks WHERE infrastructure_id = ANY($1::uuid[])`, []string{infraA, infraB})
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_plans WHERE name LIKE '%' || $1`, sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM maintenance_checklist_templates WHERE name LIKE '%' || $1`, sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM easy_report_texts WHERE text LIKE '%' || $1`, sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM categories WHERE name LIKE '%' || $1`, sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM app_settings WHERE key = ANY($1)`, keys)
	})

	key := func(uid string) string {
		k := e.mcpTestKey(uid)
		e.exec(`UPDATE mcp_tokens SET setup = true WHERE token_hash = $1`, mcpHash(k))
		return k
	}
	ak, lk, ek := key(admin), key(local), key(editor)
	type res struct {
		ID, Stand, URL string
		Values         map[string]any
	}
	okAs := func(k, tool string, args map[string]any) res {
		t.Helper()
		out, isErr := mcpToolCall(t, h, k, tool, args)
		var r res
		if isErr || json.Unmarshal([]byte(out), &r) != nil {
			t.Fatalf("%s %v: %s", tool, args["area"], out)
		}
		return r
	}
	ok := func(tool string, args map[string]any) res { t.Helper(); return okAs(ak, tool, args) }
	web := func(uid, method string, handler func(http.ResponseWriter, *http.Request), id string, form url.Values) *httptest.ResponseRecorder {
		u, err := h.userByID(e.ctx, uid)
		e.must(err)
		req := httptest.NewRequest(method, "/x", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", id)
		req = withUser(req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc)), u)
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec
	}
	count := func(q string, args ...any) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
		return n
	}
	lastChange := func(record string) string {
		return e.id(`SELECT id::text FROM mcp_setup_changes WHERE record_id = $1 ORDER BY created_at DESC, id DESC LIMIT 1`, record)
	}
	// boom: Auslöser, der einen Schreibschritt scheitern lässt; liefert das Entfernen.
	boom := func(table, events, when string) func() {
		e.exec(`CREATE OR REPLACE FUNCTION zz_ki_boom() RETURNS trigger LANGUAGE plpgsql AS $f$ BEGIN RAISE EXCEPTION 'boom'; END $f$`)
		e.exec(`CREATE TRIGGER zz_ki_boom BEFORE ` + events + ` ON ` + table + ` FOR EACH ROW WHEN (` + when + `) EXECUTE FUNCTION zz_ki_boom()`)
		drop := func() {
			_, _ = e.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS zz_ki_boom ON `+table)
		}
		t.Cleanup(drop)
		return drop
	}
	// during: die Fachseite schreibt (noch nicht festgeschrieben), während run läuft.
	during := func(sql, id string, run func()) {
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		defer tx.Rollback(e.ctx) //nolint:errcheck
		_, err = tx.Exec(e.ctx, sql, id)
		e.must(err)
		done := make(chan struct{})
		go func() { defer close(done); run() }()
		time.Sleep(700 * time.Millisecond)
		e.must(tx.Commit(e.ctx))
		<-done
	}

	// 1: Die Seite ändert dazwischen – nichts überschreiben, weder beim Ändern noch beim Zurücknehmen.
	k := ok("setup_change", map[string]any{"area": "kategorien", "values": map[string]any{"name": "KI Rev " + sfx}})
	var out string
	during(`UPDATE categories SET sort_order = 7 WHERE id = $1::uuid`, k.ID, func() {
		out, _ = mcpToolCall(t, h, ak, "setup_change", map[string]any{"area": "kategorien", "id": k.ID, "stand": k.Stand, "values": map[string]any{"color": "#112233"}})
	})
	if !strings.Contains(out, "inzwischen") || count(`SELECT sort_order FROM categories WHERE id = $1::uuid`, k.ID) != 7 {
		t.Errorf("Änderung der Seite überschrieben: %s", out)
	}
	cur := ok("setup_get", map[string]any{"area": "kategorien", "id": k.ID})
	ok("setup_change", map[string]any{"area": "kategorien", "id": k.ID, "stand": cur.Stand, "values": map[string]any{"color": "#445566"}})
	change := lastChange(k.ID)
	var rec *httptest.ResponseRecorder
	during(`UPDATE categories SET sort_order = 9 WHERE id = $1::uuid`, k.ID, func() {
		rec = web(admin, "POST", h.MCPSetupUndoWeb, change, nil)
	})
	if rec.Code == http.StatusSeeOther || count(`SELECT sort_order FROM categories WHERE id = $1::uuid`, k.ID) != 9 {
		t.Errorf("Zurücknehmen über die Änderung der Seite: %d", rec.Code)
	}

	// 2: Ohne Rücknahme-Eintrag wird nichts geschrieben.
	drop := boom("mcp_setup_changes", "INSERT OR UPDATE", "NEW.after IS NOT NULL")
	if out, isErr := mcpToolCall(t, h, ak, "setup_change", map[string]any{"area": "kategorien", "values": map[string]any{"name": "KI Boom " + sfx}}); !isErr {
		t.Errorf("ok ohne Rücknahme-Eintrag: %s", out)
	}
	drop()
	if count(`SELECT count(*) FROM categories WHERE name = $1`, "KI Boom "+sfx) != 0 {
		t.Error("geschrieben ohne Rücknahme-Eintrag")
	}

	// 3: Checkliste und Plan ganz oder gar nicht.
	drop = boom("maintenance_checklist_template_items", "INSERT", "NEW.label = 'boom'")
	if out, isErr := mcpToolCall(t, h, ak, "setup_change", map[string]any{"area": "checklisten", "values": map[string]any{"name": "KI Halb " + sfx,
		"items": []any{map[string]any{"label": "eins"}, map[string]any{"label": "boom"}}}}); !isErr {
		t.Errorf("halbe Checkliste: %s", out)
	}
	drop()
	if count(`SELECT count(*) FROM maintenance_checklist_templates WHERE name = $1`, "KI Halb "+sfx) != 0 {
		t.Error("halbe Checkliste gespeichert")
	}
	list := ok("setup_change", map[string]any{"area": "checklisten", "values": map[string]any{"name": "KI Liste " + sfx,
		"items": []any{map[string]any{"label": "eins"}}}})
	planValues := func(name, infra, station string) map[string]any {
		c := map[string]any{"template_id": list.ID}
		if station != "" {
			c["infrastructure_id"] = station
		}
		return map[string]any{"area": "wartungsplaene", "values": map[string]any{"name": name + " " + sfx, "infrastructure_id": infra,
			"interval_unit": "month", "interval_count": 1, "checklists": []any{c}}}
	}
	drop = boom("maintenance_plan_checklists", "INSERT", "true")
	if out, isErr := mcpToolCall(t, h, ak, "setup_change", planValues("KI Halbplan", infraA, "")); !isErr {
		t.Errorf("halber Plan: %s", out)
	}
	drop()
	if count(`SELECT count(*) FROM maintenance_plans WHERE name = $1`, "KI Halbplan "+sfx) != 0 {
		t.Error("Plan ohne Checklisten gespeichert")
	}

	// 4: Station an einer Anlage der fremden Abteilung.
	if out, isErr := mcpToolCall(t, h, lk, "setup_change", planValues("KI Station", infraA, infraB)); !isErr || !strings.Contains(out, "Berechtigung") {
		t.Errorf("fremde Station angenommen: %s", out)
	}

	// 5: Verlauf eines verschobenen Plans zeigt die frühere Anlage nicht der neuen Abteilung.
	p := ok("setup_change", planValues("KI Umzug", infraB, ""))
	ok("setup_change", map[string]any{"area": "wartungsplaene", "id": p.ID, "stand": p.Stand, "values": map[string]any{"infrastructure_id": infraA}})
	moved := lastChange(p.ID)
	lu, err := h.userByID(e.ctx, local)
	e.must(err)
	changes, err := h.listSetupChanges(withUser(httptest.NewRequest("GET", "/mcp-zugang", nil), lu))
	e.must(err)
	for _, c := range changes {
		if c.ID == moved {
			t.Errorf("frühere Anlage sichtbar: %+v", c.Lines)
		}
	}
	if rec := web(local, "POST", h.MCPSetupUndoWeb, moved, nil); rec.Code == http.StatusSeeOther {
		t.Error("Plan in die fremde Abteilung zurückgeschoben")
	}

	// 6: Vorschläge – Stand des ganzen Plans, Verweis auf den Plan.
	now := ok("setup_get", map[string]any{"area": "wartungsplaene", "id": p.ID})
	prop := ok("setup_propose", map[string]any{"area": "wartungsplaene", "id": p.ID, "stand": now.Stand, "values": map[string]any{"active": true}})
	pid := strings.TrimPrefix(prop.URL, "/ki-vorschlag/")
	if rec := web(admin, "GET", h.MCPProposalPage, pid, nil); !strings.Contains(rec.Body.String(), `href="/maintenance/plans/`+p.ID+`"`) {
		t.Error("Vorschlag ohne Verweis auf den Plan")
	}
	e.exec(`UPDATE maintenance_plans SET interval_count = 6 WHERE id = $1::uuid`, p.ID)
	if rec := web(admin, "POST", h.MCPSetupApplyWeb, pid, url.Values{"field": {"active"}}); rec.Code != http.StatusConflict {
		t.Errorf("geänderten Plan eingeschaltet: %d", rec.Code)
	}
	if count(`SELECT count(*) FROM maintenance_plans WHERE id = $1::uuid AND active`, p.ID) != 0 {
		t.Error("Plan eingeschaltet")
	}
	// Zwei Felder: scheitert das zweite, gilt keines und der Vorschlag bleibt offen.
	arch := ok("setup_get", map[string]any{"area": "archivtage"})
	prop = ok("setup_propose", map[string]any{"area": "archivtage", "stand": arch.Stand, "values": map[string]any{"task": 3331, "downtime": 44}})
	pid = strings.TrimPrefix(prop.URL, "/ki-vorschlag/")
	// Wer nur Stillstände darf, sieht die Werte der Aufgaben nicht.
	if rec := web(catalog, "GET", h.MCPProposalPage, pid, nil); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "3331") {
		t.Errorf("gesperrtes Feld mit Wert gezeigt: %d", rec.Code)
	}
	drop = boom("app_settings", "INSERT OR UPDATE", "NEW.key = '"+keys[1]+"'")
	rec = web(admin, "POST", h.MCPSetupApplyWeb, pid, url.Values{"field": {"task", "downtime"}})
	drop()
	if rec.Code == http.StatusSeeOther {
		t.Error("halb übernommen gemeldet")
	}
	if count(`SELECT count(*) FROM app_settings WHERE key = $1 AND value = '3331'`, keys[0]) != 0 ||
		count(`SELECT count(*) FROM mcp_proposals WHERE id = $1::uuid AND applied_at IS NULL`, pid) != 1 {
		t.Error("halb übernommen")
	}
	if rec := web(admin, "POST", h.MCPSetupApplyWeb, pid, url.Values{"field": {"task", "downtime"}}); rec.Code != http.StatusSeeOther {
		t.Errorf("übernehmen: %d %s", rec.Code, rec.Body.String())
	}

	// 8: Rechte erst unter der Plansperre – während des Wartens wechselt die Anlage die Abteilung
	// (der gemerkte Stand des Plans bleibt dabei gleich).
	moving := func(plan string, run func()) {
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		defer tx.Rollback(e.ctx) //nolint:errcheck
		_, err = tx.Exec(e.ctx, `UPDATE maintenance_plans SET description = description WHERE id = $1::uuid`, plan)
		e.must(err)
		_, err = tx.Exec(e.ctx, `UPDATE infrastructure SET department_id = $2::uuid WHERE id = $1::uuid`, infraA, deptB)
		e.must(err)
		done := make(chan struct{})
		go func() { defer close(done); run() }()
		time.Sleep(700 * time.Millisecond)
		e.must(tx.Commit(e.ctx))
		<-done
		e.exec(`UPDATE infrastructure SET department_id = $2::uuid WHERE id = $1::uuid`, infraA, deptA)
	}
	own8 := okAs(lk, "setup_change", planValues("KI Sperre", infraA, ""))
	own8 = okAs(lk, "setup_change", map[string]any{"area": "wartungsplaene", "id": own8.ID, "stand": own8.Stand, "values": map[string]any{"name": "KI Sperre neu " + sfx}})
	name8 := func() string { return e.id(`SELECT name FROM maintenance_plans WHERE id = $1::uuid`, own8.ID) }
	moving(own8.ID, func() { rec = web(local, "POST", h.MCPSetupUndoWeb, lastChange(own8.ID), nil) })
	if rec.Code == http.StatusSeeOther || name8() != "KI Sperre neu "+sfx {
		t.Errorf("zurückgenommen ohne Recht: %d %s", rec.Code, name8())
	}
	// Jeder Schritt liest den Stand neu, damit er für sich prüft.
	stand8 := func() string { return ok("setup_get", map[string]any{"area": "wartungsplaene", "id": own8.ID}).Stand }
	own8.Stand = stand8()
	before8 := name8()
	var isErr8 bool
	moving(own8.ID, func() {
		out, isErr8 = mcpToolCall(t, h, lk, "setup_change", map[string]any{"area": "wartungsplaene", "id": own8.ID, "stand": own8.Stand, "values": map[string]any{"name": "KI Sperre drei " + sfx}})
	})
	if !isErr8 || name8() != before8 {
		t.Errorf("geändert ohne Recht: %s", out)
	}
	own8.Stand = stand8()
	prop = okAs(lk, "setup_propose", map[string]any{"area": "wartungsplaene", "id": own8.ID, "stand": own8.Stand, "values": map[string]any{"active": true}})
	pid = strings.TrimPrefix(prop.URL, "/ki-vorschlag/")
	moving(own8.ID, func() { rec = web(local, "POST", h.MCPSetupApplyWeb, pid, url.Values{"field": {"active"}}) })
	if rec.Code == http.StatusSeeOther || count(`SELECT count(*) FROM maintenance_plans WHERE id = $1::uuid AND active`, own8.ID) != 0 {
		t.Errorf("eingeschaltet ohne Recht: %d", rec.Code)
	}

	// 9: Die Nacharbeit nach dem Einschalten schaltet einen inzwischen ausgeschalteten Plan nicht wieder ein.
	au, err := h.userByID(e.ctx, admin)
	e.must(err)
	e.must(setupPlans().After(h, withUser(httptest.NewRequest("POST", "/x", nil), au), own8.ID, map[string]any{"active": true}))
	if count(`SELECT count(*) FROM maintenance_plans WHERE id = $1::uuid AND active`, own8.ID) != 0 {
		t.Error("ausgeschalteter Plan wieder eingeschaltet")
	}

	// 10: Angelegten Meldetext zurücknehmen löscht ihn: nur mit infrastructure.admin.
	e.grant(editor, "infrastructure.edit", "", true)
	e.warm()
	txt := okAs(ek, "setup_change", map[string]any{"area": "meldetexte", "values": map[string]any{"text": "KI Text " + sfx}})
	texts := func() int { return count(`SELECT count(*) FROM easy_report_texts WHERE id = $1::uuid`, txt.ID) }
	if rec := web(editor, "POST", h.MCPSetupUndoWeb, lastChange(txt.ID), nil); rec.Code == http.StatusSeeOther || texts() != 1 {
		t.Errorf("Meldetext ohne infrastructure.admin gelöscht: %d", rec.Code)
	}
	if rec := web(admin, "POST", h.MCPSetupUndoWeb, lastChange(txt.ID), nil); rec.Code != http.StatusSeeOther || texts() != 0 {
		t.Errorf("Meldetext mit infrastructure.admin: %d", rec.Code)
	}

	// 11: Freie Tage setzt nur ein Mensch – die KI bekommt den Vorschlag genannt.
	sat := time.Now().AddDate(0, 0, 21)
	for sat.Weekday() != time.Saturday {
		sat = sat.AddDate(0, 0, 1)
	}
	d := ok("setup_change", planValues("KI Termin", infraA, ""))
	due := func() string {
		return e.id(`SELECT to_char(next_due_at, 'YYYY-MM-DD') FROM maintenance_plans WHERE id = $1::uuid`, d.ID)
	}
	was := due()
	if out, isErr := mcpToolCall(t, h, ak, "setup_change", map[string]any{"area": "wartungsplaene", "id": d.ID, "stand": d.Stand,
		"values": map[string]any{"next_due_at": sat.Format("2006-01-02")}}); !isErr || !strings.Contains(out, "Arbeitstag") || due() != was {
		t.Errorf("freier Tag angenommen: %s (%s)", out, due())
	}

	// 7: Die Historie bleibt, wenn das Konto gelöscht wird.
	if got := e.id(`SELECT string_agg(confdeltype::text, '') FROM pg_constraint c JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
		WHERE c.conrelid = 'mcp_setup_changes'::regclass AND c.contype = 'f' AND a.attname = 'user_id'`); got != "n" {
		t.Errorf("user_id: ON DELETE %q statt SET NULL", got)
	}

	// Angelegte Checkliste zurücknehmen löscht sie: dafür braucht es maintenance.admin.
	own := okAs(ek, "setup_change", map[string]any{"area": "checklisten", "values": map[string]any{"name": "KI Eigen " + sfx}})
	if rec := web(editor, "POST", h.MCPSetupUndoWeb, lastChange(own.ID), nil); rec.Code == http.StatusSeeOther {
		t.Error("ohne maintenance.admin gelöscht")
	}
	if rec := web(admin, "POST", h.MCPSetupUndoWeb, lastChange(own.ID), nil); rec.Code != http.StatusSeeOther {
		t.Errorf("mit maintenance.admin: %d", rec.Code)
	}
}
