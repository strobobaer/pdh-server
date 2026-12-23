package mailin

import (
	"strings"
	"testing"
)

func TestKeywords(t *testing.T) {
	fault, err := SplitKeywords("Störung, Storung;\nAusfall,  störung ,Notfall")
	if err != nil || len(fault) != 4 || fault[0] != "Störung" || fault[3] != "Notfall" {
		t.Fatalf("Zerlegen: %v %v", fault, err)
	}
	if _, err := SplitKeywords(strings.Repeat("x", 41)); err == nil {
		t.Error("zu langes Wort")
	}
	var many []string
	for i := 0; i < 21; i++ {
		many = append(many, "wort"+strings.Repeat("a", i))
	}
	if _, err := SplitKeywords(strings.Join(many, ",")); err == nil {
		t.Error("zu viele Wörter")
	}
	ticket, _ := SplitKeywords("Anfrage, Wunsch")
	for subj, want := range map[string]string{
		"Störung an Presse 2":     "fault",
		"STOERUNG Band":           "fault",
		"Störungen in Halle 3":    "fault",
		"Totalausfall: Ausfall!":  "fault",
		"Betriebsstörungsmeldung": "",
		"Frage zur Bestellung":    "",
		"Wunsch: neuer Schrank":   "ticket",
		"Anfrage zur Störung":     "fault", // Störung geht vor
		"Notfall in der Halle":    "fault",
		"Ausfallsicherung prüfen": "",
		"":                        "",
	} {
		if got := KindByKeyword(subj, fault, ticket); got != want {
			t.Errorf("%q: %q, erwartet %q", subj, got, want)
		}
	}
	phrase, _ := SplitKeywords("Anlage steht")
	if !HasKeyword("Die Anlage steht schon wieder", phrase) || HasKeyword("Anlage steht nicht", []string{"anlage steht still"}) {
		t.Error("Wortfolge")
	}
	if HasKeyword("Störung", nil) {
		t.Error("ohne Wörter kein Treffer")
	}
}

func TestBlockKey(t *testing.T) {
	for in, want := range map[string]string{
		"Max@Firma.DE":              "max@firma.de",
		" firma.de ":                "@firma.de",
		"@firma.de":                 "@firma.de",
		"*@Sub.Firma.de":            "@sub.firma.de",
		"Max Muster <max@firma.de>": "max@firma.de",
	} {
		got, err := BlockKey(in)
		if err != nil || got != want {
			t.Errorf("%q: %q %v, erwartet %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "   ", "keine adresse", "a@b", "@", "*@", "a b@firma.de", "max@@firma.de", "firma", "-x.de", "x..de"} {
		if got, err := BlockKey(bad); err == nil {
			t.Errorf("%q gilt als %q", bad, got)
		}
	}
	if !IsDomainKey("@firma.de") || IsDomainKey("a@firma.de") {
		t.Error("IsDomainKey")
	}
	c := BlockCandidates("Max@Firma.de")
	if len(c) != 2 || c[0] != "max@firma.de" || c[1] != "@firma.de" {
		t.Errorf("Kandidaten: %v", c)
	}
	if BlockCandidates("") != nil {
		t.Error("leere Adresse")
	}
}

func TestStripQuoted(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"deutsch":      {"Danke, ist erledigt.\n\nAm 23.12.2026 um 10:15 schrieb Instandhaltung <i@firma.de>:\n> Guten Tag\n> Ihre Nachricht", "Danke, ist erledigt."},
		"umbrochen":    {"Ja, bitte.\n\nAm Mi., 23. Dez. 2026 um 10:15 Uhr schrieb\nInstandhaltung <i@firma.de>:\n> alt", "Ja, bitte."},
		"englisch":     {"Thanks.\n\nOn Wed, Dec 23, 2026 at 10:15 AM Someone <s@x.com> wrote:\n> old", "Thanks."},
		"Outlook":      {"Neuer Text\n\n________________________________\nVon: Instandhaltung\nGesendet: Mittwoch\nAn: Max\nBetreff: x\n\nalt", "Neuer Text"},
		"Original":     {"Oben\n-----Ursprüngliche Nachricht-----\nVon: x\nunten", "Oben"},
		"Zitatzeilen":  {"Zeile 1\n> zitiert\nZeile 2", "Zeile 1\nZeile 2"},
		"ohne Verlauf": {"Nur Text\nzweite Zeile", "Nur Text\nzweite Zeile"},
		"nur Zitat":    {"Am 1.1.2026 schrieb X:\n> alt", "Am 1.1.2026 schrieb X:\n> alt"},
	} {
		if got := StripQuoted(c.in); got != c.want {
			t.Errorf("%s: %q, erwartet %q", name, got, c.want)
		}
	}
	// ein Satz mit „Von:“ mitten im Text ist kein Verlauf
	if got := StripQuoted("Von: Montag an gilt der neue Plan.\nBitte beachten."); !strings.Contains(got, "Bitte beachten") {
		t.Errorf("Von: im Text: %q", got)
	}
}
