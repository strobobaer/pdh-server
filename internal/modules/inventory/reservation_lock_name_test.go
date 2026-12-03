package inventory

import (
	"os"
	"strings"
	"testing"
)

// Der Auslöser der Rückbuchung (Migration 250) muss dieselbe Sperre nehmen wie die Buchungen in Go –
// mit einem anderen Namen liefen Inventurstart und Rückbuchung aneinander vorbei.
func TestReservationTriggerLockName(t *testing.T) {
	b, err := os.ReadFile("../../../migrations/250_reservation_return_stocktake.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	want := "pg_advisory_xact_lock_shared(hashtext('" + stocktakeLockName + "'))"
	if !strings.Contains(string(b), want) {
		t.Errorf("Migration 250 ohne %s", want)
	}
}
