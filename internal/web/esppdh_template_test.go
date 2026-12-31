package web

// ESPPDH-Vorlagen: Anlegen in einem Schritt (esppdh_template.go). Braucht die Labor-Datenbank.

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"pdh/internal/modules/esppdh"
)

// espTplAll: beide Rechte an der Anlage.
var espTplAll = esppdhGrants{Mapping: true, Meter: true, MappingLabel: "import.write", MeterLabel: permEnergyEdit}

// tplEnv: ESPPDH-Umgebung, die auch Zuordnungen und Messstellen wieder aufräumt.
func tplEnv(t *testing.T) *esppdhEnvT {
	t.Helper()
	e := newEsppdhEnv(t, nil)
	t.Cleanup(func() {
		c := context.Background()
		_, _ = e.pool.Exec(c, `DELETE FROM energy_meters WHERE infrastructure_id = $1::uuid`, e.infra)
		_, _ = e.pool.Exec(c, `DELETE FROM import_mappings WHERE infrastructure_id = $1::uuid AND id IN (SELECT mapping_id FROM calc_values)`, e.infra)
		_, _ = e.pool.Exec(c, `DELETE FROM import_mappings WHERE infrastructure_id = $1::uuid`, e.infra)
	})
	return e
}

// tplDevice: Gerät aus der Vorlage mit den Vorgaben, wie der Assistent es übergibt.
func (e *esppdhEnvT) tplDevice(t *testing.T, key, slug string) (esppdhDevice, esppdh.Template) {
	t.Helper()
	tpl, ok := esppdh.TemplateByKey(key)
	if !ok {
		t.Fatalf("Vorlage %s fehlt", key)
	}
	params := tpl.Defaults()
	if key == "zaehler" && params["pulses"] == "" {
		params["pulses"] = "1000"
	}
	b, msgs := tpl.Block("esp32dev", params)
	if len(msgs) > 0 {
		t.Fatal(msgs)
	}
	d := esppdhDevice{Slug: slug, Name: "ESP " + slug, InfraID: e.infra, ConnID: e.conn, BoardKey: "esp32dev", WLANID: e.wlan, UseTLS: true,
		WebEnabled: true, webPW: "Webkennwort-Test-1", Blocks: []esppdhBlock{{Kind: b.Kind, Nr: 1, Params: b.Params}},
		Tpl: esppdhTpl{Params: params}}
	return d, tpl
}

func (e *esppdhEnvT) tplCreate(t *testing.T, key, slug string, g esppdhGrants) string {
	t.Helper()
	d, tpl := e.tplDevice(t, key, slug)
	id, again, err := e.h.esppdhCreateTpl(context.Background(), d, tpl, g, "mqtt-kennwort-test-1234", "ap-kennwort-test-1234", esppdhUser.ID, uuid.NewString())
	if err != nil || again {
		t.Fatalf("%s anlegen: %v (again %v)", key, err, again)
	}
	return id
}

// tplCounts: Geräte, Zuordnungen (ohne berechnete), berechnete Werte, Messstellen an der Anlage.
func (e *esppdhEnvT) tplCounts(t *testing.T) (n [4]int) {
	t.Helper()
	if err := e.pool.QueryRow(context.Background(), `SELECT
		(SELECT count(*) FROM esppdh_devices WHERE infrastructure_id = $1::uuid),
		(SELECT count(*) FROM import_mappings WHERE infrastructure_id = $1::uuid AND id NOT IN (SELECT mapping_id FROM calc_values)),
		(SELECT count(*) FROM import_mappings WHERE infrastructure_id = $1::uuid AND id IN (SELECT mapping_id FROM calc_values)),
		(SELECT count(*) FROM energy_meters WHERE infrastructure_id = $1::uuid)`, e.infra).Scan(&n[0], &n[1], &n[2], &n[3]); err != nil {
		t.Fatal(err)
	}
	return n
}

// Jede Vorlage legt Gerät, Baustein, Zuordnungen und Messstellen an. Zählwerte bekommen Rohstand und
// berechnete Messstelle – nur so überlebt die Zählung einen Neustart.
func TestTemplateCreateAll(t *testing.T) {
	list, err := esppdh.Templates()
	if err != nil {
		t.Fatal(err)
	}
	for _, tpl := range list {
		t.Run(tpl.Key, func(t *testing.T) {
			e := tplEnv(t)
			slug := tpl.Key[:4] + "-" + e.sfx
			tpl := tpl.For(tpl.Defaults()) // ohne Werte, die es mit den Vorgaben nicht gibt
			id := e.tplCreate(t, tpl.Key, slug, espTplAll)
			meters, counters := 0, 0
			for _, v := range tpl.Values {
				switch v.Meter {
				case esppdh.MeterInstant:
					meters++
				case esppdh.MeterCounter:
					meters += 2
					counters++
				}
			}
			calcs := 0
			if tpl.Threshold != "" {
				calcs = 1
			}
			if tpl.Derived != nil {
				calcs, meters = 1, meters+1
			}
			if n := e.tplCounts(t); n != [4]int{1, len(tpl.Values), calcs, meters} {
				t.Fatalf("angelegt %v, erwartet %v", n, [4]int{1, len(tpl.Values), calcs, meters})
			}
			var virtual int
			if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM energy_meters v JOIN energy_meters r ON v.formula = '[' || r.meter_key || ']'
				WHERE v.infrastructure_id = $1::uuid AND v.kind = 'counter' AND r.kind = 'counter' AND r.import_mapping_id IS NOT NULL AND r.formula = ''
				  AND v.esppdh_device_id = $2::uuid AND r.esppdh_device_id = $2::uuid AND NOT r.export AND NOT v.export`, e.infra, id).Scan(&virtual); err != nil {
				t.Fatal(err)
			}
			if virtual != counters {
				t.Errorf("berechnete Zähler über einem Rohstand: %d, erwartet %d", virtual, counters)
			}
			d, err := e.h.esppdhLoad(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			if d.Tpl.Key != tpl.Key || d.Tpl.Version != tpl.Version || d.Tpl.SafetyAt == nil || d.Tpl.Notify || len(d.Blocks) != 1 || d.Blocks[0].Kind != tpl.Kind {
				t.Errorf("Gerät: %+v Bausteine %+v", d.Tpl, d.Blocks)
			}
			// Übersicht danach: alles vorhanden; „ergänzen“ legt nichts doppelt an
			parts, _, err := e.h.esppdhProvision(context.Background(), nil, d, tpl, espTplAll, "")
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range parts {
				if p.State != "have" {
					t.Errorf("%s „%s“: %s (%s)", p.Kind, p.Name, p.State, p.Why)
				}
			}
			made, err := e.h.esppdhComplete(context.Background(), id, espTplAll, esppdhUser.ID)
			if err != nil || made.any() {
				t.Errorf("zweites Ergänzen: %+v %v", made, err)
			}
			// die Rückfrage vor dem Löschen nennt, was bleibt – und genau das bleibt
			maps, mtrs, err := e.h.esppdhLeft(context.Background(), d)
			if err != nil || maps != len(tpl.Values)+calcs || mtrs != meters {
				t.Errorf("bleiben stehen: %d Zuordnungen, %d Messstellen (%v), erwartet %d und %d", maps, mtrs, err, len(tpl.Values)+calcs, meters)
			}
			if ask := e.h.esppdhDeleteAsk(context.Background(), d); !strings.Contains(ask, "bleiben stehen: "+strconv.Itoa(maps)+" Zuordnung") {
				t.Errorf("Rückfrage: %s", ask)
			}
			if _, _, err := e.h.esppdhDelete(context.Background(), id); err != nil {
				t.Fatal(err)
			}
			if n := e.tplCounts(t); n != [4]int{0, len(tpl.Values), calcs, meters} {
				t.Errorf("nach dem Löschen: %v", n)
			}
		})
	}
}

// Scheitert das Anlegen am Ende, bleibt nichts zurück – auch keine Messstelle und keine Zuordnung.
func TestTemplateCreateRollsBack(t *testing.T) {
	e := tplEnv(t)
	boom := errors.New("abbruch")
	e.h.esppdhTplHook = func() error { return boom }
	d, tpl := e.tplDevice(t, "maschine", "abbruch-"+e.sfx)
	token := uuid.NewString()
	if _, _, err := e.h.esppdhCreateTpl(context.Background(), d, tpl, espTplAll, "mqtt-kennwort-test-1234", "ap-kennwort-test-1234", esppdhUser.ID, token); !errors.Is(err, boom) {
		t.Fatalf("Fehler: %v", err)
	}
	if n := e.tplCounts(t); n != [4]int{} {
		t.Fatalf("Reste nach dem Abbruch: %v", n)
	}
	// derselbe Durchlauf darf danach noch einmal
	e.h.esppdhTplHook = nil
	if _, again, err := e.h.esppdhCreateTpl(context.Background(), d, tpl, espTplAll, "mqtt-kennwort-test-1234", "ap-kennwort-test-1234", esppdhUser.ID, token); err != nil || again {
		t.Fatalf("zweiter Versuch: %v again %v", err, again)
	}
}

// Doppelt abgeschickt (auch gleichzeitig): ein Gerät, beide Aufrufe bekommen dasselbe.
func TestTemplateCreateOnce(t *testing.T) {
	e := tplEnv(t)
	d, tpl := e.tplDevice(t, "stueckzahl", "doppelt-"+e.sfx)
	token := uuid.NewString()
	const n = 5
	ids, errs := make([]string, n), make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			ids[i], _, errs[i] = e.h.esppdhCreateTpl(context.Background(), d, tpl, espTplAll, "mqtt-kennwort-test-1234", "ap-kennwort-test-1234", esppdhUser.ID, token)
		})
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil || ids[i] == "" || ids[i] != ids[0] {
			t.Errorf("Aufruf %d: %q %v", i, ids[i], errs[i])
		}
	}
	if c := e.tplCounts(t); c != [4]int{1, 1, 0, 2} {
		t.Errorf("angelegt: %v", c)
	}
	// eine andere Person bekommt das Gerät über die Kennung nicht
	if _, _, err := e.h.esppdhCreateTpl(context.Background(), d, tpl, espTplAll, "x", "x", uuid.NewString(), token); !errors.Is(err, errEsppdhTokenUsed) {
		t.Errorf("fremde Person: %v", err)
	}
}

// Ohne Recht entsteht nur, was erlaubt ist, und die Übersicht nennt das fehlende Recht. Wer es hat,
// ergänzt später genau den Rest.
func TestTemplateMissingRights(t *testing.T) {
	e := tplEnv(t)
	id := e.tplCreate(t, "maschine", "recht-"+e.sfx, esppdhGrants{MappingLabel: "Import pflegen", MeterLabel: "Energie pflegen"})
	if n := e.tplCounts(t); n != [4]int{1, 0, 0, 0} {
		t.Fatalf("ohne Rechte angelegt: %v", n)
	}
	only := espTplAll
	only.Meter, only.MeterLabel = false, "Energie pflegen"
	if made, err := e.h.esppdhComplete(context.Background(), id, only, esppdhUser.ID); err != nil || made != (esppdhMade{Mapping: 1, Calc: 1}) {
		t.Fatalf("nur Zuordnungen: %+v %v", made, err)
	}
	d, _ := e.h.esppdhLoad(context.Background(), id)
	tpl, _ := d.template()
	parts, _, err := e.h.esppdhProvision(context.Background(), nil, d, tpl, only, "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range parts {
		if p.State == "missing" {
			found = found || strings.Contains(p.Why, "Energie pflegen")
		}
	}
	if !found {
		t.Errorf("Übersicht nennt das fehlende Recht nicht: %+v", parts)
	}
	if made, err := e.h.esppdhComplete(context.Background(), id, espTplAll, esppdhUser.ID); err != nil || made != (esppdhMade{Meter: 1}) {
		t.Fatalf("Rest: %+v %v", made, err)
	}
}

// Vorhandene Zuordnungen und Messstellen werden genutzt und nicht verändert; eine fremde Messstelle mit
// dem vorgeschlagenen Namen bleibt unberührt.
func TestTemplateReusesExisting(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	slug := "wieder-" + e.sfx
	d, tpl := e.tplDevice(t, "maschine", slug)
	var mapID string
	if err := e.pool.QueryRow(ctx, `INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name) VALUES ($1::uuid, $2, $3::uuid, 'Von Hand')
		RETURNING id::text`, e.conn, tpl.ValueTopic(slug, "strom"), e.infra).Scan(&mapID); err != nil {
		t.Fatal(err)
	}
	key := esppdhMeterKey(slug, "strom", false)
	if _, err := e.pool.Exec(ctx, `INSERT INTO energy_meters (meter_key, name, infrastructure_id, kind, unit, formula) VALUES ($1, 'Fremd', $2::uuid, 'instant', 'A', '')`, key, e.infra); err != nil {
		t.Fatal(err)
	}
	id, _, err := e.h.esppdhCreateTpl(ctx, d, tpl, espTplAll, "mqtt-kennwort-test-1234", "ap-kennwort-test-1234", esppdhUser.ID, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	var name, newKey, foreign string
	_ = e.pool.QueryRow(ctx, `SELECT name FROM import_mappings WHERE id = $1::uuid`, mapID).Scan(&name)
	_ = e.pool.QueryRow(ctx, `SELECT meter_key FROM energy_meters WHERE esppdh_device_id = $1::uuid AND import_mapping_id = $2::uuid`, id, mapID).Scan(&newKey)
	_ = e.pool.QueryRow(ctx, `SELECT name FROM energy_meters WHERE meter_key = $1`, key).Scan(&foreign)
	if name != "Von Hand" || newKey != key+"-2" || foreign != "Fremd" {
		t.Errorf("Zuordnung %q, neue Messstelle %q, fremde %q", name, newKey, foreign)
	}
	if n := e.tplCounts(t); n != [4]int{1, 1, 1, 2} {
		t.Errorf("Bestand: %v", n)
	}
}

// Gerät gelöscht und mit derselben Kennung neu angelegt: Der berechnete Wert „läuft“ wird übernommen – mit der neuen
// Schwelle –, nicht doppelt angelegt.
func TestTemplateRecreateReusesState(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	slug := "neu-" + e.sfx
	id := e.tplCreate(t, "maschine", slug, espTplAll)
	state, _, err := esppdhStateValue(ctx, e.pool, id)
	if err != nil || state == "" {
		t.Fatal(state, err)
	}
	for _, thr := range []string{"1", "2,5"} {
		if _, err := e.pool.Exec(ctx, `DELETE FROM esppdh_devices WHERE id = $1::uuid`, id); err != nil {
			t.Fatal(err)
		}
		d, tpl := e.tplDevice(t, "maschine", slug)
		d.Tpl.Params["threshold"] = thr
		parts, _, err := e.h.esppdhProvision(ctx, nil, d, tpl, espTplAll, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range parts {
			if p.State != "have" {
				t.Errorf("Schwelle %s, Übersicht: %+v", thr, p)
			}
		}
		if id, _, err = e.h.esppdhCreateTpl(ctx, d, tpl, espTplAll, "mqtt-kennwort-test-1234", "ap-kennwort-test-1234", esppdhUser.ID, uuid.NewString()); err != nil {
			t.Fatal(err)
		}
		if n := e.tplCounts(t); n != [4]int{1, 1, 1, 1} {
			t.Errorf("Schwelle %s: Gerät, Zuordnung, berechneter Wert, Messstelle = %v", thr, n)
		}
		got, _, err := esppdhStateValue(ctx, e.pool, id)
		var formula string
		_ = e.pool.QueryRow(ctx, `SELECT formula FROM calc_versions WHERE mapping_id = $1::uuid ORDER BY valid_from DESC, created_at DESC LIMIT 1`, state).Scan(&formula)
		if err != nil || got != state || formula != "WENN(STROM >= "+thr+"; 1; 0)" {
			t.Errorf("Schwelle %s: Wert %s (%s), Formel %q, %v", thr, got, state, formula, err)
		}
	}
}

// Eine vorhandene Zuordnung – auch der Rest eines gelöschten Geräts – mit dem neuen Gerät zu verbinden, ändert die
// Zuordnung. Ohne das Recht darauf bleibt sie, wie sie ist; wer es hat, holt es mit „Fehlendes ergänzen“ nach.
func TestTemplateLinkNeedsMappingRight(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	slug := "bindung-" + e.sfx
	id := e.tplCreate(t, "maschine", slug, espTplAll)
	if _, err := e.pool.Exec(ctx, `DELETE FROM esppdh_devices WHERE id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	linked := func() (n int) {
		t.Helper()
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM import_mappings WHERE infrastructure_id = $1::uuid AND esppdh_device_id IS NOT NULL`, e.infra).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	only := espTplAll
	only.Mapping = false
	id = e.tplCreate(t, "maschine", slug, only) // dieselbe Schwelle, also ohne neue Fassung
	if n := linked(); n != 0 {
		t.Errorf("anlegen ohne Recht verbindet %d Zuordnungen", n)
	}
	if made, err := e.h.esppdhComplete(ctx, id, only, esppdhUser.ID); err != nil || made.any() || linked() != 0 {
		t.Errorf("ergänzen ohne Recht: %+v %v, verbunden %d", made, err, linked())
	}
	d, _ := e.h.esppdhLoad(ctx, id)
	tpl, _ := d.template()
	links := func(g esppdhGrants) (n int, why string) {
		t.Helper()
		parts, _, err := e.h.esppdhProvision(ctx, nil, d, tpl, g, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range parts {
			if p.Link {
				n++
			}
			why += p.Why
		}
		return n, why
	}
	if n, why := links(only); n != 0 || !strings.Contains(why, "import.write") {
		t.Errorf("Übersicht ohne Recht: %d %q", n, why)
	}
	if n, _ := links(espTplAll); n != 2 {
		t.Errorf("Übersicht mit Recht bietet %d Verbindungen an, erwartet 2", n)
	}
	if made, err := e.h.esppdhComplete(ctx, id, espTplAll, esppdhUser.ID); err != nil || !made.any() || linked() != 2 {
		t.Errorf("ergänzen mit Recht: %+v %v, verbunden %d", made, err, linked())
	}
	if n, _ := links(espTplAll); n != 0 {
		t.Errorf("danach noch %d offen", n)
	}
}

// Gibt es zum selben Thema eine Zuordnung eines anderen Geräts und eine freie, zählt die freie – sonst bliebe das Gerät
// auf Dauer ohne eigene Zuordnung und damit ohne Stundenprüfung.
func TestTemplateMappingPrefersFree(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	id := e.tplCreate(t, "maschine", "frei-"+e.sfx, espTplAll)
	other := e.tplCreate(t, "maschine", "fremd-"+e.sfx, espTplAll)
	var free, topic, foreign string
	if err := e.pool.QueryRow(ctx, `UPDATE import_mappings SET esppdh_device_id = NULL WHERE id =
		(SELECT id FROM import_mappings WHERE esppdh_device_id = $1::uuid ORDER BY id LIMIT 1) RETURNING id::text, source_ref`, id).Scan(&free, &topic); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `UPDATE import_mappings SET source_ref = $2, created_at = created_at - interval '1 day' WHERE id =
		(SELECT id FROM import_mappings WHERE esppdh_device_id = $1::uuid ORDER BY id LIMIT 1) RETURNING id::text`, other, topic).Scan(&foreign); err != nil {
		t.Fatal(err)
	}
	d, err := e.h.esppdhLoad(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got, _, own, err := esppdhMapping(ctx, e.pool, d, topic); err != nil || got != free || own {
		t.Errorf("gewählt %s (verbunden %v, %v), erwartet die freie %s statt der fremden %s", got, own, err, free, foreign)
	}
}

// Umzug an eine andere Anlage: Zuordnung, Messstelle und berechneter Wert bleiben, wo sie sind. Die Übersicht sagt
// es und bietet keinen zweiten Satz auf dasselbe Thema an – auch nicht, wenn die Zuordnung schon vor dem Gerät da war.
func TestTemplateMovedDevice(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	d, tpl := e.tplDevice(t, "maschine", "umzug-"+e.sfx)
	if _, err := e.pool.Exec(ctx, `INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name) VALUES ($1::uuid, $2, $3::uuid, 'von Hand')`,
		e.conn, tpl.ValueTopic(d.Slug, tpl.Main), e.infra); err != nil {
		t.Fatal(err)
	}
	id := e.tplCreate(t, "maschine", d.Slug, espTplAll)
	var other string
	if err := e.pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "ESP-Umzug "+e.sfx).Scan(&other); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM esppdh_devices WHERE id = $1::uuid`, id)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, other)
	})
	before := e.tplCounts(t)
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_devices SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, other); err != nil {
		t.Fatal(err)
	}
	d, err := e.h.esppdhLoad(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	parts, _, err := e.h.esppdhProvision(ctx, nil, d, tpl, espTplAll, "")
	if err != nil || len(parts) != 3 {
		t.Fatal(parts, err)
	}
	for _, p := range parts {
		if p.State != "have" || !strings.Contains(p.Why, "bisherigen Anlage") {
			t.Errorf("nach dem Umzug: %+v", p)
		}
	}
	if made, err := e.h.esppdhComplete(ctx, id, espTplAll, esppdhUser.ID); err != nil || made.any() {
		t.Errorf("nach dem Umzug ergänzt: %+v %v", made, err)
	}
	if n := e.tplCounts(t); n[1] != before[1] || n[2] != before[2] || n[3] != before[3] {
		t.Errorf("Bestand an der alten Anlage: %v, vorher %v", n, before)
	}

	// neues Gerät mit derselben Kennung an der anderen Anlage: eigener Satz, aber mit Hinweis
	if _, err := e.pool.Exec(ctx, `DELETE FROM esppdh_devices WHERE id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	n, _ := e.tplDevice(t, "maschine", d.Slug)
	n.InfraID = other
	if parts, _, err = e.h.esppdhProvision(ctx, nil, n, tpl, espTplAll, ""); err != nil || parts[0].State != "new" || !strings.Contains(parts[0].Why, "anderen Anlage") {
		t.Errorf("neu an anderer Anlage: %+v %v", parts, err)
	}
}

// Einheit und Werte folgen dem Baustein am Gerät, auch nach einer Änderung von Hand; eine Messstelle mit der alten
// Einheit wird gemeldet und nicht geändert.
func TestTemplateFollowsBlock(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	id := e.tplCreate(t, "druck", "druck-"+e.sfx, espTplAll)
	unit := func() (u string) {
		if err := e.pool.QueryRow(ctx, `SELECT unit FROM energy_meters WHERE infrastructure_id = $1::uuid`, e.infra).Scan(&u); err != nil {
			t.Fatal(err)
		}
		return
	}
	if u := unit(); u != "bar" {
		t.Fatalf("Messstelle in %q", u)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_blocks SET params = params || '{"unit": "mbar"}' WHERE device_id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	d, err := e.h.esppdhLoad(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	tpl, _ := d.template()
	d.Tpl.Max = f64(5000)
	if s := esppdhLimitText(d, tpl); s != "höchstens 5000 mbar" {
		t.Errorf("Grenzen: %q", s)
	}
	parts, _, err := e.h.esppdhProvision(ctx, nil, d, tpl, espTplAll, "")
	if err != nil {
		t.Fatal(err)
	}
	if last := parts[len(parts)-1]; last.State != "have" || !strings.Contains(last.Why, "„bar“") || !strings.Contains(last.Why, "„mbar“") {
		t.Errorf("Hinweis auf die Einheit fehlt: %+v", last)
	}
	if made, err := e.h.esppdhComplete(ctx, id, espTplAll, esppdhUser.ID); err != nil || made.any() || unit() != "bar" {
		t.Errorf("Messstelle verändert: %+v %v", made, err)
	}

	// SHT3x gegen BME280 getauscht: „Fehlendes ergänzen“ legt den Luftdruck an
	id = e.tplCreate(t, "raumklima", "klima-"+e.sfx, espTplAll)
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_blocks SET params = params || '{"sensor": "BME280"}' WHERE device_id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if made, err := e.h.esppdhComplete(ctx, id, espTplAll, esppdhUser.ID); err != nil || made != (esppdhMade{Mapping: 1, Meter: 1}) {
		t.Errorf("Luftdruck: %+v %v", made, err)
	}
}
