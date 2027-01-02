package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/ha"
)

// savedJob: der Auftrag auf dem Datenträger.
func savedJob(t *testing.T) (s singleJob) {
	t.Helper()
	if b, err := os.ReadFile(singleJobFile()); err == nil {
		if err := json.Unmarshal(b, &s); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// haStored: pdh-ha ist eingerichtet (diese Knoten), antwortet aber nicht.
func haStored(t *testing.T, kinds ...string) {
	t.Helper()
	t.Setenv("PDH_HA_SOCKET", filepath.Join(t.TempDir(), "fehlt.sock"))
	var nodes []string
	for _, k := range kinds {
		nodes = append(nodes, `{"kind":"`+k+`"}`)
	}
	for n, c := range map[string]string{"node.json": "{}", "cluster.json": `{"nodes":[` + strings.Join(nodes, ",") + `]}`} {
		if err := os.WriteFile(filepath.Join(os.Getenv("PDH_HA_ETC"), n), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// Einspielen oder Tausch gelingt nicht, die neue Version bleibt. Strom weg an jeder Stelle: War das PDH einmal frei, wird nie
// mehr eingespielt oder getauscht – dazwischen kann gebucht worden sein.
func TestRollbackKeepIsFinal(t *testing.T) {
	for _, step := range []string{"pg_restore", "rename"} {
		run := func(at int) (*rbWorld, bool) {
			w := newRbWorld(t)
			w.fail[step] = -1
			w.crashAt = at
			return w, w.until(40)
		}
		w, _ := run(0)
		w.end("ohne Ausfall", pairNew)
		free := 0
		for at, total := 1, w.n; at <= total; at++ {
			w, crashed := run(at)
			where := fmt.Sprintf("%s, Stelle %d", step, at)
			if !crashed {
				t.Fatalf("%s: kein Ausfall", where)
			}
			released := w.lock != nil && lockBytes(t) == "" || w.hits["start-pdh"] > 0
			w.fail = map[string]int{} // jetzt gelänge es
			renames, dumps := w.hits["rename"], w.hits["pg_restore"]
			w.boot()
			if w.until(60) || !w.a.startLockRecover(context.Background()) {
				t.Fatalf("%s: nicht beendet", where)
			}
			if !released {
				continue
			}
			free++
			w.end(where, pairNew)
			if w.hits["rename"] != renames || w.hits["pg_restore"] != dumps {
				t.Fatalf("%s: nach der Freigabe noch einmal eingespielt: %s", where, w.rec.all())
			}
		}
		if free == 0 {
			t.Fatal("keine Stelle nach der Freigabe")
		}
	}
}

// Die Entscheidung lässt sich nicht speichern: Auftragsdatei weg, erst dann ist das PDH frei. Geht auch das nicht, bleibt es aus.
func TestRollbackKeepNotSaved(t *testing.T) {
	w := newRbWorld(t)
	w.fail["rename"] = -1
	save := w.a.stateWrite
	w.a.stateWrite = func(p string, v any) error {
		if s, ok := v.(singleJob); ok && s.RbStep == rbKeep {
			return os.ErrPermission
		}
		return save(p, v)
	}
	started := 0
	w.rec.on["start-pdh"] = func() {
		started++
		if _, err := os.Stat(singleJobFile()); err == nil {
			t.Error("PDH frei, während der Auftrag noch zurücksetzt")
		}
	}
	if w.until(40) || started == 0 {
		t.Fatal("nicht beendet")
	}
	w.end("danach", pairNew)

	// Auch die Auftragsdatei lässt sich nicht entfernen (hier: ein Ordner mit Inhalt).
	w = newRbWorld(t)
	w.fail["rename"] = -1
	save = w.a.stateWrite
	w.a.stateWrite = func(p string, v any) error {
		if s, ok := v.(singleJob); ok && s.RbStep == rbKeep {
			_ = os.Remove(singleJobFile())
			_ = os.MkdirAll(filepath.Join(singleJobFile(), "x"), 0o700)
			return os.ErrPermission
		}
		return save(p, v)
	}
	for i := 0; i < 3; i++ {
		w.a.jobStep(context.Background())
	}
	if w.running || lockBytes(t) == "" || !w.a.singleJobActive() {
		t.Fatalf("PDH frei ohne gespeicherte Entscheidung: %s", w.rec.all())
	}
	_ = os.RemoveAll(singleJobFile())
	w.a.stateWrite = save
	if w.until(20) {
		t.Fatal("Abbruch")
	}
	w.end("später", pairNew)
}

// Sperre von Hand entfernt und gearbeitet: nie erneut einspielen.
func TestRollbackSwapWithoutLockKeepsNew(t *testing.T) {
	for _, known := range []bool{true, false} {
		w := newRbWorld(t)
		s := savedJob(t)
		s.RbStep, s.RbMadeDB = rbSwap, "101"
		if known {
			s.RbOldDB, s.RbNewDB = "101", "100"
		}
		w.rec.dbs["pdh_rueckweg"] = "101"
		if err := writeStateJSON(singleJobFile(), s); err != nil {
			t.Fatal(err)
		}
		w.boot()
		if w.until(20) {
			t.Fatal("Abbruch")
		}
		w.end("danach", pairNew)
		if w.hits["pg_restore"]+w.hits["rename"]+w.hits["createdb"] != 0 || w.rec.dbs["pdh_rueckweg"] != "" {
			t.Fatalf("noch einmal eingespielt: %s %v", w.rec.all(), w.rec.dbs)
		}
	}
}

// pdh-ha antwortet nicht: Es gilt die gespeicherte Knotenliste. Ein Einzelserver setzt weiter zurück.
func TestRollbackWithSilentHA(t *testing.T) {
	w := newRbWorld(t)
	haStored(t, "node")
	if w.until(40) {
		t.Fatal("Abbruch")
	}
	w.end("danach", pairOld)
	for kinds, want := range map[string]string{"node": "einzel", "node witness": "einzel", "node node": "verbund", "node node witness": "verbund", "": "unklar"} {
		haStored(t, strings.Fields(kinds)...)
		cluster, err := w.a.haMember(context.Background())
		got := map[bool]string{true: "verbund", false: "einzel"}[cluster]
		if err != nil {
			got = "unklar"
		}
		if got != want {
			t.Errorf("%q: %s (%v), will %s", kinds, got, err, want)
		}
	}
}

// Nicht feststellbar, ob Verbund: Sperre bleibt. Nach der Freigabe wird der Start wiederholt, bis das PDH läuft – auch wenn der
// Agent dazwischen neu startet.
func TestStartLockRecoverKeepsTrying(t *testing.T) {
	w := newRbWorld(t)
	_ = os.Remove(singleJobFile())
	w.running = false
	if err := startLockSet(testLock()); err != nil {
		t.Fatal(err)
	}
	w.boot()
	haStored(t)
	if w.a.startLockRecover(context.Background()) || lockBytes(t) == "" || w.running {
		t.Fatal("freigegeben, obwohl der Verbund nicht feststellbar ist")
	}
	haStored(t, "node")
	w.fail["start-pdh"] = 2
	if w.a.startLockRecover(context.Background()) || lockBytes(t) != "" || w.running {
		t.Fatal("erster Start gelungen?")
	}
	b := &updateAgent{mode: "systemd", repoDir: w.a.repoDir} // nur der Agent startet neu, das PDH bleibt aus
	b.dr.Config = drDefaults()
	b.windowDefaults()
	w.wire(b)
	b.loadSingleJob()
	if b.startLockRecover(context.Background()) {
		t.Fatal("aufgegeben, obwohl das PDH nicht läuft")
	}
	if !b.startLockRecover(context.Background()) {
		t.Fatal("dritter Versuch")
	}
	w.end("danach", pairNew)
	n := w.hits["start-pdh"]
	if !b.startLockRecover(context.Background()) || w.hits["start-pdh"] != n {
		t.Fatal("startet weiter, obwohl das PDH läuft")
	}
	// ein laufender Auftrag startet und stoppt pdh selbst
	b.startDueSet()
	b.sj.job.Job.Phase = ha.UpLocked
	if b.startLockRecover(context.Background()) || w.hits["start-pdh"] != n {
		t.Fatal("mitten im Auftrag gestartet")
	}
}

// Auftrag eines Agenten von vor 0.82.550: altes Programm eingesetzt, Datenbank noch neu oder schon getauscht.
func legacyWorld(t *testing.T, step string, swapped bool) *rbWorld {
	w := newRbWorld(t)
	s := savedJob(t)
	s.RbStep = step
	if err := writeStateJSON(singleJobFile(), s); err != nil {
		t.Fatal(err)
	}
	w.rec.stage.after([]string{"--program-back", jobOldSHA})
	_ = os.Remove(filepath.Join(buildStageDir, ".vorwaerts")) // kannte er nicht
	_ = os.Remove(filepath.Join(buildStageDir, "programm.vorwaerts"))
	w.rec.dbs["pdh_fehlgeschlagen_202001010000"] = "7"
	if swapped {
		w.rec.dbs["pdh"], w.rec.dbs[pgName("pdh", "_fehlgeschlagen_"+w.clk.now().Format("200601021504"))] = "101", "100"
		w.rec.oid = 101
	}
	w.running, w.n = false, 0
	return w
}

func (w *rbWorld) bootLegacy() {
	w.t.Helper()
	w.crashAt = 0
	if _, err := os.Stat(startLockFile()); err != nil && w.pair() == "" {
		w.loose = true // bis zum ersten Stopp läuft die Mischung: Der ältere Agent kannte keine Sperre
		w.running = true
	} else {
		w.running = err != nil
	}
	b := &updateAgent{mode: "systemd", repoDir: w.a.repoDir}
	b.dr.Config = drDefaults()
	b.windowDefaults()
	w.wire(b)
	b.loadSingleJob()
	w.a = b
}

func TestRollbackFinishesLegacyJob(t *testing.T) {
	for _, step := range []string{rbProgram, rbRestore} {
		for _, swapped := range []bool{false, true} {
			w := legacyWorld(t, step, swapped)
			w.bootLegacy()
			if w.until(40) {
				t.Fatal("Abbruch")
			}
			total := w.n
			w.end(step, pairOld)
			if want := map[bool]int{true: 0, false: 1}[swapped]; w.hits["rename"] != want || w.hits["pg_restore"] != want {
				t.Fatalf("%s getauscht=%v: %s", step, swapped, w.rec.all())
			}
			for at := 1; at <= total; at++ {
				w := legacyWorld(t, step, swapped)
				w.bootLegacy()
				w.crashAt = at
				if !w.until(40) {
					t.Fatalf("Stelle %d: kein Ausfall", at)
				}
				done := w.hits["rename"]
				w.bootLegacy()
				if w.until(60) || !w.a.startLockRecover(context.Background()) {
					t.Fatalf("%s getauscht=%v Stelle %d: nicht beendet", step, swapped, at)
				}
				w.end(fmt.Sprintf("%s getauscht=%v Stelle %d", step, swapped, at), pairOld)
				if (swapped || done > 0) && w.hits["rename"] != done {
					t.Fatalf("Stelle %d: zweimal getauscht", at)
				}
			}
		}
	}
	// Die Sicherung lässt sich nicht einspielen: Auftrag offen, PDH aus, gesperrt. Später gelingt es.
	w := legacyWorld(t, rbRestore, false)
	w.bootLegacy()
	w.fail["pg_restore"] = -1
	for i := 0; i < 3; i++ {
		w.a.jobStep(context.Background())
		if w.running || lockBytes(t) == "" || !w.a.singleJobActive() || w.a.startLockRecover(context.Background()) {
			t.Fatalf("Takt %d: läuft=%v Sperre=%q", i, w.running, lockBytes(t))
		}
	}
	w.fail = map[string]int{}
	if w.until(40) {
		t.Fatal("Abbruch")
	}
	w.end("später", pairOld)
}

// Tausch dauerhaft, bevor die Sperre fallen darf; offene Sitzungen halten das Entfernen nicht auf.
func TestRollbackScriptsDurableAndForced(t *testing.T) {
	on, begin := strings.Index(jobRbRenameScript, "SET synchronous_commit = on;"), strings.Index(jobRbRenameScript, "BEGIN;")
	if on < 0 || begin < on {
		t.Error("Tausch nicht ausdrücklich dauerhaft")
	}
	for _, s := range []string{jobRbCreateScript, jobRbDropScript} {
		if strings.Count(s, "DROP DATABASE") != 1 || !strings.Contains(s, `DROP DATABASE IF EXISTS :"rb" WITH (FORCE);`) {
			t.Errorf("Entfernen scheitert an offenen Sitzungen: %s", s)
		}
	}
}

// Eine gleichnamige Datenbank, die dieser Auftrag nicht angelegt hat, bleibt beim Abbruch.
func TestRollbackDropsOnlyOwnDatabase(t *testing.T) {
	w := newRbWorld(t)
	w.rec.fail["pg_restore"] = true
	w.rec.on["pg_restore"] = func() { w.rec.mu.Lock(); w.rec.dbs["pdh_rueckweg"] = "77"; w.rec.mu.Unlock() } // jemand legt sie neu an
	if w.until(40) {
		t.Fatal("Abbruch")
	}
	w.end("danach", pairNew)
	if w.rec.dbs["pdh_rueckweg"] != "77" || w.hits["dropdb"] != 0 {
		t.Fatalf("fremde Datenbank entfernt: %v", w.rec.dbs)
	}
}

// Ein Installationsskript läuft: nichts messen, nichts entfernen. Gemessen und entfernt wird unter derselben Sperre, und sie
// ist frei, während der Agent selbst install_update.sh aufruft.
func TestStartLockReleaseUnderInstallLock(t *testing.T) {
	a, rec, _, _ := jobTestAgent(t)
	if err := startLockSet(testLock()); err != nil {
		t.Fatal(err)
	}
	rec.stage.program("neu")
	rec.dbs = map[string]string{"pdh": "100"}
	a.lockInstall = func() (func(), error) { return nil, errUpdateBusy }
	if released, state, err := a.startLockRelease(context.Background()); released || state != "" || !errors.Is(err, errUpdateBusy) || lockBytes(t) == "" {
		t.Fatalf("neben einer Installation freigegeben: %v %q %v", released, state, err)
	}
	held := false
	a.lockInstall = func() (func(), error) {
		held = true
		return func() {
			held = false
			if lockBytes(t) != "" {
				t.Error("vor dem Entfernen losgelassen")
			}
		}, nil
	}
	host := a.haRun
	a.haRun = func(ctx context.Context, script string, env map[string]string, out io.Writer) error {
		if script == jobDBOIDScript && !held {
			t.Error("gemessen ohne Sperre")
		}
		return host(ctx, script, env, out)
	}
	if released, state, err := a.startLockRelease(context.Background()); !released || state != pairNew || err != nil || held {
		t.Fatalf("%v %q %v", released, state, err)
	}

	w := newRbWorld(t)
	run := w.a.updateRun
	w.a.lockInstall = a.lockInstall
	w.a.updateRun = func(args []string) {
		if held {
			t.Error("install_update.sh aufgerufen, während der Agent dessen Sperre hält")
		}
		run(args)
	}
	if w.until(40) {
		t.Fatal("Abbruch")
	}
	w.end("danach", pairOld)
}

// Entsperren von Hand: erst der Agent aus, dann Auftrag und Sperre weg, dann starten – in Datei, Protokoll und Handbuch gleich.
func TestStartLockManualSteps(t *testing.T) {
	t.Setenv("PDH_DR_STATE_DIR", "/var/lib/pdh-dr")
	help := readRepoFile(t, "../../web/templates/help.gohtml")
	help = help[strings.Index(help, `id="hb-startsperre"`):]
	for name, s := range map[string]string{"Hinweis": startLockHint(), "Handbuch": help} {
		for _, w := range []string{"sudo systemctl stop pdh-update-agent", "update-job.json", "pdh-startsperre.json", "sudo systemctl start pdh pdh-update-agent"} {
			i := strings.Index(s, w)
			if i < 0 {
				t.Fatalf("%s: %q fehlt oder steht zu früh", name, w)
			}
			s = s[i:]
		}
	}
	for _, w := range []string{"Datei oder Verzeichnis nicht gefunden", "„Zurücksetzen beginnt“", "<b>wartung</b>"} {
		if !strings.Contains(help, w) {
			t.Errorf("Handbuch ohne %q", w)
		}
	}
	w := newRbWorld(t)
	var buf strings.Builder
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	w.a.jobRollback(&singleJob{Finishing: true}, "Test", false)
	if !strings.Contains(buf.String(), "Zurücksetzen beginnt") {
		t.Error("Beginn nicht protokolliert")
	}
}

// Solange die Sicherung eingespielt wird, liegt die Sperre schon: Ein Start von Hand geht nicht, Buchungen gehen nie verloren.
func TestRollbackLocksBeforeRestore(t *testing.T) {
	w := newRbWorld(t)
	w.rec.on["pg_restore"] = func() {
		l, present, err := startLockGet()
		if !present || err != nil || l.New.DB != "100" || l.Old.DB != w.rec.dbs["pdh_rueckweg"] {
			t.Errorf("Sperre beim Einspielen: %+v %v %v", l, present, err)
		}
		if w.running || w.a.jobHost(context.Background(), jobStartScript, nil) == nil {
			t.Error("PDH startet während des Einspielens")
		}
	}
	if w.until(40) {
		t.Fatal("Abbruch")
	}
	w.end("danach", pairOld)
}

// Strom weg beim Einspielen: gesperrt bleibt es, und es beginnt mit einer frischen zweiten Datenbank. Die Sperre ist dabei nie weg.
func TestRollbackPowerLossDuringRestore(t *testing.T) {
	w := newRbWorld(t)
	w.rec.on["pg_restore"] = func() { panic(rbCrash{}) }
	if !w.until(40) {
		t.Fatal("kein Ausfall")
	}
	half := w.rec.dbs["pdh_rueckweg"]
	w.boot()
	if w.running || lockBytes(t) == "" || half == "" {
		t.Fatal("PDH läuft nach dem Neustart")
	}
	delete(w.rec.on, "pg_restore")
	for _, l := range []string{"createdb", "armed", "pg_restore", "rename"} {
		w.rec.on[l] = func() {
			if lockBytes(t) == "" {
				t.Errorf("%s ohne Sperre", l)
			}
		}
	}
	if w.until(40) {
		t.Fatal("Abbruch")
	}
	w.end("danach", pairOld)
	if w.rec.dbs["pdh"] == half {
		t.Fatal("halb eingespielte Datenbank produktiv")
	}
}

// Von Hand entsperrt, während die Sicherung eingespielt wird, mit und ohne Neustart: Die neue Version bleibt, nichts wird getauscht.
func TestRollbackUnlockedDuringRestore(t *testing.T) {
	for _, crash := range []bool{false, true} {
		w := newRbWorld(t)
		w.rec.on["pg_restore"] = func() {
			_ = os.Remove(startLockFile())
			w.start()
			if crash {
				panic(rbCrash{})
			}
		}
		if w.until(40) != crash {
			t.Fatal("Ablauf")
		}
		if crash {
			w.rec.on = map[string]func(){}
			w.boot()
			if w.until(20) {
				t.Fatal("Abbruch")
			}
		}
		w.end("danach", pairNew)
		if w.hits["rename"] != 0 || w.rec.dbs["pdh"] != "100" || w.rec.dbs["pdh_rueckweg"] != "" {
			t.Fatalf("crash=%v: %s %v", crash, w.rec.all(), w.rec.dbs)
		}
	}
}

// Der ausstehende Start lässt sich nicht speichern (Datenträger voll): Ein gesundes Paar bleibt deshalb nicht gesperrt. Der Start
// steht dann nur im Speicher aus.
func TestStartLockReleaseWithoutStartNote(t *testing.T) {
	a, rec, _, _ := jobTestAgent(t)
	if err := startLockSet(testLock()); err != nil {
		t.Fatal(err)
	}
	rec.stage.program("neu")
	rec.dbs = map[string]string{"pdh": "100"}
	a.stateWrite = func(string, any) error { return os.ErrPermission }
	if released, _, err := a.startLockRelease(context.Background()); !released || err != nil || lockBytes(t) != "" {
		t.Fatalf("bleibt gesperrt: %v %v", released, err)
	}
	if !a.startIsDue() {
		t.Fatal("ausstehender Start vergessen")
	}
}

// pg_restore füllt den Datenträger: Solange die zweite Datenbank da ist, lässt sich nichts speichern. Sie geht zuerst fort; die
// neue Version läuft, auch wenn das Speichern danach immer noch nicht geht.
func TestRollbackFullDisk(t *testing.T) {
	// Auftrag eines älteren Agenten: kein Abbruch möglich, aber der Platz wird frei, und später gelingt es.
	w := legacyWorld(t, rbRestore, false)
	w.bootLegacy()
	save := w.a.stateWrite
	full := false
	w.rec.fail["pg_restore"] = true
	w.rec.on["pg_restore"] = func() { full = true }
	w.a.stateWrite = func(p string, v any) error {
		if full && w.rec.dbs["pdh_rueckweg"] != "" {
			return errors.New("no space left on device")
		}
		return save(p, v)
	}
	w.a.jobStep(context.Background())
	if !full || w.running || lockBytes(t) == "" || w.rec.dbs["pdh_rueckweg"] != "" {
		t.Fatalf("älterer Auftrag: %s %v", w.rec.all(), w.rec.dbs)
	}
	w.rec.fail["pg_restore"], full = false, false
	w.rec.on["pg_restore"] = func() {}
	if w.until(40) {
		t.Fatal("Abbruch")
	}
	w.end("älterer Auftrag", pairOld)

	for _, always := range []bool{false, true} {
		w := newRbWorld(t)
		save, full := w.a.stateWrite, false
		w.rec.fail["pg_restore"] = true
		w.rec.on["pg_restore"] = func() { full = true }
		w.rec.on["start-pdh"] = func() {
			if w.rec.dbs["pdh_rueckweg"] != "" {
				t.Error("zweite Datenbank beim Start noch da")
			}
		}
		w.a.stateWrite = func(p string, v any) error {
			if full && (always || w.rec.dbs["pdh_rueckweg"] != "") {
				return errors.New("no space left on device")
			}
			return save(p, v)
		}
		if w.until(40) {
			t.Fatal("Abbruch")
		}
		w.end("danach", pairNew)
		if !full || w.rec.dbs["pdh_rueckweg"] != "" || w.a.singleJobActive() {
			t.Fatalf("immer=%v: %v", always, w.rec.dbs)
		}
	}
}

// Strom weg beim Einspielen, danach trägt eine fremde Datenbank den produktiven Namen: Die Sperre übernimmt sie nicht, nichts
// wird eingespielt oder getauscht.
func TestRollbackRestartRefusesOtherDatabase(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		w := newRbWorld(t)
		if legacy {
			w = legacyWorld(t, rbRestore, false)
			w.bootLegacy()
		}
		w.rec.on["pg_restore"] = func() { panic(rbCrash{}) }
		if !w.until(40) {
			t.Fatal("kein Ausfall")
		}
		delete(w.rec.on, "pg_restore")
		locked, dumps, made := lockBytes(t), w.hits["pg_restore"], w.hits["createdb"]
		w.rec.dbs["pdh"] = "77"
		w.boot()
		for i := 0; i < 3; i++ {
			w.a.jobStep(context.Background())
		}
		if w.running || lockBytes(t) != locked || w.rec.dbs["pdh"] != "77" || w.hits["rename"] != 0 || w.hits["pg_restore"] != dumps || w.hits["createdb"] != made {
			t.Fatalf("älter=%v: %s %v", legacy, w.rec.all(), w.rec.dbs)
		}
	}
}

// Läuft das PDH, ist der Start erledigt: Wer es danach absichtlich stoppt, findet es nicht wieder gestartet.
func TestStartNoteClearedAtOnce(t *testing.T) {
	for _, fail := range []string{"", "pg_restore"} {
		w := newRbWorld(t)
		w.fail[fail] = -1
		if w.until(40) {
			t.Fatal("Abbruch")
		}
		if _, err := os.Stat(startDueFile()); err == nil || w.a.startIsDue() {
			t.Errorf("%q: Vermerk bleibt", fail)
		}
		w.running = false // absichtlich gestoppt
		if !w.a.startLockRecover(context.Background()) || w.running {
			t.Errorf("%q: wieder gestartet", fail)
		}
	}
}

// Ein Altauftrag benutzt nie das Kennzeichen der Notfallskripte.
func TestLegacyLockIsNoMaintenance(t *testing.T) {
	w := legacyWorld(t, rbRestore, false)
	w.bootLegacy()
	seen := false
	w.rec.on["pg_restore"] = func() {
		l, present, err := startLockGet()
		seen = present && err == nil && !l.Wartung && !strings.Contains(lockBytes(t), "wartung")
	}
	if w.until(40) || !seen {
		t.Fatalf("Sperre: %q", w.lock)
	}
}
