package redact

import (
	"strings"
	"testing"
)

func TestSecretsAndDevice(t *testing.T) {
	for _, in := range []string{
		"password=Geheim1", "token: Geheim1", "Authorization: Bearer Geheim1abcdefg", "https://u:Geheim1@host/x",
	} {
		if got := Secrets(in); strings.Contains(got, "Geheim1") {
			t.Errorf("%q -> %q", in, got)
		}
	}
	for _, in := range []string{
		"username admin password 7 Geheim1", "enable secret 5 Geheim1", "snmp-server community Geheim1 RO",
		"set psksecret Geheim1", "wpa-psk Geheim1", "pre-shared-key Geheim1", "key=Geheim1 psk=Geheim1", "community=Geheim1", "pwd=Geheim1",
	} {
		if got := Device(in); strings.Contains(got, "Geheim1") {
			t.Errorf("%q -> %q", in, got)
		}
	}
	// gewöhnliche Meldungen bleiben lesbar
	for _, in := range []string{"Failed password for root from 10.0.0.1", "public key accepted", "Link up on port 3", "secret store ready"} {
		if got := Device(in); got != in {
			t.Errorf("%q verändert zu %q", in, got)
		}
	}
}
