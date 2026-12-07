package web

// Zeit 1 (7a): Gehen und Pause beenden die laufende Zeit, Nachfrage „Macht jemand weiter?“ – Teile ohne Datenbank.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
		"weiter_arbeitet":      "Niemand macht weiter – am Vorgang arbeitet inzwischen jemand, der Status bleibt.",
	} {
		if zeitNotices[code] != want {
			t.Errorf("%s: %q", code, zeitNotices[code])
		}
	}
}

// Der Schlüssel der Nachfrage – je Terminal und gehender Person (K2) – passt in app_settings.key (VARCHAR(100)).
func TestZeitAskKeyLength(t *testing.T) {
	term, from := uuid.NewString(), uuid.NewString()
	k := zeitAskKey(term, from)
	if k != "zfrage:"+term+":"+from || len(k) > 100 {
		t.Errorf("Schlüssel %q (%d Zeichen)", k, len(k))
	}
	if zeitAskKey(term, uuid.NewString()) == k {
		t.Error("zwei Personen am selben Terminal teilen sich einen Schlüssel")
	}
}

// W1: Der Ablauf läuft am Server im Takt von höchstens einer Minute und wird am aktiven Server gestartet (nicht am
// Spiegel – dort startet main.go keine schreibenden Hintergrunddienste).
func TestZeitAskExpiryScheduled(t *testing.T) {
	if zeitAskTickEvery <= 0 || zeitAskTickEvery > time.Minute {
		t.Errorf("Takt %v", zeitAskTickEvery)
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "cmd", "server", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	block := src[strings.Index(src, "if !mirrorOn {"):]
	block = block[:strings.Index(block, "\n\t}")]
	if !strings.Contains(block, "webHandler.StartZeitAskExpiry(") {
		t.Error("main.go startet den Ablauf der Nachfrage nicht im Block der Hintergrunddienste des aktiven Servers")
	}
}

// F1 (Schlussprüfung): Beim Kürzen sagt das Terminal neutral „der Rest war schon gebucht“ – die belegte Zeit
// kann auch nach der gebuchten Lücke liegen (späteste freie Lücke), „davor“ wäre dann falsch.
func TestZeitShortNoticeNeutral(t *testing.T) {
	for code, s := range zeitNotices {
		if strings.Contains(s, "davor") {
			t.Errorf("%s sagt „davor“: %q", code, s)
		}
		if strings.HasSuffix(code, "_kurz") && !strings.Contains(s, "der Rest war schon gebucht") {
			t.Errorf("%s ohne neutralen Satz: %q", code, s)
		}
	}
	src, err := os.ReadFile("terminal_zeit.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "davor war schon gebucht") {
		t.Error("terminal_zeit.go: Verlauf sagt noch „davor war schon gebucht“")
	}
}

// F4 (Schlussprüfung): Handbuch – Übernehmen mehrerer Vorgänge nicht als „jeden einzeln“ (eine Person hat höchstens
// eine laufende Arbeit), Einpassen beim Korrigieren auch im Abschnitt Anwesenheit, und „nichts gebucht“ gilt nur
// beim neuen Buchen.
func TestZeitHelpWording(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "help.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if strings.Contains(src, "übernimmt sie jeden einzeln") {
		t.Error("Handbuch: „übernimmt sie jeden einzeln“ steht noch")
	}
	i := strings.Index(src, `id="attendance-pdh"`)
	if i < 0 {
		t.Fatal("Abschnitt attendance-pdh fehlt")
	}
	sec := src[i:] // bis zur nächsten Überschrift bzw. zum Ende des Kapitels
	for _, end := range []string{"<h3", "</section>"} {
		if j := strings.Index(sec, end); j > 0 {
			sec = sec[:j]
		}
	}
	if !strings.Contains(sec, "eingepasst") {
		t.Error("Abschnitt Anwesenheit nennt das Einpassen beim Korrigieren nicht")
	}
	if strings.Contains(src, "Es wird dann nichts gebucht.") {
		t.Error("Regel „Keine Überschneidungen“ sagt allgemein „nichts gebucht“ – widerspricht dem Einpassen beim Korrigieren")
	}
	// G6: Zweimal Start lässt die Zeit unverändert weiterlaufen, eine mitgeschickte Tätigkeit wird aber gespeichert –
	// „ändert nichts“ stimmt so nicht.
	if strings.Contains(src, "denselben Vorgang</b> ändert nichts") {
		t.Error("Handbuch: „Zweimal Start auf denselben Vorgang ändert nichts“ steht noch")
	}
	for _, want := range []string{"Die Zeit läuft unverändert weiter", "wird sie an der laufenden Zeit gespeichert"} {
		if !strings.Contains(src, want) {
			t.Errorf("Handbuch (Zweimal Start): %q fehlt", want)
		}
	}
}
