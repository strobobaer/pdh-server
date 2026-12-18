package main

// Kennung des Datenschlüssels PDH_SETTINGS_KEY (nie der Schlüssel selbst): Das PDH stellt gespeicherte
// Geheimnisse erst auf das neue Format um, wenn beide Server dieselbe Kennung melden. Der
// Herzschlag liest nur den Zwischenspeicher; die Einstellungsdateien liest ein eigener Lauf.

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pdh/pkg/datakey"
)

var (
	keyFPCache atomic.Pointer[string]
	keyFPOnce  sync.Once
)

// ownKeyFP: Kennung des Schlüssels dieses Servers aus den Einstellungsdateien (wie envSum:
// <repo>/.env, dann pdh.env). "" = nicht gesetzt oder noch nicht gelesen.
func ownKeyFP() string {
	keyFPOnce.Do(func() {
		refresh := func() {
			fp := keyFPFromFiles(filepath.Join(pdhRepo(), ".env"), filepath.Join(pdhEtc(), "pdh.env"))
			keyFPCache.Store(&fp)
		}
		refresh()
		go func() {
			for range time.Tick(time.Minute) {
				refresh()
			}
		}()
	})
	if p := keyFPCache.Load(); p != nil {
		return *p
	}
	return ""
}

// keyFPFromFiles: spätere Dateien überschreiben frühere.
func keyFPFromFiles(paths ...string) string {
	key := ""
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "export "))
			k, v, ok := strings.Cut(line, "=")
			if !ok || strings.TrimSpace(k) != datakey.MasterEnv {
				continue
			}
			v = strings.TrimSpace(v)
			if n := len(v); n >= 2 && (v[0] == '"' && v[n-1] == '"' || v[0] == '\'' && v[n-1] == '\'') {
				v = v[1 : n-1]
			}
			key = v
		}
	}
	return datakey.FingerprintOf(key)
}
