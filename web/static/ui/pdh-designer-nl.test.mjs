// Logiktests von Alt+Enter (ohne Browser): node --test web/static/ui/pdh-designer-nl.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const N = createRequire(import.meta.url)('./pdh-designer-nl.js');

test('Alt+Enter wird erkannt, Enter allein und Strg+Alt nicht', () => {
  assert.equal(N.isAltEnter({ key: 'Enter', altKey: true }), true);
  assert.equal(N.isAltEnter({ key: 'Enter' }), false);
  assert.equal(N.isAltEnter({ key: 'Enter', altKey: true, ctrlKey: true }), false);
  assert.equal(N.isAltEnter({ key: 'a', altKey: true }), false);
  assert.equal(N.isAltEnter(null), false);
});

test('Umbruch an der Schreibmarke und statt der Auswahl', () => {
  assert.deepEqual(N.insertBreak('abcd', 2, 2, 3, 120), { value: 'ab\ncd', caret: 3 });
  assert.deepEqual(N.insertBreak('abcd', 1, 3, 3, 120), { value: 'a\nd', caret: 2 });
  assert.deepEqual(N.insertBreak('abc', undefined, undefined), { value: 'abc\n', caret: 4 });
});

test('Grenzen: höchstens so viele Umbrüche und Zeichen', () => {
  assert.equal(N.insertBreak('a\nb\nc\nd', 1, 1, 3, 120), null);
  assert.equal(N.insertBreak('abcd', 2, 2, 3, 4), null);
  assert.equal(N.limit('a\nb\nc\nd\ne', 3, 120), 'a\nb\nc\nd e');
  assert.equal(N.limit('abcdef', 3, 4), 'abcd');
  assert.equal(N.limit('a\r\nb', 3, 120), 'a\nb');
});

test('Zeilen zählen', () => {
  assert.equal(N.lineCount(''), 1);
  assert.equal(N.lineCount('a\nb\r\nc'), 3);
});