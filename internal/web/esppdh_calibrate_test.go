package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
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
	fw := esppdhFWFits
	light := func(raw string) esppdhLight {
		return esppdhLightOf(d, tpl.For(d.tplParams(tpl)), esppdhReading{Broker: true, Has: true, Text: raw, At: now, Stale: time.Minute, FW: fw}, now)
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
	// die Korrektur gehörte zu den alten Einstellungen: Sie verschiebt nichts mehr
	if l := light("81"); l.Key != "unchecked" || !strings.Contains(l.Hint, "geändert") || l.Value != "19 mm" {
		t.Errorf("Messbereich geändert: %+v", l)
	}
	d.Blocks[0].Params["high"] = "50"
	if why := esppdhCalWhy(d, tpl); why != "" {
		t.Fatal(why)
	}
	// Firmware mit alten Angaben: kein Wert, kein Kalibrieren; unbekannte: Wert ja, „in Toleranz“ und Kalibrieren nein
	fw = esppdhFWOld
	if l := light("81"); l.Label != "Firmware veraltet" || l.Fresh || l.Value != "" || l.Checked || l.NoCal != esppdhFWOldText {
		t.Errorf("alte Firmware: %+v", l)
	}
	fw = esppdhFWUnknown
	if l := light("81"); l.Label != "Firmware unbekannt" || l.Checked || l.NoCal != esppdhFWUnknownText {
		t.Errorf("unbekannte Firmware: %+v", l)
	}
	fw = esppdhFWFits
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

// fw: gelungener Bau mit den jetzigen Angaben der Bausteine, den das Gerät meldet.
func (e *esppdhEnvT) fw(t *testing.T, id string) (build string) {
	t.Helper()
	ctx := context.Background()
	d, err := e.h.esppdhLoad(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	js, _ := json.Marshal(esppdhBlocksOf(d.Blocks))
	if err := e.pool.QueryRow(ctx, `INSERT INTO esppdh_builds (device_id, status, config_hash, broker_host, broker_port, finished_at, blocks)
		VALUES ($1::uuid, 'ok', 'x', 'b', 8883, now(), $2) RETURNING id::text`, id, js).Scan(&build); err != nil {
		t.Fatal(err)
	}
	return build
}

// fwTopic: Das Gerät meldet einen Bau mit den jetzigen Angaben (Verbindung 1); beim ersten Mal wird er angelegt.
func (e *esppdhEnvT) fwTopic(t *testing.T, id, slug string) mqttbroker.TopicValue {
	t.Helper()
	var build string
	if err := e.pool.QueryRow(context.Background(), `SELECT COALESCE((SELECT id::text FROM esppdh_builds WHERE device_id::text = $1 AND status = 'ok' ORDER BY created_at DESC LIMIT 1), '')`, id).Scan(&build); err != nil {
		t.Fatal(err)
	}
	if exists := 0; build == "" {
		if _ = e.pool.QueryRow(context.Background(), `SELECT count(*) FROM esppdh_devices WHERE id::text = $1`, id).Scan(&exists); exists == 1 {
			build = e.fw(t, id)
		}
	}
	return mqttbroker.TopicValue{Topic: "esppdh/" + slug + "/info/firmware", Payload: build, At: time.Now(), Session: 1}
}

// sends: Das Gerät meldet in einer Verbindung diese Firmware ("" = keine) und diese Werte (Thema ohne Kennung, Wert, …).
func (e *esppdhEnvT) sends(slug, build string, kv ...string) {
	now := time.Now()
	var vals []mqttbroker.TopicValue
	if build != "" {
		vals = append(vals, mqttbroker.TopicValue{Topic: "esppdh/" + slug + "/info/firmware", Payload: build, At: now.Add(-24 * time.Hour), Session: 1})
	}
	for i := 0; i+1 < len(kv); i += 2 {
		vals = append(vals, mqttbroker.TopicValue{Topic: "esppdh/" + slug + "/" + kv[i], Payload: kv[i+1], At: now, Session: 1})
	}
	e.h.topicSrc = fakeTopics{running: true, vals: vals}
}

// calcPass rechnet und liefert Wert und Grund des berechneten Werts. raw steht an der Zuordnung; am Broker gilt der Wert aus sends.
func (e *esppdhEnvT) calcPass(t *testing.T, id, raw string) (val, reason string) {
	t.Helper()
	ctx := context.Background()
	m, _, err := esppdhStateValue(ctx, e.pool, id)
	if err != nil || m == "" {
		t.Fatal("berechneter Wert fehlt", err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE import_mappings SET last_value = $3, last_received_at = now() WHERE esppdh_device_id = $1::uuid AND id <> $2::uuid`, id, m, raw); err != nil {
		t.Fatal(err)
	}
	eng := calc.NewEngine(e.h.calcStore(), nil)
	eng.Guard = e.h.esppdhCalcGuard
	if _, err := eng.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `SELECT COALESCE(m.last_value, ''), c.reason FROM import_mappings m JOIN calc_values c ON c.mapping_id = m.id WHERE m.id = $1::uuid`, m).Scan(&val, &reason); err != nil {
		t.Fatal(err)
	}
	return val, reason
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
	build, now := e.fw(t, id), ""
	send := func(v string) {
		now = v
		e.sends(slug, build, "abstand-1/summe", v)
	}
	seen := func() string { return now }
	post := func(nominal string, extra ...string) (int, string) {
		f := url.Values{"nominal": {nominal}, "seen": {seen()}}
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
	// die Person muss genau den Wert gesehen haben, mit dem gerechnet wird
	for _, s := range []string{"", "x", "NaN", "80.7", "81.1"} {
		seen = func() string { return s }
		if c, b := post("19"); c != http.StatusOK || !strings.Contains(b, "Die Anzeige hat sich geändert") || !strings.Contains(b, `name="seen" value="80.877"`) {
			t.Errorf("gesehen %q: %d", s, c)
		}
	}
	seen = func() string { return "80.9" }
	// Firmware unbekannt oder mit anderen Angaben gebaut: kein Kalibrieren
	e.sends(slug, "", "abstand-1/summe", now)
	if c, b := post("19"); c != http.StatusOK || !strings.Contains(b, esppdhFWUnknownText) || strings.Contains(b, `name="nominal"`) {
		t.Errorf("ohne Firmware: %d", c)
	}
	other1 := e.tplCreate(t, "plattenstaerke", "andere-"+e.sfx, espTplAll)
	e.sends(slug, e.fw(t, other1), "abstand-1/summe", now) // Bau eines anderen Geräts
	if c, b := post("19"); c != http.StatusOK || !strings.Contains(b, esppdhFWUnknownText) {
		t.Errorf("fremder Bau: %d", c)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_builds SET blocks = jsonb_set(blocks, '{0,Params,high}', '"60"') WHERE id = $1::uuid`, build); err != nil {
		t.Fatal(err)
	}
	send(now)
	if c, b := post("19"); c != http.StatusOK || !strings.Contains(b, esppdhFWOldText) || strings.Contains(b, "Anzeige gerade") {
		t.Errorf("alte Firmware: %d", c)
	}
	if rows() != 0 {
		t.Fatal("abgelehnte Kalibrierung gespeichert")
	}
	build = e.fw(t, id)
	send(now)
	// bis dahin liefert der berechnete Wert nichts, sondern nennt den Grund
	if v, why := e.calcPass(t, id, "80.877"); v != "" || !strings.Contains(why, "kalibrieren") {
		t.Errorf("vor dem Kalibrieren: %q %q", v, why)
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
	if c := load().Tpl.Cal; c == nil || c.Build != build {
		t.Errorf("Stand der Firmware an der Kalibrierung: %+v", c)
	}
	seen = func() string { return now }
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
	val, _ := e.calcPass(t, id, "80.8")
	if val != "19.05" || light().Value != "19,05 mm" {
		t.Errorf("Rechenwerk %q, Ampel %q", val, light().Value)
	}
	// Kalibrierungen lassen sich nicht ändern
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_calibrations SET correction = 0 WHERE device_id = $1::uuid`, id); err == nil {
		t.Error("Kalibrierung geändert")
	}
	if _, err := e.pool.Exec(ctx, `DELETE FROM esppdh_calibrations WHERE device_id = $1::uuid`, id); err == nil {
		t.Error("Kalibrierung gelöscht")
	}
	// die Anzeige im Formular frischt sich allein auf
	if b := esppdhDo(e.h.EsppdhValuesWeb, "GET", "/import/esppdh/"+id+"/values?teil=kal", id, u, nil).Body.String(); !strings.Contains(b, "19,05 mm") || !strings.Contains(b, `name="seen" value="80.8"`) || strings.Contains(b, "<table") {
		t.Errorf("Anzeige im Formular: %s", b)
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
	if err := e.h.esppdhCalibrate(ctx, d, tpl, 19, 81, build, esppdhGrants{}, u.ID); !errors.Is(err, errEsppdhCalRight) {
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
	if err := e.h.esppdhCalibrate(ctx, old, tpl, 19, 81, build, espTplAll, u.ID); !errors.Is(err, errEsppdhCalMoved) {
		t.Errorf("geändertes Gerät: %v", err)
	}
	// ebenso eine Kalibrierung, die seit der Rückfrage dazukam
	old = d
	c2 := *d.Tpl.Cal
	c2.At = c2.At.Add(-time.Second)
	old.Tpl.Cal = &c2
	if err := e.h.esppdhCalibrate(ctx, old, tpl, 19, 81, build, espTplAll, u.ID); !errors.Is(err, errEsppdhCalMoved) {
		t.Errorf("inzwischen kalibriert: %v", err)
	}
	old.Tpl.Cal = nil
	if err := e.h.esppdhCalibrate(ctx, old, tpl, 19, 81, build, espTplAll, u.ID); !errors.Is(err, errEsppdhCalMoved) {
		t.Errorf("inzwischen zum ersten Mal kalibriert: %v", err)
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

// Eine Änderung der Einstellungen hält den Wert an, die alte Korrektur verschiebt nichts; Grundmaß ändern; umgebundener
// Eingangswert.
func TestESPPDHCalibrationEnds(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	u := e.wizUser(t)
	slug := "platte-" + e.sfx
	id := e.tplCreate(t, "plattenstaerke", slug, espTplAll)
	build := e.fw(t, id)
	cal := func(nominal, raw string) (int, string) {
		e.sends(slug, build, "abstand-1/summe", raw)
		w := esppdhDo(e.h.EsppdhCalibrateWeb, "POST", "/import/esppdh/"+id+"/kalibrieren", id, u, url.Values{"nominal": {nominal}, "seen": {raw}})
		return w.Code, w.Body.String()
	}
	light := func() esppdhLight {
		d, err := e.h.esppdhLoad(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return e.h.esppdhLights(ctx, []esppdhDevice{d}, time.Now())[id]
	}
	if c, b := cal("20", "81"); c != http.StatusSeeOther {
		t.Fatalf("kalibrieren: %d %.300s", c, b)
	}
	if v, why := e.calcPass(t, id, "81"); v != "20.00" && v != "20" {
		t.Errorf("kalibriert: %q %q", v, why)
	}

	// Messbereich am Baustein geändert: alte Firmware, Wert angehalten, Korrektur ohne Wirkung
	d, err := e.h.esppdhLoad(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	tpl, _ := d.template()
	oldHigh := d.Blocks[0].Params["high"]
	set := func(high string) {
		if _, err := e.pool.Exec(ctx, `UPDATE esppdh_blocks SET params = params || jsonb_build_object('high', $2::text) WHERE device_id = $1::uuid`, id, high); err != nil {
			t.Fatal(err)
		}
	}
	set("60")
	if l := light(); l.Label != "Firmware veraltet" || l.Value != "" {
		t.Errorf("Messbereich geändert, alte Firmware: %+v", l)
	}
	build = e.fw(t, id)
	e.sends(slug, build, "abstand-1/summe", "81")
	if v, why := e.calcPass(t, id, "81"); v != "" || !strings.Contains(why, "Einstellungen geändert") {
		t.Errorf("Messbereich geändert: %q %q", v, why)
	}
	if l := light(); l.Label != "nicht kalibriert" || l.Value != "19 mm" {
		t.Errorf("neue Firmware, alte Kalibrierung: %+v", l)
	}
	set(oldHigh) // zurück auf die kalibrierten Einstellungen: rechnet wieder, sobald auch die Firmware dazu passt
	if v, why := e.calcPass(t, id, "81"); v != "" || !strings.Contains(why, esppdhFWOldText) {
		t.Errorf("Firmware noch mit dem anderen Messbereich: %q %q", v, why)
	}
	build = e.fw(t, id)
	e.sends(slug, build, "abstand-1/summe", "80")
	if v, why := e.calcPass(t, id, "80"); !strings.HasPrefix(v, "21") || why != "" {
		t.Errorf("wieder wie kalibriert: %q %q", v, why)
	}

	// Grundmaß
	base := func(v string) (int, string) {
		w := esppdhDo(e.h.EsppdhBaseWeb, "POST", "/import/esppdh/"+id+"/grundmass", id, u, url.Values{"base": {v}})
		return w.Code, w.Header().Get("Location") + w.Body.String()
	}
	for v, want := range map[string]string{"": "Grundmaß", "abc": "Grundmaß", "100": "schon eingetragen", "40": "größer sein als der kleinste Abstand"} {
		if c, b := base(v); c != http.StatusOK || !strings.Contains(b, want) {
			t.Errorf("Grundmaß %q: %d", v, c)
		}
	}
	if c, b := base("101,5"); c != http.StatusSeeOther || !strings.Contains(b, "n=base") {
		t.Fatalf("Grundmaß: %d %.300s", c, b)
	}
	if f, _ := e.calFormula(t, id); f != "101,5 - ABSTAND" {
		t.Errorf("Formel zum neuen Grundmaß: %q", f)
	}
	e.sends(slug, build, "abstand-1/summe", "81")
	if l := light(); l.Label != "nicht kalibriert" || l.Value != "20,5 mm" {
		t.Errorf("neues Grundmaß: %+v", l)
	}
	if v, why := e.calcPass(t, id, "81"); strings.HasPrefix(v, "20.5") || why == "" {
		t.Errorf("neues Grundmaß im Rechenwerk: %q %q", v, why)
	}
	if err := e.h.esppdhSetBase(ctx, d, tpl, "120", espTplAll, u.ID); !errors.Is(err, errEsppdhCalMoved) {
		t.Errorf("Grundmaß mit altem Stand: %v", err)
	}
	if c, b := cal("20", "81"); c != http.StatusSeeOther {
		t.Fatalf("neu kalibrieren: %d %.300s", c, b)
	}
	if d, err = e.h.esppdhLoad(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := e.h.esppdhSetBase(ctx, d, tpl, "120", esppdhGrants{}, u.ID); !errors.Is(err, errEsppdhCalRight) {
		t.Errorf("Grundmaß ohne Recht: %v", err)
	}
	if _, perm, _, _, ok := matchGate("POST", "/import/esppdh/"+id+"/grundmass"); !ok || perm != permESPEdit {
		t.Errorf("Regel: %v %q", ok, perm)
	}

	// der Eingangswert zeigt auf einen anderen Messwert: Kalibrieren darf ihm keine Korrektur geben
	otherID := e.tplCreate(t, "plattenstaerke", "fremd-"+e.sfx, espTplAll)
	om, _, _ := esppdhStateValue(ctx, e.pool, otherID)
	m, _, _ := esppdhStateValue(ctx, e.pool, id)
	f, _ := e.calFormula(t, id)
	if _, err := e.h.calcStore().Save(ctx, calc.SaveInput{ID: m, Name: "Stärke", InfraID: e.infra, Unit: "mm", Decimals: 2, Formula: f,
		Inputs: []calc.InputRef{{Short: "ABSTAND", MappingID: e.sumMap(t, otherID, om)}}}, u.ID); err != nil {
		t.Fatal(err)
	}
	if c, b := cal("20,1", "81"); c != http.StatusOK || !strings.Contains(b, "liest nicht den Messwert dieses Geräts") {
		t.Errorf("umgebunden: %d", c)
	}
	if c, b := base("99"); c != http.StatusOK || !strings.Contains(b, "liest nicht den Messwert dieses Geräts") {
		t.Errorf("umgebunden, Grundmaß: %d", c)
	}
	if now, _ := e.calFormula(t, id); now != f {
		t.Errorf("Formel trotzdem geändert: %q", now)
	}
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

// Der Wert zählt nur, wenn ihn die gemeldete Firmware gesendet hat und sie zu den Einstellungen passt – in Ampel, Kalibrierung und
// jedem berechneten Wert, ohne dass jemand etwas speichert.
func TestESPPDHFirmwareGate(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	u := e.wizUser(t)
	slug := "tor-" + e.sfx
	id := e.tplCreate(t, "plattenstaerke", slug, espTplAll)
	fits := e.fw(t, id)
	old := e.fw(t, id)
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_builds SET blocks = jsonb_set(blocks, '{0,Params,high}', '"60"') WHERE id = $1::uuid`, old); err != nil {
		t.Fatal(err)
	}
	post := func(raw string) (int, string) {
		w := esppdhDo(e.h.EsppdhCalibrateWeb, "POST", "/import/esppdh/"+id+"/kalibrieren", id, u, url.Values{"nominal": {"20"}, "seen": {raw}})
		return w.Code, w.Body.String()
	}
	light := func() esppdhLight {
		d, err := e.h.esppdhLoad(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return e.h.esppdhLights(ctx, []esppdhDevice{d}, time.Now())[id]
	}
	// mixed: Firmware und Wert aus verschiedenen Verbindungen
	mixed := func(build string, fwSession uint64, raw string, session uint64) {
		now := time.Now()
		e.h.topicSrc = fakeTopics{running: true, vals: []mqttbroker.TopicValue{
			{Topic: "esppdh/" + slug + "/info/firmware", Payload: build, At: now, Session: fwSession},
			{Topic: "esppdh/" + slug + "/abstand-1/summe", Payload: raw, At: now, Session: session}}}
	}

	// die neue Firmware hat sich gemeldet, der Wert ist noch von der alten
	mixed(fits, 2, "81", 1)
	if l := light(); l.Label != "wird geprüft" || l.Checked || l.Fresh || l.Value != "" {
		t.Errorf("Wert vor der Firmware: %+v", l)
	}
	if c, b := post("81"); c != http.StatusOK || !strings.Contains(b, esppdhFWWaitText) {
		t.Errorf("Kalibrieren mit dem alten Wert: %d", c)
	}
	mixed(fits, 0, "81", 0)
	if l := light(); l.Label != "wird geprüft" {
		t.Errorf("Verbindung unbekannt: %+v", l)
	}
	mixed(fits, 2, "81", 2)
	if c, b := post("81"); c != http.StatusSeeOther {
		t.Fatalf("Kalibrieren: %d %.300s", c, b)
	}
	if l := light(); l.Key != "ok" {
		t.Errorf("kalibriert: %+v", l)
	}

	// eine eigene Rechnung mit dem Messwert richtet sich nach derselben Firmware
	m, _, _ := esppdhStateValue(ctx, e.pool, id)
	res, err := e.h.calcStore().Save(ctx, calc.SaveInput{Name: "Eigene " + e.sfx, InfraID: e.infra, Decimals: 1, Formula: "A * 2",
		Inputs: []calc.InputRef{{Short: "A", MappingID: e.sumMap(t, id, m)}}}, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM import_mappings WHERE id = $1::uuid`, res.ID)
	})
	want := func(what, thick, own, reason string) {
		t.Helper()
		v, why := e.calcPass(t, id, "81")
		var v2, why2 string
		if err := e.pool.QueryRow(ctx, `SELECT COALESCE(m.last_value, ''), c.reason FROM import_mappings m JOIN calc_values c ON c.mapping_id = m.id WHERE m.id = $1::uuid`, res.ID).Scan(&v2, &why2); err != nil {
			t.Fatal(err)
		}
		if v != thick || v2 != own || !strings.Contains(why, reason) || !strings.Contains(why2, reason) || (reason == "") != (why+why2 == "") {
			t.Errorf("%s: %q (%s), eigene Rechnung %q (%s)", what, v, why, v2, why2)
		}
	}
	want("passend", "20.00", "162.0", "")
	mixed(old, 3, "81", 3) // nach gültiger Kalibrierung eine ältere Firmware aufgespielt
	want("ältere Firmware", "", "", esppdhFWOldText)
	mixed(fits, 4, "81", 3)
	want("neu verbunden", "", "", esppdhFWWaitText)
	mixed("", 4, "81", 4)
	want("ohne Kennung", "", "", esppdhFWUnknownText)
	e.h.topicSrc = fakeTopics{}
	want("Broker aus", "", "", "Broker läuft")
	mixed(fits, 5, "80", 5) // gerechnet wird mit dem geprüften Wert, nicht mit dem an der Zuordnung
	want("wieder passend", "21.00", "160.0", "")

	// eine andere Fassung mit alten Zahlen liefert nichts, eine ganz eigene schon
	formula := func(f string) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, `UPDATE calc_versions SET formula = $2 WHERE mapping_id = $1::uuid`, m, f); err != nil {
			t.Fatal(err)
		}
	}
	good, _ := e.calFormula(t, id)
	formula("100 - ABSTAND")
	if v, why := e.calcPass(t, id, "80"); v != "" || why != esppdhFormulaWhy {
		t.Errorf("Formel mit alten Zahlen: %q %q", v, why)
	}
	formula("ABSTAND + 1")
	if v, why := e.calcPass(t, id, "80"); v != "81.00" || why != "" {
		t.Errorf("eigene Formel: %q %q", v, why)
	}
	formula(good)

	// Vorlage passt nicht mehr: ruht auch ohne Speichern
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_devices SET template_key = 'gibts-nicht' WHERE id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	want("Vorlage ungültig", "", "", esppdhBrokenText)

	// ein anderes Thema desselben Geräts gehört nicht zur Vorlage: Damit wird weiter gerechnet
	other := e.calcOn(t, u.ID, id, "esppdh/"+slug+"/status-9/wert", "7")
	want("Vorlage ungültig", "", "", esppdhBrokenText)
	if v, why := e.calcState(t, other); v != "14.0" || why != "" {
		t.Errorf("fremdes Thema bei ungültiger Vorlage: %q %q", v, why)
	}
}

// calcOn: berechneter Wert „A * 2“ auf einer eigenen Zuordnung für das Thema ref am Broker des Geräts.
func (e *esppdhEnvT) calcOn(t *testing.T, uid, id, ref, val string) string {
	t.Helper()
	ctx := context.Background()
	var m string
	if err := e.pool.QueryRow(ctx, `INSERT INTO import_mappings (connection_id, source_ref, name, infrastructure_id, last_value, last_received_at)
		SELECT connection_id, $2, $2, infrastructure_id, $3, now() FROM esppdh_devices WHERE id = $1::uuid RETURNING id::text`, id, ref, val).Scan(&m); err != nil {
		t.Fatal(err)
	}
	res, err := e.h.calcStore().Save(ctx, calc.SaveInput{Name: "Eigene " + ref, InfraID: e.infra, Decimals: 1, Formula: "A * 2",
		Inputs: []calc.InputRef{{Short: "A", MappingID: m}}}, uid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM import_mappings WHERE id = $1::uuid`, res.ID)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM import_mappings WHERE id = $1::uuid`, m)
	})
	return res.ID
}

func (e *esppdhEnvT) calcState(t *testing.T, id string) (v, why string) {
	t.Helper()
	if err := e.pool.QueryRow(context.Background(), `SELECT COALESCE(m.last_value, ''), c.reason FROM import_mappings m JOIN calc_values c ON c.mapping_id = m.id WHERE m.id = $1::uuid`, id).Scan(&v, &why); err != nil {
		t.Fatal(err)
	}
	return v, why
}

// Ändert jemand die Einstellungen, während gerechnet wird, schreibt der Lauf keinen Wert mit den alten.
func TestESPPDHCalcRace(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	u := e.wizUser(t)
	slug := "wettlauf-" + e.sfx
	id := e.tplCreate(t, "maschine", slug, espTplAll)
	e.sends(slug, e.fw(t, id), "sct013-1/strom", "6")
	own := e.calcOn(t, u.ID, id, "esppdh/"+slug+"/sct013-1/strom", "6")
	eng := calc.NewEngine(e.h.calcStore(), nil)
	pass := func(during string) (string, string) {
		t.Helper()
		eng.Guard = func(ctx context.Context) (calc.Guard, error) {
			g, err := e.h.esppdhCalcGuard(ctx)
			if err == nil && during != "" {
				_, err = e.pool.Exec(ctx, during, id)
			}
			return g, err
		}
		if _, err := eng.Pass(ctx); err != nil {
			t.Fatal(err)
		}
		return e.calcState(t, own)
	}
	if v, why := pass(`UPDATE esppdh_devices SET limit_state = '', updated_at = now() WHERE id = $1::uuid`); v != "12.0" || why != "" {
		t.Errorf("Änderung ohne Einfluss: %q %q", v, why)
	}
	if v, why := pass(`UPDATE esppdh_blocks SET params = params || '{"clamp":"50A/1V"}' WHERE device_id = $1::uuid`); v != "" || why == "" {
		t.Errorf("Einstellung während der Rechnung geändert: %q %q", v, why)
	}
}

// Ein langer JSON-Inhalt steht in der Anzeige gekürzt; gerechnet wird mit dem ganzen.
func TestESPPDHCalcLongJSON(t *testing.T) {
	e := tplEnv(t)
	u := e.wizUser(t)
	slug := "lang-" + e.sfx
	id := e.tplCreate(t, "maschine", slug, espTplAll)
	topic := "esppdh/" + slug + "/sct013-1/strom"
	own := e.calcOn(t, u.ID, id, topic+"#wert", "6")
	js := `{"text":"` + strings.Repeat("a", 400) + `","wert":7}`
	eng := calc.NewEngine(e.h.calcStore(), nil)
	eng.Guard = e.h.esppdhCalcGuard
	for _, c := range []struct{ full, want string }{{js, "14.0"}, {"", ""}} {
		e.sends(slug, e.fw(t, id))
		src := e.h.topicSrc.(fakeTopics)
		src.vals = append(src.vals, mqttbroker.TopicValue{Topic: topic, Payload: js[:256], Cut: true, Full: c.full, At: time.Now(), Session: 1})
		e.h.topicSrc = src
		if _, err := eng.Pass(context.Background()); err != nil {
			t.Fatal(err)
		}
		if v, why := e.calcState(t, own); v != c.want || (why == "") != (c.want != "") {
			t.Errorf("%q: %q %q", c.want, v, why)
		}
	}
}

// Ohne eine Formel mit Gerätewerten wird kein Gerät geprüft und kein Speicher gelesen.
func TestESPPDHCalcGuardIdle(t *testing.T) {
	e := tplEnv(t)
	u := e.wizUser(t)
	slug, quiet := "aktiv-"+e.sfx, "still-"+e.sfx
	id := e.tplCreate(t, "maschine", slug, esppdhGrants{}) // ohne Zuordnungen und berechnete Werte
	e.tplCreate(t, "maschine", quiet, esppdhGrants{})
	src := &countTopics{fakeTopics: fakeTopics{running: true}}
	e.h.topicSrc = src
	asked := func() bool {
		t.Helper()
		src.asked = nil
		if _, err := e.h.esppdhCalcGuard(context.Background()); err != nil {
			t.Fatal(err)
		}
		return slices.Contains(src.asked, "esppdh/"+slug+"/")
	}
	if asked() {
		t.Error("ohne Formel geprüft")
	}
	e.calcOn(t, u.ID, id, "esppdh/"+slug+"/sct013-1/strom", "6")
	if !asked() || slices.Contains(src.asked, "esppdh/"+quiet+"/") || slices.Contains(src.asked, mqttbroker.CachePrefix) {
		t.Errorf("gelesen: %v", src.asked)
	}
}

type countTopics struct {
	fakeTopics
	asked []string
}

func (c *countTopics) TopicValues(id, prefix string) ([]mqttbroker.TopicValue, bool) {
	c.asked = append(c.asked, prefix)
	return c.fakeTopics.TopicValues(id, prefix)
}

// Auch nach vielen weiteren Läufen bleibt bekannt, mit welchen Angaben die eingesetzte Firmware gebaut wurde.
func TestESPPDHPruneKeepsProof(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	slug := "alt-" + e.sfx
	id := e.tplCreate(t, "maschine", slug, espTplAll)
	build := e.fw(t, id)
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_builds SET log = 'langer Verlauf', created_at = now() - interval '1 year', finished_at = now() - interval '1 year' WHERE id = $1::uuid`, build); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO esppdh_builds (device_id, status, config_hash, finished_at, created_at)
		SELECT $1::uuid, CASE WHEN n % 2 = 0 THEN 'ok' ELSE 'failed' END, 'x', now(), now() - n * interval '1 minute' FROM generate_series(1, 40) n`, id); err != nil {
		t.Fatal(err)
	}
	e.h.esppdhPrune(id, false)
	e.sends(slug, build, "sct013-1/strom", "6")
	d, err := e.h.esppdhLoad(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if l := e.h.esppdhLights(ctx, []esppdhDevice{d}, time.Now())[id]; l.Key != "ok" {
		t.Errorf("Ampel nach dem Aufräumen: %+v", l)
	}
	var log string
	var failed int
	if err := e.pool.QueryRow(ctx, `SELECT log, (SELECT count(*) FROM esppdh_builds WHERE device_id = $2::uuid AND status = 'failed') FROM esppdh_builds WHERE id = $1::uuid`, build, id).Scan(&log, &failed); err != nil {
		t.Fatal(err)
	}
	if log != "" || failed != 10 {
		t.Errorf("Verlauf %q, gescheiterte Läufe %d", log, failed)
	}
}

// Bauten von früher haben ihre Bausteine nicht gemerkt: Ergibt das Gerät von heute dieselbe Prüfsumme, passt die Firmware.
func TestESPPDHFirmwareProof(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	slug := "frueher-" + e.sfx
	id := e.tplCreate(t, "maschine", slug, espTplAll)
	d, err := e.h.esppdhLoad(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := e.h.esppdhConfigHashFor(ctx, d, "broker.example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	build := e.fw(t, id)
	stand := func(hash string) esppdhLight {
		t.Helper()
		if _, err := e.pool.Exec(ctx, `UPDATE esppdh_builds SET blocks = NULL, config_hash = $2, broker_host = 'broker.example.invalid' WHERE id = $1::uuid`, build, hash); err != nil {
			t.Fatal(err)
		}
		esppdhUnproven.Delete(build)
		e.sends(slug, build, "sct013-1/strom", "6")
		return e.h.esppdhLights(ctx, []esppdhDevice{d}, time.Now())[id]
	}
	if l := stand("anders"); l.Label != "Firmware unbekannt" {
		t.Errorf("andere Prüfsumme: %+v", l)
	}
	if l := stand(hash); l.Key != "ok" {
		t.Errorf("gleiche Prüfsumme: %+v", l)
	}
	var kept bool
	if err := e.pool.QueryRow(ctx, `SELECT blocks IS NOT NULL FROM esppdh_builds WHERE id = $1::uuid`, build).Scan(&kept); err != nil || !kept {
		t.Errorf("nachgetragen: %v %v", kept, err)
	}
}

// Geräte, deren Firmware nichts Einstellbares einrechnet (DS18B20), brauchen keinen bekannten Bau.
func TestESPPDHFirmwareFree(t *testing.T) {
	e := tplEnv(t)
	slug := "frei-" + e.sfx
	id := e.tplCreate(t, "temperatur", slug, espTplAll)
	d, err := e.h.esppdhLoad(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	tpl, _ := d.template()
	e.h.topicSrc = fakeTopics{running: true, vals: []mqttbroker.TopicValue{{Topic: tpl.ValueTopic(slug, tpl.Main), Payload: "21", At: time.Now()}}}
	if l := e.h.esppdhLights(context.Background(), []esppdhDevice{d}, time.Now())[id]; l.Key != "ok" {
		t.Errorf("Temperatur: %+v", l)
	}
}
