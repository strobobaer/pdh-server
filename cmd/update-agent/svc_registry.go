package main

// Updates der Zusatzdienste: Registries (Docker Hub und jede OCI-Registry v2 mit anonymem Token) und GitHub-Releases
// von Ollama. Nur lesend und ohne Anmeldung. Die Basisadressen lassen sich für Tests überschreiben.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/http/httpproxy"
)

const (
	svcHubAPI    = "https://hub.docker.com"
	svcGitHubAPI = "https://api.github.com/repos/ollama/ollama"
	svcHubPages  = 10

	errInternalRegistry = "Die Registry liegt in einem privaten oder internen Netz – nicht prüfbar (interne Registry)"
	svcManifestAc       = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"
)

type svcHTTPSource struct {
	client  *http.Client
	hubBase string
	ghBase  string
	regBase func(registry string) string
	test    bool // nur Tests: Adressprüfung aus (lokale Testserver)
}

// svcBlockedNets: Bereiche, die keine öffentlichen Ziele sind, aber nicht von net.IP als „privat“ gemeldet werden:
// gemeinsamer Adressraum von Betreibern/Tailscale (100.64.0.0/10), NAT64 (64:ff9b::/96 und 64:ff9b:1::/48),
// Netz-Prüfungen (198.18.0.0/15), IETF-Protokollzuweisungen (192.0.0.0/24) und reservierte Adressen (240.0.0.0/4).
var svcBlockedNets = func() []*net.IPNet {
	var out []*net.IPNet
	for _, c := range []string{"100.64.0.0/10", "64:ff9b::/96", "64:ff9b:1::/48", "198.18.0.0/15", "192.0.0.0/24", "240.0.0.0/4"} {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			panic(err)
		}
		out = append(out, n)
	}
	return out
}()

// svcPublicIP: nur öffentliche Adressen – keine privaten, Loopback-, Link-Local-, unspezifizierten, Multicast- und die
// Adressen aus svcBlockedNets (auch dann nicht, wenn sie als IPv4-in-IPv6 verpackt sind).
func svcPublicIP(ip net.IP) bool {
	if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	for _, n := range svcBlockedNets {
		if n.Contains(ip) {
			return false
		}
	}
	return true
}

// svcRealmHostOK: darf ein Bearer-Token bei diesem Host geholt werden? Derselbe Host wie die Registry, ein Unterhost
// davon oder ein fest bekannter Anmeldedienst der großen Registries.
func svcRealmHostOK(regHost, realmHost string) bool {
	regHost, realmHost = strings.ToLower(regHost), strings.ToLower(realmHost)
	switch {
	case realmHost == regHost, strings.HasSuffix(realmHost, "."+regHost):
		return true
	}
	if regHost == "registry-1.docker.io" || regHost == "docker.io" {
		return realmHost == "auth.docker.io"
	}
	return false
}

// svcGuardDial löst den Namen auf und verbindet nur zu öffentlichen Adressen. Interne oder private Registries gibt es
// nicht als Ausnahme: sie gelten als „nicht prüfbar (interne Registry)“.
func svcGuardDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, svcFixed("Adresse nicht erlaubt")
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, svcFixed("Adresse nicht auffindbar")
	}
	for _, ip := range ips {
		if !svcPublicIP(ip.IP) {
			return nil, svcFixed(errInternalRegistry)
		}
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	return d.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
}

// svcRedirectOK: jede Weiterleitung nur nach https (der Zielhost wird beim Verbinden geprüft).
func svcRedirectOK(req *http.Request, via []*http.Request) error {
	req.Header.Del("Authorization")
	if len(via) > 5 || req.URL.Scheme != "https" {
		return svcFixed("Weiterleitung nicht erlaubt")
	}
	return nil
}

// clientFor: eine Kopie des Clients, deren Weiterleitungen nur nach https und nur zu Hosts gehen, die allow nennt.
func (s *svcHTTPSource) clientFor(allow func(host string) bool) *http.Client {
	cl := *s.client
	cl.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		req.Header.Del("Authorization") // bei jeder Weiterleitung fällt der Bearer weg
		if len(via) > 5 || (req.URL.Scheme != "https" && !s.test) || !allow(strings.ToLower(req.URL.Hostname())) {
			return svcFixed("Weiterleitung nicht erlaubt")
		}
		return nil
	}
	return &cl
}

// sameHost: Weiterleitungen nur innerhalb desselben Hosts (Registry-Abfragen: ein anderer Host wäre eine neue,
// ungeprüfte Quelle).
func (s *svcHTTPSource) sameHost(authority string) *http.Client {
	authority = strings.ToLower(authority)
	cl := *s.client
	cl.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		req.Header.Del("Authorization") // bei jeder Weiterleitung fällt der Bearer weg
		if len(via) > 5 || (req.URL.Scheme != "https" && !s.test) || strings.ToLower(req.URL.Host) != authority {
			return svcFixed("Weiterleitung nicht erlaubt")
		}
		return nil
	}
	return &cl
}

// svcSameOrigin: u hat dasselbe Schema (https; http nur im Testmodus) und genau dieselbe Authority (Host und Port) wie
// first – sonst darf keine Anfrage (und kein Bearer-Header) dorthin gehen.
func (s *svcHTTPSource) svcSameOrigin(first, u string) bool {
	a, err1 := url.Parse(first)
	b, err2 := url.Parse(u)
	if err1 != nil || err2 != nil || a.Scheme != b.Scheme || !strings.EqualFold(a.Host, b.Host) {
		return false
	}
	return a.Scheme == "https" || s.test
}

// svcProxyEnv liest die Proxy-Angaben der Umgebung bei jedem Aufruf neu.
func svcProxyEnv(u *url.URL) (*url.URL, error) {
	return httpproxy.FromEnvironment().ProxyFunc()(u)
}

// svcProxy: Weg über den Proxy des Servers. Verboten bleiben Ziele, die erkennbar im Haus stehen. Löst der Server den Namen
// nicht auf, entscheidet der Proxy: Hinter ihm kennt der DNS im Haus oft keine Internetnamen.
func svcProxy(req *http.Request) (*url.URL, error) {
	if port := firstOf(req.URL.Port(), "443"); net.JoinHostPort(req.URL.Hostname(), port) == svcProxyAddr() {
		return nil, svcFixed("Adresse nicht erlaubt") // eine Weiterleitung auf den Proxy selbst
	}
	p, err := svcProxyEnv(req.URL)
	if err != nil || p == nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(req.Context(), 5*time.Second)
	defer cancel()
	ips, _ := net.DefaultResolver.LookupIPAddr(ctx, req.URL.Hostname())
	for _, ip := range ips {
		if !svcPublicIP(ip.IP) {
			return nil, svcFixed(errInternalRegistry)
		}
	}
	return p, nil
}

// svcProxyAddr: Rechner und Port des Proxys, leer = keiner.
func svcProxyAddr() string {
	p, err := svcProxyEnv(&url.URL{Scheme: "https", Host: "registry-1.docker.io"})
	if err != nil || p == nil {
		return ""
	}
	return net.JoinHostPort(p.Hostname(), firstOf(p.Port(), map[string]string{"https": "443"}[p.Scheme], "80"))
}

// svcProxyDial: zum Proxy selbst ohne die Prüfung auf öffentliche Adressen, er steht meist im Haus.
func svcProxyDial(ctx context.Context, network, addr string) (net.Conn, error) {
	if addr == svcProxyAddr() {
		return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, addr)
	}
	return svcGuardDial(ctx, network, addr)
}

func svcGuardedClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: svcRedirectOK,
		Transport: &http.Transport{Proxy: svcProxy, DialContext: svcProxyDial, TLSHandshakeTimeout: 10 * time.Second, DisableKeepAlives: true}}
}

func svcNewHTTPSource() *svcHTTPSource {
	return &svcHTTPSource{client: svcGuardedClient(20 * time.Second),
		hubBase: svcHubAPI, ghBase: svcGitHubAPI}
}

// svcRegistryOK: Registry-Host aus dem Image-Namen – nur ein Hostname ohne Zugangsdaten und Pfad.
func svcRegistryOK(host string) bool {
	return host != "" && !strings.ContainsAny(host, "/@\\? #") && !strings.HasPrefix(host, ".")
}

func (s *svcHTTPSource) regURL(registry string) string {
	if s.regBase != nil {
		return s.regBase(registry)
	}
	if !svcRegistryOK(registry) {
		return "https://invalid.invalid"
	}
	if registry == "docker.io" {
		return "https://registry-1.docker.io"
	}
	return "https://" + registry
}

func svcGetJSON(ctx context.Context, cl *http.Client, u string, hdr map[string]string, v any) (http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "pdh-update-agent")
	for k, x := range hdr {
		req.Header.Set(k, x)
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, svcNetErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return resp.Header, &svcHTTPErr{Code: resp.StatusCode, Header: resp.Header}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(v); err != nil {
		return resp.Header, svcFixed("Antwort der Registry nicht lesbar")
	}
	return resp.Header, nil
}

type svcHTTPErr struct {
	Code   int
	Header http.Header
}

func (e *svcHTTPErr) Error() string { return fmt.Sprintf("HTTP %d", e.Code) }

// svcNetErr: kein Wortlaut des Netzes (kann Adressen enthalten) – ein kurzer Satz.
func svcNetErr(err error) error {
	var me *svcMsgErr
	if errors.As(err, &me) { // fester Satz aus der Adressprüfung (z. B. interne Registry)
		return me
	}
	if errors.Is(err, context.Canceled) {
		return svcFixed("Die Abfrage wurde abgebrochen")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return svcFixed("Zeitüberschreitung bei der Abfrage")
	}
	return svcFixed("Kein Zugriff auf die Registry (Internet?)")
}

type svcHubTags struct {
	Next    string `json:"next"`
	Results []struct {
		Name        string `json:"name"`
		LastUpdated string `json:"last_updated"`
		Digest      string `json:"digest"`
	} `json:"results"`
}

func (s *svcHTTPSource) Tags(ctx context.Context, ref svcImageRef) ([]svcTag, bool, error) {
	if ref.Registry != "docker.io" {
		return s.ociTags(ctx, ref)
	}
	tags, complete, err := s.hubTags(ctx, ref)
	if err != nil || complete {
		return tags, complete, err
	}
	// Docker Hub gibt ohne Anmeldung nur die ersten 1000 Tags heraus (code-server hat mehr). Alle Namen nennt dann die
	// Registry selbst; sie gilt nur als vollständig, wenn auch der laufende Tag darin steht. Scheitert sie, bleibt es
	// bei der gekürzten Liste.
	all, full, err := s.ociTags(ctx, ref)
	if err != nil || !full || !slices.ContainsFunc(all, func(t svcTag) bool { return t.Name == ref.Tag }) {
		return tags, false, nil
	}
	known := map[string]bool{}
	for _, t := range tags {
		known[t.Name] = true
	}
	for _, t := range all {
		if !known[t.Name] {
			tags = append(tags, t)
		}
	}
	return tags, true, nil
}

// hubTags liest die Tags von Docker Hub, die zuletzt geänderten zuerst – die ganze Liste bis zur Seitengrenze. Sie gilt
// nur als vollständig, wenn es keine weitere Seite gibt; ist die Grenze erreicht oder wurde ein Folgelink verworfen,
// ist sie unvollständig („nicht sicher prüfbar“).
func (s *svcHTTPSource) hubTags(ctx context.Context, ref svcImageRef) ([]svcTag, bool, error) {
	u := s.hubBase + "/v2/repositories/" + ref.Repo + "/tags?page_size=100&ordering=last_updated"
	base, _ := url.Parse(s.hubBase)
	cl := s.sameHost(base.Host)
	var out []svcTag
	complete := false
	for page := 0; u != "" && page < svcHubPages; page++ {
		var r svcHubTags
		if _, err := svcGetJSON(ctx, cl, u, nil, &r); err != nil {
			var he *svcHTTPErr
			if errors.As(err, &he) && he.Code == 404 {
				return nil, false, svcFixed("Image bei Docker Hub nicht gefunden")
			}
			return nil, false, err
		}
		for _, t := range r.Results {
			tg := svcTag{Name: t.Name, Digest: t.Digest}
			if ts, err := time.Parse(time.RFC3339Nano, t.LastUpdated); err == nil {
				tg.Updated = ts
			}
			out = append(out, tg)
		}
		u = ""
		switch {
		case r.Next == "":
			complete = true // keine weitere Seite
		case s.svcSameOrigin(s.hubBase, r.Next):
			u = r.Next
		default:
			// Folgelink nicht erlaubt (anderer Host/Schema): die Liste bleibt unvollständig
		}
	}
	return out, complete, nil
}

var svcAuthParamRe = regexp.MustCompile(`(\w+)="([^"]*)"`)

// svcToken holt ein anonymes Token nach der Kopfzeile WWW-Authenticate (Bearer realm, service, scope).
func (s *svcHTTPSource) svcToken(ctx context.Context, regHost, www, repo string) (string, error) {
	rest, ok := strings.CutPrefix(www, "Bearer ")
	if !ok {
		return "", svcFixed("Registry verlangt eine Anmeldung")
	}
	p := map[string]string{}
	for _, m := range svcAuthParamRe.FindAllStringSubmatch(rest, -1) {
		p[m[1]] = m[2]
	}
	realm, err := url.Parse(p["realm"])
	if err != nil || p["realm"] == "" || (realm.Scheme != "https" && !s.test) || realm.User != nil {
		return "", svcFixed("Registry verlangt eine Anmeldung")
	}
	// Das Token holt der Agent nur bei der Registry selbst bzw. ihrem bekannten Anmeldedienst – nie bei einem Host, den
	// die Antwort der Registry nennt (SSRF).
	if !s.test && !svcRealmHostOK(regHost, realm.Hostname()) {
		return "", svcFixed("Registry verlangt eine Anmeldung bei einem unbekannten Dienst")
	}
	q := realm.Query()
	if p["service"] != "" {
		q.Set("service", p["service"])
	}
	q.Set("scope", "repository:"+repo+":pull")
	realm.RawQuery = q.Encode()
	var tok struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if _, err := svcGetJSON(ctx, s.sameHost(realm.Host), realm.String(), nil, &tok); err != nil {
		return "", svcFixed("Registry verlangt eine Anmeldung")
	}
	return firstNonEmptyStr(tok.Token, tok.AccessToken), nil
}

func firstNonEmptyStr(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

// svcLinkNext: die Adresse der nächsten Seite aus dem Link-Header (rel="next"), aufgelöst gegen die letzte Adresse;
// nur auf demselben Host.
// Zweiter Wert: der Header nennt eine nächste Seite (auch wenn sie nicht erlaubt ist – dann ist die erste Angabe "").
func svcLinkNext(h http.Header, last string) (string, bool) {
	for _, l := range h.Values("Link") {
		for _, part := range strings.Split(l, ",") {
			if !strings.Contains(part, `rel="next"`) && !strings.Contains(part, "rel=next") {
				continue
			}
			i, j := strings.Index(part, "<"), strings.Index(part, ">")
			if i < 0 || j <= i {
				return "", true
			}
			lu, err1 := url.Parse(last)
			nu, err2 := url.Parse(strings.TrimSpace(part[i+1 : j]))
			if err1 != nil || err2 != nil {
				return "", true
			}
			nx := lu.ResolveReference(nu)
			if !strings.EqualFold(nx.Host, lu.Host) || nx.Scheme != lu.Scheme {
				return "", true
			}
			return nx.String(), true
		}
	}
	return "", false
}

const svcOCIPages = 10

func (s *svcHTTPSource) ociTags(ctx context.Context, ref svcImageRef) ([]svcTag, bool, error) {
	base := s.regURL(ref.Registry)
	bu, _ := url.Parse(base)
	cl := s.sameHost(bu.Host)
	first := base + "/v2/" + ref.Repo + "/tags/list?n=1000"
	u := first
	hdr := map[string]string{}
	out := []svcTag{}
	for page := 0; page < svcOCIPages; page++ {
		// Jede Seite nur mit Schema https und genau derselben Authority wie die erste – sonst ginge der Bearer-Header an
		// einen anderen Ort.
		if pu, perr := url.Parse(u); !s.svcSameOrigin(first, u) || perr != nil || pu.Path != "/v2/"+ref.Repo+"/tags/list" {
			return nil, false, svcFixed("Die Registry verweist auf eine andere Adresse – nicht sicher prüfbar")
		}
		var r struct {
			Tags []string `json:"tags"`
		}
		var h http.Header
		for try := 0; try < 2; try++ {
			var err error
			h, err = svcGetJSON(ctx, cl, u, hdr, &r)
			var he *svcHTTPErr
			if errors.As(err, &he) && he.Code == 401 && try == 0 {
				tok, terr := s.svcToken(ctx, bu.Hostname(), he.Header.Get("Www-Authenticate"), ref.Repo)
				if terr != nil {
					return nil, false, terr
				}
				hdr["Authorization"] = "Bearer " + tok
				continue
			}
			if err != nil {
				if errors.As(err, &he) && he.Code == 404 {
					return nil, false, svcFixed("Image bei der Registry nicht gefunden")
				}
				return nil, false, err
			}
			break
		}
		for _, t := range r.Tags {
			out = append(out, svcTag{Name: t})
		}
		nx, has := svcLinkNext(h, u)
		if !has {
			return out, true, nil
		}
		if nx == "" {
			return out, false, nil // nächste Seite nicht erlaubt (anderes Schema/anderer Host): unvollständig
		}
		u = nx
	}
	return out, false, nil // Seitengrenze erreicht, es gäbe noch eine weitere Seite
}

func (s *svcHTTPSource) ManifestDigest(ctx context.Context, ref svcImageRef) (string, error) {
	base := s.regURL(ref.Registry)
	bu, _ := url.Parse(base)
	cl := s.sameHost(bu.Host)
	u := base + "/v2/" + ref.Repo + "/manifests/" + ref.Tag
	hdr := map[string]string{"Accept": svcManifestAc}
	for try := 0; try < 2; try++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("User-Agent", "pdh-update-agent")
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := cl.Do(req)
		if err != nil {
			return "", svcNetErr(err)
		}
		_ = resp.Body.Close()
		switch {
		case resp.StatusCode == 401 && try == 0:
			tok, terr := s.svcToken(ctx, bu.Hostname(), resp.Header.Get("Www-Authenticate"), ref.Repo)
			if terr != nil {
				return "", terr
			}
			hdr["Authorization"] = "Bearer " + tok
			continue
		case resp.StatusCode == 404:
			return "", svcFixed("Image bei der Registry nicht gefunden")
		case resp.StatusCode != 200:
			return "", svcFixedf("HTTP %d", resp.StatusCode)
		}
		d := resp.Header.Get("Docker-Content-Digest")
		if !strings.HasPrefix(d, "sha256:") {
			return "", svcFixed("Registry nennt keinen Digest")
		}
		return d, nil
	}
	return "", svcFixed("Registry verlangt eine Anmeldung")
}

// ── GitHub (Ollama) ───────────────────────────────────────────────────────

type svcGHRelease struct {
	Tag         string `json:"tag_name"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
	PublishedAt string `json:"published_at"`
	Assets      []struct {
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

var svcOllamaTagRe = regexp.MustCompile(`^v(\d+\.\d+\.\d+)$`)

// svcOllamaAsset: Datei für die Architektur; .tgz vor .tar.zst (braucht kein zstd).
func svcOllamaAsset(arch string, names []string) string {
	for _, ext := range []string{".tgz", ".tar.zst"} {
		for _, n := range names {
			if n == "ollama-linux-"+arch+ext {
				return n
			}
		}
	}
	return ""
}

// OllamaReleases fragt nur die neueste veröffentlichte Version (/releases/latest) – eine Abfrage, keine Liste. Ist sie ein
// Entwurf oder Vorabstand, hat sie kein lesbares Versionsschild oder fehlt der Anhang für diese Architektur, ist der
// Stand „nicht sicher prüfbar“ (nie „aktuell“).
func (s *svcHTTPSource) OllamaReleases(ctx context.Context, arch string) ([]svcRelease, error) {
	var r svcGHRelease
	// Weiterleitungen der GitHub-Schnittstelle nur auf deren eigene Hosts.
	gh := s.clientFor(func(h string) bool { return h == "api.github.com" || githubAssetHostOK(h) })
	if _, err := svcGetJSON(ctx, gh, s.ghBase+"/releases/latest", map[string]string{"Accept": "application/vnd.github+json"}, &r); err != nil {
		var he *svcHTTPErr
		if errors.As(err, &he) && (he.Code == 403 || he.Code == 429) {
			return nil, svcFixed("GitHub: Abfragegrenze erreicht – später erneut")
		}
		return nil, err
	}
	m := svcOllamaTagRe.FindStringSubmatch(r.Tag)
	if m == nil || r.Draft || r.Prerelease {
		return nil, svcFixed("Die neueste Veröffentlichung von Ollama ist kein fester Stand – nicht sicher prüfbar")
	}
	var names []string
	for _, a := range r.Assets {
		names = append(names, a.Name)
	}
	if svcOllamaAsset(arch, names) == "" {
		return nil, svcFixed("Die neueste Veröffentlichung von Ollama hat keinen Anhang für diese Architektur – nicht sicher prüfbar")
	}
	rel := svcRelease{Version: m[1]}
	if ts, err := time.Parse(time.RFC3339, r.PublishedAt); err == nil {
		rel.Published = ts
	}
	return []svcRelease{rel}, nil
}
