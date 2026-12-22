package extsync

import "testing"

func TestMentionsSetup(t *testing.T) {
	for text, want := range map[string]bool{
		"Umbau Linie 3":           true,
		"UMBAU":                   true,
		"umbau":                   true,
		"Umbauarbeiten an Presse": true,
		"Maschinenumbau geplant":  true,
		"Rückbau der Anlage":      false,
		"Ausbau Motor":            false,
		"Störung Motor":           false,
		"":                        false,
		"Um bau":                  false,
		"Ümbau":                   false,
		"Zusammenbau":             false,
	} {
		if got := mentionsSetup(text); got != want {
			t.Errorf("mentionsSetup(%q) = %v, erwartet %v", text, got, want)
		}
	}
	if mentionsSetup() || !mentionsSetup("nichts", "Umbau") {
		t.Error("mehrere Texte: ein Treffer genügt, keine Texte treffen nie")
	}
}

func TestIsMaintenanceText(t *testing.T) {
	for text, want := range map[string]bool{
		"Instandhaltung":            true,
		"INSTANDHALTUNG elektrisch": true,
		"Elektrik":                  true,
		"Elektriker":                true,
		"mechanisch":                true,
		"Mechanik":                  true,
		"Mechaniker Frühschicht":    true,
		"Produktion":                false,
		"Elektronik":                false,
		"":                          false,
	} {
		if got := isMaintenanceText(text); got != want {
			t.Errorf("isMaintenanceText(%q) = %v, erwartet %v", text, got, want)
		}
	}
}

func TestUmbauKind(t *testing.T) {
	cases := []struct {
		name         string
		kind         string
		report, from []string
		want         string
		ok           bool
	}{
		{"Störung mit Umbau", RefFault, []string{"Umbau Linie 2", ""}, nil, RefSetup, true},
		{"Ticket mit Umbau in Beschreibung", RefTicket, []string{"Titel", "Umbauarbeiten"}, nil, RefSetup, true},
		{"ohne Wort", RefFault, []string{"Motor defekt"}, nil, RefFault, false},
		{"leerer Text", RefTicket, []string{""}, nil, RefTicket, false},
		{"Instandhaltung elektrisch bleibt", RefFault, []string{"Umbau"}, []string{"Instandhaltung elektrisch"}, RefFault, false},
		{"Mechanik bleibt", RefTicket, []string{"Umbau"}, []string{"Mechanik"}, RefTicket, false},
		{"andere Zuordnung", RefTicket, []string{"Umbau"}, []string{"Produktion"}, RefSetup, true},
		{"Rüstzeit bleibt", RefSetup, []string{"Umbau"}, nil, RefSetup, false},
		{"Stillstand bleibt", RefDowntime, []string{"Umbau"}, nil, RefDowntime, false},
		{"Ordnung bleibt", RefClean, []string{"Umbau"}, nil, RefClean, false},
	}
	for _, c := range cases {
		got, ok := umbauKind(c.kind, c.report, c.from)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: %s/%v, erwartet %s/%v", c.name, got, ok, c.want, c.ok)
		}
	}
}
