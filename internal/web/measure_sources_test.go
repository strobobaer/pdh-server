package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Die Übernahme aus den Quellen läuft nur am aktiven Server (nicht am Spiegel).
func TestMeasureSourcesScheduled(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "cmd", "server", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	block := src[strings.Index(src, "if !mirrorOn {"):]
	block = block[:strings.Index(block, "\n\t}")]
	if !strings.Contains(block, "webHandler.StartMeasureSources(") {
		t.Error("main.go startet die Messwert-Quellen nicht im Block der Hintergrunddienste des aktiven Servers")
	}
}
