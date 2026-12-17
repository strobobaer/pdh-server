//go:build linux

package main

// Terminal zum Linux-Host: Pseudo-Konsole (creack/pty) und Start der Shell über systemd-run.
// Einzige Stelle im Agenten und im Webprogramm, die einen Prozess als anderer Benutzer startet
// (Wächter TestTermOnlyPlaceStartingAsOtherUser). Der Benutzer steht als „-p User=“ in der
// transienten Einheit; systemd setzt Gruppen, HOME und eine frische Umgebung.

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

const termSupported = true

type ptyProc struct {
	f        *os.File
	cmd      *exec.Cmd
	done     chan struct{}
	stopOnce sync.Once
	onStop   func() // z. B. Einheit anhalten; nil = nichts
}

// termStartCmd startet cmd in einer neuen Pseudo-Konsole (eigene Sitzung, Steuerterminal).
func termStartCmd(cmd *exec.Cmd, cols, rows int, onStop func()) (*ptyProc, error) {
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		return nil, err
	}
	p := &ptyProc{f: f, cmd: cmd, done: make(chan struct{}), onStop: onStop}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

func (p *ptyProc) Read(b []byte) (int, error)  { return p.f.Read(b) }
func (p *ptyProc) Write(b []byte) (int, error) { return p.f.Write(b) }
func (p *ptyProc) Done() <-chan struct{}       { return p.done }

func (p *ptyProc) Resize(cols, rows int) error {
	return pty.Setsize(p.f, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

// Stop: Einheit anhalten (SIGHUP an die Shell), Konsole schließen (SIGHUP an den Vordergrund),
// nach termKillGrace hart beenden.
func (p *ptyProc) Stop() {
	p.stopOnce.Do(func() {
		if p.onStop != nil {
			go p.onStop()
		}
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Signal(syscall.SIGHUP)
		}
		_ = p.f.Close()
		go func() {
			select {
			case <-p.done:
			case <-time.After(termKillGrace):
				if p.cmd.Process != nil {
					_ = p.cmd.Process.Kill()
				}
			}
		}()
	})
}

// termSystemdRun: Pfad von systemd-run (fest, nie aus PATH des Aufrufers).
func termSystemdRun() (string, error) {
	for _, p := range []string{"/usr/bin/systemd-run", "/bin/systemd-run"} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("systemd-run fehlt")
}

// termStartSystemd startet die Shell als transiente Einheit pdh-hostterm-<id> (systemd-run --pty).
func (a *updateAgent) termStartSystemd(_ context.Context, s termSpec) (termProc, error) {
	args := termSystemdArgs(s, termLangFrom("/etc/default/locale", "/etc/locale.conf"))
	if args == nil {
		return nil, errors.New("ungültige Angaben für die Shell")
	}
	bin, err := termSystemdRun()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bin, args...)
	// systemd-run selbst bekommt eine leere Umgebung (nichts vom Agenten, z. B. kein Schlüssel); die Shell
	// bekommt ohnehin nur, was systemd setzt und --setenv nennt.
	cmd.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "TERM=xterm-256color", "LANG=C.UTF-8"}
	cmd.Dir = "/"
	unit := termUnitPrefix + s.ID + ".service"
	return termStartCmd(cmd, s.Cols, s.Rows, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = a.run(ctx, "systemctl", "stop", "--no-block", unit)
	})
}
