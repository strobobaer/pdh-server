//go:build integration

// Korrekturrunde der Schlussprüfung (0.82.111): Sperren der Nachweis-Dateien, Formular beim Erledigen,
// Sicht auf die Anlagen, Art-Wechsel, Aufräumen, Download, neue Fassung, Kleinigkeiten.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run 'ObligationFix'
package web

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/listsort"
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

// ── Runde 2 ────────────────────────────────────────────────────────────────────────────────────────────

// handlerWithOnePool: ein Handler mit einem Pool aus genau einer Verbindung – wer unter einer offenen
// Transaktion eine zweite Verbindung anfordert, bleibt hängen.
func (e *obFilesEnv) handlerWithOnePool() *Handler {
	e.t.Helper()
	cfg, err := pgxpool.ParseConfig(os.Getenv("PDH_TEST_DSN"))
	e.must(err)
	cfg.MaxConns = 1
	p, err := pgxpool.NewWithConfig(e.ctx, cfg)
	e.must(err)
	e.t.Cleanup(p.Close)
	return &Handler{db: p, rbac: e.rb, jwtSecret: "test-geheim"}
}

// G1 (a)-(c) / H2: Abgelehnte Uploads hinterlassen weder Zeile noch Datei; Erledigen mit Datei hängt den Anhang an den Nachweis.
func TestObligationFixUploadRejectedLeavesNothing(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("G1-A", "", "")
	u := e.user("g1u", "viewer", false)
	e.grant(u, "infrastructure.view", "", true)
	e.grant(u, "infrastructure.obligations", "", true)
	e.grant(u, "infrastructure.edit", "", true)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	base := "/infrastructure/" + infra + "/obligations/"

	// (a) freigegeben: abgelehnt, keine Zeile, keine Datei
	rel := e.obligation(infra, "specification", "G1-R", "released")
	if em, _ := redirected(t, e.send(u, base+rel+"/files", nil, map[string]string{"a.pdf": "A"})); em != errObligationLocked.Error() {
		t.Errorf("hochladen am freigegebenen: %q", em)
	}
	if n := e.count(`SELECT count(*) FROM attachments WHERE created_by = $1::uuid`, u); n != 0 || e.onDisk(refObligation, rel) != 0 {
		t.Errorf("(a) Anhänge %d, Dateien %d", n, e.onDisk(refObligation, rel))
	}
	// (b) ersetzt: Erledigen mit Datei abgelehnt, kein Nachweis, keine Zeile, keine Datei
	sup := e.obligation(infra, "specification", "G1-S", "superseded")
	if em, _ := redirected(t, e.send(u, base+sup+"/done", url.Values{"done_on": {"2020-01-01"}}, map[string]string{"b.pdf": "B"})); em != errObligationSuperseded.Error() {
		t.Errorf("erledigen am ersetzten: %q", em)
	}
	if n := e.count(`SELECT count(*) FROM infra_obligation_log WHERE obligation_id = $1::uuid`, sup); n != 0 {
		t.Errorf("(b) Nachweis am ersetzten: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM attachments WHERE created_by = $1::uuid`, u); n != 0 {
		t.Errorf("(b) Anhänge: %d", n)
	}
	if ents, _ := os.ReadDir(filepath.Join(e.work, "uploads", refObligationLog)); len(ents) != 0 {
		t.Errorf("(b) Ordner der Nachweise nicht leer: %d", len(ents))
	}
	// (c) ohne Status: Nachweis und Datei, der Anhang hängt an genau diesem Nachweis
	insp := e.obligation(infra, "inspection", "G1-P", "")
	e.must0(e.send(u, base+insp+"/done", url.Values{"done_on": {"2020-01-02"}}, map[string]string{"c.pdf": "C"}))
	logID := e.id(`SELECT id::text FROM infra_obligation_log WHERE obligation_id = $1::uuid`, insp)
	if e.files(refObligationLog, logID) != 1 || e.onDisk(refObligationLog, logID) != 1 {
		t.Errorf("(c) Datei am Nachweis: %d Zeilen, %d Dateien", e.files(refObligationLog, logID), e.onDisk(refObligationLog, logID))
	}
	if v := e.id(`SELECT substr(id::text, 15, 1) FROM infra_obligation_log WHERE id = $1::uuid`, logID); v != "7" {
		t.Errorf("Kennung des Nachweises nicht UUIDv7: %s", v)
	}
	// ohne Datei entsteht die Kennung weiter in der Anweisung
	e.must0(e.postForm(u, base+insp+"/done", url.Values{"done_on": {"2020-01-03"}}))
	if n := e.count(`SELECT count(*) FROM infra_obligation_log WHERE obligation_id = $1::uuid`, insp); n != 2 {
		t.Errorf("Nachweise nach Erledigen ohne Datei: %d, erwartet 2", n)
	}
	// Datei am Eintrag (Entwurf): geht
	dr := e.obligation(infra, "specification", "G1-D", "draft")
	e.exec(`UPDATE infra_obligations SET details = '{"doc_type":"pflichtenheft"}' WHERE id = $1::uuid`, dr)
	e.must0(e.send(u, base+dr+"/files", nil, map[string]string{"d.pdf": "D"}))
	if e.files(refObligation, dr) != 1 || e.onDisk(refObligation, dr) != 1 {
		t.Errorf("Datei am Entwurf fehlt")
	}
}

// G1 (d): Mit einem Pool aus einer einzigen Verbindung laufen Upload und Erledigen mit Datei durch – unter einer
// offenen Transaktion wird keine zweite Verbindung angefordert.
func TestObligationFixNoSecondConnectionUnderLock(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("G1D-A", "", "")
	u := e.user("g1d", "viewer", false)
	e.grant(u, "infrastructure.view", "", true)
	e.grant(u, "infrastructure.obligations", "", true)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	h1 := e.handlerWithOnePool()
	r := chi.NewRouter()
	r.Post("/infrastructure/{id}/obligations/{oid}/files", h1.InfraObligationFileUploadWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}/done", h1.InfraObligationDoneWeb)
	oid := e.obligation(infra, "inspection", "G1D-P", "")
	base := "/infrastructure/" + infra + "/obligations/" + oid

	run := func(path string, fields url.Values, name string) *httptest.ResponseRecorder {
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		for k, vs := range fields {
			for _, v := range vs {
				e.must(mw.WriteField(k, v))
			}
		}
		fw, err := mw.CreateFormFile("file", name)
		e.must(err)
		_, err = fw.Write([]byte("X"))
		e.must(err)
		e.must(mw.Close())
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		req := withUser(httptest.NewRequest("POST", path, &b).WithContext(ctx), &users.User{ID: u, Role: users.Role("viewer")})
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	if em, _ := redirected(t, run(base+"/files", nil, "u.pdf")); em != "" {
		t.Errorf("Upload mit einer Verbindung: %q", em)
	}
	if em, _ := redirected(t, run(base+"/done", url.Values{"done_on": {"2020-01-02"}}, "n.pdf")); em != "" {
		t.Errorf("Erledigen mit Datei mit einer Verbindung: %q", em)
	}
	if e.files(refObligation, oid) != 1 {
		t.Errorf("Datei am Eintrag fehlt")
	}
	logID := e.id(`SELECT id::text FROM infra_obligation_log WHERE obligation_id = $1::uuid`, oid)
	if e.files(refObligationLog, logID) != 1 {
		t.Errorf("Datei am Nachweis fehlt")
	}
}

// G2: Auch ein kaputtes einfaches Formular bricht vor jedem Schreiben ab.
func TestObligationFixDoneBrokenSimpleForm(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("G2-A", "", "")
	u := e.user("g2u", "viewer", false)
	e.grant(u, "infrastructure.view", "", true)
	e.grant(u, "infrastructure.obligations", "", true)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	oid := e.obligation(infra, "inspection", "G2-P", "")
	path := "/infrastructure/" + infra + "/obligations/" + oid + "/done?done_on=2020-01-03"
	req := withUser(httptest.NewRequest("POST", path, strings.NewReader("done_on=2020-01-03&note=%ZZ")), &users.User{ID: u, Role: users.Role("viewer")})
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	em, _ := redirected(t, rec)
	if em != errObligationFormUnreadable.Error() {
		t.Errorf("Meldung: %q", em)
	}
	if n := e.count(`SELECT count(*) FROM infra_obligation_log WHERE obligation_id = $1::uuid`, oid); n != 0 {
		t.Errorf("Nachweis trotz kaputtem Formular: %d", n)
	}
}

// G3: Nachweise und Dateien prüfen die Art in ihrer eigenen Abfrage.
func TestObligationFixFollowUpQueriesCheckKind(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("G3-A", "", "")
	u := e.user("g3u", "viewer", false)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	oid := e.obligation(infra, "inspection", "G3-P", "")
	logID := e.id(`INSERT INTO infra_obligation_log (obligation_id, done_on) VALUES ($1::uuid, CURRENT_DATE) RETURNING id::text`, oid)
	e.exec(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by) VALUES ('obligation', $1::uuid, 'e.pdf', 'obligation/x/e.pdf', 'application/pdf', 1, $2::uuid),
		('obligation_log', $3::uuid, 'n.pdf', 'obligation_log/x/n.pdf', 'application/pdf', 1, $2::uuid)`, oid, u, logID)
	// Die Liste wurde als Prüfpflicht gelesen ...
	load := func(cyberOK bool) obligationView {
		list := []obligationView{{ID: oid, Kind: "inspection"}}
		e.h.loadObligationLogs(e.ctx, list, listsort.Newest, cyberOK)
		e.h.loadObligationFiles(e.ctx, list, cyberOK)
		return list[0]
	}
	if o := load(false); len(o.Log) != 1 || len(o.Files) != 1 || len(o.Log[0].Files) != 1 {
		t.Errorf("Prüfpflicht: %d Nachweise, %d Dateien", len(o.Log), len(o.Files))
	}
	// ... und ist inzwischen Cybersecurity
	e.exec(`UPDATE infra_obligations SET kind = 'cybersecurity' WHERE id = $1::uuid`, oid)
	if o := load(false); len(o.Log) != 0 || len(o.Files) != 0 {
		t.Errorf("ohne Cyber-Recht: %d Nachweise, %d Dateien", len(o.Log), len(o.Files))
	}
	if o := load(true); len(o.Log) != 1 || len(o.Files) != 1 || len(o.Log[0].Files) != 1 {
		t.Errorf("mit Cyber-Recht: %d Nachweise, %d Dateien", len(o.Log), len(o.Files))
	}
}

// G4: Die Gate-Regel der Löschroute nimmt die Anlage (erste Kennung) für die Abteilungsprüfung.
func TestObligationFixDeleteGateUsesInfraID(t *testing.T) {
	e := newObEnv(t)
	deptA, deptB := e.dept("G4-A"), e.dept("G4-B")
	infraA, infraB := e.infra("G4-Anlage-A", deptA, ""), e.infra("G4-Anlage-B", deptB, "")
	u := e.user("g4u", "viewer", false)
	e.grant(u, "infrastructure.admin", deptA, true)
	e.warm()
	e.cleanupObligations(infraA, infraB)
	oidA, oidB := e.obligation(infraA, "inspection", "G4-A", ""), e.obligation(infraB, "inspection", "G4-B", "")
	const secret = "test-secret-g4-0123456789abcdef0123"
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), secret, 1), jwtSecret: secret}
	reached := false
	gate := h.PermissionGateMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { reached = true }))
	through := func(infra, oid string) bool {
		tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": u}).SignedString([]byte(secret))
		e.must(err)
		req := httptest.NewRequest("POST", "/infrastructure/"+infra+"/obligations/"+oid+"/delete", nil)
		req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		reached = false
		gate.ServeHTTP(httptest.NewRecorder(), req)
		return reached
	}
	if !through(infraA, oidA) {
		t.Errorf("Löschen an einer Anlage der eigenen Abteilung wird abgewiesen")
	}
	if through(infraB, oidB) {
		t.Errorf("Löschen an einer Anlage einer fremden Abteilung wird durchgelassen")
	}
}

// ── Runde 3 ────────────────────────────────────────────────────────────────────────────────────────────

// obHistoryRows: Verlaufszeilen zu einem Eintrag oder Nachweis (ref_type obligation / obligation_log).
func (e *obFilesEnv) obHistoryRows(refID string) int {
	return e.count(`SELECT count(*) FROM record_history WHERE ref_type IN ('obligation', 'obligation_log') AND ref_id = $1`, refID)
}

// raceUpload: Eine zweite Verbindung hält den Eintrag mit FOR UPDATE gesperrt und führt change aus (noch nicht
// festgeschrieben). Der Upload läuft parallel und muss warten. Geliefert: Anhang-Zeilen und Dateien WÄHREND des
// Wartens sowie die Antwort des Uploads nach dem Festschreiben.
func (e *obFilesEnv) raceUpload(u, infra, oid, change string) (rec *httptest.ResponseRecorder, rowsWhileWaiting, filesWhileWaiting int) {
	e.t.Helper()
	conn, err := e.pool.Acquire(e.ctx)
	e.must(err)
	defer conn.Release()
	tx, err := conn.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	_, err = tx.Exec(e.ctx, `SELECT 1 FROM infra_obligations WHERE id = $1::uuid FOR UPDATE`, oid)
	e.must(err)
	_, err = tx.Exec(e.ctx, change, oid)
	e.must(err)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- e.send(u, "/infrastructure/"+infra+"/obligations/"+oid+"/files", nil, map[string]string{"race.pdf": "R"})
	}()
	select {
	case <-done:
		e.t.Fatalf("der Upload hat nicht auf die Sperre gewartet")
	case <-time.After(700 * time.Millisecond):
	}
	rowsWhileWaiting = e.files(refObligation, oid)
	filesWhileWaiting = e.onDisk(refObligation, oid)
	e.must(tx.Commit(e.ctx))
	select {
	case rec = <-done:
	case <-time.After(15 * time.Second):
		e.t.Fatalf("der Upload ist nach dem Festschreiben nicht fertig geworden")
	}
	return
}

// H5 (a): Art-Wechsel gegen Upload. Der Upload wartet auf die Sperre; vor dem Festschreiben ist nichts von ihm
// sichtbar, danach wird er abgelehnt – keine Zeile, keine Datei, keine Verlaufszeile.
func TestObligationFixUploadWaitsForKindSwitch(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("H5A-A", "", "")
	u := e.user("h5a", "viewer", false)
	e.grant(u, "infrastructure.view", "", true)
	e.grant(u, "infrastructure.cyber", "", true)
	e.grant(u, "infrastructure.obligations", "", true)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	oid := e.obligation(infra, "cybersecurity", "H5A-C", "")
	rec, rows, disk := e.raceUpload(u, infra, oid, `UPDATE infra_obligations SET kind = 'inspection' WHERE id = $1::uuid`)
	if rows != 0 || disk != 0 {
		t.Errorf("während des Wartens sichtbar: %d Zeilen, %d Dateien", rows, disk)
	}
	if !obRefused(rec) {
		t.Errorf("Upload nach dem Art-Wechsel nicht abgelehnt: Status %d, %s", rec.Code, rec.Header().Get("Location"))
	}
	if e.files(refObligation, oid) != 0 || e.onDisk(refObligation, oid) != 0 || e.obHistoryRows(oid) != 0 {
		t.Errorf("nach der Ablehnung: %d Zeilen, %d Dateien, %d Verlaufszeilen", e.files(refObligation, oid), e.onDisk(refObligation, oid), e.obHistoryRows(oid))
	}
}

// H5 (b): Freigabe gegen Upload am Entwurf eines Pflichtenhefts.
func TestObligationFixUploadWaitsForRelease(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("H5B-A", "", "")
	u := e.user("h5b", "viewer", false)
	e.grant(u, "infrastructure.view", "", true)
	e.grant(u, "infrastructure.obligations", "", true)
	e.grant(u, "infrastructure.edit", "", true)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	oid := e.obligation(infra, "specification", "H5B-S", "draft")
	e.exec(`UPDATE infra_obligations SET details = '{"doc_type":"pflichtenheft"}' WHERE id = $1::uuid`, oid)
	rec, rows, disk := e.raceUpload(u, infra, oid, `UPDATE infra_obligations SET status = 'released' WHERE id = $1::uuid`)
	if rows != 0 || disk != 0 {
		t.Errorf("während des Wartens sichtbar: %d Zeilen, %d Dateien", rows, disk)
	}
	if em, _ := redirected(t, rec); em != errObligationLocked.Error() {
		t.Errorf("Upload nach der Freigabe: %q", em)
	}
	if e.files(refObligation, oid) != 0 || e.onDisk(refObligation, oid) != 0 || e.obHistoryRows(oid) != 0 {
		t.Errorf("nach der Ablehnung: %d Zeilen, %d Dateien, %d Verlaufszeilen", e.files(refObligation, oid), e.onDisk(refObligation, oid), e.obHistoryRows(oid))
	}
}

// H5 (d): Erledigen mit Datei, der Anhang scheitert an der Datenbank: der Nachweis bleibt, keine Anhangszeile,
// keine Datei, die Meldung sagt es.
func TestObligationFixDoneFileDBFailure(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("H5D-A", "", "")
	u := e.user("h5d", "viewer", false)
	e.grant(u, "infrastructure.view", "", true)
	e.grant(u, "infrastructure.obligations", "", true)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	e.exec(`CREATE OR REPLACE FUNCTION pdh_test_h5_boom() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'h5 boom'; END $$`)
	e.exec(`CREATE TRIGGER pdh_test_h5_boom BEFORE INSERT ON attachments FOR EACH ROW WHEN (NEW.filename = 'boom.pdf') EXECUTE FUNCTION pdh_test_h5_boom()`)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DROP TRIGGER IF EXISTS pdh_test_h5_boom ON attachments`)
		_, _ = e.pool.Exec(bg, `DROP FUNCTION IF EXISTS pdh_test_h5_boom()`)
	})
	oid := e.obligation(infra, "inspection", "H5D-P", "")
	em, _ := redirected(t, e.send(u, "/infrastructure/"+infra+"/obligations/"+oid+"/done", url.Values{"done_on": {"2020-01-02"}}, map[string]string{"boom.pdf": "B"}))
	if !strings.HasPrefix(em, "Die Durchführung ist erfasst, aber die Datei wurde nicht gespeichert") {
		t.Errorf("Meldung: %q", em)
	}
	logID := e.id(`SELECT id::text FROM infra_obligation_log WHERE obligation_id = $1::uuid`, oid)
	if e.files(refObligationLog, logID) != 0 || e.onDisk(refObligationLog, logID) != 0 || e.obHistoryRows(logID) != 0 {
		t.Errorf("nach dem Fehler: %d Zeilen, %d Dateien, %d Verlaufszeilen", e.files(refObligationLog, logID), e.onDisk(refObligationLog, logID), e.obHistoryRows(logID))
	}
}

// H1: Der Anhangs-Dienst schreibt über eine Transaktion: Rollback nimmt Anhangszeile und Verlaufszeile mit,
// Commit macht beide sichtbar.
func TestObligationFixAttachmentsViaTx(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("H1-A", "", "")
	u := e.user("h1u", "viewer", false)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	oid := e.obligation(infra, "inspection", "H1-P", "")
	upload := func(commit bool) {
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		fw, err := mw.CreateFormFile("file", "tx.pdf")
		e.must(err)
		_, err = fw.Write([]byte("T"))
		e.must(err)
		e.must(mw.Close())
		req := httptest.NewRequest("POST", "/x", &b)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		saved, err := attachments.NewService(attachments.NewRepositoryTx(tx)).Upload(e.ctx, refObligation, oid, u, req)
		e.must(err)
		for _, a := range saved {
			_ = os.Remove(filepath.Join(e.work, "uploads", a.Filepath)) // die Datei bleibt auch nach Rollback liegen
		}
		if len(saved) != 1 {
			t.Fatalf("gespeichert: %d", len(saved))
		}
		if commit {
			e.must(tx.Commit(e.ctx))
		} else {
			e.must(tx.Rollback(e.ctx))
		}
	}
	upload(false)
	if e.files(refObligation, oid) != 0 || e.obHistoryRows(oid) != 0 {
		t.Errorf("nach Rollback: %d Zeilen, %d Verlaufszeilen", e.files(refObligation, oid), e.obHistoryRows(oid))
	}
	upload(true)
	if e.files(refObligation, oid) != 1 || e.obHistoryRows(oid) != 1 {
		t.Errorf("nach Commit: %d Zeilen, %d Verlaufszeilen", e.files(refObligation, oid), e.obHistoryRows(oid))
	}
}

// ── Runde 4 ────────────────────────────────────────────────────────────────────────────────────────────

// sendOrdered: wie send, aber die Dateien in der angegebenen Reihenfolge (Feld file).
func (e *obFilesEnv) sendOrdered(uid, path string, fields url.Values, names ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, vs := range fields {
		for _, v := range vs {
			e.must(mw.WriteField(k, v))
		}
	}
	for _, name := range names {
		fw, err := mw.CreateFormFile("file", name)
		e.must(err)
		_, err = fw.Write([]byte("X"))
		e.must(err)
	}
	e.must(mw.Close())
	req := withUser(httptest.NewRequest("POST", path, &b), &users.User{ID: uid, Role: users.Role("viewer")})
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

// boomTriggers: ein Auslöser, der das Schreiben des Verlaufs („hboom.pdf“) bzw. des Anhangs („boom.pdf“) scheitern lässt.
func (e *obFilesEnv) boomTriggers() {
	e.t.Helper()
	e.exec(`CREATE OR REPLACE FUNCTION pdh_test_j1_boom() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'j1 boom'; END $$`)
	e.exec(`CREATE TRIGGER pdh_test_j1_boom_h BEFORE INSERT ON record_history FOR EACH ROW WHEN (NEW.new_value = 'hboom.pdf') EXECUTE FUNCTION pdh_test_j1_boom()`)
	e.exec(`CREATE TRIGGER pdh_test_j1_boom_a BEFORE INSERT ON attachments FOR EACH ROW WHEN (NEW.filename = 'boom.pdf') EXECUTE FUNCTION pdh_test_j1_boom()`)
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DROP TRIGGER IF EXISTS pdh_test_j1_boom_h ON record_history`)
		_, _ = e.pool.Exec(bg, `DROP TRIGGER IF EXISTS pdh_test_j1_boom_a ON attachments`)
		_, _ = e.pool.Exec(bg, `DROP FUNCTION IF EXISTS pdh_test_j1_boom()`)
	})
}

// J1 (a): Erledigen mit Datei, der Verlauf oder eine spätere Datei scheitert: der Nachweis samt neuer Fälligkeit bleibt,
// keine Anhangszeile, keine Verlaufszeile, keine Datei – die äußere Transaktion bleibt benutzbar.
func TestObligationFixDoneFileHistoryFailure(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("J1A-A", "", "")
	u := e.user("j1a", "viewer", false)
	e.grant(u, "infrastructure.view", "", true)
	e.grant(u, "infrastructure.obligations", "", true)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	e.boomTriggers()
	for name, files := range map[string][]string{"Verlauf": {"hboom.pdf"}, "zweite Datei": {"ok.pdf", "boom.pdf"}, "Verlauf der zweiten": {"ok.pdf", "hboom.pdf"}} {
		oid := e.obligation(infra, "inspection", "J1A-"+name, "")
		em, _ := redirected(t, e.sendOrdered(u, "/infrastructure/"+infra+"/obligations/"+oid+"/done", url.Values{"done_on": {"2020-01-02"}}, files...))
		if !strings.HasPrefix(em, "Die Durchführung ist erfasst, aber die Datei wurde nicht gespeichert") {
			t.Errorf("%s: Meldung %q", name, em)
		}
		logID := e.id(`SELECT id::text FROM infra_obligation_log WHERE obligation_id = $1::uuid`, oid)
		if ld := e.id(`SELECT COALESCE(last_done::text, '') FROM infra_obligations WHERE id = $1::uuid`, oid); ld != "2020-01-02" {
			t.Errorf("%s: Fälligkeit nicht gesetzt (zuletzt %q)", name, ld)
		}
		if e.files(refObligationLog, logID) != 0 || e.onDisk(refObligationLog, logID) != 0 || e.obHistoryRows(logID) != 0 {
			t.Errorf("%s: %d Zeilen, %d Dateien, %d Verlaufszeilen", name, e.files(refObligationLog, logID), e.onDisk(refObligationLog, logID), e.obHistoryRows(logID))
		}
	}
}

// J1 (b): Upload am Eintrag, der Verlauf scheitert: Fehlermeldung, keine Zeile, keine Datei.
func TestObligationFixUploadHistoryFailure(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("J1B-A", "", "")
	u := e.user("j1b", "viewer", false)
	e.grant(u, "infrastructure.view", "", true)
	e.grant(u, "infrastructure.obligations", "", true)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	e.boomTriggers()
	oid := e.obligation(infra, "inspection", "J1B-P", "")
	em, msg := redirected(t, e.sendOrdered(u, "/infrastructure/"+infra+"/obligations/"+oid+"/files", nil, "hboom.pdf"))
	if em == "" || msg != "" {
		t.Errorf("Meldung %q / %q", em, msg)
	}
	if e.files(refObligation, oid) != 0 || e.onDisk(refObligation, oid) != 0 || e.obHistoryRows(oid) != 0 {
		t.Errorf("%d Zeilen, %d Dateien, %d Verlaufszeilen", e.files(refObligation, oid), e.onDisk(refObligation, oid), e.obHistoryRows(oid))
	}
}

// K1: Nach einem Commit-Fehler mit unklarem Ausgang entscheidet der Status der Transaktionsnummer: nur bei
// „aborted“ verschwindet die Datei; bei „committed“, „in progress“ und gescheiterter Abfrage bleibt sie.
func TestObligationFixRemoveFilesAfterCommitErr(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("J2-A", "", "")
	u := e.user("j2u", "viewer", false)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	oid := e.obligation(infra, "inspection", "J2-P", "")
	mk := func(name string) *attachments.Attachment {
		fp := refObligation + "/" + oid + "/" + name
		e.must(os.MkdirAll(filepath.Join(e.work, "uploads", refObligation, oid), 0o755))
		e.must(os.WriteFile(filepath.Join(e.work, "uploads", fp), []byte("x"), 0o644))
		return &attachments.Attachment{ID: e.id(`SELECT pdh_uuid_v7()::text`), Filepath: fp}
	}
	exists := func(a *attachments.Attachment) bool {
		_, err := os.Stat(filepath.Join(e.work, "uploads", a.Filepath))
		return err == nil
	}
	// Eine Transaktion über eine eigene Verbindung: Nummer holen, dann je nach Fall beenden oder offen lassen.
	xidOf := func(end string) (string, func()) {
		tx, err := e.h.db.Begin(e.ctx)
		e.must(err)
		xid, err := obligationXID(e.ctx, tx)
		e.must(err)
		switch end {
		case "commit":
			e.must(tx.Commit(e.ctx))
		case "rollback":
			e.must(tx.Rollback(e.ctx))
		}
		return xid, func() { tx.Rollback(e.ctx) }
	}
	// (a) festgeschrieben: die Datei bleibt
	xid, done := xidOf("commit")
	a := mk("a.pdf")
	e.h.removeObligationFilesAfterCommitErr(e.ctx, xid, []*attachments.Attachment{a})
	done()
	if !exists(a) {
		t.Errorf("(a) Transaktion festgeschrieben, Datei trotzdem entfernt")
	}
	// (b) zurückgerollt: die Datei verschwindet
	xid, done = xidOf("rollback")
	b := mk("b.pdf")
	e.h.removeObligationFilesAfterCommitErr(e.ctx, xid, []*attachments.Attachment{b})
	done()
	if exists(b) {
		t.Errorf("(b) Transaktion zurückgerollt, Datei noch da")
	}
	// (c) noch offen (Commit läuft vielleicht noch): die Datei bleibt
	xid, done = xidOf("open")
	c := mk("c.pdf")
	e.h.removeObligationFilesAfterCommitErr(e.ctx, xid, []*attachments.Attachment{c})
	done()
	if !exists(c) {
		t.Errorf("(c) Transaktion noch offen, Datei trotzdem entfernt")
	}
	// (d) die Abfrage scheitert (Pool geschlossen): die Datei bleibt
	cfg, err := pgxpool.ParseConfig(os.Getenv("PDH_TEST_DSN"))
	e.must(err)
	p, err := pgxpool.NewWithConfig(e.ctx, cfg)
	e.must(err)
	p.Close()
	hc := &Handler{db: p, rbac: e.rb, jwtSecret: "test-geheim"}
	d := mk("zweifel.pdf")
	hc.removeObligationFilesAfterCommitErr(e.ctx, xid, []*attachments.Attachment{d})
	if !exists(d) {
		t.Errorf("(d) Abfrage gescheitert, Datei trotzdem entfernt")
	}
}
