package actionnote

import (
	"strings"
	"testing"
)

// Was Append anhängt, erkennt IsAddition wieder – und nichts anderes.
func TestAppendIsAddition(t *testing.T) {
	for _, c := range []struct {
		via   string
		names []string
		want  string
	}{
		{"", nil, ""},
		{ViaTerminal, nil, "\n\nam Terminal gewählt, nicht selbst angemeldet"},
		{"", []string{"Anna", "Bernd"}, "\n\nBeteiligt: Anna, Bernd"},
		{ViaTerminal, []string{"Anna"}, "\n\nam Terminal gewählt, nicht selbst angemeldet\n\nBeteiligt: Anna"},
	} {
		got := Append("Motor getauscht", c.via, c.names)
		rest := strings.TrimPrefix(got, "Motor getauscht")
		if rest != c.want {
			t.Errorf("Append(%q, %q) = %q", c.via, c.names, got)
		}
		if IsAddition(rest) != (c.want != "") || IsAddition(strings.ReplaceAll(rest, "\n", "\r\n")) != (c.want != "") {
			t.Errorf("IsAddition(%q) = %v", rest, IsAddition(rest))
		}
	}
	for _, s := range []string{"", "\n \n", "Riemen gewechselt", "Beteiligte Firma: Huber", ViaTerminal + " und Riemen gewechselt",
		ViaTerminal + "\nRiemen gewechselt", ViaTerminal + "\n\nRiemen gewechselt", "Beteiligt: Anna\n\nRiemen gewechselt",
		ViaTerminal + "\n\n" + ViaTerminal} {
		if IsAddition(s) {
			t.Errorf("IsAddition(%q) = true", s)
		}
	}
}
