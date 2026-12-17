//go:build integration

// Editor und Vorschau der Dokument-Entwürfe (documents_edit.go, documents_preview.go).
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"pdh/internal/modules/document"
)

func TestDocumentEditorIntegration(t *testing.T) {
	e := newProtoEnv(t)
	editor := e.person("eedit", "", permFormsView, permFormsCreate, permFormsPrint)
	reader := e.person("eread", "", permFormsView)
	e.warm()
	e.h.StartDocuments(e.ctx)
	e.must(os.Chdir(e.cwd + "/../.."))
	router := docRouter(e)
	do := func(uid, method, path string, form url.Values) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, e.req(uid, method, path, form))
		return rec
	}
	store := e.h.docStore()
	list, err := store.List(e.ctx, e.h.db, document.Filter{Kind: "protocol.maintenance", Scope: document.ScopeCompany})
	e.must(err)
	base, err := store.Revision(e.ctx, e.h.db, list[0].ID, list[0].CurrentRev)
	e.must(err)
	dep := e.dept("EdT ")
	doc := &document.Document{Kind: "protocol.maintenance", Name: "Editor " + e.sfx, Scope: document.ScopeDepartment, DepartmentID: dep, OwnerID: editor}
	tx, err := e.h.db.Begin(e.ctx)
	e.must(err)
	e.must(store.Create(e.ctx, tx, doc, base.Def, document.Actor{ID: editor, Name: "Editor"}))
	e.must(tx.Commit(e.ctx))
	path := "/documents/" + doc.ID + "/revisions/1/edit"

	for _, frame := range []string{"classic", "new"} {
		e.exec(`UPDATE users SET ui_frame = $2 WHERE id = $1::uuid`, editor, frame)
		for _, teil := range []string{"kopf", "inhalt", "fuss"} {
			rec := do(editor, "GET", path+"?teil="+teil, nil)
			if rec.Code != 200 || !strings.Contains(rec.Body.String(), `name="e0_type"`) && teil == "inhalt" {
				t.Fatalf("%s %s: %d", frame, teil, rec.Code)
			}
		}
	}
	if rec := do(reader, "GET", path, nil); rec.Code != http.StatusForbidden {
		t.Errorf("Leser öffnete den Editor: %d", rec.Code)
	}
	// Seite lesen, Token merken
	page := do(editor, "GET", path+"?teil=inhalt", nil).Body.String()
	i := strings.Index(page, `name="edited" value="`)
	edited := ""
	if i >= 0 {
		rest := page[i+len(`name="edited" value="`):]
		edited = rest[:strings.Index(rest, `"`)]
	}
	rev, err := store.Revision(e.ctx, e.h.db, doc.ID, 1)
	e.must(err)
	n := len(rev.Def.Pages[0].Body)
	form := url.Values{"teil": {"inhalt"}, "edited": {edited}, "n": {itoa(n + 1)}, "notiz": {"Test"}, "kopf": {"iso"},
		"e0_type": {rev.Def.Pages[0].Body[0].Type}, "e0_text": {"Geändert"}, "e0_x": {"0"}, "e0_y": {"0"}, "e0_w": {"100"}, "e0_h": {"6"}}
	for k := 1; k < n; k++ { // übrige Zeilen unverändert lassen: ohne Art würden sie entfallen
		el := rev.Def.Pages[0].Body[k]
		p := "e" + itoa(k) + "_"
		form.Set(p+"type", el.Type)
		form.Set(p+"text", el.Text)
		form.Set(p+"field", el.Field)
		form.Set(p+"source", el.Source)
		form.Set(p+"x", fmtNum(el.X))
		form.Set(p+"y", fmtNum(el.Y))
		form.Set(p+"w", fmtNum(el.W))
		form.Set(p+"h", fmtNum(el.H))
	}
	form.Set("e"+itoa(n)+"_type", "text")
	form.Set("e"+itoa(n)+"_text", "Neu")
	form.Set("e"+itoa(n)+"_x", "0")
	form.Set("e"+itoa(n)+"_y", "200")
	form.Set("e"+itoa(n)+"_w", "50")
	form.Set("e"+itoa(n)+"_h", "5")
	if rec := do(editor, "POST", path, form); rec.Code != http.StatusSeeOther {
		t.Fatalf("speichern: %d %.300s", rec.Code, rec.Body.String())
	}
	got, err := store.Revision(e.ctx, e.h.db, doc.ID, 1)
	e.must(err)
	if len(got.Def.Pages[0].Body) != n+1 || got.Def.Pages[0].Body[0].Text != "Geändert" || got.Def.Header.Style != "iso" || got.ChangeNote != "Test" {
		t.Errorf("Entwurf nicht übernommen: %d Elemente, %q, %q", len(got.Def.Pages[0].Body), got.Def.Pages[0].Body[0].Text, got.Def.Header.Style)
	}
	// dieselbe, nun veraltete Eingabe wird abgelehnt
	if rec := do(editor, "POST", path, form); rec.Code == http.StatusSeeOther || !strings.Contains(rec.Body.String(), "inzwischen") {
		t.Errorf("veralteter Stand wurde gespeichert: %d", rec.Code)
	}
	// Vorschau
	if rec := do(editor, "GET", "/documents/"+doc.ID+"/revisions/1/preview.pdf", nil); rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), "%PDF") {
		t.Errorf("Vorschau: %d", rec.Code)
	}
	if rec := do(reader, "GET", "/documents/"+doc.ID+"/revisions/1/preview.pdf", nil); rec.Code != 200 && rec.Code != http.StatusForbidden {
		t.Errorf("Vorschau Leser: %d", rec.Code)
	}
	// ein ungültiger Zahlenwert wird abgewiesen
	bad := url.Values{"teil": {"inhalt"}, "n": {"1"}, "e0_type": {"text"}, "e0_x": {"abc"}}
	if rec := do(editor, "POST", path, bad); rec.Code == http.StatusSeeOther {
		t.Error("ungültige Zahl akzeptiert")
	}
}

func TestDocumentEditorPagesMastersIntegration(t *testing.T) {
	e := newProtoEnv(t)
	editor := e.person("pedit", "", permFormsView, permFormsCreate)
	e.warm()
	e.h.StartDocuments(e.ctx)
	e.must(os.Chdir(e.cwd + "/../.."))
	router := docRouter(e)
	do := func(method, path string, form url.Values) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, e.req(editor, method, path, form))
		return rec
	}
	store := e.h.docStore()
	list, err := store.List(e.ctx, e.h.db, document.Filter{Kind: "protocol.maintenance", Scope: document.ScopeCompany})
	e.must(err)
	base, err := store.Revision(e.ctx, e.h.db, list[0].ID, list[0].CurrentRev)
	e.must(err)
	doc := &document.Document{Kind: "protocol.maintenance", Name: "Seiten " + e.sfx, Scope: document.ScopeDepartment, DepartmentID: e.dept("PgT "), OwnerID: editor}
	tx, err := e.h.db.Begin(e.ctx)
	e.must(err)
	e.must(store.Create(e.ctx, tx, doc, base.Def, document.Actor{ID: editor, Name: "Editor"}))
	e.must(tx.Commit(e.ctx))
	path := "/documents/" + doc.ID + "/revisions/1/edit"
	post := func(extra url.Values) *httptest.ResponseRecorder {
		rev, err := store.Revision(e.ctx, e.h.db, doc.ID, 1)
		e.must(err)
		m := rev.Def.Masters[0]
		f := url.Values{"teil": {"inhalt"}, "seite": {"0"}, "n": {"0"}, "notiz": {"x"}, "master": {rev.Def.Pages[0].Master},
			"margin": {fmtNum(m.Margin)}, "header_h": {fmtNum(m.HeaderH)}, "footer_h": {fmtNum(m.FooterH)}}
		if rev.EditedAt != nil {
			f.Set("edited", rev.EditedAt.Format("2006-01-02T15:04:05.999999999Z07:00"))
		}
		// Inhalt unverändert lassen
		body := rev.Def.Pages[0].Body
		f.Set("n", itoa(len(body)))
		for k, el := range body {
			p := "e" + itoa(k) + "_"
			f.Set(p+"type", el.Type)
			f.Set(p+"text", el.Text)
			f.Set(p+"field", el.Field)
			f.Set(p+"source", el.Source)
			f.Set(p+"x", fmtNum(el.X))
			f.Set(p+"y", fmtNum(el.Y))
			f.Set(p+"w", fmtNum(el.W))
			f.Set(p+"h", fmtNum(el.H))
			f.Set(p+"cols", columnsText(el.Columns))
			f.Set(p+"when", el.When)
		}
		for k, v := range extra {
			f[k] = v
		}
		return do("POST", path, f)
	}
	if rec := post(url.Values{"aktion": {"seite_neu"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("Seitenart kopieren: %d %.300s", rec.Code, rec.Body.String())
	}
	if rec := post(url.Values{"aktion": {"master_neu"}, "seite": {"1"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("Master kopieren: %d %.300s", rec.Code, rec.Body.String())
	}
	got, _ := store.Revision(e.ctx, e.h.db, doc.ID, 1)
	if len(got.Def.Pages) != 2 || len(got.Def.Masters) != 2 || got.Def.Pages[0].Master == got.Def.Pages[1].Master {
		t.Fatalf("Seitenart oder Master fehlt: %d Seiten, %d Master", len(got.Def.Pages), len(got.Def.Masters))
	}
	if rec := do("GET", path+"?seite=1&teil=kopf", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "de-canvas") {
		t.Errorf("zweite Seitenart: %d", rec.Code)
	}
	// Spalten ändern: ungültige Zeile abgewiesen
	if rec := post(url.Values{"e0_cols": {"|Titel|10|L"}}); rec.Code == http.StatusSeeOther {
		t.Error("Spalte ohne Schlüssel akzeptiert")
	}
	if rec := post(url.Values{"aktion": {"seite_weg"}, "seite": {"1"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("Seitenart entfernen: %d", rec.Code)
	}
	if rec := post(url.Values{"aktion": {"seite_weg"}}); rec.Code == http.StatusSeeOther {
		t.Error("die letzte Seitenart wurde entfernt")
	}
	if rec := post(url.Values{"aktion": {"master_weg"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("Master entfernen: %d", rec.Code)
	}
	got, _ = store.Revision(e.ctx, e.h.db, doc.ID, 1)
	if len(got.Def.Pages) != 1 || len(got.Def.Masters) != 1 {
		t.Errorf("Rest: %d Seiten, %d Master", len(got.Def.Pages), len(got.Def.Masters))
	}
}

// W5: unzulässige Werte werden abgewiesen, ohne den Entwurf zu verändern.
func TestDocumentEditorLimitsIntegration(t *testing.T) {
	e := newProtoEnv(t)
	editor := e.person("ledit", "", permFormsView, permFormsCreate)
	e.warm()
	e.h.StartDocuments(e.ctx)
	e.must(os.Chdir(e.cwd + "/../.."))
	router := docRouter(e)
	store := e.h.docStore()
	list, err := store.List(e.ctx, e.h.db, document.Filter{Kind: "protocol.maintenance", Scope: document.ScopeCompany})
	e.must(err)
	base, err := store.Revision(e.ctx, e.h.db, list[0].ID, list[0].CurrentRev)
	e.must(err)
	doc := &document.Document{Kind: "protocol.maintenance", Name: "Grenzen " + e.sfx, Scope: document.ScopeDepartment, DepartmentID: e.dept("LmT "), OwnerID: editor}
	tx, err := e.h.db.Begin(e.ctx)
	e.must(err)
	e.must(store.Create(e.ctx, tx, doc, base.Def, document.Actor{ID: editor, Name: "Editor"}))
	e.must(tx.Commit(e.ctx))
	path := "/documents/" + doc.ID + "/revisions/1/edit"
	form := url.Values{"teil": {"inhalt"}, "seite": {"0"}, "n": {"1"}, "notiz": {"x"}, "master": {base.Def.Pages[0].Master},
		"margin": {"15"}, "header_h": {"20"}, "footer_h": {"12"}, "e0_type": {"text"}, "e0_x": {"5000"}, "e0_w": {"10"}, "e0_h": {"5"}}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, e.req(editor, "POST", path, form))
	if rec.Code == http.StatusSeeOther || !strings.Contains(rec.Body.String(), "1000") {
		t.Errorf("Wert über 1000 mm angenommen: %d", rec.Code)
	}
	got, _ := store.Revision(e.ctx, e.h.db, doc.ID, 1)
	if len(got.Def.Pages[0].Body) != len(base.Def.Pages[0].Body) {
		t.Error("der Entwurf wurde trotz Ablehnung verändert")
	}
	// Vorschau eines Entwurfs mit offenen Punkten: 422 statt eines PDF
	form.Set("e0_x", "0")
	form.Set("e0_type", "field")
	form.Set("e0_field", "gibt_es_nicht")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, e.req(editor, "POST", path, form))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, e.req(editor, "GET", "/documents/"+doc.ID+"/revisions/1/preview.pdf", nil))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("Vorschau mit offenen Punkten: %d", rec.Code)
	}
}
