package web

import (
	"net/http"
	"testing"
)

// Rüsten als Assistent (Aufgaben 6 und 7): Zuordnung der Hinweiskennung des alten Formularwegs zu Status und Antwort.
func TestTerminalSetupReply(t *testing.T) {
	for _, c := range []struct {
		act, code string
		status    int
		ok        bool
		reload    bool
		step      string
		text      string
	}{
		{"start", "", http.StatusOK, true, false, "", "Rüsten gestartet."},
		{"finish", "", http.StatusOK, true, false, "", "Rüsten beendet."},
		{"add", "added", http.StatusOK, true, false, "", "Rüstzeit nachgetragen."},
		{"start", "same", http.StatusConflict, false, true, "taste", "Diese Rüstzeit läuft bereits."},
		{"finish", "none", http.StatusConflict, false, true, "taste", "Hier läuft gerade kein Rüsten."},
		{"start", "gone", http.StatusUnprocessableEntity, false, true, "taste", "Diese Rüsttaste gibt es hier nicht (mehr)."},
		{"add", "gone", http.StatusUnprocessableEntity, false, true, "nachtaste", "Diese Rüsttaste gibt es hier nicht (mehr)."},
		{"start", "rate", http.StatusTooManyRequests, false, false, "taste", "Zu viele Vorgänge an dieser Anlage – bitte kurz warten."},
		{"add", "rate", http.StatusTooManyRequests, false, false, "taste", "Zu viele Vorgänge an dieser Anlage – bitte kurz warten."},
		{"add", "badtime", http.StatusUnprocessableEntity, false, false, "beginn", setupNotice("de", "badtime")},
		{"start", "err", http.StatusInternalServerError, false, false, "taste", "Das hat nicht geklappt – bitte nochmal versuchen."},
		{"add", "err", http.StatusInternalServerError, false, false, "taste", "Das hat nicht geklappt – bitte nochmal versuchen."},
		{"start", "unbekannt", http.StatusInternalServerError, false, false, "taste", "Das hat nicht geklappt – bitte nochmal versuchen."},
	} {
		status, rep := terminalSetupReply(c.act, c.code)
		if status != c.status || rep.OK != c.ok || rep.Reload != c.reload {
			t.Errorf("%s/%q: %d %+v", c.act, c.code, status, rep)
		}
		if !c.ok && rep.Step != c.step {
			t.Errorf("%s/%q: Schritt %q, erwartet %q", c.act, c.code, rep.Step, c.step)
		}
		text := rep.Message
		if !c.ok {
			text = rep.Error
		}
		if text != c.text {
			t.Errorf("%s/%q: Text %q, erwartet %q", c.act, c.code, text, c.text)
		}
	}
}

// Die Auswahlwerte des Nachtragens: nur sie gelten (Server), und die Dauer reicht nie über den Beginn hinaus.
func TestTerminalChoiceHas(t *testing.T) {
	for _, c := range []struct {
		list []terminalChoice
		v    int
		want bool
	}{
		{terminalSetupAgo, 15, true}, {terminalSetupAgo, 480, true}, {terminalSetupAgo, 45, false}, {terminalSetupAgo, 0, false}, {terminalSetupAgo, 960, false},
		{terminalSetupDur, 5, true}, {terminalSetupDur, 120, true}, {terminalSetupDur, 7, false}, {terminalSetupDur, -5, false}, {terminalSetupDur, 240, false},
	} {
		if got := terminalChoiceHas(c.list, c.v); got != c.want {
			t.Errorf("terminalChoiceHas(%d) = %v, erwartet %v", c.v, got, c.want)
		}
	}
}
