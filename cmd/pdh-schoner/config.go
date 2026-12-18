package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// configFile liegt in %LOCALAPPDATA% (nicht %APPDATA%: das wandert bei servergespeicherten Profilen auf andere PCs).
const configFile = "schoner.json"

// maxConfigSize begrenzt, wie viel von der Einstellungsdatei gelesen wird.
const maxConfigSize = 1 << 20

// config ist die Einstellungsdatei des Programms. Das Geheimnis steht nur geschützt (DPAPI) darin.
type config struct {
	Server   string `json:"server"`
	DeviceID string `json:"device_id"`
	Secret   []byte `json:"secret"` // mit DPAPI (Benutzer) geschützt
	Name     string `json:"name"`
	MainOnly bool   `json:"nur_hauptbildschirm"`
	Profile  string `json:"profil,omitempty"`       // Profil bei der Kopplung (nur für die Anzeige im Dialog)
	PairedAt string `json:"gekoppelt_am,omitempty"` // Zeitpunkt der Kopplung (RFC 3339, nur für die Anzeige)
	// Ablauf der Geräteidentität (Unix-Sekunden, Pipinet); 0 = unbekannt bzw. altes Geheimnis
	IdentityUntil int64 `json:"identitaet_bis,omitempty"`
	// kein Feld für http: das entscheidet allein laborBuild (Entscheidung 3)
}

// protector schützt und entschützt Geheimnisse (unter Windows DPAPI im Benutzerbereich).
type protector interface {
	Protect([]byte) ([]byte, error)
	Unprotect([]byte) ([]byte, error)
}

// policy sind die Vorgaben der IT aus der Gruppenrichtlinie (nur gelesen).
type policy struct {
	Server, Code string
	MainOnly     bool
}

// localAppData ist %LOCALAPPDATA% (über Windows selbst, wenn die Variable fehlt); leer, wenn unbekannt.
// Nie %APPDATA% (Roaming): das wandert bei servergespeicherten Profilen auf andere PCs (Festlegung 4).
func localAppData() string {
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		return base
	}
	return localAppDataFallback()
}

// configDir ist %LOCALAPPDATA%\PDH\Bildschirmschoner; leer, wenn kein Benutzerordner bekannt ist.
func configDir() string {
	base := localAppData()
	if base == "" {
		return ""
	}
	return filepath.Join(base, "PDH", "Bildschirmschoner")
}

// loadConfig liest Einstellungen und Geheimnis (im Klartext, nur im Speicher). Eine fehlende Datei ergibt
// eine leere Einstellung ohne Fehler; eine kaputte oder nicht entschlüsselbare ebenfalls leer, mit Fehler.
// Der Aufrufer behandelt jede leere Einstellung als "nicht gekoppelt".
func loadConfig(dir string, p protector) (config, string, error) {
	if dir == "" {
		return config{}, "", nil
	}
	f, err := os.Open(filepath.Join(dir, configFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return config{}, "", nil
		}
		return config{}, "", errors.New("Einstellungen nicht lesbar")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxConfigSize+1))
	if err != nil || len(raw) > maxConfigSize {
		return config{}, "", errors.New("Einstellungen nicht lesbar")
	}
	var c config
	if err := json.Unmarshal(raw, &c); err != nil {
		return config{}, "", errors.New("Einstellungen beschädigt")
	}
	if len(c.Secret) == 0 {
		return c, "", nil
	}
	if p == nil {
		return config{}, "", errors.New("Geheimnis nicht lesbar")
	}
	plain, err := p.Unprotect(c.Secret)
	if err != nil {
		return config{}, "", errors.New("Geheimnis nicht lesbar")
	}
	return c, string(plain), nil
}

// saveConfig schreibt die Einstellungen atomar (über .tmp, Datei 0600). Das Geheimnis wird geschützt gespeichert;
// c.Secret wird dabei überschrieben. Ein leeres secret löscht ein gespeichertes Geheimnis NICHT still: gibt es
// eins, ist das ein Fehler (zum Entkoppeln dient clearConfig).
func saveConfig(dir string, c config, secret string, p protector) error {
	if dir == "" {
		return errors.New("kein Ordner für die Einstellungen")
	}
	c.Secret = nil
	if secret == "" {
		if old, err := os.ReadFile(filepath.Join(dir, configFile)); err == nil {
			var o config
			if json.Unmarshal(old, &o) == nil && len(o.Secret) > 0 {
				return errors.New("gespeichertes Geheimnis würde gelöscht (clearConfig verwenden)")
			}
		}
	} else {
		if p == nil {
			return errors.New("Geheimnis kann nicht geschützt werden")
		}
		enc, err := p.Protect([]byte(secret))
		if err != nil {
			return errors.New("Geheimnis kann nicht geschützt werden")
		}
		c.Secret = enc
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	final := filepath.Join(dir, configFile)
	tmp := final + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(raw)
	if werr == nil {
		werr = f.Sync() // vor dem Umbenennen auf den Datenträger, sonst kann nach einem Stromausfall eine leere Datei stehen
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(tmp)
		return werr
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// clearConfig entfernt die Einstellungsdatei (Entkoppeln). Fehlt sie, ist das kein Fehler.
func clearConfig(dir string) error {
	if dir == "" {
		return errors.New("kein Ordner für die Einstellungen")
	}
	final := filepath.Join(dir, configFile)
	_ = os.Remove(final + ".tmp")
	if err := os.Remove(final); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
