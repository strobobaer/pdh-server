//go:build !linux

package main

// lockInstallOS: Die Installationsskripte laufen nur unter Linux.
func lockInstallOS() (unlock func(), err error) { return func() {}, nil }
