//go:build integration

// Lageplan-Auswahl (0.82.459): Ablage, Sicht, Editor.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'SitePlan' ./internal/web/
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
)

// sitePNG: ein kleines echtes PNG.
func sitePNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 40, 20))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

const sitePts = `[[0.1,0.1],[0.4,0.1],[0.4,0.4]]`

// plan legt einen Plan ("" = Gelände) mit Flächen auf die Ziele an. Alle Pläne der Testdatenbank werden vorher
// und nachher entfernt (nur ein Geländeplan je Datenbank).
func (e *atEnv) plan(node string, targets ...string) string {
	e.t.Helper()
	e.exec(`DELETE FROM infra_plans WHERE COALESCE(infrastructure_id::text, '') = $1`, node)
	id := e.id(`INSERT INTO infra_plans (infrastructure_id, image, mime, width, height) VALUES (NULLIF($1,'')::uuid, $2, 'image/png', 40, 20) RETURNING id::text`,
		node, sitePNG(e.t))
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM infra_plans WHERE id = $1::uuid`, id) })
	for i, tg := range targets {
		e.exec(`INSERT INTO infra_plan_areas (plan_id, target_id, points, position) VALUES ($1::uuid, $2::uuid, $3::jsonb, $4)`, id, tg, sitePts, i)
	}
	return id
}

type siteData struct {
	Plans []struct {
		Node  string `json:"node"`
		Image string `json:"image"`
		W     int    `json:"w"`
		H     int    `json:"h"`
		Areas []struct {
			Target string       `json:"target"`
			Points [][2]float64 `json:"points"`
		} `json:"areas"`
	} `json:"plans"`
}

// areas: Ziele des Plans der Anlage node ("" = Gelände); ok = der Plan wurde geliefert.
func (d siteData) areas(node string) ([]string, bool) {
	for _, p := range d.Plans {
		if p.Node == node {
			var out []string
			for _, a := range p.Areas {
				out = append(out, a.Target)
			}
			return out, true
		}
	}
	return nil, false
}

func siteGet(t *testing.T, h *Handler, u *users.User) (siteData, *httptest.ResponseRecorder) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/lageplan/daten", nil)
	if u != nil {
		r = withUser(r, u)
		r = r.WithContext(withAdminActor(r.Context(), u.ID, ""))
	}
	w := httptest.NewRecorder()
	h.SitePlanData(w, r)
	var d siteData
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
			t.Fatalf("JSON: %v %s", err, w.Body.String())
		}
	}
	return d, w
}

func siteImage(h *Handler, u *users.User, id string) *httptest.ResponseRecorder {
	rt := chi.NewRouter()
	rt.Get("/lageplan/bild/{id}", h.SitePlanImage)
	r := httptest.NewRequest(http.MethodGet, "/lageplan/bild/"+id, nil)
	if u != nil {
		r = withUser(r, u)
		r = r.WithContext(withAdminActor(r.Context(), u.ID, ""))
	}
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, r)
	return w
}

func TestSitePlanSight(t *testing.T) {
	e, h, out := newFinalEnv(t)
	old := e.infra("LP alt ", "", e.halle)
	side := e.infra("LP Nebenhalle ", "", "")
	site := e.plan("", e.halle, e.linie, old, side)
	halle := e.plan(e.halle, e.linie, e.presse, old, side) // side liegt nicht (mehr) unter der Halle
	linie := e.plan(e.linie, e.presse)
	oldPlan := e.plan(old)
	e.exec(`UPDATE infrastructure SET active = FALSE WHERE id = $1::uuid`, old)
	u, err := h.users.GetByID(e.ctx, out)
	e.must(err)

	want := func(d siteData, node string, ids ...string) {
		t.Helper()
		got, ok := d.areas(node)
		if !ok {
			t.Errorf("Plan %q fehlt", node)
			return
		}
		if strings.Join(got, ",") != strings.Join(ids, ",") {
			t.Errorf("Plan %q: Flächen %v, erwartet %v", node, got, ids)
		}
	}
	d, w := siteGet(t, h, u)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("daten: %d %q", w.Code, w.Header().Get("Cache-Control"))
	}
	// Nicht-Mitglied: Linie ist im Bau gesperrt, „alt“ stillgelegt
	want(d, "", e.halle, side)
	want(d, e.halle)
	for _, hidden := range []string{e.linie, e.presse, old} {
		if strings.Contains(w.Body.String(), hidden) {
			t.Errorf("Antwort nennt %s", hidden)
		}
	}
	for name, c := range map[string]struct {
		id   string
		code int
	}{"Gelände": {site, 200}, "Halle": {halle, 200}, "Linie": {linie, 404}, "stillgelegt": {oldPlan, 404}, "unbekannt": {out, 404}, "kaputt": {"x", 404}} {
		if got := siteImage(h, u, c.id); got.Code != c.code {
			t.Errorf("Bild %s: %d, erwartet %d", name, got.Code, c.code)
		}
	}
	img := siteImage(h, u, site)
	for k, v := range map[string]string{"Content-Type": "image/png", "X-Content-Type-Options": "nosniff",
		"Content-Security-Policy": "default-src 'none'; sandbox", "Content-Disposition": "inline"} {
		if img.Header().Get(k) != v {
			t.Errorf("Bild-Kopf %s = %q", k, img.Header().Get(k))
		}
	}

	// Mitglied sieht den Bau; die Nebenhalle bleibt unter der Halle unsichtbar
	e.member(out)
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	d, _ = siteGet(t, h, u)
	want(d, "", e.halle, e.linie, side)
	want(d, e.halle, e.linie, e.presse)
	want(d, e.linie, e.presse)

	// wieder aktiv: Flächen und Plan sind wieder da
	e.exec(`UPDATE infrastructure SET active = TRUE WHERE id = $1::uuid`, old)
	d, _ = siteGet(t, h, u)
	want(d, "", e.halle, e.linie, old, side)
	want(d, old)

	// nicht angemeldet
	if _, w := siteGet(t, h, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("Gast daten: %d", w.Code)
	}
	if w := siteImage(h, nil, site); w.Code != http.StatusUnauthorized {
		t.Errorf("Gast Bild: %d", w.Code)
	}
}

// Stammabteilung eines Administrators: fremde Anlagen weder als Fläche noch als Plan oder Bild.
func TestSitePlanSightAdminHome(t *testing.T) {
	e := newATEnv(t)
	h, u, _, _, infA, infB := e.adminHome(t)
	h.infra = newSiteInfra(e)
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	free := e.infra("LP frei ", "", "")
	e.plan("", infA, infB, free)
	planA, planB := e.plan(infA), e.plan(infB)
	d, w := siteGet(t, h, u)
	if w.Code != http.StatusOK {
		t.Fatalf("daten: %d %s", w.Code, w.Body.String())
	}
	got, _ := d.areas("")
	if strings.Join(got, ",") != infA+","+free {
		t.Errorf("Gelände: %v, erwartet %s,%s", got, infA, free)
	}
	if _, ok := d.areas(infB); ok || strings.Contains(w.Body.String(), infB) {
		t.Error("fremde Anlage in der Antwort")
	}
	if _, ok := d.areas(infA); !ok {
		t.Error("eigener Plan fehlt")
	}
	if c := siteImage(h, u, planB).Code; c != http.StatusNotFound {
		t.Errorf("fremdes Bild: %d", c)
	}
	if c := siteImage(h, u, planA).Code; c != http.StatusOK {
		t.Errorf("eigenes Bild: %d", c)
	}
}

// Die Migration läuft auch ein zweites Mal ohne Fehler.
func TestSitePlanMigrationTwice(t *testing.T) {
	e := newATEnv(t)
	sql, err := os.ReadFile("../../migrations/532_site_plans.up.sql")
	e.must(err)
	for i := 0; i < 2; i++ {
		e.exec(string(sql))
	}
}

func newSiteInfra(e *atEnv) *infrastructure.Service {
	return infrastructure.NewService(infrastructure.NewRepository(e.pool))
}
