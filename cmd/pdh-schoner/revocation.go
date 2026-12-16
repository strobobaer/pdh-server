package main

import (
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Widerruf nicht prüfbar (Sperrliste nicht erreichbar, Entscheidung des Anwenders, Variante A): eine signierte neue
// Fassung wird nur eingesetzt, wenn der Widerruf desselben Zertifikats jetzt oder in den letzten 30 Tagen eindeutig
// online geprüft wurde. Sonst wird sie nicht eingesetzt, nicht als abgelehnt vermerkt und später erneut versucht.

const (
	revocationFile   = "widerruf.json"
	revocationMaxAge = 30 * 24 * time.Hour
	// revocationMaxEntries begrenzt die gemerkten Zertifikate (es gibt normalerweise genau eins)
	revocationMaxEntries = 8
)

// errRevocationStale ist nie endgültig: die Datei wird nur zurückgestellt (kein Vermerk „abgelehnt“).
var errRevocationStale = errors.New("Widerruf des Zertifikats seit über 30 Tagen nicht online geprüft – später erneut")

// revocationDir: Ordner der Merkdatei (Tests ersetzen ihn).
var revocationDir = configDir

type revocationState struct {
	// Online geprüft: Fingerabdruck des Unterzeichners → Zeitpunkt der letzten eindeutigen Online-Prüfung (RFC 3339)
	Checked map[string]string `json:"online_geprueft"`
}

func loadRevocation(dir string) revocationState {
	st := revocationState{Checked: map[string]string{}}
	if dir == "" {
		return st
	}
	f, err := os.Open(filepath.Join(dir, revocationFile))
	if err != nil {
		return st
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return st
	}
	var s revocationState
	if json.Unmarshal(raw, &s) != nil || s.Checked == nil {
		return st
	}
	return s
}

// noteRevocationChecked merkt eine eindeutige Online-Prüfung (nur Einträge der letzten 30 Tage bleiben).
func noteRevocationChecked(dir, thumb string, now time.Time) error {
	if dir == "" || thumb == "" {
		return errors.New("kein Ordner für den Widerrufsvermerk")
	}
	st := loadRevocation(dir)
	for k, v := range st.Checked {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil || now.Sub(t) > revocationMaxAge || len(st.Checked) > revocationMaxEntries {
			delete(st.Checked, k)
		}
	}
	st.Checked[thumb] = now.UTC().Format(time.RFC3339)
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	final := filepath.Join(dir, revocationFile)
	tmp := final + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// certHasRevocationInfo: das Zertifikat nennt eine Sperrliste (CRL Distribution Points) oder einen OCSP-Dienst.
// Ein nicht lesbares Zertifikat gilt als „mit Angabe“ (strengere Regel).
func certHasRevocationInfo(der []byte) bool {
	c, err := x509.ParseCertificate(der)
	if err != nil {
		return true
	}
	return len(c.CRLDistributionPoints) > 0 || len(c.OCSPServer) > 0
}

// revocationGate entscheidet nach der Signaturprüfung beider Dateien (gleicher Unterzeichner thumb):
//   - noRevInfo: das Zertifikat nennt weder Sperrliste noch OCSP (selbst ausgestellt, etwa vom PDH) – die
//     Widerrufsprüfung ist nicht anwendbar, die Datei darf eingesetzt werden (Signatur, Kette und Fingerabdruck sind
//     geprüft; zurückziehen heißt hier: neues Zertifikat und Neuinstallation).
//   - onlineNow: der Widerruf wurde in dieser Prüfung eindeutig online geprüft (nicht zurückgezogen). Das wird
//     gemerkt, die Datei darf eingesetzt werden.
//   - sonst nur, wenn die letzte eindeutige Online-Prüfung desselben Zertifikats höchstens 30 Tage alt ist (ein
//     Zeitpunkt in der Zukunft zählt nicht).
func revocationGate(dir, thumb string, onlineNow, noRevInfo bool, now time.Time) error {
	if noRevInfo {
		return nil
	}
	if onlineNow {
		if err := noteRevocationChecked(dir, thumb, now); err != nil {
			logf("Widerrufsprüfung nicht vermerkt: %v", err)
		}
		return nil
	}
	v, ok := loadRevocation(dir).Checked[thumb]
	if !ok {
		return errRevocationStale
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil || t.After(now.Add(5*time.Minute)) || now.Sub(t) > revocationMaxAge {
		return errRevocationStale
	}
	return nil
}
