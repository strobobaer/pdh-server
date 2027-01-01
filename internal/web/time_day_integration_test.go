//go:build integration

// GET /time/day (0.82.142): eigene Einträge, Belegung und freie Lücken eines Tages.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestTimeDay' ./internal/web/
package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// tdAt: Uhrzeit h:m am Ortstag vor offset Tagen (workLocation).
func tdAt(offset, h, m int) time.Time {
	n := time.Now().In(workLocation).AddDate(0, 0, -offset)
	return time.Date(n.Year(), n.Month(), n.Day(), h, m, 0, 0, workLocation)
}

func (w *twEnv) day(uid string, d time.Time) timeDayResp {
	w.t.Helper()
	rec := w.req(uid, "GET", "/time/day?d="+d.Format("2006-01-02"), nil)
	if rec.Code != http.StatusOK {
		w.t.Fatalf("/time/day: %d %s", rec.Code, rec.Body.String())
	}
	var out timeDayResp
	w.must(json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func TestTimeDayOwnOnly(t *testing.T) {
	w := newTWEnv(t)
	u, o := w.person("ztdo"), w.person("ztdo2")
	w.entry(u, "Meins", tdAt(2, 8, 0), tptr(tdAt(2, 9, 0)))
	w.entry(o, "Fremd", tdAt(2, 10, 0), tptr(tdAt(2, 11, 0)))
	got := w.day(u, tdAt(2, 0, 0))
	if len(got.Entries) != 1 || got.Entries[0].Title != "Meins" || got.Entries[0].From != "08:00" || got.Entries[0].To != "09:00" {
		t.Fatalf("Einträge: %+v", got.Entries)
	}
	if got.Today || got.Axis != [2]int{360, 1080} {
		t.Errorf("Kopf: %+v", got)
	}
	if len(got.Free) != 2 || got.Free[0].From != "06:00" || got.Free[0].To != "08:00" || got.Free[1].From != "09:00" || got.Free[1].To != "18:00" {
		t.Errorf("Lücken: %+v", got.Free)
	}
}

func TestTimeDayCrossMidnight(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("ztdx")
	w.entry(u, "Nacht", tdAt(3, 22, 0), tptr(tdAt(2, 2, 0)))
	got := w.day(u, tdAt(2, 0, 0))
	if len(got.Entries) != 1 || got.Entries[0].FromMin != 0 || got.Entries[0].ToMin != 120 {
		t.Fatalf("Einträge: %+v", got.Entries)
	}
	if got.Axis[0] != 0 {
		t.Errorf("Achse: %v", got.Axis)
	}
	prev := w.day(u, tdAt(3, 0, 0))
	if len(prev.Entries) != 1 || prev.Entries[0].FromMin != 22*60 || prev.Entries[0].ToMin != 1440 {
		t.Errorf("Vortag: %+v", prev.Entries)
	}
}

func TestTimeDayRunningAndTerminal(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("ztdr")
	now := time.Now()
	w.entry(u, "Läuft", now.Add(-2*time.Hour), nil)
	w.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, started_at, title) VALUES ($1::uuid, 'ticket', gen_random_uuid(), $2, 'Am Terminal')`, u, now.Add(-time.Hour))
	got := w.day(u, now)
	if !got.Today || got.Now == "" {
		t.Errorf("heute: %+v", got)
	}
	var run, term *timeDayEntry
	for i := range got.Entries {
		e := &got.Entries[i]
		if e.Terminal {
			term = e
		} else if e.Running {
			run = e
		}
	}
	if run == nil || term == nil || term.Title != "Am Terminal" {
		t.Fatalf("Einträge: %+v", got.Entries)
	}
	for _, g := range got.Free {
		if g.ToMin > run.FromMin {
			t.Errorf("Lücke nach Beginn der laufenden Zeit: %+v", g)
		}
	}
	open := 0
	for _, b := range got.Busy {
		if b[1] == nil {
			open++
		}
	}
	if open != 2 {
		t.Errorf("offene Belegungen: %d %+v", open, got.Busy)
	}
}

func TestTimeDayFreeMatchesCheck(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("ztdf")
	w.anyMonth(u)
	w.entry(u, "A", tdAt(2, 8, 0), tptr(tdAt(2, 9, 30)))
	w.entry(u, "B", tdAt(2, 11, 0), tptr(tdAt(2, 11, 50)))
	d := tdAt(2, 0, 0)
	got := w.day(u, d)
	if len(got.Free) != 3 {
		t.Fatalf("Lücken: %+v", got.Free)
	}
	at := func(clock string) string { return d.Format("2006-01-02") + "T" + clock }
	for _, g := range got.Free {
		rec := w.req(u, "POST", "/time/manual-web", url.Values{"target_kind": {"other"}, "description": {"Lücke"}, "started_at": {at(g.From)}, "ended_at": {at(g.To)}})
		if rec.Code != http.StatusNoContent {
			t.Errorf("Lücke %s–%s: %d %s", g.From, g.To, rec.Code, rec.Body.String())
		}
	}
	rec := w.req(u, "POST", "/time/manual-web", url.Values{"target_kind": {"other"}, "description": {"x"}, "started_at": {at("08:30")}, "ended_at": {at("08:31")}})
	if rec.Code != http.StatusConflict {
		t.Errorf("in Belegung: %d %s", rec.Code, rec.Body.String())
	}
	if after := w.day(u, d); len(after.Free) != 0 {
		t.Errorf("nach dem Buchen noch frei: %+v", after.Free)
	}
}

func TestTimeDayFuture400(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("ztdz")
	rec := w.req(u, "GET", "/time/day?d="+tdAt(-1, 0, 0).Format("2006-01-02"), nil)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("morgen: %d %s", rec.Code, rec.Body.String())
	}
}

func TestTimeDayNoDatabaseText(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("ztdn")
	old := timeDaySQL
	timeDaySQL = `SELECT kaputt FROM gibt_es_nicht WHERE $1::uuid IS NOT NULL AND $2::timestamptz < $3::timestamptz`
	t.Cleanup(func() { timeDaySQL = old })
	rec := w.req(u, "GET", "/time/day", nil)
	body := rec.Body.String()
	if rec.Code != http.StatusInternalServerError || !strings.Contains(body, "Daten nicht verfügbar") {
		t.Errorf("kaputt: %d %s", rec.Code, body)
	}
	for _, bad := range []string{"SQLSTATE", "ERROR:", "FEHLER:", "gibt_es_nicht"} {
		if strings.Contains(body, bad) {
			t.Errorf("Datenbanktext %q in %s", bad, body)
		}
	}
}

// Nachbesserung 0.82.142: Eine Buchung aus Start/Stopp endet mit Sekunden (10:15:42). Die Lücke danach beginnt
// 10:16, die Belegung endet 10:16 – das Buchen ab Lückenbeginn geht durch, ab 10:15 lehnt der Server ab.
func TestTimeDayGapAfterSeconds(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("ztds")
	w.anyMonth(u)
	w.entry(u, "Stopp", tdAt(2, 9, 0), tptr(tdAt(2, 10, 15).Add(42*time.Second)))
	d := tdAt(2, 0, 0)
	got := w.day(u, d)
	if len(got.Entries) != 1 || got.Entries[0].ToMin != 616 {
		t.Fatalf("Einträge: %+v", got.Entries)
	}
	if len(got.Busy) != 1 || got.Busy[0][1] == nil || *got.Busy[0][1] != 616 {
		t.Errorf("Belegung: %+v", got.Busy)
	}
	if len(got.Free) != 2 || got.Free[1].From != "10:16" {
		t.Fatalf("Lücken: %+v", got.Free)
	}
	at := func(clock string) string { return d.Format("2006-01-02") + "T" + clock }
	if rec := w.req(u, "POST", "/time/manual-web", url.Values{"target_kind": {"other"}, "description": {"x"}, "started_at": {at("10:15")}, "ended_at": {at("10:30")}}); rec.Code != http.StatusConflict {
		t.Errorf("ab 10:15: %d %s", rec.Code, rec.Body.String())
	}
	if rec := w.req(u, "POST", "/time/manual-web", url.Values{"target_kind": {"other"}, "description": {"x"}, "started_at": {at(got.Free[1].From)}, "ended_at": {at("10:30")}}); rec.Code != http.StatusNoContent {
		t.Errorf("ab Lückenbeginn: %d %s", rec.Code, rec.Body.String())
	}
}

// Codex-Prüfung 0.82.142: An Tagen mit Zeitumstellung (23/25 h) liefert /time/day dst:true, keine Belegung und keine
// freien Lücken (Wanduhr-Minuten sind dort nicht eindeutig); die Einträge bleiben, Normaltage haben dst:false.
func TestTimeDayDST(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("ztdd")
	// die Tage liegen vor dem laufenden Monat: nur mit „Zeiten aller sehen“ noch buchbar
	w.anyMonth(u)
	utc := func(y int, mo time.Month, d, h, mi int) time.Time { return time.Date(y, mo, d, h, mi, 0, 0, time.UTC) }
	// 25.10.2026: 02:40 MESZ (00:40 UTC) bis 02:10 MEZ (01:10 UTC) – 30 Minuten über die doppelte Stunde.
	// 29.03.2026: 01:30 MEZ (00:30 UTC) bis 03:30 MESZ (01:30 UTC) – 1 Stunde über die fehlende Stunde.
	for _, c := range []struct {
		day      string
		from, to time.Time
	}{
		{"2026-10-25", utc(2026, time.October, 25, 0, 40), utc(2026, time.October, 25, 1, 10)},
		{"2026-03-29", utc(2026, time.March, 29, 0, 30), utc(2026, time.March, 29, 1, 30)},
	} {
		d, _ := time.ParseInLocation("2006-01-02", c.day, workLocation)
		if c.day == "2026-10-25" && (c.from.In(workLocation).Format("15:04 MST") != "02:40 CEST" || c.to.In(workLocation).Format("15:04 MST") != "02:10 CET") {
			t.Fatalf("Zeitpunkte falsch: %s – %s", c.from.In(workLocation), c.to.In(workLocation))
		}
		w.entry(u, "Umstellung "+c.day, c.from, tptr(c.to))
		got := w.day(u, d)
		if !got.DST || len(got.Busy) != 0 || len(got.Free) != 0 || len(got.Entries) != 1 {
			t.Errorf("%s: dst=%v busy=%v free=%v entries=%d", c.day, got.DST, got.Busy, got.Free, len(got.Entries))
		}
		// eine Buchung am selben Tag, die den Eintrag nicht berührt, scheitert nicht als Überschneidung
		rec := w.req(u, "POST", "/time/manual-web", url.Values{"target_kind": {"other"}, "description": {"x"}, "started_at": {c.day + "T10:00"}, "ended_at": {c.day + "T11:00"}})
		if rec.Code != http.StatusNoContent {
			t.Errorf("%s: Buchung 10:00–11:00: %d %s", c.day, rec.Code, rec.Body.String())
		}
	}
	d, _ := time.ParseInLocation("2006-01-02", "2026-03-28", workLocation)
	if got := w.day(u, d); got.DST {
		t.Errorf("Normaltag mit dst: %+v", got)
	}
}

// Nachbesserung 0.82.142: Lücke bis 24:00 – das Fenster bucht bis 00:00 des Folgetags (stamp im Skript).
func TestTimeDayGapUntilMidnightBooks(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("ztdm")
	w.anyMonth(u)
	w.entry(u, "Spät", tdAt(2, 22, 0), tptr(tdAt(2, 23, 30)))
	d := tdAt(2, 0, 0)
	got := w.day(u, d)
	if got.Axis[1] != 1440 || len(got.Free) == 0 {
		t.Fatalf("Achse/Lücken: %v %+v", got.Axis, got.Free)
	}
	last := got.Free[len(got.Free)-1]
	if last.From != "23:30" || last.ToMin != 1440 {
		t.Fatalf("letzte Lücke: %+v", last)
	}
	rec := w.req(u, "POST", "/time/manual-web", url.Values{"target_kind": {"other"}, "description": {"Nachtrag"},
		"started_at": {d.Format("2006-01-02") + "T23:30"}, "ended_at": {d.AddDate(0, 0, 1).Format("2006-01-02") + "T00:00"}})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("bis Mitternacht: %d %s", rec.Code, rec.Body.String())
	}
	if after := w.day(u, d); len(after.Free) != 0 && after.Free[len(after.Free)-1].ToMin == 1440 {
		t.Errorf("Lücke bis 24:00 noch frei: %+v", after.Free)
	}
}
