//go:build integration

// Betriebsmittel „Erfassen“ und „Erfasste Werte“ (0.82.469): Sicht, Zählerregeln, doppeltes Absenden, Ungültigsetzen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Equipment ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/readings"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tickets"
)

// ecEnv: Fahrzeug in Abteilung A, Fremdwagen in B, beide mit Kilometerstand, Betriebsstunden und Tankmenge.
type ecEnv struct {
	*eqEnv
	km, hours, tank    string
	hall, car, carName string
	other, otherName   string
}

// captureFields: die Messgrößen, die das PDH an Fahrzeugen von Haus aus hat (Migration 358); räumt deren Werte an ids auf.
func captureFields(e *atEnv, ids ...string) (km, hours, tank string) {
	e.t.Helper()
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM asset_readings WHERE infrastructure_id = ANY($1::uuid[])`, ids)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = ANY($1::uuid[])`, ids)
	})
	cfgs, err := readings.Configs(e.ctx, e.pool, ids[0], false)
	e.must(err)
	fs := readings.FuelOf(cfgs)
	if fs.Km == nil || fs.Hours == nil || fs.Tank == nil {
		e.t.Fatalf("Messgrößen am Fahrzeug fehlen: %+v", cfgs)
	}
	return fs.Km.FieldID, fs.Hours.FieldID, fs.Tank.FieldID
}

func newECEnv(t *testing.T) *ecEnv {
	e := &ecEnv{eqEnv: newEQEnv(t)}
	e.h.tickets = tickets.NewService(tickets.NewRepository(e.pool))
	e.h.maint = maintenance.NewService(maintenance.NewRepository(e.pool))
	e.hall, _ = e.asset("EC-Halle ", "building", "", e.dA)
	e.car, e.carName = e.asset("EC-Stapler ", "vehicle", e.hall, "")
	e.other, e.otherName = e.asset("EC-Fremdwagen ", "vehicle", "", e.dB)
	e.km, e.hours, e.tank = captureFields(e.atEnv, e.car, e.other)
	return e
}

func (e *ecEnv) get(uid, target string) *httptest.ResponseRecorder {
	e.t.Helper()
	path, _, _ := strings.Cut(target, "?")
	fn := e.h.EquipmentCaptureWeb
	if path == equipmentReadingsURL {
		fn = e.h.EquipmentReadingsWeb
	}
	return e.serve(path, fn, e.req("GET", target, uid, nil))
}

func (e *ecEnv) save(uid string, kv ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.serve(equipmentCaptureURL, e.h.EquipmentCaptureSaveWeb, e.req("POST", equipmentCaptureURL, uid, captureKV(kv...)))
}

func (e *ecEnv) void(uid, rid, reason string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.serve(equipmentReadingsURL+"/{rid}/ungueltig", e.h.EquipmentReadingVoidWeb,
		e.req("POST", equipmentReadingsURL+"/"+rid+"/ungueltig", uid, url.Values{"reason": {reason}, "back": {"zweig=fleet"}}))
}

func captureKV(kv ...string) url.Values {
	v := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return v
}

func (e *ecEnv) values(infra, field string) int {
	e.t.Helper()
	return e.count(`SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid AND voided_at IS NULL`, infra, field)
}

func captureText(t *testing.T, what, body string, has, lacks []string) {
	t.Helper()
	for _, s := range has {
		if !strings.Contains(body, s) {
			t.Errorf("%s: %q fehlt", what, s)
		}
	}
	for _, s := range lacks {
		if strings.Contains(body, s) {
			t.Errorf("%s: %q steht da", what, s)
		}
	}
}

const ecArea = "bereich.betriebsmittel"

func TestEquipmentCaptureSight(t *testing.T) {
	e := newECEnv(t)
	_, plainName := e.asset("EC-Ohne ", "hose", e.hall, "") // ohne Messgröße
	onlyA := e.newFrameUser("eca", "equipment.view@"+e.dA, "infrastructure.view", "infrastructure.readings@"+e.dA, ecArea)
	reader := e.newFrameUser("ecr", "equipment.view", "infrastructure.view", ecArea)
	none := e.newFrameUser("ecn", "infrastructure.view", "infrastructure.readings", ecArea)
	e.warm()
	e.inRepoRoot()

	w := e.get(onlyA, equipmentCaptureURL)
	if w.Code != http.StatusOK {
		t.Fatalf("Seite: %d %s", w.Code, w.Body)
	}
	captureText(t, "Auswahl", w.Body.String(), []string{e.carName, `data-scan-to="/betriebsmittel/erfassen?code="`}, []string{e.otherName, plainName})
	captureText(t, "Suche ohne Treffer", e.get(onlyA, equipmentCaptureURL+"?q=gibtesnicht").Body.String(), []string{"Kein Gerät gefunden."}, []string{e.carName})
	captureText(t, "Suche", e.get(onlyA, equipmentCaptureURL+"?q=ec-stap").Body.String(), []string{e.carName}, nil)
	captureText(t, "Gerät", e.get(onlyA, equipmentCaptureURL+"?geraet="+e.car).Body.String(),
		[]string{e.carName, `name="liters"`, `name="km"`, `name="once"`, "Betriebsstunden"}, nil)

	// QR-Code am Gerät: eigenes Gerät öffnet das Formular, ein fremdes wird nicht verraten
	if w := e.get(onlyA, equipmentCaptureURL+"?code="+url.QueryEscape("https://pdh.example/a/"+e.car)); w.Header().Get("Location") != equipmentCaptureURL+"?geraet="+e.car {
		t.Errorf("QR-Code: %d %q", w.Code, w.Header().Get("Location"))
	}
	captureText(t, "fremder QR-Code", e.get(onlyA, equipmentCaptureURL+"?code="+url.QueryEscape("https://pdh.example/a/"+e.other)).Body.String(),
		[]string{"Zu diesem Code gibt es kein Gerät"}, []string{e.otherName})

	// direkte Adresse und direktes Absenden an einem fremden Gerät scheitern
	if w := e.get(onlyA, equipmentCaptureURL+"?geraet="+e.other); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), e.otherName) {
		t.Errorf("fremdes Gerät: %d %s", w.Code, w.Body)
	}
	if w := e.save(onlyA, "geraet", e.other, "once", newBookOnce(), "field", e.km, "value", "10"); w.Code != http.StatusNotFound {
		t.Errorf("Speichern am fremden Gerät: %d", w.Code)
	}
	// nur ansehen: keine Geräte zum Eintragen, Speichern scheitert
	captureText(t, "nur lesen", e.get(reader, equipmentCaptureURL).Body.String(), nil, []string{e.carName})
	if w := e.save(reader, "geraet", e.car, "once", newBookOnce(), "field", e.km, "value", "10"); w.Code != http.StatusNotFound {
		t.Errorf("Speichern ohne Recht: %d", w.Code)
	}
	if n := e.values(e.other, e.km) + e.values(e.car, e.km); n != 0 {
		t.Errorf("%d Werte trotz fehlendem Recht", n)
	}
	for _, u := range []string{equipmentCaptureURL, equipmentReadingsURL, equipmentReadingsURL + "?export=csv"} {
		if w := e.get(none, u); w.Code != http.StatusForbidden {
			t.Errorf("%s ohne equipment.view: %d", u, w.Code)
		}
	}
}

func TestEquipmentCaptureCounterRules(t *testing.T) {
	e := newECEnv(t)
	uid := e.newFrameUser("ecz", "equipment.view@"+e.dA, "infrastructure.view", "infrastructure.readings@"+e.dA, ecArea)
	e.warm()
	e.inRepoRoot()

	// Tankung: alle drei Werte; ein zweites Absenden derselben Seite speichert nichts
	once := newBookOnce()
	tank := []string{"geraet", e.car, "once", once, "what", "tank", "liters", "40", "km", "1000", "hours", "50"}
	if w := e.save(uid, tank...); w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "ok=tank") {
		t.Fatalf("Tankung: %d %s", w.Code, w.Body)
	}
	if w := e.save(uid, tank...); w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "ok=doppelt") {
		t.Errorf("zweites Absenden: %d %q", w.Code, w.Header().Get("Location"))
	}
	if a, b, c := e.values(e.car, e.km), e.values(e.car, e.hours), e.values(e.car, e.tank); a != 1 || b != 1 || c != 1 {
		t.Fatalf("Werte km/h/l: %d %d %d", a, b, c)
	}
	// ohne Kennung wird nichts gespeichert
	if w := e.save(uid, "geraet", e.car, "field", e.km, "value", "1001"); w.Code != http.StatusUnprocessableEntity || e.values(e.car, e.km) != 1 {
		t.Errorf("ohne Kennung: %d", w.Code)
	}

	// kleinerer Stand: Rückfrage; Tausch nur mit Grund
	once = newBookOnce()
	w := e.save(uid, "geraet", e.car, "once", once, "field", e.km, "value", "900")
	captureText(t, "kleiner", w.Body.String(), []string{`name="reset" value="1"`, `value="` + once + `"`, "Zähler getauscht oder zurückgesetzt"}, nil)
	if w.Code != http.StatusUnprocessableEntity || e.values(e.car, e.km) != 1 {
		t.Fatalf("kleinerer Stand gespeichert: %d", w.Code)
	}
	if w := e.save(uid, "geraet", e.car, "once", once, "field", e.km, "value", "900", "reset", "1"); w.Code != http.StatusUnprocessableEntity || e.values(e.car, e.km) != 1 {
		t.Errorf("Tausch ohne Grund: %d", w.Code)
	}
	if w := e.save(uid, "geraet", e.car, "once", once, "field", e.km, "value", "900", "reset", "1", "note", "Tacho neu"); w.Code != http.StatusSeeOther {
		t.Fatalf("Tausch mit Grund: %d %s", w.Code, w.Body)
	}
	if n := e.count(`SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = $1::uuid AND meter_reset AND note = 'Tacho neu'`, e.car); n != 1 {
		t.Errorf("Zählertausch nicht vermerkt: %d", n)
	}
	// ungewöhnlicher Anstieg: Rückfrage, dann bestätigt
	once = newBookOnce()
	w = e.save(uid, "geraet", e.car, "once", once, "field", e.km, "value", "900000")
	captureText(t, "Anstieg", w.Body.String(), []string{`name="confirm" value="1"`}, nil)
	if w.Code != http.StatusUnprocessableEntity || e.values(e.car, e.km) != 2 {
		t.Fatalf("Anstieg gespeichert: %d", w.Code)
	}
	if w := e.save(uid, "geraet", e.car, "once", once, "field", e.km, "value", "900000", "confirm", "1"); w.Code != http.StatusSeeOther || e.values(e.car, e.km) != 3 {
		t.Errorf("bestätigter Anstieg: %d", w.Code)
	}
	// Tankung mit kleinerem Zähler: Rückfrage, auch die Liter bleiben draußen
	w = e.save(uid, "geraet", e.car, "once", newBookOnce(), "what", "tank", "liters", "30", "hours", "10")
	captureText(t, "Tankung kleiner", w.Body.String(), []string{`name="reset_hours" value="1"`, `name="reset_note_hours"`}, nil)
	if w.Code != http.StatusUnprocessableEntity || e.values(e.car, e.tank) != 1 {
		t.Errorf("Tankung trotz Rückfrage gespeichert: %d", w.Code)
	}
}

func TestEquipmentReadingsList(t *testing.T) {
	e := newECEnv(t)
	yard, _ := e.asset("EC-Hof ", "building", "", e.dA)
	press, pressName := e.asset("EC-Presse ", "plant", e.hall, "")
	full := e.newFrameUser("ecf", "equipment.view", "infrastructure.view", "infrastructure.readings", "infrastructure.edit", ecArea)
	onlyA := e.newFrameUser("ecla", "equipment.view@"+e.dA, "infrastructure.view", "infrastructure.readings@"+e.dA, ecArea)
	e.warm()
	e.inRepoRoot()
	val := func(infra, note string, days int, by string) string {
		return e.id(`INSERT INTO asset_readings (infrastructure_id, field_id, value, value_num, unit, measured_at, entered_by, source, note)
			VALUES ($1::uuid, $2::uuid, '5', 5, 'km', now() - make_interval(days => $3), $4::uuid, 'manual', $5) RETURNING id::text`, infra, e.km, days, by, note)
	}
	foreign := val(e.car, "EC-frisch", 1, full)
	val(e.car, "EC-alt", 90, full)
	alien := val(e.other, "EC-geheim", 1, full)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM asset_readings WHERE infrastructure_id = $1::uuid`, press)
	})
	val(press, "EC-maschine", 1, full)

	list := func(q string) string {
		w := e.get(onlyA, equipmentReadingsURL+q)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", q, w.Code, w.Body)
		}
		return w.Body.String()
	}
	none := func(more ...string) []string {
		return append([]string{e.otherName, "EC-geheim", pressName, "EC-maschine"}, more...)
	}
	captureText(t, "Liste", list(""), []string{e.carName, "EC-frisch"}, none("EC-alt"))
	captureText(t, "CSV", list("?export=csv"), []string{e.carName, "EC-frisch"}, none("EC-alt"))
	from := listToday().AddDate(0, 0, -100).Format("2006-01-02")
	captureText(t, "Zeitraum", list("?von="+from), []string{"EC-frisch", "EC-alt"}, none())
	captureText(t, "Zeitraum CSV", list("?export=csv&von="+from), []string{"EC-frisch", "EC-alt"}, none())
	captureText(t, "Standort", list("?standort="+e.hall), []string{"EC-frisch"}, none())
	captureText(t, "anderer Standort", list("?standort="+yard), nil, []string{"EC-frisch"})
	captureText(t, "fremder Standort", list("?standort="+e.other), nil, none("EC-frisch"))
	captureText(t, "fremdes Gerät", list("?geraet="+e.other), nil, none("EC-frisch"))
	captureText(t, "Zweig", list("?zweig=building"), nil, []string{"EC-frisch"})

	// Ungültigsetzen: fremder Wert nur mit „Anlagen bearbeiten“, fremdes Gerät gar nicht, immer mit Grund
	if w := e.void(onlyA, foreign, "falsch"); w.Code != http.StatusForbidden {
		t.Errorf("fremder Wert ohne Bearbeitungsrecht: %d", w.Code)
	}
	if w := e.void(onlyA, alien, "falsch"); w.Code != http.StatusNotFound {
		t.Errorf("Wert am fremden Gerät: %d", w.Code)
	}
	own := val(e.car, "EC-eigen", 0, onlyA)
	if w := e.void(onlyA, own, "  "); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "Bitte einen Grund angeben") {
		t.Errorf("ohne Grund: %d", w.Code)
	}
	if n := e.count(`SELECT COUNT(*) FROM asset_readings WHERE voided_at IS NOT NULL AND id = ANY($1::uuid[])`, []string{own, foreign, alien}); n != 0 {
		t.Fatalf("%d Werte ohne Recht oder Grund ungültig", n)
	}
	if w := e.void(onlyA, own, "vertippt"); w.Code != http.StatusSeeOther || w.Header().Get("Location") != equipmentReadingsURL+"?ok=ungueltig&zweig=fleet" {
		t.Fatalf("Ungültigsetzen: %d %q %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	if n := e.count(`SELECT COUNT(*) FROM asset_readings WHERE id = $1::uuid AND voided_by = $2::uuid AND void_reason = 'vertippt'`, own, onlyA); n != 1 {
		t.Error("Person oder Grund fehlen am Wert")
	}
	if n := e.count(`SELECT COUNT(*) FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid AND created_by = $2::uuid AND message LIKE '%vertippt'`, e.car, onlyA); n != 1 {
		t.Errorf("Verlauf: %d Einträge", n)
	}
	captureText(t, "ungültiger Wert", list(""), []string{"Ungültig", "vertippt"}, nil)
	if w := e.void(onlyA, own, "nochmal"); w.Code == http.StatusSeeOther {
		t.Error("ein zweites Mal ungültig gesetzt")
	}
}

func TestEquipmentCaptureWidget(t *testing.T) {
	e := newECEnv(t)
	onlyA := e.newFrameUser("ecwa", "equipment.view@"+e.dA, "infrastructure.view", "infrastructure.readings@"+e.dA, ecArea)
	reader := e.newFrameUser("ecwr", "equipment.view@"+e.dA, "infrastructure.view", ecArea)
	none := e.newFrameUser("ecwn", "infrastructure.view", ecArea)
	e.warm()
	for _, id := range []string{e.car, e.other} {
		e.exec(`INSERT INTO asset_readings (infrastructure_id, field_id, value, value_num, unit, entered_by, source) VALUES ($1::uuid, $2::uuid, '5', 5, 'km', $3::uuid, 'manual')`, id, e.km, onlyA)
	}
	names := func(uid string) (out string, jump bool) {
		for _, it := range e.widget(uid, "list_equipment_captured").([]listItem) {
			out += it.Title + "\n"
			jump = jump || it.URL == equipmentCaptureURL
		}
		return out, jump
	}
	if got, jump := names(onlyA); !strings.Contains(got, e.carName) || strings.Contains(got, e.otherName) || !jump {
		t.Errorf("Widget: %q, Sprung %v", got, jump)
	}
	if got, jump := names(reader); !strings.Contains(got, e.carName) || jump {
		t.Errorf("Widget nur lesen: %q, Sprung %v", got, jump)
	}
	if got, _ := names(none); got != "" {
		t.Errorf("Widget ohne Recht: %q", got)
	}
}

// Eine Seite hat mehrere Formulare mit derselben Einmal-Kennung: jedes speichert, nur dasselbe Absenden nicht zweimal.
func TestEquipmentCaptureOncePerForm(t *testing.T) {
	e := newECEnv(t)
	car2, _ := e.asset("EC-Zweitwagen ", "vehicle", e.hall, "")
	captureFields(e.atEnv, car2)
	uid := e.newFrameUser("eco", "equipment.view@"+e.dA, "infrastructure.view", "infrastructure.readings@"+e.dA, ecArea)
	e.warm()
	e.inRepoRoot()
	once, now := newBookOnce(), time.Now().In(workLocation).Format("2006-01-02T15:04")
	send := func(want string, kv ...string) {
		t.Helper()
		w := e.save(uid, append([]string{"once", once, "at", now, "at0", now}, kv...)...)
		if w.Code != http.StatusSeeOther || !strings.HasSuffix(w.Header().Get("Location"), "ok="+want) {
			t.Errorf("%v: %d %q statt %q", kv, w.Code, w.Header().Get("Location"), want)
		}
	}
	tank := []string{"geraet", e.car, "what", "tank", "liters", "40"}
	send("tank", tank...)
	send("doppelt", tank...)
	send("wert", "geraet", e.car, "what", "wert", "field", e.km, "value", "1000")
	send("wert", "geraet", e.car, "what", "wert", "field", e.hours, "value", "1000")
	send("wert", "geraet", e.car, "what", "wert", "field", e.km, "value", "1001")
	send("wert", "geraet", car2, "what", "wert", "field", e.km, "value", "1001")
	send("doppelt", "geraet", e.car, "what", "wert", "field", e.km, "value", "1001")
	if a, b, c, d := e.values(e.car, e.tank), e.values(e.car, e.km), e.values(e.car, e.hours), e.values(car2, e.km); a != 1 || b != 2 || c != 1 || d != 1 {
		t.Errorf("Werte: %d %d %d %d", a, b, c, d)
	}
	// Rückfrage bestätigt: das ursprüngliche Formular (Zurück-Taste) speichert danach nicht noch einmal
	low := []string{"geraet", e.car, "what", "wert", "field", e.km, "value", "5"}
	if w := e.save(uid, append([]string{"once", once, "at", now, "at0", now}, low...)...); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("Rückfrage: %d", w.Code)
	}
	if w := e.save(uid, append([]string{"once", once, "at", "", "reset", "1", "note", "neu"}, low...)...); w.Code != http.StatusSeeOther {
		t.Fatalf("bestätigt: %d %s", w.Code, w.Body)
	}
	send("doppelt", low...)
	if w := e.get(uid, equipmentCaptureURL+"?geraet="+e.car); w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control: %q", w.Header().Get("Cache-Control"))
	}
}

func TestEquipmentCaptureTime(t *testing.T) {
	e := newECEnv(t)
	uid := e.newFrameUser("ect", "equipment.view@"+e.dA, "infrastructure.view", "infrastructure.readings@"+e.dA, ecArea)
	e.warm()
	e.inRepoRoot()
	stamp := func(d time.Duration) string { return time.Now().Add(d).In(workLocation).Format("2006-01-02T15:04") }
	early, page := stamp(-26*time.Hour), stamp(-2*time.Hour)

	// Fehler: Eingaben samt eigenem Zeitpunkt bleiben stehen
	w := e.save(uid, "geraet", e.car, "once", newBookOnce(), "field", e.km, "value", "abc", "note", "EC-Notiz", "at", early, "at0", page)
	captureText(t, "Einzelwert nach Fehler", w.Body.String(), []string{`name="at" class="form-input" value="` + early + `"`, "EC-Notiz", `value="abc"`}, nil)
	w = e.save(uid, "geraet", e.car, "once", newBookOnce(), "what", "tank", "liters", "0", "at", early, "at0", page)
	captureText(t, "Tankung nach Fehler", w.Body.String(), []string{`name="at" class="form-input" value="` + early + `"`}, nil)
	// eigener Zeitpunkt wird gespeichert
	if w := e.save(uid, "geraet", e.car, "once", newBookOnce(), "field", e.km, "value", "100", "at", early, "at0", page); w.Code != http.StatusSeeOther {
		t.Fatalf("früherer Zeitpunkt: %d", w.Code)
	}
	if n := e.count(`SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = $1::uuid AND measured_at < now() - interval '25 hours'`, e.car); n != 1 {
		t.Errorf("früherer Zeitpunkt nicht übernommen: %d", n)
	}
	// Seite lange offen: unveränderte Vorbelegung zählt als jetzt
	if w := e.save(uid, "geraet", e.car, "once", newBookOnce(), "field", e.km, "value", "150", "at", page, "at0", page); w.Code != http.StatusSeeOther {
		t.Fatalf("alte Vorbelegung: %d", w.Code)
	}
	// Tankung gleich nach einem Einzelwert (auch in derselben Minute)
	if w := e.save(uid, "geraet", e.car, "once", newBookOnce(), "what", "tank", "liters", "20", "km", "151", "at", stamp(0), "at0", stamp(0)); w.Code != http.StatusSeeOther {
		t.Fatalf("Tankung nach Einzelwert: %d %s", w.Code, w.Body)
	}
	if n := e.count(`SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = $1::uuid AND measured_at > now() - interval '2 minutes'`, e.car); n != 3 {
		t.Errorf("Werte von jetzt: %d", n)
	}
	// nur übliche Dezimalzahlen
	for _, v := range []string{"1e300", "0x1p10", "1_000", "9999999999999999"} {
		if w := e.save(uid, "geraet", e.car, "once", newBookOnce(), "field", e.km, "value", v, "confirm", "1"); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("Wert %s: %d", v, w.Code)
		}
		if w := e.save(uid, "geraet", e.car, "once", newBookOnce(), "what", "tank", "liters", v); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("Liter %s: %d", v, w.Code)
		}
	}
	if n := e.values(e.car, e.km); n != 3 {
		t.Errorf("Zählerstände: %d", n)
	}
}

// Bildschirm und Druck zeigen höchstens equipmentReadingsLimit Zeilen und nennen die Gesamtzahl.
func TestEquipmentReadingsLimitHint(t *testing.T) {
	e := newECEnv(t)
	uid := e.newFrameUser("ecm", "equipment.view@"+e.dA, "infrastructure.view", ecArea)
	e.warm()
	e.inRepoRoot()
	e.exec(`INSERT INTO asset_readings (infrastructure_id, field_id, value, value_num, unit, measured_at, source)
		SELECT $1::uuid, $2::uuid, '5', 5, 'km', now() - make_interval(secs => g), 'manual' FROM generate_series(1, 1003) g`, e.car, e.km)
	body := e.get(uid, equipmentReadingsURL).Body.String()
	captureText(t, "Hinweis", body, []string{"Gezeigt und gedruckt werden nur die neuesten 1000 von 1003 Werten."}, nil)
	if i := strings.Index(body, "Gezeigt und gedruckt"); i > 0 && strings.Contains(body[strings.LastIndex(body[:i], "<div"):i], "lb-noprint") {
		t.Error("Hinweis fehlt im Druck")
	}
}
