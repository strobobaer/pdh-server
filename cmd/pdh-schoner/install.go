package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"pdh/internal/schoner"
)

// Ablegen und Entfernen der eigenen Datei (Einstellungsdialog /c). Entscheidung 2: das Programm schreibt KEINE
// Windows-Einstellungen. Es legt nur seine eigene Datei unter %LOCALAPPDATA%\Programs\PDH ab – die Auswahl trägt
// Windows selbst ein (Explorer: Rechtsklick → Installieren) oder die IT per Richtlinie – und löscht beim Entfernen
// nur, was ihm gehört: diese Datei, den eigenen Einstellungsordner und darin den WebView2-Ordner. Keine Adminrechte,
// nie ein Schreiben nach C:\Windows oder %ProgramFiles%; Verknüpfungen (Junctions, symbolische Links) werden nie
// verfolgt.

// installPlan sagt, wo die eigene Datei liegen soll und ob das Programm sich dorthin kopiert.
type installPlan struct {
	Target    string // %LOCALAPPDATA%\Programs\PDH\pdh-bildschirmschoner.scr ("" ohne Benutzerordner)
	CopySelf  bool   // läuft nicht schon von dort
	ITInstall bool   // läuft aus %ProgramFiles% oder %SystemRoot% → nichts kopieren, kein Selbst-Update
	Source    string // laufende Datei (bereinigt)
	Root      string // %LOCALAPPDATA% (bereinigt)
}

// maxProgramSize: größte Programmdatei, die abgelegt wird.
const maxProgramSize = 256 << 20

// Endungen neben der eigenen Datei: .alt = laufende Datei, die beim Ersetzen oder Entfernen zur Seite gelegt wurde
// (beim nächsten Start gelöscht); .kopie = Zwischendatei beim Ablegen.
const (
	oldSuffix  = ".alt"
	copySuffix = ".kopie"
)

// winClean bereinigt einen Windows-Pfad unabhängig vom Betriebssystem des Tests: "\\?\" bzw. "\??\" entfällt
// ("\\?\UNC\" wird "\\"), "/" wird "\", "." und ".." werden aufgelöst, kein "\" am Ende (außer "C:\"). Relative
// Pfade (auch "C:x") ergeben "" (unbekannt). Groß-/Kleinschreibung bleibt (Laufwerksbuchstabe groß).
func winClean(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "/", `\`)
	switch {
	case len(p) >= 8 && strings.EqualFold(p[:8], `\\?\UNC\`):
		p = `\\` + p[8:]
	case strings.HasPrefix(p, `\\?\`), strings.HasPrefix(p, `\??\`):
		p = p[4:]
	}
	var prefix, rest string
	switch {
	case strings.HasPrefix(p, `\\`):
		prefix, rest = `\\`, strings.TrimLeft(p, `\`)
		if rest == "" {
			return ""
		}
	case len(p) >= 3 && p[1] == ':' && p[2] == '\\' && (p[0]|0x20 >= 'a' && p[0]|0x20 <= 'z'):
		prefix, rest = strings.ToUpper(p[:1])+":", p[2:]
	default:
		return ""
	}
	c := strings.ReplaceAll(path.Clean("/"+strings.ReplaceAll(rest, `\`, "/")), "/", `\`)
	if prefix == `\\` {
		return `\\` + strings.TrimPrefix(c, `\`)
	}
	return prefix + c
}

// normWin: bereinigter Pfad in Kleinbuchstaben (Vergleich wie unter Windows ohne Rücksicht auf die Schreibweise).
func normWin(p string) string { return strings.ToLower(winClean(p)) }

// under: p (normWin) liegt in root (normWin) – nie nur mit gleichem Anfang ("Program Files (x86)").
func under(p, root string) bool {
	root = strings.TrimSuffix(root, `\`)
	return root != "" && p != "" && strings.HasPrefix(p, root+`\`)
}

// ownTarget: der einzige erlaubte Platz der eigenen Datei unter root.
func ownTarget(root string) string {
	r := winClean(root)
	if r == "" {
		return ""
	}
	return strings.TrimSuffix(r, `\`) + `\Programs\PDH\` + schoner.FileName
}

// planInstall entscheidet, ob sich das Programm für den Benutzer ablegt: nur, wenn es nicht schon dort läuft und
// nicht von der IT unter %ProgramFiles% oder %SystemRoot% installiert ist.
func planInstall(exe, localAppData, programFiles, systemRoot string) installPlan {
	p := installPlan{Source: winClean(exe), Root: winClean(localAppData)}
	p.Target = ownTarget(localAppData)
	n := normWin(exe)
	if n == "" {
		return p
	}
	if under(n, normWin(programFiles)) || under(n, normWin(systemRoot)) {
		p.ITInstall = true
		return p
	}
	p.CopySelf = p.Target != "" && n != strings.ToLower(p.Target)
	return p
}

// linkLike: Verknüpfung, Junction oder sonst kein gewöhnlicher Eintrag.
func linkLike(fi os.FileInfo) bool {
	return fi.Mode()&(os.ModeSymlink|os.ModeIrregular|os.ModeDevice|os.ModeNamedPipe|os.ModeSocket) != 0 || isReparse(fi)
}

// realDirs prüft root\parts… Glied für Glied: jedes muss ein echter Ordner sein (keine Verknüpfung); mit create
// werden fehlende Ordner angelegt. Liefert den letzten Ordner.
func realDirs(root string, create bool, parts ...string) (string, error) {
	dir := winClean(root)
	if dir == "" {
		return "", errors.New("kein Benutzerordner")
	}
	for _, part := range parts {
		dir = filepath.Join(dir, part)
		fi, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) && create {
			if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
				return "", err
			}
			fi, err = os.Lstat(dir)
		}
		if err != nil {
			return "", err
		}
		if !fi.IsDir() || linkLike(fi) {
			return "", fmt.Errorf("%s ist kein eigener Ordner (Verknüpfung?)", dir)
		}
	}
	return dir, nil
}

// removeOwnFile löscht eine gewöhnliche Datei; fehlt sie, ist das kein Fehler. Verknüpfungen und Ordner nie.
func removeOwnFile(name string) error {
	fi, err := os.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || linkLike(fi) {
		return fmt.Errorf("%s ist keine gewöhnliche Datei", filepath.Base(name))
	}
	return os.Remove(name)
}

// setAside entfernt die eigene Datei; läuft sie gerade (Windows löscht laufende Programme nicht), wird sie in
// <Datei>.alt umbenannt und beim nächsten Start gelöscht (cleanupLeftovers).
func setAside(name string) error {
	err := removeOwnFile(name)
	if err == nil {
		return nil
	}
	fi, lerr := os.Lstat(name)
	if lerr != nil || !fi.Mode().IsRegular() || linkLike(fi) {
		return err
	}
	if rerr := removeOwnFile(name + oldSuffix); rerr != nil {
		return fmt.Errorf("alte Datei liegt noch und läuft: %v", rerr)
	}
	if rerr := os.Rename(name, name+oldSuffix); rerr != nil {
		return fmt.Errorf("Datei nicht ersetzbar: %v", rerr)
	}
	_ = removeOwnFile(name + oldSuffix) // läuft sie noch, bleibt sie bis zum nächsten Start
	return nil
}

// placeFile legt die laufende Datei für diesen Benutzer unter %LOCALAPPDATA%\Programs\PDH ab: Kopie nur des
// Datenstroms (ohne Zone.Identifier), über eine Zwischendatei; eine vorhandene, gerade laufende Datei wird nicht
// blind überschrieben, sondern zur Seite gelegt (.alt). Sonst nichts – keine Windows-Einstellung.
func placeFile(p installPlan) error {
	switch {
	case p.ITInstall:
		return errors.New("von der IT installiert – nichts abzulegen")
	case !p.CopySelf || p.Source == "":
		return errors.New("nichts abzulegen")
	case p.Target == "" || winClean(p.Target) != ownTarget(p.Root):
		return errors.New("Ziel nicht erlaubt")
	}
	dir, err := realDirs(p.Root, true, "Programs", "PDH")
	if err != nil {
		return err
	}
	target := filepath.Join(dir, schoner.FileName)
	src, err := os.Open(p.Source)
	if err != nil {
		return err
	}
	defer src.Close()
	st, err := src.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > maxProgramSize {
		return errors.New("Programmdatei nicht lesbar")
	}
	tmp := target + copySuffix
	if err := removeOwnFile(tmp); err != nil {
		return err
	}
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	n, werr := io.Copy(out, io.LimitReader(src, maxProgramSize+1))
	if werr == nil && n != st.Size() {
		werr = errors.New("Programmdatei unvollständig kopiert")
	}
	if werr == nil {
		werr = out.Sync()
	}
	if cerr := out.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = setAside(target)
	}
	if werr == nil {
		werr = os.Rename(tmp, target)
	}
	if werr != nil {
		_ = removeOwnFile(tmp)
		return werr
	}
	return nil
}

// cleanupLeftovers löscht beim Start eine zur Seite gelegte alte Datei (.alt) neben der eigenen – nie die laufende.
func cleanupLeftovers(p installPlan) {
	if p.Target == "" {
		return
	}
	dir, err := realDirs(p.Root, false, "Programs", "PDH")
	if err != nil {
		return
	}
	old := filepath.Join(dir, schoner.FileName+oldSuffix)
	if normWin(old) == normWin(p.Source) {
		return
	}
	if err := removeOwnFile(old); err != nil {
		logf("alte Programmdatei bleibt: %v", err)
	}
}

// removeTree löscht einen Ordner samt Inhalt, ohne Verknüpfungen zu folgen: eine Verknüpfung (auch eine Junction)
// wird selbst entfernt, ihr Ziel bleibt unberührt. Liefert den ersten Fehler, löscht aber weiter.
func removeTree(dir string) error {
	fi, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() || linkLike(fi) {
		return os.Remove(dir) // Datei oder Verknüpfung: nur der Eintrag selbst
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var first error
	for _, e := range entries {
		if err := removeTree(filepath.Join(dir, e.Name())); err != nil && first == nil {
			first = err
		}
	}
	if err := os.Remove(dir); err != nil && first == nil {
		first = err
	}
	return first
}

// errLogout: das Abmelden am PDH gelang nicht (nur gemeldet; entfernt wird trotzdem).
var errLogout = errors.New("Abmelden am PDH nicht gelungen")

// uninstallEnv ist alles, was uninstallWith braucht (in Tests ersetzbar).
type uninstallEnv struct {
	root     string                // %LOCALAPPDATA%
	exe      string                // laufende Datei
	logout   func() error          // nil: nicht gekoppelt
	selected func() string         // SCRNSAVE.EXE, nur gelesen (nil: unbekannt)
	forms    func(string) []string // weitere Schreibweisen eines Pfads (8.3-Kurzname), nil: keine
	retry    time.Duration         // so lange wird ein noch belegter Ordner erneut versucht (WebView2 gibt spät frei)
}

// uninstallWith meldet am PDH ab (Fehler nur gemeldet) und löscht die eigene Datei (läuft sie: .alt), den eigenen
// Einstellungsordner %LOCALAPPDATA%\PDH\Bildschirmschoner samt WebView2-Ordner und leere eigene Ordner. Windows-
// Einstellungen bleiben unberührt; stillSelected sagt, ob Windows den PDH-Schoner noch ausgewählt hat.
func uninstallWith(e uninstallEnv) (stillSelected bool, err error) {
	root := winClean(e.root)
	if root == "" {
		return false, errors.New("kein Benutzerordner")
	}
	target := ownTarget(root)
	var cands []string
	for _, p := range []string{target, e.exe} {
		if p == "" {
			continue
		}
		cands = append(cands, p)
		if e.forms != nil {
			cands = append(cands, e.forms(p)...)
		}
	}
	var errs []error
	if e.logout != nil {
		if lerr := e.logout(); lerr != nil {
			errs = append(errs, fmt.Errorf("%w: %v", errLogout, lerr))
		}
	}
	// eigene Datei
	if dir, derr := realDirs(root, false, "Programs", "PDH"); derr == nil {
		own := filepath.Join(dir, schoner.FileName)
		if rerr := removeOwnFile(own + copySuffix); rerr != nil {
			errs = append(errs, rerr)
		}
		if rerr := setAside(own); rerr != nil {
			errs = append(errs, fmt.Errorf("Programmdatei: %v", rerr))
		}
		_ = removeOwnFile(own + oldSuffix)
		_ = os.Remove(dir) // nur wenn leer
	} else if !errors.Is(derr, os.ErrNotExist) {
		errs = append(errs, derr)
	}
	// eigener Einstellungs- und WebView2-Ordner (nie über eine Verknüpfung in %LOCALAPPDATA%\PDH)
	if parent, derr := realDirs(root, false, "PDH"); derr == nil {
		dir := filepath.Join(parent, "Bildschirmschoner")
		deadline := time.Now().Add(e.retry)
		for {
			rerr := removeTree(dir)
			if rerr == nil {
				break
			}
			if time.Now().After(deadline) {
				errs = append(errs, fmt.Errorf("Einstellungsordner: %v", rerr))
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		_ = os.Remove(parent) // %LOCALAPPDATA%\PDH, nur wenn leer
	} else if !errors.Is(derr, os.ErrNotExist) {
		errs = append(errs, derr)
	}
	if e.selected != nil {
		stillSelected = saverIsUs(e.selected(), cands)
	}
	return stillSelected, errors.Join(errs...)
}

// saverIsUs: die Windows-Auswahl (SCRNSAVE.EXE) zeigt auf dieses Programm – gleicher Pfad in irgendeiner
// Schreibweise der Kandidaten (lang, 8.3-kurz, \\?\) oder der eigene Dateiname an anderem Ort (etwa von der IT
// nach System32 gelegt).
func saverIsUs(selected string, candidates []string) bool {
	sel := strings.TrimSpace(selected)
	if sel == "" {
		return false
	}
	n := normWin(sel)
	for _, c := range candidates {
		if n != "" && n == normWin(c) {
			return true
		}
	}
	base := sel[strings.LastIndexAny(sel, `\/`)+1:]
	return strings.EqualFold(base, schoner.FileName)
}
