// Gedrückt halten (ohne Browser): node --test web/static/ui/pdh-hold.test.mjs
import test, { mock } from 'node:test';
import assert from 'node:assert/strict';

mock.timers.enable({ apis: ['setTimeout', 'Date'] });
const wait = ms => { for (let i = 0; i < ms; i += 5) mock.timers.tick(5); }; // in kleinen Schritten: Zeitgeber stellen neue Zeitgeber
const on = {};
const add = (n, f) => { (on[n] = on[n] || []).push(f); };
let ends = 0;
globalThis.document = { addEventListener: add, hidden: false, dispatchEvent: e => { if (e.type === 'pdh-hold-end') ends++; } };
globalThis.window = { addEventListener: add };
let value = 100;
const btn = {
  isConnected: true, disabled: false, closest: () => btn, setPointerCapture() {},
  click() { fire('click', { isTrusted: false }); },
};
function fire(n, o = {}) {
  let stopped = false;
  const e = Object.assign({ target: btn, button: 0, pointerId: 1, preventDefault() { stopped = true; }, stopImmediatePropagation() { stopped = true; } }, o);
  (on[n] || []).forEach(f => f(e));
  if (n === 'click' && !stopped) value++;
}
await import('./pdh-hold.js');

test('kurzer Klick zählt einmal', () => {
  value = 100;
  fire('pointerdown'); wait(120); fire('pointerup'); fire('click', { isTrusted: true });
  wait(3000);
  assert.equal(value, 101);
});

test('Halten zählt fortlaufend, das Loslassen nicht noch einmal', () => {
  value = 100;
  fire('pointerdown'); wait(400);
  assert.equal(value, 101);
  wait(3000);
  assert.ok(value > 200, 'über 100 Schritte in gut 3 Sekunden: ' + value);
  const before = value;
  fire('pointerup'); fire('click', { isTrusted: true });
  wait(3000);
  assert.equal(value, before);
});

test('Leertaste halten zählt weiter, Loslassen beendet', () => {
  value = 100;
  fire('keydown', { key: ' ', repeat: false }); fire('keydown', { key: ' ', repeat: true });
  wait(1000);
  assert.ok(value > 103);
  const before = value;
  fire('keyup', { key: ' ' }); fire('click', { isTrusted: true });
  wait(1000);
  assert.equal(value, before);
});

test('Fenster verlassen beendet das Halten', () => {
  value = 100;
  fire('pointerdown'); wait(600);
  const before = value;
  fire('blur'); wait(2000);
  assert.equal(value, before);
});

test('Gezählt wird nach der Zeit: eine langsame Seite kommt so weit wie eine schnelle', () => {
  const slow = ms => { for (let i = 0; i < ms; i += 200) mock.timers.tick(200); }; // nur alle 200 ms kommt das Skript dran
  value = 100;
  fire('pointerdown'); wait(3000); fire('pointerup'); fire('click', { isTrusted: true });
  const fast = value - 100;
  wait(500);
  value = 100;
  fire('pointerdown'); slow(3000); fire('pointerup'); fire('click', { isTrusted: true });
  assert.ok(value - 100 > fast * 0.8, `langsam ${value - 100}, schnell ${fast}`);
});

test('Während des Haltens steht PDH_HOLDING, danach kommt pdh-hold-end genau einmal; ein kurzer Klick meldet nichts', () => {
  wait(500); ends = 0;
  fire('pointerdown'); wait(100); fire('pointerup'); fire('click', { isTrusted: true });
  assert.equal(ends, 0);
  fire('pointerdown'); wait(800);
  assert.equal(window.PDH_HOLDING, true);
  fire('pointerup');
  assert.equal(window.PDH_HOLDING, false);
  assert.equal(ends, 1);
});
