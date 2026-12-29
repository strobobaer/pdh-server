package inet

// Vermittler: Alle Programme des Servers kennen nur http://127.0.0.1:<Port>; er hängt die Anmeldung an und verbindet zum
// echten Proxy. Er bricht nichts auf, lässt nur Port 80 und 443 zu und nie Ziele im Haus. Fehlertexte und Protokoll nennen
// weder Ziel noch Anmeldung.

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

// relayHeader: Der Vermittler läuft, der Proxy dahinter antwortet aber nicht. Die Probe unterscheidet das von einer Ablehnung.
const relayHeader = "X-Pdh-Vermittler"

type Relay struct {
	Upstream *url.URL    // samt Anmeldung
	TLS      *tls.Config // nur für https-Proxys; nil = Bestand des Systems
	Log      func(string)

	once sync.Once
	http *httputil.ReverseProxy
	mu   sync.Mutex
	told map[string]time.Time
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

// relayAllowed: nur Ziele im Internet. Namen löst erst der Proxy auf; hier fallen nur eindeutige Ziele im Haus heraus.
func relayAllowed(host, port string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if port != "80" && port != "443" {
		return false
	}
	if a, err := netip.ParseAddr(host); err == nil {
		a = a.Unmap()
		return a.IsGlobalUnicast() && !a.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(a)
	}
	return hostOK(host) && strings.Contains(host, ".") && !strings.HasSuffix(host, ".local") && !strings.HasSuffix(host, ".ts.net") &&
		!strings.HasSuffix(host, ".internal") && !strings.HasSuffix(host, ".localhost")
}

func (r *Relay) fail(w http.ResponseWriter, code int, why string) {
	if why != "" {
		w.Header().Set(relayHeader, why)
	}
	http.Error(w, http.StatusText(code), code)
}

func (r *Relay) init() {
	tr := &http.Transport{Proxy: http.ProxyURL(r.Upstream), TLSClientConfig: r.TLS, DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 60 * time.Second, IdleConnTimeout: 30 * time.Second, MaxIdleConns: 20, DisableCompression: true}
	r.http = &httputil.ReverseProxy{Transport: tr, FlushInterval: -1, ErrorLog: log.New(io.Discard, "", 0),
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL, p.Out.Host = p.In.URL, p.In.Host
		},
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode == http.StatusProxyAuthRequired {
				r.say("Der Proxy nimmt die Anmeldung nicht an (407)")
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			r.say("Der Proxy ist nicht erreichbar")
			r.fail(w, http.StatusBadGateway, "down")
		}}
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
	case req.URL.Scheme != "http" || req.URL.Host == "":
		r.fail(w, http.StatusBadRequest, "")
	case !relayAllowed(req.URL.Hostname(), port):
		r.fail(w, http.StatusForbidden, "ziel")
	default:
		r.http.ServeHTTP(w, req)
	}
}

func (r *Relay) dial(ctx context.Context) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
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
	t := tls.Client(c, cfg)
	if err := t.HandshakeContext(ctx); err != nil {
		c.Close()
		return nil, err
	}
	return t, nil
}

func (r *Relay) tunnel(w http.ResponseWriter, req *http.Request) {
	host, port, err := net.SplitHostPort(req.Host)
	if err != nil || !relayAllowed(host, port) {
		r.fail(w, http.StatusForbidden, "ziel")
		return
	}
	up, err := r.dial(req.Context())
	if err != nil {
		r.say("Der Proxy ist nicht erreichbar")
		r.fail(w, http.StatusBadGateway, "down")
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
		r.say("Der Proxy antwortet nicht verständlich")
		r.fail(w, http.StatusBadGateway, "down")
		return
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusProxyAuthRequired {
			r.say("Der Proxy nimmt die Anmeldung nicht an (407)")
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
	done := make(chan struct{}, 2)
	pipe := func(dst net.Conn, src io.Reader) {
		_, err := io.Copy(dst, src)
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

// Serve bedient den Vermittler, bis ctx endet.
func (r *Relay) Serve(ctx context.Context, l net.Listener) error {
	s := &http.Server{Handler: r, ReadHeaderTimeout: 15 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 64 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	go func() { <-ctx.Done(); _ = s.Close() }()
	if err := s.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
