package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/timecheck"
	"pdh/internal/modules/timetracking"
	"pdh/pkg/database"
)

// Hinweise der Zeiterfassung (Zeit 1): beendete, vergessene, gekürzte und schon laufende Zeiten.
func TestTimeNote(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n") // Kataloge für die Prüfung der Übersetzung
	berlin := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, workLocation) }
	for _, c := range []struct {
		name string
		res  timecheck.Result
		want string
	}{
		{"leer", timecheck.Result{}, ""},
		{"beendete Zeit", timecheck.Result{Stopped: []timecheck.Stopped{{Title: "Montage", Minutes: 30}}},
			"Die laufende Zeit „Montage“ wurde beendet."},
		{"beendete Terminal-Arbeit", timecheck.Result{Stopped: []timecheck.Stopped{{Title: "Presse 3", Work: true, Minutes: 20}}},
			"Die laufende Arbeit am Terminal „Presse 3“ wurde beendet."},
		{"vergessene Zeit", timecheck.Result{Stopped: []timecheck.Stopped{{Title: "Montage", Stale: true, StartedAt: berlin(1, 7, 0), Minutes: 450, Regular: 480}}},
			"Die Zeit „Montage“ lief seit Di 01.12. 07:00 und war vergessen – gebucht wurden nur 7:30 h bis zur Regelarbeitszeit. Bitte das Ende nachtragen."},
		{"vergessene Zeit ohne Lücke", timecheck.Result{Stopped: []timecheck.Stopped{{Title: "Montage", Stale: true, Skipped: true, StartedAt: berlin(1, 7, 0), Regular: 480}}},
			"Die Zeit „Montage“ lief seit Di 01.12. 07:00 und war vergessen – es wurde keine Zeit gebucht, die Zeit war schon anders gebucht. Bitte das Ende nachtragen."},
		{"gekürzt", timecheck.Result{Shortened: true, Minutes: 12}, "Gebucht wurden nur 12 Minuten – davor war die Zeit schon gebucht."},
		{"nichts gebucht", timecheck.Result{Skipped: true}, "Keine Zeit gebucht – die Zeit war schon anders gebucht."},
		{"läuft schon", timecheck.Result{Running: true}, "Die Zeit läuft schon."},
		{"beendete Zeit gekürzt", timecheck.Result{Stopped: []timecheck.Stopped{{Title: "A", Shortened: true, Minutes: 5}}},
			"Die laufende Zeit „A“ wurde beendet. Gebucht wurden nur 5 Minuten – davor war die Zeit schon gebucht."},
		{"beendete Zeit mit 0 Minuten", timecheck.Result{Stopped: []timecheck.Stopped{{Title: "A", Skipped: true}}},
			"Die laufende Zeit „A“ wurde beendet. Keine Zeit gebucht – die Zeit war schon anders gebucht."},
		{"mehrere", timecheck.Result{Stopped: []timecheck.Stopped{{Title: "A", Minutes: 3}, {Title: "B", Minutes: 4}}, Shortened: true, Minutes: 7},
			"Die laufende Zeit „A“ wurde beendet. Die laufende Zeit „B“ wurde beendet. Gebucht wurden nur 7 Minuten – davor war die Zeit schon gebucht."},
		{"ohne Titel", timecheck.Result{Stopped: []timecheck.Stopped{{Minutes: 3}}}, "Die laufende Zeit „…“ wurde beendet."},
	} {
		if got := timeNote("de", c.res); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	// in einer anderen Sprache der übersetzte Satz samt Wochentag der Sprache
	if got := timeNote("en", timecheck.Result{Running: true}); got == "" || got == "Die Zeit läuft schon." {
		t.Errorf("en: %q", got)
	}
}

func TestTimeWriteStatus(t *testing.T) {
	for _, c := range []struct {
		err  error
		want int
	}{
		{&database.Refusal{Msg: "Die Zeit überschneidet sich …"}, http.StatusConflict},
		{&timecheck.ConfirmNeeded{Reasons: []string{"x"}}, http.StatusConflict},
		{timecheck.ErrNotFound, http.StatusNotFound},
		{timetracking.ErrEntryNotFound, http.StatusNotFound},
		{timecheck.ErrNotRunning, http.StatusConflict},
		{errors.New("kaputt"), http.StatusInternalServerError},
	} {
		if got := timeWriteStatus(c.err); got != c.want {
			t.Errorf("%v: %d, erwartet %d", c.err, got, c.want)
		}
	}
}

func TestSetNoticeHead(t *testing.T) {
	w := httptest.NewRecorder()
	setNoticeHead(w, "")
	if _, ok := w.Header()["X-Pdh-Notice"]; ok {
		t.Error("leerer Hinweis setzt die Kopfzeile")
	}
	setNoticeHead(w, "Die laufende Zeit „Montage“ wurde beendet. "+strings.Repeat("x", 400))
	got, err := url.PathUnescape(w.Header().Get("X-PDH-Notice"))
	if err != nil || !strings.HasPrefix(got, "Die laufende Zeit „Montage“ wurde beendet.") || len([]rune(got)) > 301 {
		t.Errorf("Kopfzeile: %q %v", got, err)
	}
}

func TestTimeOptsFromForm(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/time/start-web", strings.NewReader("confirm=1&reason=+Nachtrag+"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if o := timeOptsFromForm(r, "u1"); o.ActorID != "u1" || !o.Confirm || o.Reason != "Nachtrag" || o.Mode != timecheck.Strict {
		t.Errorf("%+v", o)
	}
	r = httptest.NewRequest(http.MethodPost, "/time/start-web", nil)
	if o := timeOptsFromForm(r, "u2"); o.ActorID != "u2" || o.Confirm || o.Reason != "" {
		t.Errorf("%+v", o)
	}
}

// Das Formular kennt nur Minuten: dieselbe Minute lässt die gespeicherten Sekunden stehen.
func TestKeepSameMinute(t *testing.T) {
	os := time.Date(2026, 12, 1, 7, 0, 30, 500, time.UTC)
	oe := time.Date(2026, 12, 1, 8, 15, 45, 0, time.UTC)
	s, e := keepSameMinute(os.Truncate(time.Minute), tptrW(oe.Truncate(time.Minute)), os, &oe)
	if !s.Equal(os) || e == nil || !e.Equal(oe) {
		t.Errorf("gleiche Minute: %v %v", s, e)
	}
	ns, ne := os.Add(-time.Minute).Truncate(time.Minute), oe.Add(time.Minute).Truncate(time.Minute)
	s, e = keepSameMinute(ns, &ne, os, &oe)
	if !s.Equal(ns) || !e.Equal(ne) {
		t.Errorf("andere Minute: %v %v", s, e)
	}
	if s, e = keepSameMinute(os.Truncate(time.Minute), nil, os, &oe); !s.Equal(os) || e != nil {
		t.Errorf("Ende entfernt: %v %v", s, e)
	}
	if _, e = keepSameMinute(os, &ne, os, nil); e == nil || !e.Equal(ne) {
		t.Errorf("Ende neu: %v", e)
	}
}

func tptrW(t time.Time) *time.Time { return &t }
