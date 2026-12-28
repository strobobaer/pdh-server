package web

// KI-Zugang über die Anmeldung am PDH („Connector“, Entwurf
// docs/superpowers/specs/2026-12-05-mcp-connector-schreiben-design.md, Paket 1, Migration 478).
// Claude (Browser, Handy, Desktop, Code) verbindet sich mit https://<PDH>/mcp:
//
//	GET  /.well-known/oauth-protected-resource[/mcp], /.well-known/oauth-authorization-server
//	GET  /oauth/authorize   prüft die Anfrage und merkt sie sich (an den Browser gebunden)
//	GET  /oauth/consent     Freigabeseite (angemeldete Person), POST gibt mit Kennwort frei
//	POST /oauth/token       Code bzw. Erneuerungs-Token gegen ein Zugriffs-Token
//	POST /oauth/revoke
//
// Ab Werk ausgeschaltet. Alle Adressen kommen nur aus der „Öffentlichen Adresse“ (https), nie aus
// der Anfrage. Keine offene Registrierung, feste Rücksprünge; das PDH ruft nichts nach außen ab.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/users"
)

const (
	permMCPConnect = "mcp.connect"

	keyMCPConnector = "mcp_connector" // app_settings: „1“ = Verbindung von außen erlaubt

	mcpKindKey       = "key"
	mcpKindConnector = "connector"

	mcpAccessPrefix  = "pdhmca_"
	mcpRefreshPrefix = "pdhmcr_"

	mcpWindowTTL        = 15 * time.Minute    // „Mit Claude verbinden“
	mcpAuthReqTTL       = 10 * time.Minute    // offene Freigabeanfrage
	mcpCodeTTL          = 60 * time.Second    // Einmal-Code
	mcpAccessTTL        = time.Hour           // Zugriffs-Token
	mcpRefreshGrace     = 60 * time.Second    // voriges Erneuerungs-Token gilt noch
	mcpConnTTL          = 90 * 24 * time.Hour // Verbindung
	mcpMaxPending       = 200                 // offene Freigabeanfragen insgesamt
	mcpMaxPendingSender = 10                  // davon je Absender (IPv6 je /64)
)

// mcpClientIDFixed: Kennung für „Eigene Client-ID“, falls Claude danach fragt.
const mcpClientIDFixed = "pdh-claude"

var mcpRedirects = map[string]bool{
	"https://claude.ai/api/mcp/auth_callback":  true,
	"https://claude.com/api/mcp/auth_callback": true,
}

// mcpLoopbackRe: Claude Code und Claude Desktop am eigenen Rechner – nur der Port ist frei.
var mcpLoopbackRe = regexp.MustCompile(`^http://(localhost|127\.0\.0\.1):[0-9]{1,5}/callback$`)

var mcpChallengeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
var mcpVerifierRe = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

func mcpRedirectOK(u string) bool { return mcpRedirects[u] || mcpLoopbackRe.MatchString(u) }

// mcpClientOK: die feste Kennung oder eine veröffentlichte Kennung (https-Adresse auf claude.ai/claude.com).
func mcpClientOK(id string) bool {
	if id == mcpClientIDFixed {
		return true
	}
	if len(id) > 300 {
		return false
	}
	u, err := url.Parse(id)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Fragment == "" && (u.Host == "claude.ai" || u.Host == "claude.com")
}

// mcpBaseFrom: https-Ursprung aus der „Öffentlichen Adresse“; "" = nicht brauchbar.
func mcpBaseFrom(public string) string {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(public), "/"))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return ""
	}
	return "https://" + u.Host
}

func (h *Handler) mcpPublicBase() string { return mcpBaseFrom(h.mailConfig().PublicURL) }

// mcpConnectorSwitch: Schalter „Verbindung von außen erlauben“. Nicht lesbar = aus.
func (h *Handler) mcpConnectorSwitch(ctx context.Context) bool {
	if h.db == nil {
		return false
	}
	var v string
	if err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, keyMCPConnector).Scan(&v); err != nil {
		return false
	}
	return v == "1"
}

// mcpConnectorOn: Adresse des PDH, wenn die Verbindung von außen gerade geht, sonst "".
func (h *Handler) mcpConnectorOn(ctx context.Context) string {
	base := h.mcpPublicBase()
	if base == "" || !h.mcpConnectorSwitch(ctx) {
		return ""
	}
	return base
}

func mcpRandom(prefix string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b), nil
}

func mcpPKCEOK(verifier, challenge string) bool {
	if !mcpVerifierRe.MatchString(verifier) {
		return false
	}
	s := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(s[:])), []byte(challenge)) == 1
}

// mcpPublicPath: Wege ohne Sitzung (authMiddleware) – sie prüfen sich selbst.
func mcpPublicPath(p string) bool {
	return p == "/oauth/authorize" || p == "/oauth/token" || p == "/oauth/revoke" ||
		p == "/.well-known/oauth-authorization-server" ||
		p == "/.well-known/oauth-protected-resource" || p == "/.well-known/oauth-protected-resource/mcp"
}

// MCPOAuthPublic: Verteiler der Wege ohne Sitzung. Schalter aus: 404.
func (h *Handler) MCPOAuthPublic(w http.ResponseWriter, r *http.Request) {
	base := h.mcpConnectorOn(r.Context())
	if base == "" {
		http.NotFound(w, r)
		return
	}
	get := r.Method == http.MethodGet
	switch {
	case get && strings.HasPrefix(r.URL.Path, "/.well-known/oauth-protected-resource"):
		writeJSON(w, http.StatusOK, map[string]any{"resource": base + "/mcp", "resource_name": "PDH",
			"authorization_servers": []string{base}, "scopes_supported": []string{mcpScopeRead, mcpScopeWrite},
			"bearer_methods_supported": []string{"header"}})
	case get && r.URL.Path == "/.well-known/oauth-authorization-server":
		writeJSON(w, http.StatusOK, map[string]any{"issuer": base,
			"authorization_endpoint": base + "/oauth/authorize", "token_endpoint": base + "/oauth/token",
			"revocation_endpoint": base + "/oauth/revoke", "response_types_supported": []string{"code"},
			"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
			"code_challenge_methods_supported":               []string{"S256"},
			"token_endpoint_auth_methods_supported":          []string{"none"},
			"revocation_endpoint_auth_methods_supported":     []string{"none"},
			"client_id_metadata_document_supported":          true,
			"authorization_response_iss_parameter_supported": true,
			"scopes_supported":                               []string{mcpScopeRead, mcpScopeWrite}})
	case get && r.URL.Path == "/oauth/authorize":
		h.mcpAuthorize(w, r, base)
	case r.Method == http.MethodPost && r.URL.Path == "/oauth/token":
		h.mcpTokenEndpoint(w, r, base)
	case r.Method == http.MethodPost && r.URL.Path == "/oauth/revoke":
		h.mcpRevokeEndpoint(w, r)
	default:
		http.Error(w, "Methode nicht erlaubt", http.StatusMethodNotAllowed)
	}
}

// mcpErrorPage: Fehlerseite im PDH – bei unbekanntem Programm oder Rücksprung wird nie weitergeleitet.
func mcpErrorPage(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	http.Error(w, msg, code)
}

// mcpRedirectBack: zurück zum Programm mit den Angaben (Rücksprung ist vorher geprüft).
func mcpRedirectBack(w http.ResponseWriter, r *http.Request, redirect string, q url.Values) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, redirect+"?"+q.Encode(), http.StatusFound)
}

// mcpStoreAuthReq merkt die Anfrage, solange die Obergrenzen (insgesamt und je Absender) es
// zulassen. Zählen und Einfügen laufen unter einer Sperre, damit gleichzeitige Anfragen die
// Grenzen nicht überholen.
func (h *Handler) mcpStoreAuthReq(ctx context.Context, sender, refHash, cookieHash, client, redirect, state, challenge, scope string) (full bool, err error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('mcp_oauth_requests'))`); err != nil {
		return false, err
	}
	var all, own int
	if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE sender = $1) FROM mcp_oauth_requests WHERE expires_at > now()`, sender).
		Scan(&all, &own); err != nil {
		return false, err
	}
	if all >= mcpMaxPending || own >= mcpMaxPendingSender {
		return true, nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO mcp_oauth_requests (ref_hash, cookie_hash, client_id, redirect_uri, state, code_challenge, scope, expires_at, sender)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now() + make_interval(secs => $8), $9)`,
		refHash, cookieHash, client, redirect, state, challenge, scope, mcpAuthReqTTL.Seconds(), sender); err != nil {
		return false, err
	}
	return false, tx.Commit(ctx)
}

// mcpSwitchInTx: Schalter „Verbindung von außen“ beim Speichern von Code und Token noch einmal
// prüfen; die Zeile bleibt bis zum Ende der Transaktion gesperrt.
func mcpSwitchInTx(ctx context.Context, tx pgx.Tx) error {
	var v string
	err := tx.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1 FOR SHARE`, keyMCPConnector).Scan(&v)
	switch {
	case errors.Is(err, pgx.ErrNoRows), err == nil && v != "1":
		return errMCPOff
	}
	return err
}

func mcpCookieName(ref string) string { return "pdh_oauth_" + mcpHash(ref)[:12] }

// mcpAuthorize: GET /oauth/authorize – prüfen, merken (10 Minuten, an den Browser gebunden) und
// auf die Freigabeseite, die eine Anmeldung verlangt.
func (h *Handler) mcpAuthorize(w http.ResponseWriter, r *http.Request, base string) {
	q := r.URL.Query()
	client, redirect := q.Get("client_id"), q.Get("redirect_uri")
	if !mcpClientOK(client) || !mcpRedirectOK(redirect) {
		componentLog("mcp").Warn().Msg("connector: unbekanntes programm oder rücksprung abgelehnt")
		mcpErrorPage(w, http.StatusBadRequest, "Diese Anfrage kommt nicht von Claude – das PDH verbindet sich nicht.")
		return
	}
	state := q.Get("state")
	if len(state) > 1024 {
		mcpErrorPage(w, http.StatusBadRequest, "Ungültige Anfrage.")
		return
	}
	back := func(code string) {
		v := url.Values{"error": {code}, "iss": {base}}
		if state != "" {
			v.Set("state", state)
		}
		mcpRedirectBack(w, r, redirect, v)
	}
	switch {
	case q.Get("response_type") != "code":
		back("unsupported_response_type")
		return
	case q.Get("code_challenge_method") != "S256" || !mcpChallengeRe.MatchString(q.Get("code_challenge")):
		back("invalid_request")
		return
	case q.Get("resource") != "" && strings.TrimRight(q.Get("resource"), "/") != base+"/mcp":
		back("invalid_target")
		return
	}
	if !mcpRate.allow("oa:"+h.requestOrigin(r).Addr.String(), time.Now(), 20) {
		mcpErrorPage(w, http.StatusTooManyRequests, "Zu viele Anfragen – bitte in einer Minute noch einmal.")
		return
	}
	ctx := r.Context()
	ref, err1 := mcpRandom("")
	cookie, err2 := mcpRandom("")
	if err1 != nil || err2 != nil {
		back("server_error")
		return
	}
	_, _ = h.db.Exec(ctx, `DELETE FROM mcp_oauth_requests WHERE expires_at < now()`)
	_, _ = h.db.Exec(ctx, `DELETE FROM mcp_oauth_codes WHERE expires_at < now() - interval '1 day'`)
	full, err := h.mcpStoreAuthReq(ctx, mcpSender(h.requestOrigin(r).Addr), mcpHash(ref), mcpHash(cookie), client, redirect, state,
		q.Get("code_challenge"), truncateRunes(q.Get("scope"), 200))
	if err != nil {
		componentLog("mcp").Error().Err(err).Msg("connector: anfrage merken")
		back("server_error")
		return
	}
	if full {
		back("temporarily_unavailable")
		return
	}
	// SameSite=Lax: der Rückweg nach der Anmeldung ist ein Seitenaufruf, das Formular kommt vom PDH selbst.
	http.SetCookie(w, &http.Cookie{Name: mcpCookieName(ref), Value: cookie, Path: "/oauth", MaxAge: int(mcpAuthReqTTL.Seconds()),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/oauth/consent?anfrage="+url.QueryEscape(ref), http.StatusFound)
}

// ── Freigabeseite ──────────────────────────────────────────

// mcpConsentData: Inhalt der Freigabeseite (oauth_consent.gohtml, ohne Rahmen).
type mcpConsentData struct {
	Lang             string
	Brand            Branding
	Ref              string
	Person           string
	Target           string // „claude.ai“ bzw. Adresse und Port am eigenen Rechner
	Local            bool   // Rücksprung an ein Programm auf diesem Rechner (nicht nachweislich Claude)
	CanWrite         bool
	CanSetup         bool // Haken „Einrichten“ wählbar (mcp.setup)
	Error            string
	Block            string // Freigabe geht nicht: Grund
	NeedWindow, Gone bool
}

func (d *mcpConsentData) Language() string { return d.Lang }

// mcpConsentBlock: warum die angemeldete Person hier nicht freigeben darf ("" = sie darf).
func (h *Handler) mcpConsentBlock(r *http.Request, u *users.User) string {
	switch {
	case h.Mirror().On:
		return "Dieser Server ist der Spiegel – bitte die gemeinsame Adresse des PDH nutzen."
	case h.MaintLocked():
		return "Wartung läuft – bitte danach noch einmal versuchen."
	case u == nil || u.ID == "" || u.IsSystemUser:
		return "Freigeben kann nur eine Person, kein System- oder Gerätekonto."
	case !h.hasPerm(r, permMCPUse) || !h.hasPerm(r, permMCPConnect):
		return "Dir fehlt das Recht „KI-Zugang (MCP): Claude über die Anmeldung verbinden“."
	}
	if due, _ := h.passwordChangeDue(r, u); due {
		return "Dein Kennwort muss erst gewechselt werden – bitte im PDH neu anmelden und ein neues vergeben."
	}
	if c, err := r.Cookie("pdh_token"); err == nil && c.Value != "" {
		s := h.parseSessionToken(c.Value)
		if s.device != "" || s.tsess != "" || s.override || s.boardVisit || s.amr == "card" {
			return "Nicht am Terminal, am Leitstand oder mit der Karte – bitte am eigenen Gerät anmelden."
		}
	}
	return ""
}

// mcpMayWrite: darf die Person „Anlegen und ändern“ anhaken?
func (h *Handler) mcpMayWrite(r *http.Request) bool {
	return h.hasPerm(r, permMCPWrite) || h.hasPerm(r, permMCPWork)
}

type mcpAuthReq struct {
	ID, Client, Redirect, State, Challenge string
}

// mcpLoadAuthReq: offene Anfrage dieses Browsers; ok=false = unbekannt, abgelaufen oder fremd.
func (h *Handler) mcpLoadAuthReq(r *http.Request, ref string) (q mcpAuthReq, ok bool) {
	if ref == "" || len(ref) > 100 {
		return q, false
	}
	c, err := r.Cookie(mcpCookieName(ref))
	if err != nil {
		return q, false
	}
	var cookieHash string
	if err := h.db.QueryRow(r.Context(), `SELECT id::text, cookie_hash, client_id, redirect_uri, state, code_challenge
		FROM mcp_oauth_requests WHERE ref_hash = $1 AND expires_at > now()`, mcpHash(ref)).
		Scan(&q.ID, &cookieHash, &q.Client, &q.Redirect, &q.State, &q.Challenge); err != nil {
		return q, false
	}
	return q, subtle.ConstantTimeCompare([]byte(mcpHash(c.Value)), []byte(cookieHash)) == 1
}

// mcpWindowOpen: hat die Person „Mit Claude verbinden“ gedrückt (15 Minuten)?
func (h *Handler) mcpWindowOpen(ctx context.Context, uid string) bool {
	var ok bool
	err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mcp_connect_windows WHERE user_id = $1::uuid AND expires_at > now())`, uid).Scan(&ok)
	return err == nil && ok
}

func (h *Handler) renderMCPConsent(w http.ResponseWriter, code int, d *mcpConsentData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Add("Content-Security-Policy", "frame-ancestors 'none'")
	w.Header().Set("Referrer-Policy", "same-origin")
	t, err := h.tmpl.Clone()
	if err != nil {
		http.Error(w, "Seite nicht darstellbar", http.StatusInternalServerError)
		return
	}
	t = bindLang(t, d.Lang)
	if _, err := t.ParseFiles("web/templates/oauth_consent.gohtml"); err != nil {
		componentLog("mcp").Error().Err(err).Msg("connector: freigabeseite")
		http.Error(w, "Seite nicht darstellbar", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(code)
	if err := t.ExecuteTemplate(w, "oauth_consent.gohtml", d); err != nil {
		componentLog("mcp").Error().Err(err).Msg("connector: freigabeseite")
	}
}

func (h *Handler) mcpConsentPage(r *http.Request, ref string) (*mcpConsentData, mcpAuthReq, int) {
	lang := h.requestLang(r)
	d := &mcpConsentData{Lang: lang, Brand: h.branding(), Ref: ref}
	u := getUser(r)
	if u != nil {
		d.Person = workMoveActorName(u.FirstName, u.LastName, u.Username)
	}
	q, ok := h.mcpLoadAuthReq(r, ref)
	if !ok {
		d.Gone = true
		return d, q, http.StatusBadRequest
	}
	if p, err := url.Parse(q.Redirect); err == nil {
		d.Target = p.Host
	}
	d.Local = mcpLoopbackRe.MatchString(q.Redirect)
	if msg := h.mcpConsentBlock(r, u); msg != "" {
		d.Block = tr(lang, msg)
		return d, q, http.StatusForbidden
	}
	if !h.mcpWindowOpen(r.Context(), u.ID) {
		d.NeedWindow = true
		return d, q, http.StatusOK
	}
	d.CanWrite = h.mcpMayWrite(r)
	d.CanSetup = h.hasPerm(r, permMCPSetup)
	return d, q, http.StatusOK
}

// MCPConsentPage: GET /oauth/consent – Freigabeseite (nur angemeldet).
func (h *Handler) MCPConsentPage(w http.ResponseWriter, r *http.Request) {
	if h.mcpConnectorOn(r.Context()) == "" {
		http.NotFound(w, r)
		return
	}
	d, _, code := h.mcpConsentPage(r, r.URL.Query().Get("anfrage"))
	h.renderMCPConsent(w, code, d)
}

// MCPConsentWeb: POST /oauth/consent – Freigeben (immer mit Kennwort) oder Abbrechen.
func (h *Handler) MCPConsentWeb(w http.ResponseWriter, r *http.Request) {
	base := h.mcpConnectorOn(r.Context())
	if base == "" {
		http.NotFound(w, r)
		return
	}
	if foreignOrigin(r, h.mailConfig().PublicURL) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ref := r.FormValue("anfrage")
	d, q, code := h.mcpConsentPage(r, ref)
	if d.Gone || d.Block != "" || d.NeedWindow {
		h.renderMCPConsent(w, code, d)
		return
	}
	ctx := r.Context()
	u := getUser(r)
	v := url.Values{"iss": {base}}
	if q.State != "" {
		v.Set("state", q.State)
	}
	if r.FormValue("decision") != "allow" {
		_, _ = h.db.Exec(ctx, `DELETE FROM mcp_oauth_requests WHERE id = $1::uuid`, q.ID)
		componentLog("mcp").Info().Str("user", u.ID).Msg("connector: freigabe abgelehnt")
		v.Set("error", "access_denied")
		mcpRedirectBack(w, r, q.Redirect, v)
		return
	}
	// Eine Sitzung allein genügt nie: das Kennwort an genau dieser Freigabe, mit der Anmeldebremse.
	if out := h.checkPersonPassword(r, u, r.FormValue("password"), "connector-freigabe", nil); !out.OK {
		d.Error = out.Text(d.Lang)
		h.renderMCPConsent(w, http.StatusUnauthorized, d)
		return
	}
	scope := mcpScopeRead
	if r.FormValue("write") == "1" && h.mcpMayWrite(r) {
		scope = mcpScopeWrite
	}
	authCode, err := h.mcpGrant(ctx, u.ID, q, scope, r.FormValue("setup") == "1" && h.hasPerm(r, permMCPSetup))
	switch {
	case errors.Is(err, errMCPTooMany):
		d.Error = tr(d.Lang, "Höchstens %d gültige Zugänge – bitte unter „KI-Zugang (MCP)“ erst einen zurückziehen.", mcpMaxActive)
		h.renderMCPConsent(w, http.StatusConflict, d)
		return
	case errors.Is(err, errMCPOff):
		http.NotFound(w, r)
		return
	case errors.Is(err, errMCPGone):
		d.Gone = true
		h.renderMCPConsent(w, http.StatusBadRequest, d)
		return
	case err != nil:
		componentLog("mcp").Error().Err(err).Msg("connector: freigeben")
		d.Error = tr(d.Lang, "Nicht gespeichert – bitte noch einmal versuchen.")
		h.renderMCPConsent(w, http.StatusInternalServerError, d)
		return
	}
	componentLog("mcp").Info().Str("user", u.ID).Str("programm", mcpClientName(q.Redirect)).Str("art", scope).Msg("connector: verbindung freigegeben")
	h.systemNotify(context.WithoutCancel(ctx), []string{u.ID}, "KI-Zugang: Neue Verbindung „"+mcpClientName(q.Redirect)+
		"“ freigegeben. Warst du das nicht, zieh sie unter Verwaltung → KI-Zugang (MCP) zurück und ändere dein Kennwort.")
	v.Set("code", authCode)
	mcpRedirectBack(w, r, q.Redirect, v)
}

var (
	errMCPTooMany = errors.New("zu viele zugänge")
	errMCPGone    = errors.New("anfrage weg")
	errMCPOff     = errors.New("verbindung von außen ausgeschaltet")
)

func mcpClientName(redirect string) string {
	if mcpRedirects[redirect] {
		return "Claude"
	}
	// Loopback: welches Programm dort lauscht, weiß das PDH nicht.
	return "Programm am eigenen Rechner"
}

// mcpGrant legt die Verbindung an und gibt den Einmal-Code. Die Anfrage und das 15-Minuten-Fenster
// werden dabei verbraucht.
func (h *Handler) mcpGrant(ctx context.Context, uid string, q mcpAuthReq, scope string, setup ...bool) (string, error) {
	code, err := mcpRandom("")
	if err != nil {
		return "", err
	}
	unusable, err := mcpRandom("") // Verbindungen haben keinen Schlüssel; die Spalte bleibt eindeutig belegt
	if err != nil {
		return "", err
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if err := mcpSwitchInTx(ctx, tx); err != nil {
		return "", err
	}
	var one int
	if err := tx.QueryRow(ctx, `SELECT 1 FROM users WHERE id = $1::uuid FOR UPDATE`, uid).Scan(&one); err != nil {
		return "", err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM mcp_oauth_requests WHERE id = $1::uuid AND expires_at > now()`, q.ID)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return "", errMCPGone
	}
	tag, err = tx.Exec(ctx, `DELETE FROM mcp_connect_windows WHERE user_id = $1::uuid AND expires_at > now()`, uid)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return "", errMCPGone
	}
	if err := mcpRevokeStale(ctx, tx, uid); err != nil { // tote Verbindungen zählen nicht mit
		return "", err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM mcp_tokens WHERE user_id = $1::uuid AND revoked_at IS NULL AND expires_at > now()`, uid).Scan(&n); err != nil {
		return "", err
	}
	if n >= mcpMaxActive {
		return "", errMCPTooMany
	}
	var tokenID string
	if err := tx.QueryRow(ctx, `INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, scope, kind, client_id, expires_at, setup, mfa)
		VALUES ($1::uuid, $2, $3, 'connector', $4, $5, $6, now() + make_interval(secs => $7), $8, $9) RETURNING id::text`,
		uid, mcpClientName(q.Redirect), mcpHash(unusable), scope, mcpKindConnector, q.Client, mcpConnTTL.Seconds(), len(setup) > 0 && setup[0], tfaIsFull(ctx, uid)).Scan(&tokenID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO mcp_oauth_codes (code_hash, token_id, client_id, redirect_uri, code_challenge, expires_at)
		VALUES ($1, $2::uuid, $3, $4, $5, now() + make_interval(secs => $6))`,
		mcpHash(code), tokenID, q.Client, q.Redirect, q.Challenge, mcpCodeTTL.Seconds()); err != nil {
		return "", err
	}
	return code, tx.Commit(ctx)
}

// ── Token ──────────────────────────────────────────────────

func mcpOAuthError(w http.ResponseWriter, code int, kind string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, code, map[string]string{"error": kind})
}

type mcpConn struct {
	ID, UserID, Scope, Client string
	Created                   time.Time
}

// mcpLockConn sperrt die Verbindung (Zeile in mcp_tokens), solange sie gültig ist.
func mcpLockConn(ctx context.Context, tx pgx.Tx, id string) (c mcpConn, err error) {
	err = tx.QueryRow(ctx, `SELECT id::text, user_id::text, scope, client_id, created_at FROM mcp_tokens
		WHERE id = $1::uuid AND kind = 'connector' AND revoked_at IS NULL AND expires_at > now() FOR UPDATE`, id).
		Scan(&c.ID, &c.UserID, &c.Scope, &c.Client, &c.Created)
	return c, err
}

func mcpRevokeConn(ctx context.Context, tx pgx.Tx, id string) error {
	if _, err := tx.Exec(ctx, `UPDATE mcp_tokens SET revoked_at = now() WHERE id = $1::uuid AND revoked_at IS NULL`, id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM mcp_oauth_pairs WHERE token_id = $1::uuid`, id)
	return err
}

// mcpSender: Absender für die Obergrenze offener Anfragen; bei IPv6 zählt das ganze /64.
func mcpSender(a netip.Addr) string {
	a = a.Unmap()
	if a.Is6() {
		if p, err := a.Prefix(64); err == nil {
			return p.String()
		}
	}
	return a.String()
}

// mcpRevokeStale führt Verbindungen als zurückgezogen, die nach einem Kennwort-, Rollen- oder
// Sperrwechsel ohnehin abgelehnt werden (userID leer = alle). Am Spiegel nicht aufrufen.
func mcpRevokeStale(ctx context.Context, db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, userID string) error {
	_, err := db.Exec(ctx, `WITH alt AS (
			UPDATE mcp_tokens t SET revoked_at = now() FROM users u
			WHERE u.id = t.user_id AND t.kind = 'connector' AND t.revoked_at IS NULL AND ($1 = '' OR t.user_id::text = $1)
				AND (NOT u.active OR date_trunc('second', t.created_at) < date_trunc('second', u.tokens_valid_after))
			RETURNING t.id)
		DELETE FROM mcp_oauth_pairs WHERE token_id IN (SELECT id FROM alt)`, userID)
	return err
}

// mcpConnUser: die Person der Verbindung, solange sie angemeldet bleiben darf. Ein neues oder
// zurückgesetztes Kennwort, ein Rollenwechsel oder eine Sperre beenden Verbindungen.
func (h *Handler) mcpConnUser(ctx context.Context, userID string, created time.Time) (*users.User, bool) {
	u, err := h.userByID(ctx, userID)
	if err != nil || u == nil || !u.Active || u.IsSystemUser || u.TokenStale(created.Unix()) || h.rbac == nil {
		return nil, false
	}
	for _, p := range []string{permMCPUse, permMCPConnect} {
		if !h.rbac.HasPermissionForUser(u.ID, string(u.Role), p) {
			return nil, false
		}
	}
	return u, true
}

func (h *Handler) mcpIssuePair(ctx context.Context, tx pgx.Tx, c mcpConn) (map[string]any, error) {
	if err := mcpSwitchInTx(ctx, tx); err != nil {
		return nil, err
	}
	access, err := mcpRandom(mcpAccessPrefix)
	if err != nil {
		return nil, err
	}
	refresh, err := mcpRandom(mcpRefreshPrefix)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO mcp_oauth_pairs (token_id, access_hash, refresh_hash, access_expires)
		VALUES ($1::uuid, $2, $3, now() + make_interval(secs => $4))`, c.ID, mcpHash(access), mcpHash(refresh), mcpAccessTTL.Seconds()); err != nil {
		return nil, err
	}
	return map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": int(mcpAccessTTL.Seconds()),
		"refresh_token": refresh, "scope": c.Scope}, nil
}

func (h *Handler) mcpTokenEndpoint(w http.ResponseWriter, r *http.Request, base string) {
	if !mcpRate.allow("ot:"+h.requestOrigin(r).Addr.String(), time.Now(), 60) {
		w.Header().Set("Retry-After", "60")
		mcpOAuthError(w, http.StatusTooManyRequests, "temporarily_unavailable")
		return
	}
	if h.Mirror().On || h.MaintLocked() {
		mcpOAuthError(w, http.StatusServiceUnavailable, "temporarily_unavailable")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		mcpOAuthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if res := r.PostForm.Get("resource"); res != "" && strings.TrimRight(res, "/") != base+"/mcp" {
		mcpOAuthError(w, http.StatusBadRequest, "invalid_target")
		return
	}
	var (
		out map[string]any
		err error
	)
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		out, err = h.mcpExchangeCode(r.Context(), r.PostForm)
	case "refresh_token":
		out, err = h.mcpRefresh(r.Context(), r.PostForm)
	default:
		mcpOAuthError(w, http.StatusBadRequest, "unsupported_grant_type")
		return
	}
	switch {
	case errors.Is(err, errMCPOff):
		mcpOAuthError(w, http.StatusServiceUnavailable, "temporarily_unavailable")
	case errors.Is(err, errMCPGrant), errors.Is(err, pgx.ErrNoRows):
		mcpOAuthError(w, http.StatusBadRequest, "invalid_grant")
	case err != nil:
		componentLog("mcp").Error().Err(err).Msg("connector: token")
		mcpOAuthError(w, http.StatusInternalServerError, "server_error")
	default:
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		writeJSON(w, http.StatusOK, out)
	}
}

var errMCPGrant = errors.New("invalid_grant")

// mcpExchangeCode: Einmal-Code gegen das erste Paar. Ein zweites Einlösen zieht die Verbindung zurück.
func (h *Handler) mcpExchangeCode(ctx context.Context, f url.Values) (map[string]any, error) {
	hash := mcpHash(f.Get("code"))
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var tokenID string
	if err := tx.QueryRow(ctx, `SELECT token_id::text FROM mcp_oauth_codes WHERE code_hash = $1`, hash).Scan(&tokenID); err != nil {
		return nil, err
	}
	c, err := mcpLockConn(ctx, tx, tokenID)
	if err != nil {
		return nil, err
	}
	var client, redirect, challenge string
	var live, used bool
	if err := tx.QueryRow(ctx, `SELECT client_id, redirect_uri, code_challenge, expires_at > now(), used_at IS NOT NULL
		FROM mcp_oauth_codes WHERE code_hash = $1 FOR UPDATE`, hash).Scan(&client, &redirect, &challenge, &live, &used); err != nil {
		return nil, err
	}
	if f.Get("client_id") != client || f.Get("redirect_uri") != redirect || !mcpPKCEOK(f.Get("code_verifier"), challenge) {
		return nil, errMCPGrant // ohne Nachweis darf niemand die Verbindung beenden
	}
	if used {
		if err := mcpRevokeConn(ctx, tx, c.ID); err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		componentLog("mcp").Warn().Str("user", c.UserID).Str("verbindung", c.ID).Msg("connector: code zweimal eingelöst – verbindung zurückgezogen")
		return nil, errMCPGrant
	}
	if !live {
		return nil, errMCPGrant
	}
	if _, ok := h.mcpConnUser(ctx, c.UserID, c.Created); !ok {
		if mcpRevokeStale(ctx, tx, c.UserID) == nil {
			_ = tx.Commit(ctx)
		}
		return nil, errMCPGrant
	}
	if _, err := tx.Exec(ctx, `UPDATE mcp_oauth_codes SET used_at = now() WHERE code_hash = $1`, hash); err != nil {
		return nil, err
	}
	out, err := h.mcpIssuePair(ctx, tx, c)
	if err != nil {
		return nil, err
	}
	return out, tx.Commit(ctx)
}

// mcpRefresh: Erneuerungs-Token wechselt bei jeder Nutzung. Das vorige gilt noch 60 Sekunden
// (verlorene Antwort, gleichzeitiges Erneuern); danach gilt seine Nutzung als Diebstahl. Es lebt
// immer nur eine Kette: Wird ein Token in der Frist noch einmal eingelöst, ist der zuvor
// ausgestellte Nachfolger abgelöst (sein Zugriffs-Token endet sofort, seine spätere Nutzung nach
// der Frist beendet die Verbindung).
// Die 90 Tage der Verbindung verlängern sich nicht.
func (h *Handler) mcpRefresh(ctx context.Context, f url.Values) (map[string]any, error) {
	hash := mcpHash(f.Get("refresh_token"))
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var pairID, tokenID string
	if err := tx.QueryRow(ctx, `SELECT id::text, token_id::text FROM mcp_oauth_pairs WHERE refresh_hash = $1`, hash).Scan(&pairID, &tokenID); err != nil {
		return nil, err
	}
	c, err := mcpLockConn(ctx, tx, tokenID)
	if err != nil {
		return nil, err
	}
	var rotated, stale bool
	if err := tx.QueryRow(ctx, `SELECT rotated_at IS NOT NULL, COALESCE(rotated_at < now() - make_interval(secs => $2), false)
		FROM mcp_oauth_pairs WHERE id = $1::uuid`, pairID, mcpRefreshGrace.Seconds()).Scan(&rotated, &stale); err != nil {
		return nil, err
	}
	if f.Get("client_id") != c.Client {
		return nil, errMCPGrant
	}
	if stale {
		if err := mcpRevokeConn(ctx, tx, c.ID); err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		componentLog("mcp").Warn().Str("user", c.UserID).Str("verbindung", c.ID).Msg("connector: altes erneuerungs-token benutzt – verbindung beendet")
		return nil, errMCPGrant
	}
	if _, ok := h.mcpConnUser(ctx, c.UserID, c.Created); !ok {
		if mcpRevokeStale(ctx, tx, c.UserID) == nil {
			_ = tx.Commit(ctx)
		}
		return nil, errMCPGrant
	}
	if rotated { // in der Frist noch einmal: den bisherigen Nachfolger ablösen
		if _, err := tx.Exec(ctx, `UPDATE mcp_oauth_pairs SET rotated_at = now(), access_expires = now()
			WHERE token_id = $1::uuid AND rotated_at IS NULL`, c.ID); err != nil {
			return nil, err
		}
	} else if _, err := tx.Exec(ctx, `UPDATE mcp_oauth_pairs SET rotated_at = now() WHERE id = $1::uuid`, pairID); err != nil {
		return nil, err
	}
	out, err := h.mcpIssuePair(ctx, tx, c)
	if err != nil {
		return nil, err
	}
	return out, tx.Commit(ctx)
}

// mcpRevokeEndpoint: POST /oauth/revoke – beendet die Verbindung des Tokens. Immer 200.
func (h *Handler) mcpRevokeEndpoint(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		mcpOAuthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	hash := mcpHash(r.PostForm.Get("token"))
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err == nil {
		defer tx.Rollback(ctx)
		var tokenID string
		err = tx.QueryRow(ctx, `SELECT token_id::text FROM mcp_oauth_pairs WHERE refresh_hash = $1 OR access_hash = $1`, hash).Scan(&tokenID)
		if err == nil {
			if err = mcpRevokeConn(ctx, tx, tokenID); err == nil {
				err = tx.Commit(ctx)
				componentLog("mcp").Info().Str("verbindung", tokenID).Msg("connector: vom programm getrennt")
			}
		}
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		componentLog("mcp").Error().Err(err).Msg("connector: trennen")
		mcpOAuthError(w, http.StatusServiceUnavailable, "temporarily_unavailable")
		return
	}
	w.WriteHeader(http.StatusOK)
}

// ── Seite „KI-Zugang“: verbinden und Schalter ──────────────

// MCPConnectWeb: POST /mcp-zugang/verbinden – öffnet für 15 Minuten die Freigabe des eigenen Kontos.
func (h *Handler) MCPConnectWeb(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	if u == nil || u.ID == "" || u.IsSystemUser || !h.hasPerm(r, permMCPUse) || !h.hasPerm(r, permMCPConnect) || foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	msg := "window"
	if h.mcpConnectorOn(r.Context()) == "" {
		msg = "off"
	} else if _, err := h.db.Exec(r.Context(), `INSERT INTO mcp_connect_windows (user_id, expires_at)
		VALUES ($1::uuid, now() + make_interval(secs => $2))
		ON CONFLICT (user_id) DO UPDATE SET expires_at = EXCLUDED.expires_at`, u.ID, mcpWindowTTL.Seconds()); err != nil {
		componentLog("mcp").Error().Err(err).Msg("connector: freigabe öffnen")
		msg = "error"
	}
	http.Redirect(w, r, "/mcp-zugang?bereich=verbinden&msg="+msg, http.StatusSeeOther)
}

// MCPConnectorSwitchWeb: POST /mcp-zugang/connector – Schalter, nur mcp.admin überall.
func (h *Handler) MCPConnectorSwitchWeb(w http.ResponseWriter, r *http.Request) {
	if !h.mcpAdminAll(r) || foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	on := r.FormValue("on") == "1"
	msg := "saved"
	if on && h.mcpPublicBase() == "" {
		msg = "nohttps"
	} else if _, err := h.db.Exec(r.Context(), `INSERT INTO app_settings (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, keyMCPConnector, strconv.Itoa(map[bool]int{true: 1}[on])); err != nil {
		componentLog("mcp").Error().Err(err).Msg("connector: schalter")
		msg = "error"
	} else {
		componentLog("mcp").Info().Str("user", getUser(r).ID).Bool("an", on).Msg("connector: verbindung von außen umgeschaltet")
	}
	http.Redirect(w, r, "/mcp-zugang?bereich=verbinden&msg="+msg, http.StatusSeeOther)
}
