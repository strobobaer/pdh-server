//go:build integration

// Plausibilitätsprüfung der Messwerte (0.82.235): erster Wert ungeprüft, ab dem zweiten Prozent, absolut und
// Min/Max, unplausibel nur nach Bestätigung mit Grund, Quellen nur gekennzeichnet, Anzeige und Prüfpunkt.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ReadingPlausible ./internal/web/
package web

import (
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/readings"
	"pdh/internal/modules/maintenance"
)

func (e *readEnv) plausState(field string) (state, text, note string) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT plaus_state, plaus_text, note FROM asset_readings WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid
		AND voided_at IS NULL ORDER BY measured_at DESC, entered_at DESC LIMIT 1`, e.asset, field).Scan(&state, &text, &note))
	return
}

func TestReadingPlausibleWrite(t *testing.T) {
	e := newReadEnv(t)
	now := time.Now()
	e.exec(`UPDATE field_measures SET plausible = true, plausible_pct = 20, required = false WHERE field_id = $1::uuid`, e.press)
	at := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }
	// erster Wert: nichts zu vergleichen
	e.must(e.write(e.press, "4", at(10)))
	if s, _, _ := e.plausState(e.press); s != "" {
		t.Fatalf("erster Wert: %q", s)
	}
	// innerhalb 20 %
	e.must(e.write(e.press, "4,5", at(9)))
	// über 20 %: Rückfrage
	var rise *readings.RiseError
	err := e.write(e.press, "5,9", at(8))
	if !errors.As(err, &rise) || !rise.Implausible || !strings.Contains(rise.Msg, "Vorwert 4,5 bar") {
		t.Fatalf("unplausibel: %v", err)
	}
	if n := e.count(`SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid AND voided_at IS NULL`, e.asset, e.press); n != 2 {
		t.Fatalf("nach Ablehnung %d Werte", n)
	}
	// Bestätigung ohne Grund genügt nicht
	if err := e.write(e.press, "5,9", at(8), func(x *readings.Entry) { x.ConfirmPlausible = true }); !errors.As(err, &rise) || !rise.Implausible {
		t.Fatalf("ohne Grund: %v", err)
	}
	// mit Grund: gespeichert, rot gekennzeichnet, Grund am Wert
	e.must(e.write(e.press, "5,9", at(8), func(x *readings.Entry) { x.ConfirmPlausible, x.Note = true, "Ventil gewechselt" }))
	state, text, note := e.plausState(e.press)
	if state != readings.PlausBad || !strings.Contains(text, "erlaubt ±20 %") || note != "Wert stimmt – Ventil gewechselt" {
		t.Fatalf("bestätigt: %q %q %q", state, text, note)
	}
	// Min/Max zählt als Maßstab (Max 6): 6,5 liegt gegenüber 5,9 innerhalb 20 %, aber über dem Maximum
	if err := e.write(e.press, "6,5", at(7)); !errors.As(err, &rise) || !strings.Contains(rise.Msg, "außerhalb 2–6 bar") {
		t.Fatalf("Maximum: %v", err)
	}
	// absolut
	e.exec(`UPDATE field_measures SET plausible_pct = NULL, plausible_abs = 0.5 WHERE field_id = $1::uuid`, e.press)
	e.must(e.write(e.press, "5,5", at(6)))
	if err := e.write(e.press, "4,8", at(5)); !errors.As(err, &rise) || !strings.Contains(rise.Msg, "±0,5 bar") {
		t.Fatalf("absolut: %v", err)
	}
	// Quellen und Dateien (Import) werden nur gekennzeichnet, nie nachgefragt
	e.must(e.write(e.press, "3,9", at(4), func(x *readings.Entry) { x.Source = "import" }))
	if s, _, _ := e.plausState(e.press); s != readings.PlausBad {
		t.Fatalf("Import: %q", s)
	}
	// Abweichung an der Anlage: ausschalten
	e.exec(`INSERT INTO infra_measures (infrastructure_id, field_id, plausible) VALUES ($1::uuid, $2::uuid, false)`, e.asset, e.press)
	e.must(e.write(e.press, "1,5", at(3)))
	if s, _, _ := e.plausState(e.press); s != "" {
		t.Fatalf("ausgeschaltet: %q", s)
	}
	// Zähler werden nicht auf Plausibilität geprüft
	e.exec(`UPDATE field_measures SET plausible = true, plausible_pct = 1 WHERE field_id = $1::uuid`, e.hours)
	e.must(e.write(e.hours, "100", at(30)))
	e.must(e.write(e.hours, "150", at(20)))
	if s, _, _ := e.plausState(e.hours); s != "" {
		t.Fatalf("Zähler: %q", s)
	}
}

func TestReadingPlausibleFormAndDisplay(t *testing.T) {
	e := newReadEnv(t)
	e.exec(`UPDATE field_measures SET plausible = true, plausible_pct = 20, ticket = false, required = false WHERE field_id = $1::uuid`, e.press)
	writer := e.person("rw", "infrastructure.view@"+e.dA, "infrastructure.readings@"+e.dA)
	post := func(v url.Values) string {
		e.inRepoRoot()
		return e.serve("/infrastructure/{id}/readings", e.h.InfraReadingSaveWeb,
			e.req("POST", "/infrastructure/"+e.asset+"/readings", writer, v)).Body.String()
	}
	post(url.Values{"field": {e.press}, "value": {"4"}})
	body := post(url.Values{"field": {e.press}, "value": {"5,9"}})
	if !strings.Contains(body, "Grund, warum der Wert stimmt") || !strings.Contains(body, "wirkt unplausibel") {
		t.Fatalf("Rückfrage fehlt:\n%s", body)
	}
	body = post(url.Values{"field": {e.press}, "value": {"5,9"}, "confirm": {"1"}, "note": {"Ventil neu"}})
	if !strings.Contains(body, "Wert gespeichert.") || !strings.Contains(body, "Unplausibel:") || !strings.Contains(body, "Wert stimmt – Ventil neu") {
		t.Fatalf("Anzeige nach Bestätigung:\n%s", body)
	}
}

func TestReadingPlausibleStep(t *testing.T) {
	e := newReadEnv(t)
	e.exec(`UPDATE field_measures SET plausible = true, plausible_pct = 20, required = false, ticket = false WHERE field_id = $1::uuid`, e.press)
	now := time.Now()
	e.must(e.write(e.press, "4", now.AddDate(0, 0, -3)))
	e.must(e.write(e.hours, "1000", now.AddDate(0, 0, -30)))
	every := 100.0
	plan, err := e.h.maint.CreatePlan(e.ctx, &maintenance.PlanInput{Name: "Öl " + e.sfx, InfrastructureID: e.asset,
		IntervalUnit: maintenance.UnitMonth, IntervalCount: 1, CounterFieldID: e.hours, CounterMode: maintenance.CounterEvery, CounterEvery: &every}, e.user)
	e.must(err)
	e.must(e.write(e.hours, "1100", time.Time{}))
	_, err = e.h.maint.EnsureCounterPlans(e.ctx, e.asset, e.hours, e.user)
	e.must(err)
	task := e.id(`SELECT id::text FROM maintenance_tasks WHERE plan_id = $1::uuid`, plan)
	steps, err := e.h.maint.Steps(e.ctx, task)
	e.must(err)
	var ref string
	for _, s := range steps {
		if s.MeasureFieldID == e.press {
			ref = s.ID
		}
	}
	if ref == "" {
		t.Fatal("Messpunkt Druck fehlt")
	}
	save := func(in maintenance.StepSave) (*maintenance.TaskStep, error) {
		in.TaskID, in.StepRef, in.UserID = task, ref, e.user
		return e.h.maint.SaveStepWith(e.ctx, in)
	}
	var rise *readings.RiseError
	if _, err := save(maintenance.StepSave{Value: "5,9"}); !errors.As(err, &rise) || !rise.Implausible {
		t.Fatalf("Punkt unplausibel: %v", err)
	}
	s, err := save(maintenance.StepSave{Value: "5,9", ConfirmPlausible: true, Note: "Filter getauscht"})
	e.must(err)
	if !s.Implausible || !strings.Contains(s.PlausText, "Vorwert 4 bar") {
		t.Fatalf("Punkt nach Bestätigung: %+v", s)
	}
	// Die App fragt nicht nach (kann es noch nicht): nur kennzeichnen
	s, err = save(maintenance.StepSave{Value: "7", PlausMarkOnly: true})
	e.must(err)
	if !s.Implausible {
		t.Fatalf("App-Weg: nicht gekennzeichnet: %+v", s)
	}
	e.must(func() error {
		_, err := save(maintenance.StepSave{Value: "5,9", ConfirmPlausible: true, Note: "Filter getauscht"})
		return err
	}())
	// Ansehen liefert dieselbe Kennzeichnung
	steps, err = e.h.maint.Steps(e.ctx, task)
	e.must(err)
	for _, st := range steps {
		if st.MeasureFieldID == e.press && !st.Implausible {
			t.Errorf("Anzeige des gespeicherten Punkts: %+v", st)
		}
	}
	// Vorwert verborgen: der Text nennt ihn nicht
	ctx := maintenance.WithPrevHidden(e.ctx, func(string, bool) bool { return true })
	steps, err = e.h.maint.Steps(ctx, task)
	e.must(err)
	for _, st := range steps {
		if st.MeasureFieldID == e.press && (!st.Implausible || st.PlausText != "") {
			t.Errorf("verborgener Vorwert: %+v", st)
		}
	}
}

// Grenzfälle der Prüfung: Vorwert 0, unbestätigte Ausreißer zählen nicht als Vorwert.
func TestReadingPlausibleEdges(t *testing.T) {
	e := newReadEnv(t)
	now := time.Now()
	at := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }
	temp := e.id(`INSERT INTO field_defs (field_set_id, name, field_type, unit) VALUES ($1::uuid, 'Temperatur', 'number', '°C') RETURNING id::text`, e.set)
	e.exec(`INSERT INTO field_measures (field_id, kind, plausible, plausible_pct) VALUES ($1::uuid, 'measure', true, 20)`, temp)
	// Vorwert 0 mit nur Prozent: nicht prüfbar, nie ein Fehlalarm
	e.must(e.write(temp, "0", at(10)))
	e.must(e.write(temp, "5", at(9)))
	if s, txt, _ := e.plausState(temp); s != readings.PlausUnchecked || !strings.Contains(txt, "Vorwert 0 – Prozentprüfung nicht möglich") {
		t.Fatalf("Vorwert 0: %q %q", s, txt)
	}
	// ein von der Quelle gelieferter, unbestätigter Ausreißer wird nicht zum Vorwert
	e.must(e.write(temp, "10", at(8), func(x *readings.Entry) { x.ConfirmPlausible, x.Note = true, "Sprung ist echt" }))
	e.must(e.write(temp, "20", at(7), func(x *readings.Entry) { x.Source = "import" })) // +100 %: gekennzeichnet
	if s, _, _ := e.plausState(temp); s != readings.PlausBad {
		t.Fatalf("Ausreißer: %q", s)
	}
	e.must(e.write(temp, "10,5", at(6))) // gegen 10 (nicht gegen 20) innerhalb 20 %
	if s, _, _ := e.plausState(temp); s != "" {
		t.Fatalf("nach dem Ausreißer: %q", s)
	}
	// ein zu langer Grund wird abgelehnt statt gekürzt
	err := e.write(temp, "30", at(5), func(x *readings.Entry) { x.ConfirmPlausible, x.Note = true, strings.Repeat("x", 460) })
	if err == nil || !strings.Contains(err.Error(), "zu lang") {
		t.Fatalf("langer Grund: %v", err)
	}
}
