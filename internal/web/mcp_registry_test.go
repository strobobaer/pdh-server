package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Werkzeug-Verzeichnis des KI-Zugangs (MCP, 0.82.94) ohne Datenbank.

// mcpTestRegister: Werkzeug nur für diesen Test anmelden.
func mcpTestRegister(t *testing.T, tl mcpTool) {
	t.Helper()
	mcpRegister(tl)
	t.Cleanup(func() {
		mcpRegMu.Lock()
		defer mcpRegMu.Unlock()
		for i, o := range mcpRegList {
			if o.Name == tl.Name {
				mcpRegList = append(mcpRegList[:i], mcpRegList[i+1:]...)
				return
			}
		}
	})
}

func mcpPermHook(perms ...string) func(*http.Request, string) bool {
	return func(_ *http.Request, p string) bool {
		for _, q := range perms {
			if p == q {
				return true
			}
		}
		return false
	}
}

func mcpListNames(h *Handler, tok mcpToken) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, e := range h.mcpListTools(httptest.NewRequest("POST", "/mcp", nil), tok) {
		out[e["name"].(string)] = e
	}
	return out
}

func TestMCPRegistryCopilotTools(t *testing.T) {
	for _, ct := range copilotTools() {
		tl, ok := mcpLookup(ct.Name)
		if !ok || !tl.ReadOnly || tl.Write || tl.rateClass() != mcpRateRead || tl.audited() {
			t.Errorf("Copilot-Werkzeug %s: %+v", ct.Name, tl)
		}
	}
	// Werkzeuge einer Verbindungsseite gibt es über MCP nicht.
	for _, n := range []string{"propose_calc", "propose_mappings", "web_search"} {
		if _, ok := mcpLookup(n); ok {
			t.Errorf("%s darf es über MCP nicht geben", n)
		}
	}
}

func TestMCPRegisterRejects(t *testing.T) {
	run := func(*Handler, *http.Request, json.RawMessage) (string, error) { return "", nil }
	for _, c := range []mcpTool{{Name: "", Run: run}, {Name: "x_ohne_run"}, {Name: "x_beides", Run: run, Write: true, ReadOnly: true},
		{Name: "x_klasse", Run: run, RateClass: "schnell"}, {Name: "search", Run: run}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("angenommen: %q", c.Name)
				}
			}()
			mcpRegister(c)
		}()
	}
}

func TestMCPVisibility(t *testing.T) {
	run := func(*Handler, *http.Request, json.RawMessage) (string, error) { return "ok", nil }
	mcpTestRegister(t, mcpTool{Name: "zz_test_write", Description: "schreibt", Write: true, Destructive: false, Idempotent: true,
		Schema: map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}, "required": []string{"name"}}, Run: run})
	mcpTestRegister(t, mcpTool{Name: "zz_test_ext", Description: "liest fremd", ReadOnly: true, RateClass: mcpRateExternal, Run: run})
	mcpTestRegister(t, mcpTool{Name: "zz_test_needs", ReadOnly: true, Run: run,
		Needs: func(h *Handler, r *http.Request) bool { return h.hasPerm(r, "import.read") }})

	read := mcpToken{ID: "t-r", Scope: mcpScopeRead}
	write := mcpToken{ID: "t-w", Scope: mcpScopeWrite}

	h := &Handler{hasPermHook: mcpPermHook(permMCPWrite, permMCPReadExternal, "import.read")}
	if l := mcpListNames(h, read); l["zz_test_write"] != nil || l["zz_test_ext"] == nil || l["zz_test_needs"] == nil {
		t.Errorf("Nur-lesen-Schlüssel: %v", mcpKeys(l))
	}
	l := mcpListNames(h, write)
	w := l["zz_test_write"]
	if w == nil {
		t.Fatalf("Schreib-Schlüssel mit mcp.write sieht das Werkzeug nicht: %v", mcpKeys(l))
	}
	ann := w["annotations"].(map[string]any)
	if ann["readOnlyHint"] != false || ann["destructiveHint"] != false || ann["idempotentHint"] != true {
		t.Errorf("Hinweise: %v", ann)
	}
	sch := w["inputSchema"].(map[string]any)
	if sch["properties"].(map[string]any)["request_id"] == nil || sch["properties"].(map[string]any)["name"] == nil || sch["required"] == nil {
		t.Errorf("Schema: %v", sch)
	}
	if ext := l["zz_test_ext"]["annotations"].(map[string]any); ext["openWorldHint"] != true || ext["readOnlyHint"] != true {
		t.Errorf("Fremd-Hinweise: %v", ext)
	}

	// Ohne mcp.write kein Schreibwerkzeug, ohne mcp.read_external kein Fremd-Werkzeug,
	// ohne Fachrecht kein Werkzeug mit Needs.
	h = &Handler{hasPermHook: mcpPermHook()}
	if l := mcpListNames(h, write); l["zz_test_write"] != nil || l["zz_test_ext"] != nil || l["zz_test_needs"] != nil || l["search"] == nil {
		t.Errorf("ohne Rechte: %v", mcpKeys(l))
	}
}

func mcpKeys(m map[string]map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestMCPCallRechecks(t *testing.T) {
	ran := 0
	mcpTestRegister(t, mcpTool{Name: "zz_call_write", Write: true, Run: func(*Handler, *http.Request, json.RawMessage) (string, error) {
		ran++
		return "angelegt", nil
	}})
	mcpTestRegister(t, mcpTool{Name: "zz_call_needs", ReadOnly: true, Needs: func(*Handler, *http.Request) bool { return false },
		Run: func(*Handler, *http.Request, json.RawMessage) (string, error) { ran++; return "", nil }})
	h := &Handler{hasPermHook: mcpPermHook(permMCPWrite)}
	r := httptest.NewRequest("POST", "/mcp", nil)
	call := func(tok mcpToken, name string) (map[string]any, *mcpError) {
		res, e := h.mcpDispatch(r, tok, mcpRequest{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "tools/call",
			Params: json.RawMessage(`{"name":"` + name + `","arguments":{"x":1}}`)})
		m, _ := res.(map[string]any)
		return m, e
	}
	text := func(m map[string]any) string {
		return m["content"].([]map[string]any)[0]["text"].(string)
	}

	// Nur-lesen-Schlüssel: Grund wird genannt, nichts ausgeführt.
	m, e := call(mcpToken{ID: "t-c1", Scope: mcpScopeRead}, "zz_call_write")
	if e != nil || m["isError"] != true || !strings.Contains(text(m), "lesen und schreiben") || ran != 0 {
		t.Errorf("Nur-lesen-Schlüssel: %v %v ran=%d", m, e, ran)
	}
	// Ohne Fachrecht: wie unbekannt.
	if _, e = call(mcpToken{ID: "t-c1", Scope: mcpScopeWrite}, "zz_call_needs"); e == nil || e.Code != -32602 || ran != 0 {
		t.Errorf("ohne Fachrecht: %v ran=%d", e, ran)
	}
	// Schreib-Schlüssel ohne mcp.write.
	h.hasPermHook = mcpPermHook()
	if m, _ = call(mcpToken{ID: "t-c1", Scope: mcpScopeWrite}, "zz_call_write"); m["isError"] != true || ran != 0 {
		t.Errorf("ohne mcp.write: %v", m)
	}
	h.hasPermHook = mcpPermHook(permMCPWrite)
	// Spiegel und Wartungssperre.
	h.mirror.On = true
	if m, _ = call(mcpToken{ID: "t-c2", Scope: mcpScopeWrite}, "zz_call_write"); m["isError"] != true || !strings.Contains(text(m), "Spiegel") || ran != 0 {
		t.Errorf("Spiegel: %v", m)
	}
	h.mirror.On = false
	h.mlock.locked = true
	if m, _ = call(mcpToken{ID: "t-c3", Scope: mcpScopeWrite}, "zz_call_write"); m["isError"] != true || !strings.Contains(text(m), "Wartung") || ran != 0 {
		t.Errorf("Wartung: %v", m)
	}
	h.mlock.locked = false
	if m, _ = call(mcpToken{ID: "t-c4", Scope: mcpScopeWrite}, "zz_call_write"); m["isError"] != false || text(m) != "angelegt" || ran != 1 {
		t.Errorf("erlaubt: %v ran=%d", m, ran)
	}
	// Eigener Takt: höchstens 10 schreibende Aufrufe je Minute.
	tok := mcpToken{ID: "t-c5", Scope: mcpScopeWrite}
	for i := 0; i < mcpWritePerMinute; i++ {
		if m, _ = call(tok, "zz_call_write"); m["isError"] != false {
			t.Fatalf("Aufruf %d abgelehnt: %v", i, text(m))
		}
	}
	if m, _ = call(tok, "zz_call_write"); m["isError"] != true || !strings.Contains(text(m), "schreibende") {
		t.Errorf("11. schreibender Aufruf: %v", m)
	}
}

func TestMCPExternalRateAndMirror(t *testing.T) {
	mcpTestRegister(t, mcpTool{Name: "zz_ext_call", ReadOnly: true, RateClass: mcpRateExternal,
		Run: func(*Handler, *http.Request, json.RawMessage) (string, error) { return "zeilen", nil }})
	h := &Handler{hasPermHook: mcpPermHook(permMCPReadExternal)}
	tl, _ := mcpLookup("zz_ext_call")
	r := httptest.NewRequest("POST", "/mcp", nil)
	tok := mcpToken{ID: "t-x1"}
	for i := 0; i < mcpExternalPerMinute; i++ {
		if out, isErr := h.mcpCallTool(r, tok, tl, json.RawMessage(`{}`)); isErr {
			t.Fatalf("Aufruf %d: %s", i, out)
		}
	}
	if out, isErr := h.mcpCallTool(r, tok, tl, json.RawMessage(`{}`)); !isErr || !strings.Contains(out, "Fremddatenbanken") {
		t.Errorf("21. Abfrage: %q", out)
	}
	h.mirror.On = true
	if out, isErr := h.mcpCallTool(r, mcpToken{ID: "t-x2"}, tl, json.RawMessage(`{}`)); !isErr || !strings.Contains(out, "Spiegel") {
		t.Errorf("Spiegel: %q", out)
	}
}

func TestMCPToolErrorsAndTimeout(t *testing.T) {
	mcpTestRegister(t, mcpTool{Name: "zz_err", ReadOnly: true, Run: func(*Handler, *http.Request, json.RawMessage) (string, error) {
		return "", errors.New("ERROR: relation geheim (SQLSTATE 42P01)")
	}})
	tl, _ := mcpLookup("zz_err")
	out, isErr := (&Handler{}).mcpCallTool(httptest.NewRequest("POST", "/mcp", nil), mcpToken{ID: "t-e"}, tl, json.RawMessage(`{}`))
	if !isErr || strings.Contains(out, "geheim") {
		t.Errorf("Fehlertext: %q", out)
	}
	// Werkzeug sieht Schlüssel und kann Referenzen vermerken.
	var seen mcpToken
	mcpTestRegister(t, mcpTool{Name: "zz_ctx", ReadOnly: true, Run: func(h *Handler, r *http.Request, _ json.RawMessage) (string, error) {
		seen, _ = mcpTokenFrom(r)
		mcpAddRef(r, "x:1", " ", "x:2")
		if _, ok := r.Context().Deadline(); !ok {
			return "", errors.New("ohne Zeitlimit")
		}
		return "ok", nil
	}})
	tl, _ = mcpLookup("zz_ctx")
	if out, isErr := (&Handler{}).mcpCallTool(httptest.NewRequest("POST", "/mcp", nil), mcpToken{ID: "t-ctx"}, tl, json.RawMessage(`{}`)); isErr || seen.ID != "t-ctx" {
		t.Errorf("Kontext: %q %+v", out, seen)
	}
}

func TestMCPAuditArgsDefault(t *testing.T) {
	long := strings.Repeat("ä", 300)
	in := `{"connection_id":"c1","request_id":"r1","values":["Geheim 1","Geheim 2"],"filter":{"value":"Kunde A","column":"Name"},
		"sql":"SELECT * FROM x","note":"` + long + `","list":[` + strings.TrimSuffix(strings.Repeat(`1,`, 60), ",") + `],
		"name":"` + long + `","map_ids":["11111111-1111-4111-8111-111111111111","Kunde B"],"external_id":"Kunde C","dry":true,"limit":20}`
	out := string(mcpAuditArgsDefault(json.RawMessage(in)))
	for _, bad := range []string{"Geheim", "Kunde A", "Kunde B", "Kunde C", "SELECT", "r1", long, `"column":"Name"`} {
		if strings.Contains(out, bad) {
			t.Errorf("Protokoll enthält %q: %s", bad, out)
		}
	}
	for _, want := range []string{`"connection_id":"(Text, 2 Zeichen)"`, `"filter":"(ausgeblendet)"`, `"values":"(ausgeblendet)"`, `"note":"(Text, 300 Zeichen)"`,
		`"list":"(Liste, 60 Einträge)"`, `"11111111-1111-4111-8111-111111111111"`, `"(Text, 7 Zeichen)"`, `"external_id":"(Text, 7 Zeichen)"`,
		`"dry":true`, `"limit":20`, `"name":"(Text, 300 Zeichen)"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Protokoll ohne %q: %s", want, out)
		}
	}
	if string(mcpAuditArgsDefault(json.RawMessage(`[1,2]`))) != "{}" {
		t.Error("kein Objekt")
	}
}

// Codex Runde 2 (0.82.94): Das Protokoll nimmt nur Angaben aus dem Schema des Werkzeugs
// auf (Erlaubnisliste); unbekannte Schlüssel entfallen, auch bei eigener AuditArgs-Funktion.
func TestMCPAuditArgsSchemaAllowList(t *testing.T) {
	tl := mcpTool{Name: "x", Write: true, Schema: map[string]any{"type": "object", "properties": map[string]any{
		"connection_id": map[string]any{"type": "string"}, "table": map[string]any{"type": "string"}, "rule": map[string]any{"type": "object"}}}}
	in := json.RawMessage(`{"connection_id":"c1","table":"dbo.T","request_id":"r","unbekannt":"Zellwert geheim","Zelle":{"wert":"geheim2"},
		"rule":{"column":"Werk","filter":{"value":"H2"},"values":["H3"]}}`)
	out := string(tl.auditArgs(in))
	for _, bad := range []string{"geheim", "unbekannt", "Zelle", "H2", "H3", `"r"`} {
		if strings.Contains(out, bad) {
			t.Errorf("Protokoll enthält %q: %s", bad, out)
		}
	}
	for _, want := range []string{`"connection_id":"(Text, 2 Zeichen)"`, `"table":"(Text, 5 Zeichen)"`, `"rule":"(Objekt, 3 Schlüssel)"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Protokoll ohne %q: %s", want, out)
		}
	}
	tl.AuditArgs = func(json.RawMessage) json.RawMessage {
		return json.RawMessage(`{"table":"(Zusammenfassung)","fremd":"geheim3"}`)
	}
	out = string(tl.auditArgs(in))
	if strings.Contains(out, "geheim3") || !strings.Contains(out, `"table":"(Zusammenfassung)"`) {
		t.Errorf("eigene AuditArgs: %s", out)
	}
}

// Codex Runde 2 (0.82.94): Fehler von Fremd-DB- und schreibenden Werkzeugen kommen nicht roh
// ins Server-Protokoll.
func TestMCPLogErrText(t *testing.T) {
	raw := errors.New("Zeile 7: Wert 'Kunde Geheim' passt nicht")
	if got := mcpLogErrText(mcpTool{RateClass: mcpRateExternal, ReadOnly: true}, raw); strings.Contains(got, "Geheim") || got != mcpExternalErrText {
		t.Errorf("Fremd-DB: %q", got)
	}
	if got := mcpLogErrText(mcpTool{Write: true}, raw); strings.Contains(got, "Geheim") {
		t.Errorf("schreibend: %q", got)
	}
	pg := &pgconn.PgError{Code: "23505", Message: "doppelter Schlüssel"}
	if got := mcpLogErrText(mcpTool{Write: true}, fmt.Errorf("speichern: %w", pg)); !strings.Contains(got, "23505") {
		t.Errorf("PDH-Datenbank: %q", got)
	}
	if got := mcpLogErrText(mcpTool{ReadOnly: true}, raw); got != raw.Error() {
		t.Errorf("lesendes PDH-Werkzeug: %q", got)
	}
}

func TestMCPArgsHelpers(t *testing.T) {
	a, err := mcpParseArgs(json.RawMessage(`{"s":"  Text ","n":25.7,"ns":"7","b":true,"bs":"ja","l":["a"," ","b"],"one":"x","o":{"k":"v"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if a.Str("s") != "Text" || a.Str("n") != "25.7" || a.Str("fehlt") != "" {
		t.Error("Str")
	}
	if a.Int("n", 5, 1, 20) != 20 || a.Int("ns", 5, 1, 20) != 7 || a.Int("fehlt", 5, 1, 20) != 5 || a.Int("s", 5, 1, 20) != 5 {
		t.Error("Int")
	}
	if !a.Bool("b") || !a.Bool("bs") || a.Bool("s") || a.Bool("fehlt") {
		t.Error("Bool")
	}
	if l := a.StrList("l"); len(l) != 2 || l[1] != "b" {
		t.Errorf("StrList: %v", l)
	}
	if l := a.StrList("one"); len(l) != 1 {
		t.Error("StrList einzeln")
	}
	if a.Obj("o").Str("k") != "v" || a.Obj("s") != nil || !a.Has("o") || a.Has("fehlt") || string(a.Raw("o")) != `{"k":"v"}` {
		t.Error("Obj/Has/Raw")
	}
	if a, err = mcpParseArgs(nil); err != nil || len(a) != 0 {
		t.Error("leer")
	}
	if _, err = mcpParseArgs(json.RawMessage(`[1]`)); err == nil {
		t.Error("Liste angenommen")
	}
	if mcpRequestID(json.RawMessage(`{"request_id":" abc "}`)) != "abc" || mcpRequestID(json.RawMessage(`{"request_id":12}`)) != "12" || mcpRequestID(json.RawMessage(`{}`)) != "" {
		t.Error("request_id")
	}
}

func TestMCPAccessTemplateScope(t *testing.T) {
	tmpl := loadTestTemplates(t)
	base := frameTestData(true).BaseData
	now := time.Now()
	toks := []mcpToken{{ID: "11111111-1111-4111-8111-111111111111", Name: "Leser", UserName: "T U", Prefix: "pdhmcp_LESE", Scope: mcpScopeRead, Created: now, Expires: now.Add(time.Hour)},
		{ID: "22222222-2222-4222-8222-222222222222", Name: "Schreiber", UserName: "T U", Prefix: "pdhmcp_SCHR", Scope: mcpScopeWrite, Created: now, Expires: now.Add(time.Hour)}}
	out := renderPage(t, tmpl, "mcp_access", MCPAccessData{BaseData: base, Endpoint: "https://pdh.example/mcp", Tokens: toks})
	if strings.Contains(out, `name="scope"`) {
		t.Error("ohne mcp.write keine Auswahl der Art")
	}
	if !strings.Contains(out, "nur lesen") || !strings.Contains(out, "lesen und schreiben") {
		t.Error("Liste ohne Art")
	}
	out = renderPage(t, tmpl, "mcp_access", MCPAccessData{BaseData: base, Endpoint: "https://pdh.example/mcp", CanWrite: true, NewToken: "pdhmcp_X", NewName: "N", NewScope: mcpScopeWrite})
	if !strings.Contains(out, `name="scope"`) || !strings.Contains(out, `<option value="read" selected>`) {
		t.Error("mit mcp.write: Auswahl der Art fehlt oder Standard nicht „nur lesen“")
	}
}

func TestMCPTokenCreateWriteNeedsRight(t *testing.T) {
	h := &Handler{hasPermHook: mcpPermHook(permMCPUse)}
	req := withTestUser(httptest.NewRequest("POST", "/mcp-zugang", strings.NewReader("name=x&scope=write")))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.MCPTokenCreateWeb(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("Schreib-Schlüssel ohne mcp.write: %d", rec.Code)
	}
}

// Codex Runde 1 (0.82.94): Bedingungen mit Vergleichswerten und Zugangsdaten nie im Protokoll.
func TestMCPAuditArgsConditions(t *testing.T) {
	in := `{"connection_id":"c1","table":"dbo.Kunden","filter":"Name = 'Kunde Geheim'","where":"Plz LIKE '86%'",
		"query":"Kennwort Geheim2","dsn":"sqlserver://u:pw@h","connection_string":"Server=h;Password=pw3","api_key":"k-123","apikey":"k-456",
		"rule":{"filter":{"column":"Werk","value":"H2"}}}`
	out := string(mcpAuditArgsDefault(json.RawMessage(in)))
	for _, bad := range []string{"Kunde Geheim", "86%", "Geheim2", "pw@h", "pw3", "k-123", "k-456", "H2"} {
		if strings.Contains(out, bad) {
			t.Errorf("Protokoll enthält %q: %s", bad, out)
		}
	}
	for _, want := range []string{`"connection_id":"(Text, 2 Zeichen)"`, `"table":"(Text, 10 Zeichen)"`, `"filter":"(ausgeblendet)"`, `"rule":"(Objekt, 1 Schlüssel)"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Protokoll ohne %q: %s", want, out)
		}
	}
}

// Codex Runde 1 (0.82.94): request_id wird im Schema empfohlen.
func TestMCPRequestIDRecommended(t *testing.T) {
	s := mcpTool{Name: "x", Write: true}.inputSchema()
	p := s["properties"].(map[string]any)["request_id"].(map[string]any)
	if d, _ := p["description"].(string); !strings.Contains(d, "empfohlen") || !strings.Contains(d, "nie noch einmal") {
		t.Errorf("request_id ohne Empfehlung: %q", d)
	}
	// Codex Runde 2: auch die Anleitung an die KI empfiehlt sie bei jedem schreibenden Aufruf.
	if !strings.Contains(mcpInstructions, "Bei jedem schreibenden Aufruf eine eigene, neue request_id") || !strings.Contains(mcpInstructions, "nur einmal") {
		t.Errorf("Anleitung ohne Empfehlung der request_id: %s", mcpInstructions)
	}
}

// Codex Runde 3 (0.82.94): Unter einem erlaubten Argument stehen weder Schlüssel noch Werte
// im Klartext – nur Art und Länge; Ausnahme UUID-Listen unter …_ids.
func TestMCPAuditNestedOpaque(t *testing.T) {
	id := "11111111-1111-4111-8111-111111111111"
	in := `{"table":"dbo.T","rule":{"Kunde Geheim":"x","column":"Werk"},"columns":["Geheim A","B"],
		"map_ids":["` + id + `",{"k":"Geheim B"},["Geheim C"],"Geheim D"],"name":{"name":"Geheim E"},"limit":{"table":"Geheim F"},"ids":[]}`
	out := string(mcpAuditArgsDefault(json.RawMessage(in)))
	for _, bad := range []string{"Geheim", "Kunde", "Werk", `"k"`} {
		if strings.Contains(out, bad) {
			t.Errorf("Protokoll enthält %q: %s", bad, out)
		}
	}
	for _, want := range []string{`"table":"(Text, 5 Zeichen)"`, `"rule":"(Objekt, 2 Schlüssel)"`, `"columns":"(Liste, 2 Einträge)"`,
		`"map_ids":["` + id + `","(Objekt, 1 Schlüssel)","(Liste, 1 Eintrag)","(Text, 8 Zeichen)"]`,
		`"name":"(Objekt, 1 Schlüssel)"`, `"limit":"(Objekt, 1 Schlüssel)"`, `"ids":[]`} {
		if !strings.Contains(out, want) {
			t.Errorf("Protokoll ohne %q: %s", want, out)
		}
	}
}

// Codex Runde 4 (0.82.94): Felder aus mcpAuditPlain stehen nur im Klartext, wenn ihr Wert
// die erwartete Form hat – sonst Art und Länge.
func TestMCPAuditPlainForm(t *testing.T) {
	id := "11111111-1111-4111-8111-111111111111"
	in := `{"connection_id":"Kunde Geheim A","profile_id":"` + id + `","limit":"Geheim B","table":"Kunde Geheim C",
		"column":"Geheim; D","name":"` + strings.Repeat("a", 129) + `","direction":"import"}`
	out := string(mcpAuditArgsDefault(json.RawMessage(in)))
	for _, bad := range []string{"Geheim", "Kunde", strings.Repeat("a", 129)} {
		if strings.Contains(out, bad) {
			t.Errorf("Protokoll enthält %q: %s", bad, out)
		}
	}
	for _, want := range []string{`"connection_id":"(Text, 14 Zeichen)"`, `"profile_id":"` + id + `"`, `"limit":"(Text, 8 Zeichen)"`,
		`"table":"(Text, 14 Zeichen)"`, `"column":"(Text, 9 Zeichen)"`, `"name":"(Text, 129 Zeichen)"`, `"direction":"import"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Protokoll ohne %q: %s", want, out)
		}
	}
	out = string(mcpAuditArgsDefault(json.RawMessage(`{"limit":20,"table":"dbo.Kunden_2","column":12345,"connection_id":42,"name":"x"}`)))
	for _, want := range []string{`"limit":20`, `"table":"(Text, 12 Zeichen)"`, `"column":"(Zahl)"`, `"connection_id":"(Zahl)"`, `"name":"(Text, 1 Zeichen)"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Protokoll ohne %q: %s", want, out)
		}
	}
	for _, l := range []string{`2.5`, `1e12`} {
		if o := string(mcpAuditArgsDefault(json.RawMessage(`{"limit":` + l + `}`))); strings.Contains(o, l) || strings.Contains(o, "1000000000000") {
			t.Errorf("limit %s im Klartext: %s", l, o)
		}
	}
}
