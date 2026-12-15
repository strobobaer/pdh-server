//go:build integration

// Abgelehntes Speichern: die Eingaben bleiben, nur für dieselbe Person und ohne fremde Namen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Gauge ./internal/web/
package web

import (
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func TestGaugeRejectedSaveKeepsInput(t *testing.T) {
	e := newGaugeEnv(t)
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	infB := e.infra("GD-B", e.dB, "")
	p := e.person("gdr", "gauges.view@"+e.dA, "gauges.edit@"+e.dA)
	other := e.person("gdr2", "gauges.view@"+e.dA, "gauges.edit@"+e.dA)
	g := e.gauge("Bestand ", e.dA, "")
	secret := e.id(`INSERT INTO business_partners (name) VALUES ('Geheimfirma ' || $1::text) RETURNING id::text`, e.sfx)
	t.Cleanup(func() { e.exec(`DELETE FROM business_partners WHERE id = $1::uuid`, secret) })
	e.inRepoRoot()
	form := url.Values{"name": {"Eingabe " + e.sfx}, "serial_no": {"SN-4711"}, "notes": {"Notiz bleibt"}, "new_kind": {"Neue Art X"},
		"interval_months": {"7"}, "last_calibrated": {"2026-01-02"}, "department_id": {e.dA}, "infrastructure_id": {infB},
		"calib_source": {"extern"}, "calib_partner_id": {secret}}

	for _, c := range []struct{ pattern, post, get, gauge string }{
		{"/gauges", "/gauges", "/gauges/new", ""},
		{"/gauges/{id}/edit", "/gauges/" + g + "/edit", "/gauges/{id}", g},
	} {
		w := e.serve(c.pattern, e.h.GaugeSaveWeb, e.req("POST", c.post, p, form))
		loc, err := url.Parse(w.Header().Get("Location"))
		e.must(err)
		if loc.Query().Get("fehler") == "" || loc.Query().Get("entwurf") == "" || strings.Contains(loc.RawQuery, "SN-4711") {
			t.Fatalf("%s: Weiterleitung %s", c.post, loc)
		}
		page := func(uid string) string {
			h := e.h.GaugeNewPage
			if c.gauge != "" {
				h = e.h.GaugePage
			}
			w := e.serve(c.get, h, e.req("GET", loc.String(), uid, nil))
			if w.Code != 200 {
				t.Fatalf("%s: %d", loc, w.Code)
			}
			return w.Body.String()
		}
		body := page(p)
		for _, want := range []string{`value="Eingabe ` + e.sfx + `"`, `value="SN-4711"`, "Notiz bleibt", `value="Neue Art X"`,
			`name="interval_months" value="7"`, `role="alert"`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: %q fehlt", c.get, want)
			}
		}
		if c.gauge == "" && !strings.Contains(body, `value="2026-01-02"`) {
			t.Error("Datum der letzten Kalibrierung fehlt")
		}
		if c.gauge != "" && !strings.Contains(body, "· Bestand ") {
			t.Error("Überschrift zeigt nicht die gespeicherte Bezeichnung")
		}
		if strings.Contains(body, "Geheimfirma") {
			t.Error("Name zur zurückgegebenen Kennung nachgeschlagen")
		}
		if strings.Contains(page(other), "SN-4711") {
			t.Error("Eingaben einer anderen Person gezeigt")
		}
	}
}
