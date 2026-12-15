//go:build integration

package web

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/infrastructure"
)

// Liste und Kurzansicht nennen die verknüpfte Störung nur, wer sie ansehen darf; die
// Rüstzeit-Zeilen zeigen Beginn und Dauer.
func TestDowntimeListFaultSightAndSetupRows(t *testing.T) {
	e := newKVPEnv(t)
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	var dept string
	if err := e.pool.QueryRow(t.Context(), `SELECT COALESCE(department_id::text, '') FROM infrastructure WHERE id = $1::uuid`, e.infraA).Scan(&dept); err != nil || dept == "" {
		t.Fatal("Abteilung der Anlage fehlt", err)
	}
	reader := e.person("vf_dl1", e.role("vf_dlr", map[string]string{"downtime.view": dept}))
	both := e.person("vf_dl2", e.role("vf_dlb", map[string]string{"downtime.view": dept, "faults.view": dept, "setup.view": dept}))
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = ANY($1::uuid[])`, []string{reader.ID, both.ID})

	var fault, dt, setup string
	title := "DLSTOER" + e.sfx
	e.must(e.pool.QueryRow(t.Context(), `INSERT INTO faults (title, description, infrastructure_id, created_by)
		VALUES ($1, '', $2::uuid, $3::uuid) RETURNING id::text`, title, e.infraA, reader.ID).Scan(&fault))
	e.must(e.pool.QueryRow(t.Context(), `INSERT INTO downtimes (infrastructure_id, reason_name, started_at, origin, fault_id, note)
		VALUES ($1::uuid, $2, now() - interval '1 hour', 'sync', $3::uuid, 'DLNOTIZ') RETURNING id::text`, e.infraA, "DLGRUND"+e.sfx, fault).Scan(&dt))
	var reason string
	e.must(e.pool.QueryRow(t.Context(), `SELECT id::text FROM setup_reasons ORDER BY sort LIMIT 1`).Scan(&reason))
	e.must(e.pool.QueryRow(t.Context(), `INSERT INTO setup_times (infrastructure_id, started_at, reason_id, button_name, origin, status, max_minutes, grace_minutes, operator_name)
		VALUES ($1::uuid, now() - interval '2 hours', $2::uuid, $3, 'manual', 'running', 60, 5, 'DLBED') RETURNING id::text`,
		e.infraA, reason, "DLTASTE"+e.sfx).Scan(&setup))
	t.Cleanup(func() {
		e.exec(`DELETE FROM setup_times WHERE id = $1::uuid`, setup)
		e.exec(`DELETE FROM downtimes WHERE id = $1::uuid`, dt)
		e.exec(`DELETE FROM faults WHERE id = $1::uuid`, fault)
	})

	link := `href="/faults/` + fault + `"`
	body := e.do(e.h.DowntimePage, "GET", "/downtime", both, nil, nil).Body.String()
	for _, want := range []string{"DLNOTIZ", link, title, "wa-grp-switch", `data-col="ende"`} {
		if !strings.Contains(body, want) {
			t.Errorf("Liste ohne %q", want)
		}
	}
	brief := e.do(e.h.DowntimeBriefWeb, "GET", "/downtime/"+dt+"/brief", both, map[string]string{"id": dt}, nil).Body.String()
	if !strings.Contains(brief, link) || !strings.Contains(brief, title) {
		t.Errorf("Kurzansicht ohne Störung:\n%s", brief)
	}
	csv := e.do(e.h.DowntimePage, "GET", "/downtime?export=csv", both, nil, nil).Body.String()
	if !strings.Contains(csv, title) {
		t.Errorf("CSV ohne Störung:\n%s", csv)
	}

	// ohne Störungsrecht: Stillstand ja, Störung weder Titel noch Verweis noch Suchtreffer
	for _, target := range []string{"/downtime", "/downtime?export=csv"} {
		b := e.do(e.h.DowntimePage, "GET", target, reader, nil, nil).Body.String()
		if !strings.Contains(b, "DLGRUND"+e.sfx) || strings.Contains(b, title) || strings.Contains(b, fault) {
			t.Errorf("%s ohne Störungsrecht: Stillstand fehlt oder Störung sichtbar", target)
		}
	}
	if b := e.do(e.h.DowntimePage, "GET", "/downtime?q="+url.QueryEscape(title), reader, nil, nil).Body.String(); strings.Contains(b, `data-wa-row="`+dt+`"`) {
		t.Error("Suche verrät den Titel der Störung")
	}
	if b := e.do(e.h.DowntimeBriefWeb, "GET", "/downtime/"+dt+"/brief", reader, map[string]string{"id": dt}, nil).Body.String(); strings.Contains(b, title) || strings.Contains(b, fault) {
		t.Errorf("Kurzansicht verrät die Störung:\n%s", b)
	}

	rows := e.do(e.h.SetupPage, "GET", "/setup", both, nil, nil).Body.String()
	for _, want := range []string{`data-wa-row="` + setup + `"`, "Beginn ", "läuft seit 2 Std.", "Bediener: DLBED"} {
		if !strings.Contains(rows, want) {
			t.Errorf("Rüstzeiten ohne %q", want)
		}
	}
	e.exec(`UPDATE setup_times SET status = 'done', ended_at = started_at + interval '25 minutes' WHERE id = $1::uuid`, setup)
	done := e.do(e.h.SetupPage, "GET", "/setup?tab=items&chip=done", both, nil, nil).Body.String()
	for _, want := range []string{"Beginn ", "Dauer 25 Min."} {
		if !strings.Contains(done, want) {
			t.Errorf("erledigte Rüstzeit ohne %q", want)
		}
	}
}

// Die Kennung für das Auffrischen kommt aus den Daten: neu bei Beginn und Ende, egal welcher Weg schreibt; der
// Farbton für Erledigtes steht nach dem Speichern in der Datenbank und nach einem Neustart wieder in der Seite.
func TestDowntimeStampAndDoneTint(t *testing.T) {
	e := newKVPEnv(t)
	stamp := func() string {
		e.h.dtStamp.at = time.Time{} // Zwischenspeicher für den Test leeren
		return e.h.downtimeStamp(t.Context())
	}
	before := stamp()
	var dt string
	e.must(e.pool.QueryRow(t.Context(), `INSERT INTO downtimes (infrastructure_id, reason_name, started_at, origin)
		VALUES ($1::uuid, 'DLLIVE', now() - interval '1 minute', 'manual') RETURNING id::text`, e.infraA).Scan(&dt))
	t.Cleanup(func() { e.exec(`DELETE FROM downtimes WHERE id = $1::uuid`, dt) })
	running := stamp()
	if before == "" || running == before {
		t.Errorf("Beginn ändert die Kennung nicht: %q %q", before, running)
	}
	e.exec(`UPDATE downtimes SET ended_at = now() WHERE id = $1::uuid`, dt)
	ended := stamp()
	if ended == running {
		t.Errorf("Ende ändert die Kennung nicht: %q", ended)
	}
	if again := stamp(); again != ended {
		t.Errorf("ohne Änderung neue Kennung: %q %q", ended, again)
	}
	status := e.do(e.h.maintStatus, "GET", "/wartung/status", nil, nil, nil).Body.String()
	if !strings.Contains(status, `"dt":"`+ended+`"`) || strings.Contains(status, "DLLIVE") || strings.Contains(status, dt) {
		t.Errorf("/wartung/status: %s", status)
	}

	old := ""
	_ = e.pool.QueryRow(t.Context(), `SELECT value FROM app_settings WHERE key = $1`, keyDoneTint).Scan(&old)
	t.Cleanup(func() {
		_ = e.h.setUpdateSetting(context.Background(), keyDoneTint, old)
		setDoneTint("")
		resetDefaultsCache()
	})
	e.must(e.h.setUpdateSetting(t.Context(), keyDoneTint, "mint"))
	setDoneTint("")
	resetDefaultsCache()
	e.h.loadDefaults(t.Context())
	if doneTintStyle() != doneTintCSS("mint") {
		t.Errorf("Farbton nicht aus der Datenbank: %q", doneTintStyle())
	}
}
