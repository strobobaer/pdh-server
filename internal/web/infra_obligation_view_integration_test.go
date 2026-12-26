//go:build integration

// Reiter „Prüfungen & Nachweise“: welche Karten und Einträge eine Person je Anlage bekommt.
package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/core/listsort"
	"pdh/internal/core/users"
)

func TestObligationKindsOfByRights(t *testing.T) {
	e := newObEnv(t)
	dept := e.dept("KV-A")
	infra := e.infra("KV-Anlage", dept, "")
	uObl := e.user("kvo", "viewer", false)
	uCyber := e.user("kvc", "viewer", false)
	uAdm := e.user("kva", "viewer", false)
	e.grant(uObl, "infrastructure.obligations", dept, true)
	e.grant(uCyber, "infrastructure.cyber", dept, true)
	e.grant(uAdm, "infrastructure.admin", dept, true)
	e.warm()
	e.cleanupObligations(infra)
	insp := e.obligation(infra, "inspection", "KV-P", "")
	cyb := e.obligation(infra, "cybersecurity", "KV-C", "")
	spec := e.obligation(infra, "specification", "KV-S", "draft")
	e.exec(`INSERT INTO infra_obligation_log (obligation_id, done_on, result, note) VALUES ($1::uuid, CURRENT_DATE, 'ok', 'KV-Nachweis')`, cyb)
	e.exec(`INSERT INTO infra_obligation_log (obligation_id, done_on, result, note) VALUES ($1::uuid, CURRENT_DATE, 'ok', 'KV-Prüfung')`, insp)
	_ = spec

	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim"}
	kindsFor := func(uid string) []obligationKindView {
		req := withUser(httptest.NewRequest("GET", "/infrastructure/"+infra, nil), &users.User{ID: uid, Role: users.Role("viewer")})
		return h.obligationKindsOf(req.Context(), req, infra, listsort.Newest)
	}
	keys := func(k []obligationKindView) string {
		var s []string
		for _, v := range k {
			s = append(s, v.Def.Key)
		}
		return strings.Join(s, ",")
	}
	// Prüfpflichten-Recht: ohne Cybersecurity, Nachweise der übrigen Einträge geladen
	k := kindsFor(uObl)
	if keys(k) != "inspection,replacement,risk_assessment,specification,acceptance" || !k[0].Rights.Edit || len(k[0].Items) != 1 || len(k[0].Items[0].Log) != 1 {
		t.Errorf("Prüfpflichten-Recht: %s %+v", keys(k), k)
	}
	if due, n, _ := obligationSummary(k); n != 2 || due != 0 {
		t.Errorf("Zähler ohne Cybersecurity: fällig %d, gesamt %d", due, n)
	}
	// nur Cybersecurity-Recht: alle Karten, Cybersecurity mit Eintrag und Nachweis, sonst nur lesen
	k = kindsFor(uCyber)
	if keys(k) != "inspection,replacement,risk_assessment,cybersecurity,specification,acceptance" || !k[3].Rights.Edit || k[0].Rights.Edit || len(k[3].Items) != 1 || len(k[3].Items[0].Log) != 1 {
		t.Errorf("Cybersecurity-Recht: %s %+v", keys(k), k)
	}
	// Bereichsadministrator: alles, Löschen und Freigeben
	k = kindsFor(uAdm)
	if len(k) != 5 || !k[4].Rights.Release || !k[4].Rights.Delete {
		t.Errorf("Bereichsadministrator: %s %+v", keys(k), k)
	}
}
