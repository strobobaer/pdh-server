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
	t1, ok1 := l.charge("a", now)
	t2, ok2 := l.charge("a", now.Add(time.Minute))
	if !ok1 || !ok2 || !t1.Equal(t2) {
		t.Fatalf("beide Versuche im selben Fenster: %v %v %v %v", t1, ok1, t2, ok2)
	}
	if _, ok := l.charge("a", now); ok {
		t.Fatal("Grenze 2")
	}
	l.refundAt("a", t1)
	if _, ok := l.charge("a", now); !ok {
		t.Error("nach der Rücknahme muss wieder ein Versuch frei sein")
	}
	l.refundAt("unbekannt", t1) // ohne Fenster: nichts
	for i := 0; i < 5; i++ {
		l.refundAt("a", t1) // nie unter null
	}
	if l.hits["a"].n != 0 {
		t.Errorf("Zähler %d", l.hits["a"].n)
	}
}

// Die Rücknahme gilt nur für das Fenster, in dem die Buchung gezählt wurde: ist das Fenster inzwischen
// abgelaufen und ein neues begonnen, bleibt dessen Zähler unberührt.
func TestFeedLimiterRefundOnlyOwnWindow(t *testing.T) {
	l := newFeedLimiter(3, time.Hour)
	now := time.Now()
	old, _ := l.charge("a", now)
	later := now.Add(2 * time.Hour) // neues Fenster
	neu, ok := l.charge("a", later)
	if !ok || neu.Equal(old) {
		t.Fatalf("neues Fenster erwartet: %v %v", neu, ok)
	}
	l.refundAt("a", old) // Buchung des alten Fensters: darf das neue nicht anfassen
	if l.hits["a"].n != 1 {
		t.Errorf("Zähler des neuen Fensters %d, erwartet 1", l.hits["a"].n)
	}
	l.refundAt("a", neu)
	if l.hits["a"].n != 0 {
		t.Errorf("eigene Buchung nicht zurückgenommen: %d", l.hits["a"].n)
	}
	// guestTicket nimmt den Zähler des Begrenzers zurück, der gebucht hat – auch nach Austausch des Begrenzers
	old2 := feedGuestHourly
	feedGuestHourly = newFeedLimiter(5, time.Hour)
	defer func() { feedGuestHourly = old2 }()
	tk, ok := guestChargeAll()
	if !ok {
		t.Fatal("Buchung")
	}
	first := feedGuestHourly
	feedGuestHourly = newFeedLimiter(5, time.Hour)
	tk.refund()
	if first.hits["alle"].n != 0 || feedGuestHourly.hits["alle"] != nil {
		t.Errorf("Rücknahme am falschen Begrenzer: %d", first.hits["alle"].n)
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
