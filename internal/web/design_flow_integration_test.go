//go:build integration

// Designer-Umzug Paket 2 (0.82.462): Anlegen, Prüfen und Freigeben im Design-Arbeitsplatz.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "DesignFlow|DesignNew|DocDraftsWidgetLinks" ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/document"
)

func flowRouter(e *protoEnv) func(uid, method, target string, form url.Values) *httptest.ResponseRecorder {
	rt := chi.NewRouter()
	rt.Get("/design", e.h.DesignWorkplace)
	rt.Post("/documents", e.h.DocumentCreate)
	rt.Get("/documents/{id}", e.h.DocumentDetail)
	rt.Post("/documents/{id}/revisions/{rev}/submit", e.h.DocumentSubmit)
	rt.Post("/documents/{id}/revisions/{rev}/return", e.h.DocumentReturn)
	rt.Post("/documents/{id}/revisions/{rev}/release", e.h.DocumentRelease)
	rt.Post("/documents/{id}/revisions/{rev}/delete", e.h.DocumentDeleteRevision)
	rt.Post("/documents/{id}/delete", e.h.DocumentDelete)
	return func(uid, method, target string, form url.Values) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, e.req(uid, method, target, form))
		return w
	}
}

// flowCleanup räumt das vom Test angelegte Dokument samt freigegebenen Revisionen weg (die Revisionen folgen dem
// Dokument; einzeln nacheinander, weil ALTER TABLE nicht mit offenen Prüfungen in einer Transaktion geht).
func (e *protoEnv) flowCleanup(id string) {
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `ALTER TABLE document_revisions DISABLE TRIGGER USER`)
		_, _ = e.pool.Exec(bg, `ALTER TABLE documents DISABLE TRIGGER USER`)
		if _, err := e.pool.Exec(bg, `DELETE FROM documents WHERE id = $1::uuid`, id); err != nil {
			e.t.Log("aufräumen:", err)
		}
		_, _ = e.pool.Exec(bg, `ALTER TABLE documents ENABLE TRIGGER USER`)
		_, _ = e.pool.Exec(bg, `ALTER TABLE document_revisions ENABLE TRIGGER USER`)
	})
}

// flowDoc: Firmen-Arbeitsschein mit gültiger Gestaltung im Entwurf.
func (e *protoEnv) flowDoc(owner string) string {
	e.t.Helper()
	def, ok := document.StartDefinition(document.KindFormWork)
	if !ok {
		e.t.Fatal("keine mitgelieferte Fassung")
	}
	d := &document.Document{Kind: string(document.KindFormWork), Name: "Ablauf " + e.sfx, Scope: document.ScopeCompany, OwnerID: owner}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
	e.must(e.h.docStore().Create(e.ctx, tx, d, def, document.Actor{ID: owner, Name: "T"}))
	e.must(tx.Commit(e.ctx))
	e.flowCleanup(d.ID)
	return d.ID
}

func (e *protoEnv) revState(id string, rev int) string {
	e.t.Helper()
	return e.id(`SELECT COALESCE((SELECT state FROM document_revisions WHERE document_id = $1::uuid AND rev = $2), '')`, id, rev)
}

func (e *protoEnv) revFP(id string, rev int) string {
	e.t.Helper()
	return e.id(`SELECT COALESCE(fingerprint, '') FROM document_revisions WHERE document_id = $1::uuid AND rev = $2`, id, rev)
}

// flowBack: die Antwort ist 303 zurück in den Arbeitsplatz, mit msg oder err.
func flowBack(t *testing.T, step string, w *httptest.ResponseRecorder, id, key string) string {
	t.Helper()
	u, err := url.Parse(w.Header().Get("Location"))
	if err != nil || w.Code != http.StatusSeeOther || u.Path != "/design" || u.Host != "" || u.Query().Get("doc") != id ||
		u.Query().Get("art") != string(document.KindFormWork) || u.Query().Get(key) == "" {
		t.Errorf("%s: %d %s (erwartet /design mit %s=)", step, w.Code, w.Header().Get("Location"), key)
		return ""
	}
	return u.Query().Get(key)
}

func flowPerms() []string {
	return []string{"design.view", "design.edit", "forms.view", "forms.create", "forms.release"}
}

func TestDesignFlowRoundTrip(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	author := e.person("fla", "", flowPerms()...)
	second := e.person("flb", "", flowPerms()...)
	e.warm()
	id := e.flowDoc(author)
	do := flowRouter(e)
	base := "/documents/" + id + "/revisions/1/"
	step := func(name, uid, action string, form url.Values, state string) {
		t.Helper()
		form.Set("back", "design")
		flowBack(t, name, do(uid, "POST", base+action, form), id, "msg")
		if got := e.revState(id, 1); got != state {
			t.Fatalf("%s: Zustand %q, erwartet %q", name, got, state)
		}
	}
	step("einreichen", author, "submit", url.Values{}, document.StateReview)
	step("zurückgeben", second, "return", url.Values{"grund": {"Logo fehlt"}}, document.StateDraft)
	step("erneut einreichen", author, "submit", url.Values{}, document.StateReview)
	step("freigeben", second, "release", url.Values{"fp": {e.revFP(id, 1)}}, document.StateReleased)

	// Entwurf löschen (ab Revision 2)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
	_, err = e.h.docStore().NewRevision(e.ctx, tx, id, "Änderung", document.Actor{ID: author, Name: "T"})
	e.must(err)
	e.must(tx.Commit(e.ctx))
	flowBack(t, "löschen", do(author, "POST", "/documents/"+id+"/revisions/2/delete?back=design", url.Values{}), id, "msg")
	if got := e.revState(id, 2); got != "" {
		t.Errorf("Entwurf nicht gelöscht: %q", got)
	}
}

func TestDesignFlowRefusals(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	author := e.person("fra", "", flowPerms()...)
	second := e.person("frb", "", flowPerms()...)
	reader := e.person("frl", "", "design.view", "forms.view")
	e.warm()
	id := e.flowDoc(author)
	do := flowRouter(e)
	base := "/documents/" + id + "/revisions/1/"
	design := func(extra ...string) url.Values {
		v := url.Values{"back": {"design"}}
		for i := 0; i+1 < len(extra); i += 2 {
			v.Set(extra[i], extra[i+1])
		}
		return v
	}
	refused := func(name, uid, action string, form url.Values, state string) {
		t.Helper()
		flowBack(t, name, do(uid, "POST", base+action, form), id, "err")
		if got := e.revState(id, 1); got != state {
			t.Errorf("%s: Zustand %q, erwartet %q", name, got, state)
		}
	}
	refused("einreichen ohne Recht", reader, "submit", design(), document.StateDraft)
	flowBack(t, "einreichen", do(author, "POST", base+"submit", design()), id, "msg")
	fp := e.revFP(id, 1)
	refused("veralteter Stand", second, "release", design("fp", strings.Repeat("0", 64)), document.StateReview)
	refused("ohne Stand", second, "release", design(), document.StateReview)
	refused("eigene Freigabe", author, "release", design("fp", fp), document.StateReview)
	refused("ohne Grund", second, "return", design("grund", "  "), document.StateReview)
	refused("Freigeben ohne Recht", reader, "release", design("fp", fp), document.StateReview)
	refused("Zurückgeben ohne Recht", reader, "return", design("grund", "nein"), document.StateReview)
	refused("Löschen in Prüfung", author, "delete", design(), document.StateReview)

	// Jeder andere Wert von back: wie bisher, nie eine frei gewählte Adresse.
	for _, back := range []string{"https://boese.example", "//boese.example", "designx", ""} {
		w := do(second, "POST", base+"return", url.Values{"back": {back}, "grund": {" "}})
		if w.Code != http.StatusOK || w.Header().Get("Location") != "" {
			t.Errorf("Ablehnung back=%q: %d %s", back, w.Code, w.Header().Get("Location"))
		}
	}
	w := do(second, "POST", base+"return", url.Values{"back": {"https://boese.example"}, "grund": {"Nein"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/documents/"+id+"?ok=returned" {
		t.Errorf("fremdes back: %d %s", w.Code, w.Header().Get("Location"))
	}
}

func TestDesignNewDocument(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	a := e.id(`INSERT INTO departments (name) VALUES ('Neu A ' || $1) RETURNING id::text`, e.sfx)
	b := e.id(`INSERT INTO departments (name) VALUES ('Neu B ' || $1) RETURNING id::text`, e.sfx)
	author := e.person("fna", "", flowPerms()...)
	local := e.person("fnl", a, "design.view", "design.edit")
	e.grant(local, "forms.view", a, true)
	e.grant(local, "forms.create", a, true)
	e.warm()
	do := flowRouter(e)
	form := func(name, kind, scope, dept string) url.Values {
		return url.Values{"back": {"design"}, "name": {name}, "art": {kind}, "bereich": {scope}, "abteilung": {dept}}
	}
	docs := func(name string) int { return e.count(`SELECT count(*) FROM documents WHERE name = $1`, name) }

	name := "Schein neu " + e.sfx
	w := do(author, "POST", "/documents", form(name, string(document.KindFormWork), "company", ""))
	loc := w.Header().Get("Location")
	id := strings.TrimSuffix(strings.TrimPrefix(loc, "/design/d/"), "/edit")
	if w.Code != http.StatusSeeOther || !isUUIDString(id) || loc != "/design/d/"+id+"/edit" {
		t.Fatalf("anlegen: %d %s", w.Code, loc)
	}
	e.flowCleanup(id)

	for label, c := range map[string]struct {
		uid  string
		form url.Values
	}{
		"fremde Abteilung":  {local, form("Fremd "+e.sfx, string(document.KindFormWork), "department", b)},
		"ohne Abteilung":    {local, form("Ohne "+e.sfx, string(document.KindFormWork), "department", "")},
		"Firma ohne Recht":  {local, form("Firma "+e.sfx, string(document.KindFormWork), "company", "")},
		"ohne Name":         {author, form(" ", string(document.KindFormWork), "company", "")},
		"Etikett":           {author, form("Etikett "+e.sfx, string(document.KindLabelPart), "company", "")},
		"Folie":             {author, form("Folie "+e.sfx, string(document.KindSlide), "company", "")},
		"Firmenkopf":        {author, form("Kopf "+e.sfx, string(document.KindLetterheadPortrait), "company", "")},
		"Mail je Abteilung": {author, form("Mail "+e.sfx, string(document.KindMailGeneral), "department", a)},
	} {
		w := do(c.uid, "POST", "/documents", c.form)
		u, err := url.Parse(w.Header().Get("Location"))
		if err != nil || w.Code != http.StatusSeeOther || u.Path != "/design" || u.Host != "" || u.Query().Get("neu") != "1" || u.Query().Get("err") == "" {
			t.Errorf("%s: %d %s", label, w.Code, w.Header().Get("Location"))
		}
		if n := docs(c.form.Get("name")); n != 0 {
			t.Errorf("%s: %d Dokumente angelegt", label, n)
		}
	}
	// ohne back: wie bisher
	if w := do(local, "POST", "/documents", url.Values{"name": {"Alt " + e.sfx}, "art": {string(document.KindFormWork)}, "bereich": {"company"}}); w.Code != http.StatusForbidden {
		t.Errorf("ohne back: %d", w.Code)
	}
}

func TestDesignNewButton(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	author := e.person("fba", "", flowPerms()...)
	viewer := e.person("fbv", "", "design.view", "forms.view")
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = ANY($1::uuid[])`, []string{author, viewer})
	e.warm()
	do := flowRouter(e)
	page := func(uid, target string) string {
		t.Helper()
		w := do(uid, "GET", target, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %.200s", target, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	if body := page(author, "/design"); !strings.Contains(body, `href="/design?neu=1"`) || strings.Contains(body, `href="/documents#neu"`) {
		t.Error("„Neues Dokument“ führt nicht in den Arbeitsplatz")
	}
	if body := page(viewer, "/design"); strings.Contains(body, `href="/design?neu=1"`) || !strings.Contains(body, "Neues Dokument – ") {
		t.Error("ohne forms.create muss „Neues Dokument“ grau mit Grund sein")
	}
	body := page(author, "/design?neu=1")
	for _, want := range []string{`action="/documents"`, `name="back" value="design"`, `name="bereich"`, `name="abteilung"`,
		`<option value="` + string(document.KindFormWork) + `"`} {
		if !strings.Contains(body, want) {
			t.Errorf("Formular: %s fehlt", want)
		}
	}
	for _, not := range []document.Kind{document.KindLabelPart, document.KindSlide, document.KindLetterheadPortrait} {
		if strings.Contains(body, `<option value="`+string(not)+`"`) {
			t.Errorf("Art %s darf nicht zur Wahl stehen", not)
		}
	}
	if body := page(viewer, "/design?neu=1"); strings.Contains(body, `action="/documents"`) {
		t.Error("ohne Recht darf es kein Formular geben")
	}
}

func TestDesignFlowPanel(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	author := e.person("fpa", "", flowPerms()...)
	second := e.person("fpb", "", flowPerms()...)
	reader := e.person("fpl", "", "design.view", "forms.view")
	classic := e.person("fpk", "", flowPerms()...)
	noForms := e.person("fpn", "", "design.view", "design.edit")
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = ANY($1::uuid[])`, []string{author, second, reader, noForms})
	e.exec(`UPDATE users SET ui_frame = 'classic' WHERE id = $1::uuid`, classic)
	e.warm()
	id := e.flowDoc(author)
	do := flowRouter(e)
	page := func(uid string) string {
		t.Helper()
		w := do(uid, "GET", "/design?art="+string(document.KindFormWork)+"&doc="+id, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%d %.200s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	check := func(step, uid string, want, not []string) {
		t.Helper()
		body := page(uid)
		for _, s := range want {
			if !strings.Contains(body, s) {
				t.Errorf("%s: %q fehlt", step, s)
			}
		}
		for _, s := range not {
			if strings.Contains(body, s) {
				t.Errorf("%s: %q darf nicht da sein", step, s)
			}
		}
	}
	base := "/documents/" + id + "/revisions/"
	form := func(rev, action string) string { return `action="` + base + rev + "/" + action + `"` }
	band := func(rev, action string) string { return `action="` + base + rev + "/" + action + `?back=design"` }

	// author und second dürfen freigeben: Vier-Augen sperrt die Taste im Entwurf mit Grund
	check("Entwurf", author, []string{form("1", "submit"), band("1", "submit"), `name="back" value="design"`, "Zur Prüfung", base + "1/preview.pdf",
		`aria-label="Freigeben – `, "Freigeben geht hier nicht:", "Eine zweite Person mit dem Recht"}, []string{base + "1/delete", base + "1/release", base + "1/submit-release"})
	check("Entwurf ohne Recht", reader, []string{`aria-label="Zur Prüfung – `, "Formulare erstellen"}, []string{base + "1/submit"})
	check("klassisch", classic, nil, []string{base + "1/submit"})

	flowBack(t, "einreichen", do(author, "POST", base+"1/submit", url.Values{"back": {"design"}}), id, "msg")
	fp := e.revFP(id, 1)
	check("Prüfung", second, []string{form("1", "release"), `name="fp" value="` + fp + `"`, form("1", "return"), `name="grund"`,
		base + "1/preview.pdf", `data-ribbon-arg="dw-release"`, `data-ribbon-arg="dw-return"`, `data-pdh-confirm="Revision freigeben?`}, []string{base + "1/submit"})
	check("Vier-Augen", author, []string{"In Prüfung – du kannst diese Revision nicht freigeben.", "Eine zweite Person mit dem Recht", "Vier-Augen-Prinzip", `aria-label="Freigeben – `, form("1", "return")},
		[]string{form("1", "release"), `data-ribbon-arg="dw-release"`})
	check("Prüfung ohne Recht", reader, []string{`aria-label="Freigeben – `, `aria-label="Zurückgeben – `, "Formulare freigeben"},
		[]string{form("1", "release"), form("1", "return")})

	flowBack(t, "zurückgeben", do(second, "POST", base+"1/return", url.Values{"back": {"design"}, "grund": {"Logo fehlt ganz"}}), id, "msg")
	check("zurückgegeben", author, []string{"Logo fehlt ganz", form("1", "submit")}, nil)
	check("zurückgegeben ohne Formular-Leserecht", noForms, []string{"Formulare lesen und verwenden"}, []string{"Logo fehlt ganz"})

	flowBack(t, "einreichen", do(author, "POST", base+"1/submit", url.Values{"back": {"design"}}), id, "msg")
	flowBack(t, "freigeben", do(second, "POST", base+"1/release", url.Values{"back": {"design"}, "fp": {e.revFP(id, 1)}}), id, "msg")
	check("freigegeben", author, []string{"Revisionen"}, []string{base + "1/submit", `id="dw-flow"`})
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
	_, err = e.h.docStore().NewRevision(e.ctx, tx, id, "Änderung", document.Actor{ID: author, Name: "T"})
	e.must(err)
	e.must(tx.Commit(e.ctx))
	check("Revision 2", author, []string{form("2", "delete"), band("2", "delete"), `data-pdh-confirm="Diesen Entwurf wirklich löschen?"`,
		`data-ribbon-confirm="Diesen Entwurf wirklich löschen?"`, "Entwurf löschen"}, nil)
}

// Das Menüband der Zeichenfläche bekommt die Taste aus dem Stand des Dokuments.
func TestDesignFlowCanvasSubmit(t *testing.T) {
	e := newProtoEnv(t)
	author := e.person("fca", "", flowPerms()...)
	e.warm()
	id := e.flowDoc(author)
	has := func() bool {
		t.Helper()
		doc, err := e.h.docStore().Get(e.ctx, e.pool, id)
		e.must(err)
		b := &BaseData{Lang: "de", NewFrame: true}
		e.h.attachDesignEditFrame(e.req(author, "GET", "/design", nil), b, "design-doc", doc, designEditKindFor(document.Kind(doc.Kind), ""))
		if b.AreaFrame == nil {
			t.Fatal("kein Rahmen")
		}
		for _, g := range b.AreaFrame.Acts.Band {
			for _, it := range g.Items {
				if it.Key == "design-submit" {
					return true
				}
			}
		}
		return false
	}
	if !has() {
		t.Error("Entwurf: Taste fehlt")
	}
	e.exec(`UPDATE document_revisions SET state = 'review', fingerprint = repeat('a', 64) WHERE document_id = $1::uuid`, id)
	if has() {
		t.Error("in Prüfung: Taste zu viel")
	}
}

// Das Widget „Vorlagen in Arbeit“ führt im neuen Rahmen mit „Design: lesen“ in den Arbeitsplatz, sonst zum Dokument.
func TestDocDraftsWidgetLinksDesigner(t *testing.T) {
	e := newProtoEnv(t)
	dept := e.id(`INSERT INTO departments (name) VALUES ('Widget ' || $1) RETURNING id::text`, e.sfx)
	// Rechte nur in der eigenen Abteilung: so stehen fremde Entwürfe der geteilten Datenbank nicht im Widget.
	person := func(name string, design bool) string {
		uid := e.person(name, dept)
		e.grant(uid, "forms.view", dept, true)
		e.grant(uid, "forms.create", dept, true)
		if design {
			e.grant(uid, "design.view", dept, true)
		}
		return uid
	}
	neu, klassisch, ohne := person("fwn", true), person("fwk", true), person("fwo", false)
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = ANY($1::uuid[])`, []string{neu, ohne})
	e.exec(`UPDATE users SET ui_frame = 'classic' WHERE id = $1::uuid`, klassisch)
	e.warm()
	def, _ := document.StartDefinition(document.KindFormWork)
	d := &document.Document{Kind: string(document.KindFormWork), Name: "Widget " + e.sfx, Scope: document.ScopeDepartment, DepartmentID: dept, OwnerID: neu}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
	e.must(e.h.docStore().Create(e.ctx, tx, d, def, document.Actor{ID: neu, Name: "T"}))
	e.must(tx.Commit(e.ctx))
	e.flowCleanup(d.ID)
	link := func(uid string) string {
		t.Helper()
		ctx := e.req(uid, "GET", "/", nil).Context()
		out, err := loadListDocDrafts(e.h, ctx, uid, WidgetInstance{}, nil)
		e.must(err)
		items, _ := out.([]listItem)
		for _, it := range items {
			if strings.Contains(it.URL, d.ID) {
				return it.URL
			}
		}
		return ""
	}
	if got, want := link(neu), designLink(d.Kind, d.ID); got != want {
		t.Errorf("neuer Rahmen: %q, erwartet %q", got, want)
	}
	for name, uid := range map[string]string{"klassisch": klassisch, "ohne design.view": ohne} {
		if got := link(uid); got != "/documents/"+d.ID {
			t.Errorf("%s: %q", name, got)
		}
	}
}
