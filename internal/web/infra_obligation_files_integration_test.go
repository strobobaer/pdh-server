//go:build integration

// Dateien an Einträgen und Nachweisen einer Anlage – nur über die geprüften Wege an der Anlage.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run 'ObligationFiles|AttachmentAPI'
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

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// obFilesEnv: wie obEnv, mit den Wegen für Dateien – und einem eigenen Arbeitsordner, damit die
// Dateien unter uploads/ nicht im Quellbaum landen.
type obFilesEnv struct {
	*obEnv
	h    *Handler
	work string
}

func newObFilesEnv(t *testing.T) *obFilesEnv {
	t.Helper()
	e := newATEnv(t) // lädt die Migrationen mit relativem Pfad – deshalb vor dem Wechsel
	work := t.TempDir()
	t.Chdir(work)
	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim"}
	r := chi.NewRouter()
	r.Post("/infrastructure/{id}/obligations", h.InfraObligationSaveWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}/done", h.InfraObligationDoneWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}/delete", h.InfraObligationDeleteWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}/status", h.InfraObligationStatusWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}/new-version", h.InfraObligationNewVersionWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}/files", h.InfraObligationFileUploadWeb)
	r.Get("/infrastructure/{id}/obligations/{oid}/files/{aid}", h.InfraObligationFileWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}/files/{aid}/delete", h.InfraObligationFileDeleteWeb)
	return &obFilesEnv{obEnv: &obEnv{atEnv: e, router: r}, h: h, work: work}
}

// send: Formular mit Dateien (Feld file) absenden.
func (e *obFilesEnv) send(uid, path string, fields url.Values, files map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, vs := range fields {
		for _, v := range vs {
			e.must(mw.WriteField(k, v))
		}
	}
	for name, content := range files {
		fw, err := mw.CreateFormFile("file", name)
		e.must(err)
		_, err = fw.Write([]byte(content))
		e.must(err)
	}
	e.must(mw.Close())
	req := withUser(httptest.NewRequest("POST", path, &b), &users.User{ID: uid, Role: users.Role("viewer")})
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func (e *obFilesEnv) get(uid, path string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := withUser(httptest.NewRequest("GET", path, nil), &users.User{ID: uid, Role: users.Role("viewer")})
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func (e *obFilesEnv) postForm(uid, path string, form url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	req := withUser(httptest.NewRequest("POST", path, strings.NewReader(form.Encode())), &users.User{ID: uid, Role: users.Role("viewer")})
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

// redirected: err= und msg= der Weiterleitung (Status 303), sonst Fehler im Test.
func redirected(t *testing.T, rec *httptest.ResponseRecorder) (errMsg, msg string) {
	t.Helper()
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("Status %d, erwartet 303: %s", rec.Code, rec.Body.String())
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return loc.Query().Get("err"), loc.Query().Get("msg")
}

func (e *obFilesEnv) files(refType, refID string) int {
	return e.count(`SELECT count(*) FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid`, refType, refID)
}

func (e *obFilesEnv) att(refType, refID, name string) string {
	return e.id(`SELECT id::text FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid AND filename = $3`, refType, refID, name)
}

// onDisk: Dateien unter uploads/<art>/<kennung>/
func (e *obFilesEnv) onDisk(refType, refID string) int {
	ents, err := os.ReadDir(filepath.Join(e.work, "uploads", refType, refID))
	if err != nil {
		return 0
	}
	return len(ents)
}

func (e *obFilesEnv) cleanupFiles(uids ...string) {
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM attachments WHERE created_by = ANY($1::uuid[])`, uids)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE created_by = ANY($1::uuid[])`, uids)
	})
}

func TestObligationFilesRoutes(t *testing.T) {
	e := newObFilesEnv(t)
	infraA, infraB := e.infra("OF-A", "", ""), e.infra("OF-B", "", "")
	uEdit := e.user("ofe", "viewer", false)  // pflegt Prüfpflichten, kein Cybersecurity-Recht
	uView := e.user("ofv", "viewer", false)  // sieht nur die Anlage
	uCyber := e.user("ofc", "viewer", false) // pflegt Cybersecurity
	uAdm := e.user("ofa", "viewer", false)   // Bereichsadministrator
	for _, u := range []string{uEdit, uView, uCyber, uAdm} {
		e.grant(u, "infrastructure.view", "", true)
	}
	e.grant(uEdit, "infrastructure.obligations", "", true)
	e.grant(uCyber, "infrastructure.cyber", "", true)
	e.grant(uAdm, "infrastructure.admin", "", true)
	e.grant(uAdm, "infrastructure.obligations", "", true)
	e.warm()
	e.cleanupObligations(infraA, infraB)
	e.cleanupFiles(uEdit, uView, uCyber, uAdm)

	oid := e.obligation(infraA, "inspection", "OF-Prüfung", "")
	oid2 := e.obligation(infraA, "inspection", "OF-Zweite", "")
	oidB := e.obligation(infraB, "inspection", "OF-B", "")
	cyb := e.obligation(infraA, "cybersecurity", "OF-Cyber", "")
	base := "/infrastructure/" + infraA + "/obligations/"

	// hochladen: nur mit dem Recht zum Pflegen
	if em, _ := redirected(t, e.send(uView, base+oid+"/files", nil, map[string]string{"x.pdf": "NEIN"})); em == "" {
		t.Errorf("hochladen ohne Recht zum Pflegen erlaubt")
	}
	if e.files(refObligation, oid) != 0 || e.onDisk(refObligation, oid) != 0 {
		t.Fatalf("Datei trotz Ablehnung gespeichert")
	}
	if em, _ := redirected(t, e.send(uEdit, base+oid+"/files", nil, map[string]string{"Prüfbericht Größe.pdf": "INHALT-1"})); em != "" {
		t.Fatalf("hochladen mit Recht abgelehnt: %s", em)
	}
	if e.files(refObligation, oid) != 1 || e.onDisk(refObligation, oid) != 1 {
		t.Fatalf("Datei liegt nicht unter uploads/obligation/<oid>: %d Zeilen, %d Dateien", e.files(refObligation, oid), e.onDisk(refObligation, oid))
	}
	aid := e.att(refObligation, oid, "Prüfbericht Größe.pdf")

	// abrufen: mit Ansehen, als Download, nie inline
	rec := e.get(uView, base+oid+"/files/"+aid)
	if rec.Code != http.StatusOK || rec.Body.String() != "INHALT-1" {
		t.Fatalf("abrufen: %d %q", rec.Code, rec.Body.String())
	}
	cd := rec.Header().Get("Content-Disposition")
	if !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, "filename*=UTF-8''Pr%C3%BCfbericht%20Gr%C3%B6%C3%9Fe.pdf") || strings.ContainsAny(cd, "\"\r\n") {
		t.Errorf("Content-Disposition: %q", cd)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("X-Content-Type-Options fehlt")
	}

	// fremde Kennungen: immer 404, nie 403
	oidFile := func() string { // Datei an einem zweiten Eintrag derselben Anlage
		e.must0(e.send(uEdit, base+oid2+"/files", nil, map[string]string{"zwei.pdf": "INHALT-2"}))
		return e.att(refObligation, oid2, "zwei.pdf")
	}()
	for name, path := range map[string]string{
		"andere Anlage":          "/infrastructure/" + infraB + "/obligations/" + oid + "/files/" + aid,
		"Anhang eines anderen":   base + oid + "/files/" + oidFile,
		"Eintrag einer anderen":  base + oidB + "/files/" + aid,
		"unbekannter Anhang":     base + oid + "/files/01900000-0000-7000-8000-000000000009",
		"Anhang kein UUID":       base + oid + "/files/abc",
		"Eintrag kein UUID":      base + "abc/files/" + aid,
		"Anlage kein UUID":       "/infrastructure/abc/obligations/" + oid + "/files/" + aid,
		"Pfad statt Kennung":     base + oid + "/files/..%2f..%2fetc",
		"Kennung ohne Bindestr.": base + oid + "/files/" + strings.ReplaceAll(aid, "-", "x"),
	} {
		if rec := e.get(uEdit, path); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "INHALT") {
			t.Errorf("%s: %d, erwartet 404", name, rec.Code)
		}
	}
	// ohne Ansehen-Recht an der Anlage
	none := e.user("ofn", "viewer", false) // ohne Recht, die Anlage zu sehen
	e.grant(none, "infrastructure.view", "", false)
	e.grant(none, "infrastructure.edit", "", false)
	e.warm()
	if rec := e.get(none, base+oid+"/files/"+aid); rec.Code == http.StatusOK {
		t.Errorf("abrufen ohne Recht: 200")
	}

	// Nachweis mit Datei: liegt unter obligation_log, gehört zum Eintrag
	rec = e.send(uEdit, base+oid+"/done", url.Values{"done_on": {"2020-01-02"}, "result": {"ok"}}, map[string]string{"bericht.pdf": "NACHWEIS-1"})
	if em, _ := redirected(t, rec); em != "" {
		t.Fatalf("erledigen mit Datei: %s", em)
	}
	logID := e.id(`SELECT id::text FROM infra_obligation_log WHERE obligation_id = $1::uuid`, oid)
	if e.files(refObligationLog, logID) != 1 || e.onDisk(refObligationLog, logID) != 1 {
		t.Fatalf("Datei am Nachweis nicht unter uploads/obligation_log/<id>")
	}
	logAid := e.att(refObligationLog, logID, "bericht.pdf")
	if rec := e.get(uView, base+oid+"/files/"+logAid); rec.Code != http.StatusOK || rec.Body.String() != "NACHWEIS-1" {
		t.Errorf("Nachweis-Datei abrufen: %d", rec.Code)
	}
	if rec := e.get(uView, base+oid2+"/files/"+logAid); rec.Code != http.StatusNotFound {
		t.Errorf("Nachweis-Datei über den Eintrag eines anderen: %d, erwartet 404", rec.Code)
	}
	// erledigen mit nicht erlaubter Datei: Nachweis bleibt, die Meldung sagt es klar
	rec = e.send(uEdit, base+oid2+"/done", url.Values{"done_on": {"2020-01-03"}}, map[string]string{"virus.exe": "MZ"})
	em, _ := redirected(t, rec)
	if !strings.Contains(em, "nicht gespeichert") {
		t.Errorf("Meldung bei abgelehnter Datei: %q", em)
	}
	if n := e.count(`SELECT count(*) FROM infra_obligation_log WHERE obligation_id = $1::uuid`, oid2); n != 1 {
		t.Errorf("Nachweis bei abgelehnter Datei: %d, erwartet 1", n)
	}
	// erledigen ohne Datei bleibt ohne Meldung
	if em, _ := redirected(t, e.postForm(uEdit, base+oid2+"/done", url.Values{"done_on": {"2020-01-04"}})); em != "" {
		t.Errorf("erledigen ohne Datei: %s", em)
	}

	// Cybersecurity: ohne infrastructure.cyber 404 (nie 403), nichts wird angelegt oder gelöscht
	if em, _ := redirected(t, e.send(uCyber, base+cyb+"/files", nil, map[string]string{"cyber.pdf": "GEHEIM-C"})); em != "" {
		t.Fatalf("Cybersecurity-Datei mit Recht: %s", em)
	}
	cybAid := e.att(refObligation, cyb, "cyber.pdf")
	if rec := e.get(uCyber, base+cyb+"/files/"+cybAid); rec.Code != http.StatusOK || rec.Body.String() != "GEHEIM-C" {
		t.Errorf("Cybersecurity-Datei mit Recht abrufen: %d", rec.Code)
	}
	if rec := e.get(uEdit, base+cyb+"/files/"+cybAid); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "GEHEIM") {
		t.Errorf("Cybersecurity-Datei ohne Recht abrufen: %d, erwartet 404", rec.Code)
	}
	if rec := e.send(uEdit, base+cyb+"/files", nil, map[string]string{"x.pdf": "X"}); rec.Code != http.StatusNotFound {
		t.Errorf("Cybersecurity-Datei ohne Recht hochladen: %d, erwartet 404", rec.Code)
	}
	if rec := e.postForm(uEdit, base+cyb+"/files/"+cybAid+"/delete", url.Values{}); rec.Code != http.StatusNotFound {
		t.Errorf("Cybersecurity-Datei ohne Recht löschen: %d, erwartet 404", rec.Code)
	}
	if e.files(refObligation, cyb) != 1 || e.onDisk(refObligation, cyb) != 1 {
		t.Errorf("Cybersecurity-Dateien nach Ablehnungen verändert")
	}

	// löschen: ohne Pflegen-Recht abgelehnt, mit Recht weg samt Datei
	if em, _ := redirected(t, e.postForm(uView, base+oid+"/files/"+aid+"/delete", url.Values{})); em == "" {
		t.Errorf("löschen ohne Recht erlaubt")
	}
	if rec := e.postForm(uEdit, base+oid+"/files/"+oidFile+"/delete", url.Values{}); rec.Code != http.StatusNotFound {
		t.Errorf("Datei eines anderen Eintrags löschen: %d, erwartet 404", rec.Code)
	}
	if e.files(refObligation, oid) != 1 || e.files(refObligation, oid2) != 1 {
		t.Fatalf("Dateien nach Ablehnungen verändert")
	}
	if em, _ := redirected(t, e.postForm(uEdit, base+oid+"/files/"+aid+"/delete", url.Values{})); em != "" {
		t.Errorf("löschen mit Recht abgelehnt: %s", em)
	}
	if e.files(refObligation, oid) != 0 || e.onDisk(refObligation, oid) != 0 {
		t.Errorf("Datei nach dem Löschen noch da: %d Zeilen, %d Dateien", e.files(refObligation, oid), e.onDisk(refObligation, oid))
	}

	// Eintrag löschen entfernt Anhänge und Dateien von Eintrag und Nachweisen
	e.must0(e.send(uEdit, base+oid+"/files", nil, map[string]string{"nochmal.pdf": "N"}))
	if e.onDisk(refObligation, oid) != 1 {
		t.Fatalf("Vorbereitung: Datei fehlt")
	}
	if em, _ := redirected(t, e.postForm(uAdm, base+oid+"/delete", url.Values{})); em != "" {
		t.Fatalf("Eintrag löschen: %s", em)
	}
	if e.files(refObligation, oid) != 0 || e.files(refObligationLog, logID) != 0 || e.onDisk(refObligation, oid) != 0 || e.onDisk(refObligationLog, logID) != 0 {
		t.Errorf("Anhänge nach dem Löschen des Eintrags: %d/%d Zeilen, %d/%d Dateien", e.files(refObligation, oid), e.files(refObligationLog, logID), e.onDisk(refObligation, oid), e.onDisk(refObligationLog, logID))
	}
}

// must0: Antwort einer Vorbereitung muss eine Weiterleitung ohne Fehler sein.
func (e *obFilesEnv) must0(rec *httptest.ResponseRecorder) {
	e.t.Helper()
	if em, _ := redirected(e.t, rec); em != "" {
		e.t.Fatalf("Vorbereitung abgelehnt: %s", em)
	}
}

// Die Sperren des Pflichtenhefts gelten auch für Dateien am Eintrag (freigegeben, abgenommen, ersetzt);
// Nachweise bleiben am freigegebenen möglich, am ersetzten nicht. Abrufen geht immer.
func TestObligationFilesStatusLocks(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("OL-A", "", "")
	u := e.user("olu", "viewer", false)
	e.grant(u, "infrastructure.view", "", true)
	e.grant(u, "infrastructure.obligations", "", true)
	e.grant(u, "infrastructure.edit", "", true) // darf freigeben
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	base := "/infrastructure/" + infra + "/obligations/"

	oid := e.obligation(infra, "specification", "OL-PH", "draft")
	e.exec(`UPDATE infra_obligations SET details = '{"doc_type":"pflichtenheft"}' WHERE id = $1::uuid`, oid)
	e.must0(e.send(u, base+oid+"/files", nil, map[string]string{"entwurf.pdf": "E"}))
	aid := e.att(refObligation, oid, "entwurf.pdf")

	// freigegeben: Datei am Eintrag weder hinzu noch weg – Nachweis mit Datei geht
	e.must0(e.postForm(u, base+oid+"/status", url.Values{"status": {"released"}}))
	if em, _ := redirected(t, e.send(u, base+oid+"/files", nil, map[string]string{"neu.pdf": "N"})); em != errObligationLocked.Error() {
		t.Errorf("hochladen am freigegebenen: %q", em)
	}
	if em, _ := redirected(t, e.postForm(u, base+oid+"/files/"+aid+"/delete", url.Values{})); em != errObligationLocked.Error() {
		t.Errorf("löschen am freigegebenen: %q", em)
	}
	if e.files(refObligation, oid) != 1 || e.onDisk(refObligation, oid) != 1 {
		t.Errorf("Dateien am freigegebenen verändert")
	}
	if rec := e.get(u, base+oid+"/files/"+aid); rec.Code != http.StatusOK || rec.Body.String() != "E" {
		t.Errorf("abrufen am freigegebenen: %d", rec.Code)
	}
	e.must0(e.send(u, base+oid+"/done", url.Values{"done_on": {"2020-02-01"}}, map[string]string{"nw.pdf": "NW"}))
	logID := e.id(`SELECT id::text FROM infra_obligation_log WHERE obligation_id = $1::uuid`, oid)
	if e.files(refObligationLog, logID) != 1 {
		t.Errorf("Nachweis-Datei am freigegebenen nicht gespeichert")
	}
	// abgenommen: ebenso
	e.must0(e.postForm(u, base+oid+"/status", url.Values{"status": {"accepted"}}))
	if em, _ := redirected(t, e.send(u, base+oid+"/files", nil, map[string]string{"neu.pdf": "N"})); em != errObligationLocked.Error() {
		t.Errorf("hochladen am abgenommenen: %q", em)
	}
	// zurück auf Entwurf: wieder möglich
	e.must0(e.postForm(u, base+oid+"/status", url.Values{"status": {"draft"}}))
	e.must0(e.send(u, base+oid+"/files", nil, map[string]string{"neu.pdf": "N"}))

	// ersetzt: nur noch ansehen und herunterladen, auch keine Nachweis-Datei
	e.must0(e.postForm(u, base+oid+"/new-version", url.Values{"version": {"2.0"}}))
	if st := e.id(`SELECT status FROM infra_obligations WHERE id = $1::uuid`, oid); st != "superseded" {
		t.Fatalf("Status %s, erwartet superseded", st)
	}
	if em, _ := redirected(t, e.send(u, base+oid+"/files", nil, map[string]string{"alt.pdf": "A"})); em != errObligationSuperseded.Error() {
		t.Errorf("hochladen am ersetzten: %q", em)
	}
	if em, _ := redirected(t, e.postForm(u, base+oid+"/files/"+aid+"/delete", url.Values{})); em != errObligationSuperseded.Error() {
		t.Errorf("löschen am ersetzten: %q", em)
	}
	logAid := e.att(refObligationLog, logID, "nw.pdf")
	if em, _ := redirected(t, e.postForm(u, base+oid+"/files/"+logAid+"/delete", url.Values{})); em != errObligationSuperseded.Error() {
		t.Errorf("Nachweis-Datei löschen am ersetzten: %q", em)
	}
	if em, _ := redirected(t, e.send(u, base+oid+"/done", url.Values{"done_on": {"2020-03-01"}}, map[string]string{"x.pdf": "X"})); em != errObligationSuperseded.Error() {
		t.Errorf("erledigen mit Datei am ersetzten: %q", em)
	}
	if rec := e.get(u, base+oid+"/files/"+aid); rec.Code != http.StatusOK {
		t.Errorf("abrufen am ersetzten: %d", rec.Code)
	}
	if rec := e.get(u, base+oid+"/files/"+logAid); rec.Code != http.StatusOK {
		t.Errorf("Nachweis-Datei abrufen am ersetzten: %d", rec.Code)
	}
}

// Scheitert das Entfernen einer Datei von der Platte, bleibt der Eintrag trotzdem gelöscht; die Anzeige
// bleibt ohne Fehler (der Grund steht im Protokoll).
func TestObligationDeleteSurvivesDiskError(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("OD-A", "", "")
	u := e.user("odu", "viewer", false)
	e.grant(u, "infrastructure.view", "", true)
	e.grant(u, "infrastructure.admin", "", true)
	e.grant(u, "infrastructure.obligations", "", true)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	base := "/infrastructure/" + infra + "/obligations/"
	oid := e.obligation(infra, "inspection", "OD-P", "")
	e.must0(e.send(u, base+oid+"/files", nil, map[string]string{"a.pdf": "A"}))
	// die Datei wird durch einen nicht leeren Ordner gleichen Namens ersetzt – Löschen von der Platte scheitert
	fp := e.id(`SELECT filepath FROM attachments WHERE ref_type = 'obligation' AND ref_id = $1::uuid`, oid)
	full := filepath.Join(e.work, "uploads", fp)
	e.must(os.Remove(full))
	e.must(os.MkdirAll(filepath.Join(full, "innen"), 0o755))
	e.must(os.WriteFile(filepath.Join(full, "innen", "x"), []byte("x"), 0o644))

	em, msg := redirected(t, e.postForm(u, base+oid+"/delete", url.Values{}))
	if em != "" || msg == "" {
		t.Errorf("Eintrag löschen bei Plattenfehler: err=%q msg=%q", em, msg)
	}
	if n := e.count(`SELECT count(*) FROM infra_obligations WHERE id = $1::uuid`, oid); n != 0 {
		t.Errorf("Eintrag trotz Plattenfehler nicht gelöscht")
	}
	if e.files(refObligation, oid) != 0 {
		t.Errorf("Anhang-Zeile bleibt")
	}
}

// Schnittstelle /api/v1/attachments: Anhänge der Einträge sind weder lesbar noch anlegbar noch löschbar.
func TestAttachmentAPIRefusesObligationIntegration(t *testing.T) {
	e := newAPIEnv(t)
	infra := e.infra("OA-A", "", "")
	u := e.user("oau", e.roleTech, false)
	e.grant(u, "infrastructure.obligations", "", true)
	e.grant(u, "infrastructure.view", "", true)
	e.grant(u, "infrastructure.cyber", "", true)
	e.grant(u, "infrastructure.admin", "", true)
	e.warm()
	oid := e.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title) VALUES ($1::uuid, 'cybersecurity', $2) RETURNING id::text`, infra, "OA-C"+e.sfx)
	logID := e.id(`INSERT INTO infra_obligation_log (obligation_id, done_on) VALUES ($1::uuid, CURRENT_DATE) RETURNING id::text`, oid)
	a1 := e.id(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by) VALUES ('obligation', $1::uuid, 'g.pdf', 'obligation/x/g.pdf', 'application/pdf', 1, $2::uuid) RETURNING id::text`, oid, u)
	a2 := e.id(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by) VALUES ('obligation_log', $1::uuid, 'n.pdf', 'obligation_log/x/n.pdf', 'application/pdf', 1, $2::uuid) RETURNING id::text`, logID, u)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM attachments WHERE created_by = $1::uuid`, u)
		_, _ = e.pool.Exec(bg, `DELETE FROM infra_obligations WHERE id = $1::uuid`, oid)
	})
	// auch mit allen Rechten an der Anlage: 404 bzw. 400, nie die Liste
	for _, ref := range []string{"obligation/" + oid, "obligation_log/" + logID} {
		w := e.call("GET", "/attachments/"+ref, u, e.roleTech, "")
		e.want("Liste "+ref, w, http.StatusNotFound)
		if strings.Contains(w.Body.String(), ".pdf") || strings.Contains(w.Body.String(), "filepath") {
			t.Errorf("Liste %s verrät Dateien: %s", ref, w.Body.String())
		}
		e.want("Anlegen "+ref, e.upload(strings.Split(ref, "/")[0], strings.Split(ref, "/")[1], u, e.roleTech), http.StatusBadRequest)
	}
	e.want("Datensatzbild", e.call("POST", "/attachments/obligation/"+oid+"/"+a1+"/record-image", u, e.roleTech, ""), http.StatusBadRequest)
	// Löschen: auch der eigene Anhang nur über den Weg an der Anlage (dort gelten die Sperren des Pflichtenhefts)
	for _, id := range []string{a1, a2} {
		e.want("Löschen "+id, e.call("DELETE", "/attachments/"+id, u, e.roleTech, ""), http.StatusNotFound)
	}
	if n := e.id(`SELECT count(*)::text FROM attachments WHERE created_by = $1::uuid`, u); n != "2" {
		t.Errorf("Anhänge nach Ablehnungen: %s, erwartet 2", n)
	}
	// normale Anhänge bleiben lesbar
	e.want("Liste Anlage", e.call("GET", "/attachments/infrastructure/"+infra, u, e.roleTech, ""), http.StatusOK)
}
// Kaputtes Formular: eigene Meldung, keine Datei, keine Anhang-Zeile (das Formular wird vor der Sperre gelesen).
func TestObligationFilesBrokenForm(t *testing.T) {
	e := newObFilesEnv(t)
	infra := e.infra("OB-A", "", "")
	u := e.user("obu", "viewer", false)
	e.grant(u, "infrastructure.view", "", true)
	e.grant(u, "infrastructure.obligations", "", true)
	e.warm()
	e.cleanupObligations(infra)
	e.cleanupFiles(u)
	oid := e.obligation(infra, "inspection", "OB-P", "")
	path := "/infrastructure/" + infra + "/obligations/" + oid + "/files"
	req := withUser(httptest.NewRequest("POST", path, strings.NewReader("--x\r\nkaputt")), &users.User{ID: u, Role: users.Role("viewer")})
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	em, _ := redirected(t, rec)
	if em != errObligationFileUnreadable.Error() {
		t.Errorf("Meldung bei kaputtem Formular: %q", em)
	}
	if e.files(refObligation, oid) != 0 || e.onDisk(refObligation, oid) != 0 {
		t.Errorf("Datei oder Anhang-Zeile trotz kaputtem Formular")
	}
}