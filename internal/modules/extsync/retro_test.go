package extsync

import (
	"fmt"
	"strings"
	"testing"
)

// Schlusskorrektur E2: höchstens MaxRetroBlocked gesperrte Zeilen einzeln, die
// übrigen werden gezählt (Karte und Protokoll: „… und N weitere“).
func TestRetroBlockedCapped(t *testing.T) {
	s := &retroState{sum: &RetroSummary{}}
	for i := 0; i < MaxRetroBlocked+5; i++ {
		s.block(fmt.Sprintf(`["%d"]`, i), RefSetup, "Rüstgrund fehlt")
	}
	if len(s.sum.Blocked) != MaxRetroBlocked || s.sum.BlockedMore != 5 || s.sum.BlockedTotal() != MaxRetroBlocked+5 {
		t.Fatalf("%d einzeln, %d weitere", len(s.sum.Blocked), s.sum.BlockedMore)
	}
	if !strings.Contains(s.sum.Text(), fmt.Sprintf("%d nicht umgestellt", MaxRetroBlocked+5)) {
		t.Fatalf("Zusammenfassung: %s", s.sum.Text())
	}
}
