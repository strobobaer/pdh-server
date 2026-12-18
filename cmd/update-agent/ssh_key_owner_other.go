//go:build !linux

package main

import "os"

const sshNoFollow = 0
const sshNonBlock = 0

// sshFileOwner: nur unter Linux lesbar (der Agent läuft dort); sonst „unbekannt“ – dann übernimmt der Agent nichts.
func sshFileOwner(os.FileInfo) (string, bool) { return "", false }
