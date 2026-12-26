//go:build windows

package sysload

import "errors"

func statfsOS(string) (FSStat, error) { return FSStat{}, errors.New("nicht verfügbar") }
