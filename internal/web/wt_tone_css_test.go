package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	cssCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cssRuleRe    = regexp.MustCompile(`([^{}@]+)\{([^{}]*)\}`)
	cssClassRe   = regexp.MustCompile(`\.([A-Za-z0-9_-]+)`)
	cssColorRe   = regexp.MustCompile(`(?:^|;)\s*color\s*:\s*([^;!]+)`)
)

// cssColorWinner: Farbe, die ein <i class="ti wt-ic tone-X"> unmittelbar in .wt-row nach
// Spezifität bekommt. ok=false, wenn kein Gewinner strikt (unabhängig von der Reihenfolge der
// Dateien) vorne liegt.
func cssColorWinner(t *testing.T, classes map[string]bool, files ...string) (string, bool) {
	t.Helper()
	best, bestSpec, tie := "", -1, false
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", f))
		if err != nil {
			t.Fatal(err)
		}
		src := cssCommentRe.ReplaceAllString(string(b), "")
		for _, m := range cssRuleRe.FindAllStringSubmatch(src, -1) {
			cm := cssColorRe.FindStringSubmatch(m[2])
			if cm == nil {
				continue
			}
			for _, sel := range strings.Split(m[1], ",") {
				sel = strings.TrimSpace(sel)
				parts := strings.Fields(strings.ReplaceAll(sel, ">", " > "))
				if len(parts) == 0 {
					continue
				}
				last := parts[len(parts)-1]
				if strings.ContainsAny(last, "[:") && !strings.Contains(last, ":not(") {
					continue // Zustände (:hover …) gelten hier nicht
				}
				// Vorfahren: nur „.wt-row >“ ist erlaubt (Element sitzt direkt darin)
				okAnc := true
				for i, p := range parts[:len(parts)-1] {
					if p == ">" || (p == ".wt-row" && i == len(parts)-3) {
						continue
					}
					okAnc = false
				}
				if !okAnc {
					continue
				}
				pos, neg := []string{}, []string{}
				notRe := regexp.MustCompile(`:not\(([^)]*)\)`)
				for _, n := range notRe.FindAllStringSubmatch(last, -1) {
					neg = append(neg, cssClassRe.FindAllString(n[1], -1)...)
				}
				for _, c := range cssClassRe.FindAllStringSubmatch(notRe.ReplaceAllString(last, ""), -1) {
					pos = append(pos, c[1])
				}
				match := true
				for _, c := range pos {
					if !classes[c] {
						match = false
					}
				}
				for _, c := range neg {
					if classes[strings.TrimPrefix(c, ".")] {
						match = false
					}
				}
				if !match {
					continue
				}
				spec := len(pos) + len(neg)
				for _, p := range parts[:len(parts)-1] {
					if p == ".wt-row" {
						spec++
					}
				}
				switch {
				case spec > bestSpec:
					best, bestSpec, tie = strings.TrimSpace(cm[1]), spec, false
				case spec == bestSpec && strings.TrimSpace(cm[1]) != best:
					tie = true
				}
			}
		}
	}
	return best, !tie && bestSpec >= 0
}

// TestWorkTreeTonesBeatRowColor (H1): die Tonklassen am Blattsymbol (record_symbols.go) gewinnen
// gegen die gedämpfte Zeilenfarbe von .wt-row > .ti – nach Spezifität, nicht nach Reihenfolge.
func TestWorkTreeTonesBeatRowColor(t *testing.T) {
	for tone, want := range map[string]string{"err": "var(--err)", "warn": "var(--warn)", "ok": "var(--ok)", "accent": "var(--accent)"} {
		got, ok := cssColorWinner(t, map[string]bool{"ti": true, "wt-ic": true, "tone-" + tone: true}, "pdh.css", "worktree.css")
		if !ok || got != want {
			t.Errorf("tone-%s im Baum: Farbe %q (eindeutig: %v), erwartet %q", tone, got, ok, want)
		}
	}
	if got, ok := cssColorWinner(t, map[string]bool{"ti": true, "wt-ic": true}, "pdh.css", "worktree.css"); !ok || got != "var(--muted)" {
		t.Errorf("ohne Ton: %q (%v), erwartet gedämpft", got, ok)
	}
}

// TestWorkTreePillForcedColors (H7): im Kontrastmodus (forced-colors) hat die Status-Pille des
// Baums einen Rahmen, weil ihre Hintergrundfarbe dort entfällt.
func TestWorkTreePillForcedColors(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "worktree.css"))
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`@media\s*\(forced-colors:\s*active\)\s*\{[^@]*\.wt-pill[^{]*\{[^}]*border:\s*1px solid`)
	if !re.Match(b) {
		t.Error("worktree.css: .wt-pill braucht im Kontrastmodus einen Rahmen")
	}
}
