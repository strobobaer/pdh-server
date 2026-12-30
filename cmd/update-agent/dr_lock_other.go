//go:build !linux

package main

import "os"

// drLockSpool: Der Ausfallschutz läuft nur unter Linux.
func drLockSpool(*os.Root) (unlock func(), err error) { return func() {}, nil }
