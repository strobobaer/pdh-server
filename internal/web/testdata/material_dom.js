// Verhalten von pdh-material.js gegen die Attrappe des DOM (TestMaterialScriptBehaviour).
// Aufruf: node material_dom.js <pdh-material.js> <fixtures.json> <pdh-reservation.js>. Das HTML stammt aus
// den echten Vorlagen.
'use strict';
const fs = require('fs');
const script = fs.readFileSync(process.argv[2], 'utf8');
const dom = require('./script_dom.js'), tick = dom.tick;
const fx = JSON.parse(fs.readFileSync(process.argv[3], 'utf8'));
const resScript = fs.readFileSync(process.argv[4], 'utf8');

// ── Seite laden: Zeitgeber laufen nur mit p.wait(), jede Anfrage wartet auf answer() ──
function load(page, wizard) {
  const p = { calls: [], timers: [], status: [], returned: [], done: [], now: 1e6 }, { body, document } = dom.open(page);
  p.body = body;
  document.readyState = 'complete';
  document.addEventListener = (t, f) => body.addEventListener(t, f);
  document.querySelectorAll = s => body.querySelectorAll(s);
  const window = { setGlobalStatus: (k, m) => p.status.push(k + ': ' + m), pdhReturnReservation: (...a) => p.returned.push(a) };
  const setTimeout = (f, ms) => { const x = { f, ms }; p.timers.push(x); return x; };
  const clearTimeout = x => { p.timers = p.timers.filter(y => y !== x); };
  p.wait = ms => { p.now += ms; const due = p.timers.filter(x => x.ms <= ms); p.timers = p.timers.filter(x => x.ms > ms); due.forEach(x => x.f()); return tick(); };
  // server: wie window.fetch; via merkt, über welche Funktion die Anfrage ging
  const server = via => (url, opt) => new Promise((ok, no) => {
    p.calls.push({ once: opt && opt.headers && opt.headers['X-PDH-Once'], via: via || (opt && opt.headers && opt.headers.Authorization) || 'seite', signal: opt && opt.signal, url: decodeURIComponent(url), method: (opt && opt.method) || 'GET', body: opt && opt.body ? JSON.parse(opt.body) : null, net: () => { no(new Error('net')); return tick(); },
      answer: (status, b) => { const text = typeof b === 'string' ? b : JSON.stringify(b); ok({ ok: status < 400, status, url, headers: { get: () => (typeof b === 'string' ? 'text/plain' : 'application/json') }, text: async () => text, json: async () => JSON.parse(text) }); return tick(); } });
  });
  window.fetch = server(wizard ? '' : 'seite');
  new Function('window', 'document', 'setTimeout', 'clearTimeout', 'Date', script)(window, document, setTimeout, clearTimeout, { now: () => p.now });
  // Assistent: das Skript der echten Vorlage, mit allem, was es von der Seite braucht
  if (wizard) new Function('window', 'document', 'setTimeout', 'fetch', 'pdhMaterial', 'cwClose', 'location', wizard)(window, document, setTimeout, window.fetch, window.pdhMaterial, () => window.cwClose(), { reload() {} });
  // Tasten der Teileseite (pdh-reservation.js): Rückfragen sind beantwortet, Meldungen gemerkt
  p.said = []; p.reloads = 0;
  p.res = new Function('window', 'pdhT', 'prompt', 'confirm', 'alert', 'location', 'fetch', 'pdhConfirm', resScript + '; return { back: pdhReturnReservation, used: pdhConsumeReservation };')(
    window, s => s, (q, v) => v, () => true, m => p.said.push(m), { reload() { p.reloads++; } }, window.fetch, () => Promise.resolve(true));
  p.window = window;
  p.last = () => p.calls[p.calls.length - 1];
  p.at = n => body.querySelector('[data-mat="' + n + '"]');
  p.open = (type, id) => window.pdhMaterial(body, { type, id, fetch: server('assistent'), onDone: ok => p.done.push(type + ':' + id + ' ' + ok) });
  p.type = v => { p.at('q').value = v; p.at('q').fire('input'); };
  p.id = id => document.getElementById(id);
  p.key = (k, el, more) => { let stopped = false; const e = (el || p.at('q')).fire('keydown', { key: k, ...more, stopPropagation() { stopped = true; } }); return (e.prevented ? 'verhindert ' : '') + (stopped ? 'gestoppt' : ''); };
  p.scan = v => { p.type(v); p.key('Enter'); return tick(); };
  p.hits = () => p.at('hits').hidden ? [] : p.at('hits').children;
  p.locs = () => p.at('loc').children.map(o => (o.value || '-') + '=' + o.textContent);
  p.msg = () => p.at('msg').textContent;
  p.posts = () => p.calls.filter(c => c.method === 'POST');
  return p;
}
const part = (id, number, name, locs, loc) => Object.assign({ id, number, name, unit: 'Stk', locs: locs.map(l => ({ id: l[0], path: l[1], qty: l[2] })) }, loc ? { loc } : {});
const ONE = part('p1', '4711', 'Lager 6204', [['n1', 'Halle › Fach 1', 10]]);
const TWO = part('p2', '4712', 'Riemen', [['n1', 'Halle › Fach 1', 2.5], ['n2', 'Halle › Fach 2', 1]]);
const data = (...list) => ({ success: true, data: list });
const no = error => ({ success: false, error });

const fails = [];
let name = '';
const eq = (what, got, want) => { if (String(got) !== String(want)) fails.push(name + ', ' + what + ': ' + got + ' – erwartet: ' + want); };
const has = (what, got, want) => { if (!String(got).includes(want)) fails.push(name + ', ' + what + ': ' + got + ' – ohne: ' + want); };

const cases = {
  'Suche erst ab zwei Zeichen und entprellt': async () => {
    const p = load(fx.pick); p.open('fault', 'f1');
    p.type('4'); await p.wait(1000); eq('ein Zeichen', p.calls.length, 0);
    p.type('47'); p.type('471'); await p.wait(50); eq('noch nicht', p.calls.length, 0);
    await p.wait(1000); eq('eine Anfrage', p.calls.map(c => c.via + ' ' + c.url), 'assistent /api/v1/material/fault/f1?q=471');
    await p.last().answer(200, data(ONE, TWO));
    eq('Treffer', p.hits().length, 2); has('Treffer', p.hits()[0].textContent, 'Lager 6204'); has('Ort', p.hits()[0].textContent, 'Halle › Fach 1'); has('mehrere Orte', p.hits()[1].textContent, '2 Lagerorte');
    eq('offen', p.at('q').getAttribute('aria-expanded'), 'true');
    p.type('4'); eq('wieder zu', p.hits().length, 0); eq('zu', p.at('q').getAttribute('aria-expanded'), 'false');
  },
  'veraltete Antwort zählt nicht': async () => {
    const p = load(fx.pick); p.open('fault', 'f1');
    p.type('rie'); await p.wait(1000); const old = p.last();
    p.type('lag'); await p.wait(1000); const neu = p.last();
    await neu.answer(200, data(ONE)); await old.answer(200, data(TWO));
    eq('nur die neue', p.hits().map(h => h.textContent).join('|').includes('Riemen'), false); eq('Treffer', p.hits().length, 1);
    // Antwort kommt erst, wenn schon weiter getippt wird
    p.type('rie'); await p.wait(1000); p.type('riem'); await p.last().answer(200, data(TWO)); eq('während des Tippens', p.hits().length, 0);
  },
  'ein Ort ist vorgewählt, mehrere zur Wahl': async () => {
    const p = load(fx.pick); p.open('ticket', 't1');
    eq('ohne Teil', p.at('loc').disabled, true);
    p.type('lager'); await p.wait(1000); await p.last().answer(200, data(ONE)); p.hits()[0].click();
    eq('Ort', p.at('loc').value, 'n1'); has('mit Menge', p.locs(), 'n1=Halle › Fach 1 (10 Stk)'); has('gewählt', p.at('sel').textContent, 'Lager 6204');
    eq('Suche leer', p.at('q').value, ''); eq('Liste zu', p.hits().length, 0); eq('Fokus', p.body.activeElement === p.at('qty'), true);
    p.type('riemen'); eq('neue Suche leert die Wahl', p.at('sel').hidden, true); eq('Ort gesperrt', p.at('loc').disabled, true);
    await p.wait(1000); await p.last().answer(200, data(TWO)); p.hits()[0].click();
    eq('keiner vorgewählt', p.at('loc').value, ''); has('Menge je Ort', p.locs(), 'n1=Halle › Fach 1 (2,5 Stk)'); has('Menge je Ort', p.locs(), 'n2=Halle › Fach 2 (1 Stk)');
    eq('Fokus', p.body.activeElement === p.at('loc'), true);
    p.at('go').click(); await tick(); eq('ohne Ort nichts gesendet', p.posts().length, 0); has('Meldung', p.msg(), 'Lagerort');
  },
  'Scan: Enter sucht sofort, genau ein Treffer ist gewählt': async () => {
    const p = load(fx.pick); p.open('fault', 'f1');
    await p.scan('4006381333931'); eq('sofort', p.calls.map(c => c.url), '/api/v1/material/fault/f1?code=4006381333931');
    await p.last().answer(200, data(ONE)); has('gewählt', p.at('sel').textContent, '4711'); eq('Ort', p.at('loc').value, 'n1');
    await p.wait(1000); eq('keine zweite Suche', p.calls.length, 1);
    await p.scan('471'); await p.last().answer(200, data(ONE, TWO)); eq('mehrere: Liste', p.hits().length, 2); eq('keiner gewählt', p.at('sel').hidden, true);
    await p.scan('4712'); await p.last().answer(200, data(part('p3', '47120', 'Kette', [['n1', 'Fach', 1]]), TWO)); has('genaue Nummer', p.at('sel').textContent, 'Riemen');
    p.type(''); p.key('Enter'); await tick(); eq('leeres Enter', p.calls.length, 3);
  },
  'Etikett mit Lagerort': async () => {
    const p = load(fx.pick), PID = 'aaaaaaaa-0000-7000-8000-000000000001', L2 = 'aaaaaaaa-0000-7000-8000-0000000000b2';
    const locs = [['n1', 'Fach 1', 9], [L2, 'Fach 2', 1]], label = 'https://pdh.example/inventory/' + PID + '/booking?loc=' + L2;
    p.open('fault', 'f1');
    await p.scan(label); await p.last().answer(200, data(part(PID, 'A', 'Teil', locs, L2))); eq('Ort vom Etikett', p.at('loc').value, L2); eq('ohne Meldung', p.msg(), '');
    // der Ort steht nicht zur Wahl: nie still ein anderer, auch nicht der einzige
    await p.scan(label); await p.last().answer(200, data(part(PID, 'A', 'Teil', [['n1', 'Fach 1', 9]])));
    eq('keiner vorgewählt', p.at('loc').value, ''); eq('Meldung', p.msg(), 'An diesem Lagerort kannst du für diesen Vorgang nichts nehmen.'); has('erlaubte Orte', p.locs(), 'n1=Fach 1 (9 Stk)');
    eq('bedienbar', p.at('loc').disabled, false);
    // Etikett ohne Ort: wie eine Suche
    await p.scan('/inventory/' + PID); await p.last().answer(200, data(part(PID, 'A', 'Teil', [['n1', 'Fach 1', 9]]))); eq('einziger Ort', p.at('loc').value, 'n1'); eq('ohne Meldung', p.msg(), '');
  },
  'kein Treffer, abgelehnte Suche, kein Netz': async () => {
    const p = load(fx.pick); p.open('fault', 'f1');
    await p.scan('xyz'); await p.last().answer(200, data()); eq('Text', p.msg(), 'Kein Teil mit Bestand gefunden, das du hier nehmen darfst.'); eq('Text bleibt zum Ändern', p.at('q').value, 'xyz');
    p.type('xy'); eq('Meldung weg', p.msg(), ''); await p.wait(1000);
    await p.last().answer(409, no('Der Vorgang ist schon erledigt. Zum Nachtragen von Material bitte wieder öffnen.')); eq('Servertext', p.msg(), 'Der Vorgang ist schon erledigt. Zum Nachtragen von Material bitte wieder öffnen.');
    p.type('xyz'); await p.wait(1000); await p.last().net(); eq('kein Netz', p.msg(), 'Die Suche ist fehlgeschlagen.');
  },
  'reservieren': async () => {
    const p = load(fx.pick); p.open('maintenance', 'm1');
    p.at('go').click(); await tick(); eq('ohne Teil', p.posts().length, 0); has('Meldung', p.msg(), 'Ersatzteil');
    await p.scan('4711'); await p.last().answer(200, data(ONE));
    await p.wait(400); p.at('qty').value = '2,5'; p.at('go').click(); p.at('go').click(); p.key('Enter', p.at('qty')); await tick();
    eq('Doppelklick reserviert einmal', p.posts().length, 1); eq('Weg', p.last().via + ' ' + p.last().url, 'assistent /api/v1/maintenance/tasks/m1/pending-parts');
    eq('gesendet', JSON.stringify(p.last().body), '{"part_id":"p1","storage_node_id":"n1","qty":2.5}'); eq('Knopf gesperrt', p.at('go').disabled, true);
    // abgelehnt: Servertext, Eingaben bleiben
    await p.last().answer(403, no('Aus diesem Lagerort darfst du für diesen Vorgang kein Material nehmen.'));
    eq('Servertext', p.msg(), 'Aus diesem Lagerort darfst du für diesen Vorgang kein Material nehmen.'); eq('Menge bleibt', p.at('qty').value, '2,5'); eq('Ort bleibt', p.at('loc').value, 'n1'); has('Teil bleibt', p.at('sel').textContent, 'Lager'); eq('nicht fertig', p.done, '');
    p.at('qty').value = '0.25'; p.key('Enter', p.at('qty')); await tick(); eq('Punkt, Enter', p.last().body.qty, 0.25);
    await p.last().answer(400, no('nicht genug Bestand am Lagerplatz (vorhanden: 0.1)')); eq('beginnt groß', p.msg(), 'Nicht genug Bestand am Lagerplatz (vorhanden: 0.1)');
    p.at('go').click(); await tick(); await p.last().answer(503, 'Wartung läuft, bitte später.'); eq('Klartext', p.msg(), 'Wartung läuft, bitte später.');
    p.at('go').click(); await tick(); await p.last().answer(201, { success: true, data: { id: 'x' } });
    eq('fertig', p.done, 'maintenance:m1 true'); eq('leer für das nächste Teil', p.at('sel').hidden + ' ' + p.at('qty').value, 'true 1'); has('Meldung', p.msg(), 'Reserviert'); eq('Fokus', p.body.activeElement === p.at('q'), true);
  },
  'ungültige Mengen': async () => {
    const p = load(fx.pick); p.open('fault', 'f1');
    await p.scan('4711'); await p.last().answer(200, data(ONE));
    for (const v of ['', '0', '-1', 'abc', '1,2,3', '1e3', '4006381333931', '0,0001']) { p.at('qty').value = v; p.at('go').click(); await tick(); eq('„' + v + '“', p.posts().length, 0); has('„' + v + '“', p.msg(), 'gültige Menge'); p.at('msg').textContent = ''; }
  },
  'keine Antwort auf das Reservieren': async () => {
    const p = load(fx.pick); p.open('fault', 'f1');
    await p.scan('4711'); await p.last().answer(200, data(ONE));
    p.at('go').click(); await tick(); await p.last().net(); has('offen', p.msg(), 'offen, ob'); eq('Liste neu laden', p.done, 'fault:f1 false'); has('Teil bleibt', p.at('sel').textContent, 'Lager');
    p.at('go').click(); await tick(); await p.wait(60000); has('Zeitlimit', p.msg(), 'offen, ob'); eq('wieder frei', p.at('go').disabled, false);
  },
  'erneuter Klick nach dem Zeitlimit bucht nicht doppelt': async () => {
    const p = load(fx.pick), go = async () => { p.at('go').click(); await tick(); return p.last(); }, find = async () => { await p.scan('4712'); await p.last().answer(200, data(TWO)); p.at('loc').value = 'n1'; };
    p.open('fault', 'f1'); await find();
    const a = await go(); eq('Kennung', /^[0-9a-f]{32}$/.test(a.once), true); await p.wait(60000);
    const b = await go(); eq('unverändert: dieselbe', b.once, a.once); await b.net();
    const c = await go(); eq('kein Netz: dieselbe', c.once, a.once); await c.answer(502, '<html>Bad Gateway');
    p.at('qty').value = '2'; const d = await go(); eq('andere Menge: neue', d.once !== a.once, true); await p.wait(60000);
    p.at('loc').value = 'n2'; const e = await go(); eq('anderer Ort: neue', e.once !== d.once, true); await p.wait(60000);
    const f = await go(); eq('wieder dieselbe', f.once, e.once); await f.answer(400, no('nicht genug Bestand'));
    const g = await go(); eq('nach einer Antwort: neue', g.once !== f.once, true); await g.answer(201, { success: true, data: { id: 'x' } }); eq('fertig', p.done.pop(), 'fault:f1 true');
    await find(); p.at('qty').value = '2'; const h = await go(); eq('zweite gewollte Buchung: neue', h.once !== g.once, true); await p.wait(60000);
    p.open('ticket', 't1'); await find(); p.at('qty').value = '2'; eq('anderer Vorgang: neue', (await go()).once !== h.once, true);
  },
  'Tasten der Teileseite: verständliche Meldungen': async () => {
    const out = 'Fehler: Die Anmeldung ist abgelaufen. Bitte neu anmelden bzw. den Assistenten neu öffnen.';
    for (const [st, body, want] of [[401, no('ungültiger token'), out], [200, '<!doctype html><title>Anmelden</title>', out], [403, no('Keine Berechtigung.'), 'Fehler: Keine Berechtigung.'],
      [502, '<html><h1>Bad Gateway</h1>', 'Fehler: Nicht ausgeführt (Fehler 502)'], [500, no('ERROR: kaputt (SQLSTATE XX000)'), 'Fehler: Nicht ausgeführt (Fehler 500)'], [503, 'Wartung läuft, bitte später.', 'Fehler: Wartung läuft, bitte später.']]) {
      for (const what of ['back', 'used']) {
        const p = load(fx.pick), n = p.calls.length; p.res[what]('infrastructure', 'i1', 'x1', 2); await tick(); eq(what + ' gesendet', p.calls.length, n + 1);
        await p.last().answer(st, body); eq(what + ' ' + st, p.said, want); eq(what + ' ohne Neuladen', p.reloads, 0);
      }
    }
    const p = load(fx.pick); p.res.used('infrastructure', 'i1', 'x1'); await tick(); eq('Weg', p.last().url, '/reservations/infrastructure/i1/x1/consume'); await p.last().answer(200, { success: true }); eq('geklappt', p.said + '|' + p.reloads, '|1');
    p.res.back('fault', 'f1', 'x1', 2); await tick(); eq('Menge', p.last().url + ' ' + p.last().body.qty, '/reservations/fault/f1/x1/return 2'); await p.last().answer(200, { success: true, returned: 2 }); eq('geklappt', p.reloads, 2);
  },
  'fremder Text bleibt Text': async () => {
    const p = load(fx.pick), evil = '<img src=x onerror=alert(1)>'; p.open('fault', 'f1');
    p.type('img'); await p.wait(1000); await p.last().answer(200, data(part('p1', evil, evil + '$&', [['n1', evil, 1]])));
    p.hits()[0].click(); has('Name', p.at('sel').textContent, evil + '$&'); has('Ort', p.locs(), evil); eq('kein Bild', p.body.querySelectorAll('img').length, 0);
    p.at('go').click(); await tick(); await p.last().answer(400, no(evil)); eq('Meldung', p.msg(), evil); eq('kein Bild', p.body.querySelectorAll('img').length, 0);
  },
  'anderer Vorgang leert die Auswahl': async () => {
    const p = load(fx.pick); p.open('fault', 'f1');
    await p.scan('4711'); await p.last().answer(200, data(ONE)); p.at('qty').value = '7'; p.at('go').click(); await tick(); const post = p.last();
    p.open('ticket', 't2');
    eq('leer', [p.at('sel').hidden, p.at('qty').value, p.at('loc').value, p.at('loc').disabled, p.msg(), p.at('go').disabled], 'true,1,,true,,false');
    await post.answer(400, no('alt')); eq('Antwort des vorigen', p.msg(), '');
    await p.scan('4712'); eq('einmal, neuer Vorgang', p.calls.slice(2).map(c => c.url), '/api/v1/material/ticket/t2?code=4712');
    const late = p.last(); p.open('task', 'k3'); await late.answer(200, data(ONE)); eq('verspätete Suche', p.at('sel').hidden, true);
  },
  'Tastatur': async () => {
    const p = load(fx.pick); p.open('fault', 'f1');
    eq('Esc ohne Liste geht weiter', p.key('Escape'), '');
    p.type('47'); await p.wait(1000); await p.last().answer(200, data(ONE, TWO));
    p.key('ArrowDown'); p.key('ArrowDown'); eq('zweiter', p.hits().map(h => h.getAttribute('aria-selected')), 'false,true'); eq('angesagt', p.at('q').getAttribute('aria-activedescendant'), p.hits()[1].id);
    p.key('ArrowDown'); eq('von vorn', p.hits()[0].getAttribute('aria-selected'), 'true'); p.key('ArrowUp'); eq('zurück', p.hits()[1].getAttribute('aria-selected'), 'true');
    eq('Esc schließt nur die Liste', p.key('Escape'), 'verhindert gestoppt'); eq('zu', p.hits().length, 0); eq('danach weiter', p.key('Escape'), '');
    p.key('ArrowDown'); eq('wieder auf', p.hits().length, 2); p.key('ArrowDown'); p.key('ArrowDown'); p.key('Enter'); has('Enter wählt', p.at('sel').textContent, 'Riemen'); eq('ohne neue Suche', p.calls.length, 1);
    p.type('47'); await p.wait(1000); eq('Esc bricht die Suche ab', p.key('Escape'), 'verhindert gestoppt'); await p.last().answer(200, data(ONE)); eq('nichts', p.hits().length, 0);
  },

  'Scanner mit zwei Enter, gehaltenes Enter': async () => {
    const p = load(fx.pick); p.open('fault', 'f1');
    await p.scan('4711'); await p.last().answer(200, data(ONE)); eq('Fokus in der Menge', p.body.activeElement === p.at('qty'), true);
    eq('zweites Enter', p.key('Enter', p.at('qty')), 'verhindert '); await p.wait(399); p.key('Enter', p.at('qty')); await tick(); eq('nichts reserviert', p.posts().length, 0); eq('ohne Meldung', p.msg(), '');
    await p.wait(1); for (let i = 0; i < 3; i++) p.key('Enter', p.at('qty'), { repeat: true }); await tick(); eq('gehalten', p.posts().length, 0);
    p.key('Enter', p.at('qty')); await tick(); eq('bewusst', p.posts().length, 1);
    const q = load(fx.pick); q.open('fault', 'f1'); q.type('4711'); for (let i = 0; i < 5; i++) eq('Suche gehalten', q.key('Enter', null, { repeat: i > 0 }), 'verhindert '); await tick(); eq('eine Suche', q.calls.length, 1);
  },
  'abgelaufene Anmeldung': async () => {
    const want = 'Die Anmeldung ist abgelaufen. Bitte neu anmelden bzw. den Assistenten neu öffnen.';
    for (const [st, body] of [[401, no('ungültiger token')], [401, ''], [200, '<!doctype html><title>Leitstand</title>']]) {
      const p = load(fx.pick); p.open('fault', 'f1'); await p.scan('4711'); await p.last().answer(st, body); eq('Suche ' + st, p.msg(), want);
      await p.scan('4711'); await p.last().answer(200, data(ONE)); p.at('go').click(); await tick(); await p.last().answer(st, body); eq('Reservieren ' + st, p.msg(), want); eq('nicht offen', p.done, ''); eq('wieder frei', p.at('go').disabled, false);
    }
    const p = load(fx.pick); p.open('fault', 'f1'); await p.scan('4711'); await p.last().answer(403, '<html><h1>Forbidden</h1>'); eq('HTML davor', p.msg(), 'Nicht ausgeführt (Fehler 403)');
  },
  'Innenleben der Datenbank erscheint nie': async () => {
    const sql = 'ERROR: relation "x" does not exist (SQLSTATE 42P01)';
    for (const [st, text] of [[500, no(sql)], [500, no('belegt')], [500, sql], [400, no(sql)], [409, no('Buchen fehlgeschlagen: ' + sql)], [400, no('FEHLER: Spalte fehlt')]]) {
      const want = 'Nicht ausgeführt (Fehler ' + st + ')', p = load(fx.pick); p.open('fault', 'f1'); await p.scan('4711'); await p.last().answer(200, data(ONE)); p.at('go').click(); await tick(); await p.last().answer(st, text);
      eq('reservieren ' + st, p.msg(), st === 500 && typeof text === 'string' ? 'Keine Antwort vom Server. Es ist offen, ob reserviert wurde – bitte die Liste der reservierten Teile ansehen.' : want);
      const c = load(fx.card), list = c.body.querySelector('[data-material]'); await c.last().answer(200, data({ id: 'x1', part_name: 'Lager', part_number: '1', qty: 1, reserved: true }));
      list.querySelectorAll('button')[1].click(); await tick(); await c.last().answer(st, text); eq('entfernen ' + st, /SQLSTATE|relation|Spalte|belegt/.test(list.textContent), false); if (typeof text !== 'string') has('entfernen ' + st, list.textContent, want);
    }
    const p = load(fx.pick); p.open('fault', 'f1'); await p.scan('1234'); await p.last().answer(503, no('Wartung läuft.')); eq('Wartung', p.msg(), 'Wartung läuft.');
  },
  'schließen leert alles': async () => {
    const p = load(fx.pick), left = () => [p.at('q').value, p.hits().length, p.at('hits').textContent, p.at('sel').hidden, p.at('sel').textContent, p.locs(), p.at('loc').disabled, p.at('qty').value, p.msg()].join('|'), empty = '|0||true||-=Zuerst ein Teil wählen|true|1|';
    p.window.pdhMaterial(p.body, null); eq('nie geöffnet: nichts zu tun', p.calls.length, 0);
    p.open('fault', 'f1'); await p.scan('4712'); await p.last().answer(200, data(TWO)); p.at('qty').value = '7'; p.at('go').click(); has('Meldung', p.msg(), 'Lagerort');
    p.window.pdhMaterial(p.body, null); eq('Teil', left(), empty);
    p.open('fault', 'f1'); p.type('rie'); await p.wait(1000); const late = p.last(); p.window.pdhMaterial(p.body, null); eq('abgebrochen', late.signal.aborted, true); await late.answer(200, data(ONE, TWO)); eq('laufende Suche', left(), empty);
    p.open('fault', 'f1'); p.type('rie'); const n = p.calls.length; p.window.pdhMaterial(p.body, null); await p.wait(1000); eq('wartende Suche', p.calls.length, n); eq('leer', left(), empty);
    p.at('go').click(); p.type('abc'); p.key('Enter'); await p.wait(1000); eq('geschlossen passiert nichts', p.calls.length, n);
  },
  'Assistent: nächste Person sieht nichts vom Vorigen': async () => {
    const p = load(fx.wizard, fx.wizardJS), info = more => ({ success: true, data: Object.assign({ Label: 'Störung', Title: 'Presse', suggest_start: '', parts_url: '/api/v1/faults/f1/pending-parts', can_reserve: true, can_remove: true, can_finish: true, people: [], departments: [], default_departments: [], suggested: [], checklist: [] }, more) });
    const begin = async (who, tok) => { p.window.pdhComplete('fault', 'f1', null, { token: tok, who }); await tick(); await p.last().answer(200, info()); };
    await begin('Mia', 'T1'); eq('mit Token', p.last().via, 'Bearer T1');
    await p.last().answer(200, data({ id: 'x1', part_name: 'Geheimlager', part_number: '99', qty: 2 })); has('Liste', p.id('cw-parts').textContent, 'Geheimlager');
    await p.scan('4712'); await p.last().answer(200, data(TWO)); has('Teil', p.at('sel').textContent, 'Riemen');
    p.type('lag'); await p.wait(1000); const late = p.last(); p.window.cwClose(); await late.answer(200, data(ONE));
    eq('geschlossen', [p.at('q').value, p.at('hits').textContent, p.at('sel').textContent, p.locs(), p.id('cw-parts').textContent].join('|'), '|||-=Zuerst ein Teil wählen|');
    await begin('Tom', 'T2'); eq('neues Token', p.last().via, 'Bearer T2'); await p.last().answer(200, data()); has('leer', p.id('cw-parts').textContent, 'Noch kein Material reserviert');
    await p.scan('4711'); eq('Suche mit neuem Token', p.last().via, 'Bearer T2'); await p.last().answer(200, data(ONE));
    p.window.pdhComplete('fault', 'f2', null, { token: 'T3' }); eq('gleich der nächste', [p.at('sel').textContent, p.locs()].join('|'), '|-=Zuerst ein Teil wählen');
    await tick(); await p.last().answer(200, '<html>'); has('abgelaufen', p.id('cw-msg').textContent, 'Die Anmeldung ist abgelaufen');
  },
  'Assistent: reservierte Teile nicht ladbar': async () => {
    const p = load(fx.wizard, fx.wizardJS), list = () => p.id('cw-parts').textContent;
    p.window.pdhComplete('fault', 'f1', null, {}); await tick();
    await p.last().answer(200, { success: true, data: { Label: 'Störung', Title: 'Presse', parts_url: '/api/v1/faults/f1/pending-parts', can_reserve: true, can_remove: true, can_finish: true, people: [], departments: [], default_departments: [], suggested: [], checklist: [] } });
    for (const [st, b, want] of [[500, no('ERROR: x'), 'Die reservierten Teile konnten nicht geladen werden.'], [401, no('ungültiger token'), 'Die Anmeldung ist abgelaufen']]) {
      await p.last().answer(st, b); has('Fehler ' + st, list(), want); eq('nicht „noch kein“', list().includes('Noch kein Material'), false); eq('kein Innenleben', list().includes('ERROR'), false);
      p.window.cwGo(1); eq('kein falscher Rat', p.id('cw-msg').textContent.includes('„Kein Material verwendet“ ankreuzen'), false); has('Grund', p.id('cw-msg').textContent, want);
      p.window.cwReloadParts(); await tick();
    }
    await p.last().answer(200, data({ id: 'x1', part_name: 'Lager', part_number: '1', qty: 1 })); has('wieder da', list(), 'Lager'); eq('alte Fehlermeldung weg', p.id('cw-msg').textContent, '');
    p.window.cwDelPart('x1'); await tick(); await p.last().answer(404, no('Diese Reservierung gibt es nicht mehr.')); has('Meldung', p.id('cw-msg').textContent, 'Diese Reservierung gibt es nicht mehr.');
    eq('Liste neu', p.last().method + ' ' + p.last().url, 'GET /api/v1/faults/f1/pending-parts'); await p.last().answer(200, data()); has('leer', list(), 'Noch kein Material'); has('Meldung bleibt', p.id('cw-msg').textContent, 'gibt es nicht mehr');
  },

  // ── Karte auf der Detailseite ──
  'Karte: offen': async () => {
    const p = load(fx.card);
    eq('lädt', p.calls.map(c => c.via + ' ' + c.url), 'seite /api/v1/faults/f1/pending-parts');
    await p.last().answer(200, data({ id: 'x1', part_name: '<b>Lager</b>', part_number: '4711', qty: 2.5, storage_name: 'Fach 1', reserved: true }));
    const list = () => p.body.querySelector('[data-material]'), btns = () => list().querySelectorAll('button');
    has('Zeile', list().textContent, '<b>Lager</b> (4711)'); has('Menge', list().textContent, '2,5 Stk · Fach 1'); eq('Knöpfe', btns().length, 2);
    btns()[0].click(); eq('Zurückbuchen', p.returned[0].slice(0, 4), 'fault,f1,x1,2.5');
    btns()[1].click(); btns()[1].click(); await tick(); eq('einmal entfernen', p.calls.slice(1).map(c => c.method + ' ' + c.url), 'DELETE /api/v1/faults/f1/pending-parts/x1');
    await p.last().answer(409, no('Am Lagerort läuft eine Inventur.')); has('Servertext', list().textContent, 'Am Lagerort läuft eine Inventur.'); eq('Zeile bleibt', btns().length, 2);
    btns()[1].click(); await tick(); await p.last().answer(200, { success: true }); await p.last().answer(200, data()); has('leer', list().textContent, 'Noch keine Ersatzteile reserviert');
    // Fenster: öffnen, reservieren, zu, Liste neu
    const dlg = p.body.querySelector('#material-dialog'), opener = p.body.querySelector('[data-material-open]');
    eq('zu', dlg.hidden, true); opener.click(); eq('auf', dlg.hidden, false); eq('Fokus', p.body.activeElement === p.at('q'), true);
    p.key('Escape'); eq('Esc schließt', dlg.hidden, true); eq('Fokus zurück', p.body.activeElement === opener, true);
    opener.click(); await p.scan('4711'); await p.last().answer(200, data(ONE)); p.at('go').click(); await tick(); eq('an diesem Vorgang', p.last().url, '/api/v1/faults/f1/pending-parts');
    await p.last().answer(201, { success: true }); eq('geschlossen', dlg.hidden, true); eq('gehaltenes Enter öffnet nicht neu', p.key('Enter', opener, { repeat: true }) + '/' + p.key('Enter', opener), 'verhindert /'); eq('Liste neu', p.last().method + ' ' + p.last().url, 'GET /api/v1/faults/f1/pending-parts'); has('Statusleiste', p.status, 'ok: Reserviert');
    opener.click(); p.body.querySelector('[data-material-close]').click(); eq('Abbrechen', dlg.hidden, true);
    opener.click(); await p.scan('4712'); await p.last().answer(200, data(TWO)); p.body.querySelector('[data-material-close]').click(); eq('nach dem Schließen leer', [p.at('sel').textContent, p.locs()].join('|'), '|-=Zuerst ein Teil wählen');
  },
  'Karte: Position ist schon entfernt': async () => {
    const p = load(fx.card), list = p.body.querySelector('[data-material]'), x = id => ({ id, part_name: 'Lager ' + id, part_number: '1', qty: 1, reserved: true });
    await p.last().answer(200, data(x('a'), x('b'))); list.querySelectorAll('button')[1].click(); await tick(); await p.last().answer(404, no('Diese Reservierung gibt es nicht mehr.'));
    eq('lädt neu', p.last().method, 'GET'); await p.last().answer(200, data(x('b'))); eq('weg', list.textContent.includes('Lager a'), false); has('Meldung bleibt', list.textContent, 'Diese Reservierung gibt es nicht mehr.');
    list.querySelectorAll('button')[1].click(); await tick(); eq('weiter bedienbar', p.last().method, 'DELETE'); await p.last().answer(200, { success: true }); await p.last().answer(200, data()); eq('Meldung weg', list.textContent.includes('gibt es nicht mehr'), false);
  },
  'Karte: erledigte Aufgabe mit Verbrauch': async () => {
    const p = load(fx.rest), box = p.body.querySelector('[data-material-rest]'), get = s => p.calls.find(c => c.url.endsWith(s));
    eq('erst zu', box.hidden, true); await get('parts-usage').answer(200, data({ part_name: 'Riemen', part_number: '4712', qty: 1, created_by_name: 'Tim' })); await get('pending-parts').answer(200, data());
    eq('zeigt das Verbrauchte', box.hidden, false); has('Teil', box.textContent, 'Riemen (4712)');
    const q = load(fx.rest), b2 = q.body.querySelector('[data-material-rest]'), g2 = s => q.calls.find(c => c.url.endsWith(s)); await g2('parts-usage').answer(200, data()); await g2('pending-parts').answer(200, data()); eq('ohne Teile keine Karte', b2.hidden, true);
    const r = load(fx.rest), b3 = r.body.querySelector('[data-material-rest]'); await r.calls[0].answer(500, 'x'); eq('Ladefehler ist zu sehen', b3.hidden, false); has('Text', b3.textContent, 'Fehler beim Laden');
  },
  'Karte: erledigt und archiviert': async () => {
    const p = load(fx.closed), list = p.body.querySelector('[data-material]');
    eq('Wege', p.calls.map(c => c.url).sort(), '/api/v1/faults/f1/parts-usage,/api/v1/faults/f1/pending-parts');
    const get = s => p.calls.find(c => c.url.endsWith(s));
    await get('parts-usage').answer(200, data({ part_name: 'Riemen', part_number: '4712', qty: 1, created_by_name: 'Tim' }));
    await get('pending-parts').answer(200, data({ id: 'x1', part_name: 'Lager', part_number: '4711', qty: 2, storage_name: 'Fach 1', reserved: true }));
    has('verbraucht', list.textContent, 'Riemen (4712)'); has('liegen geblieben', list.textContent, 'Lager (4711)'); eq('entfernen geht', list.querySelectorAll('button').length, 2); eq('nicht reservieren', p.body.querySelector('[data-material-open]'), null);
    const a = load(fx.archived), la = a.body.querySelector('[data-material]');
    await a.calls.find(c => c.url.endsWith('parts-usage')).answer(200, data()); await a.calls.find(c => c.url.endsWith('pending-parts')).answer(200, data({ id: 'x1', part_name: 'Lager', part_number: '4711', qty: 2, storage_name: 'Fach 1', reserved: true }));
    has('noch zu sehen', la.textContent, 'Lager (4711)'); eq('ohne Knöpfe', la.querySelectorAll('button').length, 0);
  },
  'Karte: Laden scheitert': async () => {
    const p = load(fx.card); await p.last().answer(403, no('nein')); has('Fehler', p.body.querySelector('[data-material]').textContent, 'Fehler beim Laden');
  },
};

process.on('unhandledRejection', e => { fails.push(name + ': ' + (e && e.stack || e)); });
(async () => {
  for (name of Object.keys(cases)) {
    try { await cases[name](); await tick(); } catch (e) { fails.push(name + ': ' + String(e && e.stack || e).split('\n').slice(0, 2).join(' ')); }
  }
  if (fails.length) { console.error(fails.join('\n')); }
  process.exit(fails.length ? 1 : 0);
})();
