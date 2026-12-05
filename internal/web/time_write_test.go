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

// Strecke einer gebuchten Zeit in Ortszeit des Betriebs (workLocation), Wochentag in der Sprache.
func TestTimeSpanText(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	berlin := func(mo, d, h, m int) time.Time { return time.Date(2026, time.Month(mo), d, h, m, 0, 0, workLocation) }
	utc := func(mo, d, h, m int) time.Time { return time.Date(2026, time.Month(mo), d, h, m, 0, 0, time.UTC) }
	for _, c := range []struct {
		name, lang string
		s          time.Time
		e          *time.Time
		want       string
	}{
		{"gleicher Tag", "de", berlin(12, 5, 8, 0), tptrW(berlin(12, 5, 11, 0)), "Sa 05.12. 08:00–11:00"},
		{"gleicher Tag englisch", "en", berlin(12, 5, 8, 0), tptrW(berlin(12, 5, 11, 0)), "Sat 05.12. 08:00–11:00"},
		{"über Mitternacht", "de", berlin(12, 4, 22, 0), tptrW(berlin(12, 5, 6, 0)), "Fr 04.12. 22:00 – Sa 05.12. 06:00"},
		{"laufend", "de", berlin(12, 5, 8, 0), nil, "ab Sa 05.12. 08:00"},
		// in UTC zwei Tage, in Berlin derselbe Tag
		{"Tagesgrenze UTC", "de", utc(12, 4, 23, 30), tptrW(utc(12, 5, 1, 0)), "Sa 05.12. 00:30–02:00"},
		// in UTC derselbe Tag, in Berlin über Mitternacht
		{"Mitternacht Berlin", "de", utc(12, 4, 22, 30), tptrW(utc(12, 4, 23, 30)), "Fr 04.12. 23:30 – Sa 05.12. 00:30"},
		// Zeitumstellung (29.03.2026 02:00 → 03:00): 01:30 MEZ bis 03:30 MESZ
		{"Zeitumstellung", "de", utc(3, 29, 0, 30), tptrW(utc(3, 29, 1, 30)), "So 29.03. 01:30–03:30"},
	} {
		if got := timeSpanText(c.lang, c.s, c.e); got != c.want {
			t.Errorf("%s: %q, erwartet %q", c.name, got, c.want)
		}
	}
}

// Hinweis nach dem Einpassen: nennt die gebuchte Strecke; ohne Einpassen kein Hinweis.
func TestTimeFitNote(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	s := time.Date(2026, 12, 5, 8, 0, 0, 0, workLocation)
	e := s.Add(2 * time.Hour)
	if got := timeFitNote("de", timecheck.Result{Shortened: true, StartedAt: s, EndedAt: &e}); got != "Die Zeit wurde in die freie Lücke eingepasst: gebucht ist Sa 05.12. 08:00–10:00." {
		t.Errorf("eingepasst: %q", got)
	}
	if got := timeFitNote("de", timecheck.Result{StartedAt: s, EndedAt: &e}); got != "" {
		t.Errorf("nicht eingepasst: %q", got)
	}
	if got := timeFitNote("en", timecheck.Result{Shortened: true, StartedAt: s, EndedAt: &e}); got == "" || strings.Contains(got, "eingepasst") || !strings.Contains(got, "Sat 05.12. 08:00–10:00") {
		t.Errorf("en: %q", got)
	}
	// Baustein nach dem Speichern: übersetzt (K2)
	if got := tr("en", "Gespeichert – eingepasst: %s", "X"); got == "" || strings.Contains(got, "Gespeichert") || !strings.Contains(got, "X") {
		t.Errorf("Baustein en: %q", got)
	}
}

// Zusatz für Verläufe (W1): nur bei eingepasster Zeit die gebuchte Strecke in Ortszeit, sonst nichts.
func TestTimeBookedSuffix(t *testing.T) {
	s := time.Date(2026, 12, 5, 7, 0, 0, 0, time.UTC) // 08:00 in Berlin
	e := s.Add(90 * time.Minute)
	if got := timeBookedSuffix(timecheck.Result{Shortened: true, StartedAt: s, EndedAt: &e}); got != " (gebucht: 05.12.2026 08:00–09:30)" {
		t.Errorf("eingepasst: %q", got)
	}
	if got := timeBookedSuffix(timecheck.Result{StartedAt: s, EndedAt: &e}); got != "" {
		t.Errorf("nicht eingepasst: %q", got)
	}
	if got := timeBookedSuffix(timecheck.Result{Shortened: true, Skipped: true, StartedAt: s, EndedAt: &e}); got != "" {
		t.Errorf("nichts gebucht: %q", got)
	}
}
