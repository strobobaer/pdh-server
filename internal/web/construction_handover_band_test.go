package web

import (
	"os"
	"strings"
	"testing"
)

// „Speichern“ im Menüband darf die Übergabe in den Betrieb nicht mitschicken: Das Formular hat ein
// Textfeld (Grund) und stünde sonst unter den speicherbaren Formularen der Anlagenseite (pdh-std.js).
func TestHandoverFormNotSentByBandSave(t *testing.T) {
	src, err := os.ReadFile("../../web/templates/widgets/construction_switch.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	i := strings.Index(s, `id="handover"`)
	if i < 0 {
		t.Fatal("Formular der Übergabe nicht gefunden")
	}
	start := strings.LastIndex(s[:i], "<form")
	tag := s[start:]
	tag = tag[:strings.Index(tag, ">")]
	if !strings.Contains(tag, "data-band-action") {
		t.Errorf("Formular der Übergabe ohne data-band-action: %s", tag)
	}
}
