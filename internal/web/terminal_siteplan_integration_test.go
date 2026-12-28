//go:build integration

// Lageplan am Terminal (Stufe 2): Planmenge, Bilder, Einstellung.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TerminalSitePlan ./internal/web/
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

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

type termPlanEnv struct {
	*atEnv
	h                               *Handler
	rt                              *chi.Mux
	term, werk, halle, linie, press string
	fremd                           string
}

// newTermPlanEnv: Werk › Halle › Linie › Presse; daneben eine fremde Halle. Das Terminal steht an der Linie.
func newTermPlanEnv(t *testing.T) *termPlanEnv {
	e := &termPlanEnv{atEnv: newATEnv(t)}
	e.werk = e.infra("TLWerk", "", "")
	e.halle = e.infra("TLHalle", "", e.werk)
	e.linie = e.infra("TLLinie", "", e.halle)
	e.press = e.infra("TLPresse", "", e.linie)
	e.fremd = e.infra("TLFremd", "", e.werk)
	e.term = e.user("tlterm", "terminal", true)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, e.term, e.linie)
	e.warm()
	e.h = &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), "test-secret", 1), jwtSecret: "test-geheim", tmpl: loadTestTemplates(t)}
	e.h.infra = newSiteInfra(e.atEnv)
	e.h.construction = &constructionCache{load: e.h.loadConstructionSnapshot}
	terminalTemplatePath = "../../web/templates/terminal.gohtml"
	r := chi.NewRouter()
	e.h.terminalRoutes(r)
	r.Get("/lageplan/daten", e.h.SitePlanData)
	r.Get("/lageplan/bild/{id}", e.h.SitePlanImage)
	r.Post("/users/{id}/master", e.h.UserMasterSaveWeb)
	e.rt = r
	return e
}

func (e *termPlanEnv) get(target string, device bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", target, nil)
	if device {
		req.AddCookie(testDeviceCookie(e.h, e.term))
	}
	req = withUser(req, &users.User{ID: e.term, Role: users.Role("terminal"), IsSystemUser: true})
	w := httptest.NewRecorder()
	e.rt.ServeHTTP(w, req)
	return w
}

var twDataRe = regexp.MustCompile(`(?s)<script type="application/json" id="tw-data">(.*?)</script>`)

// site: Lageplan im Datenblock des Assistenten fn (nil = keiner), dazu die ganze Seite.
func (e *termPlanEnv) site(fn string, device bool) (*terminalSitePlans, string) {
	e.t.Helper()
	w := e.get("/terminal/assistent/"+fn, device)
	m := twDataRe.FindStringSubmatch(w.Body.String())
	if w.Code != 200 || m == nil {
		return nil, w.Body.String()
	}
	var d struct{ Site *terminalSitePlans }
	e.must(json.Unmarshal([]byte(m[1]), &d))
	return d.Site, w.Body.String()
}

func (e *termPlanEnv) set(mode, plan string) { e.t.Helper(); e.setAbove(mode, plan, "") }

// setAbove: der Plan ist für das Terminal an der Anlage above ausdrücklich freigegeben.
func (e *termPlanEnv) setAbove(mode, plan, above string) {
	e.t.Helper()
	e.exec(`INSERT INTO terminal_settings (user_id, site_plan_mode, site_plan_id, site_plan_above_for) VALUES ($1::uuid, $2, NULLIF($3, '')::uuid, NULLIF($4, '')::uuid)
		ON CONFLICT (user_id) DO UPDATE SET site_plan_mode = EXCLUDED.site_plan_mode, site_plan_id = EXCLUDED.site_plan_id, site_plan_above_for = EXCLUDED.site_plan_above_for`, e.term, mode, plan, above)
}

func siteText(s *terminalSitePlans) string {
	if s == nil {
		return "-"
	}
	out := []string{"start=" + s.Start, "top=" + s.Top}
	if s.First {
		out = append(out, "zuerst")
	}
	for _, p := range s.Plans {
		var a []string
		for _, x := range p.Areas {
			a = append(a, x.Target)
		}
		out = append(out, p.Node+":"+strings.Join(a, ","))
	}
	return strings.Join(out, " ")
}

func TestTerminalSitePlanSight(t *testing.T) {
	e := newTermPlanEnv(t)
	if s, _ := e.site("stoerung", true); s != nil {
		t.Fatalf("ohne Plan: %s", siteText(s))
	}
	gelaende := e.plan("", e.halle, e.linie, e.fremd)
	halle := e.plan(e.halle, e.linie, e.press)
	linie := e.plan(e.linie, e.press, e.fremd) // die fremde Halle liegt nicht darunter
	fremd := e.plan(e.fremd, e.fremd)
	press := e.plan(e.press) // ohne Fläche: kein Umweg

	img := func(id string, device bool) int { return e.get("/terminal/lageplan/bild/"+id, device).Code }
	check := func(what, want string, codes map[string]int) {
		t.Helper()
		s, body := e.site("stoerung", true)
		if got := siteText(s); got != want {
			t.Errorf("%s: %s\nerwartet %s", what, got, want)
		}
		if strings.Contains(body, e.fremd) || strings.Contains(body, "TLFremd") {
			t.Errorf("%s: die Seite nennt die fremde Halle", what)
		}
		for id, code := range codes {
			if got := img(id, true); got != code {
				t.Errorf("%s: Bild %s = %d, erwartet %d", what, id, got, code)
			}
		}
	}
	auto := "start=" + e.linie + " top= " + e.linie + ":" + e.press
	check("Vorgabe", auto, map[string]int{gelaende: 404, halle: 404, linie: 200, fremd: 404, press: 404, "x": 404})

	e.set("plan", "")
	check("beginnt mit dem Plan", strings.Replace(auto, "top= ", "top= zuerst ", 1), nil)

	// Plan darüber nur, wenn gewählt – darauf nur die eigene Linie und was darunter liegt
	e.set("plan", halle)
	check("Halle ohne Freigabe", strings.Replace(auto, "top= ", "top= zuerst ", 1), map[string]int{halle: 404})
	e.setAbove("plan", halle, e.press)
	check("Halle für eine andere Anlage freigegeben", strings.Replace(auto, "top= ", "top= zuerst ", 1), map[string]int{halle: 404})
	e.setAbove("plan", halle, e.linie)
	check("Halle gewählt", "start= top="+e.name(e.halle)+" zuerst :"+e.linie+","+e.press+" "+e.linie+":"+e.press, map[string]int{gelaende: 404, halle: 200, linie: 200, fremd: 404})
	e.setAbove("list", gelaende, e.linie)
	s, _ := e.site("stoerung", true)
	if got := siteText(s); got != "start= top=Gelände :"+e.linie+" "+e.linie+":"+e.press {
		t.Errorf("Gelände gewählt: %s", got)
	}
	if img(gelaende, true) != 200 || img(halle, true) != 404 {
		t.Error("Bilder bei gewähltem Gelände")
	}
	// ein fremder Plan zählt nicht
	e.set("plan", fremd)
	check("fremder Plan", strings.Replace(auto, "top= ", "top= zuerst ", 1), map[string]int{fremd: 404})

	// nur mit gültigem Terminal-Ausweis
	e.set("list", "")
	if s, _ := e.site("stoerung", false); s != nil {
		t.Errorf("ohne Gerätesitzung: %s", siteText(s))
	}
	if c := img(linie, false); c != http.StatusForbidden {
		t.Errorf("Bild ohne Gerätesitzung: %d", c)
	}
	if c := e.get("/lageplan/bild/"+linie, false).Code; c != http.StatusNotFound {
		t.Errorf("allgemeiner Bildweg ohne Gerätesitzung: %d", c)
	}
	if b := e.get("/lageplan/daten", false).Body.String(); strings.Contains(b, e.press) {
		t.Errorf("Daten ohne Gerätesitzung: %s", b)
	}
	// Auswahlbaustein am Terminal: dieselbe Menge
	b := e.get("/lageplan/daten", true).Body.String()
	if !strings.Contains(b, `"root":"`+e.linie+`"`) || strings.Contains(b, e.fremd) || strings.Contains(b, e.halle) || !strings.Contains(b, `"nodes":[{"id":"`+e.linie+`"`) {
		t.Errorf("Daten am Terminal: %s", b)
	}
	if c := e.get("/lageplan/bild/"+linie, true).Code; c != 200 {
		t.Errorf("allgemeiner Bildweg am Terminal: %d", c)
	}
	if c := e.get("/lageplan/bild/"+gelaende, true).Code; c != 404 {
		t.Errorf("Geländebild am Terminal: %d", c)
	}

	// Funktionen ohne Anlagenwahl bekommen keinen Plan
	if s, _ := e.site("vorgaenge", true); s != nil {
		t.Error("Vorgänge mit Lageplan")
	}
	e.set("off", linie)
	check("aus", "-", map[string]int{linie: 404})
}

// Der Anlagenbaum des Terminals kommt auch ohne Lageplan (aus, kein Plan): /api/v1 weist die Gerätesitzung ab. Mit Typ und
// Kostenstelle (auch geerbter), sonst fehlen Beschriftung, Artenfilter und „Nach Kostenstelle“.
func TestTerminalSitePlanTree(t *testing.T) {
	e := newTermPlanEnv(t)
	kst := e.id(`INSERT INTO cost_centers (number, name, created_by) VALUES (left($1, 20), 'TLKst', $2::uuid) RETURNING id::text`, "TL"+e.sfx, e.term)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET cost_center_id = NULL WHERE cost_center_id = $1::uuid`, kst)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM cost_centers WHERE id = $1::uuid`, kst)
	})
	e.exec(`UPDATE infrastructure SET cost_center_id = $2::uuid WHERE id = $1::uuid`, e.halle, kst)
	read := func(path string, device bool) (*terminalSitePlans, string) {
		t.Helper()
		w := e.get(path, device)
		var d terminalSitePlans
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		e.must(json.Unmarshal(w.Body.Bytes(), &d))
		return &d, w.Body.String()
	}
	tree := func(what string, plans int) {
		t.Helper()
		for _, path := range []string{"/lageplan/daten", "/terminal/lageplan/daten"} {
			d, body := read(path, true)
			if d.Root != e.linie || len(d.Plans) != plans || len(d.Nodes) != 1 || len(d.Nodes[0].Children) != 1 {
				t.Fatalf("%s %s: %s", what, path, body)
			}
			n, k := d.Nodes[0], d.Nodes[0].Children[0]
			if n.ID != e.linie || n.Type == "" || n.CostCenterID != kst || n.CostCenterName != "TLKst" || k.ID != e.press || k.Type == "" || k.CostCenterID != "" {
				t.Errorf("%s %s: %+v %+v", what, path, n, k)
			}
			if strings.Contains(body, e.fremd) || strings.Contains(body, e.halle) || strings.Contains(body, "TLHalle") {
				t.Errorf("%s %s nennt mehr als die eigene Anlage: %s", what, path, body)
			}
		}
	}
	tree("ohne Plan", 0)
	e.plan(e.linie, e.press)
	tree("mit Plan", 1)
	e.set("off", "")
	tree("aus", 0)
	for _, path := range []string{"/lageplan/daten", "/terminal/lageplan/daten"} {
		if d, body := read(path, false); d.Root != "" || d.Nodes != nil {
			t.Errorf("%s ohne Gerätesitzung: %s", path, body)
		} else if d.Person != strings.HasPrefix(path, "/terminal/") {
			t.Errorf("%s: Person am Terminal fragt wie am PC, sonst niemand: %s", path, body)
		}
	}
}

// Die Sicht wird nach dem Laden des Bildes geprüft, auch beim Geländeplan (der hat keine Anlage).
func TestTerminalSitePlanImageCheckedAfterLoad(t *testing.T) {
	e := newTermPlanEnv(t)
	gelaende := e.plan("", e.linie)
	for _, ok := range []bool{false, true} {
		asked := 0
		w := httptest.NewRecorder()
		e.h.sitePlanSendImage(w, httptest.NewRequest("GET", "/", nil), gelaende, func(node string) (bool, error) { asked++; return ok, nil })
		if asked != 1 || (w.Code == 200) != ok {
			t.Errorf("Sicht %v: gefragt %d, Antwort %d", ok, asked, w.Code)
		}
	}
}

func (e *termPlanEnv) name(id string) string {
	return e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, id)
}

// Ein Plan oberhalb der Terminal-Anlage bleibt nur mit ausdrücklicher Wahl: nicht, weil das Terminal oder seine Anlage umzog.
func TestTerminalSitePlanAboveConsent(t *testing.T) {
	e := newTermPlanEnv(t)
	halle, linie := e.plan(e.halle, e.linie, e.press), e.plan(e.linie, e.press)
	mgr := e.user("tlmgr", "admin", false)
	e.warm()
	wd, err := os.Getwd()
	e.must(err)
	e.must(os.Chdir("../.."))
	t.Cleanup(func() { _ = os.Chdir(wd) })
	save := func(infra, plan, formInfra string) {
		form := url.Values{"terminal_infrastructure_id": {infra}, "is_system_user": {"on"}, "terminal_site_plan_sent": {"1"}, "terminal_site_plan_mode": {"list"}, "terminal_site_plan": {plan}, "terminal_site_plan_for": {formInfra}}
		req := withUser(httptest.NewRequest("POST", "/users/"+e.term+"/master", strings.NewReader(form.Encode())), &users.User{ID: mgr, Role: users.Role("admin")})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		e.rt.ServeHTTP(httptest.NewRecorder(), req)
	}
	check := func(what, infra string, hall, chosen bool) {
		t.Helper()
		if got := e.id(`SELECT COALESCE(terminal_infrastructure_id::text, '') FROM users WHERE id = $1::uuid`, e.term); got != infra {
			t.Fatalf("%s: Standort %s", what, got)
		}
		code := e.get("/terminal/lageplan/bild/"+halle, true).Code
		if (code == 200) != hall {
			t.Errorf("%s: Hallenbild %d", what, code)
		}
		_, plan, _, err := e.h.terminalSitePlanSetting(e.ctx, e.term)
		e.must(err)
		if (plan == halle) != chosen {
			t.Errorf("%s: gespeichert %q", what, plan)
		}
		if e.get("/terminal/lageplan/bild/"+linie, true).Code != 200 {
			t.Errorf("%s: der eigene Plan fehlt", what)
		}
	}
	save(e.halle, halle, e.halle)
	check("Terminal an der Halle", e.halle, true, true)
	save(e.linie, halle, e.halle)
	check("umgezogen im selben Speichern", e.linie, false, false)
	save(e.linie, termPlanAbovePrefix+halle, e.halle)
	check("Zustimmung galt der alten Anlage", e.linie, false, false)
	save(e.linie, termPlanAbovePrefix+halle, e.linie)
	check("ausdrücklich gewählt", e.linie, true, true)

	// A → B → A: ein anderer Standort löscht Zustimmung und Startplan, auch wenn das Formular den Lageplan nicht mitschickt
	move := func(infra string) {
		req := withUser(httptest.NewRequest("POST", "/users/"+e.term+"/master", strings.NewReader(url.Values{"terminal_infrastructure_id": {infra}, "is_system_user": {"on"}}.Encode())), &users.User{ID: mgr, Role: users.Role("admin")})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		e.rt.ServeHTTP(httptest.NewRecorder(), req)
	}
	move(e.linie)
	check("unveränderter Standort", e.linie, true, true)
	move(e.halle)
	move(e.linie)
	check("hin und zurück", e.linie, false, false)
	if n := e.id(`SELECT COUNT(site_plan_above_for)::text FROM terminal_settings WHERE user_id = $1::uuid`, e.term); n != "0" {
		t.Error("die alte Zustimmung steht noch da")
	}
	// der eigene Plan der Halle liegt für die Linie darüber: er lebt beim Rückweg nicht wieder auf
	save(e.halle, halle, e.halle)
	move(e.linie)
	move(e.halle)
	check("Startplan darüber", e.halle, true, false)
	// ein Plan, der auch unter dem neuen Standort liegt, bleibt
	save(e.halle, linie, e.halle)
	move(e.linie)
	if _, plan, _, err := e.h.terminalSitePlanSetting(e.ctx, e.term); err != nil || plan != linie {
		t.Errorf("Plan darunter: %q %v", plan, err)
	}
	save(e.linie, termPlanAbovePrefix+halle, e.linie)

	// ohne Weg über die Benutzerseite: der Standort wechselt, die Freigabe gilt nicht weiter
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, e.term, e.press)
	if c := e.get("/terminal/lageplan/bild/"+halle, true).Code; c != 404 {
		t.Errorf("Standort gewechselt: Hallenbild %d", c)
	}
	// die Anlage zieht im Baum um: der Startplan lag vorher in ihr, jetzt darüber
	e.exec(`UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, e.linie, e.werk)
	e.exec(`UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, e.halle, e.linie)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, e.term, e.linie)
	e.set("list", halle)
	e.exec(`UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, e.halle, e.werk)
	e.exec(`UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, e.linie, e.halle)
	check("Anlage umgehängt", e.linie, false, true)
	// die Auswahl bietet dann wieder „von selbst“ an – Speichern ohne Zutun gibt nichts frei
	r := withUser(httptest.NewRequest("GET", "/users/x", nil), &users.User{ID: mgr, Role: users.Role("admin")})
	opts, err := e.h.terminalSitePlanOptions(r, e.linie, halle, "")
	e.must(err)
	for _, o := range opts {
		if o.Sel {
			t.Errorf("noch gewählt: %+v", o)
		}
	}
}

// Anlagen im Bau und stillgelegte: ohne Mitglied am Bildschirm weder Fläche noch Plan.
func TestTerminalSitePlanConstruction(t *testing.T) {
	e, h, _ := newFinalEnv(t)
	term := e.user("tlbau", "terminal", true)
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, term, e.halle)
	old := e.infra("TLalt ", "", e.halle)
	free := e.infra("TLfrei ", "", e.halle)
	e.plan(e.halle, e.linie, e.presse, old, free)
	linie := e.plan(e.linie, e.presse)
	e.exec(`UPDATE infrastructure SET active = FALSE WHERE id = $1::uuid`, old)
	h.jwtSecret = "test-geheim"
	r := httptest.NewRequest("GET", "/lageplan/daten", nil)
	r.AddCookie(testDeviceCookie(h, term))
	r = withUser(r, &users.User{ID: term, Role: users.Role("terminal"), IsSystemUser: true})
	set, err := h.terminalSitePlansNow(r, term)
	e.must(err)
	if got, want := siteText(set), "start="+e.halle+" top= "+e.halle+":"+free; got != want {
		t.Errorf("%s\nerwartet %s", got, want)
	}
	w := httptest.NewRecorder()
	h.terminalSitePlanImage(w, r, term, linie)
	if w.Code != 404 {
		t.Errorf("Bild der Linie im Bau: %d", w.Code)
	}
}

func TestTerminalSitePlanSetting(t *testing.T) {
	e := newTermPlanEnv(t)
	halle, linie := e.plan(e.halle, e.linie), e.plan(e.linie, e.press)
	fremd := e.plan(e.fremd, e.fremd)
	mgr, plain := e.user("tlmgr", "admin", false), e.user("tlplain", "viewer", false)
	e.warm()
	wd, err := os.Getwd()
	e.must(err)
	e.must(os.Chdir("../.."))
	t.Cleanup(func() { _ = os.Chdir(wd) })
	do := func(uid, by, role string, form url.Values) {
		req := httptest.NewRequest("POST", "/users/"+uid+"/master", strings.NewReader(form.Encode()))
		req = withUser(req, &users.User{ID: by, Role: users.Role(role)})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		e.rt.ServeHTTP(httptest.NewRecorder(), req)
	}
	form := func(mode, plan string) url.Values {
		return url.Values{"terminal_site_plan_sent": {"1"}, "terminal_site_plan_mode": {mode}, "terminal_site_plan": {plan}, "terminal_site_plan_for": {e.linie}}
	}
	above := ""
	want := func(what, mode, plan string) {
		t.Helper()
		m, p, a, err := e.h.terminalSitePlanSetting(e.ctx, e.term)
		e.must(err)
		if m != mode || p != plan || a != above {
			t.Errorf("%s: %s %s %s, erwartet %s %s %s", what, m, p, a, mode, plan, above)
		}
	}
	want("ohne Zeile", "list", "")
	do(e.term, plain, "viewer", form("plan", linie))
	want("ohne Recht", "list", "")
	do(e.term, mgr, "admin", form("plan", halle))
	want("Halle ohne ausdrückliche Wahl", "plan", "")
	do(e.term, mgr, "admin", form("plan", termPlanAbovePrefix+halle))
	above = e.linie
	want("gesetzt", "plan", halle)
	do(e.term, mgr, "admin", url.Values{"work_location": {"Halle"}})
	want("ohne Marker", "plan", halle)
	above = ""
	do(e.term, mgr, "admin", form("plan", fremd))
	want("fremder Plan", "plan", "")
	do(e.term, mgr, "admin", form("quatsch", linie))
	want("unbekannte Art", "list", linie)
	if n := e.id(`SELECT COUNT(*)::text FROM record_history WHERE ref_type = 'user' AND ref_id = $1::uuid AND field_name = 'Lageplan am Terminal'`, e.term); n != "4" {
		t.Errorf("Verlauf: %s Einträge", n)
	}
	do(plain, mgr, "admin", form("plan", linie))
	if n := e.id(`SELECT COUNT(*)::text FROM terminal_settings WHERE user_id = $1::uuid`, plain); n != "0" {
		t.Error("Einstellung an einer normalen Person")
	}

	// Auswahl: eigene und darüber liegende, nie fremde
	r := withUser(httptest.NewRequest("GET", "/users/x", nil), &users.User{ID: mgr, Role: users.Role("admin")})
	opts, err := e.h.terminalSitePlanOptions(r, e.linie, fremd, "")
	e.must(err)
	var got []string
	for _, o := range opts {
		got = append(got, o.ID)
		if o.Sel || (o.ID == termPlanAbovePrefix+halle) != strings.Contains(o.Label, "ganze Bild") {
			t.Errorf("Hinweis bei %+v", o)
		}
	}
	if strings.Join(got, ",") != termPlanAbovePrefix+halle+","+linie {
		t.Errorf("Auswahl: %v", got)
	}
	// Plan weg: wieder von selbst
	e.exec(`DELETE FROM infra_plans WHERE id = $1::uuid`, linie)
	want("Plan entfernt", "list", "")
}
