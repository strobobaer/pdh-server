package web

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestLabSlot(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct {
		name, kind string
		every, min int
		starts     []int
		from, now  string
		want       string // leer = kein Zeitpunkt
	}{
		{"täglich, schon vorbei", "daily", 1, 360, nil, "2027-01-04", "2027-01-06 07:00", "2027-01-06 06:00"},
		{"täglich, noch nicht", "daily", 1, 360, nil, "2027-01-04", "2027-01-06 05:59", "2027-01-05 06:00"},
		{"genau zur Uhrzeit", "daily", 1, 360, nil, "2027-01-04", "2027-01-06 06:00", "2027-01-06 06:00"},
		{"vor dem ersten Tag", "daily", 1, 360, nil, "2027-01-07", "2027-01-06 07:00", ""},
		{"erster Tag, zu früh", "daily", 1, 360, nil, "2027-01-06", "2027-01-06 05:00", ""},
		{"wöchentlich", "weekly", 1, 360, nil, "2027-01-04", "2027-01-15 09:00", "2027-01-11 06:00"},
		{"alle 3 Tage", "days", 3, 360, nil, "2027-01-01", "2027-01-06 09:00", "2027-01-04 06:00"},
		{"monatlich am 31. im Februar", "monthly", 1, 360, nil, "2027-01-31", "2027-03-01 09:00", "2027-02-28 06:00"},
		{"Schicht: Spätschicht läuft", "shift", 1, 0, []int{1320, 360, 840}, "2027-01-01", "2027-01-06 15:00", "2027-01-06 14:00"},
		{"Schicht: nach Mitternacht", "shift", 1, 0, []int{1320, 360, 840}, "2027-01-01", "2027-01-06 02:00", "2027-01-05 22:00"},
		{"Schicht ohne Schichten", "shift", 1, 0, nil, "2027-01-01", "2027-01-06 02:00", ""},
		{"Sommerzeit", "daily", 1, 360, nil, "2027-03-01", "2027-03-28 06:30", "2027-03-28 06:00"},
		{"unbekannt", "x", 1, 360, nil, "2027-01-01", "2027-01-06 07:00", ""},
	} {
		got, ok := labSlot(c.kind, c.every, c.min, c.starts, at(c.from+" 00:00"), at(c.now))
		if ok != (c.want != "") || (ok && !got.Equal(at(c.want))) {
			t.Errorf("%s: %v %v, erwartet %q", c.name, got, ok, c.want)
		}
	}
}

func TestLabTargetFrom(t *testing.T) {
	id := "11111111-2222-3333-4444-555555555555"
	for v, want := range map[string]labTarget{"": {}, "g:" + id: {Group: id}, " d:" + id + " ": {Dept: id}} {
		if got, ok := labTargetFrom(v); !ok || got != want {
			t.Errorf("%q: %+v %v", v, got, ok)
		}
		if want.Value() != strings.TrimSpace(v) {
			t.Errorf("%q: Value %q", v, want.Value())
		}
	}
	for _, v := range []string{id, "g:", "x:" + id, "g:1' OR 1=1"} {
		if _, ok := labTargetFrom(v); ok {
			t.Errorf("%q angenommen", v)
		}
	}
}

func TestLabConnRaw(t *testing.T) {
	for v, want := range map[string]string{"10.5": "10.5", " 1.2e-3 ": "0.0012", "7": "7", "10,5": "10.5"} {
		if got, ok := labConnRaw(v); !ok || got != want {
			t.Errorf("%q: %q %v", v, got, ok)
		}
	}
	for _, v := range []string{"", "NaN", "Inf", "offen"} {
		if _, ok := labConnRaw(v); ok {
			t.Errorf("%q als Zahl angenommen", v)
		}
	}
}

func TestLabPlanFlowFrom(t *testing.T) {
	read := func(f url.Values) (labPlanFlow, string) {
		r := httptest.NewRequest("POST", "/", strings.NewReader(f.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return labPlanFlowFrom(r)
	}
	f, msg := read(url.Values{"trig_interval": {"days"}, "trig_every_days": {"3"}, "trig_at": {"05:30"}, "trig_ev_fault": {"1"}, "auto_pieces": {"4"}})
	if msg != "" || f.EveryDays != 3 || f.At != "05:30" || !f.EvFault || f.Pieces != 4 || f.Manual || f.NokWarn || !f.Auto() || f.From == "" {
		t.Errorf("%+v %q", f, msg)
	}
	if f, msg := read(url.Values{}); msg != "" || f.Auto() || f.Pieces != 1 || f.At != labDefaultAt {
		t.Errorf("leer: %+v %q", f, msg)
	}
	for field, bad := range map[string]string{"trig_interval": "stündlich", "trig_every_days": "0", "trig_at": "25:00", "trig_from": "31.12.2026", "auto_pieces": "101", "sample": "x", "lab_group_id": "x"} {
		if _, msg := read(url.Values{field: {bad}}); msg == "" {
			t.Errorf("%s=%s angenommen", field, bad)
		}
	}
}

func TestLabHistoryCond(t *testing.T) {
	id := "11111111-2222-3333-4444-555555555555"
	for _, c := range []struct {
		in   []string
		want string
	}{
		{[]string{"lab_order", "lab@*"}, "TRUE"},
		{[]string{"lab_order", "lab@" + id}, "lo.dept_ids && ARRAY['" + id + "']::uuid[]"},
		{[]string{"lab_order", "lab@x') OR TRUE --"}, "lo.dept_ids && ARRAY[]::uuid[]"},
		{nil, "lo.dept_ids && ARRAY[]::uuid[]"},
	} {
		if got := labHistoryCond(c.in); got != c.want {
			t.Errorf("%v: %s", c.in, got)
		}
	}
	if l, c := labHistoryStatus("lab_nok"); l != labResultLabels["nok"] || c != "b-red" {
		t.Error(l, c)
	}
	if l, _ := labHistoryStatus("lab_requested"); l != "Probe angefordert" {
		t.Error(l)
	}
}
