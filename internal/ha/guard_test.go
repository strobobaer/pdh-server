package ha

import (
	"strings"
	"testing"
)

// guardFollower: B (passiv) spielt im Auftrag des aktiven A ein.
func guardFollower() GuardObs {
	j := upJob(UpdateRolling, UpPrepare)
	return GuardObs{Job: j, JobID: j.ID, Op: OpInstall, Term: 7, Self: "b", SelfRole: Passive, SelfTerm: 7,
		Partner: PeerObs{ID: "a", Seen: true, Role: Active, Term: 7}, PartnerLead: j.ID}
}

func TestInstallAllowed(t *testing.T) {
	cases := []struct {
		name      string
		mod       func(*GuardObs)
		ok, retry bool
		reason    string
	}{
		{"alles passt", func(o *GuardObs) {}, true, false, ""},
		// Der Fall vom 26.12.: Übernahme während des Baus
		{"Übernahme: selbst aktiv", func(o *GuardObs) { o.SelfRole, o.SelfTerm = Active, 8 }, false, false, "Amtszeit"},
		{"Übernahme: selbst aktiv, gleiche Amtszeit", func(o *GuardObs) { o.SelfRole = Active }, false, false, "inzwischen der aktive"},
		{"Partner mit neuerer Amtszeit", func(o *GuardObs) { o.Partner.Term = 8 }, false, false, "neuere Amtszeit"},
		{"Auftrag beendet", func(o *GuardObs) { o.Job.Phase, o.Job.Result = UpFailed, "Übernahme" }, false, false, "beendet"},
		{"anderer Auftrag", func(o *GuardObs) { o.JobID = "u-alt" }, false, false, "nicht (mehr) bekannt"},
		{"Abbruch: Zurücksetzen", func(o *GuardObs) { o.Job.Phase = UpRollback }, false, false, "anderen Schritt"},
		{"Zurückdrehen im Zurücksetzen", func(o *GuardObs) { o.Job.Phase, o.Op = UpRollback, OpRollback }, true, false, ""},
		{"Steuernder weg", func(o *GuardObs) { o.Partner.Seen = false }, false, true, "nicht erreichbar"},
		{"Partner nicht aktiv", func(o *GuardObs) { o.Partner.Role = Passive }, false, true, "nicht (mehr) der aktive"},
		{"Partner führt keinen Auftrag", func(o *GuardObs) { o.PartnerLead = "-" }, false, true, "führt diesen Auftrag nicht"},
		// vorübergehende Rollen: kurz warten statt endgültig ablehnen
		{"abgeschaltet", func(o *GuardObs) { o.SelfRole = Fenced }, false, true, "nicht passiv"},
		{"Wiedereingliederung", func(o *GuardObs) { o.SelfRole = Rejoin }, false, true, "nicht passiv"},
	}
	for _, c := range cases {
		o := guardFollower()
		c.mod(&o)
		ok, retry, reason := InstallAllowed(o)
		if ok != c.ok || retry != c.retry || !strings.Contains(reason, c.reason) {
			t.Errorf("%s: ok=%v retry=%v %q", c.name, ok, retry, reason)
		}
	}
}

// „Alle nacheinander“: der aktive Server spielt bei sich selbst ein.
func TestInstallAllowedSequentialSelf(t *testing.T) {
	j := upJob(UpdateSequential, UpLocked)
	o := GuardObs{Job: j, JobID: j.ID, Op: OpInstall, Term: 3, Self: "a", SelfRole: Active, SelfTerm: 3,
		Partner: PeerObs{ID: "b", Seen: true, Role: Passive, Term: 3}}
	if ok, _, r := InstallAllowed(o); !ok {
		t.Fatalf("eigener Lauf abgelehnt: %s", r)
	}
	o.Partner.Seen = false
	if ok, retry, _ := InstallAllowed(o); ok || !retry {
		t.Fatalf("Partner weg: ok=%v retry=%v", ok, retry)
	}
}

// Rollierend: Ist der erste Server schon vor dem Countdown aktiv, war es eine
// Übernahme (etwa nach einem Neustart, ohne erkannten Amtszeitwechsel) – nie
// einen Befehl zum Zurückdrehen an den aktiven Server schicken.
func TestUpdateStepFirstActiveBeforeSwapIsTakeover(t *testing.T) {
	for _, p := range []UpdatePhase{UpPrepare, UpVerifyPrep} {
		j := waiting(upJob(UpdateRolling, p), OpInstall, "b", 5)
		o := upObs("b", Active)
		o.Abort = "Neustart"
		next, acts := UpdateStep(j, o)
		if next.Phase != UpFailed || next.Result != "Übernahme" || next.MarkFaulty {
			t.Errorf("%s: %s %q faulty=%v", p, next.Phase, next.Result, next.MarkFaulty)
		}
		for _, a := range acts {
			if a.Kind == UpNodeOp || a.Kind == UpLocalOp {
				t.Errorf("%s: Befehl trotz Übernahme: %+v", p, a)
			}
		}
	}
}

// (d) Fristablauf, während der Partner gar nicht zu sehen ist: nicht die
// Version ist schuld.
func TestUpdateTimeoutPartnerLostNotFaulty(t *testing.T) {
	j := waiting(upJob(UpdateRolling, UpPrepare), OpInstall, "b", 5)
	o := upObs("a", Active)
	o.Now = upT0.Add(UpdatePrepareWait * 2)
	o.Partner.Seen = false
	next, _ := UpdateStep(j, o)
	if next.MarkFaulty {
		t.Fatalf("fehlerhaft gemerkt, obwohl der Partner weg war: %+v", next)
	}
}

func catchUpJob() UpdateJob {
	return UpdateJob{ID: "j1", Kind: UpdateCatchUp, Target: upNew, TargetVersion: "0.77.9", First: "a", Second: "b",
		Old: map[string]string{"a": upNew, "b": upOldB}, Phase: UpPrepare, Seq: 5}
}

// (b) Nachziehen: nur der passive Partner spielt ein – kein Tausch, keine
// Sperre, kein Befehl an den aktiven Server.
func TestUpdateCatchUpFlow(t *testing.T) {
	o := upObs("a", Active)
	o.SelfCommit = upNew
	j, acts := UpdateStep(catchUpJob(), o)
	if j.Phase != UpFollow || j.Locked() || !j.LockedAt.IsZero() {
		t.Fatalf("Phase %s Locked %v", j.Phase, j.Locked())
	}
	if len(acts) != 1 || acts[0].Kind != UpNodeOp || acts[0].Node != "b" || acts[0].Op != OpInstall || acts[0].Commit != upNew {
		t.Fatalf("Aktionen: %+v", acts)
	}
	o.Partner.Commit, o.PartnerPDHOK = upNew, true
	j, acts = UpdateStep(j, o)
	if j.Phase != UpDone || j.Result != "Nachziehen auf 0.77.9 abgeschlossen" {
		t.Fatalf("%s %q %+v", j.Phase, j.Result, acts)
	}
}

// Scheitert das Nachziehen zweimal: melden, nie neu aufsetzen, nichts als
// fehlerhaft merken (die Version läuft ja auf dem aktiven Server).
func TestUpdateCatchUpFailureNeverReinit(t *testing.T) {
	o := upObs("a", Active)
	j, _ := UpdateStep(catchUpJob(), o)
	for i := 0; i < 2; i++ {
		o.Ack = &UpdateAck{JobID: j.ID, Op: OpInstall, Node: "b", Err: "Bau fehlgeschlagen", Seq: j.WaitSeq}
		var acts []UpdateAction
		j, acts = UpdateStep(j, o)
		for _, a := range acts {
			if a.Op == OpReinit || a.Op == OpRollback {
				t.Fatalf("Versuch %d: %+v", i, a)
			}
		}
	}
	if j.Phase != UpFailed || j.MarkFaulty || !strings.Contains(j.Result, "Nachziehen") {
		t.Fatalf("%s faulty=%v %q", j.Phase, j.MarkFaulty, j.Result)
	}
}

func TestUpdateCatchUpAbortAndTakeover(t *testing.T) {
	for _, mod := range []func(*UpdateObs){
		func(o *UpdateObs) { o.Abort = "Max" },
		func(o *UpdateObs) { o.Takeover = true },
	} {
		o := upObs("a", Active)
		j, _ := UpdateStep(catchUpJob(), o)
		mod(&o)
		j, acts := UpdateStep(j, o)
		if j.Phase != UpFailed {
			t.Fatalf("%s", j.Phase)
		}
		for _, a := range acts {
			if a.Kind == UpNodeOp || a.Kind == UpLocalOp {
				t.Fatalf("Befehl beim Abbruch: %+v", a)
			}
		}
	}
}

// (e) Automatisch eingeschaltete Wartung trägt ihren Grund; ein Handbefehl
// räumt ihn weg.
func TestMaintWhyClearedByCommand(t *testing.T) {
	s := &stepper{p: Persisted{Maint: true, MaintSeq: 3, MaintWhy: "Aktion promote fehlgeschlagen"}}
	s.setMaint(false)
	if s.p.MaintWhy != "" {
		t.Fatalf("Grund blieb: %q", s.p.MaintWhy)
	}
	a, b := Persisted{Maint: true, MaintWhy: "x"}, Persisted{Maint: true}
	if a.Equal(b) {
		t.Fatal("Grund zählt nicht zum Zustand – er würde nicht gespeichert")
	}
}

// Das Zurückdrehen bleibt erlaubt, wenn der Auftrag schon als abgebrochen gilt
// – aber nie nach einer Übernahme.
func TestInstallAllowedRollbackAfterEnd(t *testing.T) {
	o := guardFollower()
	o.Op, o.Job.Phase, o.PartnerLead = OpRollback, UpFailed, "-"
	if ok, _, r := InstallAllowed(o); !ok {
		t.Fatalf("Zurückdrehen abgelehnt: %s", r)
	}
	o.SelfTerm = 8
	if ok, _, _ := InstallAllowed(o); ok {
		t.Fatal("nach Übernahme erlaubt")
	}
}
