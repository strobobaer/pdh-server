package web

import (
	"os"
	"strings"
	"testing"
)

// „Passwort vergessen“ zählt je Absender (auth_origin.go), nicht je RemoteAddr: Hinter nginx oder
// Cloudflare wäre das sonst immer dieselbe Adresse – eine Person könnte allen die Anfrage sperren.
func TestPasswordForgotUsesSenderKey(t *testing.T) {
	b, err := os.ReadFile("password.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "func (h *Handler) LoginForgotPost(")
	j := strings.Index(s, "func (h *Handler) sendPasswordReset(")
	if i < 0 || j < i {
		t.Fatal("Funktionen nicht gefunden")
	}
	body := s[i:j]
	if strings.Contains(body, "clientIP(") || !strings.Contains(body, "senderKey(h.requestOrigin(r))") {
		t.Fatal("LoginForgotPost muss den Absender über senderKey(h.requestOrigin(r)) bestimmen")
	}
}
