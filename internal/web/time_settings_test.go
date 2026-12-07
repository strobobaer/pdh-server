package web

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestParseRegularDay(t *testing.T) {
	ok := []struct {
		in   string
		want int
	}{{"8", 480}, {"7,5", 450}, {"7.5", 450}, {"7:30", 450}, {" 16 ", 960}, {"1", 60}, {"8:00", 480}}
	for _, c := range ok {
		got, err := parseRegularDay(c.in)
		if err != nil || got != c.want {
			t.Errorf("%q: %d, %v (erwartet %d)", c.in, got, err, c.want)
		}
	}
	for _, in := range []string{"0,5", "16:01", "17", "", "abc", "-3", "7:75", "7:", ":30"} {
		if _, err := parseRegularDay(in); !errors.Is(err, errRegularDayRange) {
			t.Errorf("%q: Fehler %v", in, err)
		}
	}
}

func TestFmtRegularDay(t *testing.T) {
	for in, want := range map[int]string{480: "8:00", 450: "7:30", 60: "1:00", 965: "16:05"} {
		if got := fmtRegularDay(in); got != want {
			t.Errorf("%d: %q, erwartet %q", in, got, want)
		}
	}
}

func TestTimeSettingsCardRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	var buf bytes.Buffer
	_ = buf
	on := renderPage(t, tmpl, "core_settings", CoreSettingsPageData{CanTimeAdmin: true, TimeRegularDay: "8:00"})
	for _, w := range []string{`action="/core/settings/time-web"`, `name="regular_day"`, `value="8:00"`, `id="time"`} {
		if !strings.Contains(on, w) {
			t.Errorf("Karte fehlt %s", w)
		}
	}
	off := renderPage(t, tmpl, "core_settings", CoreSettingsPageData{TimeRegularDay: "8:00"})
	if strings.Contains(off, "time-web") {
		t.Error("Karte ohne Recht sichtbar")
	}
}

func TestTimeSettingsGateRule(t *testing.T) {
	g, _, _, _, ok := matchGate("POST", "/core/settings/time-web")
	if !ok || g.perm != permTimeAdmin || g.refType != gateEverywhere {
		t.Errorf("Gate-Regel: %+v ok=%v", g, ok)
	}
}
