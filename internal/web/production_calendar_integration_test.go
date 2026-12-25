//go:build integration

// Produktionskalender für Grafana: stat.downtimes_production.production_min entspricht der Rechnung im PDH.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ProductionCalendar ./internal/web/
package web

import (
	"math"
	"testing"
	"time"
)

func TestProductionCalendarGrafana(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := e.pool.Exec(e.ctx, q, args...)
		e.must(err)
	}
	at := func(s string) time.Time {
		t.Helper()
		v, err := time.ParseInLocation("2006-01-02 15:04", s, workLocation)
		e.must(err)
		return v
	}
	exec(`DELETE FROM app_settings WHERE key = $1`, productionDefaultKey)

	hall := e.id(`INSERT INTO infrastructure (name, type) VALUES ($1, 'building') RETURNING id::text`, "PKHalle"+e.sfx)
	child := e.infra("PKAnlage", "", hall)
	lone := e.id(`INSERT INTO infrastructure (name, type) VALUES ($1, 'device') RETURNING id::text`, "PKOhne"+e.sfx)
	round := e.id(`INSERT INTO infrastructure (name, type) VALUES ($1, 'device') RETURNING id::text`, "PKImmer"+e.sfx)
	t.Cleanup(func() {
		e.pool.Exec(e.ctx, `DELETE FROM downtimes WHERE reason_name = $1`, "PK"+e.sfx)
		e.pool.Exec(e.ctx, `DELETE FROM planner_closures WHERE name = $1`, "PK"+e.sfx)
		e.pool.Exec(e.ctx, `DELETE FROM app_settings WHERE key = $1`, productionDefaultKey)
		e.pool.Exec(e.ctx, `DELETE FROM infrastructure WHERE id = ANY($1::uuid[])`, []string{child, hall, lone, round})
	})
	// Halle: Nachtschicht Mo–Sa 22:00–06:00; „immer“: jeden Tag zwei Schichten rund um die Uhr (verschmelzen).
	exec(`INSERT INTO plant_work_times (infrastructure_id) VALUES ($1::uuid), ($2::uuid)`, hall, round)
	for wd := 1; wd <= 6; wd++ {
		exec(`INSERT INTO plant_shifts (infrastructure_id, weekday, start_time, end_time) VALUES ($1::uuid, $2, '22:00', '06:00')`, hall, wd)
	}
	for wd := 1; wd <= 7; wd++ {
		exec(`INSERT INTO plant_shifts (infrastructure_id, weekday, start_time, end_time) VALUES
			($1::uuid, $2, '06:00', '18:00'), ($1::uuid, $2, '18:00', '06:00')`, round, wd)
	}

	type dt struct {
		name, infra, from, to string
		want                  float64
	}
	cases := []dt{
		{"Vorgabe: Feiertag (Neujahr)", lone, "2026-01-01 00:00", "2026-01-02 00:00", 0},
		{"Vorgabe: Wochenende", lone, "2026-01-09 13:00", "2026-01-12 09:00", 90 + 120},
		{"Vorgabe: Werktag", lone, "2026-01-13 00:00", "2026-01-14 00:00", 420},
		{"geerbte Nachtschicht", child, "2026-01-13 20:00", "2026-01-14 08:00", 480},
		{"Sommerzeit", child, "2026-03-28 12:00", "2026-03-29 12:00", 420},
		{"Nachtschicht vor Feiertag endet um Mitternacht", child, "2026-04-30 22:00", "2026-05-01 12:00", 120},
		{"rund um die Uhr", round, "2026-02-02 12:00", "2026-02-07 12:00", 5 * 24 * 60},
	}
	insert := func(c dt) {
		t.Helper()
		exec(`INSERT INTO downtimes (infrastructure_id, started_at, ended_at, reason_name) VALUES ($1::uuid, $2, $3, $4)`,
			c.infra, at(c.from), at(c.to), "PK"+e.sfx)
	}
	for _, c := range cases {
		insert(c)
	}

	// production_min der Sicht für den Stillstand mit diesem Beginn (die Sicht trägt keine Kennungen).
	view := func(c dt) float64 {
		t.Helper()
		var v *float64
		e.must(e.pool.QueryRow(e.ctx, `SELECT production_min FROM stat.downtimes_production WHERE reason_name = $1 AND started_at = $2`,
			"PK"+e.sfx, at(c.from)).Scan(&v))
		if v == nil {
			return -1
		}
		return *v
	}
	refresh := func(want bool) {
		t.Helper()
		built, err := h.refreshProductionCalendar(e.ctx, time.Now(), false)
		e.must(err)
		if built != want {
			t.Fatalf("Neuaufbau: %v, erwartet %v", built, want)
		}
	}
	_, err := h.refreshProductionCalendar(e.ctx, time.Now(), true)
	e.must(err)
	for _, c := range cases {
		if got := view(c); math.Abs(got-c.want) > 0.01 {
			t.Errorf("%s: %v Minuten, erwartet %v", c.name, got, c.want)
		}
		pdh, err := h.productionMinutes(e.ctx, []prodSpan{{c.infra, at(c.from), at(c.to)}})
		e.must(err)
		if math.Abs(pdh[0]-c.want) > 0.01 {
			t.Errorf("%s: PDH rechnet %v", c.name, pdh[0])
		}
	}
	refresh(false) // nichts geändert

	weekend, inherited := cases[1], cases[3]
	// Betriebsruhe
	exec(`INSERT INTO planner_closures (day, name) VALUES ('2026-01-12', $1)`, "PK"+e.sfx)
	refresh(true)
	if got := view(weekend); got != 90 {
		t.Errorf("Betriebsruhe: %v, erwartet 90", got)
	}
	// Vorgabe: Freitag bis 16:00 ohne Pause = 180 Minuten
	exec(`INSERT INTO app_settings (key, value) VALUES ($1, '06:00|16:00||') ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, productionDefaultKey)
	refresh(true)
	if got := view(weekend); got != 180 {
		t.Errorf("neue Vorgabe: %v, erwartet 180", got)
	}
	// Ausnahme: Halle am 13.01. geschlossen
	exec(`INSERT INTO plant_work_exceptions (infrastructure_id, day, closed) VALUES ($1::uuid, '2026-01-13', true)`, hall)
	refresh(true)
	if got := view(inherited); got != 0 {
		t.Errorf("Ausnahme: %v, erwartet 0", got)
	}
	// Anlagenbaum: die Anlage erbt nicht mehr, es gilt die Vorgabe (14.01. 06:00–08:00)
	exec(`UPDATE infrastructure SET parent_id = NULL WHERE id = $1::uuid`, child)
	refresh(true)
	if got := view(inherited); got != 120 {
		t.Errorf("Anlagenbaum: %v, erwartet 120", got)
	}
	// Bundesland
	exec(`INSERT INTO app_settings (key, value) VALUES ('planner_holiday_state', '') ON CONFLICT (key) DO UPDATE SET value = app_settings.value`)
	refresh(true)

	// Nachts: am nächsten Tag wird auch ohne Änderung neu gebaut.
	built, err := h.refreshProductionCalendar(e.ctx, time.Now().AddDate(0, 0, 1), false)
	e.must(err)
	if !built {
		t.Error("am Folgetag nicht neu gebaut")
	}
	// Durchlaufzeiten: Störung ab der Meldung, Ticket ab dem Anlegen, offene bis jetzt – wie im PDH (recordDurationFor).
	uid := e.id(`INSERT INTO users (username, password_hash, first_name, last_name) VALUES ($1, 'x', 'PK', 'Test') RETURNING id::text`, "pk"+e.sfx)
	t.Cleanup(func() {
		e.pool.Exec(e.ctx, `DELETE FROM faults WHERE created_by = $1::uuid`, uid)
		e.pool.Exec(e.ctx, `DELETE FROM tickets WHERE created_by = $1::uuid`, uid)
		e.pool.Exec(e.ctx, `DELETE FROM users WHERE id = $1::uuid`, uid)
	})
	from, to := at("2026-01-16 13:00"), at("2026-01-19 09:00") // Fr–Mo, Vorgabe 06:00–16:00 ohne Pause
	fault := e.id(`INSERT INTO faults (title, infrastructure_id, detected_at, created_at, resolved_at, status, severity, created_by)
		VALUES ($1, $2::uuid, $3, $4, $4, 'resolved', 'low', $5::uuid) RETURNING id::text`, "PK"+e.sfx, lone, from, to, uid)
	e.id(`INSERT INTO faults (title, detected_at, resolved_at, status, severity, created_by)
		VALUES ($1, $2, $3, 'resolved', 'high', $4::uuid) RETURNING id::text`, "PKohne"+e.sfx, from, to, uid)
	ticket := e.id(`INSERT INTO tickets (title, infrastructure_id, created_at, resolved_at, status, priority, created_by)
		VALUES ($1, $2::uuid, $3, $4, 'resolved', 'low', $5::uuid) RETURNING id::text`, "PK"+e.sfx, lone, from, to, uid)
	open := e.id(`INSERT INTO faults (title, infrastructure_id, detected_at, status, severity, created_by)
		VALUES ($1, $2::uuid, now() - interval '3 days', 'detected', 'critical', $3::uuid) RETURNING id::text`, "PKoffen"+e.sfx, round, uid)
	_, err = h.refreshProductionCalendar(e.ctx, time.Now(), true)
	e.must(err)
	record := func(viewName, where string, args ...any) (prod, clock float64) {
		t.Helper()
		e.must(e.pool.QueryRow(e.ctx, `SELECT production_min, duration_min FROM stat.`+viewName+` WHERE `+where, args...).Scan(&prod, &clock))
		return
	}
	// 180 Minuten am Freitag + 180 am Montag
	for name, q := range map[string][]string{
		"Störung":             {"faults_production", "asset_name = $1 AND severity = 'low'", "PKOhne" + e.sfx},
		"Störung ohne Anlage": {"faults_production", "asset_name = 'ohne Anlage' AND severity = 'high' AND resolved_at = $1", ""},
		"Ticket":              {"tickets_production", "asset_name = $1", "PKOhne" + e.sfx},
	} {
		var arg any = q[2]
		if q[2] == "" {
			arg = to
		}
		if prod, clock := record(q[0], q[1], arg); prod != 360 || clock != 68*60 {
			t.Errorf("%s: %v in Produktion, %v nach Uhrzeit (360, %d)", name, prod, clock, 68*60)
		}
	}
	for kind, id := range map[string]string{"fault": fault, "ticket": ticket} {
		if d := h.recordDurationFor(e.ctx, kind, id); d == nil || d.Production != downtimeDuration(360) {
			t.Errorf("%s im PDH: %+v", kind, d)
		}
	}
	prod, clock := record("faults_production", "asset_name = $1", "PKImmer"+e.sfx)
	// An Feiertagen läuft auch „rund um die Uhr“ nicht: den Sollwert wie das PDH rechnen, sonst schlägt
	// der Test rund um Weihnachten, Neujahr usw. fehl.
	nowOpen := time.Now()
	want, err := h.productionMinutes(e.ctx, []prodSpan{{round, nowOpen.Add(-72 * time.Hour), nowOpen}})
	e.must(err)
	if d := h.recordDurationFor(e.ctx, "fault", open); d == nil || math.Abs(clock-3*24*60) > 2 || math.Abs(prod-want[0]) > 2 {
		t.Errorf("offene Störung rund um die Uhr: %v/%v, erwartet %v %+v", prod, clock, want[0], d)
	}

	// Rückdatierter Stillstand vor dem abgedeckten Zeitraum löst einen Neuaufbau aus.
	old := dt{"rückdatiert", lone, "2021-03-02 00:00", "2021-03-03 00:00", 600}
	insert(old)
	if got := view(old); got != -1 {
		t.Errorf("nicht abgedeckt: %v, erwartet leer", got)
	}
	refresh(true)
	if got := view(old); got != old.want {
		t.Errorf("rückdatiert: %v, erwartet %v", got, old.want)
	}
}
