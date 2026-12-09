//go:build integration

// Messmittel, Teil 2 (0.82.135): Fristen-Lauf mit genau einer offenen Aufgabe (auch bei zwei Läufen
// gleichzeitig), Kalibrierung setzt die Frist und schließt die Aufgabe, Widget.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Gauge ./internal/web/
package web

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func (e *gaugeEnv) setDue(id string, days int, lead int) {
	e.t.Helper()
	e.exec(`UPDATE gauges SET next_due = $2::date, lead_days = $3, interval_months = 12 WHERE id = $1::uuid`,
		id, gaugeToday().AddDate(0, 0, days), lead)
}

func (e *gaugeEnv) openTasks(number string) int {
	return e.count(`SELECT COUNT(*) FROM tasks WHERE title LIKE $1 AND status NOT IN ('resolved','closed')`, "Kalibrierung fällig: "+number+" %")
}

func (e *gaugeEnv) number(id string) string {
	return e.id(`SELECT number FROM gauges WHERE id = $1::uuid`, id)
}

func TestGaugeDeadlineJobOneTask(t *testing.T) {
	e := newGaugeEnv(t)
	resp := e.person("gresp")
	due := e.gauge("Fällig ", "", "")
	later := e.gauge("Später ", "", "")
	retired := e.gauge("Aus ", "", "")
	noNext := e.gauge("Ohne Frist ", "", "")
	e.exec(`UPDATE gauges SET responsible_to = $2::uuid WHERE id = $1::uuid`, due, resp)
	e.setDue(due, 10, 30)
	e.setDue(later, 100, 30)
	e.setDue(retired, 1, 30)
	e.exec(`UPDATE gauges SET status = 'retired' WHERE id = $1::uuid`, retired)
	_ = noNext

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ { // zwei Läufe gleichzeitig
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := e.h.runGaugeTasks(e.ctx); err != nil {
				t.Errorf("Lauf: %v", err)
			}
		}()
	}
	wg.Wait()
	if _, err := e.h.runGaugeTasks(e.ctx); err != nil { // und ein dritter, später
		t.Fatal(err)
	}
	if n := e.openTasks(e.number(due)); n != 1 {
		t.Errorf("fälliges Messmittel: %d offene Aufgaben, erwartet 1", n)
	}
	for name, id := range map[string]string{"später": later, "ausgemustert": retired, "ohne Frist": noNext} {
		if n := e.openTasks(e.number(id)); n != 0 {
			t.Errorf("%s: %d Aufgaben, erwartet 0", name, n)
		}
	}
	var respTask, taskID string
	e.must(e.pool.QueryRow(e.ctx, `SELECT t.responsible_to::text, t.id::text FROM tasks t JOIN gauges g ON g.calib_task_id = t.id WHERE g.id = $1::uuid`, due).Scan(&respTask, &taskID))
	if respTask != resp {
		t.Errorf("Aufgabe nicht dem Verantwortlichen zugewiesen: %s", respTask)
	}
}

func TestGaugeCalibrationSetsDeadlineAndClosesTask(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	g := e.gauge("Kalibriert ", "", "")
	e.setDue(g, 5, 30)
	if _, err := e.h.runGaugeTasks(e.ctx); err != nil {
		t.Fatal(err)
	}
	if e.openTasks(e.number(g)) != 1 {
		t.Fatal("keine Aufgabe angelegt")
	}
	e.exec(`UPDATE gauges SET status = 'external', external_since = NOW() WHERE id = $1::uuid`, g)
	viewer := e.person("gcv", "gauges.view")
	cal := e.person("gcal", "gauges.view", "gauges.calibrate")
	done := gaugeToday().AddDate(0, 0, -1)
	form := url.Values{"done_on": {done.Format("2006-01-02")}, "result": {"ok"}, "performed_by": {"Labor X"},
		"soll": {"10,00", ""}, "ist": {"10,01", ""}, "abweichung": {"0,01", ""}, "einheit": {"mm", ""}}

	if w := e.serve("/gauges/{id}/calibrate", e.h.GaugeCalibrateWeb, e.req("POST", "/gauges/"+g+"/calibrate", viewer, form)); w.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", w.Code)
	}
	bad := url.Values{"done_on": {gaugeToday().AddDate(0, 0, 3).Format("2006-01-02")}, "result": {"ok"}}
	if w := e.serve("/gauges/{id}/calibrate", e.h.GaugeCalibrateWeb, e.req("POST", "/gauges/"+g+"/calibrate", cal, bad)); !strings.Contains(w.Header().Get("Location"), "fehler=") {
		t.Errorf("Datum in der Zukunft nicht abgewiesen: %s", w.Header().Get("Location"))
	}
	w := e.serve("/gauges/{id}/calibrate", e.h.GaugeCalibrateWeb, e.req("POST", "/gauges/"+g+"/calibrate", cal, form))
	if w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "fehler=") {
		t.Fatalf("Kalibrierung: %d %s", w.Code, w.Header().Get("Location"))
	}
	var status string
	var next, last time.Time
	var task *string
	e.must(e.pool.QueryRow(e.ctx, `SELECT status, next_due, last_calibrated, calib_task_id::text FROM gauges WHERE id = $1::uuid`, g).Scan(&status, &next, &last, &task))
	if status != "available" {
		t.Errorf("Status nach Rücklauf: %s", status)
	}
	if want := gaugeAddMonths(done, 12); !next.Equal(want) || !last.Equal(done) {
		t.Errorf("Frist %v / letzte %v, erwartet %v / %v", next, last, want, done)
	}
	if task != nil || e.openTasks(e.number(g)) != 0 {
		t.Error("Aufgabe nach der Kalibrierung noch offen")
	}
	if n := e.count(`SELECT COUNT(*) FROM gauge_calibrations WHERE gauge_id = $1::uuid AND jsonb_array_length("values") = 1`, g); n != 1 {
		t.Errorf("Kalibrierung mit einer Messreihe: %d", n)
	}
	// nicht kalibrierbar: ausmustern; danach keine Kalibrierung mehr
	nc := url.Values{"done_on": {done.Format("2006-01-02")}, "result": {"not_calibratable"}}
	e.serve("/gauges/{id}/calibrate", e.h.GaugeCalibrateWeb, e.req("POST", "/gauges/"+g+"/calibrate", cal, nc))
	if got := e.id(`SELECT status FROM gauges WHERE id = $1::uuid`, g); got != "retired" {
		t.Errorf("nicht kalibrierbar: Status %s", got)
	}
	if w := e.serve("/gauges/{id}/calibrate", e.h.GaugeCalibrateWeb, e.req("POST", "/gauges/"+g+"/calibrate", cal, form)); !strings.Contains(w.Header().Get("Location"), "fehler=") {
		t.Error("ausgemustertes Messmittel ließ sich kalibrieren")
	}
}

func TestGaugeWidgetShowsDueInSight(t *testing.T) {
	e := newGaugeEnv(t)
	dueA := e.gauge("WidgetA ", e.dA, "")
	dueB := e.gauge("WidgetB ", e.dB, "")
	e.setDue(dueA, -3, 30)
	e.setDue(dueB, -3, 30)
	viewer := e.person("gwid", "gauges.view@"+e.dA)
	items, err := loadListGauges(e.h, e.ctx, viewer, WidgetInstance{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var urls []string
	for _, it := range items.([]listItem) {
		urls = append(urls, it.URL)
	}
	got := strings.Join(urls, " ")
	if !strings.Contains(got, dueA) || strings.Contains(got, dueB) {
		t.Errorf("Widget: %v", urls)
	}
}
