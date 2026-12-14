package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Auffrischen bei Anlagenstillstand (pdh-live.js): neue Kennung „dt“ lädt die Listen neu, aber nie über eine
// Eingabe, ein offenes Fenster oder eine aufgeklappte Zeile hinweg – dann später.
func TestLiveScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	src, err := filepath.Abs(filepath.Join("..", "..", "web", "static", "ui", "pdh-live.js"))
	if err != nil {
		t.Fatal(err)
	}
	harness := filepath.Join(t.TempDir(), "h.js")
	if err := os.WriteFile(harness, []byte(liveHarness), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, harness, src).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	want := `{"erstes":0,"gleich":0,"neu":1,"leer":0,"fenster":0,"fensterZu":1,"cursor":0,"zeile":0,"auswahl":0,"auswahlWeg":1,"lesen":0,"verschieben":0,"vorschau":0,"getippt":0,"andereSeite":0,"eigene":["a"]}`
	if got := strings.TrimSpace(string(out)); got != want {
		t.Errorf("Verhalten:\n %s\nerwartet\n %s", got, want)
	}
}

const liveHarness = `
const fs = require('fs'), vm = require('vm');
const src = fs.readFileSync(process.argv[2], 'utf8');
function page(path) {
  const s = { reloads: 0, listeners: {}, intervals: [], open: [], active: null, waOpen: null };
  const document = {
    hidden: false, documentElement: { classList: { contains: () => false } },
    get activeElement() { return s.active; },
    getElementById: id => id === 'maint-band' ? {} : null,
    querySelector: sel => sel.split(',').indexOf(s.waOpen) >= 0 ? {} : null,
    querySelectorAll: () => s.open,
    addEventListener: (t, f) => { s.listeners[t] = f; },
  };
  const ctx = { document, location: { pathname: path, reload: () => { s.reloads++; } },
    getComputedStyle: () => ({ visibility: 'visible' }),
    setInterval: f => { s.intervals.push(f); return 1; }, setTimeout: () => 1, fetch: () => Promise.reject() };
  ctx.window = ctx;
  vm.createContext(ctx);
  vm.runInContext(src, ctx);
  s.ctx = ctx;
  s.feed = dt => s.listeners['pdh:maint']({ detail: { dt } });
  s.tick = () => s.intervals.forEach(f => f());
  return s;
}
const out = {};
let p = page('/downtime');
p.feed('a'); out.erstes = p.reloads;
p.feed('a'); out.gleich = p.reloads;
p.feed('b'); out.neu = p.reloads;
p = page('/faults'); p.feed('a'); p.feed(undefined); out.leer = p.reloads;
p = page('/faults'); p.open = [{ getClientRects: () => [1] }]; p.feed('a'); p.feed('b'); p.tick(); out.fenster = p.reloads;
p.open = []; p.tick(); out.fensterZu = p.reloads;
p = page('/downtime'); p.active = { tagName: 'INPUT' }; p.feed('a'); p.feed('b'); out.cursor = p.reloads;
p = page('/downtime'); p.waOpen = '.wa-open'; p.feed('a'); p.feed('b'); out.zeile = p.reloads;
// Board: ausgewählte, gelesene oder gerade verschobene Karte und die Vorschau rechts halten das Neuladen auf
p = page('/faults'); p.waOpen = '.wa-card.wa-selected'; p.feed('a'); p.feed('b'); p.tick(); out.auswahl = p.reloads;
p.waOpen = null; p.tick(); out.auswahlWeg = p.reloads;
p = page('/faults'); p.waOpen = '.wa-card.wa-reading'; p.feed('a'); p.feed('b'); out.lesen = p.reloads;
p = page('/faults'); p.waOpen = '.wa-card.wa-moving'; p.feed('a'); p.feed('b'); out.verschieben = p.reloads;
p = page('/faults'); p.waOpen = '#wa-peek>:not(.wa-peek-empty)'; p.feed('a'); p.feed('b'); out.vorschau = p.reloads;
p = page('/downtime');
const field = { tagName: 'TEXTAREA', isConnected: true, value: 'halb getippt', defaultValue: '' };
p.listeners.input({ target: field }); p.feed('a'); p.feed('b'); out.getippt = p.reloads;
p = page('/inventory'); p.feed('a'); p.feed('b'); out.andereSeite = p.reloads;
p = page('/leitstand'); const own = []; p.ctx.pdhLive.on(() => { own.push('a'); }); p.feed('a'); p.feed('b'); p.tick(); out.eigene = own;
console.log(JSON.stringify(out));
`
