//go:build integration

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Jeder Schritt, den die Oberfläche eines KVP-Vorschlags anbietet, lässt sich auch ausführen. Bis 0.82.508 gab
// KVPAdvanceWeb immer vier Werte mit, das SQL nannte je Schritt weniger: Der Vorschlag blieb stecken.
func TestKVPEveryStep(t *testing.T) {
	e := newKVPEnv(t)
	role := e.role("vf_kstep", map[string]string{"kvp.manage": "", "kvp.view": ""})
	u := e.person("vf_kstep1", role)
	steps := []struct {
		from, to, note string
		prepare        string // was vor dem Schritt erfüllt sein muss
		decided        bool   // Entscheidung mit Person und Begründung
		check          string // Ergebnis der Wirksamkeitsprüfung danach
		closed         bool
	}{
		{from: "submitted", to: "review"},
		{from: "submitted", to: "plan", note: "passt", decided: true, prepare: "benefit_score=4, effort_score=2, responsible_to=$2::uuid"},
		{from: "submitted", to: "parked", note: "später", decided: true},
		{from: "submitted", to: "rejected", note: "zu teuer", decided: true, closed: true},
		{from: "review", to: "plan", note: "passt", decided: true, prepare: "benefit_score=4, effort_score=2, responsible_to=$2::uuid"},
		{from: "review", to: "parked", note: "später", decided: true},
		{from: "review", to: "rejected", note: "zu teuer", decided: true, closed: true},
		{from: "parked", to: "review"},
		{from: "parked", to: "rejected", note: "doch nicht", decided: true, closed: true},
		{from: "plan", to: "do", prepare: "root_cause='U', target='Z', due_date=current_date+7, responsible_to=$2::uuid"},
		{from: "do", to: "check"},
		{from: "do", to: "plan"},
		{from: "check", to: "act", prepare: "check_result='effective', check_note='gemessen', responsible_to=$2::uuid", check: "effective"},
		{from: "check", to: "plan", prepare: "check_result='not_effective', check_note='zu wenig', responsible_to=$2::uuid"},
		{from: "act", to: "done", prepare: "standardization='Anweisung', responsible_to=$2::uuid", closed: true},
		{from: "act", to: "check"},
	}
	have := map[string]bool{}
	for _, s := range steps {
		have[s.from+">"+s.to] = true
		id := e.idea("KVSTEP", "")
		e.exec(`UPDATE kvp_ideas SET status = $2 WHERE id = $1::uuid`, id, s.from)
		if s.prepare != "" {
			set := s.prepare
			if !strings.Contains(set, "$2") {
				set += ", responsible_to=$2::uuid"
			}
			e.exec(`UPDATE kvp_ideas SET `+set+` WHERE id = $1::uuid`, id, u.ID)
		}
		if s.from == "plan" {
			e.exec(`INSERT INTO kvp_actions (idea_id, description, responsible_id, due_date, created_by) VALUES ($1::uuid, 'M', $2::uuid, current_date, $2::uuid)`, id, u.ID)
		}
		w := e.do(e.h.KVPAdvanceWeb, "POST", "/kvp/"+id+"/status", u, map[string]string{"id": id}, url.Values{"to": {s.to}, "note": {s.note}})
		loc, _ := url.QueryUnescape(w.Header().Get("Location"))
		if w.Code != http.StatusSeeOther && w.Code != http.StatusFound {
			t.Errorf("%s → %s: %d", s.from, s.to, w.Code)
		}
		if got := e.status(id); got != s.to {
			t.Errorf("%s → %s: Stand %s (%s)", s.from, s.to, got, loc)
			continue
		}
		var by, note, check, reviewer string
		var closed, archived bool
		e.must(e.pool.QueryRow(t.Context(), `SELECT COALESCE(decided_by::text, ''), decision_note, check_result, COALESCE(reviewer_id::text, ''), closed_at IS NOT NULL, archived_at IS NOT NULL
			FROM kvp_ideas WHERE id = $1::uuid`, id).Scan(&by, &note, &check, &reviewer, &closed, &archived))
		if s.decided != (by == u.ID) || (s.decided && note != s.note) {
			t.Errorf("%s → %s: Entscheidung von %q, Begründung %q", s.from, s.to, by, note)
		}
		if check != s.check || closed != s.closed || archived != s.closed {
			t.Errorf("%s → %s: Wirksamkeit %q, geschlossen %v, archiviert %v", s.from, s.to, check, closed, archived)
		}
		if s.to == "review" && reviewer != u.ID {
			t.Errorf("%s → %s: bewertende Person %q", s.from, s.to, reviewer)
		}
	}
	// Kein angebotener Schritt fehlt oben
	r := e.reqFor(u, "/kvp")
	for _, from := range []string{"submitted", "review", "parked", "plan", "do", "check", "act"} {
		for _, tr := range e.h.kvpTransitions(r.Context(), r, &kvpIdea{Status: from}) {
			if !have[from+">"+tr.To] {
				t.Errorf("Schritt %s → %s ist nicht geprüft", from, tr.To)
			}
		}
	}
}
