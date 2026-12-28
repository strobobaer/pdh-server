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
	e.exec(`INSERT INTO field_measures (field_id, kind, max_rise_per_day, cycle_type) VALUES ($1::uuid, 'counter', 2000, 'event')`, f.km)
	e.exec(`INSERT INTO field_measures (field_id, kind, cycle_type) VALUES ($1::uuid, 'consumption', 'event')`, f.tank)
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
	r = f.post(f.actor, url.Values{"liters": {"40"}, "km": {"900"}, "reset_km": {"1"}, "reset_note_km": {"Tacho getauscht"}, "note": {"Tankstelle Nord"}})
	if !strings.Contains(r.Body, "Tankung gespeichert") || f.n(f.tank) != 1 || f.n(f.km) != 2 {
		t.Fatalf("mit Grund: %s", r.Body)
	}
	if n := f.count(`SELECT COUNT(*) FROM asset_readings WHERE field_id = $1::uuid AND meter_reset`, f.km); n != 1 {
		t.Errorf("Tausch nicht vermerkt: %d", n)
	}
	// K4: der Grund des Tauschs hängt nur am getauschten Zähler, die Tankmenge trägt den Vermerk der Tankung
	if n := f.count(`SELECT COUNT(*) FROM asset_readings WHERE field_id = $1::uuid AND meter_reset AND note = 'Tacho getauscht'`, f.km); n != 1 {
		t.Errorf("Grund am Zähler: %d", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM asset_readings WHERE field_id = $1::uuid AND note = 'Tankstelle Nord'`, f.tank); n != 1 {
		t.Errorf("Vermerk an der Tankmenge: %d", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM asset_readings WHERE field_id = $1::uuid AND note = 'Tacho getauscht'`, f.tank); n != 0 {
		t.Errorf("Grund des Tauschs an der Tankmenge: %d", n)
	}
	// Ungewöhnlich hoher Anstieg: Rückfrage „Trotzdem speichern“, nichts gespeichert
	r = f.post(f.actor, url.Values{"liters": {"40"}, "km": {"900000"}})
	if !strings.Contains(r.Body, "ungewöhnlich hoch") || !strings.Contains(r.Body, `name="confirm_km"`) || f.n(f.tank) != 1 {
		t.Fatalf("Anstieg: %s", r.Body)
	}
	r = f.post(f.actor, url.Values{"liters": {"40"}, "km": {"900000"}, "confirm_km": {"1"}})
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

// K1: Zählertausch zwischen zwei Tankungen ergibt keinen falschen Verbrauch.
func TestFuelNoRateAcrossMeterReset(t *testing.T) {
	f := newFuelEnv(t)
	f.post(f.actor, url.Values{"liters": {"40"}, "km": {"100000"}, "at": {at(-72 * time.Hour)}})
	r := f.post(f.actor, url.Values{"liters": {"40"}, "km": {"50"}, "reset_km": {"1"}, "reset_note_km": {"Tacho getauscht"}, "at": {at(-48 * time.Hour)}})
	if !strings.Contains(r.Body, "Tankung gespeichert") || strings.Contains(r.Body, "l/100 km") {
		t.Fatalf("nach dem Tausch kein Verbrauch: %s", r.Body)
	}
	r = f.post(f.actor, url.Values{"liters": {"45"}, "km": {"600"}, "at": {at(-24 * time.Hour)}})
	if !strings.Contains(r.Body, "8,2 l/100 km") {
		t.Fatalf("nächste Tankung rechnet wieder: %s", r.Body)
	}
}

// K2: Der Verbrauch hängt nicht an den letzten 500 Einträgen eines Zählers.
func TestFuelRateWithManyCounterEntries(t *testing.T) {
	f := newFuelEnv(t)
	f.post(f.actor, url.Values{"liters": {"50"}, "km": {"1000"}, "at": {at(-200 * time.Hour)}})
	f.post(f.actor, url.Values{"liters": {"60"}, "km": {"1500"}, "at": {at(-100 * time.Hour)}})
	f.exec(`INSERT INTO asset_readings (infrastructure_id, field_id, value, value_num, measured_at, source)
		SELECT $1::uuid, $2::uuid, g::text, g, now() - interval '90 hours' + (g || ' seconds')::interval, 'manual' FROM generate_series(1501, 2100) g`, f.asset, f.km)
	r := f.post(f.actor, url.Values{"liters": {"50"}, "km": {"2500"}, "at": {at(-10 * time.Hour)}})
	if !strings.Contains(r.Body, "5 l/100 km") { // 50 l auf 1000 km
		t.Fatalf("Verbrauch fehlt bei vielen Zählerständen: %s", r.Body)
	}
}

// K3: Die Bestätigung gilt nur für den Zähler, der gefragt hat.
func TestFuelConfirmIsPerCounter(t *testing.T) {
	f := newFuelEnv(t)
	f.must(f.write(f.km, "1000", time.Now().Add(-72*time.Hour)))
	f.must(f.write(f.hours, "100", time.Now().Add(-72*time.Hour)))
	both := url.Values{"liters": {"40"}, "km": {"900000"}, "hours": {"90000"}}
	r := f.post(f.actor, both)
	if !strings.Contains(r.Body, `name="confirm_km"`) || f.n(f.tank) != 0 {
		t.Fatalf("erst Kilometer fragen: %s", r.Body)
	}
	both.Set("confirm_km", "1")
	r = f.post(f.actor, both)
	if !strings.Contains(r.Body, `name="confirm_hours"`) || !strings.Contains(r.Body, `name="confirm_km"`) || f.n(f.tank) != 0 {
		t.Fatalf("Betriebsstunden fragen noch einmal: %s", r.Body)
	}
	both.Set("confirm_hours", "1")
	if r = f.post(f.actor, both); !strings.Contains(r.Body, "Tankung gespeichert") || f.n(f.tank) != 1 {
		t.Fatalf("beide bestätigt: %s", r.Body)
	}
}

// W2: Ein Füllstand „Tankmenge“ der Art Messwert bekommt keinen Tanken-Knopf; ohne Zeitpunkt gilt jetzt mit Sekunden (0.82.468, wie der Einzelwert),
// an der Tankmenge kein allgemeines Eintragsformular.
func TestFuelKindAndCardForm(t *testing.T) {
	f := newFuelEnv(t)
	path := "/infrastructure/" + f.asset + "/readings"
	w := f.serve("/infrastructure/{id}/readings", f.h.InfraReadingsWeb, f.req("GET", path, f.actor, nil))
	if !strings.Contains(w.Body.String(), "Tankung speichern") || !strings.Contains(w.Body.String(), "Tankungen trägst du über") {
		t.Fatal("Tanken-Formular oder Hinweis fehlt")
	}
	if strings.Contains(w.Body.String(), `name="field" value="`+f.tank+`"`) {
		t.Error("allgemeines Formular „Wert eintragen“ an der Tankmenge")
	}
	if !strings.Contains(w.Body.String(), "Wird in der Wartung nicht abgefragt") {
		t.Error("Hinweis zur Zyklusart fehlt")
	}
	f.exec(`UPDATE field_measures SET kind = 'measure' WHERE field_id = $1::uuid`, f.tank)
	w = f.serve("/infrastructure/{id}/readings", f.h.InfraReadingsWeb, f.req("GET", path, f.actor, nil))
	if strings.Contains(w.Body.String(), "Tankung speichern") {
		t.Error("Füllstand „Tankmenge“ der Art Messwert wird tankbar")
	}
	if r := f.post(f.actor, url.Values{"liters": {"10"}}); !strings.Contains(r.Body, "keine Messgröße") || f.n(f.tank) != 0 {
		t.Errorf("Tanken am Füllstand: %s", r.Body)
	}
	f.exec(`UPDATE field_measures SET kind = 'consumption' WHERE field_id = $1::uuid`, f.tank)
	if r := f.post(f.actor, url.Values{"liters": {"10"}}); !strings.Contains(r.Body, "Tankung gespeichert") {
		t.Fatalf("Tankung: %s", r.Body)
	}
	if n := f.count(`SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid AND measured_at BETWEEN now() - interval '30 seconds' AND now() + interval '5 seconds'`, f.asset, f.tank); n != 1 {
		t.Errorf("Zeitpunkt ist nicht jetzt: %d", n)
	}
}

// W1: Die Zyklusart „event“ ist erlaubt, andere Werte nicht.
func TestFuelEventCycleConstraint(t *testing.T) {
	f := newFuelEnv(t)
	f.exec(`UPDATE field_measures SET cycle_type = 'event' WHERE field_id = $1::uuid`, f.tank)
	f.exec(`INSERT INTO infra_measures (infrastructure_id, field_id, cycle_type) VALUES ($1::uuid, $2::uuid, 'event')`, f.asset, f.km)
	if _, err := f.pool.Exec(f.ctx, `UPDATE field_measures SET cycle_type = 'sonst' WHERE field_id = $1::uuid`, f.tank); err == nil {
		t.Error("unbekannte Zyklusart angenommen")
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
		var unit, kind, cycle string
		err := f.pool.QueryRow(f.ctx, `SELECT d.unit, m.kind, m.cycle_type FROM field_sets s JOIN field_defs d ON d.field_set_id = s.id
			JOIN field_measures m ON m.field_id = d.id WHERE s.module = 'infrastructure' AND s.active AND lower(s.name) = 'fahrzeug'
			AND d.name = $1 AND d.field_type = 'number' LIMIT 1`, name).Scan(&unit, &kind, &cycle)
		if err != nil || unit != w.unit || kind != w.kind || cycle != "event" {
			t.Errorf("%s: %q %q %q %v", name, unit, kind, cycle, err)
		}
	}
}
