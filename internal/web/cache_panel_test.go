package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/cache"
	"pdh/internal/core/users"
)

// Karte „Zwischenspeicher“ (cache_valkey.go): Rechte, Spiegel, Docker, Zustände. Ohne Datenbank (die Handler,
// die in app_settings schreiben, brauchen eine – siehe die Integrationsläufe am Testverbund).

func TestCacheRoutesNeedServerConfig(t *testing.T) {
	esppdhTestEnv(t, false)
	srv, ag := esppdhFakeAgent(t, esppdhRunning, esppdhIdle)
	for _, c := range []struct {
		name string
		perm bool
		role users.Role
	}{{"ohne Recht", false, users.RoleAdmin}, {"Recht, aber kein Administrator", true, users.RoleManager}} {
		h := esppdhHandler(t, c.perm, srv.URL)
		for _, rt := range []struct {
			method, path string
			fn           http.HandlerFunc
		}{
			{http.MethodGet, "/admin/server-config/cache", h.CachePanelWeb},
			{http.MethodPost, "/admin/server-config/cache/mode", h.CacheModeWeb},
			{http.MethodPost, "/admin/server-config/cache/install", h.CacheInstallWeb},
			{http.MethodPost, "/admin/server-config/cache/test", h.CacheTestWeb},
			{http.MethodPost, "/admin/server-config/cache/flush", h.CacheFlushWeb},
			{http.MethodPost, "/admin/server-config/cache/remove", h.CacheRemoveWeb},
		} {
			w := httptest.NewRecorder()
			rt.fn(w, esppdhReq(rt.method, rt.path, c.role, url.Values{"mode": {"local"}}))
			if w.Code != http.StatusForbidden {
				t.Errorf("%s %s %s: Status %d", c.name, rt.method, rt.path, w.Code)
			}
		}
	}
	if calls := ag.log(); len(calls) != 0 {
		t.Errorf("Agent ohne Recht gefragt: %v", calls)
	}
}

// Am Spiegel: Ein- und Ausschalten gesperrt (schreibt in die Datenbank), Installieren geht (jeder Server hat seinen Valkey).
func TestCacheModeBlockedOnMirror(t *testing.T) {
	esppdhTestEnv(t, false)
	srv, ag := esppdhFakeAgent(t, esppdhRunning, esppdhRunning)
	h := esppdhHandler(t, true, srv.URL)
	h.SetMirror(MirrorInfo{On: true})
	w := httptest.NewRecorder()
	h.CacheModeWeb(w, esppdhReq(http.MethodPost, "/admin/server-config/cache/mode", users.RoleAdmin, url.Values{"mode": {"external"}, "addr": {"x:1"}}))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), mirrorReadOnlyMsg) {
		t.Errorf("Modus am Spiegel: %d %q", w.Code, w.Body.String())
	}
	if calls := ag.log(); len(calls) != 0 {
		t.Errorf("Schalter am Spiegel fragt den Agenten: %v", calls)
	}
	for _, p := range []string{"/admin/server-config/cache/install", "/admin/server-config/cache/test", "/admin/server-config/cache/flush", "/admin/server-config/cache/remove"} {
		if !mirrorAllowedWrite(p) {
			t.Errorf("%s muss am Spiegel erlaubt sein (schreibt nicht in die Datenbank)", p)
		}
	}
	if mirrorAllowedWrite("/admin/server-config/cache/mode") {
		t.Error("cache/mode schreibt in die Datenbank und muss am Spiegel gesperrt bleiben")
	}
}

func TestCachePanelStates(t *testing.T) {
	esppdhTestEnv(t, false)
	base := cachePanel{AgentReady: true, Mode: cacheModeOff}
	out := renderSNMPTemplate(t, "cache-panel", base)
	for _, want := range []string{"Zustand: aus", "Valkey installieren", "Externer Valkey", "Prüfen und einschalten", "Einschalten (Valkey auf diesem Server)"} {
		if !strings.Contains(out, want) {
			t.Errorf("aus: %q fehlt", want)
		}
	}
	if strings.Contains(out, "Verbindung prüfen") || strings.Contains(out, "Leeren") {
		t.Error("aus: Prüfen und Leeren gibt es nur bei eingeschaltetem Zwischenspeicher")
	}
	if !strings.Contains(out, "disabled") {
		t.Error("aus ohne Kennwort: Einschalten muss gesperrt sein")
	}

	on := cachePanel{AgentReady: true, Mode: cacheModeLocal, HasPassword: true, Status: cache.Status{Enabled: true, Healthy: true, Version: "8.0.1", Role: "master", UsedBytes: 2 << 20, Keys: 7, Hits: 5, Misses: 2, Fallbacks: 1}}
	out = renderSNMPTemplate(t, "cache-panel", on)
	for _, want := range []string{"Zustand: läuft", "Version 8.0.1", "Belegt: 2,0 MB", "Einträge: 7", "Rückfälle auf die Datenbank: 1", "Ausschalten", "Verbindung prüfen", "Leeren"} {
		if !strings.Contains(out, want) {
			t.Errorf("läuft: %q fehlt", want)
		}
	}

	bad := on
	bad.Status = cache.Status{Enabled: true, Healthy: false, LastError: "connection refused"}
	out = renderSNMPTemplate(t, "cache-panel", bad)
	if !strings.Contains(out, "Zustand: gestört") || !strings.Contains(out, "connection refused") || !strings.Contains(out, "fragt die Datenbank") {
		t.Errorf("gestört:\n%s", out)
	}

	run := cachePanel{AgentReady: true, Mode: cacheModeOff, Job: cacheJob{Running: true}}
	out = renderSNMPTemplate(t, "cache-panel", run)
	if !strings.Contains(out, `hx-trigger="every 2s"`) || !strings.Contains(out, "Wird eingerichtet") {
		t.Error("während der Einrichtung fragt die Karte alle 2 s nach")
	}
	fail := cachePanel{AgentReady: true, Mode: cacheModeOff, Job: cacheJob{Done: true, Error: "Installation fehlgeschlagen: Das Paket valkey-server ist nicht vorhanden", Log: "FEHLER: x"}}
	out = renderSNMPTemplate(t, "cache-panel", fail)
	if !strings.Contains(out, "nicht vorhanden") || !strings.Contains(out, "Ausgabe anzeigen") || strings.Contains(out, `every 2s`) {
		t.Errorf("Fehler der Installation:\n%s", out)
	}

	mirror := cachePanel{Mirror: true, AgentReady: true, Mode: cacheModeLocal, Status: cache.Status{Enabled: true, Healthy: true}}
	out = renderSNMPTemplate(t, "cache-panel", mirror)
	if !strings.Contains(out, "Spiegelserver") || strings.Contains(out, "Prüfen und einschalten") || !strings.Contains(out, "Valkey installieren") {
		t.Errorf("Spiegel:\n%s", out)
	}

	docker := cachePanel{Docker: true, Mode: cacheModeOff}
	out = renderSNMPTemplate(t, "cache-panel", docker)
	if !strings.Contains(out, "Docker-Betrieb") || strings.Contains(out, "Valkey installieren") || !strings.Contains(out, "Externer Valkey") {
		t.Errorf("Docker:\n%s", out)
	}
}

func TestCachePanelNeverShowsPassword(t *testing.T) {
	out := renderSNMPTemplate(t, "cache-panel", cachePanel{Mode: cacheModeExternal, Addr: "v:6379", User: "u", HasPassword: true, TLS: true})
	if !strings.Contains(out, `value="v:6379"`) || !strings.Contains(out, "leer = unverändert") || !strings.Contains(out, "checked") {
		t.Errorf("extern:\n%s", out)
	}
	if !strings.Contains(out, `type="password" name="password" value=""`) {
		t.Error("das Kennwortfeld darf nie vorbelegt sein")
	}
}

func TestCacheInstallNeedsAgentAndDatabase(t *testing.T) {
	esppdhTestEnv(t, true)
	h := esppdhHandler(t, true, "")
	w := httptest.NewRecorder()
	h.CacheInstallWeb(w, esppdhReq(http.MethodPost, "/admin/server-config/cache/install", users.RoleAdmin, nil))
	if !strings.Contains(w.Body.String(), "Docker") {
		t.Errorf("Docker: %q", w.Body.String())
	}
	esppdhTestEnv(t, false)
	w = httptest.NewRecorder()
	h.CacheInstallWeb(w, esppdhReq(http.MethodPost, "/admin/server-config/cache/install", users.RoleAdmin, nil))
	if !strings.Contains(w.Body.String(), "Update-Agent ist nicht eingerichtet") {
		t.Errorf("ohne Agent: %q", w.Body.String())
	}
}

func TestCacheTestAndFlushNeedEnabledCache(t *testing.T) {
	cache.Default().Configure(cache.Config{})
	h := esppdhHandler(t, true, "")
	for name, fn := range map[string]http.HandlerFunc{"test": h.CacheTestWeb, "flush": h.CacheFlushWeb} {
		w := httptest.NewRecorder()
		fn(w, esppdhReq(http.MethodPost, "/admin/server-config/cache/"+name, users.RoleAdmin, nil))
		if !strings.Contains(w.Body.String(), "ausgeschaltet") {
			t.Errorf("%s ohne Zwischenspeicher: %q", name, w.Body.String())
		}
	}
	f := useFakeCache(t)
	w := httptest.NewRecorder()
	h.CacheTestWeb(w, esppdhReq(http.MethodPost, "/admin/server-config/cache/test", users.RoleAdmin, nil))
	if !strings.Contains(w.Body.String(), "Prüfung gelungen") {
		t.Errorf("Test gegen den Ersatz-Valkey: %q", w.Body.String())
	}
	w = httptest.NewRecorder()
	h.CacheFlushWeb(w, esppdhReq(http.MethodPost, "/admin/server-config/cache/flush", users.RoleAdmin, nil))
	if !strings.Contains(w.Body.String(), "geleert") {
		t.Errorf("Leeren: %q", w.Body.String())
	}
	f.Down.Store(true)
	w = httptest.NewRecorder()
	h.CacheTestWeb(w, esppdhReq(http.MethodPost, "/admin/server-config/cache/test", users.RoleAdmin, nil))
	if !strings.Contains(w.Body.String(), "nicht erreichbar") {
		t.Errorf("Test bei Ausfall: %q", w.Body.String())
	}
}
