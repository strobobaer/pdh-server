package main

// Updates der Zusatzdienste (Grafana, code-server, n8n, pgAdmin, Ollama und weitere): reine Rechenteile –
// Image-Angaben, Tags und Versionen, Auswahl der neuesten passenden Version, Austausch der image:-Zeile in einer
// Compose-Datei, Gesundheitsadressen. Kein Zugriff auf Docker, Netz oder Dateien (Vorbild: cfd_detect.go).
// Inhalte von Compose- und .env-Dateien kommen nie in Antworten oder Protokoll; hier steht nur die Image-Angabe.

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// svcImageRef: eine Image-Angabe ohne Digest. Registry „docker.io“ für Docker Hub.
type svcImageRef struct {
	Registry string
	Repo     string
	Tag      string
}

func (r svcImageRef) String() string {
	reg := r.Registry
	repo := r.Repo
	if reg == "docker.io" {
		reg = ""
		repo = strings.TrimPrefix(repo, "library/")
	} else {
		reg += "/"
	}
	if r.Tag == "" {
		return reg + repo
	}
	return reg + repo + ":" + r.Tag
}

// svcParseImage zerlegt „grafana/grafana-oss:11.2.0“, „ghcr.io/x/y:1.2“, „n8nio/n8n“ usw. ok=false bei einem
// Digest („@sha256:…“), einer Variablen („${…}“) oder Unsinn – dann bleibt der Dienst bei „nur melden“.
func svcParseImage(s string) (svcImageRef, bool) {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, "@$ \t\"'`;&|<>") {
		return svcImageRef{}, false
	}
	ref := svcImageRef{Registry: "docker.io"}
	rest := s
	if i := strings.Index(rest, "/"); i > 0 {
		first := rest[:i]
		if strings.ContainsAny(first, ".:") || first == "localhost" {
			ref.Registry = strings.ToLower(first)
			rest = rest[i+1:]
		}
	}
	if ref.Registry == "registry-1.docker.io" || ref.Registry == "index.docker.io" {
		ref.Registry = "docker.io"
	}
	if i := strings.LastIndex(rest, ":"); i >= 0 && !strings.Contains(rest[i:], "/") {
		ref.Tag = rest[i+1:]
		rest = rest[:i]
	} else {
		ref.Tag = "latest"
	}
	if rest == "" || ref.Tag == "" || !svcRepoRe.MatchString(rest) || !svcTagNameRe.MatchString(ref.Tag) {
		return svcImageRef{}, false
	}
	if ref.Registry == "docker.io" && !strings.Contains(rest, "/") {
		rest = "library/" + rest
	}
	ref.Repo = rest
	return ref, true
}

var (
	svcRepoRe    = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)*$`)
	svcTagNameRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	svcNameRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	svcTagVerRe  = regexp.MustCompile(`^(v?)(\d+(?:\.\d+){0,3})(?:-([A-Za-z0-9][A-Za-z0-9._-]*))?$`)
	svcPreRe     = regexp.MustCompile(`(?i)(^|[-._])(rc|beta|alpha|a|b|nightly|dev|preview|snapshot|canary|pre|edge|test|unstable|ci|next)\d*($|[-._])`)
)

// svcVer: eine Version aus einem Tag.
type svcVer struct {
	Prefix string
	Parts  []int
	Suffix string
}

func svcParseVer(tag string) (svcVer, bool) {
	m := svcTagVerRe.FindStringSubmatch(tag)
	if m == nil {
		return svcVer{}, false
	}
	v := svcVer{Prefix: m[1], Suffix: m[3]}
	for _, p := range strings.Split(m[2], ".") {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 1<<30 {
			return svcVer{}, false
		}
		v.Parts = append(v.Parts, n)
	}
	return v, true
}

// svcVerLess: a < b (gleiche Teilezahl vorausgesetzt, sonst mit Nullen aufgefüllt).
func svcVerLess(a, b svcVer) bool {
	for i := 0; i < len(a.Parts) || i < len(b.Parts); i++ {
		var x, y int
		if i < len(a.Parts) {
			x = a.Parts[i]
		}
		if i < len(b.Parts) {
			y = b.Parts[i]
		}
		if x != y {
			return x < y
		}
	}
	return false
}

// svcTag: ein Tag der Registry. Updated ist leer, wenn die Registry kein Datum nennt.
type svcTag struct {
	Name    string
	Updated time.Time
	Digest  string
}

// svcPick: Ergebnis der Auswahl.
type svcPick struct {
	Moving    bool   // läuft ein beweglicher Tag (latest, stable, 1 …): Vergleich über den Digest
	Latest    svcTag // höchste Version überhaupt (leer, wenn keine neuere)
	SameMajor svcTag // höchste Version mit derselben ersten Zahl (leer, wenn keine neuere)
	Major     bool   // Latest hat eine größere erste Zahl
}

// svcIsMovingTag: kein Versions-Tag oder nur eine Zahl („1“, „latest“, „stable“, „alpine“).
func svcIsMovingTag(tag string) bool {
	v, ok := svcParseVer(tag)
	return !ok || len(v.Parts) < 2
}

// svcPickLatest wählt aus den Tags die neuesten derselben Art wie der laufende Tag: gleiche Endung („-alpine“),
// gleiche Zahl der Versionsteile, gleiches „v“, keine Vorabversionen (rc, beta, nightly …), nur höhere.
func svcPickLatest(running string, tags []svcTag) svcPick {
	rv, ok := svcParseVer(running)
	if !ok || len(rv.Parts) < 2 {
		return svcPick{Moving: true}
	}
	runPre := svcPreRe.MatchString(rv.Suffix)
	var p svcPick
	var best, bestSame svcVer
	for _, t := range tags {
		v, ok := svcParseVer(t.Name)
		if !ok || v.Suffix != rv.Suffix || v.Prefix != rv.Prefix || len(v.Parts) != len(rv.Parts) {
			continue
		}
		if !runPre && svcPreRe.MatchString(v.Suffix) {
			continue
		}
		if !svcVerLess(rv, v) {
			continue
		}
		if p.Latest.Name == "" || svcVerLess(best, v) {
			p.Latest, best = t, v
		}
		if v.Parts[0] == rv.Parts[0] && (p.SameMajor.Name == "" || svcVerLess(bestSame, v)) {
			p.SameMajor, bestSame = t, v
		}
	}
	if p.Latest.Name != "" {
		lv, _ := svcParseVer(p.Latest.Name)
		p.Major = lv.Parts[0] > rv.Parts[0]
	}
	return p
}

// svcKarenz: so lange nach Erscheinen wartet die Automatik.
const svcKarenz = 3 * 24 * time.Hour

// svcAutoOK: darf die Automatik diese Version jetzt einspielen? released = Erscheinungsdatum (oder erstes Sehen).
func svcAutoOK(released, now time.Time) bool {
	return !released.IsZero() && now.Sub(released) >= svcKarenz
}

// ── Compose-Datei ─────────────────────────────────────────────────────────

var (
	errSvcNoImageLine  = errors.New("Im Block des Dienstes steht keine passende image:-Zeile")
	errSvcManyImage    = errors.New("Die image:-Zeile kommt im Block des Dienstes mehrfach vor")
	errSvcNoServiceBlk = errors.New("Der Dienst steht nicht in der Compose-Datei")
)

func svcIndent(line string) int {
	n := 0
	for _, c := range line {
		if c == ' ' {
			n++
			continue
		}
		if c == '\t' {
			n += 2
			continue
		}
		break
	}
	return n
}

// svcReplaceImageLine ersetzt in der Compose-Datei genau die image:-Zeile des Dienstes: oldRef muss im Block des
// Dienstes genau einmal als Wert stehen (auch in Anführungszeichen, mit Kommentar am Zeilenende). Alles andere
// bleibt Byte für Byte erhalten. Nur der Text, nie ein Wert aus der Datei, kommt in Fehlermeldungen.
func svcReplaceImageLine(content, service, oldRef, newRef string) (string, error) {
	if !svcNameRe.MatchString(service) || oldRef == "" || newRef == "" || strings.ContainsAny(newRef, "\r\n\"'#$ ") {
		return "", errors.New("Ungültige Angabe für den Austausch der image:-Zeile")
	}
	lines := strings.SplitAfter(content, "\n")
	inServices := false
	svcIndentLvl, blockStart := -1, -1
	blockEnd := len(lines)
	for i, ln := range lines {
		t := strings.TrimRight(ln, "\r\n")
		trim := strings.TrimSpace(t)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		ind := svcIndent(t)
		if ind == 0 {
			inServices = strings.HasPrefix(trim, "services:")
			if blockStart >= 0 {
				blockEnd = i
				break
			}
			continue
		}
		if !inServices {
			continue
		}
		if blockStart >= 0 {
			if ind <= svcIndentLvl {
				blockEnd = i
				break
			}
			continue
		}
		if trim == service+":" || strings.HasPrefix(trim, service+": ") || strings.HasPrefix(trim, service+":\t") {
			svcIndentLvl, blockStart = ind, i
		}
	}
	if blockStart < 0 {
		return "", errSvcNoServiceBlk
	}
	hit := -1
	for i := blockStart + 1; i < blockEnd; i++ {
		t := strings.TrimRight(lines[i], "\r\n")
		trim := strings.TrimSpace(t)
		rest, ok := strings.CutPrefix(trim, "image:")
		if !ok {
			continue
		}
		val := strings.TrimSpace(rest)
		if j := strings.Index(val, " #"); j >= 0 {
			val = strings.TrimSpace(val[:j])
		}
		val = strings.Trim(val, `"'`)
		if val != oldRef {
			continue
		}
		if hit >= 0 {
			return "", errSvcManyImage
		}
		hit = i
	}
	if hit < 0 {
		return "", errSvcNoImageLine
	}
	lines[hit] = strings.Replace(lines[hit], oldRef, newRef, 1)
	return strings.Join(lines, ""), nil
}

// svcImageLineCount: wie oft steht oldRef als image:-Wert im Block des Dienstes (für die Erkennung).
func svcImageLineOK(content, service, ref string) bool {
	_, err := svcReplaceImageLine(content, service, ref, ref+"x")
	return err == nil
}

// ── Gesundheitsadressen ───────────────────────────────────────────────────

// svcHealthSpec: bekannte Dienste an ihrem Image-Namen (letzter Teil von Repo).
type svcHealthSpec struct {
	Title    string
	Path     string
	CPort    int    // Port im Container (für veröffentlichte Ports)
	PortFrom string // Umgebungsvariable für den Port bei host-Netz
	DefPort  int    // Vorgabe bei host-Netz
}

var svcKnown = map[string]svcHealthSpec{
	"grafana/grafana-oss":     {Title: "Grafana", Path: "/api/health", CPort: 3000, PortFrom: "GF_SERVER_HTTP_PORT", DefPort: 3000},
	"grafana/grafana":         {Title: "Grafana", Path: "/api/health", CPort: 3000, PortFrom: "GF_SERVER_HTTP_PORT", DefPort: 3000},
	"codercom/code-server":    {Title: "code-server", Path: "/healthz", CPort: 8080, DefPort: 8080},
	"n8nio/n8n":               {Title: "n8n", Path: "/healthz", CPort: 5678, DefPort: 5678},
	"docker.n8n.io/n8nio/n8n": {Title: "n8n", Path: "/healthz", CPort: 5678, DefPort: 5678},
	"dpage/pgadmin4":          {Title: "pgAdmin", Path: "/misc/ping", CPort: 80, DefPort: 80},
	"ollama/ollama":           {Title: "Ollama", Path: "/api/version", CPort: 11434, DefPort: 11434},
}

// svcSpecOf: bekannter Dienst zum Image (ohne Registry-Zusatz bei Docker Hub).
func svcSpecOf(ref svcImageRef) (svcHealthSpec, bool) {
	key := ref.Repo
	if ref.Registry != "docker.io" {
		key = ref.Registry + "/" + ref.Repo
	}
	s, ok := svcKnown[key]
	return s, ok
}

// svcTitle: Anzeigename – bekannter Name oder der Containername.
func svcTitle(name string, ref svcImageRef, ok bool) string {
	if ok {
		if s, k := svcSpecOf(ref); k {
			return s.Title
		}
	}
	return name
}

// ── Versionsanzeige ───────────────────────────────────────────────────────

var svcVersionInOutRe = regexp.MustCompile(`[0-9]+\.[0-9]+(?:\.[0-9]+)*(?:[-+][0-9A-Za-z.]+)?`)

// svcFirstVersion: erste Versionsnummer in einem Text („ollama version is 0.5.7“, „4.96.4 abc with Code 1.96.4“).
func svcFirstVersion(s string) string {
	return svcVersionInOutRe.FindString(s)
}

// svcShortDigest: „sha256:abcdef012345…“ → „abcdef012345“.
func svcShortDigest(d string) string {
	d = strings.TrimPrefix(d, "sha256:")
	if len(d) > 12 {
		d = d[:12]
	}
	return d
}

func svcFmtSize(n int64) string {
	const g = 1 << 30
	if n >= g {
		return fmt.Sprintf("%.1f GB", float64(n)/g)
	}
	return fmt.Sprintf("%d MB", n>>20)
}
