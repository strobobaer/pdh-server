package inet

// Vermittler: Alle Programme des Servers kennen nur http://127.0.0.1:<Port>; er hängt die Anmeldung an und verbindet zum
// echten Proxy. Er bricht nichts auf, lässt nur Port 80 und 443 und nur die nötigen Methoden zu und nie Ziele im Haus
// (outside.go). Fehlertexte und Protokoll nennen weder Ziel noch Anmeldung.

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// relayHeader: Der Vermittler läuft, der Proxy dahinter antwortet aber nicht. Die Probe unterscheidet das von einer Ablehnung.
// Bei einer eigenen Ablehnung steht dort der Grund (outside.go).
const relayHeader = "X-Pdh-Vermittler"

const (
	relayDial    = 5 * time.Second // samt TLS; mit der Namensauflösung kürzer als die Probe (10 s), sonst sähe sie nur eine Zeitüberschreitung
	relayTunnels = 2000
	relayIdle    = 10 * time.Minute // so lange darf ein Tunnel ohne Daten offen bleiben
)

var relayMethods = []string{http.MethodGet, http.MethodHead, http.MethodPost} // dazu CONNECT

type Relay struct {
	Upstream *url.URL    // samt Anmeldung
	TLS      *tls.Config // nur für https-Proxys; nil = Bestand des Systems
	Ident    string      // eigenes Zertifikat samt Schlüssel (client.go), "" = keines
	Log      func(string)

	asked   atomic.Bool   // der Proxy hat nach einem Zertifikat gefragt
	idle    time.Duration // 0 = relayIdle
	targets outside
	tunnels atomic.Int32
	once    sync.Once
	http    *httputil.ReverseProxy
	mu      sync.Mutex
	told    map[string]time.Time
}

// say: jede Ursache höchstens einmal je Minute.
func (r *Relay) say(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.told == nil {
		r.told = map[string]time.Time{}
	}
	if now := time.Now(); now.Sub(r.told[s]) > time.Minute {
		r.told[s] = now
		if r.Log != nil {
			r.Log(s)
		}
	}
}

func (r *Relay) fail(w http.ResponseWriter, code int, why string) {
	if why != "" {
		w.Header().Set(relayHeader, why)
	}
	http.Error(w, http.StatusText(code), code)
}

// refused beantwortet eine Anfrage an ein nicht erlaubtes Ziel.
func (r *Relay) refused(w http.ResponseWriter, req *http.Request, host, port string) bool {
	why := r.targets.refuse(req.Context(), host, port)
	switch why {
	case "":
		return false
	case refuseDNS:
		r.fail(w, http.StatusBadGateway, why)
	default:
		r.fail(w, http.StatusForbidden, why)
	}
	return true
}

func (r *Relay) init() {
	// Die Verbindung samt TLS baut dial auf; für den Transport ist der Proxy deshalb immer http
	via := *r.Upstream
	via.Scheme = "http"
	tr := &http.Transport{Proxy: http.ProxyURL(&via), DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return r.dial(ctx) },
		ResponseHeaderTimeout: 60 * time.Second, IdleConnTimeout: 30 * time.Second, MaxIdleConns: 20, DisableCompression: true}
	r.http = &httputil.ReverseProxy{Transport: tr, FlushInterval: -1, ErrorLog: log.New(io.Discard, "", 0),
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL, p.Out.Host = p.In.URL, p.In.Host
			p.Out.Header.Del("Max-Forwards")
			p.Out.Header.Del("Upgrade")
			p.Out.Header.Del("Connection")
		},
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode == http.StatusProxyAuthRequired {
				r.say("Der Proxy nimmt die Anmeldung nicht an (407)")
			}
			plainError(resp)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			r.down(w, err, "Der Proxy ist nicht erreichbar")
		}}
}

// plainError: Eine Fehlerseite des Proxys kann die Anfrage wiedergeben. Weiter geht nur, was Programme brauchen.
func plainError(resp *http.Response) {
	if resp.StatusCode < 400 {
		return
	}
	keep := http.Header{}
	for _, k := range []string{"Proxy-Authenticate", "Www-Authenticate", "Retry-After", "Date"} {
		if v := resp.Header.Values(k); len(v) > 0 {
			keep[k] = v
		}
	}
	resp.Body.Close()
	text := http.StatusText(resp.StatusCode) + "\n"
	keep.Set("Content-Type", "text/plain; charset=utf-8")
	keep.Set("Content-Length", strconv.Itoa(len(text)))
	resp.Header, resp.Trailer, resp.ContentLength, resp.TransferEncoding = keep, nil, int64(len(text)), nil
	resp.Body = io.NopCloser(strings.NewReader(text))
}

func (r *Relay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.once.Do(r.init)
	if req.Method == http.MethodConnect {
		r.tunnel(w, req)
		return
	}
	port := req.URL.Port()
	if port == "" {
		port = "80"
	}
	switch {
	case !slices.Contains(relayMethods, req.Method):
		w.Header().Set("Allow", "GET, HEAD, POST, CONNECT")
		r.fail(w, http.StatusMethodNotAllowed, "")
	case req.URL.Scheme != "http" || req.URL.Host == "":
		r.fail(w, http.StatusBadRequest, "")
	case !r.refused(w, req, req.URL.Hostname(), port):
		r.http.ServeHTTP(w, req)
	}
}

func (r *Relay) dial(ctx context.Context) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, relayDial)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", r.Upstream.Host)
	if err != nil || r.Upstream.Scheme != "https" {
		return c, err
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if r.TLS != nil {
		cfg = r.TLS.Clone()
	}
	cfg.ServerName = r.Upstream.Hostname()
	own, err := identPair(r.Ident)
	if err != nil {
		c.Close()
		return nil, err
	}
	p := &proxyConn{own: own != nil}
	// Nur hier, gegenüber dem Proxy: Die Verbindung zum Ziel bauen die Programme selbst auf und sehen das Zertifikat nie
	cfg.GetClientCertificate = func(want *tls.CertificateRequestInfo) (*tls.Certificate, error) {
		r.asked.Store(true)
		p.offer(want, own)
		if own == nil {
			return &tls.Certificate{}, nil
		}
		return own, nil // auch, wenn der Proxy andere Aussteller nennt: Dann sagt er selbst, dass es nicht passt
	}
	p.Conn = tls.Client(c, cfg)
	if err := p.HandshakeContext(ctx); err != nil {
		c.Close()
		return nil, p.why(err)
	}
	return p, nil
}

var (
	errTrust = errors.New("proxy: Aussteller unbekannt")
	errNeed  = errors.New("proxy: verlangt ein Zertifikat")
	errCert  = errors.New("proxy: nimmt das Zertifikat nicht an")
	errDated = errors.New("proxy: sein Zertifikat gilt gerade nicht")
)

// proxyConn: verschlüsselte Verbindung zum Proxy. Ob er das Zertifikat annimmt, zeigt sich bei TLS 1.3 erst beim ersten Lesen.
type proxyConn struct {
	*tls.Conn
	asked, own bool
	misfit     bool        // Schlüsselart oder Signaturverfahren passen nicht zu dem, was der Proxy verlangt
	got        atomic.Bool // der Proxy hat geantwortet
}

// offer merkt sich, dass der Proxy gefragt hat und ob Schlüsselart und Signaturverfahren passen.
func (p *proxyConn) offer(want *tls.CertificateRequestInfo, own *tls.Certificate) {
	p.asked = true
	if own != nil {
		ask := *want
		ask.AcceptableCAs = nil // die Aussteller beurteilt der Proxy
		p.misfit = ask.SupportsCertificate(own) != nil
	}
}

func (p *proxyConn) Read(b []byte) (int, error) {
	n, err := p.Conn.Read(b)
	if n > 0 {
		p.got.Store(true)
	} else if err != nil && !p.got.Load() {
		err = p.why(err)
	}
	return n, err
}

func (p *proxyConn) Write(b []byte) (int, error) {
	n, err := p.Conn.Write(b)
	if err != nil && !p.got.Load() {
		err = p.why(err)
	}
	return n, err
}

// why: Liegt es am Vertrauen oder am Zertifikat? Ein Proxy, der danach gefragt hat und dann ohne Antwort auflegt, lehnt es ab.
func (p *proxyConn) why(err error) error {
	var bad *tls.CertificateVerificationError
	var op *net.OpError
	var ne net.Error
	var invalid x509.CertificateInvalidError
	switch {
	case errors.As(err, &bad):
		if errors.As(err, &invalid) && invalid.Reason == x509.Expired { // auch „noch nicht gültig“
			return fmt.Errorf("%w: %w", errDated, err)
		}
		return fmt.Errorf("%w: %w", errTrust, err)
	case p.asked && p.misfit:
		return fmt.Errorf("%w: %w", errCert, err)
	case !p.asked || errors.Is(err, net.ErrClosed) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout(),
		errors.As(err, &op) && op.Op == "local error": // hier entdeckt, nicht vom Proxy gemeldet
		return err
	case errors.As(err, &op) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		if p.own {
			return fmt.Errorf("%w: %w", errCert, err)
		}
		return fmt.Errorf("%w: %w", errNeed, err)
	}
	return err
}

// down: Der Proxy ist nicht nutzbar; Grund für Protokoll und Probe.
func (r *Relay) down(w http.ResponseWriter, err error, other string) {
	why := refuseDown
	switch {
	case errors.Is(err, errTrust):
		why, other = refuseTrust, "Dem Zertifikat des Proxys vertraut der Server nicht"
	case errors.Is(err, errDated):
		why, other = refuseDated, "Das Zertifikat des Proxys gilt gerade nicht (abgelaufen, oder die Uhr des Servers geht falsch)"
	case errors.Is(err, errNeed):
		why, other = refuseNeed, "Der Proxy verlangt ein eigenes Zertifikat"
	case errors.Is(err, errCert):
		why, other = refuseCert, "Der Proxy nimmt das eigene Zertifikat offenbar nicht an"
	}
	r.say(other)
	r.fail(w, http.StatusBadGateway, why)
}

func (r *Relay) tunnel(w http.ResponseWriter, req *http.Request) {
	host, port, err := net.SplitHostPort(req.Host)
	if err != nil {
		r.fail(w, http.StatusBadRequest, "")
		return
	}
	defer r.tunnels.Add(-1)
	if r.tunnels.Add(1) > relayTunnels {
		r.say("Zu viele Verbindungen gleichzeitig")
		r.fail(w, http.StatusServiceUnavailable, refuseFull)
		return
	}
	if r.refused(w, req, host, port) {
		return
	}
	up, err := r.dial(req.Context())
	if err != nil {
		r.down(w, err, "Der Proxy ist nicht erreichbar")
		return
	}
	defer up.Close()
	target := net.JoinHostPort(host, port)
	head := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n"
	if u := r.Upstream.User; u != nil {
		pass, _ := u.Password()
		head += "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(u.Username()+":"+pass)) + "\r\n"
	}
	_ = up.SetDeadline(time.Now().Add(30 * time.Second))
	br := bufio.NewReader(up)
	var resp *http.Response
	if _, err = io.WriteString(up, head+"\r\n"); err == nil {
		resp, err = http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	}
	if err != nil {
		r.down(w, err, "Der Proxy antwortet nicht verständlich")
		return
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusProxyAuthRequired {
			r.say("Der Proxy nimmt die Anmeldung nicht an (407)")
			for _, v := range resp.Header.Values("Proxy-Authenticate") {
				w.Header().Add("Proxy-Authenticate", v)
			}
		}
		code := resp.StatusCode
		if code < 300 || code > 599 {
			code = http.StatusBadGateway
		}
		r.fail(w, code, "")
		return
	}
	_ = up.SetDeadline(time.Time{})
	down, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer down.Close()
	_ = down.SetDeadline(time.Time{})
	if _, err := io.WriteString(down, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	idle := r.idle
	if idle == 0 {
		idle = relayIdle
	}
	quiet := time.AfterFunc(idle, func() { _ = down.Close(); _ = up.Close() })
	defer quiet.Stop()
	done := make(chan struct{}, 2)
	pipe := func(dst net.Conn, src io.Reader) {
		_, err := io.Copy(dst, readerFunc(func(p []byte) (int, error) {
			n, err := src.Read(p)
			if n > 0 {
				quiet.Reset(idle)
			}
			return n, err
		}))
		if c, ok := dst.(interface{ CloseWrite() error }); ok && err == nil {
			_ = c.CloseWrite() // eine Seite ist fertig, die andere darf noch senden
		} else {
			_ = down.Close()
			_ = up.Close()
		}
		done <- struct{}{}
	}
	go pipe(up, buf.Reader)
	go pipe(down, br)
	<-done
	<-done
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// Serve bedient den Vermittler, bis ctx endet.
func (r *Relay) Serve(ctx context.Context, l net.Listener) error {
	s := &http.Server{Handler: r, ReadHeaderTimeout: 15 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 64 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	go func() { <-ctx.Done(); _ = s.Close() }()
	if err := s.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
