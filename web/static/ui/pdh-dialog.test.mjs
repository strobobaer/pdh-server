// Logiktests des Abfragefensters (ohne Browser): node --test web/static/ui/pdh-dialog.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';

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
