package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"pdh/internal/schoner"
)

const (
	clientTimeout = 10 * time.Second
	maxReplySize  = 64 << 10 // Antworten (JSON) höchstens 64 KB
	maxRedirects  = 3
)

var (
	errOffline  = errors.New("PDH nicht erreichbar")
	errOutside  = errors.New("nur im Firmennetz")
	errRevoked  = errors.New("Gerät nicht mehr gekoppelt")
	errCode     = errors.New("Verteilcode ungültig oder abgelaufen")
	errFull     = errors.New("Verteilcode ist aufgebraucht")
	errMirror   = errors.New("PDH gerade nur lesend – später erneut")
	errDisabled = errors.New("Bildschirmschoner im PDH ausgeschaltet")
	errLocked   = errors.New("Gerät von der IT gesperrt")

	errTooBig   = errors.New("Antwort des PDH zu groß")
	errRedirect = errors.New("Weiterleitung nicht erlaubt")
	errReply    = errors.New("Antwort des PDH nicht lesbar")
)

// client spricht mit einem PDH-Server. Das Geheimnis geht nur im Körper der Anfrage mit, nie in der Adresse
// und nie in einer Fehlermeldung.
type client struct {
	base *url.URL
	hc   *http.Client
}

// newClient legt den Client an. allowHTTP geben Aufrufer ausschließlich als laborBuild mit.
// Keine Weiterleitung auf einen anderen Host und nie von https auf http; Zeitlimit 10 s.
func newClient(server string, allowHTTP bool) (*client, error) {
	base, err := parseOrigin(server, allowHTTP)
	if err != nil {
		return nil, err
	}
	if p := base.EscapedPath(); p != "" && p != "/" {
		return nil, errors.New("Serveradresse ohne Pfad erwartet")
	}
	base = &url.URL{Scheme: base.Scheme, Host: base.Host}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	return newClientWith(base, tr), nil
}

// newClientWith erlaubt Tests, den Transport (z. B. mit dem Zertifikat eines Testservers) zu tauschen.
func newClientWith(base *url.URL, tr http.RoundTripper) *client {
	return &client{base: base, hc: &http.Client{Timeout: clientTimeout, Transport: tr, CheckRedirect: redirectRule(base)}}
}

// redirectRule: keine Weiterleitung auf anderes Schema, anderen Host oder Port; höchstens maxRedirects Schritte.
func redirectRule(base *url.URL) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errRedirect
		}
		if req.URL.Scheme != base.Scheme || hostKey(req.URL) != hostKey(base) {
			return errRedirect
		}
		return nil
	}
}

// Herunterladen der Programmdatei: Abbruch, wenn so lange kein Byte kommt; harte Obergrenze für die ganze Dauer.
// Variablen, damit Tests sie verkürzen können.
var (
	programIdleTimeout = 30 * time.Second
	programMaxTotal    = 10 * time.Minute
)

// programClient ist der Client für das Herunterladen der Programmdatei: kein Gesamtlimit (die Datei ist mehrere MB
// groß), dafür Zeitlimits für Verbindungsaufbau, TLS und Antwortkopf; Stillstand beim Lesen und Gesamtdauer
// überwacht do. Gleiche Weiterleitungsregel und gleiche TLS-Einstellung wie c.hc.
func (c *client) programClient() *http.Client {
	tr := c.hc.Transport
	if t, ok := tr.(*http.Transport); ok {
		t = t.Clone()
		t.DialContext = (&net.Dialer{Timeout: clientTimeout}).DialContext
		t.TLSHandshakeTimeout = clientTimeout
		t.ResponseHeaderTimeout = clientTimeout
		tr = t
	}
	return &http.Client{Transport: tr, CheckRedirect: redirectRule(c.base)}
}

// idleReader setzt den Stillstands-Wächter bei jedem gelesenen Byte zurück.
type idleReader struct {
	r    io.Reader
	t    *time.Timer
	idle time.Duration
}

func (i *idleReader) Read(p []byte) (int, error) {
	n, err := i.r.Read(p)
	if n > 0 {
		i.t.Reset(i.idle)
	}
	return n, err
}

// do führt eine Anfrage aus und ordnet Statuscodes den Fehlern zu. op ist "pair", "login", "logout" oder "program".
func (c *client) do(ctx context.Context, hc *http.Client, op, method, path string, body any, cookie *http.Cookie, out any, dst io.Writer, max int64) error {
	return c.doReq(ctx, hc, op, method, path, body, cookie, out, dst, max, nil)
}

// doSigned: wie do für JSON-Antworten, die Anfrage trägt die Anfrage-Signatur der Geräteidentität (Pipinet).
func (c *client) doSigned(ctx context.Context, hc *http.Client, op, method, path string, body any, sign func(*http.Request, []byte), out any) error {
	return c.doReq(ctx, hc, op, method, path, body, nil, out, nil, 0, sign)
}

func (c *client) doReq(ctx context.Context, hc *http.Client, op, method, path string, body any, cookie *http.Cookie, out any, dst io.Writer, max int64, sign func(*http.Request, []byte)) error {
	var idle *time.Timer
	if dst != nil { // Herunterladen: eigene Zeitüberwachung statt Gesamtlimit
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, programMaxTotal)
		defer cancel()
		idle = time.AfterFunc(programIdleTimeout, cancel)
		defer idle.Stop()
	}
	var rd io.Reader
	var raw []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		raw = b
		rd = bytes.NewReader(b)
	}
	u := *c.base
	u.Path = path
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return errOffline
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if sign != nil {
		sign(req, raw)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		// Fehlertext des Transports nennt nur die Adresse, nie den Körper; trotzdem keine Einzelheiten weitergeben.
		if errors.Is(err, errRedirect) {
			return errRedirect
		}
		return errOffline
	}
	defer resp.Body.Close()

	if resp.StatusCode/100 != 2 {
		var er schoner.ErrorResponse
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxReplySize))
		_ = json.Unmarshal(b, &er)
		return statusError(op, resp.StatusCode, er.Kind)
	}
	if dst != nil {
		if max <= 0 {
			return errTooBig
		}
		n, err := io.Copy(dst, io.LimitReader(&idleReader{r: resp.Body, t: idle, idle: programIdleTimeout}, max+1))
		if err != nil {
			return errOffline
		}
		if n > max {
			return errTooBig
		}
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxReplySize+1))
	if err != nil {
		return errOffline
	}
	if len(b) > maxReplySize {
		return errTooBig
	}
	if out == nil || len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		return errReply
	}
	return nil
}

// statusError ordnet Status und Art der Fehlerantwort einem der bekannten Fehler zu.
func statusError(op string, status int, kind string) error {
	switch {
	case kind == schoner.ErrCodeLocked: // von Hand gesperrt: nie über den Verteilcode neu koppeln
		return errLocked
	case kind == "zeit": // Anfrage-Signatur: Uhr weicht ab – kein Grund zum Neukoppeln
		return errClock
	case kind == "wiederholt" || kind == "zu-frueh" || kind == "stand" || kind == "neustart": // vorübergehend, später erneut
		return errOffline
	case status == http.StatusNotFound || status == http.StatusMethodNotAllowed:
		return errNotFound
	case status == http.StatusUnauthorized || kind == "gesperrt":
		return errRevoked
	case status == http.StatusForbidden || kind == "aussen":
		return errOutside
	case status == http.StatusConflict:
		if op == "pair" {
			return errFull
		}
		return errDisabled
	case status == http.StatusUnprocessableEntity || kind == "code":
		return errCode
	case status == http.StatusServiceUnavailable || kind == "spiegel":
		return errMirror
	}
	return fmt.Errorf("PDH meldet Fehler %d", status)
}

// pair koppelt diesen PC mit einem Verteilcode.
func (c *client) pair(ctx context.Context, code, name, osInfo, prevID, prevSecret string) (schoner.PairResponse, error) {
	// Pipinet: zuerst mit Geräteidentität; kennt das PDH den Weg noch nicht (älterer Server), der alte Weg
	if out, err := c.pairID(ctx, code, name, osInfo, prevID, prevSecret); !errors.Is(err, errNotFound) {
		return out, err
	}
	// Rückfall nur mit einem alten Geheimnis. Das Schlüsselmaterial der Identität (id1.<kennung>.<startwert>) geht nie
	// zu einem Weg, der es als Klartext-Geheimnis behandeln würde – dann Abbruch mit Meldung.
	if _, isID := parseIDSecret(prevSecret); isID {
		return schoner.PairResponse{}, errNoIDWay
	}
	var out schoner.PairResponse
	err := c.do(ctx, c.hc, "pair", http.MethodPost, schoner.PathPair, schoner.PairRequest{
		Code: code, Name: name, Version: schoner.ProgramVersion, OS: osInfo, PrevDeviceID: prevID, PrevSecret: prevSecret,
	}, nil, &out, nil, 0)
	if err != nil {
		return schoner.PairResponse{}, err
	}
	if out.DeviceID == "" || out.Secret == "" {
		return schoner.PairResponse{}, errReply
	}
	return out, nil
}

// login tauscht das Geheimnis gegen einen Ausweis.
func (c *client) login(ctx context.Context, secret, osInfo string) (schoner.LoginResponse, error) {
	var out schoner.LoginResponse
	var err error
	if id, ok := parseIDSecret(secret); ok { // Pipinet: signierte Anmeldung, kein Geheimnis im Körper
		err = c.doSigned(ctx, c.hc, "login", http.MethodPost, schoner.PathIDLogin, schoner.LoginRequest{
			Version: schoner.ProgramVersion, OS: osInfo}, id.signer(), &out)
	} else {
		err = c.do(ctx, c.hc, "login", http.MethodPost, schoner.PathLogin, schoner.LoginRequest{
			Secret: secret, Version: schoner.ProgramVersion, OS: osInfo,
		}, nil, &out, nil, 0)
	}
	if err != nil {
		return schoner.LoginResponse{}, err
	}
	if out.Pass == "" {
		return schoner.LoginResponse{}, errReply
	}
	return out, nil
}

// logout ENTKOPPELT diesen PC am PDH: der Server sperrt das Gerät (revoked_reason "selbst"); danach muss mit einem
// neuen Verteilcode neu gekoppelt werden. Nur beim Entfernen des Schoners aufrufen, NIE am Ende einer
// Schoner-Sitzung (der Ausweis verfällt von selbst).
func (c *client) logout(ctx context.Context, secret string) error {
	if id, ok := parseIDSecret(secret); ok {
		return c.doSigned(ctx, c.hc, "logout", http.MethodPost, schoner.PathIDLogout, map[string]string{}, id.signer(), nil)
	}
	return c.do(ctx, c.hc, "logout", http.MethodPost, schoner.PathLogout, schoner.LoginRequest{Secret: secret}, nil, nil, nil, 0)
}

// program lädt die signierte Programmdatei (Ausweis als Sitzungs-Cookie) in dst, höchstens max Bytes. Kein
// Gesamtlimit von 10 s: Abbruch erst nach programIdleTimeout ohne Byte, spätestens nach programMaxTotal.
// Nach einem Fehler kann dst Teilinhalt enthalten und ist zu verwerfen.
func (c *client) program(ctx context.Context, pass string, dst io.Writer, max int64) error {
	return c.do(ctx, c.programClient(), "program", http.MethodGet, schoner.PathProgram, nil, &http.Cookie{Name: "pdh_saver", Value: pass}, nil, dst, max)
}
