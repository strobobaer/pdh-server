package web

import (
	"strings"
	"testing"
	"time"
)

// Die kleinen Regeln des Lesebereichs in drei Spalten (feed_columns.go, 0.82.138).

func TestFeedBackSafe(t *testing.T) {
	long := "/" + strings.Repeat("a", feedBackMax)
	cases := []struct{ in, want string }{
		{"/faults?tab=items&open=abc", "/faults?tab=items&open=abc"},
		{"/", "/"},
		{"/a/b?x=1#z", "/a/b?x=1#z"},
		{"", ""},
		{"//evil.example/x", ""},
		{"///x", ""},
		{"/\\evil.example", ""},
		{"\\\\evil.example", ""},
		{"https://evil.example/", ""},
		{"javascript:alert(1)", ""},
		{"evil.example/x", ""},
		{"/x\ny", ""},
		{"/x\ty", ""},
		{"/x\x00", ""},
		{long, ""},
		{"/" + strings.Repeat("a", feedBackMax-1), "/" + strings.Repeat("a", feedBackMax-1)},
		{"/a b", "/a b"},
		{"/%2F%2Fevil", ""}, // decodiert „//“: abgelehnt
	}
	for _, c := range cases {
		if got := feedBackSafe(c.in); got != c.want {
			t.Errorf("feedBackSafe(%q) = %q, erwartet %q", c.in, got, c.want)
		}
	}
}

func TestFeedRowsResolve(t *testing.T) {
	cases := []struct{ own, firm, want int }{
		{0, 0, 5}, {10, 0, 10}, {0, 20, 20}, {3, 20, 3}, {7, 0, 5}, {7, 10, 10}, {0, 4, 5}, {-1, -1, 5},
	}
	for _, c := range cases {
		if got := feedRowsResolve(c.own, c.firm); got != c.want {
			t.Errorf("feedRowsResolve(%d, %d) = %d, erwartet %d", c.own, c.firm, got, c.want)
		}
	}
	for _, n := range []int{3, 5, 10, 20} {
		if !feedRowsValid(n) {
			t.Errorf("%d muss gültig sein", n)
		}
	}
	if feedRowsValid(0) || feedRowsValid(4) || feedRowsValid(200) {
		t.Error("nur 3, 5, 10 und 20 sind gültig")
	}
}

func TestFeedLimiter(t *testing.T) {
	l := newFeedLimiter(3, time.Minute)
	t0 := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if !l.allow("a", t0.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("Versuch %d muss durchgehen", i+1)
		}
	}
	if l.allow("a", t0.Add(10*time.Second)) {
		t.Error("der vierte Versuch in der Minute muss abgewiesen werden")
	}
	if !l.allow("b", t0.Add(10*time.Second)) {
		t.Error("ein anderer Schlüssel hat eigene Zählung")
	}
	if !l.allow("a", t0.Add(61*time.Second)) {
		t.Error("nach der Minute geht es wieder")
	}
	// die Grenzen aus dem Entwurf
	if feedGuestMinute.max != 10 || feedGuestMinute.window != time.Minute || feedGuestHourly.max != 200 || feedGuestHourly.window != time.Hour {
		t.Errorf("Gast-Grenzen: %d/%v und %d/%v", feedGuestMinute.max, feedGuestMinute.window, feedGuestHourly.max, feedGuestHourly.window)
	}
	if feedDeviceLimit.max != 30 || feedDeviceLimit.window != time.Minute {
		t.Errorf("Geräte-Grenze: %d/%v", feedDeviceLimit.max, feedDeviceLimit.window)
	}
}

func TestFeedAuthorPick(t *testing.T) {
	ok := map[string]bool{"zugew": true, "verant": true}
	cases := []struct {
		name     string
		assigned []string
		resp     string
		elig     map[string]bool
		want     string
	}{
		{"zugewiesen gewinnt", []string{"zugew"}, "verant", ok, "zugew"},
		{"nur verantwortlich", nil, "verant", ok, "verant"},
		{"keiner", nil, "", ok, ""},
		{"zugewiesener nicht geeignet, verantwortlich ja", []string{"weg"}, "verant", ok, "verant"},
		{"mehrere, erster geeigneter", []string{"weg", "zugew"}, "verant", ok, "zugew"},
		{"niemand geeignet", []string{"weg"}, "auch-weg", ok, ""},
	}
	for _, c := range cases {
		if got := feedAuthorPick(c.assigned, c.resp, c.elig); got != c.want {
			t.Errorf("%s: %q, erwartet %q", c.name, got, c.want)
		}
	}
}

func TestFeedMerge(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 12, 9, 8, m, 0, 0, time.Local) }
	a := []feedEntry{{Kind: "action", Text: "a1", At: at(5)}, {Kind: "action", Text: "a2", At: at(1)}}
	c := []feedEntry{{Kind: "comment", Text: "c1", At: at(3)}, {Kind: "comment", Text: "c2", At: at(9)}}
	chat := []feedEntry{{Kind: "chat", Text: "chat"}}
	out, more := feedMerge(3, 5, a, c, chat)
	got := []string{}
	for _, e := range out {
		got = append(got, e.Text)
	}
	if strings.Join(got, ",") != "c2,a1,c1" || !more {
		t.Errorf("neueste zuerst, höchstens 3: %v more=%v", got, more)
	}
	out, more = feedMerge(10, 5, a, c, chat)
	if len(out) != 5 || more || out[4].Text != "chat" {
		t.Errorf("alle fünf, Chat ohne Zeit am Ende: %d more=%v", len(out), more)
	}
	// Ursache/Lösung tragen nur die Zeichenkette
	ents := []feedEntry{{Kind: "cause", Text: "x", When: "09.12.2026 09:30"}, {Kind: "action", Text: "y", At: time.Date(2026, 12, 9, 8, 0, 0, 0, time.Local)}}
	out, _ = feedMerge(5, 2, ents)
	if out[0].Text != "x" {
		t.Errorf("Zeichenkette als Zeit: %v", out)
	}
	if _, more := feedMerge(5, 5, a); !more {
		t.Error("Gesamtzahl größer als gezeigt: more")
	}
}

func TestFeedGuestTagAndSuffix(t *testing.T) {
	es := []feedEntry{{Text: "Hallo (Gast – über Link, ohne Anmeldung)"}, {Text: "Normal"}}
	// ein Textzusatz macht nie zum Gast: nur die Spalte origin (feedBlock) setzt Guest
	if es[0].Guest || es[1].Guest || es[0].Text == "Hallo" {
		t.Errorf("Gast-Kennzeichen: %+v", es)
	}
	if got := feedDeviceSuffix("Terminal 3"); got != " (am Gerät Terminal 3)" {
		t.Errorf("Zusatz: %q", got)
	}
	if feedDeviceSuffix("  \n ") != "" {
		t.Error("leerer Name: kein Zusatz")
	}
	if strings.Contains(feedDeviceSuffix("a\nb"), "\n") {
		t.Error("Zeilenumbruch im Gerätenamen")
	}
}
