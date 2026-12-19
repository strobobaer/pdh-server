//go:build integration

// Ausfüllformulare D9c, Runde 2: Rechte der Ziele, gespeicherte Vorlage der Regel bleibt erhalten, gemeinsamer Worker
// für Protokoll- und Formularereignisse.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run FormDeliver ./internal/web/
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Ziele prüft die Zustellung mit den Rechten der Regel-Person: Netzlaufwerk nur mit „Netzlaufwerke verwalten“,
// Druck nur mit „Formulare drucken“, Benutzer nur, wenn sie das Formular sehen dürfen.
func TestFormDeliverTargetRightsIntegration(t *testing.T) {
	e := newFDEnv(t)
	e.exec(`UPDATE users SET email = username || '@firma.de' WHERE id = ANY($1::uuid[])`, []string{e.adm, e.other, e.outsider})
	dir := t.TempDir()
	drive := e.id(`INSERT INTO network_drives (key, name, kind, source, use_import_export) VALUES ('fdt'||$1::text, 'Lokal', 'local', $2, true) RETURNING id::text`, e.sfx, dir)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM network_drives WHERE id = $1::uuid`, drive) })
	printer := e.id(`INSERT INTO printers (name, kind, config, enabled) VALUES ('Netz '||$1::text, 'network', '{"host":"127.0.0.1","port":"1","protocol":"raw"}', TRUE) RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM printers WHERE id = $1::uuid`, printer) })
	e.exec(`INSERT INTO doc_triggers (name, active, event, action, targets, created_by, department_id, document_kind)
		VALUES ($1, true, $2, 'deliver', $3::jsonb, $4::uuid, $5::uuid, 'form')`, "Rechte "+e.sfx, eventFormSubmitted,
		`[{"kind":"mail","users":["`+e.outsider+`"]},{"kind":"drive","drive":"`+drive+`","pattern":"{Art}/{Nummer}.pdf"},{"kind":"print","printer":"`+printer+`","copies":1}]`, e.adm, e.dept)

	e.grant(e.adm, "forms.print", "", false)
	e.warm()
	iid := e.submit(e.user)
	e.h.runProtocolEvents(e.ctx)
	for k, want := range map[string]string{"drive:%": "Netzlaufwerke", "mail:%": "Empfänger", "print:%": "drucken"} {
		if s, m := e.deliveryOf(iid, k); s != "skipped" || !strings.Contains(m, want) {
			t.Errorf("%s: %s %q", k, s, m)
		}
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "*", "*.pdf")); len(files) != 0 {
		t.Errorf("Datei trotz fehlendem Recht abgelegt: %v", files)
	}
	if n := e.mailCount(e.id(`SELECT email FROM users WHERE id = $1::uuid`, e.outsider)); n != 0 {
		t.Errorf("Mail an Person ohne Sicht: %d", n)
	}

	// mit dem Recht zum Verwalten von Netzlaufwerken wird das Laufwerk bedient, der fremde Empfänger weiter nicht
	e.grant(e.adm, "system.manage_roles", "", true)
	e.warm()
	iid2 := e.submit(e.user)
	e.h.runProtocolEvents(e.ctx)
	if s, m := e.deliveryOf(iid2, "drive:%"); s != "sent" {
		t.Errorf("Laufwerk mit Recht: %s %q", s, m)
	}
	if s, _ := e.deliveryOf(iid2, "mail:%"); s != "skipped" {
		t.Errorf("Empfänger ohne Sicht: %s", s)
	}
	// Rechteentzug: danach wieder abgelehnt
	e.exec(`UPDATE user_permissions SET granted = false WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = 'system.manage_roles')`, e.adm)
	e.warm()
	iid3 := e.submit(e.user)
	e.h.runProtocolEvents(e.ctx)
	if s, _ := e.deliveryOf(iid3, "drive:%"); s != "skipped" {
		t.Errorf("Laufwerk nach Rechteentzug: %s", s)
	}
}

// Eine gespeicherte Vorlage bleibt in der Auswahl und beim Speichern erhalten, auch wenn die Person sie nicht mehr sieht.
func TestFormDeliverRuleDocKeptIntegration(t *testing.T) {
	e := newFDEnv(t)
	e.exec(`UPDATE users SET email = username || '@firma.de' WHERE id = ANY($1::uuid[])`, []string{e.other})
	e.grant(e.outsider, "forms.admin", e.deptB, true)
	e.warm()
	req := withUser(httptest.NewRequest(http.MethodGet, "/", nil), &users.User{ID: e.outsider, Role: users.Role("viewer")})
	var found bool
	for _, o := range e.h.formRuleDocs(req, e.docID) {
		if o.ID == e.docID {
			found = true
			if !o.Selected || !strings.Contains(o.Name, "nicht mehr verfügbar") {
				t.Errorf("gespeicherte Vorlage: %+v", o)
			}
		}
	}
	if !found {
		t.Fatal("gespeicherte Vorlage fehlt in der Auswahl")
	}
	rule := e.id(`INSERT INTO doc_triggers (name, active, event, action, targets, created_by, department_id, document_kind, document_id)
		VALUES ($1, true, $2, 'deliver', $3::jsonb, $4::uuid, $5::uuid, 'form', $6::uuid) RETURNING id::text`, "Vorlage "+e.sfx, eventFormSubmitted,
		`[{"kind":"mail","users":["`+e.other+`"]}]`, e.outsider, e.deptB, e.docID)
	save := func(doc string) *httptest.ResponseRecorder {
		var rec *httptest.ResponseRecorder
		e.inRoot(func() {
			rec = e.form(e.outsider, "/protocols/trigger", url.Values{"id": {rule}, "name": {"Vorlage neu " + e.sfx}, "active": {"1"},
				"event": {eventFormSubmitted}, "department_id": {e.deptB}, "document_id": {doc}, "user": {e.other}})
		})
		return rec
	}
	// Feld fehlt ganz: Einschränkung bleibt; „__all__“ hebt sie ausdrücklich auf
	postNoField := func() *httptest.ResponseRecorder {
		var rec *httptest.ResponseRecorder
		e.inRoot(func() {
			rec = e.form(e.outsider, "/protocols/trigger", url.Values{"id": {rule}, "name": {"Ohne Feld " + e.sfx}, "active": {"1"},
				"event": {eventFormSubmitted}, "department_id": {e.deptB}, "user": {e.other}})
		})
		return rec
	}
	if rec := postNoField(); rec.Code != http.StatusSeeOther {
		t.Fatalf("Post ohne Vorlagenfeld: HTTP %d %s", rec.Code, alertText(rec.Body.String()))
	}
	if got := e.id(`SELECT COALESCE(document_id::text, '') FROM doc_triggers WHERE id = $1::uuid`, rule); got != e.docID {
		t.Errorf("Vorlage nach Post ohne Feld: %q", got)
	}
	if rec := save(e.docID); rec.Code != http.StatusSeeOther {
		t.Fatalf("Speichern mit unveränderter Vorlage: HTTP %d %s", rec.Code, alertText(rec.Body.String()))
	}
	if got := e.id(`SELECT COALESCE(document_id::text, '') FROM doc_triggers WHERE id = $1::uuid`, rule); got != e.docID {
		t.Errorf("Vorlage nach dem Speichern: %q", got)
	}
	// eine andere, nicht sichtbare Vorlage nimmt das Speichern nicht an
	if rec := save(e.secondDoc()); rec.Code == http.StatusSeeOther {
		t.Errorf("fremde Vorlage angenommen")
	}
	if got := e.id(`SELECT COALESCE(document_id::text, '') FROM doc_triggers WHERE id = $1::uuid`, rule); got != e.docID {
		t.Errorf("Vorlage nach abgelehntem Speichern: %q", got)
	}
	if rec := save("__all__"); rec.Code != http.StatusSeeOther {
		t.Fatalf("Speichern mit __all__: HTTP %d %s", rec.Code, alertText(rec.Body.String()))
	}
	if got := e.id(`SELECT COALESCE(document_id::text, '') FROM doc_triggers WHERE id = $1::uuid`, rule); got != "" {
		t.Errorf("Vorlage nach __all__: %q", got)
	}
}

// Ein Lauf des gemeinsamen Workers bedient ein Protokoll- und ein Formularereignis (Spalten der SELECTs passen zu den Scan-Zielen).
func TestFormDeliverMixedWorkerIntegration(t *testing.T) {
	fd := newFDEnv(t) // zuerst: newProtoEnv wechselt den Arbeitsordner
	pe := newProtoEnv(t)
	boss := pe.person("fdmix", "", protoAllPerms...)
	pe.warm()
	pe.quiet()
	pe.setting(settingProtoAutoMaint, "1")
	fd.grant(fd.adm, "system.manage_roles", "", true)
	fd.warm()
	dirP, dirF := t.TempDir(), t.TempDir()
	mk := func(key, dir string) string {
		id := fd.id(`INSERT INTO network_drives (key, name, kind, source, use_import_export) VALUES ($1||$2::text, 'Lokal', 'local', $3, true) RETURNING id::text`, key, fd.sfx, dir)
		t.Cleanup(func() { _, _ = fd.pool.Exec(fd.ctx, `DELETE FROM network_drives WHERE id = $1::uuid`, id) })
		return id
	}
	pe.deliverRule("Protokoll", boss, `[{"kind":"drive","drive":"`+mk("fdmp", dirP)+`","pattern":"{Art}/{Nummer}.pdf"}]`)
	fd.exec(`INSERT INTO doc_triggers (name, active, event, action, targets, created_by, department_id, document_kind)
		VALUES ($1, true, $2, 'deliver', $3::jsonb, $4::uuid, $5::uuid, 'form')`, "Formular "+fd.sfx, eventFormSubmitted,
		`[{"kind":"drive","drive":"`+mk("fdmf", dirF)+`","pattern":"{Art}/{Nummer}.pdf"}]`, fd.adm, fd.dept)

	p, _ := pe.released(boss)
	iid := fd.submit(fd.user)
	fd.h.runProtocolEvents(fd.ctx) // ein Lauf für beide Ereignisse
	if s, m, _, _ := pe.deliveryState(p.ID, "drive:%"); s != "sent" {
		t.Errorf("Protokoll: %s %q", s, m)
	}
	if s, m := fd.deliveryOf(iid, "drive:%"); s != "sent" {
		t.Errorf("Formular: %s %q", s, m)
	}
	if f, _ := filepath.Glob(filepath.Join(dirP, "*", "*.pdf")); len(f) != 1 {
		t.Errorf("Protokoll-Dateien: %v", f)
	}
	if f, _ := filepath.Glob(filepath.Join(dirF, "*", "*.pdf")); len(f) != 1 {
		t.Errorf("Formular-Dateien: %v", f)
	}
}
