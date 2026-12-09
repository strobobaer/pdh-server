package main

// Updates der Zusatzdienste: Registries (Docker Hub und jede OCI-Registry v2 mit anonymem Token) und GitHub-Releases
// von Ollama. Nur lesend und ohne Anmeldung. Die Basisadressen lassen sich für Tests überschreiben.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	svcHubAPI     = "https://hub.docker.com"
	svcGitHubAPI  = "https://api.github.com/repos/ollama/ollama"
	svcDLMax      = 2 << 30 // Archiv von Ollama: höchstens 2 GB
	svcHubPages   = 3
	svcManifestAc = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"
)

type svcHTTPSource struct {
	client  *http.Client
	dl      *http.Client
	hubBase string
	ghBase  string
	regBase func(registry string) string
	allowDL func(host string) bool
	test    bool // nur Tests: Adressprüfung aus (lokale Testserver)
}

// svcPublicIP: nur öffentliche Adressen – keine privaten, Loopback-, Link-Local-, unspezifizierten und Multicast-Adressen.
func svcPublicIP(ip net.IP) bool {
	return !(ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast())
}

// svcRegistryAllowed: interne Registries nur, wenn ihr Name in PDH_SVC_REGISTRY_ALLOW (kommagetrennt) steht.
func svcRegistryAllowed(host string) bool {
	host = strings.ToLower(host)
	for _, h := range strings.Split(os.Getenv("PDH_SVC_REGISTRY_ALLOW"), ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" && h == host {
			return true
		}
	}
	return false
}

// svcGuardDial löst den Namen auf und verbindet nur zu öffentlichen Adressen (außer der Name ist freigegeben).
func svcGuardDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, svcFixed("Adresse nicht erlaubt")
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, svcFixed("Adresse nicht auffindbar")
	}
	if !svcRegistryAllowed(host) {
		for _, ip := range ips {
			if !svcPublicIP(ip.IP) {
				return nil, svcFixed("Adresse nicht erlaubt")
			}
		}
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	return d.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
}

// svcRedirectOK: jede Weiterleitung nur nach https (der Zielhost wird beim Verbinden geprüft).
func svcRedirectOK(req *http.Request, via []*http.Request) error {
	if len(via) > 5 || req.URL.Scheme != "https" {
		return svcFixed("Weiterleitung nicht erlaubt")
	}
	return nil
}

func svcGuardedClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: svcRedirectOK,
		Transport: &http.Transport{DialContext: svcGuardDial, TLSHandshakeTimeout: 10 * time.Second, DisableKeepAlives: true}}
}

func svcNewHTTPSource() *svcHTTPSource {
	return &svcHTTPSource{client: svcGuardedClient(20 * time.Second), dl: svcGuardedClient(15 * time.Minute),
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

func (s *svcHTTPSource) Tags(ctx context.Context, ref svcImageRef) ([]svcTag, error) {
	if ref.Registry == "docker.io" {
		return s.hubTags(ctx, ref)
	}
	return s.ociTags(ctx, ref)
}

func (s *svcHTTPSource) hubTags(ctx context.Context, ref svcImageRef) ([]svcTag, error) {
	u := s.hubBase + "/v2/repositories/" + ref.Repo + "/tags?page_size=100&ordering=last_updated"
	base, _ := url.Parse(s.hubBase)
	var out []svcTag
	for page := 0; page < svcHubPages && u != ""; page++ {
		var r svcHubTags
		if _, err := svcGetJSON(ctx, s.client, u, nil, &r); err != nil {
			var he *svcHTTPErr
			if errors.As(err, &he) && he.Code == 404 {
				return nil, svcFixed("Image bei Docker Hub nicht gefunden")
			}
			return nil, err
		}
		for _, t := range r.Results {
			tg := svcTag{Name: t.Name, Digest: t.Digest}
			if ts, err := time.Parse(time.RFC3339Nano, t.LastUpdated); err == nil {
				tg.Updated = ts
			}
			out = append(out, tg)
		}
		u = ""
		if nx, err := url.Parse(r.Next); err == nil && r.Next != "" && nx.Host == base.Host && nx.Scheme == "https" {
			u = r.Next
		}
	}
	return out, nil
}

var svcAuthParamRe = regexp.MustCompile(`(\w+)="([^"]*)"`)

// svcToken holt ein anonymes Token nach der Kopfzeile WWW-Authenticate (Bearer realm, service, scope).
func (s *svcHTTPSource) svcToken(ctx context.Context, www, repo string) (string, error) {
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
	if _, err := svcGetJSON(ctx, s.client, realm.String(), nil, &tok); err != nil {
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

func (s *svcHTTPSource) ociTags(ctx context.Context, ref svcImageRef) ([]svcTag, error) {
	u := s.regURL(ref.Registry) + "/v2/" + ref.Repo + "/tags/list?n=1000"
	var r struct {
		Tags []string `json:"tags"`
	}
	hdr := map[string]string{}
	for try := 0; try < 2; try++ {
		_, err := svcGetJSON(ctx, s.client, u, hdr, &r)
		var he *svcHTTPErr
		if errors.As(err, &he) && he.Code == 401 && try == 0 {
			tok, terr := s.svcToken(ctx, he.Header.Get("Www-Authenticate"), ref.Repo)
			if terr != nil {
				return nil, terr
			}
			hdr["Authorization"] = "Bearer " + tok
			continue
		}
		if err != nil {
			if errors.As(err, &he) && he.Code == 404 {
				return nil, svcFixed("Image bei der Registry nicht gefunden")
			}
			return nil, err
		}
		break
	}
	out := make([]svcTag, 0, len(r.Tags))
	for _, t := range r.Tags {
		out = append(out, svcTag{Name: t})
	}
	return out, nil
}

func (s *svcHTTPSource) ManifestDigest(ctx context.Context, ref svcImageRef) (string, error) {
	u := s.regURL(ref.Registry) + "/v2/" + ref.Repo + "/manifests/" + ref.Tag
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
		resp, err := s.client.Do(req)
		if err != nil {
			return "", svcNetErr(err)
		}
		_ = resp.Body.Close()
		switch {
		case resp.StatusCode == 401 && try == 0:
			tok, terr := s.svcToken(ctx, resp.Header.Get("Www-Authenticate"), ref.Repo)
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

func (s *svcHTTPSource) OllamaReleases(ctx context.Context, arch string) ([]svcRelease, error) {
	var rels []svcGHRelease
	if _, err := svcGetJSON(ctx, s.client, s.ghBase+"/releases?per_page=15", map[string]string{"Accept": "application/vnd.github+json"}, &rels); err != nil {
		var he *svcHTTPErr
		if errors.As(err, &he) && (he.Code == 403 || he.Code == 429) {
			return nil, svcFixed("GitHub: Abfragegrenze erreicht – später erneut")
		}
		return nil, err
	}
	var out []svcRelease
	for _, r := range rels {
		m := svcOllamaTagRe.FindStringSubmatch(r.Tag)
		if m == nil || r.Draft || r.Prerelease {
			continue
		}
		var names []string
		for _, a := range r.Assets {
			names = append(names, a.Name)
		}
		want := svcOllamaAsset(arch, names)
		if want == "" {
			continue
		}
		rel := svcRelease{Version: m[1], Name: want}
		if ts, err := time.Parse(time.RFC3339, r.PublishedAt); err == nil {
			rel.Published = ts
		}
		sumURL, apiSum := "", ""
		for _, a := range r.Assets {
			if a.Name == want {
				rel.URL = a.URL
				if h, ok := strings.CutPrefix(a.Digest, "sha256:"); ok && len(h) == 64 {
					apiSum = strings.ToLower(h)
				}
			}
			if a.Name == "sha256sum.txt" {
				sumURL = a.URL
			}
		}
		// Pflicht ist die Prüfsummendatei der Veröffentlichung (sha256sum.txt) mit einem Eintrag für genau dieses Archiv.
		// Fehlt sie oder der Eintrag, wird die Version nicht angeboten. Nennt auch die GitHub-Schnittstelle eine
		// Prüfsumme und weicht sie ab, ebenfalls nicht.
		fileSum := ""
		if sumURL != "" {
			fileSum = s.releaseSum(ctx, sumURL, want)
		}
		if fileSum == "" || (apiSum != "" && fileSum != apiSum) {
			continue
		}
		rel.SHA256 = fileSum
		out = append(out, rel)
	}
	return out, nil
}

// releaseSum liest sha256sum.txt (Zeilen „<hash>  <name>“) und liefert die Prüfsumme der Datei name; "" = nicht lesbar.
func (s *svcHTTPSource) releaseSum(ctx context.Context, u, name string) string {
	pu, err := url.Parse(u)
	if err != nil || (pu.Scheme != "https" && !s.test) || !(svcDLHostOK(pu.Hostname()) || (s.allowDL != nil && s.allowDL(pu.Hostname()))) {
		return ""
	}
	cl := *s.client
	cl.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 || (req.URL.Scheme != "https" && !s.test) || !(svcDLHostOK(req.URL.Hostname()) || (s.allowDL != nil && s.allowDL(req.URL.Hostname()))) {
			return svcFixed("Weiterleitung nicht erlaubt")
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "pdh-update-agent")
	resp, err := cl.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return ""
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	for _, ln := range strings.Split(string(b), "\n") {
		f := strings.Fields(ln)
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			return strings.ToLower(f[0])
		}
	}
	return ""
}

// svcDLHostOK: nur die zwei Hosts, über die GitHub die Dateien einer Veröffentlichung ausliefert.
func svcDLHostOK(h string) bool {
	h = strings.ToLower(h)
	return h == "github.com" || h == "objects.githubusercontent.com"
}

func (s *svcHTTPSource) Download(ctx context.Context, u, dest, want string) error {
	pu, err := url.Parse(u)
	if err != nil || pu.Scheme != "https" || !svcDLHostOK(pu.Hostname()) {
		if s.allowDL == nil || err != nil || !s.allowDL(pu.Hostname()) {
			return svcFixed("Die Adresse der Datei ist nicht erlaubt")
		}
	}
	if len(want) != 64 {
		return svcFixed("Keine Prüfsumme – das PDH spielt nichts ohne Prüfsumme ein")
	}
	cl := *s.dl
	cl.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 || (req.URL.Scheme != "https" && !s.test) || !(svcDLHostOK(req.URL.Hostname()) || (s.allowDL != nil && s.allowDL(req.URL.Hostname()))) {
			return svcFixed("Weiterleitung nicht erlaubt")
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "pdh-update-agent")
	resp, err := cl.Do(req)
	if err != nil {
		return svcNetErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return svcFixedf("Download: HTTP %d", resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	tmp := dest + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, svcDLMax+1))
	_ = f.Close()
	switch {
	case err != nil:
		_ = os.Remove(tmp)
		return svcNetErr(err)
	case n > svcDLMax:
		_ = os.Remove(tmp)
		return svcFixed("Die Datei ist größer als erlaubt")
	case hex.EncodeToString(h.Sum(nil)) != strings.ToLower(want):
		_ = os.Remove(tmp)
		return svcFixed("Die Prüfsumme der geladenen Datei stimmt nicht")
	}
	return os.Rename(tmp, dest)
}
