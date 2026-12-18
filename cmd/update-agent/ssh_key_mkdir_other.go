//go:build !linux

package main

import "os"

// sshMkdirOwned: nur für Entwicklung außerhalb von Linux (der Agent läuft dort nicht als root).
func sshMkdirOwned(home *os.Root, acct termAccount) error {
	if err := home.Mkdir(".ssh", 0o700); err != nil {
		return sshFail(503, "Der Ordner .ssh ließ sich nicht anlegen.")
	}
	d, err := home.Open(".ssh")
	if err != nil {
		_ = home.Remove(".ssh")
		return sshFail(503, "Der Ordner .ssh ließ sich nicht öffnen.")
	}
	defer d.Close()
	if fi, err := d.Stat(); err != nil || !fi.IsDir() {
		_ = home.Remove(".ssh")
		return sshFail(503, "Der Ordner .ssh ließ sich nicht prüfen.")
	}
	if err := sshFchown(d, acct); err != nil {
		_ = home.Remove(".ssh")
		return err
	}
	return nil
}
