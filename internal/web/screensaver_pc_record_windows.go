//go:build windows

package web

import "errors"

// recordFileTrusted: unter Windows läuft kein PDH-Server – ein festgehaltener Bau gilt dort nie als geschützt.
func recordFileTrusted(string) error {
	return errors.New("festgehaltener Bau wird nur unter Linux geprüft")
}
