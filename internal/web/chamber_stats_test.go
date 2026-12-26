package web

import (
	"strings"
	"testing"
	"time"

	"pdh/internal/core/timecheck"
)

func TestChamberPartialMonthNote(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, timecheck.Location)
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, timecheck.Location) }
	for to, want := range map[int]bool{25: true, 26: false} {
		rep := chamberEvaluate(chamberData{Tickets: true}, chamberPeriod{From: day(1), To: day(to)}, now, "de")
		if got := strings.Contains(rep.Months[0].Note, "nur teilweise"); got != want {
			t.Errorf("Ende %d.12.: %q", to, rep.Months[0].Note)
		}
	}
}

func TestPlantStoppedOnce(t *testing.T) {
	// dieselbe Anlage hängt unter zwei obersten Knoten (sichtbar/verborgen/sichtbar)
	hs := handshakeView{ID: "esp-1", infra: "c", Stopped: true}
	cards := map[string]cardHandshakes{"a": {list: []handshakeView{hs}}, "c": {list: []handshakeView{hs}}}
	visible := map[string]InfraNodeView{"a": {}, "c": {}}
	got := plantStopped(cards, visible, func(string) string { return "a" })
	if got["a"] != 1 {
		t.Errorf("Lebenszeichen: %v", got)
	}
}

// Die Statistik Trockenkammern gibt es nur im neuen Rahmen.
func TestChamberStatsNavNewFrameOnly(t *testing.T) {
	d, ok := navDefByKey("chamberstats")
	if !ok || d.show(&BaseData{}) || !d.show(&BaseData{NewFrame: true}) {
		t.Errorf("Menüeintrag: %v", ok)
	}
}

// Archiviert und nie erledigt (Altbestand; heute verhindert es ein Auslöser) ist nicht „erledigt“.
func TestChamberExportArchived(t *testing.T) {
	e := chamberEvent{Kind: chKindTicket, ID: "1", Chamber: "k", Created: time.Now(), archived: true}
	_, rows := chamberExportRows(chamberData{Events: []chamberEvent{e}}, "de")
	if len(rows) != 1 || rows[0][7] != "archiviert" {
		t.Errorf("Stand: %v", rows)
	}
}
