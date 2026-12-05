package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/schoner"
)

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0}, {"1.0.1", "1.0.0", 1}, {"1.0.0", "1.0.1", -1},
		{"1.10.0", "1.9.0", 1}, {"2.0.0", "1.99.99", 1}, {"010.0.0", "9.0.0", 1},
		// ungültig liegt unter jeder gültigen Version
		{"1.0", "1.0.0", -1}, {"1.0.0", "1.0.0.1", 1}, {"x.y.z", "0.0.0", -1}, {"1.0.0-beta", "1.0.0", -1},
		{"", "", 0}, {" 1.0.0", "1.0.0", -1}, {"1.0.+1", "1.0.0", -1}, {"1.0.1234567890", "1.0.0", -1},
	} {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Errorf("compareVersions(%q, %q) = %d, will %d", c.a, c.b, got, c.want)
		}
	}
}

func goodOffer() *schoner.ProgramInfo {
	return &schoner.ProgramInfo{Version: "1.0.1", SHA256: strings.Repeat("aB", 32), Size: 5 << 20, Signed: true}
}

func TestDecideUpdate(t *testing.T) {
	with := func(f func(o *schoner.ProgramInfo)) *schoner.ProgramInfo {
		o := goodOffer()
		f(o)
		return o
	}
	for _, c := range []struct {
		name      string
		own       string
		offer     *schoner.ProgramInfo
		ownSigned bool
		itInstall bool
		want      bool
	}{
		{"neuer, signiert, eigene signiert", "1.0.0", goodOffer(), true, false, true},
		{"gleiche Version", "1.0.1", goodOffer(), true, false, false},
		{"ältere Version", "1.2.0", goodOffer(), true, false, false},
		{"Angebot unsigniert", "1.0.0", with(func(o *schoner.ProgramInfo) { o.Signed = false }), true, false, false},
		{"eigene Datei unsigniert", "1.0.0", goodOffer(), false, false, false},
		{"IT-Installation", "1.0.0", goodOffer(), true, true, false},
		{"kein Angebot", "1.0.0", nil, true, false, false},
		{"Größe 0", "1.0.0", with(func(o *schoner.ProgramInfo) { o.Size = 0 }), true, false, false},
		{"größer als 32 MB", "1.0.0", with(func(o *schoner.ProgramInfo) { o.Size = 32<<20 + 1 }), true, false, false},
		{"genau 32 MB", "1.0.0", with(func(o *schoner.ProgramInfo) { o.Size = 32 << 20 }), true, false, true},
		{"Prüfsumme kaputt", "1.0.0", with(func(o *schoner.ProgramInfo) { o.SHA256 = "abc" }), true, false, false},
		{"Prüfsumme kein Hex", "1.0.0", with(func(o *schoner.ProgramInfo) { o.SHA256 = strings.Repeat("zz", 32) }), true, false, false},
		{"Version unlesbar", "1.0.0", with(func(o *schoner.ProgramInfo) { o.Version = "1.1" }), true, false, false},
		{"eigene Version unlesbar", "dev", goodOffer(), true, false, false},
	} {
		if got := decideUpdate(c.own, c.offer, c.ownSigned, c.itInstall); got != c.want {
			t.Errorf("%s: %v, will %v", c.name, got, c.want)
		}
	}
}

func TestCandidateVersionOK(t *testing.T) {
	for _, c := range []struct {
		got, want, own string
		ok             bool
	}{
		{"1.0.1", "1.0.1", "1.0.0", true},
		{"1.0.1", "", "1.0.0", true},       // vor dem Tausch: nur neuer als das laufende Programm
		{"1.0.0", "1.0.1", "1.0.0", false}, // Datei passt nicht zum Angebot (Rückstufung unter falscher Nummer)
		{"1.0.0", "", "1.0.0", false},      // gleiche Version
		{"0.9.9", "", "1.0.0", false},      // Rückstufung, auch signiert nie
		{"", "1.0.1", "1.0.0", false},      // keine Version in der Datei
	} {
		if err := candidateVersionOK(c.got, c.want, c.own); (err == nil) != c.ok {
			t.Errorf("candidateVersionOK(%q, %q, %q) = %v", c.got, c.want, c.own, err)
		}
	}
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// stageDir: eine eigene Programmdatei in t.TempDir().
func stageDir(t *testing.T, content string) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), schoner.FileName)
	writeFile(t, exe, content)
	return exe
}

func readString(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("%s: %v", filepath.Base(name), err)
	}
	return string(b)
}

func TestStageAndApply(t *testing.T) {
	neu := []byte("NEUE-PROGRAMMDATEI")
	sum := shaHex(neu)
	okVerify := func(string) error { return nil }

	t.Run("falsche Prüfsumme", func(t *testing.T) {
		exe := stageDir(t, "ALT")
		err := stageUpdate(exe, bytes.NewReader(neu), shaHex([]byte("anders")), int64(len(neu)), okVerify)
		if err == nil || exists(exe+newSuffix) {
			t.Fatalf("%v, .neu=%v", err, exists(exe+newSuffix))
		}
	})
	t.Run("falsche Größe", func(t *testing.T) {
		exe := stageDir(t, "ALT")
		for _, size := range []int64{int64(len(neu)) - 1, int64(len(neu)) + 1, 0, -1, maxUpdateSize + 1} {
			if err := stageUpdate(exe, bytes.NewReader(neu), sum, size, okVerify); err == nil || exists(exe+newSuffix) {
				t.Errorf("Größe %d: %v, .neu=%v", size, err, exists(exe+newSuffix))
			}
		}
	})
	t.Run("Prüfsumme ungültig", func(t *testing.T) {
		exe := stageDir(t, "ALT")
		if err := stageUpdate(exe, bytes.NewReader(neu), "xyz", int64(len(neu)), okVerify); err == nil || exists(exe+newSuffix) {
			t.Fatal(err)
		}
	})
	t.Run("Lesefehler", func(t *testing.T) {
		exe := stageDir(t, "ALT")
		r := io.MultiReader(bytes.NewReader(neu[:4]), errReaderOf(errOffline))
		if err := stageUpdate(exe, r, sum, int64(len(neu)), okVerify); !errors.Is(err, errOffline) || exists(exe+newSuffix) {
			t.Fatal(err)
		}
	})
	t.Run("Prüfung der Signatur scheitert", func(t *testing.T) {
		exe := stageDir(t, "ALT")
		probe := errors.New("Probe: nicht signiert")
		var seen string
		err := stageUpdate(exe, bytes.NewReader(neu), sum, int64(len(neu)), func(p string) error {
			seen = readChecked(t, p) // geprüft wird die fertig geschriebene Datei
			return probe
		})
		if !errors.Is(err, probe) || exists(exe+newSuffix) || exists(exe+loadSuffix) || seen != string(neu) {
			t.Fatalf("%v .neu=%v .laden=%v gesehen=%q", err, exists(exe+newSuffix), exists(exe+loadSuffix), seen)
		}
		if readString(t, exe) != "ALT" {
			t.Fatal("eigene Datei verändert")
		}
	})
	t.Run("Erfolg, Tausch beim nächsten Start", func(t *testing.T) {
		exe := stageDir(t, "ALT")
		writeFile(t, exe+newSuffix, "alter Rest") // ein Rest eines abgebrochenen Ladens wird ersetzt
		var checked string
		err := stageUpdate(exe, bytes.NewReader(neu), strings.ToUpper(sum), int64(len(neu)), func(p string) error {
			checked = p
			return nil
		})
		// geprüft wird unter .laden, bereit liegt sie erst danach als .neu
		if err != nil || checked != exe+loadSuffix || readString(t, exe+newSuffix) != string(neu) || exists(exe+loadSuffix) {
			t.Fatalf("%v %q", err, checked)
		}
		if readString(t, exe) != "ALT" {
			t.Fatal("vor dem nächsten Start getauscht")
		}
		applied, err := applyStagedWith(exe, contentCheck("NEUE-"))
		if err != nil || !applied {
			t.Fatalf("%v %v", applied, err)
		}
		if readString(t, exe) != string(neu) || exists(exe+newSuffix) {
			t.Fatalf("nicht getauscht: %q", readString(t, exe))
		}
		// beim nächsten Aufruf: nichts mehr bereit, keine alte Datei mehr
		applied, err = applyStagedWith(exe, contentCheck("NEUE-"))
		if err != nil || applied || exists(exe+oldSuffix) {
			t.Fatalf("%v %v .alt=%v", applied, err, exists(exe+oldSuffix))
		}
	})
	t.Run("ohne .neu nichts", func(t *testing.T) {
		exe := stageDir(t, "ALT")
		called := false
		applied, err := applyStagedWith(exe, func(string, *heldFile) error { called = true; return nil })
		if applied || err != nil || called || readString(t, exe) != "ALT" {
			t.Fatalf("%v %v %v", applied, err, called)
		}
		if applied, err := applyStaged(""); applied || err != nil {
			t.Fatalf("leerer Pfad: %v %v", applied, err)
		}
	})
}

// readChecked liest eine Datei wie die Prüfung (openForCheck: teilt das Löschen mit dem Halt beim Bereitlegen).
func readChecked(t *testing.T, name string) string {
	t.Helper()
	h, err := openForCheck(name)
	if err != nil {
		t.Fatalf("%s: %v", filepath.Base(name), err)
	}
	defer h.Close()
	b, err := io.ReadAll(h.f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func errReaderOf(err error) io.Reader { return errReader{err} }

// contentCheck: Ersatz für die Prüfung von Signatur und Version – die bereitliegende Datei muss mit prefix beginnen;
// gelesen wird über das gehaltene Handle (wie die echte Prüfung).
func contentCheck(prefix string) func(string, *heldFile) error {
	return func(own string, cand *heldFile) error {
		b := make([]byte, len(prefix))
		if _, err := cand.f.ReadAt(b, 0); err != nil {
			return err
		}
		if string(b) != prefix {
			return errors.New("Probe: Prüfung gescheitert")
		}
		if _, err := os.Lstat(own); err != nil {
			return err
		}
		return nil
	}
}

// (4) Jeder Zwischenzustand eines unterbrochenen Tauschs endet mit einer lauffähigen Datei am Ziel.
func TestApplyStagedStates(t *testing.T) {
	type files struct{ exe, neu, alt string } // "" = fehlt
	for _, c := range []struct {
		name    string
		before  files
		applied bool
		wantErr bool
		after   files
	}{
		{"nur .neu", files{"ALT", "NEUE-1", ""}, true, false, files{"NEUE-1", "", ""}},
		{"nur .alt", files{"ALT", "", "VORIGE"}, false, false, files{"ALT", "", ""}},
		{"beide", files{"ALT", "NEUE-1", "VORIGE"}, true, false, files{"NEUE-1", "", ""}},
		{"keine exe, .alt und .neu (Absturz zwischen den Umbenennungen)", files{"", "NEUE-1", "ALT"}, true, false, files{"NEUE-1", "", ""}},
		{"keine exe, nur .alt (Rest vom Entfernen)", files{"", "", "ALT"}, false, false, files{"", "", "ALT"}},
		{"keine exe, nur .neu (nichts zum Vergleichen)", files{"", "NEUE-1", ""}, false, true, files{"", "", ""}},
		{".neu besteht die Prüfung nicht", files{"ALT", "FALSCH", ""}, false, true, files{"ALT", "", ""}},
	} {
		t.Run(c.name, func(t *testing.T) {
			exe := filepath.Join(t.TempDir(), schoner.FileName)
			for name, content := range map[string]string{exe: c.before.exe, exe + newSuffix: c.before.neu, exe + oldSuffix: c.before.alt} {
				if content != "" {
					writeFile(t, name, content)
				}
			}
			applied, err := applyStagedWith(exe, contentCheck("NEUE-"))
			if applied != c.applied || (err != nil) != c.wantErr {
				t.Fatalf("applied=%v err=%v", applied, err)
			}
			for name, want := range map[string]string{exe: c.after.exe, exe + newSuffix: c.after.neu, exe + oldSuffix: c.after.alt} {
				got := ""
				if exists(name) {
					got = readString(t, name)
				}
				if got != want {
					t.Errorf("%s: %q, will %q", filepath.Base(name), got, want)
				}
			}
		})
	}
}

// Scheitert das Einsetzen, liegt am Ziel weiter die alte Datei; die geprüfte .neu bleibt für den nächsten Start.
func TestApplyStagedKeepsOldOnFailure(t *testing.T) {
	exe := stageDir(t, "ALT")
	writeFile(t, exe+newSuffix, "NEUE-1")
	old := moveHeld
	defer func() { moveHeld = old }()
	moveHeld = func(*heldFile, string, bool) error { return errors.New("Probe: Einsetzen scheitert") }
	applied, err := applyStagedWith(exe, contentCheck("NEUE-"))
	if applied || err == nil {
		t.Fatalf("%v %v", applied, err)
	}
	if readString(t, exe) != "ALT" || exists(exe+oldSuffix) || readString(t, exe+newSuffix) != "NEUE-1" {
		t.Fatalf("exe=%q .alt=%v", readString(t, exe), exists(exe+oldSuffix))
	}
	moveHeld = old
	if applied, err := applyStagedWith(exe, contentCheck("NEUE-")); !applied || err != nil || readString(t, exe) != "NEUE-1" {
		t.Fatalf("zweiter Versuch: %v %v", applied, err)
	}
}

// Läuft die eigene Datei (wie der Bildschirmschoner selbst, der nach der Anmeldung einsetzt), bekommt sie den zweiten
// Namen .alt, der Zielname wird in einem Schritt ersetzt; .alt wird beim nächsten Start aufgeräumt.
func TestApplyStagedOverRunning(t *testing.T) {
	needWindows(t)
	la := fakeLocal(t)
	target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
	stop := runningCopy(t, target)
	defer stop()
	writeFile(t, target+newSuffix, "NEUE-1")
	applied, err := applyStagedWith(target, func(own string, cand *heldFile) error { return nil })
	if err != nil || !applied {
		t.Fatalf("%v %v", applied, err)
	}
	if readString(t, target) != "NEUE-1" || !exists(target+oldSuffix) || exists(target+newSuffix) {
		t.Fatalf("exe=%.10q .alt=%v .neu=%v", readString(t, target), exists(target+oldSuffix), exists(target+newSuffix))
	}
	stop()
	cleanupLeftovers(planInstall(target, la, `C:\Program Files`, `C:\Windows`))
	if exists(target + oldSuffix) {
		t.Error(".alt nach dem Aufräumen noch da")
	}
}

// Zwischen Prüfung und Tausch lässt sich die gehaltene .neu weder überschreiben noch umbenennen oder löschen.
func TestHeldFileLocked(t *testing.T) {
	needWindows(t)
	exe := stageDir(t, "ALT")
	writeFile(t, exe+newSuffix, "NEUE-1")
	var tries []error
	applied, err := applyStagedWith(exe, func(own string, cand *heldFile) error {
		tries = append(tries,
			os.WriteFile(exe+newSuffix, []byte("BOESE"), 0o600),
			os.Rename(exe+newSuffix, exe+".weg"),
			os.Remove(exe+newSuffix))
		return nil
	})
	if err != nil || !applied {
		t.Fatalf("%v %v", applied, err)
	}
	for i, e := range tries {
		if e == nil {
			t.Errorf("Zugriff %d während der Prüfung gelang", i)
		}
	}
	if readString(t, exe) != "NEUE-1" {
		t.Fatalf("eingesetzt: %q", readString(t, exe))
	}
}

// Beim Aufräumen nach einem Absturz mitten im Tausch wird die alte Datei zurückgelegt, nicht gelöscht; ein Rest vom
// Entfernen (nur .alt, kein .neu) wird gelöscht.
func TestCleanupLeftoversRestores(t *testing.T) {
	needWindows(t)
	la := fakeLocal(t)
	target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
	p := planInstall(filepath.Join(t.TempDir(), "Downloads", schoner.FileName), la, `C:\Program Files`, `C:\Windows`)
	writeFile(t, target+oldSuffix, "ALT")
	writeFile(t, target+newSuffix, "NEUE-1")
	cleanupLeftovers(p)
	if readString(t, target) != "ALT" || exists(target+oldSuffix) {
		t.Fatalf("nicht zurückgelegt: %v %v", exists(target), exists(target+oldSuffix))
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(target + newSuffix); err != nil {
		t.Fatal(err)
	}
	writeFile(t, target+oldSuffix, "ALT")
	cleanupLeftovers(p)
	if exists(target) || exists(target+oldSuffix) {
		t.Fatalf("Rest vom Entfernen: exe=%v .alt=%v", exists(target), exists(target+oldSuffix))
	}
}

// (1) Kein Selbst-Update ohne eigenes Ziel: IT-Installation, kein Benutzerordner, nicht vom Ziel gestartet,
// Verknüpfung im Weg.
func TestUpdateTarget(t *testing.T) {
	needWindows(t)
	la := fakeLocal(t)
	target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
	writeFile(t, target, "PROGRAMM")
	p := planInstall(target, la, `C:\Program Files`, `C:\Windows`)
	if got, ok := updateTarget(p); !ok || normWin(got) != normWin(target) {
		t.Fatalf("vom Ziel gestartet: %q %v (%+v)", got, ok, p)
	}
	for name, q := range map[string]installPlan{
		"IT-Installation":          planInstall(`C:\Program Files\PDH\`+schoner.FileName, la, `C:\Program Files`, `C:\Windows`),
		"IT-Installation mit Ziel": func() installPlan { q := p; q.ITInstall = true; return q }(),
		"kein Ziel":                func() installPlan { q := p; q.Target = ""; return q }(),
		"aus Downloads":            planInstall(filepath.Join(t.TempDir(), schoner.FileName), la, `C:\Program Files`, `C:\Windows`),
		"nicht auflösbar":          planWith(`relativ\x.scr`, la, []string{`C:\Program Files`}, asIs),
		"fremdes Ziel":             func() installPlan { q := p; q.Target = filepath.Join(la, "Programs", "X", schoner.FileName); return q }(),
	} {
		if got, ok := updateTarget(q); ok {
			t.Errorf("%s: Ziel %q", name, got)
		}
	}
	// Programs ist eine Verknüpfung: nie dorthin schreiben
	la2 := fakeLocal(t)
	elsewhere := filepath.Join(t.TempDir(), "woanders")
	writeFile(t, filepath.Join(elsewhere, "PDH", schoner.FileName), "FREMD")
	junction(t, filepath.Join(la2, "Programs"), elsewhere)
	p2 := planInstall(filepath.Join(la2, "Programs", "PDH", schoner.FileName), la2, `C:\Program Files`, `C:\Windows`)
	if got, ok := updateTarget(p2); ok {
		t.Errorf("über eine Verknüpfung: %q", got)
	}
}

// (1), (5): runUpdate lädt nur mit eigenem Ziel, nur wenn decideUpdate „holen“ sagt, und legt nur eine geprüfte
// .neu ab. Fehler des Ladens (gesperrt, offline) lassen nichts zurück.
func TestRunUpdate(t *testing.T) {
	needWindows(t)
	la := fakeLocal(t)
	target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
	writeFile(t, target, "ALT")
	plan := planInstall(target, la, `C:\Program Files`, `C:\Windows`)
	data := []byte("NEUE-PROGRAMMDATEI")
	offer := &schoner.ProgramInfo{Version: "9.0.0", SHA256: shaHex(data), Size: int64(len(data)), Signed: true}

	type calls struct{ signed, fetch, verify int }
	env := func(c *calls, p installPlan, fetchErr error) updateEnv {
		return updateEnv{
			plan: p, own: "1.0.0", offer: offer,
			signed: func(string) error { c.signed++; return nil },
			fetch: func(ctx context.Context, w io.Writer, max int64) error {
				c.fetch++
				if fetchErr != nil {
					return fetchErr
				}
				_, err := w.Write(data)
				return err
			},
			verify: func(own, cand, version string) error {
				c.verify++
				if normWin(own) != normWin(target) || cand != own+loadSuffix || version != "9.0.0" {
					return errors.New("falsche Angaben")
				}
				return nil
			},
		}
	}

	for name, p := range map[string]installPlan{
		"IT-Installation":          func() installPlan { q := plan; q.ITInstall = true; return q }(),
		"Ziel leer":                func() installPlan { q := plan; q.Target = ""; return q }(),
		"nicht vom Ziel gestartet": planInstall(filepath.Join(t.TempDir(), schoner.FileName), la, `C:\Program Files`, `C:\Windows`),
	} {
		var c calls
		staged, err := runUpdate(context.Background(), env(&c, p, nil))
		if staged || err != nil || c.fetch != 0 || exists(target+newSuffix) {
			t.Errorf("%s: staged=%v err=%v %+v", name, staged, err, c)
		}
	}

	var c calls
	e := env(&c, plan, nil)
	e.signed = func(string) error { c.signed++; return errors.New("nicht signiert") }
	if staged, _ := runUpdate(context.Background(), e); staged || c.fetch != 0 || c.signed != 1 {
		t.Errorf("eigene Datei unsigniert: %v %+v", staged, c)
	}

	c = calls{}
	e = env(&c, plan, nil)
	e.own = "9.0.0"
	if staged, err := runUpdate(context.Background(), e); staged || err != nil || c.fetch != 0 || c.signed != 0 {
		t.Errorf("schon aktuell: %v %v %+v", staged, err, c)
	}

	for _, ferr := range []error{errLocked, errRevoked, errOffline, errTooBig} {
		c = calls{}
		staged, err := runUpdate(context.Background(), env(&c, plan, ferr))
		if staged || !errors.Is(err, ferr) || exists(target+newSuffix) || c.verify != 0 {
			t.Errorf("%v: %v %v .neu=%v %+v", ferr, staged, err, exists(target+newSuffix), c)
		}
	}

	c = calls{}
	staged, err := runUpdate(context.Background(), env(&c, plan, nil))
	if !staged || err != nil || c.verify != 1 || readString(t, target+newSuffix) != string(data) || readString(t, target) != "ALT" {
		t.Fatalf("%v %v %+v", staged, err, c)
	}
}

// (5) Das Update (Einsetzen wie Laden) startet nur aus der laufenden Folienschau, einmal je Lauf; gesperrt oder
// entfernt wird eine bereitgelegte Datei verworfen.
func TestShouldStartUpdate(t *testing.T) {
	for st := stateShow; st <= stateGuard; st++ {
		if got := shouldStartUpdate(st, false); got != (st == stateShow) {
			t.Errorf("Zustand %d: %v", st, got)
		}
		if got := discardOnState(st); got != (st == stateLocked || st == stateRevoked) {
			t.Errorf("Verwerfen bei Zustand %d: %v", st, got)
		}
	}
	if shouldStartUpdate(stateShow, true) {
		t.Error("zweiter Start")
	}
}

// Entfernen räumt auch die Dateien des Updates (.neu, .alt, .laden, .abgelehnt, .zurueckgestellt) weg – nur eigene.
func TestUninstallRemovesStaged(t *testing.T) {
	needWindows(t)
	la := fakeLocal(t)
	target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
	all := []string{target, target + newSuffix, target + oldSuffix, target + loadSuffix, target + rejectSuffix,
		target + deferSuffix}
	for _, n := range all {
		writeFile(t, n, "X")
	}
	writeFile(t, filepath.Join(la, "Programs", "PDH", "fremd.txt"), "fremd")
	if res := uninstallWith(uninstallEnv{root: la}); res.Err != nil {
		t.Fatal(res.Err)
	}
	for _, n := range all {
		if exists(n) {
			t.Errorf("%s bleibt", filepath.Base(n))
		}
	}
	if !exists(filepath.Join(la, "Programs", "PDH", "fremd.txt")) {
		t.Error("fremde Datei gelöscht")
	}
}

func TestPEFileVersionNotPE(t *testing.T) {
	for _, b := range [][]byte{nil, []byte("kein Programm"), bytes.Repeat([]byte{0}, 4096)} {
		if v, err := peFileVersion(bytes.NewReader(b), int64(len(b))); err == nil {
			t.Errorf("%.10q: %q", b, v)
		}
	}
}
