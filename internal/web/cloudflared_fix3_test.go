package web

import (
	"context"
	"strings"
	"testing"
)

// E1: --token mit Anführungszeichen, ein " --" im Wert beendet die Schwärzung nicht.
func TestCfdWebRedactTokenFlagForms(t *testing.T) {
	for _, c := range []struct {
		in         string
		gone, keep []string
	}{
		{`run --token "ab\"cd --rest geheim123" --no-autoupdate`, []string{"rest", "geheim123", "ab"}, []string{"--no-autoupdate", "run --token"}},
		{`run --token 'x y z' --a`, []string{"x y", " z'"}, []string{"--a"}},
		{`run --token=abc def`, []string{"abc"}, []string{"def"}},
		{"run --token", nil, []string{"run --token"}},
		{"run --token \n--other", nil, []string{"--other"}},
		{"run --token --other", nil, []string{"--other"}},
		{`run --token "offen --rest geheim123`, []string{"geheim123", "rest"}, nil},
	} {
		got := cfdWebRedact(c.in)
		for _, g := range c.gone {
			if strings.Contains(got, g) {
				t.Errorf("%q -> %q enthält noch %q", c.in, got, g)
			}
		}
		for _, k := range c.keep {
			if !strings.Contains(got, k) {
				t.Errorf("%q -> %q verliert %q", c.in, got, k)
			}
		}
	}
	if got := cfdWebRedact("run --token --other"); strings.Contains(got, "***") {
		t.Errorf("folgendes Flag mitgeschwärzt: %q", got)
	}
}

// F1: Ein Token im Grund wird einzeln geschwärzt; der Satz drumherum bleibt erhalten.
func TestCloudflaredWatchReasonRedactedKeepsSentence(t *testing.T) {
	h, _, n := cfdWatchHandler(t, nil)
	h.cfdLogRun(context.Background(), &cfdAgentLastRun{ID: "r-f1", From: "2026.11.2", To: "2026.12.0"}, nil)
	lr := &cfdAgentLastRun{ID: "r-f1", From: "2026.11.2", To: "2026.12.0", Outcome: "zurueck", Message: `Absturz --token "geheim123`, ConsoleCmd: "c"}
	if !h.cfdLogRun(context.Background(), lr, nil) {
		t.Fatal("nicht gemeldet")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.body) != 1 {
		t.Fatalf("Meldungen: %d", len(n.body))
	}
	b := n.body[0]
	if strings.Contains(b, "geheim123") || !strings.Contains(b, "Das PDH hat 2026.11.2 wieder eingespielt.") || !strings.Contains(b, "Server-Einstellungen") {
		t.Errorf("Satz zerstört oder Token sichtbar: %q", b)
	}
}
