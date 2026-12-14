package main

// cloudflared-Update: Veröffentlichungen von GitHub lesen, Datei laden und prüfen. Geladen wird
// nur von https://github.com/cloudflare/cloudflared/releases/download/<Version>/<Datei>; die
// Adressen sind Nähte, die nur im Code gesetzt werden (nie aus Umgebung oder Anfrage).
// Fehlertexte für Anwender sind Sätze; der Wortlaut von GitHub geht nur ins Protokoll.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var (
	errCfdGitHub     = errors.New("GitHub ist nicht erreichbar – bitte später erneut prüfen")
	errCfdNoChecksum = errors.New("Für diese Version fehlen die Prüfsummen – nichts eingespielt")
	errCfdChecksum   = errors.New("Die Prüfsumme der Datei stimmt nicht – nichts eingespielt")
	errCfdPackage    = errors.New("Die Datei ist nicht das erwartete cloudflared-Paket – nichts eingespielt")
	errCfdSpace      = errors.New("Zu wenig freier Platz in /var/cache/pdh-updater – nichts eingespielt")
	errCfdNoAsset    = errors.New("Für diese Version gibt es keine Datei für diesen Server")
	errCfdRateLimit  = errors.New("GitHub begrenzt gerade die Abfragen – später erneut")
	errCfdNotFound   = errors.New("Version bei GitHub nicht gefunden")
	errCfdDownload   = errors.New("Herunterladen fehlgeschlagen – bitte später erneut")
)

const (
	cfdAPIBaseDefault   = "https://api.github.com/repos/cloudflare/cloudflared"
	cfdDLBaseDefault    = "https://github.com/cloudflare/cloudflared/releases/download"
	cfdCacheDirDefault  = "/var/cache/pdh-updater/cloudflared"
	cfdMaxBytesDefault  = 100 << 20
	cfdAPIMax           = 5 << 20
	cfdAPITimeout       = 20 * time.Second
	cfdDownloadTimeout  = 10 * time.Minute
	cfdMaxRedirects     = 5
	cfdSpaceReserve     = 50 << 20
	cfdVerifyBinTimeout = 10 * time.Second
)

// ── Veröffentlichungen ────────────────────────────────────────────────────

type cfdAsset struct {
	Name   string
	Size   int64
	Digest string // aus dem Feld „digest“ (sha256), klein geschrieben, sonst ""
	// DigestBad: das Feld „digest“ ist vorhanden, aber kein gültiger sha256-Wert (gilt als Fehler, nicht als „fehlt“)
	DigestBad bool
	BodySum   string // aus dem Text der Veröffentlichung, sonst ""
}

type cfdRelease struct {
	Version   string
	Published time.Time
	Assets    []cfdAsset
}

func (r cfdRelease) asset(name string) (cfdAsset, bool) {
	for _, x := range r.Assets {
		if x.Name == name {
			return x, true
		}
	}
	return cfdAsset{}, false
}

var cfdSumLineRe = regexp.MustCompile(`^\s*([A-Za-z0-9._-]+):\s*([0-9a-fA-F]{64})\s*$`)

// cfdParseChecksums liest Zeilen „<Datei>: <sha256>“ aus dem Text der Veröffentlichung.
func cfdParseChecksums(text string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		if g := cfdSumLineRe.FindStringSubmatch(strings.TrimRight(line, "\r")); g != nil {
			m[g[1]] = strings.ToLower(g[2])
		}
	}
	return m
}

type cfdJSONRelease struct {
	Tag        string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Published  string `json:"published_at"`
	Body       string `json:"body"`
	Assets     []struct {
		Name   string `json:"name"`
		Size   int64  `json:"size"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

var cfdHexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// cfdParseReleases: Liste oder Einzelobjekt; ohne Entwürfe, Vorabversionen und ungültige Namen;
// neueste zuerst. Fehlerhafte Antwort = leere Liste.
func cfdParseReleases(body []byte) []cfdRelease {
	var in []cfdJSONRelease
	trim := strings.TrimSpace(string(body))
	if strings.HasPrefix(trim, "[") {
		if json.Unmarshal(body, &in) != nil {
			return nil
		}
	} else {
		var one cfdJSONRelease
		if json.Unmarshal(body, &one) != nil {
			return nil
		}
		in = []cfdJSONRelease{one}
	}
	var out []cfdRelease
	for _, j := range in {
		if j.Draft || j.Prerelease || !cfdValidVersion(j.Tag) {
			continue
		}
		r := cfdRelease{Version: j.Tag}
		r.Published, _ = time.Parse(time.RFC3339, j.Published)
		sums := cfdParseChecksums(j.Body)
		for _, x := range j.Assets {
			d, bad := "", false
			if x.Digest != "" {
				low := strings.ToLower(x.Digest)
				d = strings.TrimPrefix(low, "sha256:")
				if !strings.HasPrefix(low, "sha256:") || !cfdHexRe.MatchString(d) {
					d, bad = "", true
				}
			}
			r.Assets = append(r.Assets, cfdAsset{Name: x.Name, Size: x.Size, Digest: d, DigestBad: bad, BodySum: sums[x.Name]})
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, k int) bool {
		if !out[i].Published.Equal(out[k].Published) {
			return out[i].Published.After(out[k].Published)
		}
		return cfdLessNumeric(out[k].Version, out[i].Version)
	})
	return out
}

// cfdWithAsset: nur Veröffentlichungen mit einer Datei dieses Namens.
func cfdWithAsset(rels []cfdRelease, name string) []cfdRelease {
	var out []cfdRelease
	for _, r := range rels {
		if _, ok := r.asset(name); ok {
			out = append(out, r)
		}
	}
	return out
}

func (a *updateAgent) cfdAPIBaseURL() string {
	if a.cfdAPIBase != "" {
		return a.cfdAPIBase
	}
	return cfdAPIBaseDefault
}

func (a *updateAgent) cfdDLBaseURL() string {
	if a.cfdDLBase != "" {
		return a.cfdDLBase
	}
	return cfdDLBaseDefault
}

func (a *updateAgent) cfdMax() int64 {
	if a.cfdMaxBytes > 0 {
		return a.cfdMaxBytes
	}
	return cfdMaxBytesDefault
}

// cfdURLAllowed: https, erlaubter Host und (bei der festen Liste) nur Port 443 oder keiner.
// Eine gesetzte Naht cfdAllowHost entscheidet allein über den Host (Tests mit eigenem Port).
func (a *updateAgent) cfdURLAllowed(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || !a.cfdHostAllowed(u.Hostname()) {
		return false
	}
	if a.cfdAllowHost == nil {
		if p := u.Port(); p != "" && p != "443" {
			return false
		}
	}
	return true
}

func (a *updateAgent) cfdHostAllowed(host string) bool {
	if a.cfdAllowHost != nil {
		return a.cfdAllowHost(host)
	}
	return githubAssetHostOK(host)
}

// githubAssetHostOK: die Hosts, über die GitHub Dateien einer Veröffentlichung ausliefert (gemeinsam für cloudflared
// und die Abfrage der Zusatzdienste).
func githubAssetHostOK(host string) bool {
	switch strings.ToLower(host) {
	case "github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com":
		return true
	}
	return false
}

// cfdClient: Kopie des Clients mit eigener Frist und Weiterleitungsregel.
func (a *updateAgent) cfdClient(timeout time.Duration, redirect func(req *http.Request, via []*http.Request) error) *http.Client {
	var c http.Client
	if a.cfdHTTP != nil {
		c = *a.cfdHTTP
	}
	c.Timeout = timeout
	c.CheckRedirect = redirect
	return &c
}

func cfdNoRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// cfdLimitError: Abfragegrenze von GitHub (60 je Stunde und Internet-Adresse ohne Anmeldung);
// zählt für errors.Is als errCfdRateLimit, nennt aber den Zeitpunkt (Ortszeit).
type cfdLimitError struct {
	Reset     time.Time
	Secondary bool // zu viele Abfragen in kurzer Zeit (Kontingent nicht aufgebraucht)
}

func (e *cfdLimitError) Is(target error) bool { return target == errCfdRateLimit }

func (e *cfdLimitError) Error() string {
	msg := "GitHub lässt gerade keine weiteren Abfragen zu (Grenze von 60 je Stunde für dieses Netz erreicht)."
	if e.Secondary {
		msg = "GitHub bremst gerade zu viele Abfragen."
	}
	if !e.Reset.IsZero() {
		r, now := e.Reset.Local(), time.Now().Local()
		if t := r.Truncate(time.Minute); t.Before(r) { // auf die nächste Minute aufrunden
			r = t.Add(time.Minute)
		}
		label := r.Format("15:04") + " Uhr"
		if r.Format("2006-01-02") != now.Format("2006-01-02") {
			label = r.Format("02.01.2006 15:04") + " Uhr"
		}
		msg += " Wieder möglich ab " + label + "."
	}
	return msg
}

// cfdLimitFrom liest den Zeitpunkt aus Retry-After (Sekunden oder Datum) bzw. X-RateLimit-Reset.
func cfdLimitFrom(resp *http.Response, now time.Time) error {
	var retry, reset time.Time
	if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
		if s, err := strconv.Atoi(ra); err == nil && s >= 0 {
			retry = now.Add(time.Duration(s) * time.Second)
		} else if t, err := http.ParseTime(ra); err == nil {
			retry = t
		}
	}
	if s, err := strconv.ParseInt(strings.TrimSpace(resp.Header.Get("X-RateLimit-Reset")), 10, 64); err == nil && s > 0 {
		reset = time.Unix(s, 0)
	}
	primary := strings.TrimSpace(resp.Header.Get("X-RateLimit-Remaining")) == "0"
	e := &cfdLimitError{Secondary: !primary}
	if primary { // der spätere Zeitpunkt aus Reset und Retry-After
		e.Reset = reset
		if retry.After(e.Reset) {
			e.Reset = retry
		}
	} else { // Retry-After, sonst eine Minute (Empfehlung von GitHub)
		e.Reset = retry
		if e.Reset.IsZero() {
			e.Reset = now.Add(time.Minute)
		}
	}
	// mindestens eine Minute, höchstens 2 Stunden (wie im PDH)
	if e.Reset.Before(now.Add(time.Minute)) {
		e.Reset = now.Add(time.Minute)
	} else if e.Reset.After(now.Add(2 * time.Hour)) {
		e.Reset = now.Add(2 * time.Hour)
	}
	return e
}

func (a *updateAgent) cfdAPIGet(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.cfdAPIBaseURL()+path, nil)
	if err != nil {
		return nil, errCfdGitHub
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "pdh-update-agent")
	resp, err := a.cfdClient(cfdAPITimeout, cfdNoRedirect).Do(req)
	if err != nil {
		log.Printf("cloudflared: GitHub-Abfrage: %s", cfdRedact(err.Error()))
		return nil, errCfdGitHub
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("cloudflared: GitHub-Abfrage: HTTP %d", resp.StatusCode)
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		secondaryText := strings.Contains(strings.ToLower(string(body)), "secondary rate limit")
		switch {
		case resp.StatusCode == http.StatusTooManyRequests,
			resp.StatusCode == http.StatusForbidden && (resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "" || secondaryText):
			return nil, cfdLimitFrom(resp, time.Now())
		case resp.StatusCode == http.StatusNotFound:
			return nil, errCfdNotFound
		}
		return nil, errCfdGitHub
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, cfdAPIMax+1))
	if err != nil || len(b) > cfdAPIMax {
		log.Printf("cloudflared: GitHub-Antwort unlesbar oder zu groß (%v)", err)
		return nil, errCfdGitHub
	}
	return b, nil
}

func (a *updateAgent) cfdFetchReleases(ctx context.Context) ([]cfdRelease, error) {
	b, err := a.cfdAPIGet(ctx, "/releases?per_page=10")
	if err != nil {
		return nil, err
	}
	return cfdParseReleases(b), nil
}

func (a *updateAgent) cfdFetchRelease(ctx context.Context, version string) (cfdRelease, error) {
	if !cfdValidVersion(version) {
		return cfdRelease{}, errCfdNoAsset
	}
	b, err := a.cfdAPIGet(ctx, "/releases/tags/"+version)
	if err != nil {
		return cfdRelease{}, err
	}
	rels := cfdParseReleases(b)
	if len(rels) != 1 || rels[0].Version != version {
		return cfdRelease{}, errCfdNoAsset
	}
	return rels[0], nil
}

// ── Zwischenspeicher ──────────────────────────────────────────────────────

type cfdFile struct {
	Version, Path, SHA256, Kind string // Kind: deb | bin | notfall
	Emergency                   bool
}

var cfdCacheNameRe = regexp.MustCompile(`^cloudflared-20[0-9]{2}\.(?:1[0-2]|[1-9])\.[0-9]{1,3}-[a-z0-9]+\.(?:deb|bin|notfall)$`)

func cfdCacheName(version, arch, kind string) string {
	return "cloudflared-" + version + "-" + arch + "." + kind
}

func (a *updateAgent) cfdCacheDirPath() string {
	if a.cfdCacheDir != "" {
		return a.cfdCacheDir
	}
	return cfdCacheDirDefault
}

// cfdCache legt den Ordner an (0700), prüft, dass er kein Verweis ist, und setzt die Rechte.
func (a *updateAgent) cfdCache() (string, error) {
	dir := a.cfdCacheDirPath()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return "", fmt.Errorf("Zwischenspeicher %s ist kein Ordner", dir)
	}
	_ = os.Chmod(dir, 0o700)
	return dir, nil
}

// cfdCachePath: voller Pfad zu einer Datei im Zwischenspeicher; nur Namen nach Muster, kein „..“.
func (a *updateAgent) cfdCachePath(name string) (string, bool) {
	if name != filepath.Clean(name) || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) || !cfdCacheNameRe.MatchString(name) {
		return "", false
	}
	return filepath.Join(a.cfdCacheDirPath(), name), true
}

func cfdHashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ok: die Datei ist da und der Hash stimmt.
func (f cfdFile) ok() bool {
	fi, err := os.Lstat(f.Path)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	h, err := cfdHashFile(f.Path)
	return err == nil && h == f.SHA256
}

// cfdCacheKeep löscht alle Dateien nach Muster und alle *.part außer den genannten.
func (a *updateAgent) cfdCacheKeep(keep ...cfdFile) {
	dir := a.cfdCacheDirPath()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	keepSet := map[string]bool{}
	for _, k := range keep {
		keepSet[filepath.Clean(k.Path)] = true
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		n := e.Name()
		if !cfdCacheNameRe.MatchString(n) && !strings.HasSuffix(n, ".part") {
			continue
		}
		p := filepath.Join(dir, n)
		if !keepSet[filepath.Clean(p)] {
			_ = os.Remove(p)
		}
	}
}

// ── Laden und Prüfen ──────────────────────────────────────────────────────

// cfdWriter merkt sich Schreibfehler getrennt von Lesefehlern.
type cfdWriter struct {
	w   io.Writer
	err error
}

func (c *cfdWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if err != nil {
		c.err = err
	}
	return n, err
}

// cfdDownload lädt die Datei asset der Veröffentlichung rel in den Zwischenspeicher, prüft die
// Prüfsumme (digest und Text; fehlt eine, genügt die andere; fehlen beide, wird nichts geladen)
// und legt sie unter cfdCacheName(version, arch, kind) ab.
func (a *updateAgent) cfdDownload(ctx context.Context, rel cfdRelease, asset, arch, kind string) (cfdFile, error) {
	as, ok := rel.asset(asset)
	if !ok {
		return cfdFile{}, errCfdNoAsset
	}
	if as.DigestBad {
		return cfdFile{}, errCfdChecksum
	}
	if as.Digest == "" && as.BodySum == "" {
		return cfdFile{}, errCfdNoChecksum
	}
	if as.Digest != "" && as.BodySum != "" && as.Digest != as.BodySum {
		return cfdFile{}, errCfdChecksum
	}
	want := as.Digest
	if want == "" {
		want = as.BodySum
	}
	if !cfdValidVersion(rel.Version) || (kind != "deb" && kind != "bin" && kind != "notfall") {
		return cfdFile{}, errCfdDownload
	}
	name := cfdCacheName(rel.Version, arch, kind)
	path, ok := a.cfdCachePath(name)
	if !ok {
		return cfdFile{}, errCfdDownload
	}
	max := a.cfdMax()
	if as.Size > max {
		return cfdFile{}, errCfdDownload
	}
	dir, err := a.cfdCache()
	if err != nil {
		log.Printf("cloudflared: Zwischenspeicher: %v", err)
		return cfdFile{}, errCfdDownload
	}
	if free, known := a.freeSpaceFn()(dir); known && free < 2*as.Size+cfdSpaceReserve {
		return cfdFile{}, errCfdSpace
	}

	dlURL := a.cfdDLBaseURL() + "/" + rel.Version + "/" + asset
	u, err := url.Parse(dlURL)
	if err != nil || !a.cfdURLAllowed(u) {
		return cfdFile{}, errCfdDownload
	}
	redirect := func(req *http.Request, via []*http.Request) error {
		if len(via) > cfdMaxRedirects {
			return errors.New("zu viele Weiterleitungen")
		}
		if !a.cfdURLAllowed(req.URL) {
			return errors.New("Weiterleitung an nicht erlaubte Adresse")
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return cfdFile{}, errCfdDownload
	}
	req.Header.Set("User-Agent", "pdh-update-agent")
	resp, err := a.cfdClient(cfdDownloadTimeout, redirect).Do(req)
	if err != nil {
		log.Printf("cloudflared: Herunterladen: %s", cfdRedact(err.Error()))
		return cfdFile{}, errCfdDownload
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > max {
		log.Printf("cloudflared: Herunterladen: HTTP %d, Länge %d", resp.StatusCode, resp.ContentLength)
		return cfdFile{}, errCfdDownload
	}

	// eindeutiger Name (zufälliger Teil, 0600, O_EXCL): zwei Ladevorgänge derselben Version stören sich nicht
	f, err := os.CreateTemp(dir, name+".*.part")
	if err != nil {
		log.Printf("cloudflared: Datei anlegen: %v", err)
		return cfdFile{}, errCfdDownload
	}
	part := f.Name()
	fail := func(e error) (cfdFile, error) {
		_ = f.Close()
		_ = os.Remove(part)
		return cfdFile{}, e
	}
	h := sha256.New()
	cw := &cfdWriter{w: io.MultiWriter(f, h)}
	n, err := io.Copy(cw, io.LimitReader(resp.Body, max+1))
	if err != nil {
		log.Printf("cloudflared: Herunterladen: %s", cfdRedact(err.Error()))
		if cw.err != nil && errors.Is(cw.err, syscall.ENOSPC) {
			return fail(errCfdSpace)
		}
		return fail(errCfdDownload)
	}
	if n > max {
		return fail(errCfdDownload)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(part)
		if errors.Is(err, syscall.ENOSPC) {
			return cfdFile{}, errCfdSpace
		}
		return cfdFile{}, errCfdDownload
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if sum != want {
		_ = os.Remove(part)
		return cfdFile{}, errCfdChecksum
	}
	mode := os.FileMode(0o700)
	if kind == "deb" {
		mode = 0o600
	}
	_ = os.Chmod(part, mode)
	if err := os.Rename(part, path); err != nil {
		_ = os.Remove(part)
		log.Printf("cloudflared: Datei ablegen: %v", err)
		return cfdFile{}, errCfdDownload
	}
	return cfdFile{Version: rel.Version, Path: path, SHA256: sum, Kind: kind, Emergency: kind == "notfall"}, nil
}

// cfdVerifyDeb: „dpkg-deb -f“ muss Paket cloudflared, die gewählte Version und die eigene
// Architektur nennen.
func (a *updateAgent) cfdVerifyDeb(ctx context.Context, f cfdFile, debArch string) error {
	if p, ok := a.cfdCachePath(filepath.Base(f.Path)); !ok || p != f.Path {
		return errCfdPackage
	}
	out, err := a.cfdExec(ctx, "dpkg-deb", "-f", f.Path, "Package", "Version", "Architecture")
	if err != nil {
		log.Printf("cloudflared: dpkg-deb: %s", cfdRedact(err.Error()))
		return errCfdPackage
	}
	got := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(strings.TrimRight(line, "\r"), ":"); ok {
			got[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if got["Package"] != "cloudflared" || got["Version"] != f.Version || got["Architecture"] != debArch {
		return errCfdPackage
	}
	return nil
}

// cfdVerifyBinary: „<Pfad> --version“ (Frist 10 s) muss die gewählte Version nennen.
func (a *updateAgent) cfdVerifyBinary(ctx context.Context, f cfdFile) error {
	if p, ok := a.cfdCachePath(filepath.Base(f.Path)); !ok || p != f.Path {
		return errCfdPackage
	}
	ctx, cancel := context.WithTimeout(ctx, cfdVerifyBinTimeout)
	defer cancel()
	out, err := a.cfdExec(ctx, f.Path, "--version")
	if err != nil || cfdVersionIn(string(out)) != f.Version {
		return errCfdPackage
	}
	return nil
}
