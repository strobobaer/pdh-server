//go:build integration

// Zeiterfassung, HMI und Schichtplan im Terminal-Assistenten gegen eine echte PostgreSQL.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'WizardZeit|WizardAnzeige' ./internal/web/
package web

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func zeitOnce(n string) string { return "00000000000000000000000000" + n } // 32 Hex-Zeichen

func TestWizardZeitSeiteUndSchalter(t *testing.T) {
	z := newZeitEnv(t, false)
	if rec := z.req("GET", "/terminal/assistent/zeit", nil, z.devCookie, nil); rec.Code != 404 {
		t.Fatalf("ausgeschaltet: %d", rec.Code)
	}
	if rec := z.req("GET", "/terminal/assistent/zeit/liste", nil, z.devCookie, nil); rec.Code != 404 {
		t.Fatalf("Leseroute ausgeschaltet: %d", rec.Code)
	}
	z.enable(true)
	rec := z.req("GET", "/terminal/assistent/zeit", nil, z.devCookie, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `id="tw-data"`) || !strings.Contains(rec.Body.String(), `"fn":"zeit"`) {
		t.Fatalf("Seite: %d", rec.Code)
	}
	// Daten der gewählten Person
	rec = z.req("GET", "/terminal/assistent/zeit/liste?wer="+z.anna, nil, z.devCookie, nil)
	var ext map[string]any
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &ext) != nil || ext["personId"] != z.anna {
		t.Fatalf("liste: %d %s", rec.Code, rec.Body.String())
	}
	if can, _ := ext["can"].(map[string]any); can["kommen"] != true {
		t.Errorf("Kommen sollte erlaubt sein: %v", ext["can"])
	}
	// eine fremde Person steht nicht zur Auswahl
	rec = z.req("GET", "/terminal/assistent/zeit/liste?wer=00000000-0000-0000-0000-000000000001", nil, z.devCookie, nil)
	if json.Unmarshal(rec.Body.Bytes(), &ext) != nil || ext["personId"] != "" {
		t.Errorf("fremde Person: %s", rec.Body.String())
	}
	// IT-Geräte: Leseroute antwortet mit Liste
	if rec := z.req("GET", "/terminal/assistent/zeit/assets?q=zz", nil, z.devCookie, nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"assets"`) {
		t.Errorf("assets: %d %s", rec.Code, rec.Body.String())
	}
	// ohne Gerätesitzung kein Zugriff
	if rec := z.req("GET", "/terminal/assistent/zeit", nil, nil, nil); rec.Code == 200 {
		t.Errorf("ohne Anmeldung: %d", rec.Code)
	}
}

func TestWizardZeitBuchenEinmalig(t *testing.T) {
	z := newZeitEnv(t, true)
	post := func(path string, f url.Values) (int, terminalWizReply) {
		t.Helper()
		rec := z.req("POST", path, f, z.devCookie, vorgJSONHdr)
		var rep terminalWizReply
		_ = json.Unmarshal(rec.Body.Bytes(), &rep)
		if rep.Error == "" && !rep.OK {
			rep.Error = strings.TrimSpace(rec.Body.String())
		}
		return rec.Code, rep
	}
	// ohne Einmal-Kennung: nichts wird gebucht
	if code, _ := post("/terminal/zeit/buchen", url.Values{"kind": {"kommen"}, "who": {z.anna}}); code != 400 {
		t.Fatalf("ohne Kennung: %d", code)
	}
	if n := z.count(`attendance_events WHERE user_id = $1::uuid`, z.anna); n != "0" {
		t.Fatalf("ohne Kennung gebucht: %s", n)
	}
	f := url.Values{"kind": {"kommen"}, "who": {z.anna}, "once": {zeitOnce("1")}}
	code, rep := post("/terminal/zeit/buchen", f)
	if code != 200 || !rep.OK || rep.Message != "Kommen gebucht." {
		t.Fatalf("Kommen: %d %+v", code, rep)
	}
	// dieselbe Kennung noch einmal (verlorene Antwort): keine zweite Buchung
	code, rep = post("/terminal/zeit/buchen", f)
	if code != 200 || !rep.OK || !rep.Again {
		t.Fatalf("Wiederholung: %d %+v", code, rep)
	}
	if n := z.count(`attendance_events WHERE user_id = $1::uuid`, z.anna); n != "1" {
		t.Fatalf("doppelt gebucht: %s", n)
	}
	// ein Fehler kommt als JSON mit Text, die Eingaben bleiben
	code, rep = post("/terminal/zeit/buchen", url.Values{"kind": {"kommen"}, "who": {z.anna}, "once": {zeitOnce("2")}})
	if code != 409 || rep.OK || !strings.Contains(rep.Error, "schon gebucht") {
		t.Fatalf("zweites Kommen: %d %+v", code, rep)
	}
	// die angezeigte Person muss stimmen (ohne Karte darf keine Person angezeigt sein)
	code, rep = post("/terminal/zeit/buchen", url.Values{"kind": {"gehen"}, "who": {z.anna}, "once": {zeitOnce("3")}, "tw_person": {"Fremde Person"}})
	if code != 409 || rep.OK {
		t.Fatalf("falsche Person: %d %+v", code, rep)
	}
	// Arbeit beginnen (Sonstiges) und beenden, über die Schreibstelle
	code, rep = post("/terminal/zeit/arbeit/start", url.Values{"type": {"other"}, "id": {""}, "text": {"Aufräumen"}, "who": {z.anna}, "once": {zeitOnce("4")}})
	if code != 200 || !rep.OK || rep.Message != "Arbeit begonnen." {
		t.Fatalf("Arbeit beginnen: %d %+v", code, rep)
	}
	if n := z.count(`work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL`, z.anna); n != "1" {
		t.Fatalf("Arbeit läuft nicht: %s", n)
	}
	// Sonstiges ohne Text wird abgewiesen
	code, rep = post("/terminal/zeit/arbeit/start", url.Values{"type": {"other"}, "who": {z.berta}, "once": {zeitOnce("5")}})
	if code != 422 || rep.OK {
		t.Fatalf("ohne Text: %d %+v", code, rep)
	}
	code, rep = post("/terminal/zeit/arbeit/stop", url.Values{"who": {z.anna}, "once": {zeitOnce("6")}})
	if code != 200 || !rep.OK {
		t.Fatalf("Arbeit beenden: %d %+v", code, rep)
	}
	if n := z.count(`work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL`, z.anna); n != "0" {
		t.Fatalf("Arbeit läuft noch: %s", n)
	}
	// die Altseite bleibt unverändert (Weiterleitung statt JSON)
	if rec := z.req("POST", "/terminal/zeit/buchen", url.Values{"kind": {"gehen"}, "who": {z.anna}}, z.devCookie, nil); rec.Code != 303 {
		t.Fatalf("Altseite: %d", rec.Code)
	}
}

func TestWizardAnzeigeHMIundPlan(t *testing.T) {
	z := newZeitEnv(t, true)
	// HMI: ohne HMI öffnet die Seite mit leerer Liste
	if _, err := z.h.setTerminalFunctionsDetail(z.e.ctx, z.term, map[string]bool{"hmi": false, "schichtplan": false}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/terminal/assistent/hmi", "/terminal/assistent/hmi/liste", "/terminal/assistent/schichtplan", "/terminal/assistent/schichtplan/liste"} {
		if rec := z.req("GET", p, nil, z.devCookie, nil); rec.Code != 404 {
			t.Errorf("%s ausgeschaltet: %d", p, rec.Code)
		}
	}
	if _, err := z.h.setTerminalFunctionsDetail(z.e.ctx, z.term, map[string]bool{"hmi": true, "schichtplan": true, "vorgaenge": true}); err != nil {
		t.Fatal(err)
	}
	rec := z.req("GET", "/terminal/assistent/hmi", nil, z.devCookie, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"fn":"hmi"`) {
		t.Fatalf("hmi: %d", rec.Code)
	}
	rec = z.req("GET", "/terminal/assistent/schichtplan", nil, z.devCookie, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"view":true`) {
		t.Fatalf("schichtplan: %d", rec.Code)
	}
	rec = z.req("GET", "/terminal/assistent/schichtplan/liste?abt=00000000-0000-0000-0000-000000000009", nil, z.devCookie, nil)
	if strings.Contains(rec.Body.String(), `"rows":[{`) {
		t.Errorf("fremde Abteilung liefert Daten: %s", rec.Body.String())
	}
	// Leiste: Vorwahl über ?sel und ?act kommt in den Daten an
	rec = z.req("GET", "/terminal/assistent/vorgaenge?sel=fault:"+z.fault+"&act=start", nil, z.devCookie, nil)
	if b := rec.Body.String(); rec.Code != 200 || !strings.Contains(b, `"sel":"fault:`+z.fault+`"`) || !strings.Contains(b, `"act":"start"`) {
		t.Errorf("Vorwahl aus der Leiste fehlt: %d", rec.Code)
	}
	// die Leiste führt in den Assistenten
	if b := strings.NewReplacer("%3a", ":", "%3A", ":").Replace(z.req("GET", "/terminal/info", nil, z.devCookie, nil).Body.String()); !strings.Contains(b, `href="/terminal/assistent/vorgaenge?sel=fault:`+z.fault+`"`) {
		t.Error("Zeile der Vorgangsleiste führt nicht in den Assistenten")
	}
}
