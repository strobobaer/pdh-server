package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Knopf „Jetzt aktualisieren“ und Haken „beim PDH-Update mit aktualisieren“ (service_update.go): das neue Recht
// „system.service_update_run“, die Weitergabe an den Update-Agenten (nur Name, Erwartung, Bestätigung) und die
// Darstellung. Die Ausführung selbst ist im Agenten getestet (cmd/update-agent/svc_job_test.go).

func svuRunItem(over map[string]any) map[string]any {
	m := svuNewItem()
	m["managed"], m["can_update"] = true, true
	for k, v := range over {
		m[k] = v
	}
	return m
}

func TestServiceUpdateRunButtonAndCheckbox(t *testing.T) {
	status := svuStatus(map[string]any{"newer": 1}, svuRunItem(map[string]any{"auto": true}))
	h, _ := svuTestHandler(t, status)
	out := svuRender(t, h)
	cfdHas(t, "mit Recht", out, "Jetzt aktualisieren", "beim PDH-Update mit aktualisieren", "/admin/server-config/services/update",
		"/admin/server-config/services/config", "checked")
	cfdHasNot(t, "mit Recht", out, "<pre", "data-svu-copy-all")

	// Ohne das Recht zum Aktualisieren: Sehen und Befehle ja, Knopf und Haken nein
	h, _ = svuTestHandler(t, status, permServiceUpdateRun)
	out = svuRender(t, h)
	cfdHas(t, "ohne Run-Recht", out, "n8n", "Zusatzdienste aktualisieren", "Kopieren") // die Befehle bleiben, wenn der Knopf fehlt
	cfdHasNot(t, "ohne Run-Recht", out, "Jetzt aktualisieren", "beim PDH-Update mit aktualisieren", "/services/update", "/services/config")

	// Im Verbund nur Anzeige, auch mit dem Recht
	h, _ = svuTestHandler(t, svuStatus(map[string]any{"newer": 1, "cluster": true}, svuRunItem(nil)))
	out = svuRender(t, h)
	cfdHasNot(t, "Verbund", out, "Jetzt aktualisieren", "beim PDH-Update mit aktualisieren", "/services/update")

	// Dienst, den das PDH nicht selbst aktualisiert: Befehle statt Knopf
	h, _ = svuTestHandler(t, svuStatus(map[string]any{"newer": 1}, svuRunItem(map[string]any{"can_update": false, "managed": false})))
	out = svuRender(t, h)
	cfdHasNot(t, "nicht verwaltet", out, "Jetzt aktualisieren")
	cfdHas(t, "nicht verwaltet", out, "Kopieren")
}

func TestServiceUpdateRunNeedsRightEverywhere(t *testing.T) {
	status := svuStatus(map[string]any{"newer": 1}, svuRunItem(nil))
	form := url.Values{"service": {"pdh-admin-n8n"}, "with": {"1"}}
	for _, c := range []struct {
		name string
		fn   func(*Handler) http.HandlerFunc
		path string
	}{
		{"update", func(h *Handler) http.HandlerFunc { return h.ServiceUpdateStartWeb }, "/admin/server-config/services/update"},
		{"config", func(h *Handler) http.HandlerFunc { return h.ServiceUpdateConfigWeb }, "/admin/server-config/services/config"},
	} {
		// ohne das neue Recht (auch mit dem Sehen-Recht)
		h, a := svuTestHandler(t, status, permServiceUpdateRun)
		if rec, _ := cfdPost(c.fn(h), c.path, form); rec.Code != http.StatusForbidden {
			t.Errorf("%s ohne Recht: %d", c.name, rec.Code)
		}
		// nur das Recht in einer Abteilung
		h2, a2 := svuTestHandler(t, status)
		h2.osAllHook = func(*http.Request, string) bool { return false }
		if rec, _ := cfdPost(c.fn(h2), c.path, form); rec.Code != http.StatusForbidden {
			t.Errorf("%s mit Abteilungsrecht: %d", c.name, rec.Code)
		}
		// ohne das Sehen-Recht
		h3, a3 := svuTestHandler(t, status, permServiceUpdate)
		if rec, _ := cfdPost(c.fn(h3), c.path, form); rec.Code != http.StatusForbidden {
			t.Errorf("%s ohne Sehen-Recht: %d", c.name, rec.Code)
		}
		for _, ag := range []*mwAgent{a, a2, a3} {
			if ag.callsTo("POST") != 0 {
				t.Errorf("%s: Agent ohne Recht gerufen: %v", c.name, ag.callList())
			}
		}
	}
}

func TestServiceUpdateRunPassesOnlyNameExpectConfirm(t *testing.T) {
	status := svuStatus(map[string]any{"newer": 1}, svuRunItem(nil))
	h, a := svuTestHandler(t, status)
	a.replies["POST /v1/services/update"] = fakeReply{200, `{"ok":true}`}
	// Was die Person zusätzlich mitschickt (Version, Image, Befehl), kommt beim Agenten nie an.
	form := url.Values{"service": {"pdh-admin-n8n"}, "expect": {"1.71.0"}, "version": {"9.9.9"}, "image": {"evil/x:1"}, "cmd": {"rm -rf /"}}
	rec, _ := cfdPost(h.ServiceUpdateStartWeb, "/admin/server-config/services/update", form)
	if rec.Code != http.StatusOK {
		t.Fatalf("Start: %d", rec.Code)
	}
	body, ok := a.called("POST /v1/services/update")
	if !ok {
		t.Fatalf("Agent nicht gerufen: %v", a.callList())
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	for k := range got {
		if k != "service" && k != "expect" && k != "confirm" && k != "by" {
			t.Errorf("unerwartetes Feld an den Agenten: %q", k)
		}
	}
	if got["service"] != "pdh-admin-n8n" || got["expect"] != "1.71.0" || got["confirm"] != false {
		t.Errorf("Anfrage: %v", got)
	}
	if strings.Contains(body, "evil") || strings.Contains(body, "rm -rf") || strings.Contains(body, "9.9.9") {
		t.Errorf("fremde Werte im Auftrag: %s", body)
	}
}

func TestServiceUpdateRunRefusesUnsafeNames(t *testing.T) {
	h, a := svuTestHandler(t, svuStatus(map[string]any{"newer": 1}, svuRunItem(nil)))
	for _, bad := range []string{"-rf", "../etc", "a b", "x;y", "a\nb", "", strings.Repeat("a", 80), "$(id)"} {
		cfdPost(h.ServiceUpdateStartWeb, "/admin/server-config/services/update", url.Values{"service": {bad}})
		cfdPost(h.ServiceUpdateConfigWeb, "/admin/server-config/services/config", url.Values{"service": {bad}, "with": {"1"}})
	}
	cfdPost(h.ServiceUpdateStartWeb, "/admin/server-config/services/update", url.Values{"service": {"n8n"}, "expect": {"1.0;rm"}})
	if a.callsTo("POST") != 0 {
		t.Errorf("Agent mit unsicherem Namen gerufen: %v", a.callList())
	}
}

func TestServiceUpdateRunAskFlow(t *testing.T) {
	h, a := svuTestHandler(t, svuStatus(map[string]any{"newer": 1}, svuRunItem(map[string]any{"state": "hauptversion", "major": true, "target": "2.0.0", "latest": "2.0.0"})))
	a.replies["POST /v1/services/update"] = fakeReply{409, `{"confirm":true,"error":"Hauptversion 2.0.0 – bitte bestätigen"}`}
	rec, out := cfdPost(h.ServiceUpdateStartWeb, "/admin/server-config/services/update", url.Values{"service": {"pdh-admin-n8n"}, "expect": {"2.0.0"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("Rückfrage: %d", rec.Code)
	}
	cfdHas(t, "Rückfrage", out, "Trotzdem aktualisieren", "Hauptversion 2.0.0", `name="confirm"`)
	// Fehler des Agenten (Sperre) wird angezeigt, keine Rückfrage
	a.replies["POST /v1/services/update"] = fakeReply{409, `{"error":"Ein Update eines Zusatzdienstes läuft – bitte danach erneut versuchen"}`}
	_, out = cfdPost(h.ServiceUpdateStartWeb, "/admin/server-config/services/update", url.Values{"service": {"pdh-admin-n8n"}})
	cfdHas(t, "Sperre", out, "Ein Update eines Zusatzdienstes läuft")
	cfdHasNot(t, "Sperre", out, `name="confirm"`)
}

func TestServiceUpdateRunConfigPassesFlag(t *testing.T) {
	h, a := svuTestHandler(t, svuStatus(map[string]any{"newer": 1}, svuRunItem(nil)))
	a.replies["POST /v1/services/config"] = fakeReply{200, `{"ok":true}`}
	cfdPost(h.ServiceUpdateConfigWeb, "/admin/server-config/services/config", url.Values{"service": {"pdh-admin-n8n"}, "with": {"1"}})
	body, ok := a.called("POST /v1/services/config")
	if !ok || !strings.Contains(body, `"with_pdh_update":true`) {
		t.Errorf("Haken an: %q %v", body, ok)
	}
	// Haken aus: das Formular schickt kein „with“
	a.mu.Lock()
	a.calls, a.bodies = nil, nil
	a.mu.Unlock()
	cfdPost(h.ServiceUpdateConfigWeb, "/admin/server-config/services/config", url.Values{"service": {"pdh-admin-n8n"}})
	body, ok = a.called("POST /v1/services/config")
	if !ok || !strings.Contains(body, `"with_pdh_update":false`) {
		t.Errorf("Haken aus: %q %v", body, ok)
	}
}

func TestServiceUpdateRunJobPanelAndFailedNote(t *testing.T) {
	it := svuRunItem(map[string]any{"failed_why": "Start nicht stabil",
		"last": map[string]any{"at": cfdTestAt, "from": "1.70.0", "target": "1.71.0", "ok": false, "source": "knopf", "message": "Zurückgesetzt"}})
	st := svuStatus(map[string]any{"newer": 1, "job": map[string]any{"active": true, "service": "pdh-admin-n8n", "title": "n8n", "step": "Daten werden gesichert", "phase": "prep"}}, it)
	h, _ := svuTestHandler(t, st)
	out := svuRender(t, h)
	cfdHas(t, "Auftrag", out, "n8n", "Daten werden gesichert", "Start nicht stabil")
	cfdHasNot(t, "Auftrag", out, "hx-confirm")
}
