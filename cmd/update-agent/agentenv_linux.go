//go:build linux

package main

import (
	"os"
	"syscall"
)

// ownedByRoot: gehört die Datei dem Benutzer 0?
func ownedByRoot(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Uid == 0
}
