// Package vaultdist holt den Kennwort-Tresor (Vaultwarden) beim Hersteller: neueste Version, Herkunftsnachweis,
// Programm und Weboberfläche. Das Projekt bietet keine fertigen Programme an; der offizielle Weg ist, sie aus dem
// Alpine-Image zu entnehmen (statisch gebaut, läuft ohne Docker).
//
// Reihenfolge, jede Stufe bricht bei einem Fehler ab: Version → Digest des Images → Nachweis (Sigstore), dass genau
// dieses Image vom Arbeitsablauf release.yml des Herstellers zu genau diesem Versions-Tag gebaut wurde → Manifest der
// Plattform (SHA-256) → jede Schicht (SHA-256) → Entpacken nur des Programms und der Weboberfläche. Der Digest hängt
// am Nachweis und alles Weitere am Digest: Wer Registry oder Leitung verändert, scheitert an der Prüfung.
package vaultdist

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	Repo      = "dani-garcia/vaultwarden"
	sourceURI = "https://github.com/" + Repo

	mediaIndexOCI    = "application/vnd.oci.image.index.v1+json"
	mediaIndexDocker = "application/vnd.docker.distribution.manifest.list.v2+json"
	mediaImageOCI    = "application/vnd.oci.image.manifest.v1+json"
	mediaImageDocker = "application/vnd.docker.distribution.manifest.v2+json"

	maxManifest = 4 << 20
	originFile  = "HERKUNFT.json"
)

// Obergrenzen beim Entpacken (Version 1.38.0 braucht rund 240 MB in rund 700 Dateien).
var (
	maxLayer    int64 = 600 << 20
	maxUnpacked int64 = 1 << 30
	maxFiles          = 20000
)

// Nur der Hauptstand 1.x: Eine neue Hauptversion braucht ein neues PDH.
var versionRe = regexp.MustCompile(`^1\.(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})$`)

var digestRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func ValidVersion(v string) bool { return versionRe.MatchString(v) }

// Compare vergleicht zwei gültige Versionen: -1, 0, 1. Ungültige gelten als kleiner.
func Compare(a, b string) int {
	pa, pb := versionRe.FindStringSubmatch(a), versionRe.FindStringSubmatch(b)
	switch {
	case pa == nil && pb == nil:
		return 0
	case pa == nil:
		return -1
	case pb == nil:
		return 1
	}
	for i := 1; i <= 2; i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// Source: woher geholt wird. Nullwerte = Hersteller.
type Source struct {
	Client   *http.Client
	GitHub   string // https://api.github.com
	Registry string // https://ghcr.io
	Arch     string // amd64 oder arm64
	Trust    TrustFunc
	Log      func(format string, args ...any)
}

func (s *Source) logf(f string, a ...any) {
	if s.Log != nil {
		s.Log(f, a...)
	}
}

func (s *Source) github() string {
	if s.GitHub != "" {
		return s.GitHub
	}
	return "https://api.github.com"
}

func (s *Source) registry() string {
	if s.Registry != "" {
		return s.Registry
	}
	return "https://ghcr.io"
}

func (s *Source) get(ctx context.Context, u string, hdr map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, errors.New("ungültige Adresse")
	}
	req.Header.Set("User-Agent", "pdh-update-agent")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := s.Client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) { // die Adresse kann ein Kurzzeit-Zugriffszeichen enthalten
			err = ue.Err
		}
		return nil, fmt.Errorf("%s nicht erreichbar: %w", req.URL.Host, err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s antwortet mit HTTP %d", req.URL.Host, resp.StatusCode)
	}
	return resp, nil
}

func (s *Source) getBytes(ctx context.Context, u string, hdr map[string]string, limit int64) ([]byte, error) {
	resp, err := s.get(ctx, u, hdr)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("Übertragung abgebrochen: %w", err)
	}
	if int64(len(b)) > limit {
		return nil, errors.New("Antwort ist zu groß")
	}
	return b, nil
}

// Latest: neueste freigegebene Version. Keine Vorabversionen, nur der Hauptstand 1.x.
func (s *Source) Latest(ctx context.Context) (string, error) {
	b, err := s.getBytes(ctx, s.github()+"/repos/"+Repo+"/releases/latest", map[string]string{"Accept": "application/vnd.github+json"}, 2<<20)
	if err != nil {
		return "", err
	}
	var rel struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if json.Unmarshal(b, &rel) != nil || rel.Draft || rel.Prerelease {
		return "", errors.New("GitHub nennt keine freigegebene Version")
	}
	if !ValidVersion(rel.Tag) {
		return "", errors.New("die neueste Version liegt außerhalb des Hauptstands 1.x – dafür ist ein neues PDH nötig")
	}
	return rel.Tag, nil
}

type descriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
	Platform  *struct {
		Arch string `json:"architecture"`
		OS   string `json:"os"`
	} `json:"platform"`
}

func digestOf(b []byte) string {
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}

func (s *Source) token(ctx context.Context) (string, error) {
	b, err := s.getBytes(ctx, s.registry()+"/token?service=ghcr.io&scope="+url.QueryEscape("repository:"+Repo+":pull"), nil, 1<<20)
	if err != nil {
		return "", err
	}
	var t struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(b, &t) != nil || t.Token == "" {
		return "", errors.New("die Registry gibt kein Zugriffszeichen aus")
	}
	return t.Token, nil
}

// Origin steht als Datei neben dem Programm und belegt, was wann woraus entnommen wurde.
type Origin struct {
	Version  string    `json:"version"`
	Digest   string    `json:"digest"`
	Platform string    `json:"platform"`
	Program  string    `json:"program_sha256"`
	Tree     string    `json:"tree_sha256"` // Programm und Weboberfläche zusammen
	At       time.Time `json:"at"`
}

// Installed liest die Herkunft eines abgelegten Programms und prüft dessen Prüfsumme.
func Installed(root, version string) (Origin, error) {
	var o Origin
	dir := filepath.Join(root, version)
	b, err := os.ReadFile(filepath.Join(dir, originFile))
	if err != nil {
		return o, err
	}
	if json.Unmarshal(b, &o) != nil || o.Version != version || !digestRe.MatchString(o.Digest) {
		return o, errors.New("die Herkunftsangabe ist unbrauchbar")
	}
	sum, err := fileSHA(filepath.Join(dir, "vaultwarden"))
	if err != nil {
		return o, err
	}
	if sum != o.Program {
		return o, errors.New("das Programm wurde nach dem Ablegen verändert")
	}
	tree, err := treeSHA(dir)
	if err != nil {
		return o, err
	}
	if tree != o.Tree {
		return o, errors.New("die Weboberfläche wurde nach dem Ablegen verändert oder ist unvollständig")
	}
	return o, nil
}

// treeSHA: Prüfwert über Namen und Inhalt aller Dateien des Ordners außer der Herkunftsangabe selbst.
func treeSHA(dir string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || rel == originFile {
			return err
		}
		if !d.Type().IsRegular() {
			return errors.New("im Programmordner liegt ein Link oder eine Sonderdatei")
		}
		sum, err := fileSHA(p)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s  %q\n", sum, filepath.ToSlash(rel))
		return nil
	})
	return hex.EncodeToString(h.Sum(nil)), err
}

func fileSHA(p string) (string, error) {
	f, err := os.Open(p)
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

// Fetch legt root/<version>/{vaultwarden,web-vault} an. Der Ordner erscheint erst, wenn alles geprüft ist. Ist die
// Version schon unverändert da, wird nichts geladen.
func (s *Source) Fetch(ctx context.Context, version, root string) (Origin, error) {
	var none Origin
	if !ValidVersion(version) {
		return none, errors.New("ungültige Version")
	}
	if s.Arch != "amd64" && s.Arch != "arm64" {
		return none, fmt.Errorf("für die Prozessorart %q gibt es kein Programm", s.Arch)
	}
	final := filepath.Join(root, version)
	if o, err := Installed(root, version); err == nil {
		s.logf("Version %s liegt schon geprüft bereit", version)
		return o, nil
	}
	tok, err := s.token(ctx)
	if err != nil {
		return none, err
	}
	auth := map[string]string{"Authorization": "Bearer " + tok}
	base := s.registry() + "/v2/" + Repo
	accept := func(m ...string) map[string]string {
		return map[string]string{"Authorization": auth["Authorization"], "Accept": strings.Join(m, ", ")}
	}
	idx, err := s.getBytes(ctx, base+"/manifests/"+version+"-alpine", accept(mediaIndexOCI, mediaIndexDocker), maxManifest)
	if err != nil {
		return none, fmt.Errorf("Image %s: %w", version, err)
	}
	digest := digestOf(idx)
	s.logf("Image %s: %s", version, digest)
	if err := s.verifyOrigin(ctx, version, digest); err != nil {
		return none, fmt.Errorf("Herkunftsnachweis: %w", err)
	}
	s.logf("Herkunftsnachweis gültig: gebaut von %s, release.yml, Tag %s", Repo, version)

	var index struct {
		Manifests []descriptor `json:"manifests"`
	}
	if json.Unmarshal(idx, &index) != nil {
		return none, errors.New("das Verzeichnis des Images ist nicht lesbar")
	}
	var plat *descriptor
	for i, m := range index.Manifests {
		if m.Platform != nil && m.Platform.OS == "linux" && m.Platform.Arch == s.Arch {
			if plat != nil {
				return none, errors.New("das Image nennt die Prozessorart mehrfach")
			}
			plat = &index.Manifests[i]
		}
	}
	if plat == nil || !digestRe.MatchString(plat.Digest) {
		return none, fmt.Errorf("das Image enthält kein Programm für linux/%s", s.Arch)
	}
	mb, err := s.getBytes(ctx, base+"/manifests/"+plat.Digest, accept(mediaImageOCI, mediaImageDocker), maxManifest)
	if err != nil {
		return none, err
	}
	if digestOf(mb) != plat.Digest {
		return none, errors.New("die Prüfsumme des Manifests stimmt nicht")
	}
	var man struct {
		Layers []descriptor `json:"layers"`
	}
	if json.Unmarshal(mb, &man) != nil || len(man.Layers) == 0 || len(man.Layers) > 64 {
		return none, errors.New("das Manifest des Images ist nicht lesbar")
	}

	if err := openRoot(root); err != nil {
		return none, err
	}
	tmp, err := os.MkdirTemp(root, ".neu-"+version+"-")
	if err != nil {
		return none, err
	}
	defer os.RemoveAll(tmp)
	x := &unpacker{dir: tmp}
	for i, l := range man.Layers {
		if !digestRe.MatchString(l.Digest) || l.Size <= 0 || l.Size > maxLayer {
			return none, errors.New("das Manifest nennt eine unzulässige Schicht")
		}
		if l.MediaType != "application/vnd.oci.image.layer.v1.tar+gzip" && l.MediaType != "application/vnd.docker.image.rootfs.diff.tar.gzip" {
			return none, fmt.Errorf("Schicht %d hat ein unbekanntes Format", i+1)
		}
		f := filepath.Join(tmp, ".schicht")
		if err := s.blob(ctx, base+"/blobs/"+l.Digest, auth, l, f); err != nil {
			return none, fmt.Errorf("Schicht %d: %w", i+1, err)
		}
		if err := x.layer(f); err != nil {
			return none, fmt.Errorf("Schicht %d: %w", i+1, err)
		}
		_ = os.Remove(f)
	}
	s.logf("%d Schichten geprüft und entnommen", len(man.Layers))
	bin := filepath.Join(tmp, "vaultwarden")
	if err := isELF(bin); err != nil {
		return none, err
	}
	if st, err := os.Stat(filepath.Join(tmp, "web-vault", "index.html")); err != nil || !st.Mode().IsRegular() {
		return none, errors.New("im Image fehlt die Weboberfläche")
	}
	sum, err := fileSHA(bin)
	if err != nil {
		return none, err
	}
	tree, err := treeSHA(tmp)
	if err != nil {
		return none, err
	}
	o := Origin{Version: version, Digest: digest, Platform: "linux/" + s.Arch, Program: sum, Tree: tree, At: time.Now().UTC().Truncate(time.Second)}
	b, _ := json.MarshalIndent(o, "", "  ")
	if err := os.WriteFile(filepath.Join(tmp, originFile), b, 0o644); err != nil {
		return none, err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return none, err
	}
	// Ein vorhandener Ordner ist hier unvollständig oder verändert (sonst oben fertig)
	if err := os.RemoveAll(final); err != nil {
		return none, err
	}
	if err := os.Rename(tmp, final); err != nil {
		return none, err
	}
	return o, nil
}

// blob lädt eine Schicht in eine Datei; Länge und Prüfsumme müssen stimmen, bevor jemand sie öffnet.
func (s *Source) blob(ctx context.Context, u string, hdr map[string]string, l descriptor, dest string) error {
	resp, err := s.get(ctx, u, hdr)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, l.Size+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("Übertragung abgebrochen: %w", err)
	}
	if n != l.Size || "sha256:"+hex.EncodeToString(h.Sum(nil)) != l.Digest {
		return errors.New("die Prüfsumme stimmt nicht")
	}
	return nil
}

// openRoot legt den Programmordner an und macht ihn betretbar: Der Dienst startet als eigener Benutzer daraus. Liegt der
// Ordner schon da (der Zwischenspeicher der Prüfschlüssel legt ihn mit 0700 an) oder ist die umask eng, bliebe er sonst zu.
func openRoot(root string) error {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	return os.Chmod(root, 0o755)
}

type unpacker struct {
	dir   string
	bytes int64
	files int
}

// layer entnimmt aus einer Schicht nur /vaultwarden und /web-vault/**. Alles andere im Image wird übergangen. Links,
// Geräte, Löschmarken und Pfade mit „..“ in diesem Bereich brechen ab, statt sie zu deuten.
func (x *unpacker) layer(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return errors.New("das Archiv ist nicht lesbar")
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hd, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return errors.New("das Archiv ist beschädigt")
		}
		raw := strings.TrimPrefix(strings.TrimPrefix(hd.Name, "./"), "/")
		name := path.Clean(raw)
		if strings.Contains(raw, "\\") || strings.ContainsRune(raw, 0) {
			return errors.New("das Archiv enthält einen unzulässigen Pfad")
		}
		for _, part := range strings.Split(raw, "/") {
			if part == ".." {
				return errors.New("das Archiv enthält einen unzulässigen Pfad")
			}
		}
		if name == ".wh.vaultwarden" || name == ".wh.web-vault" {
			return errors.New("das Archiv löscht Teile des Programms")
		}
		if name != "vaultwarden" && name != "web-vault" && !strings.HasPrefix(name, "web-vault/") {
			continue
		}
		if strings.HasPrefix(path.Base(name), ".wh.") {
			return errors.New("das Archiv löscht Teile des Programms")
		}
		dest := filepath.Join(x.dir, filepath.FromSlash(name))
		switch hd.Typeflag {
		case tar.TypeDir:
			if name == "vaultwarden" {
				return errors.New("das Programm ist im Archiv ein Ordner")
			}
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			x.files++
			x.bytes += hd.Size
			if hd.Size < 0 || x.files > maxFiles || x.bytes > maxUnpacked {
				return errors.New("das Archiv ist zu groß")
			}
			mode := os.FileMode(0o644)
			if name == "vaultwarden" {
				mode = 0o755
			}
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, tr)
			if serr := out.Sync(); err == nil {
				err = serr
			}
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return errors.New("das Archiv ließ sich nicht entpacken")
			}
			if err := os.Chmod(dest, mode); err != nil { // unabhängig von der umask des Agenten
				return err
			}
		default:
			return errors.New("das Archiv enthält einen Link oder eine Sonderdatei im Programm")
		}
	}
}

func isELF(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return errors.New("im Image fehlt das Programm")
	}
	defer f.Close()
	b := make([]byte, 4)
	if _, err := io.ReadFull(f, b); err != nil || string(b) != "\x7fELF" {
		return errors.New("das Programm im Image ist keine Linux-Datei")
	}
	return nil
}
