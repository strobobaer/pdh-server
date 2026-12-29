// Prüft die Aufträge der Druckvorschau (pdh-print.js) mit gespielten Browser-Teilen: node print_orders.js <skript>.
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
let fails = 0;
const eq = (a, b, m) => { if (a !== b) { console.error('FEHLER ' + m + ': ' + a + ' != ' + b); fails++; } };
const real = setTimeout;
const wait = (ms) => new Promise((r) => real(r, ms));

function el(attrs) {
  return {
    attrs: attrs || {}, disabled: false, value: '', textContent: '', kids: [], on: {}, dataset: {},
    hasAttribute(n) { return n in this.attrs; },
    setAttribute(n, v) { this.attrs[n] = v; },
    removeAttribute(n) { delete this.attrs[n]; },
    matches(s) { return s.split(',').some((x) => { const m = /^\[([\w-]+)\]$/.exec(x.trim()); return !!m && m[1] in this.attrs; }); },
    addEventListener(n, f) { this.on[n] = f; },
    appendChild(k) { this.kids.push(k); },
    click() { if (!this.disabled) this.on.click({ preventDefault() {} }); },
  };
}

// answers: je POST eine Antwort; states: je Nachfrage nach dem Stand eine; store überlebt „Neuladen“
function open(store, answers, states, dymo) {
  const main = el({ 'data-pp-print': '' }), cancel = el({ 'data-pp-cancel': '' }), msg = el(), target = el();
  target.value = 'drucker1';
  const bar = el();
  bar.dataset = { pp: 'label', post: '/karten/print', stand: 's1', back: '/' };
  bar.querySelector = (s) => ({ '.pp-msg': msg, '[data-pp-print]': main, '[data-pp-cancel]': cancel, '[name="printer"]': target })[s] || null;
  bar.querySelectorAll = () => [target, main, cancel];
  Object.defineProperty(msg, 'textContent', { get() { return this.t || ''; }, set(v) { this.t = v; this.kids = []; } });
  const posts = [];
  const res = (a) => ({ ok: a.status === 200, status: a.status, headers: { get: () => 'application/json' }, text: () => Promise.resolve(a.body), json: () => Promise.resolve(JSON.parse(a.body)) });
  const W = {
    crypto: globalThis.crypto, location: { href: 'http://pdh/karten' }, history: { length: 1 }, closed: 0,
    localStorage: { getItem: (k) => (k in store ? store[k] : null), setItem: (k, v) => { store[k] = v; }, removeItem: (k) => { delete store[k]; } },
    addEventListener() {}, close() { this.closed++; }, setTimeout: (f, ms) => real(f, ms / 100),
    pdhDymo: { print: (port, name, label) => (dymo && dymo(label) ? Promise.reject(new Error('Band leer.')) : Promise.resolve()) },
  };
  const D = { readyState: 'complete', getElementById: () => null, addEventListener() {}, querySelector: () => bar, createElement: () => el() };
  const fetch = (url, o) => {
    if (o.method === 'POST') { posts.push(Object.fromEntries(o.body)); const a = answers.shift(); return a ? Promise.resolve(res(a)) : Promise.reject(new Error('Netz')); }
    const s = states.shift();
    return s ? Promise.resolve(res({ status: 200, body: JSON.stringify(s) })) : Promise.reject(new Error('Netz'));
  };
  new Function('window', 'document', 'navigator', 'fetch', 'FormData', src)(W, D, { userAgent: '' }, fetch, function () { return [['printer', target.value]]; });
  const button = (t) => msg.kids.find((k) => k.textContent === t);
  return { W, main, cancel, msg, posts, button };
}
const json = (status, o) => ({ status, body: JSON.stringify(o) });

(async () => {
  let store = {};
  let p = open(store, [json(200, { state: 'ok', message: 'gesendet' })], []);
  p.main.click(); p.main.click();
  await wait(60);
  eq(p.posts.length, 1, 'Doppelklick: ein Auftrag');
  eq(p.msg.textContent, 'gesendet', 'Meldung');
  eq(Object.keys(store).length, 0, 'nichts offen');

  // 504 eines Proxys: nachfragen statt noch einmal senden
  p = open(store, [{ status: 504, body: '<html>Gateway</html>' }], [{ state: 'lauf' }, { state: 'ok', message: 'gesendet' }]);
  p.main.click();
  await wait(150);
  eq(p.posts.length, 1, '504: ein Auftrag');
  eq(p.msg.textContent, 'Schon gesendet: gesendet', '504: Stand');
  eq(p.main.disabled, false, '504: wieder frei');

  // nie angekommen: dieselbe Kennung
  p = open(store, [null, json(200, { state: 'ok', message: 'gesendet' })], [{ state: 'neu' }, { state: 'neu' }, { state: 'neu' }]);
  p.main.click();
  await wait(200);
  eq(p.posts.length, 1, 'verloren: nicht von selbst gesendet');
  p.main.click();
  await wait(60);
  eq(p.posts[1].job, p.posts[0].job, 'verloren: Kennung bleibt');

  // unklar: neuer Auftrag erst mit „Erneut drucken“
  p = open(store, [json(409, { state: 'unklar', error: 'unklar' }), json(200, { state: 'ok', message: 'gesendet' })], []);
  p.main.click();
  await wait(60);
  eq(p.main.disabled, true, 'unklar: Drucken gesperrt');
  p.button('Erneut drucken').click();
  await wait(60);
  eq(p.posts.length, 2, 'unklar: zweiter Auftrag');
  eq(p.posts[1].job !== p.posts[0].job, true, 'unklar: neue Kennung');

  // Abbrechen während des Sendens, danach neu geöffnet
  p = open(store, [], []);
  p.W.setTimeout = () => 0;
  p.main.click();
  p.cancel.click();
  eq(p.W.closed, 0, 'Abbrechen beim Senden: erst Hinweis');
  p.cancel.click();
  eq(p.W.closed, 1, 'zweites Abbrechen schließt');
  eq(Object.keys(store).length, 1, 'offener Auftrag gemerkt');
  p = open(store, [], [{ state: 'ok', message: 'gesendet' }]);
  await wait(60);
  eq(p.msg.textContent, 'Schon gesendet: gesendet', 'Stand nach dem Wiederöffnen');
  eq(p.posts.length, 0, 'Wiederöffnen sendet nichts');

  // DYMO: Band leer nach dem ersten, dann nur der Rest
  store = {};
  let empty = true;
  const printed = [];
  const labels = { state: 'bereit', done: 0, total: 3, labels: ['a', 'b', 'c'] };
  p = open(store, [json(200, labels), json(200, { state: 'bereit', done: 1, total: 3 }), json(200, { ...labels, done: 1 }), json(200, { state: 'ok', message: '3 gesendet' })], [],
    (l) => { if (l === 'b' && empty) return true; printed.push(l); return false; });
  p.main.click();
  await wait(80);
  eq(p.posts[1].gedruckt, '1', 'DYMO: Teilstand gemeldet');
  eq(/^1 von 3 Etiketten gedruckt\. Band leer\./.test(p.msg.textContent), true, 'DYMO: Meldung ' + p.msg.textContent);
  empty = false;
  p.button('Rest drucken').click();
  await wait(80);
  eq(printed.join(''), 'abc', 'DYMO: jedes Etikett einmal');
  eq(p.posts[3].gedruckt, '3', 'DYMO: fertig gemeldet');
  eq(p.posts[3].job, p.posts[0].job, 'DYMO: ein Auftrag');
  eq(p.msg.textContent, '3 gesendet', 'DYMO: Ergebnis');
  process.exit(fails ? 1 : 0);
})();
