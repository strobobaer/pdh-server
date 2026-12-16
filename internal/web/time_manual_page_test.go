package web

import (
	"encoding/json"
	"strings"
	"testing"
)

// 0.82.171: „Manuell“ auf der Seite Zeitbuchungen öffnet in beiden Rahmen das Fenster mit Zeitstrahl und freien
// Zeiten (bis 0.82.170 dort noch das alte Formular mit zwei Datumsfeldern).
func TestTimePageManualOpensTimelineWindow(t *testing.T) {
	tp := loadTestTemplates(t)
	out := renderPage(t, tp, "timetracking", TimePageData{})
	mustContain(t, "Zeitbuchungen klassisch", out, `window.pdhTimeManual.open()`, `id="frame-time-manual"`, `data-ftm-track`,
		`pdh-time-manual.js`, `time-manual.css`, `id="ftm-activity"`)
	if n := strings.Count(out, `id="frame-time-manual"`); n != 1 {
		t.Errorf("Fenster %d-mal auf der Seite", n)
	}
	for _, gone := range []string{`id="manual-modal"`, `id="manual-form"`, `openManual(`} {
		if strings.Contains(out, gone) {
			t.Errorf("altes Formular noch da: %s", gone)
		}
	}
}

// Am Terminal (Systembenutzer) gibt es kein Nachtragen – also auch keinen Knopf ohne Fenster.
func TestTimePageManualHiddenForSystemUser(t *testing.T) {
	tp := loadTestTemplates(t)
	d := TimePageData{}
	d.IsSystemUser = true
	out := renderPage(t, tp, "timetracking", d)
	for _, gone := range []string{`window.pdhTimeManual.open()`, `id="frame-time-manual"`, `pdh-time-manual.js`} {
		if strings.Contains(out, gone) {
			t.Errorf("Systembenutzer: %s", gone)
		}
	}
	mustContain(t, "Systembenutzer", out, `openStart()`)
}

// Das Fenster läuft ohne den neuen Rahmen: Buchen und Schließen hängen nicht an pdh-frame.js.
func TestTimeManualScriptStandsAlone(t *testing.T) {
	js := readTimeManualJS(t)
	if strings.Contains(js, "window.pdhFrame") {
		t.Error("pdh-time-manual.js braucht noch den neuen Rahmen")
	}
	for _, want := range []string{"window.pdhFormPost('/time/manual-web'", "data-time-close", "f.activity_id"} {
		if !strings.Contains(js, want) {
			t.Errorf("%q fehlt im Skript", want)
		}
	}
}

// Das Fenster liest die Tätigkeiten aus GET /time/day unter genau diesen Namen.
func TestTimeDayActivitiesJSON(t *testing.T) {
	b, err := json.Marshal(timeDayResp{Activities: []activityGroup{{Label: "Allgemein", Items: []activityOption{{ID: "a1", Label: "Rüsten"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `"activities":[{"label":"Allgemein","items":[{"id":"a1","label":"Rüsten"}]}]`; !strings.Contains(string(b), want) {
		t.Errorf("%s ohne %s", b, want)
	}
}
