//go:build !linux

package main

// freeSpaceOS: nur unter Linux bekannt.
func freeSpaceOS(string) (int64, bool) { return 0, false }

// diskSpaceOS: nur unter Linux bekannt.
func diskSpaceOS(string) (free, total int64, ok bool) { return 0, 0, false }
