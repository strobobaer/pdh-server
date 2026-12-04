package web

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/extsync"
)

// KI-Zugang (MCP, 0.82.94) – Werkzeuge des Abgleichs. Mit Labor-Datenbank
// (PDH_TEST_DSN) und Attrappe der Fremddatenbank (syncOpsHandler).

// Entscheidung 1 des Anwenders: Scharf schaltet ein Mensch im PDH. Store.Arm darf
// nur aus sync_ops.go (SyncArmWeb mit Bestätigungsseite) aufgerufen werden.
func TestMCPSyncNeverArms(t *testing.T) {
	armCall := regexp.MustCompile(`\.Arm\b`)
	root := filepath.Join("..", "..")
	var found []string
	for _, dir := range []string{"internal", "cmd", "pkg"} {
		_ = filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			for _, line := range strings.Split(string(b), "\n") {
				code := strings.TrimSpace(line)
				if strings.HasPrefix(code, "//") || strings.HasPrefix(code, "func (s *Store) Arm(") {
					continue
				}
				if armCall.MatchString(code) {
					found = append(found, filepath.ToSlash(path))
				}
			}
			return nil
		})
	}
	if len(found) == 0 {
		t.Fatal("Store.Arm wird nirgends aufgerufen – Wächter prüft nichts mehr")
	}
	for _, f := range found {
		if !strings.HasSuffix(f, "internal/web/sync_ops.go") {
			t.Errorf("Store.Arm außerhalb von sync_ops.go: %s", f)
		}
	}
	for _, n := range mcpToolNames() {
		if strings.Contains(n, "arm") && n != mcpToolSyncRequestArm {
			t.Errorf("Werkzeug %s klingt nach Scharfschalten", n)
		}
	}
}

func TestMCPSyncRegistry(t *testing.T) {
	read := []string{"sync_profiles", "sync_profile", "sync_template_list", "sync_template_get"}
	write := []string{"sync_template_save", "sync_map_propose", "sync_profile_draft", "sync_propose_maps", "sync_test_dry", "sync_test_write", mcpToolSyncRequestArm}
	for _, n := range read {
		tl, ok := mcpLookup(n)
		if !ok || !tl.ReadOnly || tl.Write || tl.Needs == nil {
			t.Errorf("%s: %+v", n, tl)
		}
	}
	for _, n := range write {
		tl, ok := mcpLookup(n)
		if !ok || !tl.Write || tl.Needs == nil {
			t.Errorf("%s: %+v", n, tl)
		}
	}
	// Entscheidung 3: bei Auslösern startet der KI-Zugang nie selbst einen Schreibversuch –
	// es gibt deshalb auch keinen Schalter, der so klingt.
	if tl, _ := mcpLookup("sync_test_write"); strings.Contains(mcpMust(json.Marshal(tl.Schema)), "confirm") {
		t.Errorf("sync_test_write bietet einen Bestätigungs-Schalter an: %v", tl.Schema)
	}
	// Nur-lesen-Schlüssel sieht keine schreibenden Abgleich-Werkzeuge; ohne sync.view keine.
	h := &Handler{hasPermHook: mcpPermHook(permMCPWrite, permSyncView, permSyncEdit)}
	l := mcpListNames(h, mcpToken{ID: "t", Scope: mcpScopeRead})
	if l["sync_profiles"] == nil || l["sync_profile_draft"] != nil {
		t.Errorf("Nur-lesen-Schlüssel: %v", mcpKeys(l))
	}
	// Codex Runde 2, Befund c1: Werkzeuge, die die Fremddatenbank öffnen, nur mit
	// mcp.read_external; Lesen und Vorlage speichern (öffnet sie nicht) auch ohne.
	external := []string{"sync_profile_draft", "sync_propose_maps", "sync_test_dry", "sync_test_write", mcpToolSyncRequestArm}
	l = mcpListNames(h, mcpToken{ID: "t", Scope: mcpScopeWrite})
	for _, n := range external {
		if tl, _ := mcpLookup(n); tl.rateClass() != mcpRateExternal || !tl.audited() {
			t.Errorf("%s: Takt %s", n, tl.rateClass())
		}
		if l[n] != nil {
			t.Errorf("%s ohne mcp.read_external sichtbar", n)
		}
	}
	for _, n := range []string{"sync_profiles", "sync_profile", "sync_template_list", "sync_template_get", "sync_template_save", "sync_map_propose"} {
		if l[n] == nil {
			t.Errorf("%s ohne mcp.read_external unsichtbar", n)
		}
	}
	h = &Handler{hasPermHook: mcpPermHook(permMCPWrite, permSyncView, permSyncEdit, permMCPReadExternal)}
	if l = mcpListNames(h, mcpToken{ID: "t", Scope: mcpScopeWrite}); l["sync_profile_draft"] == nil || l[mcpToolSyncRequestArm] == nil {
		t.Errorf("Schreib-Schlüssel: %v", mcpKeys(l))
	}
	h = &Handler{hasPermHook: mcpPermHook(permMCPWrite, permSyncView)}
	if l = mcpListNames(h, mcpToken{ID: "t", Scope: mcpScopeWrite}); l["sync_profiles"] == nil || l["sync_profile_draft"] != nil {
		t.Errorf("ohne sync.edit: %v", mcpKeys(l))
	}
	h = &Handler{hasPermHook: mcpPermHook(permMCPWrite)}
	if l = mcpListNames(h, mcpToken{ID: "t", Scope: mcpScopeWrite}); l["sync_profiles"] != nil {
		t.Errorf("ohne sync.view: %v", mcpKeys(l))
	}
}

func TestMCPSyncAuditArgs(t *testing.T) {
	out := string(mcpSyncAuditArgs(json.RawMessage(`{"name":"N","spec":{"target_type":"ticket","source":{"table":"Meldungen","key_columns":["Nr"]},
		"maps":[{"field":"priority","column":"P","translate":{"Kunde Geheim":"high"}}],"map_entries":[{"kind":"asset","foreign_key":"Presse Geheim"}]}}`)))
	if strings.Contains(out, "Geheim") || !strings.Contains(out, "1 Zuordnungen") || !strings.Contains(out, `"name":"(Text, 1 Zeichen)"`) || strings.Contains(out, "Meldungen") {
		t.Errorf("Protokoll: %s", out)
	}
}

// mcpSyncEnv: Handler mit Attrappe, Schlüssel „lesen und schreiben“ und Aufrufer.
type mcpSyncEnv struct {
	t      *testing.T
	h      *Handler
	connID string
	ff     *fakeSyncForeign
	write  *bool
}

func newMCPSyncEnv(t *testing.T, triggers ...string) *mcpSyncEnv {
	t.Helper()
	allow := true
	h, connID, ff := syncOpsHandler(t, &allow, triggers...)
	// Aufbau und Zeilen aus derselben Attrappe (Vorschläge lesen Werte der Spalten).
	readerHook := h.syncReaderHook
	h.syncReaderHook = func(ctx context.Context, id string) (syncReader, extsync.Dialect, map[string]string, error) {
		_, d, cfg, err := readerHook(ctx, id)
		return &fakeSyncReader{tables: ff.tables, rows: ff.rows}, d, cfg, err
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = h.db.Exec(bg, `DELETE FROM mcp_calls WHERE tool LIKE 'sync_%' AND user_id IS NULL AND created_at > now() - interval '1 hour'`)
		_, _ = h.db.Exec(bg, `DELETE FROM sync_profiles WHERE connection_id = $1::uuid`, connID)
	})
	return &mcpSyncEnv{t: t, h: h, connID: connID, ff: ff, write: &allow}
}

// call ruft ein Werkzeug wie über MCP auf; isErr = Werkzeugfehler.
func (e *mcpSyncEnv) call(tool string, args map[string]any) (string, bool) {
	e.t.Helper()
	tl, ok := mcpLookup(tool)
	if !ok {
		e.t.Fatalf("Werkzeug %s fehlt", tool)
	}
	b, _ := json.Marshal(args)
	// Ohne Schlüssel-Zeile (token_id bleibt leer); der Takt gilt hier nicht.
	mcpRate.mu.Lock()
	for _, k := range []string{"", "w:", "x:"} {
		delete(mcpRate.win, k)
	}
	mcpRate.mu.Unlock()
	return e.h.mcpCallTool(httptest.NewRequest("POST", "/mcp", nil), mcpToken{Scope: mcpScopeWrite, Prefix: "pdhmcp_TEST"}, tl, b)
}

func (e *mcpSyncEnv) obj(tool string, args map[string]any) map[string]any {
	e.t.Helper()
	out, isErr := e.call(tool, args)
	if isErr {
		e.t.Fatalf("%s: %s", tool, out)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		e.t.Fatalf("%s: keine JSON-Antwort: %s", tool, out)
	}
	return m
}

func mcpSyncSpec() map[string]any {
	return map[string]any{"target_type": "ticket",
		"source": map[string]any{"table": "meldungen", "key_columns": []any{"nr"}, "change_kind": "rowversion", "change_column": "RV"},
		"maps":   []any{map[string]any{"field": "title", "column": "Titel"}},
	}
}

func TestMCPSyncDraftProposeAndTests(t *testing.T) {
	e := newMCPSyncEnv(t)
	ctx := context.Background()
	sfx := time.Now().Format("150405.000000")

	// Neues Profil aus Angaben: gleiche Prüfungen wie die Formulare.
	bad := mcpSyncSpec()
	bad["maps"] = []any{map[string]any{"field": "title", "column": "Nr", "direction": "beides"}}
	if out, isErr := e.call("sync_profile_draft", map[string]any{"name": "zz-mcp " + sfx, "connection_id": e.connID, "spec": bad}); !isErr || !strings.Contains(out, "Schlüsselspalte") {
		t.Errorf("Zurückschreiben in den Schlüssel angenommen: %s", out)
	}
	var n int
	e.h.db.QueryRow(ctx, `SELECT count(*) FROM sync_profiles WHERE connection_id = $1::uuid`, e.connID).Scan(&n)
	if n != 0 {
		t.Fatalf("abgelehnter Entwurf hat ein Profil hinterlassen: %d", n)
	}
	m := e.obj("sync_profile_draft", map[string]any{"name": "zz-mcp " + sfx, "connection_id": e.connID, "spec": mcpSyncSpec()})
	id, _ := m["profile_id"].(string)
	p, err := e.h.syncStore().GetProfile(ctx, id)
	if err != nil || p.State != extsync.StateDraft || p.SourceTable != "Meldungen" || p.KeyColumns[0] != "Nr" || !strings.Contains(p.StateNote, "KI-Zugang") {
		t.Fatalf("Entwurf: %+v %v", p, err)
	}

	// Vorschläge ohne Speichern, dann übernehmen.
	m = e.obj("sync_propose_maps", map[string]any{"profile_id": id})
	b, _ := json.Marshal(m["maps"])
	if !strings.Contains(string(b), `"column":"Prio","direction":"herein","exact":true,"field":"priority"`) || !strings.Contains(string(b), `"translate":{"hoch":"high"}`) ||
		!strings.Contains(string(b), `"translate":{"offen":"open"}`) {
		t.Errorf("Vorschläge: %s", b)
	}
	if maps, _ := e.h.syncStore().ListMaps(ctx, id); len(maps) != 1 {
		t.Errorf("ohne apply gespeichert: %+v", maps)
	}
	m = e.obj("sync_propose_maps", map[string]any{"profile_id": id, "apply": true})
	if maps, _ := e.h.syncStore().ListMaps(ctx, id); len(maps) < 3 || m["applied"] != true {
		t.Errorf("übernommen: %+v %v", maps, m)
	}

	// Trockenlauf: zählt, hält fest, höchstens einmal je 5 Minuten.
	m = e.obj("sync_test_dry", map[string]any{"profile_id": id})
	if m["passed"] != true || m["state"] != extsync.StateTested || m["previews"] == nil {
		t.Errorf("Trockenlauf: %v", m)
	}
	if out, isErr := e.call("sync_test_dry", map[string]any{"profile_id": id}); !isErr || !strings.Contains(out, "5 Minuten") {
		t.Errorf("zweiter Trockenlauf: %s", out)
	}
	if e.ff.execs != 0 {
		t.Errorf("Trockenlauf hat geschrieben: %d", e.ff.execs)
	}
	// Schreibt nichts hinaus: Stufe 2 entfällt.
	if out, isErr := e.call("sync_test_write", map[string]any{"profile_id": id}); !isErr || !strings.Contains(out, "entfällt") {
		t.Errorf("Schreibversuch ohne Hinaus: %s", out)
	}

	// Freigabe-Anfrage: rechnet, benachrichtigt, schaltet nie scharf.
	m = e.obj(mcpToolSyncRequestArm, map[string]any{"profile_id": id})
	if m["armed"] != false || m["requested"] != true || !strings.HasSuffix(m["link"].(string), "?tab=test#arm") || m["confirmation"] == nil {
		t.Errorf("Freigabe-Anfrage: %v", m)
	}
	if p, _ = e.h.syncStore().GetProfile(ctx, id); p.State != extsync.StateTested || p.NotifyFrom != nil {
		t.Errorf("Profil nach der Anfrage: %s %v", p.State, p.NotifyFrom)
	}
	if reqs := e.h.syncArmRequests(ctx, p); len(reqs) != 1 {
		t.Errorf("Anfrage nicht vermerkt: %v", reqs)
	}
	m = e.obj(mcpToolSyncRequestArm, map[string]any{"profile_id": id})
	if m["already_requested_at"] == nil {
		t.Errorf("wiederholte Anfrage benachrichtigt erneut: %v", m)
	}
	// Schritt Test zeigt die Anfrage mit Knopf zur Bestätigungsseite.
	d := e.h.syncProfileData(httptest.NewRequest("GET", "/sync/"+id+"?tab=test", nil), p, "test")
	html := renderPage(t, e.h.tmpl, "sync_profile", d)
	if !strings.Contains(html, `id="arm"`) || !strings.Contains(html, "Freigabe angefragt") || !strings.Contains(html, "/sync/"+id+"/arm-web") {
		t.Error("Hinweis auf die Freigabe-Anfrage fehlt im Schritt Test")
	}

	// Scharfes Profil: kein Werkzeug ändert oder testet es.
	if err := e.h.syncStore().Arm(ctx, id, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"sync_profile_draft", "sync_test_dry", "sync_test_write"} {
		args := map[string]any{"profile_id": id, "spec": mcpSyncSpec()}
		if out, isErr := e.call(tool, args); !isErr || !strings.Contains(out, "scharf") {
			t.Errorf("%s an scharfem Profil: %s", tool, out)
		}
	}
	if out, isErr := e.call("sync_propose_maps", map[string]any{"profile_id": id, "apply": true}); !isErr || !strings.Contains(out, "scharf") {
		t.Errorf("Vorschläge übernehmen an scharfem Profil: %s", out)
	}
	if p, _ = e.h.syncStore().GetProfile(ctx, id); p.State != extsync.StateArmed {
		t.Errorf("scharfes Profil verändert: %s", p.State)
	}

	// Lesen: Liste und Einzelansicht.
	out, isErr := e.call("sync_profiles", nil)
	if isErr || !strings.Contains(out, id) {
		t.Errorf("sync_profiles: %s", out)
	}
	m = e.obj("sync_profile", map[string]any{"id": id})
	if m["state"] != extsync.StateArmed || m["maps"] == nil || strings.Contains(mcpMust(json.Marshal(m)), "pw") && strings.Contains(mcpMust(json.Marshal(m)), `"password"`) {
		t.Errorf("sync_profile: %v", m)
	}
}

func mcpMust(b []byte, _ error) string { return string(b) }

func TestMCPSyncTestWriteTriggersOnlyLink(t *testing.T) {
	e := newMCPSyncEnv(t, "trg_Meldungen")
	ctx := context.Background()
	spec := mcpSyncSpec()
	spec["maps"] = []any{map[string]any{"field": "title", "column": "Titel", "direction": "beides"}}
	m := e.obj("sync_profile_draft", map[string]any{"name": "zz-mcp-trg " + time.Now().Format("150405.000000"), "connection_id": e.connID, "spec": spec})
	id := m["profile_id"].(string)
	m = e.obj("sync_test_write", map[string]any{"profile_id": id})
	if m["ran"] != false || !strings.Contains(mcpMust(json.Marshal(m["triggers"])), "trg_Meldungen") || m["link"] != "/sync/"+id+"?tab=test" {
		t.Errorf("Schreibversuch mit Auslösern: %v", m)
	}
	if e.ff.execs != 0 {
		t.Errorf("trotz Auslösern geschrieben: %d", e.ff.execs)
	}
	if p, _ := e.h.syncStore().GetProfile(ctx, id); p.TestWriteAt != nil {
		t.Error("Schreibversuch vermerkt, obwohl nichts lief")
	}
	// Schreiben an der Verbindung aus: Hinaus-Zuordnung wird schon beim Entwurf abgelehnt.
	*e.write = false
	if out, isErr := e.call("sync_profile_draft", map[string]any{"profile_id": id, "spec": spec}); !isErr || !strings.Contains(out, "nicht erlaubt") {
		t.Errorf("Hinaus ohne „Schreiben erlaubt“: %s", out)
	}
}

func TestMCPSyncTemplatesAndUI(t *testing.T) {
	e := newMCPSyncEnv(t)
	ctx := context.Background()
	sfx := time.Now().Format("150405.000000")
	t.Cleanup(func() {
		_, _ = e.h.db.Exec(context.Background(), `DELETE FROM sync_templates WHERE name LIKE 'zz-tpl %' || $1`, sfx)
	})
	spec := mcpSyncSpec()
	spec["maps"] = []any{map[string]any{"field": "title", "column": "Titel"},
		map[string]any{"field": "priority", "column": "Prio", "translate": map[string]any{"hoch": "high"}}}
	m := e.obj("sync_template_save", map[string]any{"name": "zz-tpl A " + sfx, "template": spec})
	tid := m["template_id"].(string)
	if out, isErr := e.call("sync_template_save", map[string]any{"name": "zz-tpl A " + sfx, "template": spec}); !isErr || !strings.Contains(out, "gibt es") {
		t.Errorf("gleicher Name überschrieben: %s", out)
	}
	m = e.obj("sync_template_save", map[string]any{"name": "zz-tpl A " + sfx, "template_id": tid, "template": spec})
	if m["version"] != float64(2) {
		t.Errorf("Fassung: %v", m)
	}
	out, _ := e.call("sync_template_list", nil)
	if !strings.Contains(out, tid) {
		t.Errorf("Liste: %s", out)
	}
	m = e.obj("sync_template_get", map[string]any{"id": tid})
	if !strings.Contains(mcpMust(json.Marshal(m["payload"])), `"translate":{"hoch":"high"}`) {
		t.Errorf("Inhalt: %v", m)
	}

	// Aus Vorlage im PDH anlegen (Formular „Neues Profil“).
	loc := syncLocation(t, syncDo(e.h.SyncNewWeb, "POST", "/sync/new-web", "", url.Values{
		"name": {"zz-mcp-ui " + sfx}, "connection_id": {e.connID}, "target_type": {"ticket"}, "template": {syncTemplatePrefix + tid}}, false))
	if !strings.Contains(loc, "aus der Vorlage") || !strings.Contains(loc, "tab=maps") {
		t.Fatalf("Aus Vorlage: %s", loc)
	}
	uid := strings.SplitN(strings.TrimPrefix(loc, "/sync/"), "?", 2)[0]
	maps, _ := e.h.syncStore().ListMaps(ctx, uid)
	if len(maps) != 2 || maps[1].Translate["hoch"] != "high" {
		t.Errorf("Zuordnungen aus der Vorlage: %+v", maps)
	}
	// Unbekannte Vorlage legt nichts an.
	if loc = syncLocation(t, syncDo(e.h.SyncNewWeb, "POST", "/sync/new-web", "", url.Values{
		"name": {"zz-mcp-ui2 " + sfx}, "connection_id": {e.connID}, "target_type": {"ticket"},
		"template": {syncTemplatePrefix + "11111111-1111-4111-8111-111111111111"}}, false)); !strings.Contains(loc, "err=") {
		t.Errorf("unbekannte Vorlage: %s", loc)
	}

	// „Als Vorlage speichern“ am Profil, gleichnamig ersetzt.
	for i, want := range []string{"gespeichert", "Fassung 2"} {
		loc = syncLocation(t, syncDo(e.h.SyncTemplateSaveWeb, "POST", "/sync/"+uid+"/template-web", uid,
			url.Values{"template_name": {"zz-tpl B " + sfx}, "tab": {"maps"}}, false))
		if !strings.Contains(loc, want) {
			t.Errorf("Speichern %d: %s", i, loc)
		}
	}
	// Seiten zeigen Vorlagen und den Knopf.
	html := renderPage(t, e.h.tmpl, "sync_profile", e.h.syncProfileData(httptest.NewRequest("GET", "/sync/"+uid, nil), syncGet(t, e.h, uid), "maps"))
	if !strings.Contains(html, "/sync/"+uid+"/template-web") {
		t.Error("Knopf „Als Vorlage speichern“ fehlt")
	}
	req := httptest.NewRequest("GET", "/sync", nil)
	list := renderPage(t, e.h.tmpl, "sync", SyncPageData{CanEdit: true, AllowGlobal: true, Connections: e.h.syncConnOptions(ctx),
		Templates: e.h.syncTemplateOptions(ctx, req)})
	if !strings.Contains(list, syncTemplatePrefix+tid) || !strings.Contains(list, `value="sturmeldung"`) {
		t.Error("Vorlagen fehlen beim Anlegen")
	}
}
