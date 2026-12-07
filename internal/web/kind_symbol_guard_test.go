package web

import (
	"os"
	"path/filepath"
	"regexp"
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

// Quelltext-Wächter (W3): feste Art-Symbole in Vorlagen und Go-Code nur an gelisteten Stellen.
// Gesucht wird ein Art-Symbol zusammen mit dem Namen der Art in derselben Zeile.
var kindLiteralAllowed = map[string]string{
	"internal/web/icons.go":                      "Register: hier stehen die Vorgaben der Symbole",
	"internal/web/nav.go":                        "Menü-Vorgabe; navIcon nimmt das Register, solange nav.<Schlüssel> nicht gesetzt ist",
	"internal/web/partner_links.go":              "Ticketsystem eines Partners: externes System, keine Vorgangsart",
	"internal/web/server_config.go":              "Einstellungsgruppe Störungen: Abschnitt der Server-Einstellungen, keine Art",
	"internal/web/work_board.go":                 "Status „Rüsten“ (läuft) der Rüstzeit-Leiste, ein Zustand und keine Art",
	"web/templates/fault_detail.gohtml":          "Taste „Beheben“ (Aktion, nicht Art)",
	"web/templates/it.gohtml":                    "Taste „Wartung“ am IT-Asset: Zustand des Geräts, keine Wartungsart",
	"web/templates/help.gohtml":                  "Handbuch-Text und Skizzen",
	"web/templates/server_config.gohtml":         "Abschnitt „Zeitstrahl“ der Server-Einstellungen",
	"web/templates/mcp_syncmap.gohtml":           "Warnsymbol, keine Art",
	"web/templates/widgets/ha.gohtml":            "Wartungsmodus des Verbunds, keine Art",
	"web/templates/widgets/sync_feedback.gohtml": "Glühbirne für Hinweis „Vorschlag“, keine Art",
	"web/templates/widgets/sync_maps.gohtml":     "Glühbirne für Hinweis „Vorschlag“, keine Art",
	"web/templates/asset_info.gohtml":            "Zeile der Infoseite: Anlagen-Zustand, Art kommt über kindIcon",
	"web/templates/ticket_detail.gohtml":         "Warnhinweis Ursache, keine Art",
}

func TestNoFixedKindSymbolsInSources(t *testing.T) {
	lit := regexp.MustCompile(`ti-(alert-triangle|ticket|list-check|tool|calendar-check|arrows-exchange-2|player-pause|bulb|timeline|briefcase|checkbox)\b`)
	art := regexp.MustCompile(`Störung|Ticket|Aufgabe|Wartung|Rüst|Stillstand|KVP|Projekt|Vorschlag|Idee`)
	root := ".." + string(filepath.Separator) + ".."
	var dirs = []string{"internal/web", "web/templates"}
	for _, d := range dirs {
		_ = filepath.Walk(filepath.Join(root, d), func(p string, fi os.FileInfo, err error) error {
			if err != nil || fi.IsDir() {
				return nil
			}
			if !strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, ".gohtml") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			if _, ok := kindLiteralAllowed[rel]; ok {
				return nil
			}
			b, _ := os.ReadFile(p)
			for i, line := range strings.Split(string(b), "\n") {
				if lit.MatchString(line) && art.MatchString(line) && !strings.Contains(line, "kindIcon") {
					t.Errorf("%s:%d: festes Art-Symbol – recordIcon/kindIcon verwenden oder in kindLiteralAllowed begründen: %s", rel, i+1, strings.TrimSpace(line)[:min(120, len(strings.TrimSpace(line)))])
				}
			}
			return nil
		})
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
