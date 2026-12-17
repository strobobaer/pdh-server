//go:build integration

// Tanken am Fahrzeug (0.82.220): beide Werte in einer Transaktion, Rückfragen, Rechte, Verbrauch,
// Anlage ohne Tankmenge, mitgelieferte Messgrößen der Migration 358.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Fuel ./internal/web/
package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/readings"
)

type fuelEnv struct {
	*readEnv
	km, tank string
	actor    string // darf Werte an der Anlage eintragen (Abteilung der Anlage)
}

func newFuelEnv(t *testing.T) *fuelEnv {
	e := newReadEnv(t) // Feldsatz mit „Betriebsstunden“ (Zähler) und „Druck“
	f := &fuelEnv{readEnv: e}
	f.km = e.id(`INSERT INTO field_defs (field_set_id, name, field_type, unit) VALUES ($1::uuid, 'Kilometerstand', 'number', 'km') RETURNING id::text`, e.set)
	f.tank = e.id(`INSERT INTO field_defs (field_set_id, name, field_type, unit) VALUES ($1::uuid, 'Tankmenge', 'number', 'l') RETURNING id::text`, e.set)
	e.exec(`INSERT INTO field_measures (field_id, kind, max_rise_per_day) VALUES ($1::uuid, 'counter', 2000)`, f.km)
	e.exec(`INSERT INTO field_measures (field_id, kind) VALUES ($1::uuid, 'consumption')`, f.tank)
	f.actor = e.person("fa", "infrastructure.view@"+e.dA, "infrastructure.readings@"+e.dA)
	e.inRepoRoot()
	return f
}

func (f *fuelEnv) post(uid string, v url.Values) *httpResult {
	w := f.serve("/infrastructure/{id}/fuel", f.h.InfraFuelSaveWeb, f.req("POST", "/infrastructure/"+f.asset+"/fuel", uid, v))
	return &httpResult{Code: w.Code, Body: w.Body.String()}
}

type httpResult struct {
	Code int
	Body string
}

func (f *fuelEnv) n(field string) int {
	return f.count(`SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid AND voided_at IS NULL`, f.asset, field)
}

func at(d time.Duration) string { return time.Now().Add(d).Format("2006-01-02T15:04") }

func TestFuelSavesAllInOneTransaction(t *testing.T) {
	f := newFuelEnv(t)
	r := f.post(f.actor, url.Values{"liters": {"40,5"}, "km": {"1000"}, "hours": {"50"}, "at": {at(-48 * time.Hour)}})
	if r.Code != http.StatusOK || !strings.Contains(r.Body, "Tankung gespeichert") {
		t.Fatalf("erste Tankung: %d %s", r.Code, r.Body)
	}
	if f.n(f.km) != 1 || f.n(f.hours) != 1 || f.n(f.tank) != 1 {
		t.Fatalf("Einträge km/h/Tank: %d %d %d", f.n(f.km), f.n(f.hours), f.n(f.tank))
	}
	// alle drei zur selben Zeit
	if n := f.count(`SELECT COUNT(DISTINCT measured_at) FROM asset_readings WHERE infrastructure_id = $1::uuid`, f.asset); n != 1 {
		t.Errorf("verschiedene Zeitpunkte: %d", n)
	}
	// zweite Tankung: 60 l auf 500 km = 12 l/100 km, 30 h → 2 l/h
	r = f.post(f.actor, url.Values{"liters": {"60"}, "km": {"1500"}, "hours": {"80"}, "at": {at(-time.Hour)}})
	if r.Code != http.StatusOK || !strings.Contains(r.Body, "12 l/100 km") || !strings.Contains(r.Body, "2 l/h") {
		t.Fatalf("Verbrauch fehlt: %d %s", r.Code, r.Body)
	}
	if !strings.Contains(r.Body, "vollgetankt") {
		t.Error("Hinweis zur Annahme fehlt")
	}
	// Tankmenge wird bei der Wartung nie abgefragt
	cfg := f.cfg(f.tank)
	if d, err := readings.Due(f.ctx, f.pool, cfg, nil, time.Now()); err != nil || d {
		t.Errorf("Tankmenge bei jeder Wartung fällig: %v %v", d, err)
	}
}

func TestFuelRollsBackWhenOneValueFails(t *testing.T) {
	f := newFuelEnv(t)
	f.must(f.write(f.km, "1500", time.Now().Add(-72*time.Hour)))
	// Kilometerstand kleiner als der letzte: Rückfrage, nichts gespeichert (auch die Liter nicht)
	r := f.post(f.actor, url.Values{"liters": {"40"}, "km": {"900"}})
	if r.Code != http.StatusOK || !strings.Contains(r.Body, "kleiner als der letzte Stand") || !strings.Contains(r.Body, `name="reset_km"`) {
		t.Fatalf("Rückfrage fehlt: %d %s", r.Code, r.Body)
	}
	if f.n(f.tank) != 0 || f.n(f.km) != 1 {
		t.Fatalf("Rollback: Tank %d, km %d", f.n(f.tank), f.n(f.km))
	}
	// Ohne Grund wird der Tausch abgelehnt
	r = f.post(f.actor, url.Values{"liters": {"40"}, "km": {"900"}, "reset_km": {"1"}})
	if !strings.Contains(r.Body, "Grund") || f.n(f.tank) != 0 {
		t.Fatalf("Tausch ohne Grund: %s", r.Body)
	}
	// Mit Grund: alles gespeichert, Zähler als getauscht gekennzeichnet
	r = f.post(f.actor, url.Values{"liters": {"40"}, "km": {"900"}, "reset_km": {"1"}, "note": {"Tacho getauscht"}})
	if !strings.Contains(r.Body, "Tankung gespeichert") || f.n(f.tank) != 1 || f.n(f.km) != 2 {
		t.Fatalf("mit Grund: %s", r.Body)
	}
	if n := f.count(`SELECT COUNT(*) FROM asset_readings WHERE field_id = $1::uuid AND meter_reset`, f.km); n != 1 {
		t.Errorf("Tausch nicht vermerkt: %d", n)
	}
	// Ungewöhnlich hoher Anstieg: Rückfrage „Trotzdem speichern“, nichts gespeichert
	r = f.post(f.actor, url.Values{"liters": {"40"}, "km": {"900000"}})
	if !strings.Contains(r.Body, "ungewöhnlich hoch") || !strings.Contains(r.Body, `name="confirm"`) || f.n(f.tank) != 1 {
		t.Fatalf("Anstieg: %s", r.Body)
	}
	r = f.post(f.actor, url.Values{"liters": {"40"}, "km": {"900000"}, "confirm": {"1"}})
	if !strings.Contains(r.Body, "Tankung gespeichert") || f.n(f.tank) != 2 {
		t.Fatalf("bestätigt: %s", r.Body)
	}
}

func TestFuelInputErrors(t *testing.T) {
	f := newFuelEnv(t)
	for name, v := range map[string]url.Values{
		"ohne Liter":      {"km": {"100"}},
		"Liter null":      {"liters": {"0"}},
		"Liter Text":      {"liters": {"viel"}},
		"Zukunft":         {"liters": {"10"}, "at": {at(3 * time.Hour)}},
		"Kilometer Text":  {"liters": {"10"}, "km": {"x"}},
		"Vermerk zu lang": {"liters": {"10"}, "note": {strings.Repeat("a", 501)}},
	} {
		r := f.post(f.actor, v)
		if r.Code != http.StatusOK || !strings.Contains(r.Body, "ar-note bad") {
			t.Errorf("%s: %d", name, r.Code)
		}
	}
	if f.n(f.tank) != 0 || f.n(f.km) != 0 {
		t.Errorf("Fehleingaben haben gespeichert: %d %d", f.n(f.tank), f.n(f.km))
	}
}

func TestFuelRightsAndAssetWithoutTank(t *testing.T) {
	f := newFuelEnv(t)
	writer := f.person("fw", "infrastructure.view@"+f.dA, "infrastructure.readings@"+f.dA)
	viewer := f.person("fv", "infrastructure.view@"+f.dA)
	foreign := f.person("ff", "infrastructure.view@"+f.dB, "infrastructure.readings@"+f.dB)
	if r := f.post(viewer, url.Values{"liters": {"10"}}); r.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", r.Code)
	}
	if r := f.post(foreign, url.Values{"liters": {"10"}}); r.Code != http.StatusForbidden {
		t.Errorf("fremde Abteilung: %d", r.Code)
	}
	if f.n(f.tank) != 0 {
		t.Fatal("ohne Recht gespeichert")
	}
	if r := f.post(writer, url.Values{"liters": {"10"}}); r.Code != http.StatusOK || f.n(f.tank) != 1 {
		t.Errorf("mit Recht: %d, Einträge %d", r.Code, f.n(f.tank))
	}
	path := "/infrastructure/" + f.asset + "/readings"
	if w := f.serve("/infrastructure/{id}/readings", f.h.InfraReadingsWeb, f.req("GET", path, viewer, nil)); strings.Contains(w.Body.String(), "Tankung speichern") {
		t.Error("Nur-Lesen-Person sieht das Tank-Formular")
	}
	if w := f.serve("/infrastructure/{id}/readings", f.h.InfraReadingsWeb, f.req("GET", path, writer, nil)); !strings.Contains(w.Body.String(), "Tankung speichern") {
		t.Error("Schreibende Person sieht das Tank-Formular nicht")
	}
	// Anlage ohne Messgröße Tankmenge: kein Formular, Eintragen abgelehnt
	f.exec(`UPDATE field_measures SET active = false WHERE field_id = $1::uuid`, f.tank)
	if w := f.serve("/infrastructure/{id}/readings", f.h.InfraReadingsWeb, f.req("GET", path, writer, nil)); strings.Contains(w.Body.String(), "Tankung speichern") {
		t.Error("Formular ohne Tankmenge")
	}
	if r := f.post(writer, url.Values{"liters": {"10"}}); !strings.Contains(r.Body, "keine Messgröße") || f.n(f.tank) != 1 {
		t.Errorf("ohne Tankmenge: %s", r.Body)
	}
	// Kilometer an einer Anlage ohne Kilometerstand
	f.exec(`UPDATE field_measures SET active = true WHERE field_id = $1::uuid`, f.tank)
	f.exec(`UPDATE field_measures SET active = false WHERE field_id = $1::uuid`, f.km)
	if r := f.post(writer, url.Values{"liters": {"10"}, "km": {"5"}}); !strings.Contains(r.Body, "keine Messgröße") || f.n(f.tank) != 1 {
		t.Errorf("ohne Kilometerstand: %s", r.Body)
	}
}

// Migration 358: die drei Messgrößen im Feldsatz „Fahrzeug“ (den 266 anlegt).
func TestFuelMigrationMeasures(t *testing.T) {
	f := newFuelEnv(t)
	if f.count(`SELECT COUNT(*) FROM field_sets WHERE module = 'infrastructure' AND active AND lower(name) = 'fahrzeug'`) == 0 {
		t.Skip("kein Feldsatz Fahrzeug in dieser Datenbank")
	}
	want := map[string]struct {
		unit, kind string
	}{"Kilometerstand": {"km", "counter"}, "Betriebsstunden": {"h", "counter"}, "Tankmenge": {"l", "consumption"}}
	for name, w := range want {
		var unit, kind string
		err := f.pool.QueryRow(f.ctx, `SELECT d.unit, m.kind FROM field_sets s JOIN field_defs d ON d.field_set_id = s.id
			JOIN field_measures m ON m.field_id = d.id WHERE s.module = 'infrastructure' AND s.active AND lower(s.name) = 'fahrzeug'
			AND d.name = $1 AND d.field_type = 'number' LIMIT 1`, name).Scan(&unit, &kind)
		if err != nil || unit != w.unit || kind != w.kind {
			t.Errorf("%s: %q %q %v", name, unit, kind, err)
		}
	}
}
