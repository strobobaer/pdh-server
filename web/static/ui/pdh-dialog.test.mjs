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
    dispatchEvent(e) { e.stopped = false; (l[e.type] || []).forEach((f) => { if (!e.stopped) f(e); }); return true; },
    click() { this.dispatchEvent({ type: 'click', target: this }); },
    closest() { return null; },
    focus() {}, showModal() {},
    close() { this.dispatchEvent({ type: 'close' }); },
  };
}
const body = fakeEl('body');
const doc = Object.assign(fakeEl('document'), { body, documentElement: fakeEl('html'), createElement: fakeEl, contains: () => true });
// Browserfenster: nur dort erlaubt, wo ein zweiter Lauscher beim erneuten Auslösen fragt (antwortet „Nein“)
const confirmNative = [];
globalThis.window = { confirmNative, confirm: (m) => { confirmNative.push(m); return false; } };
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
// (dispatched: das zugestellte Ereignis, damit stopImmediatePropagation die folgenden Lauscher wirklich anhält)
function fire(el, listener, type = 'click', dispatched, cur = doc) {
  W.event = Object.assign(new Ev(type), { target: el, currentTarget: cur, stopImmediatePropagation: () => { if (dispatched) dispatched.stopped = true; } });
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

test('Zweiter Lauscher mit gleicher Frage: das „Ja“ gilt nur für die gefragte Stelle, nichts läuft doppelt', async () => {
  const btn = fakeEl('button');
  let first = 0, second = 0;
  const asked = [];
  W.confirmNative.push = (m) => asked.push(m);
  btn.addEventListener('click', (e) => fire(btn, () => { if (W.confirm('Eintrag löschen?')) first++; }, 'click', e, btn));
  btn.addEventListener('click', (e) => fire(btn, () => { if (W.confirm('Eintrag löschen?')) second++; }, 'click', e, btn));
  btn.click();
  await answer(true);
  assert.deepEqual([first, second, asked, body.children.length], [1, 0, ['Eintrag löschen?'], 0]);
});

test('Gleiche Frage an anderer Stelle (anderer Lauscher am Elternelement) ist nicht freigegeben', async () => {
  const btn = fakeEl('button'), parent = fakeEl('div');
  let child = 0, outer = 0;
  const asked = [];
  W.confirmNative.push = (m) => asked.push(m);
  const run = () => { if (W.confirm('Server neu starten?')) child++; };
  btn.addEventListener('click', (e) => {
    fire(btn, run, 'click', e, btn);
    if (!e.stopped) fire(btn, () => { if (W.confirm('Server neu starten?')) outer++; }, 'click', e, parent);
  });
  btn.click();
  await answer(true);
  assert.deepEqual([child, outer, asked.length], [1, 0, 1]);
});

test('Lauscher nach der Frage laufen nur einmal (erst beim bejahten Auslösen)', async () => {
  const btn = fakeEl('button');
  let done = 0, other = 0;
  btn.addEventListener('click', (e) => fire(btn, () => { if (W.confirm('Zählung übernehmen?')) done++; }, 'click', e, btn));
  btn.addEventListener('click', () => other++);
  btn.click();
  assert.equal(other, 0);
  await answer(true);
  assert.deepEqual([done, other], [1, 1]);
});

test('Inzwischen anderer Datensatz: „Ja“ führt nichts aus', async () => {
  const btn = fakeEl('button');
  btn.attributes = [{ name: 'data-id', value: '1' }];
  let done = 0;
  const status = [];
  W.setGlobalStatus = (k, t) => status.push(t);
  btn.addEventListener('click', (e) => fire(btn, () => { if (W.confirm('Benutzer deaktivieren?')) done++; }, 'click', e, btn));
  btn.click();
  await tick();
  btn.attributes = [{ name: 'data-id', value: '2' }];
  await answer(true);
  assert.deepEqual([done, status], [0, ['Nicht ausgeführt']]);
});

test('Schließen ohne Knopf (Escape) ist weder Ja noch Nein: pdhConfirm liefert null', async () => {
  const p = W.pdhConfirm({ title: 'Auch die Zuordnungen löschen?', cancel: 'Behalten' });
  await tick();
  body.children.at(-1).close();
  assert.equal(await p, null);
});

// „Abfrage löschen“ (Verbindungsseite): zwei Fragen nacheinander; die Funktion steht in der Vorlage
async function deleteQuery(answers, submits = true) {
  const src = readFileSync(new URL('../../templates/connection_detail.gohtml', import.meta.url), 'utf8').replace(/\r/g, '');
  const code = src.slice(src.indexOf('window.cdDeleteQuery = function'), src.indexOf('\n  };', src.indexOf('window.cdDeleteQuery = function')) + 5);
  const win = {};
  new Function('window', 'pdhConfirm', code)(win, async () => answers.shift());
  const field = { value: '0' };
  let sent = 0;
  const form = {
    dataset: {}, querySelector: () => field,
    // requestSubmit ohne Absenden (ungültiges Formular) ruft onsubmit nicht auf
    requestSubmit() { if (submits && win.cdDeleteQuery(this, 'A')) sent++; },
  };
  assert.equal(win.cdDeleteQuery(form, 'A'), false);
  await tick(); await tick();
  return { sent, mappings: field.value, ok: form.dataset.cdOk };
}

test('Abfrage löschen: Escape bei der zweiten Frage bricht ab', async () => {
  assert.deepEqual(await deleteQuery([true, null]), { sent: 0, mappings: '0', ok: undefined });
  assert.deepEqual(await deleteQuery([true, false]), { sent: 1, mappings: '0', ok: undefined });
  assert.deepEqual(await deleteQuery([true, true]), { sent: 1, mappings: '1', ok: undefined });
});

test('Abfrage löschen: die Freigabe bleibt nicht stehen, wenn nicht abgesendet wird', async () => {
  assert.equal((await deleteQuery([true, true], false)).ok, undefined);
});
