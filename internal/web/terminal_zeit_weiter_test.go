package web

// Zeit 1 (7a): Gehen und Pause beenden die laufende Zeit, Nachfrage „Macht jemand weiter?“ – Teile ohne Datenbank.

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

// Rangfolge der Meldungscodes beim Gehen und bei der Pause: die wichtigste Meldung gewinnt; jeder Code hat einen Satz.
func TestZeitAskRank(t *testing.T) {
	for _, stem := range []string{"gehen", "pause"} {
		r := func(c string) int {
			t.Helper()
			v, ok := zeitBookRank[stem+c]
			if !ok {
				t.Fatalf("%s%s fehlt in zeitBookRank", stem, c)
			}
			return v
		}
		if !(r("_zeit_vergessen") > r("_ohne") && r("_ohne") > r("_kurz") && r("_kurz") > r("_zeit") && r("_zeit") > r("_arbeit")) {
			t.Errorf("%s: Rangfolge falsch: %v", stem, zeitBookRank)
		}
	}
	plain := map[string]string{"gehen": "gehen", "pause": "pause_beginn"}
	for stem, p := range plain {
		if zeitBookRank[stem+"_arbeit"] <= zeitBookRank[p] {
			t.Errorf("%s: _arbeit nicht über %s", stem, p)
		}
	}
	for code := range zeitBookRank {
		if strings.TrimSpace(zeitNotices[code]) == "" {
			t.Errorf("Satz zu %s fehlt", code)
		}
	}
	for code, want := range map[string]string{
		"gehen_zeit":           "Gehen gebucht – die laufende Zeit wurde beendet.",
		"pause_zeit":           "Pause Beginn gebucht – die laufende Zeit wurde beendet.",
		"gehen_zeit_vergessen": "Gehen gebucht – die vergessene Zeit wurde nur bis zur Regelarbeitszeit gebucht. Bitte das Ende im PDH nachtragen.",
		"pause_zeit_vergessen": "Pause Beginn gebucht – die vergessene Zeit wurde nur bis zur Regelarbeitszeit gebucht. Bitte das Ende im PDH nachtragen.",
		"weiter_wartet":        "Der Vorgang wartet.",
		"weiter_bleibt":        "Niemand macht weiter – der Status bleibt (keine Berechtigung oder der Vorgang hat sich geändert).",
		"weiter_ok":            "Übernommen – die Arbeit läuft.",
		"weiter_abgelaufen":    "Niemand hat übernommen – der Vorgang wartet.",
	} {
		if zeitNotices[code] != want {
			t.Errorf("%s: %q", code, zeitNotices[code])
		}
	}
}

// Der Schlüssel der Nachfrage passt in app_settings.key (VARCHAR(100)).
func TestZeitAskKeyLength(t *testing.T) {
	k := zeitAskKey(uuid.NewString())
	if !strings.HasPrefix(k, "zfrage:") || len(k) > 100 {
		t.Errorf("Schlüssel %q (%d Zeichen)", k, len(k))
	}
}
