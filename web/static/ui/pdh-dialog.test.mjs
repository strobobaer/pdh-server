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

// ---- Fenster mit Ersatz-DOM ----------------------------------------------------------------------------------------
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
const nativeConfirm = () => true;
globalThis.window = { confirm: nativeConfirm };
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
test('window.confirm bleibt das Browserfenster: es wird nichts ersetzt und nichts erneut ausgelöst', () => {
  assert.equal(W.confirm, nativeConfirm);
});

// ---- onsubmit="return pdhSubmitAsk(event, …)" ------------------------------------------------------------------------
function fakeSubmit(msg) {
  const form = { isConnected: true, sent: [], dispatchEvent() { return true; } };
  const event = () => ({ target: form, submitter: null, prevented: false, stopped: false,
    preventDefault() { this.prevented = true; }, stopImmediatePropagation() { this.stopped = true; } });
  // requestSubmit löst wie im Browser onsubmit erneut aus
  form.requestSubmit = () => { const e = event(); if (W.pdhSubmitAsk(e, msg)) form.sent.push(e.prevented); };
  return { form, event };
}

test('pdhSubmitAsk: erst nach „Ja“ wird genau einmal abgesendet', async () => {
  const { form, event } = fakeSubmit('Jetzt anlegen?');
  const e = event();
  assert.equal(W.pdhSubmitAsk(e, 'Jetzt anlegen?'), false);
  assert.deepEqual([e.prevented, e.stopped, form.sent.length], [true, true, 0]);
  await answer(true);
  assert.deepEqual([form.sent, body.children.length], [[false], 0]);
});

test('pdhSubmitAsk: „Nein“, leere Frage, inzwischen neu geladenes Formular', async () => {
  const no = fakeSubmit('Löschen?');
  W.pdhSubmitAsk(no.event(), 'Löschen?');
  await answer(false);
  assert.equal(no.form.sent.length, 0);
  assert.equal(W.pdhSubmitAsk(no.event(), ''), true);
  const status = [];
  W.setGlobalStatus = (k, t) => status.push(t);
  const gone = fakeSubmit('Löschen?');
  W.pdhSubmitAsk(gone.event(), 'Löschen?');
  gone.form.isConnected = false;
  await answer(true);
  assert.deepEqual([gone.form.sent.length, status], [0, ['Nicht ausgeführt']]);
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
