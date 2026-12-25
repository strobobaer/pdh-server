package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/timetracking"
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
		x := timeMonthEntry{userID: user, name: "N" + user, personnel: "P" + user, ccID: cc, started: at(start), minutes: min,
			split: timeSplit{Prod: min / 2, Free: [4]int{min / 2}}}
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
	}, loc, timeFactors{150, 100, 100, 100})
	var lines []string
	for _, r := range got {
		lines = append(lines, strings.Join(r, ";"))
	}
	want := []string{
		"2026-01;Na;Pa;100;K100;0,33;0,17;0,17;0,42",
		"2026-01;Na;Pa;;Summe;0,33;0,17;0,17;0,42",
		"2026-01;Nb;Pb;100;K100;0,33;0,17;0,17;0,42",
		"2026-01;Nb;Pb;;Summe;0,33;0,17;0,17;0,42",
		"2026-02;Na;Pa;100;K100;0,67;0,33;0,33;0,83",
		"2026-02;Na;Pa;;ohne Kostenstelle;0,33;0,17;0,17;0,42",
		"2026-02;Na;Pa;;Summe;1,00;0,50;0,50;1,25",
		";Gesamtsumme;;;;1,67;0,83;0,83;2,08",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s", strings.Join(lines, "\n"))
	}
}

// Export der Zeitbuchungen: eigene Spalte „Kostenstelle“ mit „Nummer Name“, getrennt von der Anlage.
func TestTimeCSVRecordCostCenter(t *testing.T) {
	min := 30
	mk := func() timeListRow {
		infra := "i1"
		return timeListRow{e: &timetracking.TimeEntry{UserName: "Ute", Description: "Arbeit", StartedAt: time.Date(2026, 3, 2, 8, 0, 0, 0, workLocation),
			DurationMin: &min, InfrastructureID: &infra}, origin: "pdh"}
	}
	col := -1
	for i, h := range timeCSVHead {
		if h == "Kostenstelle" {
			col = i
		}
		if h == "Anlage / Kostenstelle" {
			t.Error("Spalte „Anlage / Kostenstelle“ soll „Anlage“ heißen")
		}
	}
	if col < 0 {
		t.Fatal("Spalte Kostenstelle fehlt")
	}
	for label, want := range map[string]string{"4711 Presswerk": "4711 Presswerk", "": timeNoCostCenter} {
		rec := timeCSVRecord(mk(), map[string]string{"i1": "Werk › Halle"}, label)
		if len(rec) != len(timeCSVHead) {
			t.Fatalf("%d Zellen, %d Spalten", len(rec), len(timeCSVHead))
		}
		if rec[col] != want || rec[col-1] != "Werk › Halle" {
			t.Errorf("Kostenstelle %q, Anlage %q – will %q", rec[col], rec[col-1], want)
		}
	}
	// Kostenstellennamen sind Nutzerdaten: Formelanfänge werden entschärft
	if got := listCSVCell("=1+1 Test"); got == "=1+1 Test" {
		t.Error("Formelzeichen am Zellanfang nicht entschärft")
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
