//go:build integration

package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// J1 (Codex G4a): Der Ausweis einer Sitzung hat immer denselben Cookie-Wert; ob gesperrt ist, steht serverseitig
// (Datenbank, beide Server) und wird nur hochgestuft. Gleich, in welcher Reihenfolge der Browser die Antworten
// zweier Starts derselben Sitzung verarbeitet – der gültige Ausweis zeigt die Sperre.
func TestSaverStartPassIsOrderIndependent(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	uid := e.user("ssOrder", "viewer", false)
	tok := e.saverLogin(h, uid)
	tc := &http.Cookie{Name: "pdh_token", Value: tok}
	start := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.SaverStart(w, saverHTTP("POST", "/schoner/start", body, tc))
		return w
	}
	a := start(`{"gesperrt":false}`)
	b := start(`{"gesperrt":true}`)
	for name, w := range map[string]*httptest.ResponseRecorder{"A (abmelden)": a, "B (sperren)": b} {
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	ca, cb := cookieOf(a, "pdh_saver"), cookieOf(b, "pdh_saver")
	if ca == nil || cb == nil {
		t.Fatal("kein Ausweis")
	}
	if ca.Value != cb.Value {
		t.Fatal("beide Starts derselben Sitzung liefern verschiedene Ausweise")
	}
	// der Browser verarbeitet A zuletzt: der gültige Cookie ist der von A – er zeigt trotzdem die Sperre
	r := saverHTTP("GET", "/schoner", "", &http.Cookie{Name: "pdh_saver", Value: ca.Value})
	p, ok, _ := h.saverPassFrom(r)
	if !ok || !p.Locked(time.Now()) || p.LockUser != uid {
		t.Fatalf("Ausweis von A zeigt keine Sperre: %+v ok=%v", p, ok)
	}
	if !strings.Contains(b.Body.String(), `"gesperrt":true`) {
		t.Errorf("Antwort B %s", b.Body)
	}
	// nie herabgestuft: ein weiterer Start ohne Sperre lässt die Sperre stehen
	c := start(`{"gesperrt":false}`)
	if c.Code != http.StatusOK || !strings.Contains(c.Body.String(), `"gesperrt":true`) {
		t.Errorf("späterer Start ohne Sperre: %d %s", c.Code, c.Body)
	}
}

// J2 (Codex G4b): Antwortet der Server auf einen Start, dessen Token schon zurückgezogen ist, setzt oder löscht er das
// Sitzungs-Cookie nicht – eine inzwischen neu angemeldete Sitzung bleibt.
func TestSaverStartRepeatKeepsNewSession(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	uid := e.user("ssRepeat", "viewer", false)
	old := e.saverLogin(h, uid)
	w1 := httptest.NewRecorder()
	h.SaverStart(w1, saverHTTP("POST", "/schoner/start", `{"gesperrt":true}`, &http.Cookie{Name: "pdh_token", Value: old}))
	if w1.Code != http.StatusOK {
		t.Fatalf("erster Start: %d %s", w1.Code, w1.Body)
	}
	_ = e.saverLogin(h, uid) // neue Anmeldung (anderes Fenster)
	w2 := httptest.NewRecorder()
	h.SaverStart(w2, saverHTTP("POST", "/schoner/start", `{"gesperrt":false}`, &http.Cookie{Name: "pdh_token", Value: old}))
	if w2.Code != http.StatusOK {
		t.Fatalf("Wiederholung: %d %s", w2.Code, w2.Body)
	}
	for _, c := range w2.Result().Cookies() {
		if c.Name != "pdh_saver" {
			t.Errorf("Wiederholung setzt oder löscht %s", c.Name)
		}
	}
	if c := cookieOf(w2, "pdh_saver"); c == nil || c.Value != cookieOf(w1, "pdh_saver").Value {
		t.Error("Wiederholung liefert einen anderen Ausweis")
	}
	// ein beim Abmelden zurückgezogenes Token (kein Start) bekommt weiter 401
	other := e.saverLogin(h, uid)
	e.must(h.revokeSessionFP(e.ctx, tokenFingerprint(other), uid, time.Now().Add(time.Hour)))
	w3 := httptest.NewRecorder()
	h.SaverStart(w3, saverHTTP("POST", "/schoner/start", `{"gesperrt":false}`, &http.Cookie{Name: "pdh_token", Value: other}))
	if w3.Code != http.StatusUnauthorized {
		t.Errorf("nach Abmelden: %d, want 401", w3.Code)
	}
}
