//go:build integration

// Abteilungsgrenze des Administrators als Sicherheitsgrenze (0.82.284).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'AdminGate' ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
)

func init() { adminHomeCacheTTL = 0 }

func (e *atEnv) adminMode(mode string) {
	e.t.Helper()
	e.setting(adminHomeSetting, mode)
	adminHomeModeCache.Lock()
	adminHomeModeCache.val = ""
	adminHomeModeCache.Unlock()
}

func adminGateH(h *Handler) *Handler {
	h.jwtSecret = "gate-test-secret"
	return h
}

func adminGateToken(h *Handler, uid, role string) string {
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "role": role, "exp": time.Now().Add(time.Hour).Unix()})
	s, _ := tok.SignedString([]byte(h.jwtSecret))
	return s
}

func adminGateAPI(h *Handler, method, path, token string, cookie bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	if cookie {
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: token})
	} else {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	ok := false
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { ok = true })
	h.APIDepartmentScope(next).ServeHTTP(w, r)
	if ok {
		w.WriteHeader(http.StatusNoContent) // durchgelassen
	}
	return w
}

// Datensatz einer fremden Abteilung: Bearer und Cookie der Schnittstelle, alle Methoden.
func TestAdminGateAPI(t *testing.T) {
	e := newATEnv(t)
	h, u, _, dB, infA, infB := e.adminHome(t)
	adminGateH(h)
	tok := adminGateToken(h, u.ID, "admin")
	pathB := "/api/v1/infrastructure/" + infB
	pathA := "/api/v1/infrastructure/" + infA

	for _, m := range []string{"GET", "PUT", "DELETE"} {
		w := adminGateAPI(h, m, pathB, tok, false)
		if w.Code != http.StatusForbidden {
			t.Fatalf("Bearer %s fremd: %d", m, w.Code)
		}
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		if out["success"] != false || out["needs_unlock"] != false || out["error"] == "" {
			t.Fatalf("Bearer-Hinweis fehlt: %v", out)
		}
	}
	if w := adminGateAPI(h, "GET", pathA, tok, false); w.Code != http.StatusNoContent {
		t.Fatalf("Stammabteilung muss durch: %d", w.Code)
	}
	// Cookie: 403 mit Freigabe-Adresse, nach der Freigabe durch
	w := adminGateAPI(h, "GET", pathB, tok, true)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "/abteilung/freigeben") {
		t.Fatalf("Cookie fremd: %d %s", w.Code, w.Body.String())
	}
	adminHomeGrant(u.ID, tokenFingerprint(tok), dB)
	t.Cleanup(func() {
		adminHomeGrants.Lock()
		delete(adminHomeGrants.m, adminHomeGrantKey(u.ID, tokenFingerprint(tok), dB))
		adminHomeGrants.Unlock()
	})
	if w := adminGateAPI(h, "PUT", pathB, tok, true); w.Code != http.StatusNoContent {
		t.Fatalf("Cookie mit Freigabe: %d", w.Code)
	}
	// Bearer: Freigabe des Cookies gilt nicht
	if w := adminGateAPI(h, "GET", pathB, tok, false); w.Code != http.StatusForbidden {
		t.Fatalf("Bearer ohne Freigabe: %d", w.Code)
	}
	// report: unverändert
	e.adminMode("report")
	if w := adminGateAPI(h, "GET", pathB, tok, false); w.Code != http.StatusNoContent {
		t.Fatalf("report: %d", w.Code)
	}
	e.adminMode("on")
	// ohne Stammabteilung
	e.exec(`UPDATE users SET department_id = NULL WHERE id = $1::uuid`, u.ID)
	if w := adminGateAPI(h, "GET", pathB, tok, false); w.Code != http.StatusNoContent {
		t.Fatalf("ohne Stammabteilung: %d", w.Code)
	}
	// andere Rolle
	mgr := e.user("ahmgr", "manager", false)
	if w := adminGateAPI(h, "GET", pathB, adminGateToken(h, mgr, "manager"), false); w.Code != http.StatusNoContent {
		t.Fatalf("andere Rolle: %d", w.Code)
	}
}

// Schreibweg der Oberfläche auf einem fremden Datensatz.
func TestAdminGateWebWrite(t *testing.T) {
	e := newATEnv(t)
	h, u, _, _, infA, infB := e.adminHome(t)
	for _, m := range []string{"POST", "DELETE"} {
		w := httptest.NewRecorder()
		if !h.adminHomeGate(w, sessionReq(m, "/infrastructure/"+infB+"/edit", u, url.Values{"x": {"1"}}), u) || w.Code != http.StatusForbidden {
			t.Fatalf("%s fremd muss 403 sein: %d", m, w.Code)
		}
		if w.Header().Get("X-PDH-Error") == "" {
			t.Fatal("Hinweis für die Statusleiste fehlt")
		}
		w = httptest.NewRecorder()
		if h.adminHomeGate(w, sessionReq(m, "/infrastructure/"+infA+"/edit", u, url.Values{"x": {"1"}}), u) {
			t.Fatalf("eigene Abteilung %s darf durch", m)
		}
	}
	// Liste mit Filter auf fremde Anlage: Hinweis mit Link statt leerer Liste
	w := httptest.NewRecorder()
	if !h.adminHomeGate(w, sessionReq("GET", "/faults?infra="+infB, u, nil), u) || w.Code != http.StatusFound ||
		!strings.HasPrefix(w.Header().Get("Location"), "/abteilung/freigeben") {
		t.Fatalf("Listenfilter: %d %s", w.Code, w.Header().Get("Location"))
	}
	// report und ohne Stammabteilung: unverändert
	e.adminMode("report")
	if h.adminHomeGate(httptest.NewRecorder(), sessionReq("POST", "/infrastructure/"+infB+"/edit", u, url.Values{}), u) {
		t.Fatal("report darf nichts ändern")
	}
	e.adminMode("on")
	e.exec(`UPDATE users SET department_id = NULL WHERE id = $1::uuid`, u.ID)
	if h.adminHomeGate(httptest.NewRecorder(), sessionReq("POST", "/infrastructure/"+infB+"/edit", u, url.Values{}), u) {
		t.Fatal("ohne Stammabteilung darf nichts fragen")
	}
}

// Die zentrale Datensatzregel (hasPermRec) und das Lager folgen der Grenze.
func TestAdminGateCentralRuleAndStock(t *testing.T) {
	e := newATEnv(t)
	h, u, _, _, infA, infB := e.adminHome(t)
	ctx := sessionReq("GET", "/", u, nil).Context()
	if !h.adminHomeBlocksDepts(ctx, u.ID, "admin", []string{e.id(`SELECT department_id::text FROM infrastructure WHERE id = $1::uuid`, infB)}) {
		t.Fatal("fremde Abteilung muss gesperrt sein")
	}
	if h.adminHomeBlocksDepts(ctx, u.ID, "admin", []string{e.id(`SELECT department_id::text FROM infrastructure WHERE id = $1::uuid`, infA)}) {
		t.Fatal("Stammabteilung darf nicht sperren")
	}
	// ohne Anfrage-Akteur (Hintergrundlauf, Benachrichtigung): nie gesperrt
	if h.adminHomeBlocksDepts(context.Background(), u.ID, "admin", []string{"x"}) {
		t.Fatal("ohne Anfrage keine Sperre")
	}
	// Lager: nicht mehr „überall“
	all, deps, ok, err := h.permScopeOf(ctx, u, "inventory.view")
	if err != nil || !ok || all || len(deps) == 0 {
		t.Fatalf("Lagersicht muss begrenzt sein: all=%v deps=%v ok=%v err=%v", all, deps, ok, err)
	}
	if h.stockPermAll(sessionReq("GET", "/inventory", u, nil), "inventory.view") {
		t.Fatal("stockPermAll muss begrenzt sein")
	}
	e.adminMode("report")
	all, _, _, _ = h.permScopeOf(ctx, u, "inventory.view")
	if !all {
		t.Fatal("report: Lager unverändert")
	}
}

// Stammabteilung eines Administrators ändern: nur mit Verwaltungsrecht und frischem Kennwort.
func TestAdminGateDeptChangeGuard(t *testing.T) {
	e := newATEnv(t)
	h, u, _, dB, _, _ := e.adminHome(t)
	e.grant(u.ID, "system.manage_users", "", true)
	e.warm()
	target := &users.User{ID: u.ID, Role: users.Role("admin"), Department: "AHA"}
	// ohne Kennwort: abgelehnt
	if ok, msg := h.adminHomeDeptChangeGuard(sessionReq("POST", "/users/"+u.ID, u, url.Values{}), target, "AHB"); ok || msg == "" {
		t.Fatal("ohne Kennwort muss abgelehnt werden")
	}
	// mit richtigem Kennwort: erlaubt
	if ok, msg := h.adminHomeDeptChangeGuard(sessionReq("POST", "/users/"+u.ID, u, url.Values{"reauth_password": {adminHomePw}}), target, "AHB"); !ok {
		t.Fatalf("mit Kennwort erlaubt: %s", msg)
	}
	// gleiche Abteilung: nie eine Nachfrage
	if ok, _ := h.adminHomeDeptChangeGuard(sessionReq("POST", "/users/"+u.ID, u, url.Values{}), target, "aha"); !ok {
		t.Fatal("keine Änderung, keine Nachfrage")
	}
	// report: unverändert
	e.adminMode("report")
	if ok, _ := h.adminHomeDeptChangeGuard(sessionReq("POST", "/users/"+u.ID, u, url.Values{}), target, "AHB"); !ok {
		t.Fatal("report darf nichts ändern")
	}
	_ = dB
}
