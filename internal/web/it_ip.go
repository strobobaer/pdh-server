package web

import (
	"errors"

	"pdh/internal/modules/it"
)

// itIPInput prüft die IP-Adresse eines IT-Assets wie der Dienst (it.CheckIP), damit die Meldung vor allen anderen Schritten kommt.
func itIPInput(in, old string) (string, error) {
	s, err := it.CheckIP(in, old)
	return s, itIPErr(err)
}

// itIPErr macht aus der Ablehnung des Dienstes die übersetzbare Meldung am Feld; andere Fehler bleiben, wie sie sind.
func itIPErr(err error) error {
	var bad *it.IPError
	if errors.As(err, &bad) {
		return inField("ip_address", trErrorf("„%s“ ist keine gültige IP-Adresse. Erlaubt sind IPv4 (z. B. 192.0.2.10) und IPv6 (z. B. 2001:db8::10); das Feld darf auch leer bleiben.", truncateRunes(bad.Value, 60)))
	}
	return err
}
