//go:build !schonerlabor

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// Der ausgelieferte Bau kennt nur https und keine Prüfschalter.
func TestShippedBuildHTTPSOnly(t *testing.T) {
	if laborBuild {
		t.Fatal("laborBuild ist im Auslieferungsstand an")
	}
	if _, err := newAllowList("http://pdh.example", nil, laborBuild); err == nil {
		t.Error("http im Auslieferungsstand angenommen")
	}
	if _, err := newClient("http://pdh.example", laborBuild); err == nil {
		t.Error("newClient: http im Auslieferungsstand angenommen")
	}
	if _, err := newClient("https://pdh.example", laborBuild); err != nil {
		t.Errorf("newClient: https abgelehnt: %v", err)
	}
	rest, small, limit := laborFlags([]string{"--fenster", "--dauer=5s", "/s"})
	if !reflect.DeepEqual(rest, []string{"/s"}) || small || limit != 0 {
		t.Errorf("Prüfschalter wirken: %v %v %v", rest, small, limit)
	}
	if d := laborRetry([]string{"--wiederholung=2s", "/s"}); d != 0 {
		t.Errorf("--wiederholung wirkt im Auslieferungsstand: %v", d)
	}

	// Quelltextsuche: Dateien ohne Laborbau-Tag lesen nie eine http-Adresse ein; allowHTTP = true
	// kommt nur über laborBuild zustande.
	files, _ := filepath.Glob("*.go")
	bad := regexp.MustCompile(`"http://|allowHTTP\s*(:|=|:=)\s*true|(newAllowList|newClient)\([^)]*\btrue\s*\)`)
	calls := regexp.MustCompile(`\b(newClient|newAllowList)\((?:[^()]|\([^()]*\))*\)`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		if strings.Contains(src, "//go:build schonerlabor") {
			continue
		}
		if m := bad.FindString(src); m != "" {
			t.Errorf("%s: %q schaltet http ein", f, m)
		}
		// Jeder Aufruf von newClient/newAllowList trägt laborBuild als letztes Argument.
		for _, loc := range calls.FindAllStringIndex(src, -1) {
			if strings.HasSuffix(src[:loc[0]], "func ") {
				continue
			}
			if call := src[loc[0]:loc[1]]; !strings.HasSuffix(strings.TrimSpace(strings.TrimSuffix(call, ")")), ", laborBuild") {
				t.Errorf("%s: %q ohne laborBuild als letztes Argument", f, call)
			}
		}
	}
}
