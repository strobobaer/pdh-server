package web

import (
	"net/http/httptest"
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
		// Produktionspfad: das Symbol der Art setzt buildWorkAreaFrame (nicht der Test).
		area := (&Handler{}).buildWorkAreaFrame(httptest.NewRequest("GET", "/", nil), k, "dashboard", false)
		out := renderPage(t, tm, "work_board", WorkBoardData{Area: area})
		want := probes[k.Module]
		if !strings.Contains(out, `<h1><i class="ti `+want+`"></i> `+k.Title) {
			t.Errorf("work_board/%s: Überschrift zeigt das Probesymbol %s nicht", key, want)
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

// kindSymbolExtra: frühere Vorgabesymbole der Arten, die ebenfalls nicht fest in der Oberfläche stehen sollen.
var kindSymbolExtra = []string{"ti-calendar-check", "ti-timeline", "ti-checkbox"}

// kindSymbolLiteral: Suchmuster aus dem Register (Vorgabe jeder Vorgangsart in recordKindDefs) plus
// kindSymbolExtra; eine neue Art oder ein geändertes Vorgabesymbol wird so von selbst gesucht.
func kindSymbolLiteral() *regexp.Regexp {
	seen := map[string]bool{}
	var alt []string
	for _, d := range recordKindDefs {
		if s := iconDefault(d.IconKey); s != "" && !seen[s] {
			seen[s] = true
			alt = append(alt, regexp.QuoteMeta(s))
		}
	}
	for _, s := range kindSymbolExtra {
		if !seen[s] {
			seen[s] = true
			alt = append(alt, regexp.QuoteMeta(s))
		}
	}
	// Grenze: kein Bindestrich dahinter (ti-tool ist nicht ti-tool-off)
	return regexp.MustCompile(`(?:` + strings.Join(alt, "|") + `)(?:[^-\w]|$)`)
}

// TestKindSymbolPatternCoversRegister: jede Vorgabe des Registers steht im Suchmuster des Wächters.
func TestKindSymbolPatternCoversRegister(t *testing.T) {
	re := kindSymbolLiteral()
	for _, d := range recordKindDefs {
		def := iconDefault(d.IconKey)
		if def == "" || !re.MatchString(`class="ti `+def+`"`) {
			t.Errorf("Vorgabe %q der Art %s fehlt im Suchmuster", def, d.Module)
		}
	}
}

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
	litRe := kindSymbolLiteral()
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
			for _, m := range litRe.FindAllStringIndex(src, -1) {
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

// TestFlowAndGroupIconsFollowRegister: Status „Rüsten“ der Rüstzeit und die Einstellungsgruppe
// „Störungen“ folgen dem Symbol der Art im Register (Probesymbole).
func TestFlowAndGroupIconsFollowRegister(t *testing.T) {
	probes := probeKindIcons(t)
	k := workKinds["setup"]
	if got := flowIcon(k, k.Flow[0]); got != probes["setup"] {
		t.Errorf("Status Rüsten: %q, erwartet %q", got, probes["setup"])
	}
	tk := workKinds["ticket"]
	if got := flowIcon(tk, tk.Flow[1]); got != tk.Flow[1].Icon {
		t.Errorf("anderer Status verändert: %q", got)
	}
	for _, g := range envGroups {
		if g.Key == "faults" {
			if got := envGroupViewOf(g).Icon; got != probes["fault"] {
				t.Errorf("Gruppe Störungen: %q, erwartet %q", got, probes["fault"])
			}
		}
	}
}

// Feste Gegenprobe: die Vorgaben der Arten stehen im Suchmuster (auch wenn das Register selbst
// einmal falsche Werte lieferte).
func TestKindSymbolPatternFixedProbe(t *testing.T) {
	re := kindSymbolLiteral()
	for _, s := range []string{"ti-briefcase", "ti-ticket", "ti-alert-triangle", "ti-tool", "ti-list-check", "ti-bulb", "ti-arrows-exchange-2", "ti-player-pause"} {
		if !re.MatchString(`class="ti ` + s + `"`) {
			t.Errorf("%s fehlt im Suchmuster", s)
		}
	}
	if re.MatchString(`class="ti ti-list-details"`) {
		t.Error("ti-list-details darf nicht gesucht werden")
	}
}

// Gegenprobe (H6): ein längerer Klassenname mit Bindestrich ist keine Fundstelle des kürzeren Symbols.
func TestKindSymbolPatternBoundary(t *testing.T) {
	re := kindSymbolLiteral()
	for _, bad := range []string{`class="ti ti-tool-off"`, `ti-tool-2`, `ti-ticket-x`} {
		if re.MatchString(bad) {
			t.Errorf("%s darf nicht als festes Art-Symbol gelten", bad)
		}
	}
	for _, good := range []string{`class="ti ti-tool"`, `'ti-tool'`, `ti-tool `, `ti-tool`} {
		if !re.MatchString(good) {
			t.Errorf("%s muss gefunden werden", good)
		}
	}
}
