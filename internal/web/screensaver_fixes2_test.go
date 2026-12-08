package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
)

// G3: Die Probe der Sitzung nennt den Beginn der Sitzung (iat des Tokens) und die Serverzeit – daran erkennt die
// lokale Ebene, ob nach dem Sperrbeginn neu angemeldet wurde. Ohne Token kein Beginn.
func TestAdminToolsActiveNamesSessionStart(t *testing.T) {
	h := &Handler{jwtSecret: "test-geheim"}
	iat := time.Now().Add(-10 * time.Minute).Unix()
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": "u-1", "iat": iat, "exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString([]byte(h.jwtSecret))
	if err != nil {
		t.Fatal(err)
	}
	ask := func(cookie string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/admin-tools/active", nil)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "pdh_token", Value: cookie})
		}
		req = req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: "u-1", Role: users.RoleViewer}))
		rec := httptest.NewRecorder()
		h.AdminToolsActive(rec, req)
		var got map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := ask(tok)
	if got["since"] != float64(iat) {
		t.Errorf("since = %v, want %d", got["since"], iat)
	}
	now, _ := got["now"].(float64)
	if d := time.Since(time.UnixMilli(int64(now))); d < -2*time.Second || d > 5*time.Second {
		t.Errorf("now = %v weicht von der Serverzeit ab (%v)", got["now"], d)
	}
	if _, ok := ask("")["since"]; ok {
		t.Error("ohne Token ein Beginn der Sitzung")
	}
	if _, ok := ask("kein-token")["since"]; ok {
		t.Error("mit ungültigem Token ein Beginn der Sitzung")
	}
}

// G7 (Codex F12): mayGrantIn – die Prüfung unter der Zeilensperre des Profils – liest nur den RBAC-Zwischenspeicher
// im Speicher und belegt nie eine Verbindung: Handler ohne Datenbank und RBAC ohne Repository (jeder Zugriff
// darauf stürzte ab) beantworten sie – auch bei leerem Zwischenspeicher.
func TestMayGrantInNeedsNoConnection(t *testing.T) {
	h := &Handler{rbac: rbac.NewService(nil)}
	u := &users.User{ID: "u-1", Role: users.RoleManager}
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", u))
	if h.mayGrantIn(req, "dashboard.view", "d-1") {
		t.Error("leerer Zwischenspeicher: Recht darf nicht gelten")
	}
	admin := req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: "u-2", Role: users.RoleAdmin}))
	if !h.mayGrantIn(admin, "dashboard.view", "d-1") {
		t.Error("Administrator darf immer")
	}
}
