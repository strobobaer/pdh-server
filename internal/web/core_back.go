package web

import (
	"net/http"
	"strings"
)

// coreSettingsBack: Ziel nach dem Speichern auf den Core-Einstellungen (Baum und Detail
// Paket 3a, Aufgabe 6). target beginnt mit "/core/settings" (genau dieser Pfad, mit ?query
// und/oder #Anker); jedes andere Ziel kommt unverändert zurück. Trägt target schon einen
// bekannten Abschnitt (Vorgabe des Handlers), bleibt er. Sonst kommt der Abschnitt aus dem
// Formular bzw. der Adresse ("abschnitt"; pdh-tree.js hängt ihn an POST-Formulare der
// Einstellungsseiten) als ?abschnitt= vorn dazu. Der Wert ist eine Eingabe: nur ein
// Schlüssel aus coreSectionKeys wird übernommen, nie ein fremder Wert – das Ziel bleibt
// immer /core/settings (kein offener Redirect). Der Rest der Adresse bleibt Byte für Byte
// erhalten (kein erneutes Kodieren).
func coreSettingsBack(r *http.Request, target string) string {
	base, frag, hasFrag := strings.Cut(target, "#")
	path, query, hasQuery := strings.Cut(base, "?")
	if path != "/core/settings" {
		return target
	}
	if hasQuery {
		for _, kv := range strings.Split(query, "&") {
			if k, v, _ := strings.Cut(kv, "="); k == "abschnitt" && coreSectionKnown(v) {
				return target // Vorgabe des Handlers
			}
		}
	}
	sec := ""
	if r != nil {
		sec = r.FormValue("abschnitt")
	}
	if !coreSectionKnown(sec) {
		return target
	}
	out := path + "?abschnitt=" + sec
	if hasQuery && query != "" {
		out += "&" + query
	}
	if hasFrag {
		out += "#" + frag
	}
	return out
}
