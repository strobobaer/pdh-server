package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
)

// Werkzeug-Verzeichnis des KI-Zugangs (MCP, 0.82.94, Entwurf
// docs/superpowers/specs/2026-11-30-mcp-abgleich-design.md). Jede Datei mit Werkzeugen
// (mcp_io.go, mcp_db.go, mcp_sync.go, mcp_fieldsets.go …) meldet ihre Werkzeuge in
// einem eigenen init() mit mcpRegister an – mcp.go muss dafür nicht geändert werden.
//
// Sichtbar (tools/list) und aufrufbar (tools/call) ist ein Werkzeug nur, wenn
//   - Needs(h, r) zutrifft (Fachrechte der Person; nil = immer) und
//   - bei Write: der Schlüssel „lesen und schreiben“ ist und die Person mcp.write hat.
// Schreibende Werkzeuge lehnen am Spiegel und während der Wartungssperre ab. Schreibende
// Aufrufe und Aufrufe an Fremddatenbanken (RateClass "external") stehen im Protokoll
// mcp_calls (90 Tage) und haben einen eigenen Takt zusätzlich zu den 60 je Minute.

const (
	permMCPWrite        = "mcp.write"
	permMCPReadExternal = "mcp.read_external"

	mcpScopeRead  = "read"
	mcpScopeWrite = "write"

	mcpRateRead     = "read"
	mcpRateWrite    = "write"
	mcpRateExternal = "external"

	mcpWritePerMinute    = 10 // schreibende Aufrufe je Schlüssel und Minute
	mcpExternalPerMinute = 20 // Aufrufe an Fremddatenbanken je Schlüssel und Minute

	mcpCallKeep      = 90 * 24 * time.Hour // Protokoll aufbewahren
	mcpProposalKeep  = 30 * 24 * time.Hour // nicht bestätigte Vorschläge so lange nach Ablauf aufbewahren
	mcpRequestWindow = 24 * time.Hour      // gleiche request_id liefert so lange das erste Ergebnis
	mcpRunningStale  = 10 * time.Minute    // „läuft noch“ älter als das: Ausgang unklar (errMCPUnclear)
	mcpResultKeep    = 64 << 10            // gespeichertes Ergebnis für request_id höchstens 64 KB
	mcpRequestIDMax  = 120
)

// mcpTool: ein Werkzeug des KI-Zugangs.
type mcpTool struct {
	// Setup: Einrichten-Werkzeug – nur mit Haken „Einrichten“ am Zugang und Recht mcp.setup.
	Setup       bool
	Name        string
	Description string
	// Schema: JSON-Schema der Argumente (type object). nil = keine Argumente. Bei Write
	// ergänzt das Verzeichnis die Angabe request_id.
	Schema map[string]any

	ReadOnly    bool // readOnlyHint
	Destructive bool // destructiveHint (nur bei nicht lesenden Werkzeugen von Bedeutung)
	Idempotent  bool // idempotentHint

	// Write: braucht einen Schlüssel „lesen und schreiben“ und das Recht mcp.write;
	// gesperrt am Spiegel und während der Wartung; immer im Protokoll.
	Write bool
	// WriteKey: liest nur, braucht aber trotzdem einen Zugang „Anlegen und ändern“ (eigene Zeiten, Lagerbestand).
	WriteKey bool
	// WritePerm: Recht des KI-Zugangs für dieses Schreibwerkzeug; leer = mcp.write.
	WritePerm string
	// Area: Bereich mit eigenem Schalter (mcp_areas.go); aus = nicht sichtbar, Aufruf nennt den Schalter.
	Area string
	// NeedID: request_id ist Pflicht (Material und Zeit).
	NeedID bool
	// RateClass: "read" (Standard), "write" (Standard bei Write) oder "external"
	// (Fremddatenbank; eigener Takt, im Protokoll).
	RateClass string

	// Needs: Fachrechte für Sichtbarkeit und Aufruf; nil = jeder mit mcp.use.
	Needs func(h *Handler, r *http.Request) bool
	// Run: führt das Werkzeug mit den Rechten der Person aus. Texte mit Verbindungsdaten
	// immer über redactSecrets schicken.
	Run func(h *Handler, r *http.Request, args json.RawMessage) (string, error)
	// AuditArgs: Argumente fürs Protokoll ohne Zellwerte; nil = mcpAuditArgsDefault.
	AuditArgs func(args json.RawMessage) json.RawMessage
	// NoReplay: das Ergebnis enthält Daten aus dem Fremdsystem (z. B. Probezeilen eines
	// Tests) und wird nicht gespeichert. Eine wiederholte request_id bekommt dann nur
	// einen Hinweis (mcpReplayNote) statt des ersten Ergebnisses.
	NoReplay bool
}

// mcpReplayNote: Antwort auf eine wiederholte request_id bei Werkzeugen mit NoReplay.
const mcpReplayNote = "Dieser Auftrag (request_id) ist schon gelaufen. Sein Ergebnis enthält Daten aus dem Fremdsystem und wird deshalb nicht gespeichert – den Stand bitte mit dem passenden Lesewerkzeug (z. B. sync_profile) ansehen."

// errMCPUnclear: derselbe Auftrag (request_id) „läuft“ länger als mcpRunningStale – ob er
// etwas geändert hat, ist unklar. Er wird nie noch einmal ausgeführt.
var errMCPUnclear = errors.New("Dieser Auftrag (request_id) ist schon gelaufen, sein Ausgang ist unklar – er wurde begonnen, aber nicht abgeschlossen. Bitte den Stand mit dem passenden Lesewerkzeug prüfen und den Auftrag, falls nötig, mit einer neuen request_id senden.")

// errMCPFailedBefore: derselbe Auftrag (request_id) ist schon gelaufen und war nicht
// erfolgreich. Er kann vor dem Fehler schon etwas geändert haben – deshalb läuft er mit
// derselben request_id nie noch einmal.
var errMCPFailedBefore = errors.New("Dieser Auftrag (request_id) ist schon gelaufen und war nicht erfolgreich – er kann vor dem Fehler schon etwas geändert haben. Bitte den Stand mit dem passenden Lesewerkzeug prüfen und den Auftrag, falls nötig, mit einer neuen request_id senden.")

// errMCPDoneBefore: derselbe Auftrag (request_id) ist vor mehr als 24 Stunden erfolgreich
// gelaufen; sein Ergebnis wird nicht mehr geliefert, und er läuft nicht noch einmal.
var errMCPDoneBefore = errors.New("Dieser Auftrag (request_id) ist vor mehr als 24 Stunden schon erfolgreich gelaufen und wird nicht noch einmal ausgeführt. Bitte den Stand mit dem passenden Lesewerkzeug prüfen; ein neuer Auftrag braucht eine neue request_id.")

// mcpExternalErrText: Fehlertext im Protokoll für Werkzeuge an Fremddatenbanken – die
// Meldung der Datenbank kann Zellwerte enthalten und wird deshalb nicht gespeichert.
const mcpExternalErrText = "Fehler an der Fremddatenbank"

// errMCPRequestReused: dieselbe request_id kam schon mit anderen Angaben.
var errMCPRequestReused = errors.New("Diese request_id wurde schon für einen anderen Auftrag (andere Angaben) verwendet – bitte für jeden neuen Auftrag eine neue request_id nehmen.")

func (t mcpTool) rateClass() string {
	switch {
	case t.RateClass != "":
		return t.RateClass
	case t.Write:
		return mcpRateWrite
	}
	return mcpRateRead
}

// audited: schreibende Aufrufe und Aufrufe an Fremddatenbanken kommen ins Protokoll.
func (t mcpTool) audited() bool { return t.Write || t.rateClass() == mcpRateExternal }

var (
	mcpRegMu   sync.RWMutex
	mcpRegList []mcpTool
)

// mcpRegister: Werkzeug anmelden (in init()). Doppelte Namen und widersprüchliche
// Angaben sind ein Programmierfehler.
func mcpRegister(t mcpTool) {
	if t.Name == "" || t.Run == nil {
		panic("mcp: Werkzeug ohne Name oder Run")
	}
	if t.Write && t.ReadOnly {
		panic("mcp: Werkzeug " + t.Name + " ist zugleich schreibend und nur lesend")
	}
	switch t.RateClass {
	case "", mcpRateRead, mcpRateWrite, mcpRateExternal:
	default:
		panic("mcp: Werkzeug " + t.Name + " mit unbekannter RateClass " + t.RateClass)
	}
	mcpRegMu.Lock()
	defer mcpRegMu.Unlock()
	for _, o := range mcpRegList {
		if o.Name == t.Name {
			panic("mcp: Werkzeug " + t.Name + " doppelt angemeldet")
		}
	}
	mcpRegList = append(mcpRegList, t)
}

// mcpRegistered: alle angemeldeten Werkzeuge in Anmeldereihenfolge (Kopie).
func mcpRegistered() []mcpTool {
	mcpRegMu.RLock()
	defer mcpRegMu.RUnlock()
	return append([]mcpTool(nil), mcpRegList...)
}

func mcpLookup(name string) (mcpTool, bool) {
	mcpRegMu.RLock()
	defer mcpRegMu.RUnlock()
	for _, t := range mcpRegList {
		if t.Name == name {
			return t, true
		}
	}
	return mcpTool{}, false
}

// Die lesenden Copilot-Werkzeuge (copilot_data.go) – Verhalten wie bisher.
func init() {
	for _, ct := range copilotTools() {
		name := ct.Name
		props := ct.Properties
		if props == nil {
			props = map[string]any{}
		}
		schema := map[string]any{"type": "object", "properties": props}
		if len(ct.Required) > 0 {
			schema["required"] = ct.Required
		}
		mcpRegister(mcpTool{Name: name, Description: ct.Description, Schema: schema, ReadOnly: true, Idempotent: true,
			Run: func(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
				return h.mcpRunCopilot(r, name, args)
			}})
	}
}

// mcpScopeAllows: Schreibwerkzeuge nur mit Schreib-Schlüssel und mcp.write; Einrichten-Werkzeuge
// (auch die lesenden) nur mit dem eigenen Haken und mcp.setup.
func (h *Handler) mcpScopeAllows(r *http.Request, tok mcpToken, t mcpTool) bool {
	if t.Setup {
		return tok.Setup && h.hasPerm(r, permMCPSetup)
	}
	if !t.Write {
		return !t.WriteKey || tok.Scope == mcpScopeWrite
	}
	perm := t.WritePerm
	if perm == "" {
		perm = permMCPWrite
	}
	return tok.Scope == mcpScopeWrite && h.hasPerm(r, perm)
}

// mcpVisible: Werkzeug für diese Person und diesen Schlüssel sichtbar und aufrufbar.
func (h *Handler) mcpVisible(r *http.Request, tok mcpToken, t mcpTool) bool {
	if !h.mcpScopeAllows(r, tok, t) {
		return false
	}
	// Fremddatenbanken: Daten gehen an den KI-Anbieter – immer eigenes Recht.
	if t.rateClass() == mcpRateExternal && !h.hasPerm(r, permMCPReadExternal) {
		return false
	}
	if t.Needs != nil && !t.Needs(h, r) {
		return false
	}
	return t.Area == "" || h.mcpAreaOn(r.Context(), t.Area)
}

// mcpToolSchema: Eingabeschema samt request_id bei schreibenden Werkzeugen.
func (t mcpTool) inputSchema() map[string]any {
	schema := map[string]any{"type": "object"}
	props := map[string]any{}
	for k, v := range t.Schema {
		if k == "properties" {
			if m, ok := v.(map[string]any); ok {
				for pk, pv := range m {
					props[pk] = pv
				}
			}
			continue
		}
		schema[k] = v
	}
	if t.Write {
		if _, ok := props["request_id"]; !ok {
			props["request_id"] = map[string]any{"type": "string", "maxLength": mcpRequestIDMax,
				"description": "Kennung des Auftrags (frei gewählt, bei jedem Aufruf empfohlen, für jeden neuen Auftrag eine neue). Eine Kennung gilt je Werkzeug nur einmal: Derselbe erfolgreiche Auftrag liefert innerhalb von 24 Stunden das erste Ergebnis, statt noch einmal zu schreiben – so schadet ein erneutes Senden nach einem Verbindungsabbruch nicht. War der Auftrag nicht erfolgreich oder ist sein Ausgang unklar, läuft er mit derselben Kennung nie noch einmal. Ohne Kennung läuft jeder Aufruf neu."}
		}
	}
	if t.NeedID {
		req, _ := schema["required"].([]string)
		schema["required"] = append(append([]string{}, req...), "request_id")
	}
	schema["properties"] = props
	return schema
}

func (t mcpTool) listEntry() map[string]any {
	ann := map[string]any{
		"readOnlyHint":    t.ReadOnly,
		"openWorldHint":   t.rateClass() == mcpRateExternal,
		"destructiveHint": !t.ReadOnly && t.Destructive, // Claude verlangt beide Angaben bei jedem Werkzeug
	}
	ann["idempotentHint"] = t.Idempotent
	out := map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.inputSchema(), "annotations": ann}
	if title := mcpToolTitles[t.Name]; title != "" { // ältere Programme lesen den Titel nur aus annotations
		out["title"], ann["title"] = title, title
	}
	return out
}

// mcpListTools: tools/list – nur, was die Person mit diesem Schlüssel aufrufen darf.
func (h *Handler) mcpListTools(r *http.Request, tok mcpToken) []map[string]any {
	out := []map[string]any{}
	for _, t := range mcpRegistered() {
		if h.mcpVisible(r, tok, t) {
			out = append(out, t.listEntry())
		}
	}
	return out
}

// ── Aufruf ──────────────────────────────────────────────────

type mcpCtxKey int

const (
	mcpCtxToken mcpCtxKey = iota
	mcpCtxCall
)

// mcpCallInfo: Angaben eines laufenden Aufrufs, die das Werkzeug ergänzt (angelegte IDs).
type mcpCallInfo struct {
	mu   sync.Mutex
	refs []string
}

// mcpAddRef: angelegte oder geänderte Datensätze fürs Protokoll vermerken (result_ref),
// z. B. mcpAddRef(r, "sync_profile:"+id).
func mcpAddRef(r *http.Request, refs ...string) {
	ci, _ := r.Context().Value(mcpCtxCall).(*mcpCallInfo)
	if ci == nil {
		return
	}
	ci.mu.Lock()
	defer ci.mu.Unlock()
	for _, s := range refs {
		if s = strings.TrimSpace(s); s != "" {
			ci.refs = append(ci.refs, s)
		}
	}
}

func (ci *mcpCallInfo) refText() string {
	ci.mu.Lock()
	defer ci.mu.Unlock()
	return strings.Join(ci.refs, ",")
}

// mcpTokenFrom: Zugangsschlüssel des laufenden Aufrufs (für Werkzeuge).
func mcpTokenFrom(r *http.Request) (mcpToken, bool) {
	t, ok := r.Context().Value(mcpCtxToken).(mcpToken)
	return t, ok
}

// mcpCallTool: tools/call für ein angemeldetes Werkzeug. Liefert das Ergebnis für das
// KI-Werkzeug (Text, isError) – Fehler erscheinen als Werkzeugergebnis, nicht als
// JSON-RPC-Fehler.
func (h *Handler) mcpCallTool(r *http.Request, tok mcpToken, t mcpTool, args json.RawMessage) (string, bool) {
	now := time.Now()
	if !mcpRate.allow(tok.ID, now, mcpPerMinute) {
		return "Zu viele Aufrufe – höchstens 60 je Minute. Bitte kurz warten.", true
	}
	switch t.rateClass() {
	case mcpRateWrite:
		if !mcpRate.allow("w:"+tok.ID, now, mcpWritePerMinute) {
			return fmt.Sprintf("Zu viele schreibende Aufrufe – höchstens %d je Minute. Bitte kurz warten.", mcpWritePerMinute), true
		}
	case mcpRateExternal:
		if !mcpRate.allow("x:"+tok.ID, now, mcpExternalPerMinute) {
			return fmt.Sprintf("Zu viele Abfragen an Fremddatenbanken – höchstens %d je Minute. Bitte kurz warten.", mcpExternalPerMinute), true
		}
	}
	if t.Write {
		if h.Mirror().On {
			return "Dieser Server ist der Spiegel und nimmt keine Änderungen an – bitte die gemeinsame Adresse des PDH nutzen.", true
		}
		if h.MaintLocked() {
			return "Wartung läuft – Änderungen sind gerade gesperrt. Bitte nach der Wartung noch einmal versuchen.", true
		}
	} else if t.audited() && h.Mirror().On {
		// Abfragen an Fremddatenbanken müssen ins Protokoll – das geht am Spiegel nicht.
		return "Fremddatenbanken lassen sich nur über die gemeinsame Adresse des PDH lesen, nicht am Spiegel.", true
	}

	reqID := ""
	if t.Write {
		reqID = mcpRequestID(args)
		if utf8.RuneCountInString(reqID) > mcpRequestIDMax {
			return fmt.Sprintf("request_id zu lang – höchstens %d Zeichen.", mcpRequestIDMax), true
		}
		if t.NeedID && reqID == "" {
			return "Bitte eine neue request_id mitgeben – ohne sie könnte ein wiederholter Aufruf doppelt buchen. Nichts geändert.", true
		}
	}

	ci := &mcpCallInfo{}
	ctx := context.WithValue(r.Context(), mcpCtxToken, tok)
	ctx = context.WithValue(ctx, mcpCtxCall, ci)
	r = r.WithContext(ctx)

	var callID string
	if t.audited() {
		id, prev, found, err := h.mcpAuditBegin(ctx, tok, t.Name, t.auditArgs(args), reqID, mcpArgsHash(args))
		switch {
		case errors.Is(err, errMCPRunning), errors.Is(err, errMCPRequestReused), errors.Is(err, errMCPUnclear),
			errors.Is(err, errMCPFailedBefore), errors.Is(err, errMCPDoneBefore):
			return err.Error(), true
		case err != nil:
			componentLog("mcp").Error().Err(err).Str("werkzeug", t.Name).Msg("mcp protokoll")
			return "Fehler: Der Aufruf lässt sich gerade nicht protokollieren und wird deshalb nicht ausgeführt.", true
		case found:
			// Das gespeicherte Ergebnis nur, wenn die Person das Werkzeug weiterhin
			// aufrufen darf (Fachrechte, Schlüsselart, mcp.write) – wie beim ersten Aufruf.
			if !h.mcpVisible(r, tok, t) {
				return "Keine Berechtigung (mehr) für dieses Werkzeug – das gespeicherte Ergebnis wird nicht gezeigt.", true
			}
			return prev, false
		}
		callID = id
	}

	start := time.Now()
	out, err := h.mcpExec(r, t, args)
	ev := componentLog("mcp").Info()
	if err != nil {
		ev = componentLog("mcp").Warn().Str("fehler", mcpLogErrText(t, err)) // das KI-Werkzeug bekommt mcpErrText
		if a, perr := mcpParseArgs(args); perr == nil {
			for _, k := range []string{"connection_id", "profile_id"} {
				if v := a.Str(k); mcpLooksLikeID(v) {
					ev = ev.Str(k, v)
				}
			}
		}
	}
	ev.Str("user", tok.UserID).Str("schluessel", tok.Prefix).Str("werkzeug", t.Name).Dur("dauer", time.Since(start)).Msg("mcp werkzeug")

	if callID != "" {
		errText := ""
		if err != nil {
			errText = mcpErrText(err)
			if t.rateClass() == mcpRateExternal {
				errText = mcpExternalErrText
			}
		}
		h.mcpAuditFinish(context.WithoutCancel(ctx), callID, err == nil, ci.refText(), mcpKeptResult(t, reqID, out), errText)
	}
	if err != nil {
		var d *mcpDetailError
		if errors.As(err, &d) && t.rateClass() != mcpRateExternal {
			return "Fehler: " + d.msg + "\n" + d.detail, true
		}
		return "Fehler: " + mcpErrText(err), true
	}
	return out, false
}

// mcpDetailError: Fehler mit ausführlicher Liste (z. B. alle Zeilen, die nicht passen). Die
// Liste geht nur ans KI-Werkzeug; ins Protokoll kommt der kurze Text ohne Werte.
type mcpDetailError struct{ msg, detail string }

func (e *mcpDetailError) Error() string { return e.msg }

// mcpKeptResult: was von einem Ergebnis im Protokoll bleibt. Gespeichert wird es nur,
// wo es für eine wiederholte request_id gebraucht wird (schreibende Werkzeuge mit
// request_id). Aufrufe an Fremddatenbanken behalten nur den Aufruf (args, result_ref),
// nie Zeilen aus dem Fremdsystem; Werkzeuge mit NoReplay nur einen Hinweis.
func mcpKeptResult(t mcpTool, reqID, out string) string {
	switch {
	case !t.Write || reqID == "":
		return ""
	case t.NoReplay:
		return mcpReplayNote
	}
	return out
}

// mcpArgsHash: Fingerabdruck der Argumente ohne request_id (Schlüssel sortiert), damit
// eine wiederverwendete request_id mit anderen Angaben auffällt.
func mcpArgsHash(args json.RawMessage) string {
	var in any
	if err := json.Unmarshal(args, &in); err != nil {
		in = string(args)
	}
	if m, ok := in.(map[string]any); ok {
		delete(m, "request_id")
	}
	b, _ := json.Marshal(in)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// mcpExec: Werkzeug mit Zeitlimit; mcpToolFn ersetzt es in Tests.
func (h *Handler) mcpExec(r *http.Request, t mcpTool, args json.RawMessage) (string, error) {
	if h.mcpToolFn != nil {
		return h.mcpToolFn(r, t.Name, args)
	}
	ctx, cancel := context.WithTimeout(r.Context(), mcpToolLimit)
	defer cancel()
	out, err := t.Run(h, r.WithContext(ctx), args)
	if errors.Is(err, context.DeadlineExceeded) {
		return "", errors.New("Zeitlimit überschritten – bitte die Frage enger fassen")
	}
	return out, err
}

// mcpRunCopilot: ein lesendes Copilot-Werkzeug mit den Rechten der Person.
func (h *Handler) mcpRunCopilot(r *http.Request, name string, args json.RawMessage) (string, error) {
	ctx := r.Context()
	u := getUser(r)
	d := &copilotData{h: h, userID: u.ID, scope: h.requestScope(r), can: func(p string) bool { return h.hasPerm(r, p) },
		assetRead: h.mcpIOReadAllow(r)} // Messwerte nur aus Abteilungen mit import.read
	d.limitProjects(r)
	d.limitStock(r)
	out, err := d.exec(ctx, name, args)
	if err == nil && name == "get_record" {
		out = h.mcpAddStand(r, args, out)
	}
	return out, err
}

// mcpAddStand: bei Störung, Ticket und Aufgabe den „stand“ anhängen, den work_update,
// work_finish und work_reopen verlangen – nur, wenn die Person den Vorgang sehen darf.
func (h *Handler) mcpAddStand(r *http.Request, args json.RawMessage, out string) string {
	a, err := mcpParseArgs(args)
	if err != nil {
		return out
	}
	if a.Str("type") == "maintenance" {
		return out + h.mcpMaintDetail(r, strings.ToLower(a.Str("id")))
	}
	kind, err := mcpWorkKind(a)
	if err != nil {
		return out
	}
	id := strings.ToLower(a.Str("id"))
	if p, err := h.workCan(r, kind, id); err != nil || p.Access != appWorkOK {
		return out
	}
	stand, err := h.mcpWorkStand(r.Context(), kind, id)
	if err != nil {
		return out
	}
	return out + "\nstand: " + stand
}

// ── Protokoll (mcp_calls) ───────────────────────────────────

// errMCPRunning: derselbe Auftrag (request_id) läuft noch.
var errMCPRunning = errors.New("Dieser Auftrag (request_id) läuft noch – bitte kurz warten und noch einmal fragen.")

var mcpCleanup struct {
	mu   sync.Mutex
	last time.Time
}

// mcpAuditBegin: Aufruf vormerken (ok = NULL, „läuft“). Eine request_id gilt je Person und
// Werkzeug nur einmal, solange ihre Zeile aufbewahrt wird (90 Tage) – sie wird nie wieder
// frei. Liegt derselbe Auftrag (gleiche Angaben) aus den letzten 24 Stunden erfolgreich
// vor, kommt dessen Ergebnis zurück (found); ist er älter, errMCPDoneBefore. Kam die
// request_id mit anderen Angaben (Fingerabdruck argsHash, steht als "_hash" in args),
// gibt es errMCPRequestReused. War der Auftrag nicht erfolgreich, errMCPFailedBefore (er
// kann vor dem Fehler schon geschrieben haben). „Läuft“ er länger als mcpRunningStale,
// ist sein Ausgang unklar: errMCPUnclear. Ohne Datenbank (nur Tests) wird nichts
// protokolliert.
func (h *Handler) mcpAuditBegin(ctx context.Context, tok mcpToken, tool string, args json.RawMessage, reqID, argsHash string) (id, prev string, found bool, err error) {
	if h.db == nil {
		return "", "", false, nil
	}
	h.mcpAuditCleanup(ctx)
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	var rid any
	if reqID != "" {
		rid = reqID
		var m map[string]any
		if json.Unmarshal(args, &m) == nil && m != nil {
			m["_hash"] = argsHash
			if b, merr := json.Marshal(m); merr == nil {
				args = b
			}
		}
	}
	tokID := any(nil)
	if tok.ID != "" {
		tokID = tok.ID
	}
	userID := any(nil)
	if tok.UserID != "" {
		userID = tok.UserID
	}
	for attempt := 0; attempt < 3; attempt++ {
		err = h.db.QueryRow(ctx, `INSERT INTO mcp_calls (token_id, user_id, tool, args, request_id)
			VALUES ($1::uuid, $2::uuid, $3, $4::jsonb, $5)
			ON CONFLICT (user_id, tool, request_id) WHERE request_id IS NOT NULL DO NOTHING
			RETURNING id::text`, tokID, userID, tool, string(args), rid).Scan(&id)
		if err == nil {
			return id, "", false, nil
		}
		if reqID == "" || !isNoRows(err) {
			return "", "", false, err
		}
		// Gleicher Auftrag schon vorhanden.
		var ok *bool
		var result string
		var created time.Time
		var oldHash string
		qerr := h.db.QueryRow(ctx, `SELECT ok, result, created_at, COALESCE(args->>'_hash', '') FROM mcp_calls
			WHERE user_id = $1::uuid AND tool = $2 AND request_id = $3`, userID, tool, reqID).
			Scan(&ok, &result, &created, &oldHash)
		if qerr != nil {
			if isNoRows(qerr) {
				continue // inzwischen aufgeräumt (nach 90 Tagen) – noch einmal versuchen
			}
			return "", "", false, qerr
		}
		age := time.Since(created)
		switch {
		case oldHash != "" && oldHash != argsHash: // ältere Zeilen ohne Fingerabdruck gelten als gleich
			return "", "", false, errMCPRequestReused
		case ok == nil && age > mcpRunningStale:
			return "", "", false, errMCPUnclear
		case ok == nil:
			return "", "", false, errMCPRunning
		case !*ok:
			return "", "", false, errMCPFailedBefore
		case age > mcpRequestWindow:
			return "", "", false, errMCPDoneBefore
		default:
			return "", result, true, nil
		}
	}
	return "", "", false, errors.New("Auftrag lässt sich nicht vormerken")
}

// mcpAuditFinish: Ergebnis eintragen. Auch fehlgeschlagene Aufträge behalten ihre request_id –
// ein neuer Versuch braucht eine neue (siehe mcpAuditBegin).
func (h *Handler) mcpAuditFinish(ctx context.Context, id string, ok bool, refs, result, errText string) {
	if h.db == nil || id == "" {
		return
	}
	if !ok {
		result = ""
	}
	if len(result) > mcpResultKeep {
		result = truncateUTF8(result, mcpResultKeep)
	}
	if _, err := h.db.Exec(ctx, `UPDATE mcp_calls SET ok = $2, result_ref = $3, result = $4, error = $5, done_at = now()
		WHERE id = $1::uuid`, id, ok, refs, result, errText); err != nil {
		componentLog("mcp").Error().Err(err).Str("aufruf", id).Msg("mcp protokoll abschließen")
	}
}

// mcpAudit: einen fertigen Aufruf in einem Schritt protokollieren (für Werkzeuge, die
// zusätzliche Einträge brauchen, z. B. je Teilschritt).
func (h *Handler) mcpAudit(ctx context.Context, tok mcpToken, tool string, args json.RawMessage, ok bool, refs, errText string) {
	if h.db == nil {
		return
	}
	h.mcpAuditCleanup(ctx)
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	tokID, userID := any(nil), any(nil)
	if tok.ID != "" {
		tokID = tok.ID
	}
	if tok.UserID != "" {
		userID = tok.UserID
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO mcp_calls (token_id, user_id, tool, args, ok, result_ref, error, done_at)
		VALUES ($1::uuid, $2::uuid, $3, $4::jsonb, $5, $6, $7, now())`, tokID, userID, tool, string(args), ok, refs, errText); err != nil {
		componentLog("mcp").Error().Err(err).Str("werkzeug", tool).Msg("mcp protokoll")
	}
}

// mcpAuditCleanup: Einträge älter als 90 Tage löschen – höchstens einmal je Stunde und
// Server.
func (h *Handler) mcpAuditCleanup(ctx context.Context) {
	mcpCleanup.mu.Lock()
	if time.Since(mcpCleanup.last) < time.Hour {
		mcpCleanup.mu.Unlock()
		return
	}
	mcpCleanup.last = time.Now()
	mcpCleanup.mu.Unlock()
	if _, err := h.db.Exec(ctx, `DELETE FROM mcp_calls WHERE created_at < now() - make_interval(days => $1)`, int(mcpCallKeep/(24*time.Hour))); err != nil {
		componentLog("mcp").Warn().Err(err).Msg("mcp protokoll aufräumen")
	}
	// Nicht bestätigte Vorschläge 30 Tage nach Ablauf löschen; angewendete bleiben als
	// Nachweis.
	if _, err := h.db.Exec(ctx, `DELETE FROM mcp_proposals WHERE applied_at IS NULL
		AND expires_at < now() - make_interval(days => $1)`, int(mcpProposalKeep/(24*time.Hour))); err != nil {
		componentLog("mcp").Warn().Err(err).Msg("mcp vorschläge aufräumen")
	}
	// Bestätigte Zeit- und Materialvorschläge: Die Buchung selbst bleibt, der Vorschlag geht nach 90 Tagen.
	if _, err := h.db.Exec(ctx, `DELETE FROM mcp_proposals WHERE kind = ANY($1) AND applied_at < now() - make_interval(days => $2)`,
		[]string{mcpProposalTime, mcpProposalStock}, mcpBookingKeep); err != nil {
		componentLog("mcp").Warn().Err(err).Msg("mcp buchungsvorschläge aufräumen")
	}
	// „Einrichten“: gemerkter alter Stand 90 Tage (mcp_setup_changes.go).
	if _, err := h.db.Exec(ctx, `DELETE FROM mcp_setup_changes WHERE created_at < now() - make_interval(days => $1)`, setupChangeKeep); err != nil {
		componentLog("mcp").Warn().Err(err).Msg("mcp änderungen aufräumen")
	}
}

func truncateUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// mcpRequestID: request_id aus den Argumenten ("" ohne).
func mcpRequestID(args json.RawMessage) string {
	var in struct {
		RequestID any `json:"request_id"`
	}
	_ = json.Unmarshal(args, &in)
	switch v := in.RequestID.(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strings.TrimSpace(fmt.Sprint(v))
	}
	return ""
}

// mcpLogErrText: Fehler fürs Server-Protokoll. Werkzeuge an Fremddatenbanken und
// schreibende Werkzeuge (der Abgleich testet gegen das Fremdsystem) können Meldungen mit
// Zellwerten liefern – davon steht nur ein allgemeiner Text im Protokoll; Fehler der
// PDH-Datenbank (SQLSTATE) bleiben lesbar. Lesende PDH-Werkzeuge melden den Fehler ganz.
func mcpLogErrText(t mcpTool, err error) string {
	if err == nil {
		return ""
	}
	if t.rateClass() == mcpRateExternal {
		return mcpExternalErrText
	}
	if t.Write {
		var pg *pgconn.PgError
		if errors.As(err, &pg) {
			return "PDH-Datenbank: " + pg.Code + " " + pg.Message
		}
		return "Fehler im Werkzeug (Einzelheiten nicht protokolliert)"
	}
	return err.Error()
}

// auditArgs: Argumente fürs Protokoll. Nur Angaben, die im Schema des Werkzeugs stehen
// (Erlaubnisliste); unbekannte entfallen. Mit eigener AuditArgs-Funktion bereitet das
// Werkzeug selbst auf, die Erlaubnisliste gilt trotzdem.
func (t mcpTool) auditArgs(args json.RawMessage) json.RawMessage {
	allow := map[string]bool{}
	if props, ok := t.inputSchema()["properties"].(map[string]any); ok {
		for k := range props {
			allow[k] = true
		}
	}
	delete(allow, "request_id")
	if t.AuditArgs == nil {
		return mcpAuditArgsAllow(args, allow)
	}
	var in map[string]any
	if err := json.Unmarshal(t.AuditArgs(args), &in); err != nil || in == nil {
		return json.RawMessage("{}")
	}
	for k := range in {
		if !allow[k] {
			delete(in, k)
		}
	}
	b, err := json.Marshal(in)
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}

// mcpAuditArgsDefault: Argumente fürs Protokoll ohne Zellwerte (alle Schlüssel der
// obersten Ebene; mcpCallTool beschränkt sie zusätzlich auf das Schema des Werkzeugs).
// Im Klartext (gekürzt) stehen nur Struktur-Angaben: Kennungen (UUIDs unter id, …_id,
// …_ids), table, column, limit, direction, name und ja/nein. Bedingungen und Werte
// (filter, where, query, values, rows, sql, Zugangsdaten …) erscheinen nie, auch nicht
// ihre Länge. Alles andere nur als Art und Länge, z. B. „(Text, 12 Zeichen)“; Objekte und
// Listen darunter nur als „(Objekt, N Schlüssel)“ bzw. „(Liste, N Einträge)“ – außer
// UUID-Listen unter …_ids. request_id steht in einer eigenen Spalte.
func mcpAuditArgsDefault(args json.RawMessage) json.RawMessage {
	return mcpAuditArgsAllow(args, nil)
}

// mcpAuditArgsAllow: wie mcpAuditArgsDefault, oberste Ebene nur mit Schlüsseln aus allow
// (nil = alle).
func mcpAuditArgsAllow(args json.RawMessage, allow map[string]bool) json.RawMessage {
	var in map[string]any
	if err := json.Unmarshal(args, &in); err != nil || in == nil {
		return json.RawMessage("{}")
	}
	delete(in, "request_id")
	out := make(map[string]any, len(in))
	for k, v := range in {
		if allow != nil && !allow[k] {
			continue
		}
		out[k] = mcpAuditValue(k, v, 0)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}

// mcpAuditHidden: Schlüssel, deren Inhalt nie ins Protokoll kommt (Werte, Zeilen,
// Bedingungen mit Vergleichswerten, Abfragen, Zugangsdaten).
var mcpAuditHidden = map[string]bool{"values": true, "value": true, "rows": true, "row": true, "data": true, "cells": true,
	"sample": true, "samples": true, "password": true, "passwort": true, "kennwort": true, "secret": true, "token": true, "sql": true, "query_text": true,
	"dsn": true, "connection_string": true, "connectionstring": true, "api_key": true, "apikey": true,
	"filter": true, "where": true, "query": true, "filter_sql": true}

// mcpAuditPlain: Struktur-Angaben, die im Klartext (gekürzt) ins Protokoll dürfen.
var mcpAuditPlain = map[string]bool{"connection_id": true, "profile_id": true, "limit": true, "direction": true}

// mcpAuditDirections: Werte von direction, die im Klartext ins Protokoll dürfen (feste
// Auswahl). Namen von Tabellen, Spalten oder Profilen kommen nur als Art und Länge
// hinein – sie könnten Zellwerte oder Zugangsdaten sein (Codex Runde 5).
var mcpAuditDirections = map[string]bool{"import": true, "export": true, "herein": true, "hinaus": true, "beides": true}

var mcpUUIDRe = regexp.MustCompile(`^(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// mcpLooksLikeID: Kennung des PDH (UUID).
func mcpLooksLikeID(s string) bool { return mcpUUIDRe.MatchString(strings.TrimSpace(s)) }

// mcpAuditIDKey: Schlüssel einer Kennung (id, …_id, …_ids) – im Klartext nur, wenn der
// Wert eine UUID ist (eine „external_id“ aus dem Fremdsystem ist ein Zellwert).
func mcpAuditIDKey(k string) bool {
	return k == "id" || k == "ids" || strings.HasSuffix(k, "_id") || strings.HasSuffix(k, "_ids")
}

// mcpAuditValue: ein Argument der obersten Ebene fürs Protokoll. Darunter steht nichts im
// Klartext – weder Schlüssel noch Werte: Objekte erscheinen als „(Objekt, N Schlüssel)“,
// Listen als „(Liste, N Einträge)“. Einzige Ausnahme sind Listen unter id/ids/…_ids,
// deren UUIDs im Klartext stehen (andere Einträge nur als Art und Länge). So gelangen auch
// über falsch aufgebaute Argumente keine Zellwerte ins Protokoll – es wird vor der
// Eingabeprüfung des Werkzeugs geschrieben.
func mcpAuditValue(key string, v any, depth int) any {
	k := strings.ToLower(key)
	if mcpAuditHidden[k] {
		return mcpDBHiddenValue
	}
	if b, ok := v.(bool); ok {
		return b
	}
	if v == nil {
		return nil
	}
	if depth > 0 {
		return mcpAuditKind(v)
	}
	plain := mcpAuditPlain[k]
	switch x := v.(type) {
	case []any:
		if !mcpAuditIDKey(k) {
			return mcpAuditKind(x)
		}
		n := len(x)
		if n > 50 {
			x = x[:50]
		}
		l := make([]any, 0, len(x)+1)
		for _, e := range x {
			if s, ok := e.(string); ok && mcpLooksLikeID(s) {
				l = append(l, strings.TrimSpace(s))
				continue
			}
			l = append(l, mcpAuditKind(e))
		}
		if n > 50 {
			l = append(l, fmt.Sprintf("(+%d weitere)", n-50))
		}
		return l
	case string:
		switch {
		case mcpAuditIDKey(k):
			if mcpLooksLikeID(x) {
				return strings.TrimSpace(x)
			}
		case plain && k == "direction" && mcpAuditDirections[x]:
			return x
		}
		return mcpAuditKind(x)
	case float64:
		if k == "limit" && x == math.Trunc(x) && math.Abs(x) <= 1e9 {
			return x
		}
	}
	return mcpAuditKind(v)
}

// mcpAuditKind: nur Art und Länge eines Werts, nie sein Inhalt.
func mcpAuditKind(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case bool:
		return "(ja/nein)"
	case map[string]any:
		return fmt.Sprintf("(Objekt, %d Schlüssel)", len(x))
	case []any:
		if len(x) == 1 {
			return "(Liste, 1 Eintrag)"
		}
		return fmt.Sprintf("(Liste, %d Einträge)", len(x))
	case string:
		return fmt.Sprintf("(Text, %d Zeichen)", utf8.RuneCountInString(x))
	case float64, json.Number:
		return "(Zahl)"
	}
	return "…"
}

// ── Argumente ───────────────────────────────────────────────

// mcpArgs: Argumente eines Werkzeugaufrufs mit bequemen Lesern.
type mcpArgs map[string]any

// mcpParseArgs: Argumente lesen; leere Argumente ergeben eine leere Karte.
func mcpParseArgs(raw json.RawMessage) (mcpArgs, error) {
	a := mcpArgs{}
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return a, nil
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, errors.New("Argumente sind kein JSON-Objekt")
	}
	if a == nil {
		a = mcpArgs{}
	}
	return a, nil
}

// Has: Argument angegeben (auch leer).
func (a mcpArgs) Has(k string) bool { _, ok := a[k]; return ok }

// Str: Text (ohne Leerzeichen am Rand); Zahlen werden als Text gelesen.
func (a mcpArgs) Str(k string) string {
	switch v := a[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return fmt.Sprint(v)
	case bool:
		return fmt.Sprint(v)
	}
	return ""
}

// Int: ganze Zahl zwischen lo und hi, sonst def (auch aus Text wie "20").
func (a mcpArgs) Int(k string, def, lo, hi int) int {
	n := def
	switch v := a[k].(type) {
	case float64:
		n = int(v)
	case string:
		if _, err := fmt.Sscan(strings.TrimSpace(v), &n); err != nil {
			n = def
		}
	default:
		return def
	}
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}

// Bool: wahr bei true, "true", "ja", "1".
func (a mcpArgs) Bool(k string) bool {
	switch v := a[k].(type) {
	case bool:
		return v
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "ja", "1", "yes":
			return true
		}
	case float64:
		return v != 0
	}
	return false
}

// StrList: Liste von Texten (eine einzelne Angabe zählt als Liste mit einem Eintrag),
// leere Einträge entfallen.
func (a mcpArgs) StrList(k string) []string {
	var out []string
	switch v := a[k].(type) {
	case []any:
		for _, e := range v {
			if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case string:
		if s := strings.TrimSpace(v); s != "" {
			out = []string{s}
		}
	}
	return out
}

// Obj: Unterobjekt als mcpArgs (nil, wenn keines).
func (a mcpArgs) Obj(k string) mcpArgs {
	if m, ok := a[k].(map[string]any); ok {
		return mcpArgs(m)
	}
	return nil
}

// Raw: Wert als JSON (nil, wenn nicht angegeben).
func (a mcpArgs) Raw(k string) json.RawMessage {
	v, ok := a[k]
	if !ok {
		return nil
	}
	b, _ := json.Marshal(v)
	return b
}

// mcpToolNames: Namen der angemeldeten Werkzeuge, sortiert (für Wächtertests).
func mcpToolNames() []string {
	var out []string
	for _, t := range mcpRegistered() {
		out = append(out, t.Name)
	}
	sort.Strings(out)
	return out
}
