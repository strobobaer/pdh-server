//go:build integration

// Lageplan-Editor (0.82.459): Rechte, Prüfungen beim Speichern, verdeckte Flächen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'SitePlan' ./internal/web/
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// siteRouter: die Editor-Wege, wie im Server registriert.
func siteRouter(h *Handler) http.Handler {
	rt := chi.NewRouter()
	h.sitePlanRoutes(rt)
	return rt
}

func siteCall(rt http.Handler, u *users.User, method, path, ctype string, body []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	if ctype != "" {
		r.Header.Set("Content-Type", ctype)
	}
	r = withUser(r, u)
	r = r.WithContext(withAdminActor(r.Context(), u.ID, ""))
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, r)
	return w
}

func siteUpload(t *testing.T, rt http.Handler, u *users.User, base string, data []byte, stand int) *httptest.ResponseRecorder {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	_ = mw.WriteField("stand", strconv.Itoa(stand))
	fw, err := mw.CreateFormFile("file", "bild.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(data)
	_ = mw.Close()
	return siteCall(rt, u, http.MethodPost, base+"/bild", mw.FormDataContentType(), b.Bytes())
}

func siteSave(rt http.Handler, u *users.User, base string, stand int, targets ...string) *httptest.ResponseRecorder {
	areas := []string{}
	for _, tg := range targets {
		areas = append(areas, `{"target":"`+tg+`","points":`+sitePts+`}`)
	}
	return siteCall(rt, u, http.MethodPost, base+"/flaechen", "application/json",
		[]byte(`{"stand":`+strconv.Itoa(stand)+`,"areas":[`+strings.Join(areas, ",")+`]}`))
}

func siteState(t *testing.T, w *httptest.ResponseRecorder) sitePlanState {
	t.Helper()
	var s sitePlanState
	if w.Code != http.StatusOK {
		t.Fatalf("erwartet 200, %d %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
		t.Fatalf("%v: %s", err, w.Body.String())
	}
	return s
}

// noSitePlan: es gibt je Datenbank nur einen Geländeplan – vor und nach dem Test wegräumen.
func (e *atEnv) noSitePlan() {
	e.t.Helper()
	const q = `DELETE FROM infra_plans WHERE infrastructure_id IS NULL`
	e.exec(q)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), q) })
}

func TestSitePlanEdit(t *testing.T) {
	e, h, _ := newFinalEnv(t)
	e.noSitePlan()
	other := e.dept("LP andere ")
	side := e.infra("LP Nebenhalle ", other, "")
	mk := func(name, dept string) *users.User {
		id := e.user(name, "viewer", false)
		e.grant(id, "infrastructure.view", "", true)
		e.grant(id, "infrastructure.edit", dept, true)
		e.warm()
		u, err := h.users.GetByID(e.ctx, id)
		e.must(err)
		return u
	}
	all, dept := mk("lpall", ""), mk("lpdept", e.deptA)
	reader := e.user("lpread", "viewer", false)
	e.grant(reader, "infrastructure.view", "", true)
	e.member(all.ID)
	e.warm()
	ru, err := h.users.GetByID(e.ctx, reader)
	e.must(err)
	rt := siteRouter(h)
	halle, site := "/infrastructure/"+e.halle+"/lageplan", "/lageplan/gelaende"
	img := sitePNG(t)

	// Rechte: Abteilung; Geländeplan nur ohne Beschränkung
	for name, c := range map[string]struct {
		u    *users.User
		base string
		code int
	}{
		"Leser Halle": {ru, halle, 403}, "Abteilung fremd": {dept, "/infrastructure/" + side + "/lageplan", 403},
		"Abteilung Gelände": {dept, site, 403}, "Abteilung eigene": {dept, halle, 200},
	} {
		if w := siteUpload(t, rt, c.u, c.base, img, 0); w.Code != c.code {
			t.Errorf("%s: %d, erwartet %d (%s)", name, w.Code, c.code, w.Body.String())
		}
	}
	if w := siteCall(rt, dept, http.MethodGet, site+"?teil=1", "", nil); w.Code != 403 {
		t.Errorf("Editor Gelände mit Abteilungsrecht: %d", w.Code)
	}

	// SVG, zu groß, kaputt
	if w := siteUpload(t, rt, all, site, []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"/>`), 0); w.Code != 415 {
		t.Errorf("SVG: %d", w.Code)
	}
	big := append(append([]byte{}, img...), make([]byte, 10<<20)...)
	if w := siteUpload(t, rt, all, site, big, 0); w.Code != 413 {
		t.Errorf("zu groß: %d", w.Code)
	}
	if w := siteUpload(t, rt, all, site, img[:20], 0); w.Code != 415 {
		t.Errorf("kaputtes Bild: %d", w.Code)
	}

	st := siteState(t, siteUpload(t, rt, all, site, img, 0))
	if st.Rev == 0 || st.Image == "" {
		t.Fatalf("Stand nach Upload: %+v", st)
	}
	if w := siteUpload(t, rt, all, site, img, 0); w.Code != 409 {
		t.Errorf("zweiter Upload mit altem Stand: %d", w.Code)
	}

	first := st.Rev
	st = siteState(t, siteSave(rt, all, site, first, e.halle, side))
	if st.Rev <= first || len(st.Areas) != 2 || st.Areas[0].Name == "" {
		t.Fatalf("gespeichert: %+v", st)
	}
	if w := siteSave(rt, all, site, first, e.halle); w.Code != 409 {
		t.Errorf("veralteter Stand: %d", w.Code)
	}
	if w := siteCall(rt, all, http.MethodPost, site+"/entfernen", "application/x-www-form-urlencoded", []byte("stand="+strconv.Itoa(first))); w.Code != 409 {
		t.Errorf("Entfernen mit altem Stand: %d", w.Code)
	}

	// Ziele: die Halle hat schon einen Plan (oben angelegt)
	rev := siteState(t, siteCall(rt, all, http.MethodGet, halle+"?teil=json", "", nil)).Rev
	for name, target := range map[string]string{"außerhalb des Teilbaums": side, "die Anlage selbst": e.halle, "unbekannt": "0190b6f0-0000-7000-8000-000000000000", "Unsinn": "x"} {
		if w := siteSave(rt, all, halle, rev, target); w.Code != 400 {
			t.Errorf("Ziel %s: %d %s", name, w.Code, w.Body.String())
		}
	}
	// gesperrtes (fremdes) Ziel: Person ohne Mitgliedschaft
	if w := siteSave(rt, dept, halle, rev, e.presse); w.Code != 400 {
		t.Errorf("gesperrtes Ziel: %d", w.Code)
	}
	for name, pts := range map[string]string{"zu wenig": `[[0,0],[1,1]]`, "außerhalb": `[[0,0],[1.2,0],[1,1]]`} {
		body := `{"stand":` + strconv.Itoa(rev) + `,"areas":[{"target":"` + e.linie + `","points":` + pts + `}]}`
		if w := siteCall(rt, all, http.MethodPost, halle+"/flaechen", "application/json", []byte(body)); w.Code != 400 {
			t.Errorf("Punkte %s: %d", name, w.Code)
		}
	}
	many := make([]string, 201)
	for i := range many {
		many[i] = e.linie
	}
	if w := siteSave(rt, all, halle, rev, many...); w.Code != 400 {
		t.Errorf("201 Flächen: %d", w.Code)
	}

	// Verdeckte Flächen bleiben beim Speichern erhalten und werden nicht genannt
	siteState(t, siteSave(rt, all, halle, rev, e.linie, e.presse))
	st = siteState(t, siteCall(rt, dept, http.MethodGet, halle+"?teil=json", "", nil))
	if len(st.Areas) != 0 {
		t.Errorf("Nicht-Mitglied sieht Flächen: %+v", st.Areas)
	}
	siteState(t, siteSave(rt, dept, halle, st.Rev))
	st = siteState(t, siteCall(rt, all, http.MethodGet, halle+"?teil=json", "", nil))
	if len(st.Areas) != 2 {
		t.Errorf("verdeckte Flächen verloren: %+v", st.Areas)
	}

	// Ziel verschoben: als „liegt nicht mehr darunter“ geführt, unverändert speicherbar
	e.exec(`UPDATE infrastructure SET parent_id = NULL WHERE id = $1::uuid`, e.presse)
	st = siteState(t, siteCall(rt, all, http.MethodGet, halle+"?teil=json", "", nil))
	moved := map[string]bool{}
	for _, a := range st.Areas {
		moved[a.Target] = a.Moved
	}
	if !moved[e.presse] || moved[e.linie] {
		t.Errorf("verschoben: %+v", st.Areas)
	}
	st = siteState(t, siteSave(rt, all, halle, st.Rev, e.linie, e.presse))
	// verschobenes Ziel: weder ändern noch vervielfachen
	body := `{"stand":` + strconv.Itoa(st.Rev) + `,"areas":[{"target":"` + e.presse + `","points":[[0,0],[1,0],[1,1]]}]}`
	if w := siteCall(rt, all, http.MethodPost, halle+"/flaechen", "application/json", []byte(body)); w.Code != 400 {
		t.Errorf("verschobenes Ziel geändert: %d", w.Code)
	}
	if w := siteSave(rt, all, halle, st.Rev, e.presse, e.presse); w.Code != 400 {
		t.Errorf("verschobenes Ziel verdoppelt: %d", w.Code)
	}

	// Bild ersetzen behält die Flächen
	st = siteState(t, siteUpload(t, rt, all, halle, img, st.Rev))
	if len(st.Areas) != 2 {
		t.Errorf("Bild ersetzen: %+v", st.Areas)
	}
	if w := siteCall(rt, all, http.MethodPost, halle+"/entfernen", "application/x-www-form-urlencoded", []byte("stand="+strconv.Itoa(st.Rev))); w.Code != 200 {
		t.Errorf("entfernen: %d %s", w.Code, w.Body.String())
	}
	if n := e.id(`SELECT count(*)::text FROM infra_plans WHERE infrastructure_id = $1::uuid`, e.halle); n != "0" {
		t.Errorf("Plan noch da: %s", n)
	}
	// neu angelegt: der Stand von vorher passt nie wieder
	again := siteState(t, siteUpload(t, rt, all, halle, img, 0))
	if w := siteSave(rt, all, halle, st.Rev, e.linie); w.Code != 409 || again.Rev <= st.Rev {
		t.Errorf("Stand vor dem Entfernen: %d (neu %d, alt %d)", w.Code, again.Rev, st.Rev)
	}

	// stillgelegte Anlage: kein Editor
	e.exec(`UPDATE infrastructure SET active = FALSE WHERE id = $1::uuid`, side)
	if w := siteCall(rt, all, http.MethodGet, "/infrastructure/"+side+"/lageplan?teil=1", "", nil); w.Code != 404 {
		t.Errorf("stillgelegt: %d", w.Code)
	}
}

// Das Rechte-Tor kennt die Schreibwege des Editors, die Abteilungsgrenze die Anlagenwege.
func TestSitePlanGateRules(t *testing.T) {
	id := "0190b6f0-0000-7000-8000-000000000000"
	for _, verb := range []string{"bild", "flaechen", "entfernen"} {
		for path, ref := range map[string]string{"/infrastructure/" + id + "/lageplan/" + verb: "infrastructure", "/lageplan/gelaende/" + verb: gateEverywhere} {
			found := false
			for _, g := range gateRules {
				if strings.Contains(g.methods, "POST") && g.re.MatchString(path) && g.perm == "infrastructure.edit" && g.refType == ref {
					found = true
				}
			}
			if !found {
				t.Errorf("keine Regel für %s", path)
			}
		}
		if !adminHomeRecordRe.MatchString("/infrastructure/" + id + "/lageplan/" + verb) {
			t.Errorf("Abteilungsgrenze kennt %s nicht", verb)
		}
	}
}

// Die Seite mit dem Editor wird als Seite und als Ausschnitt gerendert.
func TestSitePlanEditPage(t *testing.T) {
	tmpl := loadTestTemplates(t)
	e, h, _ := newFinalEnv(t)
	h.tmpl = tmpl
	e.noSitePlan()
	id := e.user("lppage", "viewer", false)
	e.grant(id, "infrastructure.view", "", true)
	e.grant(id, "infrastructure.edit", "", true)
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, id)
	e.warm()
	u, err := h.users.GetByID(e.ctx, id)
	e.must(err)
	rt := siteRouter(h)
	t.Chdir("../..")
	for _, path := range []string{"/lageplan/gelaende", "/infrastructure/" + e.halle + "/lageplan", "/infrastructure/" + e.halle + "/lageplan?teil=1"} {
		w := siteCall(rt, u, http.MethodGet, path, "", nil)
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(body, "data-siteplan-edit") || !strings.Contains(body, "data-infra-picker") {
			t.Errorf("%s: %d, Editor fehlt", path, w.Code)
		}
		if strings.Contains(path, "teil") == strings.Contains(body, "<!DOCTYPE") {
			t.Errorf("%s: Seite/Ausschnitt verwechselt", path)
		}
	}
}
