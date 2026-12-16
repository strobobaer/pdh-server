//go:build windows

package main

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Windows-Teil von Ablegen und Entfernen: Ordner von Windows, Kurz-/Langnamen, Explorer und das LESEN der
// Bildschirmschoner-Auswahl. Geschrieben wird hier nichts in die Registrierung (TestNoWindowsSettingsWritten).

var (
	shell32                        = windows.NewLazySystemDLL("shell32.dll")
	procILCreateFromPathW          = shell32.NewProc("ILCreateFromPathW")
	procILFree                     = shell32.NewProc("ILFree")
	procSHOpenFolderAndSelectItems = shell32.NewProc("SHOpenFolderAndSelectItems")
)

// isReparse: der Eintrag ist ein Analysepunkt (Junction, symbolischer Link, Cloud-Platzhalter …).
func isReparse(fi os.FileInfo) bool {
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok {
		return d.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	}
	return false
}

// knownFolder: Ordner von Windows selbst, sonst die Umgebungsvariable.
func knownFolder(id *windows.KNOWNFOLDERID, env string) string {
	if d, err := windows.KnownFolderPath(id, 0); err == nil && d != "" {
		return d
	}
	return os.Getenv(env)
}

// systemDirs: Ordner, in die das Programm nie schreibt und aus denen es sich nie kopiert (IT-Installation).
func systemDirs() []string {
	return []string{
		knownFolder(windows.FOLDERID_ProgramFiles, "ProgramFiles"),
		knownFolder(windows.FOLDERID_ProgramFilesX86, "ProgramFiles(x86)"),
		os.Getenv("ProgramW6432"),
		knownFolder(windows.FOLDERID_Windows, "SystemRoot"),
	}
}

// currentPlan: der Plan für die laufende Datei, verglichen in der Langform (I1). Liegt der Benutzerordner (verbogen,
// auch in Kurzform) in einem Systemordner, gibt es kein Ziel – nie nach C:\Windows oder %ProgramFiles% schreiben.
func currentPlan(exe string) installPlan {
	return planWith(exe, localAppData(), systemDirs(), longPath)
}

// longPath liefert den endgültigen Pfad eines vorhandenen Eintrags (GetFinalPathNameByHandle): 8.3-Kurznamen in
// Langform, Junctions und Links in der Kette aufgelöst, Laufwerksbuchstabe statt Volume-Kennung. Geöffnet wird ohne
// Lese- oder Schreibrecht (nur der Pfad wird erfragt). Fehlt der Eintrag oder hat er keinen Laufwerkspfad, ist das
// ein Fehler – die Aufrufer entscheiden dann verschließend.
func longPath(p string) (string, error) {
	const volumeNameDOS = 0 // VOLUME_NAME_DOS | FILE_NAME_NORMALIZED: Laufwerksbuchstabe, normalisierter Name
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), volumeNameDOS)
	if err != nil {
		return "", err
	}
	if n == 0 || int(n) >= len(buf) {
		return "", errors.New("Pfad nicht lesbar")
	}
	return windows.UTF16ToString(buf[:n]), nil
}

// pathForms: Lang- und 8.3-Kurzname eines vorhandenen Pfads (Windows trägt SCRNSAVE.EXE oft kurz ein).
func pathForms(p string) []string {
	src, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return nil
	}
	var out []string
	buf := make([]uint16, windows.MAX_LONG_PATH)
	if n, err := windows.GetLongPathName(src, &buf[0], uint32(len(buf))); err == nil && n > 0 && int(n) < len(buf) {
		out = append(out, windows.UTF16ToString(buf[:n]))
	}
	if n, err := windows.GetShortPathName(src, &buf[0], uint32(len(buf))); err == nil && n > 0 && int(n) < len(buf) {
		out = append(out, windows.UTF16ToString(buf[:n]))
	}
	return out
}

// ownCandidates: alle Schreibweisen der laufenden und der abgelegten Datei.
func ownCandidates(exe, target string) []string {
	var c []string
	for _, p := range []string{exe, target} {
		if p != "" {
			c = append(c, p)
			c = append(c, pathForms(p)...)
		}
	}
	return c
}

// readSaverSetup liest (nur lesen, nur registry.QUERY_VALUE) die Auswahl des Bildschirmschoners: zuerst die
// Richtlinie (HKCU\Software\Policies\Microsoft\Windows\Control Panel\Desktop), dann die Einstellung des Benutzers
// (HKCU\Control Panel\Desktop). Das Programm ändert davon nie etwas.
func readSaverSetup() saverSetup {
	type values struct {
		exe, active, secure, timeout string
		haveExe                      bool
	}
	read := func(path string) (v values) {
		k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
		if err != nil {
			return v
		}
		defer k.Close()
		get := func(name string) string {
			s, typ, err := k.GetStringValue(name)
			if err != nil {
				return ""
			}
			if typ == registry.EXPAND_SZ {
				if x, err := registry.ExpandString(s); err == nil {
					s = x
				}
			}
			return strings.TrimSpace(s)
		}
		v.exe = get("SCRNSAVE.EXE")
		v.haveExe = v.exe != ""
		v.active, v.secure, v.timeout = get("ScreenSaveActive"), get("ScreenSaverIsSecure"), get("ScreenSaveTimeOut")
		return v
	}
	pol := read(`Software\Policies\Microsoft\Windows\Control Panel\Desktop`)
	usr := read(`Control Panel\Desktop`)
	first := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	s := saverSetup{ByPolicy: pol.haveExe, Selected: first(pol.exe, usr.exe)}
	s.SecureOn = first(pol.secure, usr.secure) == "1"
	s.TimeoutSec, _ = strconv.Atoi(first(pol.timeout, usr.timeout))
	active := first(pol.active, usr.active) != "0"
	exe, _ := os.Executable()
	s.IsUs = active && saverIsUs(s.Selected, ownCandidates(exe, currentPlan(exe).Target))
	return s
}

// showInExplorer öffnet den Ordner im Explorer und markiert die Datei (danach: Rechtsklick → Installieren).
func showInExplorer(path string) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	pidl, _, e := procILCreateFromPathW.Call(uintptr(unsafe.Pointer(p)))
	if pidl == 0 {
		if e == nil || errors.Is(e, windows.ERROR_SUCCESS) {
			e = errors.New("Pfad nicht gefunden")
		}
		return e
	}
	defer procILFree.Call(pidl)
	if r, _, _ := procSHOpenFolderAndSelectItems.Call(pidl, 0, 0, 0); r != 0 {
		return hresult(r)
	}
	return nil
}

// uninstall prüft zuerst mit einer Anmeldung, ob das Gerät von Hand gesperrt ist (dann kein Abmelden, Kopplung
// bleibt), meldet sonst am PDH ab (Fehler nur gemeldet) und löscht eigene Datei, Einstellungen und WebView2-Ordner;
// die Auswahl in Windows wird nur gelesen (StillSelected).
func uninstall(c *client, secret string) uninstallResult {
	root, ok := allowedRoot(localAppData(), systemDirs(), longPath)
	if !ok {
		return uninstallResult{Err: errors.New("Benutzerordner liegt in einem Systemordner oder ist nicht lesbar – nichts gelöscht")}
	}
	exe, _ := os.Executable()
	if l, err := longPath(exe); err == nil {
		exe = l
	}
	e := uninstallEnv{
		root:     root,
		exe:      exe,
		selected: func() string { return readSaverSetup().Selected },
		forms:    pathForms,
		retry:    10 * time.Second,
	}
	if c != nil && secret != "" {
		e.login = func() error {
			ctx, cancel := context.WithTimeout(context.Background(), clientTimeout)
			defer cancel()
			_, err := c.login(ctx, secret, osInfo())
			return err
		}
		e.logout = func() error {
			ctx, cancel := context.WithTimeout(context.Background(), clientTimeout)
			defer cancel()
			return c.logout(ctx, secret)
		}
	}
	return uninstallWith(e)
}
