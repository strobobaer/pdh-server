package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/stillstand"
)

// Der Assistent zeigt das Feld nur im letzten Schritt, schickt die Dauer nur mit „Fertig“ und lässt sie leer = 0.
func TestCompletionWizardHasDowntimeField(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", "completion_wizard.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{`id="cw-down-min"`, `id="cw-down-reason"`, `body.downtime_min = dmin`, `const dmin = finish ? downMin() : 0`,
		`$('cw-down-min').value = ''`, `S.info.downtime`} {
		if !strings.Contains(s, want) {
			t.Errorf("Assistent: %q fehlt", want)
		}
	}
	if strings.Contains(s, `id="cw-down-min" type="number" min="0" max="44640" step="5" inputmode="numeric" placeholder="0" value=`) {
		t.Error("das Feld darf nicht vorbelegt sein (leer = 0)")
	}
}

func TestCompletionDowntimeLimit(t *testing.T) {
	if completionDowntimeMaxMin != 44640 {
		t.Errorf("Obergrenze %d – Feld im Assistenten (max=44640) und Text müssen mitgehen", completionDowntimeMaxMin)
	}
	end := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	d := stillstand.FaultDowntime{StartedAt: end.Add(-90 * time.Minute), EndedAt: &end}
	if m := d.Minutes(end.Add(time.Hour)); m != 90 {
		t.Errorf("abgeschlossen: %d Minuten, erwartet 90", m)
	}
	run := stillstand.FaultDowntime{StartedAt: end.Add(-10 * time.Minute)}
	if m := run.Minutes(end); m != 10 {
		t.Errorf("laufend: %d Minuten, erwartet 10", m)
	}
}
