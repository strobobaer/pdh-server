//go:build integration

package web

import (
	"net/http"
	"strings"
	"testing"

	"pdh/internal/core/infrastructure"
)

// Stillstände im neuen Rahmen: Liste mit Baum, Kurzansicht, Auswertung und Export – ohne Recht an
// der Anlage weder Zeile noch Name noch Kurzansicht.
func TestDowntimeNewFrameTree(t *testing.T) {
	e := newKVPEnv(t)
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	var dept string
	if err := e.pool.QueryRow(t.Context(), `SELECT COALESCE(department_id::text, '') FROM infrastructure WHERE id = $1::uuid`, e.infraA).Scan(&dept); err != nil || dept == "" {
		t.Fatal("Abteilung der Anlage fehlt", err)
	}
	viewer := e.person("vf_dt1", e.role("vf_dtr", map[string]string{"downtime.view": dept}))
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, viewer.ID)
	var own, foreign string
	for _, x := range []struct {
		infra, reason string
		id            *string
	}{{e.infraA, "DTEIGEN" + e.sfx, &own}, {e.infraB, "DTFREMD" + e.sfx, &foreign}} {
		if err := e.pool.QueryRow(t.Context(), `INSERT INTO downtimes (infrastructure_id, reason_name, started_at, origin)
			VALUES ($1::uuid, $2, now() - interval '1 hour', 'manual') RETURNING id::text`, x.infra, x.reason).Scan(x.id); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		e.exec(`DELETE FROM downtimes WHERE id = ANY($1::uuid[])`, []string{own, foreign})
	})

	w := e.do(e.h.DowntimePage, "GET", "/downtime", viewer, nil, nil)
	body := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("Liste: %d", w.Code)
	}
	for _, want := range []string{"wt-main", "DTEIGEN" + e.sfx, `data-wa-brief="/downtime/` + own + `/brief"`, "downtime-catalog"} {
		if !strings.Contains(body, want) {
			t.Errorf("Liste ohne %q", want)
		}
	}
	for _, target := range []string{"/downtime", "/downtime?tab=report", "/downtime?infra=" + e.infraB, "/downtime?export=csv"} {
		w := e.do(e.h.DowntimePage, "GET", target, viewer, nil, nil)
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "DTFREMD"+e.sfx) {
			t.Errorf("%s: %d oder fremder Stillstand", target, w.Code)
		}
		if !strings.Contains(w.Body.String(), "DTEIGEN"+e.sfx) {
			t.Errorf("%s: eigener Stillstand fehlt", target)
		}
	}
	if body := e.do(e.h.DowntimePage, "GET", "/downtime", viewer, nil, nil).Body.String(); !strings.Contains(body, `data-list-cols="stillstaende"`) {
		t.Errorf("Liste ohne Spaltenwahl")
	}
	if body := e.do(e.h.DowntimePage, "GET", "/downtime?tab=report&status=beendet", viewer, nil, nil).Body.String(); !strings.Contains(body, "Status und Suche wirken nur") {
		t.Errorf("Auswertung ohne Hinweis zu Status und Suche")
	}
	brief := e.do(e.h.DowntimeBriefWeb, "GET", "/downtime/"+own+"/brief", viewer, map[string]string{"id": own}, nil)
	for _, want := range []string{`data-wa-brief-for="` + own + `"`, "wa-brief-ribbon", "DTEIGEN" + e.sfx} {
		if !strings.Contains(brief.Body.String(), want) {
			t.Errorf("Kurzansicht ohne %q (%d): %s", want, brief.Code, brief.Body.String())
		}
	}
	if w := e.do(e.h.DowntimeBriefWeb, "GET", "/downtime/"+foreign+"/brief", viewer, map[string]string{"id": foreign}, nil); w.Code != http.StatusNotFound {
		t.Errorf("fremde Kurzansicht: %d", w.Code)
	}
}
