//go:build integration

// Anlagen im Bau in Strg+K und im Anlagenbaum der Schnittstelle (Projektmodus B1, Aufgabe 6).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestPaletteConstruction|TestInfraAPITree' ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/pkg/middleware"
)

func newB6Handler(e *b5Env) *Handler {
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret,
		infra: infrastructure.NewService(infrastructure.NewRepository(e.pool))}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	return h
}

func TestPaletteConstruction(t *testing.T) {
	e := newB5Env(t)
	role := "b6p" + e.sfx
	x := e.user("b6px", role, false) // sieht Anlagen überall, kein Mitglied
	e.grant(x, "infrastructure.view", "", true)
	m := e.user("b6pm", role, false) // Mitglied
	e.grant(m, "infrastructure.view", "", true)
	o := e.user("b6po", role, false) // Anlagen nur in einer anderen Abteilung
	other := e.dept("B6 andere ")
	e.grant(o, "infrastructure.view", other, true)
	e.member(m)
	e.build()
	e.warm()
	h := newB6Handler(e)
	name := func(id string) string { return e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, id) }
	linie, presse := name(e.linie), name(e.presse)

	search := func(uid, q string) []paletteAsset {
		t.Helper()
		r := withUser(httptest.NewRequest(http.MethodGet, "/api/palette", nil), &users.User{ID: uid, Role: users.Role(role)})
		return h.paletteAssetsFor(r, q)
	}
	if got := search(x, linie); len(got) != 1 || got[0].ID != e.linie || !got[0].Construction || !got[0].Locked {
		t.Errorf("Nicht-Mitglied „Linie“: %+v, erwartet ein gesperrter Treffer", got)
	}
	if got := search(x, presse); len(got) != 0 {
		t.Errorf("Nicht-Mitglied „Presse“: %+v, erwartet keiner", got)
	}
	if got := search(o, linie); len(got) != 0 {
		t.Errorf("ohne Recht in der Abteilung „Linie“: %+v", got)
	}
	if got := search(m, linie); len(got) != 1 || !got[0].Construction || got[0].Locked {
		t.Errorf("Mitglied „Linie“: %+v", got)
	}
	if got := search(m, presse); len(got) != 1 || got[0].ID != e.presse || !got[0].Construction || got[0].Locked {
		t.Errorf("Mitglied „Presse“: %+v", got)
	}
	if got := search(x, name(e.halle)); len(got) != 1 || got[0].Construction {
		t.Errorf("Halle: %+v", got)
	}
}

// apiTreeNode: Knoten des JSON-Baums von /api/v1/infrastructure/tree.
type apiTreeNode struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Locked   bool            `json:"locked"`
	Under    bool            `json:"under_construction"`
	Location string          `json:"location"`
	Children json.RawMessage `json:"children"`
}

func TestInfraAPITree(t *testing.T) {
	e := newB5Env(t)
	role := "b6a" + e.sfx
	x := e.user("b6ax", role, false)
	e.grant(x, "infrastructure.view", "", true)
	m := e.user("b6am", role, false)
	e.grant(m, "infrastructure.view", "", true)
	e.exec(`UPDATE infrastructure SET location = 'Geheimort' WHERE id = $1::uuid`, e.linie)
	e.member(m)
	e.build()
	e.warm()
	h := newB6Handler(e)
	core := infrastructure.NewHandler(h.infra)
	core.TreeFor = h.InfraAPITree // wie GuardAPI (TestInfraAPITreeWired)

	tree := func(uid string) map[string]apiTreeNode {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/infrastructure/tree", nil)
		r = r.WithContext(context.WithValue(r.Context(), middleware.UserIDKey, uid))
		rec := httptest.NewRecorder()
		core.GetTree(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
		}
		var body struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		out := map[string]apiTreeNode{}
		var walk func(raw json.RawMessage)
		walk = func(raw json.RawMessage) {
			var ns []apiTreeNode
			if len(raw) == 0 || json.Unmarshal(raw, &ns) != nil {
				return
			}
			for _, n := range ns {
				out[n.ID] = n
				walk(n.Children)
			}
		}
		walk(body.Data)
		return out
	}
	nx := tree(x)
	l, ok := nx[e.linie]
	if !ok || !l.Locked || !l.Under || l.Children != nil || l.Location != "" {
		t.Errorf("Nicht-Mitglied Linie: %+v (da: %v)", l, ok)
	}
	if _, ok := nx[e.presse]; ok {
		t.Error("Nicht-Mitglied: Presse im Baum")
	}
	if _, ok := nx[e.halle]; !ok {
		t.Error("Nicht-Mitglied: Halle fehlt")
	}
	nm := tree(m)
	if l := nm[e.linie]; l.Locked || !l.Under || l.Location != "Geheimort" {
		t.Errorf("Mitglied Linie: %+v", l)
	}
	if p, ok := nm[e.presse]; !ok || !p.Under || p.Locked {
		t.Errorf("Mitglied Presse: %+v (da: %v)", p, ok)
	}
	if nx := tree(""); !nx[e.linie].Locked {
		t.Error("ohne Person: Linie nicht gesperrt")
	}
}
