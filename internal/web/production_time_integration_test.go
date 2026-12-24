//go:build integration

// Ausnahmen kopieren: einzelnes Datum und Zeitraum, vorhandene Ausnahmen werden ersetzt.
package web

import (
	"net/http"
	"testing"
)

func TestWorkExceptionCopy(t *testing.T) {
	e := newATEnv(t)
	hall := e.id(`INSERT INTO infrastructure (name, type) VALUES ($1, 'building') RETURNING id::text`, "AKHalle"+e.sfx)
	t.Cleanup(func() { e.pool.Exec(e.ctx, `DELETE FROM infrastructure WHERE id = $1::uuid`, hall) })
	h := &Handler{db: e.pool, hasPermHook: func(*http.Request, string) bool { return true }}
	e.must(workTimesAct(t, h, hall, "own_on"))
	e.must(workTimesAct(t, h, hall, "exc_add", "day", "2026-11-23", "mode", "times", "note", "Umbau"))
	var exc string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM plant_work_exceptions WHERE infrastructure_id = $1::uuid`, hall).Scan(&exc))
	// Schicht mit Pause an der Ausnahme
	e.must(workTimesAct(t, h, hall, "shift_add", "day", "2026-11-23", "start", "08:00", "end", "12:00"))
	var sid string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM plant_shifts WHERE exception_id = $1::uuid`, exc).Scan(&sid))
	e.must(workTimesAct(t, h, hall, "break_add", "shift_id", sid, "start", "10:00", "end", "10:15"))
	e.must(workTimesAct(t, h, hall, "exc_add", "day", "2026-11-24", "mode", "closed"))

	count := func() (days, shifts, breaks int) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(DISTINCT x.id), count(DISTINCT s.id), count(b.id) FROM plant_work_exceptions x
			LEFT JOIN plant_shifts s ON s.exception_id = x.id LEFT JOIN plant_shift_breaks b ON b.shift_id = s.id
			WHERE x.infrastructure_id = $1::uuid`, hall).Scan(&days, &shifts, &breaks))
		return
	}
	// Zeitraum Mo 23.11. bis So 29.11., nur Mo–Fr: Quelle bleibt, 24.11. wird ersetzt, 25.–27. kommen dazu
	e.must(workTimesAct(t, h, hall, "exc_copy", "exception_id", exc, "from", "2026-11-23", "until", "2026-11-29",
		"weekday", "1", "weekday", "2", "weekday", "3", "weekday", "4", "weekday", "5"))
	if d, s, b := count(); d != 5 || s != 5 || b != 5 {
		t.Errorf("Zeitraum: %d Ausnahmen, %d Schichten, %d Pausen (erwartet 5/5/5)", d, s, b)
	}
	var open int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM plant_work_exceptions WHERE infrastructure_id = $1::uuid AND NOT closed AND note = 'Umbau'`, hall).Scan(&open))
	if open != 5 {
		t.Errorf("Art und Bemerkung übernommen: %d", open)
	}
	// einzelnes Datum ohne Wochentagsauswahl (auch Samstag)
	e.must(workTimesAct(t, h, hall, "exc_copy", "exception_id", exc, "from", "2026-12-05"))
	if d, s, _ := count(); d != 6 || s != 6 {
		t.Errorf("einzelnes Datum: %d/%d", d, s)
	}
	for _, bad := range [][]string{
		{"from", "2026-11-23"}, // nur die Quelle selbst
		{"from", "2026-12-10", "until", "2026-12-01"},
		{"from", "2026-01-01", "until", "2027-12-31", "weekday", "1"},
		{"from", "2026-12-07", "until", "2026-12-11"}, // kein Wochentag
	} {
		if err := workTimesAct(t, h, hall, "exc_copy", append([]string{"exception_id", exc}, bad...)...); err == nil {
			t.Errorf("%v angenommen", bad)
		}
	}
	if err := workTimesAct(t, h, hall, "exc_copy", "exception_id", sid, "from", "2026-12-20"); err == nil {
		t.Error("fremde Kennung angenommen")
	}
}
