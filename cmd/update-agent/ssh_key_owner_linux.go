//go:build linux

package main

import (
	"os"
	"strconv"
	"syscall"
)

// sshFileOwner: Besitzerkennung (UID) einer Datei oder eines Ordners.
func sshFileOwner(fi os.FileInfo) (string, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return "", false
	}
	return strconv.FormatUint(uint64(st.Uid), 10), true
}
