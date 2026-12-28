//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ShippedForm ./internal/web/
package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/modules/document"
	"pdh/pkg/testdb"

	"github.com/jackc/pgx/v5"
)

// shippedForm: eine unverändert mitgelieferte Ausfüllvorlage, in der Abteilung dep sichtbar.
func (e *atEnv) shippedForm(dep string) string {
	e.t.Helper()
	d := &document.Document{Kind: string(document.KindFormFill), Name: "Mitgeliefert " + e.sfx, Scope: document.ScopeDepartment, DepartmentID: dep}
	st := document.Store{DB: e.pool}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	//nolint:errcheck // nach Commit wirkungslos
	defer tx.Rollback(e.ctx)
	e.must(st.CreateReleased(e.ctx, tx, d, document.DefaultFillDefinition(), document.ShippedNote, document.Actor{Name: "System"}, time.Now()))
	e.must(tx.Commit(e.ctx))
	e.t.Cleanup(func() {
		if err := testdb.Replica(e.ctx, e.pool, func(x pgx.Tx) error {
			for _, q := range []string{`DELETE FROM form_instances WHERE document_id = $1::uuid`, `UPDATE documents SET current_revision_id = NULL WHERE id = $1::uuid`,
				`DELETE FROM document_uses WHERE document_id = $1::uuid`, `DELETE FROM document_revisions WHERE document_id = $1::uuid`, `DELETE FROM documents WHERE id = $1::uuid`} {
				if _, err := x.Exec(e.ctx, q, d.ID); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			e.t.Log("aufräumen:", err)
		}
	})
	return d.ID
}

// editForm: jemand bearbeitet die Vorlage und gibt sie frei.
func (e *atEnv) editForm(id, uid string) {
	e.t.Helper()
	st, a := document.Store{DB: e.pool}, document.Actor{ID: uid, Name: "Test"}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	//nolint:errcheck // nach Commit wirkungslos
	defer tx.Rollback(e.ctx)
	r, err := st.NewRevision(e.ctx, tx, id, document.ShippedNote, a) // auch mit demselben Vermerk
	e.must(err)
	p, err := st.Submit(e.ctx, tx, r.ID, a)
	if err != nil || len(p) > 0 {
		e.t.Fatal(err, p)
	}
	e.must(st.Release(e.ctx, tx, r.ID, a, true, time.Now()))
	e.must(tx.Commit(e.ctx))
}

// Unverändert mitgeliefert: nirgends zum Ausfüllen. Nach der ersten eigenen Freigabe wie jedes Formular.
func TestShippedFormPageAndRules(t *testing.T) {
	e := newFDEnv(t)
	id := e.shippedForm(e.dept)
	check := func(want bool) {
		t.Helper()
		e.inRoot(func() {
			rec := e.do(e.user, http.MethodGet, "/forms", nil, "")
			if rec.Code != 200 || !strings.Contains(rec.Body.String(), e.docID) {
				t.Fatalf("Liste: %d", rec.Code)
			}
			if got := strings.Contains(rec.Body.String(), id); got != want {
				t.Errorf("Liste: angeboten %v, erwartet %v", got, want)
			}
			if rec := e.do(e.user, http.MethodGet, "/forms/"+id+"/new", nil, ""); (rec.Code != http.StatusNotFound) != want {
				t.Errorf("direkter Aufruf: %d", rec.Code)
			}
			if rec := e.form(e.user, "/forms/"+id+"/start", url.Values{}); (rec.Code == http.StatusSeeOther) != want {
				t.Errorf("Ausfüllen: %d", rec.Code)
			}
		})
		req := withUser(httptest.NewRequest(http.MethodGet, "/", nil), &users.User{ID: e.user, Role: users.Role("viewer")})
		got := false
		for _, o := range e.h.formRuleDocs(req, "") {
			got = got || o.ID == id
		}
		if got != want {
			t.Errorf("Regelauswahl: %v, erwartet %v", got, want)
		}
	}
	check(false)
	e.editForm(id, e.adm)
	check(true)
}

func TestShippedFormApp(t *testing.T) {
	e := newAFEnv(t)
	id := e.shippedForm(e.dept)
	check := func(rev int, want bool) {
		t.Helper()
		code, m := e.send(e.user, "GET", "/api/app/v1/forms", nil, "", "")
		if code != 200 {
			t.Fatalf("Liste: %d %v", code, m)
		}
		got := false
		for _, x := range m["forms"].([]any) {
			got = got || x.(map[string]any)["id"] == id
		}
		if got != want {
			t.Errorf("Liste: angeboten %v, erwartet %v", got, want)
		}
		if code, m = e.put(e.user, e.uuid(), map[string]any{"document_id": id, "revision": rev, "version": 0, "answers": map[string]any{}}); (code == 200) != want {
			t.Errorf("Anlegen: %d %v", code, m)
		}
	}
	check(1, false)
	e.editForm(id, e.adm)
	check(2, true)
}

func TestShippedFormTerminal(t *testing.T) {
	f := newTFEnv(t)
	f.enable(true)
	id := f.e.shippedForm(f.dept)
	f.pdhEnv.card(f.person)
	list := func() tfReply {
		t.Helper()
		code, rep, body := f.get("/terminal/assistent/formular/liste")
		if code != 200 || !rep.has(f.doc) {
			t.Fatalf("Liste: %d %s", code, body)
		}
		return rep
	}
	if list().has(id) {
		t.Error("Terminal bietet die unveränderte Vorlage an")
	}
	if code, rep, body := f.post("/terminal/formular/start", url.Values{"doc": {id}, "tw_person": {f.personName}}, nil, f.devCookie); code < 400 || rep.ID != "" {
		t.Errorf("Start: %d %s", code, body)
	}
	f.e.editForm(id, f.person)
	if !list().has(id) {
		t.Error("bearbeitete Vorlage fehlt am Terminal")
	}
}
