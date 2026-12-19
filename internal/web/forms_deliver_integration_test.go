//go:build integration

// Ausfüllformulare D9c: Ablage und Versand bei Abgabe durch Regeln (D4), Sicht beim Ablegen am Bezug und die Seiten
// mit den echten Vorlagen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run FormDeliver ./internal/web/
package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/document"
	"pdh/internal/modules/maintenance"
	"pdh/pkg/config"
)

type fdEnv struct {
	*ffEnv
	root  string // Wurzel des Projekts (Seitenvorlagen liegen unter web/templates)
	mu    sync.Mutex
	mails [][]string
	signN int
}

func newFDEnv(t *testing.T) *fdEnv {
	t.Helper()
	e := &fdEnv{ffEnv: newFFEnv(t)}
	cwd, _ := os.Getwd()
	e.root = filepath.Join(cwd, "..", "..")
	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim", tmpl: loadTestTemplates(t),
		users: users.NewService(users.NewRepository(e.pool), "test-secret", 1),
		maint: maintenance.NewService(maintenance.NewRepository(e.pool)),
		infra: infrastructure.NewService(infrastructure.NewRepository(e.pool))}
	h.ConfigureMail(config.MailConfig{Transport: "smtp", Host: "smtp.invalid", From: "pdh@firma.de"})
	h.mailRawSMTPFn = func(_ string, to []string, _ []byte) error {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.mails = append(e.mails, to)
		return nil
	}
	e.h = h
	rt := chi.NewRouter()
	rt.Get("/forms", h.FormFillList)
	rt.Get("/forms/{id}/new", h.FormFillNew)
	rt.Get("/forms/instances", h.FormInstList)
	rt.Get("/forms/instances/{id}", h.FormInstPage)
	rt.Post("/forms/{id}/start", h.FormFillStart)
	rt.Post("/forms/instances/{id}/save", h.FormInstSave)
	rt.Post("/forms/instances/{id}/sign", h.FormInstSign)
	rt.Post("/forms/instances/{id}/void", h.FormInstVoid)
	rt.Get("/protocols/trigger", h.ProtocolTriggers)
	rt.Post("/protocols/trigger", h.ProtocolTriggerSave)
	e.rt = rt
	// Regeln und offene Ereignisse früherer Läufe stören die Zählung nicht
	e.exec(`UPDATE doc_triggers SET active = false`)
	e.exec(`UPDATE doc_events SET done_at = now() WHERE done_at IS NULL`)
	t.Cleanup(func() {
		bg := e.ctx
		_, _ = e.pool.Exec(bg, `DELETE FROM doc_triggers WHERE name LIKE '%' || $1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM report_deliveries WHERE report_kind = 'form' AND report_id IN (SELECT id FROM form_instances WHERE document_id = $1::uuid)`, e.docID)
		_, _ = e.pool.Exec(bg, `DELETE FROM doc_events WHERE form_instance_id IN (SELECT id FROM form_instances WHERE document_id = $1::uuid)`, e.docID)
	})
	return e
}

// secondDoc legt eine zweite freigegebene Formularvorlage an (für Regeln, die nur eine Vorlage meinen).
func (e *fdEnv) secondDoc() string {
	e.t.Helper()
	doc := &document.Document{Kind: string(document.KindFormFill), Name: "FD-Zweit " + e.sfx, Scope: document.ScopeDepartment, DepartmentID: e.dept}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	e.must(e.h.docStore().CreateReleased(e.ctx, tx, doc, document.DefaultFillDefinition(), "Test", document.Actor{ID: e.adm, Name: "Admin"}, time.Now().AddDate(0, 0, -1)))
	e.must(tx.Commit(e.ctx))
	e.t.Cleanup(func() {
		bg := context.Background()
		tx, err := e.pool.Begin(bg)
		if err != nil {
			return
		}
		defer tx.Rollback(bg)
		_, _ = tx.Exec(bg, `SET LOCAL session_replication_role = replica`)
		_, _ = tx.Exec(bg, `UPDATE documents SET current_revision_id = NULL WHERE id = $1::uuid`, doc.ID)
		_, _ = tx.Exec(bg, `DELETE FROM document_uses WHERE document_id = $1::uuid`, doc.ID)
		_, _ = tx.Exec(bg, `DELETE FROM document_revisions WHERE document_id = $1::uuid`, doc.ID)
		_, _ = tx.Exec(bg, `DELETE FROM documents WHERE id = $1::uuid`, doc.ID)
		_ = tx.Commit(bg)
	})
	return doc.ID
}

// inRoot führt f mit dem Projektordner als Arbeitsverzeichnis aus (die Seiten laden ihre Vorlagen von dort).
func (e *fdEnv) inRoot(f func()) {
	e.t.Helper()
	cwd, _ := os.Getwd()
	e.must(os.Chdir(e.root))
	defer func() { _ = os.Chdir(cwd) }()
	f()
}

func (e *fdEnv) mailCount(addr string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, to := range e.mails {
		for _, a := range to {
			if strings.EqualFold(a, addr) {
				n++
			}
		}
	}
	return n
}

// submit füllt ein Formular aus und gibt es ab (Anlage als Bezug).
func (e *fdEnv) submit(uid string) string {
	e.t.Helper()
	iid, code := e.start(uid, url.Values{"ref_asset": {e.asset}})
	if code != http.StatusSeeOther || iid == "" {
		e.t.Fatalf("anlegen: HTTP %d", code)
	}
	e.do(uid, http.MethodPost, "/forms/instances/"+iid+"/save", strings.NewReader("version="+e.version(iid)+"&f_name=Anna&f_ok=Ja"), "application/x-www-form-urlencoded", "X-PDH-Auto", "1")
	// jede Unterschrift wird frisch gezeichnet: dasselbe Bild nimmt das PDH für zwei Formulare nicht an
	e.signN++
	img := image.NewRGBA(image.Rect(0, 0, 200, 80))
	for x := 10; x < 190; x++ {
		img.Set(x, 20+e.signN, color.Black)
		img.Set(x, 21+e.signN, color.Black)
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		e.t.Fatal(err)
	}
	data := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBuf.Bytes())
	if rec := e.form(uid, "/forms/instances/"+iid+"/sign", url.Values{"key": {"unterschrift"}, "png": {data}, "version": {e.version(iid)}}); rec.Code != http.StatusOK {
		e.t.Fatalf("Unterschrift: HTTP %d", rec.Code)
	}
	rec := e.saveMultipart(uid, iid, map[string]string{"version": e.version(iid), "act": "submit", "f_name": "Anna", "f_ok": "Ja"}, nil)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "submitted") {
		e.t.Fatalf("Abgabe: HTTP %d %s", rec.Code, rec.Header().Get("Location"))
	}
	return iid
}

func (e *fdEnv) deliveryOf(iid, keyLike string) (state, msg string) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT state, error FROM report_deliveries WHERE report_kind = 'form' AND report_id = $1::uuid AND target_key LIKE $2`, iid, keyLike).Scan(&state, &msg))
	return
}

// Ablage und Mail bei Abgabe: genau einmal, mit den Rechten der Regel-Person; ohne deren Recht abgelehnt.
func TestFormDeliverRulesIntegration(t *testing.T) {
	e := newFDEnv(t)
	e.exec(`UPDATE users SET email = username || '@firma.de' WHERE id = ANY($1::uuid[])`, []string{e.adm, e.other})
	e.grant(e.adm, "system.manage_roles", "", true) // Netzlaufwerke als Ziel
	e.warm()
	addr := e.id(`SELECT email FROM users WHERE id = $1::uuid`, e.other)
	dir := t.TempDir()
	drive := e.id(`INSERT INTO network_drives (key, name, kind, source, use_import_export) VALUES ('fdl'||$1::text, 'Lokal', 'local', $2, true) RETURNING id::text`, e.sfx, dir)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM network_drives WHERE id = $1::uuid`, drive) })
	e.exec(`INSERT INTO doc_triggers (name, active, event, action, targets, created_by, department_id, document_kind, document_id)
		VALUES ($1, true, $2, 'deliver', $3::jsonb, $4::uuid, $5::uuid, 'form', $6::uuid)`, "Formular "+e.sfx, eventFormSubmitted,
		`[{"kind":"mail","users":["`+e.other+`"]},{"kind":"drive","drive":"`+drive+`","pattern":"{Art}/{Anlage}/{Nummer}.pdf"}]`, e.adm, e.dept, e.docID)

	iid := e.submit(e.user)
	if n := e.id(`SELECT count(*)::text FROM doc_events WHERE form_instance_id = $1::uuid AND event = 'form_submitted' AND done_at IS NULL`, iid); n != "1" {
		t.Fatalf("Ereignis der Abgabe: %s", n)
	}
	e.h.runProtocolEvents(e.ctx)
	if s, m := e.deliveryOf(iid, "mail:%"); s != "sent" {
		t.Fatalf("Mail: %s %q", s, m)
	}
	if s, m := e.deliveryOf(iid, "drive:%"); s != "sent" {
		t.Fatalf("Laufwerk: %s %q", s, m)
	}
	if n := e.mailCount(addr); n != 1 {
		t.Fatalf("Mails an %s: %d", addr, n)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*", "*", "*.pdf"))
	if len(files) != 1 {
		t.Fatalf("Dateien auf dem Laufwerk: %v", files)
	}
	if b := mustRead(t, files[0]); len(b) < 1000 || string(b[:4]) != "%PDF" {
		t.Fatalf("Datei ist kein PDF (%d Bytes)", len(b))
	}
	if !strings.Contains(files[0], "FF-Anlage") {
		t.Errorf("Pfad ohne Anlage: %s", files[0])
	}
	if n := e.id(`SELECT count(*)::text FROM doc_events WHERE form_instance_id = $1::uuid AND done_at IS NULL`, iid); n != "0" {
		t.Errorf("Ereignis nicht erledigt: %s offen", n)
	}
	// noch einmal anstoßen: nichts doppelt
	e.exec(`UPDATE doc_events SET done_at = NULL WHERE form_instance_id = $1::uuid`, iid)
	e.h.runProtocolEvents(e.ctx)
	if n := e.mailCount(addr); n != 1 {
		t.Errorf("Mail doppelt: %d", n)
	}
	if again, _ := filepath.Glob(filepath.Join(dir, "*", "*", "*.pdf")); len(again) != 1 {
		t.Errorf("Datei doppelt: %v", again)
	}

	// Ziel schon vorhanden: dieselbe Datei gilt als erledigt (nichts doppelt), eine andere wird nie überschrieben
	redo := func() {
		e.exec(`DELETE FROM report_deliveries WHERE report_kind = 'form' AND report_id = $1::uuid AND target_key LIKE 'drive:%'`, iid)
		e.exec(`UPDATE doc_events SET done_at = NULL, retry_at = NULL WHERE form_instance_id = $1::uuid`, iid)
		e.h.runProtocolEvents(e.ctx)
	}
	redo()
	if s, m := e.deliveryOf(iid, "drive:%"); s != "sent" {
		t.Errorf("gleiche Datei vorhanden: %s %q", s, m)
	}
	if again, _ := filepath.Glob(filepath.Join(dir, "*", "*", "*.pdf")); len(again) != 1 {
		t.Errorf("Datei doppelt abgelegt: %v", again)
	}
	if !strings.Contains(files[0], iid) {
		t.Errorf("Dateiname ohne volle Kennung: %s", files[0])
	}
	e.must(os.WriteFile(files[0], []byte("andere Datei"), 0o644))
	redo()
	if s, m := e.deliveryOf(iid, "drive:%"); s != "skipped" || !strings.Contains(m, "andere Datei") {
		t.Errorf("andere Datei vorhanden: %s %q", s, m)
	}
	if b := mustRead(t, files[0]); string(b) != "andere Datei" {
		t.Errorf("vorhandene Datei überschrieben")
	}

	// Regel für eine andere Vorlage trifft dieses Formular nicht
	other := e.secondDoc()
	e.exec(`UPDATE doc_triggers SET document_id = $2::uuid WHERE name = $1`, "Formular "+e.sfx, other)
	iid2 := e.submit(e.user)
	e.h.runProtocolEvents(e.ctx)
	if n := e.id(`SELECT count(*)::text FROM report_deliveries WHERE report_kind = 'form' AND report_id = $1::uuid`, iid2); n != "0" {
		t.Errorf("Regel fremder Vorlage hat zugestellt: %s", n)
	}

	// Regel-Person verliert das Recht: beide Ziele abgelehnt, nichts verschickt
	e.exec(`UPDATE doc_triggers SET document_id = $2::uuid WHERE name = $1`, "Formular "+e.sfx, e.docID)
	// Einzelverbot überall (je Person und Recht gibt es nur eine Zeile)
	e.exec(`UPDATE user_permissions SET granted = false, department_id = NULL WHERE user_id = $1::uuid
		AND permission_id = (SELECT id FROM permissions WHERE key = 'forms.admin')`, e.adm)
	e.warm()
	iid3 := e.submit(e.user)
	e.h.runProtocolEvents(e.ctx)
	for _, k := range []string{"mail:%", "drive:%"} {
		if s, m := e.deliveryOf(iid3, k); s != "skipped" || !strings.Contains(m, "Die Regel ruht") {
			t.Errorf("%s ohne Recht der Regel-Person: %s %q", k, s, m)
		}
	}
	if n := e.mailCount(addr); n != 1 {
		t.Errorf("Mail trotz fehlendem Recht: %d", n)
	}
}

// Ein stornierte Formular wird nicht mehr zugestellt; ein Mailfehler lässt sich wiederholen.
func TestFormDeliverVoidAndRetryIntegration(t *testing.T) {
	e := newFDEnv(t)
	e.exec(`UPDATE users SET email = username || '@firma.de' WHERE id = ANY($1::uuid[])`, []string{e.adm, e.other})
	e.exec(`INSERT INTO doc_triggers (name, active, event, action, targets, created_by, department_id, document_kind)
		VALUES ($1, true, $2, 'deliver', $3::jsonb, $4::uuid, $5::uuid, 'form')`, "Formular "+e.sfx, eventFormSubmitted,
		`[{"kind":"mail","users":["`+e.other+`"]}]`, e.adm, e.dept)
	addr := e.id(`SELECT email FROM users WHERE id = $1::uuid`, e.other)

	// Mailserver nicht erreichbar: Fehler mit Wiederholung
	ok := e.h.mailRawSMTPFn
	e.h.mailRawSMTPFn = func(string, []string, []byte) error { return http.ErrServerClosed }
	iid := e.submit(e.user)
	e.h.runProtocolEvents(e.ctx)
	if s, m := e.deliveryOf(iid, "mail:%"); s != "error" || !strings.HasPrefix(m, protoSendFailedPrefix) {
		t.Fatalf("Mail ohne Server: %s %q", s, m)
	}
	e.h.mailRawSMTPFn = ok
	e.exec(`UPDATE report_deliveries SET next_try_at = now() - interval '1 minute' WHERE report_id = $1::uuid`, iid)
	e.exec(`UPDATE doc_events SET done_at = NULL, retry_at = NULL WHERE form_instance_id = $1::uuid`, iid)
	e.h.runProtocolEvents(e.ctx)
	if s, _ := e.deliveryOf(iid, "mail:%"); s != "sent" || e.mailCount(addr) != 1 {
		t.Fatalf("zweiter Versuch: %s, Mails %d", s, e.mailCount(addr))
	}

	// storniert, bevor die Regel läuft: nichts wird zugestellt
	iid2 := e.submit(e.user)
	if rec := e.form(e.adm, "/forms/instances/"+iid2+"/void", url.Values{"reason": {"Irrtum"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("Storno: HTTP %d", rec.Code)
	}
	e.h.runProtocolEvents(e.ctx)
	if n := e.id(`SELECT count(*)::text FROM report_deliveries WHERE report_id = $1::uuid`, iid2); n != "0" {
		t.Errorf("stornierte Instanz zugestellt: %s", n)
	}
	if n := e.id(`SELECT count(*)::text FROM doc_events WHERE form_instance_id = $1::uuid AND done_at IS NULL`, iid2); n != "0" {
		t.Errorf("Ereignis der stornierten Instanz offen: %s", n)
	}
}

// Regelseite: Formularregel speichern (Ziele, Vorlage), Pflichten der Eingabe und die Anzeige mit den echten Vorlagen.
func TestFormDeliverRulePageIntegration(t *testing.T) {
	e := newFDEnv(t)
	e.exec(`UPDATE users SET email = username || '@firma.de' WHERE id = $1::uuid`, e.other)
	dir := t.TempDir()
	drive := e.id(`INSERT INTO network_drives (key, name, kind, source, use_import_export) VALUES ('fdp'||$1::text, 'Lokal', 'local', $2, true) RETURNING id::text`, e.sfx, dir)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM network_drives WHERE id = $1::uuid`, drive) })
	// Ein Netzlaufwerk als Ziel festlegt nur, wer Netzlaufwerke verwalten darf (wie bei den Protokollregeln)
	e.grant(e.adm, "system.manage_roles", "", true)
	e.warm()
	save := func(v url.Values) *httptest.ResponseRecorder {
		var rec *httptest.ResponseRecorder
		e.inRoot(func() { rec = e.form(e.adm, "/protocols/trigger", v) })
		return rec
	}
	base := func() url.Values {
		return url.Values{"name": {"Seite " + e.sfx}, "active": {"1"}, "event": {eventFormSubmitted}, "department_id": {e.dept},
			"document_id": {e.docID}, "t_drive": {drive}, "t_pattern": {"{Art}/{Jahr}/{Nummer}.pdf"}}
	}
	if rec := save(base()); rec.Code != http.StatusSeeOther {
		t.Fatalf("Formularregel speichern: HTTP %d %s", rec.Code, alertText(rec.Body.String()))
	}
	var action, kind, doc, targets string
	e.must(e.pool.QueryRow(e.ctx, `SELECT action, document_kind, COALESCE(document_id::text, ''), targets::text FROM doc_triggers WHERE name = $1`, "Seite "+e.sfx).Scan(&action, &kind, &doc, &targets))
	if action != actionDeliver || kind != "form" || doc != e.docID || !strings.Contains(targets, `"kind": "drive"`) {
		t.Errorf("gespeichert: %s %s %s %s", action, kind, doc, targets)
	}
	// Anhang an der Anlage gilt für Formulare nicht und wird nicht gespeichert
	v := base()
	v.Set("name", "Anhang "+e.sfx)
	v.Set("t_attachment", "1")
	if rec := save(v); rec.Code != http.StatusSeeOther {
		t.Fatalf("mit Anhang-Haken: HTTP %d", rec.Code)
	}
	if t2 := e.id(`SELECT targets::text FROM doc_triggers WHERE name = $1`, "Anhang "+e.sfx); strings.Contains(t2, "attachment") {
		t.Errorf("Anhang als Ziel gespeichert: %s", t2)
	}
	// ohne Ziel und ohne Empfänger: abgewiesen, nichts gespeichert
	v = url.Values{"name": {"Leer " + e.sfx}, "active": {"1"}, "event": {eventFormSubmitted}, "department_id": {e.dept}}
	if rec := save(v); rec.Code == http.StatusSeeOther {
		t.Errorf("Regel ohne Ziel gespeichert")
	}
	if n := e.id(`SELECT count(*)::text FROM doc_triggers WHERE name = $1`, "Leer "+e.sfx); n != "0" {
		t.Errorf("Regel ohne Ziel steht in der Datenbank")
	}
	// fremde Vorlage (nicht sichtbar) wird abgewiesen
	v = base()
	v.Set("name", "Fremd "+e.sfx)
	v.Set("document_id", e.id(`SELECT gen_random_uuid()::text`))
	if rec := save(v); rec.Code == http.StatusSeeOther {
		t.Errorf("unbekannte Vorlage gespeichert")
	}
	// ohne Recht in der Abteilung: abgewiesen
	v = base()
	v.Set("name", "Ohne "+e.sfx)
	var rec *httptest.ResponseRecorder
	e.inRoot(func() { rec = e.form(e.outsider, "/protocols/trigger", v) })
	if rec.Code == http.StatusSeeOther {
		t.Errorf("Regel ohne Verwaltungsrecht gespeichert")
	}
	// Seite mit den echten Vorlagen: Ereignis, Vorlagenauswahl und Zusammenfassung der Regel
	e.inRoot(func() { rec = e.do(e.adm, http.MethodGet, "/protocols/trigger", nil, "") })
	body := rec.Body.String()
	for _, want := range []string{"Formular abgegeben → ablegen oder senden", `name="document_id"`, "FF-Test " + e.sfx, "Seite " + e.sfx} {
		if !strings.Contains(body, want) {
			t.Errorf("Regelseite ohne %q (HTTP %d)", want, rec.Code)
		}
	}
	for _, bad := range []string{"Template-Fehler", "Parse:"} {
		if strings.Contains(body, bad) {
			t.Errorf("Regelseite mit %q", bad)
		}
	}
}

// alertText: der Text der Fehlermeldung einer Seite (leer, wenn es keine gibt).
func alertText(body string) string {
	const open = `role="alert">`
	i := strings.Index(body, open)
	if i < 0 {
		return "(keine Meldung)"
	}
	s := body[i+len(open):]
	if j := strings.Index(s, "</div>"); j >= 0 {
		s = s[:j]
	}
	return s
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i > 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// formMayFile folgt der Sicht-/Uploadregel des Bezugs (apiAttachmentView), nicht einer eigenen Ableitung.
func TestFormMayFileFollowsAttachmentViewIntegration(t *testing.T) {
	e := newFDEnv(t)
	req := func(uid string) *http.Request {
		return withUser(httptest.NewRequest(http.MethodGet, "/", nil), &users.User{ID: uid, Role: users.Role("viewer")})
	}
	e.grant(e.outsider, "infrastructure.view", "", false) // Einzelverbot: die Rollen geben das Recht sonst überall
	e.warm()
	ref := formRef{Kind: "asset", ID: e.asset}
	if !e.h.formMayFile(req(e.user), ref) {
		t.Errorf("Person mit Anlagen-Sicht darf nicht ablegen")
	}
	if e.h.formMayFile(req(e.outsider), ref) {
		t.Errorf("Person ohne Sicht darf ablegen")
	}
	if e.h.formMayFile(req(e.user), formRef{Kind: "record", Art: "nichtda", ID: e.asset}) {
		t.Errorf("unbekannte Vorgangsart erlaubt")
	}
	if e.h.formMayFile(req(e.user), formRef{Kind: "gauge", ID: e.asset}) {
		t.Errorf("Messmittel haben keinen Dokumente-Reiter")
	}
}

// Seiten mit den echten Vorlagen: Liste, Bezug wählen, Ausfüllseite (Entwurf), Ansicht (abgegeben), Instanzliste.
func TestFormPagesRenderIntegration(t *testing.T) {
	e := newFDEnv(t)
	iid, code := e.start(e.user, url.Values{"ref_asset": {e.asset}})
	if code != http.StatusSeeOther {
		t.Fatalf("anlegen: HTTP %d", code)
	}
	get := func(uid, path string) (int, string) {
		var rec *httptest.ResponseRecorder
		e.inRoot(func() { rec = e.do(uid, http.MethodGet, path, nil, "") })
		return rec.Code, rec.Body.String()
	}
	check := func(what, path string, want ...string) {
		t.Helper()
		code, body := get(e.user, path)
		if code != http.StatusOK {
			t.Errorf("%s: HTTP %d %s", what, code, firstLine(body))
			return
		}
		for _, w := range append(want, "</html>") {
			if !strings.Contains(body, w) {
				t.Errorf("%s: ohne %q", what, w)
			}
		}
		for _, bad := range []string{"Template-Fehler", "Parse:", "<no value>"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s: enthält %q", what, bad)
			}
		}
	}
	check("Liste", "/forms", "FF-Test "+e.sfx, "/forms/"+e.docID+"/new")
	check("Entwurf", "/forms/instances/"+iid, `name="f_name"`, `name="f_menge"`, `p_foto`, "unterschrift")
	check("Instanzliste", "/forms/instances")
	// abgegeben: Ansicht mit PDF-Verweis
	iid2 := e.submit(e.user)
	check("Ansicht", "/forms/instances/"+iid2, "/forms/instances/"+iid2+"/pdf", "Anna")
	// fremde Abteilung: nichts zu sehen
	if code, _ := get(e.outsider, "/forms/instances/"+iid2); code != http.StatusNotFound {
		t.Errorf("fremde Abteilung: HTTP %d", code)
	}
}
