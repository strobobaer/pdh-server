//go:build integration

// Korrekturrunde der Schlussprüfung (0.82.111): Sperren der Nachweis-Dateien, Formular beim Erledigen,
// Sicht auf die Anlagen, Art-Wechsel, Aufräumen, Download, neue Fassung, Kleinigkeiten.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run 'ObligationFix'
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/core/users"
	"pdh/internal/modules/attachments"
)

// refused: die Antwort lehnt ab – 404 oder eine Weiterleitung mit Fehlermeldung.
func obRefused(rec *httptest.ResponseRecorder) bool {
	if rec.Code == http.StatusNotFound || rec.Code == http.StatusForbidden {
		return true
	}
	if rec.Code != http.StatusSeeOther {
		return false
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	return err == nil && loc.Query().Get("err") != ""
}

// F1: Eine Datei an einem Nachweis eines freigegebenen oder abgenommenen Pflichtenhefts lässt sich nicht löschen.
func TestObligationFixLogFileLocked(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("F1-A", "", "")
	u := e.user("f1u", "viewer", false)
	e.grant(u, "infrastructure.view", "", true)
	e.grant(u, "infrastructure.obligations", "", true)
	e.grant(u, "infrastructure.edit", "", true)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	base := "/infrastructure/" + infra + "/obligations/"

	oid := e.obligation(infra, "specification", "F1-PH", "draft")
	e.exec(`UPDATE infra_obligations SET details = '{"doc_type":"pflichtenheft"}' WHERE id = $1::uuid`, oid)
	e.must0(e.send(u, base+oid+"/done", url.Values{"done_on": {"2020-01-02"}}, map[string]string{"nw.pdf": "NW"}))
	logID := e.id(`SELECT id::text FROM infra_obligation_log WHERE obligation_id = $1::uuid`, oid)
	aid := e.att(refObligationLog, logID, "nw.pdf")

	for _, st := range []string{"released", "accepted"} {
		e.must0(e.postForm(u, base+oid+"/status", url.Values{"status": {st}}))
		if em, _ := redirected(t, e.postForm(u, base+oid+"/files/"+aid+"/delete", url.Values{})); em != errObligationLocked.Error() {
			t.Errorf("Nachweis-Datei löschen am %s: %q, erwartet die Sperre", st, em)
		}
		if e.files(refObligationLog, logID) != 1 || e.onDisk(refObligationLog, logID) != 1 {
			t.Errorf("%s: Datei oder Zeile trotz Sperre weg (%d Zeilen, %d Dateien)", st, e.files(refObligationLog, logID), e.onDisk(refObligationLog, logID))
		}
		// Erledigen mit Datei bleibt erlaubt
		e.must0(e.send(u, base+oid+"/done", url.Values{"done_on": {"2020-02-0" + map[string]string{"released": "1", "accepted": "2"}[st]}}, map[string]string{st + ".pdf": "X"}))
	}
	e.must0(e.postForm(u, base+oid+"/status", url.Values{"status": {"draft"}}))
	if em, _ := redirected(t, e.postForm(u, base+oid+"/files/"+aid+"/delete", url.Values{})); em != "" {
		t.Errorf("Nachweis-Datei löschen am Entwurf: %q", em)
	}
	if e.files(refObligationLog, logID) != 0 {
		t.Errorf("Datei am Entwurf nicht gelöscht")
	}
}

// countReader zählt, wie oft der Körper gelesen wird.
type countReader struct {
	data string
	pos  int
	n    int
}

func (c *countReader) Read(p []byte) (int, error) {
	c.n++
	if c.pos >= len(c.data) {
		return 0, os.ErrClosed
	}
	k := copy(p, c.data[c.pos:])
	c.pos += k
	return k, nil
}

// F2: Kaputtes Formular beim Erledigen – keine Datumsmeldung, kein Nachweis; ohne Recht wird nichts gelesen.
func TestObligationFixDoneBrokenForm(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("F2-A", "", "")
	uOK := e.user("f2a", "viewer", false)
	uNo := e.user("f2n", "viewer", false)
	e.grant(uOK, "infrastructure.view", "", true)
	e.grant(uOK, "infrastructure.obligations", "", true)
	e.grant(uNo, "infrastructure.view", "", true)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(uOK, uNo)
	oid := e.obligation(infra, "inspection", "F2-P", "")
	path := "/infrastructure/" + infra + "/obligations/" + oid + "/done"
	logs := func() int {
		return e.count(`SELECT count(*) FROM infra_obligation_log WHERE obligation_id = $1::uuid`, oid)
	}
	broken := func(uid, target string, body *countReader) *httptest.ResponseRecorder {
		req := withUser(httptest.NewRequest("POST", target, body), &users.User{ID: uid, Role: users.Role("viewer")})
		req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
		rec := httptest.NewRecorder()
		e.router.ServeHTTP(rec, req)
		return rec
	}

	// kaputter Körper, Datum nur in der Adresse: keine Datumsmeldung und kein Nachweis
	em, _ := redirected(t, broken(uOK, path+"?done_on=2020-01-02", &countReader{data: "--x\r\nkaputt"}))
	if em != errObligationFileUnreadable.Error() {
		t.Errorf("Meldung bei kaputtem Formular: %q", em)
	}
	if logs() != 0 {
		t.Errorf("Nachweis trotz kaputtem Formular: %d", logs())
	}
	// Person ohne Recht: abgelehnt, der Körper wird nicht gelesen
	body := &countReader{data: "--x\r\nkaputt"}
	em, _ = redirected(t, broken(uNo, path+"?done_on=2020-01-02", body))
	if em != errObligationDenied.Error() || body.n != 0 {
		t.Errorf("ohne Recht: Meldung %q, %d Lesezugriffe (erwartet Verweigerung ohne Lesen)", em, body.n)
	}
	if logs() != 0 {
		t.Errorf("Nachweis ohne Recht")
	}
	// einfaches Formular ohne Datei geht weiter
	if em, _ := redirected(t, e.postForm(uOK, path, url.Values{"done_on": {"2020-01-03"}})); em != "" {
		t.Errorf("einfaches Formular: %q", em)
	}
	if logs() != 1 {
		t.Errorf("Nachweis des einfachen Formulars fehlt")
	}
	// gutes Multipart ohne Datum: die Datumsmeldung bleibt
	if em, _ := redirected(t, e.send(uOK, path, url.Values{"result": {"ok"}}, nil)); !strings.Contains(em, "Datum") {
		t.Errorf("ohne Datum: %q", em)
	}
}

// F3: Ohne Sicht auf die Anlagen (infrastructure.view/.edit) hat niemand Rechte an Einträgen – auch nicht
// mit infrastructure.cyber oder infrastructure.obligations.
func TestObligationFixNoSightNoRights(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("F3-A", "", "")
	uCyber := e.user("f3c", "viewer", false)
	uObl := e.user("f3o", "viewer", false)
	for _, u := range []string{uCyber, uObl} {
		e.grant(u, "infrastructure.view", "", false)
		e.grant(u, "infrastructure.edit", "", false)
	}
	e.grant(uCyber, "infrastructure.cyber", "", true)
	e.grant(uObl, "infrastructure.obligations", "", true)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(uCyber, uObl)
	base := "/infrastructure/" + infra + "/obligations"

	cyb := e.obligation(infra, "cybersecurity", "F3-C", "")
	insp := e.obligation(infra, "inspection", "F3-P", "")
	e.exec(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by) VALUES ('obligation', $1::uuid, 'c.pdf', 'obligation/x/c.pdf', 'application/pdf', 1, $2::uuid)`, cyb, uCyber)
	aid := e.att(refObligation, cyb, "c.pdf")
	before := e.count(`SELECT count(*) FROM infra_obligations`)

	for name, c := range map[string]struct{ uid, oid, kind string }{"cyber": {uCyber, cyb, "cybersecurity"}, "pflichten": {uObl, insp, "inspection"}} {
		if !obRefused(e.postForm(c.uid, base, obForm(c.kind, "F3-Neu"+e.sfx))) {
			t.Errorf("%s: anlegen ohne Sicht erlaubt", name)
		}
		if !obRefused(e.postForm(c.uid, base+"/"+c.oid, obForm(c.kind, "F3-Neu2"+e.sfx))) {
			t.Errorf("%s: speichern ohne Sicht erlaubt", name)
		}
		if !obRefused(e.postForm(c.uid, base+"/"+c.oid+"/done", url.Values{"done_on": {"2020-01-01"}})) {
			t.Errorf("%s: erledigen ohne Sicht erlaubt", name)
		}
		if !obRefused(e.send(c.uid, base+"/"+c.oid+"/files", nil, map[string]string{"x.pdf": "X"})) {
			t.Errorf("%s: hochladen ohne Sicht erlaubt", name)
		}
		if !obRefused(e.postForm(c.uid, base+"/"+c.oid+"/files/"+aid+"/delete", url.Values{})) {
			t.Errorf("%s: Datei löschen ohne Sicht erlaubt", name)
		}
	}
	if n := e.count(`SELECT count(*) FROM infra_obligations`); n != before {
		t.Errorf("Zeilen verändert: %d -> %d", before, n)
	}
	if n := e.count(`SELECT count(*) FROM infra_obligation_log WHERE obligation_id IN ($1::uuid, $2::uuid)`, cyb, insp); n != 0 {
		t.Errorf("Nachweis ohne Sicht: %d", n)
	}
	if e.files(refObligation, cyb) != 1 || e.files(refObligation, insp) != 0 {
		t.Errorf("Anhänge verändert")
	}
	if t1 := e.id(`SELECT title FROM infra_obligations WHERE id = $1::uuid`, cyb); t1 != "F3-C"+e.sfx {
		t.Errorf("Titel verändert: %q", t1)
	}
}

// F4: Ein Cybersecurity-Eintrag mit Nachweisen oder Dateien lässt sich nicht in eine andere Art ändern.
func TestObligationFixCyberKindSwitch(t *testing.T) {
	e := newObEnv(t)
	infra := e.infra("F4-A", "", "")
	u := e.user("f4u", "viewer", false)
	e.grant(u, "infrastructure.view", "", true)
	e.grant(u, "infrastructure.cyber", "", true)
	e.grant(u, "infrastructure.obligations", "", true)
	e.warm()
	e.cleanupObligations(infra)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM attachments WHERE created_by = $1::uuid`, u)
	})
	base := "/infrastructure/" + infra + "/obligations/"
	kindOf := func(id string) string { return e.id(`SELECT kind FROM infra_obligations WHERE id = $1::uuid`, id) }
	insertAtt := func(refType, refID string) {
		e.exec(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by) VALUES ($1::text, $2::uuid, 'a.pdf', $1::text || '/x/a.pdf', 'application/pdf', 1, $3::uuid)`, refType, refID, u)
	}

	withLog := e.obligation(infra, "cybersecurity", "F4-Log", "")
	e.exec(`INSERT INTO infra_obligation_log (obligation_id, done_on) VALUES ($1::uuid, CURRENT_DATE)`, withLog)
	withFile := e.obligation(infra, "cybersecurity", "F4-Datei", "")
	insertAtt(refObligation, withFile)
	withLogFile := e.obligation(infra, "cybersecurity", "F4-NwDatei", "")
	logID := e.id(`INSERT INTO infra_obligation_log (obligation_id, done_on) VALUES ($1::uuid, CURRENT_DATE) RETURNING id::text`, withLogFile)
	e.exec(`DELETE FROM infra_obligation_log WHERE obligation_id = $1::uuid AND id <> $2::uuid`, withLogFile, logID)
	insertAtt(refObligationLog, logID)
	for name, id := range map[string]string{"Nachweis": withLog, "Datei": withFile, "Datei am Nachweis": withLogFile} {
		em, _ := e.post(u, base+id, obForm("inspection", "F4-neu"+e.sfx))
		if em != errObligationCyberEvidence.Error() {
			t.Errorf("%s: Meldung %q", name, em)
		}
		if kindOf(id) != "cybersecurity" {
			t.Errorf("%s: Art geändert auf %s", name, kindOf(id))
		}
	}
	// ohne beides: der Wechsel bleibt möglich; hin zu Cybersecurity auch mit Nachweis
	plain := e.obligation(infra, "cybersecurity", "F4-Leer", "")
	if em, _ := e.post(u, base+plain, obForm("inspection", "F4-Leer"+e.sfx)); em != "" || kindOf(plain) != "inspection" {
		t.Errorf("Wechsel ohne Nachweise: %q, Art %s", em, kindOf(plain))
	}
	insp := e.obligation(infra, "inspection", "F4-P", "")
	e.exec(`INSERT INTO infra_obligation_log (obligation_id, done_on) VALUES ($1::uuid, CURRENT_DATE)`, insp)
	if em, _ := e.post(u, base+insp, obForm("cybersecurity", "F4-P"+e.sfx)); em != "" || kindOf(insp) != "cybersecurity" {
		t.Errorf("Wechsel hin zu Cybersecurity: %q, Art %s", em, kindOf(insp))
	}
}

// F5: Aufräumen auch bei abgebrochenem Kontext; eine Zeile ohne Datei bleibt nie zurück.
func TestObligationFixDiscardAttachments(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("F5-A", "", "")
	u := e.user("f5u", "viewer", false)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	oid := e.obligation(infra, "inspection", "F5-P", "")
	logID := e.id(`INSERT INTO infra_obligation_log (obligation_id, done_on) VALUES ($1::uuid, CURRENT_DATE) RETURNING id::text`, oid)
	fp := "obligation_log/" + logID + "/f.pdf"
	e.must(os.MkdirAll(filepath.Join(e.work, "uploads", "obligation_log", logID), 0o755))
	e.must(os.WriteFile(filepath.Join(e.work, "uploads", fp), []byte("x"), 0o644))
	aid := e.id(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by) VALUES ('obligation_log', $1::uuid, 'f.pdf', $2, 'application/pdf', 1, $3::uuid) RETURNING id::text`, logID, fp, u)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // die Anfrage ist schon abgebrochen
	e.h.discardObligationAttachments(ctx, []*attachments.Attachment{{ID: aid, Filepath: fp}})
	if e.files(refObligationLog, logID) != 0 {
		t.Errorf("Anhang-Zeile nach dem Zurücknehmen mit abgebrochenem Kontext noch da")
	}
	if e.onDisk(refObligationLog, logID) != 0 {
		t.Errorf("Datei nach dem Zurücknehmen noch da")
	}
}

// F7: Der Download verlangt in derselben Abfrage die Art, für die das Recht geprüft wurde.
func TestObligationFixDownloadKindInQuery(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("F7-A", "", "")
	u := e.user("f7u", "viewer", false)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	oid := e.obligation(infra, "inspection", "F7-P", "")
	e.exec(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by) VALUES ('obligation', $1::uuid, 'd.pdf', 'obligation/x/d.pdf', 'application/pdf', 1, $2::uuid)`, oid, u)
	aid := e.att(refObligation, oid, "d.pdf")
	if _, _, err := e.h.obligationFileRow(e.ctx, infra, oid, aid, "inspection"); err != nil {
		t.Errorf("richtige Art: %v", err)
	}
	if _, _, err := e.h.obligationFileRow(e.ctx, infra, oid, aid, "cybersecurity"); err == nil {
		t.Errorf("Art zwischen Prüfung und Abfrage gewechselt: Datei trotzdem geliefert")
	}
	if _, _, err := e.h.obligationFileRow(e.ctx, "01900000-0000-7000-8000-000000000009", oid, aid, "inspection"); err == nil {
		t.Errorf("andere Anlage: Datei geliefert")
	}
}

// F8: Neue Fassung einer freigegebenen oder abgenommenen Fassung braucht das Recht zum Freigeben und übernimmt
// Intervall und nächste Fälligkeit.
func TestObligationFixNewVersionNeedsRelease(t *testing.T) {
	e := newObEnv(t)
	infra := e.infra("F8-A", "", "")
	uObl := e.user("f8o", "viewer", false)
	uEdit := e.user("f8e", "viewer", false)
	e.grant(uObl, "infrastructure.view", "", true)
	e.grant(uObl, "infrastructure.obligations", "", true)
	e.grant(uEdit, "infrastructure.edit", "", true)
	e.warm()
	e.cleanupObligations(infra)
	base := "/infrastructure/" + infra + "/obligations/"
	mk := func(status string) string {
		return e.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title, status, version, interval_months, remind_days, last_done, next_due, details)
			VALUES ($1::uuid, 'specification', $2, $3, '1.0', 18, 45, DATE '2026-01-10', DATE '2027-07-10', '{"doc_type":"pflichtenheft"}') RETURNING id::text`, infra, "F8-"+status+e.sfx, status)
	}
	count := func() int {
		return e.count(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid`, infra)
	}

	acc := mk("accepted")
	if em, _ := e.post(uObl, base+acc+"/new-version", url.Values{"version": {"2.0"}}); em != errObligationDenied.Error() {
		t.Errorf("nur obligations, alte Fassung abgenommen: %q", em)
	}
	if s := e.id(`SELECT status FROM infra_obligations WHERE id = $1::uuid`, acc); s != "accepted" || count() != 1 {
		t.Errorf("nach Ablehnung: Status %q, %d Zeilen", s, count())
	}
	rel := mk("released")
	if em, _ := e.post(uObl, base+rel+"/new-version", url.Values{"version": {"2.0"}}); em != errObligationDenied.Error() {
		t.Errorf("nur obligations, alte Fassung freigegeben: %q", em)
	}
	// Entwurf: Bearbeiten genügt
	dr := mk("draft")
	if em, _ := e.post(uObl, base+dr+"/new-version", url.Values{"version": {"1.1"}}); em != "" {
		t.Errorf("Entwurf mit obligations: %q", em)
	}
	// mit infrastructure.edit: neue Fassung als Entwurf, Intervall und Fälligkeit übernommen, zuletzt nicht
	if em, _ := e.post(uEdit, base+acc+"/new-version", url.Values{"version": {"2.0"}}); em != "" {
		t.Fatalf("mit edit: %q", em)
	}
	var st, iv, nd, ld, rd string
	e.must(e.pool.QueryRow(e.ctx, `SELECT status, interval_months::text, COALESCE(next_due::text, ''), COALESCE(last_done::text, ''), remind_days::text
		FROM infra_obligations WHERE infrastructure_id = $1::uuid AND version = '2.0'`, infra).Scan(&st, &iv, &nd, &ld, &rd))
	if st != "draft" || iv != "18" || nd != "2027-07-10" || ld != "" || rd != "45" {
		t.Errorf("neue Fassung: Status %s, Intervall %s, fällig %s, zuletzt %q, Vorlauf %s", st, iv, nd, ld, rd)
	}
	if s := e.id(`SELECT status FROM infra_obligations WHERE id = $1::uuid`, acc); s != "superseded" {
		t.Errorf("alte Fassung: %s", s)
	}
}

// F9: Version, Lieferant und Status gibt es nur beim Pflichtenheft – auch wenn das Formular sie mitschickt.
func TestObligationFixNonSpecClearsFields(t *testing.T) {
	e := newObEnv(t)
	infra := e.infra("F9-A", "", "")
	u := e.user("f9u", "viewer", false)
	e.grant(u, "infrastructure.view", "", true)
	e.grant(u, "infrastructure.obligations", "", true)
	e.warm()
	e.cleanupObligations(infra)
	base := "/infrastructure/" + infra + "/obligations"
	partner := "00000000-0000-7000-8000-000000000001" // gibt es nicht: bliebe er stehen, scheiterte das Speichern
	if em, _ := e.post(u, base, obForm("inspection", "F9-P"+e.sfx, "version", "7", "partner_id", partner, "status", "released")); em != "" {
		t.Fatalf("anlegen: %q", em)
	}
	var ver, st string
	var pid *string
	e.must(e.pool.QueryRow(e.ctx, `SELECT version, status, partner_id::text FROM infra_obligations WHERE infrastructure_id = $1::uuid AND title = $2`, infra, "F9-P"+e.sfx).Scan(&ver, &st, &pid))
	if ver != "" || st != "" || pid != nil {
		t.Errorf("Prüfpflicht: Fassung %q, Status %q, Lieferant %v", ver, st, pid)
	}
}

// F9: Die Ebene der Einträge im Kalender erscheint auch mit nur infrastructure.edit.
func TestObligationFixCalendarLayerRule(t *testing.T) {
	e := newObEnv(t)
	u := e.user("f9k", "viewer", false)
	e.grant(u, "infrastructure.view", "", false)
	e.grant(u, "infrastructure.obligations", "", false)
	e.grant(u, "infrastructure.edit", "", true)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim"}
	r := withUser(httptest.NewRequest("GET", "/calendar", nil), &users.User{ID: u, Role: users.Role("viewer")})
	if !h.calendarObligationLayer(r) {
		t.Errorf("nur infrastructure.edit: Ebene fehlt")
	}
	u2 := e.user("f9l", "viewer", false)
	e.grant(u2, "infrastructure.view", "", false)
	e.grant(u2, "infrastructure.obligations", "", false)
	e.grant(u2, "infrastructure.edit", "", false)
	e.warm()
	r2 := withUser(httptest.NewRequest("GET", "/calendar", nil), &users.User{ID: u2, Role: users.Role("viewer")})
	if h.calendarObligationLayer(r2) {
		t.Errorf("ohne jedes Recht: Ebene da")
	}
}
