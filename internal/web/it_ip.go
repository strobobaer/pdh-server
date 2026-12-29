package web

import (
	"net/netip"
	"strings"
)

// itIPInput prüft die IP-Adresse eines IT-Assets: leer, IPv4 oder IPv6. old ist der gespeicherte Wert – bleibt er unverändert,
// geht er auch dann durch, wenn er keine Adresse ist; sonst ließe sich an dem Gerät nichts anderes mehr speichern.
func itIPInput(in, old string) (string, error) {
	s := strings.TrimSpace(in)
	if s == "" || s == strings.TrimSpace(old) {
		return s, nil
	}
	if _, err := netip.ParseAddr(s); err != nil {
		return "", inField("ip_address", trErrorf("„%s“ ist keine gültige IP-Adresse. Erlaubt sind IPv4 (z. B. 192.0.2.10) und IPv6 (z. B. 2001:db8::10); das Feld darf auch leer bleiben.", truncateRunes(s, 60)))
	}
	return s, nil
}
