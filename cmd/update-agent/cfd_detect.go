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

var (
	cfdJWTRe   = regexp.MustCompile(`eyJ[A-Za-z0-9+/_=-]{16,}`)
	cfdTokenRe = regexp.MustCompile(`(?i)("?(?:TUNNEL_TOKEN|token)"?\s*[:=]\s*"?)[^\s\]",}]+`)
)

// cfdRedact ersetzt Tunnel-Token (JWT-Form und Werte nach --token, auch in Anführungszeichen, token:, token=,
// TUNNEL_TOKEN=) durch ***.
func cfdRedact(s string) string {
	s = cfdJWTRe.ReplaceAllString(s, "***")
	s = cfdTokenFlag(s)
	return cfdTokenRe.ReplaceAllString(s, "${1}***")
}

// cfdTokenFlag: schwärzt den Wert hinter --token (Leerzeichen oder =). Beginnt er mit " oder ', gilt er bis zum
// passenden, nicht maskierten Anführungszeichen (fehlt es, bis zum Zeilenende), sonst bis zum nächsten
// Leerraum. Ein unmittelbar folgendes Flag (--andere) ist kein Wert und bleibt stehen.
func cfdTokenFlag(s string) string {
	const flag = "--token"
	var b strings.Builder
	i := 0
	for i < len(s) {
		j := -1
		for k := i; k+len(flag) <= len(s); k++ {
			if strings.EqualFold(s[k:k+len(flag)], flag) {
				j = k
				break
			}
		}
		if j < 0 {
			break
		}
		k := j + len(flag)
		b.WriteString(s[i:k])
		i = k
		sepStart, eq := k, false
		if k < len(s) && s[k] == '=' {
			k++
			eq = true
		} else {
			for k < len(s) && (s[k] == ' ' || s[k] == '\t') {
				k++
			}
			if k == sepStart {
				continue // „--tokenxyz“ ist ein anderes Flag
			}
		}
		b.WriteString(s[sepStart:k])
		i = k
		if k >= len(s) || s[k] == '\n' || s[k] == '\r' {
			continue
		}
		if !eq && strings.HasPrefix(s[k:], "--") {
			continue
		}
		end := k
		if q := s[k]; q == '"' || q == '\'' {
			end = k + 1
			for end < len(s) && s[end] != q && s[end] != '\n' && s[end] != '\r' {
				if s[end] == '\\' && end+1 < len(s) && s[end+1] != '\n' && s[end+1] != '\r' {
					end++
				}
				end++
			}
			if end < len(s) && s[end] == q {
				end++
			}
		} else {
			for end < len(s) && s[end] != ' ' && s[end] != '\t' && s[end] != '\n' && s[end] != '\r' {
				end++
			}
		}
		b.WriteString("***")
		i = end
	}
	b.WriteString(s[i:])
	return b.String()
}
