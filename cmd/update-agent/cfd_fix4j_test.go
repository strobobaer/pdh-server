package main

import (
	"errors"
	"testing"
	"time"
)

// J1: Rückfall: lässt sich der Dienst nicht wieder starten, endet der Auftrag sofort als gestört mit Befehl.
func TestCfdRollbackRestartBrokenImmediately(t *testing.T) {
	s := newCfdSc(t)
	old := cfdEnsureWait
	cfdEnsureWait = 100 * time.Millisecond
	t.Cleanup(func() { cfdEnsureWait = old })
	s.tunnel("2026.11.2", "2", 200)
	j := s.start("2026.12.0", false)
	cfdSetSvc(s.f, "inactive")
	s.f.err["systemctl start cloudflared"] = errors.New("exit status 1")
	j.Step, j.Reason, j.RbTries = cfdStepRbRestart, "Test", 1
	j.StepAt = s.clk.now()
	if err := s.a.cfdPut(j); err != nil {
		t.Fatal(err)
	}
	s.a.cfdStep(t.Context())
	got, _ := s.a.cfdSnapshot()
	if got.Outcome != cfdOutBroken || got.ConsoleCmd != cfdStartCmd {
		t.Fatalf("erwartet sofort gestört mit Befehl: %+v", got)
	}
	// K4: die gescheiterte Version ist vermerkt
	_, st := s.a.cfdSnapshot()
	if len(st.Failed) != 1 || st.Failed[0].Version != "2026.12.0" || st.Failed[0].Reason == "" {
		t.Fatalf("gescheiterte Version nicht vermerkt: %+v", st.Failed)
	}
}
