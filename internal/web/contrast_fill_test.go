package web

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func contrastWhite(hex string) float64 {
	n, _ := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	lin := func(v uint64) float64 {
		x := float64(v&255) / 255
		if x <= .03928 {
			return x / 12.92
		}
		return math.Pow((x+.055)/1.055, 2.4)
	}
	return 1.05 / (.2126*lin(n>>16) + .7152*lin(n>>8) + .0722*lin(n) + .05)
}

// Kürzel-Kreise und grüne Abschlussknöpfe: weiße Schrift mit mindestens 4,5 : 1.
func TestFillContrast(t *testing.T) {
	css := uiFile(t, "tokens.css")
	av := regexp.MustCompile(`--av-\d:(#[0-9a-f]{6})`).FindAllStringSubmatch(css, -1)
	if len(av) != 7 {
		t.Fatalf("7 Kürzelfarben erwartet, %d gefunden", len(av))
	}
	for _, m := range av {
		if k := contrastWhite(m[1]); k < 4.5 {
			t.Errorf("%s: Kontrast %.2f", m[1], k)
		}
	}
	if _, bg := avatarFor("Anna", "Berg"); !strings.HasPrefix(string(bg), "var(--av-") {
		t.Errorf("Kürzel-Kreis ohne Farbe aus tokens.css: %q", bg)
	}
	// Grün dunkel und hell zu 65 % (Rest schwarz)
	part := regexp.MustCompile(`--ok-fill:color-mix\(in srgb,var\(--green\) (\d+)%,black\)`).FindStringSubmatch(css)
	if part == nil {
		t.Fatal("--ok-fill fehlt")
	}
	p, _ := strconv.ParseFloat(part[1], 64)
	for _, g := range []string{"#10b981", "#059669"} {
		n, _ := strconv.ParseUint(g[1:], 16, 32)
		mix := func(v uint64) uint64 { return uint64(math.Round(float64(v&255) * p / 100)) }
		h := strconv.FormatUint(1<<24|mix(n>>16)<<16|mix(n>>8)<<8|mix(n), 16)[1:]
		if k := contrastWhite(h); k < 4.5 {
			t.Errorf("Grün %s gemischt: Kontrast %.2f", g, k)
		}
	}
	if !strings.Contains(readTemplate(t, "widgets/completion_wizard.gohtml"), ".cw-finish{background:var(--ok-fill)") {
		t.Error("Abschlussknopf ohne --ok-fill")
	}
}
