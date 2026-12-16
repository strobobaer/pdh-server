package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/timecheck"
	"pdh/internal/core/users"
)

type timecheckInterval = timecheck.Interval

func TestTimeDayBoundsDST(t *testing.T) {
	for day, want := range map[string]time.Duration{"2026-03-29": 23 * time.Hour, "2026-10-25": 25 * time.Hour, "2026-12-09": 24 * time.Hour} {
		d, err := time.ParseInLocation("2006-01-02", day, workLocation)
		if err != nil {
			t.Fatal(err)
		}
		s, e := timeDayBounds(d.Add(13 * time.Hour))
		if got := e.Sub(s); got != want {
			t.Errorf("%s: Tageslänge %v, erwartet %v", day, got, want)
		}
		if l := s.In(workLocation); l.Hour() != 0 || l.Minute() != 0 || l.Format("2006-01-02") != day {
			t.Errorf("%s: Beginn %v", day, l)
		}
	}
}

func TestTimeDayIsDST(t *testing.T) {
	for day, want := range map[string]bool{"2026-03-29": true, "2026-10-25": true, "2026-12-09": false, "2026-03-28": false} {
		d, _ := time.ParseInLocation("2006-01-02", day, workLocation)
		s, e := timeDayBounds(d.Add(13 * time.Hour))
		if got := timeDayIsDST(s, e); got != want {
			t.Errorf("%s: dst %v, erwartet %v", day, got, want)
		}
	}
}

func TestTimeDayAxis(t *testing.T) {
	if a := timeDayAxis(nil); a != [2]int{360, 1080} {
		t.Errorf("leer: %v", a)
	}
	if a := timeDayAxis([]timeDayEntry{{FromMin: 5*60 + 10, ToMin: 19*60 + 20}}); a != [2]int{300, 1200} {
		t.Errorf("erweitert: %v", a)
	}
	if a := timeDayAxis([]timeDayEntry{{FromMin: 0, ToMin: 1440}}); a != [2]int{0, 1440} {
		t.Errorf("ganzer Tag: %v", a)
	}
}

func TestTimeDayKindFleet(t *testing.T) {
	plant, it, other := "plant", "it_asset", "other"
	cases := []struct {
		ref    string
		target *string
		typ    string
		want   string
	}{
		{"production", &plant, "vehicle", "Fuhrpark"},
		{"production", &plant, "trailer", "Fuhrpark"},
		{"production", &plant, "line", "Anlage"},
		{"production", &it, "", "IT"},
		{"production", &other, "", "Sonstiges"},
		{"task", nil, "", "Aufgabe"},
		{"fault", nil, "", "Störung"},
		{"production", nil, "", "Sonstiges"},
	}
	for _, c := range cases {
		if got := timeDayKind(c.ref, c.target, c.typ); got != c.want {
			t.Errorf("%s/%v/%s: %q, erwartet %q", c.ref, c.target, c.typ, got, c.want)
		}
	}
}

func TestTimeDayMinuteClamp(t *testing.T) {
	d, _ := time.ParseInLocation("2006-01-02", "2026-12-09", workLocation)
	s, e := timeDayBounds(d)
	if m := timeDayMinute(s.Add(-2*time.Hour), s, e); m != 0 {
		t.Errorf("Vortag: %d", m)
	}
	if m := timeDayMinute(e, s, e); m != 1440 {
		t.Errorf("Tagesende: %d", m)
	}
	if m := timeDayMinute(s.Add(7*time.Hour+30*time.Minute), s, e); m != 450 {
		t.Errorf("07:30: %d", m)
	}
	if c := timeDayClock(1440); c != "24:00" {
		t.Errorf("Uhr: %s", c)
	}
}

// Nachbesserung 0.82.142: Sekunden aus Start/Stopp – Belegung endet aufgerundet, Lücke beginnt aufgerundet.
func TestTimeDayGapsSeconds(t *testing.T) {
	d, _ := time.ParseInLocation("2006-01-02", "2026-12-09", workLocation)
	s, e := timeDayBounds(d)
	stop := s.Add(10*time.Hour + 15*time.Minute + 42*time.Second)
	if m := timeDayMinuteUp(stop, s, e); m != 10*60+16 {
		t.Errorf("Ende 10:15:42 aufgerundet: %d", m)
	}
	if m := timeDayMinuteUp(s.Add(10*time.Hour), s, e); m != 600 {
		t.Errorf("volle Minute bleibt: %d", m)
	}
	gaps := timeDayGapsOf([]timecheckInterval{{Start: stop, End: s.Add(11*time.Hour + 30*time.Second)}}, s, e)
	if len(gaps) != 1 || gaps[0].FromMin != 616 || gaps[0].ToMin != 660 || gaps[0].Min != 44 || gaps[0].From != "10:16" {
		t.Errorf("Lücke mit Sekunden: %+v", gaps)
	}
}

// Nachbesserung 0.82.142: Lücke bis Tagesende endet bei 1440 (das Fenster bucht bis 00:00 des Folgetags).
func TestTimeDayGapsDayEnd(t *testing.T) {
	d, _ := time.ParseInLocation("2006-01-02", "2026-12-08", workLocation)
	s, e := timeDayBounds(d)
	gaps := timeDayGapsOf([]timecheckInterval{{Start: s.Add(23*time.Hour + 30*time.Minute), End: e}}, s, e)
	if len(gaps) != 1 || gaps[0].ToMin != 1440 || gaps[0].To != "24:00" || gaps[0].Min != 30 {
		t.Errorf("Lücke bis Mitternacht: %+v", gaps)
	}
}

// Nachbesserung 0.82.142: In der doppelten Stunde der Rückstellung (25.10.2026) liegt das Ende einer Lücke in
// Wanduhr-Minuten vor dem Anfang – sie fällt weg statt als „Bis liegt vor Von“ angeboten zu werden.
func TestTimeDayGapsDSTFold(t *testing.T) {
	d, _ := time.ParseInLocation("2006-01-02", "2026-10-25", workLocation)
	s, e := timeDayBounds(d)
	// 02:40 MESZ = 00:40 UTC, 02:10 MEZ = 01:10 UTC (30 min später)
	from := time.Date(2026, 10, 25, 0, 40, 0, 0, time.UTC)
	to := time.Date(2026, 10, 25, 1, 10, 0, 0, time.UTC)
	if f, z := timeDayMinute(from, s, e), timeDayMinute(to, s, e); f <= z {
		t.Fatalf("Testannahme: Wanduhr %d vor %d", f, z)
	}
	if gaps := timeDayGapsOf([]timecheckInterval{{Start: from, End: to}}, s, e); len(gaps) != 0 {
		t.Errorf("Lücke in der doppelten Stunde: %+v", gaps)
	}
}

func TestTimeDayRouteRegistered(t *testing.T) {
	b, err := os.ReadFile("handler.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, need := range []string{`r.Get("/time/day", h.TimeDayWeb)`, `r.Get("/time/refs", h.TimeRefsWeb)`} {
		if !strings.Contains(string(b), need) {
			t.Errorf("handler.go: %s fehlt", need)
		}
	}
}

func TestTimeDaySystemUserNoDB(t *testing.T) {
	h := &Handler{}
	for _, target := range []string{"/time/day", "/time/refs"} {
		req := httptest.NewRequest("GET", target, nil)
		req = withUserCtx(req, &users.User{ID: "u1", IsSystemUser: true})
		rec := httptest.NewRecorder()
		if target == "/time/day" {
			h.TimeDayWeb(rec, req)
		} else {
			h.TimeRefsWeb(rec, req)
		}
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "Nicht für das Terminal.") {
			t.Errorf("%s: %d %s", target, rec.Code, rec.Body.String())
		}
	}
}

func TestTimeDayInvalidAndFuture(t *testing.T) {
	h := &Handler{}
	tomorrow := time.Now().In(workLocation).AddDate(0, 0, 1).Format("2006-01-02")
	for _, d := range []string{"kaputt", "2026-13-40", tomorrow} {
		req := httptest.NewRequest("GET", "/time/day?d="+d, nil)
		req = withUserCtx(req, &users.User{ID: "u1"})
		rec := httptest.NewRecorder()
		h.TimeDayWeb(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", d, rec.Code, rec.Body.String())
		}
	}
}
