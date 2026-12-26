package redact

import (
	"strings"
	"testing"
)

// Schreibweisen aus der Prüfung: Kein „Geheim…“ darf stehen bleiben.
func TestDeviceCases(t *testing.T) {
	for _, in := range []string{
		"username bob secret Geheim1",
		"username bob privilege 15 secret 5 Geheim1",
		"username bob password Geheim1",
		"enable password Geheim1",
		"enable secret level 15 9 Geheim1",
		"tacacs-server key Geheim1",
		"tacacs-server host 10.0.0.1 key 7 Geheim1",
		"radius server x key Geheim1",
		"radius-server host 10.0.0.1 auth-port 1812 key Geheim1",
		"crypto isakmp key Geheim1 address 10.0.0.1",
		"crypto isakmp key 6 Geheim1 address 10.0.0.1",
		"key-string Geheim1",
		"key-string 7 Geheim1",
		"snmp-server host 10.0.0.1 version 2c Geheim1",
		"snmp-server host 10.0.0.1 vrf mgmt traps version 3 priv Geheim1",
		"snmp-server user a g v3 auth sha Geheim1 priv aes 128 Geheim2",
		"wpa_passphrase=Geheim1",
		"x_passphrase=Geheim1",
		`{"psk":"Geheim1"}`,
		`{"key": "Geheim1"}`,
		`{"x_passphrase":"Geheim1"}`,
		"community name: Geheim1",
		"community name Geheim1",
		"wpa-psk ascii 0 Geheim1",
		"authentication-key 1 md5 Geheim1",
		"ip ospf message-digest-key 1 md5 7 Geheim1",
		`password="Geheim1 Geheim2"`,
		`password='Geheim1 Geheim2'`,
		`set password "Geheim1 Geheim2"`,
		"password: Geheim1",
	} {
		got := Device(in)
		if strings.Contains(got, "Geheim") {
			t.Errorf("%q -> %q", in, got)
		}
		if again := Device(got); strings.Contains(again, "Geheim") {
			t.Errorf("zweimal: %q -> %q", got, again)
		}
	}
	for _, in := range []string{
		"Failed password for root from 10.0.0.1 port 22 ssh2",
		"Failed password for invalid user admin from 10.0.0.1",
		"Accepted publickey for root",
		"SSH2 key exchange completed",
		"Link up on port 3",
	} {
		if got := Device(in); got != in {
			t.Errorf("%q verändert zu %q", in, got)
		}
	}
	for _, in := range []string{`password="Geheim1 Geheim2"`, `{"password":"Geheim1 Geheim2","user":"bob"}`} {
		if got := Secrets(in); strings.Contains(got, "Geheim") || strings.Contains(in, "bob") && !strings.Contains(got, "bob") {
			t.Errorf("Server-Protokoll: %q -> %q", in, got)
		}
	}
}
