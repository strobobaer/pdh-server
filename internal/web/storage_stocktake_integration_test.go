//go:build integration

// Lagerort einer laufenden Inventur (0.82.103): weder löschen noch ausblenden – sonst bucht die
// Inventur Bestand an einen Ort, den niemand mehr sieht.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run StorageGoneStocktake ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/storage"
	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

// stAllNodes: Inventur ohne Prüfung der Rechte (nur für die Vorbereitung eines Tests).
func stAllNodes([]string) error { return nil }

func TestStorageGoneStocktake(t *testing.T) {
	e := newSREnv(t)
	ctx := context.Background()
	top := e.node("SG-Halle ", "lagerort", "", "")
	shelf := e.node("SG-Regal ", "regal", top, "")
	e.node("SG-Nachbar ", "regal", top, "")
	uid := e.person("sgst", "inventory.edit", "inventory.book", "inventory.admin")
	e.warm()
	s, _, err := e.h.inv.CreateStocktake(ctx, &inventory.CreateStocktakeInput{FromNodeID: shelf, ToNodeID: shelf}, uid, stAllNodes)
	e.must(err)

	rt := chi.NewRouter()
	rt.Post("/storage/{id}/delete-web", e.h.StorageDeleteWeb)
	rt.Post("/records/state/{module}/{id}", e.h.RecordStateWeb)
	rt.Mount("/api/v1/storage", storage.NewHandler(e.h.storage).Routes("test-secret"))
	e.h.jwtSecret, e.h.users = "test-secret", users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	chain := e.h.ChangeTrackingMiddleware(rt) // wie in main.go: fängt DELETE auf Stammdaten ab
	send := func(method, path string, form url.Values) *httptest.ResponseRecorder {
		r := e.req(method, path, uid, form)
		tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte("test-secret"))
		e.must(err)
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		w := httptest.NewRecorder()
		chain.ServeHTTP(w, r)
		return w
	}
	active := func(id string) (n int) {
		e.must(e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM storage_nodes WHERE id = $1::uuid AND active`, id).Scan(&n))
		return n
	}
	for _, id := range []string{top, shelf} { // der Ort selbst und ein Oberort
		for _, x := range []struct {
			name, method, path string
			form               url.Values
			code               int // 0 = Meldung im Baustein (200)
		}{
			{"Lagerverwaltung", "POST", "/storage/" + id + "/delete-web", url.Values{}, http.StatusConflict},
			{"Schnittstelle", "DELETE", "/api/v1/storage/" + id, nil, http.StatusConflict},
			{"deaktivieren", "POST", "/records/state/storage/" + id, url.Values{"action": {"deactivate"}}, 0},
			{"vormerken", "POST", "/records/state/storage/" + id, url.Values{"action": {"mark"}}, 0},
			{"sofort löschen", "POST", "/records/state/storage/" + id, url.Values{"action": {"delete_now"}}, 0},
		} {
			w := send(x.method, x.path, x.form)
			if (x.code != 0 && w.Code != x.code) || !strings.Contains(w.Body.String(), "SG-Regal") || !strings.Contains(w.Body.String(), "läuft die Inventur") {
				t.Errorf("%s: HTTP %d %.300s", x.name, w.Code, w.Body.String())
			}
			if active(top) != 1 || active(shelf) != 1 {
				t.Errorf("%s: der Lagerort ist weg oder ausgeblendet", x.name)
				e.exec(`UPDATE storage_nodes SET active = true WHERE id = ANY($1::uuid[])`, []string{top, shelf})
			}
			var n int
			e.must(e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM deletion_requests WHERE record_id = $1::uuid`, id).Scan(&n))
			if n != 0 {
				t.Errorf("%s: trotz Ablehnung vorgemerkt", x.name)
				e.exec(`DELETE FROM deletion_requests WHERE record_id = $1::uuid`, id)
			}
		}
	}
	// Bereinigungslauf: bleibt vorgemerkt („failed“ stellt runCleanup wieder auf „pending“)
	if status, note := e.h.cleanupOne(ctx, "storage", shelf); status != "failed" || !strings.Contains(note, "läuft die Inventur") || active(shelf) != 1 {
		t.Errorf("Bereinigung: %s, %s", status, note)
	}
	e.must(e.h.inv.CancelStocktake(ctx, s.ID, uid, "nur zum Testen angelegt", func(inventory.StocktakeCancelInfo) error { return nil }))
	t.Cleanup(func() {
		e.exec(`DELETE FROM deletion_requests WHERE record_id = ANY($1::uuid[])`, []string{top, shelf})
	})
	if w := send("DELETE", "/api/v1/storage/"+shelf, nil); w.Code != http.StatusAccepted || active(shelf) != 0 {
		t.Errorf("nach der Inventur vormerken: HTTP %d %s", w.Code, w.Body.String())
	}
	if w := send("POST", "/storage/"+top+"/delete-web", url.Values{}); w.Code >= 400 {
		t.Errorf("nach der Inventur: HTTP %d %s", w.Code, w.Body.String())
	}
	if active(top) != 0 || active(shelf) != 0 {
		t.Error("nach der Inventur nicht ausgeblendet")
	}
}
