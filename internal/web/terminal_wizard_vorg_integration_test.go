//go:build integration

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// Vorgänge und Wartungen als Assistent (terminal_wizard_vorg.go, terminal_wizard_vorg_write.go) gegen eine echte PostgreSQL.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'WizardVorg' ./internal/web/

var vorgJSONHdr = map[string]string{"Accept": "application/json"}

func vorgWizData(t *testing.T, rec *httptest.ResponseRecorder) terminalWizData {
	t.Helper()
	m := regexp.MustCompile(`(?s)<script type="application/json" id="tw-data">(.*?)</script>`).FindStringSubmatch(rec.Body.String())
	if rec.Code != 200 || m == nil {
		t.Fatalf("Seite: %d %.400s", rec.Code, rec.Body.String())
	}
	var d terminalWizData
	if err := json.Unmarshal([]byte(m[1]), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func vorgRep(t *testing.T, rec *httptest.ResponseRecorder) terminalWizReply {
	t.Helper()
	var rep terminalWizReply
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("keine JSON-Antwort (%d): %s", rec.Code, rec.Body.String())
	}
	return rep
}

func vorgFind(items []terminalVorgItemJSON, id string) *terminalVorgItemJSON {
	for i := range items {
		if items[i].ID == id {
			return &items[i]
		}
	}
	return nil
}

func TestWizardVorgSeiteListeDetail(t *testing.T) {
	x := newLsEnv(t, true)
	d := vorgWizData(t, x.req("GET", "/terminal/assistent/vorgaenge?sel=fault:"+x.fault, nil, x.devCookie, nil))
	if d.Fn != "vorgaenge" || d.Vorg == nil || d.Pick != "" {
		t.Fatalf("Anfangsdaten: %+v", d)
	}
	var kinds []string
	for _, k := range d.Vorg.Kinds {
		kinds = append(kinds, k.Type)
	}
	if strings.Join(kinds, ",") != "fault,ticket,task" {
		t.Errorf("Reiter: %v", kinds)
	}
	for _, id := range []string{x.fault, x.ticket, x.task} {
		it := vorgFind(d.Vorg.Items, id)
		if it == nil || !it.CanAct || it.Group != "open" || it.Path == "" {
			t.Errorf("Vorgang %s: %+v", id, it)
		}
	}
	if vorgFind(d.Vorg.Items, x.foreignFault) != nil {
		t.Error("Vorgang einer fremden Anlage in der Liste")
	}
	if vorgFind(d.Vorg.Items, x.maint) != nil {
		t.Error("Wartung im Vorgänge-Assistenten")
	}
	if d.Vorg.Sel != "fault:"+x.fault {
		t.Errorf("Vorwahl: %q", d.Vorg.Sel)
	}
	if d.Vorg.ReadOnly || len(d.Vorg.People) == 0 {
		t.Errorf("ohne_karte: ReadOnly=%v, Personen=%d", d.Vorg.ReadOnly, len(d.Vorg.People))
	}
	// eine fremde Vorwahl wird nicht übernommen
	if d2 := vorgWizData(t, x.req("GET", "/terminal/assistent/vorgaenge?sel=fault:"+x.foreignFault, nil, x.devCookie, nil)); d2.Vorg.Sel != "" {
		t.Errorf("fremde Vorwahl: %q", d2.Vorg.Sel)
	}
	// Wartungen: nur die Wartung
	w := vorgWizData(t, x.req("GET", "/terminal/assistent/wartung", nil, x.devCookie, nil))
	if len(w.Vorg.Kinds) != 1 || w.Vorg.Kinds[0].Type != "maintenance" || vorgFind(w.Vorg.Items, x.maint) == nil || vorgFind(w.Vorg.Items, x.fault) != nil {
		t.Errorf("Wartungen: %+v", w.Vorg)
	}
	// Leseroute liste
	rec := x.req("GET", "/terminal/assistent/vorgaenge/liste", nil, x.devCookie, nil)
	var v terminalVorgWizData
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &v) != nil || vorgFind(v.Items, x.ticket) == nil {
		t.Fatalf("liste: %d %s", rec.Code, rec.Body.String())
	}
	// Detail
	rec = x.req("GET", "/terminal/assistent/vorgaenge/detail?sel=ticket:"+x.ticket, nil, x.devCookie, nil)
	var det map[string]any
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &det) != nil || det["desc"] != "x" || det["canAct"] != true {
		t.Errorf("detail: %d %s", rec.Code, rec.Body.String())
	}
	for _, sel := range []string{"fault:" + x.foreignFault, "maintenance:" + x.maint, "fault:nein", "irgendwas"} {
		if rec := x.req("GET", "/terminal/assistent/vorgaenge/detail?sel="+sel, nil, x.devCookie, nil); rec.Code != 404 {
			t.Errorf("detail %s: %d", sel, rec.Code)
		}
	}
	// ohne Gerätesitzung: nur Ansicht, Grund steht in den Daten
	nd := vorgWizData(t, x.req("GET", "/terminal/assistent/vorgaenge", nil, x.plainCookie, nil))
	if !nd.Vorg.ReadOnly || nd.Vorg.Why == "" || nd.Vorg.Items[0].CanAct {
		t.Errorf("ohne Gerät: %+v", nd.Vorg)
	}
}

func TestWizardVorgSchreibenJSON(t *testing.T) {
	x := newLsEnv(t, true)
	post := func(path string, f url.Values) *httptest.ResponseRecorder {
		return x.req("POST", path, f, x.devCookie, vorgJSONHdr)
	}
	form := func(typ, id, once string, kv ...string) url.Values {
		f := url.Values{"type": {typ}, "id": {id}, "once": {once}, "tw_person": {""}}
		for i := 0; i+1 < len(kv); i += 2 {
			f.Add(kv[i], kv[i+1])
		}
		return f
	}
	const (
		k1 = "b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1"
		k2 = "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
		k3 = "b3b3b3b3b3b3b3b3b3b3b3b3b3b3b3b3"
		k4 = "b4b4b4b4b4b4b4b4b4b4b4b4b4b4b4b4"
		k5 = "b5b5b5b5b5b5b5b5b5b5b5b5b5b5b5b5"
	)
	// Start: ohne Kennung 400, ohne Person 422 mit Schritt, dann ok; Wiederholung unter derselben Kennung meldet „schon“
	if rec := post("/terminal/vorgaenge/start", form("fault", x.fault, "", "people", x.anna)); rec.Code != 400 {
		t.Errorf("ohne Kennung: %d %s", rec.Code, rec.Body.String())
	}
	rec := post("/terminal/vorgaenge/start", form("fault", x.fault, k1))
	if rep := vorgRep(t, rec); rec.Code != 422 || rep.OK || rep.Step != "personen" || rep.Error == "" {
		t.Errorf("ohne Person: %d %+v", rec.Code, rep)
	}
	rec = post("/terminal/vorgaenge/start", form("fault", x.fault, k2, "people", x.anna))
	if rep := vorgRep(t, rec); rec.Code != 200 || !rep.OK || rep.Message != vorgNotices["start"] {
		t.Fatalf("start: %d %+v", rec.Code, rep)
	}
	if x.status("faults", x.fault) != "in_progress" {
		t.Error("Störung nicht gestartet")
	}
	if rep := vorgRep(t, post("/terminal/vorgaenge/start", form("fault", x.fault, k2, "people", x.anna))); !rep.OK || !rep.Again {
		t.Errorf("Wiederholung: %+v", rep)
	}
	// dieselbe Kennung an anderem Vorgang: fremd
	if rec := post("/terminal/vorgaenge/start", form("ticket", x.ticket, k2, "people", x.anna)); rec.Code != 409 {
		t.Errorf("Kennung an anderem Vorgang: %d", rec.Code)
	}
	if x.status("tickets", x.ticket) == "in_progress" {
		t.Error("Ticket mit fremder Kennung gestartet")
	}
	// Vorgang weg/inzwischen anders: „gone“ lädt die Liste neu
	rec = post("/terminal/vorgaenge/start", form("fault", x.fault, k3, "people", x.anna))
	if rep := vorgRep(t, rec); rec.Code != 409 || rep.OK || rep.Step != "vorgang" || !rep.Reload {
		t.Errorf("schon gestartet: %d %+v", rec.Code, rep)
	}
	// Ergänzen: ohne Text 422 Schritt text, ohne Person 422 wer, dann ok
	rec = post("/terminal/vorgaenge/ergaenzen", form("fault", x.fault, k4, "who", x.anna))
	if rep := vorgRep(t, rec); rec.Code != 422 || rep.Step != "text" {
		t.Errorf("ohne Text: %d %+v", rec.Code, rep)
	}
	rec = post("/terminal/vorgaenge/ergaenzen", form("fault", x.fault, k4, "text", "Teil bestellt"))
	if rep := vorgRep(t, rec); rec.Code != 422 || rep.Step != "wer" {
		t.Errorf("ohne Person: %d %+v", rec.Code, rep)
	}
	rec = post("/terminal/vorgaenge/ergaenzen", form("fault", x.fault, k4, "text", "Teil bestellt", "who", x.anna))
	if rep := vorgRep(t, rec); rec.Code != 200 || !rep.OK {
		t.Errorf("ergänzen: %d %+v", rec.Code, rep)
	}
	// Warten
	rec = post("/terminal/vorgaenge/warten", form("fault", x.fault, k5))
	if rep := vorgRep(t, rec); rec.Code != 200 || !rep.OK || x.status("faults", x.fault) != "pending" {
		t.Errorf("warten: %d %+v %s", rec.Code, rep, x.status("faults", x.fault))
	}
	// Fertig melden einer Störung: ohne Person 422, mit Person ein Token (kein Einmal-Zwang), das für die Seite des Assistenten gilt
	e := x.e
	e.exec(`UPDATE faults SET status = 'in_progress'::fault_status WHERE id = $1::uuid`, x.fault)
	rec = post("/terminal/vorgaenge/beenden", form("fault", x.fault, ""))
	if rep := vorgRep(t, rec); rec.Code != 422 || rep.Step != "wer" {
		t.Errorf("fertig ohne Person: %d %+v", rec.Code, rep)
	}
	rec = post("/terminal/vorgaenge/beenden", form("fault", x.fault, "", "who", x.anna))
	var tok struct {
		OK    bool   `json:"ok"`
		Token string `json:"token"`
		Type  string `json:"type"`
		ID    string `json:"id"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &tok) != nil || !tok.OK || tok.Token == "" || tok.Type != "fault" || tok.ID != x.fault {
		t.Fatalf("fertig: %d %s", rec.Code, rec.Body.String())
	}
	// Aufgabe: wird direkt erledigt (einmal je Kennung)
	e.exec(`UPDATE tasks SET status = 'in_progress' WHERE id = $1::uuid`, x.task)
	rec = post("/terminal/vorgaenge/beenden", form("task", x.task, "c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1", "who", x.anna))
	if rep := vorgRep(t, rec); rec.Code != 200 || !rep.OK || x.status("tasks", x.task) != "resolved" {
		t.Errorf("Aufgabe erledigen: %d %+v %s", rec.Code, rep, x.status("tasks", x.task))
	}
}

func TestWizardVorgPersonUndBetriebsart(t *testing.T) {
	x := newLsEnv(t, true)
	e := x.e
	post := func(f url.Values, c *http.Cookie) *httptest.ResponseRecorder {
		f.Set("once", "d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1")
		return x.req("POST", "/terminal/vorgaenge/warten", f, c, vorgJSONHdr)
	}
	e.exec(`UPDATE faults SET status = 'in_progress'::fault_status WHERE id = $1::uuid`, x.fault)
	// am Bildschirm stand eine Person, die Sitzung ist weg: nichts passiert, „relogin“
	rec := post(url.Values{"type": {"fault"}, "id": {x.fault}, "tw_person": {"Karla VGKarte"}}, x.devCookie)
	if rep := vorgRep(t, rec); rec.Code != 409 || !rep.Relogin || x.status("faults", x.fault) != "in_progress" {
		t.Errorf("Person weg: %d %+v", rec.Code, rep)
	}
	// nur_karte ohne Karte: 403
	e.must(x.h.saveTerminalVorgaengeModus(e.ctx, x.term, vorgModusNurKarte, x.term))
	rec = post(url.Values{"type": {"fault"}, "id": {x.fault}, "tw_person": {""}}, x.devCookie)
	if rec.Code != 403 {
		t.Errorf("nur_karte ohne Karte: %d %s", rec.Code, rec.Body.String())
	}
	d := vorgWizData(t, x.req("GET", "/terminal/assistent/vorgaenge", nil, x.devCookie, nil))
	if !d.Vorg.ReadOnly || d.Vorg.Why == "" {
		t.Errorf("nur Ansicht ohne Karte: %+v", d.Vorg)
	}
	// mit Karte: die Person steht im Kopf und handelt
	x.pdhEnv.card(x.card)
	d = vorgWizData(t, x.req("GET", "/terminal/assistent/vorgaenge", nil, x.devCookie, nil))
	if d.Person != "Karla VGKarte" || !d.Card || d.Vorg.ReadOnly {
		t.Errorf("mit Karte: %q card=%v ro=%v", d.Person, d.Card, d.Vorg.ReadOnly)
	}
	rec = post(url.Values{"type": {"fault"}, "id": {x.fault}, "tw_person": {"Karla VGKarte"}}, x.devCookie)
	if rep := vorgRep(t, rec); rec.Code != 200 || !rep.OK || x.status("faults", x.fault) != "pending" {
		t.Errorf("warten mit Karte: %d %+v", rec.Code, rep)
	}
	// Karte gewechselt, Bildschirm zeigt noch die alte Person: abgelehnt, die tatsächliche Person kommt mit
	e.exec(`UPDATE faults SET status = 'in_progress'::fault_status WHERE id = $1::uuid`, x.fault)
	rec = x.req("POST", "/terminal/vorgaenge/warten", url.Values{"type": {"fault"}, "id": {x.fault}, "tw_person": {"Jemand Anders"}, "once": {"d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2"}}, x.devCookie, vorgJSONHdr)
	if rep := vorgRep(t, rec); rec.Code != 409 || rep.Person != "Karla VGKarte" {
		t.Errorf("Person gewechselt: %d %+v", rec.Code, rep)
	}
	// Schalter aus: 404
	e.exec(`UPDATE terminal_settings SET fn_vorgaenge = false WHERE user_id = $1::uuid`, x.term)
	if rec := x.req("GET", "/terminal/assistent/vorgaenge", nil, x.devCookie, nil); rec.Code != 404 {
		t.Errorf("Schalter aus: %d", rec.Code)
	}
}
