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
	return func(uid, method, target string, form url.Values) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, e.req(uid, method, target, form))
		return w
	}
}

// flowCleanup räumt das vom Test angelegte Dokument samt freigegebenen Revisionen weg.
func (e *protoEnv) flowCleanup(id string) {
	e.t.Cleanup(func() {
		bg := context.Background()
		tx, err := e.pool.Begin(bg)
		if err != nil {
			return
		}
		defer tx.Rollback(bg) //nolint:errcheck // nach Commit wirkungslos
		for _, q := range []string{
			`ALTER TABLE document_revisions DISABLE TRIGGER USER`,
			`ALTER TABLE documents DISABLE TRIGGER USER`,
		} {
			if _, err := tx.Exec(bg, q); err != nil {
				return
			}
		}
		for _, q := range []string{
			`DELETE FROM document_revisions WHERE document_id = $1::uuid`,
			`DELETE FROM documents WHERE id = $1::uuid`,
		} {
			if _, err := tx.Exec(bg, q, id); err != nil {
				return
			}
		}
		for _, q := range []string{
			`ALTER TABLE document_revisions ENABLE TRIGGER USER`,
			`ALTER TABLE documents ENABLE TRIGGER USER`,
		} {
			if _, err := tx.Exec(bg, q); err != nil {
				return
			}
		}
		_ = tx.Commit(bg)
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
