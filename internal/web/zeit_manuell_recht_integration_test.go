//go:build integration

// Nachbesserung 0.82.142: Zeit auf eine Anlage oder ein Fahrzeug nur mit Recht an der Anlage (zeitInfraAllowed)
// und nur auf aktive Anlagen. Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestZeitAnlageRecht' ./internal/web/
package web

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestZeitAnlageRechtAbteilung(t *testing.T) {
	z := newZeitEnv(t, true)
	mux := z.timeRouter()
	deptA, deptB := z.e.dept("ZRA"), z.e.dept("ZRB")
	plantA, plantB := z.e.infra("ZR Anlage A ", deptA, ""), z.e.infra("ZR Anlage B ", deptB, "")
	off := z.e.infra("ZR Anlage aus ", deptA, "")
	z.e.exec(`UPDATE infrastructure SET active = false WHERE id = $1::uuid`, off)
	u := z.e.user("zrviewer", "viewer", false)
	t.Cleanup(func() { z.e.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE user_id = $1::uuid`, u) })
	// Einzelrecht nur in A ersetzt das globale Rollenrecht „Infrastruktur ansehen“
	z.e.grant(u, "infrastructure.view", deptA, true)
	z.e.warm()
	c := z.pdhCookie(u, "viewer")
	slot := 0
	manual := func(infra string) (int, string) {
		slot++
		f := url.Values{"target_kind": {"plant"}, "infrastructure_id": {infra}, "description": {"Rundgang"},
			"started_at": {time.Now().Add(-time.Duration(2*slot) * time.Hour).Format("2006-01-02T15:04")},
			"ended_at":   {time.Now().Add(-time.Duration(2*slot-1) * time.Hour).Format("2006-01-02T15:04")}}
		rec := z.timeReq(mux, "POST", "/time/manual-web", f, c)
		return rec.Code, rec.Body.String()
	}
	if code, body := manual(plantA); code != 204 {
		t.Errorf("eigene Abteilung: %d %s", code, body)
	}
	if code, body := manual(plantB); code != 404 || !strings.Contains(body, "Anlage nicht gefunden") {
		t.Errorf("fremde Abteilung muss wie unbekannt antworten (404): %d %s", code, body)
	}
	codeOff, bodyOff := manual(off)
	if codeOff != 404 {
		t.Errorf("inaktive Anlage: %d", codeOff)
	}
	// dieselbe Antwort für fremde, inaktive und unbekannte Anlagen – nichts verrät den Zustand
	codeB, bodyB := manual(plantB)
	if codeB != codeOff || bodyB != bodyOff {
		t.Errorf("Antworten unterscheiden sich: fremd %d %q, inaktiv %d %q", codeB, bodyB, codeOff, bodyOff)
	}
	if n := z.count(`time_entries WHERE user_id = $1::uuid AND infrastructure_id = ANY($2::uuid[])`, u, []string{plantB, off}); n != "0" {
		t.Errorf("Buchungen auf fremde oder inaktive Anlage: %s", n)
	}
	// ohne Einschränkung (Rollenrecht überall) bleibt alles wie bisher
	z.e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid`, u)
	z.e.warm()
	if code, body := manual(plantB); code != 204 {
		t.Errorf("Rollenrecht überall: %d %s", code, body)
	}
}
