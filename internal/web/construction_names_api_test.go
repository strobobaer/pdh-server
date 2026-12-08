package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// TestAPIDepartmentScopeNamesNoGrowth (K1 der Prüfung von Aufgabe 7): Die einmal gebaute Middleware
// darf die Hülle constructionNamesAPI nicht dauerhaft um ganz /api/v1 legen. Gezählt wird, wie oft der
// Stand der Anlagen im Bau je Anfrage gelesen wird (jede Hülle liest ihn einmal): auf einem passenden
// Weg immer gleich oft, auf einem fremden Weg nie – auch nach vielen und parallelen Anfragen.
func TestAPIDepartmentScopeNamesNoGrowth(t *testing.T) {
	const secret = "k1-geheim"
	h := &Handler{jwtSecret: secret}
	var reads atomic.Int64
	snap := &constructionSnapshot{
		Infra:  map[string]constructionInfo{"00000000-0000-0000-0000-0000000000b1": {ProjectID: "p", RootID: "00000000-0000-0000-0000-0000000000b1"}},
		People: map[string]map[string]bool{}, Lead: map[string]string{}, Name: map[string]string{},
	}
	h.construction = &constructionCache{
		load: func(context.Context) (*constructionSnapshot, error) { return snap, nil },
		now:  func() time.Time { reads.Add(1); return time.Now() },
	}

	var buffered atomic.Int64 // Antworten des fremden Wegs, die durch einen Puffer liefen
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := w.(*bufferWriter); ok && r.URL.Path == "/api/v1/fremd" {
			buffered.Add(1)
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mw := h.APIDepartmentScope(inner)
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": "u1", "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	call := func(path string) int64 {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		before := reads.Load()
		mw.ServeHTTP(httptest.NewRecorder(), req)
		return reads.Load() - before
	}
	const named = "/api/v1/maintenance/plans/00000000-0000-0000-0000-0000000000c1"
	call(named) // erstes Laden des Stands (liest die Uhr zweimal)
	first := call(named)
	if first == 0 {
		t.Fatal("passender Weg liest den Stand nicht (Hülle fehlt)")
	}
	for i := 0; i < 20; i++ {
		if n := call(named); n != first {
			t.Fatalf("Anfrage %d: Stand %d-mal gelesen statt %d – die Hülle wächst", i+3, n, first)
		}
	}
	if n := call("/api/v1/fremd"); n != 0 {
		t.Errorf("fremder Weg: Stand %d-mal gelesen – er läuft durch die Hülle der Wartungsnamen", n)
	}
	// parallel (mit -race: kein gemeinsamer Schreibzugriff)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p := named
			if i%2 == 1 {
				p = "/api/v1/fremd"
			}
			req := httptest.NewRequest(http.MethodGet, p, nil)
			req.Header.Set("Authorization", "Bearer "+tok)
			mw.ServeHTTP(httptest.NewRecorder(), req)
		}(i)
	}
	wg.Wait()
	if n := call(named); n != first {
		t.Errorf("nach parallelen Anfragen: Stand %d-mal gelesen statt %d", n, first)
	}
	if n := call("/api/v1/fremd"); n != 0 {
		t.Errorf("nach parallelen Anfragen: fremder Weg liest den Stand %d-mal", n)
	}
	if b := buffered.Load(); b != 0 {
		t.Errorf("fremder Weg %d-mal gepuffert", b)
	}
}
