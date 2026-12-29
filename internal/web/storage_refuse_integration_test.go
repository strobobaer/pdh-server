//go:build integration

// Lagerort löschen, deaktivieren, bearbeiten: Die Ablehnung kommt als Text (Statusleiste) und nennt
// weder Teile noch Orte einer fremden Abteilung (0.82.106).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestStorageRefuse ./internal/web/
package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/inventory"
)

func TestStorageRefuseText(t *testing.T) {
	e := newSREnv(t)
	top := e.node("LR-Halle ", "lagerort", "", "")
	mine := e.node("LR-RegalA ", "regal", top, e.dA)
	secret := e.node("LR-Geheim ", "regal", top, e.dB)
	e.stock(e.part("LR-MEINS", ""), mine, 2)
	own := e.node("LR-RegalC ", "regal", top, e.dA)
	e.node("LR-Offen ", "fach", own, "")
	inMine := e.node("LR-GeheimFach ", "fach", mine, e.dB)
	foreign := e.part("LR-FREMD", e.plant("LR-Anlage ", e.dB)) // liegt auch am Ort ohne Abteilung
	e.stock(foreign, top, 5)
	e.stock(e.part("LR-X1", ""), secret, 1)
	e.stock(e.part("LR-X2", ""), secret, 1)
	uid := e.person("lr", "inventory.edit@"+e.dA, "inventory.view@"+e.dA, "inventory.admin@"+e.dA, "inventory.create@"+e.dA)
	e.warm()

	rt := chi.NewRouter()
	rt.Post("/storage/{id}/delete-web", e.h.StorageDeleteWeb)
	rt.Post("/storage/{id}/edit-web", e.h.StorageEditWeb)
	rt.Post("/storage/{id}/move", e.h.StorageMoveWeb)
	rt.Post("/storage/{id}/children-web", e.h.StorageAddChild)
	rt.Post("/storage", e.h.StorageCreateRoot)
	rt.Post("/records/state/{module}/{id}", e.h.RecordStateWeb)
	send := func(path string, form url.Values, head ...string) *httptest.ResponseRecorder {
		r := e.req("POST", path, uid, form)
		for i := 0; i+1 < len(head); i += 2 {
			r.Header.Set(head[i], head[i+1])
		}
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		return w
	}
	// refused: dieselbe Ablehnung als Klartext (fetch), JSON (Accept) und Baustein mit Kopfzeile (htmx)
	refused := func(name, path string, form url.Values, hxCode int, want ...string) {
		t.Helper()
		plain := send(path, form)
		text := strings.TrimSpace(plain.Body.String())
		if plain.Code < 400 || !strings.HasPrefix(plain.Header().Get("Content-Type"), "text/plain") || strings.Contains(text, "<") {
			t.Errorf("%s, fetch: HTTP %d %s %.300s", name, plain.Code, plain.Header().Get("Content-Type"), text)
		}
		var j struct {
			Success bool   `json:"success"`
			Error   string `json:"error"`
		}
		asJSON := send(path, form, "Accept", "application/json")
		if err := json.Unmarshal(asJSON.Body.Bytes(), &j); err != nil || j.Success || j.Error != text || asJSON.Code != plain.Code {
			t.Errorf("%s, JSON: HTTP %d %.300s", name, asJSON.Code, asJSON.Body.String())
		}
		hx := send(path, form, "HX-Request", "true")
		head, err := url.PathUnescape(hx.Header().Get("X-PDH-Error"))
		if hx.Code != hxCode || err != nil || head != text || !strings.Contains(hx.Header().Get("Content-Type"), "text/html") {
			t.Errorf("%s, htmx: HTTP %d, Kopfzeile %q, erwartet %q", name, hx.Code, head, text)
		}
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("%s: %q ohne %q", name, text, w)
			}
		}
		for _, body := range []string{text, hx.Body.String(), asJSON.Body.String()} {
			for _, no := range []string{"LR-Geheim", "LR-FREMD", "LR-X1", "LR-X2", "LR-Anlage", secret, foreign} {
				if strings.Contains(body, no) {
					t.Errorf("%s verrät %q: %.400s", name, no, body)
				}
			}
		}
	}

	del := "/storage/" + top + "/delete-web"
	refused("Bestand", del, url.Values{}, http.StatusConflict, "Nicht gelöscht", "LR-MEINS", "(2) an „LR-RegalA", "ein Ersatzteil einer anderen Abteilung (5) an „LR-Halle",
		"2 Ersatzteile an einem Lagerort einer anderen Abteilung")
	refused("ohne Recht", "/storage/"+secret+"/delete-web", url.Values{}, http.StatusForbidden, "Keine Berechtigung")
	refused("bearbeiten", "/storage/"+mine+"/edit-web", url.Values{"name": {""}}, http.StatusBadRequest, "Name")

	// Art oder Lage passt nicht: Unterort und Ziel einer anderen Abteilung stehen ohne Namen da, sichtbare mit
	refused("Art, fremder Unterort", "/storage/"+mine+"/edit-web", url.Values{"name": {"LR-RegalA"}, "type": {"platz"}}, http.StatusBadRequest, "enthält Fach einer anderen Abteilung")
	refused("Art, eigener Unterort", "/storage/"+own+"/edit-web", url.Values{"name": {"LR-RegalC"}, "type": {"platz"}}, http.StatusBadRequest, "enthält Fach „LR-Offen")
	refused("Lage, fremdes Ziel", "/storage/"+own+"/edit-web", url.Values{"name": {"LR-RegalC"}, "parent_id": {inMine}}, http.StatusBadRequest, "kann nicht in Fach einer anderen Abteilung liegen")
	refused("Lage, eigenes Ziel", "/storage/"+own+"/edit-web", url.Values{"name": {"LR-RegalC"}, "parent_id": {mine}}, http.StatusBadRequest, "kann nicht in Regal „LR-RegalA")
	for target, want := range map[string]string{inMine: "kann nicht in Fach einer anderen Abteilung liegen", mine: "kann nicht in Regal „LR-RegalA"} {
		w := send("/storage/"+own+"/move", url.Values{"parent": {target}, "from": {top}})
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), want) || strings.Contains(w.Body.String(), "LR-Geheim") {
			t.Errorf("verschieben: HTTP %d %s, erwartet %q", w.Code, w.Body.String(), want)
		}
	}
	refused("Unterort falscher Art", "/storage/"+mine+"/children-web", url.Values{"name": {"LR-Neu"}, "type": {"lagerort"}}, http.StatusBadRequest, "Lagerort kann nicht unter")
	before := e.count(`SELECT COUNT(*) FROM storage_nodes`)
	for _, name := range []string{"", "   "} {
		refused("Lagerort ohne Namen", "/storage", url.Values{"name": {name}, "department_id": {e.dA}}, http.StatusBadRequest, "Bitte einen Namen angeben")
		refused("Unterort ohne Namen", "/storage/"+mine+"/children-web", url.Values{"name": {name}, "type": {"fach"}}, http.StatusBadRequest, "Bitte einen Namen angeben")
	}
	if f := send("/storage", url.Values{"name": {""}, "department_id": {e.dA}}).Header().Get("X-PDH-Field"); f != "name" {
		t.Errorf("Feld der Ablehnung: %q", f)
	}
	if n := e.count(`SELECT COUNT(*) FROM storage_nodes`); n != before {
		t.Errorf("%d Lagerorte ohne Namen angelegt", n-before)
	}
	refused("Lagerort ohne Abteilung", "/storage", url.Values{"name": {"LR-Neu"}}, http.StatusForbidden, "bitte eine Abteilung wählen")

	// laufende Inventur an einem fremden Unterort
	e.exec(`UPDATE spare_part_stock SET qty = 0 WHERE storage_node_id = ANY($1::uuid[])`, []string{top, mine, secret})
	s, _, err := e.h.inv.CreateStocktake(e.ctx, &inventory.CreateStocktakeInput{FromNodeID: secret, ToNodeID: secret}, e.by, stAllNodes)
	e.must(err)
	const open = "Am Lagerort „Lagerort einer anderen Abteilung“ läuft die Inventur"
	refused("Inventur, löschen", del, url.Values{}, http.StatusConflict, open)
	for _, a := range []string{"deactivate", "mark", "delete_now"} {
		refused("Inventur, "+a, "/records/state/storage/"+top, url.Values{"action": {a}}, http.StatusOK, open)
	}
	e.must(e.h.inv.CancelStocktake(e.ctx, s.ID, e.by, "nur zum Testen angelegt", func(inventory.StocktakeCancelInfo) error { return nil }))
	// am eigenen Ort steht der Name
	s, _, err = e.h.inv.CreateStocktake(e.ctx, &inventory.CreateStocktakeInput{FromNodeID: own, ToNodeID: own}, e.by, stAllNodes)
	e.must(err)
	refused("Inventur am eigenen Ort", del, url.Values{}, http.StatusConflict, "Am Lagerort „LR-Offen")
	e.must(e.h.inv.CancelStocktake(e.ctx, s.ID, e.by, "nur zum Testen angelegt", func(inventory.StocktakeCancelInfo) error { return nil }))
	if w := send("/records/state/storage/"+mine, url.Values{"action": {"deactivate"}}, "HX-Request", "true"); w.Code != http.StatusOK || w.Header().Get("X-PDH-Error") != "" {
		t.Errorf("deaktivieren: HTTP %d %q", w.Code, w.Header().Get("X-PDH-Error"))
	}
}
