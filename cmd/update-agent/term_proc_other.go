//go:build !linux

package main

import (
	"context"
	"errors"
)

// Terminal zum Linux-Host: außerhalb von Linux gibt es keine Pseudo-Konsole für den Host.
const termSupported = false

func (a *updateAgent) termStartSystemd(context.Context, termSpec) (termProc, error) {
	return nil, errors.New("Das Terminal gibt es nur auf einem Linux-Host.")
}
