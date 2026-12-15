//go:build integration

package web

import "testing"

// G8 (Claude K3): Der Zähler „freigegebene Folien“ zählt keine Grafana-Folien mit alter Freigabe – der Schoner zeigt
// sie nie.
func TestSaverReleaseCountSkipsGrafana(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	before := h.saverReleaseCount(e.ctx)
	graf := e.id(`INSERT INTO terminal_slides (position, kind, title, body, active, duration_seconds, screensaver_release, url)
		VALUES ((SELECT COALESCE(MAX(position), 0) + 1 FROM terminal_slides), $1, 'G8', '', true, 10, true, '/grafana/d/x') RETURNING id::text`, slideKindGrafana)
	t.Cleanup(func() { e.exec(`DELETE FROM terminal_slides WHERE id = $1::uuid`, graf) })
	if got := h.saverReleaseCount(e.ctx); got != before {
		t.Fatalf("freigegebene Folien: %d, want %d (Grafana zählt nicht)", got, before)
	}
	e.saverSlide(slideKindText, true, "")
	if got := h.saverReleaseCount(e.ctx); got != before+1 {
		t.Fatalf("freigegebene Folien: %d, want %d (Textfolie zählt)", got, before+1)
	}
}
