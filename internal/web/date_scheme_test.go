package web

import (
	"strings"
	"testing"
)

// Das Kalendersymbol in Datums- und Zeitfeldern folgt hell/dunkel (color-scheme nur an diesen Feldern).
func TestDateFieldsColorScheme(t *testing.T) {
	css := uiFile(t, "tokens.css")
	for _, want := range []string{`input[type="datetime-local"]`, `{color-scheme:dark}`, `html[data-theme="light"] :where(input[type="date"]`, `{color-scheme:light}`} {
		if !strings.Contains(css, want) {
			t.Errorf("tokens.css ohne %q", want)
		}
	}
}
