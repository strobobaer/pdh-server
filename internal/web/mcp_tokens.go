package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// Zugangsschlüssel für den KI-Zugang (MCP, mcp.go). Ein Schlüssel gehört einer Person,
// gilt mit ihren Rechten und endet spätestens nach 365 Tagen. Gespeichert wird nur der
// SHA-256; der Schlüssel erscheint einmal direkt nach dem Anlegen.

const (
	mcpTokenPrefix   = "pdhmcp_"
	mcpMaxActive     = 20  // gleichzeitig gültige Schlüssel je Person
	mcpDefaultDays   = 90  // Standard-Laufzeit
	mcpMaxDays       = 365 // längste Laufzeit
	mcpTouchInterval = time.Minute
)

type mcpToken struct {
	ID, UserID, UserName, Name, Prefix string
	Scope                              string // "read" (nur lesen) oder "write" (lesen und schreiben)
	Kind                               string // "key" (Zugangsschlüssel) oder "connector" (Verbindung, mcp_oauth.go)
	Setup                              bool   // Haken „Einrichten“ (mcp_setup.go)
	Created, Expires                   time.Time
	LastUsed, Revoked                  *time.Time
}

// Active: weder abgelaufen noch zurückgezogen.
func (t mcpToken) Active() bool { return t.Revoked == nil && time.Now().Before(t.Expires) }

// Connector: Verbindung über die Anmeldung statt Schlüssel.
func (t mcpToken) Connector() bool { return t.Kind == mcpKindConnector }

// CanWrite: Schlüssel „lesen und schreiben“.
func (t mcpToken) CanWrite() bool { return t.Scope == mcpScopeWrite }

func mcpHash(raw string) string {
	s := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(s[:])
}

// mcpNewSecret: pdhmcp_ + 32 Zufallsbytes (base64url ohne Auffüllung).
func mcpNewSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return mcpTokenPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// mcpBearer: der Schlüssel aus „Authorization: Bearer pdhmcp_…“ ("" ohne).
func mcpBearer(r *http.Request) string {
	hd := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(hd) < 7 || !strings.EqualFold(hd[:7], "bearer ") {
		return ""
	}
	raw := strings.TrimSpace(hd[7:])
	if !(strings.HasPrefix(raw, mcpTokenPrefix) || strings.HasPrefix(raw, mcpAccessPrefix)) || len(raw) > 200 {
		return ""
	}
	return raw
}

// mcpAuth: gültiger Schlüssel einer aktiven Person. Gesperrte oder gelöschte Personen
// lädt userByID nicht – ihr Schlüssel gilt dann sofort nicht mehr.
func (h *Handler) mcpAuth(r *http.Request) (mcpToken, *users.User, bool) {
	raw := mcpBearer(r)
	if raw == "" || h.db == nil {
		return mcpToken{}, nil, false
	}
	ctx := r.Context()
	var t mcpToken
	var last *time.Time
	connector := strings.HasPrefix(raw, mcpAccessPrefix)
	q := `SELECT id::text, user_id::text, name, prefix, scope, kind, created_at, expires_at, last_used_at, setup
		FROM mcp_tokens WHERE token_hash = $1 AND kind = 'key' AND revoked_at IS NULL AND expires_at > now()`
	if connector { // Zugriffs-Token einer Verbindung: nur, solange die Verbindung von außen erlaubt ist
		if h.mcpConnectorOn(ctx) == "" {
			return mcpToken{}, nil, false
		}
		q = `SELECT t.id::text, t.user_id::text, t.name, t.prefix, t.scope, t.kind, t.created_at, t.expires_at, t.last_used_at, t.setup
			FROM mcp_oauth_pairs p JOIN mcp_tokens t ON t.id = p.token_id
			WHERE p.access_hash = $1 AND p.access_expires > now() AND t.kind = 'connector' AND t.revoked_at IS NULL AND t.expires_at > now()`
	}
	err := h.db.QueryRow(ctx, q, mcpHash(raw)).Scan(&t.ID, &t.UserID, &t.Name, &t.Prefix, &t.Scope, &t.Kind, &t.Created, &t.Expires, &last, &t.Setup)
	if err != nil {
		return mcpToken{}, nil, false
	}
	t.LastUsed = last
	ctx, _ = withTFA(ctx)
	var keyMFA bool
	if err := h.db.QueryRow(ctx, `SELECT mfa FROM mcp_tokens WHERE id = $1::uuid`, t.ID).Scan(&keyMFA); err != nil {
		return mcpToken{}, nil, false
	}
	if keyMFA {
		tfaFull(ctx, t.UserID)
	} else {
		tfaLimit(ctx, t.UserID)
	}
	var u *users.User
	if connector {
		var ok bool
		if u, ok = h.mcpConnUser(ctx, t.UserID, t.Created); !ok {
			if !h.Mirror().On {
				_ = mcpRevokeStale(ctx, h.db, t.UserID)
			}
			return mcpToken{}, nil, false
		}
	} else if u, err = h.userByID(ctx, t.UserID); err != nil || u == nil || !u.Active || u.IsSystemUser {
		return mcpToken{}, nil, false
	}
	// Fälliger Kennwortwechsel: wie im Web erst wechseln, vorher nutzt kein Zugang.
	if due, _ := h.passwordChangeDue(r, u); due {
		return mcpToken{}, nil, false
	}
	// Zuletzt genutzt: höchstens einmal je Minute schreiben, am Spiegel nie.
	if !h.Mirror().On && (last == nil || time.Since(*last) > mcpTouchInterval) {
		_, _ = h.db.Exec(ctx, `UPDATE mcp_tokens SET last_used_at = now() WHERE id = $1::uuid`, t.ID)
	}
	return t, u, true
}

// ── Seite „KI-Zugang (MCP)“ ─────────────────────────────────

type MCPAccessData struct {
	BaseData
	Tokens   []mcpToken // eigene
	All      []mcpToken // alle (nur mcp.admin)
	IsAdmin  bool
	NewToken string // nur direkt nach dem Anlegen
	NewName  string
	NewScope string // Art des neuen Schlüssels
	CanWrite bool   // Person hat mcp.write – Art „lesen und schreiben“ wählbar
	Endpoint string // https://…/mcp
	Plain    bool   // Seite über http – Hinweis: nur im Firmennetz
	Msg      string
	ReadErr  bool
	// Verweis auf die Liste „KI-Vorschläge“ (mcp_proposals.go): offene, die die Person sehen darf.
	Proposals    int
	ProposalsErr bool
	// Protokoll (mcp_calls) – nur mit mcp.admin überall.
	Calls     []mcpCallRow
	CallsErr  bool
	LogUser   string // Filter: Person (ID)
	LogTool   string // Filter: Werkzeug
	LogFilter bool
	// Neuer Rahmen (mcp_page.go): gezeigter Abschnitt, gewählter Zugang, Karte „Verbinden“.
	Section string
	Sel     *mcpToken
	Conn    mcpConnView
	Areas   []mcpArea // Schalter je Bereich (nur mcp.admin überall, mcp_areas.go)

	// Einrichten (mcp_setup.go): Haken wählbar, neuer Schlüssel damit, Änderungen mit „Zurücknehmen“.
	CanSetup   bool
	NewSetup   bool
	Changes    []setupChangeView // nur neuer Rahmen
	ChangesErr bool

	Deletes     []mcpDeleteView // eigene Löschanträge der KI (nur neuer Rahmen)
	DeletesOpen int
	DeletesErr  bool
}

// mcpCallRow: eine Zeile des Protokolls. Argumente und Ergebnis zeigt die Seite bewusst
// nicht (args können Kennungen und den Fingerabdruck _hash enthalten, result Daten).
type mcpCallRow struct {
	Created           time.Time
	UserID, UserName  string
	Tool              string
	OK                *bool // nil = läuft (oder abgebrochen)
	Ref, Error        string
	TokenName, Prefix string
	Stale             bool // läuft länger als mcpRunningStale – gilt als abgebrochen
}

// Status: "ok", "error", "aborted" (läuft seit über 10 min) oder "running".
func (c mcpCallRow) Status() string {
	switch {
	case c.OK == nil && c.Stale:
		return "aborted"
	case c.OK == nil:
		return "running"
	case *c.OK:
		return "ok"
	default:
		return "error"
	}
}

const (
	mcpLogLimit    = 200 // Zeilen auf der Seite
	mcpLogErrRunes = 160 // Fehlertext gekürzt
)

var mcpMsgs = map[string]string{
	"revoked": "Zugangsschlüssel zurückgezogen.",
	"unknown": "Diesen Zugangsschlüssel gibt es nicht (mehr).",
	"error":   "Nicht gespeichert – bitte noch einmal versuchen.",
	"window":  "Freigabe ist 15 Minuten offen. Starte jetzt das Verbinden in Claude.",
	"off":     "Verbinden ist nicht eingeschaltet.",

	"del_done":     "Die Aufgabe ist gelöscht.",
	"del_archived": "Wegen Lagerbuchungen wurde die Aufgabe nicht gelöscht, sondern verworfen und archiviert.",
	"del_rejected": "Löschantrag abgelehnt – nichts gelöscht.",
	"del_gone":     "Diesen Löschantrag gibt es nicht (mehr) – er ist entschieden, abgelaufen oder der Zugang wurde zurückgezogen. Nichts gelöscht.",
	"del_sure":     "Bitte zuerst den Haken „Ja, endgültig löschen“ setzen. Nichts gelöscht.",
	"del_denied":   "Du darfst diese Aufgabe nicht (mehr) löschen. Nichts gelöscht.",
	"del_tooling":  "Zur Aufgabe gehört ein Schärfauftrag mit Werkzeugen ohne Ergebnis, an denen du nicht schärfen darfst. Nichts gelöscht.",
	"del_changed":  "Die Aufgabe wurde seit dem Antrag geändert. Nichts gelöscht – bitte bei Bedarf neu beantragen.",
	"del_pw":       "Kennwort falsch. Nichts gelöscht.",
	"del_pwwait":   "Zu viele Fehlversuche – bitte später noch einmal versuchen. Nichts gelöscht.",
	"del_pwdue":    "Dein Kennwort muss erst gewechselt werden. Nichts gelöscht.",
	"del_nopw":     "Ohne Kennwort lässt sich nichts bestätigen. Nichts gelöscht.",
	"del_sso":      "Bei „Nur SSO“ kann nur mit Kennwort-Ausnahme bestätigt werden. Nichts gelöscht.",
	"del_busy":     "Gerade wird gebucht – bitte gleich noch einmal versuchen. Nichts gelöscht.",
	"del_blocked":  "Auf der Aufgabe liegt gebuchte Zeit oder offene Arbeit vom Terminal. Nichts gelöscht.",
	"set_undone":   "Änderung zurückgenommen.",
	"saved":        "Gespeichert.",
	"nohttps":      "Dafür braucht das PDH eine öffentliche https-Adresse (Einstellungen → E-Mail, „Adresse des PDH“).",
}

// mcpEndpoint: Adresse des Endpunkts, wie der Browser das PDH gerade erreicht.
func mcpEndpoint(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/mcp"
}

func (h *Handler) listMCPTokens(ctx context.Context, userID string) ([]mcpToken, error) {
	q := `SELECT t.id::text, t.user_id::text, COALESCE(NULLIF(trim(u.first_name || ' ' || u.last_name), ''), u.username),
		t.name, t.prefix, t.scope, t.kind, t.created_at, t.expires_at, t.last_used_at, t.revoked_at, t.setup
		FROM mcp_tokens t JOIN users u ON u.id = t.user_id`
	args := []any{}
	if !h.Mirror().On {
		if err := mcpRevokeStale(ctx, h.db, userID); err != nil {
			return nil, err
		}
	}
	if userID != "" {
		q += ` WHERE t.user_id = $1::uuid`
		args = append(args, userID)
	}
	q += ` ORDER BY (t.revoked_at IS NULL AND t.expires_at > now()) DESC, t.created_at DESC LIMIT 500`
	rows, err := h.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []mcpToken
	for rows.Next() {
		var t mcpToken
		if err := rows.Scan(&t.ID, &t.UserID, &t.UserName, &t.Name, &t.Prefix, &t.Scope, &t.Kind, &t.Created, &t.Expires, &t.LastUsed, &t.Revoked, &t.Setup); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// mcpAdminAll: Alle Schlüssel sehen und zurückziehen nur mit mcp.admin überall – ein Recht
// nur in einer Abteilung reicht nicht (Schlüssel gehören Personen, nicht Abteilungen).
func (h *Handler) mcpAdminAll(r *http.Request) bool {
	if h.hasPermHook != nil {
		return h.hasPermHook(r, permMCPAdmin)
	}
	if h.rbac == nil {
		return false
	}
	u := getUser(r)
	all, _ := h.rbac.Scope(u.ID, string(u.Role), permMCPAdmin)
	return all
}

func (h *Handler) mcpAccessData(r *http.Request) MCPAccessData {
	d := MCPAccessData{BaseData: h.baseData(r, "mcp", "KI-Zugang (MCP)", "KI-Zugang (MCP)"),
		IsAdmin: h.mcpAdminAll(r), Endpoint: mcpEndpoint(r), CanWrite: h.hasPerm(r, permMCPWrite),
		CanSetup: h.hasPerm(r, permMCPSetup)}
	d.Plain = strings.HasPrefix(d.Endpoint, "http://")
	var err error
	if d.Tokens, err = h.listMCPTokens(r.Context(), getUser(r).ID); err != nil {
		d.ReadErr = true
	}
	if _, d.Proposals, err = h.listMCPProposals(r, false); err != nil {
		componentLog("mcp").Warn().Err(err).Msg("mcp: offene vorschläge zählen")
		d.ProposalsErr = true
	}
	if d.NewFrame {
		if d.Deletes, err = h.listMCPDeletes(r); err != nil {
			componentLog("mcp").Warn().Err(err).Msg("mcp: löschanträge lesen")
			d.DeletesErr = true
		}
		for _, v := range d.Deletes {
			if v.Open {
				d.DeletesOpen++
			}
		}
		if d.Changes, err = h.listSetupChanges(r); err != nil {
			componentLog("mcp").Warn().Err(err).Msg("mcp: änderungen lesen")
			d.ChangesErr = true
		}
	}
	if d.IsAdmin {
		if d.All, err = h.listMCPTokens(r.Context(), ""); err != nil {
			d.ReadErr = true
		}
		q := r.URL.Query()
		if v := strings.TrimSpace(q.Get("person")); v != "" && uuidInPathRe.FindString(v) == v {
			d.LogUser = v
		}
		if v := strings.TrimSpace(q.Get("werkzeug")); v != "" && len(v) <= 80 {
			d.LogTool = v
		}
		d.LogFilter = d.LogUser != "" || d.LogTool != ""
		if d.Calls, err = h.listMCPCalls(r.Context(), d.LogUser, d.LogTool); err != nil {
			componentLog("mcp").Warn().Err(err).Msg("mcp protokoll lesen")
			d.CallsErr = true
		}
	}
	return d
}

// listMCPCalls: die neuesten Einträge aus mcp_calls (höchstens mcpLogLimit), wahlweise nur
// einer Person oder eines Werkzeugs. Liest weder args noch result.
func (h *Handler) listMCPCalls(ctx context.Context, userID, tool string) ([]mcpCallRow, error) {
	rows, err := h.db.Query(ctx, `SELECT c.created_at, COALESCE(c.user_id::text, ''),
		COALESCE(NULLIF(trim(u.first_name || ' ' || u.last_name), ''), u.username, ''),
		c.tool, c.ok, COALESCE(c.result_ref, ''), COALESCE(c.error, ''), COALESCE(t.name, ''), COALESCE(t.prefix, '')
		FROM mcp_calls c
		LEFT JOIN users u ON u.id = c.user_id
		LEFT JOIN mcp_tokens t ON t.id = c.token_id
		WHERE ($1 = '' OR c.user_id::text = $1) AND ($2 = '' OR c.tool = $2)
		ORDER BY c.created_at DESC LIMIT $3`, userID, tool, mcpLogLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []mcpCallRow
	for rows.Next() {
		var c mcpCallRow
		if err := rows.Scan(&c.Created, &c.UserID, &c.UserName, &c.Tool, &c.OK, &c.Ref, &c.Error, &c.TokenName, &c.Prefix); err != nil {
			return nil, err
		}
		out = append(out, mcpLogRow(c, time.Now()))
	}
	return out, rows.Err()
}

// mcpLogRow bereitet eine Zeile für die Anzeige auf: Fehlertexte von Werkzeugen an
// Fremddatenbanken werden ersetzt (die Meldung der Datenbank kann Zellwerte enthalten),
// sonst gekürzt; ein Eintrag, der länger als mcpRunningStale „läuft“, gilt als abgebrochen.
func mcpLogRow(c mcpCallRow, now time.Time) mcpCallRow {
	if c.Error != "" {
		if tl, ok := mcpLookup(c.Tool); ok && tl.rateClass() == mcpRateExternal {
			c.Error = mcpExternalErrText // auch ältere Einträge: Meldung der Datenbank nie zeigen
		}
	}
	c.Error = truncateRunes(c.Error, mcpLogErrRunes)
	c.Stale = c.OK == nil && now.Sub(c.Created) > mcpRunningStale
	return c
}

// mcpShowPage: Abschnitt bestimmen (section erzwingt ihn, z. B. nach dem Anlegen), Rahmen
// anhängen und zeigen.
func (h *Handler) mcpShowPage(w http.ResponseWriter, r *http.Request, d *MCPAccessData, section string) {
	h.mcpPageState(r, d)
	if section != "" {
		d.Section, d.Sel = section, nil
	}
	h.attachMCPFrame(r, d)
	// Wie die Freigabeseite: nirgends einbettbar (Clickjacking auf „Endgültig löschen“, „Verbinden“),
	// auch wenn die Sicherheitsregel aus ist oder nur meldet.
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Add("Content-Security-Policy", "frame-ancestors 'none'")
	h.render(w, "mcp_access", *d)
}

// mcpBack: nach dem Zurückziehen an derselben Stelle bleiben (nur neuer Rahmen schickt „zurueck“).
func mcpBack(r *http.Request, id, msg string) string {
	switch z := r.FormValue("zurueck"); z {
	case "alle", "zugaenge":
		return "/mcp-zugang?bereich=" + z + "&msg=" + msg
	case "detail":
		return "/mcp-zugang?zugang=" + id + "&msg=" + msg
	}
	return "/mcp-zugang?msg=" + msg
}

// MCPAccessPage: GET /mcp-zugang.
func (h *Handler) MCPAccessPage(w http.ResponseWriter, r *http.Request) {
	if !h.canOpenMCPAccess(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	d := h.mcpAccessData(r)
	d.Msg = mcpMsgs[r.URL.Query().Get("msg")]
	h.mcpShowPage(w, r, &d, "")
}

// MCPTokenCreateWeb: POST /mcp-zugang – neuen eigenen Schlüssel anlegen. Die Seite wird
// direkt gezeigt (nicht weitergeleitet), damit der Schlüssel nie in einer Adresse steht.
func (h *Handler) MCPTokenCreateWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permMCPUse) || foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	u := getUser(r)
	if u.ID == "" || u.IsSystemUser {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = "KI-Zugang"
	}
	if len([]rune(name)) > 80 {
		name = string([]rune(name)[:80])
	}
	days, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("days")))
	if days <= 0 {
		days = mcpDefaultDays
	}
	if days > mcpMaxDays {
		days = mcpMaxDays
	}
	// Art: „lesen und schreiben“ nur mit mcp.write, sonst immer „nur lesen“.
	scope := mcpScopeRead
	if strings.TrimSpace(r.FormValue("scope")) == mcpScopeWrite {
		if !h.hasPerm(r, permMCPWrite) {
			http.Error(w, "keine berechtigung", http.StatusForbidden)
			return
		}
		scope = mcpScopeWrite
	}
	// „Einrichten“ ist ein eigener Haken und braucht das Recht mcp.setup.
	setup := r.FormValue("setup") == "1"
	if setup && !h.hasPerm(r, permMCPSetup) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	fail := func(msg string) {
		d := h.mcpAccessData(r)
		d.Msg = msg
		h.mcpShowPage(w, r, &d, "schluessel")
	}
	secret, err := mcpNewSecret()
	if err != nil {
		fail(mcpMsgs["error"])
		return
	}
	// Zählen und Anlegen unter der Sperre der Person: gleichzeitiges Anlegen überschreitet
	// die Höchstzahl nicht.
	added, err := h.mcpInsertToken(ctx, u.ID, name, secret, scope, days, setup)
	if err != nil {
		componentLog("mcp").Error().Err(err).Msg("zugangsschlüssel anlegen")
		fail(mcpMsgs["error"])
		return
	}
	if !added {
		fail("Höchstens " + strconv.Itoa(mcpMaxActive) + " gültige Zugangsschlüssel – bitte erst einen zurückziehen.")
		return
	}
	componentLog("mcp").Info().Str("user", u.ID).Str("name", name).Str("art", scope).Int("tage", days).Msg("zugangsschlüssel angelegt")
	d := h.mcpAccessData(r)
	d.NewToken, d.NewName, d.NewScope, d.NewSetup = secret, name, scope, setup
	w.Header().Set("Cache-Control", "no-store")
	h.mcpShowPage(w, r, &d, "schluessel")
}

func (h *Handler) mcpInsertToken(ctx context.Context, userID, name, secret, scope string, days int, setup ...bool) (bool, error) {
	if scope != mcpScopeWrite {
		scope = mcpScopeRead
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var one int
	if err := tx.QueryRow(ctx, `SELECT 1 FROM users WHERE id = $1::uuid FOR UPDATE`, userID).Scan(&one); err != nil {
		return false, err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM mcp_tokens WHERE user_id = $1::uuid AND revoked_at IS NULL AND expires_at > now()`, userID).Scan(&n); err != nil {
		return false, err
	}
	if n >= mcpMaxActive {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, scope, expires_at, setup, mfa)
		VALUES ($1::uuid, $2, $3, $4, $5, now() + make_interval(days => $6), $7, $8)`,
		userID, name, mcpHash(secret), secret[:len(mcpTokenPrefix)+4], scope, days, len(setup) > 0 && setup[0], tfaIsFull(ctx, userID)); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// MCPTokenRevokeWeb: POST /mcp-zugang/{id}/revoke – eigenen Schlüssel oder (mcp.admin
// überall) jeden Schlüssel zurückziehen.
func (h *Handler) MCPTokenRevokeWeb(w http.ResponseWriter, r *http.Request) {
	isAdmin := h.mcpAdminAll(r)
	if (!h.hasPerm(r, permMCPUse) && !isAdmin) || foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	if !uuidInPathRe.MatchString(id) {
		http.Redirect(w, r, "/mcp-zugang?msg=unknown", http.StatusSeeOther)
		return
	}
	tag, err := h.db.Exec(r.Context(), `UPDATE mcp_tokens SET revoked_at = now()
		WHERE id = $1::uuid AND revoked_at IS NULL AND ($2 OR user_id = $3::uuid)`, id, isAdmin, getUser(r).ID)
	switch {
	case err != nil:
		componentLog("mcp").Error().Err(err).Msg("zugangsschlüssel zurückziehen")
		http.Redirect(w, r, mcpBack(r, id, "error"), http.StatusSeeOther)
	case tag.RowsAffected() == 0:
		http.Redirect(w, r, mcpBack(r, id, "unknown"), http.StatusSeeOther)
	default:
		componentLog("mcp").Info().Str("user", getUser(r).ID).Str("schluessel", id).Msg("zugangsschlüssel zurückgezogen")
		http.Redirect(w, r, mcpBack(r, id, "revoked"), http.StatusSeeOther)
	}
}
