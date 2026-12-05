package main

import (
	"reflect"
	"testing"
	"time"
)

func TestParseArgs(t *testing.T) {
	cases := []struct {
		in   []string
		mode mode
		hwnd uintptr
	}{
		{nil, modeConfig, 0},
		{[]string{"/s"}, modeShow, 0},
		{[]string{"/S"}, modeShow, 0},
		{[]string{"-s"}, modeShow, 0},
		{[]string{"/c"}, modeConfig, 0},
		{[]string{"/c:1234"}, modeConfig, 1234},
		{[]string{"/p", "5678"}, modePreview, 5678},
		{[]string{"/p:5678"}, modePreview, 5678},
		{[]string{"/P", "42"}, modePreview, 42},
		{[]string{"/p"}, modeConfig, 0},
		{[]string{"--fenster", "/s"}, modeShow, 0},
	}
	for _, c := range cases {
		m, h := parseArgs(c.in)
		if m != c.mode || h != c.hwnd {
			t.Errorf("%v: %v/%d, want %v/%d", c.in, m, h, c.mode, c.hwnd)
		}
	}
}

func TestParseLaborFlags(t *testing.T) {
	in := []string{"--fenster", "--dauer=3s", "/s"}
	rest, small, limit := parseLaborFlags(in, true)
	if !reflect.DeepEqual(rest, []string{"/s"}) || !small || limit != 3*time.Second {
		t.Errorf("Laborbau: %v %v %v", rest, small, limit)
	}
	if _, _, limit := parseLaborFlags([]string{"--dauer=60s", "/s"}, true); limit != laborDurationMax {
		t.Errorf("über 5 s nicht gekappt: %v", limit)
	}
	if _, _, limit := parseLaborFlags([]string{"--dauer", "kaputt", "/s"}, true); limit != laborDurationMax {
		t.Errorf("ungültige Dauer: %v", limit)
	}
	rest, small, limit = parseLaborFlags(in, false)
	if !reflect.DeepEqual(rest, []string{"/s"}) || small || limit != 0 {
		t.Errorf("Auslieferung: %v %v %v", rest, small, limit)
	}
}
