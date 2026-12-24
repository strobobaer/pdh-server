//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Die Firma gibt die Vorgabe (an/aus); jede Person kann den Bildschirmschoner im Benutzermenü für sich umstellen.
func TestSaverPersonalChoice(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	uid := e.user("sgwUser", "viewer", false)
	e.warm()

	boot := func(company bool) BaseData {
		h.saverCache.set(saverSettings{On: company, IdleMin: 10, LockMin: 60, PassHours: 12})
		u, err := h.users.GetByID(context.Background(), uid)
		e.must(err)
		return h.baseData(withUser(httptest.NewRequest("GET", "/admin/gestaltung", nil), u), "ui-catalog", "x", "x")
	}
	choose := func(on string) {
		u, err := h.users.GetByID(e.ctx, uid)
		e.must(err)
		r := httptest.NewRequest("POST", "/account/saver", strings.NewReader(url.Values{"on": {on}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.SaverChoiceSaveWeb(w, withUser(r, u))
		if w.Code != http.StatusSeeOther {
			t.Fatalf("wahl %s: HTTP %d %s", on, w.Code, w.Body.String())
		}
	}
	stored := func() int {
		return mustInt(e, `SELECT count(*) FROM users WHERE id = $1::uuid AND ui_areas ? 'saver'`, uid)
	}
	expect := func(step string, company, on bool) {
		b := boot(company)
		if b.Saver.On != on || b.SaverOwnOn != on || !b.SaverChoice {
			t.Errorf("%s (Firma %v): saver %v, menü %v/%v, want %v", step, company, b.Saver.On, b.SaverChoice, b.SaverOwnOn, on)
		}
	}

	expect("ohne Wahl", false, false)
	expect("ohne Wahl", true, true)

	h.saverCache.set(saverSettings{On: false})
	choose("1")
	expect("selbst an", false, true)
	if !h.saverUsable(e.ctx) {
		t.Error("Firma aus, eine Person an: Folien müssen ausgeliefert werden")
	}

	h.saverCache.set(saverSettings{On: true})
	choose("0")
	expect("selbst aus", true, false)

	choose("1") // wieder wie die Firma: keine eigene Wahl mehr, die Person folgt der Vorgabe
	if stored() != 0 {
		t.Error("Wahl wie die Firma darf nicht gespeichert bleiben")
	}
	expect("wieder Vorgabe", false, false)

	// Favoriten speichern lässt die Wahl stehen
	h.saverCache.set(saverSettings{On: false})
	choose("1")
	p := h.ownAreaPrefs(e.ctx, uid)
	p.Favorites = []string{"statistics"}
	e.must(h.setOwnAreaPrefs(e.ctx, uid, p))
	if stored() != 1 {
		t.Error("Favoriten speichern hat die Schoner-Wahl gelöscht")
	}
}
