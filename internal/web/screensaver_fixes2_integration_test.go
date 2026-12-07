//go:build integration

package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// G4: Zwei überlappende Starts derselben Sitzung (beide ohne Ausweis im Cookie) – die Sperre geht nicht verloren,
// gleich welche Antwort der Browser zuletzt verarbeitet. Der zweite Start wartet auf den ersten und bekommt dessen
// Ausweis (bzw. einen mit Sperre, wenn nur er sperren will).
func TestSaverStartOverlappingSameSession(t *testing.T) {
	run := func(t *testing.T, firstLock, secondLock bool) (w1, w2 *httptest.ResponseRecorder) {
		e := newATEnv(t)
		h := e.saverH()
		e.setting("screensaver.on", "true")
		uid := e.user("ssOverlap", "viewer", false)
		tok := e.saverLogin(h, uid)
		fp := tokenFingerprint(tok)
		var once sync.Once
		saverStartHold = func(k string) {
			if k != fp {
				return
			}
			once.Do(func() { // der erste Start hält inne, bis der zweite angemeldet ist
				for i := 0; i < 400 && saverStartGate.refs(fp) < 2; i++ {
					time.Sleep(5 * time.Millisecond)
				}
			})
		}
		t.Cleanup(func() { saverStartHold = nil })
		body := func(b bool) string {
			if b {
				return `{"gesperrt":true}`
			}
			return `{"gesperrt":false}`
		}
		w1, w2 = httptest.NewRecorder(), httptest.NewRecorder()
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			h.SaverStart(w1, saverHTTP("POST", "/schoner/start", body(firstLock), &http.Cookie{Name: "pdh_token", Value: tok}))
		}()
		// der zweite erst, wenn der erste in der Sperre steht
		for i := 0; i < 400 && saverStartGate.refs(fp) < 1; i++ {
			time.Sleep(5 * time.Millisecond)
		}
		go func() {
			defer wg.Done()
			h.SaverStart(w2, saverHTTP("POST", "/schoner/start", body(secondLock), &http.Cookie{Name: "pdh_token", Value: tok}))
		}()
		wg.Wait()
		for i, w := range []*httptest.ResponseRecorder{w1, w2} {
			if w.Code != http.StatusOK {
				t.Fatalf("Start %d: %d %s", i+1, w.Code, w.Body)
			}
		}
		for i, w := range []*httptest.ResponseRecorder{w1, w2} {
			c := cookieOf(w, "pdh_saver")
			if c == nil {
				t.Fatalf("Start %d: kein Ausweis", i+1)
			}
			if _, ok := h.parseSaverPass(c.Value); !ok {
				t.Errorf("Start %d: Ausweis ungültig", i+1)
			}
		}
		return w1, w2
	}
	t.Run("erster sperrt, zweiter meldet ab: beide Antworten sperren mit demselben Ausweis", func(t *testing.T) {
		w1, w2 := run(t, true, false)
		if !strings.Contains(w2.Body.String(), `"gesperrt":true`) {
			t.Errorf("zweite Antwort %s, want gesperrt", w2.Body)
		}
		if a, b := cookieOf(w1, "pdh_saver"), cookieOf(w2, "pdh_saver"); a.Value != b.Value {
			t.Error("zweiter Start liefert einen anderen Ausweis als der erste")
		}
	})
	t.Run("erster meldet ab, zweiter sperrt: die letzte Antwort sperrt", func(t *testing.T) {
		_, w2 := run(t, false, true)
		if !strings.Contains(w2.Body.String(), `"gesperrt":true`) {
			t.Errorf("zweite Antwort %s, want gesperrt", w2.Body)
		}
	})
}
