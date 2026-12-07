package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/ha"
)

// Karte „cloudflared auf diesem Server“ (cloudflared_update.go): Attrappe des Update-Agenten und der
// Rechte (mwHandler), kein Socket, keine Datenbank.

const cfdTestAt = "2026-12-07T08:00:00+01:00"

// cfdStatus: Antwort von GET /v1/cloudflared/status; over überschreibt Felder der Grundlage.
func cfdStatus(over map[string]any) string {
	m := map[string]any{
		"ok": true, "available": true, "cluster": false, "docker": false, "reason": "",
		"art": "paket", "art_text": "Paket (.deb), vom PDH aktualisiert", "installed": "2026.11.2", "running": "2026.11.2",
		"held": false, "held_by_pdh": false, "self_update": false, "foreign_binary": false,
		"service":  map[string]any{"loaded": true, "active": true, "enabled": true, "update_timer": false},
		"tunnel":   map[string]any{"known": true, "ready": true, "connections": 4, "running": "2026.11.2", "port": 20241},
		"releases": []any{}, "latest": "2026.11.2", "latest_at": time.Now().Add(-20 * 24 * time.Hour).Format(time.RFC3339),
		"newer": false, "checked_at": cfdTestAt, "check_err": "", "previous": "2026.11.1", "previous_emergency": false,
		"failed": []any{}, "job": nil, "last_run": nil, "broken": false, "console_cmd": "",
	}
	for k, v := range over {
		m[k] = v
	}
	raw, _ := json.Marshal(m)
	return string(raw)
}

func cfdTestHandler(t *testing.T, status string, deny ...string) (*Handler, *mwAgent) {
	t.Helper()
	cfdJobSeen.Store(0)
	h := mwHandler(deny...)
	h.tmpl = loadTestTemplates(t)
	h.osAllHook = func(r *http.Request, perm string) bool { return h.hasPerm(r, perm) }
	h.mlock.admin = func(u *users.User) bool { return h.hasPerm(mwReq("/", nil), permMaintAbort) }
	a := &mwAgent{replies: map[string]fakeReply{"GET /v1/cloudflared/status": {200, status}}}
	startMWAgent(t, h, a)
	return h, a
}

func (a *mwAgent) callList() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.calls...)
}

func (a *mwAgent) callsTo(prefix string) int {
	n := 0
	for _, c := range a.callList() {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func cfdRender(t *testing.T, h *Handler) string {
	t.Helper()
	v := h.cloudflaredViewFor(context.Background(), mwReq("/admin/server-config/cloudflared/card", nil))
	return renderFragment(t, loadTestTemplates(t), "cloudflared-card", v)
}

func cfdState(out string) string {
	m := regexp.MustCompile(`data-cfd-state="([^"]*)"`).FindStringSubmatch(out)
	if m == nil {
		return ""
	}
	return m[1]
}

func cfdPost(h http.HandlerFunc, path string, form url.Values) (*httptest.ResponseRecorder, string) {
	rec := httptest.NewRecorder()
	h(rec, mwReq(path, form))
	return rec, rec.Body.String()
}

func cfdHas(t *testing.T, name, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("%s: fehlt %q", name, w)
		}
	}
}

func cfdHasNot(t *testing.T, name, out string, not ...string) {
	t.Helper()
	for _, w := range not {
		if strings.Contains(out, w) {
			t.Errorf("%s: enthält %q", name, w)
		}
	}
}

func TestCloudflaredCardStates(t *testing.T) {
	day := func(n int) string { return time.Now().Add(-time.Duration(n) * 24 * time.Hour).Format(time.RFC3339) }
	newer := map[string]any{"newer": true, "latest": "2026.12.0", "latest_at": day(20)}
	lastRun := func(outcome, msg, journal, cmd string, ok bool) map[string]any {
		return map[string]any{"last_run": map[string]any{"id": "x", "kind": "update", "from": "2026.11.2", "to": "2026.12.0",
			"outcome": outcome, "message": msg, "journal": journal, "console_cmd": cmd, "at": cfdTestAt, "ok": ok}}
	}
	merge := func(ms ...map[string]any) map[string]any {
		o := map[string]any{}
		for _, m := range ms {
			for k, v := range m {
				o[k] = v
			}
		}
		return o
	}
	cases := []struct {
		name  string
		over  map[string]any
		state string
		has   []string
		not   []string
	}{
		{"aktuell", nil, "aktuell", []string{"aktuell", "Jetzt prüfen", "Zurück zu 2026.11.1"}, []string{"Jetzt aktualisieren"}},
		{"ungeprueft", map[string]any{"checked_at": "0001-01-01T00:00:00Z"}, "ungeprueft", []string{"Noch nicht geprüft"}, []string{"cfd-ok"}},
		{"neu", newer, "neu", []string{"Jetzt aktualisieren", "Der Tunnel ist dabei einige Sekunden unterbrochen", `name="version" value="2026.12.0"`, "2026.12.0 verfügbar"}, []string{"erst seit"}},
		{"Karenz", merge(newer, map[string]any{"latest_at": day(1)}), "neu", []string{"erst seit 1 Tag veröffentlicht"}, nil},
		{"laeuft", map[string]any{"job": map[string]any{"id": "j", "kind": "update", "step": "einspielen", "step_text": "Einspielen", "from": "2026.11.2", "to": "2026.12.0", "abortable": false}},
			"laeuft", []string{"Einspielen", `hx-trigger="every 5s"`}, []string{"Jetzt aktualisieren", "Jetzt prüfen", "Tunnel neu starten"}},
		{"gescheitert", merge(newer, lastRun("zurueck", "zurückgesetzt", "Dez 07 cloudflared[1]: kaputt", "", false),
			map[string]any{"failed": []any{map[string]any{"version": "2026.12.0", "reason": "Tunnel ohne Verbindung nach 2 min", "at": cfdTestAt}}}),
			"gescheitert", []string{"2026.12.0 gescheitert", "Tunnel ohne Verbindung nach 2 min", "<details", "cloudflared[1]: kaputt", "Jetzt aktualisieren"}, nil},
		{"gestoert", merge(lastRun("gestoert", "Tunnel gestört", "", "sudo systemctl restart cloudflared", false),
			map[string]any{"broken": true, "console_cmd": "sudo systemctl restart cloudflared", "tunnel": map[string]any{"known": true, "ready": false, "connections": 0}}),
			"gestoert", []string{"<code>sudo systemctl restart cloudflared</code>"}, nil},
		{"gestoert Notfall", merge(lastRun("gestoert", "Tunnel gestört", "", "sudo install -m 0755 /var/lib/pdh/cloudflared /usr/local/bin/cloudflared", false),
			map[string]any{"broken": true, "console_cmd": "sudo install -m 0755 /var/lib/pdh/cloudflared /usr/local/bin/cloudflared"}),
			"gestoert", []string{"sudo install -m 0755"}, nil},
		{"unklar", merge(lastRun("unklar", "Stand unbekannt", "", "sudo systemctl status cloudflared", false), map[string]any{"broken": true, "console_cmd": "sudo systemctl status cloudflared"}),
			"gestoert", []string{"<code>sudo systemctl status cloudflared</code>"}, nil},
		{"laufend ungleich installiert", map[string]any{"running": "2026.11.1", "tunnel": map[string]any{"known": true, "ready": true, "connections": 4, "running": "2026.11.1"}},
			"aktuell", []string{"läuft noch mit 2026.11.1", "Tunnel neu starten"}, nil},
		{"Stand nicht lesbar", map[string]any{"tunnel": map[string]any{"known": false}}, "aktuell", []string{"Tunnel: Stand nicht lesbar"}, nil},
		{"festgehalten von Hand", map[string]any{"held": true}, "aktuell", []string{"festgehalten (apt-mark hold, von Hand) – vor dem Einspielen fragt das PDH nach"}, nil},
		{"festgehalten vom PDH", map[string]any{"held": true, "held_by_pdh": true}, "aktuell", []string{"Nach dem Rückfall festgehalten, damit die Paketquelle die gescheiterte Version nicht wieder einspielt"}, []string{"von Hand"}},
		{"Selbstaktualisierung", map[string]any{"art": "programm", "self_update": true, "available": false, "reason": "cloudflared aktualisiert sich hier selbst", "newer": true, "latest": "2026.12.0"},
			"hinweis", []string{"cloudflared-update.timer", "sudo systemctl disable --now cloudflared-update.timer", "Jetzt prüfen", "Tunnel neu starten"}, []string{"Jetzt aktualisieren"}},
		{"fremdes Programm", map[string]any{"art": "programm", "foreign_binary": true}, "hinweis", []string{"anderes Programm"}, []string{"Jetzt aktualisieren"}},
		{"ohne --no-autoupdate", map[string]any{"no_autoupdate": false}, "aktuell", []string{"cloudflared startet ohne --no-autoupdate und kann sich selbst aktualisieren"}, nil},
		{"fehlt", map[string]any{"art": "fehlt", "available": false, "installed": "", "running": "", "tunnel": map[string]any{"known": false}, "service": map[string]any{}},
			"fehlt", []string{"cloudflared ist nicht installiert"}, []string{"Jetzt aktualisieren"}},
		{"fehlt mit Port", map[string]any{"art": "fehlt", "available": false, "installed": "", "running": "2026.11.2"}, "hinweis", []string{"läuft, wird vom PDH nicht verwaltet"}, nil},
		{"rpm", map[string]any{"art": "rpm", "available": false, "reason": "cloudflared ist als RPM-Paket installiert"}, "hinweis", []string{"RPM"}, []string{"Jetzt aktualisieren"}},
		{"Docker", map[string]any{"docker": true, "available": false, "reason": "Im Docker-Betrieb nicht verfügbar"}, "docker", []string{"Docker"}, []string{"Jetzt aktualisieren"}},
		{"Verbund", map[string]any{"cluster": true, "available": false, "reason": "Im Verbund kommt das cloudflared-Update mit einer späteren Version"}, "hinweis",
			[]string{"Im Verbund kommt das cloudflared-Update mit einer späteren Version", "Jetzt prüfen"}, []string{"Jetzt aktualisieren", "Tunnel neu starten"}},
	}
	for _, c := range cases {
		h, _ := cfdTestHandler(t, cfdStatus(c.over))
		out := cfdRender(t, h)
		if got := cfdState(out); got != c.state {
			t.Errorf("%s: Zustand %q, erwartet %q", c.name, got, c.state)
		}
		cfdHas(t, c.name, out, c.has...)
		cfdHasNot(t, c.name, out, c.not...)
		for _, bad := range []string{"rgb(", "var(--red", "var(--amber", "var(--green", "hx-confirm"} {
			if strings.Contains(out, bad) {
				t.Errorf("%s: enthält %q", c.name, bad)
			}
		}
	}
	// Agent: nicht eingerichtet, antwortet nicht, zu alt
	cfdJobSeen.Store(0)
	h := mwHandler()
	h.osAllHook = func(r *http.Request, perm string) bool { return true }
	out := renderFragment(t, loadTestTemplates(t), "cloudflared-card", h.cloudflaredViewFor(context.Background(), mwReq("/", nil)))
	if cfdState(out) != "kein-agent" || !strings.Contains(out, "Der Update-Agent ist nicht eingerichtet.") {
		t.Errorf("kein Agent: %q", cfdState(out))
	}
	h, a := cfdTestHandler(t, "")
	a.replies["GET /v1/cloudflared/status"] = fakeReply{500, "kaputt"}
	out = cfdRender(t, h)
	if cfdState(out) != "agent-weg" || !strings.Contains(out, "Der Update-Agent antwortet nicht.") || strings.Contains(out, "kaputt") {
		t.Errorf("Agent antwortet nicht: %q", cfdState(out))
	}
	a.replies["GET /v1/cloudflared/status"] = fakeReply{404, "not found"}
	out = cfdRender(t, h)
	if cfdState(out) != "agent-alt" || !strings.Contains(out, "Der Update-Agent ist zu alt – zuerst das PDH aktualisieren.") {
		t.Errorf("Agent 404: %q", cfdState(out))
	}
	// Erreichbarkeit: kein Agent hinter der Adresse
	h = mwHandler()
	h.osAllHook = func(r *http.Request, perm string) bool { return true }
	h.updateAgentURL, h.updateAgentToken = "http://127.0.0.1:1", "tok"
	out = renderFragment(t, loadTestTemplates(t), "cloudflared-card", h.cloudflaredViewFor(context.Background(), mwReq("/", nil)))
	if cfdState(out) != "agent-weg" {
		t.Errorf("Agent weg: %q", cfdState(out))
	}
}

func TestCloudflaredActionsNeedPermissionEverywhere(t *testing.T) {
	status := cfdStatus(map[string]any{"newer": true, "latest": "2026.12.0"})
	routes := func(h *Handler) map[string]http.HandlerFunc {
		return map[string]http.HandlerFunc{"check": h.CloudflaredCheckWeb, "install": h.CloudflaredInstallWeb,
			"rollback": h.CloudflaredRollbackWeb, "restart": h.CloudflaredRestartWeb}
	}
	form := url.Values{"version": {"2026.12.0"}}
	// ohne system.cloudflare
	h, a := cfdTestHandler(t, status, permCloudflare)
	for name, fn := range routes(h) {
		rec, _ := cfdPost(fn, "/admin/server-config/cloudflared/"+name, form)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s ohne Recht: %d", name, rec.Code)
		}
	}
	if n := a.callsTo("POST"); n != 0 {
		t.Errorf("Agent ohne Recht gerufen: %v", a.callList())
	}
	// Recht nur in einer Abteilung (osAllHook false)
	h, a = cfdTestHandler(t, status)
	h.osAllHook = func(*http.Request, string) bool { return false }
	for name, fn := range routes(h) {
		rec, _ := cfdPost(fn, "/admin/server-config/cloudflared/"+name, form)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s mit Recht nur in einer Abteilung: %d", name, rec.Code)
		}
	}
	if n := a.callsTo("POST"); n != 0 {
		t.Errorf("Agent bei Abteilungsrecht gerufen: %v", a.callList())
	}
	// ohne system.server_config: 403, auch die Karte selbst
	h, a = cfdTestHandler(t, status, "system.server_config")
	for name, fn := range routes(h) {
		rec, _ := cfdPost(fn, "/admin/server-config/cloudflared/"+name, form)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s ohne server_config: %d", name, rec.Code)
		}
	}
	rec, _ := cfdPost(h.CloudflaredCardWeb, "/admin/server-config/cloudflared/card", nil)
	if rec.Code != http.StatusForbidden {
		t.Errorf("Karte ohne server_config: %d", rec.Code)
	}
	if len(a.callList()) != 0 {
		t.Errorf("Agent ohne server_config gerufen: %v", a.callList())
	}
	// Karte ohne das Recht Cloudflare: Hinweis, keine Knöpfe
	h, _ = cfdTestHandler(t, status, permCloudflare)
	out := cfdRender(t, h)
	cfdHas(t, "ohne Recht", out, "Das darf, wer das Recht ‚Cloudflare verwalten (DNS, Proxy, Tunnel)‘ hat.")
	cfdHasNot(t, "ohne Recht", out, "Jetzt aktualisieren", "Jetzt prüfen", "Zurück zu", "Tunnel neu starten")
	// Gate
	for _, p := range []string{"check", "install", "rollback", "restart"} {
		if _, perm, ref, _, ok := matchGate("POST", "/admin/server-config/cloudflared/"+p); !ok || perm != permCloudflare || ref != gateEverywhere {
			t.Errorf("Gate %s: perm=%q ref=%q ok=%v", p, perm, ref, ok)
		}
	}
	if _, perm, ref, _, ok := matchGate("POST", "/admin/server-config/cloudflared/abort"); !ok || perm != permMaintAbort || ref != gateEverywhere {
		t.Errorf("Gate abort: perm=%q ref=%q ok=%v", perm, ref, ok)
	}
	if _, _, _, _, ok := matchGate("POST", "/admin/server-config/cloudflared/installx"); ok {
		t.Error("Gate trifft eine fremde Route")
	}
}

func TestCloudflaredAbortPermission(t *testing.T) {
	job := map[string]any{"id": "j", "kind": "update", "step": "laden", "step_text": "Lade und prüfe die Datei", "from": "2026.11.2", "to": "2026.12.0", "abortable": true}
	h, a := cfdTestHandler(t, cfdStatus(map[string]any{"job": job}), permMaintAbort)
	rec, _ := cfdPost(h.CloudflaredAbortWeb, "/admin/server-config/cloudflared/abort", nil)
	if rec.Code != http.StatusForbidden || a.callsTo("POST") != 0 {
		t.Errorf("Abbruch ohne Recht: %d %v", rec.Code, a.callList())
	}
	cfdHasNot(t, "ohne Abbruch-Recht", cfdRender(t, h), "cloudflared/abort")
	// mit Recht: Knopf nur bei abortable
	h, a = cfdTestHandler(t, cfdStatus(map[string]any{"job": job}))
	cfdHas(t, "mit Abbruch-Recht", cfdRender(t, h), "cloudflared/abort")
	job["abortable"] = false
	h, _ = cfdTestHandler(t, cfdStatus(map[string]any{"job": job}))
	cfdHasNot(t, "nicht abbrechbar", cfdRender(t, h), "cloudflared/abort")
	// Abbruch ruft den Agenten und nennt die Gründe
	h, a = cfdTestHandler(t, cfdStatus(nil))
	a.replies["POST /v1/cloudflared/job/abort"] = fakeReply{200, `{"ok":true}`}
	rec, out := cfdPost(h.CloudflaredAbortWeb, "/admin/server-config/cloudflared/abort", nil)
	if rec.Code != 200 || a.callsTo("POST /v1/cloudflared/job/abort") != 1 || cfdState(out) == "" {
		t.Errorf("Abbruch: %d %v", rec.Code, a.callList())
	}
	a.replies["POST /v1/cloudflared/job/abort"] = fakeReply{400, `{"ok":false,"error":"Das Einspielen läuft bereits – Abbruch nicht mehr möglich","reason":"zu_spaet"}`}
	_, out = cfdPost(h.CloudflaredAbortWeb, "/admin/server-config/cloudflared/abort", nil)
	cfdHas(t, "zu spät", out, "Abbruch nicht mehr möglich")
	a.replies["POST /v1/cloudflared/job/abort"] = fakeReply{400, `{"ok":false,"error":"Kein cloudflared-Auftrag aktiv","reason":"kein_auftrag"}`}
	_, out = cfdPost(h.CloudflaredAbortWeb, "/admin/server-config/cloudflared/abort", nil)
	cfdHas(t, "kein Auftrag", out, "läuft kein Auftrag mehr")
}

func cfdToken(out string) string {
	m := regexp.MustCompile(`name="token" value="([0-9a-f]+)"`).FindStringSubmatch(out)
	if m == nil {
		return ""
	}
	return m[1]
}

func TestCloudflaredConfirmToken(t *testing.T) {
	status := cfdStatus(map[string]any{"newer": true, "latest": "2026.12.1"})
	h, a := cfdTestHandler(t, status)
	a.replies["POST /v1/cloudflared/job/start"] = fakeReply{200, `{"ok":true,"job":{"id":"j"}}`}
	// die Version kommt aus dem Formular, nicht aus dem Stand
	_, _ = cfdPost(h.CloudflaredInstallWeb, "/admin/server-config/cloudflared/install", url.Values{"version": {"2026.12.0"}})
	body, ok := a.called("POST /v1/cloudflared/job/start")
	if !ok || !strings.Contains(body, `"version":"2026.12.0"`) || !strings.Contains(body, `"force":false`) {
		t.Fatalf("Start: %v %q", ok, body)
	}
	// ohne und mit ungültiger Version wird der Agent nicht gerufen
	for _, v := range []string{"", "latest", "2026.12.0; rm", "../x", "2026.13.0"} {
		h, a = cfdTestHandler(t, status)
		_, out := cfdPost(h.CloudflaredInstallWeb, "/admin/server-config/cloudflared/install", url.Values{"version": {v}})
		if a.callsTo("POST") != 0 || !strings.Contains(out, "data-cfd-card") {
			t.Errorf("Version %q: Agent gerufen %v", v, a.callList())
		}
	}
	// 409 confirm: zweite Rückfrage mit Token, Aktion und Version
	h, a = cfdTestHandler(t, status)
	a.replies["POST /v1/cloudflared/job/start"] = fakeReply{409, `{"ok":false,"confirm":true,"error":"Der Tunnel hat gerade keine Verbindung. Trotzdem fortfahren?"}`}
	_, out := cfdPost(h.CloudflaredInstallWeb, "/admin/server-config/cloudflared/install", url.Values{"version": {"2026.12.0"}})
	tok := cfdToken(out)
	cfdHas(t, "Rückfrage", out, "Der Tunnel hat gerade keine Verbindung. Trotzdem fortfahren?", `hx-post="/admin/server-config/cloudflared/install"`, `name="force" value="1"`, `value="2026.12.0"`)
	if tok == "" {
		t.Fatalf("kein Token in der Rückfrage")
	}
	if again := cfdRender(t, h); cfdToken(again) != tok {
		t.Errorf("Rückfrage nach neuem Laden weg")
	}
	// Token-Regeln
	uid := "a1"
	if cfdAskConsume("anderer", "install", "2026.12.0", tok) {
		t.Error("fremder Benutzer")
	}
	if cfdAskConsume(uid, "restart", "2026.12.0", tok) {
		t.Error("Token von install gilt für restart")
	}
	if cfdAskConsume(uid, "install", "2026.12.1", tok) {
		t.Error("Token für 2026.12.0 gilt für 2026.12.1")
	}
	if cfdAskConsume(uid, "install", "2026.12.0", "falsch") || cfdAskConsume(uid, "install", "2026.12.0", "") {
		t.Error("falscher Token")
	}
	// force mit fremdem Token: force false
	a.replies["POST /v1/cloudflared/job/start"] = fakeReply{200, `{"ok":true,"job":{"id":"j"}}`}
	_, _ = cfdPost(h.CloudflaredInstallWeb, "/admin/server-config/cloudflared/install", url.Values{"version": {"2026.12.0"}, "force": {"1"}, "token": {"fremd"}})
	if body, _ := a.called("POST /v1/cloudflared/job/start"); !strings.Contains(body, `"force":false`) {
		t.Errorf("force mit fremdem Token: %q", body)
	}
	// richtiger Token: force true, danach verbraucht
	a.mu.Lock()
	a.calls, a.bodies = nil, nil
	a.mu.Unlock()
	_, _ = cfdPost(h.CloudflaredInstallWeb, "/admin/server-config/cloudflared/install", url.Values{"version": {"2026.12.0"}, "force": {"1"}, "token": {tok}})
	if body, _ := a.called("POST /v1/cloudflared/job/start"); !strings.Contains(body, `"force":true`) {
		t.Errorf("force mit richtigem Token: %q", body)
	}
	if cfdAskConsume(uid, "install", "2026.12.0", tok) {
		t.Error("Token zweimal verwendbar")
	}
	// die Rückfrage des Betriebssystem-Updates gilt nicht
	updateAskPut(uid, "x", nil)
	a2, _ := updateAskGet(uid)
	if cfdAskConsume(uid, "install", "", a2.Token) {
		t.Error("Betriebssystem-Rückfrage gilt für cloudflared")
	}
	updateAskConsume(uid, a2.Token)
	// Neustart und Zurück: eigene Rückfrage mit eigener Aktion
	h, a = cfdTestHandler(t, cfdStatus(nil))
	a.replies["POST /v1/cloudflared/restart"] = fakeReply{409, `{"ok":false,"confirm":true,"error":"Unklar. Trotzdem?"}`}
	_, out = cfdPost(h.CloudflaredRestartWeb, "/admin/server-config/cloudflared/restart", nil)
	cfdHas(t, "Neustart-Rückfrage", out, `hx-post="/admin/server-config/cloudflared/restart"`, "Unklar. Trotzdem?")
	if !cfdAskConsume(uid, "restart", "", cfdToken(out)) {
		t.Error("Token von restart gilt nicht für restart")
	}
}

func TestCloudflaredAgentErrors(t *testing.T) {
	h, a := cfdTestHandler(t, cfdStatus(map[string]any{"newer": true, "latest": "2026.12.0"}))
	form := url.Values{"version": {"2026.12.0"}}
	a.replies["POST /v1/cloudflared/job/start"] = fakeReply{423, `{"ok":false,"error":"Gerade läuft eine andere Wartung"}`}
	_, out := cfdPost(h.CloudflaredInstallWeb, "/admin/server-config/cloudflared/install", form)
	cfdHas(t, "423", out, "Gerade läuft eine andere Wartung")
	a.replies["POST /v1/cloudflared/job/start"] = fakeReply{400, `{"ok":false,"error":"Ein cloudflared-Auftrag läuft bereits"}`}
	_, out = cfdPost(h.CloudflaredInstallWeb, "/admin/server-config/cloudflared/install", form)
	cfdHas(t, "400", out, "Ein cloudflared-Auftrag läuft bereits")
	a.replies["POST /v1/cloudflared/job/start"] = fakeReply{404, "not found"}
	_, out = cfdPost(h.CloudflaredInstallWeb, "/admin/server-config/cloudflared/install", form)
	cfdHas(t, "404", out, "zu alt")
	a.replies["POST /v1/cloudflared/job/start"] = fakeReply{200, `{"ok":true,"job":{"id":"j"}}`}
	_, out = cfdPost(h.CloudflaredInstallWeb, "/admin/server-config/cloudflared/install", form)
	cfdHas(t, "200", out, "gestartet")
	// Prüfen
	a.replies["POST /v1/cloudflared/check"] = fakeReply{502, `{"ok":false,"error":"GitHub antwortet nicht"}`}
	_, out = cfdPost(h.CloudflaredCheckWeb, "/admin/server-config/cloudflared/check", nil)
	cfdHas(t, "check 502", out, "GitHub antwortet nicht")
	a.replies["POST /v1/cloudflared/check"] = fakeReply{409, `{"ok":false,"error":"Im Docker-Betrieb nicht verfügbar"}`}
	_, out = cfdPost(h.CloudflaredCheckWeb, "/admin/server-config/cloudflared/check", nil)
	cfdHas(t, "check 409", out, "Docker")
	a.replies["POST /v1/cloudflared/check"] = fakeReply{200, cfdStatus(map[string]any{"hint": "Gerade erst geprüft – die letzte Abfrage ist fehlgeschlagen"})}
	_, out = cfdPost(h.CloudflaredCheckWeb, "/admin/server-config/cloudflared/check", nil)
	cfdHas(t, "check Hinweis", out, "Gerade erst geprüft – die letzte Abfrage ist fehlgeschlagen")
	a.replies["POST /v1/cloudflared/check"] = fakeReply{200, cfdStatus(nil)}
	_, out = cfdPost(h.CloudflaredCheckWeb, "/admin/server-config/cloudflared/check", nil)
	cfdHas(t, "check ok", out, "Geprüft")
}

func TestCloudflaredMirrorOnlyCheck(t *testing.T) {
	if !mirrorAllowedWrite("/admin/server-config/cloudflared/check") {
		t.Error("check am Spiegel gesperrt")
	}
	for _, p := range []string{"install", "rollback", "restart", "abort"} {
		if mirrorAllowedWrite("/admin/server-config/cloudflared/" + p) {
			t.Errorf("%s am Spiegel erlaubt", p)
		}
	}
}

func TestCloudflaredInstallRefusedInCluster(t *testing.T) {
	msg := "Im Verbund kommt das cloudflared-Update mit einer späteren Version"
	h, a := cfdTestHandler(t, cfdStatus(map[string]any{"cluster": true, "available": false, "reason": msg}))
	cfdHasNot(t, "Verbund", cfdRender(t, h), "cloudflared/install", "cloudflared/rollback", "cloudflared/restart")
	a.replies["POST /v1/cloudflared/job/start"] = fakeReply{400, `{"ok":false,"error":"` + msg + `"}`}
	_, out := cfdPost(h.CloudflaredInstallWeb, "/admin/server-config/cloudflared/install", url.Values{"version": {"2026.12.0"}})
	cfdHas(t, "Verbund-Meldung", out, msg)
}

func TestCloudflaredRefusedInMaintenance(t *testing.T) {
	// Die echten Routen hinter der Sperre der Wartung: ohne Sperre erreichen die Aufrufe den Agenten (Beleg, dass
	// die Routen verdrahtet sind), mit Sperre nie – dann läuft weder ein Handler noch ein Aufruf am Agenten.
	posts := map[string]string{"check": "/v1/cloudflared/check", "install": "/v1/cloudflared/job/start",
		"rollback": "/v1/cloudflared/rollback", "restart": "/v1/cloudflared/restart"}
	for _, locked := range []bool{false, true} {
		view := ha.UpdateView{}
		if locked {
			view = lockedView()
		}
		h, _ := maintTestHandler(t, view)
		h.tmpl = loadTestTemplates(t)
		h.hasPermHook = func(*http.Request, string) bool { return true }
		h.osAllHook = func(*http.Request, string) bool { return true }
		a := &mwAgent{replies: map[string]fakeReply{"GET /v1/cloudflared/status": {200, cfdStatus(nil)}}}
		startMWAgent(t, h, a)
		r := chi.NewRouter()
		r.Post("/admin/server-config/cloudflared/check", h.CloudflaredCheckWeb)
		r.Post("/admin/server-config/cloudflared/install", h.CloudflaredInstallWeb)
		r.Post("/admin/server-config/cloudflared/rollback", h.CloudflaredRollbackWeb)
		r.Post("/admin/server-config/cloudflared/restart", h.CloudflaredRestartWeb)
		r.Post("/admin/server-config/cloudflared/abort", h.CloudflaredAbortWeb)
		r.Post("/admin/server-config/cloudflared/ask-cancel", h.CloudflaredAskCancelWeb)
		withUser := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			req = req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: "admin", Role: users.RoleAdmin}))
			r.ServeHTTP(w, req)
		})
		hd := h.MaintLockMiddleware(withUser)
		for name, agentCall := range posts {
			rec := maintDo(hd, maintReq{method: "POST", path: "/admin/server-config/cloudflared/" + name, body: "version=2026.12.0", hdr: map[string]string{"HX-Request": "true"}})
			_, called := a.called("POST " + agentCall)
			switch {
			case !locked && (rec.Code != http.StatusOK || !called):
				t.Errorf("%s ohne Sperre: %d, Agent gerufen %v", name, rec.Code, called)
			case locked && (rec.Code == http.StatusOK || called):
				t.Errorf("%s in der Wartung: %d, Agent gerufen %v", name, rec.Code, called)
			}
		}
		rec := maintDo(hd, maintReq{method: "POST", path: "/admin/server-config/cloudflared/abort", hdr: map[string]string{"HX-Request": "true"}})
		if _, called := a.called("POST /v1/cloudflared/job/abort"); locked && (called || rec.Code == http.StatusOK) {
			t.Errorf("abort in der Wartung: %d, Agent gerufen %v", rec.Code, called)
		}
		rec = maintDo(hd, maintReq{method: "POST", path: "/admin/server-config/cloudflared/ask-cancel", body: "token=x", hdr: map[string]string{"HX-Request": "true"}})
		if locked == (rec.Code == http.StatusOK) {
			t.Errorf("ask-cancel (gesperrt %v): %d", locked, rec.Code)
		}
	}
}

func TestCloudflaredButtonsDisableWhileSending(t *testing.T) {
	h, _ := cfdTestHandler(t, cfdStatus(map[string]any{"newer": true, "latest": "2026.12.0", "running": "2026.11.1",
		"tunnel": map[string]any{"known": true, "ready": true, "connections": 4, "running": "2026.11.1"}}))
	out := cfdRender(t, h)
	// Wirkung: jedes Formular liegt in der Wurzel mit Klasse cfd-card, die `closest .cfd-card` trifft
	root := strings.Index(out, `class="card cfd-card"`)
	if root < 0 {
		t.Fatal("Wurzel ohne Klasse cfd-card")
	}
	for _, loc := range regexp.MustCompile(`<form`).FindAllStringIndex(out, -1) {
		if loc[0] < root {
			t.Error("Formular vor der Wurzel der Karte")
		}
	}
	if strings.Contains(out, "#cfd") || strings.Contains(out, "&#35;") {
		t.Error("Bezug über Kennung statt closest")
	}
	forms := regexp.MustCompile(`(?s)<form[^>]*>`).FindAllString(out, -1)
	if len(forms) < 4 {
		t.Fatalf("zu wenige Formulare: %d", len(forms))
	}
	for _, f := range forms {
		for _, want := range []string{"hx-post=", `hx-target="closest .cfd-card"`, `hx-swap="outerHTML"`, `hx-disabled-elt="find button"`} {
			if !strings.Contains(f, want) {
				t.Errorf("Formular %q ohne %s", f, want)
			}
		}
	}
	page, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "server_config.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`<div[^>]*id="cfd-card"[^>]*>`).FindString(string(page))
	cfdHas(t, "Platzhalter", m, `hx-get="/admin/server-config/cloudflared/card"`, `hx-trigger="intersect once"`, `hx-swap="outerHTML"`)
}

func TestCloudflaredScriptNoTemplateSyntax(t *testing.T) {
	js := uiFile(t, "pdh-cfd.js")
	if strings.Contains(js, "{{") {
		t.Error("pdh-cfd.js enthält Vorlagen-Syntax")
	}
	shared, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", "frame_shared.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(shared)
	a, b := strings.Index(s, `uiURL "pdh-sync-rules.js"`), strings.Index(s, `uiURL "pdh-cfd.js"`)
	if b < 0 || b < a {
		t.Error("pdh-cfd.js nicht nach pdh-sync-rules.js eingebunden")
	}
}

// Statusleiste: busy während des Auftrags, danach das Ergebnis (testdata/cfd_dom.js).
func TestCloudflaredScriptStatus(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	js := filepath.Join(t.TempDir(), "cfd.js")
	if err := os.WriteFile(js, []byte(uiFile(t, "pdh-cfd.js")), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, filepath.Join("testdata", "cfd_dom.js"), js).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// W1: Fällt die Statusabfrage mitten im Auftrag aus, fragt die Karte weiter ab (kein Hängen auf „arbeitet“).
func TestCloudflaredStatusFailsDuringJob(t *testing.T) {
	cfdJobSeen.Store(0)
	job := map[string]any{"id": "j", "kind": "update", "step": "neustart", "step_text": "Tunnel startet neu", "from": "2026.11.2", "to": "2026.12.0"}
	h, a := cfdTestHandler(t, cfdStatus(map[string]any{"job": job}))
	if out := cfdRender(t, h); !strings.Contains(out, `hx-trigger="every 5s"`) {
		t.Fatal("Auftrag ohne Abfrage alle 5 s")
	}
	for name, rep := range map[string]fakeReply{"Fehler 500": {500, "kaputt"}, "unlesbar": {200, "<html>"}} {
		a.replies["GET /v1/cloudflared/status"] = rep
		out := cfdRender(t, h)
		cfdHas(t, name, out, `hx-trigger="every 5s"`, "Stand gerade nicht lesbar", `data-cfd-poll`, `data-cfd-text="Stand gerade nicht lesbar – wird nachgeladen."`, `data-cfd-state-kind="warn"`)
	}
	// Endet der Auftrag, hört die Abfrage auf; danach ein Fehler lässt sie nicht wieder anlaufen
	a.replies["GET /v1/cloudflared/status"] = fakeReply{200, cfdStatus(nil)}
	if out := cfdRender(t, h); strings.Contains(out, "every 5s") {
		t.Error("Abfrage läuft ohne Auftrag weiter")
	}
	a.replies["GET /v1/cloudflared/status"] = fakeReply{500, "kaputt"}
	out := cfdRender(t, h)
	if strings.Contains(out, "every 5s") || strings.Contains(out, "Stand gerade nicht lesbar") || !strings.Contains(out, "Der Update-Agent antwortet nicht.") {
		t.Error("Fehler ohne Auftrag zeigt Abfrage oder falschen Text")
	}
}

// K2: Der Aufruf des Agenten bleibt unter 100 s (Cloudflare 524); bei Zeitlimit „läuft noch“ und weiter abfragen.
func TestCloudflaredActionTimeout(t *testing.T) {
	if cfdActionTimeout >= 100*time.Second || cfdActionTimeout < 91*time.Second {
		t.Errorf("Frist %v: muss über den 90 s des Agenten und unter 100 s liegen", cfdActionTimeout)
	}
	old := cfdActionTimeout
	cfdActionTimeout = 150 * time.Millisecond
	defer func() { cfdActionTimeout = old }()
	h, _ := cfdTestHandler(t, cfdStatus(map[string]any{"newer": true, "latest": "2026.12.0"}))
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(cfdStatus(map[string]any{"newer": true, "latest": "2026.12.0"})))
			return
		}
		time.Sleep(600 * time.Millisecond)
	}))
	defer slow.Close()
	h.updateAgentURL = slow.URL
	_, out := cfdPost(h.CloudflaredInstallWeb, "/admin/server-config/cloudflared/install", url.Values{"version": {"2026.12.0"}})
	cfdHas(t, "Zeitlimit", out, "läuft noch – Stand wird nachgeladen", `hx-trigger="every 5s"`)
	cfdHasNot(t, "Zeitlimit", out, "Der Update-Agent antwortet nicht")
}

// K1: Ist der Tunnel gestört, steht die Warnung samt Konsolenbefehl auch dann da, wenn ein Hinweis den Zustand bestimmt.
func TestCloudflaredBrokenShownInHintStates(t *testing.T) {
	cmd := "sudo systemctl restart cloudflared"
	for name, over := range map[string]map[string]any{
		"Verbund":      {"cluster": true, "available": false, "reason": "Im Verbund kommt das cloudflared-Update mit einer späteren Version"},
		"Timer":        {"art": "programm", "self_update": true, "available": false},
		"fremd":        {"art": "programm", "foreign_binary": true},
		"nicht bereit": {"available": false, "reason": "Das Paket lässt sich nicht aktualisieren"},
		"gestört":      {},
	} {
		over["broken"], over["console_cmd"] = true, cmd
		h, _ := cfdTestHandler(t, cfdStatus(over))
		out := cfdRender(t, h)
		cfdHas(t, name, out, "Tunnel gestört", "<code>"+cmd+"</code>")
	}
	h, _ := cfdTestHandler(t, cfdStatus(nil))
	cfdHasNot(t, "ohne Störung", cfdRender(t, h), "Tunnel gestört")
}

// K4: Die Live-Region liegt dauerhaft außerhalb der ausgetauschten Karte; Tasten tragen eine Kennung für den Fokus.
func TestCloudflaredLiveRegionAndFocusIds(t *testing.T) {
	h, _ := cfdTestHandler(t, cfdStatus(map[string]any{"newer": true, "latest": "2026.12.0"}))
	out := cfdRender(t, h)
	if strings.Contains(out, `role="status"`) || strings.Contains(out, "aria-live") {
		t.Error("Live-Region im ausgetauschten Teil")
	}
	cfdHas(t, "Karte", out, `tabindex="-1"`, `data-cfd-id="check"`, `data-cfd-id="install"`, `data-cfd-id="install-open"`, `data-cfd-id="restart"`)
	page, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "server_config.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	live := regexp.MustCompile(`<div[^>]*id="cfd-live"[^>]*>`).FindString(string(page))
	cfdHas(t, "Live-Region", live, `role="status"`, `aria-live="polite"`, `class="sr-only"`)
	ph := regexp.MustCompile(`<div[^>]*id="cfd-card"[^>]*>`).FindString(string(page))
	cfdHas(t, "Platzhalter", ph, `data-cfd-ph`, `data-cfd-fail="`)
}

// K5: keine gespeicherte Rückfrage während eines Auftrags; Zeitpunkt und Protokoll der gescheiterten Version.
func TestCloudflaredAskHiddenDuringJobAndFailedDetails(t *testing.T) {
	cfdAskPut("a1", "Unklar. Trotzdem?", "install", "2026.12.0")
	job := map[string]any{"id": "j", "kind": "update", "step": "einspielen", "step_text": "Einspielen", "from": "2026.11.2", "to": "2026.12.0"}
	h, _ := cfdTestHandler(t, cfdStatus(map[string]any{"job": job}))
	cfdAskPut("a1", "Unklar. Trotzdem?", "install", "2026.12.0")
	cfdHasNot(t, "Rückfrage im Auftrag", cfdRender(t, h), "Unklar. Trotzdem?", `name="force"`)
	h, _ = cfdTestHandler(t, cfdStatus(nil))
	cfdAskPut("a1", "Unklar. Trotzdem?", "install", "2026.12.0")
	cfdHas(t, "Rückfrage ohne Auftrag", cfdRender(t, h), "Unklar. Trotzdem?")
	cfdAskConsume("a1", "install", "2026.12.0", func() string { a, _ := updateAskGet("cfd:a1"); return a.Token }())

	// Scheitern: Zeitpunkt im Satz, Protokoll der Version auch ohne „nicht ok“-Lauf
	over := map[string]any{"newer": true, "latest": "2026.12.0",
		"failed":   []any{map[string]any{"version": "2026.12.0", "reason": "Tunnel ohne Verbindung", "at": "2026-12-07T02:04:00+01:00"}},
		"last_run": map[string]any{"kind": "update", "from": "2026.11.2", "to": "2026.12.0", "outcome": "zurueck", "message": "zurück", "journal": "Zeile des Protokolls", "at": cfdTestAt, "ok": true}}
	h, _ = cfdTestHandler(t, cfdStatus(over))
	out := cfdRender(t, h)
	at, _ := time.Parse(time.RFC3339, "2026-12-07T02:04:00+01:00")
	cfdHas(t, "gescheitert", out, "2026.12.0 gescheitert ("+at.Local().Format("02.01.2006 15:04")+"): Tunnel ohne Verbindung", "Zeile des Protokolls")
	if n := strings.Count(out, "Zeile des Protokolls"); n != 1 {
		t.Errorf("Protokoll %d-mal", n)
	}
}

// Nachprüfung: „Abbrechen“ in der Rückfrage verwirft sie auch am Server, damit sie beim nächsten Laden
// nicht wiederkommt. Gleiches Recht wie die übrigen Aktionen, am Spiegel und in der Wartung gesperrt.
func TestCloudflaredAskCancel(t *testing.T) {
	const path = "/admin/server-config/cloudflared/ask-cancel"
	status := cfdStatus(map[string]any{"newer": true, "latest": "2026.12.0"})
	h, a := cfdTestHandler(t, status)
	cfdAskPut("a1", "Unklar. Trotzdem?", "install", "2026.12.0")
	out := cfdRender(t, h)
	cfdHas(t, "Rückfrage da", out, "Trotzdem fortfahren", `hx-post="/admin/server-config/cloudflared/ask-cancel"`)
	cfdHasNot(t, "Abbrechen nur im Browser", out, `this.closest('.cfd-ask2').remove()`)
	tok := cfdToken(out)
	if tok == "" {
		t.Fatal("kein Token in der Karte")
	}
	// falscher Token: die Rückfrage bleibt
	_, out = cfdPost(h.CloudflaredAskCancelWeb, path, url.Values{"token": {"falsch"}})
	cfdHas(t, "falscher Token", out, "Trotzdem fortfahren")
	// richtiger Token: weg, auch beim nächsten Laden
	rec, out := cfdPost(h.CloudflaredAskCancelWeb, path, url.Values{"token": {tok}})
	if rec.Code != http.StatusOK {
		t.Fatalf("Status %d", rec.Code)
	}
	cfdHasNot(t, "nach Abbrechen", out, "Trotzdem fortfahren")
	cfdHasNot(t, "beim nächsten Laden", cfdRender(t, h), "Trotzdem fortfahren")
	if n := a.callsTo("POST"); n != 0 {
		t.Errorf("Agent gerufen: %v", a.callList())
	}
	// ohne Recht: 403 und die Rückfrage bleibt
	h, _ = cfdTestHandler(t, status, permCloudflare)
	cfdAskPut("a1", "Unklar. Trotzdem?", "install", "2026.12.0")
	if rec, _ := cfdPost(h.CloudflaredAskCancelWeb, path, url.Values{"token": {tok}}); rec.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", rec.Code)
	}
	if _, ok := updateAskGet(cfdAskPrefix + "a1"); !ok {
		t.Error("Rückfrage ohne Recht verworfen")
	}
	updateAskConsume(cfdAskPrefix+"a1", func() string { a, _ := updateAskGet(cfdAskPrefix + "a1"); return a.Token }())
	// Gate und Spiegel
	if _, perm, ref, _, ok := matchGate("POST", path); !ok || perm != permCloudflare || ref != gateEverywhere {
		t.Errorf("Gate: perm=%q ref=%q ok=%v", perm, ref, ok)
	}
	if mirrorAllowedWrite(path) {
		t.Error("ask-cancel am Spiegel erlaubt")
	}
}

// K1: Die Karte zeigt kein Token-Muster, auch wenn der Agent eines liefert (das PDH schwärzt zusätzlich).
func TestCloudflaredCardRedactsTokens(t *testing.T) {
	jwt := "eyJhIjoiYWJjZGVmZ2hpamts+bW5vcHFy/c3R1dnd4eXo="
	status := cfdStatus(map[string]any{
		"newer": true, "latest": "2026.12.0",
		"failed":      []any{map[string]any{"version": "2026.12.0", "reason": "Fehler --token geheim123 " + jwt, "at": cfdTestAt}},
		"console_cmd": "sudo cloudflared --token geheim123 run",
		"last_run": map[string]any{"id": "x", "kind": "update", "from": "2026.11.2", "to": "2026.12.0", "outcome": "zurueck",
			"message": "token: geheim123", "journal": "start --token \"geheim 123\" " + jwt, "console_cmd": "TUNNEL_TOKEN=geheim123", "at": cfdTestAt},
	})
	h, _ := cfdTestHandler(t, status)
	out := cfdRender(t, h)
	cfdHasNot(t, "Karte", out, "geheim", "eyJhIjoi", "123")
}

// K3: „Zurück zu …“ schickt die gezeigte Vorgängerversion mit; die Rückfrage hängt an ihr.
func TestCloudflaredRollbackBoundToShownVersion(t *testing.T) {
	status := cfdStatus(nil) // previous: 2026.11.1
	h, a := cfdTestHandler(t, status)
	out := cfdRender(t, h)
	m := regexp.MustCompile(`(?s)cloudflared/rollback".*?</form>`).FindString(out)
	if !strings.Contains(m, `name="version" value="2026.11.1"`) {
		t.Fatalf("Formular ohne die gezeigte Version: %q", m)
	}
	// ohne und mit ungültiger Version wird der Agent nicht gerufen
	for _, v := range []string{"", "latest", "2026.11.1; rm", "2026.13.0"} {
		_, _ = cfdPost(h.CloudflaredRollbackWeb, "/admin/server-config/cloudflared/rollback", url.Values{"version": {v}})
		if a.callsTo("POST") != 0 {
			t.Errorf("Version %q: Agent gerufen %v", v, a.callList())
		}
	}
	a.replies["POST /v1/cloudflared/rollback"] = fakeReply{200, `{"ok":true,"job":{"id":"j"}}`}
	_, _ = cfdPost(h.CloudflaredRollbackWeb, "/admin/server-config/cloudflared/rollback", url.Values{"version": {"2026.11.1"}})
	if body, ok := a.called("POST /v1/cloudflared/rollback"); !ok || !strings.Contains(body, `"version":"2026.11.1"`) {
		t.Fatalf("Version nicht an den Agenten gesendet: %v %q", ok, body)
	}
	// Rückfrage: Token und Formular tragen die Version, ein Token für eine andere Version gilt nicht
	a.replies["POST /v1/cloudflared/rollback"] = fakeReply{409, `{"ok":false,"confirm":true,"error":"Festgehalten. Trotzdem?"}`}
	_, out = cfdPost(h.CloudflaredRollbackWeb, "/admin/server-config/cloudflared/rollback", url.Values{"version": {"2026.11.1"}})
	cfdHas(t, "Rückfrage", out, `value="2026.11.1"`)
	tok := cfdToken(out)
	if tok == "" || cfdAskConsume("a1", "rollback", "2026.11.0", tok) {
		t.Errorf("Token ohne Bindung an die Version (%q)", tok)
	}
	// der Agent lehnt ein verändertes Ziel ab: die Karte zeigt die Meldung
	a.replies["POST /v1/cloudflared/rollback"] = fakeReply{409, `{"ok":false,"error":"Rückfallziel hat sich geändert – Karte neu laden"}`}
	_, out = cfdPost(h.CloudflaredRollbackWeb, "/admin/server-config/cloudflared/rollback", url.Values{"version": {"2026.11.1"}})
	cfdHas(t, "Ziel geändert", out, "Rückfallziel hat sich geändert")
}
