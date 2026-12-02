package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/extsync"
)

// KI-Zugang (MCP, 0.82.94) – Abgleich: Werte aus dem Fremdsystem nur mit
// mcp.read_external, keine Freigabe-Anfrage an angehaltenen Profilen. Mit
// Labor-Datenbank (PDH_TEST_DSN) und Attrappe der Fremddatenbank.

// Ohne mcp.read_external kommen Werte aus dem Fremdsystem auch über Umwege nicht
// hinaus: Vorschläge übernehmen (apply), danach sync_profile; Vorlage aus dem Profil,
// danach sync_template_get.
func TestMCPSyncHidesForeignValuesWithoutReadExternal(t *testing.T) {
	e := newMCPSyncEnv(t)
	ctx := context.Background()
	sfx := time.Now().Format("150405.000000")
	tplName := "zz-tpl-hide " + sfx
	t.Cleanup(func() {
		_, _ = e.h.db.Exec(context.Background(), `DELETE FROM sync_templates WHERE name = $1`, tplName)
	})
	m := e.obj("sync_profile_draft", map[string]any{"name": "zz-mcp-hide " + sfx, "connection_id": e.connID, "spec": mcpSyncSpec()})
	id := m["profile_id"].(string)
	// Übersetzungen schlägt nur vor, wer Werte der Fremddatenbank lesen darf.
	e.obj("sync_propose_maps", map[string]any{"profile_id": id, "apply": true})
	e.h.hasPermHook = func(_ *http.Request, p string) bool { return p != permMCPReadExternal }
	maps, _ := e.h.syncStore().ListMaps(ctx, id)
	translated := 0
	for _, mp := range maps {
		translated += len(mp.Translate)
	}
	if translated == 0 {
		t.Fatalf("Vorschläge ohne Übersetzung übernommen – Test greift nicht: %+v", maps)
	}
	// Störungsregel mit einem Wert aus der Quelle.
	rule := extsync.RowRule{Any: []extsync.RuleGroup{{All: []extsync.RuleCond{{Column: "Zustand", Op: extsync.RuleIn, Values: []string{"offen"}}}}}}
	rb, _ := json.Marshal(rule)
	// Codex Runde 2, Befund c2: Lese-Filter mit Vergleichswert und frühere Läufe mit
	// Fehlertexten aus dem Fremdsystem.
	// Kommentar-Regel mit einem Wert aus der Kommentartabelle (0.82.101).
	crb, _ := json.Marshal([]extsync.CommentRule{{Target: extsync.CommentToAction, Rule: extsync.RowRule{Any: []extsync.RuleGroup{{All: []extsync.RuleCond{{Column: "Art", Op: extsync.RuleIn, Values: []string{"GeheimArt"}}}}}}}})
	if _, err := e.h.db.Exec(ctx, `UPDATE sync_profiles SET row_target_rule = $2::jsonb, filter_sql = $3,
		comment_table = '{"Schema":"dbo","Table":"MeldungKommentare","FKColumn":"MeldungNr","TextColumn":"Text"}'::jsonb,
		comment_rules = $4::jsonb WHERE id = $1::uuid`,
		id, string(rb), "Titel <> 'GeheimFilter'", string(crb)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.db.Exec(ctx, `INSERT INTO sync_runs (profile_id, direction, finished_at, n_failed, skipped_reason, errors) VALUES
		($1::uuid, 'herein', now(), 0, 'Ungültiger Wert ''GeheimLauf'' in Spalte Titel', '[]'::jsonb),
		($1::uuid, 'herein', now() - interval '1 minute', 1, '', '[{"ForeignKey":"[\"GeheimNr\"]","Field":"title","Message":"Wert GeheimZelle zu lang"}]'::jsonb)`, id); err != nil {
		t.Fatal(err)
	}
	secrets := []string{"hoch", "offen", "GeheimFilter", "GeheimLauf", "GeheimNr", "GeheimZelle", "GeheimArt"}
	leaks := func(out string) bool {
		for _, s := range secrets {
			if strings.Contains(out, s) {
				return true
			}
		}
		return false
	}
	out, isErr := e.call("sync_profile", map[string]any{"id": id})
	if isErr || leaks(out) || !strings.Contains(out, `"values_hidden"`) || !strings.Contains(out, `"filter_sql_set":true`) || !strings.Contains(out, `"error_count":1`) {
		t.Errorf("sync_profile ohne mcp.read_external: %s", out)
	}
	if out, isErr := e.call("sync_profiles", nil); isErr || leaks(out) || !strings.Contains(out, id) {
		t.Errorf("sync_profiles ohne mcp.read_external: %s", out)
	}
	m = e.obj("sync_template_save", map[string]any{"name": tplName, "profile_id": id})
	tid := m["template_id"].(string)
	out, isErr = e.call("sync_template_get", map[string]any{"id": tid})
	if isErr || leaks(out) || !strings.Contains(out, `"values_hidden"`) || !strings.Contains(out, `"filter_sql_set":true`) {
		t.Errorf("sync_template_get ohne mcp.read_external: %s", out)
	}
	// Mit dem Recht: Werte sichtbar.
	e.h.hasPermHook = func(*http.Request, string) bool { return true }
	out, _ = e.call("sync_profile", map[string]any{"id": id})
	for _, want := range []string{"hoch", "GeheimFilter", "GeheimLauf", "GeheimZelle", "GeheimArt", `"comment_rules"`} {
		if !strings.Contains(out, want) {
			t.Errorf("sync_profile mit mcp.read_external ohne %s: %s", want, out)
		}
	}
	if out, _ := e.call("sync_template_get", map[string]any{"id": tid}); !strings.Contains(out, "GeheimFilter") || !strings.Contains(out, "GeheimArt") {
		t.Errorf("sync_template_get mit mcp.read_external: %s", out)
	}
}

// Codex Runde 2, Befund c1: Ohne mcp.read_external öffnet kein Abgleich-Werkzeug die
// Fremddatenbank – auch nicht, wenn es (an der Sichtbarkeit vorbei) direkt aufgerufen
// wird; abgelehnt wird vor dem Öffnen der Verbindung.
func TestMCPSyncExternalToolsNeedReadExternal(t *testing.T) {
	e := newMCPSyncEnv(t)
	sfx := time.Now().Format("150405.000000")
	m := e.obj("sync_profile_draft", map[string]any{"name": "zz-mcp-ext " + sfx, "connection_id": e.connID, "spec": mcpSyncSpec()})
	id := m["profile_id"].(string)
	e.obj("sync_test_dry", map[string]any{"profile_id": id}) // getestet – Freigabe-Anfrage wäre möglich

	e.h.hasPermHook = func(_ *http.Request, p string) bool { return p != permMCPReadExternal }
	opened := 0
	inner, innerF := e.h.syncReaderHook, e.h.syncForeignHook
	e.h.syncReaderHook = func(ctx context.Context, cid string) (syncReader, extsync.Dialect, map[string]string, error) {
		opened++
		return inner(ctx, cid)
	}
	e.h.syncForeignHook = func(ctx context.Context, cid string) (extsync.Foreign, extsync.Dialect, map[string]string, error) {
		opened++
		return innerF(ctx, cid)
	}
	mcpSyncDryGate.mu.Lock()
	delete(mcpSyncDryGate.last, id)
	mcpSyncDryGate.mu.Unlock()
	calls := []struct {
		tool string
		args map[string]any
	}{
		{"sync_profile_draft", map[string]any{"name": "zz-mcp-ext2 " + sfx, "connection_id": e.connID, "spec": mcpSyncSpec()}},
		{"sync_profile_draft", map[string]any{"profile_id": id, "spec": mcpSyncSpec()}},
		{"sync_propose_maps", map[string]any{"profile_id": id}},
		{"sync_test_dry", map[string]any{"profile_id": id}},
		{"sync_test_write", map[string]any{"profile_id": id}},
		{mcpToolSyncRequestArm, map[string]any{"profile_id": id}},
	}
	for _, c := range calls {
		out, isErr := e.call(c.tool, c.args)
		if !isErr || !strings.Contains(out, "mcp.read_external") {
			t.Errorf("%s ohne mcp.read_external: %s", c.tool, out)
		}
	}
	if opened != 0 {
		t.Errorf("Fremddatenbank ohne mcp.read_external geöffnet: %d", opened)
	}
	// Lesen bleibt ohne das Recht erlaubt (es liest nur die Einstellungen der
	// Verbindung im PDH, z. B. „Schreiben erlaubt“ und die Zugangsdaten zum Schwärzen).
	for _, tool := range []string{"sync_profiles", "sync_profile"} {
		if out, isErr := e.call(tool, map[string]any{"id": id}); isErr {
			t.Errorf("%s ohne mcp.read_external: %s", tool, out)
		}
	}
}

// Codex Runde 2, Befund c3: Zugangsdaten werden vor der JSON-Kodierung geschwärzt –
// auch Kennwörter mit Anführungszeichen, Backslash, Zeilenumbruch oder „<“, die die
// Kodierung maskiert.
func TestMCPSyncOutRedactsBeforeEncoding(t *testing.T) {
	const pw = "ab\"c\\d\ne<f>&g"
	cfg := map[string]string{"password": pw, "host": "db.example"}
	h := &Handler{syncReaderHook: func(context.Context, string) (syncReader, extsync.Dialect, map[string]string, error) {
		return nil, nil, cfg, nil
	}}
	ctx := context.Background()
	v := map[string]any{"error": "Anmeldung mit " + pw + " fehlgeschlagen",
		"rows": []any{map[string]any{"Spalte " + pw: pw}}, "n": 3}
	out, err := h.mcpSyncOut(ctx, "c1", v, nil)
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := json.Marshal(pw)
	for _, frag := range []string{pw, string(enc[1 : len(enc)-1]), `ab\"c`, "e<f>", `e<f`, "&g", `&g`} {
		if strings.Contains(out, frag) {
			t.Errorf("Kennwort-Teil %q in %s", frag, out)
		}
	}
	if !strings.Contains(out, redacted) || !strings.Contains(out, `"n":3`) {
		t.Errorf("geschwärzte Ausgabe: %s", out)
	}
	if _, err := h.mcpSyncOut(ctx, "c1", nil, errors.New("Login "+pw)); err == nil || strings.Contains(err.Error(), pw) || strings.Contains(err.Error(), "e<f>") {
		t.Errorf("Fehler: %v", err)
	}
}

// Angehaltene Profile: der KI-Zugang fragt keinen Wiederanlauf an, und der Schritt
// Test zeigt keinen Knopf „Prüfen und scharf schalten“.
func TestMCPSyncRequestArmRejectsHalted(t *testing.T) {
	e := newMCPSyncEnv(t)
	ctx := context.Background()
	m := e.obj("sync_profile_draft", map[string]any{"name": "zz-mcp-halt " + time.Now().Format("150405.000000"), "connection_id": e.connID, "spec": mcpSyncSpec()})
	id := m["profile_id"].(string)
	e.obj("sync_test_dry", map[string]any{"profile_id": id})
	e.obj(mcpToolSyncRequestArm, map[string]any{"profile_id": id}) // Anfrage, solange getestet
	if err := e.h.syncStore().SetState(ctx, id, extsync.StateHalted, "zu viele neue Meldungen"); err != nil {
		t.Fatal(err)
	}
	if out, isErr := e.call(mcpToolSyncRequestArm, map[string]any{"profile_id": id}); !isErr || !strings.Contains(out, "angehalten") {
		t.Errorf("Freigabe-Anfrage an angehaltenem Profil: %s", out)
	}
	p, _ := e.h.syncStore().GetProfile(ctx, id)
	if reqs := e.h.syncArmRequests(ctx, p); len(reqs) != 0 {
		t.Errorf("Anfragen an angehaltenem Profil angezeigt: %v", reqs)
	}
	d := e.h.syncProfileData(httptest.NewRequest("GET", "/sync/"+id+"?tab=test", nil), p, "test")
	if html := renderPage(t, e.h.tmpl, "sync_profile", d); strings.Contains(html, "/sync/"+id+"/arm-web") {
		t.Error("Knopf „Prüfen und scharf schalten“ an angehaltenem Profil")
	}
}

// Codex Runde 1, Befunde 1 und 2 (ohne mcp.read_external keine Werte aus
// sync_propose_maps, sync_test_dry, sync_test_write): seit Runde 2 (Befund c1) sind
// diese Werkzeuge ohne das Recht ganz gesperrt – siehe
// TestMCPSyncExternalToolsNeedReadExternal.

// Codex Runde 1, Befund 3: Vorlage aus einem Profil nur mit „Abgleich einrichten“ am
// Profil (Ansehen genügt nicht).
func TestMCPSyncTemplateFromProfileNeedsEdit(t *testing.T) {
	e := newMCPSyncEnv(t)
	sfx := time.Now().Format("150405.000000")
	m := e.obj("sync_profile_draft", map[string]any{"name": "zz-mcp-tpled " + sfx, "connection_id": e.connID, "spec": mcpSyncSpec()})
	id := m["profile_id"].(string)
	t.Cleanup(func() {
		_, _ = e.h.db.Exec(context.Background(), `DELETE FROM sync_templates WHERE name = $1`, "zz-tpl-ed "+sfx)
	})
	e.h.hasPermHook = func(_ *http.Request, p string) bool { return p != permSyncEdit }
	r := httptest.NewRequest("POST", "/mcp", nil)
	if _, err := e.h.mcpSyncTemplateSave(r, json.RawMessage(`{"name":"zz-tpl-ed `+sfx+`","profile_id":"`+id+`"}`)); err == nil {
		t.Error("Vorlage aus dem Profil nur mit sync.view gespeichert")
	}
	var n int
	_ = e.h.db.QueryRow(context.Background(), `SELECT count(*) FROM sync_templates WHERE name = $1`, "zz-tpl-ed "+sfx).Scan(&n)
	if n != 0 {
		t.Errorf("Vorlagen: %d", n)
	}
}

// Codex Runde 1, Befund 4: Zustand prüfen und speichern in einer Transaktion – ist das
// Profil zwischen Vorprüfung und Speichern scharf geworden, bleibt alles, wie es ist.
func TestMCPSyncDraftNeverChangesArmedProfile(t *testing.T) {
	e := newMCPSyncEnv(t)
	ctx := context.Background()
	m := e.obj("sync_profile_draft", map[string]any{"name": "zz-mcp-race " + time.Now().Format("150405.000000"), "connection_id": e.connID, "spec": mcpSyncSpec()})
	id := m["profile_id"].(string)
	before, _ := e.h.syncStore().GetProfile(ctx, id) // Stand der Vorprüfung (Entwurf)
	syncMark(t, e.h, id, true, true)
	if err := e.h.syncStore().Arm(ctx, id, time.Now()); err != nil {
		t.Fatal(err)
	}
	spec := mcpSyncSpec()
	spec["maps"] = []any{map[string]any{"field": "title", "column": "Titel"}, map[string]any{"field": "priority", "column": "Prio"}}
	tpl, err := extsync.ParseTemplate([]byte(mcpMust(json.Marshal(spec))))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/mcp", nil)
	_, err = e.h.syncApplyTemplateWith(ctx, r, before, tpl, syncApplyOpts{DenyStates: []string{extsync.StateArmed, extsync.StateHalted}, DraftNote: "KI"})
	if !errors.Is(err, extsync.ErrStateConflict) {
		t.Errorf("Vorlage an scharfem Profil: %v", err)
	}
	// Vorschläge übernehmen nur an einem Entwurf (unter Zeilensperre geprüft).
	if err := e.h.syncStore().WriteProfile(ctx, extsync.ProfileWrite{ProfileID: id, SetMaps: true,
		Maps: []extsync.FieldMap{{PDHField: "title", ForeignColumn: "Titel", Direction: extsync.DirIn}}, RequireState: extsync.StateDraft}); !errors.Is(err, extsync.ErrStateConflict) {
		t.Errorf("Zuordnung an scharfem Profil: %v", err)
	}
	p, _ := e.h.syncStore().GetProfile(ctx, id)
	maps, _ := e.h.syncStore().ListMaps(ctx, id)
	if p.State != extsync.StateArmed || len(maps) != 1 {
		t.Errorf("scharfes Profil verändert: %s, %d Zuordnungen", p.State, len(maps))
	}
}

// Codex Runde 1, Befund 5: Anwenden einer Vorlage ist alles oder nichts – scheitert der
// letzte Schritt (Listeneintrag), bleiben Profil und Zuordnung alt; ein neues Profil
// entsteht gar nicht erst.
func TestSyncWriteProfileAllOrNothing(t *testing.T) {
	e := newMCPSyncEnv(t)
	ctx := context.Background()
	sfx := time.Now().Format("150405.000000")
	m := e.obj("sync_profile_draft", map[string]any{"name": "zz-mcp-atom " + sfx, "connection_id": e.connID, "spec": mcpSyncSpec()})
	id := m["profile_id"].(string)
	store := e.h.syncStore()
	p, _ := store.GetProfile(ctx, id)
	p.Name = "zz-mcp-atom-neu " + sfx
	p.FilterSQL = "Nr > 5"
	bad := []extsync.EntryWrite{{Kind: extsync.KindCategory, ForeignKey: "gibt-es-nicht", TargetID: "11111111-1111-4111-8111-111111111111", Exists: true}}
	err := store.WriteProfile(ctx, extsync.ProfileWrite{Profile: p, SetMaps: true,
		Maps:    []extsync.FieldMap{{PDHField: "title", ForeignColumn: "Titel"}, {PDHField: "priority", ForeignColumn: "Prio", Position: 1}},
		Entries: bad, DraftNote: "x"})
	if !errors.Is(err, extsync.ErrEntryChanged) {
		t.Fatalf("Fehler im letzten Schritt: %v", err)
	}
	q, _ := store.GetProfile(ctx, id)
	maps, _ := store.ListMaps(ctx, id)
	if q.Name != "zz-mcp-atom "+sfx || q.FilterSQL != "" || len(maps) != 1 {
		t.Errorf("halb gespeichert: %q %q %d Zuordnungen", q.Name, q.FilterSQL, len(maps))
	}
	// Neues Profil: nichts angelegt, Kennung bleibt leer.
	np := &extsync.Profile{Name: "zz-mcp-atom-neu2 " + sfx, ConnectionID: e.connID, TargetType: "ticket", SourceTable: "Meldungen", KeyColumns: []string{"Nr"}}
	if err := store.WriteProfile(ctx, extsync.ProfileWrite{Profile: np, Entries: bad}); !errors.Is(err, extsync.ErrEntryChanged) || np.ID != "" {
		t.Errorf("neues Profil: %v %q", err, np.ID)
	}
	var n int
	_ = e.h.db.QueryRow(ctx, `SELECT count(*) FROM sync_profiles WHERE name = $1`, np.Name).Scan(&n)
	if n != 0 {
		t.Errorf("neues Profil trotz Fehler angelegt: %d", n)
	}
}
