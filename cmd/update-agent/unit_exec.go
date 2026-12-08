package main

// Gemeinsamer Einheiten-Kern: Befehle, die nie am Agenten hängen dürfen (apt, dpkg, Skripte),
// laufen über „systemd-run --wait --collect --quiet“; die Ausgabe geht in eine Datei, nie über
// eine Pipe an den Agenten. Genutzt vom Betriebssystem-Update (os_update.go) und von
// cloudflared (cfd_*.go).

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// unitCall beschreibt einen Aufruf einer transienten Einheit.
type unitCall struct {
	Unit, OutFile, Label string
	Env                  []string // „NAME=Wert“, je als --setenv
	Argv                 []string // das Programm samt Argumenten
	Timeout              time.Duration
}

// unitArgv: die Argumente für systemd-run (rein).
func unitArgv(c unitCall) []string {
	args := []string{"--wait", "--collect", "--quiet", "--unit=" + c.Unit}
	for _, e := range c.Env {
		args = append(args, "--setenv="+e)
	}
	args = append(args, "-p", "StandardOutput=append:"+c.OutFile, "-p", "StandardError=inherit")
	return append(args, c.Argv...)
}

// unitPrefix: „pdh-os-“ aus „pdh-os-check-1-2“ (für das Aufräumen alter Ausgabedateien);
// bei zu kurzem Namen "" (dann wird nicht aufgeräumt, nie mit einem zu breiten Präfix).
func unitPrefix(unit string) string {
	p := strings.SplitN(unit, "-", 3)
	if len(p) == 3 {
		return p[0] + "-" + p[1] + "-"
	}
	return "" // kein sicherer Präfix: nichts aufräumen
}

// execUnit führt c aus. Kein „--pipe“: die Ausgabe der Einheit geht in eine Datei, nie über eine
// Pipe an den Agenten. So hängt apt nicht am Agenten (Neustart oder Absturz des Agenten kappt
// keine Pipe, SIGPIPE trifft apt/dpkg nie) und eine Frist des Aufrufs wird nicht von offenen
// Pipes aufgehalten. Läuft die Einheit nach dem Zeitende noch, kommt *osUnitRunning zurück.
func (a *updateAgent) execUnit(ctx context.Context, c unitCall) ([]byte, error) {
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}
	dir := filepath.Dir(c.OutFile)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("Ausgabeordner %s: %w", dir, err)
	}
	_ = os.Chmod(dir, 0o700)
	a.cleanOutDir(dir, unitPrefix(c.Unit))
	_ = os.Remove(c.OutFile)
	cmd := a.osCommand("systemd-run", unitArgv(c)...)
	cmd.Stdout, cmd.Stderr = nil, nil
	cmd.WaitDelay = osWaitDelay
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return a.osTakeOutput(c.OutFile), err
	case <-ctx.Done():
		// nur der systemd-run-Aufruf endet; die Einheit läuft zu Ende (apt nie halb abbrechen)
		_ = cmd.Process.Kill()
		select {
		case <-done:
		case <-time.After(osWaitDelay + 5*time.Second):
			// der Aufruf kehrt nicht zurück: nicht darauf warten, die Einheit entscheidet
		}
		actx, acancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer acancel()
		if a.osUnitIsActive(actx, c.Unit) {
			return osReadTail(c.OutFile), &osUnitRunning{Unit: c.Unit, Action: c.Label} // Datei bleibt: die Einheit schreibt noch
		}
		return a.osTakeOutput(c.OutFile), fmt.Errorf("Zeitüberschreitung: %w", ctx.Err())
	}
}

// cleanOutDir entfernt alte Ausgabedateien mit dem Namensanfang prefix (Reste von Einheiten,
// die ohne Aufräumen endeten); Dateien anderer Aufträge bleiben.
func (a *updateAgent) cleanOutDir(dir, prefix string) {
	if prefix == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), prefix) || !strings.HasSuffix(e.Name(), ".out") {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > osOutKeepTime {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// waitUnit gibt die Sperre erst frei, wenn die Einheit nicht mehr läuft (im Hintergrund).
func (a *updateAgent) waitUnit(unit, outFile string, release func()) {
	go func() {
		defer release()
		for {
			a.sleepFn()(10 * time.Second)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			active := a.osUnitIsActive(ctx, unit)
			cancel()
			if !active {
				_ = os.Remove(outFile)
				return
			}
		}
	}()
}
