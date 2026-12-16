//go:build !windows

package web

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// recordFileTrusted: Datei ist eine echte Datei (kein Verweis), gehört root und ist für Gruppe und andere nicht
// beschreibbar; dasselbe gilt für jeden Ordner darüber bis „/“.
func recordFileTrusted(p string) error {
	p = filepath.Clean(p)
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s ist keine gewöhnliche Datei", p)
	}
	if err := rootOnly(p, fi); err != nil {
		return err
	}
	for d := filepath.Dir(p); ; d = filepath.Dir(d) {
		di, err := os.Lstat(d)
		if err != nil {
			return err
		}
		if !di.IsDir() {
			return fmt.Errorf("%s ist kein Ordner", d)
		}
		if err := rootOnly(d, di); err != nil {
			return err
		}
		if d == filepath.Dir(d) {
			return nil
		}
	}
}

func rootOnly(p string, fi os.FileInfo) error {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%s: Besitzer nicht lesbar", p)
	}
	if st.Uid != 0 {
		return fmt.Errorf("%s gehört nicht root (uid %d)", p, st.Uid)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s ist für Gruppe oder andere beschreibbar (%o)", p, fi.Mode().Perm())
	}
	return nil
}
