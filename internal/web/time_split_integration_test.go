//go:build integration

// Zeitbuchungen nach Produktionszeit: Anlage der Buchung bzw. des Vorgangs, Exporte, Reiter „Zeit“
// und wer die Faktoren ändern darf.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestTimeSplit ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Faktoren ändert nur „Zeiterfassung verwalten“; „Zeiten aller sehen“ genügt nicht.
func TestTimeSplitFactorRights(t *testing.T) {
	x := newTTEnv(t)
	t.Cleanup(func() { x.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key = $1`, timeFactorsKey) })
	x.exec(`DELETE FROM app_settings WHERE key = $1`, timeFactorsKey)
	post := func(uid string) int {
		form := url.Values{"factor_workday": {"125"}, "factor_saturday": {"150"}, "factor_sunday": {"200"}, "factor_holiday": {"250"}}
		r := httptest.NewRequest(http.MethodPost, "/core/settings/time-factors-web", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		x.h.TimeFactorsSettingsWeb(rec, withUser(r, &users.User{ID: uid, Role: users.Role(x.role)}))
		return rec.Code
	}
	if code := post(x.boss); code != http.StatusForbidden || x.h.timeFactors(x.ctx) != defaultTimeFactors {
		t.Fatalf("ohne Recht: %d, %v", code, x.h.timeFactors(x.ctx))
	}
	if code := post(x.adm); code != http.StatusSeeOther {
		t.Fatalf("mit Recht: %d", code)
	}
	if f := x.h.timeFactors(x.ctx); f != (timeFactors{125, 150, 200, 250}) {
		t.Fatalf("gespeichert: %v", f)
	}
}

func TestTimeSplitPlantAndExports(t *testing.T) {
	x := newTTEnv(t)
	t.Cleanup(func() {
		x.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key = $1`, timeFactorsKey)
		x.pool.Exec(context.Background(), `DELETE FROM plant_work_times WHERE infrastructure_id = $1::uuid`, x.linie)
	})
	x.exec(`INSERT INTO app_settings (key, value) VALUES ($1, '150|100|100|100') ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, timeFactorsKey)
	// Linie (und darunter die Presse): montags 18:00–20:00
	h := &Handler{db: x.pool, hasPermHook: func(*http.Request, string) bool { return true }}
	x.must(workTimesAct(t, h, x.linie, "own_on"))
	x.exec(`DELETE FROM plant_shifts WHERE infrastructure_id = $1::uuid`, x.linie)
	x.must(workTimesAct(t, h, x.linie, "shift_add", "day", "1", "start", "18:00", "end", "20:00"))

	book := func(user, refType, refID, from, to string, running, pending bool) string {
		return x.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, pending)
			VALUES ($1::uuid, $2::time_ref_type, $3::uuid, 'TS', $4, CASE WHEN $6 THEN NULL ELSE $5::timestamptz END,
			CASE WHEN $6 THEN NULL ELSE (EXTRACT(EPOCH FROM $5::timestamptz - $4::timestamptz) / 60)::int END, $7) RETURNING id::text`,
			user, refType, refID, splitAt(from), splitAt(to), running, pending)
	}
	// Montag 07.09.2026: an der Störung der Presse (ohne eigene Anlage) → Zeiten der Linie
	rec1 := book(x.owner, "fault", x.fault, "2026-09-07 18:00", "2026-09-07 21:00", false, false)
	// ohne Anlage → Vorgabe 07:00–14:30
	other := book(x.other, "production", x.fault, "2026-09-07 08:00", "2026-09-07 09:00", false, false)
	run := book(x.lead, "fault", x.fault, "2026-09-07 06:00", "2026-09-07 06:00", true, false)
	pend := book(x.boss, "fault", x.fault, "2026-09-07 10:00", "2026-09-07 11:00", false, true)

	s, err := x.h.loadTimeSplits(x.ctx, nil, []string{"te.id = ANY($1::uuid[])"}, []any{[]string{rec1, other, run, pend}})
	x.must(err)
	if want := (timeSplit{Prod: 120, Free: [4]int{60}}); s.ByID[rec1] != want {
		t.Errorf("Vorgang: %+v", s.ByID[rec1])
	}
	if want := (timeSplit{Prod: 60}); s.ByID[other] != want {
		t.Errorf("ohne Anlage: %+v", s.ByID[other])
	}
	if len(s.ByID) != 2 || s.Total.Total() != 240 {
		t.Errorf("laufend/unbestätigt zählen nicht: %d Buchungen, %d min", len(s.ByID), s.Total.Total())
	}

	// Reiter „Zeit“ des Vorgangs: Aufteilung der Summe für alle, die den Vorgang sehen
	const period = "von=2026-09-07&bis=2026-09-07"
	code, body := x.page(x.h, x.boss, "fault", x.fault, period)
	for _, want := range []string{"während der Produktion", "produktionsfrei", "gewertet", "2h 00min", "3h 30min"} {
		if code != http.StatusOK || !strings.Contains(body, want) {
			t.Fatalf("Reiter: HTTP %d, %q fehlt", code, want)
		}
	}
	_, r := x.req(x.h, x.boss, "fault", x.fault, period, "/csv")
	w := httptest.NewRecorder()
	x.h.TimeTargetCSV(w, r)
	csv := w.Body.String()
	if !strings.Contains(csv, "Während Produktion (Min)") || !strings.Contains(csv, ";120;60;210") {
		t.Errorf("Export am Ziel:\n%s", csv)
	}

	for query, want := range map[string]string{
		"export=csv&" + period:   ";120;60;210",
		"export=monat&" + period: ";3,00;2,00;1,00;3,50",
	} {
		w := httptest.NewRecorder()
		x.h.TimeTracking(w, withUser(httptest.NewRequest(http.MethodGet, "/time?person="+x.owner+"&"+query, nil), &users.User{ID: x.boss, Role: users.Role(x.role)}))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: HTTP %d\n%s", query, w.Code, w.Body.String())
		}
	}
}
