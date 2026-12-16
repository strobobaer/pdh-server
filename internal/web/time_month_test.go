package web

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestDecimalHours(t *testing.T) {
	for min, want := range map[int]string{0: "0,00", 1: "0,02", 20: "0,33", 40: "0,67", 90: "1,50", 6000: "100,00"} {
		if got := decimalHours(min); got != want {
			t.Errorf("%d min: %s, will %s", min, got, want)
		}
	}
}

// Summen aus Minuten, Monat des Beginns in Ortszeit, Reihenfolge Monat/Mitarbeiter/Kostenstelle.
func TestTimeMonthRecords(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	e := func(user, cc, start string, min int) timeMonthEntry {
		x := timeMonthEntry{userID: user, name: "N" + user, personnel: "P" + user, ccID: cc, started: at(start), minutes: min}
		if cc != "" {
			x.ccNumber, x.ccName = cc, "K"+cc
		}
		return x
	}
	got := timeMonthRecords([]timeMonthEntry{
		e("a", "100", "2026-02-02T08:00:00Z", 20),
		e("a", "100", "2026-01-31T22:59:00Z", 20), // Ortszeit 31.01. 23:59
		e("a", "100", "2026-01-31T23:00:00Z", 20), // Ortszeit 01.02. 00:00
		e("a", "", "2026-02-03T08:00:00Z", 20),
		e("b", "100", "2026-01-05T08:00:00Z", 20),
	}, loc)
	var lines []string
	for _, r := range got {
		lines = append(lines, strings.Join(r, ";"))
	}
	want := []string{
		"2026-01;Na;Pa;100;K100;0,33",
		"2026-01;Na;Pa;;Summe;0,33",
		"2026-01;Nb;Pb;100;K100;0,33",
		"2026-01;Nb;Pb;;Summe;0,33",
		"2026-02;Na;Pa;100;K100;0,67",
		"2026-02;Na;Pa;;ohne Kostenstelle;0,33",
		"2026-02;Na;Pa;;Summe;1,00",
		";Gesamtsumme;;;;1,67",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s", strings.Join(lines, "\n"))
	}
}

func TestTimeMonthButtons(t *testing.T) {
	const key = "export=monat"
	band := func(query string) bool {
		b := &BaseData{Lang: "de", Page: "time", reqPath: "/time"}
		b.reqQuery, _ = url.ParseQuery(query)
		for _, g := range pageActions(b).Band {
			for _, it := range g.Items {
				if strings.Contains(it.Href, key) {
					return true
				}
			}
		}
		return false
	}
	if !band("von=2026-01-01") {
		t.Error("Menüband ohne Monatsauswertung")
	}
	for _, tab := range []string{"laeuft", "unbestaetigt", "vergessen"} {
		if band("tab=" + tab) {
			t.Errorf("Monatsauswertung im Reiter %s", tab)
		}
	}
}
