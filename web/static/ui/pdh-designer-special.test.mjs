// Logiktests von Schichtplan und Mail im Designer (ohne Browser): node --test web/static/ui/pdh-designer-special.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const S = createRequire(import.meta.url)('./pdh-designer-special.js');

test('Absätze: ein Absatz je nicht leerer Zeile, getrimmt', () => {
  assert.deepEqual(S.paragraphs('  Guten Tag,\r\n\r\n im Anhang \n'), ['Guten Tag,', 'im Anhang']);
  assert.deepEqual(S.paragraphs(''), []);
});

test('Variablen: Beispielwert oder Klammer bleibt', () => {
  assert.equal(S.expand('{Art} {Nummer} · {Titel}', { Art: 'Wartungsprotokoll', Nummer: 'WP-1' }), 'Wartungsprotokoll WP-1 · {Titel}');
  assert.equal(S.expand('{A}', { A: '' }), '{A}');
});

test('Legende in fester Reihenfolge', () => {
  assert.deepEqual(S.legendOrdered(['vacation', 'under'], ['under', 'vacation', 'external']), ['under', 'vacation']);
});

test('Blöcke der Seitenskizze folgen dem PDF und den Schaltern', () => {
  const all = { logo: true, company: true, address: true, filters: true, stand: true, responsible: true, legal: true, page_numbers: true, legend: ['under'] };
  assert.deepEqual(S.planBlocks(all), ['logo', 'title', 'company', 'address', 'filters', 'stand', 'responsible', 'grid', 'legend', 'legal', 'pages']);
  assert.deepEqual(S.planBlocks({ legend: [] }), ['title', 'grid']);
});

test('planBlocks: Firmenkopf, ohne Kopf und eigener Fuß', () => {
  const all = { logo: true, company: true, address: true, legal: true, page_numbers: true, legend: [] };
  assert.deepEqual(S.planBlocks(all, 'company', 'company'), ['lhead', 'title', 'grid', 'lfoot']);
  assert.deepEqual(S.planBlocks(all, 'none', 'own'), ['title', 'grid', 'legal', 'pages']);
});

test('Zur Prüfung: nie mit ungespeicherten Änderungen oder während des Speicherns', () => {
  for (const [dirty, saving] of [[true, false], [false, true], [true, true]]) {
    assert.deepEqual(S.submitStep(dirty, saving, 'd1', 2), { msg: 'Bitte zuerst speichern.' });
  }
  assert.deepEqual(S.submitStep(false, false, 'd1', 2), { url: '/documents/d1/revisions/2/submit?back=design' });
});

test('Freigeben: nur gespeichert, mit dem gesehenen Stand', () => {
  for (const [dirty, saving] of [[true, false], [false, true]]) {
    assert.deepEqual(S.releaseStep(dirty, saving, 'd1', 2, 'abc'), { msg: 'Bitte zuerst speichern.' });
  }
  assert.deepEqual(S.releaseStep(false, false, 'd1', 2, 'abc'), { url: '/documents/d1/revisions/2/submit-release', fields: { back: 'design', stand: 'abc' } });
});
