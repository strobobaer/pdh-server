//go:build integration

package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// Vorgänge und Wartungen als Assistent (terminal_wizard_vorg.go, terminal_wizard_vorg_write.go) gegen eine echte PostgreSQL.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'WizardVorg' ./internal/web/

var vorgJSONHdr = map[string]string{"Accept": "application/json", "X-PDH-Wizard": "1"}

// vorgPlainJSONHdr: wie die Formulare der Vorgangsleiste (terminal.js, data-fin): Accept json, aber kein Assistent
var vorgPlainJSONHdr = map[string]string{"Accept": "application/json"}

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
	// Wartungen: nur mit Karte, dann nur die Wartung
	x.pdhEnv.card(x.card)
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

// Angeboten wird nur, was der Server annimmt (0.82.206): „Fertig melden“ nur bei laufenden Vorgängen aller Arten.
func TestWizardVorgFertigNurLaufend(t *testing.T) {
	x := newLsEnv(t, true)
	x.pdhEnv.card(x.card)
	ids := map[string]string{"fault": x.fault, "ticket": x.ticket, "task": x.task, "maintenance": x.maint}
	for typ, id := range ids {
		fn := "vorgaenge"
		if typ == "maintenance" {
			fn = "wartung"
		}
		k := vorgMustKind(typ)
		for status, want := range map[string]bool{"pending": false, "open": false, "in_progress": true} {
			if typ == "fault" && status == "open" {
				status = "detected"
			}
			x.e.exec(`UPDATE `+k.Table+` SET status = '`+status+`' WHERE id = $1::uuid`, id)
			d := vorgWizData(t, x.req("GET", "/terminal/assistent/"+fn, nil, x.devCookie, nil))
			it := vorgFind(d.Vorg.Items, id)
			if it == nil || !it.CanAct || it.CanDone != want {
				t.Errorf("%s %s: %+v", typ, status, it)
			}
			var det map[string]any
			rec := x.req("GET", "/terminal/assistent/"+fn+"/detail?sel="+typ+":"+id, nil, x.devCookie, nil)
			if json.Unmarshal(rec.Body.Bytes(), &det) != nil || det["canDone"] != want {
				t.Errorf("%s %s detail: %d %s", typ, status, rec.Code, rec.Body.String())
			}
		}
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
	if rep := vorgRep(t, rec); rec.Code != 422 || rep.Step != "personen" {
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
	if rep := vorgRep(t, rec); rec.Code != 422 || rep.Step != "personen" {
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

// Befund 1: Accept: application/json allein macht keine Assistentenanfrage – die Formulare der Vorgangsleiste senden es auch,
// ohne tw_person und ohne Einmal-Kennung, und müssen sich verhalten wie früher.
func TestWizardVorgLeisteFormUnchanged(t *testing.T) {
	x := newLsEnv(t, true)
	x.pdhEnv.card(x.card)
	f := func(typ, id string) url.Values {
		return url.Values{"type": {typ}, "id": {id}, "back": {"/terminal/info"}}
	}
	// Störung und Wartung: Token wie früher (kein 409, kein 400)
	for _, c := range [][2]string{{"fault", x.fault}, {"maintenance", x.maint}} {
		if c[0] == "fault" {
			x.e.exec(`UPDATE faults SET status = 'in_progress'::fault_status WHERE id = $1::uuid`, c[1])
		} else {
			x.e.exec(`UPDATE maintenance_tasks SET status = 'in_progress' WHERE id = $1::uuid`, c[1])
		}
		rec := x.req("POST", "/terminal/vorgaenge/beenden", f(c[0], c[1]), x.devCookie, vorgPlainJSONHdr)
		var tok struct{ Token string }
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &tok) != nil || tok.Token == "" {
			t.Errorf("%s mit Karte, Accept json ohne tw_person: %d %s", c[0], rec.Code, rec.Body.String())
		}
	}
	// Aufgabe: wie früher eine Weiterleitung (ohne Einmal-Kennung kein 400)
	x.e.exec(`UPDATE tasks SET status = 'in_progress' WHERE id = $1::uuid`, x.task)
	rec := x.req("POST", "/terminal/vorgaenge/beenden", f("task", x.task), x.devCookie, vorgPlainJSONHdr)
	if rec.Code != http.StatusSeeOther || x.status("tasks", x.task) != "resolved" {
		t.Errorf("Aufgabe: %d %s", rec.Code, x.status("tasks", x.task))
	}
	// Fehlertext bleibt der Klartext der Altseite, kein JSON des Assistenten
	rec = x.req("POST", "/terminal/vorgaenge/beenden", f("fault", "00000000-0000-4000-8000-000000000000"), x.devCookie, vorgPlainJSONHdr)
	if rec.Code != 404 || strings.HasPrefix(strings.TrimSpace(rec.Body.String()), "{") {
		t.Errorf("Fehlertext: %d %q", rec.Code, rec.Body.String())
	}
	// Leiste: Ergänzen und Starten mit Accept json ohne Wizard-Kennzeichen leiten weiter
	x.e.exec(`UPDATE faults SET status = 'detected'::fault_status WHERE id = $1::uuid`, x.fault)
	g := f("fault", x.fault)
	g.Set("text", "Hinweis")
	if rec := x.req("POST", "/terminal/vorgaenge/ergaenzen", g, x.devCookie, vorgPlainJSONHdr); rec.Code != http.StatusSeeOther {
		t.Errorf("Ergänzen: %d %s", rec.Code, rec.Body.String())
	}
	st := f("fault", x.fault)
	st.Add("people", x.card)
	if rec := x.req("POST", "/terminal/vorgaenge/start", st, x.devCookie, vorgPlainJSONHdr); rec.Code != http.StatusSeeOther {
		t.Errorf("Starten: %d %s", rec.Code, rec.Body.String())
	}
}

// Befunde 3 und 5: Detail folgt der Sicht der Liste; Wartungen nur mit Karte und deren Ansichtsrecht.
func TestWizardVorgDetailSichtUndWartungKarte(t *testing.T) {
	x := newLsEnv(t, true)
	// Liste und Detail teilen eine Regel (vorgKindVisible): ohne Sicht auf die Art ist sie nicht sichtbar
	rq := httptest.NewRequest("GET", "/", nil)
	fk, _ := vorgKindOf("fault")
	tk, _ := vorgKindOf("ticket")
	if x.h.vorgKindVisible(rq, terminalPage{CanFaults: false, CanTickets: true}, x.term, vorgActor{}, fk) ||
		!x.h.vorgKindVisible(rq, terminalPage{CanFaults: true}, x.term, vorgActor{}, fk) ||
		x.h.vorgKindVisible(rq, terminalPage{CanTickets: false}, x.term, vorgActor{}, tk) {
		t.Error("vorgKindVisible folgt nicht CanFaults/CanTickets")
	}
	if rec := x.req("GET", "/terminal/assistent/vorgaenge/detail?sel=fault:"+x.fault, nil, x.devCookie, nil); rec.Code != 200 {
		t.Errorf("Detail mit Sicht: %d", rec.Code)
	}
	// Wartung ohne Karte: leere Liste, Nur-Ansicht mit Hinweis, Detail und Schreiben abgelehnt
	d := vorgWizData(t, x.req("GET", "/terminal/assistent/wartung", nil, x.devCookie, nil))
	if len(d.Vorg.Items) != 0 || !d.Vorg.ReadOnly || d.Vorg.Why == "" {
		t.Errorf("Wartung ohne Karte: %+v", d.Vorg)
	}
	if rec := x.req("GET", "/terminal/assistent/wartung/detail?sel=maintenance:"+x.maint, nil, x.devCookie, nil); rec.Code != 404 {
		t.Errorf("Wartung-Detail ohne Karte: %d", rec.Code)
	}
	f := url.Values{"type": {"maintenance"}, "id": {x.maint}, "once": {"e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1"}, "tw_person": {""}}
	if rec := x.req("POST", "/terminal/vorgaenge/warten", f, x.devCookie, vorgJSONHdr); rec.Code != 403 {
		t.Errorf("Wartung schreiben ohne Karte: %d %s", rec.Code, rec.Body.String())
	}
	// mit Karte: sichtbar
	x.pdhEnv.card(x.card)
	d = vorgWizData(t, x.req("GET", "/terminal/assistent/wartung", nil, x.devCookie, nil))
	if vorgFind(d.Vorg.Items, x.maint) == nil {
		t.Errorf("Wartung mit Karte fehlt: %+v", d.Vorg)
	}
	if rec := x.req("GET", "/terminal/assistent/wartung/detail?sel=maintenance:"+x.maint, nil, x.devCookie, nil); rec.Code != 200 {
		t.Errorf("Wartung-Detail mit Karte: %d", rec.Code)
	}
}

// Befund 4: der Schalter richtet sich nach der Art – Wartungen fn_wartungen, alles andere fn_vorgaenge.
func TestWizardVorgSchalterNachArt(t *testing.T) {
	x := newLsEnv(t, true)
	x.pdhEnv.card(x.card)
	set := func(vorg, wart bool) {
		if _, err := x.h.setTerminalFunctions(x.e.ctx, x.term, map[string]bool{"vorgaenge": vorg, "wartungen": wart}); err != nil {
			t.Fatal(err)
		}
	}
	try := func(typ, id string, n int) int {
		f := url.Values{"type": {typ}, "id": {id}, "once": {fmt.Sprintf("f%d%031d", n, n)}, "tw_person": {"Karla VGKarte"}}
		return x.req("POST", "/terminal/vorgaenge/ergaenzen", f, x.devCookie, vorgJSONHdr).Code
	}
	set(true, false) // Wartungen aus: Wartung 404 mit Text, Störung läuft (hier 422: kein Text)
	if c := try("maintenance", x.maint, 1); c != 404 {
		t.Errorf("Wartung bei aus: %d", c)
	}
	if c := try("fault", x.fault, 2); c != 422 {
		t.Errorf("Störung bei Vorgänge an: %d", c)
	}
	set(false, true) // Vorgänge aus: Störung 404, Wartung läuft
	if c := try("fault", x.fault, 3); c != 404 {
		t.Errorf("Störung bei aus: %d", c)
	}
	if c := try("maintenance", x.maint, 4); c != 422 {
		t.Errorf("Wartung bei Wartungen an: %d", c)
	}
	rec := x.req("POST", "/terminal/vorgaenge/ergaenzen", url.Values{"type": {"fault"}, "id": {x.fault}, "once": {"a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5"}}, x.devCookie, vorgJSONHdr)
	if rep := vorgRep(t, rec); rec.Code != 404 || rep.OK || rep.Error == "" {
		t.Errorf("Aus meldet sich als JSON mit Text: %d %+v", rec.Code, rep)
	}
}
