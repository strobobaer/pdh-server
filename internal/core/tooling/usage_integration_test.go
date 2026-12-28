//go:build integration

package tooling

import (
	"context"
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
	field = e.id(`INSERT INTO field_defs (field_set_id, name, field_type) VALUES ($1, 'Zähler', 'number') RETURNING id::text`, set)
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

// Der Zähler liefert nur einen Vorschlag; ein Zählertausch zählt nicht rückwärts, ohne Ausgangsstand bleibt er leer.
func TestUsageMeterSuggestion(t *testing.T) {
	e := newEnv(t)
	unit, field := e.hours(200)
	e.source(unit, field)
	use := e.mustChange(ChangeInput{In: e.item(NewItem{}), At: days(10)}).InUse

	e.reading(field, 9850, days(9), false)
	if c := e.open(use).Units[0].Current(); c != nil {
		t.Fatalf("ohne Ausgangsstand darf es keinen Vorschlag geben, bekam %v", *c)
	}
	e.reading(field, 9800, days(11), false)
	e.reading(field, 9950, days(6), false)
	e.reading(field, 0, days(5), true)
	e.reading(field, 40, days(2), false)
	st := e.open(use)
	if c := st.Units[0].Current(); c == nil || *c != 190 {
		t.Fatalf("Vorschlag %v, erwartet 190", c)
	}
	if level, pct := st.Level(time.Now()); level != LevelSoon || pct != 95 {
		t.Fatalf("Stufe %q %v, erwartet soon 95", level, pct)
	}
	if n := e.id(`SELECT COUNT(*)::text FROM tooling_use_values WHERE use_id = $1`, use); n != "0" {
		t.Fatal("der Vorschlag darf nicht von selbst gespeichert werden")
	}
	// Zwischenstand von Hand geht vor, danach zählt der Zähler weiter.
	if err := e.tx(func(tx pgx.Tx) error {
		return NoteValues(context.Background(), tx, use, Values{unit: num(150)}, e.user)
	}); err != nil {
		t.Fatal(err)
	}
	if c := e.open(use).Units[0].Current(); c == nil || *c != 150 {
		t.Fatalf("Zwischenstand %v, erwartet 150", c)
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
	if u := st.Units[0]; u.Prior != 60.5 || u.PriorMissing != 1 || u.Current() != nil {
		t.Fatalf("Stand %+v", u)
	}
	if st.Missing(time.Now()) || !st.Missing(time.Now().Add(4*24*time.Hour)) {
		t.Fatal("„Stand fehlt“ erst nach 7 Tagen ohne Eingabe")
	}
	e.mustChange(ChangeInput{ExpectUse: third, OutTo: ToWaiting, At: days(4), Values: Values{unit: num(40)}})
	if err := e.tx(func(tx pgx.Tx) error {
		return Sharpened(context.Background(), tx, SharpenedInput{ItemID: it, StorageID: e.store, At: days(3), By: e.user})
	}); err != nil {
		t.Fatal(err)
	}
	fourth := e.mustChange(ChangeInput{In: it, At: days(2)}).InUse
	if u := e.open(fourth).Units[0]; u.Prior != 0 || u.PriorMissing != 0 {
		t.Fatalf("nach dem Schärfen beginnt die Standzeit neu: %+v", u)
	}
	for _, bad := range []float64{-1, 1e10} {
		if err := e.tx(func(tx pgx.Tx) error {
			return NoteValues(context.Background(), tx, fourth, Values{unit: num(bad)}, e.user)
		}); !refused(err) {
			t.Fatalf("%v wurde angenommen: %v", bad, err)
		}
	}
}

// Entspricht die Eingabe dem Vorschlag, bleibt die Herkunft samt Ständen nachvollziehbar.
func TestUsageSourceRemembered(t *testing.T) {
	e := newEnv(t)
	unit, field := e.hours(100)
	e.source(unit, field)
	e.reading(field, 10, days(9), false)
	use := e.mustChange(ChangeInput{In: e.item(NewItem{}), At: days(8)}).InUse
	end := e.reading(field, 35, days(3), false)
	e.mustChange(ChangeInput{ExpectUse: use, OutTo: ToStock, At: days(2), Values: Values{unit: num(25)}})
	if got := e.id(`SELECT source || ' ' || end_reading_id::text FROM tooling_use_values WHERE use_id = $1`, use); got != "meter "+end {
		t.Fatalf("Herkunft %q", got)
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
