package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	pdh "pdh"
)

// KI-Zugang (MCP) für das PDH (0.82.91, Entwurf docs/superpowers/specs/2026-11-30-mcp-zugang-design.md):
// KI-Werkzeuge mit Model Context Protocol (Claude Desktop, Claude Code …) fragen das PDH
// über POST /mcp ab – „Streamable HTTP“ ohne Ereignisstrom, JSON-RPC 2.0, Antwort als
// application/json. Angemeldet wird mit einem persönlichen Zugangsschlüssel
// (mcp_tokens.go), ausgeführt werden die lesenden Copilot-Werkzeuge (copilot_data.go)
// mit genau den Rechten und der Abteilungssicht der Person. Das PDH ruft dabei kein
// Sprachmodell und keine fremde Adresse auf, und es ändert nichts.

const (
	permMCPUse   = "mcp.use"
	permMCPAdmin = "mcp.admin"
	mcpMaxBody   = 1 << 20 // 1 MB je Anfrage
	mcpPerMinute = 60      // Werkzeugaufrufe je Schlüssel und Minute
	mcpToolLimit = 30 * time.Second
	mcpMaxBatch  = 20 // Anfragen je Sammelanfrage (2025-03-26)
)

// Unterstützte Protokollversionen (Streamable HTTP), neueste zuerst. 2024-11-05 nutzte
// noch HTTP mit Ereignisstrom und wird nicht angeboten.
var mcpProtocolVersions = []string{"2025-06-18", "2025-03-26"}

const mcpInstructions = "PDH – Pulse Data Hub: Instandhaltung, Störungen, Tickets, Aufgaben, Wartung, Projekte, Anlagen und Ersatzteile eines Betriebs. " +
	"Alle Werkzeuge lesen nur und zeigen nur, was die angemeldete Person im PDH sehen darf. " +
	"IDs aus search oder list_records an get_record weitergeben. Antworten auf Deutsch, wenn nicht anders gewünscht."

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

// mcpTools: nur diese Werkzeuge gibt es über MCP – die lesenden des Copilot, ohne die
// Werkzeuge einer Verbindungsseite.
func mcpTools() []map[string]any {
	var out []map[string]any
	for _, t := range copilotTools() {
		props := t.Properties
		if props == nil {
			props = map[string]any{}
		}
		schema := map[string]any{"type": "object", "properties": props}
		if len(t.Required) > 0 {
			schema["required"] = t.Required
		}
		out = append(out, map[string]any{
			"name": t.Name, "description": t.Description, "inputSchema": schema,
			"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": false},
		})
	}
	return out
}

func mcpKnownTool(name string) bool {
	for _, t := range copilotTools() {
		if t.Name == name {
			return true
		}
	}
	return false
}

// mcpPickVersion: die vom Client gewünschte Version, wenn bekannt, sonst die neueste.
func mcpPickVersion(want string) string {
	for _, v := range mcpProtocolVersions {
		if v == want {
			return v
		}
	}
	return mcpProtocolVersions[0]
}

// mcpOriginOK: Der KI-Zugang ist für Programme (Claude Desktop, Claude Code …), nicht für
// Webseiten. Browser schicken Origin mit – solche Anfragen lehnt das PDH immer ab (Schutz
// gegen fremde Webseiten und DNS-Rebinding, bei dem Origin und Host gleich aussehen).
func mcpOriginOK(r *http.Request) bool {
	return strings.TrimSpace(r.Header.Get("Origin")) == ""
}

// mcpSecure: Der Schlüssel geht nur verschlüsselt (https am Server oder am Proxy davor)
// oder im Firmennetz (private Adressen) über die Leitung – nie im Klartext durchs
// Internet. Weitergereichte Kopfzeilen (X-Forwarded-Proto/-For) zählen nur, wenn der
// Proxy auf diesem Rechner läuft (nginx, Cloudflare-Tunnel); sonst könnte sie jeder setzen.
// Dann zählt die Adresse, die der Proxy als letzte (rechts) eingetragen hat.
func mcpSecure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if !ip.IsLoopback() {
		return ip.IsPrivate()
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		return true
	}
	xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For"))
	if xff == "" {
		return true // direkt auf diesem Rechner
	}
	parts := strings.Split(xff, ",")
	client := net.ParseIP(strings.TrimSpace(parts[len(parts)-1]))
	return client != nil && (client.IsLoopback() || client.IsPrivate())
}

// mcpVersionHeaderOK: Ab 2025-06-18 schickt der Client MCP-Protocol-Version mit; eine
// unbekannte Version wird mit 400 abgelehnt. Ohne Kopfzeile gilt sie als passend.
func mcpVersionHeaderOK(r *http.Request) bool {
	v := strings.TrimSpace(r.Header.Get("MCP-Protocol-Version"))
	if v == "" {
		return true
	}
	for _, s := range mcpProtocolVersions {
		if s == v {
			return true
		}
	}
	return false
}

// ── Begrenzung je Schlüssel ─────────────────────────────────

type mcpLimiter struct {
	mu   sync.Mutex
	win  map[string]*mcpWindow
	last time.Time
}

type mcpWindow struct {
	start time.Time
	n     int
}

var mcpRate = &mcpLimiter{win: map[string]*mcpWindow{}}

// allow: höchstens max Aufrufe je Minute und Schlüssel (je Server).
func (l *mcpLimiter) allow(key string, now time.Time, max int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.last) > 5*time.Minute { // alte Fenster aufräumen
		for k, w := range l.win {
			if now.Sub(w.start) > time.Minute {
				delete(l.win, k)
			}
		}
		l.last = now
	}
	w := l.win[key]
	if w == nil || now.Sub(w.start) >= time.Minute {
		l.win[key] = &mcpWindow{start: now, n: 1}
		return true
	}
	if w.n >= max {
		return false
	}
	w.n++
	return true
}

// ── Endpunkt ────────────────────────────────────────────────

// MCPServe: POST /mcp. Hängt vor der Sitzungsprüfung (authMiddleware) und meldet selbst
// über den Zugangsschlüssel an – nie über das Sitzungs-Cookie.
func (h *Handler) MCPServe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "Nur POST (MCP Streamable HTTP ohne Ereignisstrom)", http.StatusMethodNotAllowed)
		return
	}
	if !mcpOriginOK(r) {
		http.Error(w, "Der KI-Zugang ist nur für Programme, nicht für Webseiten", http.StatusForbidden)
		return
	}
	if !mcpSecure(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Von außerhalb des Firmennetzes nur über https."})
		return
	}
	if !mcpVersionHeaderOK(r) {
		http.Error(w, "Nicht unterstützte MCP-Protocol-Version", http.StatusBadRequest)
		return
	}
	tok, user, ok := h.mcpAuth(r)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="PDH", error="invalid_token"`)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Zugangsschlüssel fehlt, ist abgelaufen oder zurückgezogen."})
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), "user", user))
	if !h.hasPerm(r, permMCPUse) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Kein Recht „KI-Zugang (MCP)“."})
		return
	}
	if h.mirrorDenied(r) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Dieser Server ist der Spiegel – bitte die gemeinsame Adresse nutzen."})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, mcpMaxBody+1))
	if err != nil || len(body) > mcpMaxBody {
		mcpSend(w, mcpResp(nil, nil, &mcpError{Code: -32600, Message: "Anfrage zu groß oder nicht lesbar"}))
		return
	}
	// Sammelanfrage – nur in 2025-03-26 (ohne Kopfzeile die Rückfallversion); ab
	// 2025-06-18 gibt es sie nicht mehr.
	if strings.HasPrefix(strings.TrimSpace(string(body)), "[") {
		if v := strings.TrimSpace(r.Header.Get("MCP-Protocol-Version")); v != "" && v != "2025-03-26" {
			mcpSend(w, mcpResp(nil, nil, &mcpError{Code: -32600, Message: "Sammelanfragen gibt es ab 2025-06-18 nicht mehr"}))
			return
		}
		var items []json.RawMessage
		if err := json.Unmarshal(body, &items); err != nil {
			mcpSend(w, mcpResp(nil, nil, &mcpError{Code: -32700, Message: "Kein gültiges JSON"}))
			return
		}
		if len(items) == 0 || len(items) > mcpMaxBatch {
			mcpSend(w, mcpResp(nil, nil, &mcpError{Code: -32600, Message: "Sammelanfrage leer oder zu groß"}))
			return
		}
		var out []mcpResponse
		for _, it := range items {
			if resp := h.mcpHandleOne(r, tok, it); resp != nil {
				out = append(out, *resp)
			}
		}
		if len(out) == 0 { // nur Mitteilungen
			w.WriteHeader(http.StatusAccepted)
			return
		}
		mcpSend(w, out)
		return
	}
	resp := h.mcpHandleOne(r, tok, body)
	if resp == nil { // Mitteilung: keine Antwort
		w.WriteHeader(http.StatusAccepted)
		return
	}
	mcpSend(w, resp)
}

// mcpHandleOne: eine JSON-RPC-Nachricht; nil bei einer Mitteilung (ohne id).
func (h *Handler) mcpHandleOne(r *http.Request, tok mcpToken, raw json.RawMessage) *mcpResponse {
	var req mcpRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return mcpResp(nil, nil, &mcpError{Code: -32700, Message: "Kein gültiges JSON"})
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		return mcpResp(req.ID, nil, &mcpError{Code: -32600, Message: "Keine gültige JSON-RPC-2.0-Anfrage"})
	}
	if len(req.ID) == 0 || string(req.ID) == "null" {
		return nil
	}
	result, rerr := h.mcpDispatch(r, tok, req)
	return mcpResp(req.ID, result, rerr)
}

func mcpResp(id json.RawMessage, result any, e *mcpError) *mcpResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	resp := &mcpResponse{JSONRPC: "2.0", ID: id}
	if e != nil {
		resp.Error = e
	} else {
		if result == nil {
			result = map[string]any{}
		}
		resp.Result = result
	}
	return resp
}

func mcpSend(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

// mcpErrText: Fehlertext für das KI-Werkzeug ohne Einzelheiten der Datenbank.
func mcpErrText(err error) string {
	var pg *pgconn.PgError
	msg := err.Error()
	if errors.As(err, &pg) || strings.Contains(msg, "SQLSTATE") || len(msg) > 300 {
		return "Abfrage fehlgeschlagen"
	}
	return msg
}

func (h *Handler) mcpDispatch(r *http.Request, tok mcpToken, req mcpRequest) (any, *mcpError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return map[string]any{
			"protocolVersion": mcpPickVersion(p.ProtocolVersion),
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "pdh", "title": "PDH – Pulse Data Hub", "version": pdh.Version()},
			"instructions":    mcpInstructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": mcpTools()}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
			return nil, &mcpError{Code: -32602, Message: "Werkzeugname fehlt"}
		}
		if !mcpKnownTool(p.Name) {
			return nil, &mcpError{Code: -32602, Message: "Unbekanntes Werkzeug: " + p.Name}
		}
		if !mcpRate.allow(tok.ID, time.Now(), mcpPerMinute) {
			return mcpToolResult("Zu viele Aufrufe – höchstens 60 je Minute. Bitte kurz warten.", true), nil
		}
		args := p.Arguments
		if len(args) == 0 || string(args) == "null" {
			args = json.RawMessage("{}")
		}
		start := time.Now()
		out, err := h.mcpRunTool(r, p.Name, args)
		ev := componentLog("mcp").Info()
		if err != nil {
			ev = componentLog("mcp").Warn().Err(err) // nur im Server-Protokoll, das KI-Werkzeug bekommt mcpErrText
		}
		ev.Str("user", tok.UserID).Str("schluessel", tok.Prefix).Str("werkzeug", p.Name).Dur("dauer", time.Since(start)).Msg("mcp werkzeug")
		if err != nil {
			return mcpToolResult("Fehler: "+mcpErrText(err), true), nil
		}
		return mcpToolResult(out, false), nil
	}
	return nil, &mcpError{Code: -32601, Message: "Unbekannte Methode: " + req.Method}
}

func mcpToolResult(text string, isErr bool) map[string]any {
	return map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isErr}
}

// mcpRunTool: ein Werkzeug mit den Rechten der Person im Kontext (wie der Copilot).
func (h *Handler) mcpRunTool(r *http.Request, name string, args json.RawMessage) (string, error) {
	if h.mcpToolFn != nil {
		return h.mcpToolFn(r, name, args)
	}
	ctx, cancel := context.WithTimeout(r.Context(), mcpToolLimit)
	defer cancel()
	r = r.WithContext(ctx)
	u := getUser(r)
	d := &copilotData{h: h, userID: u.ID, scope: h.requestScope(r), can: func(p string) bool { return h.hasPerm(r, p) }}
	d.limitProjects(r)
	out, err := d.exec(ctx, name, args)
	if errors.Is(err, context.DeadlineExceeded) {
		return "", errors.New("Zeitlimit überschritten – bitte die Frage enger fassen")
	}
	return out, err
}
