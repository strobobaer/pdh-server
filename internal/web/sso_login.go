package web

// Anmeldung per SSO: Start, Rückkehr, Prüfung des ID-Tokens, Zuordnung und Abschluss
// (Entwurf docs/superpowers/specs/2026-12-09-sso-oidc-design.md, Abschnitte 5 und 7).

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"
	"golang.org/x/text/unicode/norm"

	"pdh/internal/core/users"
	"pdh/pkg/database"
)

const (
	ssoCookiePlain  = "pdh_sso"
	ssoCookieSecure = "__Host-pdh_sso"
	ssoResultCookie = "pdh_sso_result"
	ssoStateTTL     = 10 * time.Minute
	ssoStartPerMin  = 20
	ssoExpSkew      = 2 * time.Minute // Toleranz für exp und iat (7.6)
	ssoIatMaxAge    = 10 * time.Minute
)

// Festtexte für die Anmeldeseite (Code → Text); den Grund nennt nur das Protokoll.
var ssoMessages = map[string]string{
	"nokonto":     "Für dieses Konto gibt es im PDH kein aktives Konto. Bitte wende dich an deinen PDH-Administrator.",
	"abgebrochen": "Anmeldung abgebrochen.",
	"abgelaufen":  "Anmeldung abgelaufen – bitte noch einmal.",
	"fehler":      "Die Anmeldung konnte nicht geprüft werden. Bitte noch einmal versuchen.",
	"gestoert":    "Anmeldung mit dem Anbieter gerade nicht erreichbar.",
	"gestoert-pw": "Anmeldung mit dem Anbieter gerade nicht erreichbar – bitte mit Kennwort anmelden.",
	"uhrzeit":     "Die Uhrzeit des Servers weicht ab – bitte den Administrator verständigen.",
	"spiegel":     "Am Spiegelserver ist die erste Anmeldung per SSO nicht möglich – bitte den aktiven Server verwenden.",
	"wartung":     "Während der Wartung nicht möglich.",
	"zuviele":     "Zu viele Versuche. Bitte in einer Minute noch einmal.",
	"nichteinger": "Die Anmeldung per SSO ist auf diesem Server nicht eingerichtet.",
	"adresse":     "Diese Adresse ist für die Anmeldung per SSO nicht eingetragen.",
	"bindung":     "Dieses Konto ist schon mit einem anderen Konto verbunden.",
	"verbunden":   "Verbunden.",
	"onlysso":     "Hier ist nur die Anmeldung per SSO erlaubt.",
}

// ── Cookie mit dem Zustand der Anmeldung (7.2) ───────────────

type ssoState struct {
	P        string `json:"p"`
	RU       string `json:"ru"`
	Iss      string `json:"iss"`
	Next     string `json:"n,omitempty"`
	Mode     string `json:"m"` // login | test | link
	UID      string `json:"u,omitempty"`
	Sess     string `json:"se,omitempty"` // Fingerabdruck des Sitzungs-Tokens, mit dem „verbinden“ und „testen“ begannen
	Rev      int    `json:"rv"`           // Stand des Anbieters beim Start (Wechsel von Aussteller oder Mandant ungültig macht den Rückruf)
	T        int64  `json:"t"`
	State    string `json:"s"`
	Nonce    string `json:"o"`
	Verifier string `json:"v"`
}

func (h *Handler) ssoKey(purpose string) []byte {
	k := sha256.Sum256([]byte("pdh/" + purpose + "/v1/" + h.jwtSecret))
	return k[:]
}

func (h *Handler) ssoSeal(purpose string, v any) (string, error) {
	plain, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(h.ssoKey(purpose))
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(gcm.Seal(nonce, nonce, plain, []byte(purpose))), nil
}

func (h *Handler) ssoOpen(purpose, s string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(h.ssoKey(purpose))
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	if len(raw) < gcm.NonceSize() {
		return errors.New("zu kurz")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte(purpose))
	if err != nil {
		return err
	}
	return json.Unmarshal(plain, v)
}

func ssoCookieName(secure bool) string {
	if secure {
		return ssoCookieSecure
	}
	return ssoCookiePlain
}

func ssoSetCookie(w http.ResponseWriter, name, val string, secure bool, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: val, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode})
}

func ssoRandom(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// ── Begrenzung der Starts (7.13) ─────────────────────────────

var ssoStartRate = struct {
	mu sync.Mutex
	m  map[string][]time.Time
}{m: map[string][]time.Time{}}

func ssoStartAllowed(key string, now time.Time) bool {
	ssoStartRate.mu.Lock()
	defer ssoStartRate.mu.Unlock()
	cut := now.Add(-time.Minute)
	l := ssoStartRate.m[key][:0]
	for _, t := range ssoStartRate.m[key] {
		if t.After(cut) {
			l = append(l, t)
		}
	}
	if len(l) >= ssoStartPerMin {
		ssoStartRate.m[key] = l
		return false
	}
	ssoStartRate.m[key] = append(l, now)
	if len(ssoStartRate.m) > 5000 {
		for k, v := range ssoStartRate.m {
			if len(v) == 0 || v[len(v)-1].Before(cut) {
				delete(ssoStartRate.m, k)
			}
		}
	}
	return true
}

// ssoSenderBlocked: ist der Absender wegen Fehlversuchen gesperrt?
func (h *Handler) ssoSenderBlocked(r *http.Request) bool {
	if h.db == nil {
		return false
	}
	store := h.authThrottle()
	now := h.authNow()
	for _, k := range senderKeys(h.requestOrigin(r)) {
		if t, err := store.Blocked(r.Context(), k, now); err == nil && t.After(now) {
			return true
		}
	}
	return false
}

// ssoCountFail zählt einen gescheiterten Rückweg als Fehlversuch des Absenders.
func (h *Handler) ssoCountFail(r *http.Request) {
	if h.db == nil {
		return
	}
	cctx, cancel := authCountCtx(r.Context())
	defer cancel()
	if _, _, err := h.authThrottle().FailBoth(cctx, "", senderKeys(h.requestOrigin(r)), h.authNow()); err != nil {
		componentLog("sso").Warn().Err(err).Msg("sso: fehlversuch nicht gezählt")
	}
}

// ── Start ────────────────────────────────────────────────────

// SSOStart: GET /login/sso/start?p=<anbieter>&next=… (Anmelden).
func (h *Handler) SSOStart(w http.ResponseWriter, r *http.Request) {
	h.ssoBegin(w, r, r.URL.Query().Get("p"), "login", "", loginNext(r.URL.Query().Get("next")))
}

// ssoBegin leitet zum Anbieter. mode: login (Anmeldeseite), test (Anmeldung testen), link (Mein Konto).
// uid: die startende Person bei test und link.
func (h *Handler) ssoBegin(w http.ResponseWriter, r *http.Request, providerID, mode, uid, next string) {
	ctx := r.Context()
	back := func(code string) {
		http.Redirect(w, r, ssoBackURL(mode, code), http.StatusFound)
	}
	if h.MaintLocked() && mode == "login" {
		back("wartung")
		return
	}
	if h.ssoSenderBlocked(r) || !ssoStartAllowed(senderKeys(h.requestOrigin(r))[0], h.authNow()) {
		back("zuviele")
		return
	}
	var p ssoProvider
	found := false
	for _, o := range h.ssoOffered(ctx) {
		if o.ID == providerID {
			p, found = o, true
		}
	}
	if !found && mode == "test" { // Testen geht auch vor dem Einschalten, aber nur mit vollständigen Angaben
		if q, err := h.ssoProviderByID(ctx, providerID); err == nil && h.ssoComplete(q) {
			p, found = h.ssoEffective(q), true
		}
	}
	if !found {
		back("nichteinger")
		return
	}
	base, local := h.ssoBaseFor(r)
	if base == "" {
		back("nichteinger")
		return
	}
	if !local {
		if mode != "login" {
			back("adresse")
			return
		}
		// Anmeldung immer an der öffentlichen Adresse beginnen: Cookie und Sitzung bleiben am selben Host.
		q := url.Values{"p": {providerID}}
		if next != "" && next != "/" {
			q.Set("next", next)
		}
		http.Redirect(w, r, base+"/login/sso/start?"+q.Encode(), http.StatusFound)
		return
	}
	ent, err := h.ssoEndpoints(ctx, p)
	if err != nil {
		componentLog("sso").Warn().Str("anbieter", p.ID).Err(err).Msg("sso: start: discovery")
		if mode == "login" && ssoIsUnavailable(err) {
			if h.ssoOnly(ctx) || h.ssoOnlyFlag(ctx) {
				back("gestoert")
			} else {
				back("gestoert-pw")
			}
			return
		}
		back("fehler")
		return
	}
	st := ssoState{P: p.ID, RU: ssoCallbackURL(base, p.ID), Iss: p.Issuer, Next: next, Mode: mode, UID: uid, T: time.Now().Unix(),
		State: ssoRandom(32), Nonce: ssoRandom(32), Verifier: oauth2.GenerateVerifier(), Rev: p.Rev}
	if mode != "login" { // verbinden und testen laufen nur in der Sitzung, die sie begonnen hat
		if c, err := r.Cookie("pdh_token"); err == nil && c.Value != "" {
			st.Sess = tokenFingerprint(c.Value)
		}
		if st.Sess == "" {
			back("abgelaufen")
			return
		}
	}
	sealed, err := h.ssoSeal("sso-state", st)
	if err != nil {
		back("fehler")
		return
	}
	secure := strings.HasPrefix(base, "https://")
	ssoSetCookie(w, ssoCookieName(secure), sealed, secure, int(ssoStateTTL.Seconds()))
	cfg := &oauth2.Config{ClientID: p.ClientID, ClientSecret: p.ClientSecret, RedirectURL: st.RU,
		Endpoint: oauth2.Endpoint{AuthURL: ent.disc.AuthURL, TokenURL: ent.disc.TokenURL}, Scopes: strings.Fields(p.Scopes)}
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(st.Verifier), oidc.Nonce(st.Nonce),
		oauth2.SetAuthURLParam("response_mode", "query")}
	if p.PromptLogin || mode != "login" {
		pr := "login"
		if p.isEntra() && mode != ssoModeHostTerm { // Terminal zum Host: immer echte Neuanmeldung, auch bei Entra
			pr = "select_account"
		}
		opts = append(opts, oauth2.SetAuthURLParam("prompt", pr))
	}
	if mode == ssoModeHostTerm { // OIDC Core 3.1.2.1: max_age=0 erzwingt die Anmeldung, auth_time wird Pflicht
		opts = append(opts, oauth2.SetAuthURLParam("max_age", "0"))
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, cfg.AuthCodeURL(st.State, opts...), http.StatusFound)
}

// ssoBackURL: wohin ein Fehler führt – die Seite, von der der Weg ausging.
func ssoBackURL(mode, code string) string {
	switch mode {
	case "test":
		return "/admin/sso?sso=" + url.QueryEscape(code)
	case "link":
		return "/account?sso=" + url.QueryEscape(code)
	case ssoModeHostTerm:
		return "/services/terminal?sso=" + url.QueryEscape(code)
	}
	return "/login?sso=" + url.QueryEscape(code)
}

// ── Rückkehr ─────────────────────────────────────────────────

// ssoClaims: die geprüften Angaben aus dem ID-Token.
type ssoClaims struct {
	Issuer, Subject, Email, Name, Pref, Hd, Tid, Oid string
	EmailVerified                                    bool
	Acct                                             int   // -1 = nicht vorhanden
	AuthTime                                         int64 // auth_time (Unix-Sekunden), 0 = nicht vorhanden
}

// ssoLoginLabel fürs Protokoll: Anbieter und E-Mail bzw. Kennung – nie Token, Code, state, nonce.
func ssoLoginLabel(p ssoProvider, c *ssoClaims) string {
	id := ""
	if c != nil {
		id = firstNonEmpty(c.Email, c.Pref, c.Subject)
	}
	return authLogLogin(p.Label + ": " + id)
}

// SSOCallback: GET /login/sso/callback/{id}. Endet immer sofort mit einer Weiterleitung (7.5).
func (h *Handler) SSOCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	secure := h.ssoRequestSecure(r)
	// Cookie lesen und sofort löschen – es gilt genau einmal.
	var st ssoState
	have := false
	// Unter https gilt nur das __Host--Cookie (kein Cookie einer Nachbar-Subdomain); ohne https das einfache.
	{
		name := ssoCookieName(secure)
		if c, err := r.Cookie(name); err == nil {
			if h.ssoOpen("sso-state", c.Value, &st) == nil {
				have = true
			}
			ssoSetCookie(w, name, "", name == ssoCookieSecure, -1)
		}
	}
	mode := "login"
	if have {
		mode = st.Mode
	}
	fail := func(code, reason string, count bool, p *ssoProvider, c *ssoClaims) {
		if count {
			h.ssoCountFail(r)
		}
		login := "sso"
		if p != nil {
			login = ssoLoginLabel(*p, c)
		}
		authLog(r, false, "sso", login, "", "", reason)
		if code == "nokonto" && mode == "login" {
			h.ssoRememberWho(w, r, c)
		}
		if mode == "test" {
			h.ssoStoreTestResult(w, r, st.UID, ssoTestResult{Err: ssoMessages[code], Reason: reason})
		}
		http.Redirect(w, r, ssoBackURL(mode, code), http.StatusFound)
	}
	if !have {
		fail("abgelaufen", "kein oder ungültiges cookie", true, nil, nil)
		return
	}
	id := chi.URLParam(r, "id")
	q := r.URL.Query()
	if time.Since(time.Unix(st.T, 0)) > ssoStateTTL || time.Until(time.Unix(st.T, 0)) > time.Minute {
		fail("abgelaufen", "state-cookie abgelaufen", false, nil, nil)
		return
	}
	if id != st.P { // Mix-up-Schutz (RFC 9700)
		fail("fehler", "anbieter im pfad weicht vom cookie ab", true, nil, nil)
		return
	}
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(st.State)) != 1 || st.State == "" {
		fail("abgelaufen", "state falsch", true, nil, nil)
		return
	}
	if h.MaintLocked() && mode == "login" {
		fail("wartung", "wartung", false, nil, nil)
		return
	}
	if h.ssoSenderBlocked(r) {
		fail("zuviele", "absender gesperrt", false, nil, nil)
		return
	}
	var p ssoProvider
	for _, o := range h.ssoOffered(ctx) {
		if o.ID == st.P {
			p = o
		}
	}
	if p.ID == "" && mode == "test" {
		if qp, err := h.ssoProviderByID(ctx, st.P); err == nil && h.ssoComplete(qp) {
			p = h.ssoEffective(qp)
		}
	}
	if p.ID == "" || p.Issuer != st.Iss {
		fail("nichteinger", "anbieter nicht mehr angeboten oder issuer geändert", false, nil, nil)
		return
	}
	if !h.ssoRedirectAllowed(ctx, st.RU, p.ID) {
		fail("adresse", "rückkehradresse nicht (mehr) erlaubt", true, &p, nil)
		return
	}
	if e := q.Get("error"); e != "" {
		code := "abgebrochen"
		if e == "server_error" || e == "temporarily_unavailable" {
			code = "gestoert"
		}
		fail(code, "anbieter meldet "+truncateRunes(e, 40), false, &p, nil)
		return
	}
	ent, err := h.ssoEndpoints(ctx, p)
	if err != nil {
		code := "fehler"
		if ssoIsOutage(err) {
			code = "gestoert"
		}
		fail(code, "discovery: "+truncateRunes(err.Error(), 80), false, &p, nil)
		return
	}
	if iss := q.Get("iss"); iss != "" && iss != st.Iss {
		fail("fehler", "iss in der antwort weicht ab", true, &p, nil)
		return
	} else if iss == "" && ent.disc.IssParamSupported {
		fail("fehler", "iss in der antwort fehlt", true, &p, nil)
		return
	}
	code := q.Get("code")
	if code == "" || len(code) > 4096 {
		fail("fehler", "kein code", true, &p, nil)
		return
	}
	if st.Mode == "link" || st.Mode == "test" || st.Mode == ssoModeHostTerm {
		// dieselbe, noch gültige (nicht zurückgezogene) Sitzung wie beim Start – nicht nur dieselbe Person
		c, cerr := r.Cookie("pdh_token")
		if cerr != nil || c.Value == "" || st.Sess == "" || tokenFingerprint(c.Value) != st.Sess || st.UID == "" || h.sessionUserID(r) != st.UID {
			fail("abgelaufen", "sitzung wechselte oder endete beim verbinden", false, &p, nil)
			return
		}
	}
	// Code gegen Token tauschen (PKCE) und das ID-Token prüfen.
	cctx, cancel := context.WithTimeout(oidc.ClientContext(ctx, ssoClient()), 3*ssoHTTPTimeout)
	defer cancel()
	cfg := &oauth2.Config{ClientID: p.ClientID, ClientSecret: p.ClientSecret, RedirectURL: st.RU,
		Endpoint: oauth2.Endpoint{AuthURL: ent.disc.AuthURL, TokenURL: ent.disc.TokenURL}}
	tok, err := cfg.Exchange(cctx, code, oauth2.VerifierOption(st.Verifier))
	if err != nil {
		reason := "token-abruf fehlgeschlagen"
		var re *oauth2.RetrieveError
		if errors.As(err, &re) && re.Response != nil {
			reason += ": http " + strconv.Itoa(re.Response.StatusCode)
		}
		fail("fehler", reason, true, &p, nil)
		return
	}
	raw, _ := tok.Extra("id_token").(string)
	claims, why, timeProblem := h.ssoVerifyIDToken(cctx, p, ent, raw, st.Nonce)
	if claims == nil {
		code := "fehler"
		if timeProblem {
			code = "uhrzeit"
			why = "uhrzeit weicht ab: " + why
		}
		fail(code, "id-token: "+why, true, &p, nil)
		return
	}
	if st.Mode == ssoModeHostTerm { // Neuanmeldung für das Terminal zum Host: nur die vorhandene Bindung, nie anlegen
		h.hostTermSSODone(w, r, p, claims, st, fail)
		return
	}
	res := h.ssoResolve(ctx, p, claims, st.Mode, st.UID)
	switch st.Mode {
	case "test":
		h.ssoStoreTestResult(w, r, st.UID, h.ssoTestFrom(ctx, p, claims, res))
		authLog(r, true, "sso-test", ssoLoginLabel(p, claims), st.UID, "", "test ohne sitzung")
		http.Redirect(w, r, "/admin/sso?sso=test", http.StatusFound)
		return
	case "link":
		h.ssoLinkDone(w, r, p, claims, st, res, fail)
		return
	}
	if res.UserID == "" {
		fail(res.Code, res.Reason, res.Count, &p, claims)
		return
	}
	user, err := h.loadAccount(ctx, res.UserID)
	if err != nil || user == nil || !user.Active || user.IsSystemUser {
		fail("nokonto", "konto inaktiv oder systembenutzer", true, &p, claims)
		return
	}
	if ok, why := externalAllows(user, false); !ok { // Zeitarbeitskraft: keine Bindung und keine Sitzung nach dem Einsatzende oder bei „nur Karte“
		fail("nokonto", why, true, &p, claims)
		return
	}
	if res.NewBind {
		if h.Mirror().On {
			fail("spiegel", "erste bindung am spiegel", false, &p, claims)
			return
		}
		if err := h.ssoSaveBinding(ctx, p, claims, user, res.Via, st.Rev, res.ExpectedID); err != nil {
			why := "bindung nicht gespeichert: " + truncateRunes(database.UserError(err).Error(), 80) // nie der Wortlaut der Datenbank
			if errors.Is(err, errSSOProviderChanged) {
				why = "anbieter während der anmeldung geändert"
			}
			fail("bindung", why, true, &p, claims)
			return
		}
		authLog(r, true, "sso-bindung", ssoLoginLabel(p, claims), user.ID, strings.TrimSpace(user.FirstName+" "+user.LastName), "sso-bindung angelegt ("+res.Via+")")
		h.ssoNotifyPerson(ctx, user.ID, ssoNoticeBound(p.Label))
	}
	if h.mirrorLoginRefused(w, r, user, "sso", ssoLoginLabel(p, claims)) {
		return
	}
	if !h.Mirror().On {
		_, _ = h.db.Exec(ctx, `UPDATE sso_identities SET last_login_at = now(), display_name = $3
			WHERE provider_id = $1::uuid AND user_id = $2::uuid`, p.ID, user.ID, truncateRunes(firstNonEmpty(claims.Name, claims.Pref), 120))
	}
	h.ssoFinish(w, r, user, "sso", ssoLoginLabel(p, claims), map[string]interface{}{"sso": p.ID}, st.Next, true)
}

// ssoRequestSecure: kam die Rückkehr über https (Schema der Basis-Adresse, nie ungeprüft X-Forwarded-Proto).
func (h *Handler) ssoRequestSecure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	base, local := h.ssoBaseFor(r)
	if local {
		return strings.HasPrefix(base, "https://")
	}
	return requestIsHTTPS(r)
}

// ssoRedirectAllowed: die Rückkehradresse im Cookie gehört zu den eingetragenen Basis-Adressen.
func (h *Handler) ssoRedirectAllowed(ctx context.Context, ru, providerID string) bool {
	for _, b := range h.ssoBases(ctx) {
		if ru == ssoCallbackURL(b, providerID) {
			return true
		}
	}
	return false
}

// ssoFinish schließt die Anmeldung ab wie die Kennwort-Anmeldung: Sitzung, Cookie, Protokoll, Weiterleitung.
// Gemeinsam für SSO und den Start aus Nextcloud. mfa: zählt als zweiter Faktor – ein SSO-Anbieter ja (was er prüft),
// der Start aus Nextcloud nur nach dem Code. next wird auf lokale Pfade begrenzt.
func (h *Handler) ssoFinish(w http.ResponseWriter, r *http.Request, user *users.User, method, login string, extra map[string]interface{}, next string, mfa bool) {
	if ok, why := externalAllows(user, false); !ok { // Zeitarbeitskraft: Einsatzende und „nur Karte“ gelten auch hier
		authLog(r, false, method, login, user.ID, strings.TrimSpace(user.FirstName+" "+user.LastName), why)
		http.Redirect(w, r, "/login?sso=nokonto", http.StatusFound)
		return
	}
	o := h.requestOrigin(r)
	if mfa {
		tfaFull(r.Context(), user.ID)
	} else {
		tfaLimit(r.Context(), user.ID)
		markTwoFactorHint(w, user.ID)
	}
	ttl, claims := h.browserClaims(r, user, o, mfa, true) // 24 Stunden
	for k, v := range extra {
		claims[k] = v
	}
	token, err := h.issueSessionWith(user, ttl, "sso", o, claims)
	if err != nil {
		authLog(r, false, method, login, user.ID, strings.TrimSpace(user.FirstName+" "+user.LastName), "token: "+err.Error())
		http.Redirect(w, r, "/login?sso=fehler", http.StatusFound)
		return
	}
	setSessionCookie(w, r, &http.Cookie{Value: token, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: "pdh_user_id", Value: user.ID, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	markWelcome(w) // Willkommensklang (sounds.go)
	authLog(r, true, method, login, user.ID, strings.TrimSpace(user.FirstName+" "+user.LastName), "")
	h.resumeOwnDevice(r, user.ID)
	h.scanJumpMark(w, r, user.ID, loginNext(next)) // Sprung vom QR-Code (scan_jump.go)
	http.Redirect(w, r, h.afterLogin(r.Context(), user.ID, loginNext(next)), http.StatusFound)
}

// ── Prüfung des ID-Tokens (7.6) ──────────────────────────────

var ssoAlgs = []string{"RS256", "PS256", "ES256"}

// ssoVerifyIDToken: Unterschrift, iss, aud (go-oidc), dann exp/iat/nonce/azp und bei Entra tid/acct selbst.
// timeProblem: nur die Zeit passte nicht (eigener Protokollgrund).
func (h *Handler) ssoVerifyIDToken(ctx context.Context, p ssoProvider, ent *ssoCacheEntry, raw, nonce string) (c *ssoClaims, why string, timeProblem bool) {
	if raw == "" {
		return nil, "kein id-token", false
	}
	v := oidc.NewVerifier(p.Issuer, ent.keys, &oidc.Config{ClientID: p.ClientID, SupportedSigningAlgs: ssoAlgs, SkipExpiryCheck: true})
	idt, err := v.Verify(ctx, raw)
	if err != nil {
		return nil, truncateRunes(err.Error(), 120), false
	}
	now := time.Now()
	if !idt.Expiry.Add(ssoExpSkew).After(now) {
		return nil, "exp abgelaufen", true
	}
	if idt.IssuedAt.IsZero() || now.Sub(idt.IssuedAt) > ssoIatMaxAge || idt.IssuedAt.Sub(now) > ssoExpSkew {
		return nil, "iat außerhalb", true
	}
	if subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(nonce)) != 1 || nonce == "" {
		return nil, "nonce falsch", false
	}
	var raws struct {
		Azp           string          `json:"azp"`
		Email         string          `json:"email"`
		EmailVerified json.RawMessage `json:"email_verified"`
		Name          string          `json:"name"`
		Pref          string          `json:"preferred_username"`
		Hd            string          `json:"hd"`
		Tid           string          `json:"tid"`
		Oid           string          `json:"oid"`
		Acct          json.RawMessage `json:"acct"`
		Nbf           *float64        `json:"nbf"`
		AuthTime      *float64        `json:"auth_time"`
	}
	if err := idt.Claims(&raws); err != nil {
		return nil, "claims nicht lesbar", false
	}
	if raws.Azp != "" && raws.Azp != p.ClientID {
		return nil, "azp fremd", false
	}
	if len(idt.Audience) > 1 && raws.Azp != p.ClientID { // mehrere aud: azp muss da sein und unsere Client-ID tragen (OIDC Core 3.1.3.7)
		return nil, "azp fehlt bei mehreren aud", false
	}
	if raws.Nbf != nil && time.Unix(int64(*raws.Nbf), 0).Sub(now) > ssoExpSkew { // nicht vor dem Zeitpunkt nbf gültig (mit Uhrtoleranz)
		return nil, "nbf liegt in der zukunft", true
	}
	c = &ssoClaims{Issuer: idt.Issuer, Subject: idt.Subject, Email: strings.TrimSpace(raws.Email), Name: raws.Name, Pref: raws.Pref,
		Hd: raws.Hd, Tid: raws.Tid, Oid: raws.Oid, Acct: -1}
	if raws.AuthTime != nil {
		c.AuthTime = int64(*raws.AuthTime)
	}
	switch strings.Trim(strings.ToLower(string(raws.EmailVerified)), `"`) {
	case "true":
		c.EmailVerified = true
	}
	if len(raws.Acct) > 0 {
		var n int
		if json.Unmarshal(raws.Acct, &n) == nil {
			c.Acct = n
		} else if s := strings.Trim(string(raws.Acct), `"`); s == "0" || s == "1" {
			c.Acct = int(s[0] - '0')
		}
	}
	if p.isEntra() {
		if !strings.EqualFold(c.Tid, p.TenantGUID) {
			return nil, "tid fremd", false
		}
		if !ssoGUIDRe.MatchString(c.Oid) {
			return nil, "oid fehlt", false
		}
		if c.Acct == 1 {
			return nil, "gastkonto (acct=1)", false
		}
	}
	if c.Subject == "" {
		return nil, "sub fehlt", false
	}
	return c, "", false
}

// ── Zuordnung (5) ────────────────────────────────────────────

type ssoResolution struct {
	UserID     string
	NewBind    bool
	Via        string // expected | self
	ExpectedID string // Vormerkung, die diese Bindung verbraucht
	Code       string // bei Ablehnung: Meldung für die Person
	Reason     string // bei Ablehnung: Grund fürs Protokoll
	Count      bool   // zählt als Fehlversuch des Absenders
	Note       string // für „Anmeldung testen“: wie die Zuordnung zustande kommt
}

// ssoBindingKey: die Kennung der Bindung – Entra: Aussteller mit Tenant-GUID und oid, sonst iss und sub.
func ssoBindingKey(p ssoProvider, c *ssoClaims) (issuer, subject string) {
	if p.isEntra() {
		return p.Issuer, strings.ToLower(c.Oid)
	}
	return c.Issuer, c.Subject
}

// ssoNormEmail: Unicode NFC, ASCII-Kleinschreibung, Leerraum weg (FE 18). ok=false: Nicht-ASCII-Zeichen – nie zuordnen.
func ssoNormEmail(s string) (string, bool) {
	s = norm.NFC.String(strings.TrimSpace(s))
	if s == "" || strings.ContainsAny(s, " \t\r\n") || utf8.RuneCountInString(s) != len(s) {
		return "", false
	}
	at := strings.LastIndex(s, "@")
	if at <= 0 || at == len(s)-1 {
		return "", false
	}
	return strings.ToLower(s), true
}

// Arten der Vormerkung (sso_expected.kind): Entra – oid oder UPN; sonst sub oder eine vom Anbieter bestätigte E-Mail.
const (
	ssoExpOID   = "oid"
	ssoExpUPN   = "upn"
	ssoExpSub   = "sub"
	ssoExpEmail = "email"
)

// ssoExpectedKinds: erlaubte Arten für diesen Anbieter.
func ssoExpectedKinds(p ssoProvider) []string {
	if p.isEntra() {
		return []string{ssoExpOID, ssoExpUPN}
	}
	return []string{ssoExpSub, ssoExpEmail}
}

// ssoNormExpected bringt eine eingetragene Kennung in die gespeicherte Form; ok=false: unbrauchbar.
func ssoNormExpected(kind, v string) (string, bool) {
	v = strings.TrimSpace(v)
	switch kind {
	case ssoExpOID:
		if !ssoGUIDRe.MatchString(v) {
			return "", false
		}
		return strings.ToLower(v), true
	case ssoExpUPN, ssoExpEmail:
		return ssoNormEmail(v)
	case ssoExpSub:
		if v == "" || len(v) > 255 || strings.ContainsAny(v, " \t\r\n") {
			return "", false
		}
		return v, true
	}
	return "", false
}

func (h *Handler) ssoResolve(ctx context.Context, p ssoProvider, c *ssoClaims, mode, linkUID string) ssoResolution {
	issuer, subject := ssoBindingKey(p, c)
	// 1. Bindung vorhanden → dieses Konto. Gesucht wird nur beim angebotenen Anbieter (Anbieter-ID, Aussteller, Kennung).
	var uid string
	err := h.db.QueryRow(ctx, `SELECT user_id::text FROM sso_identities WHERE provider_id = $1::uuid AND issuer = $2 AND subject = $3`, p.ID, issuer, subject).Scan(&uid)
	if err == nil {
		if mode == "link" {
			return ssoResolution{Code: "bindung", Reason: "identität schon gebunden", Note: "Diese Identität ist schon mit einem Konto verbunden."}
		}
		return ssoResolution{UserID: uid, Note: "Bindung vorhanden"}
	}
	if !isNoRows(err) {
		componentLog("sso").Error().Err(err).Msg("sso: bindung lesen")
		return ssoResolution{Code: "fehler", Reason: "bindung nicht lesbar"}
	}
	if mode == "link" { // selbst verbinden: die angemeldete Person, keine Suche
		if linkUID == "" {
			return ssoResolution{Code: "abgelaufen", Reason: "keine person"}
		}
		if p.isEntra() {
			if code, why := h.ssoEntraGraphCheck(ctx, c, ""); code != "" {
				return ssoResolution{Code: code, Reason: why}
			}
		}
		return ssoResolution{UserID: linkUID, NewBind: true, Via: "self", Note: "eigene Verbindung"}
	}
	// 2. Keine Bindung: nur eine vom Administrator vorgemerkte Kennung führt zu einem Konto (keine Suche über E-Mail,
	// UPN oder Graph-Mail). Bei Entra prüft Graph zusätzlich Mitglied, aktiviert, kein Gast.
	var rows pgx.Rows
	if p.isEntra() {
		g, code, why := h.ssoEntraGraph(ctx, c)
		if code != "" {
			return ssoResolution{Code: code, Reason: why, Count: code == "nokonto"}
		}
		upn, _ := ssoNormEmail(g.UPN)
		rows, err = h.db.Query(ctx, `SELECT id::text, user_id::text, coalesce(created_by::text, '') FROM sso_expected
			WHERE provider_id = $1::uuid AND ((kind = 'oid' AND value = $2) OR (kind = 'upn' AND value = $3 AND $3 <> ''))
			AND created_at >= now() - $4::interval LIMIT 3`,
			p.ID, strings.ToLower(c.Oid), upn, ssoExpectedTTLSQL)
	} else {
		mail := ""
		if c.EmailVerified { // nur eine vom Anbieter bestätigte E-Mail zählt
			mail, _ = ssoNormEmail(c.Email)
		}
		rows, err = h.db.Query(ctx, `SELECT id::text, user_id::text, coalesce(created_by::text, '') FROM sso_expected
			WHERE provider_id = $1::uuid AND ((kind = 'sub' AND value = $2) OR (kind = 'email' AND value = $3 AND $3 <> ''))
			AND created_at >= now() - $4::interval LIMIT 3`,
			p.ID, c.Subject, mail, ssoExpectedTTLSQL)
	}
	if err != nil {
		return ssoResolution{Code: "fehler", Reason: "vormerkungen nicht lesbar"}
	}
	type cand struct{ id, user, by string }
	var cands []cand
	for rows.Next() {
		var cd cand
		if rows.Scan(&cd.id, &cd.user, &cd.by) == nil {
			cands = append(cands, cd)
		}
	}
	rows.Close()
	if len(cands) != 1 {
		why := "keine vormerkung für diese kennung"
		if len(cands) > 1 {
			why = "mehrere vormerkungen für diese kennung"
		}
		return ssoResolution{Code: "nokonto", Reason: why, Count: true,
			Note: "Für diese Identität ist keine Kennung vorgemerkt – ein Administrator trägt sie am Benutzer ein, oder die Person verbindet sich unter Mein Konto selbst."}
	}
	// Beim Verbrauch neu prüfen: Hat die Person, die vorgemerkt hat, noch „Anmeldung per SSO einrichten“ (überall)
	// und steht sie im Rang noch über dem Konto? Sonst gilt die Vormerkung nicht (und wird entfernt).
	if why := h.ssoExpectedCreatorProblem(ctx, cands[0].by, cands[0].user); why != "" {
		if _, err := h.db.Exec(ctx, `DELETE FROM sso_expected WHERE id = $1::uuid`, cands[0].id); err != nil {
			componentLog("sso").Error().Err(err).Msg("sso: ungültige vormerkung entfernen")
		}
		return ssoResolution{Code: "nokonto", Reason: "vormerkung ungültig: " + why, Count: true,
			Note: "Die Vormerkung gilt nicht mehr (die Person, die sie angelegt hat, darf das nicht mehr). Bitte neu vormerken lassen."}
	}
	var n int // noch keine Bindung dieses Kontos an diesen Anbieter
	if err := h.db.QueryRow(ctx, `SELECT count(*) FROM sso_identities WHERE provider_id = $1::uuid AND user_id = $2::uuid`, p.ID, cands[0].user).Scan(&n); err != nil {
		return ssoResolution{Code: "fehler", Reason: "bindung nicht lesbar"}
	}
	if n > 0 {
		return ssoResolution{Code: "bindung", Reason: "konto schon an andere identität gebunden", Count: true}
	}
	return ssoResolution{UserID: cands[0].user, NewBind: true, Via: "expected", ExpectedID: cands[0].id, Note: "über die vorgemerkte Kennung"}
}

// ssoGraphUser: die Angaben aus Microsoft Graph, die die Zuordnung braucht.
type ssoGraphUser struct {
	UserType, Mail, UPN string
	Enabled             bool
}

func (h *Handler) ssoGraph(ctx context.Context, oid string) (ssoGraphUser, error) {
	if h.ssoGraphHook != nil {
		return h.ssoGraphHook(ctx, oid)
	}
	tok, err := h.microsoftDirectoryToken(ctx)
	if err != nil {
		return ssoGraphUser{}, err
	}
	u := ssoGraphBase + "/users/" + url.PathEscape(oid) + "?$select=userType,accountEnabled,mail,userPrincipalName"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return ssoGraphUser{}, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := ssoClient().Do(req)
	if err != nil {
		return ssoGraphUser{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ssoGraphUser{}, errors.New("graph: http " + strconv.Itoa(resp.StatusCode))
	}
	var g struct {
		UserType string  `json:"userType"`
		Enabled  *bool   `json:"accountEnabled"`
		Mail     *string `json:"mail"`
		UPN      string  `json:"userPrincipalName"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&g); err != nil {
		return ssoGraphUser{}, err
	}
	out := ssoGraphUser{UserType: g.UserType, UPN: g.UPN, Enabled: g.Enabled != nil && *g.Enabled}
	if g.Mail != nil {
		out.Mail = *g.Mail
	}
	return out, nil
}

// ssoEntraGraph: Mitglied, aktiviert, kein Gast – sonst keine Zuordnung (5.2). Fehlt der App-Token: kein Rückfall.
func (h *Handler) ssoEntraGraph(ctx context.Context, c *ssoClaims) (ssoGraphUser, string, string) {
	g, err := h.ssoGraph(ctx, c.Oid)
	if err != nil {
		return g, "nokonto", "graph-prüfung nicht möglich: " + truncateRunes(err.Error(), 80)
	}
	if !strings.EqualFold(g.UserType, "Member") || strings.Contains(strings.ToUpper(g.UPN), "#EXT#") {
		return g, "nokonto", "gastkonto oder kein mitglied"
	}
	if !g.Enabled {
		return g, "nokonto", "konto beim anbieter deaktiviert"
	}
	return g, "", ""
}

// ssoEntraGraphCheck (Selbst verbinden): nur Gast- und Tenant-Prüfung, keine Suche nach E-Mail.
func (h *Handler) ssoEntraGraphCheck(ctx context.Context, c *ssoClaims, _ string) (string, string) {
	_, code, why := h.ssoEntraGraph(ctx, c)
	return code, why
}

var (
	errSSOProviderChanged = errors.New("anbieter wurde während der anmeldung geändert")
	errSSOExpectedGone    = errors.New("vormerkung nicht mehr vorhanden")
)

// ssoSaveBinding speichert die Bindung in einer Transaktion mit gesperrter Anbieter-Zeile: Ein Wechsel von
// Aussteller oder Mandant (rev zählt hoch, die Bindungen werden gelöscht) kann nicht zwischen Prüfung und
// Schreiben liegen. rev ist der Stand beim Start des Ablaufs. expectedID: die Vormerkung, die verbraucht wird
// (genau eine Zeile, sonst Abbruch – eine Vormerkung gilt einmal); beim Selbst-Verbinden entfällt eine vorhandene.
func (h *Handler) ssoSaveBinding(ctx context.Context, p ssoProvider, c *ssoClaims, user *users.User, via string, rev int, expectedID string) error {
	issuer, subject := ssoBindingKey(p, c)
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var cur int
	if err := tx.QueryRow(ctx, `SELECT rev FROM sso_providers WHERE id = $1::uuid FOR SHARE`, p.ID).Scan(&cur); err != nil {
		return err
	}
	if cur != rev {
		return errSSOProviderChanged
	}
	if expectedID != "" {
		tag, err := tx.Exec(ctx, `DELETE FROM sso_expected WHERE id = $1::uuid AND provider_id = $2::uuid AND user_id = $3::uuid`, expectedID, p.ID, user.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errSSOExpectedGone
		}
	} else if _, err := tx.Exec(ctx, `DELETE FROM sso_expected WHERE provider_id = $1::uuid AND user_id = $2::uuid`, p.ID, user.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO sso_identities (provider_id, issuer, subject, user_id, bound_via, display_name, last_login_at)
		VALUES ($1::uuid, $2, $3, $4::uuid, $5, $6, now())`, p.ID, issuer, subject, user.ID, via,
		truncateRunes(firstNonEmpty(c.Name, c.Pref), 120)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ── Anmeldung testen (FE 7) ──────────────────────────────────

type ssoTestResult struct {
	UID                   string
	Err, Reason           string
	Name, Email, Verified string
	Tenant, Guest         string
	Account, Why          string
	At                    int64
	Provider              string
	Note                  string
}

func (h *Handler) ssoTestFrom(ctx context.Context, p ssoProvider, c *ssoClaims, res ssoResolution) ssoTestResult {
	t := ssoTestResult{Provider: p.Label, Name: firstNonEmpty(c.Name, c.Pref), Email: c.Email, Tenant: c.Tid,
		Verified: yesNo(c.EmailVerified), Guest: yesNo(c.Acct == 1), Note: res.Note}
	if res.UserID != "" {
		if u, err := h.loadAccount(ctx, res.UserID); err == nil {
			t.Account = strings.TrimSpace(u.FirstName+" "+u.LastName) + " (" + u.Email + ")"
			if res.NewBind {
				t.Why = "Beim ersten Anmelden würde die Verbindung angelegt: " + res.Note
			} else {
				t.Why = "Dieses Konto ist mit der Identität verbunden."
			}
		}
	} else {
		t.Why = firstNonEmpty(res.Note, ssoMessages[res.Code])
		t.Reason = res.Reason
	}
	return t
}

func yesNo(b bool) string {
	if b {
		return "ja"
	}
	return "nein"
}

func (h *Handler) ssoStoreTestResult(w http.ResponseWriter, r *http.Request, uid string, t ssoTestResult) {
	t.UID, t.At = uid, time.Now().Unix()
	if s, err := h.ssoSeal("sso-result", t); err == nil {
		ssoSetCookie(w, ssoResultCookie, s, h.ssoRequestSecure(r), 300)
	}
}

// ssoTakeTestResult liest das Ergebnis genau für die startende Person und löscht es.
func (h *Handler) ssoTakeTestResult(w http.ResponseWriter, r *http.Request, uid string) *ssoTestResult {
	c, err := r.Cookie(ssoResultCookie)
	if err != nil {
		return nil
	}
	ssoSetCookie(w, ssoResultCookie, "", h.ssoRequestSecure(r), -1)
	var t ssoTestResult
	if h.ssoOpen("sso-result", c.Value, &t) != nil || t.UID != uid || time.Since(time.Unix(t.At, 0)) > 5*time.Minute {
		return nil
	}
	return &t
}

// ssoLinkDone: Rückkehr beim Selbst-Verbinden (Mein Konto).
func (h *Handler) ssoLinkDone(w http.ResponseWriter, r *http.Request, p ssoProvider, c *ssoClaims, st ssoState, res ssoResolution,
	fail func(code, reason string, count bool, p *ssoProvider, c *ssoClaims)) {
	if res.UserID == "" || !res.NewBind {
		fail(firstNonEmpty(res.Code, "bindung"), firstNonEmpty(res.Reason, "verbinden nicht möglich"), false, &p, c)
		return
	}
	if h.Mirror().On {
		fail("spiegel", "verbinden am spiegel", false, &p, c)
		return
	}
	user, err := h.loadAccount(r.Context(), st.UID)
	if err != nil || user == nil || !user.Active || user.IsSystemUser {
		fail("nokonto", "konto nicht verbindbar", false, &p, c)
		return
	}
	if err := h.ssoSaveBinding(r.Context(), p, c, user, "self", st.Rev, ""); err != nil {
		fail("bindung", "bindung nicht gespeichert", false, &p, c)
		return
	}
	authLog(r, true, "sso-bindung", ssoLoginLabel(p, c), user.ID, strings.TrimSpace(user.FirstName+" "+user.LastName), "sso-bindung angelegt (self)")
	h.ssoNotifyPerson(r.Context(), user.ID, ssoNoticeBound(p.Label))
	http.Redirect(w, r, "/account?sso=verbunden", http.StatusFound)
}
