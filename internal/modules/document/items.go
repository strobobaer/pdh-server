package document

import "errors"

// MaxItems: so viele Einträge (Objekte, Listen und Listenglieder) darf eine Definition höchstens haben. Ein leeres „{}“
// braucht in der Datei drei Zeichen, ausgepackt aber fast ein Kilobyte – die Größe der Datei allein begrenzt den Speicher nicht.
const MaxItems = 50_000

// ErrItems: zu viele Einträge.
var ErrItems = errors.New("Das Dokument hat zu viele Einträge.")

// Items zählt, was beim Auspacken eigenen Speicher braucht: jede öffnende Klammer und jedes weitere Glied einer Liste
// (auch „null“). Der Text wird einmal durchlaufen und nichts angelegt; ob er gültiges JSON ist, prüft der Aufrufer.
func Items(raw []byte) int {
	n, quoted := 0, false
	var list []bool // je offener Klammer: Liste?
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case quoted:
			if c == '\\' {
				i++
			} else if c == '"' {
				quoted = false
			}
		case c == '"':
			quoted = true
		case c == '{' || c == '[':
			n++
			list = append(list, c == '[')
		case c == '}' || c == ']':
			if len(list) > 0 {
				list = list[:len(list)-1]
			}
		case c == ',' && len(list) > 0 && list[len(list)-1]:
			n++
		}
	}
	return n
}
