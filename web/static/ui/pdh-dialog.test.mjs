// Logiktests des Abfragefensters (ohne Browser): node --test web/static/ui/pdh-dialog.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

globalThis.__PDHDialogTest = {};
await import('./pdh-dialog.js');
const D = globalThis.__PDHDialogTest;

test('Frage wird in Überschrift und Beschreibung geteilt', () => {
  const s = D.split('Gerät sperren? Die App wird sofort gesperrt.');
  assert.equal(s.title, 'Gerät sperren?');
  assert.equal(s.text, 'Die App wird sofort gesperrt.');
  assert.equal(D.split('Vorlage löschen?').text, '');
  assert.equal(D.split('Es gehen Änderungen verloren.').title, 'Bitte bestätigen');
});

test('Verb des Bestätigungsknopfs und Gefahrenstufe', () => {
  let d = D.describe('Diese Karte löschen? Danach melden sich alle Geräte ab.');
  assert.equal(d.ok, 'Löschen');
  assert.equal(d.danger, true);
  d = D.describe('Server aus dem Datennetz entfernen? Das Gerät bleibt bestehen.');
  assert.equal(d.ok, 'Entfernen');
  d = D.describe('Eingaben verwerfen?');
  assert.equal(d.ok, 'Verwerfen');
  d = D.describe('Revision freigeben? Danach ist sie unveränderlich.');
  assert.equal(d.ok, 'Bestätigen');
  assert.equal(d.danger, false);
  assert.equal(d.cancel, 'Abbrechen');
});

test('Ausdrückliche Angaben gewinnen', () => {
  const d = D.describe('', { title: 'Absenden?', text: 'Das Protokoll geht an alle.', ok: 'Absenden', danger: false });
  assert.deepEqual([d.title, d.text, d.ok, d.danger], ['Absenden?', 'Das Protokoll geht an alle.', 'Absenden', false]);
  assert.equal(D.describe('Wirklich? Endgültig weg.', {}).danger, true);
});

// ---- Ersatz für window.confirm: nach „Ja“ wird am ursprünglichen Ziel neu ausgelöst ----------------------------------
// Kleines Ersatz-DOM: gerade so viel, wie das Abfragefenster braucht.
function fakeEl(tag) {
  const l = {};
  return {
    tagName: String(tag).toUpperCase(), children: [], parentNode: null, isConnected: true, textContent: '',
    classList: { add() {}, remove() {} },
    setAttribute() {}, getAttribute() { return null; }, hasAttribute() { return false; },
    appendChild(c) { c.parentNode = this; this.children.push(c); return c; },
    removeChild(c) { this.children = this.children.filter((x) => x !== c); },
    addEventListener(t, f) { (l[t] = l[t] || []).push(f); },
    dispatchEvent(e) { (l[e.type] || []).forEach((f) => f(e)); return true; },
    click() { this.dispatchEvent({ type: 'click', target: this }); },
    focus() {}, showModal() {},
    close() { this.dispatchEvent({ type: 'close' }); },
  };
}
const body = fakeEl('body');
const doc = Object.assign(fakeEl('document'), { body, documentElement: fakeEl('html'), createElement: fakeEl, contains: () => true });
globalThis.window = { confirm: () => { throw new Error('Browserfenster'); } };
globalThis.document = doc;
delete globalThis.__PDHDialogTest;
// neu auswerten (der erste Import lief ohne DOM und bleibt zwischengespeichert)
new Function(readFileSync(new URL('./pdh-dialog.js', import.meta.url), 'utf8'))();
const W = globalThis.window;
const tick = () => new Promise((r) => setTimeout(r, 0));
async function answer(yes) {
  await tick();
  const d = body.children.at(-1);
  assert.ok(d, 'Abfragefenster fehlt');
  d.children.at(-1).children[yes ? 1 : 0].click();
  await tick();
}
class Ev { constructor(type) { this.type = type; } }
// Ereignis wie im Browser: window.event, Ziel und der Lauscher (hier: am Dokument)
function fire(el, listener, type = 'click') {
  W.event = Object.assign(new Ev(type), { target: el, currentTarget: doc });
  try { listener(); } finally { W.event = undefined; }
}

test('Lauscher am Dokument: „Ja“ löst am ursprünglichen Ziel aus, genau einmal', async () => {
  const btn = fakeEl('button');
  let done = 0, atDoc = 0;
  const run = () => { if (W.confirm('Stillstand beenden?')) done++; };
  btn.addEventListener('click', () => fire(btn, run));
  doc.addEventListener('click', () => atDoc++);
  btn.click();
  assert.equal(done, 0);
  await answer(true);
  assert.equal(done, 1);
  assert.equal(atDoc, 0, 'nicht am Dokument neu auslösen');
  assert.equal(body.children.length, 0, 'keine zweite Frage');
});

test('„Nein“ führt nichts aus', async () => {
  const btn = fakeEl('button');
  let done = 0, clicks = 0;
  btn.addEventListener('click', () => { clicks++; fire(btn, () => { if (W.confirm('Server neu starten?')) done++; }); });
  btn.click();
  await answer(false);
  assert.deepEqual([done, clicks, body.children.length], [0, 1, 0]);
});

test('Zwei Rückfragen nacheinander enden', async () => {
  const btn = fakeEl('button');
  let done = 0;
  btn.addEventListener('click', () => fire(btn, () => { if (W.confirm('Erste?') && W.confirm('Zweite?')) done++; }));
  btn.click();
  await answer(true);
  await answer(true);
  assert.deepEqual([done, body.children.length], [1, 0]);
});

test('Häkchen, das bei „Nein“ zurückgenommen wurde, ist beim erneuten Auslösen wieder gesetzt', async () => {
  const box = Object.assign(fakeEl('input'), { type: 'checkbox', checked: true });
  let kept = 0;
  const change = () => { if (box.checked && !W.confirm('Neuen Schlüssel erzeugen?')) box.checked = false; else if (box.checked) kept++; };
  box.addEventListener('change', () => fire(box, change, 'change'));
  box.dispatchEvent(new Ev('change'));
  await answer(true);
  assert.deepEqual([box.checked, kept], [true, 1]);
});

test('Entferntes Element (Eintrag im Kontextmenü): „Ja“ führt seinen eigenen Lauscher trotzdem aus', async () => {
  const btn = fakeEl('button');
  let done = 0;
  const status = [];
  W.setGlobalStatus = (k, t) => status.push(t);
  btn.addEventListener('click', () => fire(btn, () => { btn.isConnected = false; if (W.confirm('Benutzer deaktivieren?')) done++; }));
  btn.click();
  await answer(true);
  assert.deepEqual([done, status], [1, []]);
});

test('Entferntes Element ohne eigenen Lauscher: nicht still verschlucken', async () => {
  const btn = fakeEl('button');
  const status = [];
  W.setGlobalStatus = (k, t) => status.push(t);
  fire(btn, () => W.confirm('Eintrag löschen?'));
  btn.isConnected = false;
  await answer(true);
  assert.deepEqual(status, ['Nicht ausgeführt']);
});
