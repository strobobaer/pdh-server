//go:build integration

// Firmenvorlagen, Ableitungen, Ausnahmen und Vorrang (documents_inherit.go) gegen die Datenbank.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run DocumentInherit ./internal/web/
package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

func docInheritRouter(e *protoEnv) http.Handler {
	r := docRouter(e).(*chi.Mux)
	r.Post("/documents/{id}/derive", e.h.DocumentDerive)
	r.Post("/documents/{id}/publish", e.h.DocumentPublish)
	r.Post("/documents/{id}/default", e.h.DocumentDefault)
	r.Post("/documents/{id}/base-check", e.h.DocumentBaseCheck)
	r.Post("/documents/{id}/exceptions", e.h.DocumentExceptionRequest)
	r.Post("/documents/{id}/exceptions/{eid}/decide", e.h.DocumentExceptionDecide)
	r.Post("/documents/{id}/exceptions/{eid}/revoke", e.h.DocumentExceptionRevoke)
	return r
}

func TestDocumentInheritIntegration(t *testing.T) {
	e := newProtoEnv(t)
	admin := e.person("d3adm", "", permFormsView, permFormsCreate, permFormsRelease, permFormsAdmin)
	releaser := e.person("d3rel", "", permFormsView, permFormsRelease)
	dep := e.dept("D3 ")
	other := e.dept("D3x ")
	deptUser := e.person("d3dep", "", permFormsView)
	otherDept := e.person("d3oth", "", permFormsView)
	e.grant(otherDept, permFormsCreate, dep, true)
	e.grant(deptUser, permFormsCreate, dep, true)
	e.warm()
	e.h.StartDocuments(e.ctx)
	e.must(os.Chdir(e.cwd + "/../.."))
	router := docInheritRouter(e)
	do := func(uid, method, path string, form url.Values) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, e.req(uid, method, path, form))
		return rec
	}
	store := e.h.docStore()
	actor := document.Actor{ID: admin, Name: "Admin"}

	// Firmenvorlage mit gesperrtem Master, freigegeben
	def := document.FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))
	def.Locked = []string{document.LockMasters}
	base := &document.Document{Kind: "protocol.maintenance", Name: "Firma D3 " + e.sfx, Scope: document.ScopeCompany, OwnerID: admin}
	tx, err := e.h.db.Begin(e.ctx)
	e.must(err)
	e.must(store.Create(e.ctx, tx, base, def, actor))
	e.must(tx.Commit(e.ctx))
	r1, err := store.Revision(e.ctx, e.h.db, base.ID, 1)
	e.must(err)
	tx, err = e.h.db.Begin(e.ctx)
	e.must(err)
	if p, err := store.Submit(e.ctx, tx, r1.ID, actor); err != nil || len(p) > 0 {
		t.Fatalf("einreichen: %v %v", err, p)
	}
	e.must(store.Release(e.ctx, tx, r1.ID, document.Actor{ID: releaser, Name: "Rel"}, false, time.Now()))
	e.must(tx.Commit(e.ctx))

	// Ableiten: Abteilungsperson in der eigenen Abteilung ja, in einer fremden nein, ohne Namen nein
	rec := do(deptUser, "POST", "/documents/"+base.ID+"/derive", url.Values{"name": {"D3 Abt " + e.sfx}, "bereich": {"department"}, "abteilung": {dep}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("ableiten: %d %.300s", rec.Code, rec.Body.String())
	}
	derivedID := strings.TrimSuffix(strings.TrimPrefix(rec.Header().Get("Location"), "/documents/"), "?ok=derived")
	if rec := do(deptUser, "POST", "/documents/"+base.ID+"/derive", url.Values{"name": {"Fremd " + e.sfx}, "bereich": {"department"}, "abteilung": {other}}); rec.Code == http.StatusSeeOther {
		t.Error("Ableiten in einer fremden Abteilung wurde erlaubt")
	}
	if rec := do(deptUser, "POST", "/documents/"+base.ID+"/derive", url.Values{"name": {""}, "bereich": {"department"}, "abteilung": {dep}}); rec.Code == http.StatusSeeOther {
		t.Error("Ableiten ohne Namen wurde erlaubt")
	}
	dv, err := store.Get(e.ctx, e.h.db, derivedID)
	e.must(err)
	if dv.BaseID != base.ID || dv.Scope != document.ScopeDepartment || dv.DepartmentID != dep {
		t.Fatalf("Ableitung: %+v", dv)
	}

	// Detailseiten: Basis zeigt „Ableiten“, Ableitung zeigt die Sperren; beide Rahmen
	for _, frame := range []string{"classic", "new"} {
		e.exec(`UPDATE users SET ui_frame = $2 WHERE id = $1::uuid`, admin, frame)
		if rec := do(admin, "GET", "/documents/"+base.ID, nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "/derive") || !strings.Contains(rec.Body.String(), "/publish") {
			t.Errorf("%s: Firmenvorlage: %d (Ableiten/Veröffentlichen fehlt)", frame, rec.Code)
		}
		if rec := do(admin, "GET", "/documents/"+derivedID, nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Master") {
			t.Errorf("%s: Ableitung: %d (Sperre fehlt)", frame, rec.Code)
		}
		if rec := do(admin, "GET", "/documents?bereich=department", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), dv.Number) {
			t.Errorf("%s: Liste: %d", frame, rec.Code)
		}
		if rec := do(deptUser, "GET", "/documents/"+derivedID+"/revisions/1/edit", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "de-fixed") && !strings.Contains(rec.Body.String(), "ti-lock") {
			t.Errorf("%s: Editor der Ableitung: %d", frame, rec.Code)
		}
	}

	// Veröffentlichen nur mit dem Recht überall: die Abteilungsperson ändert nichts
	do(deptUser, "POST", "/documents/"+base.ID+"/publish", url.Values{"standard": {"1"}, "verbindlich": {"1"}})
	if b, err := store.Get(e.ctx, e.h.db, base.ID); err != nil || b.Binding || b.IsDefault {
		t.Fatalf("Abteilungsperson hat veröffentlicht: %+v %v", b, err)
	}

	// Ausnahme: beantragen darf die Abteilung, entscheiden nur der Administrator überall
	rec = do(deptUser, "POST", "/documents/"+derivedID+"/exceptions", url.Values{"teil": {document.LockMasters}, "grund": {"Sonderformat"}, "tage": {"7"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("Ausnahme beantragen: %d %.300s", rec.Code, rec.Body.String())
	}
	exc, err := store.Exceptions(e.ctx, e.h.db, derivedID)
	e.must(err)
	if len(exc) != 1 || exc[0].State != "requested" {
		t.Fatalf("Anträge: %+v", exc)
	}
	eid := exc[0].ID
	do(deptUser, "POST", "/documents/"+derivedID+"/exceptions/"+eid+"/decide", url.Values{"entscheidung": {"genehmigen"}})
	if x, _ := store.GetException(e.ctx, e.h.db, eid); x.State != "requested" {
		t.Fatalf("die Abteilung hat ihren eigenen Antrag genehmigt: %s", x.State)
	}
	// eine fremde Antragskennung unter einem anderen Dokument wird nicht angefasst
	if rec := do(admin, "POST", "/documents/"+base.ID+"/exceptions/"+eid+"/decide", url.Values{"entscheidung": {"genehmigen"}}); rec.Code != http.StatusNotFound {
		t.Errorf("Antrag unter falschem Dokument: %d", rec.Code)
	}
	if rec := do(admin, "POST", "/documents/"+derivedID+"/exceptions/"+eid+"/decide", url.Values{"entscheidung": {"genehmigen"}, "tage": {"5"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("genehmigen: %d %.300s", rec.Code, rec.Body.String())
	}
	li, err := store.LockInfo(e.ctx, e.h.db, derivedID)
	e.must(err)
	for _, k := range li.Locked {
		if k == document.LockMasters {
			t.Fatal("Master ist trotz genehmigter Ausnahme gesperrt")
		}
	}
	if rec := do(admin, "POST", "/documents/"+derivedID+"/exceptions/"+eid+"/revoke", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("zurücknehmen: %d", rec.Code)
	}
	li, err = store.LockInfo(e.ctx, e.h.db, derivedID)
	e.must(err)
	gesperrt := false
	for _, k := range li.Locked {
		gesperrt = gesperrt || k == document.LockMasters
	}
	if !gesperrt {
		t.Fatal("nach dem Zurücknehmen muss der Master wieder gesperrt sein")
	}

	// Vorrang: Standardvorlage der Abteilung wird für ein Protokoll dieser Abteilung gewählt, für andere nicht
	r1d, err := store.Revision(e.ctx, e.h.db, derivedID, 1)
	e.must(err)
	e.must(func() error {
		x, err := e.h.db.Begin(e.ctx)
		if err != nil {
			return err
		}
		defer x.Rollback(e.ctx)
		if p, err := store.Submit(e.ctx, x, r1d.ID, actor); err != nil || len(p) > 0 {
			return err
		}
		if err := store.Release(e.ctx, x, r1d.ID, document.Actor{ID: releaser, Name: "Rel"}, false, time.Now()); err != nil {
			return err
		}
		return x.Commit(e.ctx)
	}())
	// Die Abteilungsperson ist kein Formular-Administrator ihrer Abteilung: sie darf den Standard nicht setzen.
	do(deptUser, "POST", "/documents/"+derivedID+"/default", url.Values{"an": {"1"}})
	if d, err := store.Get(e.ctx, e.h.db, derivedID); err != nil || d.IsDefault {
		t.Fatalf("Abteilungsperson ohne forms.admin hat den Standard gesetzt: %+v %v", d, err)
	}
	if rec := do(admin, "POST", "/documents/"+derivedID+"/default", url.Values{"an": {"1"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("Standard setzen: %d %.300s", rec.Code, rec.Body.String())
	}
	got, _, err := store.EffectiveFor(e.ctx, e.h.db, document.KindProtocolMaintenance, document.Scope{DeptIDs: []string{dep}})
	e.must(err)
	if got.ID != derivedID {
		t.Errorf("Vorrang: Abteilung erwartet, bekommen %s", got.Number)
	}
	got, _, err = store.EffectiveFor(e.ctx, e.h.db, document.KindProtocolMaintenance, document.Scope{DeptIDs: []string{other}})
	e.must(err)
	if got.ID == derivedID {
		t.Error("Vorrang: Vorlage einer fremden Abteilung gewählt")
	}
	e.exec(`UPDATE documents SET is_default = false WHERE id = $1::uuid`, derivedID)

	// Persönliche Dokumente gehören der Person: andere sehen sie nicht und setzen keinen Standard.
	rec = do(deptUser, "POST", "/documents/"+base.ID+"/derive", url.Values{"name": {"D3 Pers " + e.sfx}, "bereich": {"personal"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("persönlich ableiten: %d %.300s", rec.Code, rec.Body.String())
	}
	pid := strings.TrimSuffix(strings.TrimPrefix(rec.Header().Get("Location"), "/documents/"), "?ok=derived")
	if pd, err := store.Get(e.ctx, e.h.db, pid); err != nil || pd.Scope != document.ScopePersonal || pd.Binding {
		t.Fatalf("persönliche Ableitung: %+v %v", pd, err)
	}
	if rec := do(deptUser, "GET", "/documents/"+pid, nil); rec.Code != 200 {
		t.Errorf("die Person sieht ihr eigenes Dokument nicht: %d", rec.Code)
	}
	if rec := do(otherDept, "GET", "/documents/"+pid, nil); rec.Code == 200 {
		t.Error("eine andere Person mit forms.create in derselben Abteilung sieht das persönliche Dokument")
	}
	do(otherDept, "POST", "/documents/"+pid+"/default", url.Values{"an": {"1"}})
	if pd, _ := store.Get(e.ctx, e.h.db, pid); pd.IsDefault {
		t.Error("eine andere Person hat den persönlichen Standard gesetzt")
	}

	// Manipuliertes Formular im Editor: gesperrte Kopfobjekte lassen sich nicht überschreiben.
	for _, teil := range []string{"kopf", "fuss"} {
		do(deptUser, "POST", "/documents/"+derivedID+"/revisions/1/edit", url.Values{
			"teil": {teil}, "seite": {"0"}, "n": {"1"}, "e0_type": {"text"}, "e0_text": {"HACK"},
			"e0_x": {"1"}, "e0_y": {"1"}, "e0_w": {"20"}, "e0_h": {"5"}, "e0_size": {"9"}, "lock_form": {"1"}, "lock_tok": {document.LockMasters},
		})
	}
	if rv, err := store.Revision(e.ctx, e.h.db, derivedID, 1); err != nil {
		t.Fatal(err)
	} else if raw, _ := json.Marshal(rv.Def); strings.Contains(string(raw), "HACK") || !slices.Contains(rv.Def.Locked, document.LockMasters) {
		t.Errorf("manipuliertes Formular ist durchgekommen: %.200s", raw)
	}
}
