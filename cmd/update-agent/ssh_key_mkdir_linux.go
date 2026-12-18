//go:build linux

package main

import (
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// sshMkdirOwned legt .ssh im Heimverzeichnis mit 0700 an und übergibt es dem Benutzer – über einen echten
// Verzeichnis-Deskriptor (mkdirat/openat mit O_NOFOLLOW), nicht über die Pfadauflösung von os.Root, die in der
// letzten Komponente Verknüpfungen folgt. Vor dem fchown wird am Handle geprüft, dass es genau der eben angelegte,
// leere Ordner ist (Besitzer = dieser Prozess, keine Einträge – die Zahl der Verweise wird wegen btrfs nicht geprüft –, gleiche Kennung wie
// der Eintrag im Heimverzeichnis ohne Verknüpfung). Ein untergeschobener fremder Ordner wird nie übergeben.
func sshMkdirOwned(home *os.Root, acct termAccount) error {
	hf, err := home.Open(".")
	if err != nil {
		return sshFail(503, "Das Heimverzeichnis ließ sich nicht öffnen.")
	}
	defer hf.Close()
	hfd := int(hf.Fd())
	if err := unix.Mkdirat(hfd, ".ssh", 0o700); err != nil {
		return sshFail(503, "Der Ordner .ssh ließ sich nicht anlegen.")
	}
	undo := func() { _ = unix.Unlinkat(hfd, ".ssh", unix.AT_REMOVEDIR) }
	nfd, err := unix.Openat(hfd, ".ssh", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		undo()
		return sshFail(503, "Der Ordner .ssh ließ sich nicht öffnen.")
	}
	d := os.NewFile(uintptr(nfd), ".ssh")
	defer d.Close()
	var st, ls unix.Stat_t
	if err := unix.Fstat(nfd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || int(st.Uid) != os.Geteuid() {
		undo()
		return sshFail(503, "Der Ordner .ssh ist nicht der eben angelegte. Der Agent übergibt ihn nicht.")
	}
	if ents, err := d.ReadDir(1); (err != nil && !errors.Is(err, io.EOF)) || len(ents) != 0 {
		undo()
		return sshFail(503, "Der Ordner .ssh ist nicht leer. Der Agent übergibt ihn nicht.")
	}
	if err := unix.Fstatat(hfd, ".ssh", &ls, unix.AT_SYMLINK_NOFOLLOW); err != nil || ls.Mode&unix.S_IFMT != unix.S_IFDIR || ls.Dev != st.Dev || ls.Ino != st.Ino {
		return sshFail(503, "Der Ordner .ssh wurde währenddessen ersetzt. Der Agent übergibt ihn nicht.")
	}
	if err := sshFchown(d, acct); err != nil {
		undo()
		return err
	}
	return nil
}
