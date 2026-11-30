package web

import (
	"context"
	"strings"
	"testing"
)

// Messwerte im Copilot und über den KI-Zugang (MCP) nur mit import.read (0.82.92).
func TestCopilotImportValuesNeedsImportRead(t *testing.T) {
	d := &copilotData{h: &Handler{}, can: func(p string) bool { return p != "import.read" }}
	_, err := d.exec(context.Background(), "import_values", []byte(`{}`))
	if err == nil || !strings.Contains(err.Error(), "Import") {
		t.Fatalf("ohne import.read: %v", err)
	}
}
