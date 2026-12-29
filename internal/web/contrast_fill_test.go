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
	// Grün und Rot, dunkel und hell, mit Schwarz gemischt
	for _, f := range []struct {
		name, base string
		hex        []string
	}{{"ok", "green", []string{"#10b981", "#059669"}}, {"err", "red", []string{"#ef4444", "#dc2626"}}} {
		part := regexp.MustCompile(`--` + f.name + `-fill:color-mix\(in srgb,var\(--` + f.base + `\) (\d+)%,black\)`).FindStringSubmatch(css)
		if part == nil {
			t.Fatalf("--%s-fill fehlt", f.name)
		}
		p, _ := strconv.ParseFloat(part[1], 64)
		for _, g := range f.hex {
			if !strings.Contains(css, "--"+f.base+":"+g) {
				t.Errorf("Grundfarbe %s steht nicht mehr in tokens.css", g)
			}
			n, _ := strconv.ParseUint(g[1:], 16, 32)
			mix := func(v uint64) uint64 { return uint64(math.Round(float64(v&255) * p / 100)) }
			h := strconv.FormatUint(1<<24|mix(n>>16)<<16|mix(n>>8)<<8|mix(n), 16)[1:]
			if k := contrastWhite(h); k < 4.5 {
				t.Errorf("%s %s gemischt: Kontrast %.2f", f.base, g, k)
			}
		}
	}
	if !strings.Contains(readTemplate(t, "widgets/completion_wizard.gohtml"), ".cw-finish{background:var(--ok-fill)") {
		t.Error("Abschlussknopf ohne --ok-fill")
	}
}

// Rote, gelbe und grüne Knöpfe: ihre Regel steht nach den Grundregeln beider Stile und ist stärker als deren Überfahren-Regel.
func TestColoredButtonsBeatBaseRules(t *testing.T) {
	css := uiFile(t, "pdh.css")
	last := strings.LastIndex(css, "\nhtml[data-style=\"fiori\"] .btn:hover{")
	for _, k := range []string{"success", "warning", "danger"} {
		if i := strings.Index(css, "\nhtml .btn.btn-"+k+":not(.win11-menu > *){background:"); last < 0 || i < last {
			t.Errorf(".btn-%s steht nicht hinter den Grundregeln", k)
		}
		if strings.Contains(css, "\n.btn-"+k+"{") || strings.Contains(css, "[data-style=\"fiori\"] .btn-"+k+"{") {
			t.Errorf(".btn-%s hat noch eine zweite Regel", k)
		}
	}
}
