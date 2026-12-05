//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Prüfung der Signatur (Authenticode) über WinVerifyTrust und Halten von Dateien für das Selbst-Update. Hier wird nur
// gelesen und geprüft: kein Zertifikat angelegt, keine Zertifikatsspeicher geöffnet oder geändert, kein Programm
// gestartet. Umbenannt wird nur die eigene, gehaltene Datei (moveTo).

var (
	wintrust                         = windows.NewLazySystemDLL("wintrust.dll")
	procWTHelperProvDataFromState    = wintrust.NewProc("WTHelperProvDataFromStateData")
	procWTHelperGetProvSignerFromChn = wintrust.NewProc("WTHelperGetProvSignerFromChain")
	procWTHelperGetProvCertFromChain = wintrust.NewProc("WTHelperGetProvCertFromChain")
)

var (
	// revocationOnline: Widerruf online prüfen, wenn möglich (Tests: nur aus dem Zwischenspeicher, keine Verbindung
	// nach außen).
	revocationOnline = true
	// trustTimeout: längste Prüfung einer Datei (Widerruf online); beim Laden wie vor dem Tausch – beides läuft im
	// Hintergrund der laufenden Anzeige.
	trustTimeout = 60 * time.Second
)

var errTrustTimeout = errors.New("Prüfung der Signatur dauert zu lange")

// holdFile öffnet path so, dass andere die Datei nur noch lesen können: weder schreiben noch umbenennen noch
// löschen, solange sie gehalten wird (Freigabe nur FILE_SHARE_READ). forMove: dieses Handle darf sie selbst
// umbenennen (DELETE). Verknüpfungen werden nicht verfolgt (FILE_FLAG_OPEN_REPARSE_POINT) und abgelehnt, ebenso eine
// Datei mit einem weiteren Namen (fremde harte Verknüpfung): eine bereitgelegte Datei hat genau einen.
func holdFile(path string, forMove bool) (*heldFile, error) {
	access := uint32(windows.GENERIC_READ)
	if forMove {
		access |= windows.DELETE
	}
	return openNoLink(path, access, windows.FILE_SHARE_READ, true)
}

// openForCheck öffnet path nur zum Lesen für die Prüfung der Signatur. Löschen bleibt erlaubt: endet eine Prüfung
// erst nach ihrem Zeitlimit, kann die geprüfte Datei trotzdem verworfen werden (sie war dann ungültig). Gegen
// Verändern während der Prüfung schützt der äußere Halt (holdFile in stageUpdate bzw. applyStaged).
func openForCheck(path string) (*heldFile, error) {
	return openNoLink(path, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, false)
}

// openNoLink öffnet eine vorhandene gewöhnliche Datei, ohne Verknüpfungen zu folgen. single: nur mit genau einem
// Namen (keine weitere harte Verknüpfung).
func openNoLink(path string, access, share uint32, single bool) (*heldFile, error) {
	h, info, err := openInfo(path, access, share)
	if err != nil {
		return nil, err
	}
	if single && info.NumberOfLinks != 1 {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("%s hat weitere harte Verknüpfungen", path)
	}
	return &heldFile{f: os.NewFile(uintptr(h), path), path: path}, nil
}

// openInfo öffnet path ohne Verknüpfungen zu folgen und liefert Handle und Dateiangaben; nur gewöhnliche Dateien.
func openInfo(path string, access, share uint32) (windows.Handle, windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, info, err
	}
	var h windows.Handle
	for i := 0; ; i++ { // ein Virenscanner kann die frische Datei kurz zum Schreiben offen haben
		h, err = windows.CreateFile(p, access, share, nil, windows.OPEN_EXISTING,
			windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err == nil || !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || i >= 10 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err != nil {
		return 0, info, err
	}
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		windows.CloseHandle(h)
		return 0, info, err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		windows.CloseHandle(h)
		return 0, info, fmt.Errorf("%s ist keine gewöhnliche Datei", path)
	}
	return h, info, nil
}

// singleName: path ist eine gewöhnliche Datei mit genau einem Namen (keine fremde harte Verknüpfung).
func singleName(path string) error {
	h, info, err := openInfo(path, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	if err != nil {
		return err
	}
	windows.CloseHandle(h)
	if info.NumberOfLinks != 1 {
		return fmt.Errorf("%s hat weitere harte Verknüpfungen", path)
	}
	return nil
}

// linkAside legt alt als zweiten Namen (harte Verknüpfung) der eigenen Datei target an, bevor diese ersetzt wird: so
// ist der Zielname nicht der letzte Name einer laufenden Programmdatei, und das Umbenennen mit Ersetzen tauscht sie in
// einem Schritt aus – am Ziel liegt in jedem Augenblick eine vollständige Datei (alt oder neu). Nur, wenn target eine
// gewöhnliche Datei mit genau einem Namen ist (keine fremde harte Verknüpfung, kein Reparse-Punkt), und nur, wenn alt
// danach wirklich dieselbe Datei ist. errNoHardLinks: das Dateisystem kann es nicht.
func linkAside(target, alt string) error {
	th, ti, err := openInfo(target, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(th) // gehalten bis nach der Prüfung: dieselbe Datei wie beim Anlegen
	if ti.NumberOfLinks != 1 {
		return fmt.Errorf("%s hat weitere harte Verknüpfungen", target)
	}
	a, err := windows.UTF16PtrFromString(alt)
	if err != nil {
		return err
	}
	b, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	if err := windows.CreateHardLink(a, b, 0); err != nil {
		if errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
			return errNoHardLinks
		}
		return err
	}
	ah, ai, err := openInfo(alt, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	if err == nil {
		windows.CloseHandle(ah)
		if ai.VolumeSerialNumber != ti.VolumeSerialNumber || ai.FileIndexHigh != ti.FileIndexHigh ||
			ai.FileIndexLow != ti.FileIndexLow || ai.NumberOfLinks != 2 {
			err = fmt.Errorf("%s ist nicht die eigene Datei", alt)
		}
	}
	if err != nil {
		_ = removeOwnFile(alt)
		return err
	}
	return nil
}

// moveTo benennt die gehaltene Datei über ihr eigenes Handle um (SetFileInformationByHandle, FileRenameInfo): es
// wird genau die geprüfte Datei eingesetzt, auch wenn jemand den Namen inzwischen anders belegen wollte.
func (h *heldFile) moveTo(target string, replace bool) error {
	name, err := windows.UTF16FromString(target)
	if err != nil {
		return err
	}
	type renameInfo struct { // FILE_RENAME_INFO
		Flags uint32 // ReplaceIfExists
		Root  windows.Handle
		Len   uint32
		Name  [1]uint16
	}
	size := unsafe.Offsetof(renameInfo{}.Name) + uintptr(len(name))*2
	if s := unsafe.Sizeof(renameInfo{}); size < s {
		size = s
	}
	buf := make([]uint64, (size+7)/8) // 8-Byte-ausgerichtet wie die Struktur
	ri := (*renameInfo)(unsafe.Pointer(&buf[0]))
	if replace {
		ri.Flags = 1
	}
	ri.Len = uint32(len(name)-1) * 2 // ohne abschließende Null
	copy(unsafe.Slice(&ri.Name[0], len(name)), name)
	err = windows.SetFileInformationByHandle(windows.Handle(h.f.Fd()), windows.FileRenameInfo,
		(*byte)(unsafe.Pointer(&buf[0])), uint32(size))
	runtime.KeepAlive(buf)
	return err
}

// signedBy prüft die Authenticode-Signatur von path mit WinVerifyTrust (WINTRUST_ACTION_GENERIC_VERIFY_V2, keine
// Oberfläche) und liefert den Fingerabdruck des Unterzeichners (SHA-256 über dessen Zertifikat, Hex groß). Der
// Widerruf wird online geprüft, wenn möglich; meldet Windows ihn als „nicht prüfbar“ (offline, unbekannt), gilt die
// Signatur ohne Widerruf – ein zurückgezogenes Zertifikat, eine ungültige Kette, eine veränderte Datei, ein
// Zeitlimit oder jeder andere Fehler nie.
func signedBy(path string) (thumbprint string, err error) {
	h, err := openForCheck(path)
	if err != nil {
		return "", err
	}
	return trustWithin(h, path, revocationOnline, trustTimeout)
}

// verifySameSigner: nur, wenn own UND candidate gültig signiert sind und denselben Unterzeichner haben. Eine
// unsignierte eigene Datei (Entwicklerbau) lässt nie ein Update zu.
func verifySameSigner(own, candidate string) error {
	o, err := signedBy(own)
	if err != nil {
		return fmt.Errorf("eigene Programmdatei: %w", err)
	}
	c, err := signedBy(candidate)
	if err != nil {
		return candidateTrustErr(err)
	}
	if o != c {
		return final(errors.New("neue Programmdatei von einem anderen Zertifikat signiert"))
	}
	return nil
}

// candidateTrustErr: Fehler der Signaturprüfung an der NEUEN Datei. Endgültig (vermerkt) nur, was an der Datei selbst
// liegt – keine Signatur, verändert, zurückgezogen, ausdrücklich gesperrt; Zeitlimit, Kette gerade nicht aufbaubar,
// Lesefehler bleiben vorübergehend (N1).
func candidateTrustErr(err error) error {
	err = fmt.Errorf("neue Programmdatei: %w", err)
	if finalTrust(err) {
		return final(err)
	}
	return err
}

// verifyHeldSigner ist verifySameSigner vor dem Tausch: die neue Datei wird über ihr gehaltenes Handle geprüft
// (dasselbe, das sie danach umbenennt), der Widerruf wieder online, wenn möglich – der Tausch läuft nach der
// Anmeldung im Hintergrund der Anzeige, nie vor dem ersten Fenster.
func verifyHeldSigner(own string, cand *heldFile) error {
	oh, err := openForCheck(own)
	if err != nil {
		return fmt.Errorf("eigene Programmdatei: %w", err)
	}
	o, err := trustWithin(oh, own, revocationOnline, trustTimeout)
	if err != nil {
		return fmt.Errorf("eigene Programmdatei: %w", err)
	}
	// eigenes Duplikat des Handles für die Prüfung: endet sie erst nach dem Zeitlimit, schließt sie nur ihr eigenes
	cur := windows.CurrentProcess()
	var dup windows.Handle
	if err := windows.DuplicateHandle(cur, windows.Handle(cand.f.Fd()), cur, &dup, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
		return err
	}
	c, err := trustWithin(&heldFile{f: os.NewFile(uintptr(dup), cand.path), path: cand.path}, cand.path, revocationOnline, trustTimeout)
	if err != nil {
		return candidateTrustErr(err)
	}
	if o != c {
		return final(errors.New("neue Programmdatei von einem anderen Zertifikat signiert"))
	}
	return nil
}

// trustWithin führt trustOf im Hintergrund aus und gibt nach timeout auf (verschließend: kein Ergebnis = ungültig).
// Das Handle gehört danach der Prüfung, sie schließt es selbst.
func trustWithin(h *heldFile, path string, online bool, timeout time.Duration) (string, error) {
	type result struct {
		thumb string
		err   error
	}
	ch := make(chan result, 1)
	go func() {
		defer h.Close()
		t, err := trustOf(windows.Handle(h.f.Fd()), path, online)
		ch <- result{t, err}
	}()
	select {
	case r := <-ch:
		return r.thumb, r.err
	case <-time.After(timeout):
		return "", errTrustTimeout
	}
}

// revocationUnknown: Windows konnte den Widerruf nicht prüfen (offline, keine Angabe) – nicht „zurückgezogen“.
// CERT_E_REVOCATION_FAILURE ist der Sammelcode, mit dem WinVerifyTrust einen nicht erreichbaren Sperrlisten-Dienst
// meldet; CRYPT_E_REVOKED und CERT_E_REVOKED sind nie „unbekannt“.
func revocationUnknown(err error) bool {
	var e syscall.Errno
	if !errors.As(err, &e) {
		return false
	}
	switch uint32(e) {
	case uint32(windows.CRYPT_E_REVOCATION_OFFLINE), uint32(windows.CERT_E_REVOCATION_FAILURE),
		uint32(windows.CRYPT_E_NO_REVOCATION_CHECK):
		return true
	}
	return false
}

// trustError ordnet das Ergebnis von WinVerifyTrust einem Fehler zu.
func trustError(err error) error {
	var e syscall.Errno
	if !errors.As(err, &e) {
		return err
	}
	switch uint32(e) {
	case uint32(windows.TRUST_E_NOSIGNATURE), uint32(windows.TRUST_E_SUBJECT_FORM_UNKNOWN):
		return errNotSigned
	case uint32(windows.TRUST_E_PROVIDER_UNKNOWN):
		// Prüfmodul auf diesem PC nicht registriert – Zustand des PCs, nicht der Datei (nie endgültig, K-N2-1)
		return errTrustProvider
	case uint32(windows.CRYPT_E_REVOKED), uint32(windows.CERT_E_REVOKED):
		return errCertRevoked
	case uint32(windows.TRUST_E_BAD_DIGEST):
		return errBadDigest
	case uint32(windows.TRUST_E_EXPLICIT_DISTRUST):
		return errDistrusted
	}
	return fmt.Errorf("Signatur ungültig (0x%08X)", uint32(e))
}

// trustOf: Widerruf der ganzen Kette (ohne Wurzel); online nur mit online, sonst nur aus dem Zwischenspeicher. Ist
// der Widerruf nicht prüfbar, ein zweiter Lauf ohne Widerruf (Kette und Signatur weiter voll geprüft).
func trustOf(h windows.Handle, path string, online bool) (string, error) {
	thumb, err := verifyTrust(h, path, true, online)
	if err != nil && revocationUnknown(err) {
		logf("Widerruf des Zertifikats nicht prüfbar – Signatur ohne Widerruf geprüft")
		thumb, err = verifyTrust(h, path, false, online)
	}
	if err != nil {
		return "", trustError(err)
	}
	return thumb, nil
}

// verifyTrust: ein Aufruf von WinVerifyTrust über das Handle (die Datei wird nicht erneut über den Pfad geöffnet),
// Fingerabdruck des Unterzeichners aus den Zustandsdaten, danach immer WTD_STATEACTION_CLOSE.
func verifyTrust(h windows.Handle, path string, revoke, online bool) (string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	if _, err := windows.Seek(h, 0, 0); err != nil {
		return "", err
	}
	fi := &windows.WinTrustFileInfo{FilePath: p, File: h}
	fi.Size = uint32(unsafe.Sizeof(*fi))
	d := &windows.WinTrustData{
		UIChoice:                        windows.WTD_UI_NONE,
		UnionChoice:                     windows.WTD_CHOICE_FILE,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(fi),
		StateAction:                     windows.WTD_STATEACTION_VERIFY,
		ProvFlags:                       windows.WTD_DISABLE_MD2_MD4,
		UIContext:                       windows.WTD_UICONTEXT_EXECUTE,
	}
	d.Size = uint32(unsafe.Sizeof(*d))
	if revoke {
		d.RevocationChecks = windows.WTD_REVOKE_WHOLECHAIN
		d.ProvFlags |= windows.WTD_REVOCATION_CHECK_CHAIN_EXCLUDE_ROOT
	} else {
		d.RevocationChecks = windows.WTD_REVOKE_NONE
		d.ProvFlags |= windows.WTD_REVOCATION_CHECK_NONE
	}
	if !online {
		d.ProvFlags |= windows.WTD_CACHE_ONLY_URL_RETRIEVAL
	}
	noUser := windows.HWND(windows.InvalidHandle) // keine Rückfrage an eine Person
	verr := windows.WinVerifyTrustEx(noUser, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, d)
	defer func() {
		d.StateAction = windows.WTD_STATEACTION_CLOSE
		_ = windows.WinVerifyTrustEx(noUser, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, d)
		runtime.KeepAlive(fi)
		runtime.KeepAlive(p)
	}()
	if verr != nil {
		return "", verr
	}
	return signerThumbprint(d.StateData)
}

// signerThumbprint: Zertifikat des ersten Unterzeichners aus den Zustandsdaten von WinVerifyTrust
// (WTHelperProvDataFromStateData → WTHelperGetProvSignerFromChain → WTHelperGetProvCertFromChain, Index 0 =
// Unterzeichner selbst), SHA-256 über dessen DER-Kodierung.
func signerThumbprint(state windows.Handle) (string, error) {
	if state == 0 {
		return "", errors.New("keine Zustandsdaten der Prüfung")
	}
	prov, _, _ := procWTHelperProvDataFromState.Call(uintptr(state))
	if prov == 0 {
		return "", errors.New("Unterzeichner nicht lesbar")
	}
	sgnr, _, _ := procWTHelperGetProvSignerFromChn.Call(prov, 0, 0, 0)
	if sgnr == 0 {
		return "", errors.New("Unterzeichner nicht lesbar")
	}
	pc, _, _ := procWTHelperGetProvCertFromChain.Call(sgnr, 0)
	if pc == 0 {
		return "", errors.New("Zertifikat des Unterzeichners nicht lesbar")
	}
	type provCert struct { // Anfang von CRYPT_PROVIDER_CERT
		Size uint32
		Cert *windows.CertContext
	}
	c := *(**provCert)(unsafe.Pointer(&pc))
	if c.Size < uint32(unsafe.Sizeof(provCert{})) || c.Cert == nil || c.Cert.EncodedCert == nil ||
		c.Cert.Length == 0 || c.Cert.Length > 1<<20 {
		return "", errors.New("Zertifikat des Unterzeichners nicht lesbar")
	}
	sum := sha256.Sum256(unsafe.Slice(c.Cert.EncodedCert, c.Cert.Length))
	return strings.ToUpper(hex.EncodeToString(sum[:])), nil
}
