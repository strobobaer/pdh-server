//go:build integration

// Gemeinsames Auslöser-Modul (D4): Ziele, Zustellungen, Zeitfenster.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run DocDelivery ./internal/web/
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func (e *protoEnv) deliveries(report string) int {
	e.t.Helper()
	return e.count(`SELECT count(*) FROM report_deliveries WHERE report_id = $1::uuid`, report)
}

// Anhang: genau einmal, auch bei parallelen Läufen; Zeitfenster; Fehler bricht den Lauf nicht ab.
func TestDocDeliveryAttachmentOnceIntegration(t *testing.T) {
	e := newProtoEnv(t)
	boss := e.person("ddboss", "", protoAllPerms...)
	e.warm()
	e.quiet()
	e.setting(settingProtoAutoMaint, "1")

	form := url.Values{"name": {"Anhang " + e.sfx}, "active": {"1"}, "event": {eventReleased}, "t_attachment": {"1"}}
	if code := e.trigger(boss, form); code != http.StatusSeeOther {
		t.Fatalf("Trigger speichern: %d", code)
	}
	if a := e.id(`SELECT action FROM doc_triggers WHERE name = $1`, "Anhang "+e.sfx); a != actionDeliver {
		t.Fatalf("Aktion %q", a)
	}
	// zweite Regel mit unerreichbarem Netzlaufwerk: Fehler bei einem Ziel hält das andere nicht auf
	e.exec(`INSERT INTO doc_triggers (name, active, event, action, targets, created_by)
		VALUES ($1, true, $2, 'deliver', $3::jsonb, $4::uuid)`, "Laufwerk "+e.sfx, eventReleased,
		`[{"kind":"drive","drive":"00000000-0000-4000-8000-000000000001","pattern":"{Art}/{Nummer}.pdf"},{"kind":"attachment"}]`, boss)
	p, _ := e.released(boss)

	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() { defer wg.Done(); e.h.runProtocolEvents(e.ctx) }()
	}
	wg.Wait()
	e.h.runProtocolEvents(e.ctx)

	if p.InfraID == "" {
		t.Fatal("Protokoll ohne Anlage")
	}
	// zwei Regeln mit Anhang-Ziel -> je Regel ein PDF an der Anlage (plus das Wartungsprotokoll selbst)
	n := e.count(`SELECT count(*) FROM attachments WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid AND mimetype = 'application/pdf'`, p.InfraID)
	base := len(e.pdfs("infrastructure", p.InfraID))
	if n != base || n < 2 {
		t.Fatalf("Anhänge an der Anlage: %d", n)
	}
	e.h.runProtocolEvents(e.ctx)
	if m := e.count(`SELECT count(*) FROM attachments WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid AND mimetype = 'application/pdf'`, p.InfraID); m != n {
		t.Fatalf("zweiter Lauf hängt nochmal an: %d -> %d", n, m)
	}
	if got := e.count(`SELECT count(*) FROM report_deliveries WHERE report_id = $1::uuid AND state = 'sent'`, p.ID); got != 2 {
		t.Fatalf("gesendete Zustellungen: %d", got)
	}
	// das kaputte Laufwerk steht als Fehler mit nächstem Versuch, genau ein Versuch
	var state string
	var attempts int
	var next *time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT state, attempts, next_try_at FROM report_deliveries WHERE report_id = $1::uuid AND target_key LIKE 'drive:%'`, p.ID).
		Scan(&state, &attempts, &next))
	if state != "error" || attempts != 1 || next == nil || next.Before(time.Now().Add(10*time.Minute)) {
		t.Fatalf("Laufwerk: %s %d %v", state, attempts, next)
	}
	// Wartezeit abgelaufen -> zweiter Versuch; bis dahin keiner
	e.exec(`UPDATE report_deliveries SET next_try_at = now() - interval '1 minute' WHERE report_id = $1::uuid AND state = 'error'`, p.ID)
	e.exec(`UPDATE doc_events SET done_at = NULL WHERE protocol_id = $1::uuid`, p.ID)
	e.h.runProtocolEvents(e.ctx)
	if got := e.count(`SELECT attempts FROM report_deliveries WHERE report_id = $1::uuid AND target_key LIKE 'drive:%'`, p.ID); got != 2 {
		t.Fatalf("zweiter Versuch: %d", got)
	}
}

// „unklar“ und „sending“ werden nie von selbst wiederholt.
func TestDocDeliveryNeverRetriesUnclearIntegration(t *testing.T) {
	e := newProtoEnv(t)
	boss := e.person("ddunk", "", protoAllPerms...)
	e.warm()
	e.quiet()
	e.setting(settingProtoAutoMaint, "1")
	e.exec(`INSERT INTO doc_triggers (name, active, event, action, targets, created_by)
		VALUES ($1, true, $2, 'deliver', '[{"kind":"attachment"}]'::jsonb, $3::uuid)`, "Unklar "+e.sfx, eventReleased, boss)
	rule := e.id(`SELECT id::text FROM doc_triggers WHERE name = $1`, "Unklar "+e.sfx)
	p, _ := e.released(boss)
	e.exec(`INSERT INTO report_deliveries (report_id, rule_id, target_key, target, state, error) VALUES ($1::uuid, $2::uuid, 'attachment', '{"kind":"attachment"}', 'unclear', 'x')`, p.ID, rule)
	e.h.runProtocolEvents(e.ctx)
	if n := len(e.pdfs("infrastructure", p.InfraID)); n > 1 { // höchstens das Wartungsprotokoll selbst
		t.Fatalf("unklare Zustellung wiederholt: %d PDFs", n)
	}
	if s := e.id(`SELECT state FROM report_deliveries WHERE report_id = $1::uuid`, p.ID); s != "unclear" {
		t.Fatalf("Zustand %s", s)
	}
	// hängendes „sending“ wird erst nach der Frist zu „unklar“, nie neu gesendet
	e.exec(`UPDATE report_deliveries SET state = 'sending', updated_at = now() WHERE report_id = $1::uuid`, p.ID)
	e.exec(`UPDATE doc_events SET done_at = NULL WHERE protocol_id = $1::uuid`, p.ID)
	e.h.runProtocolEvents(e.ctx)
	if s := e.id(`SELECT state FROM report_deliveries WHERE report_id = $1::uuid`, p.ID); s != "sending" {
		t.Fatalf("frisches sending verändert: %s", s)
	}
	e.exec(`UPDATE report_deliveries SET updated_at = now() - interval '2 hours' WHERE report_id = $1::uuid`, p.ID)
	e.h.runProtocolEvents(e.ctx)
	if s := e.id(`SELECT state FROM report_deliveries WHERE report_id = $1::uuid`, p.ID); s != "unclear" {
		t.Fatalf("altes sending nicht unklar: %s", s)
	}
}

// Speichern prüft Pfadmuster, Druckmenge, Drucker und Rechte; Zeitfenster sperrt den Lauf.
func TestDocDeliveryRuleChecksIntegration(t *testing.T) {
	e := newProtoEnv(t)
	boss := e.person("ddchk", "", protoAllPerms...)
	noprint := e.person("ddnop", "", protoAllPerms...)
	e.grant(noprint, permFormsPrint, "", false) // Verbot gilt auch gegen den Bereichsadministrator
	e.warm()
	e.quiet()
	e.setting(settingProtoAutoMaint, "1")
	printer := e.id(`INSERT INTO printers (name, kind, config, enabled) VALUES ('Netz '||$1::text, 'network', '{"host":"127.0.0.1","port":"1","protocol":"raw"}', TRUE) RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM printers WHERE id = $1::uuid`, printer) })
	drive := e.id(`INSERT INTO network_drives (key, name, kind, source) VALUES ('dd'||$1::text, 'Laufwerk', 'smb', '//x/y') RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM network_drives WHERE id = $1::uuid`, drive) })

	base := func(name string) url.Values {
		return url.Values{"name": {name + e.sfx}, "active": {"1"}, "event": {eventReleased}}
	}
	with := func(v url.Values, kv ...string) url.Values {
		for i := 0; i+1 < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	rejected := map[string]url.Values{
		"Pfad ..":        with(base("P1 "), "t_drive", drive, "t_pattern", "../x/{Nummer}.pdf"),
		"Pfad absolut":   with(base("P2 "), "t_drive", drive, "t_pattern", "/etc/{Nummer}.pdf"),
		"Platzhalter":    with(base("P3 "), "t_drive", drive, "t_pattern", "{Pfad}/{Nummer}.pdf"),
		"201 Kopien":     with(base("P4 "), "t_printer", printer, "t_copies", "201"),
		"0 Kopien":       with(base("P5 "), "t_printer", printer, "t_copies", "0"),
		"Laufwerk fehlt": with(base("P6 "), "t_drive", "00000000-0000-4000-8000-000000000009", "t_pattern", "{Nummer}.pdf"),
		"Drucker fehlt":  with(base("P7 "), "t_printer", "00000000-0000-4000-8000-000000000009", "t_copies", "1"),
		"Fenster rück":   with(base("P8 "), "t_attachment", "1", "valid_from", "2026-12-20", "valid_to", "2026-12-01"),
		"kein Ziel":      base("P9 "),
	}
	for name, v := range rejected {
		if code := e.trigger(boss, v); code == http.StatusSeeOther {
			t.Errorf("%s: gespeichert", name)
		}
	}
	// Druck ohne das Recht „Formulare drucken“
	if code := e.trigger(noprint, with(base("N "), "t_printer", printer, "t_copies", "2")); code == http.StatusSeeOther {
		t.Error("Druck ohne forms.print gespeichert")
	}
	if code := e.trigger(boss, with(base("OK "), "t_printer", printer, "t_copies", "200", "t_drive", drive, "t_pattern", "{Art}/{Jahr}/{Anlage}/{Nummer}.pdf", "t_attachment", "1")); code != http.StatusSeeOther {
		t.Fatalf("gültige Regel abgelehnt: %d", code)
	}

	// Druck gegen einen unerreichbaren Drucker: unklar, nie wiederholt; Anhang trotzdem erledigt
	e.quiet()
	e.exec(`UPDATE doc_triggers SET active = true WHERE name = $1`, "OK "+e.sfx)
	e.exec(`UPDATE doc_triggers SET targets = (SELECT jsonb_agg(x) FROM jsonb_array_elements(targets) x WHERE x->>'kind' IN ('print','attachment')) WHERE name = $1`, "OK "+e.sfx)
	p, _ := e.released(boss)
	e.h.runProtocolEvents(e.ctx)
	e.h.runProtocolEvents(e.ctx)
	if s := e.id(`SELECT state FROM report_deliveries WHERE report_id = $1::uuid AND target_key LIKE 'print:%'`, p.ID); s != "unclear" {
		t.Fatalf("Druck: %s", s)
	}
	if s := e.id(`SELECT state FROM report_deliveries WHERE report_id = $1::uuid AND target_key = 'attachment'`, p.ID); s != "sent" {
		t.Fatalf("Anhang: %s", s)
	}

	// Zeitfenster: Regel mit abgelaufenem Fenster liefert nichts
	e.quiet()
	e.exec(`INSERT INTO doc_triggers (name, active, event, action, targets, created_by, valid_to)
		VALUES ($1, true, $2, 'deliver', '[{"kind":"attachment"}]'::jsonb, $3::uuid, current_date - 5)`, "Fenster "+e.sfx, eventReleased, boss)
	q, _ := e.released(boss)
	e.h.runProtocolEvents(e.ctx)
	if n := e.deliveries(q.ID); n != 0 {
		t.Fatalf("Regel außerhalb des Zeitfensters lieferte %d", n)
	}
	// Zeitplan außerhalb des Fensters: kein Protokoll, Termin gilt als erledigt
	grp := e.id(`INSERT INTO user_groups (name, active) VALUES ('ddg'||$1::text, true) RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM user_groups WHERE id = $1::uuid`, grp) })
	rec := httptest.NewRecorder()
	e.h.ProtocolScheduleSave(rec, e.req(boss, "POST", "/protocols/zeitplan", url.Values{"name": {"Fenster " + e.sfx}, "active": {"1"},
		"subject": {"group"}, "group": {grp}, "frequency": {"daily"}, "at_time": {"00:00"}, "period": {"prev_day"},
		"valid_from": {"2020-01-01"}, "valid_to": {"2020-01-02"}}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("Zeitplan: %d %s", rec.Code, strings.TrimSpace(rec.Body.String()))
	}
	rule := e.id(`SELECT id::text FROM doc_schedules WHERE name = $1`, "Fenster "+e.sfx)
	e.exec(`UPDATE doc_schedules SET last_slot = now() - interval '3 days' WHERE id = $1::uuid`, rule)
	e.must(e.h.runProtocolSchedule(e.ctx, rule, time.Now()))
	if n := e.count(`SELECT count(*) FROM protocols WHERE rule_id = $1::uuid`, rule); n != 0 {
		t.Fatalf("Zeitplan außerhalb des Fensters erzeugte %d", n)
	}
	if r := e.id(`SELECT last_result FROM doc_schedules WHERE id = $1::uuid`, rule); !strings.Contains(r, "Zeitfenster") {
		t.Fatalf("Ergebnis %q", r)
	}
}

// Die Regelseite zeigt Zeitfenster und Ziele samt Auswahllisten.
func TestDocDeliveryRulesPageIntegration(t *testing.T) {
	e := newProtoEnv(t)
	boss := e.person("ddpage", "", protoAllPerms...)
	e.warm()
	e.quiet()
	if code := e.trigger(boss, url.Values{"name": {"Seite " + e.sfx}, "active": {"1"}, "event": {eventReleased}, "t_attachment": {"1"},
		"valid_from": {"2026-01-01"}, "win_day": {"1", "3"}}); code != http.StatusSeeOther {
		t.Fatalf("speichern: %d", code)
	}
	id := e.id(`SELECT id::text FROM doc_triggers WHERE name = $1`, "Seite "+e.sfx)
	e.must(os.Chdir(e.cwd + "/../..")) // render liest web/templates relativ zum Arbeitsordner
	rec := httptest.NewRecorder()
	e.h.ProtocolTriggers(rec, e.req(boss, "GET", "/protocols/trigger?edit="+id, nil))
	body := rec.Body.String()
	for _, want := range []string{`name="t_attachment"`, `name="valid_from" value="2026-01-01"`, `name="win_day" value="1" checked`, `name="win_day" value="2">`, "Anhang an der Anlage"} {
		if !strings.Contains(body, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
}
