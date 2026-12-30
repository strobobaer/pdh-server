//go:build linux

package main

import "syscall"

// freeSpaceOS: freie Bytes (für Nicht-Root) des Dateisystems, auf dem path liegt.
func freeSpaceOS(path string) (int64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), true
}

// diskSpaceOS: freie (für Nicht-Root) und gesamte Bytes des Dateisystems von path.
func diskSpaceOS(path string) (free, total int64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize), true
}
