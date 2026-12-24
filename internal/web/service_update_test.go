package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/ha"
)

// Karte „Zusatzdienste und Updates“ (service_update.go): Attrappe des Update-Agenten und der Rechte
// (mwHandler wie bei cloudflared), kein Socket, keine Datenbank. Die Karte meldet nur – es gibt keine Wege
// zum Aktualisieren, Zurücksetzen oder Bestätigen mehr.

func svuItemJSON(over map[string]any) map[string]any {
	m := map[string]any{
		"key": "pdh-admin-n8n", "title": "n8n", "art": "compose", "reason": "", "image": "n8nio/n8n:1.70.0", "running": true,
		"installed": "1.70.0", "prog_version": "", "latest": "1.70.0", "latest_at": "0001-01-01T00:00:00Z", "target": "",
		"moving": false, "major": false, "state": "aktuell", "checked_at": cfdTestAt, "check_err": "", "steps": nil, "steps_err": "",
	}
	for k, v := range over {
		m[k] = v
	}
	return m
}

func svuStatus(over map[string]any, items ...map[string]any) string {
	if len(items) == 0 {
		items = []map[string]any{svuItemJSON(nil)}
	}
	m := map[string]any{
		"ok": true, "available": true, "cluster": false, "docker": false, "reason": "", "items": items,
		"newer": 0, "err": "", "checked_at": cfdTestAt,
	}
	for k, v := range over {
		m[k] = v
	}
	// Zahlen und Namen wie in der Kurzantwort des Agenten (alle Dienste mit neuer Version, auch „nur Anzeige“)
	pending := []string{}
	total, unsure := 0, 0
	if its, ok := m["items"].([]map[string]any); ok {
		for _, it := range its {
			total++
			switch it["state"] {
			case "neu", "hauptversion":
				pending = append(pending, it["title"].(string))
			case "ungeprueft", "pruefung-fehlgeschlagen", "nur-melden":
				unsure++
			}
		}
	}
	for k, v := range map[string]any{"pending": pending, "total": total, "unsure": unsure} {
		if _, set := over[k]; !set {
			m[k] = v
		}
	}
	raw, _ := json.Marshal(m)
	return string(raw)
}

func svuTestHandler(t *testing.T, status string, deny ...string) (*Handler, *mwAgent) {
	t.Helper()
	h := mwHandler(deny...)
	h.tmpl = loadTestTemplates(t)
	h.osAllHook = func(r *http.Request, perm string) bool { return h.hasPerm(r, perm) }
	a := &mwAgent{replies: map[string]fakeReply{"GET /v1/services/status": {200, status}}}
	startMWAgent(t, h, a)
	return h, a
}

func svuRender(t *testing.T, h *Handler) string {
	t.Helper()
	v := h.svuViewFor(context.Background(), mwReq("/admin/server-config/services/card", nil))
	return renderFragment(t, loadTestTemplates(t), "service-update-card", v)
}

func svuState(out string) string {
	m := regexp.MustCompile(`data-svu-state="([^"]*)"`).FindStringSubmatch(out)
	if m == nil {
		return ""
	}
	return m[1]
}

// svuNewItem: ein Dienst mit neuer Version und fertigen Schritten wie vom Agenten.
func svuNewItem() map[string]any {
	return svuItemJSON(map[string]any{"state": "neu", "latest": "1.71.0", "target": "1.71.0", "latest_at": cfdTestAt,
		"steps": []map[string]any{
			{"label": "Ordner öffnen", "cmd": "cd '/opt/pdh/n8n'", "text": "", "optional": false},
			{"label": "Datensicherung", "cmd": "sudo tar -czf '/root/n8n.tgz' '/opt/pdh/n8n'", "text": "", "optional": true},
			{"label": "Version eintragen", "cmd": "", "text": "Trage in der Compose-Datei hinter image: die Version 1.71.0 ein.", "optional": false},
			{"label": "Neu starten", "cmd": "docker compose pull 'n8n' && docker compose up -d 'n8n'", "text": "", "optional": false},
		}})
}

func TestServiceUpdateCardStates(t *testing.T) {
	cases := []struct {
		name  string
		over  map[string]any
		items []map[string]any
		state string
		has   []string
		not   []string
	}{
		{"aktuell", nil, nil, "aktuell", []string{"Alle Dienste sind aktuell", "Jetzt prüfen", "n8n"}, []string{"Alle Befehle kopieren", "<pre"}},
		{"neu", map[string]any{"newer": 1}, []map[string]any{svuNewItem()}, "neu",
			[]string{"Für 1 Dienst ist ein Update verfügbar", "Update verfügbar", "1.71.0", "cd &#39;/opt/pdh/n8n&#39;", "Kopieren",
				"Grafana, code-server, n8n und pgAdmin aktualisiert das PDH selbst", `href="/help#hb-svc-von-hand"`, "So aktualisierst du einen Dienst von Hand",
				"Trage in der Compose-Datei hinter image:", "(optional)", "data-svu-optional"},
			[]string{"Alle Befehle kopieren", "data-svu-copy-all", "Jetzt aktualisieren", "Zurück zu", "Trotzdem fortfahren", "hx-confirm", `name="version"`, "/services/start", "/services/rollback"}},
		{"Hauptversion", map[string]any{"newer": 1}, []map[string]any{svuItemJSON(map[string]any{"state": "hauptversion", "major": true, "latest": "2.0.0", "target": "2.0.0"})}, "neu",
			[]string{"Hauptversion – Hinweise des Herstellers lesen"}, []string{"nur auf Knopfdruck"}},
		{"Prüfung fehlgeschlagen", map[string]any{}, []map[string]any{svuItemJSON(map[string]any{"state": "pruefung-fehlgeschlagen", "check_err": "Die Registry antwortet nicht"})}, "pruefung",
			[]string{"Prüfung fehlgeschlagen", "Bei 1 Dienst ist die Prüfung auf neue Versionen fehlgeschlagen", "Die Registry antwortet nicht"}, []string{"Alle Dienste sind aktuell", "<pre"}},
		{"nur melden", nil, []map[string]any{svuItemJSON(map[string]any{"art": "nur-melden", "state": "nur-melden", "reason": "Dieser Container wurde nicht vom PDH angelegt"})}, "teilweise",
			[]string{"nur Anzeige", "nicht vom PDH angelegt", "1 Dienst lässt sich nicht prüfen"}, []string{"<pre", "Alle Befehle kopieren", "Alle Dienste sind aktuell"}},
		{"teils ungeprüft", nil, []map[string]any{svuItemJSON(nil), svuItemJSON(map[string]any{"key": "b", "title": "pgAdmin", "state": "ungeprueft", "checked_at": "0001-01-01T00:00:00Z"})}, "ungeprueft",
			[]string{"Bei 1 Dienst steht die Prüfung noch aus", "noch nicht geprüft"}, []string{"Alle Dienste sind aktuell"}},
		{"alle ungeprüft", map[string]any{"checked_at": "0001-01-01T00:00:00Z"}, []map[string]any{svuItemJSON(map[string]any{"state": "ungeprueft", "checked_at": "0001-01-01T00:00:00Z"})}, "ungeprueft",
			[]string{"Noch nicht geprüft."}, []string{"Alle Dienste sind aktuell"}},
		{"Pflichtschritt", map[string]any{"newer": 1}, []map[string]any{svuItemJSON(map[string]any{"state": "neu", "latest": "1.71.0", "target": "1.71.0", "steps": []map[string]any{
			{"label": "Zuerst: neue Version eintragen", "cmd": "", "text": "Pflicht, von Hand: Ändere die Zeile.", "optional": false, "manual": true},
			{"label": "Neu starten", "cmd": "docker compose pull -- 'n8n'", "text": "", "optional": false}}})}, "neu",
			[]string{"Pflicht, von Hand", "Führe zuerst den Pflichtschritt von Hand aus", "docker compose pull -- &#39;n8n&#39;"}, []string{"Alle Befehle kopieren", "data-svu-copy-all"}},
		{"Befehl nicht darstellbar", map[string]any{"newer": 1}, []map[string]any{svuItemJSON(map[string]any{"state": "neu", "target": "1.71.0", "latest": "1.71.0", "steps_err": "Befehl nicht sicher darstellbar"})}, "neu",
			[]string{"Befehl nicht sicher darstellbar"}, []string{"<pre", "Alle Befehle kopieren"}},
		{"leer", map[string]any{"items": []any{}}, nil, "leer", []string{"keine Zusatzdienste gefunden"}, nil},
		{"Docker", map[string]any{"docker": true, "available": false, "reason": "Im Docker-Betrieb nicht verfügbar"}, nil, "docker", []string{"Docker"}, []string{"Jetzt prüfen", "<pre"}},
		{"Verbund", map[string]any{"cluster": true, "newer": 1}, []map[string]any{svuNewItem()}, "neu",
			[]string{"Im Verbund gilt die Karte nur für diesen Server und es gibt keinen Knopf."}, []string{"Jetzt aktualisieren", "beim PDH-Update mit aktualisieren"}},
		{"Docker nicht lesbar", map[string]any{"err": "Docker lässt sich nicht abfragen: x", "items": []any{}}, nil, "fehler", []string{"Docker lässt sich nicht abfragen"}, nil},
	}
	for _, c := range cases {
		h, _ := svuTestHandler(t, svuStatus(c.over, c.items...))
		out := svuRender(t, h)
		if got := svuState(out); got != c.state {
			t.Errorf("%s: Zustand %q, erwartet %q", c.name, got, c.state)
		}
		cfdHas(t, c.name, out, c.has...)
		cfdHasNot(t, c.name, out, c.not...)
		for _, bad := range []string{"rgb(", "var(--red", "var(--amber", "var(--green", "hx-confirm", "#fff", "#000"} {
			if strings.Contains(out, bad) {
				t.Errorf("%s: enthält %q", c.name, bad)
			}
		}
	}
	// Agent: nicht eingerichtet, antwortet nicht, zu alt
	h := mwHandler()
	h.osAllHook = func(*http.Request, string) bool { return true }
	out := renderFragment(t, loadTestTemplates(t), "service-update-card", h.svuViewFor(context.Background(), mwReq("/", nil)))
	if svuState(out) != "kein-agent" || !strings.Contains(out, "Der Update-Agent ist nicht eingerichtet.") {
		t.Errorf("kein Agent: %q", svuState(out))
	}
	h, a := svuTestHandler(t, "")
	a.replies["GET /v1/services/status"] = fakeReply{500, "kaputt"}
	if out = svuRender(t, h); svuState(out) != "agent-weg" || strings.Contains(out, "kaputt") {
		t.Errorf("Agent antwortet nicht: %q", svuState(out))
	}
	a.replies["GET /v1/services/status"] = fakeReply{404, "not found"}
	if out = svuRender(t, h); svuState(out) != "agent-alt" || !strings.Contains(out, "zu alt") {
		t.Errorf("Agent 404: %q", svuState(out))
	}
}

// Ein Befehl mit HTML-Zeichen wird nie als Markup ausgegeben.
func TestServiceUpdateCommandIsEscaped(t *testing.T) {
	it := svuItemJSON(map[string]any{"state": "neu", "target": "1.71.0", "latest": "1.71.0",
		"steps": []map[string]any{{"label": "x", "cmd": `echo '<script>alert(1)</script>' "&"`, "text": "", "optional": false}}})
	h, _ := svuTestHandler(t, svuStatus(map[string]any{"newer": 1}, it))
	out := svuRender(t, h)
	if strings.Contains(out, "<script>alert(1)") || !strings.Contains(out, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Errorf("Befehl nicht maskiert: %s", out)
	}
}

// Ohne das Recht sieht die Person weder Befehle noch Knöpfe – nur den Hinweis.
func TestServiceUpdateNoCommandsWithoutRight(t *testing.T) {
	status := svuStatus(map[string]any{"newer": 1}, svuNewItem())
	h, _ := svuTestHandler(t, status, permServiceUpdate)
	out := svuRender(t, h)
	cfdHas(t, "ohne Recht", out, "Updates der Zusatzdienste sehen", "n8n")
	cfdHasNot(t, "ohne Recht", out, "<pre", "cd &#39;/opt/pdh/n8n&#39;", "data-svu-copy-all", "data-svu-cmd", "Jetzt prüfen", "docker compose")
}

func TestServiceUpdateActionsNeedPermissionEverywhere(t *testing.T) {
	status := svuStatus(map[string]any{"newer": 1}, svuNewItem())
	form := url.Values{}
	// ohne das Recht
	h, a := svuTestHandler(t, status, permServiceUpdate)
	if rec, _ := cfdPost(h.ServiceUpdateCheckWeb, "/admin/server-config/services/check", form); rec.Code != http.StatusForbidden {
		t.Errorf("check ohne Recht: %d", rec.Code)
	}
	if a.callsTo("POST") != 0 {
		t.Errorf("Agent ohne Recht gerufen: %v", a.callList())
	}
	// Recht nur in einer Abteilung
	h, a = svuTestHandler(t, status)
	h.osAllHook = func(*http.Request, string) bool { return false }
	if rec, _ := cfdPost(h.ServiceUpdateCheckWeb, "/admin/server-config/services/check", form); rec.Code != http.StatusForbidden {
		t.Errorf("check mit Abteilungsrecht: %d", rec.Code)
	}
	if a.callsTo("POST") != 0 {
		t.Errorf("Agent bei Abteilungsrecht gerufen: %v", a.callList())
	}
	// ohne Server-Einstellungen: auch die Karte selbst
	h, a = svuTestHandler(t, status, "system.server_config")
	if rec, _ := cfdPost(h.ServiceUpdateCheckWeb, "/admin/server-config/services/check", form); rec.Code != http.StatusForbidden {
		t.Errorf("check ohne server_config: %d", rec.Code)
	}
	if rec, _ := cfdPost(h.ServiceUpdateCardWeb, "/admin/server-config/services/card", nil); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "" {
		t.Errorf("Karte ohne server_config: %d %q", rec.Code, rec.Body.String())
	}
	// ohne das Recht auf die Updates gibt es die Karte ebenso nicht (leer)
	h2, _ := svuTestHandler(t, status, permServiceUpdate)
	if rec, _ := cfdPost(h2.ServiceUpdateCardWeb, "/admin/server-config/services/card", nil); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "" {
		t.Errorf("Karte ohne service_update: %d %q", rec.Code, rec.Body.String())
	}
	if len(a.callList()) != 0 {
		t.Errorf("Agent gerufen: %v", a.callList())
	}
	// Kurzsitzung (Leitstand-Besuch): auch mit allen Rechten keine Karte
	h3, a3 := svuTestHandler(t, status)
	req := mwReq("/admin/server-config/services/check", form)
	req.AddCookie(&http.Cookie{Name: boardVisitCookie, Value: "1"})
	rec := httptest.NewRecorder()
	h3.ServiceUpdateCheckWeb(rec, req)
	if rec.Code != http.StatusForbidden || a3.callsTo("POST") != 0 {
		t.Errorf("check in der Kurzsitzung: %d %v", rec.Code, a3.callList())
	}
}

// Am Spiegel gibt es „Jetzt prüfen“ (liest nur die Registries); andere Schreibwege der Karte gibt es nicht.
func TestServiceUpdateCheckAllowedAtMirror(t *testing.T) {
	if !mirrorAllowedWrite("/admin/server-config/services/check") {
		t.Error("Jetzt prüfen muss am Spiegel gehen – sonst wäre der Knopf da, aber gesperrt")
	}
	for _, p := range []string{"start", "rollback", "ask-cancel", "card", "update", "config"} {
		if mirrorAllowedWrite("/admin/server-config/services/" + p) {
			t.Errorf("%s darf am Spiegel nicht gehen", p)
		}
	}
}

func TestServiceUpdateGateRules(t *testing.T) {
	_, perm, refType, _, ok := matchGate("POST", "/admin/server-config/services/check")
	if !ok || perm != permServiceUpdate || refType != gateEverywhere {
		t.Errorf("check: Gate %q %q %v", perm, refType, ok)
	}
	// Aktualisieren und Haken: eigenes Recht, überall
	for _, p := range []string{"update", "config"} {
		_, perm, refType, _, ok := matchGate("POST", "/admin/server-config/services/"+p)
		if !ok || perm != permServiceUpdateRun || refType != gateEverywhere {
			t.Errorf("%s: Gate %q %q %v", p, perm, refType, ok)
		}
	}
	// die alten Wege haben keine Schreibregel, die Karte (GET) auch nicht
	for _, p := range []string{"start", "rollback", "ask-cancel", "card"} {
		if _, _, _, _, ok := matchGate("POST", "/admin/server-config/services/"+p); ok {
			t.Errorf("%s hat noch eine Schreibregel", p)
		}
	}
}

// Router-Test: Handler.Routes() kennt die Karte, die Prüfung, das Aktualisieren und den Haken – keine Wege zum
// Zurücksetzen oder Bestätigen mit Marke (nichts nur versteckt).
func TestServiceUpdateRoutesOnlyReport(t *testing.T) {
	got := map[string]bool{}
	err := chi.Walk((&Handler{}).Routes(), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if strings.Contains(route, "/server-config/services") {
			got[method+" "+route] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"GET /admin/server-config/services/card": true, "POST /admin/server-config/services/check": true,
		"POST /admin/server-config/services/update": true, "POST /admin/server-config/services/config": true}
	for k := range want {
		if !got[k] {
			t.Errorf("Weg fehlt: %s", k)
		}
	}
	for k := range got {
		if !want[k] {
			t.Errorf("unerwarteter Weg: %s", k)
		}
	}
}

func TestServiceUpdateWarnAndPending(t *testing.T) {
	st := &svuAgentStatus{Pending: []string{"Grafana", "n8n", "whoami"}}
	if w := svuWarnText(st); w != "Update verfügbar für Zusatzdienste: Grafana, n8n, whoami – Server-Einstellungen › Cloudflare-Tunnel" {
		t.Errorf("Hinweis: %q", w)
	}
	if svuWarnText(&svuAgentStatus{}) != "" || svuWarnText(nil) != "" {
		t.Error("ohne neue Version kein Hinweis")
	}
	h, a := svuTestHandler(t, svuStatus(map[string]any{"newer": 3}, svuItemJSON(map[string]any{"state": "neu", "target": "1.71.0"}),
		svuItemJSON(map[string]any{"key": "whoami", "title": "whoami", "art": "nur-melden", "state": "neu", "target": "v2"}),
		svuItemJSON(map[string]any{"key": "pdh-grafana", "title": "Grafana", "state": "hauptversion", "major": true, "target": "12.0.0"}),
		svuItemJSON(map[string]any{"key": "pgadmin", "title": "pgAdmin", "state": "pruefung-fehlgeschlagen"})))
	h.svuWatchOnce(context.Background())
	if a.callsTo("GET /v1/services/status") == 0 {
		t.Errorf("Wächter muss den Stand abfragen: %v", a.callList())
	}
	// Karte und Statusleiste zählen gleich: auch ein Dienst, der nur angezeigt wird (docker run)
	if w := h.svuWarnGet(); !strings.Contains(w, "n8n") || !strings.Contains(w, "Grafana") || !strings.Contains(w, "whoami") || strings.Contains(w, "pgAdmin") {
		t.Errorf("Hinweis nicht gesetzt: %q", w)
	}
	// Agent antwortet nicht: der Hinweis bleibt, nach 10 Minuten wird er zum Hinweis „Stand unbekannt“
	a.replies["GET /v1/services/status"] = fakeReply{500, "x"}
	h.svuWatchOnce(context.Background())
	if !strings.Contains(h.svuWarnGet(), "n8n") {
		t.Errorf("Hinweis darf kurz stehen bleiben: %q", h.svuWarnGet())
	}
	h.svuOKAt.Store(time.Now().Add(-11 * time.Minute).UnixNano())
	h.svuWatchOnce(context.Background())
	if h.svuWarnGet() != svuSilentText {
		t.Errorf("nach 10 Minuten Schweigen: %q", h.svuWarnGet())
	}
	// alter Agent (404): kein Hinweis
	a.replies["GET /v1/services/status"] = fakeReply{404, "x"}
	h.svuWatchOnce(context.Background())
	if h.svuWarnGet() != "" {
		t.Error("alter Agent: Zustand nicht geräumt")
	}
}

// HTTP 200 mit gesetztem Fehler des Agenten ist kein gültiger Stand: Hinweise bleiben, nach 10 Minuten „unbekannt“.
func TestServiceUpdateWatchAgentErrIsNotValid(t *testing.T) {
	h, a := svuTestHandler(t, svuStatus(map[string]any{"newer": 1}, svuNewItem()))
	h.svuWatchOnce(context.Background())
	if !strings.Contains(h.svuWarnGet(), "n8n") {
		t.Fatalf("Ausgangslage: %q", h.svuWarnGet())
	}
	a.replies["GET /v1/services/status"] = fakeReply{200, svuStatus(map[string]any{"err": "Docker lässt sich nicht abfragen: x", "items": []any{}})}
	h.svuWatchOnce(context.Background())
	if !strings.Contains(h.svuWarnGet(), "n8n") {
		t.Errorf("ein Fehler des Agenten darf den Stand nicht überschreiben: %q", h.svuWarnGet())
	}
	h.svuOKAt.Store(time.Now().Add(-11 * time.Minute).UnixNano())
	h.svuWatchOnce(context.Background())
	if h.svuWarnGet() != svuSilentText {
		t.Errorf("nach 10 Minuten „Stand unbekannt“: %q", h.svuWarnGet())
	}
}

// Kartentext: neutral – „die übrigen sind aktuell“ gibt es nicht; Zahlen des Agenten (Total/Unsure) werden mitgezählt.
func TestServiceUpdateCardNeutralText(t *testing.T) {
	h, _ := svuTestHandler(t, svuStatus(map[string]any{"newer": 1},
		svuNewItem(),
		svuItemJSON(map[string]any{"key": "b", "title": "pgAdmin", "state": "ungeprueft", "checked_at": "0001-01-01T00:00:00Z"}),
		svuItemJSON(map[string]any{"key": "c", "title": "whoami", "art": "nur-melden", "state": "nur-melden"})))
	out := svuRender(t, h)
	cfdHas(t, "gemischt", out, "Für 1 Dienst ist ein Update verfügbar.", "Außerdem: 1 nicht geprüft, 1 nur Anzeige.")
	cfdHasNot(t, "gemischt", out, "übrigen sind aktuell")
	// Der Agent zählt einen Dienst mehr als nicht sicher geprüft, als die Zeilen zeigen
	h, _ = svuTestHandler(t, svuStatus(map[string]any{"unsure": 1, "total": 2},
		svuItemJSON(nil), svuItemJSON(map[string]any{"key": "b", "title": "x"})))
	if out = svuRender(t, h); strings.Contains(out, "Alle Dienste sind aktuell") {
		t.Error("Zahlen des Agenten: nicht „alle aktuell“")
	}
}

// „Jetzt prüfen“ meldet nie „Geprüft.“, wenn die Antwort nicht lesbar ist.
func TestServiceUpdateCheckNoFalseSuccess(t *testing.T) {
	h, a := svuTestHandler(t, svuStatus(nil))
	a.replies["POST /v1/services/check"] = fakeReply{200, "kein json"}
	rec, _ := cfdPost(h.ServiceUpdateCheckWeb, "/admin/server-config/services/check", url.Values{})
	if body := rec.Body.String(); strings.Contains(body, "Geprüft.") || !strings.Contains(body, "nicht bestätigt") {
		t.Errorf("unlesbare Antwort: %s", body)
	}
	a.replies["POST /v1/services/check"] = fakeReply{200, svuStatus(map[string]any{"hint": "Die Prüfung wurde abgebrochen – nicht alle Dienste sind geprüft"})}
	rec, _ = cfdPost(h.ServiceUpdateCheckWeb, "/admin/server-config/services/check", url.Values{})
	if body := rec.Body.String(); strings.Contains(body, `data-svu-done="Geprüft.`) || !strings.Contains(body, "abgebrochen") {
		t.Errorf("Hinweis: %s", body)
	}
}

// Router-Test: Die Prüfung erreicht den Agenten nicht von fremden Seiten, und nur mit dem Recht.
func TestServiceUpdateCheckRefusesForeignSites(t *testing.T) {
	h, a := svuTestHandler(t, svuStatus(nil))
	for _, sfs := range []string{"cross-site", "same-site"} {
		req := mwReq("/admin/server-config/services/check", url.Values{})
		req.Header.Set("Sec-Fetch-Site", sfs)
		rec := httptest.NewRecorder()
		h.ServiceUpdateCheckWeb(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("check von %s: %d", sfs, rec.Code)
		}
	}
	if a.callsTo("POST") != 0 {
		t.Errorf("Agent von fremder Seite gerufen: %v", a.callList())
	}
	req := mwReq("/admin/server-config/services/check", url.Values{})
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	h.ServiceUpdateCheckWeb(rec, req)
	if rec.Code != http.StatusOK || a.callsTo("POST /v1/services/check") != 1 {
		t.Errorf("same-origin: %d %v", rec.Code, a.callList())
	}
}

// /wartung/status: Der Hinweis erscheint nur für Personen, die auch die Karte sehen (Server-Einstellungen UND das
// Recht überall), nie in der Kurzsitzung des Leitstands und nie ohne Anmeldung.
func TestServiceUpdateWarnSameCheckAsCard(t *testing.T) {
	const hint = "Update verfügbar für Zusatzdienste: n8n – Server-Einstellungen › Cloudflare-Tunnel"
	h, _ := maintTestHandler(t, ha.UpdateView{})
	h.hasPermHook = func(r *http.Request, perm string) bool { return getUser(r).ID == "admin" }
	everywhere := true
	h.osAllHook = func(r *http.Request, perm string) bool { return everywhere && getUser(r).ID == "admin" }
	h.svuWarn.Store(hint)
	if m := cfdMaintGet(h, maintToken(t, "admin", time.Now())); m["cfd_warn"] != hint {
		t.Errorf("mit Karte: %v", m)
	}
	if m := cfdMaintGet(h, maintToken(t, "erika", time.Now())); m["cfd_warn"] != nil {
		t.Errorf("ohne Server-Einstellungen: %v", m)
	}
	if m := cfdMaintGet(h, ""); m["cfd_warn"] != nil {
		t.Errorf("ohne Anmeldung: %v", m)
	}
	// Kurzsitzung aus dem Leitstand: gleiche Anmeldung, aber mit der Markierung – kein Hinweis
	hd, _ := maintPlain(h)
	tok := maintToken(t, "admin", time.Now())
	rec := maintDo(hd, maintReq{method: "GET", path: "/wartung/status", hdr: map[string]string{"Cookie": "pdh_token=" + tok + "; " + boardVisitCookie + "=1"}})
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	if m["cfd_warn"] != nil {
		t.Errorf("Kurzsitzung: %v", m)
	}
	everywhere = false // Recht nur in einer Abteilung: keine Karte, also auch kein Hinweis
	if m := cfdMaintGet(h, maintToken(t, "admin", time.Now())); m["cfd_warn"] != nil {
		t.Errorf("Recht nur in einer Abteilung: %v", m)
	}
}

// Die Kennungen der Kopierknöpfe hängen am Dienst-Schlüssel (nicht an der Reihenfolge) und sind eindeutig; es gibt keinen
// gemeinsamen „Alle kopieren“-Knopf und kein Schild an den Kacheln der Seite „Dienste“.
func TestServiceUpdateCopyIDsByKey(t *testing.T) {
	a := svuNewItem()
	b := svuItemJSON(map[string]any{"key": "pdh-admin-b", "title": "B", "state": "neu", "target": "2.0.0", "latest": "2.0.0",
		"steps": []map[string]any{{"label": "Eins", "cmd": "echo 1"}, {"label": "Zwei", "cmd": "echo 2"}}})
	h, _ := svuTestHandler(t, svuStatus(map[string]any{"newer": 2}, a, b))
	out := svuRender(t, h)
	for _, id := range []string{`data-svu-id="copy-pdh-admin-n8n-0"`, `data-svu-id="copy-pdh-admin-b-0"`, `data-svu-id="copy-pdh-admin-b-1"`} {
		if strings.Count(out, id) != 1 {
			t.Errorf("%s: %d-mal", id, strings.Count(out, id))
		}
	}
	for _, bad := range []string{"svu-copy-all", "Alle Befehle kopieren"} {
		if strings.Contains(out, bad) {
			t.Errorf("%q darf nicht vorkommen", bad)
		}
	}
	tpl, err := os.ReadFile("../../web/templates/services.gohtml")
	if err != nil || strings.Contains(string(tpl), "svc-badge") || strings.Contains(string(tpl), "UpdateFor") {
		t.Errorf("Seite Dienste: kein Schild an den Kacheln (%v)", err)
	}
}

// Die Rückfrage steht in der Zeile des Dienstes, dessen Knopf gedrückt wurde – oben in der Karte sah sie niemand
// (bei beweglichem Tag wie „latest“ fragt das PDH jedes Mal, das Update schien dann nie einzuspielen).
func TestServiceUpdateAskStandsAtItsService(t *testing.T) {
	v := svuView{CanAct: true, CanRun: true,
		Items: []svuItem{{Key: "grafana", Title: "Grafana"}, {Key: "n8n", Title: "n8n"}},
		Ask:   &svuAsk{Key: "n8n", Title: "n8n", Expect: "digest:ab", Reason: "Trotzdem aktualisieren?"}}
	out := renderFragment(t, loadTestTemplates(t), "service-update-card", v)
	if n := strings.Count(out, "data-svu-ask"); n != 1 {
		t.Fatalf("Rückfrage %d-mal statt einmal", n)
	}
	row := strings.Index(out, `data-svu-item="n8n"`)
	if ask := strings.Index(out, "data-svu-ask"); row < 0 || ask < row {
		t.Errorf("Rückfrage steht nicht in der Zeile von n8n (Zeile %d, Rückfrage %d)", row, ask)
	}
	// Ist der Dienst inzwischen nicht mehr in der Liste, bleibt die Frage oben sichtbar.
	v.Items = []svuItem{{Key: "grafana", Title: "Grafana"}}
	out = renderFragment(t, loadTestTemplates(t), "service-update-card", v)
	if strings.Count(out, "data-svu-ask") != 1 {
		t.Error("Rückfrage ohne passende Zeile fehlt")
	}
}
