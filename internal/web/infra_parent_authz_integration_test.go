//go:build integration

// Übergeordnetes Element in Hinzufügen, Stammdaten, Sammelanlegen und Kopieren: Recht
// infrastructure.edit am Element und am (neuen) Übergeordneten, je mit Abteilung – wie beim
// Verschieben (tree_move.go); keine Schleifen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestInfraParent ./internal/web/
package web

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
)

type infraParentEnv struct {
	*atEnv
	h      *Handler
	router chi.Router
}

func newInfraParentEnv(t *testing.T) *infraParentEnv {
	e := &infraParentEnv{atEnv: newATEnv(t)}
	e.h = &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim", infra: infrastructure.NewService(infrastructure.NewRepository(e.pool))}
	r := chi.NewRouter()
	r.Post("/infrastructure", e.h.InfraCreate)
	r.Post("/infrastructure/bulk", e.h.InfraBulkWeb)
	r.Post("/infrastructure/{id}/copy", e.h.InfraCopyWeb)
	r.Post("/infrastructure/{id}/edit", e.h.InfraUpdate)
	e.router = r
	// angelegte Elemente (Name mit Kennung des Laufs) wieder entfernen – Blätter zuerst
	t.Cleanup(func() {
		bg := context.Background()
		for i := 0; i < 10; i++ {
			tag, err := e.pool.Exec(bg, `DELETE FROM infrastructure i WHERE i.name LIKE '%' || $1 || '%'
				AND NOT EXISTS (SELECT 1 FROM infrastructure c WHERE c.parent_id = i.id)`, e.sfx)
			if err != nil || tag.RowsAffected() == 0 {
				return
			}
		}
	})
	return e
}

func (e *infraParentEnv) post(u *users.User, path string, form url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	req := withUser(httptest.NewRequest("POST", path, strings.NewReader(form.Encode())), u)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func (e *infraParentEnv) parentOf(id string) string {
	e.t.Helper()
	return e.id(`SELECT COALESCE(parent_id::text, '') FROM infrastructure WHERE id = $1::uuid`, id)
}

func (e *infraParentEnv) count(nameLike string) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM infrastructure WHERE name LIKE $1`, nameLike).Scan(&n))
	return n
}

// ok: Weiterleitung ohne Fehlermeldung
func redirectOK(rec *httptest.ResponseRecorder) bool {
	return rec.Code == 303 && !strings.Contains(rec.Header().Get("Location"), "err=")
}

func redirectErr(rec *httptest.ResponseRecorder) bool {
	return rec.Code == 303 && strings.Contains(rec.Header().Get("Location"), "err=")
}

func TestInfraParentDepartment(t *testing.T) {
	e := newInfraParentEnv(t)
	deptA, deptB := e.dept("IPA"), e.dept("IPB")
	a1 := e.infra("IPA1 ", deptA, "")
	aKid := e.infra("IPAKind ", "", a1)
	b1 := e.infra("IPB1 ", deptB, "")
	scoped := &users.User{ID: e.user("ipscope", "viewer", false), Role: "viewer"}
	e.grant(scoped.ID, "infrastructure.edit", deptA, true)
	admin := &users.User{ID: e.user("ipadm", "admin", false), Role: "admin"}
	e.warm()

	t.Run("hinzufügen", func(t *testing.T) {
		mk := func(name, parent string) *httptest.ResponseRecorder {
			return e.post(scoped, "/infrastructure", url.Values{"name": {name + e.sfx}, "type": {"plant"}, "parent_id": {parent}})
		}
		if rec := mk("IPNeuA ", a1); !redirectOK(rec) || e.count("IPNeuA %"+e.sfx) != 1 {
			t.Errorf("unter A: %d %s", rec.Code, rec.Header().Get("Location"))
		}
		if rec := mk("IPNeuB ", b1); !redirectErr(rec) || e.count("IPNeuB %"+e.sfx) != 0 {
			t.Errorf("unter B angelegt: %d %s", rec.Code, rec.Header().Get("Location"))
		}
		if rec := mk("IPNeuTop ", ""); !redirectErr(rec) || e.count("IPNeuTop %"+e.sfx) != 0 {
			t.Errorf("oberste Ebene mit Recht nur in A: %d %s", rec.Code, rec.Header().Get("Location"))
		}
	})

	t.Run("stammdaten", func(t *testing.T) {
		save := func(u *users.User, id, name, parent string, extra url.Values) *httptest.ResponseRecorder {
			f := url.Values{"name": {name + e.sfx}, "type": {"plant"}, "parent_id": {parent}}
			for k, v := range extra {
				f[k] = v
			}
			return e.post(u, "/infrastructure/"+id+"/edit", f)
		}
		if rec := save(scoped, aKid, "IPAKind ", b1, url.Values{"parent_from": {a1}}); !redirectErr(rec) || e.parentOf(aKid) != a1 {
			t.Errorf("nach B gehängt: %d %s, Eltern %s", rec.Code, rec.Header().Get("Location"), e.parentOf(aKid))
		}
		if rec := save(scoped, aKid, "IPAKind ", "", url.Values{"parent_from": {a1}}); !redirectErr(rec) || e.parentOf(aKid) != a1 {
			t.Errorf("auf oberste Ebene: %d", rec.Code)
		}
		if rec := save(scoped, b1, "IPB1 ", "", nil); rec.Code != 403 {
			t.Errorf("Element in B bearbeitet: %d", rec.Code)
		}
		if rec := save(scoped, aKid, "IPAKind ", a1, url.Values{"department_id": {deptB}}); !redirectErr(rec) {
			t.Errorf("Abteilung B zugeordnet: %d %s", rec.Code, rec.Header().Get("Location"))
		}
		if d := e.id(`SELECT COALESCE(department_id::text, '') FROM infrastructure WHERE id = $1::uuid`, aKid); d != "" {
			t.Errorf("Abteilung gespeichert: %s", d)
		}
		if rec := save(scoped, aKid, "IPAKind2 ", a1, nil); !redirectOK(rec) {
			t.Errorf("Name ändern unter gleichem Übergeordnetem: %d %s", rec.Code, rec.Header().Get("Location"))
		}
		// keine Schleife: weder sich selbst noch eine Unteranlage
		for _, p := range []string{a1, aKid} {
			if rec := save(admin, a1, "IPA1 ", p, url.Values{"parent_from": {""}}); !redirectErr(rec) || e.parentOf(a1) != "" {
				t.Errorf("Schleife über %s: %d, Eltern %s", p, rec.Code, e.parentOf(a1))
			}
		}
		// Verlauf bleibt
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = $1 AND field_name = 'Name'`, aKid).Scan(&n))
		if n == 0 {
			t.Error("Namensänderung nicht im Verlauf")
		}
		// Übergeordnet beim Laden (parent_from) veraltet: unverändert gelassen bleibt das jetzige,
		// geändert gibt „Inzwischen geändert“
		if rec := save(admin, aKid, "IPAKind2 ", b1, url.Values{"parent_from": {b1}}); !redirectOK(rec) || e.parentOf(aKid) != a1 {
			t.Errorf("veraltetes Übergeordnetes zurückgeholt: %d %s, Eltern %s", rec.Code, rec.Header().Get("Location"), e.parentOf(aKid))
		}
		if rec := save(admin, aKid, "IPAKind2 ", "", url.Values{"parent_from": {b1}}); !redirectErr(rec) || e.parentOf(aKid) != a1 {
			t.Errorf("Änderung trotz Verschiebung: %d %s, Eltern %s", rec.Code, rec.Header().Get("Location"), e.parentOf(aKid))
		} else if loc, _ := url.QueryUnescape(rec.Header().Get("Location")); !strings.Contains(loc, "Inzwischen geändert") {
			t.Errorf("Meldung: %s", loc)
		}
		if rec := save(admin, aKid, "IPAKind2 ", b1, url.Values{"parent_from": {a1}}); !redirectOK(rec) || e.parentOf(aKid) != b1 {
			t.Errorf("gewollte Änderung: %d %s, Eltern %s", rec.Code, rec.Header().Get("Location"), e.parentOf(aKid))
		}
		e.exec(`UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, aKid, a1)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = ANY($1::text[])`, []string{a1, aKid, b1})
	})

	t.Run("sammelanlegen", func(t *testing.T) {
		bulk := func(parent, prefix string) *httptest.ResponseRecorder {
			return e.post(scoped, "/infrastructure/bulk", url.Values{"parent_id": {parent}, "l1_type": {"plant"}, "l1_prefix": {prefix}, "l1_suffix": {e.sfx}})
		}
		if rec := bulk(b1, "IPSamB "); !redirectErr(rec) || e.count("IPSamB %") != 0 {
			t.Errorf("unter B: %d %s", rec.Code, rec.Header().Get("Location"))
		}
		if rec := bulk(a1, "IPSamA "); !redirectOK(rec) || e.count("IPSamA %"+e.sfx) != 1 {
			t.Errorf("unter A: %d %s (%d)", rec.Code, rec.Header().Get("Location"), e.count("IPSamA %"+e.sfx))
		}		// vorhandenes Element der Ebene 1 mit eigener Abteilung B: keine Ebene 2 darunter
		e.infra("IPAB ", deptB, a1)
		rec := e.post(scoped, "/infrastructure/bulk", url.Values{"parent_id": {a1}, "l1_type": {"plant"}, "l1_prefix": {"IPAB "}, "l1_suffix": {e.sfx},
			"l2_type": {"device"}, "l2_prefix": {"IPSub "}, "l2_suffix": {e.sfx}})
		if !redirectErr(rec) || e.count("IPSub %") != 0 {
			t.Errorf("Ebene 2 in Abteilung B angelegt: %d %s", rec.Code, rec.Header().Get("Location"))
		}
		// unter dem eben angelegten Element in A geht es
		rec = e.post(scoped, "/infrastructure/bulk", url.Values{"parent_id": {a1}, "l1_type": {"plant"}, "l1_prefix": {"IPSamA "}, "l1_suffix": {e.sfx},
			"l2_type": {"device"}, "l2_prefix": {"IPSubA "}, "l2_suffix": {e.sfx}})
		if !redirectOK(rec) || e.count("IPSubA %"+e.sfx) != 1 {
			t.Errorf("Ebene 2 unter A: %d %s", rec.Code, rec.Header().Get("Location"))
		}
	})

	t.Run("kopieren", func(t *testing.T) {
		cp := func(target, prefix string) *httptest.ResponseRecorder {
			return e.post(scoped, "/infrastructure/"+aKid+"/copy", url.Values{"target_id": {target}, "c_prefix": {prefix + e.sfx}})
		}
		if rec := cp(b1, "IPKopieB "); !redirectErr(rec) || e.count("IPKopieB %") != 0 {
			t.Errorf("nach B: %d %s", rec.Code, rec.Header().Get("Location"))
		}
		if rec := cp(a1, "IPKopieA "); !redirectOK(rec) || e.count("IPKopieA %"+e.sfx) != 1 {
			t.Errorf("nach A: %d %s", rec.Code, rec.Header().Get("Location"))
		}
		// Quelle ansehen reicht (Rolle viewer sieht alle Anlagen), bearbeitet wird nur am Ziel in B
		other := &users.User{ID: e.user("ipother", "viewer", false), Role: "viewer"}
		e.grant(other.ID, "infrastructure.edit", deptB, true)
		e.warm()
		if rec := e.post(other, "/infrastructure/"+aKid+"/copy", url.Values{"target_id": {b1}, "c_prefix": {"IPKopieX " + e.sfx}}); !redirectOK(rec) || e.count("IPKopieX %"+e.sfx) != 1 {
			t.Errorf("Kopie nach B mit Recht nur in B: %d %s", rec.Code, rec.Header().Get("Location"))
		}
		if rec := e.post(other, "/infrastructure/"+aKid+"/copy", url.Values{"target_id": {a1}, "c_prefix": {"IPKopieY " + e.sfx}}); !redirectErr(rec) || e.count("IPKopieY %") != 0 {
			t.Errorf("Kopie nach A ohne Recht dort: %d %s", rec.Code, rec.Header().Get("Location"))
		}
		// ohne eigene Abteilung erbt die Kopie vom Ziel
		if d := e.id(`SELECT COALESCE(department_id::text, '') FROM infrastructure WHERE name = $1`, "IPKopieX "+e.sfx); d != "" {
			t.Errorf("Kopie hat eigene Abteilung %s", d)
		}
		// Quelle mit eigener Abteilung A: die Kopie gehörte zu A – ohne Recht in A abgelehnt
		if rec := e.post(other, "/infrastructure/"+a1+"/copy", url.Values{"target_id": {b1}, "c_prefix": {"IPKopieZ " + e.sfx}}); !redirectErr(rec) || e.count("IPKopieZ %") != 0 {
			t.Errorf("Kopie in Abteilung A: %d %s", rec.Code, rec.Header().Get("Location"))
		}
		// mit Unteranlagen: eine Unteranlage mit eigener Abteilung A verhindert die Kopie
		b2 := e.infra("IPB2 ", deptB, "")
		e.infra("IPB2KindA ", deptA, b2)
		withKids := url.Values{"target_id": {b1}, "c_prefix": {"IPKopieK " + e.sfx}, "children": {"1"}}
		if rec := e.post(other, "/infrastructure/"+b2+"/copy", withKids); !redirectErr(rec) || e.count("IPKopieK %") != 0 {
			t.Errorf("Kopie mit Unteranlage in A: %d %s", rec.Code, rec.Header().Get("Location"))
		}
		// ohne Unteranlagen geht es; die Kopie bleibt in B
		if rec := e.post(other, "/infrastructure/"+b2+"/copy", url.Values{"target_id": {b1}, "c_prefix": {"IPKopieO " + e.sfx}}); !redirectOK(rec) {
			t.Errorf("Kopie ohne Unteranlagen: %d %s", rec.Code, rec.Header().Get("Location"))
		} else if d := e.id(`SELECT COALESCE(department_id::text, '') FROM infrastructure WHERE name = $1`, "IPKopieO "+e.sfx); d != deptB {
			t.Errorf("Abteilung der Kopie: %q, erwartet B", d)
		}
		// mit Recht überall geht auch die Kopie mit Unteranlagen, die Abteilungen bleiben
		if rec := e.post(admin, "/infrastructure/"+b2+"/copy", withKids); !redirectOK(rec) || e.count("IPKopieK %") != 1 {
			t.Errorf("Kopie mit Unteranlagen als admin: %d %s", rec.Code, rec.Header().Get("Location"))
		}
	})
}
