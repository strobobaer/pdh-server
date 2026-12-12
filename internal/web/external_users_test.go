package web

import (
	"testing"
	"time"

	"pdh/internal/core/users"
)

func TestExternalAllows(t *testing.T) {
	past := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	future := time.Now().AddDate(0, 0, 30)
	cases := []struct {
		name string
		u    *users.User
		card bool
		want bool
	}{
		{"normales Konto Kennwort", &users.User{}, false, true},
		{"normales Konto Karte", &users.User{}, true, true},
		{"nil", nil, false, true},
		{"nur Kennwort: Kennwort", &users.User{IsExternal: true, LoginMode: users.LoginPassword, ValidUntil: &future}, false, true},
		{"nur Kennwort: Karte", &users.User{IsExternal: true, LoginMode: users.LoginPassword, ValidUntil: &future}, true, false},
		{"nur Karte: Kennwort", &users.User{IsExternal: true, LoginMode: users.LoginCard, ValidUntil: &future}, false, false},
		{"nur Karte: Karte", &users.User{IsExternal: true, LoginMode: users.LoginCard, ValidUntil: &future}, true, true},
		{"beides", &users.User{IsExternal: true, LoginMode: users.LoginBoth}, true, true},
		{"abgelaufen Kennwort", &users.User{IsExternal: true, LoginMode: users.LoginBoth, ValidUntil: &past}, false, false},
		{"abgelaufen Karte", &users.User{IsExternal: true, LoginMode: users.LoginBoth, ValidUntil: &past}, true, false},
	}
	for _, c := range cases {
		if got, _ := externalAllows(c.u, c.card); got != c.want {
			t.Errorf("%s: %v, erwartet %v", c.name, got, c.want)
		}
	}
}
