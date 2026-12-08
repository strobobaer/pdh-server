package web

import (
	"strings"
	"testing"
)

// M1 (Nachtrag 4c): ein leerer token: verschluckt den nächsten Schlüssel nicht.
func TestCfdWebRedact4c(t *testing.T) {
	for _, c := range []struct {
		name, in, gone string
	}{
		{"M1 Schlüssel in Folgezeile", "token:\nTUNNEL_TOKEN: \"abc geheim123\"", "geheim123"},
		{"M1 Flag in Folgezeile", "token=\n--token xyz", "xyz"},
		{"M1 Wert in Folgezeile bleibt geschwärzt", "token:\n  abc123", "abc123"},
	} {
		if out := cfdWebRedact(c.in); strings.Contains(out, c.gone) || !strings.Contains(out, "***") {
			t.Errorf("%s: %q", c.name, out)
		}
	}
}
