//go:build integration

package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/storage"
	"pdh/pkg/database"
)

// K8: „nicht gefunden“ im Text eines Datenbankfehlers macht daraus keine Ablehnung mit dessen Wortlaut; ein Ziel,
// das es nicht gibt, bleibt 404.
func TestStorageMoveErrorKind(t *testing.T) {
	e := newSREnv(t)
	uid := e.person("smek", "inventory.edit")
	node, to := e.node("SM-Regal ", "regal", "", ""), e.node("SM-Halle ", "lagerort", "", "")
	e.warm()
	move := func(h *Handler, parent string) (int, string) {
		rt := chi.NewRouter()
		rt.Post("/storage/{id}/move", h.StorageMoveWeb)
		w := doReq(rt, e.req("POST", "/storage/"+node+"/move", uid, url.Values{"parent": {parent}, "from": {""}}))
		return w.Code, w.Body.String()
	}
	for _, code := range []string{"XX000", "P0001"} { // Fehler der Datenbank, Ablehnung eines Auslösers
		h := e.brokenHandler("mv"+strings.ToLower(code), `
			CREATE VIEW %s.storage_nodes AS SELECT * FROM public.storage_nodes;
			CREATE FUNCTION %s.fail() RETURNS trigger LANGUAGE plpgsql AS $f$ BEGIN RAISE EXCEPTION 'Lagerort nicht gefunden' USING ERRCODE = '`+code+`'; END $f$;
			CREATE TRIGGER fail INSTEAD OF UPDATE ON %s.storage_nodes FOR EACH ROW EXECUTE FUNCTION %s.fail()`)
		want := map[string]string{"XX000": database.GeneralText, "P0001": "Lagerort nicht gefunden"}[code]
		if c, body := move(h, to); c != http.StatusBadRequest || strings.TrimSpace(body) != want {
			t.Errorf("%s: HTTP %d %s, erwartet 400 %q", code, c, body, want)
		}
	}
	gone := unknownUUID
	in := storage.StructureInput{Name: "SM", Type: "regal", ParentID: &gone}
	if err := e.h.storage.ChangeStructure(e.ctx, node, in); !errors.Is(err, storage.ErrTargetGone) {
		t.Errorf("Ziel inzwischen weg: %v", err)
	}
	if err := e.h.storage.ChangeStructure(e.ctx, gone, in); !errors.Is(err, storage.ErrNodeGone) {
		t.Errorf("Knoten inzwischen weg: %v", err)
	}
}
