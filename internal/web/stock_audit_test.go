package web

import (
	"testing"
	"time"

	"pdh/internal/core/ledger"
)

// Ein fehlendes Siegel, das die Sicherung selbst schon hatte, erklärt keine Wiederherstellung.
func TestLedgerViewGapOnlyAfterSealedUntil(t *testing.T) {
	var d LedgerAuditData
	ledgerView("de", ledger.Report{Missing: []string{"2026-12-03", "2026-12-05"}, Restores: []ledger.Restore{
		{At: time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC), BackupDay: "2026-12-03", RestoreDay: "2026-12-06", SealedUntil: "2026-12-03"},
	}}, &d)
	if d.OK {
		t.Error("ein vor der Sicherung versiegelter, jetzt fehlender Tag darf nicht als in Ordnung gelten")
	}
	gap := map[string]bool{}
	for _, f := range d.Findings {
		gap[f.Day] = f.Gap
	}
	if gap["03.12.2026"] || !gap["05.12.2026"] {
		t.Errorf("Lücken: %v", gap)
	}
}
