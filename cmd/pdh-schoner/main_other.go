//go:build !windows

package main

import (
	"fmt"
	"os"
)

// Auf anderen Systemen gibt es nur diesen Hinweis, damit "go build ./..." und "go vet ./..." überall gehen.
func main() {
	fmt.Fprintln(os.Stderr, "Der PDH-Bildschirmschoner läuft nur unter Windows.")
	os.Exit(1)
}
