// Prüft pdh-stay.js: Ein Formular zum Anlegen (data-stay-new) bleibt nur zu, wenn genau dieses gesendet wurde.
// Aufruf: node stay_dom.js <pdh-stay.js>
'use strict';
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');

const store = {};
// load: Seite mit zugeklapptem Bereich „neu“ aufbauen; liefert Bereich und Ereignisse
function load(search, answer, nav, touched, action) {
  const told = [], jumped = [];
  const on = {}, onWin = {};
  const box = { id: 'neu', className: '', tagName: 'DIV', hidden: true, isConnected: true, style: {}, hasAttribute: (n) => n === 'data-stay-new', querySelector: () => ({}), dispatchEvent() {} };
  const form = { getAttribute: (n) => (n === 'method' ? 'post' : n === 'action' ? action || '/x' : null), closest: () => box };
  const other = { getAttribute: (n) => (n === 'method' ? 'post' : null), closest: () => null };
  const add = (m) => (n, f) => { (m[n] = m[n] || []).push(f); };
  const doc = {
    readyState: 'complete', body: {}, addEventListener: add(on), querySelector: () => null, getElementById: () => box,
    querySelectorAll: (s) => (s.indexOf('[id][hidden]') >= 0 && box.hidden ? [box] : s === 'form' ? [form] : []),
  };
  const win = { addEventListener: add(onWin), getComputedStyle: () => ({ position: 'static' }), setTimeout(f, ms) { if (!ms) f(); }, scrollTo() { jumped.push('stelle'); }, scrollY: 700,
    setGlobalStatus: (...a) => told.push(a), pdhSave: { answer: (d, bad, good) => (answer ? answer(bad, good) : null), showField: (a) => jumped.push(a.field) }, pdhStd: touched ? { touch: (f) => touched.push(f) } : undefined };
  function F() {}
  F.prototype.submit = function () {};
  const ctx = { performance: { getEntriesByType: () => [nav || {}] }, window: win, document: doc, HTMLFormElement: F, URLSearchParams, JSON, Date, CustomEvent: class {}, location: { pathname: '/x', search: search || '', hash: '' },
    sessionStorage: { getItem: (k) => (k in store ? store[k] : null), setItem: (k, v) => { store[k] = v; }, removeItem: (k) => { delete store[k]; } } };
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync(process.argv[2], 'utf8'), ctx);
  const fire = (n, e) => (on[n] || []).forEach((f) => f(e));
  return { told, jumped, box, win, touch: () => fire('pointerdown', {}), submit: (own) => fire('submit', { target: own ? form : other }), type: () => fire('input', { target: { closest: () => box } }), leave: () => onWin.pagehide.forEach((f) => f({})) };
}

for (const c of [
  { name: 'dieses Formular mit Erfolg', own: true, open: false },
  { name: 'dieses Formular abgelehnt', own: true, search: '?err=Nein', open: true },
  { name: 'anderes Formular gespeichert', own: false, open: true },
  { name: 'nach dem Senden weitergetippt', own: true, type: true, open: true },
]) {
  const p = load();
  p.box.hidden = false; // aufgeklappt
  p.submit(c.own);
  if (c.type) p.type();
  p.leave();
  assert.strictEqual(!load(c.search).box.hidden, c.open, c.name);
}

// Die Antwort auf das gesendete Formular steht in der Statusleiste; abgelehnt: Sprung zum Feld statt zurück zur alten Stelle.
{
  const no = () => ({ bad: true, text: 'Bitte einen Link angeben.', field: 'source_url' });
  let p = load(); p.submit(true); p.leave();
  p = load('', no);
  assert.strictEqual(JSON.stringify(p.told), JSON.stringify([['error', 'Nicht gespeichert', 0, 'Bitte einen Link angeben.']]));
  assert.deepStrictEqual(p.jumped, ['source_url'], 'abgelehnt: nur zum Feld');
  p = load(); p.submit(true); p.leave();
  p = load('', (bad) => (bad ? null : { bad: false, text: 'Gespeichert.' }));
  assert.strictEqual(JSON.stringify(p.told.map((x) => x.slice(0, 3))), JSON.stringify([['ok', 'Gespeichert.', 100]]));
  assert.deepStrictEqual(p.jumped, ['stelle'], 'gespeichert: Stelle bleibt');
  // ohne vorher gesendetes Formular (einfaches Öffnen): Statusleiste in Ruhe lassen
  p = load('', no);
  assert.strictEqual(p.told.length + p.jumped.length, 0);
}
// Sichere Zeichen: Weiterleitung ohne ?err= = gespeichert, Fehlerstatus oder ?err= = abgelehnt
{
  const seen = [], touched = [];
  const rec = (bad, good) => { seen.push([!!bad, !!good]); return bad ? { bad: true, text: 'Nein.', field: '' } : null; };
  for (const [search, nav] of [['', { responseStatus: 200, redirectCount: 1 }], ['?err=Nein', { responseStatus: 200, redirectCount: 1 }], ['', { responseStatus: 400, redirectCount: 0 }]]) {
    let p = load(); p.submit(true); p.leave();
    p = load(search, rec, nav, touched);
    assert.strictEqual(p.told.length, seen[seen.length - 1][0] ? 1 : 0, JSON.stringify(nav));
  }
  assert.deepStrictEqual(seen, [[false, true], [true, false], [true, false]]);
  assert.strictEqual(touched.length, 1, 'abgelehnt mit eigener Seite: Formular gilt weiter als geändert');
  // abgelehnt ohne gekennzeichneten Satz: Grund aus der Adresse
  let p = load(); p.submit(true); p.leave();
  p = load('?err=' + encodeURIComponent('Bitte einen Link angeben.'), () => null, { redirectCount: 1 });
  assert.strictEqual(p.told[0][3], 'Bitte einen Link angeben.');
}
// Beim Absenden hängt die Einmal-Kennung an der Adresse, auf der neuen Seite nicht: trotzdem dasselbe Formular
for (const [sent, page] of [['/x?_once=abc', '/x'], ['/x?a=1&_once=abc#u', '/x?a=1#u'], ['/x?_once=abc&a=1', '/x?a=1']]) {
  const touched = [];
  let p = load('', null, null, null, sent); p.submit(true); p.leave();
  p = load('', () => ({ bad: true, text: 'Nein.', field: '' }), { responseStatus: 400 }, touched, page);
  assert.strictEqual(touched.length, 1, sent);
  // Grund bleibt stehen, bis jemand weiterarbeitet
  assert.strictEqual(p.win.pdhStatusHold, true);
  p.touch();
  assert.strictEqual(p.win.pdhStatusHold, false);
}
console.log('ok');
