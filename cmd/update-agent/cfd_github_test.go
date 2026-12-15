package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func cfdSHA(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

type cfdJA struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest,omitempty"`
}

func cfdRel(tag string, draft, pre bool, published, body string, assets ...cfdJA) map[string]any {
	return map[string]any{"tag_name": tag, "draft": draft, "prerelease": pre, "published_at": published, "body": body, "assets": assets}
}

func cfdTestAgent(t *testing.T, h http.Handler) (*updateAgent, *httptest.Server) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	a := &updateAgent{cfdAPIBase: srv.URL + "/api", cfdDLBase: srv.URL + "/dl", cfdHTTP: srv.Client(),
		cfdAllowHost: func(h string) bool { return h == "127.0.0.1" }, cfdCacheDir: filepath.Join(t.TempDir(), "cache")}
	a.freeSpace = func(string) (int64, bool) { return 1 << 40, true }
	return a, srv
}

func cfdCacheEmpty(t *testing.T, a *updateAgent) {
	t.Helper()
	es, _ := os.ReadDir(a.cfdCacheDir)
	if len(es) != 0 {
		t.Errorf("Zwischenspeicher nicht leer: %v", es)
	}
}

func TestCfdParseReleasesFilters(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	body := "Notes\n### SHA256 Checksums:\ncloudflared-linux-amd64.deb: " + sum + "\ncloudflared-linux-arm64.deb: " + strings.Repeat("cd", 32) + "\n"
	list := []map[string]any{
		cfdRel("2026.12.0", false, false, "2026-12-03T10:00:00Z", body, cfdJA{"cloudflared-linux-amd64.deb", 100, "sha256:" + sum}),
		cfdRel("2026.12.1", true, false, "2026-12-04T10:00:00Z", "", cfdJA{Name: "cloudflared-linux-amd64.deb"}),
		cfdRel("2026.12.2", false, true, "2026-12-05T10:00:00Z", "", cfdJA{Name: "cloudflared-linux-amd64.deb"}),
		cfdRel("v2026.11.0", false, false, "2026-11-01T10:00:00Z", "", cfdJA{Name: "cloudflared-linux-amd64.deb"}),
		cfdRel("2026.11.2", false, false, "2026-11-02T10:00:00Z", "", cfdJA{Name: "cloudflared-linux-arm64.deb"}),
	}
	b, _ := json.Marshal(list)
	rels := cfdParseReleases(b)
	if len(rels) != 2 || rels[0].Version != "2026.12.0" || rels[1].Version != "2026.11.2" {
		t.Fatalf("gefiltert/sortiert: %+v", rels)
	}
	got := cfdWithAsset(rels, "cloudflared-linux-amd64.deb")
	if len(got) != 1 || got[0].Version != "2026.12.0" {
		t.Fatalf("%+v", got)
	}
	as, _ := got[0].asset("cloudflared-linux-amd64.deb")
	if as.Digest != sum || as.BodySum != sum || as.Size != 100 {
		t.Errorf("%+v", as)
	}
	one, _ := json.Marshal(list[0])
	if r := cfdParseReleases(one); len(r) != 1 || r[0].Version != "2026.12.0" {
		t.Errorf("Einzelobjekt: %+v", r)
	}
	if len(cfdParseReleases([]byte("kein json"))) != 0 {
		t.Error("kaputt")
	}
}

func TestCfdChecksumRules(t *testing.T) {
	data := []byte("paketinhalt")
	good, other := cfdSHA(data), strings.Repeat("0", 64)
	name := "cloudflared-linux-amd64.deb"
	cases := []struct {
		label, digest, bodySum string
		want                   error
	}{
		{"beide gleich", good, good, nil},
		{"nur digest", good, "", nil},
		{"nur Block", "", good, nil},
		{"digest gegen Block", good, other, errCfdChecksum},
		{"beide fehlen", "", "", errCfdNoChecksum},
		{"digest falsch", other, "", errCfdChecksum},
		{"Block falsch", "", other, errCfdChecksum},
	}
	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			a, _ := cfdTestAgent(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(data) }))
			rel := cfdRelease{Version: "2026.12.0", Assets: []cfdAsset{{Name: name, Size: int64(len(data)), Digest: c.digest, BodySum: c.bodySum}}}
			f, err := a.cfdDownload(t.Context(), rel, name, "amd64", "deb")
			if !errors.Is(err, c.want) && !(c.want == nil && err == nil) {
				t.Fatalf("Fehler %v statt %v", err, c.want)
			}
			if c.want != nil {
				cfdCacheEmpty(t, a)
				return
			}
			if !f.ok() || filepath.Base(f.Path) != "cloudflared-2026.12.0-amd64.deb" || f.Emergency {
				t.Errorf("%+v", f)
			}
		})
	}
}

func TestCfdDownloadOnlyFromGitHubPath(t *testing.T) {
	data := []byte("inhalt")
	name := "cloudflared-linux-amd64.deb"
	rel := cfdRelease{Version: "2026.12.0", Assets: []cfdAsset{{Name: name, Size: int64(len(data)), Digest: cfdSHA(data)}}}
	var path atomic.Value
	a, srv := cfdTestAgent(t, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("/dl/", func(w http.ResponseWriter, r *http.Request) { path.Store(r.URL.Path); _, _ = w.Write(data) })
	mux.HandleFunc("/toothers", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://localhost:"+strings.Split(srv.URL, ":")[2]+"/x", http.StatusFound)
	})
	mux.HandleFunc("/tohttp", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/x", http.StatusFound)
	})
	mux.HandleFunc("/chain/", func(w http.ResponseWriter, r *http.Request) {
		var n int
		_, _ = fmt.Sscanf(r.URL.Path, "/chain/%d", &n)
		if n >= 6 {
			_, _ = w.Write(data)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/chain/%d", n+1), http.StatusFound)
	})
	mux.HandleFunc("/big", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(make([]byte, 4096)) })
	mux.HandleFunc("/bigchunk", func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		_, _ = w.Write(make([]byte, 4096))
	})
	srv.Config.Handler = mux

	f, err := a.cfdDownload(t.Context(), rel, name, "amd64", "deb")
	if err != nil || path.Load() != "/dl/2026.12.0/"+name {
		t.Fatalf("%v, Pfad %v", err, path.Load())
	}
	if fi, _ := os.Stat(f.Path); fi == nil || (os.PathSeparator == '/' && fi.Mode().Perm() != 0o600) {
		t.Errorf("deb 0600: %v", fi)
	}
	_, _ = a.cfdCache()
	a.cfdCacheKeep()

	for _, base := range []string{"/toothers", "/tohttp"} {
		a.cfdDLBase = srv.URL + base
		if _, err := a.cfdDownload(t.Context(), rel, name, "amd64", "deb"); !errors.Is(err, errCfdDownload) {
			t.Errorf("%s: %v", base, err)
		}
	}
	// 6 Weiterleitungen: zu viele
	a.cfdDLBase = srv.URL + "/chain"
	rel6 := rel
	rel6.Version = "2026.12.0"
	// Pfad /chain/2026.12.0/<name> hat kein %d – eigene Kette über den Anfang
	mux.HandleFunc("/chain/2026.12.0/", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/chain/1", http.StatusFound) })
	if _, err := a.cfdDownload(t.Context(), rel6, name, "amd64", "deb"); !errors.Is(err, errCfdDownload) {
		t.Errorf("Kette: %v", err)
	}
	cfdCacheEmpty(t, a)

	// Größe: mit und ohne Content-Length
	a.cfdMaxBytes = 1024
	for _, base := range []string{"/big", "/bigchunk"} {
		a.cfdDLBase = srv.URL + base
		mux.HandleFunc(base+"/2026.12.0/"+name, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/bigchunk") {
				w.(http.Flusher).Flush()
			}
			_, _ = w.Write(make([]byte, 4096))
		})
		relSmall := cfdRelease{Version: "2026.12.0", Assets: []cfdAsset{{Name: name, Size: 10, Digest: cfdSHA(make([]byte, 4096))}}}
		if _, err := a.cfdDownload(t.Context(), relSmall, name, "amd64", "deb"); !errors.Is(err, errCfdDownload) {
			t.Errorf("%s: %v", base, err)
		}
	}
	cfdCacheEmpty(t, a)
}

func TestCfdAPINoRedirect(t *testing.T) {
	var hits atomic.Int32
	a, srv := cfdTestAgent(t, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/releases", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/other", http.StatusFound) })
	mux.HandleFunc("/other", func(w http.ResponseWriter, r *http.Request) { hits.Add(1); _, _ = w.Write([]byte("[]")) })
	mux.HandleFunc("/big/releases", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(make([]byte, 5<<20+10)) })
	srv.Config.Handler = mux
	if _, err := a.cfdFetchReleases(t.Context()); !errors.Is(err, errCfdGitHub) || hits.Load() != 0 {
		t.Errorf("Weiterleitung: %v, Treffer %d", err, hits.Load())
	}
	a.cfdAPIBase = srv.URL + "/big"
	if _, err := a.cfdFetchReleases(t.Context()); !errors.Is(err, errCfdGitHub) {
		t.Errorf("zu groß: %v", err)
	}
}

func TestCfdDownloadDiskFull(t *testing.T) {
	var hits atomic.Int32
	a, _ := cfdTestAgent(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	a.freeSpace = func(string) (int64, bool) { return 10 << 20, true }
	name := "cloudflared-linux-amd64.deb"
	rel := cfdRelease{Version: "2026.12.0", Assets: []cfdAsset{{Name: name, Size: 30 << 20, Digest: strings.Repeat("a", 64)}}}
	if _, err := a.cfdDownload(t.Context(), rel, name, "amd64", "deb"); !errors.Is(err, errCfdSpace) || hits.Load() != 0 {
		t.Errorf("%v, Anfragen %d", err, hits.Load())
	}
}

func TestCfdFetchReleasesGitHubDown(t *testing.T) {
	a, srv := cfdTestAgent(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "geheimer Wortlaut von GitHub", http.StatusServiceUnavailable)
	}))
	_, err := a.cfdFetchReleases(t.Context())
	if !errors.Is(err, errCfdGitHub) || strings.Contains(err.Error(), "geheimer") {
		t.Errorf("503: %v", err)
	}
	srv.Close()
	if _, err := a.cfdFetchReleases(t.Context()); !errors.Is(err, errCfdGitHub) {
		t.Errorf("geschlossen: %v", err)
	}
}

func TestCfdFetchReleaseByTag(t *testing.T) {
	var path atomic.Value
	one, _ := json.Marshal(cfdRel("2026.12.0", false, false, "2026-12-03T10:00:00Z", "", cfdJA{Name: "x"}))
	a, _ := cfdTestAgent(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { path.Store(r.URL.Path); _, _ = w.Write(one) }))
	r, err := a.cfdFetchRelease(t.Context(), "2026.12.0")
	if err != nil || r.Version != "2026.12.0" || path.Load() != "/api/releases/tags/2026.12.0" {
		t.Errorf("%v %+v %v", err, r, path.Load())
	}
	if _, err := a.cfdFetchRelease(t.Context(), "../x"); err == nil {
		t.Error("ungültiger Name")
	}
}

func TestCfdVerifyDeb(t *testing.T) {
	f := newCfdFake()
	a := &updateAgent{cfdCmd: f.run, cfdCacheDir: t.TempDir()}
	p, _ := a.cfdCachePath("cloudflared-2026.12.0-amd64.deb")
	file := cfdFile{Version: "2026.12.0", Path: p, Kind: "deb"}
	key := "dpkg-deb -f " + p + " Package Version Architecture"
	f.out[key] = "Package: cloudflared\nVersion: 2026.12.0\nArchitecture: amd64\n"
	if err := a.cfdVerifyDeb(t.Context(), file, "amd64"); err != nil {
		t.Errorf("gültig: %v", err)
	}
	for _, bad := range []string{
		"Package: cloudflared-fips\nVersion: 2026.12.0\nArchitecture: amd64\n",
		"Package: cloudflared\nVersion: 2026.11.2\nArchitecture: amd64\n",
		"Package: cloudflared\nVersion: 2026.12.0\nArchitecture: arm64\n",
	} {
		f.out[key] = bad
		if err := a.cfdVerifyDeb(t.Context(), file, "amd64"); !errors.Is(err, errCfdPackage) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if err := a.cfdVerifyDeb(t.Context(), cfdFile{Version: "2026.12.0", Path: "/tmp/x.deb"}, "amd64"); !errors.Is(err, errCfdPackage) {
		t.Error("Pfad außerhalb des Zwischenspeichers")
	}
}

func TestCfdVerifyBinary(t *testing.T) {
	f := newCfdFake()
	a := &updateAgent{cfdCmd: f.run, cfdCacheDir: t.TempDir()}
	p, _ := a.cfdCachePath("cloudflared-2026.12.0-amd64.notfall")
	file := cfdFile{Version: "2026.12.0", Path: p, Kind: "notfall"}
	f.out[p+" --version"] = cfdVer("2026.12.0")
	if err := a.cfdVerifyBinary(t.Context(), file); err != nil {
		t.Error(err)
	}
	f.out[p+" --version"] = cfdVer("2026.11.2")
	if err := a.cfdVerifyBinary(t.Context(), file); !errors.Is(err, errCfdPackage) {
		t.Error("falsche Version")
	}
}

func TestCfdCachePathRejects(t *testing.T) {
	a := &updateAgent{cfdCacheDir: t.TempDir()}
	if _, ok := a.cfdCachePath("cloudflared-2026.12.0-amd64.deb"); !ok {
		t.Error("gültig")
	}
	for _, n := range []string{"../x.deb", "x.deb", "cloudflared-2026.12.0-amd64.deb; rm -rf /", "/etc/passwd", "a/cloudflared-2026.12.0-amd64.deb", ""} {
		if _, ok := a.cfdCachePath(n); ok {
			t.Errorf("%q angenommen", n)
		}
	}
}

func TestCfdCacheKeep(t *testing.T) {
	a := &updateAgent{cfdCacheDir: t.TempDir()}
	names := []string{"cloudflared-2026.12.0-amd64.deb", "cloudflared-2026.11.2-amd64.deb", "cloudflared-2026.12.0-amd64.bin", "fremd.txt", "x.part"}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(a.cfdCacheDir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ka := cfdFile{Path: filepath.Join(a.cfdCacheDir, names[0])}
	kb := cfdFile{Path: filepath.Join(a.cfdCacheDir, names[2])}
	a.cfdCacheKeep(ka, kb)
	for n, want := range map[string]bool{names[0]: true, names[1]: false, names[2]: true, "fremd.txt": true, "x.part": false} {
		if _, err := os.Stat(filepath.Join(a.cfdCacheDir, n)); (err == nil) != want {
			t.Errorf("%s: da=%v", n, err == nil)
		}
	}
}

func TestCfdCacheDirCreated(t *testing.T) {
	a := &updateAgent{cfdCacheDir: filepath.Join(t.TempDir(), "c", "cloudflared")}
	dir, err := a.cfdCache()
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		t.Error("Ordner fehlt")
	}
}

func TestCfdNoEnvOverride(t *testing.T) {
	for _, k := range []string{"PDH_CFD_API_BASE", "PDH_CFD_DL_BASE", "PDH_CFD_API", "PDH_CFD_DOWNLOAD", "CFD_API_BASE", "CFD_DL_BASE"} {
		t.Setenv(k, "http://evil.example/x")
	}
	a := &updateAgent{}
	if a.cfdAPIBaseURL() != "https://api.github.com/repos/cloudflare/cloudflared" ||
		a.cfdDLBaseURL() != "https://github.com/cloudflare/cloudflared/releases/download" {
		t.Errorf("%s %s", a.cfdAPIBaseURL(), a.cfdDLBaseURL())
	}
	if !a.cfdHostAllowed("github.com") || !a.cfdHostAllowed("objects.githubusercontent.com") || !a.cfdHostAllowed("release-assets.githubusercontent.com") || a.cfdHostAllowed("evil.example") {
		t.Error("Hostliste")
	}
}

func TestCfdPartNamesUnique(t *testing.T) {
	data := []byte("inhalt")
	name := "cloudflared-linux-amd64.deb"
	a, _ := cfdTestAgent(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		_, _ = w.Write(data)
	}))
	rel := cfdRelease{Version: "2026.12.0", Assets: []cfdAsset{{Name: name, Size: int64(len(data)), Digest: cfdSHA(data)}}}
	dir, _ := a.cfdCache()
	stale := filepath.Join(dir, "cloudflared-2026.12.0-amd64.deb.part")
	_ = os.WriteFile(stale, []byte("alt"), 0o600)
	// Zwei Ladevorgänge derselben Version; der zweite läuft, während der erste noch auf die Antwort wartet.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			time.Sleep(time.Duration(i) * 120 * time.Millisecond)
			_, errs[i] = a.cfdDownload(t.Context(), rel, name, "amd64", "deb")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("Ladevorgang %d: %v", i, err)
		}
	}
	if b, _ := os.ReadFile(stale); string(b) != "alt" {
		t.Error("fremde .part-Datei darf nicht angefasst werden")
	}
	a.cfdCacheKeep()
	cfdCacheEmpty(t, a)
}

func TestCfdAPIMessages(t *testing.T) {
	for _, c := range []struct {
		status int
		hdr    map[string]string
		want   error
	}{
		{403, map[string]string{"X-RateLimit-Remaining": "0"}, errCfdRateLimit},
		{429, nil, errCfdRateLimit},
		{429, map[string]string{"Retry-After": "120"}, errCfdRateLimit},
		{403, map[string]string{"Retry-After": "120"}, errCfdRateLimit},
		{403, nil, errCfdGitHub},
		{404, nil, errCfdNotFound},
		{500, nil, errCfdGitHub},
	} {
		a, _ := cfdTestAgent(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for k, v := range c.hdr {
				w.Header().Set(k, v)
			}
			http.Error(w, "Wortlaut", c.status)
		}))
		if _, err := a.cfdFetchRelease(t.Context(), "2026.12.0"); !errors.Is(err, c.want) {
			t.Errorf("%d %v: %v", c.status, c.hdr, err)
		}
	}
}

func TestCfdLimitMessageHasTime(t *testing.T) {
	a, _ := cfdTestAgent(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "1200")
		http.Error(w, "Wortlaut", 429)
	}))
	_, err := a.cfdFetchRelease(t.Context(), "2026.12.0")
	if !errors.Is(err, errCfdRateLimit) || !strings.Contains(err.Error(), "Wieder möglich ab ") || strings.Contains(err.Error(), "Wortlaut") {
		t.Errorf("Text: %v", err)
	}
}

func TestCfdLimitSecondaryAndClamp(t *testing.T) {
	now := time.Now()
	mk := func(status int, h map[string]string) *cfdLimitError {
		r := &http.Response{StatusCode: status, Header: http.Header{}}
		for k, v := range h {
			r.Header.Set(k, v)
		}
		return cfdLimitFrom(r, now).(*cfdLimitError)
	}
	e := mk(429, map[string]string{"X-RateLimit-Remaining": "30", "X-RateLimit-Reset": strconv.FormatInt(now.Add(50*time.Minute).Unix(), 10)})
	if !e.Secondary || e.Reset.Sub(now) != time.Minute || strings.Contains(e.Error(), "60 je Stunde") {
		t.Errorf("sekundär ohne Retry-After: %+v %s", e, e.Error())
	}
	e = mk(403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": strconv.FormatInt(now.Add(10*time.Minute).Unix(), 10), "Retry-After": "1500"})
	if e.Secondary || e.Reset.Sub(now) < 24*time.Minute {
		t.Errorf("primär, späterer Zeitpunkt: %+v", e)
	}
	e = mk(403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": strconv.FormatInt(now.Add(10*time.Hour).Unix(), 10)})
	if e.Reset.Sub(now) > 2*time.Hour+time.Second {
		t.Errorf("Obergrenze 2 h: %v", e.Reset.Sub(now))
	}
	e = mk(403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": strconv.FormatInt(now.Add(-time.Hour).Unix(), 10)})
	if e.Reset.Sub(now) < time.Minute {
		t.Errorf("Untergrenze 1 min: %v", e.Reset.Sub(now))
	}
}

func TestCfdHostAndPort(t *testing.T) {
	a := &updateAgent{}
	for u, want := range map[string]bool{
		"https://github.com/x": true, "https://github.com:443/x": true, "https://github.com:8443/x": false,
		"https://objects.githubusercontent.com/x": true, "https://evil.example/x": false, "https://github.com.evil.example/x": false,
	} {
		pu, _ := url.Parse(u)
		if got := a.cfdURLAllowed(pu); got != want {
			t.Errorf("%s: %v", u, got)
		}
	}
}

func TestCfdInvalidDigestIsError(t *testing.T) {
	good := strings.Repeat("ab", 32)
	body, _ := json.Marshal(cfdRel("2026.12.0", false, false, "2026-12-03T10:00:00Z", "x.deb: "+good,
		cfdJA{"x.deb", 5, "sha256:xyz"}, cfdJA{"y.deb", 5, "md5:abc"}, cfdJA{"z.deb", 5, "sha256:" + good}))
	r := cfdParseReleases(body)[0]
	var hits atomic.Int32
	a, _ := cfdTestAgent(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	for _, n := range []string{"x.deb", "y.deb"} {
		if _, err := a.cfdDownload(t.Context(), r, n, "amd64", "deb"); !errors.Is(err, errCfdChecksum) {
			t.Errorf("%s: %v", n, err)
		}
	}
	if hits.Load() != 0 {
		t.Error("nichts laden")
	}
	if z, _ := r.asset("z.deb"); z.Digest != good || z.DigestBad {
		t.Errorf("%+v", z)
	}
}
