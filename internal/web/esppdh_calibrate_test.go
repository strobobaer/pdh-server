package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/mqttbroker"
	"pdh/internal/modules/calc"
	"pdh/internal/modules/esppdh"
)

// Kalibrieren und Plattenstärke (Etappe 3).

func thickDevice(t *testing.T) (esppdhDevice, esppdh.Template) {
	t.Helper()
	tpl, ok := esppdh.TemplateByKey("plattenstaerke")
	if !ok {
		t.Fatal("Vorlage fehlt")
	}
	d := esppdhDevice{Slug: "dicke", BoardKey: "esp32dev", Tpl: esppdhTpl{Key: tpl.Key, Params: tpl.Defaults()}}
	blk, _ := tpl.Block(d.BoardKey, d.Tpl.Params)
	d.Blocks = []esppdhBlock{{Kind: blk.Kind, Nr: 1, Params: blk.Params}}
	return d, tpl
}

// Ohne gültige Kalibrierung ist die Ampel nie „in Toleranz“ und löst keine Meldung aus.
func TestESPPDHThicknessLight(t *testing.T) {
	d, tpl := thickDevice(t)
	now := time.Now()
	d.Tpl.Min, d.Tpl.Max = f64(18.5), f64(19.5)
	light := func(raw string) esppdhLight {
		return esppdhLightOf(d, tpl.For(d.tplParams(tpl)), esppdhReading{Broker: true, Has: true, Text: raw, At: now, Stale: time.Minute}, now)
	}
	if l := light("81"); l.Key != "unchecked" || l.Label != "nicht kalibriert" || l.Checked || l.Out || !l.Fresh || l.Value != "19 mm" || l.Name != "Plattenstärke" || l.Raw != 81 {
		t.Errorf("ohne Kalibrierung: %+v", l)
	}
	d.Tpl.Cal = &esppdhCal{Correction: 0.25, Settings: tpl.Settings(d.Blocks[0].Params, d.Tpl.Params)}
	if l := light("81.004"); l.Key != "ok" || l.Label != "in Toleranz" || l.Value != "19,25 mm" || !l.Checked {
		t.Errorf("kalibriert: %+v", l)
	}
	if l := light("80.7"); l.Key != "out" || !l.Out {
		t.Errorf("zu dick: %+v", l)
	}
	if l := light("nan"); l.Key != "none" || l.Fresh || l.Value != "" {
		t.Errorf("keine Platte: %+v", l)
	}
	// andere Schreibweise derselben Einstellung und ein anderer Pin sind keine Änderung, ein anderer Messbereich schon
	d.Blocks[0].Params["shunt"], d.Blocks[0].Params["sda_pin"], d.Blocks[0].Params["low"] = "", "GPIO18", "20,0"
	if why := esppdhCalWhy(d, tpl); why != "" {
		t.Errorf("gleiche Einstellungen: %s", why)
	}
	d.Blocks[0].Params["high"] = "60"
	if l := light("81"); l.Key != "unchecked" || !strings.Contains(l.Hint, "geändert") {
		t.Errorf("Messbereich geändert: %+v", l)
	}
	delete(d.Tpl.Params, "base")
	if l := light("81"); l.Fresh || l.Key != "none" {
		t.Errorf("ohne Grundmaß: %+v", l)
	}
}

func (e *esppdhEnvT) calFormula(t *testing.T, id string) (formula string, versions int) {
	t.Helper()
	ctx := context.Background()
	m, _, err := esppdhStateValue(ctx, e.pool, id)
	if err != nil || m == "" {
		t.Fatal("berechneter Wert fehlt", err)
	}
	formula, _, err = esppdhFormulaNow(ctx, e.pool, m, "ABSTAND")
	if err != nil {
		t.Fatal(err)
	}
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM calc_versions WHERE mapping_id = $1::uuid`, m).Scan(&versions)
	return formula, versions
}

func TestESPPDHCalibrate(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	u := e.wizUser(t)
	slug := "dicke-" + e.sfx
	id := e.tplCreate(t, "plattenstaerke", slug, espTplAll)
	if f, _ := e.calFormula(t, id); f != "100 - ABSTAND" {
		t.Fatalf("Formel nach dem Anlegen: %q", f)
	}
	// die Messstelle liest den berechneten Wert, nicht die Summe
	var ok bool
	if err := e.pool.QueryRow(ctx, `SELECT count(*) = 1 AND bool_and(m.unit = 'mm' AND c.mapping_id IS NOT NULL) FROM energy_meters m
		LEFT JOIN calc_values c ON c.mapping_id = m.import_mapping_id WHERE m.esppdh_device_id = $1::uuid`, id).Scan(&ok); err != nil || !ok {
		t.Errorf("Messstelle: %v %v", ok, err)
	}
	send := func(v string) {
		e.h.topicSrc = fakeTopics{running: true, vals: []mqttbroker.TopicValue{{Topic: "esppdh/" + slug + "/abstand-1/summe", Payload: v, At: time.Now()}}}
	}
	post := func(nominal string, extra ...string) (int, string) {
		f := url.Values{"nominal": {nominal}}
		for _, x := range extra {
			f.Set(x, "on")
		}
		w := esppdhDo(e.h.EsppdhCalibrateWeb, "POST", "/import/esppdh/"+id+"/kalibrieren", id, u, f)
		return w.Code, w.Header().Get("Location") + w.Body.String()
	}
	rows := func() (n int) {
		_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM esppdh_calibrations WHERE device_id = $1::uuid`, id).Scan(&n)
		return n
	}
	send("nan")
	if c, b := post("19"); c != http.StatusOK || !strings.Contains(b, "kein aktueller Wert") {
		t.Errorf("ohne Wert: %d", c)
	}
	send("80.877")
	for _, bad := range []string{"", "0", "-19", "abc", "1.000"} {
		if c, b := post(bad); c != http.StatusOK || !strings.Contains(b, "Sollmaß: bitte") {
			t.Errorf("Sollmaß %q: %d", bad, c)
		}
	}
	if c, b := post("190"); c != http.StatusOK || !strings.Contains(b, "weicht um mehr als 5 mm") || !strings.Contains(b, `name="big"`) || !strings.Contains(b, `value="190"`) {
		t.Errorf("Tippfehler: %d", c)
	}
	if rows() != 0 {
		t.Fatal("abgelehnte Kalibrierung gespeichert")
	}
	if c, b := post("19"); c != http.StatusSeeOther || !strings.Contains(b, "n=calibrated") {
		t.Fatalf("Kalibrieren: %d %.300s", c, b)
	}
	if f, n := e.calFormula(t, id); f != "99,877 - ABSTAND" || n < 1 {
		t.Errorf("Formel %q, Fassungen %d", f, n)
	}
	load := func() esppdhDevice {
		d, err := e.h.esppdhLoad(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	light := func() esppdhLight { return e.h.esppdhLights(ctx, []esppdhDevice{load()}, time.Now())[id] }
	if l := light(); l.Value != "19 mm" || l.Key != "ok" {
		t.Errorf("nach dem Kalibrieren: %+v", l)
	}
	// zweite Kalibrierung: neue Zeile, Korrektur gesamt
	send("80.8")
	if c, _ := post("19,05"); c != http.StatusSeeOther || rows() != 2 {
		t.Errorf("zweites Mal: %d, Zeilen %d", c, rows())
	}
	c := load().Tpl.Cal
	if c == nil || c.Correction != -0.15 || c.Shown != 19.08 || c.Nominal != 19.05 || c.Diff() != "-0,03" || c.By == "" {
		t.Errorf("letzte Kalibrierung: %+v", c)
	}
	// das Rechenwerk kommt auf denselben Wert wie die Ampel
	m, _, _ := esppdhStateValue(ctx, e.pool, id)
	if _, err := e.pool.Exec(ctx, `UPDATE import_mappings SET last_value = '80.8', last_received_at = now() WHERE esppdh_device_id = $1::uuid AND id <> $2::uuid`, id, m); err != nil {
		t.Fatal(err)
	}
	if _, err := calc.NewEngine(e.h.calcStore(), nil).Pass(ctx); err != nil {
		t.Fatal(err)
	}
	var val string
	_ = e.pool.QueryRow(ctx, `SELECT last_value FROM import_mappings WHERE id = $1::uuid`, m).Scan(&val)
	if val != "19.05" || light().Value != "19,05 mm" {
		t.Errorf("Rechenwerk %q, Ampel %q", val, light().Value)
	}
	// Kalibrierungen lassen sich nicht ändern
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_calibrations SET correction = 0 WHERE device_id = $1::uuid`, id); err == nil {
		t.Error("Kalibrierung geändert")
	}
	b := esppdhDo(e.h.EsppdhDevicePage, "GET", "/import/esppdh/"+id, id, u, nil).Body.String()
	for _, want := range []string{`id="esp-kal"`, "Letzte Kalibrierungen", "Abweichung -0,03 mm", "nicht an echten Platten geprüft", "Vera Vorlage"} {
		if !strings.Contains(b, want) {
			t.Errorf("Geräteseite ohne %q", want)
		}
	}
	// ohne Recht am berechneten Wert oder mit einer Formel von Hand bleibt alles, wie es ist
	d, tpl := load(), esppdh.Template{}
	tpl, _ = d.template()
	if err := e.h.esppdhCalibrate(ctx, d, tpl, 19, 81, esppdhGrants{}, u.ID); !errors.Is(err, errEsppdhCalRight) {
		t.Errorf("ohne Recht: %v", err)
	}
	if _, err := e.h.calcStore().Save(ctx, calc.SaveInput{ID: m, Name: "Stärke", InfraID: e.infra, Unit: "mm", Decimals: 2, Formula: "98 - ABSTAND",
		Inputs: []calc.InputRef{{Short: "ABSTAND", MappingID: e.sumMap(t, id, m)}}}, u.ID); err != nil {
		t.Fatal(err)
	}
	if c, b := post("19"); c != http.StatusOK || !strings.Contains(b, "von Hand geändert") || rows() != 2 {
		t.Errorf("Formel von Hand: %d, Zeilen %d", c, rows())
	}
	// eine inzwischen geänderte Einstellung verhindert das Speichern
	old := d
	old.Tpl.Params = map[string]string{"base": "120"}
	if err := e.h.esppdhCalibrate(ctx, old, tpl, 19, 81, espTplAll, u.ID); !errors.Is(err, errEsppdhCalMoved) {
		t.Errorf("geändertes Gerät: %v", err)
	}
	// ein Gerät ohne Kalibrierung lehnt den Weg ab
	other := e.tplCreate(t, "zaehler", "z-"+e.sfx, espTplAll)
	if w := esppdhDo(e.h.EsppdhCalibrateWeb, "POST", "/import/esppdh/"+other+"/kalibrieren", other, u, url.Values{"nominal": {"1"}}); w.Code != http.StatusConflict {
		t.Errorf("Zähler: %d", w.Code)
	}
	// mit dem Gerät verschwinden seine Kalibrierungen
	if _, _, err := e.h.esppdhDelete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if rows() != 0 {
		t.Error("Kalibrierungen eines gelöschten Geräts bleiben stehen")
	}
}

func (e *esppdhEnvT) sumMap(t *testing.T, id, calcID string) (m string) {
	t.Helper()
	if err := e.pool.QueryRow(context.Background(), `SELECT id::text FROM import_mappings WHERE esppdh_device_id = $1::uuid AND id <> $2::uuid`, id, calcID).Scan(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

// Assistent: Messbereich der Anordnung, Hinweis zur Genauigkeit, Anschlussbild; ein zu kleines Grundmaß geht nicht.
func TestESPPDHWizardThickness(t *testing.T) {
	e := tplEnv(t)
	u := e.wizUser(t)
	page := func(extra url.Values) string {
		return esppdhDo(e.h.EsppdhWizardPage, "POST", esppdhWizardURL, "", u, e.wizForm("plattenstaerke", "4", extra)).Body.String()
	}
	b := page(url.Values{"danger": {"plattenstaerke-1"}, "a_sensors": {"2"}, "a_base": {"100"}, "limit_min": {"18,9"}})
	for _, want := range []string{"misst die Anordnung Plattenstärke von 0 bis 60 mm", "nicht an echten Platten geprüft", "Zwei Laser-Abstandssensoren", "mindestens 18,9 mm", "– Plattenstärke", "100 - ABSTAND"} {
		if !strings.Contains(b, want) {
			t.Errorf("Prüfen ohne %q", want)
		}
	}
	if b := page(url.Values{"a_sensors": {"2"}, "a_base": {"40"}}); !strings.Contains(b, "muss größer sein als der kleinste Abstand") || strings.Contains(b, `id="espt-danger"`) {
		t.Error("zu kleines Grundmaß angenommen")
	}
}
