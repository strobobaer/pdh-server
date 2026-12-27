//go:build integration

// GET /time/day (0.82.172): unbestätigte Zeiten aus dem Fertigstellen-Assistenten („Wer war dabei“) als Vorschläge
// aller Tage, mit dem Namen des Kollegen. Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TimeDayPending
package web

import (
	"testing"
)

func TestTimeDayPendingSuggestions(t *testing.T) {
	w := newTWEnv(t)
	u, col, other := w.person("ztdp"), w.person("ztdpc"), w.person("ztdpo")
	// die Vorschläge hängen an keinem vorhandenen Ticket: ihren Text sieht nur, wer alle Tickets sieht
	w.grant(u, "tickets.view", "", true)
	w.warm()
	mine := w.entry(u, "Meins", tdAt(2, 8, 0), tptr(tdAt(2, 9, 0)))
	sugg := w.entry(u, "Vorschlag", tdAt(5, 13, 0), tptr(tdAt(5, 14, 30)))
	foreign := w.entry(other, "Fremder Vorschlag", tdAt(5, 13, 0), tptr(tdAt(5, 14, 0)))
	w.exec(`UPDATE time_entries SET pending = true, pending_from = $2::uuid WHERE id = ANY($1::uuid[])`, []string{sugg, foreign}, col)

	// an einem anderen Tag: der Vorschlag steht in der Liste, nicht in den Einträgen
	got := w.day(u, tdAt(2, 0, 0))
	if len(got.Entries) != 1 || got.Entries[0].ID != mine || got.Entries[0].Pending || got.Entries[0].By != "" {
		t.Fatalf("Einträge: %+v", got.Entries)
	}
	if len(got.Suggestions) != 1 {
		t.Fatalf("Vorschläge: %+v", got.Suggestions)
	}
	s := got.Suggestions[0]
	if s.ID != sugg || s.Day != tdAt(5, 0, 0).Format("2006-01-02") || s.From != "13:00" || s.To != "14:30" || s.Title != "Vorschlag" || s.By != "T U" {
		t.Errorf("Vorschlag: %+v", s)
	}
	// an seinem Tag: auch in den Einträgen, mit Name
	day := w.day(u, tdAt(5, 0, 0))
	if len(day.Entries) != 1 || !day.Entries[0].Pending || day.Entries[0].By != "T U" {
		t.Errorf("Eintrag am Tag: %+v", day.Entries)
	}
	// über Mitternacht: der Endtag steht dabei
	night := w.entry(u, "Nachts", tdAt(9, 23, 0), tptr(tdAt(8, 1, 0)))
	w.exec(`UPDATE time_entries SET pending = true, pending_from = $2::uuid WHERE id = $1::uuid`, night, col)
	found := false
	for _, sg := range w.day(u, tdAt(2, 0, 0)).Suggestions {
		want := ""
		if sg.ID == night {
			found = true
			want = tdAt(8, 0, 0).Format("2006-01-02")
		}
		if sg.ToDay != want {
			t.Errorf("Endtag von %s: %q, erwartet %q", sg.Title, sg.ToDay, want)
		}
	}
	if !found {
		t.Error("Nachtbuchung fehlt in den Vorschlägen")
	}
}
