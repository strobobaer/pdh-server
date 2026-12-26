//go:build linux

package sysload

import "syscall"

func statfsOS(mount string) (FSStat, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(mount, &st); err != nil {
		return FSStat{}, err
	}
	// Die Blockzahlen zählen in Fragmentgröße (bei Netzdateisystemen oft kleiner als Bsize).
	b := uint64(st.Frsize)
	if b == 0 {
		b = uint64(st.Bsize)
	}
	return FSStat{Total: uint64(st.Blocks) * b, Free: uint64(st.Bfree) * b, Avail: uint64(st.Bavail) * b}, nil
}
