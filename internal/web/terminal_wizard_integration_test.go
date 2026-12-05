//go:build integration

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// Terminal-Assistent, Muster: Seite und Leseroute mit einer Test-Definition „probe“ (terminalWizardDefs ist leer).
func TestTerminalWizardFrame(t *testing.T) {
	e := newATEnv(t)
	plant := e.infra("WZAnlage", "", "")
	sub := e.infra("WZUnter", "", plant)
	sub2 := e.infra("WZUnter2", "", sub)
	hidden := e.infra("WZVersteckt", "", plant)
	inactive := e.infra("WZInaktiv", "", plant)
	underInactive := e.infra("WZUnterInaktiv", "", inactive)
	denied := e.infra("WZGesperrt", "", plant)
	foreign := e.infra("WZFremd", "", "")
	leaf := e.infra("WZBlatt", "", "")
	e.exec(`UPDATE infrastructure SET hidden_at = NOW() WHERE id = $1::uuid`, hidden)
	e.exec(`UPDATE infrastructure SET active = false WHERE id = $1::uuid`, inactive)
	term := e.user("wzterm", "terminal", true)
	termLeaf := e.user("wzleaf", "terminal", true)
	termGlobal := e.user("wzglob", "terminal", true)
	termNone := e.user("wznone", "terminal", true)
	normal := e.user("wznormal", "admin", false)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, term, plant)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, termLeaf, leaf)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, termGlobal, plant)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), "test-secret", 1), jwtSecret: "test-geheim", tmpl: loadTestTemplates(t)}
	e.must(h.saveTerminalGlobalScreen(e.ctx, termGlobal, true))
	terminalTemplatePath = "../../web/templates/terminal.gohtml"

	if len(terminalWizardDefs) != 0 {
		t.Fatalf("terminalWizardDefs ist nicht leer: %d Einträge", len(terminalWizardDefs))
	}
	def := terminalWizardDef{
		Fn: "probe", Switch: "stoerung", Title: "Probe",
		Actor: func(h *Handler, r *http.Request, uid, infra string) setupActor {
			return setupActor{ID: uid, Can: infra != denied && infra != foreign}
		},
		Plant: func(h *Handler, r *http.Request, uid, infra string) map[string]any { return map[string]any{"echo": infra} },
	}
	r := chi.NewRouter()
	h.terminalRoutes(r) // wie im Betrieb: ohne Einträge keine Wizard-Route
	probe := chi.NewRouter()
	probe.Get("/terminal/assistent/probe", h.terminalFnRoute("stoerung", h.TerminalWizardPage(def)))
	probe.Get("/terminal/assistent/probe/anlage", h.terminalFnRoute("stoerung", h.TerminalWizardPlant(def)))

	do := func(rt http.Handler, uid, target string, device bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", target, nil)
		if device {
			req.AddCookie(testDeviceCookie(h, uid))
		}
		req = req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: uid, Role: users.Role("terminal"), IsSystemUser: uid != normal}))
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		return rec
	}
	data := func(rec *httptest.ResponseRecorder) terminalWizData {
		t.Helper()
		if rec.Code != 200 {
			t.Fatalf("Seite: %d %s", rec.Code, rec.Body.String())
		}
		m := regexp.MustCompile(`(?s)<script type="application/json" id="tw-data">(.*?)</script>`).FindStringSubmatch(rec.Body.String())
		if m == nil {
			t.Fatalf("tw-data fehlt: %.500s", rec.Body.String())
		}
		var d terminalWizData
		if err := json.Unmarshal([]byte(m[1]), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}

	// ohne Eintrag keine Route
	if rec := do(r, term, "/terminal/assistent/stoerung", true); rec.Code != 404 {
		t.Errorf("Route ohne Eintrag: %d", rec.Code)
	}
	if rec := do(r, term, "/terminal/terminal-wizard.js", true); rec.Code != 200 || rec.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Errorf("Skript: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}

	// Knoten: nur sichtbare, aktive, von der Wurzel erreichbare Anlagen
	d := data(do(probe, term, "/terminal/assistent/probe", true))
	got := map[string]string{}
	for _, n := range d.Nodes {
		got[n.ID] = n.Parent
	}
	want := map[string]string{plant: "", sub: plant, sub2: sub, denied: plant}
	if len(got) != len(want) {
		t.Errorf("Knoten: %v – erwartet: %v", got, want)
	}
	for id, parent := range want {
		if p, ok := got[id]; !ok || p != parent {
			t.Errorf("Knoten %s: Eltern %q (da: %v), erwartet %q", id, p, ok, parent)
		}
	}
	for _, bad := range []string{hidden, inactive, underInactive, foreign, leaf} {
		if _, ok := got[bad]; ok {
			t.Errorf("Knoten %s darf nicht dabei sein", bad)
		}
	}
	if d.Root != plant || d.Fn != "probe" || d.Title != "Probe" || d.Pick != "" || d.Home != "/terminal/info" || d.Back != "/terminal/neu" || !d.Device {
		t.Errorf("Anfangsdaten: %+v", d)
	}
	if d.Nodes[0].ID != plant {
		t.Error("Wurzel nicht zuerst")
	}

	// Terminal-Anlage ohne Unteranlagen: pick = Wurzel
	if d := data(do(probe, termLeaf, "/terminal/assistent/probe", true)); d.Pick != leaf || len(d.Nodes) != 1 {
		t.Errorf("Anlage ohne Unteranlagen: %+v", d)
	}

	// globales Terminal und Terminal ohne Anlage, Browser ohne Gerätesitzung, normaler Benutzer
	for _, c := range []struct {
		name, uid string
		device    bool
		code      int
	}{{"global", termGlobal, true, 404}, {"ohne Anlage", termNone, true, 404}, {"normaler Benutzer", normal, false, 403}} {
		for _, target := range []string{"/terminal/assistent/probe", "/terminal/assistent/probe/anlage?infra=" + plant} {
			if rec := do(probe, c.uid, target, c.device); rec.Code != c.code {
				t.Errorf("%s %s: %d (erwartet %d)", c.name, target, rec.Code, c.code)
			}
		}
	}

	// Leseroute
	rec := do(probe, term, "/terminal/assistent/probe/anlage?infra="+foreign, true)
	var rep terminalWizReply
	_ = json.Unmarshal(rec.Body.Bytes(), &rep)
	if rec.Code != 404 || rep.Step != "wo" || rep.Error == "" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("fremde Anlage: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(probe, term, "/terminal/assistent/probe/anlage", true); rec.Code != 404 {
		t.Errorf("ohne infra: %d", rec.Code)
	}
	rec = do(probe, term, "/terminal/assistent/probe/anlage?infra="+sub2, true)
	var ok map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &ok)
	if rec.Code != 200 || ok["can"] != true || ok["echo"] != sub2 || len(ok) != 2 {
		t.Errorf("erlaubt: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(probe, term, "/terminal/assistent/probe/anlage?infra="+denied, true)
	var no map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &no)
	if rec.Code != 200 || no["can"] != false || len(no) != 1 {
		t.Errorf("ohne Recht: %d %s", rec.Code, rec.Body.String())
	}

	// Seite ohne Recht an der Terminal-Anlage selbst: Hinweis statt Assistent
	deniedDef := def
	deniedDef.Actor = func(h *Handler, r *http.Request, uid, infra string) setupActor { return setupActor{ID: uid} }
	pd := chi.NewRouter()
	pd.Get("/terminal/assistent/probe", h.TerminalWizardPage(deniedDef))
	if b := do(pd, term, "/terminal/assistent/probe", true).Body.String(); !regexp.MustCompile(`Keine Berechtigung`).MatchString(b) || regexp.MustCompile(`id="tw-data"`).MatchString(b) {
		t.Error("ohne Recht: Assistent statt Hinweis")
	}
}
