//go:build !windows

package main

import (
	"errors"
	"os"
)

// Auf anderen Systemen als Windows gibt es weder DPAPI noch Gruppenrichtlinien; das Programm läuft dort nicht.

type noProtector struct{}

func (noProtector) Protect([]byte) ([]byte, error)   { return nil, errors.New("nur unter Windows") }
func (noProtector) Unprotect([]byte) ([]byte, error) { return nil, errors.New("nur unter Windows") }

func systemProtector() protector { return noProtector{} }

func readPolicy() policy { return policy{} }

func localAppDataFallback() string { return "" }

// isReparse: außerhalb von Windows zählen nur die Modusbits (linkLike).
func isReparse(os.FileInfo) bool { return false }
