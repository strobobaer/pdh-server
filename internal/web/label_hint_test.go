package web

import "testing"

// Hinweise der Etiketten-Vorschau nennen das Feld wie im Designer, nie den inneren Schlüssel.
func TestLabelHintNamesField(t *testing.T) {
	for _, k := range labelKinds {
		for _, f := range labelFieldsFor(k.Key) {
			if got := labelElementName("de", k.Key, labelElement{Key: f.Key}); got != f.Label {
				t.Errorf("%s/%s: %q statt %q", k.Key, f.Key, got, f.Label)
			}
		}
	}
}
