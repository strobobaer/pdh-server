//go:build integration

// Messmittel, Teil 3 (0.82.135): Ausgeben, Zurücknehmen, Versenden, Zurück, Ausmustern – Sperren,
// Zustände, Historie, Rechte.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Gauge ./internal/web/
package web

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
)

func (e *gaugeEnv) status(id string) string {
	e.t.Helper()
	return e.id(`SELECT status FROM gauges WHERE id = $1::uuid`, id)
}

func (e *gaugeEnv) moves(id, action string) int {
	return e.count(`SELECT COUNT(*) FROM gauge_moves WHERE gauge_id = $1::uuid AND action = $2`, id, action)
}

func TestGaugeIssueReturnSendStates(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	g := e.gauge("Ausgabe ", "", "")
	e.setDue(g, 100, 30)
	issuer := e.person("gis", "gauges.view", "gauges.issue")
	viewer := e.person("giv", "gauges.view")
	worker := e.person("giw")
	issue := func(uid string, f url.Values) string {
		w := e.serve("/gauges/{id}/issue", e.h.GaugeIssueWeb, e.req("POST", "/gauges/"+g+"/issue", uid, f))
		if w.Code == http.StatusForbidden {
			return "403"
		}
		return w.Header().Get("Location")
	}
	f := url.Values{"person_id": {worker}}

	if r := issue(viewer, f); r != "403" {
		t.Errorf("ohne Recht: %s", r)
	}
	if r := issue(issuer, url.Values{}); !strings.Contains(r, "fehler=") {
		t.Errorf("ohne Person: %s", r)
	}
	if r := issue(issuer, f); strings.Contains(r, "fehler=") || e.status(g) != "issued" {
		t.Fatalf("Ausgabe: %s %s", r, e.status(g))
	}
	if e.moves(g, "issue") != 1 {
		t.Error("Eintrag in der Historie fehlt")
	}
	if r := issue(issuer, f); !strings.Contains(r, "fehler=") {
		t.Errorf("zweite Ausgabe nicht abgewiesen: %s", r)
	}
	send := url.Values{"partner_id": {e.id(`SELECT gen_random_uuid()::text`)}}
	if w := e.serve("/gauges/{id}/send", e.h.GaugeSendWeb, e.req("POST", "/gauges/"+g+"/send", issuer, send)); !strings.Contains(w.Header().Get("Location"), "fehler=") || e.status(g) != "issued" {
		t.Errorf("Versand eines ausgegebenen Messmittels: %s", w.Header().Get("Location"))
	}
	if w := e.serve("/gauges/{id}/return", e.h.GaugeReturnWeb, e.req("POST", "/gauges/"+g+"/return", issuer, url.Values{})); strings.Contains(w.Header().Get("Location"), "fehler=") || e.status(g) != "available" {
		t.Errorf("Rücknahme: %s %s", w.Header().Get("Location"), e.status(g))
	}
	if e.moves(g, "return") != 1 {
		t.Error("Rücknahme nicht in der Historie")
	}
	// Versand an eine unbekannte Stelle wird abgewiesen, an eine echte klappt
	if w := e.serve("/gauges/{id}/send", e.h.GaugeSendWeb, e.req("POST", "/gauges/"+g+"/send", issuer, send)); !strings.Contains(w.Header().Get("Location"), "fehler=") {
		t.Error("unbekannte Kalibrierstelle nicht abgewiesen")
	}
	partner := e.id(`INSERT INTO business_partners (name, is_test_service) VALUES ('Kalibrierlabor ' || substr(gen_random_uuid()::text,1,6), true) RETURNING id::text`)
	ok := url.Values{"partner_id": {partner}}
	if w := e.serve("/gauges/{id}/send", e.h.GaugeSendWeb, e.req("POST", "/gauges/"+g+"/send", issuer, ok)); strings.Contains(w.Header().Get("Location"), "fehler=") || e.status(g) != "external" {
		t.Fatalf("Versand: %s %s", w.Header().Get("Location"), e.status(g))
	}
	if r := issue(issuer, f); !strings.Contains(r, "fehler=") || e.status(g) != "external" {
		t.Errorf("Ausgabe eines externen Messmittels: %s", r)
	}
	if w := e.serve("/gauges/{id}/receive", e.h.GaugeReceiveWeb, e.req("POST", "/gauges/"+g+"/receive", issuer, url.Values{})); e.status(g) != "available" {
		t.Errorf("Zurück: %s", w.Header().Get("Location"))
	}
	if e.moves(g, "send") != 1 || e.moves(g, "receive") != 1 {
		t.Error("Versand oder Rückgabe nicht in der Historie")
	}
}

func TestGaugeIssueRefusedWhenOverdueOrRetired(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	issuer := e.person("gis2", "gauges.view", "gauges.issue", "gauges.edit")
	worker := e.person("giw2")
	f := url.Values{"person_id": {worker}}
	over := e.gauge("Abgelaufen ", "", "")
	e.setDue(over, -3, 30)
	ret := e.gauge("Ausgemustert ", "", "")
	e.setDue(ret, 100, 30)
	for name, id := range map[string]string{"abgelaufen": over} {
		w := e.serve("/gauges/{id}/issue", e.h.GaugeIssueWeb, e.req("POST", "/gauges/"+id+"/issue", issuer, f))
		if !strings.Contains(w.Header().Get("Location"), "fehler=") || e.status(id) != "available" {
			t.Errorf("%s: Ausgabe nicht abgewiesen (%s)", name, e.status(id))
		}
	}
	if w := e.serve("/gauges/{id}/retire", e.h.GaugeRetireWeb, e.req("POST", "/gauges/"+ret+"/retire", issuer, url.Values{"note": {"defekt"}})); e.status(ret) != "retired" {
		t.Fatalf("Ausmustern: %s", w.Header().Get("Location"))
	}
	if e.moves(ret, "retire") != 1 {
		t.Error("Ausmustern nicht in der Historie")
	}
	w := e.serve("/gauges/{id}/issue", e.h.GaugeIssueWeb, e.req("POST", "/gauges/"+ret+"/issue", issuer, f))
	if !strings.Contains(w.Header().Get("Location"), "fehler=") || e.status(ret) != "retired" {
		t.Error("Ausgabe eines ausgemusterten Messmittels nicht abgewiesen")
	}
}

func TestGaugeConcurrentIssueOnlyOne(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	g := e.gauge("Gleichzeitig ", "", "")
	e.setDue(g, 100, 30)
	issuer := e.person("gis3", "gauges.view", "gauges.issue")
	a, b := e.person("gwa"), e.person("gwb")
	var wg sync.WaitGroup
	for _, p := range []string{a, b} {
		wg.Add(1)
		go func(p string) {
			defer wg.Done()
			e.serve("/gauges/{id}/issue", e.h.GaugeIssueWeb, e.req("POST", "/gauges/"+g+"/issue", issuer, url.Values{"person_id": {p}}))
		}(p)
	}
	wg.Wait()
	if n := e.moves(g, "issue"); n != 1 {
		t.Errorf("%d Ausgaben, erwartet genau 1", n)
	}
}
