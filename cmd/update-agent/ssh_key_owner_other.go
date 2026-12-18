//go:build !linux

package main

import "os"

const sshNoFollow = 0
const sshNonBlock = 0

func sshFileLinks(os.FileInfo) (uint64, bool) { return 0, false }

// sshFileOwner: nur unter Linux lesbar (der Agent läuft dort); sonst „unbekannt“ – dann übernimmt der Agent nichts.
func sshFileOwner(os.FileInfo) (string, bool) { return "", false }
