package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	hc := &http.Client{
		Timeout:   clientTimeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errRedirect
			}
			if req.URL.Scheme != base.Scheme || hostKey(req.URL) != hostKey(base) {
				return errRedirect
			}
			return nil
		},
	}
	return &client{base: base, hc: hc}
}

// do führt eine Anfrage aus und ordnet Statuscodes den Fehlern zu. op ist "pair", "login", "logout" oder "program".
func (c *client) do(ctx context.Context, op, method, path string, body any, cookie *http.Cookie, out any, dst io.Writer, max int64) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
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
	if cookie != nil {
		req.AddCookie(cookie)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.hc.Do(req)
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
		n, err := io.Copy(dst, io.LimitReader(resp.Body, max+1))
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
	var out schoner.PairResponse
	err := c.do(ctx, "pair", http.MethodPost, schoner.PathPair, schoner.PairRequest{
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
	err := c.do(ctx, "login", http.MethodPost, schoner.PathLogin, schoner.LoginRequest{
		Secret: secret, Version: schoner.ProgramVersion, OS: osInfo,
	}, nil, &out, nil, 0)
	if err != nil {
		return schoner.LoginResponse{}, err
	}
	if out.Pass == "" {
		return schoner.LoginResponse{}, errReply
	}
	return out, nil
}

// logout meldet den PC ab (der Ausweis verfällt von selbst; das Gerät bleibt gekoppelt).
func (c *client) logout(ctx context.Context, secret string) error {
	return c.do(ctx, "logout", http.MethodPost, schoner.PathLogout, schoner.LoginRequest{Secret: secret}, nil, nil, nil, 0)
}

// program lädt die signierte Programmdatei (Ausweis als Sitzungs-Cookie) in dst, höchstens max Bytes.
func (c *client) program(ctx context.Context, pass string, dst io.Writer, max int64) error {
	return c.do(ctx, "program", http.MethodGet, schoner.PathProgram, nil, &http.Cookie{Name: "pdh_saver", Value: pass}, nil, dst, max)
}
