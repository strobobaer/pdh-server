package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/ha"
)

// Unterbrochene Aufträge: Was gilt, entscheidet die Ablage von install_update.sh.

func sumOf(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

type stageFake struct {
	t   *testing.T
	bin string
}

func newStageFake(t *testing.T, a *updateAgent) *stageFake {
	t.Helper()
	old := buildStageDir
	buildStageDir = t.TempDir()
	t.Cleanup(func() { buildStageDir = old })
	f := &stageFake{t: t, bin: filepath.Join(a.repoDir, "bin", "pdh")}
	if err := os.MkdirAll(filepath.Dir(f.bin), 0o755); err != nil {
		t.Fatal(err)
	}
	f.program("alt")
	return f
}

func (f *stageFake) program(c string) {
	if err := os.WriteFile(f.bin, []byte(c), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func (f *stageFake) put(name, c string) {
	if err := os.WriteFile(filepath.Join(buildStageDir, name), []byte(c), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *stageFake) ready() {
	f.put(".bereit", "commit="+jobNewSHA+"\nvorher="+jobOldSHA+"\npdh_alt="+sumOf("alt")+"\npdh_neu="+sumOf("neu")+"\nschoner=\n")
}

// after: So hinterlässt install_update.sh die Ablage nach einem gelungenen Lauf.
func (f *stageFake) after(args []string) {
	old := func() {
		f.program("alt")
		f.put(".eingesetzt", jobOldSHA+" "+sumOf("alt")+"\n")
		_ = os.Remove(filepath.Join(buildStageDir, ".bereit"))
	}
	switch args[0] {
	case "--commit":
		f.program("alt")
		f.put(".rueckweg", jobOldSHA+" "+sumOf("alt")+"\n")
		f.ready()
	case "--finish":
		f.program("neu")
		f.put(".eingesetzt", jobNewSHA+" "+sumOf("neu")+"\n")
		_ = os.Remove(filepath.Join(buildStageDir, ".bereit"))
	case "--program-back":
		old()
	case "--rollback":
		old()
		f.put(".built-commit", args[1]+"\n")
	}
}

// interruptAtFinish: Auftrag bis zum Beginn von --finish; dann „Stromausfall“ und ein neuer Agent. during ist der
// Zustand der Ablage in diesem Augenblick.
func interruptAtFinish(t *testing.T, during func(*stageFake)) (*updateAgent, *jobRec, *jobClock, *jobHealth, *stageFake) {
	t.Helper()
	a, rec, clk, health := jobTestAgent(t)
	f := newStageFake(t, a)
	rec.stage = nil
	f.ready()
	var snap []byte
	rec.on["script --finish"] = func() { snap, _ = os.ReadFile(singleJobFile()); during(f) }
	if _, err := a.startSingleJob(context.Background(), "knopf", false); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10 && snap == nil; i++ {
		a.jobStep(context.Background())
		clk.add(time.Minute)
	}
	if snap == nil {
		t.Fatalf("--finish nicht erreicht: %s", rec.all())
	}
	if err := os.WriteFile(singleJobFile(), snap, 0o600); err != nil {
		t.Fatal(err)
	}
	b := &updateAgent{mode: "systemd", repoDir: a.repoDir}
	b.dr.Config = drDefaults()
	b.windowDefaults()
	b.wireJobFakes(rec, clk)
	b.loadSingleJob()
	rec.mu.Lock()
	rec.list = nil
	delete(rec.on, "script --finish")
	rec.mu.Unlock()
	return b, rec, clk, health, f
}

// Rechner aus nach der Rückfallkopie, vor dem Einsetzen: Das alte Programm lief wieder, die Kopie ist überholt –
// Sperre und Kopie noch einmal, dann einsetzen.
func TestResumeBeforeSwapTakesNewDump(t *testing.T) {
	b, rec, clk, health, f := interruptAtFinish(t, func(*stageFake) {})
	rec.on["script --finish"] = func() { f.program("neu"); _ = os.Remove(filepath.Join(buildStageDir, ".bereit")); health.set("0.77.9") }
	runJob(t, b, clk, 10)
	want := "psql-lock | stop-pdh | pdh-active | pg_dump | script --finish | psql-unlock"
	if got := rec.all(); got != want {
		t.Fatalf("Befehlsfolge\n got: %s\nwant: %s", got, want)
	}
	if v := b.jobView(); v.Phase != string(ha.UpDone) {
		t.Fatalf("Ende: %+v", v)
	}
}

// Der Rechner war länger aus als die Höchstdauer der Sperre: nicht nachträglich einspielen, altes Programm bleibt.
func TestResumeBeforeSwapTooLate(t *testing.T) {
	b, rec, clk, _, _ := interruptAtFinish(t, func(*stageFake) {})
	clk.add(24 * time.Hour)
	runJob(t, b, clk, 5)
	want := "script --rollback " + jobOldSHA + " --no-restart | psql-unlock | start-pdh"
	if got := rec.all(); got != want {
		t.Fatalf("Befehlsfolge\n got: %s\nwant: %s", got, want)
	}
	if v := b.jobView(); v.Phase != string(ha.UpFailed) || len(b.windowSnapshot().Faulty) != 0 {
		t.Fatalf("Ende: %+v", v)
	}
}

// Rechner aus nach dem Einsetzen: Abschluss zu Ende führen, keine neue Kopie (die Datenbank kann schon neu sein).
func TestResumeAfterSwapFinishes(t *testing.T) {
	b, rec, clk, health, _ := interruptAtFinish(t, func(f *stageFake) { f.program("neu") })
	health.set("0.77.9")
	rec.on["script --finish"] = func() { _ = os.Remove(filepath.Join(buildStageDir, ".bereit")) }
	runJob(t, b, clk, 10)
	if got := rec.all(); got != "script --finish | psql-unlock" {
		t.Fatalf("Befehlsfolge: %s", got)
	}
	if v := b.jobView(); v.Phase != string(ha.UpDone) {
		t.Fatalf("Ende: %+v", v)
	}
}

// --finish scheitert, bevor etwas eingesetzt ist: Datenbank nicht zurückspielen, Stand nicht fehlerhaft.
func TestFinishFailsBeforeSwap(t *testing.T) {
	a, rec, clk, _ := jobTestAgent(t)
	rec.stage = nil
	newStageFake(t, a).ready()
	rec.fail["script --finish"] = true
	if _, err := a.startSingleJob(context.Background(), "knopf", false); err != nil {
		t.Fatal(err)
	}
	runJob(t, a, clk, 10)
	got := rec.all()
	if !strings.HasSuffix(got, "script --finish | script --rollback "+jobOldSHA+" --no-restart | psql-unlock | start-pdh") {
		t.Fatalf("Befehlsfolge: %s", got)
	}
	if v := a.jobView(); v.Phase != string(ha.UpFailed) || len(a.windowSnapshot().Faulty) != 0 {
		t.Fatalf("Ende: %+v", v)
	}
}

// Rückweg: erst das alte Programm, dann die Datenbank. Scheitert danach der Bau des alten Stands, läuft trotzdem das
// alte Programm.
func TestRollbackPutsProgramBackFirst(t *testing.T) {
	for _, buildFails := range []bool{false, true} {
		a, rec, clk, health := jobTestAgent(t)
		f := newStageFake(t, a)
		rec.stage = nil
		f.ready()
		rec.fail["script --rollback "+jobOldSHA] = buildFails
		rec.on["script --finish"] = func() {
			f.program("neu")
			_ = os.Remove(filepath.Join(buildStageDir, ".bereit"))
			f.put(".rueckweg", jobOldSHA+" "+sumOf("alt")+"\n")
		}
		rec.on["script --program-back "+jobOldSHA] = func() { f.program("alt"); f.put(".eingesetzt", jobOldSHA+" "+sumOf("alt")+"\n") }
		health.set("nie")
		rec.on["script --rollback "+jobOldSHA] = func() {
			health.set("0.77.8")
			f.put(".built-commit", jobOldSHA+"\n")
		}
		if _, err := a.startSingleJob(context.Background(), "knopf", false); err != nil {
			t.Fatal(err)
		}
		runJob(t, a, clk, 40)
		start := ""
		if buildFails {
			start = " | start-pdh"
		}
		want := "script --finish | stop-pdh | pdh-active | script --program-back " + jobOldSHA +
			" | createdb | pg_restore | terminate | rename | script --rollback " + jobOldSHA + start + " | psql-unlock"
		if got := rec.all(); !strings.HasSuffix(got, want) {
			t.Fatalf("buildFails=%v\n got: %s\nwant: …%s", buildFails, got, want)
		}
		if v := a.jobView(); strings.Contains(v.Result, "bitte von Hand") || strings.Contains(v.Result, "nicht eingespielt") != buildFails {
			t.Errorf("buildFails=%v: %q", buildFails, v.Result)
		}
	}
}

// Rechner aus mitten im Zurücksetzen: pdh kann wieder laufen – vor der Datenbank erneut stoppen; ein abgebrochener
// Lauf des alten Stands wird wiederholt, aber nicht endlos.
func TestRollbackResumes(t *testing.T) {
	a, rec, clk, health := jobTestAgent(t)
	f := newStageFake(t, a)
	rec.stage = nil
	f.program("neu")
	f.put(".rueckweg", jobOldSHA+" "+sumOf("alt")+"\n")
	rec.on["script --program-back "+jobOldSHA] = func() { f.program("alt"); f.put(".eingesetzt", jobOldSHA+" "+sumOf("alt")+"\n") }
	now := clk.now()
	job := func(step string) {
		a.sj.job = singleJob{Finishing: true, RbStep: step, CountdownMin: 2, LockMaxMin: 60, Dump: "x", Job: ha.UpdateJob{ID: "einzel-1",
			Target: jobNewSHA, OldVersion: "0.77.8", Old: map[string]string{jobSelf: jobOldSHA}, Phase: ha.UpRollback,
			StartedAt: now, PhaseAt: now, LockedAt: now, Result: "Test"}}
		rec.mu.Lock()
		rec.list = nil
		rec.mu.Unlock()
	}
	health.set("0.77.8")
	rec.on["script --rollback "+jobOldSHA] = func() { f.put(".built-commit", jobOldSHA+"\n") }
	job(rbRestore)
	runJob(t, a, clk, 20)
	if got := rec.all(); !strings.HasPrefix(got, "stop-pdh | pdh-active | script --program-back "+jobOldSHA+" | createdb") {
		t.Fatalf("Datenbank ohne Stopp zurückgespielt: %s", got)
	}

	_ = os.Remove(filepath.Join(buildStageDir, ".built-commit"))
	job(rbVerify)
	runJob(t, a, clk, 20)
	if got := rec.all(); got != "script --rollback "+jobOldSHA+" | psql-unlock" {
		t.Fatalf("abgebrochener Lauf nicht wiederholt: %s", got)
	}

	// fertig gelaufen, der Agent ist nur neu gestartet: nicht wiederholen
	job(rbVerify)
	runJob(t, a, clk, 20)
	if got := rec.all(); got != "psql-unlock" {
		t.Fatalf("fertiger Lauf wiederholt: %s", got)
	}

	// der Agent stirbt jedes Mal im Lauf: nach rbMaxTries ist Schluss
	_ = os.Remove(filepath.Join(buildStageDir, ".built-commit"))
	delete(rec.on, "script --rollback "+jobOldSHA)
	job(rbVerify)
	a.sj.job.RbTries = rbMaxTries
	runJob(t, a, clk, 20)
	if got := rec.all(); got != "psql-unlock" {
		t.Fatalf("endlos wiederholt: %s", got)
	}
}

// Rückweg-Kopie fehlt oder ist beschädigt: erst das alte Programm bauen und einsetzen, dann die Datenbank. Gelingt
// auch das nicht, bleiben Datenbank und neues Programm zusammen.
func TestRollbackNeedsOldProgramBeforeDatabase(t *testing.T) {
	for name, tc := range map[string]struct{ kept, buildFails bool }{
		"Kopie fehlt": {}, "Kopie beschädigt": {kept: true}, "Bau scheitert": {buildFails: true},
	} {
		a, rec, clk, health := jobTestAgent(t)
		f := rec.stage
		rec.stage = nil
		f.ready()
		rec.fail["script --program-back "+jobOldSHA] = true
		rec.fail["script --rollback "+jobOldSHA+" --no-restart"] = tc.buildFails
		health.set("nie")
		rec.on["script --finish"] = func() {
			f.after([]string{"--finish"})
			_ = os.Remove(filepath.Join(buildStageDir, ".rueckweg"))
			if tc.kept {
				f.put(".rueckweg", jobOldSHA+" "+sumOf("alt")+"\n")
			}
		}
		if !tc.buildFails {
			rec.on["script --rollback "+jobOldSHA+" --no-restart"] = func() { f.after([]string{"--rollback", jobOldSHA}) }
		}
		unfinished := false
		rec.on["createdb"] = func() { unfinished = !a.newProgramIn(jobNewSHA) && installUnfinished(jobOldSHA) }
		rec.on["script --rollback "+jobOldSHA] = func() { health.set("0.77.8"); f.after([]string{"--rollback", jobOldSHA}) }
		if _, err := a.startSingleJob(context.Background(), "knopf", false); err != nil {
			t.Fatal(err)
		}
		runJob(t, a, clk, 40)
		got, v := rec.all(), a.jobView()
		if tc.buildFails {
			if strings.Contains(got, "createdb") || !strings.Contains(got, "start-pdh") || !strings.Contains(v.Result, "bitte von Hand prüfen") && !strings.Contains(v.Result, "Bitte von Hand prüfen") {
				t.Errorf("%s: %s\n%s", name, got, v.Result)
			}
			continue
		}
		if !strings.Contains(got, "script --rollback "+jobOldSHA+" --no-restart | createdb") || !unfinished {
			t.Errorf("%s: Datenbank ohne altes Programm zurückgespielt (%v): %s", name, unfinished, got)
		}
	}
}

// W1: Der wiederholte Abschluss scheitert, das neue Programm läuft aber gesund: nicht zurücksetzen.
func TestResumedFinishFailureLeavesVerdictToCheck(t *testing.T) {
	b, rec, clk, health, _ := interruptAtFinish(t, func(f *stageFake) { f.program("neu") })
	rec.fail["script --finish"] = true
	health.set("0.77.9")
	runJob(t, b, clk, 10)
	if v := b.jobView(); v.Phase != string(ha.UpDone) || strings.Contains(rec.all(), "createdb") {
		t.Fatalf("%s: %+v", rec.all(), v)
	}
}

// K2: nach dem Einsetzen länger aus als die Höchstdauer der Sperre – trotzdem abschließen und eine Prüffrist geben.
func TestResumeAfterSwapLongOutage(t *testing.T) {
	b, rec, clk, health, _ := interruptAtFinish(t, func(f *stageFake) { f.program("neu") })
	clk.add(3 * time.Hour)
	health.set("startet noch")
	rec.on["script --finish"] = func() { _ = os.Remove(filepath.Join(buildStageDir, ".bereit")) }
	b.jobStep(context.Background())
	clk.add(time.Minute)
	b.jobStep(context.Background())
	health.set("0.77.9")
	runJob(t, b, clk, 10)
	if got := rec.all(); got != "script --finish | psql-unlock" || b.jobView().Phase != string(ha.UpDone) {
		t.Fatalf("%s: %+v", got, b.jobView())
	}
}

// dasselbe, wenn der Ausfall erst in der Prüfung kommt
func TestResumeInVerifyLongOutage(t *testing.T) {
	b, rec, clk, health, f := interruptAtFinish(t, func(*stageFake) {})
	f.after([]string{"--finish"})
	b.sj.job.Job.Phase, b.sj.job.Job.PhaseAt = ha.UpVerifyNew, clk.now()
	if err := b.jobPut(b.sj.job); err != nil {
		t.Fatal(err)
	}
	clk.add(3 * time.Hour)
	b.loadSingleJob()
	health.set("startet noch")
	b.jobStep(context.Background())
	health.set("0.77.9")
	runJob(t, b, clk, 10)
	if got := rec.all(); strings.Contains(got, "stop-pdh") || b.jobView().Phase != string(ha.UpDone) {
		t.Fatalf("%s: %+v", got, b.jobView())
	}
}

// K3: Im Countdown hat jemand von Hand die neue Version eingesetzt: keine Kopie der geänderten Datenbank, nichts
// zurückdrehen. Liegt dagegen nur nichts mehr bereit, bleibt das alte Programm.
func TestManualInstallDuringCountdown(t *testing.T) {
	for _, abort := range []bool{false, true} {
		for _, half := range []bool{false, true} {
			a, rec, clk, _ := jobTestAgent(t)
			if _, err := a.startSingleJob(context.Background(), "knopf", false); err != nil {
				t.Fatal(err)
			}
			a.jobStep(context.Background())
			rec.stage.program("neu")
			if !half {
				rec.stage.after([]string{"--finish"})
			}
			if abort {
				_ = a.abortSingleJob("Anna")
			}
			runJob(t, a, clk, 10)
			got, v := rec.all(), a.jobView()
			if strings.Contains(got, "pg_dump") || strings.Contains(got, "--rollback") || !strings.Contains(v.Result, "von Hand eingesetzt") {
				t.Errorf("abort=%v half=%v: %s\n%s", abort, half, got, v.Result)
			}
		}
	}
	a, rec, clk, _ := jobTestAgent(t)
	if _, err := a.startSingleJob(context.Background(), "knopf", false); err != nil {
		t.Fatal(err)
	}
	a.jobStep(context.Background())
	_ = os.Remove(filepath.Join(buildStageDir, ".bereit"))
	runJob(t, a, clk, 10)
	if got := rec.all(); strings.Contains(got, "pg_dump") || !strings.Contains(got, "--rollback "+jobOldSHA+" --no-restart") {
		t.Errorf("Ablage weg: %s", got)
	}
}

// Älteres Skript (setzt beim Bauen sofort ein, führt keine Ablage): vor Countdown und Kopie abbrechen.
func TestOldScriptWithNewAgentStops(t *testing.T) {
	a, rec, clk, _ := jobTestAgent(t)
	f := rec.stage
	rec.stage = nil
	rec.on["script --commit "+jobNewSHA+" --no-restart"] = func() { f.program("neu"); f.put(".built-commit", jobNewSHA+"\n") }
	if _, err := a.startSingleJob(context.Background(), "knopf", false); err != nil {
		t.Fatal(err)
	}
	runJob(t, a, clk, 5)
	want := "script --commit " + jobNewSHA + " --no-restart | script --rollback " + jobOldSHA + " --no-restart"
	if got := rec.all(); got != want || len(a.windowSnapshot().Faulty) != 0 {
		t.Fatalf("%s %+v", got, a.jobView())
	}
}

// Die Zielversion steht schon in bin/pdh (N3): das sagen, nicht „Skript passt nicht“; nichts zurückdrehen.
func TestTargetAlreadyInstalled(t *testing.T) {
	a, rec, clk, _ := jobTestAgent(t)
	f := rec.stage
	rec.stage = nil
	f.program("neu")
	prep := "script --commit " + jobNewSHA + " --no-restart"
	rec.on[prep] = func() {
		f.put(".bereit", "commit="+jobNewSHA+"\nvorher="+jobNewSHA+"\npdh_alt="+sumOf("neu")+"\npdh_neu="+sumOf("neu")+"\nschoner=\n")
	}
	if _, err := a.startSingleJob(context.Background(), "knopf", false); err != nil {
		t.Fatal(err)
	}
	runJob(t, a, clk, 5)
	v := a.jobView()
	if got := rec.all(); got != prep || !strings.Contains(v.Result, "schon eingesetzt") || strings.Contains(v.Result, "passt nicht") || len(a.windowSnapshot().Faulty) != 0 {
		t.Fatalf("%s %+v", got, v)
	}
}

// Sperrkonflikt: warten; bleibt er, entscheidet die Ablage – nicht die Annahme „nichts eingesetzt“.
func TestFinishLockConflict(t *testing.T) {
	for _, tc := range []struct {
		name  string
		busy  int
		neu   bool
		phase ha.UpdatePhase
	}{{"kurz", 3, false, ha.UpDone}, {"dauerhaft, nichts eingesetzt", 99, false, ha.UpFailed}, {"dauerhaft, neues Programm drin", 99, true, ha.UpDone}} {
		a, rec, clk, health := jobTestAgent(t)
		f, inner, left := rec.stage, a.updateRun, tc.busy
		a.updateRun = func(args []string) {
			if args[0] != "--finish" || left == 0 {
				inner(args)
				if args[0] == "--finish" {
					health.set("0.77.9")
				}
				return
			}
			left--
			if tc.neu {
				f.program("neu")
				health.set("0.77.9")
			}
			a.mu.Lock()
			a.status.Running, a.status.Success = false, false
			a.status.Output = "Abbruch, nichts geaendert: Ein anderes Update laeuft gerade.\n"
			a.mu.Unlock()
		}
		if _, err := a.startSingleJob(context.Background(), "knopf", false); err != nil {
			t.Fatal(err)
		}
		runJob(t, a, clk, 20)
		if v := a.jobView(); v.Phase != string(tc.phase) || strings.Contains(rec.all(), "createdb") {
			t.Errorf("%s: %s %+v", tc.name, rec.all(), v)
		}
	}
}

// K4: Der Stand lässt sich vor --finish nicht speichern (Datenträger voll): nicht einsetzen.
func TestFinishNeedsSavedState(t *testing.T) {
	a, rec, clk, _ := jobTestAgent(t)
	rec.on["pg_dump"] = func() {
		a.stateWrite = func(string, any) error { return os.ErrPermission }
	}
	if _, err := a.startSingleJob(context.Background(), "knopf", false); err != nil {
		t.Fatal(err)
	}
	runJob(t, a, clk, 10)
	if got := rec.all(); strings.Contains(got, "--finish") || !strings.HasSuffix(got, "start-pdh") {
		t.Fatal(got)
	}
}

// Der Lauf --rollback scheitert samt Start des PDH: begrenzt wiederholen und den Schritt nennen.
func TestRollbackRetriesWhenServiceStaysDown(t *testing.T) {
	a, rec, clk, health := jobTestAgent(t)
	health.set("nie")
	rec.fail["script --rollback "+jobOldSHA], rec.fail["start-pdh"] = true, true
	if _, err := a.startSingleJob(context.Background(), "knopf", false); err != nil {
		t.Fatal(err)
	}
	runJob(t, a, clk, 40)
	if n := strings.Count(rec.all(), "script --rollback "+jobOldSHA); n != rbMaxTries {
		t.Errorf("%d Läufe: %s", n, rec.all())
	}
	if v := a.jobView(); !strings.Contains(v.Result, "pdh nicht gestartet") || strings.Count(v.Result, "alter Stand nicht eingespielt") != 1 {
		t.Error(v.Result)
	}
}
