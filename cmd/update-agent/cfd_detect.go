package main

// cloudflared-Update, Grundlagen: Befehls-Naht, Versionen und Art der Installation.
// Der Agent ruft feste Programme mit festen Argumenten; Tunnel-Token und Dienstdatei werden
// nie gelesen (Entwurf 2026-12-07-cloudflared-update).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	cfdArtPackage = "paket"       // .deb aus GitHub (kein Paketquellen-Eintrag)
	cfdArtRepo    = "paketquelle" // .deb aus pkg.cloudflare.com
	cfdArtBinary  = "programm"    // lose Datei in /usr/local/bin
	cfdArtRPM     = "rpm"
	cfdArtMissing = "fehlt"
	cfdArtNoApt   = "ohne-apt" // dpkg da, apt fehlt

	cfdInstallTimeout = 10 * time.Minute
	cfdCmdTimeout     = 30 * time.Second
	cfdOutDirDefault  = "/run/pdh-cfd"
	cfdUsrBinDefault  = "/usr/bin/cloudflared"
	cfdBinDirDefault  = "/usr/local/bin"
	cfdVersionErr     = "Das Programm cloudflared startet nicht – Version nicht lesbar"
)

// ── Nähte ─────────────────────────────────────────────────────────────────

// cfdExec: der einzige Aufrufer der Naht cfdCmd (kurze Befehle, LC_ALL=C, Frist 30 s).
func (a *updateAgent) cfdExec(ctx context.Context, name string, args ...string) ([]byte, error) {
	return a.cfdExecT(ctx, cfdCmdTimeout, name, args...)
}

// cfdExecT: wie cfdExec mit eigener Frist d (z. B. der Neustart des Dienstes).
func (a *updateAgent) cfdExecT(ctx context.Context, d time.Duration, name string, args ...string) ([]byte, error) {
	if a.cfdCmd != nil {
		return a.cfdCmd(ctx, name, args...)
	}
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	return cmd.CombinedOutput()
}

func (a *updateAgent) cfdOutDirPath() string {
	if a.cfdOutDir != "" {
		return a.cfdOutDir
	}
	return cfdOutDirDefault
}

func (a *updateAgent) cfdUsrBinPath() string {
	if a.cfdUsrBin != "" {
		return a.cfdUsrBin
	}
	return cfdUsrBinDefault
}

func (a *updateAgent) cfdBinDirPath() string {
	if a.cfdBinDir != "" {
		return a.cfdBinDir
	}
	return cfdBinDirDefault
}

func (a *updateAgent) cfdGoArchName() string {
	if a.cfdGoArch != "" {
		return a.cfdGoArch
	}
	return runtime.GOARCH
}

// cfdUnitCall: Aufruf einer Einheit für cloudflared (Umgebung fest, Ausgabe unter /run/pdh-cfd).
func (a *updateAgent) cfdUnitCall(unit string, argv []string) unitCall {
	return unitCall{Unit: unit, OutFile: filepath.Join(a.cfdOutDirPath(), unit+".out"), Label: "cloudflared",
		Env: []string{"LC_ALL=C", "DEBIAN_FRONTEND=noninteractive"}, Argv: argv, Timeout: cfdInstallTimeout}
}

// cfdExecUnit: dpkg, apt-mark und Skript laufen nur hierüber (nie direkt, nie über eine Pipe).
func (a *updateAgent) cfdExecUnit(ctx context.Context, unit string, argv []string) ([]byte, error) {
	c := a.cfdUnitCall(unit, argv)
	if a.cfdUnit != nil {
		return a.cfdUnit(ctx, c)
	}
	return a.execUnit(ctx, c)
}

// cfdNewUnit: eindeutiger Name je Aufruf „pdh-cfd-<was>-<unix>-<n>“.
func (a *updateAgent) cfdNewUnit(what string) string {
	return fmt.Sprintf("pdh-cfd-%s-%d-%d", what, time.Now().Unix(), a.cfdUnitSeq.Add(1))
}

// ── Versionen ─────────────────────────────────────────────────────────────

var (
	cfdVersionRe   = regexp.MustCompile(`^20[0-9]{2}\.(1[0-2]|[1-9])\.[0-9]{1,3}$`)
	cfdVersionInRe = regexp.MustCompile(`\b20[0-9]{2}\.(?:1[0-2]|[1-9])\.[0-9]{1,3}\b`)
)

func cfdValidVersion(v string) bool { return cfdVersionRe.MatchString(v) }

// cfdVersionIn: erste Version im Text, "" = keine.
func cfdVersionIn(out string) string { return cfdVersionInRe.FindString(out) }

// cfdLessNumeric: x < y als Zahlen je Teil (2026.9.2 < 2026.10.0).
func cfdLessNumeric(x, y string) bool {
	xs, ys := strings.Split(x, "."), strings.Split(y, ".")
	for i := 0; i < len(xs) || i < len(ys); i++ {
		var xn, yn int
		if i < len(xs) {
			xn, _ = strconv.Atoi(xs[i])
		}
		if i < len(ys) {
			yn, _ = strconv.Atoi(ys[i])
		}
		if xn != yn {
			return xn < yn
		}
	}
	return false
}

// cfdLess: x < y. Immer mit der Version aus „--version“, nie mit PkgVersion. Mit dpkg, ohne dpkg
// (oder bei anderem Fehler als „nein“) als Zahlen.
func (a *updateAgent) cfdLess(ctx context.Context, x, y string) bool {
	_, err := a.cfdExec(ctx, "dpkg", "--compare-versions", x, "lt", y)
	if err == nil {
		return true
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		return false
	}
	return cfdLessNumeric(x, y)
}

// ── Paketstatus und Erkennung ─────────────────────────────────────────────

type cfdPkgStatus struct{ Installed, Held bool }

// cfdParseStatus liest „Want Flag State“ aus dpkg-query: Wort 1 „hold“ = festgehalten; Wort 2 „ok“
// und Wort 3 „installed“ = installiert.
func cfdParseStatus(s string) cfdPkgStatus {
	w := strings.Fields(s)
	var st cfdPkgStatus
	if len(w) > 0 && w[0] == "hold" {
		st.Held = true
	}
	if len(w) >= 3 && w[1] == "ok" && w[2] == "installed" {
		st.Installed = true
	}
	return st
}

type cfdInstall struct {
	Art, ArtText, Version, PkgVersion, Binary, Arch, Asset, Err string
	Held                                                        bool
}

// cfdPolicyRepo: stammt die installierte Version aus einer Paketquelle von Cloudflare?
func cfdPolicyRepo(out string) bool { return strings.Contains(out, "pkg.cloudflare.com") }

// cfdDebAssetArch: Architektur nach dpkg → Namensteil der Datei auf GitHub.
func cfdDebAssetArch(debArch string) (string, bool) {
	switch debArch {
	case "amd64", "arm64", "armhf":
		return debArch, true
	case "i386":
		return "386", true
	}
	return "", false
}

// cfdGoAssetArch: Architektur nach Go → Namensteil der Datei auf GitHub.
func cfdGoAssetArch(goarch string) (string, bool) {
	switch goarch {
	case "amd64", "arm64", "arm", "386":
		return goarch, true
	}
	return "", false
}

var cfdArtTexts = map[string]string{
	cfdArtPackage: "Paket (.deb), vom PDH aktualisiert",
	cfdArtRepo:    "Paket aus der Paketquelle von Cloudflare",
	cfdArtBinary:  "Programmdatei in /usr/local/bin",
	cfdArtRPM:     "RPM-Paket",
	cfdArtMissing: "nicht installiert",
	cfdArtNoApt:   "Paket ohne apt",
}

// cfdDetect stellt fest, wie cloudflared installiert ist (nur lesend). Reihenfolge: dpkg-Paket,
// RPM, lose Datei, nichts.
func (a *updateAgent) cfdDetect(ctx context.Context) cfdInstall {
	var d cfdInstall
	bin := a.cfdUsrBinPath()
	if out, err := a.cfdExec(ctx, "dpkg-query", "-W", "-f=${Status}\t${Version}", "cloudflared"); err == nil {
		st, ver, _ := strings.Cut(strings.TrimSpace(string(out)), "\t")
		if ps := cfdParseStatus(st); ps.Installed {
			d.Held = ps.Held
			d.PkgVersion = strings.TrimSpace(ver)
			pol, perr := a.cfdExec(ctx, "apt-cache", "policy", "cloudflared")
			switch {
			case perr != nil:
				d.Art = cfdArtNoApt
			case cfdPolicyRepo(string(pol)):
				d.Art = cfdArtRepo
			default:
				d.Art = cfdArtPackage
			}
			d.Binary = bin
			if ao, aerr := a.cfdExec(ctx, "dpkg", "--print-architecture"); aerr == nil {
				d.Arch = strings.TrimSpace(string(ao))
				if an, ok := cfdDebAssetArch(d.Arch); ok {
					d.Asset = "cloudflared-linux-" + an + ".deb"
				} else {
					d.Err = "Diese Prozessorart wird nicht unterstützt"
				}
			} else {
				d.Err = "Die Prozessorart dieses Servers konnte nicht gelesen werden"
			}
		}
	}
	if d.Art == "" {
		if _, err := a.cfdExec(ctx, "rpm", "-q", "cloudflared"); err == nil {
			d.Art, d.Binary = cfdArtRPM, bin
		}
	}
	if d.Art == "" {
		p := filepath.Join(a.cfdBinDirPath(), "cloudflared")
		if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() {
			d.Art, d.Binary, d.Arch = cfdArtBinary, p, a.cfdGoArchName()
			if an, ok := cfdGoAssetArch(d.Arch); ok {
				d.Asset = "cloudflared-linux-" + an
			} else {
				d.Err = "Diese Prozessorart wird nicht unterstützt"
			}
		}
	}
	if d.Art == "" {
		d.Art = cfdArtMissing
	}
	d.ArtText = cfdArtTexts[d.Art]
	if d.Art != cfdArtMissing {
		out, err := a.cfdExec(ctx, d.Binary, "--version")
		if d.Version = cfdVersionIn(string(out)); err != nil || d.Version == "" {
			d.Version = ""
			if d.Err == "" { // der erste Fehler bleibt stehen
				d.Err = cfdVersionErr
			}
		}
	}
	return d
}

// ── Schwärzen ─────────────────────────────────────────────────────────────

var cfdJWTRe = regexp.MustCompile(`eyJ[A-Za-z0-9+/_=-]{16,}`)

// cfdRedact ersetzt Tunnel-Token (JWT-Form und Werte hinter --token, token:, token=, TUNNEL_TOKEN=/: ohne
// Unterscheidung von Groß- und Kleinschreibung) durch ***.
func cfdRedact(s string) string {
	return cfdTokenFlag(cfdJWTRe.ReplaceAllString(s, "***"))
}

// cfdTokenFlag ist der gemeinsame Parser für alle Schlüsselformen: --token (nur am Wortanfang, Leerraum oder =),
// token und TUNNEL_TOKEN (mit : oder =, an beliebiger Stelle im Wort, z. B. apiToken=). Beginnt der Wert mit " oder ' (auch als \"),
// gilt er bis zum passenden, nicht maskierten Zeichen (fehlt es: bis Zeilenende), sonst bis zum nächsten
// Leerraum (unicode.IsSpace, auch \f und \v). Ein unmittelbar folgendes --flag ohne = ist kein Wert.
func cfdTokenFlag(s string) string {
	var b strings.Builder
	i, n := 0, len(s)
	for i < n {
		// nächsten Schlüssel suchen
		start, kind, k := -1, 0, 0 // kind 1 = --token, 2 = token/TUNNEL_TOKEN
		for p := i; p < n; p++ {
			if p+7 <= n && s[p] == '-' && s[p+1] == '-' && strings.EqualFold(s[p+2:p+7], "token") {
				start, kind, k = p, 1, p+7
				break
			}
			if p+5 <= n && strings.EqualFold(s[p:p+5], "token") {
				start, kind, k = p, 2, p+5
				break
			}
		}
		if start < 0 {
			break
		}
		b.WriteString(s[i:k])
		i = k
		j := k
		eq := false
		if kind == 1 {
			if j < n && s[j] == '=' {
				j++
				eq = true
			} else {
				j = cfdSkipSp(s, j, false)
				if j == k && j < n {
					if r, w := utf8.DecodeRuneInString(s[j:]); r == utf8.RuneError && w == 1 {
						j++ // ungültiges Byte trennt wie Leerraum
					}
				}
				if j == k {
					continue // „--tokenxyz“ ist ein anderes Flag
				}
			}
		} else {
			// optionales schließendes Anführungszeichen des Schlüssels, Leerraum, dann : oder =
			for j < n && (s[j] == '"' || s[j] == '\'' || s[j] == '\\') {
				j++
			}
			j = cfdSkipSp(s, j, false)
			if j >= n || (s[j] != ':' && s[j] != '=') {
				continue
			}
			j++
			j0 := j
			j = cfdSkipSp(s, j, true) // nach token: / token= auch über den Zeilenumbruch (YAML)
			if strings.ContainsAny(s[j0:j], "\r\n") && cfdKeyAt(s, j) {
				// Folgezeile ist selbst ein Schlüssel: kein Wert, dort normal weitersuchen
				b.WriteString(s[k:j0])
				i = j0
				continue
			}
			eq = true
		}
		b.WriteString(s[k:j])
		i = j
		if j >= n || s[j] == '\n' || s[j] == '\r' {
			continue
		}
		if !eq && strings.HasPrefix(s[j:], "--") {
			continue
		}
		end := j
		switch {
		case strings.HasPrefix(s[j:], `\"`):
			end = j + 2
			for end < n && s[end] != '"' && s[end] != '\n' && s[end] != '\r' {
				end++
			}
			if end < n && s[end] == '"' {
				end++
			}
		case s[j] == '"' || s[j] == '\'':
			q := s[j]
			end = j + 1
			for end < n && s[end] != q && s[end] != '\n' && s[end] != '\r' {
				if s[end] == '\\' && end+1 < n && s[end+1] != '\n' && s[end+1] != '\r' {
					end++
				}
				end++
			}
			if end < n && s[end] == q {
				end++
			}
		default:
			for end < n {
				if r, _ := utf8.DecodeRuneInString(s[end:]); unicode.IsSpace(r) {
					break
				}
				if kind == 2 && strings.IndexByte(`]",}`, s[end]) >= 0 {
					break
				}
				end++
			}
		}
		b.WriteString("***")
		i = end
	}
	b.WriteString(s[i:])
	return b.String()
}

func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// cfdSkipSp überspringt ab j Leerraum als ganze Zeichen (unicode.IsSpace); Zeilenumbrüche nur mit nl.
func cfdSkipSp(s string, j int, nl bool) int {
	for j < len(s) {
		r, w := utf8.DecodeRuneInString(s[j:])
		if !unicode.IsSpace(r) || (!nl && (r == '\n' || r == '\r')) {
			break
		}
		j += w
	}
	return j
}

// cfdKeyAt: steht ab j ein Token-Schlüssel? Nur das, was der Parser selbst schwärzt: --token (danach Leerraum, =
// oder Ende), ein Bezeichner mit "token" (ohne Groß-/Kleinschreibung) oder TUNNEL_TOKEN, dann optionaler
// Leerraum und : oder =. Alles andere in der Folgezeile ist der Wert.
func cfdKeyAt(s string, j int) bool {
	n := len(s)
	if j+7 <= n && s[j] == '-' && s[j+1] == '-' && strings.EqualFold(s[j+2:j+7], "token") {
		if j+7 == n || s[j+7] == '=' {
			return true
		}
		r, _ := utf8.DecodeRuneInString(s[j+7:])
		return unicode.IsSpace(r) || r == utf8.RuneError
	}
	if j < n && (s[j] == '"' || s[j] == '\'') {
		j++
	}
	st := j
	for j < n && (isAlnum(s[j]) || s[j] == '_' || s[j] == '.' || s[j] == '-') {
		j++
	}
	if j == st || !strings.Contains(strings.ToLower(s[st:j]), "token") {
		return false
	}
	for j < n && (s[j] == '"' || s[j] == '\'') {
		j++
	}
	j = cfdSkipSp(s, j, false)
	return j < n && (s[j] == ':' || s[j] == '=')
}
