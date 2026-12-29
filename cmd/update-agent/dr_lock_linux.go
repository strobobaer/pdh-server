//go:build linux

package main

import (
	"errors"
	"os"
	"syscall"
	"time"
)

// drLockWait: so lange wartet der Agent auf einen laufenden Archivaufruf.
var drLockWait = 20 * time.Second

// drLockSpool nimmt dieselbe Sperre wie das Skript hinter archive_command
// (flock auf den Ordner). Wer sie hat, weiß: Kein Aufruf ist zwischen „Vermerk
// gesehen“ und „erledigt gemeldet“ unterwegs. Nie ewig warten – der Ordner
// gehört postgres.
func drLockSpool(root *os.Root) (unlock func(), err error) {
	f, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	for end := time.Now().Add(drLockWait); ; time.Sleep(50 * time.Millisecond) {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			break
		}
		if time.Now().After(end) {
			err = errors.New("ein Archivaufruf der Datenbank läuft noch")
			break
		}
	}
	f.Close()
	return nil, err
}
