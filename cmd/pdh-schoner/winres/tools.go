//go:build tools

// Hält github.com/tc-hib/winres in go.mod, damit "go mod tidy" es nicht entfernt:
// gen.go (Tag "ignore") braucht es zum Erzeugen der .syso.
package winres

import (
	_ "github.com/tc-hib/winres"
	_ "github.com/tc-hib/winres/version"
)
