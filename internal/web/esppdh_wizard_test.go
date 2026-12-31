package web

// Assistent „Aus Vorlage“, Ampel, Grenzen und Meldung (esppdh_wizard.go, esppdh_limits.go).

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/mqttbroker"
	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
	"pdh/internal/modules/esppdh"
)

func f64(v float64) *float64 { return &v }

func TestESPPDHWizardGate(t *testing.T) {
	id := "/" + itNetTestID
	for _, p := range []string{"/import/esppdh/vorlage", "/import/esppdh" + id + "/grenzen", "/import/esppdh" + id + "/geprueft", "/import/esppdh" + id + "/ergaenzen"} {
		_, perm, ref, got, ok := matchGate("POST", p)
		if !ok || perm != permESPEdit {
			t.Errorf("%s: %v %q", p, ok, perm)
		}
		if strings.Contains(p, id) && (ref != esppdhRef || got != itNetTestID) {
			t.Errorf("%s: Datensatz %q %q", p, ref, got)
		}
	}
	h := &Handler{hasPermHook: func(_ *http.Request, p string) bool { return p == permESPView || p == permESPValues }}
	for name, fn := range map[string]http.HandlerFunc{"Assistent": h.EsppdhWizardPage, "Grenzen": h.EsppdhLimitsWeb, "Geprüft": h.EsppdhCheckedWeb, "Ergänzen": h.EsppdhCompleteWeb} {
		if w := esppdhDo(fn, "POST", "/x", itNetTestID, esppdhUser, url.Values{}); w.Code != http.StatusForbidden {
			t.Errorf("%s nur mit Ansehen: %d", name, w.Code)
		}
	}
}

func TestESPPDHLight(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	fresh := func(v string) esppdhReading {
		return esppdhReading{Broker: true, Has: true, Text: v, At: now.Add(-5 * time.Second), Stale: time.Minute, FW: esppdhFWFits}
	}
	with := func(v string, fw esppdhFW) esppdhReading { r := fresh(v); r.FW = fw; return r }
	for _, c := range []struct {
		name, tpl string
		tplData   esppdhTpl
		locked    bool
		r         esppdhReading
		key       string
		label     string
		checked   bool
	}{
		{"gesperrt", "energie", esppdhTpl{}, true, fresh("1"), "locked", "gesperrt", false},
		{"Broker aus", "energie", esppdhTpl{Max: f64(1)}, false, esppdhReading{}, "unknown", "unbekannt", false},
		{"nie gemeldet", "energie", esppdhTpl{Max: f64(1)}, false, esppdhReading{Broker: true}, "silent", "meldet sich nicht", false},
		{"alt", "energie", esppdhTpl{Max: f64(1)}, false, esppdhReading{Broker: true, Has: true, Text: "9", At: now.Add(-2 * time.Minute), Stale: time.Minute}, "silent", "meldet sich nicht", false},
		{"kein Wert", "energie", esppdhTpl{Max: f64(1)}, false, fresh("nan"), "none", "kein Wert", false},
		{"ohne Grenzen", "energie", esppdhTpl{}, false, fresh("120.5"), "ok", "in Ordnung", false},
		{"in Toleranz", "energie", esppdhTpl{Min: f64(100), Max: f64(200)}, false, fresh("120.5"), "ok", "in Toleranz", true},
		{"auf der Grenze", "energie", esppdhTpl{Max: f64(120.5)}, false, fresh("120.5"), "ok", "in Toleranz", true},
		{"zu hoch", "energie", esppdhTpl{Max: f64(100)}, false, fresh("120.5"), "out", "außerhalb", true},
		{"zu niedrig", "energie", esppdhTpl{Min: f64(200)}, false, fresh("120.5"), "out", "außerhalb", true},
		{"läuft", "maschine", esppdhTpl{Params: map[string]string{"threshold": "1,5"}}, false, fresh("1.5"), "ok", "läuft", false},
		{"steht", "maschine", esppdhTpl{Params: map[string]string{"threshold": "1,5"}}, false, fresh("0.2"), "ok", "steht", false},
		{"läuft zu hoch", "maschine", esppdhTpl{Max: f64(5), Params: map[string]string{"threshold": "1,5"}}, false, fresh("6"), "out", "außerhalb", true},
		{"Stückzahl ohne volle Stunde", "stueckzahl", esppdhTpl{Min: f64(50)}, false, fresh("3"), "unchecked", "nicht prüfbar", false},
		{"Stückzahl zu wenig", "stueckzahl", esppdhTpl{Min: f64(50)}, false, func() esppdhReading { r := fresh("3"); r.Hour = f64(20); return r }(), "out", "außerhalb", true},
		// der Rohstand ist nach einem Neustart klein – geprüft wird die Stunde
		{"Stückzahl nach Neustart", "stueckzahl", esppdhTpl{Min: f64(50)}, false, func() esppdhReading { r := fresh("2"); r.Hour = f64(80); return r }(), "ok", "in Toleranz", true},
		// ohne sicher passende Firmware nie „in Toleranz“, „in Ordnung“ oder „läuft“; „außerhalb“ meldet das PDH weiter
		{"Firmware unbekannt", "energie", esppdhTpl{Max: f64(200)}, false, with("120.5", esppdhFWUnknown), "unchecked", "Firmware unbekannt", false},
		{"unbekannt ohne Grenzen", "energie", esppdhTpl{}, false, with("120.5", esppdhFWUnknown), "unchecked", "Firmware unbekannt", false},
		{"unbekannt, läuft", "maschine", esppdhTpl{Params: map[string]string{"threshold": "1,5"}}, false, with("6", esppdhFWUnknown), "unchecked", "Firmware unbekannt", false},
		{"unbekannt, zu hoch", "energie", esppdhTpl{Max: f64(100)}, false, with("120.5", esppdhFWUnknown), "out", "außerhalb", true},
		{"alte Firmware", "energie", esppdhTpl{Max: f64(100)}, false, with("120.5", esppdhFWOld), "unchecked", "Firmware veraltet", false},
		{"neu verbunden", "energie", esppdhTpl{Max: f64(100)}, false, with("120.5", esppdhFWWait), "unchecked", "wird geprüft", false},
	} {
		tpl, ok := esppdh.TemplateByKey(c.tpl)
		if !ok {
			t.Fatal(c.tpl)
		}
		l := esppdhLightOf(esppdhDevice{Locked: c.locked, Tpl: c.tplData}, tpl, c.r, now)
		if l.Key != c.key || l.Label != c.label || l.Checked != c.checked || l.Out != (c.key == "out") || l.Icon == "" || l.Badge == "" {
			t.Errorf("%s: %+v", c.name, l)
		}
	}
}

func TestESPPDHLimitForm(t *testing.T) {
	for _, c := range []struct {
		f    esppdhLimitForm
		want string
	}{
		{esppdhLimitForm{}, ""}, {esppdhLimitForm{Min: "1,5", Max: "2"}, ""}, {esppdhLimitForm{Min: "-3", Max: "0"}, ""},
		{esppdhLimitForm{Min: "3", Max: "2"}, "kleiner"}, {esppdhLimitForm{Min: "viel"}, "Untere Grenze"}, {esppdhLimitForm{Max: "1.500"}, "Obere Grenze"},
		{esppdhLimitForm{Notify: true}, "mindestens eine Grenze"},
	} {
		_, _, msgs := c.f.limits()
		if got := strings.Join(msgs, " "); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q", c.f, got)
		}
	}
}

// ── mit Datenbank ──

// wizUser: Person im neuen Rahmen mit der Rolle Administrator (Rechte über hasPermHook der Umgebung).
func (e *esppdhEnvT) wizUser(t *testing.T) *users.User {
	t.Helper()
	u := &users.User{FirstName: "Vera", LastName: "Vorlage", Role: "admin"}
	if err := e.pool.QueryRow(context.Background(), `INSERT INTO users (username, email, first_name, last_name, password_hash, role, active, ui_frame)
		VALUES ($1::text, $1::text || '@example.invalid', 'Vera', 'Vorlage', 'x', 'admin', true, 'new') RETURNING id::text`, "espwiz"+e.sfx).Scan(&u.ID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = e.pool.Exec(c, `UPDATE esppdh_devices SET created_by = NULL WHERE created_by = $1::uuid`, u.ID)
		_, _ = e.pool.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, u.ID)
	})
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	e.allow[permEnergyEdit] = true
	e.h.assetGuardHook = func(_ *http.Request, _, _ string) bool { return e.allow["import.write"] }
	e.allow["import.write"] = true
	return u
}

var wizHiddenRe = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)"`)

// wizForm: vollständige Eingaben des Assistenten.
func (e *esppdhEnvT) wizForm(key, to string, extra url.Values) url.Values {
	v := url.Values{"token": {uuid.NewString()}, "vorlage": {key}, "to": {to}, "name": {"Wiz " + e.sfx}, "slug": {"wiz-" + e.sfx},
		"infrastructure_id": {e.infra}, "connection_id": {e.conn}, "board_key": {"esp32dev"}, "net": {e.wlan}, "web": {"on"}, "a_threshold": {"1,5"}, "a_clamp": {"30A/1V"}}
	for k, x := range extra {
		v[k] = x
	}
	return v
}

// Durch alle Schritte, so wie der Browser sie schickt: nur mit den Feldern, die der Server ausgibt.
func TestESPPDHWizardFlow(t *testing.T) {
	e := tplEnv(t)
	u := e.wizUser(t)
	post := func(v url.Values) (int, string, string) {
		w := esppdhDo(e.h.EsppdhWizardPage, "POST", esppdhWizardURL, "", u, v)
		return w.Code, w.Body.String(), w.Header().Get("Location")
	}
	hidden := func(body string) url.Values {
		v := url.Values{}
		for _, m := range wizHiddenRe.FindAllStringSubmatch(body, -1) {
			v.Set(m[1], strings.ReplaceAll(m[2], "&#43;", "+"))
		}
		return v
	}
	w := esppdhDo(e.h.EsppdhWizardPage, "GET", esppdhWizardURL, "", u, nil)
	one := w.Body.String()
	if w.Code != 200 || !strings.Contains(one, "Was möchtest du messen?") || strings.Count(one, `class="espt-tile"`) != 8 {
		t.Fatalf("Schritt 1: %d", w.Code)
	}
	v := hidden(one)
	v.Set("vorlage", "maschine")
	v.Set("to", "2")
	_, two, _ := post(v)
	if !strings.Contains(two, "data-espt-boards") || !strings.Contains(two, "nur bis etwa 2,5 V") {
		t.Fatal("Schritt 2 ohne Platinen oder Grund")
	}
	v = hidden(two)
	for k, x := range map[string]string{"name": "Wiz " + e.sfx, "infrastructure_id": e.infra, "connection_id": e.conn, "net": e.wlan, "board_key": "esp32dev", "web": "on", "to": "3"} {
		v.Set(k, x)
	}
	_, three, _ := post(v)
	if !strings.Contains(three, `name="a_threshold"`) || !strings.Contains(three, `name="limit_max"`) {
		t.Fatalf("Schritt 3: %.600s", three[max(0, strings.Index(three, "espt")):])
	}
	v = hidden(three)
	for k, x := range map[string]string{"a_threshold": "2,5", "a_clamp": "30A/1V", "limit_max": "20", "to": "4"} {
		v.Set(k, x)
	}
	_, four, _ := post(v)
	if !strings.Contains(four, "elektrische Gefahr") || strings.Contains(four, "hb-fig-esp") || strings.Contains(four, `class="espt-wire"`) || strings.Contains(four, `value="create"`) {
		t.Fatal("Schritt 4: Anschlussbild oder Anlegen vor der Bestätigung")
	}
	if n := e.tplCounts(t); n != [4]int{} {
		t.Fatalf("vor dem Anlegen steht schon etwas: %v", n)
	}
	v = hidden(four)
	// Anlegen ohne Bestätigung: der Server lehnt ab
	v.Set("to", "create")
	if _, body, loc := post(v); loc != "" || !strings.Contains(body, "Bitte zuerst den Hinweis") {
		t.Fatalf("ohne Bestätigung: %q", loc)
	}
	// Bestätigung einer anderen Vorlage zählt nicht
	v.Set("danger", "energie-1")
	if _, _, loc := post(v); loc != "" {
		t.Fatal("fremde Bestätigung angenommen")
	}
	v.Set("danger", "maschine-1")
	v.Set("to", "4")
	_, five, _ := post(v)
	if !strings.Contains(five, `class="espt-wire"`) || !strings.Contains(five, `value="create"`) || !strings.Contains(five, "GPIO34") {
		t.Fatal("Anschlussbild fehlt nach der Bestätigung")
	}
	v = hidden(five)
	v.Set("to", "create")
	code, _, loc := post(v)
	if code != http.StatusSeeOther || !strings.HasPrefix(loc, "/import/esppdh/") {
		t.Fatalf("Anlegen: %d %q", code, loc)
	}
	if n := e.tplCounts(t); n != [4]int{1, 1, 1, 1} {
		t.Fatalf("angelegt: %v", n)
	}
	id := strings.TrimPrefix(strings.Split(loc, "?")[0], "/import/esppdh/")
	// noch einmal abgeschickt: dasselbe Gerät
	if _, _, again := post(v); !strings.HasPrefix(again, "/import/esppdh/"+id) {
		t.Errorf("zweites Absenden: %q", again)
	}
	if n := e.tplCounts(t); n != [4]int{1, 1, 1, 1} {
		t.Errorf("doppelt angelegt: %v", n)
	}
	d, err := e.h.esppdhLoad(context.Background(), id)
	if err != nil || d.Tpl.Params["threshold"] != "2,5" || d.Tpl.Max == nil || *d.Tpl.Max != 20 || d.Tpl.Notify || d.Tpl.SafetyName != "Vera Vorlage" {
		t.Errorf("Gerät: %+v %v", d.Tpl, err)
	}
	// Kennwörter: nie in einem Schritt, nie in den Angaben
	pw := e.mqttPW(t, id)
	for i, s := range []string{one, two, three, four, five} {
		if strings.Contains(s, pw) || strings.Contains(s, e.wlPW) || strings.Contains(strings.ToLower(s), `type="password"`) {
			t.Errorf("Schritt %d zeigt ein Kennwort", i+1)
		}
	}
	page := esppdhDo(e.h.EsppdhDevicePage, "GET", "/import/esppdh/"+id, id, u, nil).Body.String()
	for _, want := range []string{`id="esp-start"`, `id="esp-ampel"`, "Inbetriebnahme", `name="limit_max"`, "Wert ist plausibel"} {
		if !strings.Contains(page, want) {
			t.Errorf("Geräteseite ohne %q", want)
		}
	}
	// klassischer Rahmen: ohne Karten, ohne Assistent
	old := esppdhDo(e.h.EsppdhDevicePage, "GET", "/import/esppdh/"+id, id, esppdhUser, nil).Body.String()
	if strings.Contains(old, `id="esp-start"`) || strings.Contains(old, "data-light") {
		t.Error("klassischer Rahmen zeigt die neuen Karten")
	}
	if w := esppdhDo(e.h.EsppdhWizardPage, "GET", esppdhWizardURL, "", esppdhUser, nil); w.Code != http.StatusSeeOther {
		t.Errorf("Assistent im klassischen Rahmen: %d", w.Code)
	}
}

func TestESPPDHWizardRejects(t *testing.T) {
	e := tplEnv(t)
	u := e.wizUser(t)
	for name, c := range map[string]struct {
		extra url.Values
		want  string
	}{
		"Platine ungeeignet": {url.Values{"board_key": {"esp32-c3"}}, "nur bis etwa 2,5 V"},
		"kein Ethernet":      {url.Values{"net": {"wired"}}, "keinen Netzwerkanschluss"},
		"andere Platine":     {url.Values{"board_key": {"other"}}, "Die Pins dieser Platine kennt das PDH nicht"},
		"Schwelle fehlt":     {url.Values{"a_threshold": {""}}, "Läuft ab"},
		"Grenzen verdreht":   {url.Values{"limit_min": {"9"}, "limit_max": {"3"}}, "kleiner sein als die obere"},
		"ohne Anlage":        {url.Values{"infrastructure_id": {""}}, "Bitte eine Anlage wählen"},
	} {
		c.extra.Set("danger", "maschine-1")
		w := esppdhDo(e.h.EsppdhWizardPage, "POST", esppdhWizardURL, "", u, e.wizForm("maschine", "create", c.extra))
		if w.Code != 200 || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s: %d ohne %q", name, w.Code, c.want)
		}
	}
	if n := e.tplCounts(t); n != [4]int{} {
		t.Errorf("abgelehnt, aber angelegt: %v", n)
	}
	// Anlage in einer fremden Abteilung: 403, auch wenn das Recht sonst da ist
	e.h.hasPermHook = nil
	other := *u
	other.Role = "viewer"
	if w := esppdhDo(e.h.EsppdhWizardPage, "POST", esppdhWizardURL, "", &other, e.wizForm("maschine", "create", url.Values{"danger": {"maschine-1"}})); w.Code != http.StatusForbidden {
		t.Errorf("ohne Recht an der Anlage: %d", w.Code)
	}
}

// Grenzen und Schwelle: Die Schwelle ändert den berechneten Wert mit – nie eine von Hand geänderte Formel, nie
// ohne das Recht dazu, und dann bleibt auch die Grenze, wie sie war.
func TestESPPDHLimitsSave(t *testing.T) {
	e := tplEnv(t)
	u := e.wizUser(t)
	ctx := context.Background()
	id := e.tplCreate(t, "maschine", "grenze-"+e.sfx, espTplAll)
	formula := func() (s string) {
		_ = e.pool.QueryRow(ctx, `SELECT v.formula FROM calc_versions v JOIN import_mappings m ON m.id = v.mapping_id WHERE m.esppdh_device_id = $1::uuid
			ORDER BY v.valid_from DESC, v.created_at DESC LIMIT 1`, id).Scan(&s)
		return s
	}
	save := func(v url.Values) (int, string) {
		w := esppdhDo(e.h.EsppdhLimitsWeb, "POST", "/x", id, u, v)
		return w.Code, w.Body.String()
	}
	if code, body := save(url.Values{"limit_max": {"12,5"}, "a_threshold": {"3"}, "notify": {"on"}}); code != http.StatusSeeOther {
		t.Fatalf("speichern: %d %s", code, body)
	}
	d, _ := e.h.esppdhLoad(ctx, id)
	if formula() != "WENN(STROM >= 3; 1; 0)" || d.Tpl.Params["threshold"] != "3" || *d.Tpl.Max != 12.5 || !d.Tpl.Notify || d.Tpl.NotifyBy != u.ID {
		t.Errorf("nach dem Speichern: %q %+v", formula(), d.Tpl)
	}
	e.allow["import.write"] = false
	if code, body := save(url.Values{"limit_max": {"99"}, "a_threshold": {"4"}}); code != 200 || !strings.Contains(body, "fehlt das Recht") || !strings.Contains(body, `value="99"`) {
		t.Errorf("Schwelle ohne Recht: %d", code)
	}
	if d, _ = e.h.esppdhLoad(ctx, id); *d.Tpl.Max != 12.5 || formula() != "WENN(STROM >= 3; 1; 0)" {
		t.Errorf("ohne Recht halb gespeichert: %+v", d.Tpl)
	}
	if code, _ := save(url.Values{"limit_max": {"20"}, "a_threshold": {"3"}}); code != http.StatusSeeOther {
		t.Errorf("nur die Grenze ohne import.write: %d", code)
	}
	e.allow["import.write"] = true
	if _, err := e.pool.Exec(ctx, `UPDATE calc_versions SET formula = 'WENN(STROM >= 3; 1; 0) + 0' WHERE mapping_id IN (SELECT id FROM import_mappings WHERE esppdh_device_id = $1::uuid)`, id); err != nil {
		t.Fatal(err)
	}
	if code, body := save(url.Values{"a_threshold": {"5"}}); code != 200 || !strings.Contains(body, "von Hand geändert") || !strings.HasSuffix(formula(), "+ 0") {
		t.Errorf("von Hand geändert: %d %q", code, formula())
	}
}

// Meldung: erst beim zweiten Lauf außerhalb, höchstens einmal je Stunde, nie bei Schweigen, nie ein Ticket.
func TestESPPDHLimitTick(t *testing.T) {
	e := tplEnv(t)
	u := e.wizUser(t)
	ctx := context.Background()
	slug := "tick-" + e.sfx
	id := e.tplCreate(t, "maschine", slug, espTplAll)
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_devices SET limit_max = 10, limit_notify = true, limit_notify_by = $2::uuid WHERE id = $1::uuid`, id, u.ID); err != nil {
		t.Fatal(err)
	}
	var tickets int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM tickets`).Scan(&tickets)
	now := time.Now()
	tick := func(val string) {
		var vals []mqttbroker.TopicValue
		if val != "" {
			vals = []mqttbroker.TopicValue{{Topic: "esppdh/" + slug + "/sct013-1/strom", Payload: val, At: now, Session: 1}, e.fwTopic(t, id, slug)}
		}
		e.h.topicSrc = fakeTopics{running: true, vals: vals}
		e.h.esppdhLimitTick(ctx, now)
		now = now.Add(time.Minute)
	}
	state := func() (s string, at *time.Time) {
		_ = e.pool.QueryRow(ctx, `SELECT limit_state, limit_sent_at FROM esppdh_devices WHERE id = $1::uuid`, id).Scan(&s, &at)
		return s, at
	}
	msgs := func() (n int) {
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM chat_messages WHERE body LIKE '%' || $1 || '%außerhalb der Grenzen%'`, "ESP "+slug).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for i, c := range []struct {
		val, state string
		msgs       int
	}{{"5", "", 0}, {"11", "out", 0}, {"", "out", 0}, {"12", "sent", 1}, {"13", "sent", 1}, {"4", "", 1}, {"15", "out", 1}, {"15", "out", 1}} {
		tick(c.val)
		if s, _ := state(); s != c.state || msgs() != c.msgs {
			t.Fatalf("Lauf %d (%s): Merker %q, %d Nachrichten – erwartet %q, %d", i, c.val, s, msgs(), c.state, c.msgs)
		}
	}
	now = now.Add(time.Hour) // nach der Sperrzeit wird weiter bestehendes „außerhalb“ gemeldet
	tick("15")
	if s, _ := state(); s != "sent" || msgs() != 2 {
		t.Errorf("nach einer Stunde: %q, %d", s, msgs())
	}
	var after int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM tickets`).Scan(&after)
	if after != tickets {
		t.Error("es ist ein Ticket entstanden")
	}
	// ohne Sicht auf die Werte keine Meldung
	d, _ := e.h.esppdhLoad(ctx, id)
	e.allow[permESPView] = false
	if to := e.h.esppdhLimitRecipients(ctx, d); len(to) != 0 {
		t.Errorf("Empfänger ohne Recht: %v", to)
	}
	e.allow[permESPValues] = true
	if to := e.h.esppdhLimitRecipients(ctx, d); len(to) != 1 || to[0] != u.ID {
		t.Errorf("Empfänger mit Recht auf Werte: %v", to)
	}
}

// Menge der letzten Stunde aus der berechneten Messstelle; mit Lücke gibt es keine Aussage.
func TestESPPDHHour(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	slug := "stunde-" + e.sfx
	dev, _ := e.h.esppdhLoad(ctx, e.tplCreate(t, "stueckzahl", slug, espTplAll))
	tpl, _ := esppdh.TemplateByKey("stueckzahl")
	topic := tpl.ValueTopic(slug, tpl.Main)
	now := time.Now().Truncate(time.Minute)
	if v, _, note := e.h.esppdhHour(ctx, dev, topic, now); v != nil || note == "" {
		t.Errorf("ohne Werte: %v %q", v, note)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO energy_values (meter_id, ts, value)
		SELECT m.id, $2::timestamptz - make_interval(mins => g), 1000 - 2 * g FROM energy_meters m, generate_series(0, 65) g
		WHERE m.infrastructure_id = $1::uuid AND m.formula <> ''`, e.infra, now); err != nil {
		t.Fatal(err)
	}
	if v, _, note := e.h.esppdhHour(ctx, dev, topic, now); v == nil || *v != 120 {
		t.Errorf("volle Stunde: %v %q, erwartet 120", v, note)
	}
	if _, err := e.pool.Exec(ctx, `DELETE FROM energy_values WHERE meter_id IN (SELECT id FROM energy_meters WHERE infrastructure_id = $1::uuid) AND ts > $2 AND ts < $3`,
		e.infra, now.Add(-40*time.Minute), now.Add(-20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := e.h.esppdhHour(ctx, dev, topic, now); v != nil {
		t.Errorf("mit Lücke: %v", *v)
	}
}

// Nur der Zuwachs genau einer Stunde zählt, nie eine Hochrechnung: 65 Minuten mit Lücken ergeben keine Menge, die es
// so nicht gab.
func TestESPPDHHourWindow(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	slug := "fenster-" + e.sfx
	dev, _ := e.h.esppdhLoad(ctx, e.tplCreate(t, "stueckzahl", slug, espTplAll))
	tpl, _ := esppdh.TemplateByKey("stueckzahl")
	topic := tpl.ValueTopic(slug, tpl.Main)
	now := time.Now().Truncate(time.Minute)
	set := func(keep string) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, `DELETE FROM energy_values WHERE meter_id IN (SELECT id FROM energy_meters WHERE infrastructure_id = $1::uuid)`, e.infra); err != nil {
			t.Fatal(err)
		}
		// 100 Stück in den Minuten −70 bis −60, danach steht die Maschine
		if _, err := e.pool.Exec(ctx, `INSERT INTO energy_values (meter_id, ts, value)
			SELECT m.id, $2::timestamptz - make_interval(mins => g), CASE WHEN g >= 60 THEN 1000 - 10 * (g - 60) ELSE 1000 END
			FROM energy_meters m, generate_series(0, 70) g WHERE m.infrastructure_id = $1::uuid AND m.formula <> '' AND `+keep, e.infra, now); err != nil {
			t.Fatal(err)
		}
	}
	set("true")
	if v, _, note := e.h.esppdhHour(ctx, dev, topic, now); v == nil || *v != 0 {
		t.Errorf("Zuwachs vor der Stunde zählt mit: %v %q", v, note)
	}
	set("g NOT BETWEEN 10 AND 17") // acht fehlen in der Stunde; mit denen davor wären es genug
	if v, _, note := e.h.esppdhHour(ctx, dev, topic, now); v != nil || note == "" {
		t.Errorf("Lücke in der Stunde: %v %q", v, note)
	}
	set("g <> 60") // ohne Anfangswert keine Aussage
	if v, _, _ := e.h.esppdhHour(ctx, dev, topic, now); v != nil {
		t.Errorf("ohne Anfangswert: %v", *v)
	}
	set("g >= 6") // letzter Wert zu alt
	if v, _, _ := e.h.esppdhHour(ctx, dev, topic, now); v != nil {
		t.Errorf("letzter Wert zu alt: %v", *v)
	}
}

// espTick: Gerät mit Meldung über 10 A und die Läufe der Prüfung.
type espTick struct {
	t               *testing.T
	e               *esppdhEnvT
	id, slug, topic string
}

func (e *esppdhEnvT) newTick(t *testing.T, name string) *espTick {
	t.Helper()
	u := e.wizUser(t)
	f := &espTick{t: t, e: e, slug: name + "-" + e.sfx, topic: "sct013-1/strom"}
	f.id = e.tplCreate(t, "maschine", f.slug, espTplAll)
	if _, err := e.pool.Exec(context.Background(), `UPDATE esppdh_devices SET limit_max = 10, limit_notify = true, limit_notify_by = $2::uuid WHERE id = $1::uuid`, f.id, u.ID); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *espTick) source(val string, at time.Time) fakeTopics {
	return fakeTopics{running: true, vals: []mqttbroker.TopicValue{{Topic: "esppdh/" + f.slug + "/" + f.topic, Payload: val, At: at, Session: 1}, f.e.fwTopic(f.t, f.id, f.slug)}}
}

func (f *espTick) run(val string, at, now time.Time) {
	f.e.h.topicSrc = f.source(val, at)
	f.e.h.esppdhLimitTick(context.Background(), now)
}

func (f *espTick) want(what, state string, msgs int) {
	f.t.Helper()
	var s string
	var n int
	if err := f.e.pool.QueryRow(context.Background(), `SELECT limit_state, (SELECT count(*) FROM chat_messages WHERE body LIKE '%' || $2 || '%außerhalb der Grenzen%')
		FROM esppdh_devices WHERE id = $1::uuid`, f.id, "ESP "+f.slug).Scan(&s, &n); err != nil {
		f.t.Fatal(err)
	}
	if s != state || n != msgs {
		f.t.Errorf("%s: Merker %q, %d Nachrichten – erwartet %q, %d", what, s, n, state, msgs)
	}
}

// Zwei Läufe über denselben Messwert sind keine zwei Messungen: gemeldet wird erst mit einem neueren Wert außerhalb.
func TestESPPDHLimitTickNeedsNewerValue(t *testing.T) {
	e := tplEnv(t)
	f := e.newTick(t, "neuer")
	now := time.Now()
	f.run("11", now, now)
	f.want("erster Wert", "out", 0)
	f.run("11", now, now.Add(time.Minute/4))
	f.want("derselbe Wert noch einmal", "out", 0)
	f.run("11", now.Add(20*time.Second), now.Add(time.Minute/2))
	f.want("neuerer Wert", "sent", 1)
}

// „gesendet“ gilt erst nach gelungenem Versand: Ohne Empfänger und nach einem Fehler kommt die Meldung im
// nächsten Lauf; zwei gleichzeitige Läufe melden nur einmal.
func TestESPPDHLimitTickRemembersOnlySent(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	f := e.newTick(t, "versand")
	now := time.Now()
	next := func() { now = now.Add(time.Minute); f.run("11", now, now) }
	next()
	e.allow[permESPView] = false // niemand darf die Meldung bekommen
	next()
	f.want("ohne Empfänger", "out", 0)
	e.allow[permESPView] = true
	fn := "zz_esp_" + e.sfx
	if _, err := e.pool.Exec(ctx, `CREATE FUNCTION `+fn+`() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NEW.body LIKE '%versand-`+e.sfx+`%' THEN RAISE EXCEPTION 'probe'; END IF; RETURN NEW; END $$`); err != nil {
		t.Fatal(err)
	}
	drop := func() { _, _ = e.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+fn+`() CASCADE`) }
	t.Cleanup(drop)
	if _, err := e.pool.Exec(ctx, `CREATE TRIGGER `+fn+` BEFORE INSERT ON chat_messages FOR EACH ROW EXECUTE FUNCTION `+fn+`()`); err != nil {
		t.Fatal(err)
	}
	next()
	f.want("Versand gescheitert", "out", 0)
	drop()
	now = now.Add(time.Minute)
	e.h.topicSrc = f.source("11", now)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); e.h.esppdhLimitTick(ctx, now) }()
	}
	wg.Wait()
	f.want("gleichzeitige Läufe", "sent", 1)
}

// hourTick: Stückzahl-Gerät mit Meldung ab max, seine letzten 65 Minuten Zähler und der Rohstand am Broker.
func (e *esppdhEnvT) hourTick(t *testing.T, name string, max, perMin float64, now time.Time) *espTick {
	t.Helper()
	u := e.wizUser(t)
	f := &espTick{t: t, e: e, slug: name + "-" + e.sfx, topic: "counter-1/stand"}
	f.id = e.tplCreate(t, "stueckzahl", f.slug, espTplAll)
	tpl, _ := esppdh.TemplateByKey("stueckzahl")
	f.topic = strings.TrimPrefix(tpl.ValueTopic(f.slug, tpl.Main), "esppdh/"+f.slug+"/")
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_devices SET limit_max = $3, limit_notify = true, limit_notify_by = $2::uuid WHERE id = $1::uuid`, f.id, u.ID, max); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO energy_values (meter_id, ts, value) SELECT m.id, $2::timestamptz + make_interval(mins => g), 1000 + $3::float8 * g
		FROM energy_meters m, generate_series(-65, 5) g WHERE m.infrastructure_id = $1::uuid AND m.formula <> ''`, e.infra, now, perMin); err != nil {
		t.Fatal(err)
	}
	return f
}

// Nach einem Umzug liegt die Messstelle noch an der alten Anlage: Ihr Stundenwert gehört nicht zur neuen – weder in der
// Ampel noch als Meldung an deren Leute. Dasselbe gilt für ein neues Gerät mit der Kennung eines gelöschten.
func TestESPPDHHourOnlyOwnAsset(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Minute)
	f := e.hourTick(t, "stumzug", 50, 2, now)
	light := func(id string) esppdhLight {
		t.Helper()
		d, err := e.h.esppdhLoad(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		e.h.topicSrc = f.source("1000", now)
		return e.h.esppdhLights(ctx, []esppdhDevice{d}, now)[id]
	}
	if l := light(f.id); l.Key != "out" {
		t.Fatalf("an der eigenen Anlage: %+v", l)
	}
	var other string
	if err := e.pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "ESP-Umzug "+e.sfx).Scan(&other); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = e.pool.Exec(c, `DELETE FROM esppdh_devices WHERE infrastructure_id = $1::uuid`, other)
		_, _ = e.pool.Exec(c, `DELETE FROM infrastructure WHERE id = $1::uuid`, other)
	})
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_devices SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, f.id, other); err != nil {
		t.Fatal(err)
	}
	if l := light(f.id); l.Key != "unchecked" || l.Checked || !strings.Contains(l.Hint, "anderen Anlage") {
		t.Errorf("nach dem Umzug: %+v", l)
	}
	for i := range 3 {
		at := now.Add(time.Duration(i) * time.Minute)
		f.run("1000", at, at)
	}
	f.want("nach dem Umzug", "", 0)

	// Gerät gelöscht, gleiche Kennung an der anderen Anlage neu – ohne das Recht auf Zuordnungen
	if _, err := e.pool.Exec(ctx, `DELETE FROM esppdh_devices WHERE id = $1::uuid`, f.id); err != nil {
		t.Fatal(err)
	}
	d, tpl := e.tplDevice(t, "stueckzahl", f.slug)
	d.InfraID, d.Tpl.Max = other, f64(50)
	id, _, err := e.h.esppdhCreateTpl(ctx, d, tpl, esppdhGrants{}, "mqtt-kennwort-test-1234", "ap-kennwort-test-1234", esppdhUser.ID, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	if l := light(id); l.Key != "unchecked" || l.Checked || l.Hint == "" {
		t.Errorf("gleiche Kennung an anderer Anlage: %+v", l)
	}
}

// Verglichen wird ungerundet; Rechenreste der Gleitkommazahlen zählen nicht als Überschreitung.
func TestESPPDHHourComparesUnrounded(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Minute)
	f := e.hourTick(t, "genau", 120, 2.000005, now)
	light := func(max float64) esppdhLight {
		t.Helper()
		d, err := e.h.esppdhLoad(ctx, f.id)
		if err != nil {
			t.Fatal(err)
		}
		d.Tpl.Max = &max
		e.h.topicSrc = f.source("1000", now)
		return e.h.esppdhLights(ctx, []esppdhDevice{d}, now)[f.id]
	}
	if l := light(120); l.Key != "out" || !strings.HasPrefix(l.Hint, "120 ") {
		t.Errorf("120,0003 über 120: %+v", l)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE energy_values v SET value = CASE WHEN v.ts = $2 THEN 1000.3 ELSE 1000.2 END FROM energy_meters m
		WHERE m.id = v.meter_id AND m.infrastructure_id = $1::uuid`, e.infra, now); err != nil {
		t.Fatal(err)
	}
	if l := light(0.1); l.Key != "ok" { // 1000.3 - 1000.2 = 0.09999999999991 bzw. über 0,1
		t.Errorf("genau an der Grenze: %+v", l)
	}
}

// Ein Lauf, der noch mit altem Stand rechnet, meldet nichts Überholtes: Wurden inzwischen die Grenzen geändert, das
// Gerät umgezogen oder schon gemeldet, bleibt der Merker unberührt.
func TestESPPDHLimitSendNeedsReadState(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	f := e.newTick(t, "stand")
	now := time.Now()
	f.run("11", now, now)
	f.want("erster Wert", "out", 0)
	old, err := e.h.esppdhLoad(ctx, f.id)
	if err != nil {
		t.Fatal(err)
	}
	var other string
	if err := e.pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "ESP-Stand "+e.sfx).Scan(&other); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = e.pool.Exec(c, `DELETE FROM esppdh_devices WHERE id = $1::uuid`, f.id)
		_, _ = e.pool.Exec(c, `DELETE FROM infrastructure WHERE id = $1::uuid`, other)
	})
	later := now.Add(time.Minute)
	e.h.topicSrc = f.source("12", later)
	l := e.h.esppdhLights(ctx, []esppdhDevice{old}, later)[f.id]
	for what, set := range map[string][2]string{
		"obere Grenze geändert":  {`limit_max = 100`, `limit_max = 10`},
		"untere Grenze gesetzt":  {`limit_min = 1`, `limit_min = NULL`},
		"neuer erster Wert":      {`limit_out_at = limit_out_at + interval '1 second'`, `limit_out_at = limit_out_at - interval '1 second'`},
		"eben schon gemeldet":    {`limit_sent_at = now()`, `limit_sent_at = NULL`},
		"umgezogen":              {`infrastructure_id = '` + other + `'`, `infrastructure_id = '` + e.infra + `'`},
		"andere Person schaltet": {`limit_notify_by = NULL`, `limit_notify_by = '` + old.Tpl.NotifyBy + `'`},
	} {
		if _, err := e.pool.Exec(ctx, `UPDATE esppdh_devices SET `+set[0]+` WHERE id = $1::uuid`, f.id); err != nil {
			t.Fatal(err)
		}
		if err := e.h.esppdhLimitSend(ctx, old, l, later); err != nil {
			t.Fatal(err)
		}
		f.want(what, "out", 0)
		if _, err := e.pool.Exec(ctx, `UPDATE esppdh_devices SET limit_state = 'out', `+set[1]+` WHERE id = $1::uuid`, f.id); err != nil {
			t.Fatal(err)
		}
		_, _ = e.pool.Exec(ctx, `DELETE FROM chat_messages WHERE body LIKE '%' || $1 || '%'`, f.slug)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_devices SET limit_sent_at = NULL WHERE id = $1::uuid`, f.id); err != nil {
		t.Fatal(err)
	}
	if err := e.h.esppdhLimitSend(ctx, old, l, later); err != nil {
		t.Fatal(err)
	}
	f.want("unveränderter Stand", "sent", 1)
}

// Die Meldung kommt mit einer einzigen Verbindung aus: Solange die Gerätezeile gesperrt ist, holt sie keine zweite.
func TestESPPDHLimitSendOneConnection(t *testing.T) {
	e := tplEnv(t)
	f := e.newTick(t, "eine")
	now := time.Now()
	f.run("11", now, now)
	cfg := e.pool.Config()
	cfg.MaxConns = 1
	one, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(one.Close)
	db, us := e.h.db, e.h.users
	e.h.db, e.h.users = one, users.NewService(users.NewRepository(one), "test-secret", 1)
	defer func() { e.h.db, e.h.users = db, us }()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	now = now.Add(time.Minute)
	e.h.topicSrc = f.source("11", now)
	e.h.esppdhLimitTick(ctx, now)
	if ctx.Err() != nil {
		t.Error("die Meldung wartet auf eine zweite Verbindung")
	}
	f.want("eine Verbindung", "sent", 1)
}

// Scheitert die Nachricht an eine Person, bekommt sie die andere trotzdem – und genau einmal.
func TestESPPDHLimitSendOneRecipientFails(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	f := e.newTick(t, "teil")
	var second string
	if err := e.pool.QueryRow(ctx, `INSERT INTO users (username, email, first_name, last_name, password_hash, role, active)
		VALUES ($1::text, $1::text || '@example.invalid', 'Zora', 'Zweite', 'x', 'admin', true) RETURNING id::text`, "espteil"+e.sfx).Scan(&second); err != nil {
		t.Fatal(err)
	}
	fn := "zz_esp_" + e.sfx
	t.Cleanup(func() {
		c := context.Background()
		_, _ = e.pool.Exec(c, `DROP FUNCTION IF EXISTS `+fn+`() CASCADE`)
		_, _ = e.pool.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, second)
	})
	if _, err := e.pool.Exec(ctx, `UPDATE infrastructure SET responsible_to = $2::uuid WHERE id = $1::uuid`, e.infra, second); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `CREATE FUNCTION `+fn+`() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NEW.user_id = '`+second+`' THEN RAISE EXCEPTION 'probe'; END IF; RETURN NEW; END $$`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `CREATE TRIGGER `+fn+` BEFORE INSERT ON chat_members FOR EACH ROW EXECUTE FUNCTION `+fn+`()`); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	f.run("11", now, now)
	now = now.Add(time.Minute)
	f.run("11", now, now)
	f.want("eine Person nicht erreichbar", "sent", 1)
}

// Wer Geräte nur bearbeitet, erfährt auch nichts, was aus dem Messwert folgt: weder „außerhalb“ oder „läuft“ noch die
// Reihenfolge im Widget. Den plausiblen Wert bestätigt nur, wer ihn sieht.
func TestESPPDHLightNeedsValuesRight(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	f := e.newTick(t, "sicht")
	u := &users.User{FirstName: "Emil", LastName: "Editor", Role: "admin"}
	if err := e.pool.QueryRow(ctx, `SELECT id::text FROM users WHERE username = $1`, "espwiz"+e.sfx).Scan(&u.ID); err != nil {
		t.Fatal(err)
	}
	other := e.tplCreate(t, "maschine", "sichtok-"+e.sfx, espTplAll)
	e.h.rbac = rbac.NewService(rbac.NewRepository(e.pool))
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_devices SET name = CASE WHEN id = $1::uuid THEN 'ZZ außen' ELSE 'AA innen' END WHERE id IN ($1::uuid, $2::uuid)`, f.id, other); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	src := f.source("77.125", now)
	src.vals = append(src.vals, mqttbroker.TopicValue{Topic: "esppdh/sichtok-" + e.sfx + "/" + f.topic, Payload: "66.5", At: now, Session: 1}, e.fwTopic(t, other, "sichtok-"+e.sfx))
	e.h.topicSrc = src
	page := func() string { // ungültige Grenzen: die Seite kommt mit Meldung zurück, auch ohne „ansehen“
		w := esppdhDo(e.h.EsppdhLimitsWeb, "POST", "/x", f.id, u, url.Values{"limit_max": {"quatsch"}})
		if w.Code != http.StatusOK {
			t.Fatalf("Seite: %d", w.Code)
		}
		return w.Body.String()
	}
	widget := func() []listItem {
		t.Helper()
		v, err := loadListESPPDH(e.h, context.WithValue(ctx, "user", u), u.ID, WidgetInstance{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		var out []listItem
		for _, it := range v.([]listItem) {
			if it.Title == "ZZ außen" || it.Title == "AA innen" {
				out = append(out, it)
			}
		}
		return out
	}
	if b := page(); !strings.Contains(b, "77,125") || !strings.Contains(b, `data-light="out"`) || !strings.Contains(b, "Der Wert ist plausibel") {
		t.Fatal("mit Recht fehlt die Ampel")
	}
	if l := widget(); len(l) != 2 || l[0].Title != "ZZ außen" || !strings.Contains(l[0].Sub, "77,125") {
		t.Fatalf("Widget mit Recht: %+v", l)
	}
	e.allow[permESPView] = false
	b := page()
	for _, bad := range []string{"77,125", "77.125", `data-light="out"`, `data-light="ok"`, "Der Wert ist plausibel</button>", "/values\""} {
		if strings.Contains(b, bad) {
			t.Errorf("ohne Werterecht steht %q auf der Seite", bad)
		}
	}
	if !strings.Contains(b, "Recht auf die Messwerte") {
		t.Error("die Karte nennt das fehlende Recht nicht")
	}
	l := widget()
	if len(l) != 2 || l[0].Title != "AA innen" || l[0].Badge != l[1].Badge || strings.Contains(l[0].Sub+l[1].Sub, "7,125") {
		t.Errorf("Widget ohne Werterecht: %+v", l)
	}
	if w := esppdhDo(e.h.EsppdhCheckedWeb, "POST", "/x", f.id, u, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Recht auf die Messwerte") {
		t.Errorf("plausibel ohne Werterecht: %d", w.Code)
	}
	if d, _ := e.h.esppdhLoad(ctx, f.id); d.Tpl.CheckedAt != nil {
		t.Error("ohne Werterecht bestätigt")
	}
	e.allow[permESPValues] = true
	if b := page(); !strings.Contains(b, "77,125") || !strings.Contains(b, `data-light="out"`) {
		t.Error("esppdh.values reicht für die Ampel nicht")
	}
}

// Kleine Grenzen und Schwellen bleiben beim Anzeigen und erneuten Speichern, wie sie eingegeben wurden.
func TestESPPDHLimitsKeepPrecision(t *testing.T) {
	for _, v := range []float64{0.0004, 1.234567, -0.5, 1500, 999999999, 0.1} {
		f := esppdhLimitFormOf(esppdhDevice{Tpl: esppdhTpl{Min: f64(v)}}, esppdh.Template{})
		if lo, _, msgs := f.limits(); len(msgs) > 0 || lo == nil || *lo != v {
			t.Errorf("%v wird als %q angezeigt und kommt als %v zurück (%v)", v, f.Min, lo, msgs)
		}
	}
	tpl, _ := esppdh.TemplateByKey("maschine")
	if s := esppdhLimitText(esppdhDevice{Tpl: esppdhTpl{Max: f64(0.0004)}}, tpl); s != "höchstens 0,0004 A" {
		t.Errorf("Text der Grenze: %q", s)
	}
	if s := esppdhThresholdFormula(1.2345); s != "WENN(STROM >= 1,2345; 1; 0)" {
		t.Errorf("Formel der Schwelle: %q", s)
	}
}

// Direkter Aufruf ohne die Schritte davor: ohne bestätigten Hinweis auf elektrische Gefahr legt keine Vorlage etwas an.
func TestESPPDHWizardCreateNeedsDanger(t *testing.T) {
	e := tplEnv(t)
	u := e.wizUser(t)
	list, err := esppdh.Templates()
	if err != nil {
		t.Fatal(err)
	}
	for _, tpl := range list {
		for _, danger := range [][]string{nil, {""}, {"on"}, {tpl.Key}, {tpl.Key + "-999"}} {
			extra := url.Values{"a_pulses": {"1000"}}
			if danger != nil {
				extra["danger"] = danger
			}
			w := esppdhDo(e.h.EsppdhWizardPage, "POST", esppdhWizardURL, "", u, e.wizForm(tpl.Key, "create", extra))
			b := w.Body.String()
			if w.Code != http.StatusOK || !strings.Contains(b, "Hinweis auf elektrische Gefahr bestätigen") || strings.Contains(b, `class="espt-wire"`) {
				t.Errorf("%s mit danger=%v: %d, Location %q", tpl.Key, danger, w.Code, w.Header().Get("Location"))
			}
		}
	}
	if n := e.tplCounts(t); n != [4]int{} {
		t.Errorf("ohne Bestätigung angelegt: %v", n)
	}
}

// Ohne Skript lässt sich nach dem Wechsel von WLAN auf Kabel die passende Platine wählen: Das HTML sperrt nichts,
// der Grund nennt den Anschluss, und der Server lehnt eine falsche Wahl ab.
func TestESPPDHWizardBoardsWithoutScript(t *testing.T) {
	e := tplEnv(t)
	u := e.wizUser(t)
	b := esppdhDo(e.h.EsppdhWizardPage, "POST", esppdhWizardURL, "", u, e.wizForm("maschine", "2", nil)).Body.String()
	boards := regexp.MustCompile(`<input type="radio" name="board_key"[^>]*>`).FindAllString(b, -1)
	if len(boards) < 5 {
		t.Fatalf("Platinen: %d", len(boards))
	}
	for _, in := range boards {
		if strings.Contains(in, "disabled") {
			t.Errorf("ohne Skript gesperrt: %s", in)
		}
	}
	if !strings.Contains(b, "Nicht mit Kabel: Diese Platine hat keinen Netzwerkanschluss") {
		t.Error("Grund nennt den Anschluss nicht")
	}
	w := esppdhDo(e.h.EsppdhWizardPage, "POST", esppdhWizardURL, "", u, e.wizForm("maschine", "3", url.Values{"net": {"wired"}}))
	if !strings.Contains(w.Body.String(), "keinen Netzwerkanschluss (Kabel)") || strings.Contains(w.Body.String(), "– Angaben</span>") {
		t.Error("Server nimmt eine Platine ohne Netzwerkanschluss mit Kabel an")
	}
}

// S0-Zähler mit unterer Grenze: Fällt die Last auf 0 W, kommt die Meldung im zweiten Lauf – das Gerät sendet die 0
// weiter alle 10 s. Ein totes Gerät meldet keine Grenze, eine kleine Last flackert nicht.
func TestESPPDHLimitTickPowerFallsToZero(t *testing.T) {
	e := tplEnv(t)
	ctx := context.Background()
	u := e.wizUser(t)
	f := &espTick{t: t, e: e, slug: "last-" + e.sfx, topic: "s0-1/leistung"}
	f.id = e.tplCreate(t, "zaehler", f.slug, espTplAll)
	if _, err := e.pool.Exec(ctx, `UPDATE esppdh_devices SET limit_min = 50, limit_notify = true, limit_notify_by = $2::uuid WHERE id = $1::uuid`, f.id, u.ID); err != nil {
		t.Fatal(err)
	}
	light := func(now time.Time) string {
		d, err := e.h.esppdhLoad(ctx, f.id)
		if err != nil {
			t.Fatal(err)
		}
		return e.h.esppdhLights(ctx, []esppdhDevice{d}, now)[d.ID].Key
	}
	now := time.Now()
	for range 3 { // kleine Last, derselbe Wert alle 10 s wiederholt
		f.run("60", now.Add(-9*time.Second), now)
		f.want("kleine Last", "", 0)
		if k := light(now); k != "ok" {
			t.Errorf("kleine Last: Ampel %q", k)
		}
		now = now.Add(time.Minute)
	}
	dead := now
	f.run("0", dead, now)
	f.want("0 W, erster Lauf", "out", 0)
	now = now.Add(time.Minute)
	f.run("0", dead, now)
	f.want("Gerät tot", "out", 0)
	if k := light(now); k != "silent" {
		t.Errorf("Gerät tot: Ampel %q", k)
	}
	now = now.Add(time.Minute)
	f.run("0", now.Add(-5*time.Second), now)
	f.want("0 W, wieder gemeldet", "sent", 1)
}

// Schaltet eine zweite Person die Meldung nicht selbst ein, sagt die Seite ihr, wer sie bekommt – nie „an dich“.
func TestESPPDHLimitCardNamesRecipients(t *testing.T) {
	e := tplEnv(t)
	u := e.wizUser(t)
	id := e.tplCreate(t, "maschine", "wer-"+e.sfx, espTplAll)
	page := func(v *users.User) string {
		return esppdhDo(e.h.EsppdhDevicePage, "GET", "/import/esppdh/"+id, id, v, nil).Body.String()
	}
	if b := page(u); !strings.Contains(b, "und an dich") {
		t.Error("Meldung aus: wer sie einschaltet, bekommt sie – das fehlt")
	}
	if _, err := e.pool.Exec(context.Background(), `UPDATE esppdh_devices SET limit_max = 10, limit_notify = true, limit_notify_by = $2::uuid WHERE id = $1::uuid`, id, u.ID); err != nil {
		t.Fatal(err)
	}
	if b := page(u); !strings.Contains(b, "und an dich") || !strings.Contains(b, "Bekommt gerade: Vera Vorlage.") {
		t.Error("eigene Meldung: Empfänger fehlt")
	}
	u2 := &users.User{FirstName: "Zora", LastName: "Zweite", Role: "admin"}
	if err := e.pool.QueryRow(context.Background(), `INSERT INTO users (username, email, first_name, last_name, password_hash, role, active, ui_frame)
		VALUES ($1::text, $1::text || '@example.invalid', 'Zora', 'Zweite', 'x', 'admin', true, 'new') RETURNING id::text`, "espzwei"+e.sfx).Scan(&u2.ID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1::uuid`, u2.ID) })
	b := page(u2)
	if strings.Contains(b, "und an dich") || !strings.Contains(b, "und an Vera Vorlage") || !strings.Contains(b, "Bekommt gerade: Vera Vorlage.") {
		t.Error("zweite Person: Die Seite sagt nicht, wer die Meldung bekommt")
	}
}

// Bürde außerhalb des sinnvollen Bereichs: ein Hinweis in „Prüfen“, keine Sperre.
func TestESPPDHWizardBurdenHint(t *testing.T) {
	e := tplEnv(t)
	u := e.wizUser(t)
	for burden, want := range map[string]string{"20": "", "40": "nur bis etwa 50 A", "2": "kleine Ströme"} {
		w := esppdhDo(e.h.EsppdhWizardPage, "POST", esppdhWizardURL, "", u, e.wizForm("maschine", "4", url.Values{"a_clamp": {"100A/50mA"}, "a_burden": {burden}}))
		b := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(b, "Das wird angelegt") || strings.Contains(b, "espt-hint") != (want != "") || !strings.Contains(b, want) {
			t.Errorf("Bürde %s: %d, Hinweis %v", burden, w.Code, strings.Contains(b, "espt-hint"))
		}
	}
}

// Neue Vorlagen: Einheit der Grenzen folgt der Angabe, das passende Anschlussbild kommt nach der Bestätigung.
func TestESPPDHWizardSensors(t *testing.T) {
	e := tplEnv(t)
	u := e.wizUser(t)
	page := func(key string, extra url.Values) string {
		return esppdhDo(e.h.EsppdhWizardPage, "POST", esppdhWizardURL, "", u, e.wizForm(key, "4", extra)).Body.String()
	}
	b := page("druck", url.Values{"danger": {"druck-1"}, "a_unit": {"m³"}, "a_low": {"-1"}, "a_high": {"9"}, "limit_max": {"8"}})
	for _, want := range []string{"höchstens 8 m³", "Schottky-Diode", "GPIO22", "Messwiderstand", "Geber 4 bis 20 Milliampere anschließen"} {
		if !strings.Contains(b, want) {
			t.Errorf("Druck ohne %q", want)
		}
	}
	if b := page("druck", url.Values{"a_unit": {"bar"}, "a_low": {"5"}, "a_high": {"5"}}); !strings.Contains(b, "müssen verschieden sein") || strings.Contains(b, `id="espt-danger"`) {
		t.Error("Messbereich ohne Breite angenommen")
	}
	b = page("raumklima", url.Values{"danger": {"raumklima-1"}, "a_sensor": {"BME280"}, "a_address_bme": {"0x77"}, "a_address_sht": {"0x45"}})
	for _, want := range []string{"Luftdruck", "Sensorplatine BME280", "<dt>Adresse BME280</dt><dd>0x77</dd>"} {
		if !strings.Contains(b, want) {
			t.Errorf("Raumklima ohne %q", want)
		}
	}
	if strings.Contains(b, "<dt>Adresse SHT3x</dt>") || strings.Contains(b, "Sensorplatine SHT3x (") {
		t.Error("Angaben des anderen Sensortyps stehen in der Übersicht")
	}
	if b := page("temperatur", url.Values{"danger": {"temperatur-1"}}); !strings.Contains(b, "Temperaturfühler DS18B20 anschließen") {
		t.Error("Temperatur ohne Anschlussbild")
	}
}
