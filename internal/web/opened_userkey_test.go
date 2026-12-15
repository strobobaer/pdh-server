package web

import "testing"

// H4: die Ablage „Geöffnet“ liegt je Person getrennt (anderes Konto im selben Browser sieht sie nicht).
func TestOpenedUserKeyPerPerson(t *testing.T) {
	a, b := openedUserKey("u-1"), openedUserKey("u-2")
	if a == "" || b == "" || a == b {
		t.Errorf("Schlüssel je Person verschieden und nicht leer erwartet: %q %q", a, b)
	}
	if openedUserKey("u-1") != a {
		t.Error("Schlüssel nicht stabil")
	}
	if openedUserKey("") != "" {
		t.Error("ohne Person keine Ablage")
	}
}
