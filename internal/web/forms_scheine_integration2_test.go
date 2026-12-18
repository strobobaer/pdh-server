//go:build integration

// D8-Korrekturrunde: Rechte des Messmittel-Scheins, des Arbeitsscheins und des Prüfprotokolls.
package web

import (
	"net/http"
	"strings"
	"testing"
)

func TestFormGaugeIssueRights(t *testing.T) {
	e := newGaugeEnv(t)
	g := e.gauge("FormMM", e.dA, "")
	mv := e.id(`INSERT INTO gauge_moves (gauge_id, action, person_id, created_by) VALUES ($1::uuid, 'issue', $2::uuid, $2::uuid) RETURNING id::text`, g, e.user("fmm-p", e.role, false))
	ok := e.person("fmm-ok", "gauges.view@"+e.dA, "forms.print@"+e.dA)
	noPrint := e.person("fmm-np", "gauges.view@"+e.dA)
	printB := e.person("fmm-pb", "gauges.view@"+e.dA, "forms.print@"+e.dB)
	foreign := e.person("fmm-fr", "gauges.view@"+e.dB, "forms.print@"+e.dB)
	get := func(uid string) int {
		return e.serve("/forms/ausgabeschein/messmittel/{id}", e.h.FormGaugeIssueWeb, e.req("GET", "/forms/ausgabeschein/messmittel/"+mv, uid, nil)).Code
	}
	for name, c := range map[string][2]any{"ohne forms.print": {noPrint, http.StatusForbidden}, "Drucken nur in fremder Abteilung": {printB, http.StatusNotFound},
		"Messmittel fremder Abteilung": {foreign, http.StatusNotFound}, "mit Rechten": {ok, http.StatusOK}} {
		if got := get(c[0].(string)); got != c[1].(int) {
			t.Errorf("%s: HTTP %d statt %d", name, got, c[1])
		}
	}
}

func TestFormWorkOrderAndInspectionRights(t *testing.T) {
	e := newGaugeEnv(t)
	infra := e.id(`INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "FormAnlage "+e.sfx)
	e.exec(`UPDATE infrastructure SET department_id = $1::uuid WHERE name LIKE 'FormAnlage%' || $2::text`, e.dA, e.sfx)
	creator := e.user("fwo-c", e.role, false)
	tk := e.id(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id) VALUES ($1, '', 'medium', 'open', $2::uuid, $3::uuid) RETURNING id::text`, "FormTicket "+e.sfx, creator, infra)
	ob := e.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title) VALUES ($1::uuid, 'inspection', $2) RETURNING id::text`, infra, "FormPrüfung "+e.sfx)
	lg := e.id(`INSERT INTO infra_obligation_log (obligation_id, done_on, result, done_by) VALUES ($1::uuid, CURRENT_DATE, 'ok', $2::uuid) RETURNING id::text`, ob, creator)
	cob := e.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title) VALUES ($1::uuid, 'cybersecurity', $2) RETURNING id::text`, infra, "FormCyber "+e.sfx)
	clg := e.id(`INSERT INTO infra_obligation_log (obligation_id, done_on, result, done_by) VALUES ($1::uuid, CURRENT_DATE, 'ok', $2::uuid) RETURNING id::text`, cob, creator)
	other := e.id(`INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "FormAnlage2 "+e.sfx)
	view := []string{"infrastructure.view@" + e.dA, "tickets.view@" + e.dA, "infrastructure.obligations@" + e.dA}
	ok := e.person("fwo-ok", append(view, "forms.print@"+e.dA)...)
	noPrint := e.person("fwo-np", view...)
	printB := e.person("fwo-pb", append(view, "forms.print@"+e.dB)...)
	for i := 0; i < 6; i++ {
		e.exec(`INSERT INTO ticket_actions (ticket_id, description, created_by) VALUES ($1::uuid, $2, $3::uuid)`, tk, "Maßnahme "+string(rune('A'+i)), creator)
	}
	if acts, err := e.h.workActionsLimitErr(e.ctx, "de", workKinds["ticket"], tk, 40); err != nil || len(acts) != 6 {
		t.Errorf("Arbeitsschein-Maßnahmen: %d (Fehler %v), erwartet 6 statt nur 3", len(acts), err)
	}
	if acts := e.h.workBriefActions(e.ctx, "de", workKinds["ticket"], tk); len(acts) != 3 {
		t.Errorf("Kurzansicht zeigt %d Maßnahmen statt 3", len(acts))
	}
	work := func(uid string) int {
		return e.serve("/forms/arbeitsschein/{kind}/{id}", e.h.FormWorkOrderWeb, e.req("GET", "/forms/arbeitsschein/ticket/"+tk, uid, nil)).Code
	}
	insp := func(uid, in, o, l string) int {
		return e.serve("/forms/pruefprotokoll/{id}/{oid}/{lid}", e.h.FormInspectionWeb, e.req("GET", "/forms/pruefprotokoll/"+in+"/"+o+"/"+l, uid, nil)).Code
	}
	if c := work(noPrint); c != http.StatusForbidden {
		t.Errorf("Arbeitsschein ohne forms.print: HTTP %d", c)
	}
	if c := work(printB); c != http.StatusNotFound {
		t.Errorf("Arbeitsschein, Drucken nur in fremder Abteilung: HTTP %d", c)
	}
	if c := work(ok); c != http.StatusOK {
		t.Errorf("Arbeitsschein mit Rechten: HTTP %d", c)
	}
	if c := insp(noPrint, infra, ob, lg); c != http.StatusForbidden {
		t.Errorf("Prüfprotokoll ohne forms.print: HTTP %d", c)
	}
	if c := insp(printB, infra, ob, lg); c != http.StatusNotFound {
		t.Errorf("Prüfprotokoll, Drucken nur in fremder Abteilung: HTTP %d", c)
	}
	if c := insp(ok, infra, ob, lg); c != http.StatusOK {
		t.Errorf("Prüfprotokoll mit Rechten: HTTP %d", c)
	}
	if c := insp(ok, infra, cob, clg); c != http.StatusNotFound {
		t.Errorf("Cybersecurity-Nachweis ohne Cyber-Recht: HTTP %d", c)
	}
	if c := insp(ok, other, ob, lg); c != http.StatusNotFound {
		t.Errorf("Eintrag einer fremden Anlage: HTTP %d", c)
	}
	if c := insp(ok, infra, ob, clg); c != http.StatusNotFound {
		t.Errorf("Nachweis eines anderen Eintrags: HTTP %d", c)
	}
}
// Der Anlagenpfad auf dem Schein stammt aus dem sichtbaren Baum: eine Anlage fremder Abteilung bleibt namenlos.
func TestFormInfraPathHidesForeign(t *testing.T) {
	e := newGaugeEnv(t)
	own := e.id(`INSERT INTO infrastructure (name, type, department_id) VALUES ($1, 'plant', $2::uuid) RETURNING id::text`, "FormEigene "+e.sfx, e.dA)
	foreign := e.id(`INSERT INTO infrastructure (name, type, department_id) VALUES ($1, 'plant', $2::uuid) RETURNING id::text`, "FormFremde "+e.sfx, e.dB)
	u := e.person("fip-u", "infrastructure.view@"+e.dA)
	req := e.req("GET", "/x", u, nil)
	if p := e.h.formInfraPath(req, own); !strings.Contains(p, "FormEigene") {
		t.Errorf("eigene Anlage: %q", p)
	}
	if p := e.h.formInfraPath(req, foreign); strings.Contains(p, "FormFremde") || p == "" {
		t.Errorf("fremde Anlage nennt ihren Namen oder fehlt: %q", p)
	}
}