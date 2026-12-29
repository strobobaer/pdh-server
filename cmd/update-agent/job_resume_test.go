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

// interruptAtFinish: Auftrag bis zum Beginn von --finish; dann „Stromausfall“ und ein neuer Agent. during ist der
// Zustand der Ablage in diesem Augenblick.
func interruptAtFinish(t *testing.T, during func(*stageFake)) (*updateAgent, *jobRec, *jobClock, *jobHealth, *stageFake) {
	t.Helper()
	a, rec, clk, health := jobTestAgent(t)
	f := newStageFake(t, a)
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
	f.program("neu")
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
	if got := rec.all(); !strings.HasPrefix(got, "stop-pdh | pdh-active | createdb") {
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
