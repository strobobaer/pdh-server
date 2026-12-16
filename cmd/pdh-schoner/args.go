package main

import (
	"strconv"
	"strings"
	"time"
)

// mode ist die Aufrufart, mit der Windows das Programm startet.
type mode int

const (
	modeConfig  mode = iota // /c oder ohne Argument
	modeShow                // /s
	modePreview             // /p <HWND>
)

// laborDurationMax ist die längste Laufzeit im Laborbau.
const laborDurationMax = 5 * time.Second

// parseArgs liest die Windows-Aufrufformen: "/s", "/S", "-s", "/c", "/c:1234", "/p 1234", "/p:1234".
// "/p" ohne Fensternummer ergibt die Einstellungen. Eigene Schalter ("--…") werden übergangen.
func parseArgs(args []string) (mode, uintptr) {
	for i := 0; i < len(args); i++ {
		a := strings.TrimSpace(args[i])
		if strings.HasPrefix(a, "--") || len(a) < 2 || (a[0] != '/' && a[0] != '-') {
			continue
		}
		flag := strings.ToLower(a[1:2])
		rest := strings.TrimLeft(a[2:], ": ")
		if rest == "" && i+1 < len(args) && !strings.HasPrefix(args[i+1], "/") && !strings.HasPrefix(args[i+1], "-") {
			rest = args[i+1]
		}
		h, _ := strconv.ParseUint(strings.TrimSpace(rest), 10, 64)
		switch flag {
		case "s":
			return modeShow, 0
		case "p":
			if h == 0 {
				return modeConfig, 0 // Vorschau ohne Fenster ergibt keinen Sinn
			}
			return modePreview, uintptr(h)
		case "c":
			return modeConfig, uintptr(h)
		}
	}
	return modeConfig, 0
}

// laborFlags trennt die eigenen Schalter ("--…") von den Windows-Argumenten. Sie wirken nur im
// Laborbau (laborBuild): "--fenster" (kleines Fenster 640×360) und "--dauer=<Zeit>" (höchstens 5 s).
// Im ausgelieferten Programm werden sie entfernt und ignoriert.
func laborFlags(args []string) (rest []string, small bool, limit time.Duration) {
	return parseLaborFlags(args, laborBuild)
}

// laborRetry liefert die Wartezeit aus "--wiederholung=<Zeit>" (nur im Laborbau, sonst 0 = Vorgabe retryAfter).
func laborRetry(args []string) time.Duration { return parseLaborRetry(args, laborBuild) }

// parseLaborRetry ist laborRetry mit ausdrücklichem Schalter: zwischen 1 s und retryAfter; unlesbar oder fehlend → 0.
// Der Schalter wird wie alle "--…" von parseLaborFlags aus den Windows-Argumenten entfernt.
func parseLaborRetry(args []string, enabled bool) time.Duration {
	if !enabled {
		return 0
	}
	for _, a := range args {
		v, ok := strings.CutPrefix(a, "--wiederholung=")
		if !ok {
			continue
		}
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil || d <= 0 {
			return 0
		}
		return min(max(d, time.Second), retryAfter)
	}
	return 0
}

// parseLaborFlags ist laborFlags mit ausdrücklichem Schalter (für Tests beider Bauarten).
func parseLaborFlags(args []string, enabled bool) (rest []string, small bool, limit time.Duration) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") {
			rest = append(rest, a)
			continue
		}
		if !enabled {
			continue
		}
		name, val, hasVal := strings.Cut(strings.TrimPrefix(a, "--"), "=")
		switch strings.ToLower(name) {
		case "fenster":
			small = true
		case "dauer":
			if !hasVal && i+1 < len(args) && !strings.HasPrefix(args[i+1], "/") && !strings.HasPrefix(args[i+1], "-") {
				i++
				val = args[i]
			}
			d, err := time.ParseDuration(strings.TrimSpace(val))
			if err != nil || d <= 0 || d > laborDurationMax {
				d = laborDurationMax
			}
			limit = d
		}
	}
	return rest, small, limit
}
