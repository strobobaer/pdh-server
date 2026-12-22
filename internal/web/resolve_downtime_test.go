package web

import (
	"os"
	"strings"
	"testing"
)

func TestParseDowntimeForm(t *testing.T) {
	for in, want := range map[string]int{"": 0, "  ": 0, "0": 0, "30": 30, " 45 ": 45, "-5": -5} {
		if got, err := parseDowntimeForm(in); err != nil || got != want {
			t.Errorf("%q: %d %v, erwartet %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"abc", "1,5", "2.5", "30 min"} {
		if _, err := parseDowntimeForm(bad); err == nil {
			t.Errorf("%q: Fehler erwartet", bad)
		}
	}
}

// Die Schnittstelle bekommt die Stillstandszeit nur, wenn main.go den Haken verdrahtet.
func TestResolveDowntimeHookWired(t *testing.T) {
	b, err := os.ReadFile("../../cmd/server/main.go")
	if err != nil {
		t.Skip(err)
	}
	if !strings.Contains(string(b), "faultHandler.Downtime = webHandler.FaultResolveDowntimeHook()") {
		t.Error("main.go verdrahtet faultHandler.Downtime nicht")
	}
}

// Der Haken meldet „nichts zu tun“ als nil (kein typisierter nil-Zeiger im any).
func TestResolveDowntimeHookZeroIsNil(t *testing.T) {
	h := (&Handler{}).FaultResolveDowntimeHook()
	plan, code, msg := h.Check(nil, "x", 0, "")
	if plan != nil || code != 0 || msg != "" {
		t.Errorf("0 Minuten: %v %d %q", plan, code, msg)
	}
}
