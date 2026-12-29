package it

import (
	"net/netip"
	"strings"
)

// IPError: Die eingegebene IP-Adresse ist keine.
type IPError struct{ Value string }

func (e *IPError) Error() string {
	return "„" + e.Value + "“ ist keine gültige IP-Adresse (IPv4 oder IPv6 ohne Zone)."
}

// CheckIP prüft die IP-Adresse eines IT-Assets: leer, IPv4 oder IPv6. Eine Zone (fe80::1%eth0) gilt nur auf dem Rechner, der sie
// nennt, und wird abgelehnt. old ist der gespeicherte Wert – bleibt er unverändert, geht er auch dann durch, wenn er keine
// Adresse ist; sonst ließe sich an dem Gerät nichts anderes mehr speichern.
func CheckIP(in, old string) (string, error) {
	s := strings.TrimSpace(in)
	if s == "" || s == strings.TrimSpace(old) {
		return s, nil
	}
	if a, err := netip.ParseAddr(s); err != nil || a.Zone() != "" {
		return "", &IPError{s}
	}
	return s, nil
}
