package extsync

import (
	"regexp"
)

// downtimeWordRe erkennt Stillstandswörter in Beschreibung und Kommentaren
// einer importierten Störmeldung („Stillstand“, „Anlagenstillstand“, „steht
// still“, „Produktionsstopp“ …). Ohne so ein Wort legt der Abgleich keinen
// neuen Stillstand an (Anwender 22.12.2026).
var downtimeWordRe = regexp.MustCompile(`(?i)still\s?stand|steht\s+still|stand\s+still|stillgelegt|still\s+gelegt|produktions\s?(stopp|ausfall)|anlagen\s?ausfall|downtime`)

// mentionsDowntime meldet, ob einer der Texte ein Stillstandswort enthält.
func mentionsDowntime(texts ...string) bool {
	for _, t := range texts {
		if downtimeWordRe.MatchString(t) {
			return true
		}
	}
	return false
}
