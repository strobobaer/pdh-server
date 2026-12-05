//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"pdh/internal/schoner"
)

var errSimCrash = errors.New("Probe: Programm endet hier")

const stepOldWay = "nach zur Seite legen (alter Weg)"

// crashAt bricht (per panic, wie ein Programmende: Dateien bleiben, wie sie sind; offene Handles schließt Windows)
// an der Stelle step ab; reached merkt sich die erreichten Stellen.
type crashAt struct {
	step    string
	reached map[string]bool
}

func (c *crashAt) at(where string) {
	c.reached[where] = true
	if where == c.step {
		panic(errSimCrash)
	}
}

func runUntilCrash(t *testing.T, fn func()) (crashed bool) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			if r != errSimCrash {
				panic(r)
			}
			crashed = true
		}
	}()
	fn()
	return false
}

// wholeAt: am Ziel liegt genau die alte oder genau die neue Datei, vollständig – nie nichts, nie ein Teil.
func wholeAt(t *testing.T, target string, old, neu []byte) string {
	t.Helper()
	got, err := os.ReadFile(target)
	switch {
	case err != nil:
		t.Fatalf("am Ziel liegt nichts: %v", err)
	case bytes.Equal(got, old):
		return "alt"
	case bytes.Equal(got, neu):
		return "neu"
	}
	t.Fatalf("am Ziel liegt eine unvollständige oder fremde Datei (%d Bytes)", len(got))
	return ""
}

func okCheck(string, *heldFile) error { return nil }

// W1, Bedingung (4): Der Tausch über eine laufende Programmdatei bricht nach jedem einzelnen Schritt ab – am Ziel
// liegt jedes Mal eine vollständige Datei (alt oder neu), und der nächste Start (Aufräumen, Einsetzen nach der
// Anmeldung) endet mit der neuen.
func TestSwapNeverLeavesGap(t *testing.T) {
	neu := []byte("NEUE-PROGRAMMDATEI")
	steps := []string{
		"vor Ersetzen 1", "nach Ersetzen 1", // erster Versuch in einem Schritt (scheitert: die alte läuft)
		"vor zweitem Namen", "nach zweitem Namen", // .alt als harte Verknüpfung der alten Datei
		"vor Ersetzen 2", "nach Ersetzen 2", // neue Datei ersetzt den Zielnamen
		stepOldWay, // gibt es nur im alten Weg in zwei Schritten (Ziel → .alt): dort fehlte das Ziel
		"kein Abbruch",
	}
	for _, step := range steps {
		t.Run(step, func(t *testing.T) {
			la := fakeLocal(t)
			target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
			stop := runningCopy(t, target)
			defer stop()
			old, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target+newSuffix, neu, 0o600); err != nil {
				t.Fatal(err)
			}
			plan := planInstall(target, la, `C:\Program Files`, `C:\Windows`)

			c := &crashAt{step: step, reached: map[string]bool{}}
			origMove, origLink, origRename := moveHeld, linkOld, renameFile
			defer func() { moveHeld, linkOld, renameFile = origMove, origLink, origRename }()
			n := 0
			moveHeld = func(h *heldFile, to string, replace bool) error {
				n++
				c.at(fmt.Sprintf("vor Ersetzen %d", n))
				err := origMove(h, to, replace)
				c.at(fmt.Sprintf("nach Ersetzen %d", n))
				return err
			}
			linkOld = func(tg, alt string) error {
				c.at("vor zweitem Namen")
				err := origLink(tg, alt)
				c.at("nach zweitem Namen")
				return err
			}
			renameFile = func(a, b string) error {
				err := origRename(a, b)
				c.at(stepOldWay)
				return err
			}
			var applied bool
			crashed := runUntilCrash(t, func() { applied, err = applyStagedWith(target, okCheck) })
			switch {
			case step == stepOldWay && !c.reached[step]:
				t.Log("der Weg in zwei Schritten wird nicht mehr benutzt")
			case step != "kein Abbruch" && (!crashed || !c.reached[step]):
				t.Fatalf("Stelle %q nicht erreicht (erreicht: %v)", step, c.reached)
			}
			if !crashed && (err != nil || !applied) {
				t.Fatalf("ohne Abbruch: %v %v", applied, err)
			}
			state := wholeAt(t, target, old, neu)
			t.Logf("nach Abbruch %q: Ziel %s, .alt=%v, .neu=%v", step, state, exists(target+oldSuffix), exists(target+newSuffix))

			// nächster Start: Aufräumen vor dem Fenster, Einsetzen nach der Anmeldung
			moveHeld, linkOld, renameFile = origMove, origLink, origRename
			cleanupLeftovers(plan)
			wholeAt(t, target, old, neu)
			if _, err := applyStagedWith(target, okCheck); err != nil {
				t.Fatalf("nächster Start: %v", err)
			}
			if wholeAt(t, target, old, neu) != "neu" || exists(target+newSuffix) {
				t.Fatalf("nicht zu Ende eingesetzt: .neu=%v", exists(target+newSuffix))
			}
			stop()
			cleanupLeftovers(plan)
			if exists(target + oldSuffix) {
				t.Error(".alt bleibt nach Ende der alten Datei")
			}
		})
	}
}

// Nur ein Dateisystem ohne harte Verknüpfungen nimmt den alten Weg in zwei Schritten; bricht er genau dazwischen
// ab, fehlt das Ziel, und der Start der Datei aus dem Download legt die alte zurück.
func TestSwapFallbackWithoutHardLinks(t *testing.T) {
	neu := []byte("NEUE-PROGRAMMDATEI")
	la := fakeLocal(t)
	target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
	stop := runningCopy(t, target)
	defer stop()
	old, _ := os.ReadFile(target)
	if err := os.WriteFile(target+newSuffix, neu, 0o600); err != nil {
		t.Fatal(err)
	}
	origLink, origRename := linkOld, renameFile
	defer func() { linkOld, renameFile = origLink, origRename }()
	linkOld = func(string, string) error { return errNoHardLinks }
	renameFile = func(a, b string) error {
		if err := origRename(a, b); err != nil {
			return err
		}
		panic(errSimCrash) // zwischen den beiden Umbenennungen
	}
	if !runUntilCrash(t, func() { _, _ = applyStagedWith(target, okCheck) }) {
		t.Fatal("kein Abbruch")
	}
	if exists(target) {
		t.Fatal("Probe: Ziel sollte hier fehlen")
	}
	renameFile = origRename
	// Start aus dem Download (das Ziel selbst startet Windows nicht mehr)
	cleanupLeftovers(planInstall(filepath.Join(t.TempDir(), "Downloads", schoner.FileName), la, `C:\Program Files`, `C:\Windows`))
	if wholeAt(t, target, old, neu) != "alt" {
		t.Fatal("alte Datei nicht zurückgelegt")
	}
	// ohne Abbruch: der Weg in zwei Schritten setzt ein
	if applied, err := applyStagedWith(target, okCheck); err != nil || !applied || wholeAt(t, target, old, neu) != "neu" {
		t.Fatalf("Weg in zwei Schritten: %v %v", applied, err)
	}
}

// K1: Scheitert das Zur-Seite-Legen (Weg in zwei Schritten), nennt der Fehler dessen Grund, nicht den des ersten
// Versuchs.
func TestReplaceOwnAsideErrorText(t *testing.T) {
	exe := stageDir(t, "ALT")
	origLink, origRename := linkOld, renameFile
	defer func() { linkOld, renameFile = origLink, origRename }()
	linkOld = func(string, string) error { return errNoHardLinks }
	renameFile = func(string, string) error { return errors.New("Probe: zur Seite gescheitert") }
	err := replaceOwnBy(func(bool) error { return errors.New("Probe: erster Versuch") }, exe)
	if err == nil || !strings.Contains(err.Error(), "zur Seite gescheitert") {
		t.Fatalf("%v", err)
	}
	if readString(t, exe) != "ALT" {
		t.Fatal("Ziel verändert")
	}
}

// Fremde harte Verknüpfungen werden abgelehnt (nur der eigene zweite Name .alt ist gewollt): an der laufenden
// Zieldatei kein Tausch, an der .neu kein Einsetzen – die alte Datei bleibt.
func TestSwapRejectsForeignHardLinks(t *testing.T) {
	neu := []byte("NEUE-PROGRAMMDATEI")
	t.Run("Ziel mit fremdem Namen", func(t *testing.T) {
		la := fakeLocal(t)
		target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
		stop := runningCopy(t, target)
		defer stop()
		old, _ := os.ReadFile(target)
		if err := os.Link(target, filepath.Join(filepath.Dir(target), "fremd.exe")); err != nil {
			t.Skip(err)
		}
		if err := os.WriteFile(target+newSuffix, neu, 0o600); err != nil {
			t.Fatal(err)
		}
		applied, err := applyStagedWith(target, okCheck)
		if applied || err == nil || !strings.Contains(err.Error(), "harte Verknüpfungen") {
			t.Fatalf("%v %v", applied, err)
		}
		if wholeAt(t, target, old, neu) != "alt" || exists(target+oldSuffix) {
			t.Fatalf(".alt=%v", exists(target+oldSuffix))
		}
	})
	t.Run(".neu mit fremdem Namen", func(t *testing.T) {
		exe := stageDir(t, "ALT")
		if err := os.WriteFile(exe+newSuffix, neu, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(exe+newSuffix, filepath.Join(filepath.Dir(exe), "fremd.bin")); err != nil {
			t.Skip(err)
		}
		called := false
		applied, err := applyStagedWith(exe, func(string, *heldFile) error { called = true; return nil })
		if applied || err == nil || called || readString(t, exe) != "ALT" {
			t.Fatalf("%v %v geprüft=%v", applied, err, called)
		}
	})
	t.Run(".alt ist ein fremder Name einer anderen Datei", func(t *testing.T) {
		la := fakeLocal(t)
		target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
		stop := runningCopy(t, target)
		defer stop()
		other := filepath.Join(t.TempDir(), "andere.bin")
		writeFile(t, other, "ANDERE")
		if err := os.Link(other, target+oldSuffix); err != nil {
			t.Skip(err)
		}
		if err := os.WriteFile(target+newSuffix, neu, 0o600); err != nil {
			t.Fatal(err)
		}
		// der fremde Name wird nur entfernt (die andere Datei bleibt), danach ordentlich getauscht
		if applied, err := applyStagedWith(target, okCheck); err != nil || !applied {
			t.Fatalf("%v %v", applied, err)
		}
		if readString(t, other) != "ANDERE" || readString(t, target) != string(neu) {
			t.Fatal("andere Datei oder Ziel falsch")
		}
	})
}

// TestHelperStage ist der Kindprozess für TestStageCrash: er legt bereit und endet an der Stelle
// PDH_SCHONER_STAGE_AT hart (os.Exit, ohne Aufräumen – wie ein Programmende mitten im Laden).
func TestHelperStage(t *testing.T) {
	if os.Getenv("PDH_SCHONER_TESTHELPER") != "laden" {
		return
	}
	exe, at := os.Getenv("PDH_SCHONER_STAGE_EXE"), os.Getenv("PDH_SCHONER_STAGE_AT")
	data := bytes.Repeat([]byte("NEUE-PROGRAMMDATEI "), 4096)
	sum := sha256.Sum256(data)
	var r io.Reader = bytes.NewReader(data)
	verify := func(string) error { return nil }
	switch at {
	case "schreiben":
		r = io.MultiReader(bytes.NewReader(data[:len(data)/2]), exitReader{})
	case "pruefen":
		verify = func(string) error { os.Exit(3); return nil }
	case "umbenennen":
		moveHeld = func(*heldFile, string, bool) error { os.Exit(3); return nil }
	}
	if err := stageUpdate(exe, r, hex.EncodeToString(sum[:]), int64(len(data)), verify); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(4)
	}
	os.Exit(0)
}

type exitReader struct{}

func (exitReader) Read([]byte) (int, error) { os.Exit(3); return 0, nil }

// W2: Endet das Programm an irgendeiner Stelle des Bereitlegens (Maus bewegt → os.Exit, Absturz), bleibt höchstens
// eine .laden zurück; der nächste Start löscht sie und setzt nichts Ungeprüftes ein. Nur ein zu Ende geprüftes
// Bereitlegen ergibt eine .neu.
func TestStageCrash(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	for _, c := range []struct {
		at       string
		code     int
		wantLoad bool // .laden bleibt nach dem Abbruch liegen
		wantNeu  bool
	}{
		{"schreiben", 3, true, false},
		{"pruefen", 3, true, false},
		{"umbenennen", 3, true, false}, // geprüft, aber noch nicht umbenannt
		{"fertig", 0, false, true},     // Gegenprobe: zu Ende geprüft
	} {
		t.Run(c.at, func(t *testing.T) {
			la := fakeLocal(t)
			target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
			writeFile(t, target, "ALT")
			cmd := exec.Command(self, "-test.run=^TestHelperStage$", "-test.count=1")
			cmd.Env = append(os.Environ(), "PDH_SCHONER_TESTHELPER=laden",
				"PDH_SCHONER_STAGE_EXE="+target, "PDH_SCHONER_STAGE_AT="+c.at)
			out, err := cmd.CombinedOutput()
			code := 0
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != c.code {
				t.Fatalf("Kindprozess: Code %d (%s)", code, out)
			}
			if exists(target+loadSuffix) != c.wantLoad || exists(target+newSuffix) != c.wantNeu {
				t.Fatalf("nach Abbruch: .laden=%v .neu=%v", exists(target+loadSuffix), exists(target+newSuffix))
			}
			// nächster Start: Aufräumen vor dem Fenster, Einsetzen nach der Anmeldung
			cleanupLeftovers(planInstall(target, la, `C:\Program Files`, `C:\Windows`))
			if exists(target + loadSuffix) {
				t.Fatal(".laden nach dem Start nicht gelöscht")
			}
			checked := false
			applied, err := applyStagedWith(target, func(string, *heldFile) error { checked = true; return nil })
			if c.wantNeu {
				if err != nil || !applied || !checked {
					t.Fatalf("Gegenprobe: %v %v", applied, err)
				}
				return
			}
			if applied || checked || readString(t, target) != "ALT" {
				t.Fatalf("Ungeprüftes eingesetzt: %v %v geprüft=%v", applied, err, checked)
			}
		})
	}
}

// K5: Eine Datei, die beim Einsetzen endgültig durchfällt, wird gemerkt: nicht neu geladen, beim nächsten Mal ohne
// Prüfung verworfen; eine neue Datei (andere Prüfsumme) wird wieder geladen.
func TestRejectedNotReloaded(t *testing.T) {
	la := fakeLocal(t)
	target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
	writeFile(t, target, "ALT")
	plan := planInstall(target, la, `C:\Program Files`, `C:\Windows`)
	bad := []byte("NEUE-ABER-FALSCH")
	writeFile(t, target+newSuffix, string(bad))
	fail := final(errors.New("Probe: neue Programmdatei von einem anderen Zertifikat signiert"))
	if applied, err := applyStagedWith(target, func(string, *heldFile) error { return fail }); applied || !errors.Is(err, fail) {
		t.Fatalf("%v %v", applied, err)
	}
	if exists(target+newSuffix) || !exists(target+rejectSuffix) {
		t.Fatalf(".neu=%v Vermerk=%v", exists(target+newSuffix), exists(target+rejectSuffix))
	}
	fetches := 0
	env := func(data []byte) updateEnv {
		return updateEnv{
			plan: plan, own: "1.0.0",
			offer:  &schoner.ProgramInfo{Version: "9.0.0", SHA256: shaHex(data), Size: int64(len(data)), Signed: true},
			signed: func(string) error { return nil },
			fetch: func(ctx context.Context, w io.Writer, max int64) error {
				fetches++
				_, err := w.Write(data)
				return err
			},
			verify: func(string, string, string) error { return nil },
		}
	}
	if staged, err := runUpdate(context.Background(), env(bad)); staged || !errors.Is(err, errRejected) || fetches != 0 {
		t.Fatalf("dieselbe Datei neu geladen: %v %v %d", staged, err, fetches)
	}
	// liegt sie (von Hand oder durch ein Zeitlimit) doch wieder da: ohne Prüfung weg
	writeFile(t, target+newSuffix, string(bad))
	called := false
	if applied, err := applyStagedWith(target, func(string, *heldFile) error { called = true; return nil }); applied ||
		!errors.Is(err, errRejected) || called || exists(target+newSuffix) {
		t.Fatalf("%v %v geprüft=%v", applied, err, called)
	}
	// eine neue Datei wird wieder geladen
	good := []byte("NEUE-RICHTIG")
	if staged, err := runUpdate(context.Background(), env(good)); !staged || err != nil || fetches != 1 {
		t.Fatalf("neue Datei: %v %v %d", staged, err, fetches)
	}
	// ein Vermerk als Verknüpfung oder mit Unsinn zählt nicht
	if rejectedSum(target, []byte("kurz")) {
		t.Error("kurze Prüfsumme")
	}
}

// N1 und W-N2-2: Ein vorübergehender Fehler der Prüfung beim Einsetzen (Zeitlimit, eigene Datei gerade nicht lesbar,
// Kette …) wird nicht als „abgelehnt“ vermerkt: die bereitgelegte Datei wird verworfen und dieselbe Datei nach einer
// Wartezeit (1 h) wieder geladen. Ein Abbruch (Anzeige endet) stellt nichts zurück: der nächste Lauf lädt sofort.
func TestTransientCheckErrorNotRejected(t *testing.T) {
	data := []byte("NEUE-PROGRAMMDATEI")
	for name, c := range map[string]struct {
		err      error
		deferred bool
	}{
		"Zeitlimit":                 {fmt.Errorf("neue Programmdatei: %w", errTrustTimeout), true},
		"eigene Datei nicht lesbar": {fmt.Errorf("eigene Programmdatei: %w", windows.ERROR_SHARING_VIOLATION), true},
		"eigene Datei unsigniert":   {fmt.Errorf("eigene Programmdatei: %w", errNotSigned), true},
		"Abbruch":                   {context.Canceled, false},
		"Kette nicht aufbaubar":     {fmt.Errorf("neue Programmdatei: %w", trustError(syscall.Errno(windows.CERT_E_CHAINING))), true},
		"Prüfmodul fehlt":           {candidateTrustErr(trustError(syscall.Errno(windows.TRUST_E_PROVIDER_UNKNOWN))), true},
	} {
		t.Run(name, func(t *testing.T) {
			now := fakeClock(t, time.Date(2026, 12, 5, 8, 0, 0, 0, time.Local))
			la := fakeLocal(t)
			target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
			writeFile(t, target, "ALT")
			writeFile(t, target+newSuffix, string(data))
			if applied, err := applyStagedWith(target, func(string, *heldFile) error { return c.err }); applied || !errors.Is(err, c.err) {
				t.Fatalf("%v %v", applied, err)
			}
			if exists(target+newSuffix) || exists(target+rejectSuffix) || exists(target+deferSuffix) != c.deferred {
				t.Fatalf(".neu=%v Vermerk=%v zurückgestellt=%v", exists(target+newSuffix), exists(target+rejectSuffix), exists(target+deferSuffix))
			}
			fetches := 0
			run := func() (bool, error) {
				return runUpdate(context.Background(), updateEnv{
					plan: planInstall(target, la, `C:\Program Files`, `C:\Windows`), own: "1.0.0",
					offer:  &schoner.ProgramInfo{Version: "9.0.0", SHA256: shaHex(data), Size: int64(len(data)), Signed: true},
					signed: func(string) error { return nil },
					fetch: func(ctx context.Context, w io.Writer, max int64) error {
						fetches++
						_, err := w.Write(data)
						return err
					},
					verify: func(string, string, string) error { return nil },
				})
			}
			if c.deferred {
				if staged, err := run(); staged || !errors.Is(err, errDeferred) || fetches != 0 {
					t.Fatalf("in der Wartezeit geladen: %v %v %d", staged, err, fetches)
				}
				*now = now.Add(time.Hour + time.Second)
			}
			if staged, err := run(); !staged || err != nil || fetches != 1 {
				t.Fatalf("nächster Lauf lädt nicht wieder: %v %v %d", staged, err, fetches)
			}
			if exists(target + deferSuffix) {
				t.Fatal("Wartezeit nach Erfolg nicht gelöscht")
			}
		})
	}
}

// N1: Ein endgültiger Befund an der neuen Datei – beim Einsetzen (Signatur, Zertifikat, Version) wie beim Bereitlegen
// (Prüfung der geladenen Datei, Prüfsumme anders als angeboten) – wird vermerkt: dieselbe Datei wird nicht wieder
// geladen. Ein vorübergehender Fehler beim Bereitlegen vermerkt nichts.
func TestFinalCheckErrorRejected(t *testing.T) {
	data := []byte("NEUE-PROGRAMMDATEI")
	newEnv := func(target, la string, fetches *int, deliver []byte, verr error) updateEnv {
		return updateEnv{
			plan: planInstall(target, la, `C:\Program Files`, `C:\Windows`), own: "1.0.0",
			offer:  &schoner.ProgramInfo{Version: "9.0.0", SHA256: shaHex(data), Size: int64(len(data)), Signed: true},
			signed: func(string) error { return nil },
			fetch: func(ctx context.Context, w io.Writer, max int64) error {
				*fetches++
				_, err := w.Write(deliver)
				return err
			},
			verify: func(string, string, string) error { return verr },
		}
	}
	setup := func(t *testing.T) (target, la string) {
		la = fakeLocal(t)
		target = filepath.Join(la, "Programs", "PDH", schoner.FileName)
		writeFile(t, target, "ALT")
		return target, la
	}
	// nächster Lauf: dasselbe Angebot wird nicht wieder geladen
	notReloaded := func(t *testing.T, target, la string) {
		t.Helper()
		fetches := 0
		staged, err := runUpdate(context.Background(), newEnv(target, la, &fetches, data, nil))
		if staged || !errors.Is(err, errRejected) || fetches != 0 {
			t.Fatalf("wieder geladen: %v %v %d", staged, err, fetches)
		}
	}
	apply := map[string]error{
		"unsigniert":            candidateTrustErr(errNotSigned),
		"verändert":             candidateTrustErr(errBadDigest),
		"zurückgezogen":         candidateTrustErr(trustError(syscall.Errno(windows.CRYPT_E_REVOKED))),
		"ausdrücklich gesperrt": candidateTrustErr(trustError(syscall.Errno(windows.TRUST_E_EXPLICIT_DISTRUST))),
		"anderes Zertifikat":    final(errors.New("neue Programmdatei von einem anderen Zertifikat signiert")),
		"Version nicht höher":   candidateVersionOK("1.0.0", "", "1.0.0"),
		"Version unlesbar":      candidateVersionOK("", "", "1.0.0"),
	}
	for name, cerr := range apply {
		t.Run("Einsetzen/"+name, func(t *testing.T) {
			target, la := setup(t)
			writeFile(t, target+newSuffix, string(data))
			if applied, err := applyStagedWith(target, func(string, *heldFile) error { return cerr }); applied || !errors.Is(err, cerr) {
				t.Fatalf("%v %v", applied, err)
			}
			if exists(target+newSuffix) || !exists(target+rejectSuffix) {
				t.Fatalf(".neu=%v Vermerk=%v", exists(target+newSuffix), exists(target+rejectSuffix))
			}
			notReloaded(t, target, la)
		})
	}
	stage := map[string]struct {
		deliver []byte
		verr    error
	}{
		"Prüfung endgültig": {data, candidateTrustErr(errNotSigned)},
		"Version anders":    {data, candidateVersionOK("8.0.0", "9.0.0", "1.0.0")},
	}
	for name, c := range stage {
		t.Run("Bereitlegen/"+name, func(t *testing.T) {
			target, la := setup(t)
			fetches := 0
			staged, err := runUpdate(context.Background(), newEnv(target, la, &fetches, c.deliver, c.verr))
			if staged || err == nil || !isFinal(err) || fetches != 1 {
				t.Fatalf("%v %v %d", staged, err, fetches)
			}
			if exists(target+newSuffix) || exists(target+loadSuffix) || !exists(target+rejectSuffix) || exists(target+deferSuffix) {
				t.Fatalf(".neu=%v .laden=%v Vermerk=%v zurückgestellt=%v", exists(target+newSuffix), exists(target+loadSuffix),
					exists(target+rejectSuffix), exists(target+deferSuffix))
			}
			notReloaded(t, target, la)
		})
	}
	// vorübergehende Fehler beim Bereitlegen: TestStageTransientDeferred
}

// K4: Scheitert das Bereitlegen, bevor alles gelesen ist, steht der eigentliche Grund im Protokoll, nicht
// „abgebrochen“ vom Laden.
func TestRunUpdateReportsStageError(t *testing.T) {
	la := fakeLocal(t)
	target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
	writeFile(t, target, "ALT")
	data := []byte("NEUE-PROGRAMMDATEI")
	_, err := runUpdate(context.Background(), updateEnv{
		plan: planInstall(target, la, `C:\Program Files`, `C:\Windows`), own: "1.0.0",
		offer:  &schoner.ProgramInfo{Version: "9.0.0", SHA256: shaHex(data), Size: int64(len(data)), Signed: true},
		signed: func(string) error { return nil },
		fetch: func(ctx context.Context, w io.Writer, max int64) error {
			if _, err := w.Write(append(data, bytes.Repeat([]byte("X"), 1<<16)...)); err != nil {
				return fmt.Errorf("Laden: %v", err)
			}
			return nil
		},
		verify: func(string, string, string) error { return nil },
	})
	if err == nil || !strings.Contains(err.Error(), "Bytes") || exists(target+newSuffix) || exists(target+loadSuffix) {
		t.Fatalf("%v", err)
	}
}

// (5) und K6: Die Runde nach der Anmeldung setzt zuerst ein; wurde getauscht, lädt sie nichts mehr. Gesperrt oder
// entfernt wird eine bereitgelegte oder halb geladene Datei verworfen.
func TestUpdateRoundAndDiscard(t *testing.T) {
	la := fakeLocal(t)
	target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
	writeFile(t, target, "ALT")
	plan := planInstall(target, la, `C:\Program Files`, `C:\Windows`)
	data := []byte("NEUE-PROGRAMMDATEI")
	fetches := 0
	e := updateEnv{
		plan: plan, own: "1.0.0",
		offer:  &schoner.ProgramInfo{Version: "9.0.0", SHA256: shaHex(data), Size: int64(len(data)), Signed: true},
		signed: func(string) error { return nil },
		fetch: func(ctx context.Context, w io.Writer, max int64) error {
			fetches++
			_, err := w.Write(data)
			return err
		},
		verify: func(string, string, string) error { return nil },
	}
	applied, staged, err := updateRound(context.Background(), e, func(string) (bool, error) { return true, nil })
	if !applied || staged || err != nil || fetches != 0 {
		t.Fatalf("nach Tausch geladen: %v %v %v %d", applied, staged, err, fetches)
	}
	applied, staged, err = updateRound(context.Background(), e, func(string) (bool, error) { return false, nil })
	if applied || !staged || err != nil || fetches != 1 {
		t.Fatalf("ohne Tausch: %v %v %v %d", applied, staged, err, fetches)
	}
	writeFile(t, target+loadSuffix, "HALB")
	if err := discardStaged(target); err != nil || exists(target+newSuffix) || exists(target+loadSuffix) || readString(t, target) != "ALT" {
		t.Fatalf("Verwerfen: %v", err)
	}
}

// K2: Widerruf – zurückgezogen wird immer abgelehnt (beide Codes), nur „nicht prüfbar“ (offline, keine Angabe,
// Sammelcode des Dienstes) führt zum zweiten Lauf ohne Widerruf; alles andere ist ein Fehler.
func TestTrustErrorMapping(t *testing.T) {
	for _, c := range []struct {
		name    string
		code    windows.Handle // so stehen die HRESULT-Werte in x/sys/windows
		unknown bool
		want    error // nil: irgendein Fehler
		final   bool  // N1: an der neuen Datei endgültig (vermerkt)
	}{
		{"CRYPT_E_REVOKED", windows.CRYPT_E_REVOKED, false, errCertRevoked, true},
		{"CERT_E_REVOKED", windows.CERT_E_REVOKED, false, errCertRevoked, true},
		{"CRYPT_E_REVOCATION_OFFLINE", windows.CRYPT_E_REVOCATION_OFFLINE, true, nil, false},
		{"CRYPT_E_NO_REVOCATION_CHECK", windows.CRYPT_E_NO_REVOCATION_CHECK, true, nil, false},
		{"CERT_E_REVOCATION_FAILURE", windows.CERT_E_REVOCATION_FAILURE, true, nil, false},
		{"TRUST_E_NOSIGNATURE", windows.TRUST_E_NOSIGNATURE, false, errNotSigned, true},
		{"TRUST_E_SUBJECT_FORM_UNKNOWN", windows.TRUST_E_SUBJECT_FORM_UNKNOWN, false, errNotSigned, true},
		// K-N2-1: Prüfmodul nicht registriert – Zustand des PCs, nicht der Datei
		{"TRUST_E_PROVIDER_UNKNOWN", windows.TRUST_E_PROVIDER_UNKNOWN, false, nil, false},
		{"TRUST_E_BAD_DIGEST", windows.TRUST_E_BAD_DIGEST, false, errBadDigest, true},
		{"TRUST_E_EXPLICIT_DISTRUST", windows.TRUST_E_EXPLICIT_DISTRUST, false, errDistrusted, true},
		{"CERT_E_EXPIRED", windows.CERT_E_EXPIRED, false, nil, false},
		{"CERT_E_UNTRUSTEDROOT", windows.CERT_E_UNTRUSTEDROOT, false, nil, false},
		{"CERT_E_CHAINING", windows.CERT_E_CHAINING, false, nil, false},
	} {
		code := syscall.Errno(c.code)
		if got := revocationUnknown(code); got != c.unknown {
			t.Errorf("%s: unbekannt=%v", c.name, got)
		}
		err := trustError(code)
		if err == nil || (c.want != nil && !errors.Is(err, c.want)) {
			t.Errorf("%s: %v", c.name, err)
		}
		if got := isFinal(candidateTrustErr(err)); got != c.final {
			t.Errorf("%s: endgültig=%v", c.name, got)
		}
	}
	// vorübergehend an der neuen Datei: Zeitlimit, Lesefehler
	for _, err := range []error{errTrustTimeout, windows.ERROR_SHARING_VIOLATION, context.DeadlineExceeded} {
		if isFinal(candidateTrustErr(err)) {
			t.Errorf("%v: endgültig", err)
		}
	}
	if revocationUnknown(errors.New("kein Windows-Code")) {
		t.Error("fremder Fehler als unbekannt")
	}
}

// K6: Vor dem ersten Fenster läuft keine Prüfung und kein Einsetzen – showMain und main rufen nichts davon auf; das
// Aufräumen vor dem Fenster braucht auch mit bereitliegender .neu nur Millisekunden.
func TestShowStartsWithoutUpdateCheck(t *testing.T) {
	banned := map[string]bool{"applyStaged": true, "applyStagedWith": true, "checkStaged": true, "verifyCandidate": true,
		"verifySameSigner": true, "verifyHeldSigner": true, "signedBy": true, "updateRound": true, "runUpdate": true,
		"stageUpdate": true, "trustWithin": true}
	for file, fn := range map[string]string{"show_windows.go": "showMain", "main.go": "main"} {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv != nil || fd.Name.Name != fn {
				continue
			}
			found = true
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && banned[id.Name] {
					t.Errorf("%s ruft vor dem Fenster %s auf", fn, id.Name)
				}
				return true
			})
		}
		if !found {
			t.Fatalf("%s nicht gefunden", fn)
		}
	}
	// Messung: bereitliegende .neu (echte Programmgröße), Rest .laden und .alt
	la := fakeLocal(t)
	target := filepath.Join(la, "Programs", "PDH", schoner.FileName)
	self, _ := os.Executable()
	copyTo(t, self, target)
	copyTo(t, self, target+newSuffix)
	copyTo(t, self, target+loadSuffix)
	copyTo(t, self, target+oldSuffix)
	start := time.Now()
	cleanupLeftovers(planInstall(target, la, `C:\Program Files`, `C:\Windows`))
	d := time.Since(start)
	t.Logf("MESSUNG: Arbeit vor dem ersten Fenster mit bereitliegender .neu: %v", d)
	if d > 500*time.Millisecond {
		t.Errorf("Aufräumen vor dem Fenster dauert %v", d)
	}
	if !exists(target+newSuffix) || exists(target+loadSuffix) {
		t.Errorf("vor dem Fenster: .neu=%v .laden=%v", exists(target+newSuffix), exists(target+loadSuffix))
	}
}
