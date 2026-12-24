package web

import "testing"

// Der Auto-Logout läuft ab der letzten Eingabe der Person: Maus, Tippen, Berührung und Taste zählen – auch in einem
// anderen Fenster desselben Browsers und in einem eingebetteten PDH-Rahmen.
func TestAutoLogoutCountsInputEverywhere(t *testing.T) {
	app := readStatic(t, "../../web/static/ui/pdh-app.js")
	code := jsPart(t, app, "function pdhSaverOn()", "\n") + "\n" +
		jsPart(t, app, "// ── Auto-Logout nach Inaktivität", "// Reiter der rechten Seitenleiste")
	runNode(t, `const code = `+jsLit(code)+`;
const out = [];
const eq = (got, want, what) => { if (String(got) !== String(want)) out.push(what + ': ' + got + ' statt ' + want); };
const MIN = 60000;
let now = 1000000;
const store = {};
const localStorage = { getItem: k => (k in store ? store[k] : null), setItem: (k, v) => { store[k] = String(v); } };
const FakeDate = { now: () => now };
function node(extra) {
  return Object.assign({ l: {}, opt: {}, addEventListener(t, f, o) { (this.l[t] = this.l[t] || []).push(f); this.opt[t] = o; },
    fire(t, ev) { (this.l[t] || []).forEach(f => f(Object.assign({ type: t, isTrusted: true, clientX: 0, clientY: 0, target: {} }, ev || {}))); } }, extra || {});
}
function open(frames) {
  const win = node({ PDH_BOOT: { saver: { on: false }, idleMinutes: 30 }, location: '/tickets', timers: [], localStorage });
  const doc = node({ querySelectorAll: () => frames || [], activeElement: null });
  new Function('window', 'PDH_BOOT', 'document', 'setTimeout', 'clearTimeout', 'location', 'fetch', 'alert', 'history', 'URLSearchParams', 'Date', code)(
    win, win.PDH_BOOT, doc, (f, ms) => { win.timers.push({ f, at: now + ms, live: true }); return win.timers.length; },
    id => { if (id) win.timers[id - 1].live = false; }, { search: '', pathname: '/tickets' }, () => Promise.reject(new Error('x')), () => {},
    { replaceState() {} }, URLSearchParams, FakeDate);
  return { win, doc };
}
// Zeit bis to vorlaufen und fällige Zeitgeber aller Fenster auslösen
function run(to, wins) {
  for (;;) {
    let best = null;
    wins.forEach(w => w.win.timers.forEach(tm => { if (tm.live && tm.at <= to && (!best || tm.at < best.at)) best = tm; }));
    if (!best) break;
    best.live = false; now = best.at; best.f();
  }
  now = to;
}
const start = () => { now = 1000000; for (const k in store) delete store[k]; };

// jede Eingabeart, auch wenn ein Bedienelement sie nicht weiterreicht (Abgriff in der Erfassungsphase)
for (const t of ['pointerdown', 'pointermove', 'click', 'keydown', 'wheel', 'touchstart', 'touchmove', 'input']) {
  start();
  const a = open();
  eq(!!(a.doc.opt[t] && a.doc.opt[t].capture), true, t + ': in der Erfassungsphase');
  const t0 = now;
  run(t0 + 20 * MIN, [a]);
  a.doc.fire(t, { clientX: 300, clientY: 200 });
  run(t0 + 49 * MIN, [a]);
  eq(a.win.location, '/tickets', t + ': 29 min nach der Eingabe noch angemeldet');
  run(t0 + 51 * MIN, [a]);
  eq(a.win.location, '/logout', t + ': 31 min nach der Eingabe abgemeldet');
}

// Skript-Ereignisse sind keine Eingaben
start();
let a = open(), t0 = now;
run(t0 + 20 * MIN, [a]);
a.doc.fire('click', { isTrusted: false });
run(t0 + 31 * MIN, [a]);
eq(a.win.location, '/logout', 'Skript-Klick zählt nicht');

// Arbeit in einem zweiten Fenster hält das erste offen
start();
a = open(); const b = open(); t0 = now;
run(t0 + 25 * MIN, [a, b]);
b.doc.fire('pointerdown');
run(t0 + 45 * MIN, [a, b]);
eq(a.win.location + ' ' + b.win.location, '/tickets /tickets', 'zweites Fenster bedient: keines meldet ab');
run(t0 + 56 * MIN, [a, b]);
eq(a.win.location, '/logout', 'danach 30 min Ruhe: abgemeldet');

// Eingaben in einem eingebetteten Rahmen ohne eigenes PDH-Skript
start();
const inner = node();
const c = open([{ tagName: 'IFRAME', contentDocument: inner }]); t0 = now;
run(t0 + 25 * MIN, [c]);
inner.fire('touchstart');
run(t0 + 45 * MIN, [c]);
eq(c.win.location, '/tickets', 'Berührung im eingebetteten Rahmen zählt');
if (out.length) console.log(out.join('\n'));`)
}
