package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"pdh/internal/ha"
)

// Karte „Zusatzdienste und Updates“ (service_update.go): Attrappe des Update-Agenten und der Rechte
// (mwHandler wie bei cloudflared), kein Socket, keine Datenbank.

func svuItemJSON(over map[string]any) map[string]any {
	m := map[string]any{
		"key": "pdh-admin-n8n", "title": "n8n", "art": "pdh-script", "reason": "", "image": "n8nio/n8n:1.70.0", "running": true,
		"installed": "1.70.0", "prog_version": "", "latest": "1.70.0", "latest_at": "0001-01-01T00:00:00Z", "target": "", "auto_target": "",
		"moving": false, "major": false, "state": "aktuell", "auto": false, "auto_at": "0001-01-01T00:00:00Z", "waiting": false,
		"failed": nil, "previous": "", "checked_at": cfdTestAt, "check_err": "", "last_run": nil,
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
		"job": nil, "last_run": nil, "broken": []string{}, "newer": 0, "err": "", "checked_at": cfdTestAt,
	}
	for k, v := range over {
		m[k] = v
	}
	raw, _ := json.Marshal(m)
	return string(raw)
}

func svuTestHandler(t *testing.T, status string, deny ...string) (*Handler, *mwAgent) {
	t.Helper()
	svuJobSeen.Store(0)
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

func TestServiceUpdateCardStates(t *testing.T) {
	neu := svuItemJSON(map[string]any{"state": "neu", "latest": "1.71.0", "target": "1.71.0", "auto_target": "1.71.0", "latest_at": cfdTestAt})
	cases := []struct {
		name  string
		over  map[string]any
		items []map[string]any
		state string
		has   []string
		not   []string
	}{
		{"aktuell", nil, nil, "aktuell", []string{"Alle Dienste sind aktuell", "Jetzt prüfen", "n8n"}, []string{"Jetzt aktualisieren"}},
		{"neu", map[string]any{"newer": 1}, []map[string]any{neu}, "neu", []string{"Für 1 Dienst ist ein Update verfügbar", "Jetzt aktualisieren", `name="version" value="1.71.0"`, `name="service" value="pdh-admin-n8n"`, "Das PDH kopiert vorher"}, []string{"Hauptversion – Hinweise", "neue Hauptversion"}},
		{"Hauptversion", map[string]any{"newer": 1}, []map[string]any{svuItemJSON(map[string]any{"state": "hauptversion", "major": true, "latest": "2.0.0", "target": "2.0.0"})}, "neu",
			[]string{"Hauptversion – Hinweise des Herstellers lesen", "nur auf Knopfdruck"}, nil},
		{"gescheitert", map[string]any{"newer": 1}, []map[string]any{svuItemJSON(map[string]any{"state": "gescheitert", "latest": "1.71.0", "target": "1.71.0",
			"failed": map[string]any{"version": "1.71.0", "reason": "Der Dienst läuft nach 3 Minuten nicht richtig", "at": cfdTestAt}})}, "neu",
			[]string{"1.71.0 ist gescheitert", "nicht von selbst wieder ein", "Jetzt aktualisieren"}, nil},
		{"Zurück", nil, []map[string]any{svuItemJSON(map[string]any{"previous": "1.69.0"})}, "aktuell", []string{"Zurück zu 1.69.0", "nicht zurückgesetzt", "Vorige Version"}, nil},
		{"nur melden", nil, []map[string]any{svuItemJSON(map[string]any{"art": "nur-melden", "state": "nur-melden", "reason": "Dieser Container wurde nicht vom PDH angelegt"})}, "aktuell",
			[]string{"nur Anzeige", "nicht vom PDH angelegt"}, []string{"Jetzt aktualisieren", "Automatisch im Wartungsfenster"}},
		{"Compose nur melden", nil, []map[string]any{svuItemJSON(map[string]any{"art": "compose", "state": "neu", "target": "1.71.0", "latest": "1.71.0"})}, "aktuell",
			[]string{"von Hand", "Docker Compose"}, []string{"Jetzt aktualisieren", "Automatisch", "Zurück zu"}},
		{"läuft", map[string]any{"job": map[string]any{"id": "j", "kind": "update", "service": "pdh-admin-n8n", "title": "n8n", "step": "tauschen", "step_text": "Neue Version wird eingespielt", "from": "1.70.0", "to": "1.71.0", "started_at": cfdTestAt}},
			nil, "laeuft", []string{"n8n wird aktualisiert: Neue Version wird eingespielt", `hx-trigger="every 5s"`}, []string{"Jetzt prüfen", "Jetzt aktualisieren"}},
		{"gestört", map[string]any{"broken": []string{"n8n"}}, nil, "gestoert", []string{"Gestört nach einem Update: n8n"}, nil},
		{"leer", map[string]any{"items": []any{}}, nil, "leer", []string{"keine Zusatzdienste gefunden"}, nil},
		{"Docker", map[string]any{"docker": true, "available": false, "reason": "Im Docker-Betrieb nicht verfügbar"}, nil, "docker", []string{"Docker"}, []string{"Jetzt aktualisieren", "Jetzt prüfen"}},
		{"Verbund", map[string]any{"cluster": true, "available": false, "reason": "Im Verbund kommt das Update der Zusatzdienste mit einer späteren Version."}, nil, "hinweis",
			[]string{"Im Verbund kommt das Update der Zusatzdienste mit einer späteren Version"}, []string{"Jetzt aktualisieren"}},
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
	svuJobSeen.Store(0)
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

func TestServiceUpdateActionsNeedPermissionEverywhere(t *testing.T) {
	status := svuStatus(map[string]any{"newer": 1}, svuItemJSON(map[string]any{"state": "neu", "target": "1.71.0", "latest": "1.71.0", "previous": "1.69.0"}))
	form := url.Values{"service": {"pdh-admin-n8n"}, "version": {"1.71.0"}}
	routes := func(h *Handler) map[string]http.HandlerFunc {
		return map[string]http.HandlerFunc{"check": h.ServiceUpdateCheckWeb, "start": h.ServiceUpdateStartWeb, "rollback": h.ServiceUpdateRollbackWeb,
			"ask-cancel": h.ServiceUpdateAskCancelWeb}
	}
	// ohne das Recht
	h, a := svuTestHandler(t, status, permServiceUpdate)
	for name, fn := range routes(h) {
		if rec, _ := cfdPost(fn, "/admin/server-config/services/"+name, form); rec.Code != http.StatusForbidden {
			t.Errorf("%s ohne Recht: %d", name, rec.Code)
		}
	}
	if a.callsTo("POST") != 0 {
		t.Errorf("Agent ohne Recht gerufen: %v", a.callList())
	}
	// Recht nur in einer Abteilung
	h, a = svuTestHandler(t, status)
	h.osAllHook = func(*http.Request, string) bool { return false }
	for name, fn := range routes(h) {
		if rec, _ := cfdPost(fn, "/admin/server-config/services/"+name, form); rec.Code != http.StatusForbidden {
			t.Errorf("%s mit Abteilungsrecht: %d", name, rec.Code)
		}
	}
	if a.callsTo("POST") != 0 {
		t.Errorf("Agent bei Abteilungsrecht gerufen: %v", a.callList())
	}
	// ohne Server-Einstellungen: auch die Karte selbst
	h, a = svuTestHandler(t, status, "system.server_config")
	for name, fn := range routes(h) {
		if rec, _ := cfdPost(fn, "/admin/server-config/services/"+name, form); rec.Code != http.StatusForbidden {
			t.Errorf("%s ohne server_config: %d", name, rec.Code)
		}
	}
	if rec, _ := cfdPost(h.ServiceUpdateCardWeb, "/admin/server-config/services/card", nil); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "" {
		t.Errorf("Karte ohne server_config: %d %q", rec.Code, rec.Body.String())
	}
	// ohne das Recht Zusatzdienste aktualisieren gibt es die Karte ebenso nicht (leer, kein Knopf)
	h2, _ := svuTestHandler(t, status, permServiceUpdate)
	if rec, _ := cfdPost(h2.ServiceUpdateCardWeb, "/admin/server-config/services/card", nil); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "" {
		t.Errorf("Karte ohne service_update: %d %q", rec.Code, rec.Body.String())
	}
	if len(a.callList()) != 0 {
		t.Errorf("Agent gerufen: %v", a.callList())
	}
	// Karte ohne das Recht: Hinweis, keine Knöpfe, aber der Stand
	h, _ = svuTestHandler(t, status, permServiceUpdate)
	out := svuRender(t, h)
	cfdHas(t, "ohne Recht", out, "Zusatzdienste aktualisieren", "n8n")
	cfdHasNot(t, "ohne Recht", out, "Jetzt aktualisieren", "Jetzt prüfen", "Zurück zu")
}

func TestServiceUpdateStartPassesOnly(t *testing.T) {
	status := svuStatus(nil, svuItemJSON(map[string]any{"state": "neu", "target": "1.71.0", "latest": "1.71.0"}))
	h, a := svuTestHandler(t, status)
	a.replies["POST /v1/services/job/start"] = fakeReply{200, `{"ok":true,"job":{"id":"j"}}`}
	// ungültige Eingaben erreichen den Agenten nie
	for _, f := range []url.Values{
		{"service": {"../etc"}, "version": {"1.71.0"}}, {"service": {"n8n"}, "version": {"1.71.0; rm -rf"}},
		{"service": {""}, "version": {"1.71.0"}}, {"service": {"n8n"}, "version": {""}}, {"service": {"n8n"}, "version": {"digest:xyz"}},
	} {
		_, out := cfdPost(h.ServiceUpdateStartWeb, "/admin/server-config/services/start", f)
		if !strings.Contains(out, "ungültig") {
			t.Errorf("%v: %s", f, out)
		}
	}
	if a.callsTo("POST") != 0 {
		t.Fatalf("Agent bei ungültiger Eingabe gerufen: %v", a.callList())
	}
	_, out := cfdPost(h.ServiceUpdateStartWeb, "/admin/server-config/services/start", url.Values{"service": {"pdh-admin-n8n"}, "version": {"1.71.0"}})
	if !strings.Contains(out, "Die Aktualisierung wurde gestartet.") {
		t.Errorf("Meldung: %s", out)
	}
	body, _ := a.called("POST /v1/services/job/start")
	for _, w := range []string{`"service":"pdh-admin-n8n"`, `"version":"1.71.0"`, `"force":false`, `"by":`} {
		if !strings.Contains(body, w) {
			t.Errorf("Körper ohne %s: %s", w, body)
		}
	}
	// digest-Ziel eines beweglichen Tags ist gültig
	_, _ = cfdPost(h.ServiceUpdateStartWeb, "/admin/server-config/services/start", url.Values{"service": {"pdh-admin-n8n"}, "version": {"digest:abcdef123456"}})
	if a.callsTo("POST /v1/services/job/start") != 2 {
		t.Errorf("digest abgewiesen: %v", a.callList())
	}
}

func TestServiceUpdateAskAndForce(t *testing.T) {
	status := svuStatus(nil, svuItemJSON(map[string]any{"state": "hauptversion", "major": true, "target": "2.0.0", "latest": "2.0.0"}))
	h, a := svuTestHandler(t, status)
	a.replies["POST /v1/services/job/start"] = fakeReply{409, `{"ok":false,"confirm":true,"token":"agenttok123","error":"Das ist eine neue Hauptversion – wirklich fortfahren?"}`}
	_, out := cfdPost(h.ServiceUpdateStartWeb, "/admin/server-config/services/start", url.Values{"service": {"pdh-admin-n8n"}, "version": {"2.0.0"}})
	cfdHas(t, "Rückfrage", out, "Das ist eine neue Hauptversion – wirklich fortfahren?", "Trotzdem fortfahren", `name="force" value="1"`, `name="service" value="pdh-admin-n8n"`, `name="version" value="2.0.0"`,
		`hx-post="/admin/server-config/services/start"`)
	uid := getUser(mwReq("/", nil)).ID
	ask, ok := updateAskGet(svuAskPrefix + uid)
	if !ok {
		t.Fatal("Rückfrage nicht gemerkt")
	}
	// falscher Token, falscher Dienst, falsche Version: kein force
	a.mu.Lock()
	a.calls, a.bodies = nil, nil
	a.mu.Unlock()
	a.replies["POST /v1/services/job/start"] = fakeReply{200, `{"ok":true}`}
	for _, f := range []url.Values{
		{"service": {"pdh-admin-n8n"}, "version": {"2.0.0"}, "force": {"1"}, "token": {"fremd"}},
		{"service": {"anderer"}, "version": {"2.0.0"}, "force": {"1"}, "token": {ask.Token}},
		{"service": {"pdh-admin-n8n"}, "version": {"2.0.1"}, "force": {"1"}, "token": {ask.Token}},
	} {
		_, _ = cfdPost(h.ServiceUpdateStartWeb, "/admin/server-config/services/start", f)
	}
	for _, b := range a.bodies {
		if strings.Contains(b, `"force":true`) {
			t.Errorf("force ohne gültige Rückfrage: %s", b)
		}
	}
	a.mu.Lock()
	a.calls, a.bodies = nil, nil
	a.mu.Unlock()
	_, _ = cfdPost(h.ServiceUpdateStartWeb, "/admin/server-config/services/start", url.Values{"service": {"pdh-admin-n8n"}, "version": {"2.0.0"}, "force": {"1"}, "token": {ask.Token}})
	if body, _ := a.called("POST /v1/services/job/start"); !strings.Contains(body, `"force":true`) {
		t.Errorf("force mit richtigem Token: %q", body)
	} else if !strings.Contains(body, `"token":"agenttok123"`) {
		t.Errorf("Token des Agenten nicht weitergereicht: %q", body)
	}
	if svuAskConsume(uid, svuActStart, "pdh-admin-n8n", "2.0.0", ask.Token) {
		t.Error("Token zweimal verwendbar")
	}
	// „Abbrechen“ verwirft die Rückfrage, ein falscher Token nicht
	svuAskPut(uid, "x", svuActStart, "pdh-admin-n8n", "2.0.0")
	ask, _ = updateAskGet(svuAskPrefix + uid)
	_, _ = cfdPost(h.ServiceUpdateAskCancelWeb, "/admin/server-config/services/ask-cancel", url.Values{"token": {"falsch"}})
	if _, ok := updateAskGet(svuAskPrefix + uid); !ok {
		t.Error("falscher Token hat die Rückfrage verworfen")
	}
	_, _ = cfdPost(h.ServiceUpdateAskCancelWeb, "/admin/server-config/services/ask-cancel", url.Values{"token": {ask.Token}})
	if _, ok := updateAskGet(svuAskPrefix + uid); ok {
		t.Error("Abbrechen hat die Rückfrage nicht verworfen")
	}
	// die Rückfrage der cloudflared-Karte gilt hier nicht
	cfdAskPut(uid, "x", "install", "2026.12.0")
	if svuAskConsume(uid, svuActStart, "pdh-admin-n8n", "2.0.0", "egal") {
		t.Error("fremde Rückfrage gilt")
	}
	updateAskConsume(cfdAskPrefix+uid, "")
}

func TestServiceUpdateGateRules(t *testing.T) {
	for _, p := range []string{"check", "start", "rollback", "ask-cancel"} {
		_, perm, refType, _, ok := matchGate("POST", "/admin/server-config/services/"+p)
		if !ok || perm != permServiceUpdate || refType != gateEverywhere {
			t.Errorf("%s: Gate %q %q %v", p, perm, refType, ok)
		}
	}
	if _, _, _, _, ok := matchGate("POST", "/admin/server-config/services/card"); ok {
		t.Error("die Karte (GET) hat keine Schreibregel")
	}
}

func TestServiceUpdateWarnAndPending(t *testing.T) {
	st := &svuAgentStatus{Broken: []string{"Grafana", "n8n"}}
	if w := svuWarnText(st); !strings.Contains(w, "Zusatzdienst gestört: Grafana, n8n") {
		t.Errorf("Warnung: %q", w)
	}
	if svuWarnText(&svuAgentStatus{}) != "" || svuWarnText(nil) != "" {
		t.Error("ohne gestörte Dienste keine Warnung")
	}
	h, a := svuTestHandler(t, svuStatus(map[string]any{"broken": []string{"n8n"}}, svuItemJSON(map[string]any{"state": "neu", "target": "1.71.0"}),
		svuItemJSON(map[string]any{"key": "whoami", "title": "whoami", "art": "nur-melden", "state": "nur-melden", "target": "v2"})))
	h.svuWatchOnce(context.Background())
	if !strings.Contains(h.svuWarnGet(), "n8n") {
		t.Errorf("Warnung nicht gesetzt: %q", h.svuWarnGet())
	}
	if !h.svuUpdateFor("n8n") || !h.svuUpdateFor("N8N") || h.svuUpdateFor("N8N Workflows") || h.svuUpdateFor("whoami") || h.svuUpdateFor("ab") || h.svuUpdateFor("Grafana") {
		t.Error("Schild nur für Dienste mit Update, nie für nur-melden")
	}
	// Agent antwortet nicht: die Warnung bleibt, nach 10 Minuten wird sie zum Hinweis
	a.replies["GET /v1/services/status"] = fakeReply{500, "x"}
	h.svuWatchOnce(context.Background())
	if !strings.Contains(h.svuWarnGet(), "n8n") {
		t.Errorf("Warnung darf kurz stehen bleiben: %q", h.svuWarnGet())
	}
	h.svuOKAt.Store(time.Now().Add(-11 * time.Minute).UnixNano())
	h.svuWatchOnce(context.Background())
	if h.svuWarnGet() != svuSilentText {
		t.Errorf("nach 10 Minuten Schweigen: %q", h.svuWarnGet())
	}
	// alter Agent (404): keine Warnung, kein Schild
	a.replies["GET /v1/services/status"] = fakeReply{404, "x"}
	h.svuWatchOnce(context.Background())
	if h.svuWarnGet() != "" || h.svuUpdateFor("n8n") {
		t.Error("alter Agent: Zustand nicht geräumt")
	}
}

// Router-Test: die schreibenden Routen weisen fremde Seiten ab (zusätzlich zum SameSite-Cookie) und erreichen den
// Agenten nur mit dem Recht; der Agent selbst verlangt seinen Schlüssel (siehe svc_s1_test.go im Update-Agenten).
func TestServiceUpdateRoutesRefuseForeignSites(t *testing.T) {
	status := svuStatus(nil)
	h, a := svuTestHandler(t, status)
	a.replies["POST /v1/services/job/start"] = fakeReply{200, `{"ok":true}`}
	form := url.Values{"service": {"pdh-admin-n8n"}, "version": {"1.71.0"}}
	for name, fn := range map[string]http.HandlerFunc{"check": h.ServiceUpdateCheckWeb, "start": h.ServiceUpdateStartWeb,
		"rollback": h.ServiceUpdateRollbackWeb, "ask-cancel": h.ServiceUpdateAskCancelWeb} {
		for _, sfs := range []string{"cross-site", "same-site"} {
			req := mwReq("/admin/server-config/services/"+name, form)
			req.Header.Set("Sec-Fetch-Site", sfs)
			rec := httptest.NewRecorder()
			fn(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s von %s: %d", name, sfs, rec.Code)
			}
		}
	}
	if a.callsTo("POST") != 0 {
		t.Errorf("Agent von fremder Seite gerufen: %v", a.callList())
	}
	// gleiche Seite geht durch
	req := mwReq("/admin/server-config/services/start", form)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	h.ServiceUpdateStartWeb(rec, req)
	if rec.Code != http.StatusOK || a.callsTo("POST /v1/services/job/start") != 1 {
		t.Errorf("same-origin: %d %v", rec.Code, a.callList())
	}
	// die Karte am Terminal / in der Kurzsitzung (coreOpen) gibt es nie: Handler-Prüfung bleibt (svuMayAct enthält coreOpen)
}

// Stufe 1: Die Warnung in der Statusleiste sieht nur, wer auch die Karte sieht (Server-Einstellungen UND das Recht
// überall) – dieselbe Prüfung wie svuMayAct.
func TestServiceUpdateWarnSameCheckAsCard(t *testing.T) {
	h, _ := maintTestHandler(t, ha.UpdateView{})
	h.hasPermHook = func(r *http.Request, perm string) bool { return getUser(r).ID == "admin" }
	everywhere := true
	h.osAllHook = func(r *http.Request, perm string) bool { return everywhere && getUser(r).ID == "admin" }
	h.svuWarn.Store("Zusatzdienst gestört: n8n")
	if m := cfdMaintGet(h, maintToken(t, "admin", time.Now())); m["cfd_warn"] != "Zusatzdienst gestört: n8n" {
		t.Errorf("mit Karte: %v", m)
	}
	if m := cfdMaintGet(h, maintToken(t, "erika", time.Now())); m["cfd_warn"] != nil {
		t.Errorf("ohne Server-Einstellungen: %v", m)
	}
	everywhere = false // Recht nur in einer Abteilung: keine Karte, also auch keine Warnung
	if m := cfdMaintGet(h, maintToken(t, "admin", time.Now())); m["cfd_warn"] != nil {
		t.Errorf("Recht nur in einer Abteilung: %v", m)
	}
}

func TestSvuNormKeepsPunctuation(t *testing.T) {
	if svuNorm(" Grafana ") != "grafana" || svuNorm("Grafana-Statistik") == svuNorm("Grafana Statistik") || svuNorm("n8n.") == svuNorm("n8n") {
		t.Error("Satzzeichen dürfen nicht angeglichen werden")
	}
}

// Compose-Dienste werden nur gemeldet: kein Knopf, die Seite „Dienste“ bekommt trotzdem den Hinweis.
func TestServiceUpdateComposeHasNoButtons(t *testing.T) {
	st := svuStatus(map[string]any{"newer": 1}, svuItemJSON(map[string]any{"art": "compose", "state": "neu", "target": "1.71.0", "latest": "1.71.0", "previous": "1.69.0"}))
	h, _ := svuTestHandler(t, st)
	out := svuRender(t, h)
	cfdHasNot(t, "compose", out, "Jetzt aktualisieren", "Zurück zu")
	cfdHas(t, "compose", out, "von Hand")
}