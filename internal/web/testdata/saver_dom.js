// Verhalten von pdh-saver.js gegen eine kleine Attrappe von Fenstern, Kanal, Speicher und Uhr
// (TestSaverScriptBehaviour). Aufruf: node saver_dom.js <pdh-saver.js>.
// Jedes Fenster läuft im selben Prozess; die Uhr steht still, bis step() sie weiterdreht. Schlafende Fenster
// bekommen weder Zeitgeber noch Nachrichten (wie Edge „schlafende Tabs“ bzw. eingefrorene Hintergrund-Tabs).
'use strict';
const fs = require('fs');
const path = require('path');
const script = fs.readFileSync(process.argv[2], 'utf8');

let clock, skew, wins, local, seq, sent;
function reset() {
  clock = 1e12; skew = 0; wins = []; local = new Map(); seq = 0; sent = [];
}
// Date.now() folgt der einstellbaren Uhr (skew: zurückgestellt), performance.now() läuft gleichmäßig weiter.
const FakeDate = { now: () => clock + skew };
const storage = map => ({
  get length() { return map.size; },
  key: i => [...map.keys()][i] === undefined ? null : [...map.keys()][i],
  getItem: k => (map.has(k) ? map.get(k) : null),
  setItem: (k, v) => { map.set(k, String(v)); },
  removeItem: k => { map.delete(k); },
});
const flush = async () => { for (let i = 0; i < 8; i++) await new Promise(r => setImmediate(r)); };

function el(tag, w) {
  return {
    tagName: tag.toUpperCase(), children: [], style: {}, inert: false, title: '', src: '', className: '', contentWindow: {},
    appendChild(c) { this.children.push(c); c.parentNode = this; return c; },
    removeChild(c) { this.children.splice(this.children.indexOf(c), 1); c.parentNode = null; return c; },
    setAttribute(k, v) { this['attr:' + k] = v; }, textContent: '',
    addEventListener(t, f) { this.ls = this.ls || {}; this.ls[t] = f; },
    click() { if (this.ls && this.ls.click) this.ls.click({}); },
    focus() { w.doc.activeElement = this; },
  };
}

// Feld wie im Browser: form.method meldet ohne Attribut „get“ (IDL), getAttribute dagegen null.
function form(attrs) {
  const a = attrs || {};
  return { method: (a.method || 'get').toLowerCase(), getAttribute: n => (n in a ? a[n] : null) };
}
function field(f, init) {
  return Object.assign({ type: 'text', value: '', defaultValue: '', form: f === undefined ? form({ method: 'post' }) : f, dataset: {}, disabled: false,
    closest: () => null, getAttribute: () => null }, init);
}

// Fenster öffnen. o: { idle (s), idleMinutes, isAdmin, start (Status von /schoner/start), adminBusy (() => bool), noBody,
//   jump (s bis zum Rücksprung), path, tab (sessionStorage der Seite davor), board (Seite ohne Schoner: Leitstand),
//   session (Sitzung gültig: bool oder () => bool, Vorgabe ja), guest (Seite ohne Anmeldung), loginMark (Zeit im sessionStorage) }
function open(name, o) {
  o = Object.assign({ idle: 60, idleMinutes: 30, start: 200 }, o);
  const n = ++seq;
  let cnt = 0;
  const w = { name, o, asleep: false, timers: [], inbox: [], chans: [], calls: [], events: [], fields: [], frames: [], stops: 0, winL: {}, docL: {}, replaced: null, assigned: null, held: [] };
  w.tab = o.tab || new Map(); // sessionStorage: bleibt beim Seitenwechsel im selben Tab (o.tab = w.tab der Seite davor)
  if (o.loginMark) w.tab.set('pdh-saver-anmeldung', String(o.loginMark));
  const body = el('body', w), main = el('main', w);
  body.appendChild(main);
  w.main = main;
  w.body = body;
  w.doc = {
    body: o.noBody ? null : body, activeElement: main, fullscreenElement: null, title: 'Tickets',
    documentElement: { classList: (() => { const c = new Set(); return { add: x => c.add(x), remove: x => c.delete(x), contains: x => c.has(x) }; })() },
    addEventListener: (t, f) => { (w.docL[t] = w.docL[t] || []).push(f); },
    removeEventListener: () => {},
    dispatchEvent: ev => { w.events.push(ev.detail && ev.detail.t); return true; },
    querySelectorAll: sel => (sel === 'input, select, textarea' ? w.fields : sel === 'iframe' ? w.frames : []),
    createElement: t => el(t, w),
    contains: () => true,
  };
  const timer = (every) => (f, ms) => { const t = { at: clock + (ms || 0), f, every: every ? Math.max(ms || 0, 1) : 0 }; w.timers.push(t); return t; };
  const location = { origin: 'http://pdh.test', pathname: o.path || '/tickets', replace: u => { w.replaced = u; }, assign: u => { w.assigned = u; } };
  const win = w.win = {
    PDH_BOOT: { saver: { on: !o.guest && !o.board, idle: o.board ? 0 : o.idle, wake: 'egal', lock: 600, jump: o.jump || undefined }, idleMinutes: o.idleMinutes, idleTarget: o.idleTarget || '', idleJumpMinutes: o.idleJumpMinutes || 0, isAdmin: !!o.isAdmin, userKey: o.guest ? '' : (o.userKey || 'p1') },
    crypto: { getRandomValues: a => { a[0] = 50000000 + n * 100000 + (cnt++); a[1] = 0; return a; } },
    localStorage: storage(local), sessionStorage: storage(w.tab), location,
    setTimeout: timer(false), setInterval: timer(true),
    clearTimeout: t => { w.timers = w.timers.filter(x => x !== t); }, clearInterval: t => { w.timers = w.timers.filter(x => x !== t); },
    addEventListener: (t, f) => { (w.winL[t] = w.winL[t] || []).push(f); },
    removeEventListener: () => {},
    EventSource: function () {},
    performance: { now: () => clock - 1e12 },
    onbeforeunload: null, stop: () => { w.stops++; },
  };
  win.top = win;
  class Chan {
    constructor() { w.chans.push(this); this.onmessage = null; }
    postMessage(m) {
      const data = JSON.parse(JSON.stringify(m));
      sent.push({ from: name, at: clock, m: data });
      wins.forEach(x => { if (x !== w) x.chans.forEach(c => x.inbox.push([c, data])); });
    }
    close() {}
  }
  // Status 'hang': Antwort bleibt aus, bis die Anfrage abgebrochen wird; 'netz': Netzfehler.
  const fetchNow = (url, opt) => {
    const body = opt && opt.body ? JSON.parse(opt.body) : null;
    w.calls.push({ url, at: clock, body });
    let status = 200, json = {}, redirected = false;
    if (url === '/schoner/start') {
      status = typeof o.start === 'function' ? o.start() : o.start;
      json = o.startJson ? o.startJson(body) : { ok: true, gesperrt: !!(body && body.gesperrt) };
    }
    if (url === '/api/admin-tools/active' && o.adminHang) status = 'hang';
    // Kopfzeilen kommen, der Körper hängt (G1)
    if ((url === '/schoner/start' && status === 'bodyhang') || (url === '/api/admin-tools/active' && o.adminBodyHang)) {
      return Promise.resolve({ status: 200, ok: true, redirected: false, json: () => new Promise(() => {}) });
    }
    if (status === 'hang') {
      return new Promise((res, rej) => { if (opt && opt.signal) opt.signal.addEventListener('abort', () => rej(new Error('abgebrochen'))); });
    }
    if (status === 'netz') return Promise.reject(new TypeError('Failed to fetch'));
    if (url === '/api/admin-tools/active') {
      // Person der Sitzung (Schlüssel wie userKey in pdh-boot); o.sessionUser null = Feld fehlt (älterer Server)
      const su = o.sessionUser === undefined ? 'p1' : (typeof o.sessionUser === 'function' ? o.sessionUser() : o.sessionUser);
      json = { active: o.adminBusy ? !!o.adminBusy() : false, now: clock + skew };
      if (su !== null) json.user = su;
      // Beginn der Sitzung (Sekunden): Vorgabe = eben angemeldet; o.sessionSince null = Feld fehlt
      const ss = o.sessionSince === undefined ? Math.floor((clock + skew) / 1000) : (typeof o.sessionSince === 'function' ? o.sessionSince() : o.sessionSince);
      if (ss !== null) json.since = ss;
      const ok = o.session === undefined ? true : (typeof o.session === 'function' ? o.session() : o.session);
      if (!ok) { redirected = true; json = null; } // ohne Sitzung leitet authMiddleware zur Anmeldeseite um (200, HTML)
    }
    return Promise.resolve({ status, ok: status < 400, redirected, json: async () => { if (json === null) throw new Error('HTML'); return json; } });
  };
  // o.holdSession: Antworten der Probe der Sitzung (zum Zeitpunkt der Anfrage erzeugt, Serverzeit inbegriffen) werden
  // zurückgehalten, bis w.release() sie nacheinander freigibt
  const fetch = (url, opt) => {
    if (url === '/api/admin-tools/active' && o.holdSession) {
      const p = fetchNow(url, opt);
      return new Promise(res => { w.held.push(() => res(p)); });
    }
    return fetchNow(url, opt);
  };
  function CustomEvent(type, init) { this.type = type; this.detail = init && init.detail; }
  wins.push(w);
  new Function('window', 'document', 'location', 'fetch', 'BroadcastChannel', 'CustomEvent', 'Date', script)(
    win, w.doc, location, fetch, Chan, CustomEvent, FakeDate);
  // Ereignis an Fenster bzw. Dokument; isTrusted wie bei echter Bedienung, sonst ausdrücklich false
  const mk = (type, extra) => Object.assign({ type, isTrusted: true, target: w.main, clientX: 0, clientY: 0,
    preventDefault() { this.prevented = true; }, stopImmediatePropagation() { this.stopped = true; }, stopPropagation() {} }, extra);
  w.fire = (type, extra) => { const e = mk(type, extra); (w.winL[type] || []).forEach(f => f(e)); return e; };
  w.fireDoc = (type, extra) => { const e = mk(type, extra); (w.docL[type] || []).forEach(f => f(e)); return e; };
  w.layer = () => body.children.find(c => /(^| )pdh-saver-layer( |$)/.test(c.className)) || null;
  w.local = () => { const l = w.layer(); return !!l && / pdh-saver-local/.test(l.className); };
  w.release = async () => { const f = w.held.shift(); if (f) f(); await flush(); };
  w.starts = () => w.calls.filter(c => c.url === '/schoner/start');
  w.type = (f, v) => { if (!w.fields.includes(f)) w.fields.push(f); f.value = v; w.fire('input', { target: f }); };
  w.dirtyKeys = () => [...local.keys()].filter(k => k.startsWith('pdh-saver-dirty:'));
  return w;
}

// Uhr weiterdrehen (in 100-ms-Schritten): Nachrichten zustellen, fällige Zeitgeber laufen lassen, Versprechen abwarten.
async function step(ms) {
  const end = clock + ms;
  while (clock < end) {
    clock += 100;
    for (const w of wins) {
      if (w.asleep) continue;
      while (w.inbox.length) { const [c, data] = w.inbox.shift(); if (c.onmessage) c.onmessage({ data }); }
      for (const t of w.timers.slice()) {
        if (t.at <= clock && w.timers.includes(t)) {
          if (t.every) t.at = clock + t.every; else w.timers.splice(w.timers.indexOf(t), 1);
          t.f();
        }
      }
    }
    await flush();
  }
}
// bis zur ersten Anfrage /schoner/start eines Fensters (höchstens ms)
async function until(w, ms, pred) {
  const end = clock + ms;
  while (clock < end && !(pred ? pred() : w.starts().length)) await step(100);
}

const JUMP = 'pdh-saver-sprung';
// Leitstand im neuen Rahmen: Seite ohne eigenen Schoner
const board = (name, tab) => open(name, { board: true, path: '/leitstand', tab });
// Seite, die nach 20 s zum Ziel springt; liefert den sessionStorage des Tabs, das Ziel ist noch nicht geladen
async function jumpTo(target) {
  const a = open('S', { jump: 20, idleTarget: target });
  await step(21000);
  eq('Sprung', a.assigned, target);
  wins = wins.filter(x => x !== a);
  return a.tab;
}
// Eingebetteter Rahmen derselben Herkunft mit eigenen Feldern; Ereignisse darin erreichen die Hülle nicht
function frameIn(w) {
  const ls = {}, fields = [], inner = [];
  const doc = { addEventListener: (t, f) => { (ls[t] = ls[t] || []).push(f); }, querySelectorAll: s => (s === 'input, select, textarea' ? fields : s === 'iframe' ? inner : []) };
  const fr = { tagName: 'IFRAME', contentDocument: doc, contentWindow: {}, fields, inner,
    fire: (type, extra) => { (ls[type] || []).forEach(f => f(Object.assign({ type, isTrusted: true, target: { ownerDocument: doc }, clientX: 0, clientY: 0 }, extra))); } };
  fr.win = fr.contentWindow;
  w.frames.push(fr);
  return fr;
}
// pdhWatchInput aus pdh-app.js (Eingaben in eingebetteten Rahmen), verbunden wie dort: nur mit laufendem Schoner
const app = fs.readFileSync(path.join(path.dirname(process.argv[2]), 'pdh-app.js'), 'utf8').replace(/\r/g, '');
const watchSrc = (app.match(/\n  function pdhWatchInput\(note\)\{[\s\S]*?\n  \}\n/) || [])[0];
function watchInput(w) {
  if (!w.win.PDH_BOOT.saver.on || typeof w.win.pdhSaverActive !== 'function') return;
  new Function('window', 'document', 'setTimeout', 'note', watchSrc + 'pdhWatchInput(note);')(w.win, w.doc, w.win.setTimeout, w.win.pdhSaverInput);
}

const fails = [];
let name = '';
const eq = (what, got, want) => { if (String(got) !== String(want)) fails.push(name + ', ' + what + ': ' + got + ' – erwartet: ' + want); };
const frageAt = from => { const f = sent.filter(s => s.from === from && s.m.t === 'frage').pop(); return f ? f.at : NaN; };

const cases = {
  // W1: auch „abmelden“ wartet die 2 s auf Antworten
  'allein, alles gespeichert: abmelden nach 2 s': async () => {
    const a = open('A');
    await step(59000);
    eq('vor Ablauf', a.starts().length, 0);
    await until(a, 10000);
    eq('Abmelden', JSON.stringify(a.starts()[0] && a.starts()[0].body), '{"gesperrt":false}');
    eq('wartet 2 s', a.starts()[0].at - frageAt('A') >= 2000, true);
    await step(200);
    eq('Seite verworfen', a.replaced, '/schoner');
  },
  'zwei Fenster gespeichert: beide abgemeldet, nach 2 s': async () => {
    const a = open('A'), b = open('B');
    await until(a, 70000);
    eq('Anführer A', a.starts().length + '/' + b.starts().length, '1/0');
    eq('Abmelden', a.starts()[0].body.gesperrt, false);
    eq('wartet 2 s', a.starts()[0].at - frageAt('A') >= 2000, true);
    await step(500);
    eq('A verworfen', a.replaced, '/schoner');
    eq('B verworfen', b.replaced, '/schoner');
  },
  // W1: schlafender Reiter mit Eingabe (Herzschlag länger als 70 s her) → sperren
  'schlafendes Fenster mit Eingabe: sperren': async () => {
    const a = open('A', { idle: 300 }), b = open('B', { idle: 300 });
    await step(1000);
    b.type(field(), 'halb getippt');
    await step(1000);
    b.asleep = true;
    await until(a, 400000);
    eq('Sperren', a.starts()[0] && a.starts()[0].body.gesperrt, true);
    await step(500);
    eq('A nicht verworfen', a.replaced, null);
    eq('A Ebene', !!a.layer(), true);
    b.asleep = false;
    await step(500);
    eq('B nicht verworfen', b.replaced, null);
    eq('B Ebene', !!b.layer(), true);
  },
  'Eintrag ohne lebendes Fenster: sperren': async () => {
    local.set('pdh-saver-dirty:abgestuerzt', String(clock - 3600000));
    const a = open('A');
    await until(a, 70000);
    eq('Sperren', a.starts()[0] && a.starts()[0].body.gesperrt, true);
  },
  'Eintrag älter als eine Anmeldung: verfällt': async () => {
    local.set('pdh-saver-dirty:uralt', String(clock - 25 * 3600000));
    const a = open('A');
    await until(a, 70000);
    eq('Abmelden', a.starts()[0] && a.starts()[0].body.gesperrt, false);
    eq('Eintrag weg', local.has('pdh-saver-dirty:uralt'), false);
  },
  'Eintrag kommt und geht mit der Eingabe': async () => {
    const a = open('A');
    const f = field();
    a.type(f, 'x');
    eq('nach Eingabe', a.dirtyKeys().length, 1);
    f.value = '';
    await step(6000);
    eq('gespeichert', a.dirtyKeys().length, 0);
    a.type(f, 'y');
    a.fire('pagehide');
    eq('Fenster zu', a.dirtyKeys().length, 0);
  },
  'zwei Fenster, eines mit Eingabe wach: sperren, beide': async () => {
    const a = open('A'), b = open('B');
    await step(1000);
    b.type(field(), 'x');
    await until(a, 70000);
    eq('Sperren', a.starts()[0].body.gesperrt, true);
    await step(500);
    eq('Ebenen', !!a.layer() + '/' + !!b.layer(), 'true/true');
    eq('nichts verworfen', a.replaced + '/' + b.replaced, 'null/null');
  },
  // W3: Formular ohne method zählt als Arbeit
  'Formular ohne method: sperren statt abmelden': async () => {
    const a = open('A');
    a.type(field(form({})), 'Benutzername');
    await until(a, 70000);
    eq('Sperren', a.starts()[0] && a.starts()[0].body.gesperrt, true);
  },
  'Filter (method=get, hx-get, role=search): abmelden': async () => {
    const a = open('A');
    a.type(field(form({ method: 'GET' })), 'pumpe');
    a.type(field(form({ 'hx-get': '/x' })), 'pumpe');
    a.type(field(form({ role: 'search' })), 'pumpe');
    a.type(field(null, { closest: s => (s.indexOf('role="search"') >= 0 ? {} : null) }), 'pumpe');
    await until(a, 70000);
    eq('Abmelden', a.starts()[0] && a.starts()[0].body.gesperrt, false);
  },
  // W2: Bildlauf und Ereignisse aus Skripten halten die Anmeldung nicht am Leben
  'Bildlauf aus Skripten: Leerlauf läuft ab': async () => {
    const a = open('A');
    for (let i = 0; i < 7; i++) {
      await step(10000);
      a.fireDoc('scroll');
      a.fire('wheel', { isTrusted: false });
      a.fire('keydown', { isTrusted: false });
      a.fire('pointermove', { isTrusted: false, clientX: 500 * i, clientY: 500 * i });
    }
    eq('Schoner trotzdem', a.starts().length, 1);
  },
  'echte Bedienung verschiebt den Ablauf': async () => {
    const a = open('A');
    await step(50000);
    a.fire('wheel');
    await step(55000);
    eq('noch nicht', a.starts().length, 0);
    await until(a, 10000);
    eq('dann doch', a.starts().length, 1);
  },
  // Antworten von /schoner/start
  'start 200 gesperrt: Ebene, Seite inert, nichts verworfen': async () => {
    const a = open('A');
    a.type(field(), 'x');
    await until(a, 70000);
    await step(200);
    eq('Ebene', a.layer() && a.layer().children[0].src, '/schoner?ebene=1');
    eq('inert', a.main.inert, true);
    eq('verworfen', a.replaced, null);
    eq('Ereignis', a.events.join(','), 'start');
  },
  // G3: 401 gilt für den ganzen Browser (gemeinsames Cookie): alle Fenster bekommen die Ebene, nichts wird verworfen
  'start 401: Ebene in allen Fenstern, nichts verworfen': async () => {
    const a = open('A', { start: 401 }), b = open('B');
    await until(a, 70000);
    await step(500);
    eq('Ebene A', !!a.layer(), true);
    eq('A verworfen', a.replaced, null);
    eq('Ebene B', !!b.layer(), true);
    eq('B verworfen', b.replaced, null);
    eq('start im Kanal gesperrt', sent.filter(s => s.m.t === 'start').map(s => s.m.gesperrt).join(), 'true');
  },
  'lokale Ebene, 401 im anfragenden Fenster: auch das andere Fenster wechselt zur Ebene des Servers': async () => {
    let status = 503;
    const a = open('A', { start: () => status }), b = open('B');
    a.type(field(), 'x');
    await until(a, 130000, () => a.local() && b.local());
    eq('beide lokal', a.local() + '/' + b.local(), 'true/true');
    status = 401;
    await until(a, 90000, () => !a.local());
    await step(500);
    eq('A Rahmen', a.layer() && a.layer().children[0].src, '/schoner?ebene=1');
    eq('B Rahmen', b.layer() && b.layer().children[0].src, '/schoner?ebene=1');
    eq('nichts verworfen', a.replaced + '/' + b.replaced, 'null/null');
  },
  // G3: Die lokale Ebene löst sich über "entsperrt" nur, wenn die Sitzung nach dem Sperrbeginn neu bestätigt wurde
  'lokale Ebene und ende/entsperrt: alte Sitzung derselben Person entsperrt nicht': async () => {
    let since = Math.floor(clock / 1000) - 600;
    const a = open('A', { start: 503, sessionSince: () => since }), b = open('B', { start: 503 });
    a.type(field(), 'x');
    await until(a, 130000, () => a.local());
    await step(300);
    b.chans[0].postMessage({ t: 'ende', grund: 'entsperrt' });
    await step(500);
    eq('alte Sitzung: bleibt lokal gesperrt', a.local() && a.main.inert, true);
    since = Math.floor(clock / 1000) + 1;
    b.chans[0].postMessage({ t: 'ende', grund: 'entsperrt' });
    await step(500);
    eq('neue Sitzung: entsperrt', !!a.layer(), false);
  },
  'lokale Ebene und ende/entsperrt: Sitzung ohne Beginn entsperrt nicht': async () => {
    const a = open('A', { start: 503, sessionSince: null }), b = open('B', { start: 503 });
    a.type(field(), 'x');
    await until(a, 130000, () => a.local());
    b.chans[0].postMessage({ t: 'ende', grund: 'entsperrt' });
    await step(500);
    eq('bleibt lokal gesperrt', a.local(), true);
  },
  'start 403: kein Schoner, Abmelden nach der alten Wartezeit': async () => {
    const a = open('A', { start: 403, idleMinutes: 30 });
    await until(a, 70000);
    await step(500);
    eq('keine Ebene', !!a.layer(), false);
    await step(27 * 60000);
    eq('vor 30 min', a.assigned, null);
    await step(3 * 60000 + 2000);
    eq('nach 30 min', a.assigned, '/logout');
    eq('nur ein Versuch', a.starts().length, 1);
  },
  'start 409 mit Rücksprung: springt zum Ziel statt abzumelden': async () => {
    const a = open('A', { start: 409, idleMinutes: 0, idleTarget: '/global', idleJumpMinutes: 20 });
    await until(a, 70000);
    await step(17 * 60000);
    eq('vor 20 min', a.assigned, null);
    await step(3 * 60000 + 2000);
    eq('nach 20 min', a.assigned, '/global');
  },
  'start 403 mit Rücksprung (Kurz-, Override-, Geräte-, Terminalsitzung): meldet ab, springt nie': async () => {
    const a = open('A', { start: 403, idleMinutes: 30, idleTarget: '/global', idleJumpMinutes: 20 });
    await until(a, 70000);
    await step(27 * 60000);
    eq('kein Sprung nach 20 min', a.assigned, null);
    await step(3 * 60000 + 2000);
    eq('nach 30 min', a.assigned, '/logout');
  },
  'start 409 mit Rücksprung und Administrator-Werkzeugen: wartet, dann Sprung': async () => {
    let busy = false;
    const a = open('A', { start: 409, idleMinutes: 30, idleTarget: '/global', idleJumpMinutes: 5, isAdmin: true, adminBusy: () => busy });
    await until(a, 70000);
    eq('Start', a.starts().length, 1);
    busy = true;
    await step(10 * 60000);
    eq('Werkzeuge offen: bleibt', a.assigned, null);
    busy = false;
    await step(6 * 60000);
    eq('danach Sprung', a.assigned, '/global');
  },
  'start 409 mit Rücksprung, schon am Ziel: bleibt angemeldet': async () => {
    const a = open('A', { start: 409, idleMinutes: 30, idleTarget: '/tickets', idleJumpMinutes: 20 });
    await until(a, 70000);
    await step(65 * 60000);
    eq('weder Sprung noch Abmeldung', a.assigned, null);
  },
  'start 409 aus der lokalen Sperre: nie Rücksprung, sondern Abmelden': async () => {
    let status = 503;
    const a = open('A', { start: () => status, idleMinutes: 30, idleTarget: '/global', idleJumpMinutes: 20 });
    await until(a, 130000, () => a.local());
    status = 409;
    await step(32 * 60000);
    eq('Abmelden', a.assigned, '/logout');
  },
  'start 409 mit Administrator-Werkzeugen: wartet, dann ab': async () => {
    let busy = true;
    const a = open('A', { start: 409, idleMinutes: 5, isAdmin: true, adminBusy: () => busy });
    // Leerlauf 60 s, aber Werkzeuge offen: kein Start
    await step(3 * 60000);
    eq('Werkzeuge offen', a.starts().length, 0);
    busy = false;
    await until(a, 3 * 60000);
    eq('Start', a.starts().length, 1);
    busy = true;
    await step(10 * 60000);
    eq('Werkzeuge offen: bleibt', a.assigned, null);
    busy = false;
    await step(6 * 60000);
    eq('danach ab', a.assigned, '/logout');
  },
  'start 503: erneut nach 5 s, dann steigend': async () => {
    let status = 503;
    const a = open('A', { start: () => status });
    await until(a, 70000);
    const t1 = a.starts()[0].at;
    await until(a, 30000, () => a.starts().length >= 2);
    eq('zweiter Versuch nach höchstens 8 s', a.starts()[1].at - t1 <= 8000, true);
    eq('nach zwei Fehlern keine Ebene', !!a.layer(), false);
    await until(a, 60000, () => a.starts().length >= 3);
    eq('dritter später', a.starts()[2].at - a.starts()[1].at > a.starts()[1].at - t1, true);
    eq('nach drei Fehlern lokal gesperrt (F3)', a.local(), true);
    status = 200;
    await until(a, 90000, () => a.replaced !== null);
    await step(200);
    eq('klappt dann', a.replaced, '/schoner');
  },
  // F5: Liegt am Server schon eine Sperre (zweites Fenster war schneller), sperrt auch dieses – trotz „abmelden“
  'start 200 meldet gesperrt: Sperre statt abmelden': async () => {
    const a = open('A', { startJson: () => ({ ok: true, gesperrt: true }) }), b = open('B');
    await until(a, 70000);
    await step(500);
    eq('entschieden: abmelden', a.starts()[0].body.gesperrt, false);
    eq('A gesperrt, nicht verworfen', !!a.layer() + '/' + a.replaced, 'true/null');
    eq('B gesperrt, nicht verworfen', !!b.layer() + '/' + b.replaced, 'true/null');
    eq('Kanal sagt gesperrt', sent.filter(s => s.m.t === 'start').map(s => s.m.gesperrt).join(), 'true');
  },
  'start 200 ohne lesbare Antwort: eigene Entscheidung': async () => {
    const a = open('A', { startJson: () => null });
    a.type(field(), 'x');
    await until(a, 70000);
    await step(500);
    eq('gesperrt', !!a.layer() + '/' + a.replaced, 'true/null');
  },
  // F3: Frist 15 s – eine hängende Anfrage hält den Schoner nicht auf
  'start hängt: nach 15 s abgebrochen, neuer Versuch': async () => {
    const a = open('A', { start: 'hang' });
    await until(a, 70000);
    const t1 = a.starts()[0].at;
    await until(a, 60000, () => a.starts().length >= 2);
    const gap = a.starts()[1] ? a.starts()[1].at - t1 : NaN;
    eq('zweiter Versuch nach Frist + 5 s Abstand + 2 s Frage', gap >= 15000 + 5000 && gap <= 15000 + 5000 + 3000, true);
    await until(a, 120000, () => a.starts().length >= 3);
    eq('dritter Versuch', a.starts().length >= 3, true);
  },
  // G1: Die Frist gilt bis zum Ende des Körpers
  'Körper der Start-Antwort hängt: Frist, dann lokale Ebene': async () => {
    const a = open('A', { start: 'bodyhang' });
    await until(a, 70000);
    const t1 = a.starts()[0].at;
    await until(a, 60000, () => a.starts().length >= 2);
    eq('zweiter Versuch nach der Frist', a.starts().length >= 2 && a.starts()[1].at - t1 >= 15000, true);
    await until(a, 200000, () => a.local());
    eq('lokale Ebene', a.local(), true);
  },
  'Körper der Werkzeug-Probe hängt: Entscheidung geht nach 15 s weiter': async () => {
    const a = open('A', { isAdmin: true, adminBodyHang: true });
    await until(a, 90000);
    eq('Start nach der Frist', a.starts().length, 1);
  },
  'Probe der Werkzeuge hängt: Entscheidung geht nach 15 s weiter': async () => {
    const a = open('A', { isAdmin: true, adminHang: true });
    await until(a, 90000);
    eq('Start nach der Frist', a.starts().length, 1);
  },
  // F3: drei Fehler (Netz, 5xx, Frist) → Ebene lokal in allen Fenstern, Seite inert, keine Taste löst sie
  'drei Fehler: lokale Ebene in allen Fenstern, Tasten lösen nichts': async () => {
    const a = open('A', { start: 'netz' }), b = open('B');
    b.type(field(), 'halb getippt');
    await until(a, 130000, () => a.starts().length >= 3);
    await step(300);
    eq('A lokal', a.local(), true);
    eq('A ohne Rahmen', a.layer() && a.layer().children[0].tagName, 'P');
    eq('A Text', a.layer() && a.layer().children[0].textContent, 'PDH nicht erreichbar – gesperrt');
    eq('A inert', a.main.inert, true);
    eq('A Titel', a.doc.title, 'Bildschirmschoner');
    eq('A Druck', a.doc.documentElement.classList.contains('pdh-saver-on'), true);
    eq('B lokal', b.local(), true);
    eq('B inert', b.main.inert, true);
    eq('nichts verworfen', a.replaced + '/' + b.replaced, 'null/null');
    a.fire('keydown', { key: 'Escape' });
    b.fire('keydown', { key: 'Enter' });
    b.fire('pointerdown');
    await step(1000);
    eq('Tasten lösen nichts', a.local() + '/' + b.local(), 'true/true');
  },
  // G2: Die 60-Sekunden-Grenze hat einen eigenen Ausloeser – auch eine haengende Folgeanfrage haelt die lokale Ebene
  // nicht ueber 60 s nach dem ersten Versuch hinaus auf
  'hängende Folgeanfragen: lokale Ebene spätestens 60 s nach dem ersten Versuch': async () => {
    const a = open('A', { start: 'hang' });
    await until(a, 70000);
    const t1 = a.starts()[0].at;
    await until(a, 120000, () => a.local());
    eq('lokal', a.local(), true);
    eq('spaetestens 62 s nach dem ersten Versuch', clock - t1 <= 62000, true);
  },
  // G2: Nach 403/409 aus der lokalen Ebene keine endlosen Startversuche mehr
  'lokale Ebene, dann 403: keine weiteren Startversuche': async () => {
    let status = 503;
    const a = open('A', { start: () => status });
    await until(a, 130000, () => a.local());
    status = 403;
    await step(70000);
    const n = a.starts().length;
    await step(10 * 60000);
    eq('keine weiteren Versuche', a.starts().length - n <= 1, true);
    eq('weiter lokal', a.local(), true);
  },
  // F3: Versuche in der lokalen Ebene im Abstand 5–60 s, nur ein Fenster fragt
  'lokale Ebene: Versuche 5–60 s, nur der Anführer': async () => {
    const a = open('A', { start: 503 }), b = open('B', { start: 503 });
    await until(a, 130000, () => a.local());
    const from = clock;
    await step(10 * 60000);
    const at = a.starts().filter(c => c.at >= from).map(c => c.at);
    eq('B fragt nicht', b.starts().length, 0);
    eq('Versuche in 10 min', at.length >= 9 && at.length <= 16, true);
    let ok = true;
    for (let i = 1; i < at.length; i++) { const d = at[i] - at[i - 1]; if (d < 5000 || d > 60000 + 1000) ok = false; }
    eq('Abstand 5–60 s', ok, true);
    eq('weiter lokal', a.local() + '/' + b.local(), 'true/true');
  },
  // F3: später Erfolg → normaler Ablauf (Ebene des Servers, Eingaben bleiben), in allen Fenstern
  'lokale Ebene, dann Start gelingt: Ebene des Servers': async () => {
    let status = 'hang';
    const a = open('A', { start: () => status }), b = open('B');
    a.type(field(), 'x');
    await until(a, 200000, () => a.local());
    await step(300);
    eq('lokal', a.local() + '/' + b.local(), 'true/true');
    status = 200;
    await until(a, 90000, () => !a.local());
    await step(300);
    eq('A Rahmen', a.layer() && a.layer().children[0].src, '/schoner?ebene=1');
    eq('B Rahmen', b.layer() && b.layer().children[0].src, '/schoner?ebene=1');
    eq('gesperrt gestartet', a.starts().pop().body.gesperrt, true);
    eq('nichts verworfen', a.replaced + '/' + b.replaced, 'null/null');
    eq('A inert', a.main.inert, true);
  },
  // F3: 401 aus der lokalen Ebene → Ebene des Servers (Anmeldung), nichts verworfen
  'lokale Ebene, dann 401: Anmeldung': async () => {
    let status = 502;
    const a = open('A', { start: () => status });
    a.type(field(), 'x');
    await until(a, 130000, () => a.local());
    status = 401;
    await until(a, 90000, () => !a.local());
    await step(300);
    eq('Rahmen', a.layer() && a.layer().children[0].src, '/schoner?ebene=1');
    eq('nichts verworfen', a.replaced, null);
  },
  // F3: Wer tippt, wird nicht gesperrt – eine Eingabe bricht ab, die Fehler zählen neu
  'Eingabe zwischen den Fehlern: keine lokale Ebene': async () => {
    const a = open('A', { start: 503 });
    await until(a, 70000, () => a.starts().length >= 2);
    a.type(field(), 'x');
    await step(50000);
    eq('keine Ebene', !!a.layer(), false);
    const n = a.starts().length;
    await until(a, 80000, () => a.starts().length >= n + 2);
    eq('nach neuem Leerlauf zwei Fehler: noch keine Ebene', !!a.layer(), false);
  },
  'Eingabe während der hängenden Anfrage: keine lokale Ebene': async () => {
    const a = open('A', { start: 'hang' });
    await until(a, 70000, () => a.starts().length >= 2);
    await until(a, 30000, () => a.starts().length >= 3);
    await step(5000);
    a.type(field(), 'x');
    await step(15000);
    eq('keine Ebene', !!a.layer(), false);
  },
  // Kanal: Entsperren, neue Anmeldung, K2, K3
  'ende/entsperrt: Ebene weg, Klick verschluckt, Skript-Klick nicht': async () => {
    const a = open('A'), b = open('B');
    a.type(field(), 'x');
    await until(a, 70000);
    await step(500);
    eq('B gesperrt', !!b.layer(), true);
    b.chans[0].postMessage({ t: 'ende', grund: 'entsperrt' });
    await step(200);
    eq('A Ebene weg', !!a.layer(), false);
    eq('A nicht inert', a.main.inert, false);
    eq('Klick der Entsperr-Eingabe verschluckt', !!a.fire('click').stopped, true);
    eq('Skript-Klick läuft durch', !!a.fire('click', { isTrusted: false }).stopped, false);
    a.fire('pointerdown');
    eq('neue Eingabe läuft durch', !!a.fire('click').stopped, false);
  },
  // N1: Uhr während der 2 s zurückgestellt – entschieden wird trotzdem nach 2 s (gemessen mit performance.now)
  'Uhr zurückgestellt: Entscheidung nach 2 s': async () => {
    const a = open('A');
    await until(a, 70000, () => !isNaN(frageAt('A')));
    const f = frageAt('A');
    skew = -60000;
    await until(a, 10000);
    eq('start nach höchstens 3 s', a.starts().length > 0 && a.starts()[0].at - f <= 3000, true);
  },
  // K1: Entsperren über den Kanal nur mit gültiger Sitzung (geprüft wird leise am Server)
  'ende/entsperrt ohne Sitzung: bleibt gesperrt': async () => {
    let session = true;
    const a = open('A', { session: () => session }), b = open('B');
    a.type(field(), 'x');
    await until(a, 70000);
    await step(500);
    eq('A gesperrt', !!a.layer(), true);
    session = false;
    b.chans[0].postMessage({ t: 'ende', grund: 'entsperrt' });
    await step(500);
    eq('Sitzung geprüft', a.calls.some(c => c.url === '/api/admin-tools/active'), true);
    eq('A bleibt gesperrt', !!a.layer(), true);
    eq('A noch inert', a.main.inert, true);
    session = true;
    b.chans[0].postMessage({ t: 'ende', grund: 'entsperrt' });
    await step(500);
    eq('mit Sitzung entsperrt', !!a.layer(), false);
  },
  // K6: Fenstertitel während des Schoners, danach wieder der alte; K4: Drucken zeigt die Seite darunter nicht
  'Titel und Druck während der Sperre': async () => {
    const a = open('A'), b = open('B');
    a.type(field(), 'x');
    await until(a, 70000);
    await step(500);
    eq('Titel gesperrt', a.doc.title, 'Bildschirmschoner');
    eq('Druck-Kennzeichen', a.doc.documentElement.classList.contains('pdh-saver-on'), true);
    b.chans[0].postMessage({ t: 'ende', grund: 'entsperrt' });
    await step(500);
    eq('Titel zurück', a.doc.title, 'Tickets');
    eq('Druck-Kennzeichen weg', a.doc.documentElement.classList.contains('pdh-saver-on'), false);
  },
  // K5: Die Marke der Anmeldeseite zählt nur auf einer Seite mit angemeldeter Person
  'Anmeldemarke ohne Anmeldung: nichts verworfen': async () => {
    const a = open('A');
    a.type(field(), 'x');
    await until(a, 70000);
    await step(500);
    open('Gast', { guest: true, loginMark: clock - 1000 });
    await step(500);
    eq('kein ende/anmeldung', sent.some(s => s.from === 'Gast' && s.m.t === 'ende'), false);
    eq('A nicht verworfen', a.replaced, null);
    open('C', { loginMark: clock - 1000 });
    await step(500);
    eq('mit Anmeldung verworfen', a.replaced, '/login');
  },
  // F6: Entsperren über den Kanal nur, wenn die Sitzung derselben Person gehört; eine andere Person → verwerfen
  'ende/entsperrt mit Sitzung einer anderen Person: verwerfen, nie entsperren': async () => {
    let who = 'p1';
    const a = open('A', { sessionUser: () => who }), b = open('B');
    a.type(field(), 'x');
    await until(a, 70000);
    await step(500);
    eq('A gesperrt', !!a.layer(), true);
    who = 'p2';
    b.chans[0].postMessage({ t: 'ende', grund: 'entsperrt' });
    await step(500);
    eq('nicht entsperrt', !!a.layer() && a.main.inert, true);
    eq('verworfen', a.replaced, '/login');
  },
  'ende/entsperrt ohne Angabe der Person: bleibt gesperrt': async () => {
    const a = open('A', { sessionUser: null }), b = open('B');
    a.type(field(), 'x');
    await until(a, 70000);
    await step(500);
    b.chans[0].postMessage({ t: 'ende', grund: 'entsperrt' });
    await step(500);
    eq('gesperrt', !!a.layer() && a.main.inert, true);
    eq('nicht verworfen', a.replaced, null);
  },
  'lokale Ebene und ende/entsperrt: nur mit Sitzung derselben Person': async () => {
    // Die Sitzung des Browsers gehört p2 (gemeinsam für alle Fenster); A wurde unter p1 geladen, B und C unter p2.
    const who = 'p2';
    const a = open('A', { start: 503, userKey: 'p1', sessionUser: () => who }),
      b = open('B', { start: 503, userKey: 'p2', sessionUser: () => who }), c = open('C', { start: 503, userKey: 'p2', sessionUser: () => who });
    a.type(field(), 'x');
    await until(a, 130000, () => a.local());
    await step(2000); // eine neue Anmeldung kommt nie in derselben Sekunde wie die Sperre
    eq('alle lokal', a.local() + '/' + b.local() + '/' + c.local(), 'true/true/true');
    c.chans[0].postMessage({ t: 'ende', grund: 'entsperrt' });
    await step(500);
    eq('andere Person: verworfen', a.replaced, '/login');
    eq('B (dieselbe Person) entsperrt', !!b.layer(), false);
  },
  // G5: Eine verspätete Antwort der Personenprüfung gehört zu der Sperre, für die sie begann – eine spätere löst sie nie
  'verspätete Prüfung einer früheren Sperre löst die spätere nicht': async () => {
    const a = open('A', { holdSession: true }), b = open('B');
    a.type(field(), 'x');
    await until(a, 70000);
    await step(500);
    eq('A gesperrt', !!a.layer(), true);
    b.chans[0].postMessage({ t: 'ende', grund: 'entsperrt' });
    b.chans[0].postMessage({ t: 'ende', grund: 'entsperrt' });
    await step(300);
    eq('zwei Prüfungen unterwegs', a.held.length, 2);
    await a.release(); // die erste entsperrt
    eq('A entsperrt', !!a.layer(), false);
    b.chans[0].postMessage({ t: 'start', gesperrt: true }); // neue Sperre
    await step(300);
    eq('A wieder gesperrt', !!a.layer(), true);
    await a.release(); // die verspätete zweite Prüfung gehört zur früheren Sperre
    await step(300);
    eq('neue Sperre bleibt', !!a.layer() && a.main.inert, true);
  },
  // J3: Je Fenster läuft höchstens ein Start – auch die Meldung eines anderen Fensters (lokal) startet keinen zweiten
  'offener Start, dann Meldung "lokal" eines anderen Fensters: kein zweiter Start': async () => {
    const a = open('A', { start: 'hang' }), b = open('B');
    await until(a, 70000);
    eq('ein Start offen', a.starts().length, 1);
    b.chans[0].postMessage({ t: 'lokal', gesperrt: true });
    await step(8000);
    eq('lokale Ebene', a.local(), true);
    eq('kein zweiter Start, solange der erste offen ist', a.starts().length, 1);
  },
  // J4: Stoppt die lokale Ebene die Startversuche (403/409), bietet sie "Neu anmelden" an und gibt die Führung ab
  'lokale Ebene, dann 403: Knopf Neu anmelden, andere Fenster führen weiter': async () => {
    let status = 503;
    const a = open('A', { start: () => status }), b = open('B');
    await until(a, 130000, () => a.local() && b.local());
    status = 403;
    await until(a, 90000, () => a.layer() && a.layer().children.some(c => c.tagName === 'BUTTON'));
    const btn = a.layer().children.find(c => c.tagName === 'BUTTON');
    eq('Knopf', btn && btn.textContent, 'Neu anmelden');
    eq('Satz', a.layer().children.some(c => c.tagName === 'P' && /Bitte neu anmelden/.test(c.textContent)), true);
    if (btn) btn.click();
    eq('Anmeldung über Abmelden', a.assigned, '/logout');
    const n = a.starts().length;
    await step(120000);
    eq('A startet nicht mehr', a.starts().length, n);
    eq('B übernimmt die Führung', b.starts().length >= 1, true);
    eq('A wechselt auf die Ebene des Servers, wenn B durchkommt', a.layer() && a.layer().children[0].src, '/schoner?ebene=1');
  },
  // J5: Frisch ist eine Sitzung nur, wenn sie in Serverzeit nach dem Sperrbeginn ausgestellt wurde – auch bei verspäteter Probe
  'lokale Ebene und ende/entsperrt: Sitzung 5 s vor der Sperre, verspätete Probe: bleibt gesperrt': async () => {
    let since = 0;
    const a = open('A', { start: 503, holdSession: true, sessionSince: () => since }), b = open('B', { start: 503 });
    a.type(field(), 'x');
    await until(a, 130000, () => a.local());
    since = Math.floor(clock / 1000) - 5;
    b.chans[0].postMessage({ t: 'ende', grund: 'entsperrt' });
    await step(300);
    eq('Probe unterwegs', a.held.length, 1);
    await step(10000);
    await a.release();
    await step(300);
    eq('bleibt gesperrt', a.local() && a.main.inert, true);
  },
  // J6: Jeder Wechsel der Ebene ist eine neue Sperrnummer – eine Prüfung der lokalen Ebene löst die Ebene des Servers nie
  'verspätete Prüfung der lokalen Ebene löst die Ebene des Servers nicht': async () => {
    const a = open('A', { start: 503, holdSession: true }), b = open('B');
    a.type(field(), 'x');
    await until(a, 130000, () => a.local());
    b.chans[0].postMessage({ t: 'ende', grund: 'entsperrt' });
    await step(300);
    eq('Probe unterwegs', a.held.length, 1);
    b.chans[0].postMessage({ t: 'start', gesperrt: true });
    await step(300);
    eq('Ebene des Servers', a.layer() && a.layer().children[0].src, '/schoner?ebene=1');
    await a.release();
    await step(300);
    eq('bleibt gesperrt', !!a.layer() && a.main.inert, true);
  },
  'ende/anmeldung: gesperrte Fenster verwerfen': async () => {
    const a = open('A'), b = open('B');
    a.type(field(), 'x');
    await until(a, 70000);
    await step(500);
    b.chans[0].postMessage({ t: 'ende', grund: 'anmeldung' });
    await step(200);
    eq('A verworfen', a.replaced, '/login');
  },
  // F2: Nur ein gestartetes Skript meldet sich (pdhSaverActive) – daran schaltet pdh-app.js den Auto-Logout ab.
  'gestartet: pdhSaverActive gesetzt, ohne Schoner nicht': async () => {
    eq('gestartet', typeof open('A').win.pdhSaverActive, 'function');
    eq('ohne Schoner', typeof open('G', { guest: true }).win.pdhSaverActive, 'undefined');
  },
  // G6: Seiten mit eigenen Verbindungen (HMI) fragen, ob die Sperre jetzt liegt
  'pdhSaverLocked: wahr nur während der Sperre': async () => {
    const a = open('A');
    eq('vorher', a.win.pdhSaverLocked(), false);
    a.type(field(), 'x');
    await until(a, 70000);
    await step(500);
    eq('gesperrt', a.win.pdhSaverLocked(), true);
  },
  // Rücksprung vor dem Schoner: der Schoner kommt trotzdem genau nach der Wartezeit seit der letzten Bedienung
  'Rücksprung: springt, Schoner nicht später': async () => {
    const a = open('A', { jump: 20, idleTarget: '/' });
    const t0 = clock;
    await step(19000);
    eq('noch nicht', a.assigned, null);
    await step(2000);
    eq('gesprungen', a.assigned, '/');
    wins = wins.filter(x => x !== a);
    await step(2000); // Laden der neuen Seite
    const b = open('B', { jump: 20, idleTarget: '/', path: '/', tab: a.tab });
    await until(b, 70000);
    eq('kein zweiter Sprung', b.assigned, null);
    eq('Schoner nach 60 s', Math.abs(b.starts()[0].at - t0 - 62000) <= 2500, true);
    eq('Vermerk bleibt bis zum Verwerfen', b.tab.has(JUMP), true);
    await step(500);
    eq('Vermerk weg', b.tab.has(JUMP), false);
  },
  'Rücksprung: ab Werk aus, ohne Ziel nichts': async () => {
    const a = open('A', { idleTarget: '/' }), b = open('B', { jump: 20 });
    await step(50000);
    eq('ohne Zeit', a.assigned, null);
    eq('ohne Ziel', b.assigned, null);
  },
  'Rücksprung: nicht mit ungespeicherter Eingabe, Sperre wie eingestellt': async () => {
    const a = open('A', { jump: 20, idleTarget: '/' });
    a.type(field(), 'halb getippt');
    await until(a, 70000);
    eq('kein Sprung', a.assigned, null);
    eq('gesperrt', a.starts()[0].body.gesperrt, true);
  },
  'Rücksprung: Bedienung in einem anderen Fenster hält auf': async () => {
    const a = open('A', { jump: 20, idleTarget: '/' }), b = open('B', { idle: 60 });
    for (let i = 0; i < 6; i++) { await step(8000); b.fire('keydown'); }
    eq('kein Sprung', a.assigned, null);
  },
  // Der Leitstand selbst hat keinen Schoner; nach einem Sprung dorthin läuft er auf der Hülle
  'Rücksprung zum Leitstand: Schoner dort zur gewohnten Zeit, auch nach Neuladen': async () => {
    const a = open('A', { jump: 20, idleTarget: '/leitstand' });
    const t0 = clock;
    await step(21000);
    eq('gesprungen', a.assigned, '/leitstand');
    wins = wins.filter(x => x !== a);
    let l = board('L', a.tab);
    await step(15000);
    wins = wins.filter(x => x !== l); // der Leitstand lädt sich von selbst neu: zählt weiter
    l = board('L2', l.tab);
    eq('alter Auto-Logout aus', l.win.PDH_BOOT.saver.on, true);
    await until(l, 40000);
    eq('Schoner', Math.abs(l.starts()[0].at - t0 - 62000) <= 2500, true);
    eq('alles gespeichert: abmelden', l.starts()[0].body.gesperrt, false);
    await step(500);
    eq('verworfen', l.replaced, '/schoner');
    eq('Vermerk weg', l.tab.has(JUMP), false);
  },
  'Leitstand nach dem Sprung: Bedienung zählt neu; selbst geöffnet bleibt er stehen': async () => {
    const tab = await jumpTo('/leitstand');
    const l = board('L', tab), m = board('M');
    await step(20000);
    m.asleep = true;
    l.fire('keydown');
    const t1 = clock;
    await step(55000);
    eq('bedient', l.starts().length, 0);
    await until(l, 10000);
    eq('wieder Ruhe', Math.abs(l.starts()[0].at - t1 - 62000) <= 2500, true);
    eq('selbst geöffnet', m.starts().length + '/' + m.win.PDH_BOOT.saver.on, '0/false');
  },
  // Fund 1: gearbeitet wird im eingebetteten Rahmen; die Hülle selbst bekommt davon nichts mit
  'Leitstand nach dem Sprung: Bedienung im eingebetteten Rahmen zählt': async () => {
    const l = board('L', await jumpTo('/leitstand')), fr = frameIn(l);
    watchInput(l);
    await step(25000);
    fr.fire('keydown');
    const t1 = clock;
    await step(50000);
    eq('bedient', l.starts().length + '/' + l.replaced, '0/null');
    await until(l, 15000);
    eq('Ruhe seit der Bedienung', Math.abs(l.starts()[0].at - t1 - 62000) <= 2500, true);
  },
  'Leitstand nach dem Sprung: Bedienung im Rahmen im Rahmen zählt': async () => {
    const l = board('L', await jumpTo('/leitstand')), fr = frameIn(l);
    const deep = frameIn({ frames: fr.inner });
    watchInput(l);
    await step(25000);
    deep.fire('keydown');
    await step(50000);
    eq('bedient', l.starts().length, 0);
  },
  'Rücksprung: Zurückblättern setzt die Ruhe nicht zurück': async () => {
    const a = open('A', { jump: 20, idleTarget: '/' });
    await step(21000);
    eq('Sprung', a.assigned, '/');
    a.fire('pageshow', { persisted: true });
    await until(a, 45000);
    eq('Ruhe läuft weiter', a.starts().length, 1);
  },
  'Leitstand nach dem Sprung: Ungespeichertes im Rahmen sperrt, nichts verworfen': async () => {
    const l = board('L', await jumpTo('/leitstand')), fr = frameIn(l), f = field();
    watchInput(l);
    fr.fields.push(f);
    f.value = 'halb getippt';
    fr.fire('input', { target: f });
    await until(l, 70000);
    eq('gesperrt', l.starts()[0].body.gesperrt, true);
    await step(500);
    eq('Ebene', !!l.layer() + '/' + l.main.inert, 'true/true');
    eq('nichts verworfen', l.replaced + '/' + l.assigned, 'null/null');
  },
  'Ungespeichertes: Rahmen mit eigener Prüfung zählt, fremde Herkunft nicht, Fehler als ja': async () => {
    const a = open('A'), fr = frameIn(a);
    a.frames.push({ get contentDocument() { throw new Error('fremd'); } }, { contentDocument: null });
    eq('sauber', a.win.pdhSaverDirty(), false);
    fr.win.pdhDirtyChecks = [() => true];
    eq('eigene Prüfung', a.win.pdhSaverDirty(), true);
    fr.win.pdhDirtyChecks = [() => { throw new Error('x'); }];
    eq('Fehler', a.win.pdhSaverDirty(), true);
  },
  'Rücksprung: nicht mit Ungespeichertem in einem Rahmen': async () => {
    const a = open('A', { jump: 20, idleTarget: '/' });
    frameIn(a).fields.push(field(undefined, { value: 'x' }));
    await until(a, 70000);
    eq('kein Sprung', a.assigned, null);
    eq('gesperrt', a.starts()[0].body.gesperrt, true);
  },
  // Fund 3: Zielseite lädt erst nach Ablauf
  'Rücksprung: Zielseite lädt zu spät: Schoner sofort': async () => {
    for (const path of ['/', '/leitstand']) {
      const tab = await jumpTo(path);
      wins = [];
      await step(3600000);
      const b = path === '/' ? open('B', { path, tab }) : board('B', tab);
      await until(b, 5000);
      eq('sofort ' + path, b.starts().length, 1);
    }
  },
  'Rücksprung: Uhr zurückgestellt: Schoner sofort': async () => {
    const tab = await jumpTo('/');
    wins = [];
    skew = -3600000;
    const b = open('B', { path: '/', tab });
    await until(b, 5000);
    eq('sofort', b.starts().length, 1);
  },
  'Rücksprung: knapp vor Ablauf nicht mehr': async () => {
    const a = open('A', { jump: 20, idleTarget: '/' });
    a.timers.forEach(t => { t.at += 31000; }); // gedrosselt: erster Takt erst nach 32 s
    await until(a, 70000);
    eq('kein Sprung', a.assigned, null);
    eq('Schoner', a.starts().length, 1);
  },
  'Rücksprung: PDH antwortet nicht oder Anmeldung vorbei: nicht springen': async () => {
    const a = open('A', { jump: 20, idleTarget: '/', session: false });
    await step(50000);
    eq('ohne Anmeldung', a.assigned, null);
    wins = [];
    const b = open('B', { jump: 20, idleTarget: '/', adminHang: true });
    await step(50000);
    eq('keine Antwort', b.assigned, null);
  },
  'Rücksprung: Eingabe, während die Anfrage läuft: nicht springen': async () => {
    const a = open('A', { jump: 20, idleTarget: '/', holdSession: true });
    await step(21000);
    a.fire('keydown');
    await a.release();
    eq('kein Sprung', a.assigned, null);
  },
  // Fund 4: Vollbild, Video und Fokus eines Rahmens zählen nach dem Sprung nicht
  'Leitstand nach dem Sprung: Vollbild hält die Sperre nicht auf': async () => {
    for (const touched of [false, true]) {
      const l = board('L', await jumpTo('/leitstand'));
      if (touched) l.fire('keydown');
      let out = 0;
      l.doc.fullscreenElement = {};
      l.doc.exitFullscreen = () => { out++; l.doc.fullscreenElement = null; };
      await until(l, 70000);
      await step(500);
      eq('Schoner, bedient ' + touched, l.starts().length, 1);
      eq('Vollbild beendet', out, 1);
      wins = [];
    }
  },
  'Rücksprung: Zeiger in Ruhe, Fokus im Rahmen und Skripte zählen am Ziel nicht': async () => {
    const tab = await jumpTo('/');
    const t0 = clock;
    wins = [];
    const b = open('B', { path: '/', tab });
    watchInput(b);
    b.frames.push({ tagName: 'IFRAME', contentDocument: null });
    for (let i = 0; i < 3; i++) {
      await step(8000);
      b.doc.activeElement = b.frames[0];
      b.fire('blur');
      b.fireDoc('focusin', { target: b.frames[0] });
      b.fire('pointermove', { clientX: 400, clientY: 300 });
      b.fireDoc('pointermove', { clientX: 400, clientY: 300 });
      b.fire('keydown', { isTrusted: false });
    }
    await until(b, 30000);
    eq('nicht später', b.starts()[0].at - t0 <= 42500, true);
    wins = [];
    const c = open('C', { path: '/', tab: await jumpTo('/') });
    await step(20000);
    c.fire('pointermove', { clientX: 400, clientY: 300 });
    c.fire('pointermove', { clientX: 450, clientY: 300 });
    await step(50000);
    eq('echte Bewegung zählt', c.starts().length, 0);
    eq('Vermerk weg', c.tab.has(JUMP), false);
  },
  // Fund 6
  'Rücksprung: Bedienung, während der Sprung läuft: hier bleiben, Ruhe ab jetzt': async () => {
    const a = open('A', { jump: 20, idleTarget: '/' });
    await step(21000);
    eq('unterwegs', a.assigned, '/');
    a.fire('pointerdown');
    eq('angehalten', a.stops, 1);
    // war die neue Seite schon unterwegs: sie zählt ab der Bedienung, nicht ab dem Laden
    eq('Vermerk ab jetzt', JSON.parse(a.tab.get(JUMP)).at, clock);
    const t1 = clock, tab = new Map(a.tab);
    await step(4000);
    eq('Vermerk weg', a.tab.has(JUMP), false);
    wins = [];
    const b = open('B', { path: '/', tab });
    await until(b, 70000);
    eq('nicht später', b.starts()[0].at - t1 <= 62500, true);
  },
  'Rücksprung: Seite kommt nicht an: Schoner zur gewohnten Zeit': async () => {
    const a = open('A', { jump: 20, idleTarget: '/' });
    const t0 = clock;
    await until(a, 70000);
    eq('unterwegs', a.assigned, '/');
    eq('Schoner', Math.abs(a.starts()[0].at - t0 - 62000) <= 2500, true);
    eq('Sprung angehalten', a.stops >= 1, true);
  },
  'Rücksprung: anderes Fenster wird bedient, während das Ziel lädt: kein Schoner': async () => {
    const a = open('A', { jump: 20, idleTarget: '/' }), b = open('B');
    await step(21000);
    eq('unterwegs', a.assigned, '/');
    wins = [b];
    await step(38000);
    b.fire('keydown');
    await step(6000);
    const c = open('C', { path: '/', tab: a.tab });
    await step(10000);
    eq('kein Start', c.starts().length + b.starts().length, 0);
  },
  'Rücksprung: nach neuer Anmeldung und für eine andere Person gilt der Vermerk nicht': async () => {
    const mark = m => new Map([[JUMP, JSON.stringify(Object.assign({ at: clock - 50000, since: clock - 1000, idle: 60, wake: 'egal', lock: 600, user: 'p1' }, m))]]);
    const a = open('A', { tab: mark(), loginMark: clock - 1000 });
    await step(20000);
    eq('Anmeldung', a.starts().length, 0);
    wins = [];
    const b = open('B', { tab: mark(), userKey: 'p2' });
    await step(20000);
    eq('andere Person', b.starts().length, 0);
    wins = [];
    const c = board('C', mark({ used: true, at: clock - 700000, since: clock - 700000 }));
    eq('am Leitstand bedient, lange her', c.win.PDH_BOOT.saver.on + '/' + c.tab.has(JUMP), 'true/true');
    await until(c, 5000);
    eq('Schoner sofort', c.starts().length, 1);
    wins = [];
    const d = open('D', { tab: mark({ used: true }) });
    await step(20000);
    eq('bedient und weitergegangen', d.starts().length, 0);
  },
  'Rücksprung: nach dem Entsperren ist der Vermerk erledigt': async () => {
    const b = open('B', { path: '/', tab: await jumpTo('/') });
    b.type(field(), 'x');
    await until(b, 70000);
    await step(300);
    b.fire('message', { source: b.layer().children[0].contentWindow, origin: 'http://pdh.test', data: { pdhSaver: 'entsperrt' } });
    eq('offen', !!b.layer(), false);
    eq('Vermerk weg', b.tab.has(JUMP), false);
  },
  'start beim Laden (ohne body): Ebene nach DOMContentLoaded': async () => {
    const a = open('A'), b = open('B', { noBody: true });
    a.type(field(), 'x');
    let err = '';
    try { await until(a, 70000); await step(500); } catch (e) { err = e.message; }
    eq('kein Fehler', err, '');
    eq('noch keine Ebene', !!b.layer(), false);
    b.doc.body = b.body;
    (b.docL.DOMContentLoaded || []).forEach(f => f({ type: 'DOMContentLoaded' }));
    eq('Ebene', !!b.layer(), true);
    eq('nicht verworfen', b.replaced, null);
  },
};

(async () => {
  for (const [n, f] of Object.entries(cases)) {
    name = n;
    reset();
    try { await f(); } catch (e) { fails.push(n + ': ' + (e && e.stack || e)); }
  }
  if (fails.length) { console.log(fails.join('\n')); process.exit(1); }
})();
