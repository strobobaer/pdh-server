package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/pe"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"pdh/internal/schoner"
)

// Selbst-Update (Entscheidung 1): Die Firma signiert die Programmdatei mit ihrem Zertifikat und lädt sie im PDH hoch;
// der PC holt sie nach der Anmeldung in /s im Hintergrund (nur vom gekoppelten PDH, über client.program), schreibt
// sie als <Datei>.laden, prüft Größe, SHA-256, Signatur (gleicher Unterzeichner wie die eigene Datei) und Version und
// benennt sie erst danach, über das Handle der Prüfung, in <Datei>.neu um. Eingesetzt wird sie bei einem späteren
// Lauf nach dessen erfolgreicher Anmeldung (applyStaged, im Hintergrund der Anzeige), nach einer zweiten Prüfung
// über dasselbe Handle, das auch umbenennt; wirksam ist sie ab dem Start danach. Kein Selbst-Update bei
// IT-Installation, ohne eigenes Ziel, mit unsignierter eigener Datei (Entwicklerbau), für eine ältere Version oder
// für ein gesperrtes Gerät. Das Programm startet dabei nichts und ändert keine Einstellung.

// maxUpdateSize: größte Programmdatei, die das Selbst-Update lädt.
const maxUpdateSize = 32 << 20

const (
	// newSuffix: geladene und vollständig geprüfte neue Programmdatei, die ein späterer Lauf einsetzt.
	newSuffix = ".neu"
	// loadSuffix: Datei, die gerade geladen und geprüft wird – nie eingesetzt; ein Rest davon wird beim Start gelöscht.
	loadSuffix = ".laden"
	// rejectSuffix: SHA-256 der zuletzt endgültig durchgefallenen Datei (dieselbe Datei wird nicht neu geladen).
	rejectSuffix = ".abgelehnt"
	// deferSuffix: Wartezeit nach einem vorübergehenden Fehler – „<sha256> <unix-zeit> <anzahl>“; dieselbe Datei wird
	// erst nach Ablauf wieder geladen (nie endgültig, siehe deferredUntil).
	deferSuffix = ".zurueckgestellt"
)

// updateNow ist die Uhr der Wartezeiten (in Tests ersetzbar).
var updateNow = time.Now

var (
	errNotSigned   = errors.New("nicht signiert")
	errOwnNotSign  = errors.New("eigene Programmdatei nicht signiert – kein Selbst-Update")
	errCertRevoked = errors.New("Zertifikat zurückgezogen")
	errBadDigest   = errors.New("Datei nach dem Signieren verändert")
	errDistrusted  = errors.New("Zertifikat ausdrücklich gesperrt")
	// errTrustProvider: Windows kennt das Prüfmodul für Signaturen nicht (Zustand des PCs, nie endgültig)
	errTrustProvider = errors.New("Prüfmodul für Signaturen auf diesem PC nicht verfügbar")
	errNoHardLinks   = errors.New("Dateisystem ohne harte Verknüpfungen")
	errRejected      = errors.New("diese Programmdatei ist schon einmal durchgefallen – nicht neu geladen")
	errDeferred      = errors.New("nach einem Fehler zurückgestellt")
)

// parseVersion liest x.y.z (genau drei Teile aus 1–9 Ziffern).
func parseVersion(s string) ([3]int, bool) {
	var v [3]int
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		if p == "" || len(p) > 9 || strings.Trim(p, "0123456789") != "" {
			return v, false
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

// compareVersions vergleicht x.y.z numerisch (-1, 0, 1). Eine ungültige Version liegt unter jeder gültigen; zwei
// ungültige gelten als gleich.
func compareVersions(a, b string) int {
	va, oka := parseVersion(a)
	vb, okb := parseVersion(b)
	switch {
	case !oka && !okb:
		return 0
	case !oka:
		return -1
	case !okb:
		return 1
	}
	for i := range va {
		switch {
		case va[i] < vb[i]:
			return -1
		case va[i] > vb[i]:
			return 1
		}
	}
	return 0
}

// parseSHA: SHA-256 als 64 Hex-Zeichen (Groß- oder Kleinschreibung).
func parseSHA(s string) ([]byte, bool) {
	if len(s) != 2*sha256.Size {
		return nil, false
	}
	b, err := hex.DecodeString(s)
	return b, err == nil
}

// decideUpdate: holen nur, wenn das Angebot neuer und signiert ist, die eigene Datei signiert ist, keine
// IT-Installation vorliegt und Größe (1 B bis 32 MB) und Prüfsumme lesbar sind. Verschließend: im Zweifel nicht.
func decideUpdate(own string, offer *schoner.ProgramInfo, ownSigned, itInstall bool) (fetch bool) {
	if offer == nil || itInstall || !ownSigned || !offer.Signed {
		return false
	}
	if offer.Size <= 0 || offer.Size > maxUpdateSize {
		return false
	}
	if _, ok := parseSHA(offer.SHA256); !ok {
		return false
	}
	if _, ok := parseVersion(own); !ok {
		return false
	}
	if _, ok := parseVersion(offer.Version); !ok {
		return false
	}
	return compareVersions(offer.Version, own) > 0
}

// candidateVersionOK: die Version in der neuen Datei (got) muss gültig sein, zum Angebot passen (want, leer = nicht
// prüfen) und neuer sein als own – eine Rückstufung wird nie eingesetzt, auch nicht signiert.
func candidateVersionOK(got, want, own string) error {
	if _, ok := parseVersion(got); !ok {
		return final(errors.New("Version der neuen Programmdatei nicht lesbar"))
	}
	if want != "" && compareVersions(got, want) != 0 {
		return final(fmt.Errorf("Programmdatei hat Version %s, angeboten war %s", got, want))
	}
	if compareVersions(got, own) <= 0 {
		return final(fmt.Errorf("Version %s ist nicht neuer als %s – keine Rückstufung", got, own))
	}
	return nil
}

// finalError kennzeichnet einen endgültigen Befund an der neuen Datei selbst (N1): keine oder ungültige Signatur,
// anderes Zertifikat, zurückgezogen, Version nicht höher bzw. nicht passend, Prüfsumme anders als vom Server
// angegeben. Nur ein solcher Befund wird als „abgelehnt“ vermerkt; alles andere (Zeitlimit, eigene Datei nicht
// lesbar, Kette gerade nicht aufbaubar, Abbruch …) gilt als vorübergehend – die Datei wird verworfen, der nächste
// Lauf versucht es neu.
type finalError struct{ err error }

func (e finalError) Error() string { return e.err.Error() }
func (e finalError) Unwrap() error { return e.err }

// final kennzeichnet err als endgültigen Befund an der neuen Datei (nil bleibt nil).
func final(err error) error {
	if err == nil {
		return nil
	}
	return finalError{err}
}

// isFinal: err enthält einen endgültigen Befund an der neuen Datei.
func isFinal(err error) bool {
	var f finalError
	return errors.As(err, &f)
}

// finalTrust: das Ergebnis der Signaturprüfung der NEUEN Datei ist endgültig – sie trägt keine oder eine ungültige
// Signatur (verändert) oder ihr Zertifikat ist zurückgezogen. Eine Kette, die sich gerade nicht aufbauen lässt, ein
// Zeitlimit oder ein Lesefehler nicht.
func finalTrust(err error) bool {
	return errors.Is(err, errNotSigned) || errors.Is(err, errBadDigest) || errors.Is(err, errCertRevoked) ||
		errors.Is(err, errDistrusted)
}

// peFileVersion liest die Dateiversion (x.y.z aus VS_FIXEDFILEINFO) aus dem Ressourcenteil einer Programmdatei.
func peFileVersion(r io.ReaderAt, size int64) (string, error) {
	if size <= 0 || size > maxProgramSize {
		return "", errors.New("keine Programmdatei")
	}
	f, err := pe.NewFile(io.NewSectionReader(r, 0, size))
	if err != nil {
		return "", errors.New("keine Programmdatei")
	}
	defer f.Close()
	sec := f.Section(".rsrc")
	if sec == nil || sec.Size == 0 || sec.Size > 16<<20 {
		return "", errors.New("keine Versionsangabe")
	}
	data, err := io.ReadAll(io.LimitReader(sec.Open(), int64(sec.Size)))
	if err != nil {
		return "", errors.New("keine Versionsangabe")
	}
	key := utf16le("VS_VERSION_INFO\x00")
	for off := 0; ; {
		i := bytes.Index(data[off:], key)
		if i < 0 {
			return "", errors.New("keine Versionsangabe")
		}
		pos := off + i
		off = pos + 2
		start := pos - 6 // wLength, wValueLength, wType vor dem Schlüssel
		if start < 0 {
			continue
		}
		v := pos + len(key)
		v += (4 - (v-start)%4) % 4 // Wert beginnt auf einer 32-Bit-Grenze
		if v+16 > len(data) || binary.LittleEndian.Uint32(data[v:]) != 0xFEEF04BD {
			continue
		}
		ms, ls := binary.LittleEndian.Uint32(data[v+8:]), binary.LittleEndian.Uint32(data[v+12:])
		return fmt.Sprintf("%d.%d.%d", ms>>16, ms&0xFFFF, ls>>16), nil
	}
}

func utf16le(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2*i:], c)
	}
	return b
}

// heldFile ist eine geöffnete Datei, die andere nur lesen dürfen (Windows: weder schreiben noch umbenennen noch
// löschen), solange sie gehalten wird. Mit forMove darf nur dieses Handle sie umbenennen (moveTo).
type heldFile struct {
	f    *os.File
	path string
}

func (h *heldFile) Close() error { return h.f.Close() }

// moveHeld setzt die gehaltene Datei an target (in Tests ersetzbar, um ein Scheitern nachzustellen).
var moveHeld = func(h *heldFile, target string, replace bool) error { return h.moveTo(target, replace) }

// hashHeld: SHA-256 über den Inhalt, gelesen über das gehaltene Handle.
func hashHeld(h *heldFile) ([]byte, error) {
	st, err := h.f.Stat()
	if err != nil {
		return nil, err
	}
	s := sha256.New()
	if _, err := io.Copy(s, io.NewSectionReader(h.f, 0, st.Size())); err != nil {
		return nil, err
	}
	return s.Sum(nil), nil
}

// stageUpdate schreibt die geladene Datei als <exe>.laden, prüft Größe und SHA-256 und ruft verify an der fertig
// geschriebenen Datei. Während verify läuft, hält es die Datei so, dass niemand sie verändern, umbenennen oder löschen
// kann, und prüft vorher über dieses Handle noch einmal die Prüfsumme (die geprüfte Datei ist die geschriebene). Erst
// nach bestandener Prüfung benennt es sie über dasselbe Handle in <exe>.neu um: endet das Programm mittendrin (Maus
// bewegt, Absturz, Strom weg), bleibt höchstens eine .laden zurück, die nie eingesetzt und beim Start gelöscht wird.
// Bei jedem Fehler bleibt keine .laden zurück.
func stageUpdate(exe string, data io.Reader, wantSHA string, size int64, verify func(path string) error) (err error) {
	want, ok := parseSHA(wantSHA)
	switch {
	case !ok:
		return errors.New("Prüfsumme des Angebots unlesbar")
	case size <= 0 || size > maxUpdateSize:
		return errTooBig
	case exe == "":
		return errors.New("kein Ziel")
	}
	load := exe + loadSuffix
	if err := removeOwnFile(load); err != nil {
		return err
	}
	out, err := os.OpenFile(load, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = removeOwnFile(load)
		}
	}()
	s := sha256.New()
	n, werr := io.Copy(io.MultiWriter(out, s), io.LimitReader(data, size+1))
	switch {
	case werr != nil: // Laden (oder Schreiben) mitten im Strom abgebrochen
	case n != size:
		werr = loaded(fmt.Errorf("Programmdatei hat %d statt %d Bytes", n, size))
	case !bytes.Equal(s.Sum(nil), want):
		// vollständig geladen, aber nicht die angebotene Datei: ein Fehler der Übertragung, nicht der angebotenen
		// Datei – nie endgültig (W-N2-1), nur zurückgestellt
		werr = loaded(errors.New("Prüfsumme der geladenen Programmdatei passt nicht zum Angebot"))
	default:
		if werr = out.Sync(); werr != nil {
			werr = loaded(werr)
		}
	}
	if cerr := out.Close(); werr == nil && cerr != nil {
		werr = loaded(cerr)
	}
	if werr != nil {
		return werr
	}
	if err := checkLoaded(exe, load, want, verify); err != nil {
		return loaded(err)
	}
	return nil
}

// checkLoaded ist der Teil von stageUpdate nach vollständigem Laden: Datei halten, Prüfsumme über das Handle, verify,
// Umbenennen in .neu über dasselbe Handle.
func checkLoaded(exe, load string, want []byte, verify func(path string) error) error {
	h, err := holdFile(load, true)
	if err != nil {
		return err
	}
	defer h.Close() // vor dem Löschen der .laden in stageUpdate
	got, err := hashHeld(h)
	if err == nil && !bytes.Equal(got, want) {
		err = errors.New("Programmdatei nach dem Schreiben verändert")
	}
	if err == nil {
		err = verify(load)
	}
	if err == nil {
		err = moveHeld(h, exe+newSuffix, true) // erst jetzt: geprüft bereitgelegt
	}
	return err
}

// loadedError kennzeichnet einen Fehler des Bereitlegens NACH vollständigem Laden (Länge, Prüfsumme, Prüfung der
// Datei): ein neuer Versuch kostet wieder den ganzen Download, deshalb stellt runUpdate dieselbe Datei dann zurück
// (W-N2-2). Ein Abbruch mitten im Strom ist kein loadedError.
type loadedError struct{ err error }

func (e loadedError) Error() string { return e.err.Error() }
func (e loadedError) Unwrap() error { return e.err }

func loaded(err error) error {
	if err == nil {
		return nil
	}
	return loadedError{err}
}

func isLoaded(err error) bool {
	var l loadedError
	return errors.As(err, &l)
}

// regularFile: name ist eine gewöhnliche Datei (keine Verknüpfung, kein Ordner).
func regularFile(name string) bool {
	fi, err := os.Lstat(name)
	return err == nil && fi.Mode().IsRegular() && !linkLike(fi)
}

// restoreAside schließt eine Lücke nach einem Absturz mitten im Tausch auf einem Dateisystem ohne harte
// Verknüpfungen (replaceOwnBy, Weg in zwei Schritten): fehlt die eigene Datei, liegen aber die zur Seite gelegte
// (.alt) und die neue (.neu bzw. beim Ablegen .kopie) noch da, kommt die alte zurück. Liegt nur .alt da (Rest vom
// Entfernen), bleibt sie, wie sie ist.
func restoreAside(exe string) (bool, error) {
	if _, err := os.Lstat(exe); !errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if !regularFile(exe+oldSuffix) || !(regularFile(exe+newSuffix) || regularFile(exe+copySuffix)) {
		return false, nil
	}
	if err := renameFile(exe+oldSuffix, exe); err != nil {
		return false, fmt.Errorf("alte Programmdatei nicht zurückgelegt: %v", err)
	}
	return true, nil
}

// applyStaged setzt eine bereitgelegte neue Programmdatei ein (über replaceOwnBy: am Ziel liegt in jedem Augenblick
// eine vollständige Datei, die laufende darf es sein). Es läuft nach der erfolgreichen Anmeldung im Hintergrund der
// Anzeige, nie vor dem ersten Fenster; wirksam ist die neue Datei ab dem nächsten Start. Vorher wird .neu über
// dasselbe Handle, das sie danach umbenennt, noch einmal geprüft (gleicher Unterzeichner wie exe, neuere Version) –
// zwischen Prüfung und Tausch kann niemand sie ändern. Besteht sie die Prüfung nicht, wird sie gelöscht und ihre
// Prüfsumme gemerkt (.abgelehnt): dieselbe Datei wird nicht wieder geladen und beim nächsten Mal ohne Prüfung
// verworfen. Eine nicht mehr laufende .alt wird weggeräumt; eine .laden nie angefasst.
func applyStaged(exe string) (applied bool, err error) {
	return applyStagedWith(exe, checkStaged)
}

// checkStaged: Prüfung vor dem Tausch – Signatur desselben Unterzeichners (Widerruf online, wenn möglich) und eine
// Version neuer als die des laufenden Programms.
func checkStaged(own string, cand *heldFile) error {
	if err := verifyHeldSigner(own, cand); err != nil {
		return err
	}
	st, err := cand.f.Stat()
	if err != nil {
		return err
	}
	got, err := peFileVersion(cand.f, st.Size())
	if err != nil {
		return err
	}
	return candidateVersionOK(got, "", schoner.ProgramVersion)
}

func applyStagedWith(exe string, check func(own string, cand *heldFile) error) (applied bool, err error) {
	if exe == "" {
		return false, nil
	}
	neu, old := exe+newSuffix, exe+oldSuffix
	if _, err := restoreAside(exe); err != nil {
		return false, err
	}
	fi, err := os.Lstat(neu)
	if errors.Is(err, os.ErrNotExist) {
		if regularFile(exe) {
			_ = removeOwnFile(old) // läuft sie noch, bleibt sie bis zum nächsten Start
		}
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !fi.Mode().IsRegular() || linkLike(fi) {
		return false, fmt.Errorf("%s ist keine gewöhnliche Datei", filepath.Base(neu))
	}
	if !regularFile(exe) {
		// ohne eigene Datei gibt es keinen Unterzeichner zum Vergleich: nie einsetzen
		_ = removeOwnFile(neu)
		return false, errors.New("keine eigene Programmdatei – neue Datei verworfen")
	}
	h, err := holdFile(neu, true)
	if err != nil {
		return false, err // bleibt für den nächsten Start
	}
	defer h.Close()
	sum, err := hashHeld(h)
	if err == nil && rejectedSum(exe, sum) {
		err = errRejected // schon einmal durchgefallen: ohne neue Prüfung weg
	}
	if err == nil {
		// nur ein endgültiger Befund an der neuen Datei wird vermerkt (N1); bei allem anderen (Zeitlimit, eigene Datei nicht
		// lesbar, Abbruch …) wird sie nur verworfen; dieselbe Datei wird dann erst nach einer Wartezeit wieder geladen
		// (W-N2-2), außer bei einem Abbruch
		switch err = check(exe, h); {
		case err == nil:
		case isFinal(err):
			markRejected(exe, sum)
		case !aborted(nil, err):
			markDeferred(exe, sum, updateNow())
		}
	}
	if err != nil {
		h.Close()
		if rerr := removeOwnFile(neu); rerr != nil {
			logf("neue Programmdatei nicht gelöscht: %v", rerr)
		}
		return false, fmt.Errorf("neue Programmdatei verworfen: %w", err)
	}
	_ = removeOwnFile(old) // eine alte, nicht mehr laufende .alt vorher weg
	if err := replaceOwnBy(func(replace bool) error { return moveHeld(h, exe, replace) }, exe); err != nil {
		return false, err
	}
	clearDeferred(exe)
	return true, nil
}

// rejectedSum: sum ist die zuletzt endgültig durchgefallene Datei (.abgelehnt neben exe; beim Bereitlegen oder
// Einsetzen, nur mit endgültigem Befund – isFinal).
func rejectedSum(exe string, sum []byte) bool {
	name := exe + rejectSuffix
	if !regularFile(name) {
		return false
	}
	f, err := os.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 2*sha256.Size+8))
	if err != nil {
		return false
	}
	got, ok := parseSHA(strings.TrimSpace(string(b)))
	return ok && len(sum) == sha256.Size && bytes.Equal(got, sum)
}

// markRejected merkt die Prüfsumme einer durchgefallenen Datei (ersetzt einen älteren Eintrag; nie über eine
// Verknüpfung). Fehler nur im Protokoll: ohne Eintrag wird schlimmstenfalls noch einmal geladen und geprüft.
func markRejected(exe string, sum []byte) {
	if len(sum) != sha256.Size {
		return
	}
	if err := writeOwnLine(exe+rejectSuffix, hex.EncodeToString(sum)); err != nil {
		logf("Vermerk der abgelehnten Datei: %v", err)
	}
}

// writeOwnLine ersetzt die eigene kleine Datei name durch line (nie über eine Verknüpfung; bei einem Fehler bleibt
// keine halbe Datei).
func writeOwnLine(name, line string) error {
	if err := removeOwnFile(name); err != nil {
		return err
	}
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(line)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = removeOwnFile(name)
	}
	return err
}

// Wartezeit nach einem vorübergehenden Fehler (W-N2-2): <exe>.zurueckgestellt hält „<sha256> <unix-zeit> <anzahl>“
// für genau eine Datei. Sie wird nie endgültig, ist vom Vermerk .abgelehnt getrennt und gilt nur für diese Prüfsumme.
const (
	deferFirst = time.Hour      // nach dem ersten Fehler
	deferAgain = 24 * time.Hour // ab dem zweiten Fehler in Folge
	deferSkew  = time.Hour      // eine Zeit weiter in der Zukunft (Uhr zurückgestellt) gilt als abgelaufen
	deferMaxN  = 1 << 20
)

// readDeferral liest die Wartezeit (vorsichtig wie rejectedSum: nur gewöhnliche Datei, Länge begrenzt, Unsinn = keine).
func readDeferral(exe string) (sum []byte, at time.Time, n int, ok bool) {
	name := exe + deferSuffix
	if !regularFile(name) {
		return nil, time.Time{}, 0, false
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, time.Time{}, 0, false
	}
	defer f.Close()
	const maxLen = 128
	b, err := io.ReadAll(io.LimitReader(f, maxLen+1))
	if err != nil || len(b) > maxLen {
		return nil, time.Time{}, 0, false
	}
	p := strings.Fields(string(b))
	if len(p) != 3 {
		return nil, time.Time{}, 0, false
	}
	sum, ok = parseSHA(p[0])
	secs, err1 := strconv.ParseInt(p[1], 10, 64)
	n, err2 := strconv.Atoi(p[2])
	if !ok || err1 != nil || err2 != nil || secs <= 0 || n < 1 || n > deferMaxN {
		return nil, time.Time{}, 0, false
	}
	return sum, time.Unix(secs, 0), n, true
}

// deferredUntil: bis wann die Datei mit Prüfsumme sum nach einem vorübergehenden Fehler nicht geladen wird
// (ok = false: keine Wartezeit für sie).
func deferredUntil(exe string, sum []byte, now time.Time) (until time.Time, ok bool) {
	got, at, n, ok := readDeferral(exe)
	if !ok || !bytes.Equal(got, sum) || at.After(now.Add(deferSkew)) {
		return time.Time{}, false
	}
	wait := deferFirst
	if n >= 2 {
		wait = deferAgain
	}
	until = at.Add(wait)
	return until, now.Before(until)
}

// markDeferred stellt die Datei mit Prüfsumme sum nach einem vorübergehenden Fehler zurück; ein Fehler mit derselben
// Datei direkt davor zählt mit (zweiter in Folge: 24 h). Fehler nur im Protokoll: schlimmstenfalls lädt der nächste
// Lauf früher.
func markDeferred(exe string, sum []byte, now time.Time) {
	if len(sum) != sha256.Size {
		return
	}
	n := 1
	if got, _, prev, ok := readDeferral(exe); ok && bytes.Equal(got, sum) && prev < deferMaxN {
		n = prev + 1
	}
	if err := writeOwnLine(exe+deferSuffix, fmt.Sprintf("%s %d %d", hex.EncodeToString(sum), now.Unix(), n)); err != nil {
		logf("Wartezeit des Updates nicht gespeichert: %v", err)
	}
}

// clearDeferred löscht die Wartezeit nach einem erfolgreichen Bereitlegen oder Einsetzen.
func clearDeferred(exe string) {
	if err := removeOwnFile(exe + deferSuffix); err != nil {
		logf("Wartezeit des Updates nicht gelöscht: %v", err)
	}
}

// aborted: der Fehler kommt vom Ende der Anzeige (Kontext beendet) – dann wird nichts zurückgestellt, sonst
// verschöbe jede Mausbewegung das Update.
func aborted(ctx context.Context, err error) bool {
	return (ctx != nil && ctx.Err() != nil) || errors.Is(err, context.Canceled)
}

// discardStaged verwirft eine bereitgelegte oder halb geladene neue Programmdatei (gesperrtes oder entferntes Gerät:
// nichts mehr einsetzen).
func discardStaged(exe string) error {
	var errs []error
	for _, s := range []string{newSuffix, loadSuffix} {
		if err := removeOwnFile(exe + s); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// discardOnState: nach dieser Anmeldung wird eine bereitgelegte Datei verworfen – das Gerät ist gesperrt oder
// entfernt (Bedingung 5). Der Zustand ist nur aus der Anmeldung bekannt, nicht gespeichert; deshalb setzt applyStaged
// erst nach einer erfolgreichen Anmeldung ein.
func discardOnState(st screenState) bool {
	return st == stateLocked || st == stateRevoked
}

// updateTarget: die eigene Datei, die das Selbst-Update ersetzen darf – nur der Platz unter %LOCALAPPDATA%\Programs\PDH,
// nur wenn das Programm von dort läuft, keine IT-Installation, kein Glied als Verknüpfung.
func updateTarget(p installPlan) (string, bool) {
	if p.ITInstall || p.Target == "" || p.CopySelf || p.Root == "" || winClean(p.Target) != ownTarget(p.Root) {
		return "", false
	}
	dir, err := realDirs(p.Root, false, "Programs", "PDH")
	if err != nil {
		return "", false
	}
	exe := filepath.Join(dir, schoner.FileName)
	if !regularFile(exe) {
		return "", false
	}
	return exe, true
}

// verifyCandidate: die bereitgelegte Datei ist vom selben Unterzeichner wie own und hat genau die angebotene,
// neuere Version.
func verifyCandidate(own, cand, version string) error {
	if err := verifySameSigner(own, cand); err != nil {
		return err
	}
	h, err := openForCheck(cand) // teilt das Löschen mit dem Halt der Datei (stageUpdate hält sie zum Umbenennen)
	if err != nil {
		return err
	}
	defer h.Close()
	st, err := h.f.Stat()
	if err != nil {
		return err
	}
	got, err := peFileVersion(h.f, st.Size())
	if err != nil {
		return err
	}
	return candidateVersionOK(got, version, schoner.ProgramVersion)
}

// updateEnv ist alles, was das Selbst-Update im Hintergrund braucht (in Tests ersetzbar).
type updateEnv struct {
	plan   installPlan
	own    string                                                    // Version des laufenden Programms
	offer  *schoner.ProgramInfo                                      // aus der Anmeldung
	signed func(path string) error                                   // eigene Datei gültig signiert?
	fetch  func(ctx context.Context, dst io.Writer, max int64) error // Programmdatei vom gekoppelten PDH
	verify func(own, cand, version string) error                     // Signatur und Version der neuen Datei
}

// runUpdate lädt und prüft eine neuere Programmdatei und legt sie bereit (staged). Ohne eigenes Ziel
// (updateTarget), ohne passendes Angebot oder mit unsignierter eigener Datei lädt es nichts.
func runUpdate(ctx context.Context, e updateEnv) (staged bool, err error) {
	exe, ok := updateTarget(e.plan)
	if !decideUpdate(e.own, e.offer, true, !ok) {
		return false, nil
	}
	if want, ok := parseSHA(e.offer.SHA256); ok {
		if rejectedSum(exe, want) {
			return false, errRejected // erst eine neue Datei (andere Prüfsumme) wird wieder geladen
		}
		if until, ok := deferredUntil(exe, want, updateNow()); ok {
			return false, fmt.Errorf("%w bis %s – dieselbe Datei wird erst dann wieder geladen", errDeferred,
				until.Local().Format("02.01.2006 15:04"))
		}
	}
	if !decideUpdate(e.own, e.offer, e.signed(exe) == nil, false) {
		return false, errOwnNotSign // Entwicklerbau oder Signatur der eigenen Datei nicht prüfbar
	}
	offer := *e.offer
	pr, pw := io.Pipe()
	fetched := make(chan error, 1)
	go func() {
		ferr := e.fetch(ctx, pw, offer.Size)
		pw.CloseWithError(ferr) // nil: Ende der Daten
		fetched <- ferr
	}()
	serr := stageUpdate(exe, pr, offer.SHA256, offer.Size, func(p string) error { return e.verify(exe, p, offer.Version) })
	pr.CloseWithError(errors.New("abgebrochen")) // ein noch schreibendes Laden endet
	ferr := <-fetched
	switch {
	case serr != nil:
		// der eigentliche Grund: scheitert das Laden, ist es derselbe Fehler (über die Leitung), scheitert die Prüfung
		// vorher, meldet das Laden nur „abgebrochen“. Ein endgültiger Befund an der geladenen Datei (Signatur, Zertifikat,
		// Version – geprüft ist dann genau die Datei mit der angebotenen Prüfsumme) vermerkt das Angebot: erst eine andere
		// Datei wird wieder geladen (N1). Jeder andere Fehler nach vollständigem Laden (Länge, Prüfsumme der
		// Übertragung, vorübergehende Prüfung) stellt dieselbe Datei zurück (W-N2-2); ein Abbruch mitten im Strom oder
		// durch das Ende der Anzeige nicht.
		if want, ok := parseSHA(offer.SHA256); ok {
			switch {
			case isFinal(serr):
				markRejected(exe, want)
			case isLoaded(serr) && !aborted(ctx, serr):
				markDeferred(exe, want, updateNow())
			}
		}
		return false, serr
	case ferr != nil:
		_ = removeOwnFile(exe + newSuffix) // Laden nicht sauber zu Ende: nichts bereitlassen
		return false, ferr
	}
	clearDeferred(exe)
	return true, nil
}

// updateRound ist die eine Runde des Selbst-Updates nach einer erfolgreichen Anmeldung, im Hintergrund der Anzeige:
// zuerst eine früher bereitgelegte Datei einsetzen (apply = applyStaged); wurde getauscht, wird in diesem Lauf nichts
// mehr geladen, sonst lädt und prüft es ein neueres Angebot (runUpdate).
func updateRound(ctx context.Context, e updateEnv, apply func(exe string) (bool, error)) (applied, staged bool, err error) {
	if exe, ok := updateTarget(e.plan); ok {
		applied, err = apply(exe)
		if err != nil {
			logf("Update nicht eingespielt: %v", err)
		}
		if applied {
			return true, false, nil
		}
	}
	if ctx.Err() != nil {
		return false, false, ctx.Err()
	}
	staged, err = runUpdate(ctx, e)
	return false, staged, err
}

// shouldStartUpdate: das Selbst-Update startet nur aus der laufenden Folienschau (nach erfolgreicher Anmeldung, also
// nie für ein gesperrtes Gerät) und höchstens einmal je Lauf.
func shouldStartUpdate(st screenState, started bool) bool {
	return st == stateShow && !started
}
