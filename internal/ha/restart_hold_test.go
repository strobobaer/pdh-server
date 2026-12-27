package ha

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Solange der Einspielschutz einen Neustart freigegeben hat, übernimmt dieser
// Server nicht – sonst läge zwischen Prüfung und Neustart ein Rollenwechsel.
func TestRestartHoldBlocksTakeover(t *testing.T) {
	in := duoTakeover()
	in.RestartHold = true
	if out := Step(in); out.Persist.Role != Passive || hasKind(out, ActPromote) {
		t.Fatalf("Duo: trotz Neustartsperre übernommen: %v", out.Actions)
	}
	tr := trioPartnerGone(DefaultSettings())
	tr.RestartHold = true
	if out := Step(tr); len(out.Actions) != 0 {
		t.Fatalf("Trio: trotz Neustartsperre: %v", out.Actions)
	}
}

// Der Grund der automatischen Wartung geht in jeden Herzschlag: immer kurz.
func TestShortWhy(t *testing.T) {
	long := strings.Repeat("ä", 100_000) + "\nende"
	s := ShortWhy(long)
	if n := utf8.RuneCountInString(s); n > MaintWhyMax+1 || n < MaintWhyMax-1 || !utf8.ValidString(s) {
		t.Fatalf("%d Zeichen", n)
	}
	if ShortWhy(" kurz \n weiter ") != "kurz weiter" {
		t.Fatalf("%q", ShortWhy(" kurz \n weiter "))
	}
}
