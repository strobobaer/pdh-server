//go:build integration

// Stammdaten speichern, während jemand anderes das Element verschiebt (anderer Server oder
// Schreibweg ohne Sperre): das Übergeordnete wird nur geschrieben, wenn es seit der Prüfung
// gleich geblieben ist – sonst „Inzwischen geändert“, nichts wird zurückgeholt.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestInfraMasterRace ./internal/web/
package web

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func TestInfraMasterRace(t *testing.T) {
	e := newInfraParentEnv(t)
	a1 := e.infra("IMRA ", "", "")
	b1 := e.infra("IMRB ", "", "")
	kid := e.infra("IMRKind ", "", a1)
	admin := &users.User{ID: e.user("imradm", "admin", false), Role: "admin"}
	e.warm()

	var moveTo string // dorthin verschiebt „jemand anderes“ zwischen Prüfung und Schreiben
	infraMasterBeforeWrite = func(id string) {
		if id == kid && moveTo != "" {
			e.exec(`UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, kid, moveTo)
		}
	}
	t.Cleanup(func() { infraMasterBeforeWrite = nil })

	save := func(name, parent string, extra url.Values) *httptest.ResponseRecorder {
		f := url.Values{"name": {name + e.sfx}, "type": {"plant"}, "parent_id": {parent}}
		for k, v := range extra {
			f[k] = v
		}
		return e.post(admin, "/infrastructure/"+kid+"/edit", f)
	}
	nameOf := func() string {
		return e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, kid)
	}
	wantChanged := func(t *testing.T, rec *httptest.ResponseRecorder) {
		t.Helper()
		loc, _ := url.QueryUnescape(rec.Header().Get("Location"))
		if !redirectErr(rec) || !strings.Contains(loc, "Inzwischen geändert") {
			t.Errorf("erwartet „Inzwischen geändert“: %d %s", rec.Code, loc)
		}
	}

	t.Run("andere Stammdaten holen die Verschiebung nicht zurück", func(t *testing.T) {
		moveTo = b1
		defer func() { moveTo = "" }()
		rec := save("IMRKindNeu ", a1, url.Values{"parent_from": {a1}})
		wantChanged(t, rec)
		if p := e.parentOf(kid); p != b1 {
			t.Errorf("Verschiebung zurückgeholt: Eltern %s, erwartet B", p)
		}
		if n := nameOf(); n != "IMRKind "+e.sfx {
			t.Errorf("Name trotz Abbruch gespeichert: %s", n)
		}
	})
	e.exec(`UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, kid, a1)

	t.Run("gewolltes Umhängen trifft auf gleichzeitige Verschiebung", func(t *testing.T) {
		moveTo = b1
		defer func() { moveTo = "" }()
		rec := save("IMRKind ", "", url.Values{"parent_from": {a1}})
		wantChanged(t, rec)
		if p := e.parentOf(kid); p != b1 {
			t.Errorf("Eltern %s, erwartet B", p)
		}
	})
	e.exec(`UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, kid, a1)

	t.Run("ältere Formulare ohne parent_from", func(t *testing.T) {
		// geöffnet unter A, vor dem Absenden von jemand anderem nach B verschoben (ohne Haken)
		e.exec(`UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, kid, b1)
		wantChanged(t, save("IMRKindAlt ", a1, nil))
		if p := e.parentOf(kid); p != b1 {
			t.Errorf("Verschiebung still zurückgeholt: Eltern %s, erwartet B", p)
		}
		if n := nameOf(); n != "IMRKind "+e.sfx {
			t.Errorf("Name trotz Abbruch gespeichert: %s", n)
		}
		// gleichzeitig verschoben (Haken) ebenso
		moveTo = a1
		defer func() { moveTo = "" }()
		wantChanged(t, save("IMRKind ", b1, nil))
		if p := e.parentOf(kid); p != a1 {
			t.Errorf("Eltern %s, erwartet A", p)
		}
		moveTo = ""
		// unverändertes Übergeordnetes: andere Stammdaten werden gespeichert
		if rec := save("IMRKindAlt ", a1, nil); !redirectOK(rec) || e.parentOf(kid) != a1 || nameOf() != "IMRKindAlt "+e.sfx {
			t.Errorf("nicht gespeichert: %d %s, Eltern %s, Name %s", rec.Code, rec.Header().Get("Location"), e.parentOf(kid), nameOf())
		}
	})
	e.exec(`UPDATE infrastructure SET parent_id = $2::uuid, name = $3 WHERE id = $1::uuid`, kid, a1, "IMRKind "+e.sfx)

	t.Run("ohne gleichzeitige Änderung wird gespeichert", func(t *testing.T) {
		if rec := save("IMRKind2 ", b1, url.Values{"parent_from": {a1}}); !redirectOK(rec) || e.parentOf(kid) != b1 || nameOf() != "IMRKind2 "+e.sfx {
			t.Errorf("nicht gespeichert: %d %s, Eltern %s, Name %s", rec.Code, rec.Header().Get("Location"), e.parentOf(kid), nameOf())
		}
	})
}
