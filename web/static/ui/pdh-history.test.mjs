// Logiktests der Merkliste (ohne Browser): node --test web/static/ui/pdh-history.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';

globalThis.__PDHHistoryTest = {};
await import('./pdh-history.js');
const H = globalThis.__PDHHistoryTest;

const open = (st, url, nav = 'navigate', go = null, title = url) => H.visit(st, url, title, nav, go, 1000);

test('Seiten werden der Reihe nach gemerkt, Zeiger steht auf der letzten', () => {
  let s = H.empty('u1');
  s = open(s, '/a'); s = open(s, '/b'); s = open(s, '/c');
  assert.deepEqual(s.l.map(x => x.h), ['/a', '/b', '/c']);
  assert.equal(s.i, 2);
  assert.equal(H.canBack(s), true);
  assert.equal(H.canFwd(s), false);
});

test('Deckel 20: die ältesten fallen heraus', () => {
  let s = H.empty('u1');
  for (let n = 0; n < 25; n++) s = open(s, '/p' + n);
  assert.equal(s.l.length, 20);
  assert.equal(s.l[0].h, '/p5');
  assert.equal(s.l[19].h, '/p24');
  assert.equal(s.i, 19);
});

test('Doppelte Folgeeinträge und Neuladen erzeugen keinen neuen Eintrag', () => {
  let s = open(H.empty('u1'), '/a');
  s = open(s, '/a');
  s = open(s, '/a', 'reload', null, 'Neuer Titel');
  assert.equal(s.l.length, 1);
  assert.equal(s.l[0].t, 'Neuer Titel');
});

test('Sprung aus der Liste ändert die Liste nicht, nur den Zeiger', () => {
  let s = H.empty('u1');
  s = open(s, '/a'); s = open(s, '/b'); s = open(s, '/c');
  const t = open(s, '/a', 'navigate', { i: 0, h: '/a' });
  assert.deepEqual(t.l.map(x => x.h), ['/a', '/b', '/c']);
  assert.equal(t.i, 0);
  assert.equal(H.canBack(t), false);
  assert.equal(H.canFwd(t), true);
  // vorwärts bis ans Ende
  const u = open(t, '/c', 'navigate', { i: 2, h: '/c' });
  assert.equal(u.i, 2);
  assert.equal(H.canFwd(u), false);
});

test('Ein neuer Aufruf nach einem Zurück verwirft die Vorwärtsliste', () => {
  let s = H.empty('u1');
  s = open(s, '/a'); s = open(s, '/b'); s = open(s, '/c');
  s = open(s, '/b', 'navigate', { i: 1, h: '/b' });
  s = open(s, '/x');
  assert.deepEqual(s.l.map(x => x.h), ['/a', '/b', '/x']);
  assert.equal(s.i, 2);
});

test('Browser-Pfeil findet den nächstgelegenen Eintrag', () => {
  let s = H.empty('u1');
  s = open(s, '/a'); s = open(s, '/b'); s = open(s, '/c');
  s = open(s, '/b', 'back_forward');
  assert.equal(s.i, 1);
  assert.equal(s.l.length, 3);
});

test('Adressen mit Geheimnissen, Anmeldung, Schnittstellen und Druck werden nie gemerkt', () => {
  assert.equal(H.recordable('/faults', ''), true);
  assert.equal(H.recordable('/faults/1', '?tab=notes'), true);
  for (const [p, q] of [['/login', ''], ['/logout', ''], ['/api/v1/x', ''], ['/uploads/x', ''], ['/terminal', ''], ['/faults', '?token=abc'],
    ['/x', '?a=1&password=z'], ['/x', '?embed=1'], ['/x/print', ''], ['//evil.example', ''], ['javascript:alert(1)', '']]) {
    assert.equal(H.recordable(p, q), false, p + q);
  }
});
