//go:build integration

// Gemeinsames Auslöser-Modul (D4): Ziele, Zustellungen, Zeitfenster.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run DocDelivery ./internal/web/
package web

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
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

	form := url.Values{"name": {"Anhang " + e.sfx}, "active": {"1"}, "event": {eventReleased}, "kind": {"maintenance"}, "t_attachment": {"1"}}
	if code := e.trigger(boss, form); code != http.StatusSeeOther {
		t.Fatalf("Trigger speichern: %d", code)
	}
	if a := e.id(`SELECT action FROM doc_triggers WHERE name = $1`, "Anhang "+e.sfx); a != actionDeliver {
		t.Fatalf("Aktion %q", a)
	}
	// zweite Regel mit nicht eingebundenem Netzlaufwerk: Fehler bei einem Ziel hält das andere nicht auf
	drive := e.id(`INSERT INTO network_drives (key, name, kind, source, use_import_export) VALUES ('dda'||$1::text, 'Laufwerk A', 'smb', '//x/y', true) RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM network_drives WHERE id = $1::uuid`, drive) })
	e.exec(`INSERT INTO doc_triggers (name, active, event, action, targets, created_by)
		VALUES ($1, true, $2, 'deliver', $3::jsonb, $4::uuid)`, "Laufwerk "+e.sfx, eventReleased,
		`[{"kind":"drive","drive":"`+drive+`","pattern":"{Art}/{Nummer}.pdf"},{"kind":"attachment"}]`, boss)
	p, _ := e.released(boss)
	if p.InfraID == "" {
		t.Fatal("Protokoll ohne Anlage")
	}
	// das Protokoll hat seine Kopie an der Anlage schon: dann ist das Ziel erfüllt, ohne zweite Ablage
	if p.InfraAttachmentID == "" {
		t.Fatal("Wartungsprotokoll ohne Kopie an der Anlage")
	}
	pdfsAt := func() int {
		return e.count(`SELECT count(*) FROM attachments WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid AND mimetype = 'application/pdf'`, p.InfraID)
	}
	n0 := pdfsAt()
	e.h.runProtocolEvents(e.ctx)
	if pdfsAt() != n0 {
		t.Fatalf("zweite Kopie trotz vorhandener Kopie an der Anlage: %d -> %d", n0, pdfsAt())
	}
	if got := e.count(`SELECT count(*) FROM report_deliveries WHERE report_id = $1::uuid AND state = 'sent' AND target_key = 'attachment'`, p.ID); got != 2 {
		t.Fatalf("Anhang-Ziele erfüllt: %d", got)
	}
	// Protokoll ohne Auftrag und ohne vermerkte Kopie: zwei Regeln und parallele Läufe legen genau EINE Kopie ab
	e.exec(`DELETE FROM report_deliveries WHERE report_id = $1::uuid`, p.ID)
	e.exec(`UPDATE protocols SET infra_attachment_id = NULL, task_id = NULL WHERE id = $1::uuid`, p.ID)
	e.exec(`UPDATE doc_events SET done_at = NULL, retry_at = NULL WHERE protocol_id = $1::uuid`, p.ID)
	n := pdfsAt()
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() { defer wg.Done(); e.h.runProtocolEvents(e.ctx) }()
	}
	wg.Wait()
	e.h.runProtocolEvents(e.ctx)
	if m := pdfsAt(); m != n+1 {
		t.Fatalf("Anhänge an der Anlage: %d -> %d (erwartet genau +1)", n, m)
	}
	if e.id(`SELECT COALESCE(infra_attachment_id::text, '') FROM protocols WHERE id = $1::uuid`, p.ID) == "" {
		t.Fatal("Kopie nicht am Protokoll vermerkt")
	}
	e.h.runProtocolEvents(e.ctx)
	if m := pdfsAt(); m != n+1 {
		t.Fatalf("zweiter Lauf hängt nochmal an: %d -> %d", n+1, m)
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
	// das wartende Ereignis wird erst zum nächsten Versuch wieder aufgegriffen (nicht jede Minute)
	var retry *time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT retry_at FROM doc_events WHERE protocol_id = $1::uuid AND event = $2`, p.ID, eventReleased).Scan(&retry))
	if retry == nil || retry.Before(time.Now().Add(10*time.Minute)) {
		t.Fatalf("Wiederaufnahme des Ereignisses: %v", retry)
	}
	e.h.runProtocolEvents(e.ctx)
	if got := e.count(`SELECT attempts FROM report_deliveries WHERE report_id = $1::uuid AND target_key LIKE 'drive:%'`, p.ID); got != 1 {
		t.Fatalf("Versuch vor Ablauf der Wartezeit: %d", got)
	}
	// Wartezeit abgelaufen -> zweiter Versuch
	e.exec(`UPDATE report_deliveries SET next_try_at = now() - interval '1 minute' WHERE report_id = $1::uuid AND state = 'error'`, p.ID)
	e.exec(`UPDATE doc_events SET done_at = NULL, retry_at = now() - interval '1 minute' WHERE protocol_id = $1::uuid`, p.ID)
	e.h.runProtocolEvents(e.ctx)
	if got := e.count(`SELECT attempts FROM report_deliveries WHERE report_id = $1::uuid AND target_key LIKE 'drive:%'`, p.ID); got != 2 {
		t.Fatalf("zweiter Versuch: %d", got)
	}
}

// Nur die Entwurfskopie an der Anlage zählt nicht als abgelegt: das Ziel wartet, danach Fehler mit Wiederholung.
func TestDocDeliveryDraftCopyWaitsIntegration(t *testing.T) {
	e := newProtoEnv(t)
	boss := e.person("dddraft", "", protoAllPerms...)
	e.warm()
	e.quiet()
	e.setting(settingProtoAutoMaint, "1")
	e.exec(`INSERT INTO doc_triggers (name, active, event, action, targets, created_by)
		VALUES ($1, true, $2, 'deliver', '[{"kind":"attachment"}]'::jsonb, $3::uuid)`, "Entwurf "+e.sfx, eventReleased, boss)
	p, _ := e.released(boss)
	if p.TaskID == "" || p.InfraAttachmentID == "" {
		t.Skip("Protokoll ohne Auftrag oder Kopie")
	}
	// die vermerkte Kopie stammt aus der Zeit vor der Freigabe (Entwurf): protoPublishReleased ist gescheitert
	e.exec(`UPDATE attachments SET created_at = (SELECT released_at - interval '1 hour' FROM protocols WHERE id = $1::uuid)
		WHERE id = $2::uuid`, p.ID, p.InfraAttachmentID)
	e.exec(`DELETE FROM report_deliveries WHERE report_id = $1::uuid`, p.ID)
	e.exec(`UPDATE doc_events SET done_at = NULL, retry_at = NULL WHERE protocol_id = $1::uuid`, p.ID)
	e.h.runProtocolEvents(e.ctx)
	if n := e.count(`SELECT count(*) FROM report_deliveries WHERE report_id = $1::uuid AND state = 'sent'`, p.ID); n != 0 {
		t.Fatalf("Entwurfskopie zählt als versendet: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM doc_events WHERE protocol_id = $1::uuid AND done_at IS NULL`, p.ID); n == 0 {
		t.Fatal("Ereignis wartet nicht, obwohl die Kopie fehlt")
	}
	// nach der Wartezeit: Fehler mit nächstem Versuch, keine eigene zweite Kopie
	// freigegebene Protokolle sind unveränderlich: nur für diese eine Änderung die Auslöser der Sitzung aussetzen
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	_, err = tx.Exec(e.ctx, `SET LOCAL session_replication_role = replica`)
	e.must(err)
	_, err = tx.Exec(e.ctx, `UPDATE protocols SET released_at = now() - interval '10 minutes' WHERE id = $1::uuid`, p.ID)
	e.must(err)
	e.must(tx.Commit(e.ctx))
	e.exec(`UPDATE attachments SET created_at = now() - interval '1 hour' WHERE id = $2::uuid AND $1::uuid IS NOT NULL`, p.ID, p.InfraAttachmentID)
	n0 := e.count(`SELECT count(*) FROM attachments WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid AND mimetype = 'application/pdf'`, p.InfraID)
	e.h.runProtocolEvents(e.ctx)
	if s := e.id(`SELECT state FROM report_deliveries WHERE report_id = $1::uuid AND target_key = 'attachment'`, p.ID); s != "error" {
		t.Fatalf("Zustand nach der Wartezeit: %q", s)
	}
	if n := e.count(`SELECT count(*) FROM attachments WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid AND mimetype = 'application/pdf'`, p.InfraID); n != n0 {
		t.Fatalf("zweite Kopie neben dem Auftragsprotokoll: %d -> %d", n0, n)
	}
}

// Pfadmuster und Entfernen am eingetragenen Laufwerk nur mit Recht zum Verwalten; nicht mehr freigegebenes Laufwerk wird nicht still entfernt.
func TestDocDeliveryDriveRulesIntegration(t *testing.T) {
	e := newProtoEnv(t)
	boss := e.person("ddpat", "", protoAllPerms...)
	e.grant(boss, "system.manage_roles", "", true)
	plain := e.person("ddplain", "", protoAllPerms...)
	e.warm()
	e.quiet()
	drive := e.id(`INSERT INTO network_drives (key, name, kind, source, use_import_export) VALUES ('ddq'||$1::text, 'Laufwerk Q', 'smb', '//x/q', true) RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM network_drives WHERE id = $1::uuid`, drive) })
	name := "Muster " + e.sfx
	form := func(user string, kv ...string) url.Values {
		v := url.Values{"name": {name}, "active": {"1"}, "event": {eventReleased}}
		for i := 0; i+1 < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	if code := e.trigger(boss, form(boss, "t_drive", drive, "t_pattern", "{Nummer}.pdf")); code != http.StatusSeeOther {
		t.Fatalf("Anlegen: %d", code)
	}
	rule := e.id(`SELECT id::text FROM doc_triggers WHERE name = $1`, name)
	// ohne Recht: anderes Muster am selben Laufwerk abgelehnt, gleiches Muster erlaubt, Entfernen abgelehnt
	if code := e.trigger(plain, form(plain, "id", rule, "t_drive", drive, "t_pattern", "{Art}/{Nummer}.pdf")); code == http.StatusSeeOther {
		t.Error("Pfadmuster ohne Recht geändert")
	}
	if code := e.trigger(plain, form(plain, "id", rule, "t_attachment", "1", "kind", "maintenance")); code == http.StatusSeeOther {
		t.Error("Netzlaufwerk ohne Recht entfernt")
	}
	if code := e.trigger(plain, form(plain, "id", rule, "t_drive", drive, "t_pattern", "{Nummer}.pdf", "t_attachment", "1", "kind", "maintenance")); code != http.StatusSeeOther {
		t.Errorf("unverändertes Laufwerk ohne Recht abgelehnt: %d", code)
	}
	// Laufwerk nicht mehr freigegeben: Speichern verweigert mit Hinweis, Ziel bleibt
	e.exec(`UPDATE network_drives SET use_import_export = false WHERE id = $1::uuid`, drive)
	if code := e.trigger(boss, form(boss, "id", rule, "t_attachment", "1", "kind", "maintenance")); code != http.StatusSeeOther {
		// Entfernen mit Recht ist erlaubt; der Hinweis gilt nur, wenn das Laufwerk weiter eingetragen bleibt
		t.Fatalf("Entfernen mit Recht: %d", code)
	}
	e.exec(`UPDATE doc_triggers SET targets = $2::jsonb WHERE id = $1::uuid`, rule, `[{"kind":"drive","drive":"`+drive+`","pattern":"{Nummer}.pdf"}]`)
	if code := e.trigger(boss, form(boss, "id", rule, "t_drive", drive, "t_pattern", "{Nummer}.pdf")); code == http.StatusSeeOther {
		t.Error("nicht mehr freigegebenes Laufwerk wurde still übernommen")
	}
	if n := e.count(`SELECT count(*) FROM doc_triggers WHERE id = $1::uuid AND targets::text LIKE '%'||$2||'%'`, rule, drive); n != 1 {
		t.Fatalf("Ziel entfernt: %d", n)
	}
}

// Die Wartezeit eines Ereignisses richtet sich nur nach Regeln, die noch gelten.
func TestDocDeliveryRetryOnlyActiveRulesIntegration(t *testing.T) {
	e := newProtoEnv(t)
	boss := e.person("ddretry", "", protoAllPerms...)
	e.warm()
	e.quiet()
	e.setting(settingProtoAutoMaint, "1")
	drive := e.id(`INSERT INTO network_drives (key, name, kind, source, use_import_export) VALUES ('ddt'||$1::text, 'Laufwerk T', 'smb', '//x/t', true) RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM network_drives WHERE id = $1::uuid`, drive) })
	e.exec(`INSERT INTO doc_triggers (name, active, event, action, targets, created_by)
		VALUES ($1, true, $2, 'deliver', $3::jsonb, $4::uuid)`, "Alt "+e.sfx, eventReleased,
		`[{"kind":"drive","drive":"`+drive+`","pattern":"{Nummer}.pdf"}]`, boss)
	p, _ := e.released(boss)
	e.h.runProtocolEvents(e.ctx)
	if e.id(`SELECT COALESCE(retry_at::text, '') FROM doc_events WHERE protocol_id = $1::uuid AND event = $2`, p.ID, eventReleased) == "" {
		t.Fatal("Wartezeit fehlt nach Fehler")
	}
	// Regel wird ausgeschaltet: keine Wartezeit mehr aus ihren Zustellungen
	e.exec(`UPDATE doc_triggers SET active = false WHERE name = $1`, "Alt "+e.sfx)
	e.exec(`UPDATE doc_events SET retry_at = NULL, done_at = NULL WHERE protocol_id = $1::uuid`, p.ID)
	e.h.runProtocolEvents(e.ctx)
	if e.id(`SELECT COALESCE(retry_at::text, '') FROM doc_events WHERE protocol_id = $1::uuid AND event = $2`, p.ID, eventReleased) != "" {
		t.Fatal("Wartezeit aus einer ausgeschalteten Regel")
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
	e.exec(`UPDATE doc_events SET retry_at = NULL WHERE protocol_id = $1::uuid`, p.ID)
	e.h.runProtocolEvents(e.ctx)
	if s := e.id(`SELECT state FROM report_deliveries WHERE report_id = $1::uuid`, p.ID); s != "unclear" {
		t.Fatalf("altes sending nicht unklar: %s", s)
	}
}

// Speichern prüft Pfadmuster, Druckmenge, Drucker und Rechte; Zeitfenster sperrt den Lauf.
func TestDocDeliveryRuleChecksIntegration(t *testing.T) {
	e := newProtoEnv(t)
	boss := e.person("ddchk", "", protoAllPerms...)
	e.grant(boss, "system.manage_roles", "", true) // neue Netzlaufwerke darf nur festlegen, wer sie verwalten darf
	noprint := e.person("ddnop", "", protoAllPerms...)
	e.grant(noprint, permFormsPrint, "", false) // Verbot gilt auch gegen den Bereichsadministrator
	e.warm()
	e.quiet()
	e.setting(settingProtoAutoMaint, "1")
	printer := e.id(`INSERT INTO printers (name, kind, config, enabled) VALUES ('Netz '||$1::text, 'network', '{"host":"127.0.0.1","port":"1","protocol":"raw"}', TRUE) RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM printers WHERE id = $1::uuid`, printer) })
	drive := e.id(`INSERT INTO network_drives (key, name, kind, source, use_import_export) VALUES ('dd'||$1::text, 'Laufwerk', 'smb', '//x/y', true) RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM network_drives WHERE id = $1::uuid`, drive) })
	plainDrive := e.id(`INSERT INTO network_drives (key, name, kind, source) VALUES ('ddp'||$1::text, 'Ohne Freigabe', 'smb', '//x/z') RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM network_drives WHERE id = $1::uuid`, plainDrive) })
	roDrive := e.id(`INSERT INTO network_drives (key, name, kind, source, use_import_export, read_only) VALUES ('ddr'||$1::text, 'Nur lesen', 'smb', '//x/r', true, true) RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM network_drives WHERE id = $1::uuid`, roDrive) })
	nodrives := e.person("ddnod", "", protoAllPerms...)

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
		// Anhang nur für Wartungsprotokolle
		"Anhang ohne Art":   with(base("P10 "), "t_attachment", "1"),
		"Anhang Zeitprot.":  with(base("P11 "), "t_attachment", "1", "kind", "time"),
		"Laufwerk ohne Frg": with(base("P12 "), "t_drive", plainDrive, "t_pattern", "{Nummer}.pdf"),
		"Laufwerk lesend":   with(base("P13 "), "t_drive", roDrive, "t_pattern", "{Nummer}.pdf"),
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
	// ein neues Netzlaufwerk darf nur festlegen, wer Netzlaufwerke verwalten darf
	if code := e.trigger(nodrives, with(base("ND "), "t_drive", drive, "t_pattern", "{Nummer}.pdf")); code == http.StatusSeeOther {
		t.Error("Netzlaufwerk ohne Recht zum Verwalten festgelegt")
	}
	if code := e.trigger(boss, with(base("OK "), "kind", "maintenance", "t_printer", printer, "t_copies", "200", "t_drive", drive, "t_pattern", "{Art}/{Jahr}/{Anlage}/{Nummer}.pdf", "t_attachment", "1")); code != http.StatusSeeOther {
		t.Fatalf("gültige Regel abgelehnt: %d", code)
	}

	// Druck gegen einen unerreichbaren Drucker: sicher nicht gedruckt, also Fehler mit späterem Versuch (nicht sofort); Anhang trotzdem erledigt
	e.quiet()
	e.exec(`UPDATE doc_triggers SET active = true WHERE name = $1`, "OK "+e.sfx)
	e.exec(`UPDATE doc_triggers SET targets = (SELECT jsonb_agg(x) FROM jsonb_array_elements(targets) x WHERE x->>'kind' IN ('print','attachment')) WHERE name = $1`, "OK "+e.sfx)
	p, _ := e.released(boss)
	e.h.runProtocolEvents(e.ctx)
	e.h.runProtocolEvents(e.ctx)
	if s := e.id(`SELECT state FROM report_deliveries WHERE report_id = $1::uuid AND target_key LIKE 'print:%' AND attempts = 1 AND next_try_at > NOW()`, p.ID); s != "error" {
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
	if code := e.trigger(boss, url.Values{"name": {"Seite " + e.sfx}, "active": {"1"}, "event": {eventReleased}, "kind": {"maintenance"}, "t_attachment": {"1"},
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

func (e *protoEnv) deliverRule(name, owner, targets string) {
	e.t.Helper()
	e.exec(`INSERT INTO doc_triggers (name, active, event, action, targets, created_by)
		VALUES ($1, true, $2, 'deliver', $3::jsonb, $4::uuid)`, name+" "+e.sfx, eventReleased, targets, owner)
}

func (e *protoEnv) deliveryState(report, keyLike string) (state, errText string, attempts int, next *time.Time) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT state, error, attempts, next_try_at FROM report_deliveries WHERE report_id = $1::uuid AND target_key LIKE $2`,
		report, keyLike).Scan(&state, &errText, &attempts, &next))
	return
}

// Mail-Ziel: Erfolg; Mailserver nicht erreichbar -> Fehler mit Wiederholung (kein „abgelehnt“); danach
// zugestellt, genau einmal. last_error bleibt beim Warten stehen und die Regelliste zählt den Fehler.
func TestDocDeliveryMailIntegration(t *testing.T) {
	e := newProtoEnv(t)
	boss := e.person("ddmail", "", protoAllPerms...)
	e.warm()
	e.quiet()
	e.setting(settingProtoAutoMaint, "1")
	addr := e.id(`SELECT email FROM users WHERE id = $1::uuid`, boss)
	e.deliverRule("Mail", boss, `[{"kind":"mail","users":["`+boss+`"]}]`)

	p, _ := e.released(boss)
	e.h.runProtocolEvents(e.ctx)
	if s, _, _, _ := e.deliveryState(p.ID, "mail:%"); s != "sent" {
		t.Fatalf("Mail: %s", s)
	}
	if n := e.mailsTo(addr); n != 1 {
		t.Fatalf("Mails an %s: %d", addr, n)
	}

	// Mailserver nicht erreichbar: Fehler mit Wiederholung
	e.quiet()
	e.exec(`UPDATE doc_triggers SET active = true WHERE name = $1`, "Mail "+e.sfx)
	ok := e.h.mailRawSMTPFn
	e.h.mailRawSMTPFn = func(string, []string, []byte) error { return errors.New("Verbindung abgelehnt") }
	q, _ := e.released(boss)
	e.h.runProtocolEvents(e.ctx)
	s, msg, att, next := e.deliveryState(q.ID, "mail:%")
	if s != "error" || att != 1 || next == nil || next.Before(time.Now().Add(10*time.Minute)) || !strings.HasPrefix(msg, protoSendFailedPrefix) {
		t.Fatalf("Mail ohne Server: %s %q %d %v", s, msg, att, next)
	}
	var ran *time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT last_run_at FROM doc_triggers WHERE name = $1`, "Mail "+e.sfx).Scan(&ran))
	if lastErr := e.id(`SELECT last_error FROM doc_triggers WHERE name = $1`, "Mail "+e.sfx); !strings.HasPrefix(lastErr, protoSendFailedPrefix) {
		t.Fatalf("last_error: %q", lastErr)
	}
	// Regelliste: Zähler der Zustellungen mit Fehler
	e.must(os.Chdir(e.cwd + "/../.."))
	rec := httptest.NewRecorder()
	e.h.ProtocolTriggers(rec, e.req(boss, "GET", "/protocols/trigger", nil))
	if body := rec.Body.String(); !strings.Contains(body, "Zustellungen: 1 Fehler") {
		t.Errorf("Regelliste ohne Zähler der fehlerhaften Zustellungen")
	}
	// Warten ändert weder Fehlertext noch Zeit des Laufs
	e.exec(`UPDATE doc_events SET done_at = NULL, retry_at = NULL WHERE protocol_id = $1::uuid`, q.ID)
	e.h.runProtocolEvents(e.ctx)
	var ran2 *time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT last_run_at FROM doc_triggers WHERE name = $1`, "Mail "+e.sfx).Scan(&ran2))
	if lastErr := e.id(`SELECT last_error FROM doc_triggers WHERE name = $1`, "Mail "+e.sfx); !strings.HasPrefix(lastErr, protoSendFailedPrefix) || !ran2.Equal(*ran) {
		t.Fatalf("Warten veränderte das Ergebnis der Regel: %q %v %v", lastErr, ran, ran2)
	}
	// Server wieder da, Wartezeit um: zweiter Versuch stellt zu, genau einmal
	e.h.mailRawSMTPFn = ok
	before := e.mailsTo(addr)
	e.exec(`UPDATE report_deliveries SET next_try_at = now() - interval '1 minute' WHERE report_id = $1::uuid`, q.ID)
	e.exec(`UPDATE doc_events SET done_at = NULL, retry_at = NULL WHERE protocol_id = $1::uuid`, q.ID)
	e.h.runProtocolEvents(e.ctx)
	e.h.runProtocolEvents(e.ctx)
	if s, _, att, _ := e.deliveryState(q.ID, "mail:%"); s != "sent" || att != 2 {
		t.Fatalf("nach dem zweiten Versuch: %s %d", s, att)
	}
	if n := e.mailsTo(addr) - before; n != 1 {
		t.Fatalf("Mails beim zweiten Versuch: %d", n)
	}
	if lastErr := e.id(`SELECT last_error FROM doc_triggers WHERE name = $1`, "Mail "+e.sfx); lastErr != "" {
		t.Fatalf("last_error nach Erfolg: %q", lastErr)
	}
}

// Rechte zur Laufzeit: verliert die Person der Regel Recht zum Drucken oder zum Senden an fremde
// Adressen, werden diese Ziele übersprungen (nie gesendet, nie gedruckt); das übrige Ziel läuft.
func TestDocDeliveryRuntimeRightsIntegration(t *testing.T) {
	e := newProtoEnv(t)
	boss := e.person("ddrt0", "", protoAllPerms...)
	own := e.person("ddrt", "", permFormsView, permFormsCreate, permFormsAdmin, "maintenance.view")
	e.grant(own, permFormsPrint, "", false)
	e.grant(own, permFormsRelease, "", false)
	e.warm()
	e.quiet()
	e.setting(settingProtoAutoMaint, "1")
	printer := e.id(`INSERT INTO printers (name, kind, config, enabled) VALUES ('Netz '||$1::text, 'network', '{"host":"127.0.0.1","port":"1","protocol":"raw"}', TRUE) RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM printers WHERE id = $1::uuid`, printer) })
	e.deliverRule("Rechte", own, `[{"kind":"print","printer":"`+printer+`","copies":1},{"kind":"mail","emails":["extern@example.org"]},{"kind":"attachment"}]`)
	p, _ := e.released(boss)
	e.h.runProtocolEvents(e.ctx)
	if s, _, _, _ := e.deliveryState(p.ID, "print:%"); s != "skipped" {
		t.Errorf("Druck ohne Recht: %s", s)
	}
	if s, m, _, _ := e.deliveryState(p.ID, "mail:%"); s != "skipped" || !strings.Contains(m, "außerhalb der Benutzerliste") {
		t.Errorf("Mail an fremde Adresse ohne Recht: %s %q", s, m)
	}
	if s, _, _, _ := e.deliveryState(p.ID, "attachment"); s != "sent" {
		t.Errorf("Anhang: %s", s)
	}
	if n := e.mailsTo("extern@example.org"); n != 0 {
		t.Errorf("Mail an fremde Adresse gesendet: %d", n)
	}
}

// Netzlaufwerk: Erfolg schreibt die Datei, überschreibt nie; ein Laufwerk, das nicht mehr für
// Import & Export freigegeben ist, wird zur Laufzeit abgelehnt.
func TestDocDeliveryDriveIntegration(t *testing.T) {
	e := newProtoEnv(t)
	boss := e.person("dddrv", "", protoAllPerms...)
	e.warm()
	e.quiet()
	e.setting(settingProtoAutoMaint, "1")
	dir := t.TempDir()
	drive := e.id(`INSERT INTO network_drives (key, name, kind, source, use_import_export) VALUES ('ddl'||$1::text, 'Lokal', 'local', $2, true) RETURNING id::text`, e.sfx, dir)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM network_drives WHERE id = $1::uuid`, drive) })
	e.deliverRule("Lokal", boss, `[{"kind":"drive","drive":"`+drive+`","pattern":"{Art}/{Nummer}.pdf"}]`)
	p, _ := e.released(boss)
	e.h.runProtocolEvents(e.ctx)
	if s, m, _, _ := e.deliveryState(p.ID, "drive:%"); s != "sent" {
		t.Fatalf("Laufwerk: %s %q", s, m)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*", "*.pdf"))
	if len(files) != 1 {
		t.Fatalf("Dateien auf dem Laufwerk: %v", files)
	}
	first, _ := os.ReadFile(files[0])
	if len(first) == 0 {
		t.Fatal("leere Datei")
	}
	// noch einmal ausführen (Zustellung vergessen): die vorhandene Datei bleibt, es gibt keine Überschreibung
	e.exec(`DELETE FROM report_deliveries WHERE report_id = $1::uuid`, p.ID)
	e.exec(`UPDATE doc_events SET done_at = NULL, retry_at = NULL WHERE protocol_id = $1::uuid`, p.ID)
	e.h.runProtocolEvents(e.ctx)
	files, _ = filepath.Glob(filepath.Join(dir, "*", "*.pdf"))
	if len(files) != 2 {
		t.Fatalf("Dateien nach der Wiederholung: %v", files)
	}
	if again, _ := os.ReadFile(files[0]); !bytes.Equal(again, first) && !bytes.Equal(mustRead(t, files[1]), first) {
		t.Fatal("die erste Datei wurde überschrieben")
	}
	// Freigabe für Import & Export zurückgenommen: zur Laufzeit abgelehnt, nichts geschrieben
	e.exec(`UPDATE network_drives SET use_import_export = false WHERE id = $1::uuid`, drive)
	e.exec(`DELETE FROM report_deliveries WHERE report_id = $1::uuid`, p.ID)
	e.exec(`UPDATE doc_events SET done_at = NULL, retry_at = NULL WHERE protocol_id = $1::uuid`, p.ID)
	e.h.runProtocolEvents(e.ctx)
	if s, _, _, _ := e.deliveryState(p.ID, "drive:%"); s != "skipped" {
		t.Fatalf("Laufwerk ohne Freigabe: %s", s)
	}
	if files, _ = filepath.Glob(filepath.Join(dir, "*", "*.pdf")); len(files) != 2 {
		t.Fatalf("Datei trotz fehlender Freigabe geschrieben: %v", files)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Stau: wartende Ereignisse (Wiederholung steht aus) verdrängen neue nicht aus der Auswahl.
func TestDocDeliveryBacklogIntegration(t *testing.T) {
	e := newProtoEnv(t)
	boss := e.person("ddbl", "", protoAllPerms...)
	e.warm()
	e.quiet()
	e.setting(settingProtoAutoMaint, "1")
	e.exec(`INSERT INTO doc_events (key, event, created_at, retry_at)
		SELECT 'dd-backlog-' || $1::text || '-' || n, $2, now() - interval '1 day', now() + interval '1 hour' FROM generate_series(1, 150) n`, e.sfx, eventReleased)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM doc_events WHERE key LIKE 'dd-backlog-' || $1 || '-%'`, e.sfx)
	})
	e.deliverRule("Stau", boss, `[{"kind":"attachment"}]`)
	p, _ := e.released(boss)
	e.h.runProtocolEvents(e.ctx)
	if s, _, _, _ := e.deliveryState(p.ID, "attachment"); s != "sent" {
		t.Fatalf("neues Ereignis hinter 150 wartenden nicht bearbeitet: %s", s)
	}
	if n := e.count(`SELECT count(*) FROM doc_events WHERE key LIKE 'dd-backlog-' || $1 || '-%' AND done_at IS NULL`, e.sfx); n != 150 {
		t.Fatalf("wartende Ereignisse angefasst: %d", n)
	}
}

// Migration 400 mit einer alten Regel (Aktion „send“): erneutes Ausführen ändert sie nicht, sie
// sendet weiter wie vorher, genau einmal.
func TestDocDeliveryMigrationKeepsSendRuleIntegration(t *testing.T) {
	e := newProtoEnv(t)
	boss := e.person("ddmig", "", protoAllPerms...)
	e.warm()
	e.quiet()
	e.setting(settingProtoAutoMaint, "1")
	e.exec(`INSERT INTO doc_triggers (name, active, event, action, recipient_users, created_by)
		VALUES ($1, true, $2, 'send', ARRAY[$3::uuid], $3::uuid)`, "Alt "+e.sfx, eventReleased, boss)
	sql, err := os.ReadFile(e.cwd + "/../../migrations/400_doc_triggers.up.sql")
	e.must(err)
	_, err = e.pool.Exec(e.ctx, string(sql))
	e.must(err)
	var action, targets, kind string
	var wd []int32
	e.must(e.pool.QueryRow(e.ctx, `SELECT action, targets::text, document_kind, weekdays FROM doc_triggers WHERE name = $1`, "Alt "+e.sfx).Scan(&action, &targets, &kind, &wd))
	if action != "send" || targets != "[]" || kind != "protocol" || len(wd) != 0 {
		t.Fatalf("alte Regel verändert: %s %s %s %v", action, targets, kind, wd)
	}
	addr := e.id(`SELECT email FROM users WHERE id = $1::uuid`, boss)
	e.released(boss)
	e.h.runProtocolEvents(e.ctx)
	e.h.runProtocolEvents(e.ctx)
	if n := e.mailsTo(addr); n != 1 {
		t.Fatalf("alte Regel sendete %d Mails", n)
	}
}
