//go:build integration

// Karte „Betriebssystem“ im neuen Rahmen (Korrekturrunde der Schlussprüfung, F2): Der Abruf alle
// 5 Sekunden ist eine htmx-Anfrage ohne Einstellbaum. Die ersetzte Karte muss den Abschnitt
// weitertragen – sonst lädt der nächste Abruf alle Karten und „Abbrechen“ führt ins Cockpit.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestOSCardKeepsSectionIntegration ./internal/web/
package web

import (
	"strings"
	"testing"
)

func TestOSCardKeepsSectionIntegration(t *testing.T) {
	e := newSREnv(t)
	admin := e.person("osfr", coreAllPerms...)
	e.warm()
	e.inRepoRoot()
	poll := `hx-get="/core/settings?abschnitt=betriebssystem"`
	cancel := `href="/core/settings?abschnitt=betriebssystem#os-update"`
	get := func(query string, hx bool) string {
		r := e.req("GET", "/core/settings"+query, admin, nil)
		if hx {
			r.Header.Set("HX-Request", "true")
		}
		w := e.serve("/core/settings", e.h.CoreSettingsPage, r)
		if w.Code != 200 {
			t.Fatalf("%s: HTTP %d %.300s", query, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	for _, frame := range []string{"new", "classic"} {
		e.exec(`UPDATE users SET ui_frame = $2 WHERE id = $1::uuid`, admin, frame)
		// laufender Auftrag: die Karte ruft sich alle 5 Sekunden selbst ab
		startMWAgent(t, e.h, &mwAgent{replies: map[string]fakeReply{"GET /v1/os/status": {200, osJobBody("countdown")}}})
		for _, hx := range []bool{false, true} {
			body := get("?abschnitt=betriebssystem", hx)
			if want := frame == "new"; strings.Contains(body, poll) != want {
				t.Errorf("%s hx=%v: Abruf mit Abschnitt=%v, erwartet %v", frame, hx, !want, want)
			}
			if frame == "classic" && !strings.Contains(body, `hx-get="/core/settings"`) {
				t.Errorf("classic hx=%v: Abruf ohne Abschnitt fehlt (klassisch unverändert)", hx)
			}
		}
		// Rückfrage „nicht alles grün“: „Abbrechen“ führt in den Abschnitt zurück
		startMWAgent(t, e.h, &mwAgent{replies: map[string]fakeReply{"GET /v1/os/status": {200, osStatusBody("")}}})
		updateAskPut(admin, "Sicherung fehlt", nil)
		body := get("?abschnitt=betriebssystem&ask=os", true)
		if want := frame == "new"; strings.Contains(body, cancel) != want {
			t.Errorf("%s: „Abbrechen“ mit Abschnitt=%v, erwartet %v", frame, !want, want)
		}
	}
	// ein fremder oder unbekannter Abschnitt macht die Karte nicht zur Karte des Abschnitts
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, admin)
	startMWAgent(t, e.h, &mwAgent{replies: map[string]fakeReply{"GET /v1/os/status": {200, osJobBody("countdown")}}})
	if body := get("?abschnitt=updates", true); strings.Contains(body, poll) {
		t.Error("?abschnitt=updates: Abruf der Betriebssystem-Karte trägt einen fremden Abschnitt")
	}
}
