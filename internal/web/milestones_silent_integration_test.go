//go:build integration

// Beim Einspielen schon überfällige Meilensteine bleiben still, bis ihr Termin verschoben wird.
package web

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestMilestonesOverdueAtInstallStaySilent(t *testing.T) {
	f := newProjectFixture(t)
	f.dueSoon(f.clerk)
	f.exec(`UPDATE project_milestones SET planned_date = CURRENT_DATE - 5 WHERE id = $1::uuid`, f.ms)
	// Stand beim Einspielen nachstellen: die Migration läuft über den vorhandenen Meilenstein
	// die Testumgebung wechselt das Arbeitsverzeichnis: Pfad von dieser Datei aus
	_, self, _, _ := runtime.Caller(0)
	sql, err := os.ReadFile(filepath.Join(filepath.Dir(self), "..", "..", "migrations", "507_milestone_baseline.up.sql"))
	f.must(err)
	f.exec(`ALTER TABLE project_milestones DROP COLUMN IF EXISTS reminder_silent_date`)
	f.exec(string(sql))
	f.exec(string(sql)) // ein zweiter Lauf ändert nichts
	silent := func(step string, want int) {
		t.Helper()
		if n := f.reminders(f.clerk) + f.reminders(f.boss); n != want {
			t.Fatalf("%s: %d Nachrichten, erwartet %d", step, n, want)
		}
	}
	f.h.remindMilestones(f.ctx, f.noon())
	silent("beim Einspielen", 0)
	f.h.remindMilestones(f.ctx, f.noon().Add(8*24*time.Hour))
	silent("eine Woche später", 0)
	// verschoben: für den neuen Termin gilt wieder die normale Erinnerung
	f.exec(`UPDATE project_milestones SET forecast_date = CURRENT_DATE + 3 WHERE id = $1::uuid`, f.ms)
	f.h.remindMilestones(f.ctx, f.noon())
	silent("neuer Termin bald fällig", 1)
	f.h.remindMilestones(f.ctx, f.noon().Add(5*24*time.Hour))
	silent("neuer Termin überfällig", 3)
}
