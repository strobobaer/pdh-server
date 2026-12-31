package web

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/inet"

	"software.sslmate.com/src/go-pkcs12"
)

const identFilePass = "Datei-Geheim-7"

// inetTestP12: .p12 mit Kennwort, dazu Zertifikat und Schlüssel einzeln.
func inetTestP12(t *testing.T) (p12, cert, key []byte) {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	c := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "pdh.firma.local"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(20*24*time.Hour + time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	x, _ := x509.ParseCertificate(der)
	if p12, err = pkcs12.Modern.Encode(k, x, nil, identFilePass); err != nil {
		t.Fatal(err)
	}
	kd, _ := x509.MarshalPKCS8PrivateKey(k)
	return p12, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd})
}

func (f *inetWebFix) upload(form url.Values, files map[string][]byte) *httptest.ResponseRecorder {
	return f.uploadVia("127.0.0.1:5000", "https", form, files)
}

func (f *inetWebFix) uploadVia(from, proto string, form url.Values, files map[string][]byte) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k := range form {
		_ = mw.WriteField(k, form.Get(k))
	}
	for n, raw := range files {
		fw, _ := mw.CreateFormFile(n, n+".p12")
		_, _ = fw.Write(raw)
	}
	mw.Close()
	r := httptest.NewRequest(http.MethodPost, inetURL+"/proxy-check", &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	if r.RemoteAddr = from; proto != "" {
		r.Header.Set("X-Forwarded-Proto", proto)
	}
	r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: "u", FirstName: "A", LastName: "B", Role: users.RoleAdmin}))
	w := httptest.NewRecorder()
	f.h.InternetProxyCheckWeb(w, r)
	return w
}

func identForm() url.Values {
	return url.Values{"proxy_url": {"https://proxy.example:3129"}, "proxy_cert_pass": {identFilePass}}
}

// Wächter: Schlüssel und Kennwort der Datei stehen in keiner Antwort und keiner Nachricht; der Agent bekommt nur den Schlüssel.
func TestInternetIdentCheckAndApply(t *testing.T) {
	p12, cert, key := inetTestP12(t)
	info, _ := inet.IdentInfo(cert)
	info.PEM = ""
	for name, files := range map[string]map[string][]byte{"p12": {"proxy_cert": p12}, "PEM": {"proxy_cert": cert, "proxy_key": key}} {
		f := inetWebEnv(t)
		inner := f.h.netAgentHook
		f.h.netAgentHook = func(ctx context.Context, method, path string, body, out any) error {
			err := inner(ctx, method, path, body, out)
			if path == "/v1/internet/proxy/check" {
				f.st.Draft = &inetProxyDraft{ID: "abc", Proxy: inetProxyState{URL: "https://proxy.example:3129", Relay: true, Cert: &info}, Results: []inet.Result{{Key: "github", State: inet.StateOK, Proxy: true, Unasked: true}}}
				b, _ := json.Marshal(map[string]any{"draft": f.st.Draft})
				return json.Unmarshal(b, out)
			}
			return err
		}
		var told []string
		f.h.inetTellHook = func(s string) { told = append(told, s) }
		b := f.upload(identForm(), files).Body.String()
		sent, _ := f.body["ident"].(string)
		if !strings.Contains(sent, "PRIVATE KEY") || f.body["no_ident"] != false {
			t.Fatalf("%s: Agent bekam %v\n%s", name, f.body, b)
		}
		if raw, _ := json.Marshal(f.body); strings.Contains(string(raw), identFilePass) {
			t.Errorf("%s: Kennwort der Datei geht an den Agenten", name)
		}
		for _, want := range []string{"noch nichts geändert", "pdh.firma.local", info.Pretty(), "läuft in 20 Tagen ab", "nicht nach dem eigenen Zertifikat gefragt"} {
			if !strings.Contains(b, want) {
				t.Errorf("%s: Vorschau ohne %q", name, want)
			}
		}
		f.pwOK = true
		b2 := f.post(f.h.InternetProxyApplyWeb, url.Values{"draft": {"abc"}}).Body.String()
		job, _ := json.Marshal(f.body)
		if f.body["action"] != "proxy_set" || len(told) != 1 || !strings.Contains(told[0], "mit eigenem Zertifikat") {
			t.Errorf("%s: %s %q", name, job, told)
		}
		part := strings.Split(string(key), "\n")[1]
		for where, s := range map[string]string{"Antwort": b + b2, "Nachricht": strings.Join(told, ""), "Auftrag": string(job)} {
			if strings.Contains(s, "PRIVATE KEY") || strings.Contains(s, part) || strings.Contains(s, identFilePass) {
				t.Errorf("%s: Geheimnis in %s", name, where)
			}
		}
	}
}

func TestInternetIdentRefusals(t *testing.T) {
	p12, cert, _ := inetTestP12(t)
	for name, c := range map[string]struct {
		mod         func(url.Values)
		files       map[string][]byte
		field, want string
	}{
		"falsches Kennwort": {func(v url.Values) { v.Set("proxy_cert_pass", "falsch-99") }, map[string][]byte{"proxy_cert": p12}, "proxy_cert_pass", "stimmt nicht"},
		"ohne Kennwort":     {func(v url.Values) { v.Del("proxy_cert_pass") }, map[string][]byte{"proxy_cert": p12}, "proxy_cert_pass", "mit einem Kennwort geschützt"},
		"ohne Schlüssel":    {nil, map[string][]byte{"proxy_cert": cert}, "proxy_cert", "Der Schlüssel fehlt"},
		"http":              {func(v url.Values) { v.Set("proxy_url", "http://proxy.example:3128") }, map[string][]byte{"proxy_cert": p12}, "proxy_url", "https://"},
		"beides":            {func(v url.Values) { v.Set("proxy_cert_off", "1") }, map[string][]byte{"proxy_cert": p12}, "proxy_cert_off", "nicht beides"},
		"nur Kennwort":      {nil, nil, "proxy_cert", "fehlt die Datei"},
		"zu groß":           {nil, map[string][]byte{"proxy_cert": make([]byte, inet.MaxIdentFile+1)}, "proxy_cert", "zu groß"},
		"viel zu groß":      {nil, map[string][]byte{"proxy_cert": make([]byte, 5*inet.MaxIdentFile)}, "proxy_cert", "zu groß"},
	} {
		f := inetWebEnv(t)
		v := identForm()
		if c.mod != nil {
			c.mod(v)
		}
		w := f.upload(v, c.files)
		b := w.Body.String()
		if name == "viel zu groß" { // die übrigen Felder kamen nicht an
			if f.called("POST /v1/internet/proxy/check") || !strings.Contains(b, c.want) {
				t.Errorf("%s: angenommen", name)
			}
			continue
		}
		if f.called("POST /v1/internet/proxy/check") || w.Header().Get("X-PDH-Field") != c.field || !strings.Contains(b, c.want) {
			t.Errorf("%s: Feld %q", name, w.Header().Get("X-PDH-Field"))
		}
		if len(c.files) > 0 && !strings.Contains(b, "Bitte die Datei noch einmal wählen") && c.field != "proxy_cert_off" {
			t.Errorf("%s: kein Hinweis, die Datei neu zu wählen", name)
		}
		if strings.Contains(b, identFilePass) || strings.Contains(b, "falsch-99") {
			t.Errorf("%s: Kennwort in der Antwort", name)
		}
	}
}

func TestInternetIdentCardWidgetExpiry(t *testing.T) {
	_, cert, _ := inetTestP12(t)
	info, _ := inet.IdentInfo(cert)
	f := inetWebEnv(t)
	f.st.Proxy = &inetProxyState{URL: "https://proxy.example:3129", Relay: true, RelayUp: true, ID: "7", Cert: &info}
	b := f.post(f.h.InternetPanelWeb, nil).Body.String()
	for _, want := range []string{"pdh.firma.local", info.Pretty(), `name="proxy_cert_off"`, "bleibt das eingetragene Zertifikat", "Frag zuerst den Betreuer"} {
		if !strings.Contains(b, want) {
			t.Errorf("Karte ohne %q", want)
		}
	}
	lines := inetProxyLines("de", f.st)
	if len(lines) != 2 || lines[1].Kind != "warn" || lines[1].Text != "Eigenes Zertifikat für den Proxy: läuft in 20 Tagen ab" {
		t.Errorf("%+v", lines)
	}
	broken := inetProxyLines("de", inetAgentStatus{Proxy: &inetProxyState{URL: "https://p.example:1", RelayUp: true, Cert: &inet.Cert{Fingerprint: info.Fingerprint}}})
	if len(broken) != 2 || broken[1].Kind != "err" || !strings.Contains(broken[1].Text, "nicht lesbar") {
		t.Errorf("%+v", broken)
	}
	for stage, want := range map[string]string{"30": "Es ersetzt das alte", "ab": "abgelaufen"} {
		if s := inetIdentExpiry(info, stage); !strings.Contains(s, want) || strings.Contains(s, "Stammzertifikat") {
			t.Errorf("%s: %s", stage, s)
		}
	}
	for _, s := range []inet.State{inet.StateProxyTrust, inet.StateProxyNeed, inet.StateProxyCert, inet.StateProxyDate} {
		if kind, _, text, next := inetExplain("de", inet.Result{State: s}); kind != "err" || text == "Nicht erreichbar" || next == "" {
			t.Errorf("%s ohne eigenen Satz", s)
		}
	}
}

// Fragt der Proxy nur einen der beiden Server nicht nach dem Zertifikat, sagt die Seite, welchen.
func TestInetUnaskedNamesServer(t *testing.T) {
	free, asks := []inet.Result{{Key: "github", State: inet.StateOK, Unasked: true}}, []inet.Result{{Key: "github", State: inet.StateOK}}
	const only, other = "Betroffen ist nur dieser Server", "Betroffen ist nur der andere Server"
	for name, c := range map[string]struct {
		self       []inet.Result
		peer       *inet.PeerProbe
		want, text string
	}{
		"Einzelserver":   {free, nil, "all", ""},
		"gefragt":        {asks, nil, "", ""},
		"beide nicht":    {free, &inet.PeerProbe{Results: free}, "all", ""},
		"nur dieser":     {free, &inet.PeerProbe{Results: asks}, "self", only},
		"nur der andere": {asks, &inet.PeerProbe{Results: free}, "peer", other},
		"beide gefragt":  {asks, &inet.PeerProbe{Results: asks}, "", ""},
		"nicht geprüft":  {asks, &inet.PeerProbe{Err: "weg"}, "", ""},
	} {
		if got := inetUnasked(c.self, c.peer); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
		f := inetWebEnv(t)
		w := httptest.NewRecorder()
		p := &inetPanel{Lang: "de", Proxy: inetProxyCard{Draft: &inetProxyDraft{ID: "x"}, Unasked: c.want}}
		f.h.inetRender(w, p, nil)
		b := w.Body.String()
		if strings.Contains(b, "nicht nach dem eigenen Zertifikat gefragt") != (c.want != "") || strings.Contains(b, only) != (c.text == only) || strings.Contains(b, other) != (c.text == other) {
			t.Errorf("%s: Hinweis passt nicht", name)
		}
	}
}

// Zertifikat und Schlüssel nimmt das PDH nur über https:// an; die Kopfzeile dazu zählt nur vom Proxy auf demselben Rechner.
func TestInternetIdentOnlyHTTPS(t *testing.T) {
	const hint = "nimmt das PDH nur über https:// an"
	p12, _, key := inetTestP12(t)
	for name, c := range map[string]struct {
		from, proto string
		ok          bool
	}{
		"Proxy am Server, https":  {"127.0.0.1:5000", "https", true},
		"Proxy am Server, http":   {"127.0.0.1:5000", "http", false},
		"http":                    {"10.1.2.3:5000", "", false},
		"behauptet https":         {"10.1.2.3:5000", "https", false},
		"von außen, behauptet es": {"203.0.113.9:5000", "https", false},
	} {
		f := inetWebEnv(t)
		r := httptest.NewRequest(http.MethodGet, inetURL, nil)
		if r.RemoteAddr = c.from; c.proto != "" {
			r.Header.Set("X-Forwarded-Proto", c.proto)
		}
		r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: "u", FirstName: "A", LastName: "B", Role: users.RoleAdmin}))
		w := httptest.NewRecorder()
		f.h.inetRender(w, f.h.inetPanelFor(r.Context(), r), nil)
		b := w.Body.String()
		for _, field := range []string{`name="proxy_cert"`, `name="proxy_key"`, `name="proxy_cert_pass"`} {
			if strings.Contains(b, field) != c.ok {
				t.Errorf("%s: Feld %s", name, field)
			}
		}
		if strings.Contains(b, hint) == c.ok || !strings.Contains(b, `name="proxy_url"`) {
			t.Errorf("%s: Hinweis oder übrige Felder", name)
		}
		// trotzdem gesendet
		plain := url.Values{"proxy_url": {"https://proxy.example:3129"}}
		pasted := url.Values{"proxy_url": {"https://proxy.example:3129"}, "proxy_key": {string(key)}}
		for what, send := range map[string]func() *httptest.ResponseRecorder{
			"Datei": func() *httptest.ResponseRecorder {
				return f.uploadVia(c.from, c.proto, identForm(), map[string][]byte{"proxy_cert": p12})
			},
			"nur Schlüssel": func() *httptest.ResponseRecorder {
				return f.uploadVia(c.from, c.proto, plain, map[string][]byte{"proxy_key": key})
			},
			"nur Kennwort": func() *httptest.ResponseRecorder { return f.uploadVia(c.from, c.proto, identForm(), nil) },
			"zu groß": func() *httptest.ResponseRecorder {
				return f.uploadVia(c.from, c.proto, plain, map[string][]byte{"proxy_cert": make([]byte, 5*inet.MaxIdentFile)})
			},
			"als Text": func() *httptest.ResponseRecorder { return f.uploadVia(c.from, c.proto, pasted, nil) },
		} {
			if c.ok {
				continue // TestInternetIdentCheckAndApply
			}
			b := send().Body.String()
			if f.called("POST /v1/internet/proxy/check") || strings.Count(b, hint) < 2 || strings.Contains(b, "PRIVATE KEY") || strings.Contains(b, identFilePass) {
				t.Errorf("%s, %s: nicht abgelehnt", name, what)
			}
		}
		// Proxy ohne Zertifikat und das Entfernen gehen weiter über http://
		for _, v := range []url.Values{plain, {"proxy_url": {"https://proxy.example:3129"}, "proxy_cert_off": {"1"}}} {
			if f.uploadVia(c.from, c.proto, v, nil); !f.called("POST /v1/internet/proxy/check") {
				t.Errorf("%s: übrige Angaben abgelehnt: %v", name, v)
			}
		}
	}
}
