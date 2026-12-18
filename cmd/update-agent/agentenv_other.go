//go:build !linux

package main

import "os"

// ownedByRoot: außerhalb von Linux gibt es keinen root-Betrieb des Agenten (nur Entwicklung und Tests).
func ownedByRoot(os.FileInfo) bool { return true }
