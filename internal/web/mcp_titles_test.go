package web

import "testing"

// Jedes Werkzeug braucht einen deutschen Anzeigenamen – ohne ihn zeigt Claude in den Berechtigungen des
// Konnektors nur den technischen Namen.
func TestMCPToolsHaveGermanTitles(t *testing.T) {
	seen, known := map[string]string{}, map[string]bool{}
	for _, tl := range mcpRegistered() {
		if len(tl.Name) > 3 && tl.Name[:3] == "zz_" {
			continue // Werkzeuge anderer Tests
		}
		known[tl.Name] = true
		e := tl.listEntry()
		title, _ := e["title"].(string)
		if title == "" {
			t.Errorf("Werkzeug %s ohne Anzeigenamen (mcpToolTitles)", tl.Name)
			continue
		}
		if e["annotations"].(map[string]any)["title"] != title {
			t.Errorf("%s: annotations.title fehlt oder weicht ab", tl.Name)
		}
		if o := seen[title]; o != "" {
			t.Errorf("Anzeigename %q doppelt: %s und %s", title, o, tl.Name)
		}
		seen[title] = tl.Name
	}
	for n := range mcpToolTitles {
		if !known[n] {
			t.Errorf("mcpToolTitles nennt unbekanntes Werkzeug %s", n)
		}
	}
}
