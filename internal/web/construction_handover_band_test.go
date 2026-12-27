package web

import (
	"os"
	"strings"
	"testing"
)

// „Speichern“ im Menüband darf weder die Übergabe in den Betrieb noch das Einschalten des
// Projektmodus mitschicken: Beide Formulare haben Eingabefelder und stünden sonst unter den
// speicherbaren Formularen der Anlagenseite (pdh-std.js) – das Einschalten ginge ohne Vorschau.
func TestHandoverFormNotSentByBandSave(t *testing.T) {
	src, err := os.ReadFile("../../web/templates/widgets/construction_switch.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	for _, id := range []string{`id="handover"`, `id="cm-form-{{.InfraID}}"`} {
		i := strings.Index(s, id)
		if i < 0 {
			t.Fatalf("Formular %s nicht gefunden", id)
		}
		tag := s[strings.LastIndex(s[:i], "<form"):]
		tag, _, _ = strings.Cut(tag, "\n") // das Tag beginnt mit allen Merkmalen in einer Zeile
		if !strings.Contains(tag, "data-band-action") {
			t.Errorf("Formular %s ohne data-band-action: %s", id, tag)
		}
	}
}
