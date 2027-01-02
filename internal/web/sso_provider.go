package web

// Anmeldung per SSO (OpenID Connect), 0.82.143 – Entwurf docs/superpowers/specs/2026-12-09-sso-oidc-design.md.
// Diese Datei: Anbieter (Tabelle sso_providers), Adressen der Rückkehr, eigener http-Client,
// Discovery und Schlüsselsatz (JWKS) je Server zwischengespeichert.

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"pdh/pkg/config"
)

const (
	ssoKindEntra = "entra"
	ssoKindOIDC  = "oidc"

	ssoHTTPTimeout   = 10 * time.Second
	ssoMaxBody       = 1 << 20
	ssoDiscFresh     = time.Hour        // so lange gilt der Zwischenspeicher ohne neuen Abruf
	ssoDiscStale     = 24 * time.Hour   // nach einem Abruffehler weiter nutzbar (FE 13)
	ssoSettingExtra  = "sso_extra_urls" // app_settings: weitere Basis-Adressen, eine je Zeile
	ssoSettingOnly   = "auth_sso_only"  // app_settings: „Nur SSO“
	ssoSettingNCOK   = "sso_nextcloud_allowed"
	ssoSettingOutage = "sso_outage_open_enabled"
)

// Aus Tests umlenkbar: Entra-Anmeldeserver und Microsoft Graph.
var (
	ssoEntraBase = "https://login.microsoftonline.com"
	ssoGraphBase = "https://graph.microsoft.com/v1.0"
)

var ssoGUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ssoProvider ist eine Zeile aus sso_providers (Secret entschlüsselt, bei Entra aus den Server-Einstellungen).
type ssoProvider struct {
	ID, Kind, Label, Issuer, TenantGUID, ClientID, ClientSecret, Scopes string
	PromptLogin, Enabled                                                bool
	Sort, Rev                                                           int
	CheckedAt                                                           *time.Time
	CheckedFP                                                           string
}

// ssoEntraIssuer: Aussteller eines Entra-Tenants (nur mit Tenant-GUID).
func ssoEntraIssuer(guid string) string {
	return strings.TrimRight(ssoEntraBase, "/") + "/" + guid + "/v2.0"
}

func (p ssoProvider) isEntra() bool { return p.Kind == ssoKindEntra }

// effective setzt bei Entra Aussteller, Client-ID und Secret aus den Server-Einstellungen.
func (h *Handler) ssoEffective(p ssoProvider) ssoProvider {
	if !p.isEntra() {
		return p
	}
	m := h.microsoftCfg()
	p.ClientID, p.ClientSecret = strings.TrimSpace(m.ClientID), m.ClientSecret
	if p.TenantGUID != "" {
		p.Issuer = ssoEntraIssuer(p.TenantGUID)
	} else {
		p.Issuer = ""
	}
	return p
}

// ssoFingerprint: Fingerabdruck der Werte, die „Prüfen“ geprüft hat. Das Client-Secret gehört nicht dazu – „Prüfen“
// kann es nicht testen, und ein erneuertes Secret soll den Anbieter nicht abschalten (Sicherheitsprüfung Punkt 3).
// Bei einem Wechsel von Aussteller oder Mandant muss das Secret ohnehin neu eingegeben werden (SSOProviderSave).
func (h *Handler) ssoFingerprint(p ssoProvider) string {
	e := h.ssoEffective(p)
	sum := sha256.Sum256([]byte(strings.Join([]string{e.Kind, e.Issuer, e.TenantGUID, e.ClientID, h.microsoftCfg().TenantID}, "\x00")))
	return hex.EncodeToString(sum[:8])
}

// complete: alle Angaben da (bei Entra: Tenant, Client-ID, Secret und die beim Prüfen ermittelte GUID).
func (h *Handler) ssoComplete(p ssoProvider) bool {
	e := h.ssoEffective(p)
	if e.isEntra() {
		return e.TenantGUID != "" && e.ClientID != "" && e.ClientSecret != "" && strings.TrimSpace(h.microsoftCfg().TenantID) != ""
	}
	return e.Issuer != "" && e.ClientID != "" && e.ClientSecret != ""
}

// ssoChecked: letzter „Prüfen“ war grün und die geprüften Werte gelten noch.
func (h *Handler) ssoChecked(p ssoProvider) bool {
	return p.CheckedAt != nil && p.CheckedFP != "" && p.CheckedFP == h.ssoFingerprint(p)
}

const ssoProviderCols = `id::text, kind, label, issuer, tenant_guid, client_id, client_secret, scopes,
	prompt_login, enabled, sort, checked_at, checked_fp, rev`

func (h *Handler) ssoScan(row interface{ Scan(...any) error }) (ssoProvider, error) {
	var p ssoProvider
	var secret string
	if err := row.Scan(&p.ID, &p.Kind, &p.Label, &p.Issuer, &p.TenantGUID, &p.ClientID, &secret, &p.Scopes,
		&p.PromptLogin, &p.Enabled, &p.Sort, &p.CheckedAt, &p.CheckedFP, &p.Rev); err != nil {
		return p, err
	}
	if secret != "" {
		plain, err := config.DecryptSecret(secret)
		if err != nil {
			componentLog("sso").Warn().Str("anbieter", p.ID).Err(err).Msg("sso: client-secret nicht entschlüsselbar")
			plain = ""
		}
		p.ClientSecret = plain
	}
	return p, nil
}

// ssoProviders: alle Anbieter, Microsoft zuerst.
func (h *Handler) ssoProviders(ctx context.Context) ([]ssoProvider, error) {
	rows, err := h.db.Query(ctx, `SELECT `+ssoProviderCols+` FROM sso_providers ORDER BY (kind = 'entra') DESC, sort, label`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ssoProvider
	for rows.Next() {
		p, err := h.ssoScan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (h *Handler) ssoProviderByID(ctx context.Context, id string) (ssoProvider, error) {
	if !ssoGUIDRe.MatchString(id) {
		return ssoProvider{}, errors.New("unbekannter anbieter")
	}
	return h.ssoScan(h.db.QueryRow(ctx, `SELECT `+ssoProviderCols+` FROM sso_providers WHERE id = $1::uuid`, id))
}

// ssoOffered: Anbieter, die auf der Anmeldeseite angeboten werden – eingeschaltet und vollständig
// eingerichtet (mit Secret im Klartext, für den Ablauf). Fehler beim Lesen: keine.
func (h *Handler) ssoOffered(ctx context.Context) []ssoProvider {
	if h.db == nil {
		return nil
	}
	all, err := h.ssoProviders(ctx)
	if err != nil {
		componentLog("sso").Warn().Err(err).Msg("sso: anbieter nicht lesbar")
		return nil
	}
	var out []ssoProvider
	for _, p := range all {
		// Microsoft nur mit gültigem „Prüfen“: ändern sich Tenant, Client-ID oder Secret in den Server-Einstellungen,
		// gilt der Anbieter wieder als ungeprüft und wird nicht angeboten, bis neu geprüft wurde.
		if p.Enabled && h.ssoComplete(p) && (!p.isEntra() || h.ssoChecked(p)) {
			out = append(out, h.ssoEffective(p))
		}
	}
	return out
}

// ── Adressen der Rückkehr (7.3) ──────────────────────────────

// ssoBases: PDH_PUBLIC_URL und PDH_APP_URL plus die „weiteren Adressen“ (nur Schema und Host, ohne Pfad).
func (h *Handler) ssoBases(ctx context.Context) []string {
	var out []string
	add := func(raw string) {
		if b := ssoCleanBase(raw); b != "" {
			for _, o := range out {
				if o == b {
					return
				}
			}
			out = append(out, b)
		}
	}
	add(h.mailConfig().PublicURL)
	add(h.mailConfig().AppURL)
	for _, l := range strings.Split(h.appSetting(ctx, ssoSettingExtra, ""), "\n") {
		add(l)
	}
	return out
}

// ssoCleanBase: „https://host[:port]“ – nur https oder (Firmennetz) http; sonst "".
func ssoCleanBase(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 200 {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	if u.Scheme == "http" && !ssoPrivateHost(u.Hostname()) {
		return ""
	}
	return u.Scheme + "://" + strings.ToLower(u.Host)
}

// ssoPrivateHost: nur localhost, 127.0.0.0/8 und ::1 dürfen http nutzen (Labor). Kein Sonderweg für
// „interne“ Namen oder private Adressen – Aussteller, Token-Endpunkt, Schlüssel und Rückruf laufen sonst nur über https.
func ssoPrivateHost(host string) bool {
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ssoEndpointOK: Adresse eines Endpunkts aus der Discovery – https (oder Loopback-http im Labor) und
// auf dem Host des Ausstellers; Google nutzt für Token und Schlüssel googleapis.com.
func ssoEndpointOK(issuer, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	iu, err := url.Parse(issuer)
	if err != nil {
		return false
	}
	if !(u.Scheme == "https" || (u.Scheme == "http" && ssoPrivateHost(u.Hostname()))) {
		return false
	}
	h, ih := strings.ToLower(u.Hostname()), strings.ToLower(iu.Hostname())
	if h == ih {
		return true
	}
	return ih == "accounts.google.com" && (h == "googleapis.com" || strings.HasSuffix(h, ".googleapis.com"))
}

// ssoBaseFor: die Basis-Adresse für diese Anfrage. local = der Host der Anfrage steht in der Liste
// (die Anmeldung bleibt dort); sonst die öffentliche Adresse. "" = keine Adresse eingerichtet.
func (h *Handler) ssoBaseFor(r *http.Request) (base string, local bool) {
	bases := h.ssoBases(r.Context())
	if len(bases) == 0 {
		return "", false
	}
	host := strings.ToLower(r.Host)
	if xf := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); xf != "" && ssoLoopbackPeer(r) {
		host = strings.ToLower(strings.TrimSpace(strings.Split(xf, ",")[0]))
	}
	for _, b := range bases {
		if u, err := url.Parse(b); err == nil && strings.EqualFold(u.Host, host) {
			return b, true
		}
	}
	return bases[0], false
}

// ssoLoopbackPeer: die Anfrage kommt von einem Proxy auf diesem Rechner (nur dann zählen X-Forwarded-*).
func ssoLoopbackPeer(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func ssoCallbackURL(base, providerID string) string {
	return base + "/login/sso/callback/" + providerID
}

// ── http-Client (FE 14) ──────────────────────────────────────

// ssoAllowLoopback: nur Labor und Tests – Loopback-Ziele sind sonst gesperrt.
func ssoAllowLoopback() bool {
	return ssoTestLoopback || os.Getenv("PDH_SSO_ALLOW_LOOPBACK") == "1"
}

var ssoTestLoopback bool // von Tests gesetzt

// ssoBlockedIP: Loopback, Link-local (inkl. Metadaten 169.254.169.254), nicht festgelegte und Multicast-Adressen.
func ssoBlockedIP(ip net.IP) bool {
	if ip.IsLoopback() {
		return !ssoAllowLoopback()
	}
	return ipAlwaysBlocked(ip) // gemeinsame Regel (outbound_guard.go): auch Broadcast, 0.0.0.0/8, eingebettete IPv4
}

type ssoLimitedBody struct {
	rc   io.ReadCloser
	left int64
}

func (b *ssoLimitedBody) Read(p []byte) (int, error) {
	if b.left <= 0 {
		return 0, errors.New("antwort zu groß")
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.rc.Read(p)
	b.left -= int64(n)
	return n, err
}
func (b *ssoLimitedBody) Close() error { return b.rc.Close() }

type ssoTransport struct{ base http.RoundTripper }

func (t ssoTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" && !(r.URL.Scheme == "http" && ssoPrivateHost(r.URL.Hostname())) {
		return nil, errors.New("nur https (im Firmennetz auch http)")
	}
	resp, err := t.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	resp.Body = &ssoLimitedBody{rc: resp.Body, left: ssoMaxBody}
	return resp, nil
}

// ssoClient: Proxy aus der Umgebung, keine Ziele im eigenen Rechner oder bei den Metadaten,
// Zeitlimit 10 s, Antworten höchstens 1 MiB, keine Weiterleitung von https auf http.
func ssoClient() *http.Client {
	dialer := &net.Dialer{Timeout: ssoHTTPTimeout}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		TLSHandshakeTimeout:   ssoHTTPTimeout,
		ResponseHeaderTimeout: ssoHTTPTimeout,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, ia := range ips {
				if ssoBlockedIP(ia.IP) {
					return nil, errSSOBlockedTarget
				}
			}
			for _, ia := range ips {
				if c, err := dialer.DialContext(ctx, network, net.JoinHostPort(ia.IP.String(), port)); err == nil {
					return c, nil
				}
			}
			return nil, errSSONoConnect
		},
	}
	return &http.Client{
		Timeout:   ssoHTTPTimeout,
		Transport: ssoTransport{base: tr},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("zu viele weiterleitungen")
			}
			// Keine Weiterleitung auf einen anderen Host oder ein anderes Schema (Aussteller, Schlüssel, Token, Graph).
			if len(via) > 0 && (!strings.EqualFold(req.URL.Host, via[0].URL.Host) || req.URL.Scheme != via[0].URL.Scheme || req.URL.Scheme != "https" && !ssoPrivateHost(req.URL.Hostname())) {
				return errSSOBlockedTarget
			}
			return nil
		},
	}
}

// ── Discovery und Schlüsselsatz ──────────────────────────────

// ssoDiscovery: die Felder der Discovery, die das PDH braucht.
type ssoDiscovery struct {
	Issuer                 string    `json:"issuer"`
	AuthURL                string    `json:"authorization_endpoint"`
	TokenURL               string    `json:"token_endpoint"`
	JWKSURI                string    `json:"jwks_uri"`
	EndSession             string    `json:"end_session_endpoint"`
	CodeChallengeMethods   []string  `json:"code_challenge_methods_supported"`
	IssParamSupported      bool      `json:"authorization_response_iss_parameter_supported"`
	IDTokenSigningAlgs     []string  `json:"id_token_signing_alg_values_supported"`
	ResponseTypesSupported []string  `json:"response_types_supported"`
	Date                   time.Time `json:"-"` // Date-Kopf der Antwort (Uhrzeit-Vergleich)
}

// ssoFetchError trennt Verbindungsfehler und 5xx (Ausfall des Anbieters) von allem anderen.
type ssoFetchError struct {
	Outage bool // Verbindungsfehler (zählt für den Ausfall)
	Status int  // HTTP-Status der Antwort, wenn es eine gab
	Msg    string
}

func (e *ssoFetchError) Error() string { return e.Msg }

// ssoIsOutage: ein Verbindungsfehler – nur das zählt allein für den Ausfall (F3). HTTP 5xx zählt erst, wenn
// auch der Schlüsselsatz so antwortet (ssoProbe).
func ssoIsOutage(err error) bool {
	var fe *ssoFetchError
	return errors.As(err, &fe) && fe.Outage
}

// ssoIsUnavailable: für die Meldung an die Person – Verbindungsfehler oder HTTP 5xx.
func ssoIsUnavailable(err error) bool {
	var fe *ssoFetchError
	return errors.As(err, &fe) && (fe.Outage || fe.Status >= 500)
}

// ssoFetchDiscovery lädt <issuer>/.well-known/openid-configuration.
func ssoFetchDiscovery(ctx context.Context, issuer string) (*ssoDiscovery, error) {
	u := strings.TrimRight(issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, &ssoFetchError{Msg: "adresse ungültig"}
	}
	req.Header.Set("Accept", "application/json")
	resp, err := ssoClient().Do(req)
	if err != nil {
		return nil, &ssoFetchError{Outage: ssoNetworkErr(err), Msg: "nicht erreichbar"}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return nil, &ssoFetchError{Status: resp.StatusCode, Msg: fmt.Sprintf("anbieter meldet http %d", resp.StatusCode)}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &ssoFetchError{Status: resp.StatusCode, Msg: fmt.Sprintf("discovery liefert http %d", resp.StatusCode)}
	}
	var d ssoDiscovery
	if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
		return nil, &ssoFetchError{Msg: "discovery nicht lesbar"}
	}
	if t, err := http.ParseTime(resp.Header.Get("Date")); err == nil {
		d.Date = t
	}
	return &d, nil
}

// ssoNetworkErr: nur ein echter Verbindungsfehler zählt für den Ausfall – TCP verweigert oder Zeitüberschreitung,
// DNS-Zeitüberschreitung. Nicht: verbotenes Ziel, Zertifikats- und TLS-Fehler (auch Alarme der Gegenstelle,
// „remote error“), NXDOMAIN, Weiterleitungs- und Protokollfehler.
func ssoNetworkErr(err error) bool {
	if err == nil || errors.Is(err, errSSOBlockedTarget) {
		return false
	}
	var cv *tls.CertificateVerificationError
	var ua x509.UnknownAuthorityError
	var hn x509.HostnameError
	var ci x509.CertificateInvalidError
	var rh tls.RecordHeaderError
	if errors.As(err, &cv) || errors.As(err, &ua) || errors.As(err, &hn) || errors.As(err, &ci) || errors.As(err, &rh) {
		return false
	}
	if errors.Is(err, errSSONoConnect) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var de *net.DNSError
	if errors.As(err, &de) {
		return de.IsTimeout // NXDOMAIN und „nicht gefunden“ sind kein Ausfall
	}
	var op *net.OpError
	if errors.As(err, &op) {
		if op.Op == "remote error" { // Alarm der Gegenstelle (TLS) – sie antwortet ja
			return false
		}
		return op.Op == "dial" || op.Timeout()
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

var (
	errSSOBlockedTarget = errors.New("ziel nicht erlaubt")
	errSSONoConnect     = errors.New("keine verbindung")
)

type ssoCacheEntry struct {
	disc    *ssoDiscovery
	keys    *oidc.RemoteKeySet
	fetched time.Time
	fp      string
}

type ssoCache struct {
	mu sync.Mutex
	m  map[string]*ssoCacheEntry
}

var ssoDiscCache = &ssoCache{m: map[string]*ssoCacheEntry{}}

// ssoEndpoints liefert Discovery und Schlüsselsatz des Anbieters (je Server zwischengespeichert, erst bei
// Bedarf geladen). Nach einem Abruffehler gilt der letzte gute Stand bis zu 24 h weiter (FE 13).
func (h *Handler) ssoEndpoints(ctx context.Context, p ssoProvider) (*ssoCacheEntry, error) {
	key := p.ID + "|" + p.Issuer
	ssoDiscCache.mu.Lock()
	e := ssoDiscCache.m[key]
	ssoDiscCache.mu.Unlock()
	if e != nil && time.Since(e.fetched) < ssoDiscFresh {
		return e, nil
	}
	d, err := ssoFetchDiscovery(ctx, p.Issuer)
	if err == nil && d.Issuer != p.Issuer {
		err = &ssoFetchError{Msg: "issuer der discovery weicht ab"}
	}
	if err == nil && (d.AuthURL == "" || d.TokenURL == "" || d.JWKSURI == "") {
		err = &ssoFetchError{Msg: "discovery unvollständig"}
	}
	if err == nil && !(ssoEndpointOK(p.Issuer, d.AuthURL) && ssoEndpointOK(p.Issuer, d.TokenURL) && ssoEndpointOK(p.Issuer, d.JWKSURI)) {
		err = &ssoFetchError{Msg: "discovery nennt Endpunkte ohne https oder auf fremdem Host"}
	}
	if err != nil {
		if e != nil && time.Since(e.fetched) < ssoDiscStale {
			componentLog("sso").Warn().Str("anbieter", p.ID).Err(err).Msg("sso: discovery nicht ladbar – letzter guter stand")
			return e, nil
		}
		return nil, err
	}
	if p.isEntra() { // Endpunkte bei Entra fest gebildet (FE 9)
		base := strings.TrimRight(ssoEntraBase, "/") + "/" + p.TenantGUID
		d.AuthURL, d.TokenURL = base+"/oauth2/v2.0/authorize", base+"/oauth2/v2.0/token"
	}
	// Der Schlüsselsatz lebt länger als die Anfrage: eigener Kontext mit dem sicheren Client.
	kctx := oidc.ClientContext(context.Background(), ssoClient())
	ne := &ssoCacheEntry{disc: d, keys: oidc.NewRemoteKeySet(kctx, d.JWKSURI), fetched: time.Now()}
	ssoDiscCache.mu.Lock()
	ssoDiscCache.m[key] = ne
	ssoDiscCache.mu.Unlock()
	return ne, nil
}

// ssoForgetCache vergisst den Zwischenspeicher eines Anbieters (nach Änderungen).
func ssoForgetCache(providerID string) {
	ssoDiscCache.mu.Lock()
	defer ssoDiscCache.mu.Unlock()
	for k := range ssoDiscCache.m {
		if strings.HasPrefix(k, providerID+"|") {
			delete(ssoDiscCache.m, k)
		}
	}
}
