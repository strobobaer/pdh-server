package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
)

// reauthToken baut ein Sitzungs-Token wie IssueToken, mit frei wählbaren Angaben.
func reauthToken(t *testing.T, secret string, claims jwt.MapClaims) string {
	t.Helper()
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// Sicherheitsprüfung Punkt 1: Nur eine frische, volle Sitzung mit Kennwort oder SSO gilt als Bestätigung.
func TestFreshLogin(t *testing.T) {
	now := time.Now().Truncate(time.Second) // echte Zeit: die JWT-Bibliothek prüft „exp“ gegen die Uhr
	h := &Handler{jwtSecret: "test-geheim", authNowFn: func() time.Time { return now }}
	u := &users.User{ID: "u-1", Role: "admin"}
	base := func() jwt.MapClaims {
		return jwt.MapClaims{"sub": "u-1", "role": "admin", "iat": now.Add(-2 * time.Minute).Unix(),
			"exp": now.Add(time.Hour).Unix(), "jti": "x", "amr": "pwd"}
	}
	req := func(c jwt.MapClaims, extra ...*http.Cookie) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/account/sso/link", nil)
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: reauthToken(t, "test-geheim", c)})
		for _, e := range extra {
			r.AddCookie(e)
		}
		return r
	}
	with := func(k string, v any) jwt.MapClaims { c := base(); c[k] = v; return c }
	if !h.freshLogin(req(base()), u) {
		t.Fatal("frische Kennwort-Sitzung muss gelten")
	}
	sso := base()
	sso["amr"], sso["sso"] = "sso", "prov-1"
	if !h.freshLogin(req(sso), u) {
		t.Fatal("frische SSO-Sitzung muss gelten")
	}
	for name, c := range map[string]jwt.MapClaims{
		"Karte":             with("amr", "card"),
		"gemerktes Gerät":   with("amr", "remember"),
		"ohne Angabe":       with("amr", ""),
		"Override":          with("override", true),
		"Leitstand":         with("board_visit", true),
		"Gerät":             with("device", "dev-1"),
		"Terminal-Sitzung":  with("tsess", "ts-1"),
		"zu alt":            with("iat", now.Add(-11*time.Minute).Unix()),
		"aus der Zukunft":   with("iat", now.Add(5*time.Minute).Unix()),
		"ohne iat":          with("iat", 0),
		"anderes Konto":     with("sub", "u-2"),
		"SSO aus Nextcloud": func() jwt.MapClaims { c := with("amr", "sso"); c["sso"] = "nextcloud"; return c }(),
		"SSO ohne Anbieter": with("amr", "sso"),
		"zweckgebunden":     with("scope", "complete"),
	} {
		if h.freshLogin(req(c), u) {
			t.Errorf("%s: darf nicht als frisch gelten", name)
		}
	}
	if h.freshLogin(req(base(), &http.Cookie{Name: "pdh_return_token", Value: "x"}), u) {
		t.Error("Person über einem Systembenutzer darf nicht als frisch gelten")
	}
	if h.freshLogin(req(base()), &users.User{ID: "u-1", IsSystemUser: true}) {
		t.Error("Systembenutzer darf nicht als frisch gelten")
	}
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.AddCookie(&http.Cookie{Name: "pdh_token", Value: reauthToken(t, "anderes-geheim", base())})
	if h.freshLogin(r, u) {
		t.Error("fremd signiertes Token darf nicht gelten")
	}
	if h.freshLogin(httptest.NewRequest(http.MethodPost, "/", nil), u) {
		t.Error("ohne Sitzung darf nichts gelten")
	}
}

// Sicherheitsprüfung Punkt 1: ein erstes Kennwort aus einer frischen Sitzung geht, aus einer Kartensitzung nicht.
func TestCheckCurrentPasswordFirstPasswordFresh(t *testing.T) {
	h, _, _ := authTestHandler(t)
	now := time.Now()
	h.authNowFn = func() time.Time { return now }
	h.jwtSecret = "test-geheim"
	none := &users.User{ID: "u-leer"}
	mk := func(amr string) *http.Request {
		r := insideReq("10.10.20.5")
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: reauthToken(t, "test-geheim", jwt.MapClaims{
			"sub": "u-leer", "iat": now.Add(-time.Minute).Unix(), "exp": now.Add(time.Hour).Unix(), "amr": amr})})
		return r
	}
	if out := h.checkCurrentPassword(mk("pwd"), none, ""); !out.OK {
		t.Fatalf("frische Sitzung: %+v", out)
	}
	if out := h.checkCurrentPassword(mk("card"), none, ""); out.OK || !out.Place() || out.Msg != msgFreshLogin {
		t.Fatalf("Kartensitzung: %+v", out)
	}
	if out := h.checkCurrentPassword(insideReq("10.10.20.5"), nil, "egal"); out.OK {
		t.Fatalf("ohne Konto: %+v", out)
	}
}
