package web

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/cfaccess"
)

// Probe von außen: Das PDH ruft den internen Namen wie ein fremdes Gerät über Cloudflare auf. Jede Antwort muss von Cloudflare
// Access stammen (Weiterleitung zur Anmeldung der Organisation oder Ablehnung), auch mit einem erfundenen Nachweis. Der Name
// wird an der Namensauflösung im Haus vorbei erfragt.

const warpTries = 14 // DNS braucht bis zu zwei Minuten

// Variablen für Tests.
var (
	warpDoH      = "https://cloudflare-dns.com/dns-query"
	warpEvery    = 8 * time.Second
	warpEdgePort = "443"
	warpRoots    *tls.Config
	warpAnyIP    bool
)

// warpOutside: Open = eine Antwort kam ohne Anmeldung bei Cloudflare; Err = warum die Probe nicht bestanden ist.
type warpOutside struct {
	Open bool
	Err  string
}

// warpProbes: Wege, die ohne Anmeldung nie antworten dürfen; darunter solche, die das PDH selbst ohne Anmeldung beantwortet.
var warpProbes = []struct {
	Method, Path string
	Fake         bool // mit erfundenem Nachweis
}{
	{"GET", "/", false}, {"GET", "/login", false}, {"GET", "/health", false}, {"GET", "/login", true}, {"GET", "/health", true},
	{"GET", "/api/v1/faults", true}, {"GET", "/api/app/version", false}, {"GET", "/mcp", false}, {"POST", "/login", true}, {"OPTIONS", "/login", false},
	{"GET", "/.well-known/security.txt", false}, {"GET", "/favicon.ico", false},
}

// warpAddr: die öffentliche Adresse des Namens, über DNS-over-HTTPS.
func warpAddr(ctx context.Context, host string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, warpDoH+"?type=A&name="+url.QueryEscape(host), nil)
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
				if !warpAnyIP && (!ip.IsGlobalUnicast() || ip.IsPrivate()) {
					return "", errors.New("Der Name zeigt im Internet auf eine Adresse im Haus")
				}
				return ip.String(), nil
			}
		}
	}
	return "", errors.New("Der Name ist im Internet noch nicht bekannt")
}

// warpClient spricht den Namen über seine öffentliche Adresse an; Zertifikat und Name werden normal geprüft.
func warpClient(host, ip string) *http.Client {
	d := &net.Dialer{Timeout: 8 * time.Second}
	t := &http.Transport{Proxy: http.ProxyFromEnvironment, DisableKeepAlives: true, TLSHandshakeTimeout: 8 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if name, _, err := net.SplitHostPort(addr); err == nil && cfSameHost(name, host) {
				addr = net.JoinHostPort(ip, warpEdgePort)
			}
			return d.DialContext(ctx, network, addr)
		}}
	if warpRoots != nil {
		t.TLSClientConfig = warpRoots.Clone()
	}
	return &http.Client{Transport: t, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// warpFromAccess: Stammt die Antwort von Cloudflare Access dieser Organisation?
func warpFromAccess(resp *http.Response, team string) bool {
	if resp.Header.Get("CF-Ray") == "" {
		return false
	}
	switch code := resp.StatusCode; {
	case code >= 300 && code < 400:
		u, err := url.Parse(resp.Header.Get("Location"))
		return err == nil && u.Scheme == "https" && strings.EqualFold(u.Host, team+".cloudflareaccess.com")
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return resp.Header.Get("Cf-Access-Domain") != "" || resp.Header.Get("Cf-Access-Aud") != "" || strings.Contains(strings.ToLower(resp.Header.Get("Www-Authenticate")), "cloudflare-access")
	}
	return false
}

// warpEdgeBlock: Cloudflare hat die Anfrage selbst angehalten (Bot-Prüfung, Firewall-Regel, Sperrseite). Das sagt nichts darüber, ob
// die Anmeldung davor steht: Die Probe ist nicht bestanden, der Zugang aber auch nicht nachweislich offen.
func warpEdgeBlock(resp *http.Response) bool {
	if resp.Header.Get("Cf-Mitigated") != "" { // eindeutig, gleich mit welchem Status
		return true
	}
	if resp.Header.Get("CF-Ray") == "" || resp.StatusCode < 400 {
		return false
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return bytes.Contains(b, []byte("cf-error-details")) || bytes.HasPrefix(bytes.TrimSpace(b), []byte("error code: 1"))
}

// warpProbe prüft einmal.
func (h *Handler) warpProbe(ctx context.Context, c warpState) (g warpOutside) {
	if h.warpOutHook != nil {
		return h.warpOutHook(ctx, c)
	}
	ip, err := warpAddr(ctx, c.Host)
	if err != nil {
		return warpOutside{Err: err.Error()}
	}
	cl := warpClient(c.Host, ip)
	for _, p := range warpProbes {
		req, err := http.NewRequestWithContext(ctx, p.Method, "https://"+c.Host+p.Path, nil)
		if err != nil {
			return warpOutside{Err: err.Error()}
		}
		if p.Fake {
			req.Header.Set(cfaccess.Header, "eyJhbGciOiJub25lIn0.e30.")
			req.Header.Set("Cookie", "CF_Authorization=eyJhbGciOiJub25lIn0.e30.")
		}
		resp, err := cl.Do(req)
		if err != nil {
			var cert *tls.CertificateVerificationError
			if errors.As(err, &cert) {
				return warpOutside{Err: "Cloudflare hat für diesen Namen noch kein gültiges Zertifikat"}
			}
			return warpOutside{Err: "Cloudflare antwortet unter diesem Namen noch nicht"}
		}
		block := warpEdgeBlock(resp)
		_ = resp.Body.Close()
		switch {
		case warpFromAccess(resp, c.Team):
		case block:
			g.Err = firstNonEmpty(g.Err, "Eine Bot-Prüfung oder Firewall-Regel bei Cloudflare hält die Probe an (HTTP "+strconv.Itoa(resp.StatusCode)+"). Bitte dort für diesen Namen ausnehmen")
		case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
			// 5xx ohne Anmeldung: Die Anfrage kam an Access vorbei bis zum Tunnel oder Cloudflare ist gestört – nie „bestanden“
			g.Err = firstNonEmpty(g.Err, "Cloudflare antwortet nicht wie erwartet (HTTP "+strconv.Itoa(resp.StatusCode)+")")
		default:
			return warpOutside{Open: true, Err: "Ohne Anmeldung kam eine Antwort (" + p.Method + " " + p.Path + ", HTTP " + strconv.Itoa(resp.StatusCode) + ")"}
		}
	}
	return g
}

// warpProbeWait wiederholt die Probe, bis sie besteht oder die Versuche um sind. Auch eine Antwort ohne Anmeldung wird
// wiederholt: Solange es kein Ziel gibt, führt der Name ins Leere, und Cloudflare braucht einen Moment für die neue Anwendung.
func (h *Handler) warpProbeWait(ctx context.Context, c warpState, tries int, stop func() error) (g warpOutside, err error) {
	for i := range tries {
		if i > 0 {
			select {
			case <-ctx.Done():
				return g, ctx.Err()
			case <-time.After(warpEvery):
			}
		}
		if err := stop(); err != nil {
			return g, err
		}
		if g = h.warpProbe(ctx, c); g.Err == "" {
			return g, nil
		}
	}
	return g, nil
}
