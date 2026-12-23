// Logiktests der Bildauswahl (ohne Browser): node --test web/static/ui/pdh-designer-image.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const P = createRequire(import.meta.url)('./pdh-designer-image.js');

test('Adresse der Liste mit Quelle, Suche und Fortsetzung', () => {
  assert.equal(P.listURL('/design/d/1/images', 'all', '', ''), '/design/d/1/images');
  assert.equal(P.listURL('/design/d/1/images', 'asset', 'Logo ä', '24'), '/design/d/1/images?src=asset&q=Logo%20%C3%A4&next=24');
});

test('Zusammenführen lässt doppelte Kennungen weg', () => {
  const a = [{ ref: 'brand:app' }, { ref: 'asset:1' }];
  const m = P.mergeItems(a, [{ ref: 'asset:1' }, { ref: 'file:2' }, null, { x: 1 }]);
  assert.deepEqual(m.map((i) => i.ref), ['brand:app', 'asset:1', 'file:2']);
  assert.deepEqual(P.mergeItems(null, null), []);
});

test('Vorschau nur vom eigenen Server', () => {
  assert.equal(P.safeThumb('/design/d/1/image?ref=brand:app'), true);
  assert.equal(P.safeThumb('https://fremd.example/x.png'), false);
  assert.equal(P.safeThumb('//fremd.example/x.png'), false);
  assert.equal(P.safeThumb('/design//x'), false);
  assert.equal(P.safeThumb(null), false);
});