// Logiktests der geteilten Tabellen (ohne Browser): node --test web/static/ui/pdh-tables.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';

globalThis.window = globalThis;
globalThis.document = {};
globalThis.__PDHTablesTest = {};
await import('./pdh-tables.js');
const P = globalThis.__PDHTablesTest;
const WORDS = ['titel', 'bezeichnung', 'beschreibung', 'name'];

test('Titelspalte: festgelegt, dann nach Überschrift, dann die mit dem meisten Text', () => {
  assert.equal(P.pick(['Nr.', 'Titel', 'Notiz'], 2, [4, 20, 90], WORDS), 2);
  assert.equal(P.pick(['Nr.', 'Beschreibung', 'Titel ▲'], -1, [4, 90, 20], WORDS), 2);
  assert.equal(P.pick(['Nr.', 'Anlage / Bezeichnung', 'Notiz'], -1, [4, 20, 90], WORDS), 1);
  assert.equal(P.pick(['Wann', 'Wer', 'Was'], -1, [10, 8, 60], WORDS), 2);
  assert.equal(P.pick(['', '', ''], -1, [0, 0, 0], WORDS), 0);
  assert.equal(P.pick(['Benutzername', 'Rolle und Rechte'], -1, [5, 30], WORDS), 1, 'nur ganze Wörter zählen');
});

test('Eine Spalte zum Eintippen wird nicht zum Titel', () => {
  assert.equal(P.pick(['Name', 'Notiz'], -1, [-1, 12], WORDS), 1);
});

test('Kästchen im Kopf: seine Beschriftung ist kein Spaltenname', () => {
  assert.equal(P.headName('Alle ankreuzen', 'Alle ankreuzen'), '');
  assert.equal(P.headName('Alle Werkzeug', 'Alle'), 'Alle Werkzeug');
  assert.equal(P.headName(' Nummer ▲ ', ''), 'Nummer');
});

test('Art der Zelle', () => {
  const c = o => P.kind(Object.assign({ pick: false, text: '', head: '', title: false, content: false, controls: 0 }, o));
  assert.equal(c({ pick: true, content: true, controls: 1 }), 'sel');
  assert.equal(c({ pick: true, content: true, controls: 1, head: 'Aktiv' }), '', 'Kästchen mit Spaltenname ist ein Feld');
  assert.equal(c({ title: true }), 'title', 'der Titel bleibt, auch wenn er leer ist');
  assert.equal(c({}), 'empty');
  assert.equal(c({ content: true, controls: 2 }), 'acts');
  assert.equal(c({ text: 'x'.repeat(81), head: 'Notiz' }), 'wide');
  assert.equal(c({ text: 'offen', head: 'Status' }), '');
});

test('Zu breit gegen den engsten Kasten, auch wenn schon gerollt wurde', () => {
  assert.equal(P.over(600, [{ right: 640, scroll: 0 }, { right: 660, scroll: 0 }]), false);
  assert.equal(P.over(641, [{ right: 640, scroll: 0 }]), false, 'Rundung zählt nicht');
  assert.equal(P.over(700, [{ right: 710, scroll: 0 }, { right: 660, scroll: 0 }]), true, 'der Kasten wächst mit, die Seite nicht');
  assert.equal(P.over(600, [{ right: 640, scroll: 80 }]), true, 'nach rechts gerollt');
});

test('Was neben Tabellen übersteht: Reihen brechen um, Raster werden einspaltig, Tabellenteile und Fließtext bleiben', () => {
  const h = (display, flexDirection = 'row') => P.fitHow({ display, flexDirection });
  assert.equal(h('flex'), 'wrap');
  assert.equal(h('inline-flex', 'row-reverse'), 'wrap');
  assert.equal(h('flex', 'column'), 'in');
  assert.equal(h('grid'), 'one');
  assert.equal(h('block'), 'in');
  assert.equal(h('inline-block'), 'in');
  for (const d of ['inline', 'table', 'table-cell', 'contents', 'none']) assert.equal(h(d), '', d);
});
