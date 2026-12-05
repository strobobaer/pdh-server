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

// Endungen neben der eigenen Datei: .alt = zweiter Name (harte Verknüpfung) bzw. beim Entfernen der neue Name der
// laufenden Datei (beim nächsten Start gelöscht); .kopie = Zwischendatei beim Ablegen; im Selbst-Update (update.go)
// .laden = gerade geladene, noch nicht fertig geprüfte Datei (nie eingesetzt), .neu = geprüfte neue Fassung,
// .abgelehnt = Prüfsumme einer beim Einsetzen durchgefallenen Datei.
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
// resolveFunc bringt einen vorhandenen Pfad in seine Langform: 8.3-Kurznamen und Verknüpfungen in der Kette
// aufgelöst (Windows: longPath über GetFinalPathNameByHandle). Tests setzen eigene ein.
type resolveFunc func(string) (string, error)

// asIs: keine Auflösung – Pfade gelten so, wie sie geschrieben sind (nur Tests und planInstall).
func asIs(p string) (string, error) { return p, nil }

// resolved: bereinigte Langform von p; "" wenn p leer, relativ oder nicht auflösbar.
func resolved(p string, resolve resolveFunc) string {
	c := winClean(p)
	if c == "" {
		return ""
	}
	l, err := resolve(c)
	if err != nil {
		return ""
	}
	return winClean(l)
}

// sysForms: die Systemordner in geschriebener und in aufgelöster Form (normWin), leere weggelassen.
func sysForms(dirs []string, resolve resolveFunc) []string {
	var out []string
	for _, d := range dirs {
		for _, f := range []string{winClean(d), resolved(d, resolve)} {
			if n := normWin(f); n != "" {
				out = append(out, n)
			}
		}
	}
	return out
}

// allowedRoot liefert die Langform des Benutzerordners, wenn er in keinem Systemordner liegt – weder in der
// geschriebenen noch in der aufgelösten Form. Verschließend: lässt er sich nicht auflösen, ist er nicht erlaubt.
func allowedRoot(root string, sysDirs []string, resolve resolveFunc) (string, bool) {
	r := resolved(root, resolve)
	if r == "" {
		return "", false
	}
	forms := []string{normWin(r), normWin(root)}
	for _, s := range sysForms(sysDirs, resolve) {
		for _, f := range forms {
			if f != "" && (f == s || under(f, s)) {
				return "", false
			}
		}
	}
	return r, true
}

// planWith entscheidet, ob sich das Programm für den Benutzer ablegt: nur, wenn es nicht schon dort läuft und nicht
// von der IT in einem Systemordner installiert ist. Verglichen wird immer die Langform (I1: Windows startet den
// Schoner oft über den 8.3-Kurzpfad aus SCRNSAVE.EXE). Lässt sich die laufende Datei nicht auflösen, gilt sie wie eine
// IT-Installation ohne Ziel (nichts ablegen, kein Selbst-Update); lässt sich der Benutzerordner nicht auflösen oder
// liegt er in einem Systemordner, gibt es kein Ziel.
func planWith(exe, localAppData string, sysDirs []string, resolve resolveFunc) installPlan {
	src := resolved(exe, resolve)
	if src == "" {
		return installPlan{Source: winClean(exe), ITInstall: true}
	}
	p := installPlan{Source: src}
	if root, ok := allowedRoot(localAppData, sysDirs, resolve); ok {
		p.Root, p.Target = root, ownTarget(root)
	}
	n, raw := normWin(src), normWin(exe)
	for _, s := range sysForms(sysDirs, resolve) {
		if under(n, s) || under(raw, s) {
			p.ITInstall = true
		}
	}
	if p.ITInstall {
		return p
	}
	t := normWin(p.Target)
	p.CopySelf = t != "" && n != t && raw != t
	return p
}

// planInstall: planWith mit den beiden Systemordnern, ohne Auflösung (Pfade wie geschrieben).
func planInstall(exe, localAppData, programFiles, systemRoot string) installPlan {
	return planWith(exe, localAppData, []string{programFiles, systemRoot}, asIs)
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

// renameFile: Umbenennen (in Tests ersetzbar, um ein Scheitern nachzustellen).
var renameFile = os.Rename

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

// replaceOwn setzt tmp als target ein, ohne dass am Ziel eine Lücke bleibt (M6, Bedingung 4): zuerst in einem Schritt
// (Umbenennen ersetzt eine nicht laufende Datei); läuft die alte, bekommt sie vorher einen zweiten Namen .alt (harte
// Verknüpfung), dann ersetzt dasselbe Umbenennen den Zielnamen – am Ziel liegt in jedem Augenblick die alte oder die
// neue Datei, ganz. Die alte .alt wird gelöscht, wenn sie nicht mehr läuft.
func replaceOwn(tmp, target string) error {
	return replaceOwnBy(func(bool) error { return renameFile(tmp, target) }, target)
}

// linkOld legt den zweiten Namen .alt an (in Tests ersetzbar, um ein Dateisystem ohne harte Verknüpfungen oder einen
// Abbruch nachzustellen).
var linkOld = linkAside

// replaceOwnBy ist replaceOwn mit einem eigenen Weg, die neue Datei an target zu setzen (place; replace: eine
// vorhandene Datei am Ziel darf ersetzt werden). Das Selbst-Update setzt so über das Handle ein, mit dem es die neue
// Datei geprüft hat.
//
// Ablauf, wenn die alte Datei läuft: (1) .alt = zweiter Name der alten Datei, (2) neue Datei ersetzt den Zielnamen,
// (3) .alt weg, wenn möglich. Bricht es nach einem Schritt ab, liegt am Ziel weiter eine vollständige Datei. Nur auf
// einem Dateisystem ohne harte Verknüpfungen gilt der alte Weg in zwei Schritten (Ziel → .alt, neue Datei → Ziel);
// bricht er genau dazwischen ab, legt erst der nächste Start der Datei aus dem Download die alte zurück
// (restoreAside über cleanupLeftovers) – Windows selbst startet dann nichts mehr.
func replaceOwnBy(place func(replace bool) error, target string) error {
	old := target + oldSuffix
	fi, err := os.Lstat(target)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return place(true) // es gibt keine alte Datei
	case err != nil:
		return err
	case !fi.Mode().IsRegular() || linkLike(fi):
		return fmt.Errorf("%s ist keine gewöhnliche Datei", filepath.Base(target))
	}
	// ein alter zweiter Name (.alt, auch von einem abgebrochenen Tausch) zuerst weg; danach hat die eigene Datei genau
	// einen Namen – ein weiterer wäre eine fremde harte Verknüpfung: dann kein Tausch
	if err := removeOwnFile(old); err != nil {
		return fmt.Errorf("alte Datei liegt noch und läuft: %v", err)
	}
	if err := singleName(target); err != nil {
		return err
	}
	if place(true) == nil {
		return nil
	}
	lerr := linkOld(target, old)
	switch {
	case lerr == nil:
		if err := place(true); err != nil {
			_ = removeOwnFile(old) // nur der zweite Name; die alte Datei bleibt am Ziel
			return fmt.Errorf("Datei nicht ersetzbar: %v", err)
		}
		_ = removeOwnFile(old) // läuft sie noch, bleibt sie bis zum nächsten Start (cleanupLeftovers)
		return nil
	case !errors.Is(lerr, errNoHardLinks):
		return fmt.Errorf("Datei nicht ersetzbar: %v", lerr)
	}
	if err := renameFile(target, old); err != nil {
		return fmt.Errorf("Datei nicht ersetzbar: %v", err)
	}
	if err := place(false); err != nil {
		if rerr := renameFile(old, target); rerr != nil {
			return fmt.Errorf("neue Datei nicht eingesetzt (%v), alte nicht zurückgelegt: %v", err, rerr)
		}
		return fmt.Errorf("neue Datei nicht eingesetzt: %v", err)
	}
	_ = removeOwnFile(old) // läuft sie noch, bleibt sie bis zum nächsten Start (cleanupLeftovers)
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
		werr = replaceOwn(tmp, target)
	}
	if werr != nil {
		_ = removeOwnFile(tmp)
		return werr
	}
	return nil
}

// cleanupLeftovers löscht beim Start eine zur Seite gelegte alte Datei (.alt) neben der eigenen – nie die laufende –
// und den Rest eines abgebrochenen Ladens (.laden, nie eingesetzt). Ist ein Tausch auf einem Dateisystem ohne harte
// Verknüpfungen mittendrin abgebrochen (eigene Datei fehlt, .alt und .neu bzw. .kopie liegen da), legt es die alte
// Datei zurück, statt sie zu löschen (restoreAside). Nur Dateioperationen, keine Prüfung: der Start wartet nicht.
func cleanupLeftovers(p installPlan) {
	if p.Target == "" {
		return
	}
	dir, err := realDirs(p.Root, false, "Programs", "PDH")
	if err != nil {
		return
	}
	own := filepath.Join(dir, schoner.FileName)
	old := own + oldSuffix
	if normWin(old) == normWin(p.Source) {
		return
	}
	if err := removeOwnFile(own + loadSuffix); err != nil {
		logf("Rest eines abgebrochenen Updates bleibt: %v", err)
	}
	if restored, err := restoreAside(own); err != nil || restored {
		if err != nil {
			logf("%v", err)
		}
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
	root     string                // %LOCALAPPDATA% (Langform)
	exe      string                // laufende Datei
	login    func() error          // Prüfung vor dem Abmelden: errLocked = von Hand gesperrt (nil: nicht gekoppelt)
	logout   func() error          // nil: nicht gekoppelt
	selected func() string         // SCRNSAVE.EXE, nur gelesen (nil: unbekannt)
	forms    func(string) []string // weitere Schreibweisen eines Pfads (8.3-Kurzname), nil: keine
	retry    time.Duration         // so lange wird ein noch belegter Ordner erneut versucht (WebView2 gibt spät frei)
}

// uninstallResult: Ergebnis des Entfernens, je Fall ein Feld (die Meldung baut removedText daraus).
type uninstallResult struct {
	StillSelected bool  // Windows hat den PDH-Schoner noch ausgewählt (nur gelesen)
	Locked        bool  // von Hand gesperrt: nicht abgemeldet, Kopplung (schoner.json) bleibt gespeichert (Ruling I3)
	LogoutErr     error // Abmelden gescheitert (errLogout; nur gemeldet, entfernt wurde trotzdem)
	Err           error // was sich nicht entfernen ließ
}

// uninstallWith löscht die eigene Datei (läuft sie: .alt) und die eigenen WebView2-Ordner. Vorher prüft es mit einer
// Anmeldung, ob das Gerät von Hand gesperrt ist (I2, Ruling I3): dann wird NICHT abgemeldet und die Kopplung samt
// Einstellungsordner bleibt – sonst käme der PC beim nächsten Koppeln als neues Gerät an der Sperre vorbei. Sonst
// meldet es ab (Fehler nur gemeldet) und löscht den ganzen Einstellungsordner %LOCALAPPDATA%\PDH\Bildschirmschoner
// sowie leere eigene Ordner. Ist das PDH nicht erreichbar, lässt sich die Sperre nicht klären: dann wird entfernt wie
// bei einem nicht gesperrten Gerät (bekannte Grenze; der Server lehnt das Abmelden eines gesperrten Geräts ohnehin
// ab). Windows-Einstellungen bleiben unberührt.
func uninstallWith(e uninstallEnv) (res uninstallResult) {
	root := winClean(e.root)
	if root == "" {
		res.Err = errors.New("kein Benutzerordner")
		return res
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
	if e.login != nil && errors.Is(e.login(), errLocked) {
		res.Locked = true // nicht abmelden, Kopplung behalten
	}
	if !res.Locked && e.logout != nil {
		switch lerr := e.logout(); {
		case errors.Is(lerr, errLocked):
			res.Locked = true // der Server lehnt das Abmelden eines gesperrten Geräts ab: Kopplung behalten
		case lerr != nil:
			res.LogoutErr = fmt.Errorf("%w: %v", errLogout, lerr)
		}
	}
	// eigene Datei
	if dir, derr := realDirs(root, false, "Programs", "PDH"); derr == nil {
		own := filepath.Join(dir, schoner.FileName)
		for _, rest := range []string{copySuffix, newSuffix, loadSuffix, rejectSuffix, deferSuffix} {
			if rerr := removeOwnFile(own + rest); rerr != nil {
				errs = append(errs, rerr)
			}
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
	if res.Locked {
		// gesperrt: nur die WebView2-Ordner; Einstellungsordner und Kopplung bleiben
		if dir, derr := realDirs(root, false, "PDH", "Bildschirmschoner"); derr == nil {
			for _, f := range profileFolders {
				if rerr := removeTreeRetry(filepath.Join(dir, f), e.retry); rerr != nil {
					errs = append(errs, fmt.Errorf("WebView2-Ordner: %v", rerr))
				}
			}
		} else if !errors.Is(derr, os.ErrNotExist) {
			errs = append(errs, derr)
		}
	} else if parent, derr := realDirs(root, false, "PDH"); derr == nil {
		if rerr := removeTreeRetry(filepath.Join(parent, "Bildschirmschoner"), e.retry); rerr != nil {
			errs = append(errs, fmt.Errorf("Einstellungsordner: %v", rerr))
		}
		_ = os.Remove(parent) // %LOCALAPPDATA%\PDH, nur wenn leer
	} else if !errors.Is(derr, os.ErrNotExist) {
		errs = append(errs, derr)
	}
	if e.selected != nil {
		res.StillSelected = saverIsUs(e.selected(), cands)
	}
	res.Err = errors.Join(errs...)
	return res
}

// removeTreeRetry: removeTree, solange retry dauert erneut (WebView2 gibt den Profilordner spät frei).
func removeTreeRetry(dir string, retry time.Duration) error {
	deadline := time.Now().Add(retry)
	for {
		err := removeTree(dir)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(250 * time.Millisecond)
	}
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
