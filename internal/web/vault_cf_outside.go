package web

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Prüfung des Tresors von außen: Das PDH ruft ihn unter seiner öffentlichen Adresse über Cloudflare auf. Der Name wird dafür an
// der Namensauflösung im Haus vorbei erfragt, denn die zeigt meist auf den Server selbst.

const vaultCFTries = 14 // beim Öffnen: DNS und Tunnel brauchen bis zu zwei Minuten

var (
	vaultCFDoH      = "https://cloudflare-dns.com/dns-query" // Variablen für Tests
	vaultCFEvery    = 8 * time.Second
	vaultCFEdgePort = "443"
	vaultCFRoots    *tls.Config
	vaultCFAnyIP    bool
)

// vaultOutside: Open = eine gesperrte Adresse ist von außen erreichbar; Err = der Grund, warum die Prüfung nicht bestanden ist.
type vaultOutside struct {
	Open bool
	Err  string
}

var vaultOutAliveRe = regexp.MustCompile(`^\s*"\d{4}-\d\d-\d\dT[0-9:.]+Z"\s*$`)

// vaultOutLocked: Schreibweisen, die ein Browser oder Programm über Cloudflare schicken kann. Alle weiteren prüft der
// Update-Agent am Eingang selbst.
var vaultOutLocked = []string{"/admin", "/admin/", "//admin", "/ADMIN", "/%61dmin", "/x/../admin", "/admin/users", "/admin/users/overview", "/admin/diagnostics",
	"/api/public/organization/import", "//api//public/organization/import", "/api/%70ublic/organization/import", "/API/PUBLIC/organization/import"}

// vaultCFAddr: die öffentliche Adresse des Namens, über DNS-over-HTTPS.
func vaultCFAddr(ctx context.Context, host string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, vaultCFDoH+"?type=A&name="+url.QueryEscape(host), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/dns-json")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return "", errors.New("Die öffentliche Adresse ließ sich nicht erfragen (cloudflare-dns.com ist nicht erreichbar)")
	}
	defer resp.Body.Close()
	var v struct {
		Answer []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		} `json:"Answer"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&v) == nil {
		for _, x := range v.Answer {
			if ip := net.ParseIP(x.Data); x.Type == 1 && ip != nil && ip.To4() != nil {
				if !vaultCFAnyIP && (!ip.IsGlobalUnicast() || ip.IsPrivate()) {
					return "", errors.New("Der Name zeigt im Internet auf eine Adresse im Haus")
				}
				return ip.String(), nil
			}
		}
	}
	return "", errors.New("Der Name ist im Internet noch nicht bekannt")
}

// vaultCFClient spricht den Namen über seine öffentliche Adresse an; Zertifikat und Name werden normal geprüft. Ist ein Proxy
// eingetragen, löst der den Namen auf.
func vaultCFClient(host, ip string) *http.Client {
	d := &net.Dialer{Timeout: 8 * time.Second}
	t := &http.Transport{Proxy: http.ProxyFromEnvironment, DisableKeepAlives: true, TLSHandshakeTimeout: 8 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if name, _, err := net.SplitHostPort(addr); err == nil && cfSameHost(name, host) {
				addr = net.JoinHostPort(ip, vaultCFEdgePort)
			}
			return d.DialContext(ctx, network, addr)
		}}
	if vaultCFRoots != nil {
		t.TLSClientConfig = vaultCFRoots.Clone()
	}
	return &http.Client{Transport: t, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// vaultCFOutside prüft einmal: Der Tresor antwortet über Cloudflare, und alle gesperrten Adressen sind zu.
func (h *Handler) vaultCFOutside(ctx context.Context, host string) (g vaultOutside) {
	if h.vaultCFOutHook != nil {
		return h.vaultCFOutHook(ctx, host)
	}
	ip, err := vaultCFAddr(ctx, host)
	if err != nil {
		return vaultOutside{Err: err.Error()}
	}
	c := vaultCFClient(host, ip)
	ask := func(method, path string) (code int, body, ray, loc string, err error) {
		var rd io.Reader
		if method == http.MethodPost {
			rd = strings.NewReader("{}")
		}
		req, err := http.NewRequestWithContext(ctx, method, "https://"+host+"/", rd)
		if err != nil {
			return 0, "", "", "", err
		}
		p, err := url.PathUnescape(path)
		if err != nil {
			return 0, "", "", "", err
		}
		req.URL.Path, req.URL.RawPath = p, path // unverändert auf die Leitung
		if rd != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.Do(req)
		if err != nil {
			return 0, "", "", "", err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return resp.StatusCode, string(b), resp.Header.Get("CF-Ray"), resp.Header.Get("Location"), nil
	}
	code, body, ray, loc, err := ask(http.MethodGet, "/alive")
	if err != nil {
		var cert *tls.CertificateVerificationError
		if errors.As(err, &cert) {
			return vaultOutside{Err: "Cloudflare hat für " + host + " noch kein gültiges Zertifikat (die kostenlosen gelten nur für eine Ebene unter der Domain)"}
		}
		return vaultOutside{Err: "Der Tresor antwortet von außen nicht"}
	}
	switch {
	case ray == "":
		return vaultOutside{Err: "Die Antwort kam nicht über Cloudflare"}
	case code == http.StatusOK && vaultOutAliveRe.MatchString(body):
	case code == http.StatusForbidden || code == http.StatusServiceUnavailable && strings.Contains(body, "<") || strings.Contains(loc, "cloudflareaccess.com"):
		g.Err = "Bei Cloudflare steht eine Anmeldung oder Abfrage vor dem Tresor (Access oder Bot-Abwehr). Damit funktionieren App und Browser-Erweiterung nicht"
	default:
		g.Err = "Der Tresor antwortet von außen nicht richtig (HTTP " + strconv.Itoa(code) + ")"
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	note := func(open bool, msg string) {
		mu.Lock()
		defer mu.Unlock()
		if open && !g.Open || g.Err == "" {
			g.Open, g.Err = g.Open || open, msg
		}
	}
	for _, p := range vaultOutLocked {
		for _, m := range []string{http.MethodGet, http.MethodPost} {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer func() { <-sem; wg.Done() }()
				code, _, _, loc, err := ask(m, p)
				switch {
				case strings.Contains(loc, "cloudflareaccess.com"): // die Anmeldung von Cloudflare, nicht der Tresor
					note(false, "Bei Cloudflare steht eine Anmeldung vor dem Tresor (Access)")
				case err != nil || code == http.StatusTooManyRequests || code >= 500:
					note(false, "Die Sperre ließ sich von außen nicht vollständig prüfen")
				case code != http.StatusNotFound && code != http.StatusForbidden && code != http.StatusBadRequest:
					note(true, "Eine gesperrte Adresse ist von außen erreichbar ("+m+" "+p+", HTTP "+strconv.Itoa(code)+")")
				}
			}()
		}
	}
	wg.Wait()
	return g
}

// vaultCFOutsideWait wiederholt die Prüfung, bis sie gelingt, eine offene Adresse findet oder die Versuche um sind.
func (h *Handler) vaultCFOutsideWait(ctx context.Context, host string, stop func() error) (g vaultOutside, err error) {
	for i := range vaultCFTries {
		if i > 0 {
			select {
			case <-ctx.Done():
				return g, ctx.Err()
			case <-time.After(vaultCFEvery):
			}
		}
		if err := stop(); err != nil {
			return g, err
		}
		if g = h.vaultCFOutside(ctx, host); g.Open || g.Err == "" {
			return g, nil
		}
	}
	return g, nil
}
