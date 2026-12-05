package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Bänder des Menübands (0.82.106): Reicht der Platz neben dem Suchfeld nicht, schieben sie sich in
// ihrem eigenen Bereich. Das gewählte Band steht immer ganz da, der Rand zeigt, dass es weitergeht.
func TestRibbonTabsSlide(t *testing.T) {
	css := uiFile(t, "frame.css")
	for _, want := range []string{
		// das Suchfeld gibt zuerst nach, bis zu einer Breite, in der man noch tippen kann; danach schieben sich die Bänder
		".ribbon-head .ribbon-tabs{flex:1 1 auto;min-width:0;", ".ribbon-search{flex:0 1000 ", "min-width:160px",
		".ribbon-tabs.more-l", ".ribbon-tabs.more-r", "scroll-padding-inline:",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("frame.css ohne %q", want)
		}
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht vorhanden – nur Quelltextprüfung")
	}
	js := uiFile(t, "pdh-frame.js")
	script := jsFunc(t, js, "tabsEdges") + jsFunc(t, js, "tabsShow") + jsFunc(t, js, "tabsWheel") + jsFunc(t, js, "tabsKey") + `
let focus = null;
// Bänder zu 100, Bereich 300 breit; ganz = 1000 breit. Der Bereich beginnt bei 50.
const mk = (n, width) => {
  const cls = new Set(), box = { offsetLeft: 50, clientWidth: width, scrollWidth: Math.max(width, n * 100), _s: 0,
    get scrollLeft() { return this._s; }, set scrollLeft(v) { this._s = Math.max(0, Math.min(this.scrollWidth - this.clientWidth, v)); },
    classList: { toggle: (c, on) => { on ? cls.add(c) : cls.delete(c); } }, edges: () => [...cls].sort().join('+') || '-' };
  box.tabs = [...Array(n)].map((_, i) => ({ i, offsetLeft: 50 + i * 100, offsetWidth: 100, getClientRects: () => [1], focus() { focus = i; }, closest(s) { return s === '.ribbon-tab' ? this : null; } }));
  box.querySelectorAll = s => { if (s !== '.ribbon-tab') throw new Error(s); return box.tabs; };
  return box;
};
const out = [], say = (...a) => out.push(a.join(' '));
const whole = (b, i) => { const x = b.tabs[i].offsetLeft - b.offsetLeft - b.scrollLeft; return x >= 0 && x + 100 <= b.clientWidth; };
let b = mk(10, 300); tabsEdges(b); say('Anfang', b.edges());
tabsShow(b, b.tabs[6]); say('Band 6', whole(b, 6), b.edges());
tabsShow(b, b.tabs[9]); say('letztes', whole(b, 9), b.edges());
tabsShow(b, b.tabs[0]); say('erstes', whole(b, 0), b.scrollLeft, b.edges());
b.scrollLeft = 350; tabsShow(b, b.tabs[4]); say('schon ganz zu sehen', b.scrollLeft);
b = mk(2, 300); tabsShow(b, b.tabs[1]); say('alles passt', b.scrollLeft, b.edges());
b = mk(3, 60); tabsShow(b, b.tabs[1]); say('breiter als der Bereich', b.scrollLeft);
// Rad: senkrecht schiebt die Bänder (waagrecht kann es der Browser selbst); am Ende und wenn alles passt, gehört das Rad der Seite
const wheel = (b, e) => { let p = false; tabsWheel(b, Object.assign({ deltaX: 0, deltaY: 0, deltaMode: 0, preventDefault() { p = true; } }, e)); return b.scrollLeft + (p ? '!' : ''); };
b = mk(10, 300); say('Rad', wheel(b, { deltaY: 120 }), wheel(b, { deltaY: 3, deltaMode: 1 }), wheel(b, { deltaY: 5000 }), wheel(b, { deltaY: 120 }), wheel(b, { deltaX: -30, deltaY: 2 }), wheel(b, { deltaY: -50, ctrlKey: true }));
say('Rad ohne Platznot', wheel(mk(2, 300), { deltaY: 120 }));
// Pfeiltasten gehen von Band zu Band, Pos1 und Ende an den Rand
const key = (b, i, k, x) => { focus = null; let p = false; tabsKey(b, Object.assign({ key: k, target: b.tabs[i], preventDefault() { p = true; } }, x)); return focus + (p ? '!' : ''); };
b = mk(4, 300); b.tabs[2].getClientRects = () => [];
say('Tasten', key(b, 0, 'ArrowRight'), key(b, 1, 'ArrowRight'), key(b, 3, 'ArrowRight'), key(b, 0, 'ArrowLeft'), key(b, 1, 'End'), key(b, 3, 'Home'), key(b, 0, 'Enter'), key(b, 0, 'ArrowRight', { altKey: true }));
// ein teilweise verdecktes Band rückt ganz ins Bild, sobald es den Fokus bekommt (der Browser lässt es stehen)
b = mk(10, 300); b.scrollLeft = 50; key(b, 2, 'ArrowRight'); say('rechts verdeckt', whole(b, 3), b.edges());
b.scrollLeft = 350; key(b, 4, 'ArrowLeft'); say('links verdeckt', whole(b, 3), b.edges());
key(b, 3, 'End'); say('Ende', whole(b, 9), b.edges());
console.log(out.join('\n'));
`
	f := filepath.Join(t.TempDir(), "probe.js")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := exec.Command(node, f).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, b)
	}
	want := strings.Join([]string{
		"Anfang more-r",
		"Band 6 true more-l+more-r",
		"letztes true more-l",
		"erstes true 0 more-r",
		"schon ganz zu sehen 350",
		"alles passt 0 -",
		"breiter als der Bereich 100",
		"Rad 120! 168! 700! 700 700 700",
		"Rad ohne Platznot 0",
		"Tasten 1! 3! 0! 3! 3! 0! null null",
		"rechts verdeckt true more-l+more-r",
		"links verdeckt true more-l+more-r",
		"Ende true more-l",
	}, "\n")
	if got := strings.ReplaceAll(strings.TrimSpace(string(b)), "\r", ""); got != want {
		t.Errorf("Bänder schieben:\n%s\nerwartet:\n%s", got, want)
	}
	for _, w := range []string{"{ passive: false }", "new ResizeObserver("} {
		if !strings.Contains(js, w) {
			t.Errorf("pdh-frame.js ohne %q", w)
		}
	}
}
