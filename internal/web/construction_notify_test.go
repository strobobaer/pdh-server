package web

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestConstructionNotifyGuard: jede Stelle, die Hinweise, Erinnerungen oder Push-Alarme an
// Personen verteilt, die zu einem Vorgang oder einer Anlage gehören, filtert die Empfänger über
// constructionRecipients – sonst erfährt ein Nichtmitglied den Namen einer Anlage im Bau.
func TestConstructionNotifyGuard(t *testing.T) {
	sites := []struct{ file, fn string }{
		{"pdh_system.go", "changeRecipients"},
		{"broker.go", "dispatchToBrokers"},
		{"maintenance_notify.go", "planTaskRecipients"},
		{"infra_obligations.go", "runObligationReminders"},
		{"push.go", "pushNewRecords"},
	}
	for _, s := range sites {
		src, err := os.ReadFile(s.file)
		if err != nil {
			t.Fatal(err)
		}
		re := regexp.MustCompile(`(?s)\nfunc \(h \*Handler\) ` + s.fn + `\(.*?\n}\r?\n`)
		body := re.FindString(string(src))
		if body == "" {
			t.Errorf("%s: Funktion %s nicht gefunden", s.file, s.fn)
			continue
		}
		if !strings.Contains(body, "constructionRecipients(") {
			t.Errorf("%s: %s verteilt ohne constructionRecipients(", s.file, s.fn)
		}
	}
}
