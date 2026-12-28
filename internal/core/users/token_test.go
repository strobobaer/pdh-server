package users

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Zwei Anmeldungen desselben Benutzers in derselben Sekunde ergeben verschiedene Tokens –
// sonst zöge das Abmelden an einem Gerät auch das andere zurück (internal/web/session_revoke.go).
func TestIssueTokenIsUnique(t *testing.T) {
	s := &Service{jwtSecret: "test-geheim"}
	u := &User{ID: "u1", Role: Role("viewer")}
	a, err := s.IssueToken(u, time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.IssueToken(u, time.Hour, map[string]interface{}{"device": "d1"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.IssueToken(u, time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a == c {
		t.Fatal("zwei Tokens desselben Benutzers sind gleich")
	}
	for _, raw := range []string{a, b} {
		tok, err := jwt.Parse(raw, func(*jwt.Token) (interface{}, error) { return []byte("test-geheim"), nil })
		if err != nil {
			t.Fatal(err)
		}
		claims := tok.Claims.(jwt.MapClaims)
		if id, _ := claims["jti"].(string); len(id) != 24 || claims["sub"] != "u1" {
			t.Errorf("Token ohne Kennung oder Benutzer: %v", claims)
		}
	}
}

// Die Grenze TokensValidAfter kann kurz in der Zukunft liegen: Ein danach ausgestelltes Token gilt sofort (iat = Grenze),
// der Vorlauf ist aber begrenzt.
func TestIssueTokenRespectsLimit(t *testing.T) {
	s := &Service{jwtSecret: "test-geheim"}
	now := time.Now()
	for name, c := range map[string]struct {
		limit time.Time
		stale bool
	}{"nie gesetzt": {}, "vorbei": {limit: now.Add(-time.Hour)}, "nächste Sekunde": {limit: now.Truncate(time.Second).Add(time.Second)},
		"weit voraus": {limit: now.Add(time.Hour), stale: true}} {
		u := &User{ID: "u1", Role: Role("viewer")}
		if !c.limit.IsZero() {
			u.TokensValidAfter = &c.limit
		}
		raw, err := s.IssueToken(u, time.Hour, nil)
		if err != nil {
			t.Fatal(err)
		}
		tok, err := jwt.Parse(raw, func(*jwt.Token) (interface{}, error) { return []byte("test-geheim"), nil })
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		iat := int64(tok.Claims.(jwt.MapClaims)["iat"].(float64))
		if u.TokenStale(iat) != c.stale || iat < now.Unix() || iat > time.Now().Unix()+TokenLead {
			t.Errorf("%s: iat %d (jetzt %d)", name, iat, now.Unix())
		}
	}
}
