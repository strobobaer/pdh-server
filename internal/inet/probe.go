package inet

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// State: Einstufung einer Probe. Die Texte dazu stehen in der Oberfläche.
type State string

const (
	StateOK         State = "ok"          // erreichbar, öffentlicher Aussteller
	StateBrokenOK   State = "broken_ok"   // aufgebrochen, der Server vertraut dem Aussteller
	StateBroken     State = "broken"      // Aussteller unbekannt: aufgebrochen, Zertifikat fehlt
	StateDNS        State = "dns"         // Name nicht aufgelöst
	StateProxyDown  State = "proxy_down"  // Proxy nicht erreichbar
	StateProxyAuth  State = "proxy_auth"  // 407
	StateProxyKind  State = "proxy_kind"  // 407, aber „Basic“ ist nicht dabei (NTLM, Kerberos …)
	StateProxyDeny  State = "proxy_deny"  // 403 oder andere Ablehnung des Proxys
	StateProxyTrust State = "proxy_trust" // https-Proxy mit unbekanntem Aussteller
	StateProxyNeed  State = "proxy_need"  // der Proxy verlangt ein eigenes Zertifikat
	StateProxyCert  State = "proxy_cert"  // der Proxy nimmt das eigene Zertifikat nicht an
	StateProxyDate  State = "proxy_date"  // das Zertifikat des https-Proxys gilt gerade nicht
	StateInside     State = "inside"      // Ziel im Haus: geht nicht über den Proxy, gehört in die Ausnahmen
	StateDown       State = "down"        // Ziel nicht erreichbar (Zeit, abgewiesen)
	StateCertDate   State = "cert_date"   // Zertifikat gilt (noch) nicht
	StateCertOther  State = "cert_other"  // Zertifikat unbrauchbar oder für einen anderen Namen
	StateNotTested  State = "not_tested"  // die Zeit reichte nicht
	StateDenied     State = "denied"      // http-Paketquelle antwortet mit einer Ablehnung, z. B. einer Sperrseite
)

// Good: Das Ziel ist nutzbar.
func (s State) Good() bool { return s == StateOK || s == StateBrokenOK }

type Result struct {
	Key    string `json:"key"`
	State  State  `json:"state"`
	Issuer string `json:"issuer,omitempty"` // Aussteller laut Verbindung (nur Anzeige)
	Proxy  bool   `json:"proxy,omitempty"`
	Millis int64  `json:"ms"`

	Unasked bool `json:"unasked,omitempty"` // der Proxy hat nicht nach dem eigenen Zertifikat gefragt
}

type Options struct {
	Roots   *x509.CertPool                                                    // Vertrauen für diese Probe
	Local   map[string]bool                                                   // Fingerabdrücke der am Server eingetragenen Stammzertifikate
	Proxy   func(*http.Request) (*url.URL, error)                             // nil = ohne Proxy
	Timeout time.Duration                                                     // je Ziel, 0 = 10 s
	Dial    func(ctx context.Context, network, addr string) (net.Conn, error) // nil = net.Dialer; Tests
}

// Roots: Bestand des Systems plus die angegebenen Zertifikate (PEM). local enthält deren Fingerabdrücke.
func Roots(extra ...[]byte) (*x509.CertPool, map[string]bool, error) {
	pool, err := x509.SystemCertPool()
	if err != nil {
		return nil, nil, err
	}
	local := map[string]bool{}
	for _, raw := range extra {
		for rest := raw; ; {
			var b *pem.Block
			if b, rest = pem.Decode(rest); b == nil {
				break
			}
			if x, err := x509.ParseCertificate(b.Bytes); err == nil {
				pool.AddCert(x)
				local[fingerprint(x)] = true
			}
		}
	}
	return pool, local, nil
}

func fingerprint(x *x509.Certificate) string {
	s := sha256.Sum256(x.Raw)
	return hex.EncodeToString(s[:])
}

// ProbeAll prüft alle Ziele nebeneinander; die Reihenfolge bleibt.
func ProbeAll(ctx context.Context, o Options, list []Target) []Result {
	out := make([]Result, len(list))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, t := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i] = Probe(ctx, o, t)
		}()
	}
	wg.Wait()
	return out
}

var (
	errProxyAuth = errors.New("proxy: 407")
	errProxyKind = errors.New("proxy: 407 ohne Basic")
	errProxyDown = errors.New("proxy: hinter dem Vermittler nicht erreichbar")
	errProxyDeny = errors.New("proxy: abgelehnt")
	errInside    = errors.New("proxy: Ziel im Haus")
	errNoName    = errors.New("proxy: Name nicht aufgelöst")
)

// refusal: der Grund des Vermittlers als Fehler, sonst other.
func refusal(why string, other error) error {
	switch why {
	case refuseDown:
		return errProxyDown
	case refuseDNS:
		return errNoName
	case refuseInside:
		return errInside
	case refuseTrust:
		return errTrust
	case refuseNeed:
		return errNeed
	case refuseCert:
		return errCert
	case refuseDated:
		return errDated
	}
	return other
}

// Probe baut eine Verbindung zum Ziel auf und stuft sie ein. Es wird nichts gesendet außer einer Anfrage ohne Inhalt;
// Weiterleitungen folgt sie nicht. Die Prüfung des Zertifikats ist immer an: Bei unbekanntem Aussteller bricht der
// Aufbau ab, nur sein Name wird gemerkt.
func Probe(ctx context.Context, o Options, t Target) (res Result) {
	res = Result{Key: t.Key, State: StateNotTested}
	if ctx.Err() != nil || t.Probe == "" {
		return res
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()
	start := time.Now()
	defer func() { res.Millis = time.Since(start).Milliseconds() }()

	req, err := http.NewRequestWithContext(ctx, http.MethodHead, t.Probe, nil)
	if err != nil {
		return res
	}
	req.Header.Set("User-Agent", "PDH-Verbindungspruefung")
	var via *url.URL
	if o.Proxy != nil {
		if via, err = o.Proxy(req); err != nil {
			res.Proxy, res.State = true, classify(err, nil)
			if res.State == StateDown {
				res.State = StateProxyDown
			}
			return res
		}
	}
	res.Proxy = via != nil
	seen := &seen{local: o.Local}
	tr := &http.Transport{
		Proxy: func(*http.Request) (*url.URL, error) { return via, nil },
		// Geprüft wird wie immer von Go selbst, Kette und Name bzw. IP-Adresse, auch bei einem https-Proxy.
		// VerifyConnection merkt sich danach nur, wer das Zertifikat ausgestellt hat.
		TLSClientConfig: &tls.Config{RootCAs: o.Roots, VerifyConnection: seen.note, MinVersion: tls.VersionTLS12},
		DialContext:     o.Dial,
		OnProxyConnectResponse: func(_ context.Context, _ *url.URL, _ *http.Request, r *http.Response) error {
			switch {
			case r.StatusCode == http.StatusOK:
				return nil
			case r.StatusCode == http.StatusProxyAuthRequired && otherLogin(r.Header):
				return errProxyKind
			case r.StatusCode == http.StatusProxyAuthRequired:
				return errProxyAuth
			}
			return refusal(r.Header.Get(relayHeader), errProxyDeny)
		},
		DisableKeepAlives: true,
	}
	if tr.DialContext == nil {
		tr.DialContext = (&net.Dialer{}).DialContext
	}
	if dial := tr.DialContext; via != nil {
		// Vor der Zeit der Probe: Sonst fehlte, dass es am Proxy lag
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			ctx, cancel := context.WithTimeout(ctx, o.Timeout/2)
			defer cancel()
			return dial(ctx, network, addr)
		}
	}
	resp, err := tr.RoundTrip(req)
	if err == nil {
		resp.Body.Close()
		res.Issuer = seen.issuer
		switch {
		case via != nil && resp.Header.Get(relayHeader) != "":
			res.State = classify(refusal(resp.Header.Get(relayHeader), errProxyDeny), via)
		case resp.StatusCode == http.StatusProxyAuthRequired && otherLogin(resp.Header):
			res.State = StateProxyKind
		case resp.StatusCode == http.StatusProxyAuthRequired:
			res.State = StateProxyAuth
		case via != nil && req.URL.Scheme == "http" && resp.StatusCode == http.StatusForbidden:
			res.State = StateProxyDeny
		case req.URL.Scheme == "http" && deniedStatus(resp.StatusCode):
			res.State = StateDenied
		case seen.viaLocal:
			res.State = StateBrokenOK
		default:
			res.State = StateOK
		}
		return res
	}
	res.Issuer = seen.issuer
	var bad *tls.CertificateVerificationError
	if errors.As(err, &bad) && len(bad.UnverifiedCertificates) > 0 {
		res.Issuer = issuerName(bad.UnverifiedCertificates[0])
	}
	res.State = classify(err, via)
	return res
}

// deniedStatus: Über http gibt es kein Zertifikat, an dem eine Sperrseite auffällt; nur die Antwort verrät sie.
func deniedStatus(code int) bool {
	return code == http.StatusUnauthorized || code == http.StatusForbidden || code == http.StatusUnavailableForLegalReasons ||
		code == http.StatusNetworkAuthenticationRequired
}

// otherLogin: Der Proxy nennt Anmeldearten, aber nicht „Basic“ – mit Benutzer und Kennwort geht es dort nicht.
func otherLogin(h http.Header) bool {
	kinds := h.Values("Proxy-Authenticate")
	return len(kinds) > 0 && !strings.Contains(strings.ToLower(strings.Join(kinds, ",")), "basic")
}

func classify(err error, via *url.URL) State {
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var host x509.HostnameError
	var dns *net.DNSError
	var op *net.OpError
	switch {
	case errors.Is(err, errProxyKind):
		return StateProxyKind
	case errors.Is(err, errTrust):
		return StateProxyTrust
	case errors.Is(err, errDated):
		return StateProxyDate
	case errors.Is(err, errNeed):
		return StateProxyNeed
	case errors.Is(err, errCert):
		return StateProxyCert
	case errors.Is(err, errProxyDown):
		return StateProxyDown
	case errors.Is(err, errProxyAuth):
		return StateProxyAuth
	case errors.Is(err, errProxyDeny):
		return StateProxyDeny
	case errors.Is(err, errInside):
		return StateInside
	case errors.Is(err, errNoName):
		return StateDNS
	case errors.As(err, &unknown):
		return StateBroken
	case errors.As(err, &invalid):
		if invalid.Reason == x509.Expired {
			return StateCertDate
		}
		return StateCertOther
	case errors.As(err, &host):
		return StateCertOther
	case via != nil && errors.As(err, &op) && (op.Op == "proxyconnect" || op.Op == "dial"):
		return StateProxyDown
	case errors.As(err, &dns):
		return StateDNS
	}
	return StateDown
}

// seen: was die geprüfte Verbindung über den Aussteller verrät.
type seen struct {
	local    map[string]bool
	mu       sync.Mutex
	issuer   string
	viaLocal bool
}

func (v *seen) note(cs tls.ConnectionState) error {
	if len(cs.PeerCertificates) == 0 || len(cs.VerifiedChains) == 0 {
		return errors.New("ungeprüfte Verbindung")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.issuer = issuerName(cs.PeerCertificates[0])
	// Aufgebrochen heißt: Jeder gültige Weg endet bei einem Stammzertifikat, das am Server von Hand eingetragen ist.
	v.viaLocal = true
	for _, ch := range cs.VerifiedChains {
		if !v.local[fingerprint(ch[len(ch)-1])] {
			v.viaLocal = false
		}
	}
	return nil
}

// Worse: Pflichtziele, die vorher nutzbar waren und es jetzt nicht mehr sind. Eine Ablehnung über http zählt nicht: Dort
// spielt kein Zertifikat mit, und die Rechner hinter einem Namen antworten verschieden (archive.ubuntu.com).
func Worse(before, after []Result, must map[string]bool) []string {
	now := map[string]State{}
	for _, r := range after {
		now[r.Key] = r.State
	}
	var out []string
	for _, r := range before {
		if must[r.Key] && r.State.Good() && !now[r.Key].Good() && now[r.Key] != StateDenied {
			out = append(out, r.Key)
		}
	}
	return out
}

// CleanLines: Ausgabe eines Skripts für die Anzeige – ohne Steuerzeichen, höchstens n Zeichen.
func CleanLines(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r != '\n' && (r < ' ' || r == 0x7f) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	if r := []rune(strings.TrimSpace(s)); len(r) > n {
		return string(r[:n]) + "…"
	}
	return strings.TrimSpace(s)
}
