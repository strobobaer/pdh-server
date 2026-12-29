//go:build integration

package web

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// slideDocJSON: slides.json eines Betrachters als Text.
func slideDocJSON(t *testing.T, e *atEnv, h *Handler, v slideViewer) (string, terminalSlidesDoc) {
	t.Helper()
	doc, err := h.buildSlidesDoc(e.ctx, v)
	e.must(err)
	b, err := json.Marshal(doc)
	e.must(err)
	return string(b), doc
}

func slidePNG(t *testing.T) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Gleichheitsnachweis D6: Mit Dokumenten und mit dem Rückfallschalter liefert der Infobildschirm für jede Folienart
// dieselben Daten (slides.json byte-gleich, auch die Version).
func TestSlideDocsEqualToOldPath(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.exec(`DELETE FROM app_settings WHERE key = $1`, settingFormsFallbackSlides)
	var ids []string
	dept := e.dept("D6Gl")
	infra := e.infra("D6Gl", dept, "")
	for _, s := range slideFixtures() {
		s.ID, s.InfraIDs, s.DepartmentIDs, s.ShiftPlanID = "", nil, nil, ""
		if s.Kind == slideKindVorgaenge || s.Kind == slideKindStatsFaults || s.Kind == slideKindTasks {
			s.InfraIDs, s.DepartmentIDs = []string{infra}, []string{dept} // Listen von Anlagen und Abteilungen
		}
		s.Title = "D6 " + s.Kind + " " + e.sfx
		if s.Kind == slideKindMilestones {
			e.must(e.pool.QueryRow(e.ctx, `INSERT INTO projects (name, description, infrastructure_id, milestone_board, created_by)
				VALUES ($1, '', $2::uuid, true, $3::uuid) RETURNING id::text`, "D6 Projekt "+e.sfx, infra, e.user("d6Pr", "admin", false)).Scan(&s.ProjectID))
			project := s.ProjectID
			t.Cleanup(func() { e.exec(`DELETE FROM projects WHERE id = $1::uuid`, project) })
		}
		if s.Kind == slideKindImage {
			s.Image = slidePNG(t)
		}
		if s.Kind == slideKindWebsite {
			s.URL = "https://example.com/d6"
		}
		s.SaverKeep = true
		e.must(h.saveTerminalSlide(e.ctx, &s))
		if s.DocumentID == "" {
			t.Fatalf("%s: kein Dokument zur Folie", s.Kind)
		}
		ids = append(ids, s.ID)
		id := s.ID
		t.Cleanup(func() { e.must(h.deleteTerminalSlide(e.ctx, id)) })
	}
	v, err := h.terminalViewer(e.ctx, e.user("d6Term", "terminal", true))
	e.must(err)
	e.warm()
	// zweiter Betrachter: Bildschirmschoner mit Abteilungsgrenze (freigegebene Folien, Listen von Anlagen und Abteilungen)
	e.exec(`UPDATE terminal_slides SET screensaver_release = true WHERE id = ANY($1::uuid[])`, ids)
	saver := slideViewer{UserID: e.user("d6GlSaver", saverRole, true), Role: saverRole, Saver: true, DeptLimit: []string{dept}}
	withDocs, doc := slideDocJSON(t, e, h, v)
	withDocsSaver, _ := slideDocJSON(t, e, h, saver)
	e.setting(settingFormsFallbackSlides, "1")
	t.Cleanup(func() { e.exec(`DELETE FROM app_settings WHERE key = $1`, settingFormsFallbackSlides) })
	old, _ := slideDocJSON(t, e, h, v)
	oldSaver, _ := slideDocJSON(t, e, h, saver)
	if withDocs != old {
		t.Fatalf("slides.json weicht ab:\n neu %s\n alt %s", withDocs, old)
	}
	if withDocsSaver != oldSaver {
		t.Fatalf("slides.json des Schoners mit Abteilungsgrenze weicht ab:\n neu %s\n alt %s", withDocsSaver, oldSaver)
	}
	shown := 0
	for _, id := range ids {
		if strings.Contains(withDocsSaver, id) {
			shown++
		}
	}
	if shown == 0 {
		t.Error("Schoner mit Abteilungsgrenze zeigt keine Folie – Vergleich nicht aussagekräftig")
	}
	n := 0
	for _, s := range doc.Slides {
		for _, id := range ids {
			if s.ID == id {
				n++
			}
		}
	}
	if n < 10 {
		t.Errorf("nur %d von %d Folien im JSON (Rest ohne erlaubte Daten) – Vergleich wenig aussagekräftig", n, len(ids))
	}
}

// Änderung im Infobildschirm = neue freigegebene Revision; keine Änderung = keine neue Revision; Löschen nimmt das Dokument mit.
func TestSlideDocFollowsSlide(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	s := terminalSlide{Kind: slideKindText, Title: "D6 Text " + e.sfx, Body: "eins", DurationSeconds: 10, Active: true}
	e.must(h.saveTerminalSlide(e.ctx, &s))
	revs := func() int {
		return mustInt(e, `SELECT count(*) FROM document_revisions r JOIN terminal_slides t ON t.document_id = r.document_id WHERE t.id = '`+s.ID+`'`)
	}
	if revs() != 1 {
		t.Fatalf("%d Revisionen nach dem Anlegen", revs())
	}
	again, err := h.getTerminalSlide(e.ctx, s.ID)
	e.must(err)
	again.DurationSeconds = 25 // Dauer gehört zur Liste, nicht zum Dokument
	e.must(h.saveTerminalSlide(e.ctx, &again))
	if revs() != 1 {
		t.Fatalf("Dauer änderte das Dokument: %d Revisionen", revs())
	}
	again.Body = "zwei"
	e.must(h.saveTerminalSlide(e.ctx, &again))
	if revs() != 2 {
		t.Fatalf("%d Revisionen nach der Änderung, want 2", revs())
	}
	if mustInt(e, `SELECT count(*) FROM document_revisions r JOIN terminal_slides t ON t.document_id = r.document_id
		WHERE t.id = '`+s.ID+`' AND r.state = 'released'`) != 1 {
		t.Fatal("es muss genau eine freigegebene Revision geben")
	}
	docID := again.DocumentID
	if docID == "" {
		cur, _ := h.getTerminalSlide(e.ctx, s.ID)
		docID = cur.DocumentID
	}
	e.must(h.deleteTerminalSlide(e.ctx, s.ID))
	if mustInt(e, `SELECT count(*) FROM documents WHERE id = '`+docID+`'`) != 0 {
		t.Fatal("das Dokument der gelöschten Folie ist noch da")
	}
	// Andere Dokumente lassen sich weiter nicht samt freigegebener Revision löschen (Sperre aus Migration 415 greift nur für Folien).
	e.must(document.EnsureProtocolDocuments(e.ctx, h.docStore(), time.Now()))
	var other string
	if err := h.db.QueryRow(e.ctx, `SELECT d.id::text FROM documents d WHERE d.kind <> 'slide' AND d.kind NOT LIKE 'label.%' AND EXISTS
		(SELECT 1 FROM document_revisions r WHERE r.document_id = d.id AND r.state = 'released') LIMIT 1`).Scan(&other); err != nil {
		t.Skip("kein anderes Dokument mit freigegebener Revision")
	}
	tx, err := h.db.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // der Versuch wird immer zurückgerollt
	if _, err := tx.Exec(e.ctx, `DELETE FROM documents WHERE id = $1::uuid`, other); err == nil {
		t.Error("ein Dokument mit freigegebener Revision ließ sich ohne Folien-Löschung entfernen")
	}
}

// publishFree gibt eine neue Revision einer frei gestalteten Folie frei (so, wie es der Designer nach der Freigabe tut).
func publishFree(t *testing.T, e *atEnv, h *Handler, docID, text string) {
	t.Helper()
	tx, err := h.db.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
	if _, err := h.docStore().PublishSlide(e.ctx, tx, docID, "", document.SlideFreeDefinition(text), "Test"); err != nil {
		t.Fatal(err)
	}
	e.must(tx.Commit(e.ctx))
}

// Eine frei gestaltete Folie erscheint erst mit freigegebener Revision, trägt keine Betriebsdaten und fällt im Rückfall weg.
func TestSlideDocFree(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.exec(`DELETE FROM app_settings WHERE key = $1`, settingFormsFallbackSlides)
	s := terminalSlide{Kind: slideKindDokument, Title: "D6 Frei " + e.sfx, DurationSeconds: 10, Active: true, SaverKeep: true}
	e.must(h.saveTerminalSlide(e.ctx, &s))
	t.Cleanup(func() { e.must(h.deleteTerminalSlide(e.ctx, s.ID)) })
	v, err := h.terminalViewer(e.ctx, e.user("d6Term2", "terminal", true))
	e.must(err)
	if js, _ := slideDocJSON(t, e, h, v); strings.Contains(js, s.ID) {
		t.Fatal("neue eigene Folie läuft schon vor der Freigabe (Revision 1 ist leer)")
	}
	cur, err := h.getTerminalSlide(e.ctx, s.ID)
	e.must(err)
	publishFree(t, e, h, cur.DocumentID, "D6 Frei gestaltet")
	js, doc := slideDocJSON(t, e, h, v)
	var got *terminalSlideJSON
	for i := range doc.Slides {
		if doc.Slides[i].ID == s.ID {
			got = &doc.Slides[i]
		}
	}
	if got == nil || len(got.Doc) == 0 || !strings.Contains(string(got.Doc), "D6 Frei") {
		t.Fatalf("freie Folie fehlt oder ohne Inhalt: %s", js)
	}
	e.setting(settingFormsFallbackSlides, "1")
	t.Cleanup(func() { e.exec(`DELETE FROM app_settings WHERE key = $1`, settingFormsFallbackSlides) })
	if js, _ = slideDocJSON(t, e, h, v); strings.Contains(js, s.ID) {
		t.Error("freie Folie im Rückfall sichtbar")
	}
}

// Anzeigezeiten: Eine Folie mit nie passender Regel erscheint nicht, mit passender immer; ohne Rückfall.
func TestSlideDocShowRules(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.exec(`DELETE FROM app_settings WHERE key = $1`, settingFormsFallbackSlides)
	s := terminalSlide{Kind: slideKindText, Title: "D6 Zeit " + e.sfx, Body: "x", DurationSeconds: 10, Active: true}
	e.must(h.saveTerminalSlide(e.ctx, &s))
	t.Cleanup(func() { e.must(h.deleteTerminalSlide(e.ctx, s.ID)) })
	cur, err := h.getTerminalSlide(e.ctx, s.ID)
	e.must(err)
	v, err := h.terminalViewer(e.ctx, e.user("d6Term3", "terminal", true))
	e.must(err)
	has := func() bool { js, _ := slideDocJSON(t, e, h, v); return strings.Contains(js, s.ID) }
	if !has() {
		t.Fatal("Folie ohne Anzeigezeit fehlt")
	}
	other := (int(time.Now().Weekday())+3)%7 + 1 // ein anderer Wochentag als heute (1..7)
	if wd := int(time.Now().Weekday()); wd == 0 && other == 7 || wd == other {
		other = (other % 7) + 1
	}
	e.exec(`INSERT INTO doc_show_rules (document_id, weekdays) VALUES ($1::uuid, ARRAY[$2::int])`, cur.DocumentID, other)
	if has() {
		t.Fatal("Folie mit nicht passender Anzeigezeit erscheint")
	}
	e.exec(`INSERT INTO doc_show_rules (document_id, weekdays) VALUES ($1::uuid, '{1,2,3,4,5,6,7}')`, cur.DocumentID)
	if !has() {
		t.Fatal("Folie mit passender Anzeigezeit fehlt")
	}
}

// Sicherheit: Live-Objekte liefern nie mehr als die alte Folie. Der Bildschirmschoner (ohne Abteilungsgrenze, von außen)
// bekommt weder Datenfolien noch nicht freigegebene Folien – auch nicht über das Dokument; ein verfälschtes Dokument
// ändert die Art der Folie nicht.
func TestSlideDocSecurity(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.exec(`DELETE FROM app_settings WHERE key = $1`, settingFormsFallbackSlides)
	data := terminalSlide{Kind: slideKindVorgaenge, Title: "D6 Daten " + e.sfx, ShowFaults: true, ShowTickets: true, DurationSeconds: 10, Active: true, SaverKeep: true}
	e.must(h.saveTerminalSlide(e.ctx, &data))
	free := terminalSlide{Kind: slideKindDokument, Title: "D6 Frei2 " + e.sfx, DurationSeconds: 10, Active: true, SaverKeep: true}
	e.must(h.saveTerminalSlide(e.ctx, &free))
	for _, id := range []string{data.ID, free.ID} {
		id := id
		t.Cleanup(func() { e.must(h.deleteTerminalSlide(e.ctx, id)) })
	}
	e.exec(`UPDATE terminal_slides SET screensaver_release = true WHERE id = ANY($1::uuid[])`, []string{data.ID, free.ID})
	curFree, err := h.getTerminalSlide(e.ctx, free.ID)
	e.must(err)
	publishFree(t, e, h, curFree.DocumentID, "D6 Frei2 gestaltet")
	// Schoner von außen (keine Abteilungsgrenze): nur die Folie ohne Daten, nie die Datenfolie
	out := slideViewer{UserID: e.user("d6Saver", saverRole, true), Role: saverRole, Saver: true}
	js, _ := slideDocJSON(t, e, h, out)
	if strings.Contains(js, data.ID) {
		t.Fatal("Datenfolie im Schoner ohne Abteilungsgrenze")
	}
	if !strings.Contains(js, free.ID) {
		t.Fatal("freigegebene freie Folie fehlt im Schoner")
	}
	// nicht freigegeben: weg
	e.exec(`UPDATE terminal_slides SET screensaver_release = false WHERE id = $1::uuid`, free.ID)
	if js, _ = slideDocJSON(t, e, h, out); strings.Contains(js, free.ID) {
		t.Fatal("nicht freigegebene Folie im Schoner")
	}
	// Das Dokument sagt „Webseite“, die Folie ist eine Vorgänge-Folie: es zählt die Art der Folie
	cur, err := h.getTerminalSlide(e.ctx, data.ID)
	e.must(err)
	forged := document.SlideLiveDefinition(protocol.Live{Kind: slideKindWebsite, URL: "https://evil.example.com"})
	tamper, err := h.db.Begin(e.ctx)
	e.must(err)
	defer tamper.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
	_, err = h.docStore().PublishSlide(e.ctx, tamper, cur.DocumentID, "", forged, "verfälscht")
	e.must(err)
	e.must(tamper.Commit(e.ctx))
	tv, err := h.terminalViewer(e.ctx, e.user("d6Term4", "terminal", true))
	e.must(err)
	js, _ = slideDocJSON(t, e, h, tv)
	if strings.Contains(js, "evil.example.com") || strings.Contains(js, `"kind":"website"`) && strings.Contains(js, data.ID+`","kind":"website"`) {
		t.Fatal("ein verfälschtes Dokument änderte die Art der Folie")
	}
}

// Das Recht „Folien gestalten“ (forms.slides) gilt nur überall; das alte Recht und forms.create allein
// reichen nicht, ein Verbot gilt vor der Erlaubnis.
func TestSlideRightsFormsCreate(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	old := e.user("d6Old", "viewer", false)
	e.grant(old, "terminal.slides.edit", "", true)
	create := e.user("d6Create", "viewer", false)
	e.grant(create, "forms.create", "", true)
	neu := e.user("d6New", "viewer", false)
	e.grant(neu, "forms.slides", "", true)
	deptOnly := e.user("d6Dept", "viewer", false)
	e.grant(deptOnly, "forms.slides", e.dept("D6Dept"), true)
	denied := e.user("d6Denied", "viewer", false)
	e.grant(denied, "forms.slides", "", false)
	e.grant(denied, "forms.create", "", true)
	e.warm()
	post := func(uid string) int {
		c, _ := srPost(e, h, uid, "", "/terminal-slides", url.Values{"kind": {"text"}, "title": {"d6x"}, "body": {"d6y"}, "duration": {"10"}})
		return c
	}
	for name, uid := range map[string]string{"altes Recht allein": old, "forms.create allein": create, "forms.slides nur in einer Abteilung": deptOnly, "mit Verbot": denied} {
		if c := post(uid); c != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", name, c)
		}
	}
	if c := post(neu); c >= 400 {
		t.Errorf("forms.slides überall: %d, want Erfolg", c)
	}
	ids, err := h.queryStrings(e.ctx, "SELECT id::text FROM terminal_slides WHERE title = 'd6x'")
	e.must(err)
	for _, id := range ids {
		e.must(h.deleteTerminalSlide(e.ctx, id))
	}
}

// Die Migration 416 übernimmt das alte Recht 1:1 als forms.slides (Erlaubnis, Verbot, Abteilungsebene),
// berührt andere Rechte nicht und ist wiederholbar.
func TestSlideRightsMigration416(t *testing.T) {
	e := newATEnv(t)
	sql, err := os.ReadFile("../../migrations/416_slide_rights.up.sql")
	e.must(err)
	dept := e.dept("D6Mig")
	mkRole := func(key, deptID string) string {
		r := e.id(`INSERT INTO roles (key, label, is_builtin, level) VALUES ($1, 'D6 Mig', false, 0) RETURNING id::text`, key+e.sfx)
		e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id)
			SELECT $1::uuid, id, NULLIF($2,'')::uuid FROM permissions WHERE key = 'terminal.slides.edit'`, r, deptID)
		t.Cleanup(func() {
			e.exec(`DELETE FROM role_permissions WHERE role_id = $1::uuid`, r)
			e.exec(`DELETE FROM roles WHERE id = $1::uuid`, r)
		})
		return r
	}
	roleAll, roleDept := mkRole("d6migall", ""), mkRole("d6migdep", dept)
	allow := e.user("d6MigA", "viewer", false)
	deny := e.user("d6MigD", "viewer", false)
	e.grant(allow, "terminal.slides.edit", dept, true)
	e.grant(deny, "terminal.slides.edit", "", false)
	e.grant(deny, "forms.create", "", true)
	for i := 0; i < 2; i++ { // zweimal hintereinander
		if _, err := e.pool.Exec(e.ctx, string(sql)); err != nil {
			t.Fatalf("Lauf %d: %v", i+1, err)
		}
	}
	for r, wantDept := range map[string]bool{roleAll: false, roleDept: true} {
		if n := mustInt(e, `SELECT count(*) FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id AND p.key = 'forms.slides'
			WHERE rp.role_id = $1::uuid AND (rp.department_id IS NOT NULL) = $2`, r, wantDept); n != 1 {
			t.Errorf("Rolle (Abteilung %v): %d Zeilen forms.slides, want 1", wantDept, n)
		}
	}
	if n := mustInt(e, `SELECT count(*) FROM user_permissions up JOIN permissions p ON p.id = up.permission_id AND p.key = 'forms.slides'
		WHERE up.user_id = $1::uuid AND up.granted AND up.department_id = $2::uuid`, allow, dept); n != 1 {
		t.Errorf("Erlaubnis mit Abteilung: %d, want 1", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM user_permissions up JOIN permissions p ON p.id = up.permission_id AND p.key = 'forms.slides'
		WHERE up.user_id = $1::uuid AND NOT up.granted AND up.department_id IS NULL`, deny); n != 1 {
		t.Errorf("Verbot: %d, want 1", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM user_permissions up JOIN permissions p ON p.id = up.permission_id AND p.key = 'forms.create'
		WHERE up.user_id IN ($1::uuid, $2::uuid)`, allow, deny); n != 1 {
		t.Errorf("forms.create unverändert: %d Zeilen, want 1", n)
	}
}

// Folien aus der Zeit vor D6 (ohne Dokument) bekommen beim Start eines; der Bildschirm zeigt sie unverändert.
func TestEnsureSlideDocuments(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.exec(`DELETE FROM app_settings WHERE key = $1`, settingFormsFallbackSlides)
	id := e.id(`INSERT INTO terminal_slides (position, kind, title, body, active, duration_seconds)
		VALUES ((SELECT COALESCE(MAX(position), 0) + 1 FROM terminal_slides), 'text', $1, 'alt', true, 12) RETURNING id::text`, "D6 Alt "+e.sfx)
	t.Cleanup(func() { e.must(h.deleteTerminalSlide(e.ctx, id)) })
	v, err := h.terminalViewer(e.ctx, e.user("d6Term5", "terminal", true))
	e.must(err)
	before, _ := slideDocJSON(t, e, h, v)
	e.must(h.EnsureSlideDocuments(e.ctx))
	e.must(h.EnsureSlideDocuments(e.ctx)) // wiederholbar
	if mustInt(e, `SELECT count(*) FROM terminal_slides WHERE id = $1::uuid AND document_id IS NOT NULL`, id) != 1 {
		t.Fatal("Folie ohne Dokument nach EnsureSlideDocuments")
	}
	if after, _ := slideDocJSON(t, e, h, v); after != before {
		t.Fatalf("Anzeige hat sich durch die Übernahme geändert:\n vorher %s\n nachher %s", before, after)
	}
}
