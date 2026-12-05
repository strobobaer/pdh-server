package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Statusleiste beider Rahmen (0.82.106): Bei einer Ablehnung steht der Grund da, nie HTML und kein
// voller Balken; ohne verwertbaren Text „Nicht ausgeführt (Fehler 409)“ (testdata/status_dom.js).
func TestStatusErrorText(t *testing.T) {
	js := uiFile(t, "pdh-app.js")
	part := func(from, to string) string {
		i := strings.Index(js, from)
		if i < 0 {
			t.Fatalf("pdh-app.js ohne %q", from)
		}
		j := strings.Index(js[i:], to)
		if j < 0 {
			t.Fatalf("pdh-app.js ohne %q nach %q", to, from)
		}
		return js[i : i+j]
	}
	// Was die Seite beim Aufbau schon gemeldet hat (abgelehnte Umbuchung, pdh-book.js), überschreibt „Bereit“ nicht
	if !strings.Contains(js, "if(!pdhStatus.message) setGlobalStatus('ok', 'Bereit', 100, 'Keine Fehler');") {
		t.Error("„Bereit“ überschreibt die Meldung der Seite")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	f := filepath.Join(t.TempDir(), "status.js")
	code := part("let globalStatusTimer", "function csrfHeaders(") + part("const pdhNativeFetch", "// Copilot in der Seitenleiste") +
		part("async function postSelectedAction", "document.addEventListener('click'")
	if err := os.WriteFile(f, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, filepath.Join("testdata", "status_dom.js"), f).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
