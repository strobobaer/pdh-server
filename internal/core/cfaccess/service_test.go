package cfaccess

import (
	"context"
	"errors"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

// Dienst-Token: common_name statt Person. Person und Dienst-Token gelten nie für den jeweils anderen Zweck.
func TestVerifyService(t *testing.T) {
	v, _, k, now := setup(t)
	ctx := context.Background()
	service := func(change func(jwt.MapClaims)) string {
		c := good(*now)
		delete(c, "email")
		c["sub"], c["common_name"] = "", "c1.access"
		if change != nil {
			change(c)
		}
		return sign(t, k, "k1", c)
	}
	c, err := v.VerifyService(ctx, service(nil), "aud1")
	if err != nil || c.Service != "c1.access" || c.Email != "" || !c.Until.After(*now) {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := v.Verify(ctx, service(nil), "aud1"); !errors.Is(err, ErrInvalid) {
		t.Error("Dienst-Token gilt als Person")
	}
	for name, tok := range map[string]string{
		"Person":           sign(t, k, "k1", good(*now)),
		"mit Adresse":      service(func(c jwt.MapClaims) { c["email"] = "a@b.de" }),
		"mit Person":       service(func(c jwt.MapClaims) { c["sub"] = "s1" }),
		"ohne Namen":       service(func(c jwt.MapClaims) { delete(c, "common_name") }),
		"andere Anwendung": service(func(c jwt.MapClaims) { c["aud"] = "aud2" }),
		"andere Art":       service(func(c jwt.MapClaims) { c["type"] = "org" }),
		"abgelaufen":       service(func(c jwt.MapClaims) { c["exp"] = now.Unix() - 600 }),
	} {
		if _, err := v.VerifyService(ctx, tok, "aud1"); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := v.VerifyService(ctx, "", "aud1"); !errors.Is(err, ErrMissing) {
		t.Error(err)
	}
}
