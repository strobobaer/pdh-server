//go:build integration

// Anlagen im Bau beim Kopieren, Sammelanlegen, Verschieben und in den Stammdaten (Projektmodus B1,
// Aufgabe 6, Abnahmebedingungen aus der Prüfung von Aufgabe 5) – je am echten Handler.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestConstructionInfraCopyBulk|TestConstructionInfraMove' ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// b6Router: die echten Handler für Kopieren, Sammelanlegen, Verschieben und Stammdaten.
func b6Router(h *Handler) chi.Router {
	r := chi.NewRouter()
	r.Post("/infrastructure/bulk", h.InfraBulkWeb)
	r.Post("/infrastructure/{id}/copy", h.InfraCopyWeb)
	r.Post("/infrastructure/{id}/move", h.InfraMoveWeb)
	r.Post("/infrastructure/{id}/edit", h.InfraUpdate)
	return r
}

func b6Post(t *testing.T, router chi.Router, uid, role, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := withUser(httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode())), &users.User{ID: uid, Role: users.Role(role)})
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// b6CleanupCopies: vom Test angelegte Elemente (Kennung des Laufs im Namen, außer keep) wieder
// entfernen – Blätter zuerst.
func b6CleanupCopies(e *b5Env, keep ...string) {
	e.t.Cleanup(func() {
		bg := context.Background()
		for i := 0; i < 10; i++ {
			tag, err := e.pool.Exec(bg, `DELETE FROM infrastructure i WHERE i.name LIKE '%' || $1 || '%'
				AND i.id <> ALL($2::uuid[]) AND NOT EXISTS (SELECT 1 FROM infrastructure c WHERE c.parent_id = i.id)`, e.sfx, keep)
			if err != nil || tag.RowsAffected() == 0 {
				return
			}
		}
	})
}

func b6Count(e *b5Env, like string) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM infrastructure WHERE name LIKE $1`, like).Scan(&n))
	return n
}

// Kopieren und Sammelanlegen am echten Handler: Ein Nichtmitglied kopiert nicht AUS einem Teilbaum
// mit Anlage im Bau (auch nicht mit den Unteranlagen einer sichtbaren Anlage) und legt nichts unter
// oder in einer gesperrten Anlage an (target_id, parent_id).
func TestConstructionInfraCopyBulk(t *testing.T) {
	e := newB5Env(t)
	role := "b6c" + e.sfx
	x := e.user("b6cx", role, false) // Anlagen sehen und bearbeiten überall, kein Mitglied
	e.grant(x, "infrastructure.view", "", true)
	e.grant(x, "infrastructure.edit", "", true)
	m := e.user("b6cm", role, false) // dasselbe, Mitglied
	e.grant(m, "infrastructure.view", "", true)
	e.grant(m, "infrastructure.edit", "", true)
	s := e.user("b6cs", role, false) // Sonderrecht, kein Mitglied
	e.grant(s, "infrastructure.view", "", true)
	e.grant(s, "infrastructure.edit", "", true)
	e.grant(s, permConstruction, "", true)
	e.member(m)
	e.build()
	e.warm()
	ziel := e.infra("B6 Ziel ", "", "") // Ziel der Kopien außerhalb der Quelle
	b6CleanupCopies(e, e.halle, e.linie, e.presse, ziel)
	h := newB6Handler(e)
	router := b6Router(h)
	presseName := e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, e.presse)
	copies := func(prefix string) int { return b6Count(e, prefix+"%"+e.sfx) }
	pressCopies := func() int { return b6Count(e, presseName) - 1 }

	cp := func(uid, src, target, prefix string, children bool) *httptest.ResponseRecorder {
		f := url.Values{"target_id": {target}, "c_prefix": {prefix + e.sfx}}
		if children {
			f.Set("children", "1")
		}
		return b6Post(t, router, uid, role, "/infrastructure/"+src+"/copy", f)
	}
	// abgelehnt: Weiterleitung mit Meldung (wie die übrigen Fehler der Seite), nichts angelegt
	denied := func(rec *httptest.ResponseRecorder, text string) bool {
		loc, _ := url.QueryUnescape(rec.Header().Get("Location"))
		return rec.Code == http.StatusSeeOther && strings.Contains(loc, "err=") && strings.Contains(loc, text)
	}
	// Halle samt Unteranlagen (darin Linie im Bau): Nichtmitglied abgelehnt, nichts angelegt
	if rec := cp(x, e.halle, ziel, "B6KopieX ", true); !denied(rec, "im Bau") || copies("B6KopieX ") != 0 || pressCopies() != 0 {
		t.Errorf("Nichtmitglied kopiert Teilbaum mit Anlage im Bau: %d %s %s, %d Kopien", rec.Code, rec.Header().Get("Location"), rec.Body.String(), copies("B6KopieX "))
	}
	// die Anlage im Bau selbst bzw. ihre Unteranlage als Quelle (schon „Anlage ansehen“ fehlt: 403;
	// im Betrieb fängt ConstructionInfraMiddleware den Weg vorher mit der Hinweisseite ab)
	for _, src := range []string{e.linie, e.presse} {
		if rec := cp(x, src, ziel, "B6KopieL ", false); (rec.Code != http.StatusForbidden && !denied(rec, "im Bau")) || copies("B6KopieL ") != 0 {
			t.Errorf("Nichtmitglied kopiert %s: %d %s", src, rec.Code, rec.Header().Get("Location"))
		}
	}
	// Ziel im Bau (target_id)
	for _, target := range []string{e.linie, e.presse} {
		if rec := cp(x, e.halle, target, "B6KopieZ ", false); redirectOK(rec) || rec.Code == http.StatusOK || copies("B6KopieZ ") != 0 {
			t.Errorf("Nichtmitglied kopiert in %s: %d %s", target, rec.Code, rec.Header().Get("Location"))
		}
	}
	// Halle ohne Unteranlagen: erlaubt (nichts aus dem Bau)
	if rec := cp(x, e.halle, ziel, "B6KopieO ", false); !redirectOK(rec) || copies("B6KopieO ") != 1 {
		t.Errorf("Halle ohne Unteranlagen: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	// Mitglied ohne Sonderrecht: den Bau nicht als Kopie nach außen holen (wie Verschieben heraus) –
	// weder die Halle samt Bau noch die Linie bzw. Presse an ein Ziel außerhalb des Baus
	if rec := cp(m, e.halle, ziel, "B6KopieM ", true); !denied(rec, "Sonderrecht") || copies("B6KopieM ") != 0 || pressCopies() != 0 {
		t.Errorf("Mitglied kopiert den Bau nach außen: %d %s, Presse-Kopien %d", rec.Code, rec.Header().Get("Location"), pressCopies())
	}
	for _, src := range []string{e.linie, e.presse} {
		if rec := cp(m, src, ziel, "B6KopieA ", false); !denied(rec, "Sonderrecht") || copies("B6KopieA ") != 0 {
			t.Errorf("Mitglied kopiert %s nach außen: %d %s", src, rec.Code, rec.Header().Get("Location"))
		}
	}
	// im selben Bau: Mitglied kopiert die Presse unter die Linie
	if rec := cp(m, e.presse, e.linie, "B6KopieI ", false); !redirectOK(rec) || copies("B6KopieI ") != 1 {
		t.Errorf("Mitglied kopiert innerhalb des Baus: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	// Sonderrecht: auch nach außen
	if rec := cp(s, e.halle, ziel, "B6KopieS ", true); !redirectOK(rec) || copies("B6KopieS ") != 1 || pressCopies() != 1 {
		t.Errorf("Sonderrecht kopiert den Bau nach außen: %d %s, Presse-Kopien %d", rec.Code, rec.Header().Get("Location"), pressCopies())
	}

	// Sammelanlegen unter der Anlage im Bau (parent_id)
	bulk := func(uid, parent, prefix string) *httptest.ResponseRecorder {
		return b6Post(t, router, uid, role, "/infrastructure/bulk", url.Values{"parent_id": {parent}, "l1_type": {"plant"}, "l1_prefix": {prefix}, "l1_suffix": {e.sfx}})
	}
	for _, p := range []string{e.linie, e.presse} {
		if rec := bulk(x, p, "B6SamX "); redirectOK(rec) || rec.Code == http.StatusOK || copies("B6SamX ") != 0 {
			t.Errorf("Nichtmitglied legt unter %s an: %d %s", p, rec.Code, rec.Header().Get("Location"))
		}
	}
	if rec := bulk(m, e.presse, "B6SamM "); !redirectOK(rec) || copies("B6SamM ") != 1 {
		t.Errorf("Mitglied legt unter Presse an: %d %s", rec.Code, rec.Header().Get("Location"))
	}
}

// Verschieben (Ziehen, tree_move.go) und Übergeordnet in den Stammdaten am echten Handler:
// Nichtmitglieder hängen nichts unter eine Anlage im Bau und verschieben keine; in den Bau hinein
// dürfen Mitglieder des Ziel-Baus (Entscheidung des Anwenders 07.12.2026), aus dem Bau heraus und von
// Bau zu Bau nur mit dem Sonderrecht; die Ablehnung des Auslösers (verschachtelt) kommt mit seinem
// Text – beim Ziehen und in den Stammdaten.
func TestConstructionInfraMove(t *testing.T) {
	e := newB5Env(t)
	role := "b6m" + e.sfx
	x := e.user("b6mx", role, false) // Anlagen bearbeiten überall, kein Mitglied
	e.grant(x, "infrastructure.edit", "", true)
	m := e.user("b6mm", role, false) // dasselbe, Mitglied ohne Sonderrecht
	e.grant(m, "infrastructure.edit", "", true)
	s := e.user("b6ms", role, false) // Sonderrecht, kein Mitglied
	e.grant(s, "infrastructure.edit", "", true)
	e.grant(s, permConstruction, "", true)
	e.member(m)
	y := e.infra("B6 Y ", "", e.halle)            // außerhalb des Baus
	y2 := e.infra("B6 Y2 ", "", e.halle)          // außerhalb des Baus (Stammdaten)
	tool := e.infra("B6 Werkzeug ", "", e.presse) // im Bau unter Presse
	// zweites Projekt mit eigener Anlage im Bau (für den Auslöser)
	p2 := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "B6 Projekt2 "+e.sfx, e.creator)
	z := e.infra("B6 Z ", "", e.halle)
	ids := []string{y, y2, tool, z, e.presse, e.linie}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, z)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = ANY($1::text[])`, ids)
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, p2)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, p2)
	})
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, p2, z)
	e.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid)`, p2, m) // m ist in beiden Bauten
	e.build()
	e.warm()
	h := newB6Handler(e)
	router := b6Router(h)
	parentOf := func(id string) string {
		return e.id(`SELECT COALESCE(parent_id::text, '') FROM infrastructure WHERE id = $1::uuid`, id)
	}
	move := func(uid, id, parent, from string) *httptest.ResponseRecorder {
		return b6Post(t, router, uid, role, "/infrastructure/"+id+"/move", url.Values{"parent": {parent}, "from": {from}})
	}
	cases := []struct {
		name, uid, id, parent, from string
	}{
		{"Nichtmitglied hängt unter die Anlage im Bau", x, y, e.linie, e.halle},
		{"Nichtmitglied hängt unter die Unteranlage im Bau", x, y, e.presse, e.halle},
		{"Nichtmitglied zieht die Unteranlage heraus", x, e.presse, e.halle, e.linie},
		{"Nichtmitglied verschiebt die Anlage im Bau", x, e.linie, y, e.halle},
		{"Mitglied ohne Sonderrecht zieht aus dem Bau heraus", m, tool, e.halle, e.presse},
		{"Mitglied beider Bauten ohne Sonderrecht hängt von Bau zu Bau", m, tool, z, e.presse},
	}
	for _, c := range cases {
		before := parentOf(c.id)
		if rec := move(c.uid, c.id, c.parent, c.from); rec.Code != http.StatusForbidden || parentOf(c.id) != before {
			t.Errorf("%s: %d %s, Eltern %s", c.name, rec.Code, rec.Body.String(), parentOf(c.id))
		}
	}
	// in den Bau hinein: Mitglied des Ziel-Baus darf; danach wieder heraus nicht
	if rec := move(m, y, e.linie, e.halle); rec.Code != http.StatusOK || parentOf(y) != e.linie {
		t.Errorf("Mitglied hängt in den Bau hinein: %d %s", rec.Code, rec.Body.String())
	}
	if rec := move(m, y, e.halle, e.linie); rec.Code != http.StatusForbidden || parentOf(y) != e.linie {
		t.Errorf("Mitglied zieht die hineingehängte Anlage wieder heraus: %d %s", rec.Code, rec.Body.String())
	}
	if rec := move(s, y, e.halle, e.linie); rec.Code != http.StatusOK || parentOf(y) != e.halle {
		t.Errorf("Sonderrecht holt sie heraus: %d %s", rec.Code, rec.Body.String())
	}
	// innerhalb desselben Baus: Mitglied darf
	if rec := move(m, tool, e.linie, e.presse); rec.Code != http.StatusOK || parentOf(tool) != e.linie {
		t.Errorf("Mitglied innerhalb des Baus: %d %s", rec.Code, rec.Body.String())
	}
	// Sonderrecht: heraus und wieder hinein
	if rec := move(s, tool, e.halle, e.linie); rec.Code != http.StatusOK || parentOf(tool) != e.halle {
		t.Errorf("Sonderrecht heraus: %d %s", rec.Code, rec.Body.String())
	}
	if rec := move(s, tool, e.presse, e.halle); rec.Code != http.StatusOK || parentOf(tool) != e.presse {
		t.Errorf("Sonderrecht hinein: %d %s", rec.Code, rec.Body.String())
	}
	// verschachtelt (Anlage im Bau unter eine andere): Text des Auslösers, nichts geändert
	if rec := move(s, z, e.presse, e.halle); rec.Code != http.StatusConflict || parentOf(z) != e.halle ||
		!strings.Contains(rec.Body.String(), "Darüber oder darunter ist schon eine Anlage im Bau") {
		t.Errorf("verschachtelt: %d %s", rec.Code, rec.Body.String())
	}

	// Stammdaten (Übergeordnet ändern): dieselbe Regel
	save := func(uid, id, parent, from string) *httptest.ResponseRecorder {
		name := e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, id)
		return b6Post(t, router, uid, role, "/infrastructure/"+id+"/edit", url.Values{"name": {name}, "type": {"plant"}, "parent_id": {parent}, "parent_from": {from}})
	}
	if rec := save(m, tool, e.halle, e.presse); redirectOK(rec) || parentOf(tool) != e.presse {
		t.Errorf("Stammdaten: Mitglied zieht heraus: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if rec := save(m, y2, e.linie, e.halle); !redirectOK(rec) || parentOf(y2) != e.linie {
		t.Errorf("Stammdaten: Mitglied hängt hinein: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if rec := save(x, y, e.linie, e.halle); redirectOK(rec) || parentOf(y) != e.halle {
		t.Errorf("Stammdaten: Nichtmitglied hängt hinein: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if rec := save(m, tool, z, e.presse); redirectOK(rec) || parentOf(tool) != e.presse {
		t.Errorf("Stammdaten: Mitglied hängt von Bau zu Bau: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	// verschachtelt über die Stammdaten: Satz des Auslösers, nie der Wortlaut der Datenbank (K-a)
	if rec := save(s, z, e.presse, e.halle); redirectOK(rec) || parentOf(z) != e.halle {
		t.Errorf("Stammdaten: verschachtelt gespeichert: %d %s", rec.Code, rec.Header().Get("Location"))
	} else if loc, _ := url.QueryUnescape(rec.Header().Get("Location")); !strings.Contains(loc, "Darüber oder darunter ist schon eine Anlage im Bau") ||
		strings.Contains(loc, "SQLSTATE") || strings.Contains(loc, "ERROR") {
		t.Errorf("Stammdaten verschachtelt – Meldung: %s", loc)
	}
	if rec := save(x, y, e.presse, e.halle); redirectOK(rec) || parentOf(y) != e.halle {
		t.Errorf("Stammdaten: Nichtmitglied hängt unter Presse: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if rec := save(s, tool, e.halle, e.presse); !redirectOK(rec) || parentOf(tool) != e.halle {
		t.Errorf("Stammdaten: Sonderrecht zieht heraus: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if rec := save(m, y, e.halle, e.halle); !redirectOK(rec) {
		t.Errorf("Stammdaten ohne Wechsel des Übergeordneten: %d %s", rec.Code, rec.Header().Get("Location"))
	}
}
