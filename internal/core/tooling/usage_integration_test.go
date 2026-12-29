//go:build integration

package tooling

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// hours: Einheit Betriebsstunden, für die Art e.kind mit Intervall eingerichtet; field = Zähler der Einsatzstelle.
func (e *env) hours(every float64) (unit, field string) {
	e.t.Helper()
	unit = e.id(`SELECT id::text FROM tooling_units WHERE name = 'Betriebsstunden'`)
	if err := e.tx(func(tx pgx.Tx) error {
		return SetKindUnits(context.Background(), tx, e.kind, []KindUnit{{UnitID: unit, Main: true, Every: &every}})
	}); err != nil {
		e.t.Fatal(err)
	}
	set := e.id(`INSERT INTO field_sets (name, module) VALUES ('WZ-Satz ' || gen_random_uuid(), 'infrastructure') RETURNING id::text`)
	field = e.id(`INSERT INTO field_defs (field_set_id, name, field_type, unit) VALUES ($1, 'Zähler', 'number', 'h') RETURNING id::text`, set)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM field_sets WHERE id = $1`, set)
	})
	return unit, field
}

func (e *env) source(unit, field string) {
	e.id(`INSERT INTO tooling_place_sources (place_id, unit_id, field_id) VALUES ($1, $2, $3) RETURNING place_id::text`, e.place, unit, field)
}

func (e *env) reading(field string, v float64, at time.Time, reset bool) string {
	return e.id(`INSERT INTO asset_readings (infrastructure_id, field_id, value, value_num, measured_at, meter_reset) VALUES ($1, $2, $3::float8::text, $3, $4, $5) RETURNING id::text`,
		e.infra, field, v, at, reset)
}

func (e *env) open(use string) UseState {
	e.t.Helper()
	list, err := OpenStates(context.Background(), e.pool, time.Now(), `u.id = $2::uuid`, use)
	if err != nil {
		e.t.Fatal(err)
	}
	if len(list) != 1 {
		e.t.Fatalf("%d Einsätze, erwartet 1", len(list))
	}
	return list[0]
}

func num(v float64) *float64 { return &v }

func days(d int) time.Time { return time.Now().Add(-time.Duration(d) * 24 * time.Hour) }

func (e *env) note(in NoteInput) error {
	e.t.Helper()
	if in.Stamp == "" {
		in.Stamp = e.stamp(in.UseID)
	}
	in.By = e.user
	return e.tx(func(tx pgx.Tx) error { return NoteValues(context.Background(), tx, in) })
}

func (e *env) wantSuggest(use string, want float64, exact bool) UseState {
	e.t.Helper()
	st := e.open(use)
	u := st.Units[0]
	if c := u.Suggest(); c == nil || *c != want || u.MeterExact != exact {
		got := "nichts"
		if c != nil {
			got = strconv.FormatFloat(*c, 'f', -1, 64)
		}
		e.t.Fatalf("Vorschlag %s (genau: %v), erwartet %v (genau: %v)", got, u.MeterExact, want, exact)
	}
	return st
}

// Ein Stand vor dem Einbau zählt nicht mit: gezählt wird ab dem ersten Stand danach, als „mindestens“. Der Vorschlag allein
// macht nichts fällig und ersetzt keinen eingetragenen Stand.
func TestUsageMeterSuggestion(t *testing.T) {
	e := newEnv(t)
	unit, field := e.hours(200)
	e.source(unit, field)
	use := e.mustChange(ChangeInput{In: e.item(NewItem{}), At: days(10)}).InUse

	e.reading(field, 9000, days(11), false) // bis zum Einbau liefen noch andere Stunden
	e.reading(field, 9800, days(9), false)
	if c := e.open(use).Units[0].Suggest(); c != nil {
		t.Fatalf("mit nur einem Stand nach dem Einbau gibt es keinen Vorschlag, bekam %v", *c)
	}
	e.reading(field, 9950, days(6), false)
	e.reading(field, 0, days(5), true)
	e.reading(field, 40, days(2), false)
	st := e.wantSuggest(use, 190, false)
	if u := st.Units[0]; u.MeterStartAt == nil || u.MeterStartAt.Before(days(10)) || u.MeterEndAt == nil {
		t.Fatalf("Anfangs- und Endstand fehlen: %+v", u)
	}
	if level, _ := st.Level(time.Now()); level != LevelNone || st.LikelyDue(time.Now()) || !st.Missing(time.Now()) {
		t.Fatalf("Vorschlag zählt als Tatsache: Stufe %q, fehlt %v", level, st.Missing(time.Now()))
	}
	e.reading(field, 60, days(1), false)
	st = e.wantSuggest(use, 210, false)
	if level, _ := st.Level(time.Now()); level != LevelNone || !st.LikelyDue(time.Now()) || !st.Missing(time.Now()) {
		t.Fatal("über der Grenze: nur „laut Zähler voraussichtlich fällig“")
	}
	if n := e.id(`SELECT COUNT(*)::text FROM tooling_use_values WHERE use_id = $1`, use); n != "0" {
		t.Fatal("der Vorschlag darf nicht von selbst gespeichert werden")
	}
	// Zwischenstand von Hand geht vor, danach zählt der Zähler ab dem nächsten Stand weiter.
	if err := e.note(NoteInput{UseID: use, Values: Values{unit: num(150)}}); err != nil {
		t.Fatal(err)
	}
	st = e.open(use)
	if v, ok := st.Units[0].Total(); !ok || v != 150 || st.Units[0].Suggest() != nil || st.LikelyDue(time.Now()) || st.Missing(time.Now()) {
		t.Fatalf("Zwischenstand %v %v", v, ok)
	}
}

// Nur ein Stand genau zum Einbau zählt voll.
func TestUsageMeterExactStart(t *testing.T) {
	e := newEnv(t)
	unit, field := e.hours(200)
	e.source(unit, field)
	at := days(10).Truncate(time.Minute)
	use := e.mustChange(ChangeInput{In: e.item(NewItem{}), At: at}).InUse
	e.reading(field, 90, days(12), false)
	e.reading(field, 100, at.Add(20*time.Second), false)
	e.reading(field, 130, days(3), false)
	e.wantSuggest(use, 30, true)
}

// Ein Zähler mit anderer oder ohne Einheit liefert keinen Vorschlag.
func TestUsageMeterUnitMustFit(t *testing.T) {
	e := newEnv(t)
	unit, field := e.hours(200)
	e.source(unit, field)
	use := e.mustChange(ChangeInput{In: e.item(NewItem{}), At: days(10)}).InUse
	e.reading(field, 1, days(9), false)
	e.reading(field, 5, days(8), false)
	e.wantSuggest(use, 4, false)
	for _, wrong := range []string{"Stk", "min", ""} {
		e.exec(`UPDATE field_defs SET unit = $2 WHERE id = $1`, field, wrong)
		if c := e.open(use).Units[0].Suggest(); c != nil {
			t.Errorf("Zähler in %q ergibt %v Stunden", wrong, *c)
		}
	}
	for _, c := range []struct {
		meter, name, short string
		want               bool
	}{{"h", "Betriebsstunden", "h", true}, {"Std.", "Betriebsstunden", "h", true}, {"m³", "Kubikmeter", "m³", true}, {"m3", "Kubikmeter", "m³", true},
		{"m", "Kubikmeter", "m³", false}, {"Stück", "Stück", "Stk", true}, {"Stk", "Betriebsstunden", "h", false}, {"", "", "", false}, {"Hub", "Hub", "", true}} {
		if UnitFits(c.meter, c.name, c.short) != c.want {
			t.Errorf("%q für %q/%q: %v", c.meter, c.name, c.short, !c.want)
		}
	}
}

// Wer mit einem alten Stand der Laufleistung bucht, wird abgelehnt; dieselben Werte noch einmal schaden nicht.
func TestUsageStale(t *testing.T) {
	e := newEnv(t)
	unit, _ := e.hours(200)
	use := e.mustChange(ChangeInput{In: e.item(NewItem{}), At: days(3)}).InUse
	old := e.stamp(use)
	if err := e.note(NoteInput{UseID: use, Values: Values{unit: num(10)}}); err != nil {
		t.Fatal(err)
	}
	if err := e.note(NoteInput{UseID: use, Stamp: old, Values: Values{unit: num(12)}}); !errors.Is(err, ErrStale) {
		t.Fatalf("fremder Stand überschrieben: %v", err)
	}
	if err := e.note(NoteInput{UseID: use, Stamp: old, Values: Values{unit: num(10)}}); err != nil {
		t.Fatalf("Wiederholung derselben Eingabe: %v", err)
	}
	if _, err := e.change1(ChangeInput{ExpectUse: use, Stamp: old, OutTo: ToWaiting, At: ago(1), Values: Values{unit: num(12)}}); !errors.Is(err, ErrStale) {
		t.Fatalf("Wechsel mit altem Stand: %v", err)
	}
	now := e.stamp(use)
	e.mustChange(ChangeInput{ExpectUse: use, OutTo: ToWaiting, At: time.Now()})
	if err := e.note(NoteInput{UseID: use, Stamp: now, Values: Values{unit: num(12)}}); !errors.Is(err, ErrStale) {
		t.Fatalf("Zwischenstand nach dem Ausbau durch andere: %v", err)
	}
}

// Das Zurücknehmen des Ausbaus bringt den Zwischenstand samt Zeitpunkt und Herkunft zurück.
func TestUndoRestoresValues(t *testing.T) {
	e := newEnv(t)
	unit, field := e.hours(200)
	e.source(unit, field)
	it := e.item(NewItem{})
	use := e.mustChange(ChangeInput{In: it, At: days(10)}).InUse
	e.reading(field, 100, days(9), false)
	e.reading(field, 130, days(4), false)
	if err := e.note(NoteInput{UseID: use, Values: Values{unit: num(30)}, Taken: Taken{unit: true}}); err != nil {
		t.Fatal(err)
	}
	const stand = `SELECT concat_ws(' ', value, source, start_reading_id, end_reading_id, noted_at, noted_by) FROM tooling_use_values WHERE use_id = $1`
	before := e.id(stand, use)
	e.mustChange(ChangeInput{ExpectUse: use, OutTo: ToWaiting, At: ago(2), Values: Values{unit: num(77)}})
	if e.id(stand, use) == before {
		t.Fatal("Endstand nicht gespeichert")
	}
	if err := e.undo(it, false); err != nil {
		t.Fatal(err)
	}
	if got := e.id(stand, use); got != before {
		t.Fatalf("Zwischenstand %q, vorher %q", got, before)
	}
	// Ohne Zwischenstand davor ist danach auch keiner da.
	e.exec(`DELETE FROM tooling_use_values WHERE use_id = $1`, use)
	e.mustChange(ChangeInput{ExpectUse: use, OutTo: ToWaiting, At: ago(1), Values: Values{unit: num(77)}})
	if err := e.undo(it, false); err != nil {
		t.Fatal(err)
	}
	if n := e.id(`SELECT COUNT(*)::text FROM tooling_use_values WHERE use_id = $1`, use); n != "0" {
		t.Fatal("Endstand blieb nach dem Zurücknehmen stehen")
	}
}

// Eine entfernte Einheit wird abgelehnt statt still verworfen; frühere Werte bleiben sichtbar. 0 ist ein Wert.
func TestUsageUnitRemovedAndZero(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	unit, _ := e.hours(200)
	it := e.item(NewItem{})
	use := e.mustChange(ChangeInput{In: it, At: days(3)}).InUse
	if err := e.note(NoteInput{UseID: use, Values: Values{unit: num(0)}}); err != nil {
		t.Fatal(err)
	}
	if v, ok := e.open(use).Units[0].Total(); !ok || v != 0 {
		t.Fatalf("0 von Hand gilt als erfasst: %v %v", v, ok)
	}
	e.mustChange(ChangeInput{ExpectUse: use, OutTo: ToStock, At: days(2), Values: Values{unit: num(0)}})
	use = e.mustChange(ChangeInput{In: it, At: days(1)}).InUse
	if u := e.open(use).Units[0]; u.PriorKnown != 1 || u.PriorMissing != 0 {
		t.Fatalf("0 beim Ausbau gilt als erfasst: %+v", u)
	}
	if v, ok := e.open(use).Units[0].Total(); !ok || v != 0 {
		t.Fatalf("Summe %v %v", v, ok)
	}
	if err := e.tx(func(tx pgx.Tx) error { return SetKindUnits(ctx, tx, e.kind, nil) }); err != nil {
		t.Fatal(err)
	}
	if err := e.note(NoteInput{UseID: use, Values: Values{unit: num(5)}}); !refused(err) {
		t.Fatalf("Zwischenstand still verworfen: %v", err)
	}
	if _, err := e.change1(ChangeInput{ExpectUse: use, OutTo: ToStock, At: ago(1), Values: Values{unit: num(5)}}); !refused(err) || StepOf(err) != StepRun {
		t.Fatalf("Laufleistung still verworfen: %v", err)
	}
	list, err := ItemTotals(ctx, e.pool, it)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !list[0].Old || list[0].Known != 1 {
		t.Fatalf("frühere Werte der entfernten Einheit fehlen: %+v", list)
	}
}

// Beim Ausbau zählt die Eingabe; über mehrere Einsätze wird bis zum Schärfen addiert, Lücken werden gezeigt.
func TestUsageByHandUntilSharpened(t *testing.T) {
	e := newEnv(t)
	unit, _ := e.hours(100)
	it := e.item(NewItem{StartValue: num(500)})
	first := e.mustChange(ChangeInput{In: it, At: days(9)}).InUse
	e.mustChange(ChangeInput{ExpectUse: first, OutTo: ToStock, At: days(8), Values: Values{unit: num(60.5)}})
	second := e.mustChange(ChangeInput{In: it, At: days(7)}).InUse
	e.mustChange(ChangeInput{ExpectUse: second, OutTo: ToStock, At: days(6), Values: Values{unit: nil}})
	third := e.mustChange(ChangeInput{In: it, At: days(5)}).InUse
	st := e.open(third)
	if u := st.Units[0]; u.Prior != 60.5 || u.PriorMissing != 1 || u.Suggest() != nil {
		t.Fatalf("Stand %+v", u)
	}
	if st.Missing(time.Now()) || !st.Missing(time.Now().Add(4*24*time.Hour)) {
		t.Fatal("„Stand fehlt“ erst nach 7 Tagen ohne Eingabe")
	}
	e.mustChange(ChangeInput{ExpectUse: third, OutTo: ToWaiting, At: days(4), Values: Values{unit: num(40)}})
	last := e.last(it)
	if err := e.tx(func(tx pgx.Tx) error {
		return Sharpened(context.Background(), tx, SharpenedInput{ItemID: it, Expect: last, StorageID: e.store, At: days(3), By: e.user})
	}); err != nil {
		t.Fatal(err)
	}
	fourth := e.mustChange(ChangeInput{In: it, At: days(2)}).InUse
	if u := e.open(fourth).Units[0]; u.Prior != 0 || u.PriorMissing != 0 {
		t.Fatalf("nach dem Schärfen beginnt die Standzeit neu: %+v", u)
	}
	for _, bad := range []float64{-1, 1e10} {
		if err := e.note(NoteInput{UseID: fourth, Values: Values{unit: num(bad)}}); !refused(err) {
			t.Fatalf("%v wurde angenommen: %v", bad, err)
		}
	}
}

// „Laut Zähler“ steht nur da, wenn die Person den Vorschlag übernommen und nicht geändert hat.
func TestUsageSourceRemembered(t *testing.T) {
	e := newEnv(t)
	unit, field := e.hours(100)
	e.source(unit, field)
	for _, c := range []struct {
		value float64
		taken bool
		want  string
	}{{25, true, "meter"}, {25, false, "hand"}, {26, true, "hand"}} {
		use := e.mustChange(ChangeInput{In: e.item(NewItem{}), At: days(8)}).InUse
		start := e.reading(field, 10, days(7), false)
		end := e.reading(field, 35, days(3), false)
		e.mustChange(ChangeInput{ExpectUse: use, OutTo: ToStock, At: days(2), Values: Values{unit: num(c.value)}, Taken: Taken{unit: c.taken}})
		got := e.id(`SELECT concat_ws(' ', source, start_reading_id, end_reading_id) FROM tooling_use_values WHERE use_id = $1`, use)
		want := c.want
		if want == "meter" {
			want += " " + start + " " + end
		}
		if got != want {
			t.Errorf("%v übernommen=%v: Herkunft %q, erwartet %q", c.value, c.taken, got, want)
		}
		e.exec(`DELETE FROM tooling_uses WHERE id = $1`, use)
		e.exec(`DELETE FROM asset_readings WHERE id IN ($1, $2)`, start, end)
	}
}

// Frist in Tagen: Einbau + Intervall; frühere Einsatztage seit dem Schärfen zählen mit.
func TestUsageDueDays(t *testing.T) {
	e := newEnv(t)
	e.hours(100)
	e.id(`UPDATE tooling_kinds SET every_days = 30 WHERE id = $1 RETURNING id::text`, e.kind)
	it := e.item(NewItem{})
	first := e.mustChange(ChangeInput{In: it, At: days(20)}).InUse
	e.mustChange(ChangeInput{ExpectUse: first, OutTo: ToStock, At: days(10)})
	second := e.mustChange(ChangeInput{In: it, At: days(5)}).InUse
	day := e.id(`SELECT (due_on - (started_at AT TIME ZONE 'Europe/Berlin')::date)::text FROM tooling_uses WHERE id = $1`, second)
	if day != "20" {
		t.Fatalf("Frist %s Tage nach dem Einbau, erwartet 20", day)
	}
	st := e.open(second)
	if st.DaysUsed != 15 || st.DueOn == nil {
		t.Fatalf("Einsatztage %d, Frist %v", st.DaysUsed, st.DueOn)
	}
	if level, _ := st.Level(time.Now().AddDate(0, 0, 21)); level != LevelDue {
		t.Fatalf("nach der Frist %q statt fällig", level)
	}
}

// Ein Nachtrag nach dem Ausbau geht beim Zurücknehmen nicht verloren: erst die Angabe vom Ausbau wiederherstellen.
func TestUndoKeepsLaterValues(t *testing.T) {
	e := newEnv(t)
	unit, _ := e.hours(200)
	it := e.item(NewItem{})
	use := e.mustChange(ChangeInput{In: it, At: days(5)}).InUse
	e.mustChange(ChangeInput{ExpectUse: use, OutTo: ToWaiting, At: days(1), Values: Values{unit: num(40)}})
	value := func() string {
		return e.id(`SELECT COALESCE((SELECT value::float8::text FROM tooling_use_values WHERE use_id = $1), '-')`, use)
	}
	for _, later := range []*float64{num(55), nil} { // geändert und gelöscht
		if err := e.note(NoteInput{UseID: use, Values: Values{unit: later}}); err != nil {
			t.Fatal(err)
		}
		want := value()
		if err := e.undo(it, false); !refused(err) || value() != want {
			t.Fatalf("Nachtrag %q überschrieben: %v, jetzt %q", want, err, value())
		}
	}
	e.wantStatus(it, Waiting)
	if err := e.note(NoteInput{UseID: use, Values: Values{unit: num(40)}}); err != nil {
		t.Fatal(err)
	}
	if err := e.undo(it, false); err != nil {
		t.Fatalf("mit der Angabe vom Ausbau: %v", err)
	}
	e.wantStatus(it, InUse)
}

// Ausbau vor dem letzten Zwischenstand: Der spätere Wert ist nicht der Endstand, die Person muss einen angeben.
func TestBackdatedUnmountNeedsValue(t *testing.T) {
	e := newEnv(t)
	unit, _ := e.hours(200)
	it := e.item(NewItem{})
	use := e.mustChange(ChangeInput{In: it, At: days(5)}).InUse
	if err := e.note(NoteInput{UseID: use, Values: Values{unit: num(120)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.change1(ChangeInput{ExpectUse: use, OutTo: ToStock, At: ago(2)}); !refused(err) || StepOf(err) != StepRun {
		t.Fatalf("späterer Zwischenstand still übernommen: %v (%q)", err, StepOf(err))
	}
	e.mustChange(ChangeInput{ExpectUse: use, OutTo: ToStock, At: ago(2), Values: Values{unit: num(110)}})
	next := e.mustChange(ChangeInput{In: it, At: ago(1)}).InUse
	if u := e.open(next).Units[0]; u.Prior != 110 || u.PriorMissing != 0 {
		t.Fatalf("Endstand %+v", u)
	}
	// Eine Einheit, die die Art nicht mehr zählt, hält den Ausbau nicht auf – ihr Wert gilt aber nicht als vollständig.
	if err := e.note(NoteInput{UseID: next, Values: Values{unit: num(7)}}); err != nil {
		t.Fatal(err)
	}
	if err := e.tx(func(tx pgx.Tx) error { return SetKindUnits(context.Background(), tx, e.kind, nil) }); err != nil {
		t.Fatal(err)
	}
	e.mustChange(ChangeInput{ExpectUse: next, OutTo: ToStock, At: time.Now().Add(-30 * time.Minute)})
	list, err := ItemTotals(context.Background(), e.pool, it)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].NoData != 1 {
		t.Fatalf("späterer Zwischenstand gilt als Endstand: %+v", list)
	}
}

// Dieselbe Minute ist nur dann derselbe Zeitpunkt, wenn eine der Angaben auf Minuten genau ist.
func TestUsageMeterMinuteTolerance(t *testing.T) {
	for name, c := range map[string]struct {
		from, reading time.Duration
		used          float64
		exact         bool
	}{
		"beide mit Sekunden":      {20 * time.Second, 50 * time.Second, 10, false},
		"Stand kurz davor":        {50 * time.Second, 20 * time.Second, 0, false},
		"Einbau auf die Minute":   {0, 50 * time.Second, 10, true},
		"Ablesung auf die Minute": {20 * time.Second, 0, 10, true},
		"derselbe Zeitpunkt":      {20 * time.Second, 20 * time.Second, 10, true},
	} {
		e := newEnv(t)
		unit, field := e.hours(200)
		e.source(unit, field)
		at := days(4).Truncate(time.Minute)
		use := e.mustChange(ChangeInput{In: e.item(NewItem{}), At: at.Add(c.from)}).InUse
		e.reading(field, 100, at.Add(c.reading), false)
		e.reading(field, 110, days(1), false)
		u := e.open(use).Units[0]
		got := 0.0
		if s := u.Suggest(); s != nil {
			got = *s
		}
		if got != c.used || u.MeterExact != c.exact {
			t.Errorf("%s: %v (genau %v), erwartet %v (genau %v)", name, got, u.MeterExact, c.used, c.exact)
		}
	}
}

// Seit der Buchung gelöschte Bezüge (Lagerort, Anlage, Grund, Person) halten das Zurücknehmen nicht auf.
func TestUndoWithDeletedStorage(t *testing.T) {
	e := newEnv(t)
	shelf := e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('WZ-Regal weg ' || gen_random_uuid(), 'regal', $1) RETURNING id::text`, e.user)
	it := e.item(NewItem{StorageID: shelf})
	use := e.mustChange(ChangeInput{In: it, At: ago(5)}).InUse
	e.mustChange(ChangeInput{ExpectUse: use, OutTo: ToWaiting, StorageID: e.store, At: ago(2)})
	e.exec(`UPDATE tooling_events SET before = before || jsonb_build_object('last_infra', gen_random_uuid()::text, 'prop_reason', gen_random_uuid()::text, 'prop_by', gen_random_uuid()::text) WHERE item_id = $1`, it)
	e.exec(`DELETE FROM storage_nodes WHERE id = $1`, shelf)
	if err := e.undo(it, false); err != nil {
		t.Fatalf("Ausbau zurücknehmen: %v", err)
	}
	e.wantStatus(it, InUse)
	if err := e.undo(it, false); err != nil {
		t.Fatalf("Einbau zurücknehmen: %v", err)
	}
	if got := e.id(`SELECT status || COALESCE(storage_node_id::text, '-') || COALESCE(last_infrastructure_id::text, '-') FROM tooling_items WHERE id = $1`, it); got != "stock--" {
		t.Fatalf("Stand %s", got)
	}
}

// Derselbe Wert ausdrücklich als Endstand nachgetragen ist eine neue Angabe: Zurücknehmen darf ihn nicht still durch den alten
// Zwischenstand ersetzen. Ausweg: das Feld leeren.
func TestUndoSeesSameNumberAsEnd(t *testing.T) {
	e := newEnv(t)
	unit, _ := e.hours(200)
	it := e.item(NewItem{})
	use := e.mustChange(ChangeInput{In: it, At: days(5)}).InUse
	if err := e.note(NoteInput{UseID: use, Values: Values{unit: num(120)}}); err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE tooling_use_values SET noted_at = noted_at - interval '2 days' WHERE use_id = $1`, use)
	noted := func() string {
		return e.id(`SELECT value::float8 || ' ' || (v.noted_at = u.ended_at) FROM tooling_use_values v JOIN tooling_uses u ON u.id = v.use_id WHERE use_id = $1`, use)
	}
	e.mustChange(ChangeInput{ExpectUse: use, OutTo: ToWaiting, At: ago(3)})
	if err := e.note(NoteInput{UseID: use, Values: Values{unit: num(120)}}); err != nil {
		t.Fatal(err)
	}
	if got := noted(); got != "120 true" {
		t.Fatalf("Vorbedingung: %s", got)
	}
	if err := e.undo(it, false); !refused(err) || noted() != "120 true" {
		t.Fatalf("Endstand still durch den Zwischenstand ersetzt: %v", err)
	}
	if err := e.note(NoteInput{UseID: use, Values: Values{unit: nil}}); err != nil {
		t.Fatal(err)
	}
	if err := e.undo(it, false); err != nil {
		t.Fatalf("nach dem Leeren: %v", err)
	}
	e.wantStatus(it, InUse)
	if got := e.id(`SELECT value::float8::text FROM tooling_use_values WHERE use_id = $1`, use); got != "120" {
		t.Fatalf("Zwischenstand: %s", got)
	}
}
