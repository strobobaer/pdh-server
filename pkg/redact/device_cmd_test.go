package redact

import (
	"strings"
	"testing"
)

// Befehlsformen: geschwärzt wird bis zum nächsten Leerraum, auch über Satzzeichen hinweg.
func TestDeviceCommandPunctuation(t *testing.T) {
	for _, in := range []string{
		"username a password 7 abc;Rest1",
		"enable secret 5 abc,Rest1",
		"tacacs-server key abc&Rest1",
		`key-string abc"Rest1`,
		"snmp-server community abc;Rest1 RO",
		"set psksecret abc'Rest1",
		"snmp-server host 192.0.2.10 Rest1Community",
		"snmp-server host 192.0.2.10 traps Rest1Community",
		"snmp-server host 192.0.2.10 informs Rest1Community",
		"snmp-server host 192.0.2.10 vrf mgmt informs Rest1Community",
	} {
		if got := Device(in); strings.Contains(got, "Rest1") {
			t.Errorf("%q -> %q", in, got)
		}
	}
	in := "snmp-server host 192.0.2.10 traps version 2c Rest1"
	if got := Device(in); got != "snmp-server host 192.0.2.10 traps version 2c ***" {
		t.Errorf("%q -> %q", in, got)
	}
}
