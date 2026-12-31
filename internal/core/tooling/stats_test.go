package tooling

import (
	"math/big"
	"testing"
	"time"
)

// Zahlenbeispiele je Kennzahl (Entwurf Abschnitt 13).

func statDay(month time.Month, day int) time.Time {
	return time.Date(2026, month, day, 12, 0, 0, 0, time.UTC)
}

func statPtr[T any](v T) *T { return &v }

func statUse(item, infra string, from, to time.Time, h float64) StatUse {
	return StatUse{Item: item, Infra: infra, Start: from, End: &to, Values: map[string]float64{"h": h}}
}

// statIn: Auswertung für Juni 2026, gruppiert nach Hersteller.
func statIn(items []StatItem, uses []StatUse, events ...StatEvent) StatsIn {
	return StatsIn{From: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), Items: items, Uses: uses, Events: events,
		Units: map[string][]string{"saege": {"h", "m"}, "kopf": {"h"}, "messer": {"h"}}, GroupOf: func(it StatItem, _ string) string { return it.Maker }}
}

func statOne(t *testing.T, in StatsIn) *StatRow {
	t.Helper()
	out := Stats(in)
	if len(out.Rows) != 1 {
		t.Fatalf("%d Zeilen, erwartet 1", len(out.Rows))
	}
	return out.Rows[0]
}

var saw = StatItem{ID: "w1", Kind: "saege", Form: "tool", Maker: "A", CostSeen: true, LaborSeen: true}

// Laufzeit und Laufleistung: Ein Einsatz zählt, wo er endet; Einheiten bleiben getrennt; Fehlendes wird gezählt, nicht als 0 gerechnet.
func TestStatsRun(t *testing.T) {
	a := statUse("w1", "x", statDay(5, 20), statDay(6, 2), 100) // endet im Juni: zählt ganz
	b := statUse("w1", "x", statDay(6, 5), statDay(6, 10), 50)
	b.Values["m"] = 1200
	c := statUse("w1", "x", statDay(6, 11), statDay(6, 12), 0)
	c.Values = nil                                              // ohne Wert
	d := statUse("w1", "x", statDay(6, 20), statDay(7, 1), 999) // endet im Juli
	open := StatUse{Item: "w1", Infra: "x", Start: statDay(6, 25), Values: map[string]float64{"h": 7}}
	r := statOne(t, statIn([]StatItem{saw}, []StatUse{a, b, c, d, open}))
	if h, m := r.Run["h"], r.Run["m"]; r.Uses != 3 || *h != (StatSum{150, 2, 1}) || *m != (StatSum{1200, 1, 2}) {
		t.Errorf("Einsätze %d, h %+v, m %+v", r.Uses, *h, *m)
	}
}

// Wechsel: 3 planmäßig, 1 außerplanmäßig = 25 %; Messer im Kopf haben keinen eigenen Wechsel.
func TestStatsChanges(t *testing.T) {
	var uses []StatUse
	for i := range 4 {
		u := statUse("w1", "x", statDay(6, 1+i), statDay(6, 2+i), 8)
		if u.Unplanned = i == 3; u.Unplanned {
			u.Reason = "bruch"
		}
		uses = append(uses, u)
	}
	r := statOne(t, statIn([]StatItem{saw}, uses))
	if r.Planned != 3 || r.Unplanned != 1 || r.Share() != 25 || r.Reasons["bruch"] != 1 {
		t.Errorf("planmäßig %d, außerplanmäßig %d, %v %%, Gründe %v", r.Planned, r.Unplanned, r.Share(), r.Reasons)
	}
}

// Kopf und Satz: je Art eine eigene Zeile mit eigener Laufleistung, der Wechsel zählt einmal, Messertausche am Kopf.
func TestStatsHeadAndSet(t *testing.T) {
	head, set := StatItem{ID: "k", Kind: "kopf", Form: "head", Maker: "A"}, StatItem{ID: "s", Kind: "messer", Form: "set", Maker: "A"}
	hu, su := statUse("k", "x", statDay(6, 1), statDay(6, 5), 40), statUse("s", "x", statDay(6, 1), statDay(6, 5), 40)
	su.Inside, su.Unplanned, hu.Unplanned = true, true, true
	out := Stats(statIn([]StatItem{head, set}, []StatUse{hu, su}, StatEvent{Item: "k", Action: "knives", At: statDay(6, 6), Swap: true},
		StatEvent{Item: "k", Action: "knives", At: statDay(6, 7)}))
	if len(out.Rows) != 2 {
		t.Fatalf("%d Zeilen", len(out.Rows))
	}
	k, s := out.Rows[0], out.Rows[1]
	if k.Form != "head" || k.Changes() != 1 || k.Uses != 1 || k.Run["h"].Sum != 40 || k.Swaps != 1 {
		t.Errorf("Kopf %+v", *k)
	}
	if s.Form != "set" || s.Changes() != 0 || s.Uses != 1 || s.Run["h"].Sum != 40 || len(s.Reasons) != 0 {
		t.Errorf("Satz %+v", *s)
	}
}

// Standzeit: nur zwischen zwei Schärfungen, im Zeitraum der späteren. 60+40 = 100, 80, 130: Durchschnitt 103,33, Median 100.
func TestStatsStand(t *testing.T) {
	sharp := func(at time.Time) StatEvent { return StatEvent{Item: "w1", Action: "sharpened", At: at} }
	uses := []StatUse{statUse("w1", "x", statDay(4, 1), statDay(4, 5), 500), // vor der ersten Schärfung: keine Standzeit
		statUse("w1", "x", statDay(5, 2), statDay(5, 5), 60), statUse("w1", "x", statDay(5, 6), statDay(5, 9), 40),
		statUse("w1", "x", statDay(6, 3), statDay(6, 4), 80), statUse("w1", "x", statDay(6, 11), statDay(6, 12), 130)}
	in := statIn([]StatItem{saw}, uses, sharp(statDay(5, 1)), sharp(statDay(6, 1)), sharp(statDay(6, 10)), sharp(statDay(6, 20)), sharp(statDay(6, 21)))
	l := statOne(t, in).Stand["h"]
	if l.N() != 3 || l.Missing != 0 || l.Uses != 4 || l.Median() != 100 || l.Mean() < 103.33 || l.Mean() > 103.34 {
		t.Errorf("Standzeit %+v, Mittel %v, Median %v", *l, l.Mean(), l.Median())
	}
	in.Uses[2].Values = nil // ein Wert fehlt: die ganze Standzeit fehlt
	if l := statOne(t, in).Stand["h"]; l.N() != 2 || l.Missing != 1 || l.Median() != 105 {
		t.Errorf("mit Lücke %+v, Median %v", *l, l.Median())
	}
}

// Schärfungen intern/extern, nicht mögliche gesondert, Schärfzeit und Durchlaufzeit.
func TestStatsSharpen(t *testing.T) {
	r := statOne(t, statIn([]StatItem{saw}, []StatUse{statUse("w1", "x", statDay(1, 1), statDay(1, 2), 1)},
		StatEvent{Item: "w1", Action: "sharpened", At: statDay(6, 1), Order: true, Timed: true, Minutes: 25, Days: statPtr(2)},
		StatEvent{Item: "w1", Action: "sharpened", At: statDay(6, 5), Order: true, Days: statPtr(4)}, // im Haus, keine Zeit gebucht
		StatEvent{Item: "w1", Action: "sharpened", At: statDay(6, 10), Order: true, External: true, Days: statPtr(10)},
		StatEvent{Item: "w1", Action: "back_blunt", At: statDay(6, 20), Order: true, External: true, Days: statPtr(7)},
		StatEvent{Item: "w1", Action: "sharpened", At: statDay(7, 1), External: true}))
	if r.SharpInt != 2 || r.SharpExt != 1 || r.BluntExt != 1 || r.BluntInt != 0 {
		t.Errorf("Schärfungen %+v", *r)
	}
	if r.Time != (StatSum{25, 1, 1}) {
		t.Errorf("Schärfzeit %+v", r.Time)
	}
	if r.TurnInt.Mean() != 3 || r.TurnExt.Mean() != 8.5 || r.TurnExt.N() != 2 {
		t.Errorf("Durchlaufzeit %+v %+v", r.TurnInt, r.TurnExt)
	}
}

// Schärfkosten: 12,50 außer Haus + 30 min zu 60 €/h = 30,00; was fehlt, wird genannt.
func TestStatsCost(t *testing.T) {
	uses := []StatUse{statUse("w1", "x", statDay(1, 1), statDay(1, 2), 1)}
	events := []StatEvent{
		{Item: "w1", Action: "sharpened", At: statDay(6, 1), Order: true, External: true, Cost: statPtr(12.5)},
		{Item: "w1", Action: "sharpened", At: statDay(6, 2), Order: true, Timed: true, Minutes: 30, Labor: big.NewRat(30, 1)},
		{Item: "w1", Action: "sharpened", At: statDay(6, 3), Order: true, Timed: true, Minutes: 10, Unrated: 10}, // Satz fehlt
		{Item: "w1", Action: "sharpened", At: statDay(6, 4), External: true},                                     // Betrag fehlt
		{Item: "w1", Action: "back_blunt", At: statDay(6, 5), External: true, Cost: statPtr(0.0)},                // kostenlos
		{Item: "w1", Action: "sharpened", At: statDay(6, 6)},                                                     // im Haus ohne Zeit
	}
	if r := statOne(t, statIn([]StatItem{saw}, uses, events...)); r.Cost != (StatCost{External: 12.5, Labor: 30, N: 3, NoAmount: 1, NoRate: 1, NoTime: 1}) {
		t.Errorf("Kosten %+v", r.Cost)
	}
	// Beträge anderer Schritte sind keine Schärfkosten: neue Messer, Ausmustern im Haus oder auswärts ohne Schärfauftrag (Entsorgung).
	other := []StatEvent{{Item: "w1", Action: "knives", At: statDay(6, 7), Cost: statPtr(70.0)}, {Item: "w1", Action: "retire", At: statDay(6, 8), Cost: statPtr(5.0)}}
	if r := statOne(t, statIn([]StatItem{saw}, uses, other...)); r.Cost != (StatCost{}) {
		t.Errorf("andere Beträge %+v", r.Cost)
	}
	other[1].External = true
	noLabor := saw
	noLabor.LaborSeen = false
	for _, it := range []StatItem{saw, noLabor} {
		if r := statOne(t, statIn([]StatItem{it}, uses, other...)); r.Cost != (StatCost{}) || r.Amounts != (StatCost{}) || r.RetireExt != 1 {
			t.Errorf("auswärts entsorgt %+v, %+v", r.Cost, r.Amounts)
		}
	}
	// Ergebnis eines Schärfauftrags: Der Betrag zählt, ein fehlender wird genannt
	other[1].Order = true
	if r := statOne(t, statIn([]StatItem{saw}, uses, other...)); r.Cost != (StatCost{External: 5, N: 1}) {
		t.Errorf("beim Schärfen ausgemustert %+v", r.Cost)
	}
	other[1].Cost = nil
	if r := statOne(t, statIn([]StatItem{saw}, uses, other...)); r.Cost != (StatCost{NoAmount: 1}) {
		t.Errorf("beim Schärfen ausgemustert, Betrag fehlt %+v", r.Cost)
	}
	// Ohne das Recht für die Arbeitszeit: nur Beträge, kein Lohn, kein Hinweis auf den Satz; die Minuten bleiben
	amounts := saw
	amounts.LaborSeen = false
	r := statOne(t, statIn([]StatItem{amounts}, uses, events...))
	if r.Cost != (StatCost{}) || r.Amounts != (StatCost{External: 12.5, N: 2, NoAmount: 1, NoTime: 1, Unvalued: 2}) || r.Time.Sum != 40 {
		t.Errorf("ohne Arbeitszeit in Euro %+v, %+v, Zeit %+v", r.Cost, r.Amounts, r.Time)
	}
	dear := append([]StatEvent(nil), events...)
	dear[1].Labor, dear[2].Unrated = big.NewRat(99, 1), 0
	if x := statOne(t, statIn([]StatItem{amounts}, uses, dear...)); x.Amounts != r.Amounts {
		t.Errorf("der Satz ist erkennbar: %+v", x.Amounts)
	}
	blind := saw
	blind.CostSeen = false
	if r := statOne(t, statIn([]StatItem{blind}, uses, events...)); r.Cost != (StatCost{Hidden: 6}) {
		t.Errorf("ohne Kostensicht %+v", r.Cost)
	}
}

// 1 min zu 60,90 €/h = 1,015 €, auf drei Werkzeuge verteilt: Die Summe ist genau 1,015 € und damit 1,02 €, nicht 1,01 €.
func TestStatsLaborExact(t *testing.T) {
	var items []StatItem
	var uses []StatUse
	var events []StatEvent
	for _, id := range []string{"w1", "w2", "w3"} {
		it := saw
		it.ID, it.Price = id, statPtr(0.0)
		items = append(items, it)
		uses = append(uses, statUse(id, "x", statDay(1, 1), statDay(1, 2), 1))
		events = append(events, StatEvent{Item: id, Action: "sharpened", At: statDay(6, 1), Order: true, Timed: true, Minutes: 1, Labor: big.NewRat(6090, 100*60*3)},
			StatEvent{Item: id, Action: "retire", At: statDay(6, 2)})
	}
	r := statOne(t, statIn(items, uses, events...))
	if r.Cost.Labor != 1.02 || r.Cost.N != 3 {
		t.Errorf("Arbeitszeit %+v", r.Cost)
	}
	if p := r.Per["h"]; p == nil || p.Cost != 1.015 || p.Tools != 3 {
		t.Errorf("je Einheit %+v", p)
	}
}

// Lebensdauer: Anfangsstand 200 + 300 + 100 = 600 h und 1 Schärfung; Kosten je Stunde (90 + 30) / 600 = 0,20.
func TestStatsLife(t *testing.T) {
	it := saw
	it.Price, it.Start = statPtr(90.0), map[string]float64{"h": 200}
	uses := []StatUse{statUse("w1", "x", statDay(1, 1), statDay(1, 9), 300), statUse("w1", "x", statDay(3, 1), statDay(3, 9), 100)}
	events := []StatEvent{{Item: "w1", Action: "sharpened", At: statDay(2, 1), External: true, Cost: statPtr(30.0)}, {Item: "w1", Action: "retire", At: statDay(6, 1), Reason: "alt"}}
	in := statIn([]StatItem{it}, uses, events...)
	r := statOne(t, in)
	if l, p := r.Life["h"], r.Per["h"]; l.Mean() != 600 || l.N() != 1 || l.Uses != 2 || r.LifeSharp.Mean() != 1 || p.Per() != 0.2 || p.Tools != 1 {
		t.Errorf("Lebensdauer %+v, Schärfungen %+v, je Einheit %+v", *l, r.LifeSharp, *p)
	}
	if m := r.Life["m"]; m.N() != 0 || m.Missing != 1 || r.Per["m"].Missing != 1 {
		t.Errorf("ohne Meter %+v", *m)
	}
	if r.RetireInt != 1 || r.RetireExt != 0 || r.RetireReasons["alt"] != [2]int{1, 0} {
		t.Errorf("Ausmusterung %+v", *r)
	}
	// Jede Lücke nimmt nur die Kosten je Einheit weg, nicht die Lebensdauer
	for name, change := range map[string]func(in *StatsIn){
		"Betrag fehlt":           func(in *StatsIn) { in.Events[0].Cost = nil },
		"schon vorher geschärft": func(in *StatsIn) { in.Items[0].StartSharpenings = 2 },
	} {
		in := statIn([]StatItem{it}, uses, append([]StatEvent(nil), events...)...)
		change(&in)
		if r := statOne(t, in); r.Life["h"].N() != 1 || r.Per["h"].Tools != 0 || r.Per["h"].Missing != 1 {
			t.Errorf("%s: %+v", name, *r.Per["h"])
		}
	}
	// Schärfen im Haus ohne gebuchte Zeit kostet laut PDH nichts: Der Wert bleibt, die Zahl steht dabei
	home := statIn([]StatItem{it}, uses, append([]StatEvent{{Item: "w1", Action: "sharpened", At: statDay(2, 9)}}, events...)...)
	if p := statOne(t, home).Per["h"]; p.Tools != 1 || p.Missing != 0 || p.Per() != 0.2 || p.NoTime != 1 {
		t.Errorf("ohne gebuchte Zeit: %+v", *p)
	}
	// Entsorgung außer Haus ohne Schärfauftrag: 80 € gehören nicht zu den Kosten je Einheit
	scrap := statIn([]StatItem{it}, uses, append([]StatEvent(nil), events...)...)
	scrap.Events[1].External, scrap.Events[1].Cost = true, statPtr(80.0)
	if p := statOne(t, scrap).Per["h"]; p.Tools != 1 || p.Per() != 0.2 {
		t.Errorf("mit Entsorgung: %+v", *p)
	}
	// Ohne Kostenrecht sieht es mit und ohne Kaufpreis gleich aus
	for _, price := range []*float64{it.Price, nil} {
		blind := it
		blind.CostSeen, blind.Price = false, price
		if r := statOne(t, statIn([]StatItem{blind}, uses, events...)); r.NoPrice != 0 || len(r.Per) != 0 || r.PriceHidden != 1 || r.Life["h"].N() != 1 {
			t.Errorf("Kosten nicht sichtbar: %+v", *r)
		}
	}
	for _, price := range []*float64{it.Price, nil} {
		half := it
		half.LaborSeen, half.Price = false, price
		if r := statOne(t, statIn([]StatItem{half}, uses, events...)); r.NoPrice != 0 || r.PriceHidden != 0 || len(r.Per) != 0 || r.PerHidden != 1 {
			t.Errorf("ohne Arbeitszeit in Euro: %+v", *r)
		}
	}
	in.Items[0].Price = nil
	if r := statOne(t, in); r.NoPrice != 1 || len(r.Per) != 0 || r.Life["h"].N() != 1 {
		t.Errorf("ohne Preis: %+v", *r)
	}
	in.Items[0].StartSharpenings, in.Items[0].Start = 2, nil // Anfangsstand unbekannt
	if r := statOne(t, in); r.Life["h"].N() != 0 || r.Life["h"].Missing != 1 || r.LifeSharp.Mean() != 3 {
		t.Errorf("ohne Anfangsstand: %+v", *r.Life["h"])
	}
}

// Verborgene Anlagen: Was dort geschah – Einsätze, Schärfungen, Ausmusterungen –, zählt im Zeitraum nicht. In Summen über das ganze
// Werkzeug stecken die Einsätze.
func TestStatsHidden(t *testing.T) {
	a, b := statUse("w1", "x", statDay(6, 1), statDay(6, 2), 10), statUse("w1", "fremd", statDay(6, 3), statDay(6, 4), 20)
	b.Hidden = true
	in := statIn([]StatItem{saw}, []StatUse{a, b}, StatEvent{Item: "w1", Action: "retire", At: statDay(6, 9)})
	in.GroupOf = func(_ StatItem, infra string) string { return infra }
	out := Stats(in)
	if !out.Hidden || len(out.Rows) != 1 || out.Rows[0].Group != "x" || out.Rows[0].Run["h"].Sum != 10 || out.Rows[0].RetireInt != 0 || len(out.Rows[0].Life) != 0 {
		t.Errorf("%+v", out)
	}
	back := in
	back.Uses = append(back.Uses[:2:2], statUse("w1", "x", statDay(6, 5), statDay(6, 6), 5)) // zuletzt wieder an der eigenen Anlage
	if r := statOne(t, back); r.RetireInt != 1 || r.Life["h"].Mean() != 35 {
		t.Errorf("wieder zurück: %+v", *r)
	}
	part := StatItem{ID: "p", Kind: "messer", Form: StatParts}
	if out := Stats(statIn([]StatItem{part}, nil, StatEvent{Item: "p", Action: "retire", At: statDay(6, 9), Infra: StatHidden})); !out.Hidden || len(out.Rows) != 0 {
		t.Errorf("Kleinteil: %+v", out)
	}
	in.Match = func(infra, _ string) bool { return infra == "x" }
	if out := Stats(in); len(out.Rows) != 1 || out.Rows[0].Group != "x" || out.Rows[0].RetireInt != 0 {
		t.Errorf("Filter: %+v", out.Rows)
	}
}

// Kleinteile: eigene Zeile, ein Schritt zählt als eine Position, keine Standzeit und keine Lebensdauer.
func TestStatsParts(t *testing.T) {
	p := StatItem{ID: "p", Kind: "messer", Form: StatParts, Maker: "A", CostSeen: true, LaborSeen: true}
	s := StatItem{ID: "s", Kind: "messer", Form: "set", Maker: "A", CostSeen: true}
	out := Stats(statIn([]StatItem{p, s}, []StatUse{statUse("p", "x", statDay(6, 1), statDay(6, 2), 5), statUse("s", "x", statDay(6, 1), statDay(6, 2), 7)},
		StatEvent{Item: "p", Action: "sharpened", At: statDay(6, 3), External: true, Cost: statPtr(8.0)}, StatEvent{Item: "p", Action: "sharpened", At: statDay(6, 5), External: true, Cost: statPtr(2.0)},
		StatEvent{Item: "p", Action: "retire", At: statDay(6, 6), Infra: "x"}))
	if len(out.Rows) != 2 {
		t.Fatalf("%d Zeilen", len(out.Rows))
	}
	in := statIn([]StatItem{p}, nil, StatEvent{Item: "p", Action: "sharpened", At: statDay(6, 3)}, StatEvent{Item: "p", Action: "sharpened", At: statDay(7, 3)})
	in.Match = func(infra, _ string) bool { return infra == "x" }
	if out := Stats(in); out.NoPlant != 1 || len(out.Rows) != 0 { // gehört zu keiner Anlage: fehlt, wird aber genannt
		t.Errorf("Filter nach Anlage: %+v", out)
	}
	if r := out.Rows[0]; r.Form != StatParts || r.Run["h"].Sum != 5 || r.SharpExt != 2 || r.Cost.External != 10 || r.RetireInt != 1 || len(r.Stand)+len(r.Life) != 0 {
		t.Errorf("Kleinteile %+v", *r)
	}
}
