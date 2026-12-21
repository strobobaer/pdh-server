package web

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Der Knopf „Passwort ändern“ im Benutzermenü: in beiden Rahmen nur mit lokalem Passwort.
func TestUserMenuPasswordButton(t *testing.T) {
	for _, newFrame := range []bool{false, true} {
		d := frameTestData(newFrame)
		if out := renderFrameForTest(t, "server_config", d); strings.Contains(out, `href="/account/password"`) {
			t.Errorf("newFrame=%v: Knopf ohne CanChangePassword sichtbar", newFrame)
		}
		d.CanChangePassword = true
		if out := renderFrameForTest(t, "server_config", d); !strings.Contains(out, `href="/account/password"`) {
			t.Errorf("newFrame=%v: Knopf fehlt", newFrame)
		}
	}
}

func TestCanChangeOwnPassword(t *testing.T) {
	ok := &users.User{ID: "u1", PasswordHash: "x"}
	cases := []struct {
		name string
		u    *users.User
		ovr  bool
		want bool
	}{
		{"lokales Passwort", ok, false, true},
		{"nur Karte/SSO", &users.User{ID: "u2"}, false, false},
		{"Systembenutzer", &users.User{ID: "u3", PasswordHash: "x", IsSystemUser: true}, false, false},
		{"Gast", &users.User{}, false, false},
		{"Override-Sitzung", ok, true, false},
		{"niemand", nil, false, false},
	}
	for _, c := range cases {
		if got := canChangeOwnPassword(c.u, c.ovr); got != c.want {
			t.Errorf("%s: %v, erwartet %v", c.name, got, c.want)
		}
	}
}

func renderLoginForTest(t *testing.T, d LoginData) string {
	t.Helper()
	c, err := loadTestTemplates(t).Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "login.gohtml")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, "login.gohtml", d); err != nil {
		t.Fatalf("login render: %v", err)
	}
	return buf.String()
}

// Die Maske ist die des Pflichtwechsels: im angemeldeten Zustand mit aktuellem Passwort und Abbrechen.
func TestLoginChangeMaskSelf(t *testing.T) {
	render := func(self bool) string {
		d := LoginData{Mode: "change", Self: self, Next: "/tickets", Lang: defaultLang}
		return renderLoginForTest(t, d)
	}
	self := render(true)
	for _, want := range []string{`action="/account/password"`, `name="current"`, `href="/tickets"`, `name="password2"`} {
		if !strings.Contains(self, want) {
			t.Errorf("Maske (Menü) ohne %s", want)
		}
	}
	forced := render(false)
	if !strings.Contains(forced, `action="/login/change"`) || strings.Contains(forced, `name="current"`) {
		t.Error("Pflichtwechsel verändert")
	}
}
