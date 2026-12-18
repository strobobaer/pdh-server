//go:build linux

package main

import (
	"os"
	"strconv"
	"syscall"
)

// sshNoFollow: öffnet nie über eine Verknüpfung (letzte Pfadkomponente).
const sshNoFollow = syscall.O_NOFOLLOW

// sshFileLinks: Zahl der harten Verweise einer Datei.
func sshFileLinks(fi os.FileInfo) (uint64, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0, false
	}
	return uint64(st.Nlink), true
}

// sshFileOwner: Besitzerkennung (UID) einer Datei oder eines Ordners.
func sshFileOwner(fi os.FileInfo) (string, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return "", false
	}
	return strconv.FormatUint(uint64(st.Uid), 10), true
}
