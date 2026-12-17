//go:build integration

// Rastermodus mit Datenbank: eigene Anordnung je Seite und Person, Firmenvorgabe als Rückfall,
// Zurücksetzen, „wer und wann“. Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Raster ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"pdh/internal/core/users"
)

func TestRasterRoundTripIntegration(t *testing.T) {
	e := newATEnv(t)
	ctx := context.Background()
	// eine Seite ohne Baum: keine andere Prüfung zeigt sie mit Raster, die Firmenvorgabe dieses Tests
	// (defaults.raster.direktlinks) stört also keinen parallelen Lauf
	page := "direktlinks"
	if rasterPageKey(page) != page {
		t.Fatalf("Seite %q nicht im Register", page)
	}
	key := keyRasterDefault + page
	var oldFirm, oldMeta string
	_ = e.pool.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, key).Scan(&oldFirm)
	_ = e.pool.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, keyUIMeta).Scan(&oldMeta)
	t.Cleanup(func() {
		bg := context.Background()
		for k, v := range map[string]string{key: oldFirm, keyUIMeta: oldMeta} {
			if v == "" {
				_, _ = e.pool.Exec(bg, `DELETE FROM app_settings WHERE key = $1`, k)
			} else {
				_, _ = e.pool.Exec(bg, `UPDATE app_settings SET value = $2 WHERE key = $1`, k, v)
			}
		}
	})
	_, _ = e.pool.Exec(ctx, `DELETE FROM app_settings WHERE key = $1`, key)

	person := &users.User{ID: e.user("ra-p", "technician", false), Role: users.RoleTechnician, FirstName: "Rita", LastName: "Raster"}
	chef := &users.User{ID: e.user("ra-c", "admin", false), Role: users.RoleAdmin, FirstName: "Carl", LastName: "Chef"}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM user_widget_layouts WHERE user_id IN ($1::uuid, $2::uuid)`, person.ID, chef.ID)
	})
	h := &Handler{db: e.pool}
	h.hasPermHook = func(r *http.Request, p string) bool {
		u := getUser(r)
		return u != nil && u.ID == chef.ID && p == permUIDefaults
	}
	post := func(u *users.User, path, body string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		r := rasterReq(path, page, body, u)
		if path == "/ui/raster/"+page {
			h.RasterSaveWeb(w, r)
		} else {
			h.RasterFirmWeb(w, r)
		}
		if w.Code != want {
			t.Fatalf("%s %s: %d, erwartet %d (%s)", path, body, w.Code, want, w.Body.String())
		}
	}
	tv := &treeView{Kind: "page", Plural: "Einträge"}
	view := func(u *users.User) rasterView {
		t.Helper()
		own, firm, err := h.rasterRead(ctx, u.ID, page)
		if err != nil {
			t.Fatal(err)
		}
		return buildRasterView(&BaseData{Page: page}, tv, page, own, firm, false)
	}

	if v := view(person); v.On || v.Boot.Source != "program" {
		t.Fatalf("vorher: %+v", v.Boot)
	}
	// eigene Anordnung: Baum ausgeblendet
	post(person, "/ui/raster/"+page, `{"blocks":[{"key":"detail","col":1,"row":1,"span":12,"height":6},{"key":"tree","hidden":true}]}`, http.StatusOK)
	v := view(person)
	if !v.On || v.Boot.Source != "own" || v.Class != " wt-raster wt-rno-tree" {
		t.Fatalf("eigene Anordnung: %+v", v)
	}
	var raw string
	if err := e.pool.QueryRow(ctx, `SELECT widgets::text FROM user_widget_layouts WHERE user_id = $1::uuid AND page = $2`, person.ID, rasterPagePrefix+page).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var stored []rasterBlock
	if json.Unmarshal([]byte(raw), &stored) != nil || len(stored) != len(rasterDefs) {
		t.Errorf("gespeichert: %s", raw)
	}
	// andere Person sieht davon nichts
	if v := view(chef); v.On {
		t.Error("Anordnung einer anderen Person wirkt")
	}
	// Firmenvorgabe: nur mit Recht; die eigene Anordnung des Setzenden entfällt
	post(person, "/ui/raster/"+page+"/firm", `{"action":"set","blocks":[{"key":"detail"}]}`, http.StatusForbidden)
	post(chef, "/ui/raster/"+page, `{"blocks":[{"key":"detail","col":1,"row":1,"span":6,"height":6}]}`, http.StatusOK)
	post(chef, "/ui/raster/"+page+"/firm", `{"action":"set","blocks":[{"key":"tree","col":1,"row":1,"span":4,"height":6},{"key":"detail","col":5,"row":1,"span":8,"height":6}]}`, http.StatusOK)
	if v := view(chef); v.HasOwn || !v.HasFirm || v.Boot.Source != "firm" || v.Style != "--wt-rows:6;--rb-tree-c:1 / span 4;--rb-tree-r:1 / span 6;--rb-detail-c:5 / span 8;--rb-detail-r:1 / span 6" {
		t.Errorf("Firmenvorgabe beim Setzenden: %+v", v)
	}
	// „wer und wann“ unter dem Schlüssel, den der Hinweis zur Seitenvorlage liest (templateTipFor)
	if m, ok := h.uiMetaFor(ctx, rasterMetaKey(page)); !ok || m.By != "Carl Chef" || rasterMetaKey(page) != "direktlinks" {
		t.Errorf("wer und wann: %+v %v", m, ok)
	}
	// Person mit eigener Anordnung behält sie, nach dem Zurücksetzen gilt die Firmenvorgabe
	if v := view(person); v.Boot.Source != "own" || !v.HasFirm {
		t.Errorf("eigene Anordnung vor Firmenvorgabe: %+v", v.Boot)
	}
	post(person, "/ui/raster/"+page, `{"reset":true}`, http.StatusOK)
	if v := view(person); v.Boot.Source != "firm" || !v.On {
		t.Errorf("nach dem Zurücksetzen: %+v", v.Boot)
	}
	// Firmenvorgabe entfernen: Grundanordnung, ohne Raster
	post(chef, "/ui/raster/"+page+"/firm", `{"action":"reset"}`, http.StatusOK)
	if v := view(person); v.On || v.HasFirm || v.Boot.Source != "program" {
		t.Errorf("nach dem Entfernen: %+v", v.Boot)
	}
}

// /time und /attendance hängen den Personenbaum erst nach baseData an: das Menüband muss danach
// neu gebaut werden, sonst fehlt „Seite anordnen“ (wie work_frame.go).
func TestRasterPlanTreesRibbonIntegration(t *testing.T) {
	e := planTreeEnv(t)
	viewer := e.person("rpview", "attendance.view@"+e.dA)
	a := e.person("rpone")
	e.exec(`UPDATE users SET department_id = $1::uuid WHERE id = ANY($2::uuid[])`, e.dA, []string{viewer, a})
	e.warm()
	hasGroup := func(b *BaseData) bool {
		for _, tb := range b.Ribbon {
			for _, g := range tb.Groups {
				if g.Label == "Seite anordnen" {
					return true
				}
			}
		}
		return false
	}
	base := func(page string) *BaseData {
		b := &BaseData{NewFrame: true, Lang: "de", Page: page,
			raster: &rasterSlot{load: func(string) ([]byte, []byte, error) { return nil, nil, nil }}}
		b.Ribbon = ribbonFor(b) // wie baseData: Band vor dem Baum
		return b
	}
	r := e.req("GET", "/time", viewer, nil)
	f := timeFilterFrom(r.URL.Query(), nil)
	e.must(e.h.timeScope(r, &f))
	b := base("time")
	if hasGroup(b) {
		t.Fatal("ohne Baum schon eine Gruppe – Test prüft nichts")
	}
	e.h.attachTimeTree(r, b, f, nil)
	if b.PlanTree == nil || !hasGroup(b) {
		t.Errorf("/time: Baum %v, Gruppe „Seite anordnen“ fehlt im Band", b.PlanTree != nil)
	}
	people, err := e.h.attPeople(e.req("GET", "/attendance", viewer, nil))
	e.must(err)
	b = base("attendance")
	e.h.attachAttendanceTree(e.req("GET", "/attendance", viewer, nil), b, people, listToday(), listToday())
	if b.PlanTree == nil || !hasGroup(b) {
		t.Errorf("/attendance: Baum %v, Gruppe „Seite anordnen“ fehlt im Band", b.PlanTree != nil)
	}
}
