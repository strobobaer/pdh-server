package web

import (
	"os"
	"strings"
	"testing"
)

// now() ist der Beginn der Transaktion: wartet das Speichern auf die Sperre über Mitternacht,
// gälte eine inzwischen wirksame Regel noch als Vormerkung und würde gelöscht. Nach der Sperre
// zählt deshalb die Uhr (clock_timestamp()). Ein Test über Mitternacht ist nicht nachstellbar.
func TestSaveFiscalStartUsesClockAfterLock(t *testing.T) {
	raw, err := os.ReadFile("company_fiscal.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	i := strings.Index(src, "func (h *Handler) saveFiscalStart(")
	if i < 0 {
		t.Fatal("saveFiscalStart nicht gefunden")
	}
	body := src[i:]
	if j := strings.Index(body[1:], "\nfunc "); j >= 0 {
		body = body[:j+1]
	}
	lock := strings.Index(body, "LOCK TABLE company_fiscal_calendar")
	if lock < 0 || strings.Contains(body[lock:], "now()") || !strings.Contains(body[lock:], "clock_timestamp()") {
		t.Error("nach der Sperre muss das heutige Datum aus clock_timestamp() kommen, nicht aus now()")
	}
}
