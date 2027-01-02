package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/ha"
)

// Zurücksetzen am nachgestellten Server: Das PDH darf nie mit einem Programm und einer Datenbank laufen, die nicht
// zusammengehören – auch nicht nach einem Stromausfall an beliebiger Stelle.

type rbWorld struct {
	t       *testing.T
	a       *updateAgent
	rec     *jobRec
	clk     *jobClock
	health  *jobHealth
	running bool
	n       int            // Eingriffe bisher (je einer vor und nach jeder Wirkung)
	crashAt int            // Stromausfall bei diesem Eingriff; 0 = keiner
	fail    map[string]int // so oft scheitert der Befehl ohne Wirkung; negativ = immer
	lock    []byte         // zuletzt gesehene Sperre
	hits    map[string]int // gelungene Befehle
	loose   bool           // Auftrag eines älteren Agenten: Die Mischung läuft bis zum ersten Stopp
}

type rbCrash struct{}

// newRbWorld: neue Version eingesetzt und gescheitert, das Zurücksetzen beginnt.
func newRbWorld(t *testing.T) *rbWorld {
	t.Helper()
	a, rec, clk, health := jobTestAgent(t)
	w := &rbWorld{t: t, a: a, rec: rec, clk: clk, health: health, running: true, fail: map[string]int{}, hits: map[string]int{}}
	rec.stage.after([]string{"--finish"})
	rec.stage.keep()
	rec.dbs, rec.oid, rec.head = map[string]string{"pdh": "100"}, 100, jobNewSHA
	rec.fail["pdh-active"] = false
	health.set("0.77.9")
	now := clk.now()
	w.wire(a)
	if err := a.jobPut(singleJob{Finishing: true, RbStep: rbStop, CountdownMin: 2, LockMaxMin: 60, Dump: "x", Job: ha.UpdateJob{ID: "einzel-1",
		Target: jobNewSHA, TargetVersion: "0.77.9", OldVersion: "0.77.8", Old: map[string]string{jobSelf: jobOldSHA}, Phase: ha.UpRollback,
		StartedAt: now, PhaseAt: now, LockedAt: now, Result: "Test"}}); err != nil {
		t.Fatal(err)
	}
	w.n = 0
	return w
}

func (w *rbWorld) program() string { b, _ := os.ReadFile(w.rec.stage.bin); return string(b) }

// pair: welches Paar liegt vor ("" = Mischung)?
func (w *rbWorld) pair() string {
	w.rec.mu.Lock()
	defer w.rec.mu.Unlock()
	switch p, db := w.program(), w.rec.dbs["pdh"]; {
	case p == "neu" && db == "100":
		return pairNew
	case p == "alt" && db != "100" && db != "":
		return pairOld
	}
	return ""
}

// check: Mischung nur unter der Sperre und mit gestopptem PDH.
func (w *rbWorld) check(where string) {
	w.t.Helper()
	b, err := os.ReadFile(startLockFile())
	if err == nil {
		w.lock = b
	}
	if err == nil {
		w.loose = false
	}
	if w.pair() == "" && (w.running || err != nil) && !w.loose {
		w.t.Fatalf("%s: Mischung läuft=%v gesperrt=%v: %q %v", where, w.running, err == nil, w.program(), w.rec.dbs)
	}
}

func (w *rbWorld) point(where string) {
	w.check(where)
	if w.n++; w.n == w.crashAt {
		panic(rbCrash{})
	}
}

func (w *rbWorld) fails(label string) bool {
	n := w.fail[label]
	if n > 0 {
		w.fail[label]--
	}
	return n != 0
}

func (w *rbWorld) wire(a *updateAgent) {
	a.wireJobFakes(w.rec, w.clk)
	host, run := a.haRun, a.updateRun
	a.haRun = func(ctx context.Context, script string, env map[string]string, out io.Writer) error {
		if script == jobDBOIDScript || script == jobRbFailedScript {
			return host(ctx, script, env, out)
		}
		label := jobHostLabel(script)
		w.point("vor " + label)
		_, err := os.Stat(startLockFile())
		switch {
		case w.fails(label), script == jobStartScript && err == nil: // systemd: Assertion failed
			_ = w.rec.add(label+"!", env)
			return io.ErrUnexpectedEOF
		case script == jobIsActiveScript && !w.running:
			return io.ErrUnexpectedEOF
		}
		if err := host(ctx, script, env, out); err != nil {
			return err
		}
		w.hits[label]++
		switch script {
		case jobStartScript:
			w.start()
		case jobStopScript:
			w.running = false
		}
		w.point("nach " + label)
		return nil
	}
	a.updateRun = func(args []string) {
		label := "script " + strings.Join(args, " ")
		w.point("vor " + label)
		if w.fails(label) {
			_ = w.rec.add(label+"!", nil)
			a.mu.Lock()
			a.status.Running, a.status.Success = false, false
			a.mu.Unlock()
			return
		}
		run(args)
		w.hits[label]++
		if args[0] == "--rollback" {
			if _, err := os.Stat(startLockFile()); err == nil {
				w.t.Fatal("--rollback unter der Sperre")
			}
			w.start()
		}
		w.point("nach " + label)
	}
	a.stateWrite = func(p string, v any) error {
		w.point("vor dem Speichern")
		err := writeStateJSON(p, v)
		w.point("nach dem Speichern")
		return err
	}
}

func (w *rbWorld) start() {
	w.running = true
	w.health.set(map[string]string{"neu": "0.77.9", "alt": "0.77.8"}[w.program()])
	w.check("Start")
}

// until führt den Auftrag aus; true = Stromausfall.
func (w *rbWorld) until(steps int) (crashed bool) {
	w.t.Helper()
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(rbCrash); !ok {
				panic(r)
			}
			crashed = true
		}
	}()
	runJob(w.t, w.a, w.clk, steps)
	return false
}

// boot: Rechner und Agent starten neu. systemd startet das PDH nur ohne Sperre.
func (w *rbWorld) boot() {
	w.crashAt = 0
	_, err := os.Stat(startLockFile())
	if w.running = err != nil; w.running {
		w.start()
	}
	w.check("Neustart")
	b := &updateAgent{mode: "systemd", repoDir: w.a.repoDir}
	b.dr.Config = drDefaults()
	b.windowDefaults()
	w.wire(b)
	b.loadSingleJob()
	w.a = b
}

func (w *rbWorld) end(where, want string) {
	w.t.Helper()
	w.check(where)
	if got := w.pair(); got != want || !w.running || lockBytes(w.t) != "" {
		w.t.Fatalf("%s: Paar %q, läuft=%v, Sperre %q: %s", where, got, w.running, lockBytes(w.t), w.rec.all())
	}
}

// Stromausfall vor und nach jedem einzelnen Eingriff, in vier Spielarten: einfach; die schon entfernte Sperre taucht wieder
// auf; der Datenbankdienst kommt beim Hochfahren später; die Auftragsdatei ist weg.
func TestRollbackSurvivesPowerLossAnywhere(t *testing.T) {
	w := newRbWorld(t)
	if w.until(40) {
		t.Fatal("ungewollter Abbruch")
	}
	w.end("ohne Ausfall", pairOld)
	total := w.n
	if total < 30 {
		t.Fatalf("nur %d Stellen", total)
	}
	mixed := 0
	for at := 1; at <= total; at++ {
		for _, kind := range []string{"einfach", "Sperre wieder da", "Datenbankdienst später", "ohne Auftrag"} {
			w, where := newRbWorld(t), fmt.Sprintf("Stelle %d, %s", at, kind)
			w.crashAt = at
			if !w.until(40) {
				t.Fatalf("%s: kein Ausfall", where)
			}
			swapped := w.pair() == pairOld
			if w.pair() == "" {
				mixed++
			}
			switch kind {
			case "Sperre wieder da":
				if w.lock == nil || !swapped {
					continue
				}
				if err := os.WriteFile(startLockFile(), w.lock, 0o600); err != nil {
					t.Fatal(err)
				}
			case "Datenbankdienst später":
				w.rec.down = true
			case "ohne Auftrag":
				_ = os.Remove(singleJobFile())
			}
			before, locked := w.pair(), lockBytes(t)
			goal := pairOld // Sperre war schon angekündigt, liegt aber nicht: Das PDH war frei, die neue Version bleibt
			if st := savedJob(t); before == pairNew && locked == "" && (st.RbOldDB != "" || st.RbStep == rbKeep) {
				goal = pairNew
			}
			renames, dumps := w.hits["rename"], w.hits["pg_restore"]
			w.boot()
			if w.rec.down {
				for i := 0; i < 2; i++ {
					w.a.startLockRecover(context.Background())
					if locked != "" && (lockBytes(t) != locked || w.running) {
						t.Fatalf("%s: ohne Datenbankdienst freigegeben", where)
					}
					if i == 0 && locked != "" {
						w.a.jobStep(context.Background())
						if !w.a.singleJobActive() {
							t.Fatalf("%s: Auftrag aufgegeben", where)
						}
					}
				}
				w.rec.down = false
			}
			if kind == "ohne Auftrag" {
				if !w.a.startLockRecover(context.Background()) {
					t.Fatalf("%s: bleibt gesperrt: %s", where, w.rec.all())
				}
				want := before
				if want == "" { // maßgeblich ist die vorhandene Datenbank
					if want = pairOld; w.rec.dbs["pdh"] == "100" {
						want = pairNew
					}
				}
				w.end(where, want)
				if w.hits["rename"] != renames || w.hits["pg_restore"] != dumps {
					t.Fatalf("%s: Datenbank ohne Auftrag geändert", where)
				}
				continue
			}
			if w.until(60) {
				t.Fatal("zweiter Ausfall")
			}
			if !w.a.startLockRecover(context.Background()) { // startLockLoop
				t.Fatalf("%s: bleibt gesperrt", where)
			}
			w.end(where, goal)
			if (swapped || goal == pairNew) && (w.hits["rename"] != renames || w.hits["pg_restore"] != dumps) {
				t.Fatalf("%s: Datenbank noch einmal eingespielt oder getauscht: %s", where, w.rec.all())
			}
			if v := w.a.jobView(); v.Active || v.Phase != string(ha.UpFailed) || strings.Contains(v.Result, "bitte von Hand") != (goal == pairNew) {
				t.Fatalf("%s: Ende %+v", where, v)
			}
		}
	}
	if mixed == 0 {
		t.Fatal("keine Stelle mitten im Tausch erreicht")
	}
}

// Jeder Abbruch: Die neue Version bleibt mit ihrer Datenbank und läuft, die Meldung nennt Grund und nächsten Befehl.
func TestRollbackAborts(t *testing.T) {
	back := "script --program-back " + jobOldSHA
	for name, tc := range map[string]struct {
		prep func(*rbWorld)
		want string
		not  []string // Befehle, die nicht gelaufen sein dürfen
	}{
		"nicht stoppbar":          {func(w *rbWorld) { w.fail["stop-pdh"] = -1 }, "ließ sich nicht stoppen", []string{"createdb", "armed", back}},
		"altes Programm fehlt":    {func(w *rbWorld) { _ = os.Remove(filepath.Join(buildStageDir, "programm.rueckweg")) }, "nicht (unverändert) aufgehoben", []string{"stop-pdh", "createdb", back}},
		"zweite Datenbank":        {func(w *rbWorld) { w.fail["createdb"] = -1 }, "nicht angelegt", []string{"armed", back, "rename"}},
		"Sicherung":               {func(w *rbWorld) { w.fail["pg_restore"] = -1 }, "Sicherung nicht eingespielt", []string{back, "rename"}},
		"Bedingung nicht wirksam": {func(w *rbWorld) { w.fail["armed"] = -1 }, "beachtet die Startsperre nicht", []string{back, "rename"}},
		"Sperre nicht geschrieben": {func(w *rbWorld) {
			if err := os.Mkdir(startLockFile()+".tmp", 0o755); err != nil {
				w.t.Fatal(err)
			}
		}, "Startsperre nicht geschrieben", []string{back, "rename"}},
		"Programm nicht eingesetzt": {func(w *rbWorld) { w.fail[back] = -1 }, "nicht eingesetzt", []string{"rename"}},
		"Datenbanktausch":           {func(w *rbWorld) { w.fail["rename"] = -1 }, "Datenbanken nicht getauscht", nil},
		"Verbund nicht feststellbar": {func(w *rbWorld) {
			w.rec.on["pg_restore"] = func() {
				if err := os.WriteFile(filepath.Join(os.Getenv("PDH_HA_ETC"), "node.json"), []byte("kaputt"), 0o600); err != nil {
					w.t.Fatal(err)
				}
			}
		}, "nicht feststellbar", []string{back, "rename"}},
		"im Verbund": {func(w *rbWorld) {
			w.rec.on["pg_restore"] = func() { haStored(w.t, "node", "node") }
		}, "gehört inzwischen zu einem Verbund", []string{back, "rename"}},
		"schon vorher im Verbund": {func(w *rbWorld) {
			w.rec.on["stop-pdh"] = func() { haStored(w.t, "node", "node") }
		}, "gehört inzwischen zu einem Verbund", []string{"createdb", back, "rename"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRbWorld(t)
			w.rec.dbs["pdh_rueckweg"] = "55" // Rest von früher
			tc.prep(w)
			if w.until(40) {
				t.Fatal("Abbruch")
			}
			w.end(name, pairNew)
			v := w.a.jobView()
			if v.Active || v.Phase != string(ha.UpFailed) || !strings.Contains(v.Result, tc.want) || !strings.Contains(v.Result, "0.77.9") ||
				!strings.Contains(v.Result, "unverändert") || !strings.Contains(v.Result, "sudo ") {
				t.Errorf("Ende: %+v", v)
			}
			if r := w.a.windowSnapshot().LastResult; !strings.Contains(r, "gescheitert") {
				t.Errorf("Fenster: %s", r)
			}
			for _, l := range tc.not {
				if w.hits[l] > 0 {
					t.Errorf("%s gelaufen: %s", l, w.rec.all())
				}
			}
			// Nur die selbst angelegte zweite Datenbank ist fort.
			rest := ""
			if w.hits["createdb"] == 0 {
				rest = "55"
			}
			if w.rec.dbs["pdh"] != "100" || w.rec.dbs["pdh_rueckweg"] != rest {
				t.Errorf("Datenbanken: %v", w.rec.dbs)
			}
		})
	}
}

// Tausch gescheitert und das neue Programm kommt nicht zurück: Sperre und Auftrag bleiben, das PDH startet nicht. Später
// gelingt es.
func TestRollbackStaysLockedWhenStuck(t *testing.T) {
	w := newRbWorld(t)
	w.fail["rename"], w.fail["script --program-back "+jobNewSHA] = -1, -1
	for i := 0; i < 3; i++ {
		w.a.jobStep(context.Background())
		w.check("fest")
		if w.running || lockBytes(t) == "" || !w.a.singleJobActive() || w.pair() != "" {
			t.Fatalf("Takt %d: läuft=%v Sperre=%q", i, w.running, lockBytes(t))
		}
		if w.a.startLockRecover(context.Background()) {
			t.Fatal("offener Auftrag und trotzdem freigegeben")
		}
	}
	if _, err := w.a.startSingleJob(context.Background(), "knopf", true); err == nil {
		t.Fatal("neues Update unter der Sperre")
	}
	w.fail = map[string]int{}
	if w.until(40) {
		t.Fatal("Abbruch")
	}
	w.end("später", pairOld)
}

// Ein einzelner Fehler beim Tausch wird wiederholt; der Rest eines früheren Rückwegs ist ersetzt, nie die produktive.
func TestRollbackRetriesSwapAndReplacesLeftover(t *testing.T) {
	w := newRbWorld(t)
	w.rec.dbs["pdh_rueckweg"] = "55"
	w.fail["rename"] = rbMaxTries - 1
	if w.until(40) {
		t.Fatal("Abbruch")
	}
	w.end("wiederholt", pairOld)
	if w.rec.dbs["pdh"] == "55" || w.rec.dbs["pdh_rueckweg"] != "" {
		t.Fatalf("Rest benutzt: %v", w.rec.dbs)
	}
	if c := jobRbCreateScript; !strings.Contains(c, `DROP DATABASE IF EXISTS :"rb" WITH (FORCE)`) || strings.Contains(c, `DROP DATABASE IF EXISTS :"db"`) {
		t.Fatal("Rest wird nicht entfernt")
	}
	// ein Name, zu dem es keinen zweiten gibt: nie löschen
	long := strings.Repeat("x", 63-len("_rueckweg")) + "_rueckweg"
	env, err := os.ReadFile(filepath.Join(w.a.repoDir, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.a.repoDir, ".env"), []byte(strings.Replace(string(env), "DATABASE_NAME=pdh", "DATABASE_NAME="+long, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.a.jobRbEnv(&singleJob{}); err == nil {
		t.Fatal("produktiver Name als zweiter Name")
	}
}

// Datenträger voll am Ende: Das beendete Zurücksetzen darf nach einem Neustart nicht noch einmal einspielen.
func TestRollbackEndNotSavedRemovesJob(t *testing.T) {
	w := newRbWorld(t)
	save := w.a.stateWrite
	w.a.stateWrite = func(p string, v any) error {
		if s, ok := v.(singleJob); ok && jobEnded(s.Job) {
			return os.ErrPermission
		}
		return save(p, v)
	}
	if w.until(40) {
		t.Fatal("Abbruch")
	}
	if _, err := os.Stat(singleJobFile()); err == nil {
		t.Fatal("offener Auftrag bleibt auf dem Datenträger")
	}
	w.boot()
	if w.a.singleJobActive() {
		t.Fatal("beginnt von vorn")
	}
	w.end("danach", pairOld)
}

// Ohne lesbaren Auftrag zählt nur, was da ist. Die Datenbank bleibt unberührt.
func TestStartLockRecover(t *testing.T) {
	for name, tc := range map[string]struct {
		prog, db, job string
		kept          bool
		want          string // "" = bleibt gesperrt
	}{
		"neues Programm, alte Datenbank":      {prog: "neu", db: "101", kept: true, want: pairOld},
		"altes Programm, neue Datenbank":      {prog: "alt", db: "100", kept: true, want: pairNew},
		"Auftragsdatei unlesbar":              {prog: "neu", db: "101", job: "kaputt", kept: true, want: pairOld},
		"Auftrag beendet":                     {prog: "neu", db: "101", job: `{"job":{"phase":"` + string(ha.UpFailed) + `"}}`, kept: true, want: pairOld},
		"passt schon":                         {prog: "alt", db: "101", want: pairOld},
		"unbekannte Datenbank":                {prog: "neu", db: "999", kept: true},
		"Datenbank fehlt":                     {prog: "neu", db: "", kept: true},
		"passendes Programm nicht aufgehoben": {prog: "neu", db: "101"},
		"Auftrag setzt noch zurück (job.go)":  {prog: "neu", db: "101", job: `{"job":{"phase":"` + string(ha.UpRollback) + `"}}`, kept: true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRbWorld(t)
			_ = os.Remove(singleJobFile())
			w.running = false
			w.rec.stage.program(tc.prog)
			_ = os.Remove(filepath.Join(buildStageDir, ".rueckweg"))
			if tc.kept {
				w.rec.stage.keep()
				w.rec.stage.put("programm.vorwaerts", "neu")
				w.rec.stage.put(".vorwaerts", jobNewSHA+" "+sumOf("neu")+"\n")
			}
			w.rec.dbs = map[string]string{"pdh": tc.db}
			if err := startLockSet(testLock()); err != nil {
				t.Fatal(err)
			}
			if tc.job != "" {
				if err := os.WriteFile(singleJobFile(), []byte(tc.job), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			before := lockBytes(t)
			w.boot()
			w.rec.down = true // der Dienst kommt erst später
			if w.a.startLockRecover(context.Background()) || lockBytes(t) != before || w.program() != tc.prog {
				t.Fatal("ohne Datenbankdienst etwas geändert")
			}
			w.rec.down = false
			ok := w.a.startLockRecover(context.Background())
			if w.rec.dbs["pdh"] != tc.db || len(w.rec.dbs) != 1 {
				t.Fatalf("Datenbank geändert: %v", w.rec.dbs)
			}
			if tc.want == "" {
				if ok || lockBytes(t) != before || w.program() != tc.prog || w.running {
					t.Fatalf("nicht unverändert: %v %q %q läuft=%v", ok, lockBytes(t), w.program(), w.running)
				}
				return
			}
			if !ok {
				t.Fatalf("bleibt gesperrt: %s", w.rec.all())
			}
			w.end(name, tc.want)
			if r := w.a.windowSnapshot().LastResult; !strings.Contains(r, "Zurücksetzen unterbrochen") {
				t.Errorf("Meldung: %q", r)
			}
		})
	}
}

// Die Schleife prüft, solange der Agent läuft: Eine Sperre kann auch später entstehen.
func TestStartLockLoopKeepsWatching(t *testing.T) {
	w := newRbWorld(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	every := startLockEvery
	t.Cleanup(func() { startLockEvery = every })
	startLockEvery = time.Millisecond
	// die Sperre kommt erst, wenn die Schleife schon läuft
	_ = os.Remove(singleJobFile())
	w.a.sj.job = singleJob{}
	done := make(chan struct{})
	go func() { w.a.startLockLoop(ctx); close(done) }()
	time.Sleep(50 * time.Millisecond)
	if err := startLockSet(testLock()); err != nil {
		t.Fatal(err)
	}
	for lockBytes(t) != "" && ctx.Err() == nil {
		time.Sleep(5 * time.Millisecond)
	}
	if ctx.Err() != nil {
		t.Fatal("spätere Sperre nicht bemerkt")
	}
	cancel()
	<-done
}
