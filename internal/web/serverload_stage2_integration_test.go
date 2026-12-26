//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'ServerLoad' ./internal/web/

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/core/cache"
	"pdh/internal/core/cache/cachetest"
	"pdh/internal/core/users"
)

// loadAgent: gestellter Update-Agent; antwortet je Weg, merkt sich die Rümpfe.
type loadAgent struct {
	mu    sync.Mutex
	reply map[string]string // "GET /v1/…" → JSON; fehlt der Weg: 404 (alter Agent)
	sent  []map[string]any
}

func (a *loadAgent) start(t *testing.T, h *Handler) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if r.Method == http.MethodPost {
			var m map[string]any
			_ = json.NewDecoder(r.Body).Decode(&m)
			a.sent = append(a.sent, m)
		}
		body, ok := a.reply[r.Method+" "+r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	h.updateAgentURL, h.updateAgentToken = srv.URL, "agent-token"
}

func (a *loadAgent) set(route, body string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if body == "" {
		delete(a.reply, route)
		return
	}
	a.reply[route] = body
}

func loadGetPage(h *Handler, u *users.User, path string) (int, string) {
	w := httptest.NewRecorder()
	h.ServerLoadPage(w, withUser(httptest.NewRequest(http.MethodGet, path, nil), u))
	return w.Code, w.Body.String()
}

func loadWant(t *testing.T, body string, want ...string) {
	t.Helper()
	for _, x := range want {
		if !strings.Contains(body, x) {
			t.Errorf("Seite ohne %q", x)
		}
	}
}

func TestServerLoadCacheSectionAndTune(t *testing.T) {
	e, h := loadEnv(t)
	t.Setenv("PDH_NEXTCLOUD_BASEURL", "")
	docker := esppdhDockerHook
	esppdhDockerHook = func() bool { return false }
	clear := func() {
		cache.Default().Configure(cache.Config{})
		cacheApplied.Lock()
		cacheApplied.key = ""
		cacheApplied.Unlock()
		e.exec(`DELETE FROM app_settings WHERE key = $1`, cacheSetConfig)
	}
	clear()
	t.Cleanup(func() { esppdhDockerHook = docker; clear() })
	admin := &users.User{ID: e.user("zs", "admin", false), Role: "admin", FirstName: "Erika", LastName: "Muster", Active: true}
	manager := &users.User{ID: e.user("zsm", "worker", false), Role: "worker", Active: true}
	e.grant(manager.ID, permLoadView, "", true)
	e.grant(manager.ID, permLoadManage, "", true)
	e.warm()
	h.loadSetSelf(loadSingleNode)
	agent := &loadAgent{reply: map[string]string{}}
	agent.start(t, h)
	const path = "/admin/auslastung/zwischenspeicher"

	// ausgeschaltet: nichts gemessen
	_, body := loadGetPage(h, admin, path)
	loadWant(t, body, "nicht eingeschaltet")
	now := time.Now().UTC().Truncate(time.Minute)
	e.must(h.loadStoreCache(e.ctx, loadSingleNode, now))
	if n := e.count(`SELECT count(*) FROM server_load_minute WHERE metric LIKE 'cache.%'`); n != 0 {
		t.Fatalf("ausgeschaltet gemessen: %d", n)
	}

	// eingeschaltet (gestellter Valkey), eingestellt als lokaler Dienst
	f := cachetest.New(t)
	enc, err := encryptSecret(h.cacheKey(), "abcdefghijklmnopqrstuvwxyz123456")
	e.must(err)
	e.setting(cacheSetConfig, `{"mode":"local","password_enc":"`+enc+`","bind":"`+cacheBind(cacheModeLocal, "", "")+`"}`)
	cache.Default().Configure(cache.Config{Enabled: true, Addr: f.Addr(), AllowLoopback: true, Instance: "0123456789abcdef", Budget: time.Second})
	for i := range 2 {
		e.must(h.loadStoreCache(e.ctx, loadSingleNode, now.Add(time.Duration(i-2)*time.Minute)))
	}
	if n := e.count(`SELECT count(*) FROM server_load_minute WHERE node = 'lokal' AND metric = 'cache.used_pct'`); n != 2 {
		t.Fatalf("Verlauf: %d", n)
	}
	agent.set("GET /v1/valkey/tuning", `{"ok":true,"installed":true,"maxmemory_mb":64,"policy":"allkeys-lru","service_max_mb":128,"min_mb":16,"limit_mb":1000,
		"revert":{"maxmemory_mb":32,"policy":"allkeys-lru"},"history":[{"at":"2026-12-20T10:00:00Z","by":"Max","from":{"maxmemory_mb":32,"policy":"allkeys-lru"},"to":{"maxmemory_mb":64,"policy":"allkeys-lru"}}]}`)
	_, body = loadGetPage(h, admin, path)
	loadWant(t, body, "legt im Zwischenspeicher bisher nichts ab", "1,0 MB / 64,0 MB", "Optimierung", `name="maxmemory_mb" min="16" max="1000"`, "Zurücksetzen auf 32 MB", "Sicherheitsregel", "Verlauf der Änderungen", "<polyline")
	// Widget: zusätzliche Ampel – der letzte Messpunkt, nicht das Mittel des Zeitabschnitts
	e.exec(`UPDATE server_load_minute SET value = 90 WHERE node = 'lokal' AND metric = 'cache.used_pct' AND at = $1`, now.Add(-2*time.Minute))
	lights, err := h.loadWidgetExtra(e.ctx, loadSingleNode, loadRange{Span: 24 * time.Hour, Bucket: 30 * time.Minute}, time.Now(), nil)
	e.must(err)
	if len(lights) != 1 || lights[0].Label != "Zwischenspeicher" || lights[0].Value != "2 %" {
		t.Fatalf("%+v", lights)
	}
	// Ansehen allein zeigt keine Optimierung; Verwalten ohne Server-Einstellungen darf nicht ändern
	_, body = loadGetPage(h, manager, path)
	loadWant(t, body, "Zum Ändern brauchst du zusätzlich")
	if strings.Contains(body, `name="maxmemory_mb"`) {
		t.Error("Formular ohne Recht")
	}

	post := func(u *users.User, form url.Values) (int, string) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		h.ServerLoadCacheTune(w, withUser(r, u))
		return w.Code, w.Body.String()
	}
	form := url.Values{"maxmemory_mb": {"64"}, "policy": {"allkeys-lru"}}
	if code, _ := post(manager, form); code != http.StatusForbidden || len(agent.sent) != 0 {
		t.Fatalf("ohne Server-Einstellungen: %d %v", code, agent.sent)
	}
	for _, bad := range []url.Values{{"maxmemory_mb": {"8"}, "policy": {"allkeys-lru"}}, {"maxmemory_mb": {"64"}, "policy": {"x\nrequirepass"}}, {"maxmemory_mb": {"viel"}, "policy": {"allkeys-lru"}}} {
		if code, body := post(admin, bad); code != http.StatusOK || !strings.Contains(body, "Bitte eine Speichergrenze") || len(agent.sent) != 0 {
			t.Fatalf("%v: %d", bad, code)
		}
	}
	// alter Agent: kennt den Weg nicht
	if _, body := post(admin, form); !strings.Contains(body, "Update-Agenten aktualisieren") {
		t.Fatal("alter Agent ohne Hinweis")
	}
	agent.sent = nil
	agent.set("POST /v1/valkey/tuning", `{"ok":true,"installed":true,"maxmemory_mb":64,"policy":"allkeys-lru"}`)
	cacheReloadKeep := func() { cacheApplied.Lock(); cacheApplied.key = ""; cacheApplied.Unlock() }
	cacheReloadKeep()
	if code, _ := post(admin, form); code != http.StatusSeeOther {
		t.Fatalf("Ändern: %d", code)
	}
	if len(agent.sent) != 1 || agent.sent[0]["maxmemory_mb"] != float64(64) || agent.sent[0]["policy"] != "allkeys-lru" || agent.sent[0]["by"] != "Erika Muster" || agent.sent[0]["password"] != "abcdefghijklmnopqrstuvwxyz123456" {
		t.Fatalf("an den Agenten: %v", agent.sent)
	}
	agent.sent = nil
	post(admin, url.Values{"revert": {"1"}})
	if len(agent.sent) != 1 || agent.sent[0]["revert"] != true {
		t.Fatalf("Zurücksetzen: %v", agent.sent)
	}
	agent.set("POST /v1/valkey/tuning", `{"ok":false,"error":"Der alte Stand ist wiederhergestellt."}`)
	if _, body := post(admin, form); !strings.Contains(body, "Der alte Stand ist wiederhergestellt") {
		t.Fatal("Fehler des Agenten nicht gezeigt")
	}
}

func TestServerLoadNextcloudSection(t *testing.T) {
	e, h := loadEnv(t)
	t.Setenv("PDH_NEXTCLOUD_BASEURL", "")
	admin := &users.User{ID: e.user("ncs", "admin", false), Role: "admin", Active: true}
	worker := &users.User{ID: e.user("ncw", "worker", false), Role: "worker", Active: true}
	e.warm()
	h.loadSetSelf(loadSingleNode)
	const path = "/admin/auslastung/nextcloud"
	if code, _ := loadGetPage(h, worker, path); code != http.StatusForbidden {
		t.Fatalf("Werker: %d", code)
	}
	_, body := loadGetPage(h, admin, path)
	loadWant(t, body, "keine Nextcloud angebunden")
	h.loadNCRun(e.ctx, time.Now())
	if n := e.count(`SELECT count(*) FROM server_load_minute WHERE node LIKE 'nc%'`); n != 0 {
		t.Fatalf("ohne Nextcloud gemessen: %d", n)
	}

	nc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ocs":{"data":{"nextcloud":{"system":{"version":"30.0.4.1","freespace":5000}},"activeUsers":{"last5minutes":1,"last1hour":4,"last24hours":7}}}}`))
	}))
	defer nc.Close()
	t.Setenv("PDH_NEXTCLOUD_BASEURL", nc.URL)
	t.Setenv("PDH_NEXTCLOUD_USERNAME", "pdhNCadmin")
	t.Setenv("PDH_NEXTCLOUD_PASSWORD", "streng-geheim-123")
	agent := &loadAgent{reply: map[string]string{}}
	agent.start(t, h)

	// alter Update-Agent
	_, body = loadGetPage(h, admin, path)
	loadWant(t, body, "30.0.4.1", "Update-Agenten aktualisieren")

	agent.set("GET /v1/nextcloud/load", `{"ok":true,"local":true,"version":"30.0.4.1","hosts":["127.0.0.1"],"lastcron":`+strconv.FormatInt(time.Now().Add(-3*time.Minute).Unix(), 10)+`,"cron_mode":"cron","free_bytes":10737418240,"data_bytes":2147483648,"data_at":"2026-12-26T02:00:00Z"}`)
	h.srvLoad.nc.snap = loadNCSnapshot{}
	now := time.Now().UTC().Truncate(time.Minute)
	h.loadNCRun(e.ctx, now)
	if n := e.count(`SELECT count(*) FROM server_load_minute WHERE node LIKE 'nc%'`); n != 4 {
		t.Fatalf("Werte der Nextcloud: %d", n)
	}
	// kein zweiter „Server“ in der Auswahl
	if n := e.count(`SELECT count(*) FROM server_load_node WHERE node LIKE 'nc%'`); n != 0 {
		t.Fatal("Nextcloud als Server angelegt")
	}
	_, body = loadGetPage(h, admin, path)
	loadWant(t, body, "2,0 GB", "10,0 GB", "vor 3 min", "<polyline")
	for _, secret := range []string{"streng-geheim-123", "agent-token"} {
		if strings.Contains(body, secret) {
			t.Errorf("Seite zeigt %q", secret)
		}
	}
	lights, err := h.loadWidgetExtra(e.ctx, loadSingleNode, loadRange{Span: 24 * time.Hour, Bucket: 30 * time.Minute}, time.Now(), nil)
	e.must(err)
	if len(lights) != 1 || lights[0].Label != "Nextcloud" || lights[0].Level != "ok" {
		t.Fatalf("%+v", lights)
	}
	// eine andere Nextcloud auf diesem Server: getrennt und beschriftet
	agent.set("GET /v1/nextcloud/load", `{"ok":true,"local":true,"version":"29.0.0.1","hosts":["127.0.0.1"],"free_bytes":0}`)
	h.srvLoad.nc.snap = loadNCSnapshot{}
	_, body = loadGetPage(h, admin, path)
	loadWant(t, body, "nicht nachweislich die angebundene", "Nextcloud auf diesem Server", "Angebundene Nextcloud")
	// Datenbank: Vorschläge nur mit Verwalten
	_, body = loadGetPage(h, admin, "/admin/auslastung/datenbank")
	loadWant(t, body, "Das PDH ändert an der Datenbank nichts", "Optimierung")
}
