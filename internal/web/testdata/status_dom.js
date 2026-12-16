// Statusleiste (TestStatusErrorText): die echten Abschnitte aus pdh-app.js – setGlobalStatus, fetch und
// htmx – gegen eine kleine Attrappe der Seite. Aufruf: node status_dom.js <Datei mit den Abschnitten>.
'use strict';
const fs = require('fs'), code = fs.readFileSync(process.argv[2], 'utf8');
const tick = () => new Promise(ok => setImmediate(ok)), settle = async () => { for (let i = 0; i < 20; i++) await tick(); };

function load(path, store) {
  const els = {}, on = {}, won = {}, p = { timers: [], els, next: null, store: Object.assign({}, store), loc: { origin: 'https://pdh.example', href: 'https://pdh.example' + (path || '/storage'), pathname: path || '/storage', reload() { p.reloaded = true; } } };
  const el = id => els[id] || (els[id] = { id, style: {}, className: '', attrs: {}, kids: [], _t: '',
    setAttribute(k, v) { this.attrs[k] = v; }, appendChild(n) { this.kids.push(n); },
    get textContent() { return this._t + this.kids.map(k => k.textContent).join(' '); }, set textContent(v) { this._t = String(v); this.kids = []; },
    set innerHTML(v) { throw new Error('innerHTML in der Statusleiste: ' + v); } });
  const body = { addEventListener: (t, f) => { (on[t] = on[t] || []).push(f); }, tagName: 'BODY' };
  const document = { getElementById: el, body, activeElement: null, documentElement: { classList: { toggle() {} } }, addEventListener: body.addEventListener,
    createTextNode: t => ({ textContent: t }), createElement: () => ({ textContent: '', style: {}, replaceChildren() {} }) };
  const window = { fetch: () => p.next(), addEventListener: (t, f) => { (won[t] = won[t] || []).push(f); }, setTimeout: (f, ms) => p.timers.push({ f, ms }), clearTimeout() {}, setInterval: () => 1, clearInterval() {}, pdhT: s => s,
    sessionStorage: { getItem: k => (k in p.store ? p.store[k] : null), setItem: (k, v) => { p.store[k] = String(v); }, removeItem: k => { delete p.store[k]; } } };
  p.fireWin = t => (won[t] || []).forEach(f => f({}));
  const fn = new Function('window', 'document', 'location', 'TextDecoder', 'URL', 'fetch', 'csrfHeaders', 'getSelectedListItem', code + '\nreturn { setGlobalStatus, showGlobalError, pdhLoggedOut, runSelectedItemAction };');
  p.api = fn(window, document, p.loc, TextDecoder, URL, (...a) => window.fetch(...a), () => ({}), () => p.item);
  p.window = window;
  p.fire = (t, detail) => { const e = { detail, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; } }; (on[t] || []).forEach(f => f(e)); return e; };
  p.wait = ms => { const due = p.timers.filter(x => x.ms <= ms); p.timers = p.timers.filter(x => x.ms > ms); due.forEach(x => x.f()); return settle(); };
  // was man sieht: Zustand | links | rechts | Balken in %
  p.see = () => [els['global-status-footer'].className.replace('global-footer ', ''), el('footer-status-text').textContent, el('footer-status-error').textContent, el('footer-progress-fill').style.width].join(' | ');
  p.label = () => el('footer-progress-label').textContent;
  return p;
}
const res = (status, body, type, more) => Object.assign(new Response(body, { status, headers: Object.assign(type ? { 'Content-Type': type } : {}, more && more.headers) }), {});
const send = async (p, r, init) => { p.next = async () => r; const got = await p.window.fetch('/x', init || { method: 'POST' }); await settle(); return got; };
const xhr = (status, text, type, headers) => ({ status, responseText: text, responseURL: 'https://pdh.example/x', getResponseHeader: k => k.toLowerCase() === 'content-type' ? type || null : (headers || {})[k] || null });
const htmx = (p, x, elt) => { p.fire('htmx:beforeRequest', { elt: {}, xhr: x, requestConfig: { verb: 'post' } }); const d = { xhr: x, elt: elt || {} }; if (x.status >= 400) p.fire('htmx:responseError', d); p.fire('htmx:afterRequest', d); };

const moved = to => { const r = res(200, '<html>', 'text/html'); Object.defineProperty(r, 'redirected', { value: true }); Object.defineProperty(r, 'url', { value: 'https://pdh.example' + to }); return r; };

const fails = [];
let name = '';
const eq = (what, got, want) => { if (String(got) !== String(want)) fails.push(name + ', ' + what + ': ' + got + ' – erwartet: ' + want); };
const JS = 'application/json', TX = 'text/plain; charset=utf-8', HT = 'text/html; charset=utf-8';
const why = t => 'error | Nicht ausgeführt | ' + t + ' | 0%', bare = n => 'error | Fehler | Nicht ausgeführt (Fehler ' + n + ') | 0%';
const SQL = 'ERROR: relation "x" does not exist (SQLSTATE 42P01)', GONE = 'Die Anmeldung ist abgelaufen. Bitte neu anmelden.';

const cases = {
  'fetch: Erfolg bleibt grün': async () => { const p = load(); await send(p, res(200, '{}', JS)); eq('Leiste', p.see(), 'ok | Fertig | Keine Fehler | 100%'); },
  'fetch: der Grund steht da, der Balken ist leer': async () => {
    for (const [what, r, want] of [
      ['JSON', res(409, '{"success":false,"error":"am Lagerort läuft eine Inventur"}', JS), why('Am Lagerort läuft eine Inventur')],
      ['JSON message', res(400, '{"message":"Name fehlt."}', JS), why('Name fehlt.')],
      ['Text', res(403, 'keine berechtigung\n', TX), why('Keine berechtigung')],
      ['Kopfzeile', res(409, '<b>x</b>', HT, { headers: { 'X-PDH-Error': encodeURIComponent('Noch Bestand an „Fach <1>“') } }), why('Noch Bestand an „Fach <1>“')],
      ['HTML', res(409, '<span style="color:red">Nicht gelöscht</span>', HT), bare(409)],
      ['HTML als Text', res(502, '<html><h1>Bad Gateway</h1></html>', TX), bare(502)],
      ['HTML im JSON', res(400, '{"error":"<html><body>x"}', JS), bare(400)],
      ['leer', res(409, '', ''), bare(409)],
      ['JSON ohne error', res(422, '{"data":[1]}', JS), bare(422)],
      ['kaputtes JSON', res(422, '{"error":', JS), bare(422)],
      ['unbekannte Adresse', res(404, '404 page not found\n', TX), bare(404)],
      ['Serverfehler ohne Innenleben', res(500, '{"error":"ERROR: relation \\"x\\" does not exist (SQLSTATE 42P01)"}', JS), bare(500)],
      ['Datenbanktext bei 400', res(400, JSON.stringify({ error: SQL }), JS), bare(400)],
      ['Datenbanktext mitten im Satz', res(409, 'Buchen fehlgeschlagen: ' + SQL, TX), bare(409)],
      ['deutscher Datenbanktext', res(400, 'FEHLER: Spalte fehlt', TX), bare(400)],
      ['Datenbanktext in der Kopfzeile', res(409, '<b>', HT, { headers: { 'X-PDH-Error': encodeURIComponent(SQL) } }), bare(409)],
      ['„Fehler“ im normalen Satz', res(400, 'Fehler im Formular: Name fehlt', TX), why('Fehler im Formular: Name fehlt')],
      ['Anmeldung als Seite', res(401, '<!doctype html><title>Anmeldung</title>', HT), why(GONE)],
      ['Anmeldung, HTML als Text', res(401, '<html>', TX), why(GONE)],
      ['Wartung', res(503, 'Wartung läuft, bitte später.', TX), why('Wartung läuft, bitte später.')],
      ['Anmeldung', res(401, '{"error":"ungültiger token"}', JS), why('Die Anmeldung ist abgelaufen. Bitte neu anmelden.')],
      ['Karte', res(401, '{"error":"Bitte RFID-Karte scannen"}', JS), why('Bitte RFID-Karte scannen')],
    ]) { const p = load(); await send(p, r); eq(what, p.see(), want); eq(what + ', Balken', /%/.test(p.label()), false); }
    const p = load(); await send(p, res(409, 'x'.repeat(5000), TX)); eq('langer Text gekürzt', p.els['footer-status-error'].textContent.length <= 301, true);
  },
  'fetch: der Aufrufer bekommt die Antwort ganz': async () => {
    const p = load(), r = await send(p, res(409, '{"error":"belegt"}', JS)); eq('Text', (await r.json()).error, 'belegt');
    const q = load(), big = JSON.stringify({ error: 'zu groß', pad: 'x'.repeat(200000) }), s = await send(q, res(409, big, JS)); eq('große Antwort', q.see(), bare(409)); eq('trotzdem ganz', (await s.text()).length, big.length);
  },
  'fetch: große und fremde Antworten werden nicht ganz gelesen': async () => {
    for (const [what, type, max] of [['Text', TX, 3], ['HTML', HT, 1]]) {
      let n = 0; const body = new ReadableStream({ pull(c) { n++; if (n > 500) c.close(); else c.enqueue(new TextEncoder().encode('y'.repeat(65536))); } });
      const p = load(); await send(p, new Response(body, { status: 409, headers: { 'Content-Type': type } })); eq(what, p.see(), bare(409)); eq(what + ': gelesene Stücke ' + n, n <= max + 2, true);
    }
  },
  'fetch: hängt die Antwort, steht trotzdem etwas da': async () => {
    const p = load(); await send(p, new Response(new ReadableStream({ pull() { return new Promise(() => {}); } }), { status: 409, headers: { 'Content-Type': TX } }));
    eq('wartet', p.see().startsWith('busy'), true); await p.wait(5000); eq('Zeitgrenze', p.see(), bare(409));
  },
  'fetch: die Meldung des Aufrufers geht vor': async () => {
    const p = load(); let open; const body = new ReadableStream({ start(c) { open = () => { c.enqueue(new TextEncoder().encode('{"error":"spät"}')); c.close(); }; } });
    await send(p, new Response(body, { status: 409, headers: { 'Content-Type': JS } })); p.api.setGlobalStatus('error', 'Upload fehlgeschlagen', 100, 'Datei zu groß'); open(); await settle();
    eq('bleibt', p.see(), 'error | Upload fehlgeschlagen | Datei zu groß | 0%');
  },
  'fetch: abgelaufene Anmeldung ist kein Erfolg': async () => {
    for (const to of ['/login?next=x', '/global/']) { const p = load(), r = res(200, '<html>', HT); Object.defineProperty(r, 'redirected', { value: true }); Object.defineProperty(r, 'url', { value: 'https://pdh.example' + to }); await send(p, r); eq(to, p.see(), why('Die Anmeldung ist abgelaufen. Bitte neu anmelden.')); }
    const p = load(), r = res(200, '<html>', HT); Object.defineProperty(r, 'redirected', { value: true }); Object.defineProperty(r, 'url', { value: 'https://pdh.example/storage' }); await send(p, r); eq('andere Weiterleitung', p.see().slice(0, 10), 'ok | Ferti');
  },
  'fetch: leise bleibt leise, kein Netz': async () => {
    const p = load(); p.api.setGlobalStatus('ok', 'Bereit', 0, 'Keine Fehler'); await send(p, res(409, 'x', TX), { pdhQuiet: true }); eq('leise', p.see(), 'ok | Bereit | Keine Fehler | 0%');
    p.next = async () => { throw new Error('weg'); }; await p.window.fetch('/x').catch(() => {}); eq('Netz', p.see(), 'error | Netzwerkfehler | weg | 0%');
  },
  'htmx': async () => {
    for (const [what, x, want] of [
      ['JSON', xhr(409, '{"error":"belegt"}', JS), why('Belegt')], ['Text', xhr(403, 'Keine Berechtigung.', TX), why('Keine Berechtigung.')],
      ['Baustein mit Kopfzeile', xhr(409, '<span>Nicht gelöscht</span>', HT, { 'X-PDH-Error': encodeURIComponent('Nicht gelöscht – noch Bestand') }), why('Nicht gelöscht – noch Bestand')],
      ['200 mit Kopfzeile', xhr(200, '<div>…</div>', HT, { 'X-PDH-Error': encodeURIComponent('Am Lagerort läuft eine Inventur.') }), why('Am Lagerort läuft eine Inventur.')],
      ['kaputte Kopfzeile', xhr(409, '<b>', HT, { 'X-PDH-Error': '%E0%A4%A' }), bare(409)],
      ['HTML', xhr(409, '<form>…</form>', HT), bare(409)], ['500', xhr(500, 'ERROR: x', TX), bare(500)],
      ['200 mit Datenbanktext in der Kopfzeile', xhr(200, '<div>', HT, { 'X-PDH-Error': encodeURIComponent(SQL) }), 'error | Fehler | Nicht ausgeführt | 0%'], ['401 als Seite', xhr(401, '<html>', HT), why(GONE)],
      ['gesperrt', xhr(423, 'Dieser Datensatz ist gesperrt.', TX), 'error | Gesperrt | Dieser Datensatz ist gesperrt. | 0%'],
      ['gesperrt als Seite', xhr(423, '<!doctype html><h2>Gesperrt</h2>', HT), 'error | Gesperrt | Datensatz gesperrt | 0%'],
      ['Spiegel', xhr(409, 'Nur lesen.', TX, { 'X-PDH-Spiegel': '1' }), 'error | Spiegel – nur lesen | Nur lesen. | 0%'],
      ['Erfolg', xhr(200, '<div>', HT), 'ok | Fertig | Keine Fehler | 100%'],
    ]) { const p = load(); htmx(p, x); eq(what, p.see(), want); }
    const p = load(), x = xhr(200, '<html>', HT); x.responseURL = 'https://pdh.example/global/'; htmx(p, x); eq('abgemeldet', p.see(), why('Die Anmeldung ist abgelaufen. Bitte neu anmelden.'));
    const q = load(); htmx(q, xhr(403, 'nein', TX), { hasAttribute: a => a === 'data-quiet-denied', getAttribute: () => 'Keine Historie', replaceChildren() {} }); eq('leise abgelehnt', q.see().startsWith('error'), false);
  },
  // sonst stünde der Leitstand in der Liste, und „nach dem Löschen neu laden“ führte dorthin
  'htmx: abgelaufene Anmeldung tauscht nichts aus und gilt als Fehler': async () => {
    const swap = (url, status) => { const p = load(), d = { xhr: Object.assign(xhr(status || 200, '<html>', HT), { responseURL: 'https://pdh.example' + url }), shouldSwap: true, isError: false }; p.fire('htmx:beforeSwap', d); return d.shouldSwap + ',' + d.isError; };
    eq('Leitstand', swap('/global/'), 'false,true'); eq('Anmeldeseite', swap('/login?next=x'), 'false,true'); eq('normale Antwort', swap('/storage/1/delete-web'), 'true,false');
  },
  // am Terminal führt eine beendete Anmeldung auf /terminal zurück; dort selbst ist das eine normale Antwort
  'abgelaufene Anmeldung am Terminal': async () => {
    for (const [on, to, want] of [['/storage', '/terminal', true], ['/storage', '/terminal/', true], ['/storage', '/terminal-slides', false], ['/terminal/info', '/terminal', false], ['/terminal', '/terminal', false], ['/terminal/info', '/global/', true], ['/terminal-slides', '/terminal', true]]) eq(on + ' → ' + to, load(on).api.pdhLoggedOut('https://pdh.example' + to), want);
    const p = load(); await send(p, moved('/terminal')); eq('fetch', p.see(), why(GONE));
  },
  // Aktion an der gewählten Zeile: umgeleitet auf die Anmeldung ist nichts ausgeführt
  'Aktion an der gewählten Zeile': async () => {
    const run = async r => { const p = load(); p.item = { dataset: { deleteUrl: '/x' } }; p.next = async () => r; await p.api.runSelectedItemAction('delete'); await settle(); const seen = p.see(); await p.wait(400); return [seen, !!p.reloaded].join(' '); };
    for (const to of ['/global/', '/login', '/terminal']) eq(to, await run(moved(to)), 'error | Aktion fehlgeschlagen | ' + GONE + ' | 0% false');
    eq('ausgeführt', await run(res(200, '{}', JS)), 'ok | Aktion ausgefuehrt | Keine Fehler | 100% true'); eq('andere Weiterleitung', (await run(moved('/storage'))).slice(0, 4), 'ok |');
  },
  // sonst fragt jede Kachel weiter, und jede Antwort meldet die Anmeldung neu
  'nach der abgelaufenen Anmeldung fragt nichts mehr im Hintergrund': async () => {
    const poll = t => ({ getAttribute: () => t, hasAttribute: () => false }), ask = (p, elt, trusted) => p.fire('htmx:beforeRequest', { elt, requestConfig: { verb: 'get', triggeringEvent: { isTrusted: !!trusted } } }).defaultPrevented;
    const gone = () => Object.assign(xhr(200, '<html>', HT), { responseURL: 'https://pdh.example/global/' });
    for (const [what, happen] of [['htmx', async p => htmx(p, gone())], ['fetch', async p => { await send(p, moved('/global/')); }]]) {
      const p = load(); eq(what + ': vorher', ask(p, poll('every 30s')), false); await happen(p);
      eq(what + ': Abfrage', ask(p, poll('load, every 30s')), true); eq(what + ': Nachladen', ask(p, poll('load')), false); eq(what + ': Klick', ask(p, poll('click, every 30s'), true), false); eq(what + ': Knopf', ask(p, poll('')), false);
      htmx(p, xhr(200, '<div>', HT)); eq(what + ': wieder angemeldet', ask(p, poll('every 30s')), false);
    }
    // eine direkte 401 zählt wie die Umleitung – außer sie nennt einen anderen Grund (Karte am Terminal)
    for (const [what, happen, want] of [
      ['fetch 401', p => send(p, res(401, '{"error":"ungültiger token"}', JS)), true], ['fetch 401 leer', p => send(p, res(401, '', '')), true],
      ['fetch 401 Karte', p => send(p, res(401, '{"error":"Bitte RFID-Karte scannen"}', JS)), false],
      ['htmx 401', async p => htmx(p, xhr(401, '<html>', HT)), true], ['htmx 401 Karte', async p => htmx(p, xhr(401, '{"error":"Bitte RFID-Karte scannen"}', JS)), false],
    ]) { const p = load(); await happen(p); eq(what, ask(p, poll('every 30s')), want); }
    // eine ältere Anfrage, die erst nach dem Erkennen mit 200 zurückkommt, hebt die Sperre nicht auf
    {
      const p = load(); let answer; p.next = () => new Promise(ok => { answer = ok; }); const old = p.window.fetch('/alt'); await settle();
      const oldX = xhr(200, '<div>', HT); p.fire('htmx:beforeRequest', { elt: {}, xhr: oldX, requestConfig: { verb: 'get' } });
      htmx(p, Object.assign(xhr(200, '<html>', HT), { responseURL: 'https://pdh.example/global/' }));
      answer(res(200, '{}', JS)); await old; await settle(); eq('ältere fetch-Antwort', ask(p, poll('every 30s')), true);
      p.fire('htmx:afterRequest', { xhr: oldX, elt: {} }); eq('ältere htmx-Antwort', ask(p, poll('every 30s')), true);
      await send(p, res(200, '{}', JS)); eq('neue Anfrage gelingt', ask(p, poll('every 30s')), false);
    }
    // eine ältere Abmeldung (Umleitung oder 401, auch erst nach dem Lesen des Textes erkannt), die nach einer
    // gelungenen neueren Anfrage eintrifft, sperrt nicht und meldet nichts
    {
      const p = load(), oldX = Object.assign(xhr(200, '<html>', HT), { responseURL: 'https://pdh.example/global/' });
      p.fire('htmx:beforeRequest', { elt: {}, xhr: oldX, requestConfig: { verb: 'get' } }); htmx(p, xhr(200, '<div>', HT)); const seen = p.see();
      p.fire('htmx:afterRequest', { xhr: oldX, elt: {} }); eq('alte htmx-Umleitung sperrt nicht', ask(p, poll('every 30s')), false); eq('alte htmx-Umleitung meldet nichts', p.see(), seen);
      const oldY = xhr(401, '<html>', HT); p.fire('htmx:beforeRequest', { elt: {}, xhr: oldY, requestConfig: { verb: 'get' } }); htmx(p, xhr(200, '<div>', HT));
      p.fire('htmx:afterRequest', { xhr: oldY, elt: {} }); eq('alte htmx-401 sperrt nicht', ask(p, poll('every 30s')), false); eq('alte htmx-401 meldet nichts', p.see(), seen);
      for (const [what, late] of [['fetch-401', () => res(401, '{"error":"ungültiger token"}', JS)], ['fetch-Umleitung', () => moved('/global/')]]) {
        const q = load(); let answer; q.next = () => new Promise(ok => { answer = ok; }); const old = q.window.fetch('/alt', { method: 'POST' }); await settle();
        await send(q, res(200, '{}', JS)); const before = q.see(); answer(late()); await old; await settle();
        eq('alte ' + what + ' sperrt nicht', ask(q, poll('every 30s')), false); eq('alte ' + what + ' meldet nichts', q.see(), before);
      }
    }
    // nach einer neuen Anmeldung in einem anderen Tab erholen sich die Kacheln: höchstens einmal je Minute fragt eine durch
    {
      const real = Date.now; let now = 1e12; Date.now = () => now;
      try {
        const p = load(); htmx(p, Object.assign(xhr(200, '<html>', HT), { responseURL: 'https://pdh.example/global/' }));
        now += 30000; eq('nach 30 s', ask(p, poll('every 30s')), true);
        now += 31000; const x = xhr(200, '<div>', HT), e = p.fire('htmx:beforeRequest', { elt: poll('every 30s'), xhr: x, requestConfig: { verb: 'get' } });
        eq('nach 61 s eine Probe', e.defaultPrevented, false); eq('gleich danach', ask(p, poll('every 30s')), true);
        p.fire('htmx:afterRequest', { xhr: x, elt: poll('every 30s') }); eq('Probe gelingt', ask(p, poll('every 30s')), false);
      } finally { Date.now = real; }
    }
  },
  // Zeit 1: Hinweis des Servers (beendete oder vergessene Zeit) – grün mit dem Satz, gemerkt für die Seite nach
  // dem Neuladen; Datenbanktext und HTML erscheinen nie
  'Hinweis aus X-PDH-Notice': async () => {
    const NOTE = 'Die laufende Zeit „Montage“ wurde beendet.', ok = t => 'ok | ' + t + ' | Keine Fehler | 100%', plain = 'ok | Fertig | Keine Fehler | 100%';
    const head = t => ({ headers: { 'X-PDH-Notice': encodeURIComponent(t) } });
    // gemerkt wird der Satz mit Zeitpunkt (JSON {t, m})
    const memo = p => { const v = p.store.pdh_frame_note; if (v === undefined) return undefined; try { return JSON.parse(v).m; } catch (e) { return 'kein JSON: ' + v; } };
    for (const [what, r, want, kept] of [
      ['fetch 204 mit X-PDH-Notice', res(204, null, '', head(NOTE)), ok(NOTE), NOTE],
      ['fetch 200 mit X-PDH-Notice', res(200, '{}', JS, head(NOTE)), ok(NOTE), NOTE],
      ['fetch 200 mit Datenbanktext in X-PDH-Notice', res(200, '{}', JS, head(SQL)), plain, undefined],
      ['fetch 200 mit HTML in X-PDH-Notice', res(200, '{}', JS, head('<b>x</b>')), plain, undefined],
      ['fetch 200 mit kaputter X-PDH-Notice', res(200, '{}', JS, { headers: { 'X-PDH-Notice': '%E0%A4%A' } }), plain, undefined],
    ]) { const p = load(); await send(p, r); eq(what, p.see(), want); eq(what + ', gemerkt', memo(p), kept); }
    for (const [what, x, want, kept] of [
      ['htmx 200 mit X-PDH-Notice', xhr(200, '<div>', HT, { 'X-PDH-Notice': encodeURIComponent(NOTE) }), ok(NOTE), NOTE],
      ['htmx 200 mit Datenbanktext in X-PDH-Notice', xhr(200, '<div>', HT, { 'X-PDH-Notice': encodeURIComponent(SQL) }), plain, undefined],
      ['htmx 409 mit X-PDH-Notice ist eine Ablehnung', xhr(409, 'belegt', TX, { 'X-PDH-Notice': encodeURIComponent(NOTE) }), why('Belegt'), undefined],
    ]) { const p = load(); htmx(p, x); eq(what, p.see(), want); eq(what + ', gemerkt', memo(p), kept); }
    // nach dem Neuladen einmal zeigen (beide Rahmen laden pdh-app.js)
    const p = load('/time', { pdh_frame_note: JSON.stringify({ t: Date.now(), m: NOTE }) }); eq('gelesen und entfernt', p.store.pdh_frame_note, undefined); p.fireWin('load');
    eq('nach dem Neuladen', p.see().startsWith('ok | ' + NOTE + ' |'), true);
    const q = load('/time'); q.fireWin('load'); eq('ohne Hinweis keine Meldung', !!q.els['global-status-footer'], false);
  },
  // Zeit 1 (Nacharbeit): ein gemerkter Hinweis verfällt nach wenigen Sekunden – folgt kein Neuladen, erscheint
  // er nie später auf einer anderen Seite
  'gemerkter Hinweis verfällt': async () => {
    const NOTE = 'Die laufende Zeit „Montage“ wurde beendet.', real = Date.now;
    let now = 1e12; Date.now = () => now;
    try {
      const p = load(); await send(p, res(200, '{}', JS, { headers: { 'X-PDH-Notice': encodeURIComponent(NOTE) } }));
      const kept = p.store.pdh_frame_note;
      now += 3000; const q = load('/time', { pdh_frame_note: kept }); q.fireWin('load');
      eq('nach 3 s', q.see().startsWith('ok | ' + NOTE + ' |'), true);
      now += 20000; const r = load('/time', { pdh_frame_note: kept }); r.fireWin('load');
      eq('nach 23 s nicht mehr', !!r.els['global-status-footer'], false); eq('nach 23 s entfernt', r.store.pdh_frame_note, undefined);
      const s = load('/time', { pdh_frame_note: NOTE }); s.fireWin('load'); eq('ohne Zeitpunkt nicht', !!s.els['global-status-footer'], false);
      const f = load('/time', { pdh_frame_note: JSON.stringify({ t: now + 60000, m: NOTE }) }); f.fireWin('load'); eq('Zeitpunkt in der Zukunft nicht', !!f.els['global-status-footer'], false);
    } finally { Date.now = real; }
  },
  // Zeit 1 (Nacharbeit): eine Ablehnung unter htmx (200 oder 4xx mit X-PDH-Error) bleibt stehen – die
  // after-request-Handler der Vorlage (z. B. „nach 1 s neu laden“) laufen nicht; ein Erfolg lädt wie bisher
  'htmx: Ablehnung lädt die Seite nicht neu': async () => {
    const SAY = 'Die Zeit überschneidet sich mit deiner Buchung von Mo 01.12. 10:00 bis 11:00.';
    for (const [what, x, prevented, want] of [
      ['200 mit X-PDH-Error', xhr(200, '<div>' + SAY + '</div>', HT, { 'X-PDH-Error': encodeURIComponent(SAY) }), true, why(SAY)],
      ['409 mit X-PDH-Error', xhr(409, '<div>x</div>', HT, { 'X-PDH-Error': encodeURIComponent('Belegt.') }), true, why('Belegt.')],
      ['Erfolg', xhr(200, '<div>ok</div>', HT), false, 'ok | Fertig | Keine Fehler | 100%'],
      ['Erfolg mit Hinweis', xhr(200, '<div>ok</div>', HT, { 'X-PDH-Notice': encodeURIComponent('Die Zeit läuft schon.') }), false, 'ok | Die Zeit läuft schon. | Keine Fehler | 100%'],
    ]) {
      const p = load(); p.fire('htmx:beforeRequest', { elt: {}, xhr: x, requestConfig: { verb: 'post' } });
      const e = p.fire('htmx:afterRequest', { xhr: x, elt: {} });
      eq(what + ', Vorlage lädt nicht neu', e.defaultPrevented, prevented); eq(what, p.see(), want);
    }
  },
  'Warnung und Fehler füllen den Balken nie': async () => {
    const p = load(); p.api.setGlobalStatus('warn', 'Keine Detailansicht', 100, 'x'); eq('Warnung', p.see(), 'warn | Keine Detailansicht | x | 0%'); eq('Text im Balken', p.label(), 'Keine Detailansicht');
    p.api.setGlobalStatus('error', 'Nicht gespeichert', null, 'Grund'); eq('Fehler', p.see(), 'error | Nicht gespeichert | Grund | 0%'); eq('am Handy steht der Grund', p.label(), 'Grund');
  },
};
process.on('unhandledRejection', e => { fails.push(name + ': ' + (e && e.stack || e)); });
(async () => {
  for (name of Object.keys(cases)) { try { await cases[name](); } catch (e) { fails.push(name + ': ' + String(e && e.stack || e).split('\n').slice(0, 3).join(' ')); } }
  if (fails.length) console.error(fails.join('\n'));
  process.exit(fails.length ? 1 : 0);
})();
