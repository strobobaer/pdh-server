//go:build integration

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/faults"
)

// Copilot: Vorschlag ablegen, übernehmen macht nur einen Entwurf; ohne Recht geht nichts.
func TestESPPDHCopilot(t *testing.T) {
	e := tplEnv(t)
	u := e.wizUser(t)
	e.allow[permESPView], e.allow[permESPTemplates] = true, true
	ctx := context.Background()
	req := func(v url.Values, id string) *http.Request {
		r := httptest.NewRequest("POST", "/copilot/proposals/x/apply", strings.NewReader(v.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", id)
		return r.WithContext(context.WithValue(context.WithValue(r.Context(), chi.RouteCtxKey, rc), "user", u))
	}
	build := func() (*copilotData, *copilotESPPDH) {
		c := e.h.buildESPPDHCopilot(req(nil, ""))
		if c == nil {
			t.Fatal("kein Zugriff")
		}
		return &copilotData{h: e.h, userID: u.ID, esppdh: c, can: func(string) bool { return true }}, c
	}
	d, c := build()
	out, err := d.exec(ctx, "esp_template_bases", nil)
	if err != nil || !strings.Contains(out, `"temperatur"`) || !strings.Contains(out, "anschluss_immer_dabei") {
		t.Fatalf("Grundlagen: %v %s", err, out)
	}
	in := map[string]any{"summary": "Füllmenge", "reason": "weil", "base": "temperatur", "name": "Copilot " + e.sfx, "measures": "Füllmenge im Tank",
		"calc": map[string]any{"label": "Menge", "unit": "l", "decimals": 0, "formula": "PUMPE * 2"}, "steps": []any{"Fühler unten"}}
	propose := func() string {
		raw, _ := json.Marshal(in)
		out, err := d.exec(ctx, "propose_esp_template", raw)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := propose(); !strings.Contains(out, "PUMPE") || c.Proposal != nil {
		t.Errorf("falsche Rechnung angenommen: %s", out)
	}
	in["calc"].(map[string]any)["formula"] = "WERT * 2"
	if out := propose(); !strings.Contains(out, `"abgelegt":true`) || c.Proposal == nil {
		t.Fatalf("nicht abgelegt: %s", out)
	}
	t.Cleanup(func() { _, _ = e.pool.Exec(ctx, `DELETE FROM copilot_proposals WHERE user_id = $1::uuid`, u.ID) })
	view, _ := json.Marshal(proposalView(c.Proposal))
	if !strings.Contains(string(view), "Menge = WERT * 2 l") || !strings.Contains(string(view), "WERT = 10 ergibt 20 l") || !strings.Contains(string(view), "Entwurf") {
		t.Errorf("Anzeige: %s", view)
	}
	count := func() (n int) {
		_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM esppdh_templates WHERE draft->>'name' = $1`, in["name"]).Scan(&n)
		return n
	}
	apply := func() (int, applyResult) {
		w := httptest.NewRecorder()
		e.h.CopilotProposalApplyWeb(w, req(url.Values{"rows": {"0"}}, c.Proposal.ID))
		var res applyResult
		_ = json.Unmarshal(w.Body.Bytes(), &res)
		return w.Code, res
	}
	if count() != 0 {
		t.Error("schon vor dem Übernehmen angelegt")
	}
	e.allow[permESPTemplates] = false
	if code, _ := apply(); code != http.StatusForbidden || count() != 0 {
		t.Errorf("ohne Recht: %d", code)
	}
	e.allow[permESPTemplates] = true
	if code, res := apply(); code != 200 || res.Created != 1 || len(res.Errors) != 0 {
		t.Fatalf("übernehmen: %d %+v", code, res)
	}
	var id string
	if err := e.pool.QueryRow(ctx, `SELECT id::text FROM esppdh_templates WHERE draft->>'name' = $1`, in["name"]).Scan(&id); err != nil {
		t.Fatal(err)
	}
	e.ownCleanup(t, id)
	if o := e.own(t, id); o.Version != 0 || !o.ByCopilot || o.Offered() {
		t.Errorf("kein reiner Entwurf: %+v", o)
	}
	if _, res := apply(); res.Created != 0 || res.Skipped != 1 || count() != 1 {
		t.Errorf("zweimal übernommen: %+v", res)
	}
	// andere Werkzeuge gibt es auf der Seite nicht; ohne Recht fehlt der Vorschlag
	if _, err := d.exec(ctx, "search", []byte(`{"query":"x"}`)); err == nil {
		t.Error("Suche ist auf der Seite nutzbar")
	}
	e.allow[permESPTemplates] = false
	d, _ = build()
	if _, err := d.exec(ctx, "propose_esp_template", []byte(`{}`)); err == nil || len(esppdhCopilotTools(d.esppdh.CanWrite)) != 1 {
		t.Error("Vorschlag ohne Recht")
	}
	if out, err := d.exec(ctx, "esp_template_bases", nil); err != nil || strings.Contains(out, in["name"].(string)) {
		t.Errorf("Entwurf ohne Recht sichtbar: %v", err)
	}

	// hinaus gehen nur Frage und Vorlagen
	fake := &fakeAnthropic{}
	old := http.DefaultTransport
	http.DefaultTransport = fake
	defer func() { http.DefaultTransport = old }()
	repo := faults.NewRepository(e.pool)
	e.h.faults = faults.NewService(repo, faults.NewCopilot("sk-ant-test-0000000000", "", "", "", repo))
	if _, _, _, err := e.h.askCopilot(ctx, d, "Eva Muster", "Hallo", ""); err != nil || len(fake.bodies) != 1 {
		t.Fatal(err, len(fake.bodies))
	}
	for _, bad := range []string{`"list_records"`, `"search"`, "Eva Muster", "Wiz " + e.sfx} {
		if strings.Contains(fake.bodies[0], bad) {
			t.Errorf("%s geht hinaus", bad)
		}
	}
}
