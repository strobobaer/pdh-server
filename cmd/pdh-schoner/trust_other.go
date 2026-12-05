//go:build !windows

package main

import (
	"errors"
	"os"
)

// Außerhalb von Windows gibt es keine Authenticode-Prüfung: nie ein Selbst-Update (das Programm läuft dort nicht).

var errOnlyWindows = errors.New("nur unter Windows")

func holdFile(path string, forMove bool) (*heldFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return &heldFile{f: f, path: path}, nil
}

func openForCheck(path string) (*heldFile, error) { return holdFile(path, false) }

func (h *heldFile) moveTo(target string, replace bool) error {
	if _, err := os.Lstat(target); err == nil && !replace {
		return os.ErrExist
	}
	return os.Rename(h.path, target)
}

// singleName: außerhalb von Windows ohne Prüfung (dort gibt es kein Selbst-Update).
func singleName(string) error { return nil }

// linkAside: zweiter Name der eigenen Datei (harte Verknüpfung), wie unter Windows.
func linkAside(target, alt string) error { return os.Link(target, alt) }

func signedBy(string) (string, error)                   { return "", errOnlyWindows }
func verifySameSigner(own, candidate string) error      { return errOnlyWindows }
func verifyHeldSigner(own string, cand *heldFile) error { return errOnlyWindows }
