package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Kiosk-Terminals (hmi-kiosk, Raspberry Pi am Bedienplatz): PDH schickt einen
// Fernbefehl, das Terminal zeigt das HMI auf seinem eigenen Bildschirm.
// Schnittstelle: hmi-kiosk docs/superpowers/specs/2026-11-09-pdh-integration.md
//   GET  {base_url}/api/remote/v1/status
//   POST {base_url}/api/remote/v1/open
// Anmeldung per Bearer-Schlüssel (hmik_…). Das Terminal hat ein selbst
// signiertes Zertifikat; vertraut wird allein dem eingetragenen Fingerabdruck
// seines öffentlichen Schlüssels (SHA-256 über SubjectPublicKeyInfo).

const (
	permHMIKiosk     = "hmi.kiosk"
	kioskKeyPrefix   = "hmik_"
	kioskTimeout     = 10 * time.Second
	kioskMaxReply    = 64 << 10
	kioskMaxNameLen  = 120 // wie checkName am Terminal
	kioskPathStatus  = "/api/remote/v1/status"
	kioskPathOpen    = "/api/remote/v1/open"
	kioskTimeDisplay = "02.01.2006 15:04"
)

// Kopplungsart eines Terminals (kiosk_terminals.link_mode).
const (
	kioskLinkDirect     = "direct"     // wie bisher: Adresse im Netz, Vertrauen über den Fingerabdruck
	kioskLinkCloudflare = "cloudflare" // Tunnel mit Access-Anwendung: https, normale Zertifikatsprüfung, Service-Token
)

// Kopfzeilen des Cloudflare-Access-Service-Tokens.
const (
	kioskCFHeaderID     = "CF-Access-Client-Id"
	kioskCFHeaderSecret = "CF-Access-Client-Secret"
)

// kioskCFPolicy: Adressregel des Weges über Cloudflare (nur öffentliche Ziele, Schutz vor
// Server-seitiger Anfragefälschung). kioskCFTestTLS: nur Tests (eigene Wurzel für den Testserver).
var (
	kioskCFPolicy  = outboundPublic
	kioskCFTestTLS *tls.Config
)

// errKioskPin: Zertifikat des Terminals passt nicht zum eingetragenen Fingerabdruck.
var errKioskPin = errors.New("fingerabdruck des terminal-zertifikats stimmt nicht")

// kioskCFNetError: Netzwerkfehler auf dem Weg über Cloudflare (nicht das Terminal selbst).
type kioskCFNetError struct{ Err error }

func (e *kioskCFNetError) Error() string { return e.Err.Error() }
func (e *kioskCFNetError) Unwrap() error { return e.Err }

var (
	kioskHexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// 32 Zufallsbytes Base64url ohne Auffüllung = 43 Zeichen
	kioskKeyRe  = regexp.MustCompile(`^hmik_[A-Za-z0-9_-]{43}$`)
	kioskUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// normalizeKioskFingerprint: Hex mit oder ohne Doppelpunkte → 64 Zeichen klein.
func normalizeKioskFingerprint(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if strings.Contains(s, ":") {
		parts := strings.Split(s, ":")
		for _, p := range parts {
			if len(p) != 2 {
				return "", errors.New("Fingerabdruck: 64 Hex-Zeichen, mit oder ohne Doppelpunkte (wie auf der Admin-Seite des Terminals)")
			}
		}
		s = strings.Join(parts, "")
	}
	if !kioskHexRe.MatchString(s) {
		return "", errors.New("Fingerabdruck: 64 Hex-Zeichen, mit oder ohne Doppelpunkte (wie auf der Admin-Seite des Terminals)")
	}
	return s, nil
}

// normalizeKioskBaseURL: nur https://host:port (ohne Pfad, Anmeldedaten, Abfrage).
func normalizeKioskBaseURL(s string) (string, error) {
	bad := errors.New("Adresse: https://<Terminal>:<Port>, z. B. https://10.1.2.3:8443")
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", bad
	}
	if u.Path != "" && u.Path != "/" {
		return "", bad
	}
	host, port := u.Hostname(), u.Port()
	if host == "" || port == "" {
		return "", bad
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", bad
	}
	return "https://" + net.JoinHostPort(strings.ToLower(host), port), nil
}

// normalizeKioskCFURL: Adresse für den Weg über Cloudflare – nur https, ein öffentlicher Rechnername
// (keine IP-Adresse, kein localhost, keine Namen aus dem Firmennetz), Anschluss nur wenn er nicht 443 ist.
// Ohne Pfad, Anmeldedaten und Abfrage.
func normalizeKioskCFURL(s string) (string, error) {
	bad := errors.New("Adresse über Cloudflare: https://<öffentlicher Name>, z. B. https://terminal-halle.example.com")
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", bad
	}
	if u.Path != "" && u.Path != "/" {
		return "", bad
	}
	host, err := hostASCII(u.Hostname())
	if err != nil || host == "" || !strings.Contains(host, ".") {
		return "", bad
	}
	if _, numeric := parseHostIP(host); numeric || outboundHostOK(host, kioskCFPolicy) != nil {
		return "", bad
	}
	for _, suf := range []string{".local", ".lan", ".internal", ".intranet", ".home.arpa", ".localdomain", ".corp", ".home"} {
		if strings.HasSuffix(host, suf) {
			return "", bad
		}
	}
	port := u.Port()
	if port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "", bad
		}
	}
	if port == "" || port == "443" {
		return "https://" + host, nil
	}
	return "https://" + net.JoinHostPort(host, port), nil
}

// kioskCFTokenRe: Client-ID und Client-Secret des Service-Tokens – sichtbare ASCII-Zeichen ohne Leerraum
// (kommen in Kopfzeilen; Zeilenumbrüche wären eine Einschleusung).
var kioskCFTokenRe = regexp.MustCompile(`^[\x21-\x7e]{1,512}$`)

func validKioskCFToken(s string) bool { return kioskCFTokenRe.MatchString(s) }

func validKioskAPIKey(s string) bool { return kioskKeyRe.MatchString(s) }

func kioskValidName(s string) bool {
	if s == "" || len([]rune(s)) > kioskMaxNameLen {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// kioskTerminalInput: geprüfte Angaben aus dem Formular „Kiosk-Terminal“.
type kioskTerminalInput struct {
	ID, Name, BaseURL, APIKey, Fingerprint string
	Active                                 bool
	// LinkMode: kioskLinkDirect oder kioskLinkCloudflare; CFClientID/CFClientSecret nur bei Cloudflare
	// (leer beim Ändern = unverändert). Ohne Fingerabdruck bei Cloudflare.
	LinkMode, CFClientID, CFClientSecret string
}

// kioskFormError: Prüffehler mit Meldungscode (Text in kioskMessages); in der
// Adresse der Verwaltungsseite steht nur der Code, nie Freitext.
type kioskFormError struct{ Code string }

func (e kioskFormError) Error() string { return kioskMessages[e.Code] }

// parseKioskTerminalForm prüft das Formular. Beim Anlegen ist der Schlüssel
// Pflicht, beim Ändern heißt leer „unverändert“ (siehe kioskKeyRequired).
func parseKioskTerminalForm(f url.Values) (kioskTerminalInput, error) {
	in := kioskTerminalInput{
		ID:     strings.TrimSpace(f.Get("terminal_id")),
		Name:   strings.TrimSpace(f.Get("name")),
		APIKey: strings.TrimSpace(f.Get("api_key")),
		Active: f.Get("active") == "on",
	}
	if in.ID != "" && !kioskUUIDRe.MatchString(in.ID) {
		return in, kioskFormError{"not_found"}
	}
	if !kioskValidName(in.Name) {
		return in, kioskFormError{"name_invalid"}
	}
	var err error
	switch strings.TrimSpace(f.Get("link_mode")) {
	case "", kioskLinkDirect:
		in.LinkMode = kioskLinkDirect
	case kioskLinkCloudflare:
		in.LinkMode = kioskLinkCloudflare
	default:
		return in, kioskFormError{"mode_invalid"}
	}
	cf := in.LinkMode == kioskLinkCloudflare
	if cf {
		if in.BaseURL, err = normalizeKioskCFURL(f.Get("base_url")); err != nil {
			return in, kioskFormError{"cf_url_invalid"}
		}
	} else if in.BaseURL, err = normalizeKioskBaseURL(f.Get("base_url")); err != nil {
		return in, kioskFormError{"url_invalid"}
	}
	if in.APIKey == "" && in.ID == "" {
		return in, kioskFormError{"key_missing"}
	}
	if in.APIKey != "" && !validKioskAPIKey(in.APIKey) {
		return in, kioskFormError{"key_invalid"}
	}
	if cf {
		// Fingerabdruck gibt es auf dem Weg über Cloudflare nicht (Cloudflare liefert sein eigenes Zertifikat).
		in.CFClientID = strings.TrimSpace(f.Get("cf_client_id"))
		in.CFClientSecret = strings.TrimSpace(f.Get("cf_client_secret"))
		if (in.CFClientID == "") != (in.CFClientSecret == "") {
			return in, kioskFormError{"cf_incomplete"}
		}
		if in.CFClientID == "" && in.ID == "" {
			return in, kioskFormError{"cf_missing"}
		}
		if in.CFClientID != "" && (!validKioskCFToken(in.CFClientID) || !validKioskCFToken(in.CFClientSecret)) {
			return in, kioskFormError{"cf_invalid"}
		}
		return in, nil
	}
	if in.Fingerprint, err = normalizeKioskFingerprint(f.Get("pubkey_sha256")); err != nil {
		return in, kioskFormError{"fp_invalid"}
	}
	return in, nil
}

// kioskKeyRequired: Ändert sich Adresse oder Fingerabdruck, gilt der
// gespeicherte Schlüssel nicht weiter – sonst ginge er (und mit ihm jedes
// VNC-Passwort) an ein anderes Gerät. Dann muss ein neuer Schlüssel her.
func kioskKeyRequired(oldURL, oldPin string, in kioskTerminalInput) error {
	return kioskKeyRequiredMode(oldURL, oldPin, in.LinkMode, in)
}

// kioskKeyRequiredMode: wie kioskKeyRequired, zusätzlich für die bisherige Kopplungsart
// (leer = gleich der neuen). Bei Cloudflare gilt dasselbe für den Service-Token: Wechselt Adresse oder
// Kopplungsart, müssen Client-ID und Client-Secret neu eingegeben werden.
func kioskKeyRequiredMode(oldURL, oldPin, oldMode string, in kioskTerminalInput) error {
	if in.LinkMode == "" {
		in.LinkMode = kioskLinkDirect
	}
	if oldMode == "" {
		oldMode = in.LinkMode
	}
	modeChanged := oldMode != in.LinkMode
	if in.APIKey == "" && (in.BaseURL != oldURL || in.Fingerprint != oldPin || modeChanged) {
		return kioskFormError{"key_required"}
	}
	if in.LinkMode == kioskLinkCloudflare && in.CFClientID == "" && (in.BaseURL != oldURL || modeChanged) {
		return kioskFormError{"cf_required"}
	}
	return nil
}

// ── Client ───────────────────────────────────────────────────

type kioskClient struct {
	base, key string
	hc        *http.Client
	// Weg über Cloudflare: Service-Token als Kopfzeilen, normale Zertifikatsprüfung, nur öffentliche Ziele.
	cf             bool
	cfID, cfSecret string
}

// newKioskCFClient: Client für den Weg über Cloudflare (Tunnel mit Access-Anwendung). Kein
// Fingerabdruck-Pinning: Cloudflare liefert sein eigenes Zertifikat, die Kette wird normal geprüft.
// Der Terminal-Schlüssel (Bearer) bleibt zusätzlich. Namensauflösung und Ziel laufen durch die
// gemeinsame Adressregel (kein Loopback, kein Firmennetz); keine Weiterleitungen.
func newKioskCFClient(baseURL, apiKey, cfID, cfSecret string) *kioskClient {
	hc := newOutboundClient(kioskCFPolicy, kioskTimeout, 0, true)
	if tr, ok := hc.Transport.(*http.Transport); ok {
		tr.DisableKeepAlives = true
		if kioskCFTestTLS != nil {
			tr.TLSClientConfig = kioskCFTestTLS.Clone()
		}
	}
	return &kioskClient{base: strings.TrimRight(baseURL, "/"), key: apiKey, hc: hc, cf: true, cfID: cfID, cfSecret: cfSecret}
}

// newKioskClient: TLS ohne CA-Prüfung, aber das Blatt-Zertifikat muss den
// eingetragenen Schlüssel-Fingerabdruck haben (Vergleich in konstanter Zeit).
// Keine Weiterleitungen, kein Proxy aus der Umgebung.
func newKioskClient(baseURL, apiKey, pinHex string) *kioskClient {
	want, _ := hex.DecodeString(pinHex)
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // Vertrauen allein über den Fingerabdruck (VerifyConnection)
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || len(want) != sha256.Size {
				return errKioskPin
			}
			got := sha256.Sum256(cs.PeerCertificates[0].RawSubjectPublicKeyInfo)
			if subtle.ConstantTimeCompare(got[:], want) != 1 {
				return errKioskPin
			}
			return nil
		},
	}
	tr := &http.Transport{
		Proxy:               nil,
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSClientConfig:     tlsCfg,
		TLSHandshakeTimeout: 5 * time.Second,
		DisableKeepAlives:   true,
		ForceAttemptHTTP2:   false,
	}
	return &kioskClient{
		base: strings.TrimRight(baseURL, "/"),
		key:  apiKey,
		hc: &http.Client{
			Timeout:       kioskTimeout,
			Transport:     tr,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// do: Anfrage mit Schlüssel; liefert Status und (begrenzten) Rumpf.
func (c *kioskClient) do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	code, b, _, err := c.doFull(ctx, method, path, body)
	return code, b, err
}

// doFull: wie do, zusätzlich mit den Antwortkopfzeilen (für die Unterscheidung Access/Tunnel).
func (c *kioskClient) doFull(ctx context.Context, method, path string, body any) (int, []byte, http.Header, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Accept", "application/json")
	if c.cf {
		req.Header.Set(kioskCFHeaderID, c.cfID)
		req.Header.Set(kioskCFHeaderSecret, c.cfSecret)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	res, err := c.hc.Do(req)
	if err != nil {
		if errors.Is(err, errKioskPin) {
			return 0, nil, nil, errKioskPin
		}
		if c.cf {
			// Fehlertext der Bibliothek kann die Adresse enthalten, nie die Kopfzeilen – trotzdem nur der Typ
			return 0, nil, nil, &kioskCFNetError{Err: err}
		}
		return 0, nil, nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, kioskMaxReply))
	return res.StatusCode, b, res.Header, err
}

// Kennungen der Cloudflare-Fehlerarten (kioskHTTPError.CF, kioskOutcome.Kind „cf_access“/„cf_tunnel“).
const (
	kioskCFAccess = "access" // Access verweigert (401/403 ohne Antwort des Terminals, Anmeldeseite, Umleitung zur Anmeldung)
	kioskCFTunnel = "tunnel" // Tunnel offline oder Terminal dahinter nicht erreichbar (502, 504, 520–530, 1033)
)

// kioskCFClass ordnet die Antwort ein: Access-Fehler, Tunnel-Fehler oder „“ (Antwort des Terminals
// selbst, z. B. 401 mit JSON = Terminal-Schlüssel abgelehnt, 503 mit JSON = Terminal nicht bereit).
func kioskCFClass(code int, hdr http.Header, body []byte) string {
	jsonBody := bytes.HasPrefix(bytes.TrimSpace(body), []byte("{"))
	switch {
	case code >= 300 && code < 400:
		loc := strings.ToLower(hdr.Get("Location"))
		if strings.Contains(loc, "cloudflareaccess.com") || strings.Contains(loc, "/cdn-cgi/access/") {
			return kioskCFAccess
		}
	case code == http.StatusForbidden, code == http.StatusUnauthorized && !jsonBody:
		return kioskCFAccess
	case code == http.StatusOK && !jsonBody:
		return kioskCFAccess // Anmeldeseite von Access statt der Antwort des Terminals
	case code == http.StatusBadGateway, code == http.StatusGatewayTimeout, code >= 520 && code <= 530:
		return kioskCFTunnel
	case code == http.StatusServiceUnavailable && !jsonBody:
		return kioskCFTunnel
	}
	return ""
}

// kioskCFMessage: Meldung für einen Cloudflare-Fehler in Anwendersprache; nie Token, Schlüssel oder Antwortrumpf.
func kioskCFMessage(class string, code int) string {
	switch class {
	case kioskCFAccess:
		return fmt.Sprintf("Cloudflare Access hat die Anfrage abgewiesen (HTTP %d oder Anmeldeseite). Bitte Client-ID und Client-Secret des Service-Tokens sowie die Richtlinie „Service Auth“ der Access-Anwendung prüfen.", code)
	case kioskCFTunnel:
		return fmt.Sprintf("Cloudflare erreicht das Terminal nicht (HTTP %d, Tunnel offline oder Fehler 1033). Bitte prüfen, ob „cloudflared“ am Terminal läuft und der Hostname auf den Tunnel zeigt.", code)
	}
	return ""
}

// kioskStatus: Antwort von GET /api/remote/v1/status.
type kioskStatus struct {
	Version  string `json:"version"`
	Terminal string `json:"terminal"`
	Busy     bool   `json:"busy"`
	HMI      string `json:"hmi"`
	Since    string `json:"since"`
	Source   string `json:"source"`
}

// kioskHTTPError: Terminal hat mit einem anderen Status als 200 geantwortet.
type kioskHTTPError struct {
	Code int
	Text string
	CF   string // Weg über Cloudflare: kioskCFAccess, kioskCFTunnel oder „“
}

func (e *kioskHTTPError) Error() string { return fmt.Sprintf("HTTP %d %s", e.Code, e.Text) }

// kioskErrorText: Feld „error“ der Antwort als reiner Text ohne Steuerzeichen,
// höchstens 200 Zeichen (gekürzt mit „…“). Escapen übernimmt die Anzeige.
func kioskErrorText(b []byte) string {
	var x struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(b, &x) != nil {
		return ""
	}
	s := kioskCleanText(x.Error)
	if r := []rune(s); len(r) > 200 {
		s = string(r[:199]) + "…"
	}
	return s
}

func (c *kioskClient) status(ctx context.Context) (kioskStatus, error) {
	var st kioskStatus
	code, b, hdr, err := c.doFull(ctx, http.MethodGet, kioskPathStatus, nil)
	if err != nil {
		return st, err
	}
	if c.cf {
		if cls := kioskCFClass(code, hdr, b); cls != "" {
			return st, &kioskHTTPError{Code: code, CF: cls}
		}
	}
	if code != http.StatusOK {
		return st, &kioskHTTPError{Code: code, Text: kioskErrorText(b)}
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("unerwartete Antwort: %w", err)
	}
	return st, nil
}

// kioskOpenRequest: Rumpf von POST /api/remote/v1/open (genau diese Felder).
type kioskOpenRequest struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Password string `json:"password"`
	Mode     string `json:"mode"`
	Label    string `json:"label"`
	User     string `json:"user"`
}

// kioskOutcome: Ergebnis eines Befehls in Anwendersprache.
//
//	Kind: opened | busy | unauthorized | invalid | not_ready | pin | unreachable | error
type kioskOutcome struct {
	OK       bool
	Kind     string
	Message  string
	HMI      string
	Since    string
	HTTPCode int
}

func (c *kioskClient) open(ctx context.Context, req kioskOpenRequest, terminalName string) kioskOutcome {
	code, b, hdr, err := c.doFull(ctx, http.MethodPost, kioskPathOpen, req)
	if err == nil && c.cf {
		if cls := kioskCFClass(code, hdr, b); cls != "" {
			return kioskOutcome{Kind: "cf_" + cls, HTTPCode: code, Message: "Terminal „" + terminalName + "“: " + kioskCFMessage(cls, code)}
		}
	}
	return kioskMapOpen(terminalName, code, b, err)
}

// kioskMapOpen: Antwort des Terminals → Meldung. Enthält nie Passwort oder Schlüssel.
func kioskMapOpen(terminal string, code int, body []byte, err error) kioskOutcome {
	q := "„" + terminal + "“"
	if err != nil {
		if errors.Is(err, errKioskPin) {
			return kioskOutcome{Kind: "pin", Message: "Terminal " + q + " abgewiesen: Der Fingerabdruck des Zertifikats stimmt nicht mit dem eingetragenen überein. Bitte unter Kiosk-Terminals prüfen."}
		}
		var ce *kioskCFNetError
		if errors.As(err, &ce) {
			return kioskOutcome{Kind: "unreachable", Message: "Terminal " + q + ": Cloudflare ist nicht erreichbar (" + kioskNetErrText(err) + ")."}
		}
		return kioskOutcome{Kind: "unreachable", Message: "Terminal " + q + " ist nicht erreichbar (" + kioskNetErrText(err) + ")."}
	}
	out := kioskOutcome{HTTPCode: code}
	switch code {
	case http.StatusOK:
		var x struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(body, &x) == nil && x.Status == "opened" {
			out.OK, out.Kind, out.Message = true, "opened", "Am Terminal "+q+" geöffnet."
			return out
		}
		out.Kind, out.Message = "error", "Unerwartete Antwort vom Terminal "+q+"."
	case http.StatusConflict:
		var x struct {
			HMI   string `json:"hmi"`
			Since string `json:"since"`
		}
		_ = json.Unmarshal(body, &x)
		out.Kind, out.HMI, out.Since = "busy", kioskClip(x.HMI, kioskMaxNameLen), kioskClip(x.Since, 40)
		msg := "Terminal " + q + " ist belegt"
		if out.HMI != "" {
			msg += " (HMI „" + out.HMI + "“"
			if t, err := time.Parse(time.RFC3339, out.Since); err == nil {
				msg += " seit " + t.Local().Format(kioskTimeDisplay)
			}
			msg += ")"
		} else if t, err := time.Parse(time.RFC3339, out.Since); err == nil {
			msg += " (seit " + t.Local().Format(kioskTimeDisplay) + ")"
		}
		out.Message = msg + ". Bitte dort zuerst die laufende Sitzung beenden."
	case http.StatusUnauthorized:
		out.Kind, out.Message = "unauthorized", "Terminal "+q+" hat den Schlüssel abgelehnt. Bitte den Schlüssel unter Kiosk-Terminals neu eintragen."
	case http.StatusUnprocessableEntity:
		out.Kind, out.Message = "invalid", "Terminal "+q+" hat die Angaben abgelehnt"
		if t := kioskErrorText(body); t != "" {
			out.Message += ": " + t
		}
		out.Message = kioskSentence(out.Message)
	case http.StatusTooManyRequests:
		out.Kind, out.Message = "rate_limited", "Terminal "+q+" sperrt PDH nach zu vielen Fehlversuchen mit falschem Schlüssel. Bitte später erneut versuchen und den Schlüssel unter Kiosk-Terminals prüfen."
	case http.StatusServiceUnavailable:
		// Das Terminal nennt den Grund (Wartung, Sicherung, HMI nicht erreichbar …).
		out.Kind = "not_ready"
		if t := kioskErrorText(body); t != "" {
			out.Message = kioskSentence("Terminal " + q + " ist gerade nicht bereit: " + t)
		} else {
			out.Message = "Terminal " + q + " ist gerade nicht bereit (Wartung, Sicherung oder eine Sitzung startet). Bitte gleich noch einmal versuchen."
		}
	default:
		out.Kind, out.Message = "error", fmt.Sprintf("Terminal %s hat mit einem Fehler geantwortet (HTTP %d).", q, code)
	}
	return out
}

// kioskSentence: Satzende ergänzen, außer der Text endet schon mit . ! ? oder „…“.
func kioskSentence(s string) string {
	if strings.HasSuffix(s, ".") || strings.HasSuffix(s, "!") || strings.HasSuffix(s, "?") || strings.HasSuffix(s, "…") {
		return s
	}
	return s + "."
}

// kioskStatusMessage: Ergebnis von „Verbindung prüfen“.
func kioskStatusMessage(st kioskStatus, err error) (string, bool) {
	if err != nil {
		var he *kioskHTTPError
		switch {
		case errors.Is(err, errKioskPin):
			return "Verbindung abgewiesen: Der Fingerabdruck des Zertifikats stimmt nicht mit dem eingetragenen überein.", false
		case errors.As(err, &he) && he.CF != "":
			return kioskCFMessage(he.CF, he.Code), false
		case errors.As(err, &he) && he.Code == http.StatusUnauthorized:
			return "Das Terminal hat den Schlüssel abgelehnt – bitte neu erzeugen und eintragen.", false
		case errors.As(err, &he) && he.Code == http.StatusTooManyRequests:
			return "Das Terminal sperrt PDH nach zu vielen Fehlversuchen – bitte später erneut versuchen.", false
		case errors.As(err, &he):
			return fmt.Sprintf("Das Terminal antwortet mit einem Fehler (HTTP %d).", he.Code), false
		}
		var ce *kioskCFNetError
		if errors.As(err, &ce) {
			return "Cloudflare ist nicht erreichbar (" + kioskNetErrText(err) + "). Bitte Adresse (öffentlicher Name) und Internetzugang des PDH-Servers prüfen.", false
		}
		return "Terminal nicht erreichbar (" + kioskNetErrText(err) + ").", false
	}
	msg := fmt.Sprintf("Verbindung in Ordnung: Terminal „%s“, Version %s, ", kioskClip(st.Terminal, kioskMaxNameLen), kioskClip(st.Version, 40))
	if !st.Busy {
		return msg + "frei.", true
	}
	msg += "belegt"
	if st.HMI != "" {
		msg += " mit „" + kioskClip(st.HMI, kioskMaxNameLen) + "“"
	}
	if t, err := time.Parse(time.RFC3339, st.Since); err == nil {
		msg += " seit " + t.Local().Format(kioskTimeDisplay)
	}
	if st.Source == "pdh" {
		msg += " (von PDH geöffnet)"
	}
	return msg + ".", true
}

// kioskNetErrText: kurze Ursache ohne Adresse/Schlüssel.
func kioskNetErrText(err error) string {
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return "Zeitüberschreitung"
	case strings.Contains(err.Error(), "connection refused"):
		return "Verbindung abgelehnt"
	case strings.Contains(err.Error(), "no such host"):
		return "Name unbekannt"
	case errors.Is(err, errOutboundBlocked):
		return "Adresse nicht erlaubt"
	case strings.Contains(err.Error(), "x509"), strings.Contains(err.Error(), "certificate"):
		return "Zertifikat nicht vertrauenswürdig"
	}
	return "Netzwerkfehler"
}

// kioskLabel: „<Anlagenpfad> / <HMI>“, höchstens 120 Zeichen ohne Steuerzeichen.
// Ist der Pfad zu lang, wird er vorne gekürzt; der HMI-Name bleibt sichtbar.
func kioskLabel(plantPath, hmiName string) string {
	p, n := kioskCleanText(plantPath), kioskClip(kioskCleanText(hmiName), 60)
	if n == "" {
		n = "HMI"
	}
	if p == "" {
		return n
	}
	sep := " / "
	room := kioskMaxNameLen - len([]rune(n)) - len([]rune(sep))
	if pr := []rune(p); len(pr) > room {
		p = "…" + string(pr[len(pr)-room+1:])
	}
	return p + sep + n
}

// kioskCleanText: Steuer-, Zeilen- und Absatztrennzeichen durch Leerzeichen
// ersetzen, Formatzeichen (Unicode Cf: weiches Trennzeichen, Nullbreite,
// Bidi-Steuerung) entfernen, Rand kürzen. Das Terminal lehnt beides ab (422).
func kioskCleanText(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r), unicode.In(r, unicode.Zl, unicode.Zp):
			return ' '
		case unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s))
}

// kioskUserName: Anzeigename für die Leiste am Terminal (Pflichtfeld dort).
func kioskUserName(first, last, username string) string {
	s := kioskCleanText(strings.TrimSpace(first + " " + last))
	if s == "" {
		s = kioskCleanText(username)
	}
	if s == "" {
		s = "PDH"
	}
	return kioskClip(s, kioskMaxNameLen)
}

func kioskClip(s string, max int) string {
	r := []rune(s)
	if len(r) > max {
		return string(r[:max])
	}
	return s
}

// kioskButtons: Knöpfe „Am Terminal zeigen“ / „Am Terminal bedienen“.
func kioskButtons(p hmiPerms, hasTerminal, allowControl bool) (show, control bool) {
	if !p.Kiosk || !hasTerminal {
		return false, false
	}
	return true, p.Control && allowControl
}
