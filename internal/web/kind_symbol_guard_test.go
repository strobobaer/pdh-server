package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// probeKindIcons setzt für jede Vorgangsart ein Probesymbol im Register und stellt es nachher zurück.
func probeKindIcons(t *testing.T) map[string]string {
	t.Helper()
	probes := map[string]string{}
	iconMu.Lock()
	old := iconOverrides
	iconOverrides = map[string]string{}
	for _, d := range recordKindDefs {
		p := "ti-probe-" + strings.ReplaceAll(d.Module, "_", "-")
		iconOverrides[d.IconKey] = p
		probes[d.Module] = p
	}
	iconMu.Unlock()
	t.Cleanup(func() { iconMu.Lock(); iconOverrides = old; iconMu.Unlock() })
	return probes
}

// TestKindIconsRenderedFollowRegister (W3, Verhalten): Seiten, die eine Vorgangsart mit Symbol
// zeigen, übernehmen eine Änderung im Register; ein Rest des Standardsymbols fällt auf.
func TestKindIconsRenderedFollowRegister(t *testing.T) {
	probes := probeKindIcons(t)
	tm := loadTestTemplates(t)
	for _, key := range []string{"fault", "ticket", "task", "setup"} {
		k := workKinds[key]
		k.Icon = recordIcon(k.Module)
		out := renderPage(t, tm, "work_board", WorkBoardData{Area: workArea{Kind: k, Tab: "dashboard"}})
		want := probes[k.Module]
		if !strings.Contains(out, `ti `+want+`"`) {
			t.Errorf("work_board/%s: Probesymbol %s fehlt", key, want)
		}
		// Assistent „Neu anlegen“ gehört zur Seite: er zeigt alle Arten mit dem Register-Symbol.
		for mod, p := range probes {
			if mod == "kvp" || mod == "project" || mod == "downtime" {
				continue
			}
			if !strings.Contains(out, p) {
				t.Errorf("work_board/%s: Assistent zeigt %s (%s) nicht", key, mod, p)
			}
		}
		for _, std := range []string{"ti-ticket", "ti-alert-triangle"} {
			if k.Module != "ticket" && k.Module != "fault" && strings.Contains(out, `<i class="ti `+std+`"></i> Ticket`) {
				t.Errorf("work_board/%s: festes Symbol %s vor einer Art", key, std)
			}
		}
	}
}

// Ein ausdrücklich gesetztes nav.<Schlüssel> gewinnt gegen das Register; ohne Eintrag folgt das Menü der Art.
func TestNavIconOverrideWins(t *testing.T) {
	probeKindIcons(t)
	if got, want := navIcon("tickets"), recordIcon("ticket"); got != want {
		t.Errorf("Menü folgt der Art nicht: %q, erwartet %q", got, want)
	}
	iconMu.Lock()
	iconOverrides["nav.tickets"] = "ti-probe-nav"
	iconMu.Unlock()
	if got := navIcon("tickets"); got != "ti-probe-nav" {
		t.Errorf("gesetztes nav.tickets verloren: %q", got)
	}
}

// kindSymbolLiteral: Vorgabesymbole der Vorgangsarten (und frühere Varianten), die in Quelltext
// nur noch stehen dürfen, wo sie etwas anderes bedeuten (Warnung, Taste, Zustand, Register).
var kindSymbolLiteral = regexp.MustCompile(`ti-(alert-triangle|ticket|list-check|tool|calendar-check|arrows-exchange-2|player-pause|bulb|timeline|briefcase|checkbox)\b`)

type kindException struct {
	File, Snippet, Why string
	Count              int
}

// loadKindExceptions liest testdata/kind_symbol_exceptions.txt: je Fundstelle eine Zeile
// „Datei|Anzahl|Ausschnitt ab dem Symbol|Begründung“.
func loadKindExceptions(t *testing.T) []kindException {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "kind_symbol_exceptions.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var out []kindException
	for i, line := range strings.Split(strings.ReplaceAll(string(b), "\r", ""), "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		p := strings.SplitN(line, "|", 4)
		if len(p) != 4 || strings.TrimSpace(p[3]) == "" {
			t.Fatalf("kind_symbol_exceptions.txt:%d: Datei|Anzahl|Ausschnitt|Begründung erwartet", i+1)
		}
		n, err := strconv.Atoi(p[1])
		if err != nil || n < 1 {
			t.Fatalf("kind_symbol_exceptions.txt:%d: Anzahl ungültig", i+1)
		}
		out = append(out, kindException{File: p[0], Count: n, Snippet: p[2], Why: p[3]})
	}
	return out
}

// TestNoFixedKindSymbolsInSources (W2): jede Fundstelle eines Vorgabesymbols einer Vorgangsart in
// Vorlagen, Go-Dateien und Skripten ist umgestellt (recordIcon/kindIcon) oder steht mit Begründung
// in testdata/kind_symbol_exceptions.txt – je Fundstelle, nicht je Datei. Eine Ausnahme ohne Fundstelle
// (oder mit anderer Anzahl) lässt den Test fehlschlagen.
func TestNoFixedKindSymbolsInSources(t *testing.T) {
	exc := loadKindExceptions(t)
	root := filepath.Join("..", "..")
	used := make([]int, len(exc))
	for _, d := range []string{"internal", "web/templates", "web/static/ui", "web/static"} {
		_ = filepath.Walk(filepath.Join(root, filepath.FromSlash(d)), func(p string, fi os.FileInfo, err error) error {
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			if fi.IsDir() {
				if strings.HasPrefix(rel, "web/static/vendor") || strings.HasSuffix(rel, "/testdata") {
					return filepath.SkipDir
				}
				return nil
			}
			ext := filepath.Ext(p)
			if ext != ".go" && ext != ".gohtml" && ext != ".js" || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			if d == "web/static" && strings.Contains(rel, "/ui/") {
				return nil // schon über web/static/ui gelesen
			}
			b, _ := os.ReadFile(p)
			src := strings.ReplaceAll(string(b), "\r", "")
			for _, m := range kindSymbolLiteral.FindAllStringIndex(src, -1) {
				rest := src[m[0]:]
				best := -1 // die längste passende Ausnahme gilt
				for i, e := range exc {
					if e.File == rel && strings.HasPrefix(rest, e.Snippet) && (best < 0 || len(e.Snippet) > len(exc[best].Snippet)) {
						best = i
					}
				}
				if best >= 0 {
					used[best]++
				} else {
					line := strings.Count(src[:m[0]], "\n") + 1
					end := min(len(rest), 60)
					t.Errorf("%s:%d: festes Art-Symbol %q – recordIcon/kindIcon verwenden oder in testdata/kind_symbol_exceptions.txt begründen", rel, line, strings.SplitN(rest[:end], "\n", 2)[0])
				}
			}
			return nil
		})
	}
	for i, e := range exc {
		if used[i] != e.Count {
			t.Errorf("Ausnahme %s|%q: %d Fundstelle(n), erwartet %d (tote oder veraltete Ausnahme)", e.File, e.Snippet, used[i], e.Count)
		}
	}
}
