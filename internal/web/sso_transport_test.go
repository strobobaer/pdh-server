package web

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"testing"
)

// Muss 2: Endpunkte nur über https und auf dem Host des Ausstellers; http nur für Loopback.
func TestSSOEndpointOK(t *testing.T) {
	cases := []struct {
		issuer, ep string
		ok         bool
	}{
		{"https://login.microsoftonline.com/t/v2.0", "https://login.microsoftonline.com/t/oauth2/v2.0/token", true},
		{"https://login.microsoftonline.com/t/v2.0", "http://login.microsoftonline.com/t/token", false},
		{"https://login.microsoftonline.com/t/v2.0", "https://evil.example/token", false},
		{"https://idp.firma.test/realms/x", "http://idp.firma.test/token", false},
		{"https://idp.firma.test/realms/x", "http://10.0.0.5/token", false},
		{"http://10.0.0.5/realms/x", "http://10.0.0.5/token", false},
		{"http://localhost:8180/realms/x", "http://localhost:8180/token", true},
		{"http://127.0.0.1:8180/realms/x", "http://127.0.0.1:8180/token", true},
		{"http://[::1]:8180/realms/x", "http://[::1]:8180/token", true},
		{"https://accounts.google.com", "https://oauth2.googleapis.com/token", true},
		{"https://accounts.google.com", "https://evil.example/token", false},
		{"https://idp.firma.test", "https://user:pw@idp.firma.test/token", false},
	}
	for _, c := range cases {
		if got := ssoEndpointOK(c.issuer, c.ep); got != c.ok {
			t.Errorf("ssoEndpointOK(%q, %q) = %v, erwartet %v", c.issuer, c.ep, got, c.ok)
		}
	}
}

// Muss 4: nur echte Erreichbarkeitsfehler zählen als Ausfall.
func TestSSONetworkErrClassification(t *testing.T) {
	if !ssoNetworkErr(errSSONoConnect) || !ssoNetworkErr(&net.OpError{Op: "dial"}) || !ssoNetworkErr(context.DeadlineExceeded) {
		t.Error("Verbindungs- und Zeitfehler müssen als Ausfall zählen")
	}
	for name, err := range map[string]error{
		"verbotenes Ziel":  errSSOBlockedTarget,
		"Zertifikat":       x509.UnknownAuthorityError{},
		"Hostname":         x509.HostnameError{},
		"sonstiger Fehler": errors.New("irgendwas"),
		"nil":              nil,
	} {
		if ssoNetworkErr(err) {
			t.Errorf("%s darf kein Ausfall sein", name)
		}
	}
}
