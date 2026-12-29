//go:build integration

package web

import (
	"strings"
	"testing"
	"time"
)

// TestAppTimeTargetGone: Die App schickt eine Zeit (auch eine später nachgesendete) auf einen Vorgang oder ein IT-Gerät, das inzwischen
// gelöscht ist: eine klare Ablehnung mit Satz, nichts gebucht – einzeln und am Team-Gerät für niemanden.
func TestAppTimeTargetGone(t *testing.T) {
	s := newAppCrewEnv(t)
	s.seed()
	at := func(h int) string { return time.Now().Add(-time.Duration(h) * time.Hour).Format("2006-01-02T15:04") }
	const gone = "01900000-0000-7000-8000-00000000dead"
	for _, crew := range [][]string{{s.uid}, {s.uid, s.other}} {
		s.pick(crew...)
		for _, body := range []map[string]any{
			{"kind": "ref", "ref_type": "ticket", "id": gone},
			{"kind": "ref", "ref_type": "fault", "id": gone},
			{"kind": "ref", "ref_type": "task", "id": gone},
			{"kind": "ref", "ref_type": "maintenance", "id": gone},
			{"kind": "it_asset", "id": gone},
		} {
			body["start"], body["end"], body["note"] = at(3), at(2), "ohne Netz erfasst"
			rec, m := s.post("/api/app/v1/time/entries", body, "")
			msg, _ := m["error"].(string)
			t.Logf("%d Person(en), %v %v: %d %v %q", len(crew), body["kind"], body["ref_type"], rec.Code, m["code"], msg)
			if rec.Code < 400 || rec.Code >= 500 || strings.TrimSpace(msg) == "" {
				t.Errorf("%v: %d %s", body, rec.Code, rec.Body.String())
			}
			if s.booked(s.uid)+s.booked(s.other) != 0 {
				t.Fatalf("%v: trotzdem gebucht", body)
			}
		}
	}
}
