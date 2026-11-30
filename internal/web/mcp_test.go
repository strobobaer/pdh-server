package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// KI-Zugang (MCP, 0.82.91): Protokoll, Anmeldung und Seite ohne Datenbank.

func TestMCPBearer(t *testing.T) {
	for _, c := range []struct {
		hd, want string
	}{{"Bearer pdhmcp_abc", "pdhmcp_abc"}, {"bearer  pdhmcp_abc ", "pdhmcp_abc"}, {"Bearer eyJhbGciOi", ""}, {"Basic pdhmcp_abc", ""}, {"", ""},
		{"Bearer pdhmcp_" + strings.Repeat("a", 300), ""}} {
		r := httptest.NewRequest("POST", "/mcp", nil)
		if c.hd != "" {
			r.Header.Set("Authorization", c.hd)
		}
		if got := mcpBearer(r); got != c.want {
			t.Errorf("%q → %q", c.hd, got)
		}
	}
}

func TestMCPSecretAndHash(t *testing.T) {
	a, err := mcpNewSecret()
	b, _ := mcpNewSecret()
	if err != nil || !strings.HasPrefix(a, mcpTokenPrefix) || len(a) < 40 || a == b {
		t.Fatalf("Schlüssel: %q %q %v", a, b, err)
	}
	if h := mcpHash(a); len(h) != 64 || h == mcpHash(b) {
		t.Errorf("Hash: %q", h)
	}
}

func TestMCPPickVersion(t *testing.T) {
	if mcpPickVersion("2025-03-26") != "2025-03-26" || mcpPickVersion("1999-01-01") != mcpProtocolVersions[0] || mcpPickVersion("") != mcpProtocolVersions[0] {
		t.Error("Versionswahl")
	}
}

func TestMCPOrigin(t *testing.T) {
	for _, c := range []struct {
		origin string
		ok     bool
	}{{"", true}, {"https://pdh.example", false}, {"https://evil.example", false}, {"null", false}} {
		r := httptest.NewRequest("POST", "https://pdh.example/mcp", nil)
		r.Host = "pdh.example"
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if mcpOriginOK(r) != c.ok {
			t.Errorf("Origin %q", c.origin)
		}
	}
}

func TestMCPSecure(t *testing.T) {
	for _, c := range []struct {
		remote, xfp, xff string
		tls, ok          bool
	}{{"203.0.113.5:4000", "", "", false, false}, {"203.0.113.5:4000", "", "", true, true}, {"10.1.2.3:4000", "", "", false, true},
		{"127.0.0.1:4000", "https", "", false, true}, {"127.0.0.1:4000", "", "203.0.113.9", false, false},
		{"127.0.0.1:4000", "", "203.0.113.9, 192.168.1.20", false, true}, {"127.0.0.1:4000", "", "192.168.1.20, 203.0.113.9", false, false},
		{"[::1]:4000", "", "", false, true},
		// Kopfzeilen von einem fremden Rechner zählen nicht.
		{"203.0.113.5:4000", "https", "", false, false}, {"10.1.2.3:4000", "https", "203.0.113.9", false, true}} {
		r := httptest.NewRequest("POST", "/mcp", nil)
		r.RemoteAddr = c.remote
		if c.xfp != "" {
			r.Header.Set("X-Forwarded-Proto", c.xfp)
		}
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if c.tls {
			r = httptest.NewRequest("POST", "https://pdh.example/mcp", nil)
			r.RemoteAddr = c.remote
		}
		if mcpSecure(r) != c.ok {
			t.Errorf("%+v", c)
		}
	}
}

func TestMCPBatchAndVersionHeader(t *testing.T) {
	h := &Handler{}
	tok := mcpToken{ID: "t-batch"}
	r := httptest.NewRequest("POST", "/mcp", nil)
	if resp := h.mcpHandleOne(r, tok, json.RawMessage(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)); resp != nil {
		t.Error("Mitteilung bekommt Antwort")
	}
	if resp := h.mcpHandleOne(r, tok, json.RawMessage(`{"jsonrpc":"2.0","id":7,"method":"ping"}`)); resp == nil || string(resp.ID) != "7" || resp.Error != nil {
		t.Errorf("ping: %+v", resp)
	}
	r.Header.Set("MCP-Protocol-Version", "2024-11-05")
	if mcpVersionHeaderOK(r) {
		t.Error("alte Version angenommen")
	}
	r.Header.Set("MCP-Protocol-Version", "2025-06-18")
	if !mcpVersionHeaderOK(r) {
		t.Error("aktuelle Version abgelehnt")
	}
	if mcpErrText(errorString("ERROR: relation x (SQLSTATE 42P01)")) != "Abfrage fehlgeschlagen" || mcpErrText(errorString("unbekannte Art")) != "unbekannte Art" {
		t.Error("Fehlertext")
	}
}

type errorString string

func (e errorString) Error() string { return string(e) }

func TestMCPLimiter(t *testing.T) {
	l := &mcpLimiter{win: map[string]*mcpWindow{}}
	now := time.Now()
	for i := 0; i < 3; i++ {
		if !l.allow("k", now, 3) {
			t.Fatalf("Aufruf %d abgelehnt", i)
		}
	}
	if l.allow("k", now, 3) || !l.allow("anderer", now, 3) {
		t.Error("Grenze je Schlüssel")
	}
	if !l.allow("k", now.Add(61*time.Second), 3) {
		t.Error("neue Minute")
	}
}

func TestMCPServeRefuses(t *testing.T) {
	h := &Handler{}
	rec := httptest.NewRecorder()
	h.MCPServe(rec, httptest.NewRequest("GET", "/mcp", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", rec.Code)
	}
	// Ohne Schlüssel – auch ein Sitzungs-Cookie zählt nicht.
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.AddCookie(&http.Cookie{Name: "pdh_token", Value: "x"})
	req.RemoteAddr = "127.0.0.1:5000"
	rec = httptest.NewRecorder()
	h.MCPServe(rec, req)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Header().Get("WWW-Authenticate"), "Bearer") {
		t.Errorf("ohne Schlüssel: %d %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}
	req = httptest.NewRequest("POST", "http://pdh.example/mcp", nil)
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.MCPServe(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("fremde Herkunft: %d", rec.Code)
	}
}

func TestMCPDispatch(t *testing.T) {
	var called string
	h := &Handler{mcpToolFn: func(r *http.Request, name string, args json.RawMessage) (string, error) {
		called = name + string(args)
		return `{"ok":true}`, nil
	}, hasPermHook: func(*http.Request, string) bool { return false }}
	tok := mcpToken{ID: "t-dispatch", UserID: "u", Prefix: "pdhmcp_x"}
	r := httptest.NewRequest("POST", "/mcp", nil)
	call := func(method, params string) (any, *mcpError) {
		return h.mcpDispatch(r, tok, mcpRequest{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: method, Params: json.RawMessage(params)})
	}
	res, e := call("initialize", `{"protocolVersion":"2025-03-26"}`)
	if e != nil || res.(map[string]any)["protocolVersion"] != "2025-03-26" {
		t.Errorf("initialize: %v %v", res, e)
	}
	res, _ = call("tools/list", `{}`)
	tools := res.(map[string]any)["tools"].([]map[string]any)
	listed := map[string]bool{}
	for _, tl := range tools {
		listed[tl["name"].(string)] = true
		if tl["inputSchema"].(map[string]any)["type"] != "object" {
			t.Errorf("tools/list: %v ohne Objekt-Schema", tl["name"])
		}
		if wt, ok := mcpLookup(tl["name"].(string)); ok && wt.Write {
			t.Errorf("Nur-lesen-Schlüssel sieht schreibendes Werkzeug %s", wt.Name)
		}
	}
	for _, ct := range copilotTools() {
		if !listed[ct.Name] {
			t.Errorf("tools/list ohne %s", ct.Name)
		}
	}
	res, e = call("tools/call", `{"name":"search","arguments":{"query":"Presse"}}`)
	if e != nil || called != `search{"query":"Presse"}` || res.(map[string]any)["isError"] != false {
		t.Errorf("tools/call: %v %v %q", res, e, called)
	}
	if _, e = call("tools/call", `{"name":"propose_calc"}`); e == nil || e.Code != -32602 {
		t.Error("Werkzeug einer Verbindungsseite darf es über MCP nicht geben")
	}
	if _, e = call("resources/list", `{}`); e == nil || e.Code != -32601 {
		t.Error("unbekannte Methode")
	}
}

func TestMCPAccessTemplate(t *testing.T) {
	tmpl := loadTestTemplates(t)
	base := frameTestData(true).BaseData
	now := time.Now()
	out := renderPage(t, tmpl, "mcp_access", MCPAccessData{BaseData: base, Endpoint: "https://pdh.example/mcp", NewToken: "pdhmcp_GEHEIM", NewName: "Büro",
		Tokens: []mcpToken{{ID: "11111111-1111-4111-8111-111111111111", Name: "Büro", UserName: "T U", Prefix: "pdhmcp_GEHE", Created: now, Expires: now.Add(time.Hour)}}})
	for _, want := range []string{`value="pdhmcp_GEHEIM"`, `claude mcp add --transport http pdh https://pdh.example/mcp`, `action="/mcp-zugang/11111111-1111-4111-8111-111111111111/revoke"`, `action="/mcp-zugang"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
	if strings.Contains(out, "Alle Zugangsschlüssel") {
		t.Error("ohne mcp.admin keine fremden Schlüssel")
	}
}

func TestMCPPageRights(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	for _, c := range []struct {
		fn   http.HandlerFunc
		meth string
	}{{h.MCPAccessPage, "GET"}, {h.MCPTokenCreateWeb, "POST"}, {h.MCPTokenRevokeWeb, "POST"}} {
		rec := httptest.NewRecorder()
		c.fn(rec, withTestUser(httptest.NewRequest(c.meth, "/mcp-zugang", nil)))
		if rec.Code != http.StatusForbidden {
			t.Errorf("ohne Recht: %d", rec.Code)
		}
	}
}

// /mcp hängt vor der Sitzungsprüfung: ohne Schlüssel 401, keine Weiterleitung zur Anmeldung.
func TestMCPBeforeSessionCheck(t *testing.T) {
	h := &Handler{}
	reached := false
	rec := httptest.NewRecorder()
	h.authMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true })).
		ServeHTTP(rec, mcpLocalReq())
	if reached || rec.Code != http.StatusUnauthorized {
		t.Errorf("/mcp: %d, weitergereicht=%v", rec.Code, reached)
	}
	if !mirrorAllowedWrite("/mcp") {
		t.Error("am Spiegel muss /mcp lesen dürfen")
	}
}

func mcpLocalReq() *http.Request {
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{}`))
	r.RemoteAddr = "127.0.0.1:5000"
	return r
}
