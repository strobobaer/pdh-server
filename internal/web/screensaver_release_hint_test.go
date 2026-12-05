package web

import (
	"strings"
	"testing"
)

func TestSaverReleaseHint(t *testing.T) {
	tmpl := loadTestTemplates(t)
	out := renderPage(t, tmpl, "terminal_slides", map[string]any{"SaverReleased": 0, "SaverOn": true, "CanRelease": true})
	if !strings.Contains(out, `data-saver-hint`) {
		t.Fatal("Hinweis „keine Folie für den Bildschirmschoner freigegeben“ fehlt")
	}
	out = renderPage(t, tmpl, "terminal_slides", map[string]any{"SaverReleased": 2, "SaverOn": true, "CanRelease": true})
	if strings.Contains(out, `<div class="hint" data-saver-hint`) { // (die Formatvorlage nennt das Merkmal ebenfalls)
		t.Fatal("Hinweis erscheint trotz freigegebener Folien")
	}
}
