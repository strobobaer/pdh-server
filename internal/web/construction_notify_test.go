package web

import (
	"context"
	"errors"
	"os"
	"regexp"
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
		if !regexp.MustCompile(`constructionRecipients(Err)?\(`).MatchString(body) {
			t.Errorf("%s: %s verteilt ohne constructionRecipients(", s.file, s.fn)
		}
	}
}

// TestConstructionRecipientsLoadError: ein Ladefehler des Stands wird gemeldet; die kurze Form
// liefert dann niemand (Projekt unbekannt), verliert aber nichts stillschweigend: wer verteilt,
// sieht den Fehler und kann die Runde überspringen.
func TestConstructionRecipientsLoadError(t *testing.T) {
	h := &Handler{}
	h.construction = &constructionCache{load: func(context.Context) (*constructionSnapshot, error) {
		return nil, errors.New("Datenbank nicht erreichbar")
	}}
	got, err := h.constructionRecipientsErr(context.Background(), "infrastructure", "11111111-1111-1111-1111-111111111111", []string{"a", "b"})
	if err == nil || got != nil {
		t.Fatalf("Ladefehler: %v, %v (erwartet nil und ein Fehler)", got, err)
	}
	if r := h.constructionRecipients(context.Background(), "infrastructure", "11111111-1111-1111-1111-111111111111", []string{"a"}); r != nil {
		t.Fatalf("kurze Form bei Ladefehler: %v", r)
	}
	// niemand vorgesehen: kein Fehler, auch ohne lesbaren Stand
	if r, err := h.constructionRecipientsErr(context.Background(), "infrastructure", "x", nil); err != nil || len(r) != 0 {
		t.Fatalf("leere Liste: %v, %v", r, err)
	}
}
