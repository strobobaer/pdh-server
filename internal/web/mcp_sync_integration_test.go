//go:build integration

// KI-Zugang (MCP, 0.82.94) – Abgleich über MCPServe gegen die Labor-Datenbank und den
// Labor-SQL-Server (dbo.Meldungen mit Auslöser trg_Meldungen_Geaendert): Entwurf aus
// Angaben, Vorschläge mit Übersetzung, Trockenlauf, Schreibversuch nur als Link,
// Freigabe-Anfrage an Personen mit sync.run in der Abteilung, nie scharf.
// Aufruf: PDH_TEST_DSN=… PDH_TEST_MSSQL_DSN=… go test -tags integration -run MCPSyncLab ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/modules/extsync"
)

func TestMCPSyncLabIntegration(t *testing.T) {
	cfg := labMssqlConfig(t)
	cfg["use_tls"] = "false"
	cfg["allow_write"] = "true"
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	admin := e.user("mcp-sadmin", "admin", false)
	dept := e.dept("MCP Abgleich ")
	other := e.dept("MCP Andere ")
	runner := e.user("mcp-srun", "viewer", false)
	e.grant(runner, permSyncRun, dept, true)
	stranger := e.user("mcp-sfremd", "viewer", false)
	e.grant(stranger, permSyncRun, other, true)
	e.warm()

	sealed, err := sealConnConfig(h.connKey(), cfg)
	e.must(err)
	raw, _ := json.Marshal(sealed)
	conn := e.id(`INSERT INTO import_export_connections (direction, kind, name, config) VALUES ('import', 'mssql', $1, $2::jsonb) RETURNING id::text`,
		"zz-mcp-labor "+e.sfx, string(raw))
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM sync_profiles WHERE connection_id = $1::uuid`, conn)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_export_connections WHERE id = $1::uuid`, conn)
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_calls WHERE user_id = $1::uuid`, admin)
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_tokens WHERE user_id = $1::uuid`, admin)
	})
	key, _ := mcpNewSecret()
	e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, scope, expires_at) VALUES ($1::uuid, 'w', $2, 'pdhmcp_sw', 'write', now() + interval '1 day')`, admin, mcpHash(key))

	var notified []string
	var body string
	old := mcpSyncNotify
	mcpSyncNotify = func(_ *Handler, _ context.Context, ids []string, b string) { notified, body = ids, b }
	t.Cleanup(func() { mcpSyncNotify = old })

	call := func(tool string, args map[string]any) (string, bool) {
		t.Helper()
		a, _ := json.Marshal(args)
		rec := mcpCall(h, key, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"`+tool+`","arguments":`+string(a)+`}}`)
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
	obj := func(tool string, args map[string]any) map[string]any {
		t.Helper()
		out, isErr := call(tool, args)
		var m map[string]any
		if isErr || json.Unmarshal([]byte(out), &m) != nil {
			t.Fatalf("%s: %s", tool, out)
		}
		return m
	}

	spec := map[string]any{"target_type": "ticket",
		"source": map[string]any{"schema": "dbo", "table": "Meldungen", "key_columns": []any{"MeldungNr"}, "change_kind": "rowversion", "change_column": "RV"},
		"maps":   []any{map[string]any{"field": "title", "column": "Titel", "direction": "beides"}},
	}
	m := obj("sync_profile_draft", map[string]any{"name": "zz-mcp-labor " + e.sfx, "connection_id": conn, "department_id": dept, "spec": spec, "request_id": "draft-" + e.sfx})
	id := m["profile_id"].(string)
	// Gleiche request_id: kein zweites Profil.
	if m2 := obj("sync_profile_draft", map[string]any{"name": "zz-mcp-labor " + e.sfx, "connection_id": conn, "department_id": dept, "spec": spec, "request_id": "draft-" + e.sfx}); m2["profile_id"] != id {
		t.Errorf("zweite Ausführung: %v", m2)
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM sync_profiles WHERE connection_id = $1::uuid`, conn).Scan(&n))
	if n != 1 {
		t.Errorf("Profile: %d", n)
	}
	var ref string
	e.must(e.pool.QueryRow(e.ctx, `SELECT result_ref FROM mcp_calls WHERE user_id = $1::uuid AND tool = 'sync_profile_draft' AND ok`, admin).Scan(&ref))
	if ref != "sync_profile:"+id {
		t.Errorf("Protokoll: %q", ref)
	}

	m = obj("sync_propose_maps", map[string]any{"profile_id": id, "apply": true})
	b, _ := json.Marshal(m["maps"])
	for _, want := range []string{`"hoch":"high"`, `"niedrig":"low"`, `"in Arbeit":"in_progress"`, `"erledigt":"resolved"`, `"field":"description"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("Vorschlag ohne %s: %s", want, b)
		}
	}

	m = obj("sync_test_dry", map[string]any{"profile_id": id})
	if m["passed"] != true || m["outbound_sql"] == "" {
		t.Fatalf("Trockenlauf: %v", m)
	}
	// Auslöser an dbo.Meldungen: nur Liste und Link (Entscheidung 3).
	m = obj("sync_test_write", map[string]any{"profile_id": id})
	if m["ran"] != false || !strings.Contains(strings.Join(mcpStrings(m["triggers"]), ","), "trg_Meldungen_Geaendert") {
		t.Fatalf("Schreibversuch: %v", m)
	}
	// Ohne Schreibversuch keine Freigabe-Anfrage.
	if out, isErr := call(mcpToolSyncRequestArm, map[string]any{"profile_id": id}); !isErr || !strings.Contains(out, "Schreibversuch") {
		t.Errorf("Anfrage vor Stufe 2: %s", out)
	}
	if notified != nil {
		t.Error("vor Stufe 2 benachrichtigt")
	}
	// Stufe 2 bestätigt eine Person im PDH (hier: festgehalten wie nach „Trotzdem versuchen“).
	e.must(h.syncStore().MarkTest(e.ctx, id, extsync.TestStageWrite, true))
	m = obj(mcpToolSyncRequestArm, map[string]any{"profile_id": id})
	conf, _ := m["confirmation"].(map[string]any)
	if m["armed"] != false || conf == nil || conf["new"] == nil {
		t.Fatalf("Anfrage: %v", m)
	}
	has := func(id string) bool {
		for _, x := range notified {
			if x == id {
				return true
			}
		}
		return false
	}
	if !has(runner) || has(stranger) || !strings.Contains(body, "/sync/"+id+"?tab=test#arm") {
		t.Errorf("Empfänger %v (runner %s, fremd %s): %s", notified, runner, stranger, body)
	}
	p, _ := h.syncStore().GetProfile(e.ctx, id)
	if p.State != extsync.StateTested || p.NotifyFrom != nil {
		t.Errorf("Profil nach der Anfrage: %s", p.State)
	}
	// Schritt Test zeigt die Anfrage (mit Namen der Person).
	if reqs := h.syncArmRequests(e.ctx, p); len(reqs) != 1 || !strings.Contains(reqs[0].By, "T U") {
		t.Errorf("Anfragen: %+v", reqs)
	}

	// Vorlage aus dem Profil und Liste.
	m = obj("sync_template_save", map[string]any{"name": "zz-tpl-labor " + e.sfx, "profile_id": id, "department_id": dept})
	tid := m["template_id"].(string)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM sync_templates WHERE id = $1::uuid`, tid)
	})
	if out, _ := call("sync_template_list", nil); !strings.Contains(out, tid) {
		t.Errorf("Vorlagen: %s", out)
	}
	// Zugangsdaten erscheinen nie.
	out, _ := call("sync_profile", map[string]any{"id": id})
	if strings.Contains(out, cfg["password"]) {
		t.Error("Kennwort in sync_profile")
	}

	// Rechte: eine Person ohne sync.edit in der Abteilung sieht nichts davon.
	u, err := h.userByID(e.ctx, runner)
	e.must(err)
	rr := withUser(httptest.NewRequest("POST", "/mcp", nil), u)
	if _, err := h.mcpSyncLoad(rr, id, permSyncEdit); err == nil {
		t.Error("sync.run ohne sync.edit darf das Profil ändern")
	}
	if _, err := h.mcpSyncLoad(rr, id, permSyncRun); err != nil {
		t.Errorf("Recht in der Abteilung: %v", err)
	}
}

func mcpStrings(v any) []string {
	var out []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// Codex Runde 1, Befund 3: Vorlage aus einem Profil nur in genau die Abteilung des
// Profils (auch nicht darunter); abteilungsübergreifend oder für alle nur mit dem Recht überall.
func TestSyncTemplateDeptFromProfileIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	deptA, deptB := e.dept("Tpl A "), e.dept("Tpl B ")
	deptA1 := e.dept("Tpl A1 ")
	e.exec(`UPDATE departments SET parent_id = $2::uuid WHERE id = $1::uuid`, deptA1, deptA)
	limited := e.user("tpl-ltd", "viewer", false)
	e.grant(limited, permSyncEdit, deptA, true)
	admin := e.user("tpl-adm", "admin", false)
	e.warm()
	lu, err := h.userByID(e.ctx, limited)
	e.must(err)
	au, err := h.userByID(e.ctx, admin)
	e.must(err)
	rl := withUser(httptest.NewRequest("POST", "/mcp", nil), lu)
	ra := withUser(httptest.NewRequest("POST", "/mcp", nil), au)
	p := &extsync.Profile{DepartmentID: &deptA}
	for dept, ok := range map[string]bool{deptA: true, deptA1: false, deptB: false, "": false} {
		if err := h.syncTemplateDeptFromProfile(e.ctx, rl, p, dept); (err == nil) != ok {
			t.Errorf("Abteilung %q (begrenzt): %v", dept, err)
		}
		if err := h.syncTemplateDeptFromProfile(e.ctx, ra, p, dept); err != nil {
			t.Errorf("Abteilung %q (Recht überall): %v", dept, err)
		}
	}
	// Profil ohne Abteilung (für alle sichtbar): in eine eigene Abteilung ja, für alle nein.
	if err := h.syncTemplateDeptFromProfile(e.ctx, rl, &extsync.Profile{}, deptA); err != nil {
		t.Errorf("Profil ohne Abteilung: %v", err)
	}
	if err := h.syncTemplateDeptFromProfile(e.ctx, rl, &extsync.Profile{}, ""); err == nil {
		t.Error("Vorlage für alle ohne Recht überall")
	}
}

// Codex Runde 2, Befund c4: Vorlage einer Abteilung nur in Profile genau dieser
// Abteilung anwenden (MCP sync_profile_draft und Formular „Neues Profil“); eine Vorlage
// für alle überall, wo die Person „Abgleich einrichten“ hat; abweichend und in ein
// Profil für alle nur mit dem Recht überall.
func TestSyncTemplateDeptForProfileIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	deptA, deptB := e.dept("TplAnw A "), e.dept("TplAnw B ")
	deptA1, deptB1 := e.dept("TplAnw A1 "), e.dept("TplAnw B1 ")
	e.exec(`UPDATE departments SET parent_id = $2::uuid WHERE id = $1::uuid`, deptA1, deptA)
	e.exec(`UPDATE departments SET parent_id = $2::uuid WHERE id = $1::uuid`, deptB1, deptB)
	// Sieht Vorlagen überall, richtet Abgleiche nur in B (samt B1) ein.
	limited := e.user("tplanw-ltd", "viewer", false)
	e.grant(limited, permSyncView, "", true)
	e.grant(limited, permSyncEdit, deptB, true)
	e.grant(limited, permMCPReadExternal, "", true)
	admin := e.user("tplanw-adm", "admin", false)
	e.warm()
	lu, err := h.userByID(e.ctx, limited)
	e.must(err)
	au, err := h.userByID(e.ctx, admin)
	e.must(err)
	rl := withUser(httptest.NewRequest("POST", "/mcp", nil), lu)
	ra := withUser(httptest.NewRequest("POST", "/mcp", nil), au)

	tA := &syncTemplate{Name: "A", DepartmentID: &deptA}
	for dept, ok := range map[string]bool{deptA: true, deptA1: false, deptB: false, "": false} {
		if err := h.syncTemplateDeptForProfile(rl, tA, dept); (err == nil) != ok {
			t.Errorf("Vorlage A → Profil %q (begrenzt): %v", dept, err)
		}
		if err := h.syncTemplateDeptForProfile(ra, tA, dept); err != nil {
			t.Errorf("Vorlage A → Profil %q (Recht überall): %v", dept, err)
		}
	}
	for _, dept := range []string{deptA, deptB, ""} {
		if err := h.syncTemplateDeptForProfile(rl, &syncTemplate{Name: "global"}, dept); err != nil {
			t.Errorf("Vorlage für alle → Profil %q: %v", dept, err)
		}
	}

	// Gespeicherte Vorlagen in A und B und eine Verbindung (vor der Prüfung nie geöffnet).
	spec := `{"target_type":"ticket","source":{"table":"Meldungen","key_columns":["Nr"]},"maps":[{"field":"priority","column":"Prio","translate":{"Geheim":"high"}}]}`
	tid := e.id(`INSERT INTO sync_templates (name, department_id, payload, source) VALUES ($1, $2::uuid, $3::jsonb, 'ui') RETURNING id::text`,
		"zz-tplanw A "+e.sfx, deptA, spec)
	tidB := e.id(`INSERT INTO sync_templates (name, department_id, payload, source) VALUES ($1, $2::uuid, $3::jsonb, 'ui') RETURNING id::text`,
		"zz-tplanw B "+e.sfx, deptB, spec)
	conn := e.id(`INSERT INTO import_export_connections (direction, kind, name, config) VALUES ('import', 'mssql', $1, '{}'::jsonb) RETURNING id::text`,
		"zz-tplanw "+e.sfx)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM sync_profiles WHERE connection_id = $1::uuid`, conn)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_export_connections WHERE id = $1::uuid`, conn)
		_, _ = e.pool.Exec(bg, `DELETE FROM sync_templates WHERE id IN ($1::uuid, $2::uuid)`, tid, tidB)
	})
	opened := 0
	h.syncReaderHook = func(context.Context, string) (syncReader, extsync.Dialect, map[string]string, error) {
		opened++
		return nil, nil, nil, context.Canceled
	}
	profiles := func() int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM sync_profiles WHERE connection_id = $1::uuid`, conn).Scan(&n))
		return n
	}
	// Vorlage A → Profil in B (Recht „einrichten“ in B), Vorlage B → Profil in B1 (darunter).
	for _, c := range [][2]string{{tid, deptB}, {tidB, deptB1}} {
		tpl, dept := c[0], c[1]
		args, _ := json.Marshal(map[string]any{"name": "zz-tplanw " + e.sfx, "connection_id": conn, "department_id": dept, "template_id": tpl})
		if _, err := h.mcpSyncProfileDraft(rl, args); err == nil || !strings.Contains(err.Error(), "gehört einer Abteilung") {
			t.Errorf("MCP: Vorlage A in Profil %s angewendet: %v", dept, err)
		}
		form := url.Values{"name": {"zz-tplanw-ui " + e.sfx}, "connection_id": {conn}, "target_type": {"ticket"},
			"department_id": {dept}, "template": {syncTemplatePrefix + tpl}}
		req := httptest.NewRequest("POST", "/sync/new-web", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.SyncNewWeb(rec, withUser(req, lu))
		if loc, _ := url.QueryUnescape(rec.Header().Get("Location")); rec.Code != http.StatusSeeOther || !strings.Contains(loc, "err=") || !strings.Contains(loc, "gehört einer Abteilung") {
			t.Errorf("Formular: Vorlage A in Profil %s: %d %s", dept, rec.Code, loc)
		}
	}
	if opened != 0 || profiles() != 0 {
		t.Errorf("Fremddatenbank geöffnet (%d) oder Profil angelegt (%d)", opened, profiles())
	}
	// Gleiche Abteilung: Prüfung bestanden, erst danach wird die Verbindung geöffnet.
	args, _ := json.Marshal(map[string]any{"name": "zz-tplanw " + e.sfx, "connection_id": conn, "department_id": deptB, "template_id": tidB})
	if _, err := h.mcpSyncProfileDraft(rl, args); err == nil || strings.Contains(err.Error(), "gehört einer Abteilung") || opened == 0 {
		t.Errorf("MCP: Vorlage B in Profil B: %v (geöffnet %d)", err, opened)
	}
	// Ein Profil für alle Abteilungen aus einer Abteilungs-Vorlage: nur mit Recht überall.
	if err := h.syncTemplateDeptForProfile(rl, &syncTemplate{DepartmentID: &deptB}, ""); err == nil {
		t.Error("Profil für alle aus Vorlage B ohne Recht überall")
	}
}
