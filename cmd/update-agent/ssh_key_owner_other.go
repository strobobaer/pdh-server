//go:build !linux

package main

import "os"

// sshFileOwner: nur unter Linux lesbar (der Agent läuft dort); sonst „unbekannt“ – dann übernimmt der Agent nichts.
func sshFileOwner(os.FileInfo) (string, bool) { return "", false }
