package web

import (
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
)

// Die schreibenden JSON-Wege des Terminal-Assistenten (Störung, Ticket, Stillstand, Rüsten, Nachtragen) laufen
// über dieselben Wege wie die alten Formulare. Am Spiegel (nur lesen) und in der Wartung weisen die Sperren sie
// ab, bevor ein Handler erreicht wird – wie die übrigen Terminal-Schreibwege.
var terminalWizardWritePaths = []string{
	"/terminal/stoerung",
	"/terminal/ticket",
	"/terminal/stillstand/start",
	"/terminal/stillstand/finish",
	"/terminal/rusten/start",
	"/terminal/rusten/finish",
	"/terminal/rusten/add",
	"/terminal/vorgaenge/start",
	"/terminal/vorgaenge/warten",
	"/terminal/vorgaenge/beenden",
	"/terminal/vorgaenge/ergaenzen",
	"/terminal/vorgaenge/unterbrechen",
	"/terminal/zeit/buchen",
	"/terminal/zeit/arbeit/start",
	"/terminal/zeit/arbeit/stop",
	"/terminal/zeit/weiter",
	"/terminal/formular/start",
	"/terminal/formular/speichern",
	"/terminal/formular/unterschrift",
	"/terminal/formular/abgeben",
}

// Die Liste stimmt mit den Schreibwegen überein, die das Skript des Assistenten wirklich anspricht – ein neuer Weg
// im Skript fällt hier auf, bevor er ungeprüft bleibt.
func TestTerminalWizardWritePathsMatchScript(t *testing.T) {
	src, err := os.ReadFile("../../web/static/terminal-wizard.js")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, m := range regexp.MustCompile(`'(/terminal/(?:stoerung|ticket|stillstand|rusten|vorgaenge|zeit|formular)[a-z/]*)'`).FindAllStringSubmatch(string(src), -1) {
		found[m[1]] = true
	}
	want := map[string]bool{}
	for _, p := range terminalWizardWritePaths {
		want[p] = true
	}
	for p := range found {
		if !want[p] {
			t.Errorf("das Skript sendet an %s – der Weg fehlt in terminalWizardWritePaths", p)
		}
	}
	for p := range want {
		if !found[p] {
			t.Errorf("%s steht in terminalWizardWritePaths, das Skript nutzt ihn nicht mehr", p)
		}
	}
}

func TestTerminalWizardWritesRefusedAtMirror(t *testing.T) {
	hd, calls := mirrorTestHandler(true)
	for _, p := range terminalWizardWritePaths {
		if mirrorAllowedWrite(p) {
			t.Errorf("%s: der Spiegel darf den Weg nicht freigeben", p)
		}
		rec := mirrorServe(hd, http.MethodPost, p, map[string]string{"Accept": "application/json"})
		if rec.Code != http.StatusConflict || rec.Header().Get("X-PDH-Spiegel") != "1" || !strings.Contains(rec.Body.String(), mirrorReadOnlyMsg) {
			t.Errorf("%s: erwartet 409 mit Sperrmeldung, bekam %d %q", p, rec.Code, rec.Body.String())
		}
	}
	if *calls != 0 {
		t.Fatalf("kein Schreibweg darf den Handler am Spiegel erreichen (%d Aufrufe)", *calls)
	}
}

func TestTerminalWizardWritesRefusedInMaintenance(t *testing.T) {
	h, _ := maintTestHandler(t, lockedView())
	hd, calls := maintPlain(h)
	for _, p := range terminalWizardWritePaths {
		rec := maintDo(hd, maintReq{method: http.MethodPost, path: p, body: "x=1", hdr: map[string]string{"Accept": "application/json"}})
		if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
			t.Errorf("%s: erwartet 503 mit Retry-After, bekam %d", p, rec.Code)
		}
	}
	if *calls != 0 {
		t.Fatalf("kein Schreibweg darf den Handler in der Wartung erreichen (%d Aufrufe)", *calls)
	}
}
