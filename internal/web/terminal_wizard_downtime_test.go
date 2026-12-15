package web

import (
	"net/http"
	"testing"
)

// Stillstand als Assistent (Aufgabe 5): Zuordnung der Hinweiskennung des alten Formularwegs zu Status und Antwort.
func TestTerminalDowntimeReply(t *testing.T) {
	for _, c := range []struct {
		code   string
		status int
		ok     bool
		step   string
		reload bool
		text   string
	}{
		{"started", http.StatusOK, true, "", false, "Stillstand gemeldet."},
		{"ended", http.StatusOK, true, "", false, "Stillstand beendet."},
		{"running", http.StatusConflict, false, "grund", true, "An dieser Anlage läuft schon ein Stillstand."},
		{"none", http.StatusConflict, false, "grund", true, "An dieser Anlage läuft kein Stillstand."},
		{"gone", http.StatusUnprocessableEntity, false, "grund", true, "Diesen Grund gibt es an dieser Anlage nicht (mehr)."},
		{"error", http.StatusInternalServerError, false, "grund", false, "Das hat nicht geklappt – bitte noch einmal versuchen."},
		{"", http.StatusInternalServerError, false, "grund", false, "Das hat nicht geklappt – bitte noch einmal versuchen."},
		{"unbekannt", http.StatusInternalServerError, false, "grund", false, "Das hat nicht geklappt – bitte noch einmal versuchen."},
	} {
		status, rep := terminalDowntimeReply(c.code)
		if status != c.status || rep.OK != c.ok || rep.Step != c.step || rep.Reload != c.reload {
			t.Errorf("%q: %d %+v", c.code, status, rep)
		}
		text := rep.Message
		if !c.ok {
			text = rep.Error
		}
		if text != c.text {
			t.Errorf("%q: Text %q, erwartet %q", c.code, text, c.text)
		}
	}
}
