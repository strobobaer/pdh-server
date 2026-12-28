// Importierte Schriften der Folien: node --test web/static/ui/pdh-slide-draw.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const KEY = 'f0123456789ab';

// load: Zeichenfunktion mit nachgestellter Schriftverwaltung; good = Adressen, die eine Datei liefern.
function load(good) {
  const tried = [], shown = new Set(), timers = [];
  let now = 1e6;
  class FontFace {
    constructor(family, src) {
      this.url = src.slice(5, -2); this.family = family; tried.push(this.url);
      this.loaded = good.has(this.url) ? Promise.resolve(this) : Promise.reject(new Error('404'));
      this.loaded.catch(() => {});
    }
  }
  const window = {};
  vm.runInNewContext(readFileSync(new URL('./pdh-slide-draw.js', import.meta.url), 'utf8'), {
    window, FontFace, document: { fonts: { add: (f) => shown.add(f), delete: (f) => shown.delete(f) } }, Date: { now: () => now },
    setTimeout: (f, ms) => { timers.push({ f, at: now + ms }); return timers.length; },
  });
  const run = (ms) => { // Zeit vergeht, fällige Zeitgeber laufen
    now += ms;
    for (const t of timers.splice(0)) if (t.at <= now) t.f(); else timers.push(t);
  };
  return { D: window.pdhSlideDraw, tried, shown, timers, run, wait: (ms) => { now += ms; } };
}
const settle = () => new Promise((r) => setTimeout(r, 0));
const slide = (n) => (id) => `/s/${n}/asset/${id}`;

test('jede Folie bringt ihre Adresse mit; fällt die erste aus, gilt die zweite', async () => {
  const e = load(new Set([`/s/2/asset/${KEY}`, `/s/2/asset/${KEY}-b`]));
  assert.match(e.D.addFont(KEY, slide(1)), /^"pdh-f0123456789ab"/);
  e.D.addFont(KEY, slide(2)); // noch während die erste lädt
  await settle();
  assert.deepEqual([...e.shown].map((f) => f.url).sort(), [`/s/2/asset/${KEY}`, `/s/2/asset/${KEY}-b`]);
  const n = e.tried.length;
  e.D.addFont(KEY, slide(3));
  await settle();
  assert.equal(e.tried.length, n, 'geladen ist geladen');
});

test('nach einem Fehler später erneut, aber nicht bei jedem Zeichnen', async () => {
  const good = new Set(), e = load(good);
  e.D.addFont(KEY, slide(1)); await settle();
  assert.equal(e.shown.size, 0);
  e.D.addFont(KEY, slide(1)); await settle();
  assert.equal(e.tried.length, 2);
  good.add(`/s/1/asset/${KEY}`).add(`/s/1/asset/${KEY}-b`);
  e.wait(31000);
  e.D.addFont(KEY, slide(1)); await settle();
  assert.equal(e.shown.size, 2);
});

test('eine stehende Folie holt die Schrift von selbst nach, aber nicht endlos', async () => {
  const good = new Set(), e = load(good);
  e.D.addFont(KEY, slide(1)); await settle(); // einmal gezeichnet, danach nie wieder
  e.run(10000); await settle();
  assert.equal(e.tried.length, 2, 'nicht vor einer halben Minute');
  good.add(`/s/1/asset/${KEY}`).add(`/s/1/asset/${KEY}-b`);
  e.run(21000); await settle();
  assert.equal(e.shown.size, 2);
  assert.equal(e.timers.length, 0);

  const x = load(new Set());
  x.D.addFont(KEY, slide(1)); await settle();
  for (let i = 0; i < 40; i++) { x.run(31000); await settle(); }
  assert.equal(x.tried.length, 2 * 11, 'erster Versuch und zehn Wiederholungen je Schnitt');
  assert.equal(x.timers.length, 0);
});

test('fremde Schlüssel erreichen keine Adresse; mitgelieferte tragen eigene Namen', () => {
  const e = load(new Set());
  assert.equal(e.D.addFont('x") format(', slide(1)), '');
  assert.equal(e.tried.length, 0);
  assert.match(e.D.FONTS.roboto, /^"PDH Roboto"/);
  assert.doesNotMatch(e.D.FONTS.system, /PDH/);
});
