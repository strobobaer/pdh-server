//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// installLockFile: dieselbe Sperre wie in install_update.sh und install-update-agent.sh.
var installLockFile = "/run/pdh-install-update.lock"

// lockInstallOS nimmt die Sperre der Installationsskripte, ohne zu warten. Nie halten, während der Agent selbst
// install_update.sh aufruft – das Skript nimmt sie auch.
func lockInstallOS() (unlock func(), err error) {
	f, err := os.OpenFile(installLockFile, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("Sperre der Installation nicht lesbar: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errUpdateBusy
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}
