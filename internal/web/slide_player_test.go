package web

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// slidePlayerSource: Quelltext des Folien-Players. Der Player steht seit der Auslagerung in
// web/static/ui/pdh-slides.js (gemeinsam für das Terminal und den Bildschirmschoner); was am Terminal hängt,
// bleibt in web/static/terminal.js. Tests, die Player-Code suchen, lesen beide Dateien hintereinander.
func slidePlayerSource(t *testing.T) []byte {
	t.Helper()
	var all []byte
	for _, f := range []string{"../../web/static/ui/pdh-slides.js", "../../web/static/terminal.js"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))...)
		all = append(all, '\n')
	}
	return all
}

// Der Player liegt in pdh-slides.js, das Terminal hat keine eigene Kopie mehr und bindet ihn vor terminal.js ein.
// Die Erwartungswerte der Helfer sind das Verhalten, das das Terminal schon vor der Auslagerung hatte.
func TestSlidePlayerShared(t *testing.T) {
	src := slidePlayerSource(t)
	harness := extractJSFuncs(t, src, "nextSlideIndex", "slideDurationMs", "slideHasData", "showableIndex") + `
const out = [];
const eq = (got, want, what) => { if (got !== want) out.push(what + ': ' + got + ' statt ' + want); };
const three = [{id: 'a'}, {id: 'b'}, {id: 'c'}];
eq(nextSlideIndex(three, 0), 1, 'weiter');
eq(nextSlideIndex(three, 2), 0, 'Umlauf');
eq(nextSlideIndex([], 0), 0, 'keine Folie');
eq(slideDurationMs({duration: 0}), 15000, 'Vorgabe 15 s');
eq(slideDurationMs({duration: 25}), 25000, '25 s');
eq(slideDurationMs(null), 15000, 'ohne Folie');
const leer = {kind: 'vorgaenge', faults: [], tickets: []}, text = {kind: 'text'}, web = {kind: 'website'};
eq(showableIndex([leer, text], 0, false), 0, 'leere Vorgänge-Folie bleibt zeigbar (Terminal)');
eq(showableIndex([web, text], 0, true), 1, 'offline überspringt Website');
eq(showableIndex([web, text], 0, false), 0, 'online zeigt Website');
eq(showableIndex([web], 0, true), -1, 'nur Website, offline');
eq(showableIndex([{kind:'dokument',values:{o1:{text:'1'}}}, text], 0, true), 1, 'Folie mit Datenobjekten entfällt offline');
eq(showableIndex([{kind:'dokument'}, text], 0, true), 0, 'freie Folie ohne Daten bleibt offline zeigbar');
if (out.length) console.log(out.join('\n'));`
	runNode(t, harness)
	ui := readStatic(t, "../../web/static/ui/pdh-slides.js")
	if !strings.Contains(ui, "window.pdhSlides") || !strings.Contains(ui, "mount") {
		t.Fatal("pdhSlides.mount fehlt")
	}
	term := readStatic(t, "../../web/static/terminal.js")
	if strings.Contains(term, "function nextSlideIndex") || !strings.Contains(term, "pdhSlides.mount(") {
		t.Fatal("terminal.js hat den Player noch selbst")
	}
	// Terminal-K1: fehlt der Player, lädt das Terminal nach einer Minute neu (vor dem Aufruf geprüft).
	if g, m := strings.Index(term, "typeof window.pdhSlides.mount !== 'function'"), strings.Index(term, "pdhSlides.mount(stage"); g < 0 || m < g {
		t.Error("terminal.js prüft den Player nicht vor dem Aufruf")
	}
	page := readStatic(t, "../../web/templates/terminal.gohtml")
	if !strings.Contains(page, `uiURL "pdh-slides.js"`) || !strings.Contains(page, `uiURL "pdh-slides.css"`) {
		t.Fatal("Terminal bindet den Player nicht ein")
	}
	if i, j := strings.Index(page, `uiURL "pdh-slides.js"`), strings.Index(page, `/terminal/terminal.js`); i < 0 || j < i {
		t.Error("pdh-slides.js muss vor terminal.js eingebunden sein")
	}
	// Der Player liest weder Ausweis noch Geräte-Cookie noch Speicher; die Adresse kommt nur über opts.
	for _, bad := range []string{"document.cookie", "pdh_saver_device", "localStorage", "sessionStorage", "innerHTML", "console."} {
		if strings.Contains(ui, bad) {
			t.Errorf("pdh-slides.js enthält %q", bad)
		}
	}
}
