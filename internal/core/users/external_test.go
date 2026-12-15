package users

import (
	"testing"
	"time"
)

func TestExternalExpiredUsesLocalDay(t *testing.T) {
	old := now
	defer func() { now = old }()
	now = func() time.Time { return time.Date(2026, 12, 12, 0, 30, 0, 0, time.Local) }
	day := func(d int) *time.Time { v := time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC); return &v }
	cases := []struct {
		name string
		u    *User
		want bool
	}{
		{"ohne Einsatzende", &User{IsExternal: true}, false},
		{"gestern", &User{IsExternal: true, ValidUntil: day(11)}, true},
		{"heute: noch gültig", &User{IsExternal: true, ValidUntil: day(12)}, false},
		{"morgen", &User{IsExternal: true, ValidUntil: day(13)}, false},
	}
	for _, c := range cases {
		if got := c.u.Expired(); got != c.want {
			t.Errorf("%s: Expired=%v, erwartet %v", c.name, got, c.want)
		}
	}
	var nilUser *User
	if nilUser.Expired() {
		t.Error("nil darf nicht abgelaufen sein")
	}
}

func TestExternalLoginModes(t *testing.T) {
	cases := []struct {
		u          *User
		pass, card bool
	}{
		{&User{}, true, true}, // normales Konto: nie eingeschränkt
		{&User{LoginMode: LoginCard}, true, true},
		{&User{IsExternal: true, LoginMode: LoginPassword}, true, false},
		{&User{IsExternal: true, LoginMode: LoginCard}, false, true},
		{&User{IsExternal: true, LoginMode: LoginBoth}, true, true},
		{&User{IsExternal: true, LoginMode: ""}, false, false}, // unbekannte Art: nichts erlaubt
	}
	for i, c := range cases {
		if c.u.AllowsPassword() != c.pass || c.u.AllowsCard() != c.card {
			t.Errorf("Fall %d: Kennwort=%v Karte=%v, erwartet %v/%v", i, c.u.AllowsPassword(), c.u.AllowsCard(), c.pass, c.card)
		}
	}
	if !ValidLoginMode("both") || ValidLoginMode("x") || ValidLoginMode("") {
		t.Error("ValidLoginMode falsch")
	}
}
