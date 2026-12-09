package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/rbac"
)

// Schlussprüfung 0.82.138, Runde 3: Prüfungen ohne Datenbank.

func TestFeedLimiterRefund(t *testing.T) {
	l := newFeedLimiter(2, time.Hour)
	now := time.Now()
	if !l.allow("a", now) || !l.allow("a", now) || l.allow("a", now) {
		t.Fatal("Grenze 2")
	}
	l.refund("a")
	if !l.allow("a", now) {
		t.Error("nach der Rücknahme muss wieder ein Versuch frei sein")
	}
	l.refund("unbekannt") // ohne Fenster: nichts
	l.refund("a")
	l.refund("a")
	l.refund("a") // nie unter null
	if l.hits["a"].n != 0 {
		t.Errorf("Zähler %d", l.hits["a"].n)
	}
}

// userLikeSegment: Pfadteile, hinter denen die Kennung eines Kontos steht.
func userLikeSegment(s string) bool {
	// Mitgliedschaften (Chat-Teams, Projekte, Schichtzuordnung) ändern das Konto nicht und fehlen hier mit Absicht.
	for _, k := range []string{"users", "user", "people", "persons", "person", "accounts", "account", "benutzer", "personen", "konten", "staff", "employees"} {
		if strings.EqualFold(s, k) {
			return true
		}
	}
	return false
}

// Alle ändernden Wege, die in der Oberfläche oder unter /api/v1 eine Kennung hinter einem Pfadteil wie
// users/people/accounts tragen, nennen das Gast-Konto für den Schutz: Wird ein neuer Weg mit anderem
// Namen eingehängt, schlägt dieser Test an.
func TestGuestAccountGuardCoversAllAccountRoutes(t *testing.T) {
	type route struct{ method, path string }
	var found []route
	walk := func(prefix string) func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		return func(method, rt string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
			if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
				return nil
			}
			segs := strings.Split(strings.TrimSuffix(prefix+rt, "/*"), "/")
			for i := 1; i < len(segs); i++ {
				if strings.HasPrefix(segs[i], "{") && userLikeSegment(segs[i-1]) {
					p := append([]string{}, segs...)
					p[i] = pdhGuestUserID
					for j := range p { // übrige Platzhalter belegen
						if strings.HasPrefix(p[j], "{") {
							p[j] = "00000000-0000-4000-8000-000000000001"
						}
					}
					found = append(found, route{method, strings.Join(p, "/")})
				}
			}
			return nil
		}
	}
	if err := chi.Walk((&Handler{}).Routes(), walk("")); err != nil {
		t.Fatal(err)
	}
	web := len(found)
	_, root, mounts := newAPIV1(nil, rbac.NewService(nil))
	for p, m := range mounts {
		if err := chi.Walk(m, walk("/api/v1"+p)); err != nil {
			t.Fatal(err)
		}
	}
	if web < 10 || len(found)-web < 1 {
		t.Fatalf("zu wenige Wege gefunden (Oberfläche %d, Schnittstelle %d) – der Wächter prüft nichts mehr", web, len(found)-web)
	}
	guard := GuestAccountGuardMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for i, rt := range found {
		rec := httptest.NewRecorder()
		guard.ServeHTTP(rec, httptest.NewRequest(rt.method, rt.path, nil))
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s: nicht durch den Schutz abgedeckt (%d)", rt.method, rt.path, rec.Code)
		}
		if i >= web { // Schnittstelle: auch durch die echte Kette (Sperren aus main.go) bis zur Ablehnung
			rec := httptest.NewRecorder()
			root.ServeHTTP(rec, httptest.NewRequest(rt.method, rt.path, nil))
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s %s in der Kette: %d", rt.method, rt.path, rec.Code)
			}
		}
	}
}
