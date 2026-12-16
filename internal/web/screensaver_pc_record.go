package web

// Bildschirmschoner Weg 2: welcher Bau signiert werden darf.
//
// Das PDH signiert nur den Bau, den das Update als root festgehalten hat: install_update.sh baut die .scr in einem
// Ordner, der root gehört, berechnet dort den SHA-256 und schreibt ihn mit Commit und Pfad nach
// saverBuildRecordPath (Ordner und Datei gehören root, nur root darf schreiben). Im Docker-Testsystem erzeugt der
// Image-Bau die Datei (Dockerfile). Der PDH-Dienst selbst kann die Datei nicht ändern – wer den Dienst übernimmt, kann
// also keinen eigenen Bau unterschieben: eine andere Datei hat einen anderen SHA-256 und wird weder signiert noch
// ausgeliefert. Der Pfad kommt nur aus der festgehaltenen Datei, nie aus Einstellungen, Umgebung oder Datenbank.

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"pdh/internal/schoner"
)

// saverBuildRecordPath: vom Update als root festgehaltener Bau (Tests setzen einen eigenen Pfad).
var saverBuildRecordPath = "/var/lib/pdh-build/bildschirmschoner.txt"

// saverRecordTrusted prüft, dass nur root Datei und Ordner ändern kann (Tests ersetzen die Prüfung; unter Windows
// gibt es keinen festgehaltenen Bau).
var saverRecordTrusted = recordFileTrusted

var (
	errPCNoRecord        = errors.New("Der Bildschirmschoner wurde nicht vom Update gebaut und festgehalten – erst nach dem nächsten Update signierbar.")
	errPCRecordUntrusted = errors.New("Die Angaben zum Bau des Bildschirmschoners sind nicht geschützt (Datei oder Ordner nicht nur für root beschreibbar) – nichts signiert.")
	errPCBuildMismatch   = errors.New("Die Programmdatei auf dem Server stimmt nicht mit dem vom Update festgehaltenen Prüfwert überein – nichts signiert.")
)

var (
	recordSHARe    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	recordCommitRe = regexp.MustCompile(`^[0-9A-Za-z._-]{1,64}$`)
)

// saverBuildRecord: der festgehaltene Bau.
type saverBuildRecord struct {
	SHA256, Commit, Path string
}

// readSaverBuildRecord liest und prüft die festgehaltenen Angaben (Zeilen „schluessel=wert“).
func readSaverBuildRecord() (saverBuildRecord, error) {
	var rec saverBuildRecord
	p := saverBuildRecordPath
	if _, err := os.Lstat(p); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return rec, errPCNoRecord
		}
		return rec, err
	}
	if err := saverRecordTrusted(p); err != nil {
		componentLog("schoner").Error().Err(err).Str("datei", p).Msg("festgehaltener bau nicht geschützt")
		return rec, errPCRecordUntrusted
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return rec, err
	}
	if len(raw) > 4096 {
		return rec, errPCRecordUntrusted
	}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok {
			continue
		}
		switch k {
		case "sha256":
			rec.SHA256 = v
		case "commit":
			rec.Commit = v
		case "datei":
			rec.Path = v
		}
	}
	if !recordSHARe.MatchString(rec.SHA256) || !recordCommitRe.MatchString(rec.Commit) ||
		!filepath.IsAbs(rec.Path) || filepath.Clean(rec.Path) != rec.Path || filepath.Base(rec.Path) != schoner.FileName {
		return saverBuildRecord{}, fmt.Errorf("%w (Angaben unvollständig)", errPCRecordUntrusted)
	}
	return rec, nil
}
