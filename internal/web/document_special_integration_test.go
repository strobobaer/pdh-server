//go:build integration

// D7: Editor, Vorschau und Auflösung der Dokumente „Schichtplan“ und „Mail“, Rückfallschalter, Firmenkopf-Master.
package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"pdh/internal/modules/document"
)

func TestDocumentSpecialIntegration(t *testing.T) {
	e := newProtoEnv(t)
	editor := e.person("sedit", "", permFormsView, permFormsCreate, permFormsPrint)
	e.warm()
	e.h.StartDocuments(e.ctx)
	e.h.StartDocuments(e.ctx) // wiederholbar
	e.must(os.Chdir(e.cwd + "/../.."))
	router := docRouter(e)
	do := func(method, path string, form url.Values) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, e.req(editor, method, path, form))
		return rec
	}
	store := e.h.docStore()

	// 1. ohne Änderung gilt genau die mitgelieferte Fassung
	if tpl, a3 := e.h.shiftTemplateFor(e.ctx); tpl != shiftDocTemplateDefault || a3 {
		t.Errorf("Schichtplan-Vorlage weicht ab: %+v %v", tpl, a3)
	}
	if got := e.h.mailSpecFor(e.ctx, document.KindMailProtocol); got.Subject != document.DefaultMailProtocol().Subject ||
		strings.Join(got.Paragraphs, "|") != strings.Join(document.DefaultMailProtocol().Paragraphs, "|") || !got.Footer || !got.Sender {
		t.Errorf("Protokoll-Mail weicht ab: %+v", got)
	}
	if got := e.h.mailSpecFor(e.ctx, document.KindMailGeneral); !got.Footer || !got.Sender {
		t.Errorf("Mail allgemein weicht ab: %+v", got)
	}

	// 2. Editor, Speichern und Vorschau am Abteilungsdokument
	dep := e.dept("D7s ")
	mk := func(kind document.Kind) *document.Document {
		def, _ := document.DefaultDefinition(kind)
		doc := &document.Document{Kind: string(kind), Name: string(kind) + " " + e.sfx, Scope: document.ScopeDepartment, DepartmentID: dep, OwnerID: editor}
		tx, err := e.h.db.Begin(e.ctx)
		e.must(err)
		e.must(store.Create(e.ctx, tx, doc, def, document.Actor{ID: editor, Name: "Editor"}))
		e.must(tx.Commit(e.ctx))
		return doc
	}
	edited := func(page string) string {
		i := strings.Index(page, `name="edited" value="`)
		if i < 0 {
			return ""
		}
		rest := page[i+len(`name="edited" value="`):]
		return html.UnescapeString(rest[:strings.Index(rest, `"`)]) // die Vorlage maskiert „+“ der Zeitzone
	}
	shift := mk(document.KindScheduleShift)
	sp := "/documents/" + shift.ID + "/revisions/1/edit"
	for _, frame := range []string{"classic", "new"} {
		e.exec(`UPDATE users SET ui_frame = $2 WHERE id = $1::uuid`, editor, frame)
		rec := do("GET", sp, nil)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `name="titel"`) {
			t.Fatalf("%s Schichtplan-Editor: %d", frame, rec.Code)
		}
	}
	page := do("GET", sp, nil).Body.String()
	form := url.Values{"edited": {edited(page)}, "notiz": {"A3 ohne Urlaub"}, "format": {"a3"}, "titel": {"Dienstplan"},
		"logo": {"1"}, "firma": {"1"}, "seiten": {"1"}, "legende_under": {"1"}}
	if rec := do("POST", sp, form); rec.Code != http.StatusSeeOther {
		t.Fatalf("Schichtplan speichern: %d %.300s", rec.Code, rec.Body.String())
	}
	rev, err := store.Revision(e.ctx, e.h.db, shift.ID, 1)
	e.must(err)
	if rev.Def.Plan == nil || rev.Def.Plan.Title != "Dienstplan" || rev.Def.Format.Size != "A3" || len(rev.Def.Plan.Legend) != 1 || rev.Def.Plan.Stand {
		t.Errorf("Plan nicht übernommen: %+v %+v", rev.Def.Plan, rev.Def.Format)
	}
	if rec := do("POST", sp, form); rec.Code == http.StatusSeeOther {
		t.Error("veralteter Stand wurde gespeichert")
	}
	if rec := do("GET", "/documents/"+shift.ID+"/revisions/1/preview.pdf", nil); rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), "%PDF") {
		t.Errorf("Vorschau Schichtplan: %d %.200s", rec.Code, rec.Body.String())
	}

	mail := mk(document.KindMailProtocol)
	mp := "/documents/" + mail.ID + "/revisions/1/edit"
	mpage := do("GET", mp, nil)
	if mpage.Code != 200 || !strings.Contains(mpage.Body.String(), `name="betreff"`) {
		t.Fatalf("Mail-Editor: %d", mpage.Code)
	}
	mform := url.Values{"edited": {edited(mpage.Body.String())}, "betreff": {"{Art} {Nummer}"}, "text": {"Hallo\n{Firma} <b>{Titel}</b>"}, "fusszeile": {"1"}}
	if rec := do("POST", mp, mform); rec.Code != http.StatusSeeOther {
		t.Fatalf("Mail speichern: %d %.300s", rec.Code, rec.Body.String())
	}
	mrev, err := store.Revision(e.ctx, e.h.db, mail.ID, 1)
	e.must(err)
	if mrev.Def.Mail == nil || len(mrev.Def.Mail.Paragraphs) != 2 || mrev.Def.Mail.Sender || !mrev.Def.Mail.Footer {
		t.Errorf("Mail nicht übernommen: %+v", mrev.Def.Mail)
	}
	// Unbekannte Variable: das Speichern eines Entwurfs ist erlaubt, die Seite nennt den offenen Punkt, und
	// „Zur Prüfung einreichen“ lehnt den Entwurf hart ab (Revision bleibt Entwurf).
	bad := url.Values{"edited": {edited(do("GET", mp, nil).Body.String())}, "betreff": {"{Gibtsnicht}"}, "text": {"x"}}
	if rec := do("POST", mp, bad); rec.Code != http.StatusSeeOther {
		t.Fatalf("Entwurf mit offenem Punkt nicht gespeichert: %d", rec.Code)
	}
	if !strings.Contains(do("GET", mp, nil).Body.String(), "Gibtsnicht") {
		t.Error("unbekannte Variable bleibt unbemerkt")
	}
	sub := do("POST", "/documents/"+mail.ID+"/revisions/1/submit", url.Values{})
	if sub.Code == http.StatusSeeOther && strings.Contains(sub.Header().Get("Location"), "ok=submitted") {
		t.Errorf("Entwurf mit unbekannter Variable wurde zur Prüfung eingereicht: %s", sub.Header().Get("Location"))
	}
	if cur, err := store.Revision(e.ctx, e.h.db, mail.ID, 1); err != nil || cur.State != document.StateDraft {
		t.Errorf("Zustand nach abgelehntem Einreichen: %v %v", cur, err)
	}
	if rec := do("GET", "/documents/"+mail.ID+"/revisions/1/preview.pdf", nil); rec.Code != 200 && rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("Vorschau Mail: %d", rec.Code)
	}
	// K1: Schichtplan und Mails gibt es nur als Firmendokument – für eine Abteilung lehnt das PDH ab.
	for _, kind := range []document.Kind{document.KindScheduleShift, document.KindMailProtocol, document.KindMailGeneral} {
		rec := do("POST", "/documents", url.Values{"name": {"Abteilung " + string(kind)}, "art": {string(kind)}, "bereich": {document.ScopeDepartment}, "abteilung": {dep}})
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s für eine Abteilung: %d, erwartet 400", kind, rec.Code)
		}
	}

	// 3. Rückfallschalter: ohne Wirkung der Dokumente
	e.exec(`INSERT INTO app_settings (key, value) VALUES ($1, '1') ON CONFLICT (key) DO UPDATE SET value = '1'`, settingFormsFallbackSpecial)
	if def := e.h.specialDef(e.ctx, document.KindMailProtocol); def != nil {
		t.Error("Rückfall wirkt nicht")
	}
	e.exec(`DELETE FROM app_settings WHERE key = $1`, settingFormsFallbackSpecial)
	if def := e.h.specialDef(e.ctx, document.KindMailProtocol); def == nil {
		t.Error("ohne Rückfall fehlt die Definition")
	}

	// 4. Firmenkopf als Master am Protokoll-Dokument
	list, err := store.List(e.ctx, e.h.db, document.Filter{Kind: "protocol.maintenance", Scope: document.ScopeCompany})
	e.must(err)
	base, err := store.Revision(e.ctx, e.h.db, list[0].ID, list[0].CurrentRev)
	e.must(err)
	pdoc := &document.Document{Kind: "protocol.maintenance", Name: "Kopf " + e.sfx, Scope: document.ScopeDepartment, DepartmentID: dep, OwnerID: editor}
	tx, err := e.h.db.Begin(e.ctx)
	e.must(err)
	e.must(store.Create(e.ctx, tx, pdoc, base.Def, document.Actor{ID: editor, Name: "Editor"}))
	e.must(tx.Commit(e.ctx))
	pp := "/documents/" + pdoc.ID + "/revisions/1/edit"
	pform := url.Values{"teil": {"inhalt"}, "seite": {"0"}, "edited": {edited(do("GET", pp, nil).Body.String())}, "n": {"0"}, "aktion": {"master_firmenkopf"},
		"margin": {"15"}, "header_h": {"20"}, "footer_h": {"10"}}
	if rec := do("POST", pp, pform); rec.Code != http.StatusSeeOther {
		t.Fatalf("Firmenkopf-Master: %d %.300s", rec.Code, rec.Body.String())
	}
	if got, _ := store.Revision(e.ctx, e.h.db, pdoc.ID, 1); got == nil || got.Def.Pages[0].Master != document.MasterFirmenkopf {
		t.Errorf("Firmenkopf nicht gesetzt")
	}
}
