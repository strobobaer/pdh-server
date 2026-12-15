package timecheck

import (
	"context"
	"errors"
	"testing"
	"time"

	"pdh/pkg/database"
)

// FitEdit (von der Person korrigierte Zeit) und StopRunning (laufende Zeiten beenden) passen nicht zusammen: beim
// Einpassen zählen laufende Zeiten als Belegung. Ein Aufrufer, der beides setzt, bekommt einen Fehler (keine
// Ablehnung für die Person) – bevor irgendetwas gelesen oder gesperrt wird.
func TestFitEditRejectsStopRunning(t *testing.T) {
	w := New(nil)
	ctx := context.Background()
	end := gm(60)
	o := Opts{Mode: FitEdit, StopRunning: true}
	_, err := w.Create(ctx, nil, Entry{UserID: "u", StartedAt: gm(0), EndedAt: &end}, o)
	var rf *database.Refusal
	if !errors.Is(err, errFitEditStopRunning) || errors.As(err, &rf) {
		t.Errorf("Create: %v", err)
	}
	_, err = w.Change(ctx, nil, "id", "", Change{StartedAt: gm(0), EndedAt: &end}, o)
	if !errors.Is(err, errFitEditStopRunning) || errors.As(err, &rf) {
		t.Errorf("Change: %v", err)
	}
}

// Minuten ab einem festen Bezugspunkt; Minuten dürfen gebrochen sein.
var gapBase = time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)

func gm(min float64) time.Time { return gapBase.Add(time.Duration(min * float64(time.Minute))) }

func gbusy(from, to float64) busyIv {
	iv := busyIv{Start: gm(from), End: gm(to), Kind: busyEntry}
	if to > 1e6 {
		iv.End, iv.Kind = farFuture, busyRunning
	}
	return iv
}

func TestLatestGap(t *testing.T) {
	inf := 1e9
	cases := []struct {
		name     string
		busy     []busyIv
		ok       bool
		from, to float64
	}{
		{"frei", nil, true, 0, 60},
		{"belegt ab 30 (laufend)", []busyIv{gbusy(30, inf)}, true, 0, 30},
		{"ganz belegt", []busyIv{gbusy(0, 60)}, false, 0, 0},
		{"zwei Belegungen, späteste Lücke", []busyIv{gbusy(10, 20), gbusy(40, 50)}, true, 50, 60},
		{"belegt am Ende", []busyIv{gbusy(50, 60)}, true, 0, 50},
		{"belegt 30 s am Ende", []busyIv{gbusy(59.5, 60)}, true, 0, 59.5},
		{"frei nur 30 s", []busyIv{gbusy(0.5, 60)}, false, 0, 0},
		{"Belegung endet genau am Beginn", []busyIv{gbusy(-30, 0)}, true, 0, 60},
		{"Belegung beginnt genau am Ende", []busyIv{gbusy(60, 90)}, true, 0, 60},
		{"Belegung rundherum", []busyIv{gbusy(-10, 90)}, false, 0, 0},
		{"überlappende Belegungen", []busyIv{gbusy(10, 40), gbusy(30, 55)}, true, 55, 60},
		{"späte Lücke unter 1 min, davor eine größere", []busyIv{gbusy(10, 20), gbusy(20.5, 59.5)}, true, 0, 10},
		{"unsortiert", []busyIv{gbusy(40, 50), gbusy(10, 20)}, true, 50, 60},
	}
	for _, c := range cases {
		gs, ge, ok := latestGap(gm(0), gm(60), c.busy)
		if ok != c.ok {
			t.Errorf("%s: ok = %v, erwartet %v", c.name, ok, c.ok)
			continue
		}
		if ok && (!gs.Equal(gm(c.from)) || !ge.Equal(gm(c.to))) {
			t.Errorf("%s: [%v, %v), erwartet [%v, %v)", c.name, gs.Sub(gm(0)), ge.Sub(gm(0)), gm(c.from).Sub(gm(0)), gm(c.to).Sub(gm(0)))
		}
	}
}

// Korrektur von Hand (FitEdit): längste freie Strecke im gewünschten Bereich, bei gleicher Länge die späteste.
func TestLongestGap(t *testing.T) {
	inf := 1e9
	cases := []struct {
		name     string
		busy     []busyIv
		ok       bool
		from, to float64
	}{
		{"frei", nil, true, 0, 240},
		{"belegt kurz vor Schluss", []busyIv{gbusy(180, 195)}, true, 0, 180},
		{"drei gleich lange Lücken: die späteste", []busyIv{gbusy(30, 90), gbusy(120, 210)}, true, 210, 240},
		{"längste statt späteste", []busyIv{gbusy(60, 120)}, true, 120, 240},
		{"längste vorn", []busyIv{gbusy(200, 220)}, true, 0, 200},
		{"ganz belegt", []busyIv{gbusy(0, 240)}, false, 0, 0},
		{"Belegung rundherum", []busyIv{gbusy(-10, 300)}, false, 0, 0},
		{"nur 30 s frei", []busyIv{gbusy(0, 239.5)}, false, 0, 0},
		{"laufend ab 100", []busyIv{gbusy(100, inf)}, true, 0, 100},
		{"überlappend und unsortiert", []busyIv{gbusy(150, 200), gbusy(10, 60), gbusy(40, 100)}, true, 100, 150},
		{"genau 1 min frei", []busyIv{gbusy(0, 239)}, true, 239, 240},
	}
	for _, c := range cases {
		gs, ge, ok := longestGap(gm(0), gm(240), c.busy)
		if ok != c.ok {
			t.Errorf("%s: ok = %v, erwartet %v", c.name, ok, c.ok)
			continue
		}
		if ok && (!gs.Equal(gm(c.from)) || !ge.Equal(gm(c.to))) {
			t.Errorf("%s: [%v, %v), erwartet [%v, %v)", c.name, gs.Sub(gm(0)), ge.Sub(gm(0)), gm(c.from).Sub(gm(0)), gm(c.to).Sub(gm(0)))
		}
	}
	// gewünscht nur 30 s: die Mindestlänge ist dann die gewünschte Länge
	if gs, ge, ok := longestGap(gm(0), gm(0.5), nil); !ok || !gs.Equal(gm(0)) || !ge.Equal(gm(0.5)) {
		t.Errorf("30 s gewünscht und frei: %v %v %v", gs, ge, ok)
	}
	if _, _, ok := longestGap(gm(0), gm(0), nil); ok {
		t.Error("leerer Bereich hat keine Lücke")
	}
}

func TestLatestGapShortWanted(t *testing.T) {
	// gewünscht nur 30 s: die Mindestlänge ist dann die gewünschte Länge
	if gs, ge, ok := latestGap(gm(0), gm(0.5), nil); !ok || !gs.Equal(gm(0)) || !ge.Equal(gm(0.5)) {
		t.Errorf("30 s frei: %v %v %v", gs, ge, ok)
	}
	if _, _, ok := latestGap(gm(0), gm(0), nil); ok {
		t.Error("leerer Bereich hat keine Lücke")
	}
}
