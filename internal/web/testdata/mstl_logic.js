// Ablauf des Info-Fensters im Projekt-Zeitstrahl (TestMstlScriptBehaviour): Maus, Tastatur, Berührung.
// Aufruf: node mstl_logic.js <pdh-mstl.js>
'use strict';
const fs = require('fs'), assert = require('assert');
const win = {};
new Function('window', fs.readFileSync(process.argv[2], 'utf8'))(win);
assert.strictEqual(typeof win.pdhMstlController, 'function', 'Controller fehlt');
function make() {
  const log = [];
  const ui = { show: (b, f) => log.push('show ' + b + (f ? ' +fokus' : '')), hide: r => log.push('hide' + (r ? ' +fokus' : '')), focusPop: () => log.push('fokus-ins-fenster') };
  return { c: win.pdhMstlController(ui), log };
}
let t;
// Berührung: Fahren und Fokus öffnen nichts, nur das Tippen
t = make(); t.c.pointerOver('A', 'touch'); t.c.focusIn('A', false);
assert.deepStrictEqual(t.log, [], 'Berührung darf nicht über pointerover/focus öffnen');
t.c.click('A', 1); assert.deepStrictEqual(t.log, ['show A']);
t.c.click('A', 1); assert.deepStrictEqual(t.log, ['show A', 'hide'], 'zweites Tippen schließt');
// Maus: Fahren öffnet einmal, Verlassen schließt, Klick hält fest
t = make(); t.c.pointerOver('A', 'mouse'); t.c.pointerOver('A', 'mouse');
assert.deepStrictEqual(t.log, ['show A'], 'schon offenes Fenster nicht neu öffnen');
t.c.pointerOut('A', 'mouse', false); assert.deepStrictEqual(t.log, ['show A', 'hide']);
t = make(); t.c.pointerOver('A', 'mouse'); t.c.pointerOut('A', 'mouse', true);
assert.deepStrictEqual(t.log, ['show A'], 'Wechsel ins Fenster schließt nicht');
t.c.popupLeave('mouse', false); assert.deepStrictEqual(t.log, ['show A', 'hide'], 'Verlassen des Fensters schließt');
t = make(); t.c.pointerOver('A', 'mouse'); t.c.click('A', 1); t.c.pointerOut('A', 'mouse', false);
assert.deepStrictEqual(t.log, ['show A'], 'angeklicktes Fenster bleibt');
t.c.outsideClick(); assert.deepStrictEqual(t.log, ['show A', 'hide']);
// Tastatur: Fokus zeigt, Enter setzt den Fokus ins Fenster, Esc schließt mit Fokus zurück
t = make(); t.c.focusIn('A', true);
assert.deepStrictEqual(t.log, ['show A']);
t.c.focusIn('A', true); assert.strictEqual(t.log.length, 1, 'Fokus auf dieselbe Marke öffnet nicht noch einmal');
t.c.click('A', 0); assert.deepStrictEqual(t.log, ['show A', 'fokus-ins-fenster'], 'Enter auf der Marke mit offenem Fenster geht ins Fenster');
t.c.focusOut(true); assert.strictEqual(t.log.length, 2, 'Fokus bleibt im Fenster');
assert.strictEqual(t.c.escape(), true); assert.strictEqual(t.log[2], 'hide +fokus');
assert.strictEqual(t.c.escape(), false, 'Esc ohne Fenster tut nichts');
t = make(); t.c.click('A', 0); assert.deepStrictEqual(t.log, ['show A +fokus'], 'Enter öffnet und setzt den Fokus hinein');
t.c.focusOut(false); assert.strictEqual(t.log[1], 'hide', 'Fokus verlässt das Fenster');
// Tab weiter von der Marke schließt das Fokus-Fenster
t = make(); t.c.focusIn('A', true); t.c.focusOut(false); assert.deepStrictEqual(t.log, ['show A', 'hide']);
// Wechsel der Marke
t = make(); t.c.focusIn('A', true); t.c.focusIn('B', true); assert.deepStrictEqual(t.log, ['show A', 'show B']);
console.log('ok');
