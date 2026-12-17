package readings

import (
	"strings"
	"testing"
	"time"
)

func fp(v float64) *float64 { return &v }

func TestJudgePlausible(t *testing.T) {
	at := time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)
	cases := []struct {
		name     string
		c        Config
		num, prv float64
		bad      bool
		want     []string // Teile des Texts
	}{
		{"innerhalb Prozent", Config{Unit: "bar", PlausPct: fp(20)}, 4.8, 4, false, nil},
		{"genau auf der Grenze", Config{Unit: "bar", PlausPct: fp(20)}, 4.8, 4.0, false, nil},
		{"über Prozent", Config{Unit: "bar", PlausPct: fp(20)}, 5.0, 4, true, []string{"Vorwert 4 bar (17.12.)", "erlaubt ±20 %"}},
		{"unter Prozent nach unten", Config{Unit: "bar", PlausPct: fp(20)}, 3.0, 4, true, []string{"±20 %"}},
		{"absolut", Config{Unit: "bar", PlausAbs: fp(0.5)}, 4.8, 4, true, []string{"erlaubt ±0,5 bar"}},
		{"absolut innerhalb", Config{Unit: "bar", PlausAbs: fp(0.5)}, 4.4, 4, false, nil},
		{"beide verletzt", Config{Unit: "bar", PlausPct: fp(10), PlausAbs: fp(0.1)}, 5, 4, true, []string{"±10 % und ±0,1 bar"}},
		{"Vorwert 0: Prozent entfällt", Config{Unit: "bar", PlausPct: fp(10)}, 5, 0, false, nil},
		{"Vorwert 0: absolut greift", Config{Unit: "bar", PlausPct: fp(10), PlausAbs: fp(1)}, 5, 0, true, []string{"±1 bar"}},
		{"Min/Max", Config{Unit: "bar", Min: fp(1), Max: fp(4)}, 4.5, 4, true, []string{"außerhalb 1–4 bar"}},
		{"nur Max", Config{Unit: "bar", Max: fp(4)}, 4.5, 4, true, []string{"über dem Maximum 4 bar"}},
		{"nur Min", Config{Unit: "bar", Min: fp(1)}, 0.5, 4, true, []string{"unter dem Minimum 1 bar"}},
		{"nichts angegeben", Config{Unit: "bar"}, 100, 4, false, nil},
	}
	for _, tc := range cases {
		bad, text := judgePlausible(tc.c, tc.num, tc.prv, at)
		if bad != tc.bad {
			t.Errorf("%s: bad = %v, will %v (%q)", tc.name, bad, tc.bad, text)
		}
		for _, w := range tc.want {
			if !strings.Contains(text, w) {
				t.Errorf("%s: %q enthält %q nicht", tc.name, text, w)
			}
		}
		if !tc.bad && text != "" {
			t.Errorf("%s: Text ohne Verletzung: %q", tc.name, text)
		}
	}
}
