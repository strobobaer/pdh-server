// Prüft die Aufträge der Druckvorschau (pdh-print.js) mit gespielten Browser-Teilen: node print_orders.js <skript> <dymo_connect.gohtml>.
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
// env: Uhr (now) und closed = Fenster geschlossen, ab dann geschieht darin nichts mehr
function open(store, answers, states, dymo, part, env) {
  env = env || {};
  const now = () => (env.clock ? env.clock.now : Date.now()), never = new Promise(() => {}), live = (x) => (env.closed ? never : x);
  const main = el({ 'data-pp-print': '' }), cancel = el({ 'data-pp-cancel': '' }), msg = el(), target = el();
  target.value = 'drucker1';
  target.options = [{ value: 'drucker1', textContent: 'Dymo Lager' }];
  const bar = el();
  bar.dataset = { pp: 'label', post: '/karten/print', stand: 's1', back: '/' };
  bar.querySelector = (s) => ({ '.pp-msg': msg, '[data-pp-print]': main, '[data-pp-cancel]': cancel, '[name="printer"],[data-pp-target]': target, '[name="printer"]': target })[s] || null;
  bar.querySelectorAll = (s) => (s === 'input[type=number]' ? env.numbers || [] : [target, main, cancel]);
  Object.defineProperty(msg, 'textContent', { get() { return this.t || ''; }, set(v) { this.t = v; this.kids = []; } });
  const posts = [];
  const res = (a) => ({ ok: a.status === 200, status: a.status, redirected: !!a.redirected, headers: { get: () => 'application/json' }, text: () => Promise.resolve(a.body), json: () => Promise.resolve(JSON.parse(a.body)) });
  const W = {
    crypto: globalThis.crypto, location: { href: 'http://pdh/karten' }, history: { length: 1 }, closed: 0,
    localStorage: { getItem: (k) => (k in store ? store[k] : null), setItem: (k, v) => { store[k] = v; }, removeItem: (k) => { delete store[k]; } },
    addEventListener() {}, close() { this.closed++; }, setTimeout: (f, ms) => real(() => { if (!env.closed) f(); }, ms / 100),
    pdhDymo: {
      status: () => Promise.resolve(env.find && env.find()).then((gone) => { if (gone) throw Object.assign(new Error('nicht da'), { unsent: true }); return live(); }),
      print: (port, name, label, until) => {
        if (env.closed) return never;
        if (now() > until) return Promise.reject(Object.assign(new Error('Zusage abgelaufen'), { unsent: true, late: true }));
        return Promise.resolve(dymo && dymo(label)).then((bad) => { if (bad) throw Object.assign(new Error('Band leer.'), { unsent: bad === 'ungesendet' }); return live(); });
      },
    },
  };
  const D = { readyState: 'complete', getElementById: () => null, addEventListener() {}, querySelector: (s) => (s === '.preview' ? null : bar), createElement: () => el() };
  const fetch = (url, o) => (env.closed ? never : fetch1(url, o).then(live, (e) => (env.closed ? never : Promise.reject(e))));
  const fetch1 = (url, o) => {
    if (url === '/druck/verwerfen') return answers.drop ? answers.drop(Object.fromEntries(o.body)).then(res) : Promise.reject(new Error('Netz'));
    if (o.method === 'POST') { posts.push(Object.fromEntries(o.body)); if (answers.post) return answers.post(Object.fromEntries(o.body)).then(res); const a = answers.shift(); return a ? Promise.resolve(res(a)) : Promise.reject(new Error('Netz')); }
    if (answers.look) return answers.down ? Promise.reject(new Error('Netz')) : Promise.resolve(res({ status: 200, body: JSON.stringify(answers.look(new URL(url, 'http://pdh').searchParams)) }));
    const s = states.shift();
    if (s && s.redirected) return Promise.resolve(res({ status: 200, body: '<html>', redirected: true }));
    return s ? Promise.resolve(res({ status: 200, body: JSON.stringify(s) })) : Promise.reject(new Error('Netz'));
  };
  new Function('window', 'document', 'navigator', 'fetch', 'FormData', 'Date', src)(W, D, { userAgent: '' }, fetch, function () { return [['printer', target.value], ['part', part || 'p1'], ['copies', '1'], ['zurueck_zu', env.back || '/']]; }, { now });
  const button = (t) => msg.kids.find((k) => k.textContent === t);
  return { W, bar, main, cancel, msg, posts, button };
}
// server spielt print_hand.go: ein Auftrag je Kennung, ein Fenster, der Zähler nur aufwärts
function server(labels, clock) {
  const jobs = {};
  clock = clock || { now: Date.now() };
  const s = { used: 0, down: false, jobs, expire() { clock.now += 180000; } }, held = (j) => clock.now - j.at < 120000;
  const view = (j, win) => (j.drop ? { state: 'verworfen', message: 'verworfen' } : { state: j.ok ? 'ok' : 'bereit', message: j.ok ? 'fertig' : '', done: j.done, total: labels.length, open: j.open, stand: j.no, busy: !j.ok && held(j) && j.who !== win });
  s.look = (q) => (jobs[q.get('job')] ? view(jobs[q.get('job')], q.get('hand_fenster')) : { state: 'neu' });
  s.drop = (f) => {
    if (s.down) return Promise.reject(new Error('Netz'));
    jobs[f.job] = jobs[f.job] || { drop: true };
    return Promise.resolve(json(200, view(jobs[f.job], f.hand_fenster)));
  };
  s.post = (f) => {
    if (s.down) return Promise.reject(new Error('Netz'));
    const win = f.hand_fenster, n = 'gedruckt' in f ? Number(f.gedruckt) : -1;
    let j = jobs[f.job];
    if (!j) {
      if (f.hand_was) return Promise.resolve(json(409, { success: false, state: 'fremd', error: 'fremd' }));
      j = jobs[f.job] = { done: 0, open: false, who: win, at: clock.now, no: 0 };
      return Promise.resolve(json(200, { ...view(j, win), success: true, labels }));
    }
    if (j.drop) return Promise.resolve(json(409, { success: false, state: 'fremd', error: 'verworfen' }));
    if (j.ok) return Promise.resolve(json(200, { success: true, state: 'ok', repeat: true, message: 'fertig' }));
    const no = () => Promise.resolve(json(409, { ...view(j, win), success: false }));
    if (held(j) && j.who !== win) return no();
    const known = f.hand_stand === String(j.no) || (f.hand_was === 'weiter' && j.who === win);
    if (known && (n === j.done || (j.open && n === j.done + 1))) { j.done = n; j.open = false; } else if (j.open || f.hand_was) return no();
    j.who = win; j.no++; j.at = clock.now - (f.hand_was === 'frei' ? 120000 : 0);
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

  // Anzahl ungültig: Hinweis am Feld, gesendet wird nichts; nach der Korrektur geht es weiter
  for (const v of ['', '0']) {
    const n = el({}); n.value = v; n.min = '1'; n.max = '50'; let focus = 0; n.focus = () => { focus++; }; n.checkValidity = () => n.value !== '0';
    const hints = []; n.parentNode = { querySelector: () => hints[0] || null, appendChild: (k) => { k.remove = () => hints.pop(); hints.push(k); } };
    p = open({}, [json(200, { state: 'ok', message: 'gesendet' })], [], null, null, { numbers: [n] });
    p.main.click();
    await wait(40);
    eq(p.posts.length, 0, 'Anzahl „' + v + '“: nicht gesendet');
    eq((hints[0] || {}).textContent, 'Bitte eine ganze Zahl eingeben: 1–50', 'Anzahl „' + v + '“: Hinweis');
    eq(p.main.disabled, true, 'Anzahl „' + v + '“: Drucken gesperrt');
    const type = () => { if (n.on.input) n.on.input(); p.bar.on.input({ target: { matches: () => true } }); }, before = focus;
    type(); // weiter unten getippt, dieses Feld ist noch falsch
    eq(focus, before, 'Anzahl „' + v + '“: der Fokus springt beim Tippen nicht zurück');
    n.value = '3'; type();
    eq(p.main.disabled, false, 'Anzahl berichtigt: Drucken frei');
    n.attrs['data-pp-bad'] = ''; p.bar.on.input({ target: { matches: () => true } }); // vom Server abgelehnt: erst neu laden
    eq(p.main.disabled, true, 'Anzahl vom Server abgelehnt: gesperrt');
    delete n.attrs['data-pp-bad']; p.bar.on.input({ target: { matches: () => true } });
    eq(hints.length, 0, 'Anzahl berichtigt: Hinweis weg');
    p.main.click();
    await wait(40);
    eq(p.posts.length, 1, 'Anzahl berichtigt: gesendet');
  }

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

  // dieselbe Frage in zwei Fenstern: Die Antwort zum dritten Etikett gilt nicht für das vierte
  store = {}; printed = []; srv = server(['1', '2', '3', '4', '5']);
  let jam = { 3: true, 4: true };
  const jams = (l) => { if (jam[l]) { delete jam[l]; return true; } return out(l); }; // nicht gedruckt, aber unklar
  p = open(store, srv, [], jams);
  p.main.click();
  await wait(100);
  q = open(store, srv, [], jams);
  await wait(60);
  eq(/ 3 $/.test(p.msg.textContent) && / 3 $/.test(q.msg.textContent), true, 'gleiche Frage: ' + p.msg.textContent + '|' + q.msg.textContent);
  out('3'); // das dritte kam doch heraus
  p.button('Gedruckt').click();
  await wait(100);
  eq(/ 4 $/.test(p.msg.textContent), true, 'erstes Fenster beim vierten: ' + p.msg.textContent);
  q.button('Gedruckt').click(); // noch zum dritten
  await wait(60);
  eq(printed.join(''), '123', 'veraltete Antwort druckt nichts');
  eq(/ 4 $/.test(q.msg.textContent) && !!q.button('Nicht gedruckt'), true, 'veraltete Antwort zeigt den neuen Stand: ' + q.msg.textContent);
  q.button('Nicht gedruckt').click();
  await wait(100);
  eq(printed.join(''), '12345', 'jedes Etikett einmal');

  // DYMO Connect wird vor der Zusage gesucht; kommt der Druck zu spät, wird sie erneuert
  fresh();
  const clock = { now: 1e12 };
  srv = server(['a', 'b', 'c'], clock);
  const answered = srv.post;
  let nap = true, order = '';
  srv.post = (f) => answered(f).then((a) => { if (f.hand_was) order += 'W'; if (nap && f.hand_was === 'weiter') { nap = false; clock.now += 40000; } return a; });
  p = open(store, srv, [], (l) => { order += l; return out(l); }, 'p1', { clock, find: () => { order += 'S'; } });
  p.main.click();
  await wait(120);
  eq(printed.join(''), 'abc', 'späte Zusage: jedes Etikett einmal');
  eq(order, 'SWSWaSWbSWcW', 'erst suchen, dann Zusage, dann drucken; späte Zusage erneuert');

  // nicht angekommen: Drucker und Anzahl stehen dabei, „Verwerfen“ macht auch ein verspätetes POST wirkungslos
  fresh();
  srv.down = true;
  p = open(store, srv, [], out, 'p1', { back: '/lager' });
  p.main.click();
  await wait(20);
  srv.down = false;
  await wait(60);
  eq(/Drucker: Dymo Lager/.test(p.msg.textContent), true, 'nicht angekommen: ' + p.msg.textContent);
  q = open(store, srv, [], out, 'p1', { back: '/teile' }); // von einer anderen Seite geöffnet: derselbe offene Auftrag
  await wait(40);
  eq(!!q.button('Verwerfen'), true, 'zurueck_zu gehört nicht zur Auswahl');
  p.button('Verwerfen').click();
  await wait(40);
  eq(p.msg.textContent, 'verworfen', 'verworfen');
  eq(p.main.disabled, false, 'verworfen: Drucken frei');
  eq(Object.keys(store).length, 0, 'verworfen: nichts offen');
  await srv.post(p.posts[0]).then((a) => eq(JSON.parse(a.body).state, 'fremd', 'verspäteter Auftrag'));
  eq(printed.length, 0, 'verworfen: nichts gedruckt');
  // Kennung einer anderen Person: Grund nennen, „Drucken“ wieder frei
  fresh();
  p = open(store, Object.assign([null], { drop: () => Promise.resolve(json(200, { state: 'fremd', message: 'fremder Auftrag' })) }), [{ state: 'neu' }]);
  p.main.click();
  await wait(60);
  p.button('Verwerfen').click();
  await wait(20);
  eq(p.msg.textContent, 'fremder Auftrag', 'fremde Kennung verworfen');
  eq(p.main.disabled, false, 'fremde Kennung: Drucken frei');
  // doch angekommen: verwerfen geht nicht mehr, der Stand zählt
  fresh();
  p = open(store, [null], [{ state: 'neu' }]);
  p.main.click();
  await wait(60);
  p.button('Verwerfen').click(); // Server weg
  await wait(20);
  eq(!!p.button('Stand abfragen') && Object.keys(store).length === 1, true, 'Verwerfen ohne Antwort: Kennung bleibt');

  // dymo_connect.gohtml selbst: Frist vor dem Senden geprüft, Zeitgrenze danach gelöscht
  const code = fs.readFileSync(process.argv[3], 'utf8').split('<script>')[1].split('</script>')[0];
  const win2 = {}, calls = [], timers = new Set();
  let t2 = 1000, broken = false;
  new Function('window', 'fetch', 'setTimeout', 'clearTimeout', 'Date', code)(win2,
    (url) => { calls.push(url.split('/').pop()); return broken ? Promise.reject(new Error('weg')) : Promise.resolve({ ok: true, text: () => Promise.resolve('true') }); },
    (f, ms) => { const id = {}; timers.add(id); return id; }, (id) => timers.delete(id), { now: () => t2 });
  const D2 = win2.pdhDymo;
  await D2.print(41951, 'X', '<x/>', 2000);
  eq(calls.join(), 'StatusConnected,PrintLabel', 'gesucht, dann gedruckt');
  eq(timers.size, 0, 'keine Zeitgrenze übrig');
  t2 = 3000;
  await D2.print(41951, 'X', '<x/>', 2000).then(() => eq(1, 0, 'zu spät gedruckt'), (e) => eq(e.late && e.unsent, true, 'zu spät: nichts gesendet'));
  eq(calls.length, 2, 'zu spät: kein PrintLabel');
  broken = true;
  await D2.print(41951, 'X', '<x/>').catch((e) => eq(!!e.unsent, false, 'abgebrochen: unklar'));
  await D2.status(41951).catch((e) => eq(e.unsent, true, 'danach neu gesucht'));
  eq(timers.size, 0, 'keine Zeitgrenze übrig (Fehler)');

  await fuzz(Number(process.argv[4]) || 5000);
  process.exit(fails ? 1 : 0);
})();

// fuzz: zwei Fenster mit demselben Auftrag, zufällige Störungen (Anfrage oder Antwort verloren, Anfrage verspätet, Band leer,
// Ausgang unklar, PC schläft, Reservierung abgelaufen, Seite neu geladen) und eine Person, die auf jede Frage antwortet – nach
// dem, was sie beim Lesen am Drucker sah, manchmal erst viel später. Kein Etikett darf doppelt oder gar nicht erscheinen.
async function fuzz(runs) {
  const sum = { fertig: 0, offen: 0, doppelt: 0, fehlt: 0, vermerk: 0, fragen: 0, veraltet: 0 };
  let next = 0;
  const worker = async () => { while (next < runs) await one(++next, sum); };
  await Promise.all(Array.from({ length: 250 }, worker));
  console.log(runs + ' Abläufe: ' + JSON.stringify(sum));
  eq(sum.doppelt + sum.fehlt + sum.vermerk, 0, 'Zufallslauf: doppelt, fehlend oder falsch vermerkt');
  eq(sum.fertig > runs * 0.9 && sum.fragen > runs && sum.veraltet > runs / 50, true, 'Zufallslauf prüft genug');
}

async function one(seed, sum) {
  let x = seed * 2654435761 >>> 0;
  const rnd = () => { x ^= x << 13; x >>>= 0; x ^= x >>> 17; x ^= x << 5; x >>>= 0; return x / 4294967296; };
  const labels = ['1', '2', '3', '4', '5'].slice(0, 2 + Math.floor(rnd() * 4)), clock = { now: 1e12 }, store = {}, count = {};
  const srv = server(labels, clock), hand = srv.post;
  let calm = false;
  srv.post = (f) => {
    const r = calm ? 1 : rnd();
    if (r < 0.06) return Promise.reject(new Error('Anfrage verloren'));
    if (r < 0.12) { real(() => hand(f), rnd() * 60); return Promise.reject(new Error('Anfrage verspätet')); }
    if (r < 0.2) return hand(f).then(() => { throw new Error('Antwort verloren'); });
    return hand(f).then(async (a) => {
      if (a.status === 409 && f.hand_stand && !f.hand_was) sum.veraltet++;
      if (r < 0.26) await wait(rnd() * 10);
      if (!calm && rnd() < 0.05) clock.now += 40000; // geschlafen, bevor gedruckt wird
      return a;
    });
  };
  const print = async (l) => {
    const r = calm ? 1 : rnd();
    if (r < 0.08) return 'ungesendet';
    if (r < 0.18) return true; // unklar, nichts gedruckt
    count[l] = (count[l] || 0) + 1;
    if (rnd() < 0.3) await wait(rnd() * 15);
    return r < 0.28; // unklar, aber gedruckt
  };
  const wins = [];
  const start = (i) => {
    if (wins[i]) wins[i].env.closed = true;
    const env = { clock, find: () => !calm && rnd() < 0.03 };
    wins[i] = { env, page: open(store, srv, [], print, 'p1', env), asked: null, due: 0, act: null };
  };
  start(0);
  wins[0].page.main.click();
  await wait(rnd() * 30);
  start(1);
  const done = () => Object.values(srv.jobs).some((j) => j.ok);
  for (let t = 0; t < 400 && !done(); t++) {
    await wait(3);
    if (t > 150) calm = true;
    if (!calm && rnd() < 0.02) srv.expire();
    if (!calm && rnd() < 0.01) start(rnd() < 0.5 ? 0 : 1);
    if (calm && t % 60 === 59) { srv.expire(); start(1); }
    for (const w of wins) {
      const m = w.page.msg, key = m.kids.length ? m.kids : null;
      if (key !== w.asked) { // neue Frage: jetzt lesen und nachsehen, antworten später
        w.asked = key;
        if (!key) continue;
        sum.fragen++;
        const no = (/: (\d+) $/.exec(m.textContent) || [])[1], b = (s) => w.page.button(s);
        w.act = b('Gedruckt') ? (count[no] ? b('Gedruckt') : b('Nicht gedruckt')) : b('Rest drucken') || b('Vermerk nachholen') || b('Auftrag senden') || b('Stand abfragen');
        w.due = t + Math.floor(rnd() * (rnd() < 0.3 ? 60 : 6));
      } else if (key && w.act && t >= w.due) {
        const act = w.act;
        w.act = null;
        act.click();
        w.asked = key;
      }
    }
  }
  wins.forEach((w) => { w.env.closed = true; });
  const bad = labels.filter((l) => count[l] > 1).length, gone = labels.filter((l) => !count[l]).length;
  if (bad) { sum.doppelt++; if (sum.doppelt < 4) console.error('doppelt bei ' + seed + ': ' + JSON.stringify(count)); }
  if (!done()) { sum.offen++; return; }
  sum.fertig++;
  if (gone) sum.fehlt++;
  if (srv.used !== 1) sum.vermerk++;
}
