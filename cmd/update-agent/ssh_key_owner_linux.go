//go:build linux

package main

import (
	"os"
	"strconv"
	"syscall"
)

// sshNoFollow: Kennzeichen für open(2). Achtung: os.Root.OpenFile folgt Verknüpfungen in der letzten Komponente
// trotzdem; deshalb lehnt sshReadAuth Verknüpfungen vorher per Lstat ab und vergleicht danach Gerät/Inode.
const sshNoFollow = syscall.O_NOFOLLOW

// sshNonBlock: ein untergeschobenes FIFO lässt das Öffnen nie hängen (gehaltene Sperre sshKeyMu).
const sshNonBlock = syscall.O_NONBLOCK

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
