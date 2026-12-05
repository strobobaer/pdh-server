package web

import (
	"testing"
	"time"
)

// Eine langsame ältere Abfrage überschreibt keine frischere – sonst gälte ein deaktiviertes Konto oder
// eine alte Rolle wieder.
func TestAPIAccountsKeepNewer(t *testing.T) {
	var c apiAccounts
	now := time.Now()
	c.set("a", apiAccountEntry{role: "", checked: now}) // inzwischen deaktiviert
	c.set("a", apiAccountEntry{role: "admin", checked: now.Add(-time.Second)})
	if e, ok := c.get("a"); !ok || e.role != "" {
		t.Errorf("ältere Abfrage hat die frischere ersetzt: %+v", e)
	}
	c.set("a", apiAccountEntry{role: "techniker", checked: now.Add(time.Millisecond)})
	if e, _ := c.get("a"); e.role != "techniker" {
		t.Errorf("frischere Abfrage nicht übernommen: %+v", e)
	}
}
