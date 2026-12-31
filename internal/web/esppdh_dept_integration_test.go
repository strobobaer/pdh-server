//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"pdh/internal/core/mqttbroker"
	"pdh/internal/core/mqttimport"
	"pdh/internal/core/users"
)

// Abteilungsgrenze der ESPPDH-Vorlagen mit echten Rechten: Assistent, Aktionen am Gerät, Ampel am Reiter
// der Anlage, Empfänger der Meldung und Widget.
func TestESPPDHTemplateDepartments(t *testing.T) {
	e := newEQEnv(t)
	esppdhTestEnv(t, false)
	ctx := context.Background()
	e.h.jwtSecret = "t"
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	e.h.mqttBrokers, e.h.mqttImport = mqttbroker.NewManager(), mqttimport.NewManager()
	t.Cleanup(func() { e.h.mqttBrokers.StopAll() })
	esppdhSetSwitch(t, e.h, "1")
	infra := map[string]string{}
	infra["A"], _ = e.asset("ESP-A ", "plant", "", e.dA)
	infra["B"], _ = e.asset("ESP-Geheim ", "plant", "", e.dB)
	t.Cleanup(func() {
		c := context.Background()
		for _, id := range infra {
			_, _ = e.pool.Exec(c, `DELETE FROM esppdh_devices WHERE infrastructure_id = $1::uuid`, id)
			_, _ = e.pool.Exec(c, `DELETE FROM energy_meters WHERE infrastructure_id = $1::uuid`, id)
			_, _ = e.pool.Exec(c, `DELETE FROM import_mappings WHERE infrastructure_id = $1::uuid AND id IN (SELECT mapping_id FROM calc_values)`, id)
			_, _ = e.pool.Exec(c, `DELETE FROM import_mappings WHERE infrastructure_id = $1::uuid`, id)
		}
	})
	esp := &esppdhEnvT{h: e.h, pool: e.pool, sfx: strings.ToLower(e.sfx)}
	esp.conn = esp.addConn(t, "esp-dept-"+e.sfx, esppdhBrokerCfg(esppdhFreePort(t), mqttHostKey, "mqtt.pdh-test.invalid"))
	esp.wlan = esp.addWLAN(t, "pdh-dept-"+e.sfx, "WLAN-Geheim-1234", "")

	editA := e.newFrameUser("espedit", permESPEdit+"@"+e.dA)
	fullA := e.newFrameUser("espfull", permESPView+"@"+e.dA, permESPEdit+"@"+e.dA, "import.write@"+e.dA, permEnergyEdit+"@"+e.dA)
	valA := e.newFrameUser("espval", permESPValues+"@"+e.dA, "infrastructure.view")
	valB := e.newFrameUser("espvalb", permESPValues+"@"+e.dB, "infrastructure.view")
	e.warm()
	e.inRepoRoot()

	form := func(slug, infraID, to string, extra ...string) url.Values {
		v := url.Values{"token": {uuid.NewString()}, "vorlage": {"maschine"}, "to": {to}, "name": {"Gerät " + slug}, "slug": {slug},
			"infrastructure_id": {infraID}, "connection_id": {esp.conn}, "board_key": {"esp32dev"}, "net": {esp.wlan}, "web": {"on"},
			"a_threshold": {"1,5"}, "a_clamp": {"30A/1V"}, "danger": {"maschine-1"}, "limit_max": {"10"}, "notify": {"on"}}
		for i := 0; i+1 < len(extra); i += 2 {
			v.Set(extra[i], extra[i+1])
		}
		return v
	}
	post := func(uid string, f url.Values) (int, string, string) {
		w := e.serve("/import/esppdh/vorlage", e.h.EsppdhWizardPage, e.req("POST", "/import/esppdh/vorlage", uid, f))
		return w.Code, w.Header().Get("Location"), w.Body.String()
	}
	count := func(id string) (n [3]int) {
		e.must(e.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM esppdh_devices WHERE infrastructure_id = $1::uuid),
			(SELECT count(*) FROM import_mappings WHERE infrastructure_id = $1::uuid), (SELECT count(*) FROM energy_meters WHERE infrastructure_id = $1::uuid)`, id).Scan(&n[0], &n[1], &n[2]))
		return n
	}
	slugA, slugB := "da"+esp.sfx, "db"+esp.sfx

	// Assistent: ohne Bearbeiten gar nicht, fremde Abteilung nicht
	if c, _, _ := post(valA, form(slugA, infra["A"], "4")); c != http.StatusForbidden {
		t.Errorf("Assistent nur mit Werten: %d", c)
	}
	for _, to := range []string{"", "1", "2", "3", "4", "create"} { // auch Schritt 1 und eine unbekannte Vorlage nennen die Anlage nie
		for _, key := range []string{"maschine", "gibtsnicht"} {
			if c, _, b := post(fullA, form(slugB, infra["B"], to, "vorlage", key)); c != http.StatusForbidden || strings.Contains(b, "ESP-Geheim") {
				t.Errorf("Anlage fremder Abteilung, Schritt %q, Vorlage %s: %d, Name sichtbar: %v", to, key, c, strings.Contains(b, "ESP-Geheim"))
			}
		}
	}
	if n := count(infra["B"]); n != [3]int{} {
		t.Fatalf("an der fremden Anlage angelegt: %v", n)
	}
	// ohne Rechte auf Zuordnungen und Messstellen: Übersicht nennt es, angelegt wird nur das Gerät
	if c, _, b := post(editA, form(slugA, infra["A"], "4")); c != http.StatusOK || !strings.Contains(b, "fehlt das Recht") {
		t.Errorf("Übersicht ohne Rechte: %d, nennt fehlende Rechte nicht", c)
	}
	c, loc, body := post(editA, form(slugA, infra["A"], "create"))
	if c != http.StatusSeeOther {
		t.Fatalf("anlegen: %d %s", c, body)
	}
	if n := count(infra["A"]); n != [3]int{1, 0, 0} {
		t.Errorf("ohne Rechte angelegt: %v, erwartet nur das Gerät", n)
	}
	idA := strings.TrimPrefix(strings.SplitN(loc, "?", 2)[0], "/import/esppdh/")

	// Gerät der Abteilung B direkt (allgemeiner Zugang der Umgebung)
	esp.infra = infra["B"]
	dev, tpl := esp.tplDevice(t, "maschine", slugB)
	idB, _, err := e.h.esppdhCreateTpl(ctx, dev, tpl, esppdhGrants{InfraID: infra["B"]}, "mqtt-kennwort-test-1234", "ap-kennwort-test-1234", fullA, uuid.NewString())
	e.must(err)
	e.exec(`UPDATE esppdh_devices SET limit_max = 10, limit_notify = true, limit_notify_by = $2::uuid WHERE id = $1::uuid`, idB, fullA)

	act := func(uid, id, name string, fn http.HandlerFunc, f url.Values) (int, string) {
		w := e.serve("/import/esppdh/{id}/"+name, fn, e.req("POST", "/import/esppdh/"+id+"/"+name, uid, f))
		return w.Code, w.Header().Get("Location")
	}
	for name, fn := range map[string]http.HandlerFunc{"grenzen": e.h.EsppdhLimitsWeb, "geprueft": e.h.EsppdhCheckedWeb, "ergaenzen": e.h.EsppdhCompleteWeb} {
		if c, _ := act(fullA, idB, name, fn, url.Values{"limit_max": {"99"}}); c != http.StatusForbidden && c != http.StatusNotFound {
			t.Errorf("%s am fremden Gerät: %d", name, c)
		}
		if c, _ := act(valA, idA, name, fn, url.Values{"limit_max": {"99"}}); c != http.StatusForbidden && c != http.StatusNotFound {
			t.Errorf("%s nur mit Werten: %d", name, c)
		}
	}
	if c, loc := act(fullA, idA, "ergaenzen", e.h.EsppdhCompleteWeb, url.Values{}); c != http.StatusSeeOther || !strings.Contains(loc, "n=complete#") {
		t.Errorf("ergänzen: %d %s", c, loc)
	}
	if n := count(infra["A"]); n[1] == 0 {
		t.Errorf("nichts ergänzt: %v", n)
	}

	now := time.Now()
	e.h.topicSrc = fakeTopics{running: true, vals: []mqttbroker.TopicValue{
		{Topic: "esppdh/" + slugA + "/sct013-1/strom", Payload: "77.5", At: now, Session: 1}, {Topic: "esppdh/" + slugB + "/sct013-1/strom", Payload: "88.5", At: now}}}

	// Reiter der Anlage
	tab := func(uid, id string) (int, string) {
		w := e.serve("/infrastructure/{id}/esppdh", e.h.InfraESPPDHWeb, e.req("GET", "/infrastructure/"+id+"/esppdh", uid, nil))
		return w.Code, w.Body.String()
	}
	if c, b := tab(valA, infra["A"]); c != http.StatusOK || !strings.Contains(b, "außerhalb") {
		t.Errorf("Ampel am Reiter: %d %s", c, b)
	}
	if c, _ := tab(valA, infra["B"]); c != http.StatusForbidden {
		t.Errorf("Reiter der fremden Anlage: %d", c)
	}

	// Widget
	widget := func(uid string) []listItem {
		cu, _ := e.ctxOf(uid)
		v, err := loadListESPPDH(e.h, cu, uid, WidgetInstance{}, nil)
		e.must(err)
		return v.([]listItem)
	}
	one := func(who, uid, title string) listItem {
		l := widget(uid)
		if len(l) != 1 || l[0].Title != title {
			t.Fatalf("Widget %s: %+v", who, l)
		}
		return l[0]
	}
	if it := one("Werte A", valA, "Gerät "+slugA); !strings.Contains(it.Sub, "77,5") || strings.HasPrefix(it.URL, "/import") || it.Badge != "außerhalb" {
		t.Errorf("Widget nur mit Werten: %+v", it)
	}
	if it := one("Bearbeiten A", editA, "Gerät "+slugA); strings.Contains(it.Sub, "77,5") || it.URL != "/import/esppdh/"+idA {
		t.Errorf("Widget nur mit Bearbeiten zeigt den Wert oder keinen Link: %+v", it)
	}
	one("Werte B", valB, dev.Name)

	// Meldung: fullA hat sie an B eingeschaltet, sieht dort aber nichts (mehr) → keine Empfänger
	rcpt := func(id string) []string {
		d, err := e.h.esppdhLoad(ctx, id)
		e.must(err)
		return e.h.esppdhLimitRecipients(ctx, d)
	}
	if to := rcpt(idB); len(to) != 0 {
		t.Errorf("Empfänger aus fremder Abteilung: %v", to)
	}
	e.exec(`UPDATE infrastructure SET responsible_to = $2::uuid WHERE id = $1::uuid`, infra["B"], valB)
	if to := rcpt(idB); !slices.Equal(to, []string{valB}) {
		t.Errorf("verantwortliche Person bekommt keine Meldung: %v", to)
	}
	e.exec(`UPDATE infrastructure SET responsible_to = NULL WHERE id = $1::uuid`, infra["B"])
}

// Das Widget zeigt nie mehr als die Seiten: außerhalb der Abteilung der Rolle fehlt das Gerät in der Liste und
// seine Seite ist gesperrt, auch wenn das Einzelrecht überall gilt; ohne Recht auf Anlagen gibt es keinen Reiter.
func TestESPPDHWidgetNotMoreThanPages(t *testing.T) {
	e := newEQEnv(t)
	esppdhTestEnv(t, false)
	ctx := context.Background()
	e.h.jwtSecret = "t"
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	e.h.mqttBrokers, e.h.mqttImport = mqttbroker.NewManager(), mqttimport.NewManager()
	t.Cleanup(func() { e.h.mqttBrokers.StopAll() })
	infraB, _ := e.asset("ESP-RolleB ", "plant", "", e.dB)
	esp := &esppdhEnvT{h: e.h, pool: e.pool, sfx: strings.ToLower(e.sfx), infra: infraB}
	esp.conn = esp.addConn(t, "esp-rolle-"+e.sfx, esppdhBrokerCfg(esppdhFreePort(t), mqttHostKey, "mqtt.pdh-test.invalid"))
	esp.wlan = esp.addWLAN(t, "pdh-rolle-"+e.sfx, "WLAN-Geheim-1234", "")
	val := e.newFrameUser("esproll", permESPValues, "infrastructure.view")
	view := e.newFrameUser("esprollv", permESPView, "infrastructure.view")
	bare := e.newFrameUser("esprollo", permESPValues)
	e.warm()
	dev, tpl := esp.tplDevice(t, "maschine", "rb"+esp.sfx)
	id, _, err := e.h.esppdhCreateTpl(ctx, dev, tpl, esppdhGrants{InfraID: infraB}, "mqtt-kennwort-test-1234", "ap-kennwort-test-1234", e.by, uuid.NewString())
	e.must(err)
	count := func(uid string) int {
		cu, _ := e.ctxOf(uid)
		v, err := loadListESPPDH(e.h, cu, uid, WidgetInstance{}, nil)
		e.must(err)
		return len(v.([]listItem))
	}
	page := func(uid string) int {
		w := httptest.NewRecorder()
		e.h.DepartmentScopeMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })).
			ServeHTTP(w, e.req("GET", "/import/esppdh/"+id, uid, nil))
		return w.Code
	}
	if count(val) != 1 || count(view) != 1 || page(val) != http.StatusOK {
		t.Fatalf("Rolle ohne Abteilung: Werte %d, Ansehen %d, Seite %d", count(val), count(view), page(val))
	}
	if n := count(bare); n != 0 {
		t.Errorf("ohne Recht auf Anlagen gibt es keine Seite, das Widget zeigt %d", n)
	}
	e.exec(`INSERT INTO roles (key, label, level, department_id) VALUES ($1, 'EW', 10, $2::uuid)`, e.role, e.dA)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, e.role) })
	if page(val) != http.StatusForbidden {
		t.Fatalf("Seite außerhalb der Abteilung der Rolle: %d", page(val))
	}
	if count(val) != 0 || count(view) != 0 {
		t.Errorf("Widget zeigt gesperrtes Gerät: Werte %d, Ansehen %d", count(val), count(view))
	}
}
