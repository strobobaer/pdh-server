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

// answers: je POST eine Antwort; states: je Nachfrage nach dem Stand eine; store überlebt „Neuladen“. Oder answers = server():
// dann antwortet der gespielte Server. part: was gedruckt wird (Auswahl).
function open(store, answers, states, dymo, part) {
  const main = el({ 'data-pp-print': '' }), cancel = el({ 'data-pp-cancel': '' }), msg = el(), target = el();
  target.value = 'drucker1';
  const bar = el();
  bar.dataset = { pp: 'label', post: '/karten/print', stand: 's1', back: '/' };
  bar.querySelector = (s) => ({ '.pp-msg': msg, '[data-pp-print]': main, '[data-pp-cancel]': cancel, '[name="printer"]': target })[s] || null;
  bar.querySelectorAll = () => [target, main, cancel];
  Object.defineProperty(msg, 'textContent', { get() { return this.t || ''; }, set(v) { this.t = v; this.kids = []; } });
  const posts = [];
  const res = (a) => ({ ok: a.status === 200, status: a.status, redirected: !!a.redirected, headers: { get: () => 'application/json' }, text: () => Promise.resolve(a.body), json: () => Promise.resolve(JSON.parse(a.body)) });
  const W = {
    crypto: globalThis.crypto, location: { href: 'http://pdh/karten' }, history: { length: 1 }, closed: 0,
    localStorage: { getItem: (k) => (k in store ? store[k] : null), setItem: (k, v) => { store[k] = v; }, removeItem: (k) => { delete store[k]; } },
    addEventListener() {}, close() { this.closed++; }, setTimeout: (f, ms) => real(f, ms / 100),
    pdhDymo: { print: (port, name, label) => Promise.resolve(dymo && dymo(label)).then((bad) => { if (bad) throw Object.assign(new Error('Band leer.'), { unsent: bad === 'ungesendet' }); }) },
  };
  const D = { readyState: 'complete', getElementById: () => null, addEventListener() {}, querySelector: () => bar, createElement: () => el() };
  const fetch = (url, o) => {
    if (o.method === 'POST') { posts.push(Object.fromEntries(o.body)); if (answers.post) return answers.post(Object.fromEntries(o.body)).then(res); const a = answers.shift(); return a ? Promise.resolve(res(a)) : Promise.reject(new Error('Netz')); }
    if (answers.look) return Promise.resolve(res({ status: 200, body: JSON.stringify(answers.look(new URL(url, 'http://pdh').searchParams)) }));
    const s = states.shift();
    if (s && s.redirected) return Promise.resolve(res({ status: 200, body: '<html>', redirected: true }));
    return s ? Promise.resolve(res({ status: 200, body: JSON.stringify(s) })) : Promise.reject(new Error('Netz'));
  };
  new Function('window', 'document', 'navigator', 'fetch', 'FormData', src)(W, D, { userAgent: '' }, fetch, function () { return [['printer', target.value], ['part', part || 'p1'], ['copies', '1']]; });
  const button = (t) => msg.kids.find((k) => k.textContent === t);
  return { W, main, cancel, msg, posts, button };
}
// server spielt print_hand.go: ein Auftrag je Kennung, ein Fenster, der Zähler nur aufwärts
function server(labels) {
  const jobs = {};
  const s = { used: 0, down: false, expire() { Object.values(jobs).forEach((j) => { j.held = false; }); } };
  const view = (j, win) => ({ state: j.ok ? 'ok' : 'bereit', message: j.ok ? 'fertig' : '', done: j.done, total: labels.length, open: j.open, wer: j.who, busy: !j.ok && j.held && j.who !== win });
  s.look = (q) => (jobs[q.get('job')] ? view(jobs[q.get('job')], q.get('hand_fenster')) : { state: 'neu' });
  s.post = (f) => {
    if (s.down) return Promise.reject(new Error('Netz'));
    const win = f.hand_fenster, n = 'gedruckt' in f ? Number(f.gedruckt) : -1;
    let j = jobs[f.job];
    if (!j) j = jobs[f.job] = { done: 0, open: false, who: win, held: false };
    if (j.ok) return Promise.resolve(json(200, { success: true, state: 'ok', repeat: true, message: 'fertig' }));
    const no = () => Promise.resolve(json(409, { ...view(j, win), success: false }));
    if (j.held && j.who !== win) return no();
    if (f.hand_wer === j.who && (n === j.done || (j.open && n === j.done + 1))) { j.done = n; j.open = false; } else if (j.open || f.hand_was) return no();
    j.who = win; j.held = f.hand_was !== 'frei';
    if (f.hand_was && j.done === labels.length) { j.ok = true; s.used++; return Promise.resolve(json(200, { success: true, state: 'ok', message: 'fertig' })); }
    j.open = f.hand_was === 'weiter' || !!f.hand_offen;
    return Promise.resolve(json(200, { ...view(j, win), success: true, ...(f.hand_was ? {} : { labels }) }));
  };
  return s;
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
  p = open(store, [null], [{ state: 'neu' }]);
  p.main.click();
  await wait(100);
  eq(p.posts.length, 1, 'verloren: nicht von selbst gesendet');
  eq(p.main.disabled, true, 'verloren: kein neuer Auftrag möglich');
  const lost = p.posts[0].job;
  p = open(store, [json(200, { state: 'ok', message: 'gesendet' })], [{ state: 'neu' }]); // auch nach dem Neuladen
  await wait(60);
  eq(p.main.disabled, true, 'verloren, neu geladen: kein neuer Auftrag möglich');
  p.button('Auftrag senden').click();
  await wait(60);
  eq(p.posts[0].job, lost, 'verloren: Kennung bleibt');
  eq(p.msg.textContent, 'gesendet', 'verloren: Ergebnis');
  eq(Object.keys(store).length, 0, 'verloren: erledigt');

  // Anmeldung abgelaufen: nicht „unklar“, die Kennung bleibt
  p = open(store, [{ status: 200, body: '<html>', redirected: true }], []);
  p.main.click();
  await wait(60);
  eq(/^Deine Anmeldung ist abgelaufen/.test(p.msg.textContent), true, 'Anmeldung: ' + p.msg.textContent);
  eq(JSON.parse(Object.values(store)[0]).job, p.posts[0].job, 'Anmeldung: Kennung bleibt');
  p = open(store, [], [{ redirected: true }]);
  await wait(60);
  eq(!!p.button('Neu anmelden'), true, 'Anmeldung beim Nachfragen');
  store = {};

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

  // ── DYMO mit gespieltem Server ──
  let printed, srv;
  const out = (l) => { printed.push(l); return false; };
  const fresh = () => { store = {}; printed = []; srv = server(['a', 'b', 'c']); };

  // Band leer beim zweiten: Die Person sagt, was daraus wurde
  for (const really of [false, true]) {
    fresh();
    let empty = true;
    p = open(store, srv, [], (l) => { if (l === 'b' && empty) { if (really) out(l); return true; } return out(l); });
    p.main.click();
    await wait(80);
    eq(/^1 von 3 Etiketten gedruckt\. Band leer\. .*nachsehen.* 2 $/.test(p.msg.textContent), true, 'DYMO: Meldung ' + p.msg.textContent);
    eq(!!p.button('Rest drucken'), false, 'DYMO: unklares Etikett ohne Nachfrage');
    empty = false;
    p.button(really ? 'Gedruckt' : 'Nicht gedruckt').click();
    await wait(80);
    eq(printed.join(''), 'abc', 'DYMO: jedes Etikett einmal');
    eq(p.msg.textContent, 'fertig', 'DYMO: Ergebnis');
    eq(srv.used, 1, 'DYMO: ein Vermerk');
    eq(new Set(p.posts.map((x) => x.job)).size, 1, 'DYMO: ein Auftrag');
  }

  // DYMO Connect gar nicht da: sicher nichts gedruckt, keine Nachfrage
  fresh();
  p = open(store, srv, [], () => 'ungesendet');
  p.main.click();
  await wait(60);
  eq(!!p.button('Rest drucken'), true, 'DYMO nicht da: ' + p.msg.textContent);

  // zwei Fenster, dieselbe Auswahl: das zweite sieht zu
  fresh();
  let go;
  const slow = (l) => (l === 'b' ? new Promise((r) => { go = () => r(out(l)); }) : out(l));
  p = open(store, srv, [], slow);
  p.main.click();
  await wait(60);
  let q = open(store, srv, [], out);
  await wait(60);
  eq(/anderen Fenster gedruckt\. 1 von 3/.test(q.msg.textContent), true, 'zweites Fenster: ' + q.msg.textContent);
  eq(q.main.disabled, true, 'zweites Fenster: Drucken gesperrt');
  eq(q.msg.kids.length, 0, 'zweites Fenster: nichts zu drücken');
  go();
  await wait(120);
  eq(printed.join(''), 'abc', 'zwei Fenster: jedes Etikett einmal');
  eq(q.msg.textContent, 'Schon gesendet: fertig', 'zweites Fenster: Ergebnis');
  eq(srv.used, 1, 'zwei Fenster: ein Vermerk');

  // erstes Fenster hängt, seine Reservierung läuft ab: beide zusammen drucken trotzdem jedes Etikett einmal
  fresh();
  p = open(store, srv, [], slow);
  p.main.click();
  await wait(60);
  srv.expire();
  q = open(store, srv, [], out);
  await wait(60);
  eq(!!q.button('Gedruckt') && !q.button('Rest drucken'), true, 'Übernahme fragt: ' + q.msg.textContent);
  go(); // das erste druckt sein Etikett doch noch
  q.button('Gedruckt').click();
  await wait(150);
  eq(printed.join(''), 'abc', 'Übernahme: jedes Etikett einmal');
  eq(srv.used, 1, 'Übernahme: ein Vermerk');

  // zwei Fenster, andere Auswahl: jedes druckt sein eigenes
  fresh();
  p = open(store, srv, [], slow);
  p.main.click();
  await wait(60);
  const other = [];
  q = open(store, server(['x', 'y']), [], (l) => { other.push(l); return false; }, 'p2');
  await wait(30);
  eq(q.msg.textContent, '', 'andere Auswahl: kein fremder Auftrag');
  eq(q.main.disabled, false, 'andere Auswahl: Drucken frei');
  q.main.click();
  await wait(60);
  go();
  await wait(60);
  eq(printed.join('') + other.join(''), 'abcxy', 'andere Auswahl: beide vollständig');
  eq(Object.keys(store).length, 0, 'andere Auswahl: nichts offen');

  // Server fällt nach dem letzten Etikett aus: Vermerk nachholen, kein Etikett doppelt
  fresh();
  p = open(store, srv, [], (l) => { if (l === 'c') srv.down = true; return out(l); });
  p.main.click();
  await wait(120);
  eq(!!p.button('Vermerk nachholen'), true, 'Vermerk fehlt: ' + p.msg.textContent);
  srv.down = false;
  p.button('Vermerk nachholen').click();
  await wait(60);
  eq(printed.join('') + srv.used, 'abc1', 'Vermerk nachgeholt');
  process.exit(fails ? 1 : 0);
})();
