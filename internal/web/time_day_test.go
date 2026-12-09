package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
)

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
