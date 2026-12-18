package web

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Dateipfade, die eine Person oder ein Fremdsystem angibt (Import-/Export-Dateien,
// Laufwerksbrowser, Dokumentenablage): kein Ausbruch über "..", absolute Pfade oder
// Verknüpfungen aus dem Ordner, in dem die Funktion arbeiten darf.

var errPathOutside = errors.New("Der Pfad liegt außerhalb des erlaubten Bereichs")

var winVolume = regexp.MustCompile(`^[A-Za-z]:([\\/]|$)`)

// resolveExisting löst Verknüpfungen auf: der vorhandene Teil des Pfads wird mit
// EvalSymlinks aufgelöst, der noch nicht vorhandene Rest bleibt unverändert.
func resolveExisting(p string) (string, error) {
	p = filepath.Clean(p)
	rest := ""
	cur := p
	for {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			if rest == "" {
				return real, nil
			}
			return filepath.Join(real, rest), nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", errPathOutside
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// pathInside: liegt p (nach Auflösen aller Verknüpfungen) in root oder ist root selbst?
func pathInside(root, p string) bool {
	rr, err := resolveExisting(root)
	if err != nil {
		return false
	}
	pp, err := resolveExisting(p)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rr, pp)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel))
}

// safeJoin hängt einen von außen kommenden relativen Pfad an root: kein "..", kein absoluter
// Pfad, kein Laufwerksbuchstabe, keine NUL-Zeichen, keine Verknüpfung aus root heraus.
func safeJoin(root, rel string) (string, error) {
	if strings.ContainsRune(rel, 0) || winVolume.MatchString(rel) || strings.HasPrefix(rel, `\\`) {
		return "", errPathOutside
	}
	rel = strings.ReplaceAll(rel, `\`, "/")
	clean := filepath.Clean(filepath.FromSlash("/" + rel))[1:] // "/" davor: ".." kann nicht über die Wurzel hinaus
	full := filepath.Join(root, clean)
	if !pathInside(root, full) {
		return "", errPathOutside
	}
	return full, nil
}

// Unter Windows ist fileDenied wirkungslos (es gibt keine festen Systempfade wie /etc); dort bleibt nur
// die Trennung nach Laufwerken und PDH_FILE_ROOTS_STRICT=1.
//
// fileDenied: Bereiche des Servers, in denen Import- und Exportdateien nie liegen dürfen
// (Systemordner, der PDH-Ordner mit Einstellungsdatei und Programmen, Schlüssel).
// homeKnown: wurde das Heimverzeichnis des Dienstkontos auf einem der beiden Wege gefunden?
func homeKnown() bool {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return true
	}
	u, err := user.Current()
	return err == nil && u.HomeDir != ""
}

func fileDenied(real string) bool {
	if runtime.GOOS == "windows" {
		return false
	}
	deny := []string{"/etc", "/proc", "/sys", "/dev", "/boot", "/root", "/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64",
		"/var/lib", "/var/run", "/run", "/var/spool", "/snap"}
	if wd, err := os.Getwd(); err == nil {
		deny = append(deny, wd)
	}
	if ex, err := os.Executable(); err == nil {
		deny = append(deny, filepath.Dir(ex))
	}
	// das ganze Heimverzeichnis des Dienstkontos (.bashrc, .profile, .ssh, .config ...), sofern es
	// nicht selbst ein eingerichtetes Laufwerk ist (das wird vorher erlaubt)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		deny = append(deny, home)
	}
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		deny = append(deny, u.HomeDir)
	}
	if len(deny) == 0 || !homeKnown() {
		deny = append(deny, "/root", "/home") // Heimverzeichnis nicht ermittelbar: mindestens die üblichen sperren
	}
	for _, d := range deny {
		if d == "" || d == "/" {
			continue
		}
		if dr, err := filepath.EvalSymlinks(d); err == nil {
			d = dr
		}
		if real == d || strings.HasPrefix(real, d+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

// filePathAllowedRoots: die Bereiche, in denen Dateien immer erlaubt sind (Netzlaufwerke
// samt Datenspeicher, Dokumentenablage und Sicherungsordner).
func filePathAllowedRoots() []string {
	r := roles()
	var out []string
	for _, p := range []string{r.Data, r.Documents, r.Backup, driveRoot()} {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// resolveDataPathErr: Pfad einer Import-/Export-Datei.
//   - relativ: im globalen Datenspeicher, ".." und Verknüpfungen dürfen ihn nicht verlassen;
//   - absolut: erlaubt in den eingerichteten Laufwerken; sonst nur außerhalb der Systembereiche
//     (fileDenied); mit PDH_FILE_ROOTS_STRICT=1 ausschließlich in den Laufwerken.
func resolveDataPathErr(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", nil
	}
	if strings.ContainsRune(p, 0) {
		return "", errPathOutside
	}
	if runtime.GOOS != "windows" && (winVolume.MatchString(p) || strings.HasPrefix(p, `\\`)) {
		return "", errPathOutside // Windows-Pfade gibt es auf diesem Server nicht
	}
	r := roles()
	isAbs := filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`)
	if !isAbs {
		if r.Data == "" {
			// ohne Datenspeicher liegt "relativ" im PDH-Ordner (Einstellungsdatei, Programme): nicht erlaubt
			if runtime.GOOS == "windows" {
				return p, nil
			}
			return "", errors.New("Für relative Pfade ist kein Datenspeicher eingerichtet – bitte einen absoluten Pfad auf einem Laufwerk angeben")
		}
		full, err := safeJoin(r.Data, p)
		if err != nil {
			return "", err
		}
		return resolveExisting(full)
	}
	real, err := resolveExisting(p)
	if err != nil {
		return "", errPathOutside
	}
	for _, root := range filePathAllowedRoots() {
		if pathInside(root, real) {
			return real, nil
		}
	}
	if os.Getenv("PDH_FILE_ROOTS_STRICT") == "1" || fileDenied(real) {
		return "", errPathOutside
	}
	return real, nil
}
