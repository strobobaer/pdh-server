// Verhalten von terminal-wizard.js (TestTerminalWizardScriptBehaviour).
// Aufruf: node terminal_wizard_dom.js <terminal-wizard.js> <fixtures.json>. Das HTML stammt aus der echten Vorlage
// (Modus assistent); Größen, Zeitgeber und Netz sind nachgebildet. Testfunktion „probe“: Schritte wo → pruefen.
'use strict';
const fs = require('fs');
const script = fs.readFileSync(process.argv[2], 'utf8');
const fx = JSON.parse(fs.readFileSync(process.argv[3], 'utf8'));
const dom = require('./script_dom.js'), tick = dom.tick;
// optional: terminal.js (4. Argument) – sein Leerlauf-Block bringt das Terminal wie im Betrieb zur Startseite zurück
const IDLE_BLOCK = (() => {
  if (!process.argv[4]) return '';
  const src = fs.readFileSync(process.argv[4], 'utf8').replace(/\r\n/g, '\n');
  const a = src.indexOf('  var idle = parseInt(body.dataset.idle, 10) || 0;');
  const b = a < 0 ? -1 : src.indexOf('\n  }\n', a);
  if (a < 0 || b < 0) throw new Error('Leerlauf-Block in terminal.js nicht gefunden');
  return src.slice(a, b + 4);
})();

// Erweiterungen der Attrappe: style.setProperty und die Größe des Rasters (clientWidth/clientHeight)
const T = { gw: 776, gh: 270 }; // freie Fläche für die Tasten bei 800 × 480
Object.defineProperty(dom.Node.prototype, 'style', {
  configurable: true,
  get() { if (!this._st) this._st = { props: {}, setProperty(k, v) { this.props[k] = String(v); } }; return this._st; },
  set() {},
});
Object.defineProperty(dom.Node.prototype, 'clientWidth', { configurable: true, get() { return this.classList.contains('tw-grid') ? T.gw : this.classList.contains('spt') ? 400 : 0; } });
Object.defineProperty(dom.Node.prototype, 'clientHeight', { configurable: true, get() { return this.classList.contains('tw-grid') ? T.gh : this.classList.contains('spt') ? 200 : 0; } });

const resp = (status, text) => ({ ok: status < 400, status, text: async () => text });

function load(opts) {
  opts = opts || {};
  // fault: 'multi' (Störung, Baum) oder 'pick' (Störung, Terminal-Anlage ohne Unteranlagen) – die Funktion meldet das Skript selbst an
  const pg = { ticket: 'pageTicket', stillstand: 'pageStillstand', rusten: 'pageRusten' }[opts.fn] || 'pageFault';
  const { body: root, document } = dom.open(opts.fault === 'pick' ? fx[pg + 'Pick'] : opts.fault ? fx[pg] : fx.page);
  const body = root.querySelector('body');
  document.body = body;
  const p = { body, document, root, fetches: [], replaced: [], reloaded: 0, timers: [], now: 0, canMap: Object.assign({}, opts.canMap || {}), post: async () => resp(200, '{"ok":true}') };
  const on = {};
  document.addEventListener = (t, f) => { (on[t] = on[t] || []).push(f); };
  document.emit = (t, detail) => (on[t] || []).forEach(f => f({ type: t, detail, target: document }));
  const win = {
    location: { replace: u => p.replaced.push(u), reload: () => { p.reloaded++; } },
    innerHeight: 480, innerWidth: 800, crypto: require('crypto').webcrypto,
    visualViewport: { height: 480, on: {}, addEventListener(t, f) { this.on[t] = f; } },
    addEventListener() {},
    FormData: class { constructor() { this.parts = []; } append(k, v, n) { this.parts.push(n === undefined ? [k, v] : [k, v, n]); } },
    setTimeout(f, ms) { const t = { f, at: p.now + ms, off: false }; p.timers.push(t); return t; },
    clearTimeout(t) { if (t) t.off = true; },
    fetch: async (url, o) => {
      p.fetches.push({ url, o });
      if (/\/anlage\?/.test(url)) {
        if (p.hangPlant) return new Promise(() => {});
        const id = decodeURIComponent(url.split('infra=')[1]);
        return resp(200, JSON.stringify(id in p.canMap ? p.canMap[id] : { can: true }));
      }
      return p.post(url, o);
    },
  };
  // Kamera: camera = Schnittstelle meldet eine Kamera; nav = eigener Navigator (Handy ohne https, Linux-Kiosk …)
  if (opts.nav) win.navigator = opts.nav;
  else if (opts.camera) win.navigator = { mediaDevices: { enumerateDevices: async () => [{ kind: 'audioinput' }, { kind: 'videoinput' }] } };
  // Object-URLs der Vorschaubilder: p.revoked sammelt die freigegebenen
  p.revoked = []; p.made = 0;
  win.URL = { createObjectURL: () => 'blob:t' + (++p.made), revokeObjectURL: u => p.revoked.push(u) };
  p.win = win;
  p.advance = async ms => {
    const end = p.now + ms;
    for (;;) {
      const due = p.timers.filter(t => !t.off && t.at <= end).sort((a, b) => a.at - b.at)[0];
      if (!due) break;
      p.now = due.at; due.off = true; due.f(); await tick();
    }
    p.now = end; await tick();
  };
  const mod = { exports: {} };
  new Function('module', 'window', 'document', script)(mod, win, document);
  const TW = mod.exports;
  // „three“: wo → was → pruefen (Textschritt mit Prüfung), sonst wo → pruefen
  const submit = s => ({ url: s.alt ? '/terminal/assistent/probe2' : '/terminal/assistent/probe', fields: [['infra', s.infra], ['name', s.person ? '' : (s.name || '')]], files: [] });
  if (!opts.noreg && !opts.fault) {
    // „taste“: wo → taste, die Kachel sendet sofort (ui.send) – wie „Ein Tippen startet“ (Stillstandsgrund, Rüsttaste)
    TW.register('probe', opts.taste ? {
      read: true,
      steps: (s, env) => (env.pick ? ['taste'] : ['wo', 'taste']),
      render: { taste: (u, s) => { u.q('Welche?'); u.grid([{ id: 'a', label: 'Taste A' }, { id: 'b', label: 'Taste B' }], it => { s.pick = it.id; u.send(); }, 'taste'); } },
      submit: s => ({ url: '/terminal/assistent/probe', fields: [['infra', s.infra], ['taste', s.pick || '']], files: [] }),
    } : opts.three ? {
      read: true,
      steps: (s, env) => (env.pick ? ['was', 'pruefen'] : ['wo', 'was', 'pruefen']),
      render: { was: (u, s) => { u.q('Was?'); u.field({ key: 'what', label: 'Was' }); } },
      check: { was: s => (s.what ? '' : 'Bitte etwas eintragen.') },
      submit,
    } : { read: true, steps: (s, env) => (env.pick ? ['pruefen'] : ['wo', 'pruefen']), submit });
  }
  // Uhr der Attrappe (Zeitstempel der letzten Berührung im Skript)
  win.Date = { now: () => p.now };
  // storage: gemeinsamer Browser-Speicher über mehrere Seitenaufrufe (erneuter Einstieg nach der Rückkehr)
  if (opts.storage) { win.sessionStorage = opts.storage; win.localStorage = opts.storage; }
  if (opts.before) opts.before(document, root);
  // site: Lageplan im Datenblock (terminal_siteplan.go), gezeichnet vom echten pdh-siteplan.js (5. Argument)
  if (opts.site) {
    document.createElementNS = (ns, t) => new dom.Node(t);
    win.document = document;
    dom.Node.prototype.getBoundingClientRect = function () { return { left: 0, top: 0, width: 400, height: 200 }; };
    if (!opts.nosite) new Function('window', fs.readFileSync(process.argv[5], 'utf8'))(win);
    const el = document.getElementById('tw-data'), d = JSON.parse(el.textContent);
    d.site = opts.site;
    Object.assign(d, opts.data || {}); // andere Funktion (zeit, formular) mit ihren Angaben
    el.textContent = JSON.stringify(d);
  }
  p.api = TW.start(document, win);
  // idle: dazu der echte Leerlauf-Block aus terminal.js (Rückkehr zur Startseite), mit Ereignissen über dieselbe Attrappe
  if (opts.idle) {
    if (!IDLE_BLOCK) throw new Error('terminal.js fehlt (4. Argument)');
    p.events = [];
    class CustomEvent { constructor(t) { this.type = t; } }
    win.CustomEvent = CustomEvent;
    document.dispatchEvent = e => { p.events.push(e.type); document.emit(e.type); return true; };
    new Function('body', 'document', 'setTimeout', 'clearTimeout', 'location', 'CustomEvent', 'mode', 'leaveVorgang', IDLE_BLOCK)(
      body, document, win.setTimeout, win.clearTimeout, { replace: u => p.replaced.push(u) }, CustomEvent, 'assistent', () => {});
  }
  // Hilfen
  const one = sel => body.querySelector(sel), all = sel => body.querySelectorAll(sel);
  p.one = one; p.all = all;
  p.text = sel => (one(sel) ? one(sel).textContent : null);
  p.q = () => p.text('[data-tw-q]');
  p.note = () => { const n = one('[data-tw-note]'); return n.hidden ? '' : n.textContent; };
  p.tiles = () => all('.tw-tile').map(t => t.textContent);
  p.tile = label => all('.tw-tile').find(t => t.textContent.indexOf(label) === 0);
  p.tap = async label => { const t = p.tile(label); if (!t) throw new Error('Taste fehlt: ' + label + ' in ' + p.tiles().join('|')); t.fire('click'); await tick(); };
  p.click = async sel => { one(sel).fire('click'); await tick(); };
  p.next = () => one('[data-tw-next]');
  p.posts = () => p.fetches.filter(f => !/\/anlage\?/.test(f.url));
  p.onceOf = f => (f.o.body.parts.find(x => x[0] === 'once') || [])[1];
  p.head = () => one('.tw-head').textContent;
  p.idleShown = () => !one('[data-tw-idle]').hidden;
  p.doneShown = () => !one('[data-tw-done]').hidden;
  p.setCard = name => { one('[data-card-name]').textContent = name; };
  return p;
}
const fails = [];
let name = '';
const eq = (what, got, want) => { if (String(got) !== String(want)) fails.push(name + ', ' + what + ': ' + got + ' – erwartet: ' + want); };
// bis „Prüfen“: erste Ebene → Blatt K01
// (400 ms weiter: so lange nimmt das Muster nach einem Schritt vorwärts nichts an – gegen Doppeltipps)
const toPruefen = async p => { await p.tap('K01'); eq('Prüfen erreicht', p.q(), 'Alles richtig?'); await p.advance(400); };

const cases = {
  'Wo: Seiten, Ebenen, Blatt, Zwischenspeicher, Recht': async () => {
    const p = load();
    eq('Frage', p.q(), 'Wo?');
    eq('erste Seite', p.tiles().length, 9);
    eq('Seitenzeiger', p.text('[data-tw-pageinfo]'), '1 / 2');
    eq('Zeiger sichtbar', p.one('[data-tw-pager]').classList.contains('tw-off'), false);
    eq('Wurzel zuerst', p.tiles()[0], 'Wurzel wählen');
    await p.click('[data-tw-nextpage]');
    eq('zweite Seite', p.tiles().length, 6);
    eq('Seitenzeiger 2', p.text('[data-tw-pageinfo]'), '2 / 2');
    await p.click('[data-tw-prevpage]');
    // Anlage mit Unteranlagen öffnet ihre Ebene
    await p.tap('K03');
    eq('Ebene', p.tiles().join('|'), 'K03 wählen|L1|L2');
    eq('Weg', p.text('[data-tw-sub]'), 'Wurzel › K03');
    eq('noch keine Abfrage', p.fetches.length, 0);
    // Blatt wählt und geht weiter, Abfrage je Anlage einmal
    await p.tap('L1');
    eq('weiter zu Prüfen', p.q(), 'Alles richtig?');
    eq('eine Abfrage', p.fetches.length, 1);
    eq('Anlage im Kopf', p.text('[data-tw-plant]'), 'K03 › L1');
    await p.click('[data-tw-back]');
    eq('zurück zu Wo', p.q(), 'Wo?');
    await p.tap('L1');
    eq('wieder bei Prüfen', p.q(), 'Alles richtig?');
    eq('keine zweite Abfrage', p.fetches.length, 1);
    // Zurück in die Ebene darüber, andere Anlage ohne Recht
    await p.click('[data-tw-back]');
    p.canMap[fx.ids.L2] = { can: false };
    await p.tap('L2');
    eq('Hinweis ohne Recht', p.note(), 'Keine Berechtigung für diese Anlage');
    eq('kein Weiter', p.next().disabled, true);
    eq('bleibt bei Wo', p.q(), 'Wo?');
    // Ebene hinauf mit „Zurück“
    await p.click('[data-tw-back]');
    eq('Ebene Wurzel', p.tiles()[0], 'Wurzel wählen');
  },

  'Kartenwechsel ohne Neuladen': async () => {
    const p = load();
    await toPruefen(p);
    const inp = p.one('.tw-field input');
    eq('Kürzel-Feld ohne Person', !!inp, true);
    inp.value = 'AB'; inp.fire('input');
    eq('Anmeldung angeboten', p.one('[data-tw-loginbtn]').hidden, true);
    p.document.emit('pdh-login-panel', true);
    eq('Anmelden im Kopf', p.one('[data-tw-loginbtn]').hidden, false);
    eq('Karte vorhalten weg', p.one('[data-tw-cardhint]').hidden, true);
    p.document.emit('pdh-login-panel', false);
    eq('Karte vorhalten da', p.one('[data-tw-cardhint]').hidden, false);
    p.setCard('B. Beispiel');
    p.document.emit('pdh-card-login', true);
    eq('Kopf zeigt B', p.text('[data-tw-person]'), 'B. Beispiel');
    eq('Schritt unverändert', p.q(), 'Alles richtig?');
    eq('Prüfen zeigt B', p.text('.tw-sum').indexOf('B. Beispiel') >= 0, true);
    eq('Kürzel-Feld weg', p.one('.tw-field'), null);
    eq('Eingabe bleibt', p.api.state.name, 'AB');
    eq('nie neu geladen', p.reloaded, 0);
    p.setCard('');
    p.document.emit('pdh-card-login', false);
    eq('Kopf ohne Person', p.text('[data-tw-person]'), '');
    eq('Kürzel-Feld wieder da', !!p.one('.tw-field input'), true);
    eq('Kürzel noch drin', p.one('.tw-field input').value, 'AB');
    eq('weiter nie neu geladen', p.reloaded, 0);
  },

  'Leerlauf: Noch da? und Weitermachen': async () => {
    const p = load();
    await toPruefen(p);
    const inp = p.one('.tw-field input'); inp.value = 'AB'; inp.fire('input');
    await p.advance(99000);
    eq('nach 99 s nicht sichtbar', p.idleShown(), false);
    await p.advance(1000);
    eq('nach 100 s sichtbar', p.idleShown(), true);
    await p.click('[data-tw-idle-ok]');
    eq('Weitermachen blendet aus', p.idleShown(), false);
    eq('Schritt bleibt', p.q(), 'Alles richtig?');
    eq('Eingabe bleibt', p.api.state.name, 'AB');
    await p.advance(99000);
    eq('nach weiteren 99 s nicht sichtbar', p.idleShown(), false);
    await p.advance(1000);
    eq('nach 100 s wieder sichtbar', p.idleShown(), true);
    eq('kein POST', p.posts().length, 0);
    // eine Berührung setzt den Zähler zurück
    await p.click('[data-tw-idle-ok]');
    await p.advance(50000);
    p.document.emit('pointerdown');
    await p.advance(99000);
    eq('Berührung setzt zurück', p.idleShown(), false);
  },

  'Tastatur': async () => {
    const p = load();
    await toPruefen(p);
    const inp = p.one('.tw-field input'); inp.focus();
    p.win.visualViewport.height = 240; p.win.visualViewport.on.resize();
    eq('Höhe', p.body.style.props['--tw-h'], '240px');
    eq('Klasse', p.body.classList.contains('tw-kb'), true);
    eq('Fokus bleibt im Feld', p.root.activeElement === inp, true);
    eq('Weiter da', p.next().disabled, false);
    p.win.visualViewport.height = 480; p.win.visualViewport.on.resize();
    eq('Höhe zurück', p.body.style.props['--tw-h'], '480px');
    eq('Klasse weg', p.body.classList.contains('tw-kb'), false);
  },

  'Absenden: einmal, offline, Nochmal': async () => {
    const p = load();
    await toPruefen(p);
    const inp = p.one('.tw-field input'); inp.value = 'AB'; inp.fire('input');
    // zweimal Weiter: ein POST, solange keine Antwort da ist
    let answer;
    p.post = () => new Promise(ok => { answer = ok; });
    p.next().fire('click'); p.next().fire('click'); await tick();
    eq('ein POST', p.posts().length, 1);
    eq('Taste gesperrt', p.next().disabled, true);
    const first = p.posts()[0];
    eq('Adresse', first.url, '/terminal/assistent/probe');
    eq('Accept', first.o.headers.Accept, 'application/json');
    eq('Kennung 32 Zeichen', /^[0-9a-f]{32}$/.test(p.onceOf(first)), true);
    eq('Felder', JSON.stringify(first.o.body.parts.slice(0, 2)), JSON.stringify([['infra', fx.ids.K01], ['name', 'AB']]));
    answer(resp(200, '{"ok":true}'));
    await tick(); await tick();
    eq('danach Danke', p.doneShown(), true);
    eq('immer noch ein POST', p.posts().length, 1);
  },

  'Absenden: Keine Verbindung, Nochmal mit derselben Kennung': async () => {
    const p = load();
    await toPruefen(p);
    const inp = p.one('.tw-field input'); inp.value = 'AB'; inp.fire('input');
    p.post = async () => { throw new Error('weg'); };
    p.next().fire('click'); await tick(); await tick();
    eq('Hinweis', p.note().indexOf('Keine Verbindung') === 0, true);
    eq('Taste Nochmal', p.next().textContent, 'Nochmal');
    eq('Taste frei', p.next().disabled, false);
    eq('Eingabe steht', p.one('.tw-field input').value, 'AB');
    eq('nicht neu geladen', p.reloaded, 0);
    const once1 = p.onceOf(p.posts()[0]);
    p.post = async () => resp(200, JSON.stringify({ ok: true, message: 'Gemeldet' }));
    p.next().fire('click'); await tick(); await tick();
    eq('zwei POSTs', p.posts().length, 2);
    eq('dieselbe Kennung', p.onceOf(p.posts()[1]), once1);
    eq('Danke', p.doneShown(), true);
    eq('Text', p.text('[data-tw-donemsg]'), 'Gemeldet');
    eq('noch nicht weg', p.replaced.length, 0);
    await p.advance(3000);
    eq('nach 3 s zur Startseite', p.replaced.join(), '/terminal/info');
  },

  'Absenden: Antippen von Danke geht sofort': async () => {
    const p = load();
    await toPruefen(p);
    p.next().fire('click'); await tick(); await tick();
    eq('Danke', p.doneShown(), true);
    p.one('[data-tw-done]').fire('click');
    eq('sofort', p.replaced.join(), '/terminal/info');
  },

  'Absenden: unklarer Ausgang bleibt 6 s': async () => {
    const p = load();
    await toPruefen(p);
    p.post = async () => resp(200, JSON.stringify({ ok: true, again: true, unclear: true, message: 'Ob das angekommen ist, ist unklar.' }));
    p.next().fire('click'); await tick(); await tick();
    await p.advance(5000);
    eq('nach 5 s noch da', p.replaced.length, 0);
    await p.advance(1000);
    eq('nach 6 s weg', p.replaced.join(), '/terminal/info');
  },

  'Absenden: Fehler am Schritt': async () => {
    // 422 mit step wo
    let p = load();
    await toPruefen(p);
    p.post = async () => resp(422, JSON.stringify({ step: 'wo', error: 'Diese Anlage gibt es nicht.' }));
    p.next().fire('click'); await tick(); await tick();
    eq('Sprung zu Wo', p.q(), 'Wo?');
    eq('Text dort', p.note(), 'Diese Anlage gibt es nicht.');
    eq('Taste wieder frei', p.next().disabled, false);
    // 403 als HTML bleibt am Schritt Prüfen, Eingaben stehen
    p = load();
    await toPruefen(p);
    const inp = p.one('.tw-field input'); inp.value = 'AB'; inp.fire('input');
    p.post = async () => resp(403, '<html>verboten</html>');
    p.next().fire('click'); await tick(); await tick();
    eq('bleibt bei Prüfen', p.q(), 'Alles richtig?');
    eq('Text', p.note(), 'Keine Berechtigung');
    eq('Eingabe', p.one('.tw-field input').value, 'AB');
    eq('Taste frei', p.next().disabled, false);
    // unbekannter Schritt: am aktuellen bleiben; reload holt die Anlage neu
    p = load();
    await toPruefen(p);
    p.post = async () => resp(409, JSON.stringify({ reload: true, step: 'gibts-nicht', error: 'Stand geändert' }));
    p.next().fire('click'); await tick(); await tick(); await tick();
    eq('bleibt', p.q(), 'Alles richtig?');
    eq('Text', p.note(), 'Stand geändert');
    eq('Anlage neu geholt', p.fetches.filter(f => /\/anlage\?/.test(f.url)).length, 2);
  },

  'Abbrechen': async () => {
    // ohne Eingabe: sofort zu den Kacheln
    let p = load();
    await p.click('[data-tw-cancel]');
    eq('sofort', p.replaced.join(), '/terminal/neu');
    // nach einer Anlagenwahl erst Rückfrage
    p = load();
    await toPruefen(p);
    await p.click('[data-tw-cancel]');
    eq('Rückfrage sichtbar', p.one('[data-tw-ask]').hidden, false);
    eq('noch nicht weg', p.replaced.length, 0);
    await p.click('[data-tw-ask-no]');
    eq('Rückfrage zu', p.one('[data-tw-ask]').hidden, true);
    eq('alles steht', p.q() + '|' + p.api.state.infra, 'Alles richtig?|' + fx.ids.K01);
    await p.click('[data-tw-cancel]');
    await p.click('[data-tw-ask-yes]');
    eq('verworfen', p.replaced.join(), '/terminal/neu');
  },

  'Terminal-Anlage ohne Unteranlagen: kein Wo': async () => {
    // eigene Seite mit „pick“: die Terminal-Anlage hat keine Unteranlagen
    const { body: root, document } = dom.open(fx.pagePick);
    document.body = root.querySelector('body');
    const fetches = [];
    const win = { location: { replace() {} }, innerHeight: 480, crypto: require('crypto').webcrypto, visualViewport: null, addEventListener() {}, FormData: class { append() {} },
      setTimeout() { return 1; }, clearTimeout() {}, fetch: async url => { fetches.push(url); return resp(200, '{"can":true}'); } };
    document.addEventListener = () => {};
    const mod = { exports: {} };
    new Function('module', 'window', 'document', script)(mod, win, document);
    mod.exports.register('probe', { read: true, steps: (s, env) => (env.pick ? ['pruefen'] : ['wo', 'pruefen']), submit: () => ({ url: '/x', fields: [] }) });
    mod.exports.start(document, win);
    await tick();
    eq('Prüfen gleich da', document.querySelector('[data-tw-q]').textContent, 'Alles richtig?');
    eq('Anlage vorab geholt', fetches.length, 1);
    eq('Punkte', document.querySelector('[data-tw-dots]').getAttribute('aria-label'), 'Schritt 1 von 1');
  },

  // ---- Korrekturrunde 1 ----

  'Karte: gleicher Name zeichnet nichts neu (Feld, Fokus, Hinweis bleiben)': async () => {
    const p = load({ three: true });
    await p.tap('K01'); await p.advance(400);
    eq('Textschritt', p.q(), 'Was?');
    const inp = p.one('.tw-field input'); inp.focus();
    p.next().fire('click'); await tick();
    eq('Hinweis', p.note(), 'Bitte etwas eintragen.');
    // terminal.js sendet das Ereignis nach jeder Nachfrage: erst der Wechsel auf B …
    p.setCard('B. Beispiel'); p.document.emit('pdh-card-login', true);
    eq('Person B', p.api.state.person, 'B. Beispiel');
    eq('Feld unverändert (Wechsel, Schritt hängt nicht an der Person)', p.one('.tw-field input') === inp, true);
    // … dann wiederholt mit gleichem Namen
    p.document.emit('pdh-card-login', true); p.document.emit('pdh-card-login', true);
    eq('Feld dasselbe Objekt', p.one('.tw-field input') === inp, true);
    eq('Fokus bleibt', p.root.activeElement === inp, true);
    eq('Hinweis bleibt', p.note(), 'Bitte etwas eintragen.');
    eq('verborgene Kartenleiste: Name steht im Kopf', p.one('[data-tw-person]').hidden, false);
    p.one('[data-card-bar]').hidden = false;
    p.document.emit('pdh-card-login', true);
    eq('Name nur einmal im Kopf (sichtbare Kartenleiste zeigt ihn)', p.one('[data-tw-person]').hidden, true);
    p.one('[data-card-bar]').hidden = true;
    // Abmelden: auch das zeichnet diesen Schritt nicht neu
    p.setCard(''); p.document.emit('pdh-card-login', false);
    eq('abgemeldet', p.api.state.person, '');
    eq('Feld dasselbe Objekt nach Abmelden', p.one('.tw-field input') === inp, true);
    // Prüfen ohne Person: gleiche Meldung „keine Person“ lässt das Kürzelfeld stehen
    await p.advance(400);
    inp.value = 'x'; inp.fire('input');
    p.next().fire('click'); await tick();
    eq('Prüfen', p.q(), 'Alles richtig?');
    const k = p.one('.tw-field input');
    p.document.emit('pdh-card-login', false); p.document.emit('pdh-card-login', false);
    eq('Kürzelfeld dasselbe Objekt', p.one('.tw-field input') === k, true);
  },

  'Doppeltipp: Blatt wählt einmal, Weiter überspringt nichts': async () => {
    let p = load({ three: true });
    p.tile('K01').fire('click'); p.tile('K01').fire('click'); await tick();
    eq('genau ein Schritt weiter', p.q(), 'Was?');
    eq('nur eine Abfrage', p.fetches.length, 1);
    // Doppelklick auf Weiter vor Prüfen: nie ohne Zusammenfassung senden
    await p.advance(400);
    const inp = p.one('.tw-field input'); inp.value = 'Text'; inp.fire('input');
    p.next().fire('click'); p.next().fire('click'); await tick(); await tick();
    eq('Prüfen sichtbar', p.q(), 'Alles richtig?');
    eq('nichts gesendet', p.posts().length, 0);
    // nach der Sperre gilt Weiter wieder
    await p.advance(400);
    p.next().fire('click'); await tick(); await tick();
    eq('jetzt gesendet', p.posts().length, 1);
    // Doppeltipp, solange die Abfrage der Anlage noch läuft: ein Schritt, auch wenn Weiter gedrückt wird
    p = load({ three: true });
    let release;
    p.win.fetch = async (url, o) => { p.fetches.push({ url, o }); await new Promise(ok => { release = ok; }); return resp(200, '{"can":true}'); };
    p.tile('K01').fire('click'); p.tile('K01').fire('click'); await tick();
    eq('Kachel sofort markiert', p.tile('K01').classList.contains('on'), true);
    eq('Lädt …', p.note(), 'Lädt …');
    eq('Weiter gesperrt', p.next().disabled, true);
    p.next().fire('click'); await tick();
    eq('Weiter wirkt nicht', p.q(), 'Wo?');
    eq('eine Abfrage', p.fetches.length, 1);
    release(); await tick(); await tick();
    eq('ein Schritt weiter', p.q(), 'Was?');
  },

  'Zeitlimit: Leseroute 8 s': async () => {
    const p = load();
    p.hangPlant = true;
    p.tile('K01').fire('click'); await tick();
    eq('Lädt …', p.note(), 'Lädt …');
    await p.advance(7999);
    eq('noch da', p.note(), 'Lädt …');
    await p.advance(1);
    eq('Keine Verbindung', p.note().indexOf('Keine Verbindung') === 0, true);
    eq('wieder bei Wo', p.q(), 'Wo?');
    eq('keine Anlage gewählt', p.api.state.infra, '');
    p.hangPlant = false;
    await p.tap('K01');
    eq('Anlage wieder wählbar', p.q(), 'Alles richtig?');
    eq('zwei Abfragen', p.fetches.filter(f => /\/anlage\?/.test(f.url)).length, 2);
  },

  'Zeitlimit: Absenden 20 s, Nochmal mit derselben Kennung': async () => {
    const p = load();
    await toPruefen(p);
    p.post = () => new Promise(() => {});
    p.next().fire('click'); await tick();
    eq('gesperrt', p.next().disabled, true);
    await p.advance(19999);
    eq('noch gesperrt', p.next().disabled, true);
    await p.advance(1);
    eq('Keine Verbindung', p.note().indexOf('Keine Verbindung') === 0, true);
    eq('Taste Nochmal', p.next().textContent, 'Nochmal');
    eq('Taste frei', p.next().disabled, false);
    const once1 = p.onceOf(p.posts()[0]);
    p.post = async () => resp(200, '{"ok":true}');
    p.next().fire('click'); await tick(); await tick();
    eq('zwei POSTs', p.posts().length, 2);
    eq('dieselbe Kennung', p.onceOf(p.posts()[1]), once1);
    eq('Danke', p.doneShown(), true);
  },

  'Person beim Absenden: tw_person, abgelaufene Karte zeigt das Kürzelfeld wieder': async () => {
    let p = load();
    await toPruefen(p);
    p.next().fire('click'); await tick(); await tick();
    const part = (q, k) => (q.o.body.parts.find(x => x[0] === k) || [])[1];
    eq('ohne Karte leer', part(p.posts()[0], 'tw_person'), '');
    p = load();
    await toPruefen(p);
    p.setCard('B. Beispiel'); p.document.emit('pdh-card-login', true);
    eq('Kürzelfeld weg', p.one('.tw-field'), null);
    p.post = async () => resp(409, JSON.stringify({ step: 'pruefen', relogin: true, error: 'Anmeldung abgelaufen – Karte vorhalten oder Kürzel eintragen' }));
    p.next().fire('click'); await tick(); await tick();
    eq('angezeigte Person wird mitgeschickt', part(p.posts()[0], 'tw_person'), 'B. Beispiel');
    eq('Text', p.note(), 'Anmeldung abgelaufen – Karte vorhalten oder Kürzel eintragen');
    eq('Person weg', p.api.state.person, '');
    eq('Kürzelfeld wieder da', !!p.one('.tw-field input'), true);
    eq('Taste frei', p.next().disabled, false);
    eq('bleibt bei Prüfen', p.q(), 'Alles richtig?');
  },

  'Einmal-Kennung gilt je Adresse': async () => {
    const p = load();
    await toPruefen(p);
    p.post = async () => { throw new Error('weg'); };
    p.next().fire('click'); await tick(); await tick();
    const once1 = p.onceOf(p.posts()[0]);
    p.next().fire('click'); await tick(); await tick();
    eq('dieselbe Adresse, dieselbe Kennung', p.onceOf(p.posts()[1]), once1);
    p.api.state.alt = true; // submit() liefert jetzt eine andere Adresse
    p.next().fire('click'); await tick(); await tick();
    eq('andere Adresse', p.posts()[2].url, '/terminal/assistent/probe2');
    eq('andere Kennung', p.onceOf(p.posts()[2]) !== once1 && /^[0-9a-f]{32}$/.test(p.onceOf(p.posts()[2])), true);
  },

  'Drehen: tw-kb nicht hängen lassen': async () => {
    const p = load();
    p.win.innerWidth = 480; p.win.innerHeight = 800; p.win.visualViewport.height = 800; p.win.visualViewport.on.resize();
    eq('Hochformat ohne Tastatur', p.body.classList.contains('tw-kb'), false);
    p.win.innerWidth = 800; p.win.innerHeight = 480; p.win.visualViewport.height = 480; p.win.visualViewport.on.resize();
    eq('Querformat ohne Tastatur', p.body.classList.contains('tw-kb'), false);
    p.win.visualViewport.height = 240; p.win.visualViewport.on.resize();
    eq('Tastatur im Querformat', p.body.classList.contains('tw-kb'), true);
  },

  'Start: Anmeldefenster-Zustand direkt lesen': async () => {
    const p = load({ before: d => { d.getElementById('login-panel').hidden = false; } });
    eq('Anmelden im Kopf', p.one('[data-tw-loginbtn]').hidden, false);
    eq('Karte vorhalten weg', p.one('[data-tw-cardhint]').hidden, true);
  },

  'Unbekannte Funktion: zurück zu den Kacheln': async () => {
    const p = load({ noreg: true });
    eq('Rückkehr', p.replaced.join(), '/terminal/neu');
  },

  // ---- Korrekturrunde 2 ----

  'Doppeltipp auf Blatt: die Kachel des Folgeschritts startet nichts': async () => {
    const p = load({ taste: true });
    p.tile('K01').fire('click'); await tick();
    eq('Folgeschritt', p.q(), 'Welche?');
    // zweiter Tipp des Doppeltipps trifft die neue Kachel an derselben Stelle
    p.tile('Taste A').fire('click'); await tick(); await tick();
    eq('kein POST', p.posts().length, 0);
    eq('noch beim Schritt', p.q(), 'Welche?');
    // ui.send direkt in der Sperre (Taste, Eingabe, ...) ebenfalls nichts
    await p.advance(400);
    // jetzt genau ein POST, auch bei Doppeltipp auf die sofort sendende Kachel
    p.tile('Taste B').fire('click'); p.tile('Taste B').fire('click'); await tick(); await tick();
    eq('genau ein POST', p.posts().length, 1);
    eq('gewählte Taste', (p.posts()[0].o.body.parts.find(x => x[0] === 'taste') || [])[1], 'b');
    eq('Danke', p.doneShown(), true);
  },

  'Absenden und Kachel-Wahl sind gesperrt, solange gesendet wird oder die Anlage lädt': async () => {
    const p = load({ taste: true });
    await p.tap('K01'); await p.advance(400);
    let release;
    p.post = () => new Promise(ok => { release = ok; });
    p.tile('Taste A').fire('click'); await tick();
    p.tile('Taste B').fire('click'); await tick();
    eq('ein POST während des Sendens', p.posts().length, 1);
    release(resp(200, '{"ok":true}')); await tick(); await tick();
    // Anlage lädt: ui.send wirkt nicht (Pick ohne Wo-Schritt, Anlage hängt)
    const q = load({ taste: true });
    q.hangPlant = true;
    q.tile('K01').fire('click'); await tick();
    eq('Anlage lädt', q.note(), 'Lädt …');
    eq('beim Wo', q.q(), 'Wo?');
  },

  'Person: keine Person angezeigt, der Server sieht aber eine Karte': async () => {
    const p = load();
    await toPruefen(p);
    const inp = p.one('.tw-field input'); inp.value = 'AB'; inp.fire('input');
    p.post = async () => resp(409, JSON.stringify({ step: 'pruefen', person: 'B. Beispiel', error: 'Am Terminal ist noch jemand angemeldet – bitte prüfen und noch einmal senden' }));
    p.next().fire('click'); await tick(); await tick();
    eq('Hinweis', p.note().indexOf('Am Terminal ist noch jemand angemeldet') === 0, true);
    eq('Kopf zeigt die Person', p.text('[data-tw-person]'), 'B. Beispiel');
    eq('Kopf sichtbar (Kartenleiste verborgen)', p.one('[data-tw-person]').hidden, false);
    eq('Leiste nachgezogen', p.text('[data-card-name]'), 'B. Beispiel');
    eq('Person im Zustand', p.api.state.person, 'B. Beispiel');
    eq('Eingaben bleiben', p.api.state.name, 'AB');
    eq('bleibt bei Prüfen', p.q(), 'Alles richtig?');
    eq('Taste frei', p.next().disabled, false);
    eq('Prüfen zeigt die Person', p.text('.tw-sum').indexOf('B. Beispiel') >= 0, true);
    await p.advance(400);
    p.post = async () => resp(200, '{"ok":true}');
    p.next().fire('click'); await tick(); await tick();
    const parts = p.posts()[1].o.body.parts;
    eq('nächster Versuch mit der Person', (parts.find(x => x[0] === 'tw_person') || [])[1], 'B. Beispiel');
    eq('Kürzel nicht gesendet', (parts.find(x => x[0] === 'name') || [])[1], '');
  },

  'Nachladen nach reload: Lädt … und Taste gesperrt': async () => {
    const p = load();
    await toPruefen(p);
    p.post = async () => resp(409, JSON.stringify({ reload: true, error: 'Stand geändert' }));
    p.hangPlant = true;
    p.next().fire('click'); await tick(); await tick(); await tick();
    eq('Lädt …', p.note(), 'Lädt …');
    eq('Taste gesperrt', p.next().disabled, true);
    await p.advance(8000);
    eq('danach Text', p.note(), 'Stand geändert');
    eq('Taste frei', p.next().disabled, false);
  },

  // ---- Störung melden (Aufgabe 3) ----

  'Störung: Meldetext mit Art überspringt „Art“, gesendete Felder': async () => {
    const p = load({ fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await tick();
    eq('Frage', p.q(), 'Was ist los?');
    eq('Punkte am Anfang', dots(p), 'Schritt 1 von 5');
    eq('Tasten', p.tiles().join('|'), 'Lager klemmt|Sonstiges|Eigener Text');
    await p.tap('Lager klemmt');
    eq('Ergänzung', p.text('.tw-field label'), 'Ergänzung (freiwillig)');
    eq('Punkte ohne Art', dots(p), 'Schritt 2 von 4');
    await p.advance(400);
    p.next().fire('click'); await tick();
    eq('Art übersprungen', p.q(), 'Läuft die Anlage noch?');
    await p.advance(400);
    await p.tap('Anlage steht');
    eq('Prüfen', p.q(), 'Alles richtig?');
    eq('Abschlusstaste', p.next().textContent, 'Melden');
    const sum = p.text('.tw-sum');
    for (const want of ['Lager klemmt', 'mechanisch', 'Anlage steht']) eq('Zusammenfassung mit ' + want, sum.indexOf(want) >= 0, true);
    const inp = p.one('.tw-field input'); inp.value = 'MK7'; inp.fire('input');
    await p.advance(400);
    p.post = async () => resp(200, JSON.stringify({ ok: true, message: 'Störung gemeldet – danke.' }));
    p.next().fire('click'); await tick(); await tick();
    eq('ein POST', p.posts().length, 1);
    const f = p.posts()[0];
    eq('Adresse', f.url, '/terminal/stoerung');
    eq('Feldnamen', f.o.body.parts.map(x => x[0]).join(','), 'infra,text_id,text,kind,state,name,tw_person,once');
    eq('Werte', JSON.stringify(f.o.body.parts.slice(0, 6)), JSON.stringify([['infra', fx.ids.Wurzel], ['text_id', 't1'], ['text', ''], ['kind', 'mechanical'], ['state', 'stopped'], ['name', 'MK7']]));
    eq('Danke', p.text('[data-tw-donemsg]'), 'Störung gemeldet – danke.');
  },

  'Störung: „Eigener Text“ verlangt Text, dann Art': async () => {
    const p = load({ fault: 'multi', canMap: { [fx.ids.K01]: { can: true, texts: FAULT_TEXTS } } });
    eq('Punkte vor der Anlage', dots(p), 'Schritt 1 von 5');
    await p.tap('K01');
    eq('Meldetexte', p.q(), 'Was ist los?');
    eq('Punkte mit Meldetexten', dots(p), 'Schritt 2 von 6');
    await p.advance(400);
    p.next().fire('click'); await tick();
    eq('ohne Wahl', p.note(), 'Bitte einen Meldetext oder „Eigener Text“ antippen.');
    await p.tap('Eigener Text');
    eq('Textschritt', p.text('.tw-field label'), 'Was ist los? (mindestens 3 Zeichen)');
    await p.advance(400);
    p.next().fire('click'); await tick();
    eq('leer', p.note(), 'Bitte beschreiben, was los ist (mindestens 3 Zeichen).');
    const inp = p.one('.tw-field textarea');
    eq('höchstens 2000', inp.getAttribute('maxlength'), '2000');
    inp.value = ' ab '; inp.fire('input');
    p.next().fire('click'); await tick();
    eq('zu kurz', p.note(), 'Bitte beschreiben, was los ist (mindestens 3 Zeichen).');
    eq('bleibt', p.q(), 'Was ist los?');
    inp.value = 'Motor brummt'; inp.fire('input');
    p.next().fire('click'); await tick();
    eq('Art', p.q(), 'Elektrisch oder mechanisch?');
    eq('Punkte mit Art', dots(p), 'Schritt 4 von 6');
    await p.advance(400);
    await p.tap('Elektrisch');
    await p.advance(400);
    await p.tap('Anlage läuft');
    eq('Prüfen', p.q(), 'Alles richtig?');
    eq('eigener Text in der Zusammenfassung', p.text('.tw-sum').indexOf('Motor brummt') >= 0, true);
    await p.advance(400);
    p.next().fire('click'); await tick(); await tick();
    const parts = p.posts()[0].o.body.parts;
    eq('Werte', JSON.stringify(parts.slice(0, 5)), JSON.stringify([['infra', fx.ids.K01], ['text_id', ''], ['text', 'Motor brummt'], ['kind', 'electrical'], ['state', 'running']]));
  },

  'Störung: 403 am Schritt Prüfen, alle Eingaben bleiben': async () => {
    const p = load({ fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await faultToPruefen(p);
    const inp = p.one('.tw-field input'); inp.value = 'MK7'; inp.fire('input');
    p.post = async () => resp(403, JSON.stringify({ step: 'pruefen', error: 'Keine Berechtigung zum Melden.' }));
    p.next().fire('click'); await tick(); await tick();
    eq('bleibt bei Prüfen', p.q(), 'Alles richtig?');
    eq('Text', p.note(), 'Keine Berechtigung zum Melden.');
    eq('Kürzel steht', p.one('.tw-field input').value, 'MK7');
    eq('Eingaben', [p.api.state.textId, p.api.state.state, p.api.state.text].join('|'), 't1|stopped|Welle');
    eq('Zusammenfassung', p.text('.tw-sum').indexOf('Lager klemmt') >= 0, true);
    eq('Taste frei', p.next().disabled, false);
  },

  'Störung: Kartenwechsel am Schritt Prüfen': async () => {
    const p = load({ fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await faultToPruefen(p);
    const inp = p.one('.tw-field input'); inp.value = 'MK7'; inp.fire('input');
    p.setCard('B. Beispiel'); p.document.emit('pdh-card-login', true);
    eq('Kürzel/Name weg', p.one('.tw-field'), null);
    eq('neue Person in Prüfen', p.text('.tw-sum').indexOf('B. Beispiel') >= 0, true);
    eq('Kopf', p.text('[data-tw-person]'), 'B. Beispiel');
    eq('Eingaben bleiben', [p.api.state.textId, p.api.state.state, p.api.state.text].join('|'), 't1|stopped|Welle');
    p.next().fire('click'); await tick(); await tick();
    const parts = p.posts()[0].o.body.parts, get = k => (parts.find(x => x[0] === k) || [])[1];
    eq('kein Kürzel', get('name'), '');
    eq('Person', get('tw_person'), 'B. Beispiel');
  },

  'Störung: Foto nur mit Kamera, bis 3, Vorschau, „Ohne Foto weiter“': async () => {
    // ohne Kamera kein Schritt „Foto“
    let p = load({ fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await tick();
    eq('ohne Kamera', dots(p), 'Schritt 1 von 5');
    p = load({ fault: 'pick', camera: true, canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await tick();
    eq('mit Kamera', dots(p), 'Schritt 1 von 6');
    await p.tap('Lager klemmt'); await p.advance(400);
    p.next().fire('click'); await tick(); await p.advance(400);
    await p.tap('Anlage steht');
    eq('Foto', p.q(), 'Foto dazu?');
    eq('ohne Foto weiter', p.next().textContent, 'Ohne Foto weiter');
    const file = p.one('input[type="file"]');
    eq('Datei-Feld', !!file && file.getAttribute('accept') === 'image/*' && file.getAttribute('capture') === 'environment', true);
    let opened = 0;
    file.addEventListener('click', () => { opened++; });
    await p.advance(400);
    await p.tap('Foto aufnehmen');
    eq('Kamera geöffnet', opened, 1);
    const pic = n => ({ type: 'image/jpeg', name: 'f' + n + '.jpg' });
    file.files = [pic(1)]; file.fire('change'); await tick();
    eq('Vorschau', p.all('.tw-photo').length, 1);
    eq('Weiter', p.next().textContent, 'Weiter');
    eq('noch eins', p.tiles().join('|'), 'Noch ein Foto');
    // entfernen
    p.one('.tw-photo button').fire('click'); await tick();
    eq('entfernt', p.all('.tw-photo').length, 0);
    eq('wieder ohne', p.next().textContent, 'Ohne Foto weiter');
    // höchstens 3
    const f2 = p.one('input[type="file"]');
    f2.files = [pic(1), pic(2), pic(3), pic(4)]; f2.fire('change'); await tick();
    eq('drei Fotos', p.all('.tw-photo').length, 3);
    eq('keine Taste mehr', p.tiles().length, 0);
    p.next().fire('click'); await tick();
    eq('Prüfen', p.q(), 'Alles richtig?');
    eq('Fotos in der Zusammenfassung', p.text('.tw-sum').indexOf('Fotos3') >= 0, true);
    await p.advance(400);
    p.next().fire('click'); await tick(); await tick();
    eq('drei Dateien gesendet', p.posts()[0].o.body.parts.filter(x => x[0] === 'files').length, 3);
  },

  // ---- Nacharbeit Aufgabe 3: Fotoschritt auch am Handy ohne https, nur Bilder, Adressen freigeben ----

  'Foto: ohne Schnittstelle nur an Handy und Tablet, nie an festen Terminals': async () => {
    const UA = {
      android: 'Mozilla/5.0 (Linux; Android 14; SM-S911B) AppleWebKit/537.36 Chrome/130.0 Mobile Safari/537.36',
      tablet: 'Mozilla/5.0 (Linux; Android 13; SM-X700) AppleWebKit/537.36 Chrome/130.0 Safari/537.36',
      mac: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Version/17.5 Safari/605.1.15',
      linux: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/130.0 Safari/537.36',
      windows: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/130.0 Safari/537.36',
    };
    const devs = kinds => ({ enumerateDevices: async () => kinds.map(k => ({ kind: k })) });
    const rows = [
      ['Android-Handy ohne https', { userAgent: UA.android, userAgentData: { mobile: true } }, 6],
      ['Android-Handy nur am User-Agent', { userAgent: UA.android }, 6],
      ['Android-Tablet', { userAgent: UA.tablet, userAgentData: { mobile: false } }, 6],
      ['iPadOS als Mac mit Berührung', { userAgent: UA.mac, maxTouchPoints: 5 }, 6],
      ['Mac ohne Berührung', { userAgent: UA.mac, maxTouchPoints: 0 }, 5],
      ['Linux-Kiosk ohne Schnittstelle', { userAgent: UA.linux }, 5],
      ['Windows-Kiosk ohne Schnittstelle', { userAgent: UA.windows }, 5],
      ['Handy, Schnittstelle meldet keine Kamera', { userAgent: UA.android, userAgentData: { mobile: true }, mediaDevices: devs(['audioinput']) }, 5],
      ['Linux, Schnittstelle meldet Kamera', { userAgent: UA.linux, mediaDevices: devs(['videoinput']) }, 6],
    ];
    for (const [what, nav, n] of rows) {
      const p = load({ fault: 'pick', nav, canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
      await tick(); await tick();
      eq(what, dots(p), 'Schritt 1 von ' + n);
    }
  },

  'Foto: nur Bilder, höchstens 3, „×“ nicht in der Sperre, Adressen werden freigegeben': async () => {
    const p = load({ fault: 'pick', camera: true, canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await tick();
    await p.tap('Lager klemmt'); await p.advance(400);
    p.next().fire('click'); await tick(); await p.advance(400);
    await p.tap('Anlage steht');
    eq('Foto', p.q(), 'Foto dazu?');
    const pic = n => ({ type: 'image/jpeg', name: 'f' + n + '.jpg' });
    const other = [{ type: 'application/pdf', name: 'a.pdf' }, { type: '', name: 'b' }, { type: 'text/plain', name: 'c.txt' }];
    // andere Dateien werden verworfen – mit Hinweis (G6), nie still
    let file = p.one('input[type="file"]');
    file.files = other; file.fire('change'); await tick(); await tick();
    eq('keine Datei außer Bildern', p.all('.tw-photo').length, 0);
    eq('Hinweis zu den verworfenen Dateien', p.note(), 'Dieses Bildformat kann das Terminal nicht verarbeiten.');
    eq('Weiter wie ohne Foto', p.next().textContent, 'Ohne Foto weiter');
    // gemischt: nur die Bilder zählen (die Nicht-Bilder verbrauchen keinen Platz)
    file = p.one('input[type="file"]');
    file.files = [other[0], pic(1), other[1], pic(2), other[2]]; file.fire('change'); await tick();
    eq('zwei Bilder', p.all('.tw-photo').length, 2);
    // „×“ gilt während der Sperre (kurz nach dem Schritt vorwärts) nicht
    p.one('.tw-photo button').fire('click'); await tick();
    eq('Sperre: nichts entfernt', p.all('.tw-photo').length, 2);
    eq('Sperre: nichts freigegeben', p.revoked.length, 0);
    await p.advance(400);
    p.one('.tw-photo button').fire('click'); await tick();
    eq('entfernt', p.all('.tw-photo').length, 1);
    eq('Adresse des entfernten Fotos frei', p.revoked.join(','), 'blob:t1');
    // das letzte Foto geht mit der Meldung: nach dem Senden freigeben (nicht vorher, nicht nach einem Fehler)
    p.next().fire('click'); await tick();
    await p.advance(400);
    p.post = async () => resp(500, JSON.stringify({ step: 'pruefen', error: 'Das hat nicht geklappt – bitte nochmal versuchen.' }));
    p.next().fire('click'); await tick(); await tick();
    eq('nach Fehler: nichts freigegeben', p.revoked.join(','), 'blob:t1');
    p.post = async () => resp(200, JSON.stringify({ ok: true, message: 'Störung gemeldet – danke.' }));
    p.next().fire('click'); await tick(); await tick();
    eq('Danke', p.doneShown(), true);
    eq('nach dem Senden alle Adressen frei', p.revoked.join(','), 'blob:t1,blob:t2');
  },

  // ---- Ticket erstellen (Aufgabe 4): dieselbe Definition mit eigenen Fragen ----

  'Ticket: Fragen „Was wird gebraucht?“, Felder, Adresse und Danke': async () => {
    const TICKET_TEXTS = [{ id: 'k1', label: 'Ersatzteil', kind: '' }];
    const p = load({ fn: 'ticket', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, texts: TICKET_TEXTS } } });
    await tick();
    eq('Frage', p.q(), 'Was wird gebraucht?');
    eq('Punkte', dots(p), 'Schritt 1 von 5');
    eq('Tasten', p.tiles().join('|'), 'Ersatzteil|Eigener Text');
    await p.advance(400);
    p.next().fire('click'); await tick();
    eq('ohne Wahl', p.note(), 'Bitte einen Meldetext oder „Eigener Text“ antippen.');
    await p.tap('Eigener Text');
    eq('Textfrage', p.q(), 'Was wird gebraucht?');
    eq('Feld', p.text('.tw-field label'), 'Was wird gebraucht? (mindestens 3 Zeichen)');
    await p.advance(400);
    p.next().fire('click'); await tick();
    eq('leer', p.note(), 'Bitte beschreiben, was gebraucht wird (mindestens 3 Zeichen).');
    const inp = p.one('.tw-field textarea');
    inp.value = 'Schmieröl 5 Liter'; inp.fire('input');
    p.next().fire('click'); await tick();
    eq('Art', p.q(), 'Elektrisch oder mechanisch?');
    await p.advance(400);
    await p.tap('Mechanisch');
    await p.advance(400);
    await p.tap('Anlage läuft');
    eq('Prüfen', p.q(), 'Alles richtig?');
    eq('Zusammenfassung', p.text('.tw-sum').indexOf('Schmieröl 5 Liter') >= 0, true);
    await p.advance(400);
    p.post = async () => resp(200, JSON.stringify({ ok: true, message: 'Ticket erstellt – danke.' }));
    p.next().fire('click'); await tick(); await tick();
    const f = p.posts()[0];
    eq('Adresse', f.url, '/terminal/ticket');
    eq('Werte', JSON.stringify(f.o.body.parts.slice(0, 5)), JSON.stringify([['infra', fx.ids.Wurzel], ['text_id', ''], ['text', 'Schmieröl 5 Liter'], ['kind', 'mechanical'], ['state', 'running']]));
    eq('Danke', p.text('[data-tw-donemsg]'), 'Ticket erstellt – danke.');
  },

  'Ticket: Meldetext, Ergänzung freiwillig, Störung behält ihre Fragen': async () => {
    const p = load({ fn: 'ticket', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, texts: [{ id: 'k1', label: 'Ersatzteil', kind: '' }] } } });
    await tick();
    await p.tap('Ersatzteil');
    eq('Ergänzung', p.q(), 'Noch etwas dazu?');
    eq('Meldetext', p.text('[data-tw-sub]'), 'Ersatzteil');
    eq('Feld', p.text('.tw-field label'), 'Ergänzung (freiwillig)');
    await p.advance(400);
    p.next().fire('click'); await tick();
    eq('ohne Ergänzung weiter', p.q(), 'Elektrisch oder mechanisch?');
    // die Störung fragt weiter wie bisher
    const q = load({ fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await tick();
    eq('Störung: Frage', q.q(), 'Was ist los?');
    await q.tap('Eigener Text');
    eq('Störung: Feld', q.text('.tw-field label'), 'Was ist los? (mindestens 3 Zeichen)');
    await q.advance(400);
    q.next().fire('click'); await tick();
    eq('Störung: Hinweis', q.note(), 'Bitte beschreiben, was los ist (mindestens 3 Zeichen).');
  },

  // ---- Stillstand (Aufgabe 5): wo → grund; ein Tippen auf einen Grund beginnt sofort, „Ende“ beendet ----

  'Stillstand: Gründe, Tippen sendet sofort (kein Prüfen), Kürzel, Adresse und Danke': async () => {
    const p = load({ fn: 'stillstand', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, reasons: REASONS.slice(0, 2), running: null } } });
    await tick();
    eq('Frage', p.q(), 'Warum steht die Anlage?');
    eq('Punkte', dots(p), 'Schritt 1 von 1');
    eq('Tasten', p.tiles().join('|'), 'Material fehlt|Wartung');
    eq('Kürzelfeld', p.text('.tw-field label'), 'Kürzel/Name (freiwillig)');
    eq('Weiter heißt Melden und ist frei', p.next().textContent + '/' + p.next().disabled, 'Melden/false');
    p.next().fire('click'); await tick();
    eq('Weiter ohne Wahl: Hinweis', p.note(), 'Bitte einen Grund antippen.');
    eq('Weiter ohne Wahl: nichts gesendet', p.posts().length, 0);
    const inp = p.one('.tw-field input');
    inp.value = 'AB'; inp.fire('input');
    p.post = async () => resp(200, JSON.stringify({ ok: true, message: 'Stillstand gemeldet.' }));
    await p.advance(400);
    await p.tap('Material fehlt'); await tick();
    eq('ein Absenden', p.posts().length, 1);
    const f = p.posts()[0];
    eq('Adresse', f.url, '/terminal/stillstand/start');
    eq('Werte', JSON.stringify(f.o.body.parts.slice(0, 3)), JSON.stringify([['infra', fx.ids.Wurzel], ['reason_id', 'r1'], ['name', 'AB']]));
    eq('Person angezeigt', JSON.stringify(f.o.body.parts.filter(x => x[0] === 'tw_person')), JSON.stringify([['tw_person', '']]));
    eq('Kennung', /^[0-9a-f]{32}$/.test(p.onceOf(f)), true);
    eq('Danke', p.text('[data-tw-donemsg]'), 'Stillstand gemeldet.');
    eq('Danke sichtbar', p.doneShown(), true);
  },

  'Stillstand: mit Baum zuerst „Wo?“, dann der Grund; Karte blendet das Kürzel aus und sendet es nicht': async () => {
    const p = load({ fn: 'stillstand', fault: 'multi', canMap: { [fx.ids.K01]: { can: true, reasons: REASONS.slice(0, 2), running: null } } });
    eq('Punkte', dots(p), 'Schritt 1 von 2');
    await p.tap('K01');
    eq('Frage', p.q(), 'Warum steht die Anlage?');
    eq('Punkte nachher', dots(p), 'Schritt 2 von 2');
    eq('Kürzelfeld ohne Karte', !!p.one('.tw-field'), true);
    p.setCard('B. Beispiel'); p.document.emit('pdh-card-login', true);
    eq('Kürzelfeld mit Karte weg', !!p.one('.tw-field'), false);
    eq('Grund bleibt', p.tiles().join('|'), 'Material fehlt|Wartung');
    p.post = async () => resp(200, JSON.stringify({ ok: true, message: 'Stillstand gemeldet.' }));
    await p.advance(400);
    await p.tap('Wartung'); await tick();
    const f = p.posts()[0];
    eq('Werte', JSON.stringify(f.o.body.parts.slice(0, 3)), JSON.stringify([['infra', fx.ids.K01], ['reason_id', 'r2'], ['name', '']]));
    eq('Person der Karte', JSON.stringify(f.o.body.parts.filter(x => x[0] === 'tw_person')), JSON.stringify([['tw_person', 'B. Beispiel']]));
  },

  'Stillstand: viele Gründe blättern, ohne Gründe der Hinweis, Eingabetaste ohne Wahl sendet nichts': async () => {
    const many = []; for (let i = 1; i <= 14; i++) many.push({ id: 'g' + i, name: 'Grund ' + i });
    const p = load({ fn: 'stillstand', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, reasons: many, running: null } } });
    await tick();
    eq('erste Seite', p.tiles().length, 9);
    eq('Seitenzeiger', p.text('[data-tw-pageinfo]'), '1 / 2');
    await p.click('[data-tw-nextpage]');
    eq('zweite Seite', p.tiles().join('|'), 'Grund 10|Grund 11|Grund 12|Grund 13|Grund 14');
    await p.advance(400);
    const inp = p.one('.tw-field input');
    inp.fire('keydown', { key: 'Enter', preventDefault() {} }); await tick();
    eq('Hinweis', p.note(), 'Bitte einen Grund antippen.');
    eq('nichts gesendet', p.posts().length, 0);
    const q = load({ fn: 'stillstand', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, reasons: [], running: null } } });
    await tick();
    eq('ohne Gründe', q.q(), 'Keine Stillstandsgründe an dieser Anlage');
    eq('keine Tasten', q.tiles().length, 0);
    eq('Weiter gesperrt', q.next().disabled, true);
  },

  'Stillstand: läuft schon einer – Kasten mit Grund und „seit“, „Ende“ beendet': async () => {
    const run = { reason: 'Material fehlt', since: 'seit 14:02 Uhr' };
    const p = load({ fn: 'stillstand', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, reasons: REASONS.slice(0, 2), running: run } } });
    await tick();
    eq('Frage', p.q(), 'Der Stillstand läuft');
    eq('Kasten', p.text('.tw-run').indexOf('Material fehlt') >= 0 && p.text('.tw-run').indexOf('seit 14:02 Uhr') >= 0, true);
    eq('nur Ende', p.tiles().join('|'), 'Ende');
    eq('kein Kürzelfeld', !!p.one('.tw-field'), false);
    eq('Weiter heißt Ende', p.next().textContent, 'Ende');
    p.post = async () => resp(200, JSON.stringify({ ok: true, message: 'Stillstand beendet.' }));
    await p.advance(400);
    await p.tap('Ende'); await tick();
    const f = p.posts()[0];
    eq('Adresse', f.url, '/terminal/stillstand/finish');
    eq('Werte', JSON.stringify(f.o.body.parts.slice(0, 1)), JSON.stringify([['infra', fx.ids.Wurzel]]));
    eq('Danke', p.text('[data-tw-donemsg]'), 'Stillstand beendet.');
    // „Weiter“ (heißt Ende) beendet ebenso
    const q = load({ fn: 'stillstand', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, reasons: REASONS.slice(0, 2), running: run } } });
    await tick();
    q.post = async () => resp(200, JSON.stringify({ ok: true, message: 'Stillstand beendet.' }));
    await q.advance(400);
    q.next().fire('click'); await tick(); await tick();
    eq('Weiter: Adresse', (q.posts()[0] || {}).url, '/terminal/stillstand/finish');
  },

  'Stillstand: 409 mit reload holt die Anlage neu und zeigt „Ende“; Fehler lässt die Wahl stehen': async () => {
    const run = { reason: 'Wartung', since: 'seit 15:30 Uhr' };
    const p = load({ fn: 'stillstand', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, reasons: REASONS.slice(0, 2), running: null } } });
    await tick();
    p.post = async () => {
      p.canMap[fx.ids.Wurzel] = { can: true, reasons: REASONS.slice(0, 2), running: run }; // inzwischen hat ein anderes Gerät begonnen
      return resp(409, JSON.stringify({ ok: false, step: 'grund', reload: true, error: 'An dieser Anlage läuft schon ein Stillstand.' }));
    };
    await p.advance(400);
    await p.tap('Material fehlt'); await tick(); await tick();
    eq('Leseroute neu geholt', p.fetches.filter(f => /\/anlage\?/.test(f.url)).length, 2);
    eq('jetzt Ende', p.tiles().join('|'), 'Ende');
    eq('Hinweis', p.note(), 'An dieser Anlage läuft schon ein Stillstand.');
    eq('nicht fertig', p.doneShown(), false);
    // Netzfehler beim Beginnen: dieselbe Kennung beim nächsten Tippen
    const q = load({ fn: 'stillstand', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, reasons: REASONS.slice(0, 2), running: null } } });
    await tick();
    q.post = async () => { throw new Error('offline'); };
    await q.advance(400);
    await q.tap('Wartung'); await tick(); await tick();
    eq('Offline-Hinweis', q.note().indexOf('Keine Verbindung') === 0, true);
    q.post = async () => resp(200, JSON.stringify({ ok: true, again: true, message: 'Stillstand gemeldet.' }));
    await q.advance(400);
    await q.tap('Wartung'); await tick(); await tick();
    eq('zwei Versuche', q.posts().length, 2);
    eq('gleiche Kennung', q.onceOf(q.posts()[0]) === q.onceOf(q.posts()[1]) && !!q.onceOf(q.posts()[0]), true);
    eq('Danke', q.doneShown(), true);
  },

  // ---- Rüsten (Aufgabe 6): wo → taste; ein Tippen auf eine Rüsttaste startet sofort, „Fertig“ beendet ----

  'Rüsten: Tasten, Tippen startet sofort (kein Prüfen), Kürzel, Adresse, Werte und Danke': async () => {
    const p = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: BUTTONS, running: null, fault: '', nachtragen: false } } });
    await tick();
    eq('Frage', p.q(), 'Was wird gerüstet?');
    eq('Punkte', dots(p), 'Schritt 1 von 1');
    eq('Tasten', p.tiles().join('|'), 'Formatwechsel|Werkzeugwechsel');
    eq('Kürzelfeld', p.text('.tw-field label'), 'Kürzel/Name (freiwillig)');
    eq('Weiter heißt Starten und ist ohne Wahl gesperrt', p.next().textContent + '/' + p.next().disabled, 'Starten/true');
    const inp = p.one('.tw-field input');
    inp.fire('keydown', { key: 'Enter', preventDefault() {} }); await tick();
    eq('Eingabetaste ohne Wahl: Hinweis', p.note(), 'Bitte eine Rüsttaste antippen.');
    eq('Eingabetaste ohne Wahl: nichts gesendet', p.posts().length, 0);
    inp.value = 'AB'; inp.fire('input');
    p.post = async () => resp(200, JSON.stringify({ ok: true, message: 'Rüsten gestartet.' }));
    await p.advance(400);
    await p.tap('Werkzeugwechsel'); await tick();
    eq('ein Absenden', p.posts().length, 1);
    const f = p.posts()[0];
    eq('Adresse', f.url, '/terminal/rusten/start');
    eq('Werte', JSON.stringify(f.o.body.parts.slice(0, 3)), JSON.stringify([['infra', fx.ids.Wurzel], ['button_id', 'b2'], ['name', 'AB']]));
    eq('Person angezeigt', JSON.stringify(f.o.body.parts.filter(x => x[0] === 'tw_person')), JSON.stringify([['tw_person', '']]));
    eq('Kennung', /^[0-9a-f]{32}$/.test(p.onceOf(f)), true);
    eq('Danke', p.text('[data-tw-donemsg]'), 'Rüsten gestartet.');
    eq('Danke sichtbar', p.doneShown(), true);
  },

  'Rüsten: mit Baum zuerst „Wo?“, dann die Taste; Karte blendet das Kürzel aus und sendet es nicht': async () => {
    const p = load({ fn: 'rusten', fault: 'multi', canMap: { [fx.ids.K01]: { can: true, buttons: BUTTONS, running: null, fault: '', nachtragen: false } } });
    eq('Punkte', dots(p), 'Schritt 1 von 2');
    await p.tap('K01');
    eq('Frage', p.q(), 'Was wird gerüstet?');
    eq('Punkte nachher', dots(p), 'Schritt 2 von 2');
    eq('Kürzelfeld ohne Karte', !!p.one('.tw-field'), true);
    p.setCard('B. Beispiel'); p.document.emit('pdh-card-login', true);
    eq('Kürzelfeld mit Karte weg', !!p.one('.tw-field'), false);
    eq('Tasten bleiben', p.tiles().join('|'), 'Formatwechsel|Werkzeugwechsel');
    p.post = async () => resp(200, JSON.stringify({ ok: true, message: 'Rüsten gestartet.' }));
    await p.advance(400);
    await p.tap('Formatwechsel'); await tick();
    const f = p.posts()[0];
    eq('Werte', JSON.stringify(f.o.body.parts.slice(0, 3)), JSON.stringify([['infra', fx.ids.K01], ['button_id', 'b1'], ['name', '']]));
    eq('Person der Karte', JSON.stringify(f.o.body.parts.filter(x => x[0] === 'tw_person')), JSON.stringify([['tw_person', 'B. Beispiel']]));
  },

  'Rüsten: viele Tasten blättern, ohne Tasten der Hinweis, Eingabetaste ohne Wahl sendet nichts, Störung durch Rüsten': async () => {
    const many = []; for (let i = 1; i <= 14; i++) many.push({ id: 'g' + i, name: 'Taste ' + i, current: false });
    const p = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: many, running: null, fault: '', nachtragen: false } } });
    await tick();
    eq('erste Seite', p.tiles().length, 9);
    eq('Seitenzeiger', p.text('[data-tw-pageinfo]'), '1 / 2');
    await p.click('[data-tw-nextpage]');
    eq('zweite Seite', p.tiles().join('|'), 'Taste 10|Taste 11|Taste 12|Taste 13|Taste 14');
    await p.advance(400);
    const inp = p.one('.tw-field input');
    inp.fire('keydown', { key: 'Enter', preventDefault() {} }); await tick();
    eq('Hinweis', p.note(), 'Bitte eine Rüsttaste antippen.');
    eq('nichts gesendet', p.posts().length, 0);
    const q = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: [], running: null, fault: '', nachtragen: false } } });
    await tick();
    eq('ohne Tasten', q.q(), 'Keine Rüsttasten an dieser Anlage');
    eq('keine Tasten', q.tiles().length, 0);
    eq('Weiter gesperrt', q.next().disabled, true);
    const f = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: BUTTONS, running: null, fault: 'Störung durch Rüsten – Instandhaltung ist informiert', nachtragen: false } } });
    await tick();
    eq('Störung: Hinweis', f.text('[data-tw-sub]').indexOf('Störung durch Rüsten') >= 0, true);
    eq('Störung: Hinweis in Warnfarbe', f.one('[data-tw-sub]').classList.contains('tw-warn'), true);
    eq('Störung: Tasten', f.tiles().join('|'), 'Formatwechsel|Werkzeugwechsel');
    // Störung ohne Rüsttasten: keine Frage nach dem Rüsten, nur der Hinweis
    const g = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: [], running: null, fault: 'Störung durch Rüsten – Instandhaltung ist informiert', nachtragen: false } } });
    await tick();
    eq('Störung ohne Tasten: Frage', g.q(), 'Keine Rüsttasten an dieser Anlage');
    eq('Störung ohne Tasten: Hinweis', g.text('[data-tw-sub]').indexOf('Störung durch Rüsten') >= 0 && g.one('[data-tw-sub]').classList.contains('tw-warn'), true);
    const h2 = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: BUTTONS, running: null, fault: '', nachtragen: false } } });
    await tick();
    eq('ohne Störung: kein Hinweis', h2.one('[data-tw-sub]').hidden && !h2.one('[data-tw-sub]').classList.contains('tw-warn'), true);
  },

  'Rüsten: läuft eine – Kasten mit Text, laufende Taste gesperrt, „Fertig“ beendet': async () => {
    const run = { text: 'Rüsten: Formatwechsel seit 14:02', overrun: false };
    const btns = [{ id: 'b1', name: 'Formatwechsel', current: true }, { id: 'b2', name: 'Werkzeugwechsel', current: false }];
    const p = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: btns, running: run, fault: '', nachtragen: false } } });
    await tick();
    eq('Frage auch ohne Karte (am kleinen Bildschirm blendet sie das CSS aus, nicht das Skript)', p.q(), 'Es wird gerüstet');
    eq('Kasten', p.text('.tw-run').indexOf('Formatwechsel seit 14:02') >= 0 && p.text('.tw-run').indexOf('Höchstdauer') < 0, true);
    eq('Fertig und Tasten', p.tiles().join('|'), 'Fertig|Formatwechselläuft|Werkzeugwechsel');
    eq('laufende Taste gesperrt', p.tile('Formatwechsel').disabled, true);
    eq('andere Taste frei', !!p.tile('Werkzeugwechsel').disabled, false);
    eq('Kürzelfeld auch bei laufender Rüstzeit (ohne Karte)', p.text('.tw-field label'), 'Kürzel/Name (freiwillig)');
    eq('Weiter heißt Fertig und ist frei', p.next().textContent + '/' + p.next().disabled, 'Fertig/false');
    p.tile('Formatwechsel').fire('click'); await tick();
    eq('gesperrte Taste sendet nichts', p.posts().length, 0);
    p.post = async () => resp(200, JSON.stringify({ ok: true, message: 'Rüsten beendet.' }));
    await p.advance(400);
    await p.tap('Fertig'); await tick();
    const f = p.posts()[0];
    eq('Adresse', f.url, '/terminal/rusten/finish');
    eq('Werte', JSON.stringify(f.o.body.parts.slice(0, 1)), JSON.stringify([['infra', fx.ids.Wurzel]]));
    eq('Danke', p.text('[data-tw-donemsg]'), 'Rüsten beendet.');
    // Wechsel der Taste bei laufender Rüstzeit: das Kürzel geht mit, mit Karte kein Feld
    const w = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: btns, running: run, fault: '', nachtragen: false } } });
    await tick();
    const wi = w.one('.tw-field input'); wi.value = 'CD'; wi.fire('input');
    w.post = async () => resp(200, JSON.stringify({ ok: true, message: 'Rüsten gestartet.' }));
    await w.advance(400);
    await w.tap('Werkzeugwechsel'); await tick();
    eq('Wechsel: Adresse', (w.posts()[0] || {}).url, '/terminal/rusten/start');
    eq('Wechsel: Werte', JSON.stringify(w.posts()[0].o.body.parts.slice(0, 3)), JSON.stringify([['infra', fx.ids.Wurzel], ['button_id', 'b2'], ['name', 'CD']]));
    const wc = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: btns, running: run, fault: '', nachtragen: false } } });
    await tick();
    wc.setCard('B. Beispiel'); wc.document.emit('pdh-card-login', true);
    eq('Wechsel mit Karte: kein Feld', !!wc.one('.tw-field'), false);
    // Weiter (heißt Fertig) beendet ebenso; Höchstdauer überschritten steht im Kasten
    const q = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: btns, running: { text: run.text, overrun: true }, fault: '', nachtragen: false } } });
    await tick();
    eq('Höchstdauer überschritten', q.text('.tw-run').indexOf('Höchstdauer überschritten') >= 0, true);
    q.post = async () => resp(200, JSON.stringify({ ok: true, message: 'Rüsten beendet.' }));
    await q.advance(400);
    q.next().fire('click'); await tick(); await tick();
    eq('Weiter: Adresse', (q.posts()[0] || {}).url, '/terminal/rusten/finish');
  },

  'Rüsten: 409 mit reload holt die Anlage neu und zeigt „Fertig“; Netzfehler: gleiche Kennung nur bei gleicher Taste und Anlage': async () => {
    const run = { text: 'Rüsten: Formatwechsel seit 15:30', overrun: false };
    const btnsRun = [{ id: 'b1', name: 'Formatwechsel', current: true }, { id: 'b2', name: 'Werkzeugwechsel', current: false }];
    const p = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: BUTTONS, running: null, fault: '', nachtragen: false } } });
    await tick();
    p.post = async () => {
      p.canMap[fx.ids.Wurzel] = { can: true, buttons: btnsRun, running: run, fault: '', nachtragen: false }; // inzwischen hat ein anderes Gerät begonnen
      return resp(409, JSON.stringify({ ok: false, step: 'taste', reload: true, error: 'Diese Rüstzeit läuft bereits.' }));
    };
    await p.advance(400);
    await p.tap('Formatwechsel'); await tick(); await tick();
    eq('Leseroute neu geholt', p.fetches.filter(f => /\/anlage\?/.test(f.url)).length, 2);
    eq('jetzt Fertig', p.tiles()[0], 'Fertig');
    eq('Hinweis', p.note(), 'Diese Rüstzeit läuft bereits.');
    eq('nicht fertig', p.doneShown(), false);
    // Netzfehler beim Starten: dieselbe Kennung beim nächsten Tippen derselben Taste
    const q = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: BUTTONS, running: null, fault: '', nachtragen: false } } });
    await tick();
    q.post = async () => { throw new Error('offline'); };
    await q.advance(400);
    await q.tap('Werkzeugwechsel'); await tick(); await tick();
    eq('Offline-Hinweis', q.note().indexOf('Keine Verbindung') === 0, true);
    await q.advance(400);
    await q.tap('Werkzeugwechsel'); await tick(); await tick();
    eq('gleiche Taste: gleiche Kennung', q.onceOf(q.posts()[0]) === q.onceOf(q.posts()[1]) && !!q.onceOf(q.posts()[0]), true);
    // andere Taste nach dem Netzfehler: neue Kennung
    await q.advance(400);
    await q.tap('Formatwechsel'); await tick(); await tick();
    eq('drei Versuche', q.posts().length, 3);
    eq('andere Taste: neue Kennung', q.onceOf(q.posts()[2]) !== q.onceOf(q.posts()[1]), true);
    q.post = async () => resp(200, JSON.stringify({ ok: true, again: true, message: 'Rüsten gestartet.' }));
    await q.advance(400);
    await q.tap('Formatwechsel'); await tick(); await tick();
    eq('Wiederholung mit gleicher Kennung', q.onceOf(q.posts()[3]) === q.onceOf(q.posts()[2]), true);
    eq('Danke', q.doneShown(), true);
  },

  'Einmal-Kennung: wechselt die gewählte Anlage nach einem Netzfehler, entsteht eine neue Kennung (alle Assistenten)': async () => {
    const ok = { can: true, buttons: BUTTONS, running: null, fault: '', nachtragen: false };
    const p = load({ fn: 'rusten', fault: 'multi', canMap: { [fx.ids.K01]: ok, [fx.ids.K02]: ok } });
    await tick();
    p.post = async () => { throw new Error('offline'); };
    await p.tap('K01');
    await p.advance(400);
    await p.tap('Formatwechsel'); await tick(); await tick();
    eq('erster Versuch', p.posts().length, 1);
    // zurück zur Anlagenwahl, andere Anlage, dieselbe Taste
    await p.click('[data-tw-back]');
    await p.tap('K02');
    await p.advance(400);
    await p.tap('Formatwechsel'); await tick(); await tick();
    eq('zweiter Versuch', p.posts().length, 2);
    eq('andere Anlage: neue Kennung', p.onceOf(p.posts()[0]) !== p.onceOf(p.posts()[1]) && !!p.onceOf(p.posts()[1]), true);
    eq('zweiter Versuch an K02', JSON.stringify(p.posts()[1].o.body.parts[0]), JSON.stringify(['infra', fx.ids.K02]));
  },

  // ---- Rüstzeit nachtragen (Aufgabe 7): taste → Nachtragen → nachtaste → beginn → dauer → pruefen ----

  'Nachtragen: die Taste gibt es nur mit „nachtragen“ der Leseroute, als letzte Kachel hinter den Rüsttasten (Nebenaktion)': async () => {
    const a = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: BUTTONS, running: null, fault: '', nachtragen: false } } });
    await tick();
    eq('ohne Nachtragen', a.tiles().join('|'), 'Formatwechsel|Werkzeugwechsel');
    const b = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: BUTTONS, running: null, fault: '', nachtragen: true } } });
    await tick();
    eq('mit Nachtragen', b.tiles().join('|'), 'Formatwechsel|Werkzeugwechsel|Nachtragen');
    eq('Nebenaktion: Rand der Hauptwahl (here), die Rüsttasten nicht', b.tile('Nachtragen').classList.contains('here') && !b.tile('Formatwechsel').classList.contains('here'), true);
    const run = { text: 'Rüsten: Formatwechsel seit 14:02', overrun: false };
    const btns = [{ id: 'b1', name: 'Formatwechsel', current: true }, { id: 'b2', name: 'Werkzeugwechsel', current: false }];
    const c = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: btns, running: run, fault: '', nachtragen: true } } });
    await tick();
    eq('laufende Rüstzeit: Fertig, Tasten, Nachtragen', c.tiles().join('|'), 'Fertig|Formatwechselläuft|Werkzeugwechsel|Nachtragen');
    // ohne die Auswahlwerte der Seite (Seitendaten ago/dur) gibt es den Weg nicht
    const d = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: BUTTONS, running: null, fault: '', nachtragen: true } },
      before: (doc) => { const el = doc.getElementById('tw-data'); const j = JSON.parse(el.textContent); delete j.ago; delete j.dur; el.textContent = JSON.stringify(j); } });
    await tick();
    eq('ohne Auswahlwerte', d.tiles().join('|'), 'Formatwechsel|Werkzeugwechsel');
  },

  'Nachtragen: Ablauf bis Prüfen, nur Werte der Auswahl, Dauer nur bis zum Beginn, gesendete Felder, Danke': async () => {
    const p = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: BUTTONS, running: null, fault: '', nachtragen: true } } });
    await tick();
    eq('Schritt 1', dots(p), 'Schritt 1 von 1');
    await p.tap('Nachtragen'); await p.advance(400);
    eq('Frage Taste', p.q(), 'Welche Rüstzeit wird nachgetragen?');
    eq('Punkte', dots(p), 'Schritt 2 von 5');
    eq('Tasten', p.tiles().join('|'), 'Formatwechsel|Werkzeugwechsel');
    await p.tap('Werkzeugwechsel'); await p.advance(400);
    eq('Frage Beginn', p.q(), 'Wann hat es angefangen?');
    eq('Beginn-Auswahl', p.tiles().join('|'), 'vor 15 min|vor 30 min|vor 1 h|vor 2 h|vor 4 h|vor 8 h');
    await p.tap('vor 30 min'); await p.advance(400);
    eq('Frage Dauer', p.q(), 'Wie lange hat es gedauert?');
    eq('nur Dauern bis zum Beginn', p.tiles().join('|'), '5 min|10 min|15 min|30 min');
    await p.tap('15 min'); await p.advance(400);
    eq('Prüfen', p.q(), 'Alles richtig?');
    eq('Punkte Prüfen', dots(p), 'Schritt 5 von 5');
    const sum = p.text('.tw-sum');
    eq('Zusammenfassung', ['Wo', 'Rüsttaste', 'Werkzeugwechsel', 'Beginn', 'vor 30 min', 'Dauer', '15 min'].every(x => sum.indexOf(x) >= 0), true);
    eq('Kürzelfeld ohne Karte', p.text('.tw-field label'), 'Kürzel/Name (freiwillig)');
    eq('Taste heißt Nachtragen', p.next().textContent, 'Nachtragen');
    const inp = p.one('.tw-field input'); inp.value = 'AB'; inp.fire('input');
    p.post = async () => resp(200, JSON.stringify({ ok: true, message: 'Rüstzeit nachgetragen.' }));
    p.next().fire('click'); await tick(); await tick();
    eq('ein Absenden', p.posts().length, 1);
    const f = p.posts()[0];
    eq('Adresse', f.url, '/terminal/rusten/add');
    eq('Felder', JSON.stringify(f.o.body.parts.slice(0, 5)), JSON.stringify([['infra', fx.ids.Wurzel], ['button_id', 'b2'], ['ago', '30'], ['dur', '15'], ['name', 'AB']]));
    eq('Person angezeigt', JSON.stringify(f.o.body.parts.filter(x => x[0] === 'tw_person')), JSON.stringify([['tw_person', '']]));
    eq('Kennung', /^[0-9a-f]{32}$/.test(p.onceOf(f)), true);
    eq('Danke', p.text('[data-tw-donemsg]'), 'Rüstzeit nachgetragen.');
    eq('Danke sichtbar', p.doneShown(), true);
  },

  'Nachtragen: Zurück führt einen Schritt zurück und behält die Wahl; ein früherer Beginn streicht eine zu lange Dauer': async () => {
    const p = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: BUTTONS, running: null, fault: '', nachtragen: true } } });
    await tick();
    await p.tap('Nachtragen'); await p.advance(400);
    await p.tap('Formatwechsel'); await p.advance(400);
    await p.tap('vor 4 h'); await p.advance(400);
    eq('Dauern bis 4 h', p.tiles().join('|'), '5 min|10 min|15 min|30 min|45 min|1 h|1,5 h|2 h');
    await p.tap('2 h'); await p.advance(400);
    eq('Prüfen', p.q(), 'Alles richtig?');
    await p.click('[data-tw-back]');
    eq('zurück zur Dauer', p.q(), 'Wie lange hat es gedauert?');
    eq('Dauer bleibt gewählt', p.tile('2 h').classList.contains('on'), true);
    await p.click('[data-tw-back]');
    eq('zurück zum Beginn', p.q(), 'Wann hat es angefangen?');
    eq('Beginn bleibt gewählt', p.tile('vor 4 h').classList.contains('on'), true);
    // früherer Beginn: die Dauer 2 h passt nicht mehr und ist gestrichen
    await p.tap('vor 30 min'); await p.advance(400);
    eq('Dauern bis 30 min', p.tiles().join('|'), '5 min|10 min|15 min|30 min');
    eq('keine Dauer gewählt', p.all('.tw-tile').filter(t => t.classList.contains('on')).length, 0);
    p.next().fire('click'); await tick();
    eq('Weiter ohne Dauer: Hinweis', p.note(), 'Bitte antippen, wie lange es gedauert hat.');
    eq('noch bei der Dauer', p.q(), 'Wie lange hat es gedauert?');
    await p.click('[data-tw-back]'); await p.click('[data-tw-back]');
    eq('zurück zur Taste', p.q(), 'Welche Rüstzeit wird nachgetragen?');
    eq('Taste bleibt gewählt', p.tile('Formatwechsel').classList.contains('on'), true);
    await p.click('[data-tw-back]');
    eq('zurück zur Tastenwahl des Rüstens', p.q(), 'Was wird gerüstet?');
    eq('Rüsten-Schritte wieder 1 von 1', dots(p), 'Schritt 1 von 1');
    eq('Taste „Nachtragen“ wieder da', p.tiles().slice(-1)[0], 'Nachtragen');
    // Nachtragen erneut: die frühere Taste ist noch gewählt
    await p.tap('Nachtragen'); await p.advance(400);
    eq('Taste noch gewählt', p.tile('Formatwechsel').classList.contains('on'), true);
  },

  'Nachtragen: mit Karte kein Kürzelfeld; 422 am Beginn zeigt den Hinweis und lässt die Wahl; 422 an der Taste lädt die Anlage neu; Netzfehler: gleiche Kennung nur bei gleichen Angaben': async () => {
    const p = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: BUTTONS, running: null, fault: '', nachtragen: true } } });
    await tick();
    p.setCard('B. Beispiel'); p.document.emit('pdh-card-login', true);
    await p.tap('Nachtragen'); await p.advance(400);
    await p.tap('Formatwechsel'); await p.advance(400);
    await p.tap('vor 1 h'); await p.advance(400);
    await p.tap('30 min'); await p.advance(400);
    eq('Prüfen mit Karte', p.q(), 'Alles richtig?');
    eq('kein Kürzelfeld mit Karte', !!p.one('.tw-field'), false);
    eq('Von der Person', p.text('.tw-sum').indexOf('B. Beispiel') >= 0, true);
    // Server meldet badtime: Schritt Beginn mit Hinweis, Wahl bleibt
    p.post = async () => resp(422, JSON.stringify({ ok: false, step: 'beginn', error: 'Die Zeiten passen nicht.' }));
    p.next().fire('click'); await tick(); await tick();
    eq('Schritt Beginn', p.q(), 'Wann hat es angefangen?');
    eq('Hinweis', p.note(), 'Die Zeiten passen nicht.');
    eq('Wahl bleibt', p.tile('vor 1 h').classList.contains('on'), true);
    eq('nicht fertig', p.doneShown(), false);
    const f = p.posts()[0];
    eq('Felder mit Karte', JSON.stringify(f.o.body.parts.slice(0, 5)), JSON.stringify([['infra', fx.ids.Wurzel], ['button_id', 'b1'], ['ago', '60'], ['dur', '30'], ['name', '']]));
    eq('Person der Karte', JSON.stringify(f.o.body.parts.filter(x => x[0] === 'tw_person')), JSON.stringify([['tw_person', 'B. Beispiel']]));
    // Taste gibt es nicht mehr: Schritt Taste, Anlage neu geholt (nur eine Taste übrig)
    await p.advance(400);
    p.next().fire('click'); await tick(); await p.advance(400); // Beginn → Dauer
    p.next().fire('click'); await tick(); await p.advance(400); // Dauer → Prüfen
    eq('wieder bei Prüfen', p.q(), 'Alles richtig?');
    const fetchesBefore = p.fetches.filter(x => /\/anlage\?/.test(x.url)).length;
    p.post = async () => {
      p.canMap[fx.ids.Wurzel] = { can: true, buttons: [BUTTONS[1]], running: null, fault: '', nachtragen: true };
      return resp(422, JSON.stringify({ ok: false, step: 'nachtaste', reload: true, error: 'Diese Rüsttaste gibt es hier nicht (mehr).' }));
    };
    p.next().fire('click'); await tick(); await tick(); await tick();
    eq('Leseroute neu geholt', p.fetches.filter(x => /\/anlage\?/.test(x.url)).length, fetchesBefore + 1);
    eq('Schritt Taste', p.q(), 'Welche Rüstzeit wird nachgetragen?');
    eq('neue Tasten', p.tiles().join('|'), 'Werkzeugwechsel');
    eq('Hinweis Taste', p.note(), 'Diese Rüsttaste gibt es hier nicht (mehr).');
    eq('alte Taste gilt nicht mehr', p.all('.tw-tile').filter(t => t.classList.contains('on')).length, 0);
    await p.advance(400);
    p.next().fire('click'); await tick();
    eq('Weiter ohne gültige Taste: Hinweis', p.note(), 'Bitte eine Rüsttaste antippen.');
    // Netzfehler beim Absenden: gleiche Kennung bei gleichen Angaben, neue bei anderer Dauer
    const q = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: BUTTONS, running: null, fault: '', nachtragen: true } } });
    await tick();
    await q.tap('Nachtragen'); await q.advance(400);
    await q.tap('Formatwechsel'); await q.advance(400);
    await q.tap('vor 1 h'); await q.advance(400);
    await q.tap('30 min'); await q.advance(400);
    q.post = async () => { throw new Error('offline'); };
    q.next().fire('click'); await tick(); await tick();
    eq('Offline-Hinweis', q.note().indexOf('Keine Verbindung') === 0, true);
    eq('Taste heißt Nochmal', q.next().textContent, 'Nochmal');
    await q.advance(400);
    q.next().fire('click'); await tick(); await tick();
    eq('zwei Versuche', q.posts().length, 2);
    eq('gleiche Angaben: gleiche Kennung', q.onceOf(q.posts()[0]) === q.onceOf(q.posts()[1]) && !!q.onceOf(q.posts()[0]), true);
    // andere Dauer: neue Kennung (sonst meldete der Server „schon erledigt“ für etwas, das nie gespeichert wurde)
    await q.click('[data-tw-back]');
    await q.tap('15 min'); await q.advance(400);
    q.next().fire('click'); await tick(); await tick();
    eq('drei Versuche', q.posts().length, 3);
    eq('andere Dauer: neue Kennung', q.onceOf(q.posts()[2]) !== q.onceOf(q.posts()[1]), true);
    eq('dritter Versuch mit 15', JSON.stringify(q.posts()[2].o.body.parts[3]), JSON.stringify(['dur', '15']));
    q.post = async () => resp(200, JSON.stringify({ ok: true, again: true, message: 'Rüstzeit nachgetragen.' }));
    await q.advance(400);
    q.next().fire('click'); await tick(); await tick();
    eq('Wiederholung mit gleicher Kennung', q.onceOf(q.posts()[3]) === q.onceOf(q.posts()[2]), true);
    eq('Danke', q.doneShown(), true);
  },

  'Nachtragen: 429, 500 und 403 lassen den Bediener im Weg Nachtragen (Prüfen), mit allen Eingaben und derselben Kennung': async () => {
    for (const c of [[429, 'pruefen', 'Zu viele Vorgänge an dieser Anlage – bitte kurz warten.'], [500, 'pruefen', 'Das hat nicht geklappt – bitte nochmal versuchen.'],
      [403, 'pruefen', 'Keine Berechtigung zum Rüsten an dieser Anlage.'], [429, 'taste', 'Zu viele Vorgänge an dieser Anlage – bitte kurz warten.']]) {
      const p = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: BUTTONS, running: null, fault: '', nachtragen: true } } });
      await tick();
      await p.tap('Nachtragen'); await p.advance(400);
      await p.tap('Werkzeugwechsel'); await p.advance(400);
      await p.tap('vor 1 h'); await p.advance(400);
      await p.tap('30 min'); await p.advance(400);
      const inp = p.one('.tw-field input'); inp.value = 'AB'; inp.fire('input');
      const tag = c[0] + '/' + c[1];
      p.post = async () => resp(c[0], JSON.stringify({ ok: false, step: c[1], error: c[2] }));
      p.next().fire('click'); await tick(); await tick();
      eq(tag + ': bleibt bei Prüfen', p.q(), 'Alles richtig?');
      eq(tag + ': Meldung', p.note(), c[2]);
      eq(tag + ': kein Startfeld mit Rüsttasten', p.all('.tw-tile').length, 0);
      eq(tag + ': Taste heißt Nachtragen', p.next().textContent, 'Nachtragen');
      eq(tag + ': Kürzel bleibt', p.one('.tw-field input').value, 'AB');
      eq(tag + ': Zusammenfassung', ['Werkzeugwechsel', 'vor 1 h', '30 min'].every(x => p.text('.tw-sum').indexOf(x) >= 0), true);
      // erneutes Senden: wieder Nachtragen, dieselbe Einmal-Kennung
      await p.advance(400);
      p.next().fire('click'); await tick(); await tick();
      eq(tag + ': zwei Versuche', p.posts().length, 2);
      eq(tag + ': beide an /add', p.posts().every(f => f.url === '/terminal/rusten/add'), true);
      eq(tag + ': dieselbe Kennung', !!p.onceOf(p.posts()[0]) && p.onceOf(p.posts()[0]) === p.onceOf(p.posts()[1]), true);
    }
  },

  // ---- Korrekturwelle nach der Schlussprüfung ----

  'F1 Stillstand: Netzfehler, dann ein anderer Grund – neue Kennung; derselbe Grund – dieselbe': async () => {
    const p = load({ fn: 'stillstand', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, reasons: REASONS.slice(0, 2), running: null } } });
    await tick();
    p.post = async () => { throw new Error('offline'); };
    await p.advance(400);
    await p.tap('Material fehlt'); await tick(); await tick();
    eq('Offline-Hinweis', p.note().indexOf('Keine Verbindung') === 0, true);
    await p.advance(400);
    await p.tap('Wartung'); await tick(); await tick();
    eq('zwei Versuche', p.posts().length, 2);
    eq('anderer Grund: neue Kennung', !!p.onceOf(p.posts()[1]) && p.onceOf(p.posts()[1]) !== p.onceOf(p.posts()[0]), true);
    await p.advance(400);
    await p.tap('Wartung'); await tick(); await tick();
    eq('derselbe Grund: dieselbe Kennung', p.onceOf(p.posts()[2]), p.onceOf(p.posts()[1]));
  },

  'F4 Foto: solange ein Foto vorbereitet wird, ist Weiter gesperrt; gesendet wird, was die Vorschau zeigt': async () => {
    const p = load({ fault: 'pick', camera: true, canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await tick();
    await p.tap('Lager klemmt'); await p.advance(400);
    p.next().fire('click'); await tick(); await p.advance(400);
    await p.tap('Anlage steht');
    eq('Foto', p.q(), 'Foto dazu?');
    await p.advance(400);
    let fail = null;
    p.win.createImageBitmap = () => new Promise((ok, no) => { fail = no; }); // Verkleinern dauert
    const file = p.one('input[type="file"]');
    file.files = [{ type: 'image/jpeg', name: 'f1.jpg', size: 10 }]; file.fire('change'); await tick();
    eq('Weiter gesperrt', p.next().disabled, true);
    eq('Hinweis', p.note(), 'Foto wird vorbereitet …');
    p.next().fire('click'); await tick();
    eq('bleibt beim Foto', p.q(), 'Foto dazu?');
    // zurück und über die Kachel wieder vor: auch das wartet
    await p.click('[data-tw-back]');
    await p.tap('Anlage steht');
    eq('Kachel wartet ebenso', p.q(), 'Läuft die Anlage noch?');
    eq('nichts gesendet', p.posts().length, 0);
    fail(new Error('kein Bild')); await tick(); await tick();
    eq('frei nach dem Vorbereiten', p.next().disabled, false);
    await p.tap('Anlage steht'); await p.advance(400);
    eq('Vorschau', p.all('.tw-photo').length, 1);
    eq('Weiter', p.next().textContent, 'Weiter');
    eq('Hinweis weg', p.note(), '');
    p.next().fire('click'); await tick();
    eq('Prüfen', p.q(), 'Alles richtig?');
    eq('ein Foto in der Zusammenfassung', p.text('.tw-sum').indexOf('Fotos1') >= 0, true);
    await p.advance(400);
    p.next().fire('click'); await tick(); await tick();
    eq('ein Foto gesendet', p.posts()[0].o.body.parts.filter(x => x[0] === 'files').length, 1);
  },

  'F5 Leerlauf: beim Senden und bei „Keine Verbindung“ kein Zurück; danach läuft der Zähler wieder': async () => {
    const p = load();
    p.dispatched = [];
    p.win.CustomEvent = class { constructor(t) { this.type = t; } };
    p.document.dispatchEvent = e => { p.dispatched.push(e.type); return true; };
    await toPruefen(p);
    p.post = () => new Promise(() => {}); // keine Antwort: nach 20 s „Keine Verbindung“
    p.next().fire('click'); await tick();
    eq('beim Senden angehalten', p.body.dataset.idleHold, '1');
    await p.advance(20000); await tick();
    eq('Keine Verbindung', p.note().indexOf('Keine Verbindung') === 0, true);
    eq('weiter angehalten', p.body.dataset.idleHold, '1');
    await p.advance(300000);
    eq('kein „Noch da?“', p.idleShown(), false);
    eq('nicht zurück', p.replaced.length, 0);
    eq('Zähler noch nicht neu', p.dispatched.indexOf('pdh-idle-reset'), -1);
    // Nochmal: Fehler am Schritt – der Ausgang ist klar, der Zähler läuft wieder
    p.post = async () => resp(500, JSON.stringify({ ok: false, step: 'pruefen', error: 'Das hat nicht geklappt – bitte nochmal versuchen.' }));
    p.next().fire('click'); await tick(); await tick();
    eq('frei', p.body.dataset.idleHold || '', '');
    eq('Zähler neu gestartet', p.dispatched.indexOf('pdh-idle-reset') >= 0, true);
    await p.advance(99000);
    eq('nach 99 s kein „Noch da?“', p.idleShown(), false);
    await p.advance(1000);
    eq('nach 100 s wieder „Noch da?“', p.idleShown(), true);
  },

  'F8 Foto: Dateiname nach dem gesendeten Format': async () => {
    const p = load({ fault: 'pick', camera: true, canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await tick();
    await p.tap('Lager klemmt'); await p.advance(400);
    p.next().fire('click'); await tick(); await p.advance(400);
    await p.tap('Anlage steht');
    const file = p.one('input[type="file"]');
    file.files = [{ type: 'image/gif', name: 'a.gif' }, { type: 'image/png', name: 'b.png' }, { type: 'image/jpeg', name: 'c.jpeg' }];
    file.fire('change'); await tick(); await tick();
    await p.advance(400);
    p.next().fire('click'); await tick();
    await p.advance(400);
    p.next().fire('click'); await tick(); await tick();
    const names = p.posts()[0].o.body.parts.filter(x => x[0] === 'files').map(x => x[2]).join(',');
    eq('Dateinamen', names, 'foto1.gif,foto2.png,foto3.jpg');
  },

  'P1 Rüsten: Netzfehler beim Tastenwechsel – die Fußtaste heißt „Nochmal“ und wiederholt den Wechsel': async () => {
    const run = { text: 'Rüsten: Formatwechsel seit 14:02', overrun: false };
    const btns = [{ id: 'b1', name: 'Formatwechsel', current: true }, { id: 'b2', name: 'Werkzeugwechsel', current: false }];
    const p = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: btns, running: run, fault: '', nachtragen: false } } });
    await tick();
    p.post = async () => { throw new Error('offline'); };
    await p.advance(400);
    await p.tap('Werkzeugwechsel'); await tick(); await tick();
    eq('Offline-Hinweis', p.note().indexOf('Keine Verbindung') === 0, true);
    eq('Fußtaste', p.next().textContent, 'Nochmal');
    p.post = async () => resp(200, JSON.stringify({ ok: true, message: 'Rüsten gestartet.' }));
    await p.advance(400);
    p.next().fire('click'); await tick(); await tick();
    eq('zwei Versuche', p.posts().length, 2);
    eq('Wiederholung: Start', p.posts()[1].url, '/terminal/rusten/start');
    eq('Wiederholung: Taste', JSON.stringify(p.posts()[1].o.body.parts[1]), JSON.stringify(['button_id', 'b2']));
    eq('Wiederholung: dieselbe Kennung', p.onceOf(p.posts()[1]), p.onceOf(p.posts()[0]));
    // „Fertig“ als Kachel bleibt möglich und beendet
    const q = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: btns, running: run, fault: '', nachtragen: false } } });
    await tick();
    q.post = async () => { throw new Error('offline'); };
    await q.advance(400);
    await q.tap('Werkzeugwechsel'); await tick(); await tick();
    q.post = async () => resp(200, JSON.stringify({ ok: true, message: 'Rüsten beendet.' }));
    await q.advance(400);
    await q.tap('Fertig'); await tick();
    eq('Kachel Fertig beendet', (q.posts()[1] || {}).url, '/terminal/rusten/finish');
    // ohne Netzfehler heißt sie weiter „Fertig“
    const r = load({ fn: 'rusten', fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, buttons: btns, running: run, fault: '', nachtragen: false } } });
    await tick();
    eq('ohne Netzfehler', r.next().textContent, 'Fertig');
  },

  'P4/G2 Melden: nach verlorener Antwort geändert – neutraler Hinweis „Schon gespeichert – vielleicht mit einer früheren Eingabe …“': async () => {
    const p = load({ fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await faultToPruefen(p);
    p.post = async () => { throw new Error('offline'); };
    p.next().fire('click'); await tick(); await tick();
    eq('Offline-Hinweis', p.note().indexOf('Keine Verbindung') === 0, true);
    const inp = p.one('.tw-field input'); inp.value = 'XY'; inp.fire('input');
    p.post = async () => resp(200, JSON.stringify({ ok: true, again: true, message: 'Störung gemeldet – danke.' }));
    await p.advance(400);
    p.next().fire('click'); await tick(); await tick();
    eq('dieselbe Kennung', p.onceOf(p.posts()[1]), p.onceOf(p.posts()[0]));
    eq('Hinweis', p.text('[data-tw-donemsg]'), T_EARLIER_TEST);
    await p.advance(3000);
    eq('steht länger (6 s)', p.replaced.length, 0);
    await p.advance(3000);
    eq('dann zurück', p.replaced.length, 1);
    // unverändert wiederholt: der Text des Servers
    const q = load({ fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await faultToPruefen(q);
    q.post = async () => { throw new Error('offline'); };
    q.next().fire('click'); await tick(); await tick();
    q.post = async () => resp(200, JSON.stringify({ ok: true, again: true, message: 'Störung gemeldet – danke.' }));
    await q.advance(400);
    q.next().fire('click'); await tick(); await tick();
    eq('unverändert', q.text('[data-tw-donemsg]'), 'Störung gemeldet – danke.');
  },

  // ---- Korrekturrunde 2 ----

  'G1 „unklar“ bleibt „unklar“, auch mit geänderten Eingaben': async () => {
    const p = load({ fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await faultToPruefen(p);
    p.post = async () => { throw new Error('offline'); };
    p.next().fire('click'); await tick(); await tick();
    const inp = p.one('.tw-field input'); inp.value = 'XY'; inp.fire('input');
    const unclear = 'Ob das angekommen ist, ist unklar – bitte in der Liste nachsehen.';
    p.post = async () => resp(200, JSON.stringify({ ok: true, again: true, unclear: true, message: unclear }));
    await p.advance(400);
    p.next().fire('click'); await tick(); await tick();
    eq('Unklar-Text', p.text('[data-tw-donemsg]'), unclear);
    await p.advance(3000);
    eq('steht 6 s', p.replaced.length, 0);
    await p.advance(3000);
    eq('dann zurück', p.replaced.length, 1);
  },

  'G2 A verloren, B unter derselben Kennung gespeichert (Antwort verloren), B nochmal: neutraler Hinweis': async () => {
    const p = load({ fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await faultToPruefen(p);
    p.post = async () => { throw new Error('offline'); };
    p.next().fire('click'); await tick(); await tick(); // A: kam nie an
    const inp = p.one('.tw-field input'); inp.value = 'B'; inp.fire('input');
    await p.advance(400);
    p.next().fire('click'); await tick(); await tick(); // B: gespeichert, Antwort verloren
    eq('B mit derselben Kennung', p.onceOf(p.posts()[1]), p.onceOf(p.posts()[0]));
    p.post = async () => resp(200, JSON.stringify({ ok: true, again: true, message: 'Störung gemeldet – danke.' }));
    await p.advance(400);
    p.next().fire('click'); await tick(); await tick(); // B unverändert nochmal
    eq('drei Versuche, eine Kennung', p.onceOf(p.posts()[2]), p.onceOf(p.posts()[0]));
    eq('kein Behaupten einer Fassung', p.text('[data-tw-donemsg]'), T_EARLIER_TEST);
  },

  'G2 A angekommen (Antwort verloren), B gesendet – und zurück zu A: neutraler Hinweis': async () => {
    const run = async back => {
      const p = load({ fault: 'pick', canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
      await faultToPruefen(p);
      p.post = async () => { throw new Error('offline'); };
      p.next().fire('click'); await tick(); await tick(); // A: gespeichert, Antwort verloren
      const inp = p.one('.tw-field input');
      inp.value = 'B'; inp.fire('input');
      if (back) { // B ebenfalls verloren, dann wieder A
        await p.advance(400);
        p.next().fire('click'); await tick(); await tick();
        p.one('.tw-field input').value = ''; p.one('.tw-field input').fire('input');
      }
      p.post = async () => resp(200, JSON.stringify({ ok: true, again: true, message: 'Störung gemeldet – danke.' }));
      await p.advance(400);
      p.next().fire('click'); await tick(); await tick();
      return p.text('[data-tw-donemsg]');
    };
    eq('A angekommen, B gesendet', await run(false), T_EARLIER_TEST);
    eq('A, B, wieder A', await run(true), T_EARLIER_TEST);
  },

  'G5 Leerlauf: „Keine Verbindung“ hält höchstens 10 Minuten nach der letzten Berührung an': async () => {
    const p = load();
    p.dispatched = [];
    p.win.CustomEvent = class { constructor(t) { this.type = t; } };
    p.document.dispatchEvent = e => { p.dispatched.push(e.type); return true; };
    await toPruefen(p);
    p.post = async () => { throw new Error('offline'); };
    p.next().fire('click'); await tick(); await tick();
    eq('Keine Verbindung', p.note().indexOf('Keine Verbindung') === 0, true);
    eq('angehalten', p.body.dataset.idleHold, '1');
    await p.advance(300000);
    p.document.emit('pointerdown'); // Berührung nach 5 min: die 10 Minuten zählen neu
    // Rückkehrzeit des Terminals 120 s (data-idle): Halt löst 600 − 120 = 480 s nach der Berührung, „Noch da?“ 20 s vor der Rückkehr
    await p.advance(479000);
    eq('nach 479 s weiter angehalten', p.body.dataset.idleHold, '1');
    eq('noch kein Zähler-Neustart', p.dispatched.indexOf('pdh-idle-reset'), -1);
    await p.advance(1000);
    eq('nach 480 s gelöst', p.body.dataset.idleHold || '', '');
    eq('Zähler neu gestartet', p.dispatched.indexOf('pdh-idle-reset') >= 0, true);
    await p.advance(99000);
    eq('noch kein „Noch da?“', p.idleShown(), false);
    await p.advance(1000);
    eq('„Noch da?“ 20 s vor den 10 Minuten', p.idleShown(), true);
  },

  'G5 Leerlauf: während wirklich gesendet wird, läuft die Obergrenze nicht': async () => {
    const p = load();
    p.win.CustomEvent = class { constructor(t) { this.type = t; } };
    p.document.dispatchEvent = () => true;
    await toPruefen(p);
    p.post = async () => { throw new Error('offline'); };
    p.next().fire('click'); await tick(); await tick();
    await p.advance(470000); // kurz vor der Obergrenze (480 s)
    p.post = () => new Promise(() => {}); // „Nochmal“: keine Antwort, nach 20 s wieder „Keine Verbindung“
    p.document.emit('pointerdown'); // die Berührung von „Nochmal“: ab ihr zählen die 10 Minuten (H1)
    p.next().fire('click'); await tick();
    await p.advance(15000);
    eq('beim Senden angehalten', p.body.dataset.idleHold, '1');
    await p.advance(5000); await tick();
    eq('wieder Keine Verbindung', p.note().indexOf('Keine Verbindung') === 0, true);
    // das Zeitlimit des Sendens (20 s) verschiebt die Frist nicht: Freigabe 480 s nach der Berührung
    await p.advance(459000);
    eq('479 s nach der Berührung angehalten', p.body.dataset.idleHold, '1');
    await p.advance(1000);
    eq('480 s nach der Berührung gelöst', p.body.dataset.idleHold || '', '');
  },

  'H1 Rückkehr: Berührung bei Minute 9 → zurück bei Minute 19, Eingaben und Name verworfen': async () => {
    // Browser-Speicher, der über die Rückkehr hinweg bleibt (wie im echten Browser)
    const mem = {};
    const storage = { getItem: k => (k in mem ? mem[k] : null), setItem: (k, v) => { mem[k] = String(v); }, removeItem: k => { delete mem[k]; } };
    const p = load({ idle: true, storage });
    await toPruefen(p);
    const inp = p.one('.tw-field input'); inp.value = 'AB'; inp.fire('input');
    p.post = async () => { throw new Error('offline'); };
    const t0 = p.now;
    p.document.emit('pointerdown'); p.next().fire('click'); await tick(); await tick();
    eq('Keine Verbindung', p.note().indexOf('Keine Verbindung') === 0, true);
    await p.advance(t0 + 540000 - p.now);
    p.document.emit('pointerdown'); // Minute 9
    await p.advance(t0 + 660000 - p.now);
    eq('Minute 11: nicht zurück', p.replaced.length, 0);
    await p.advance(t0 + 1120000 - p.now);
    eq('„Noch da?“ 20 s vorher', p.idleShown(), true);
    eq('Eingaben stehen noch', p.api.state.name, 'AB');
    await p.advance(t0 + 1139999 - p.now);
    eq('kurz vor Minute 19: nicht zurück', p.replaced.length, 0);
    await p.advance(1);
    eq('Minute 19: zurück', p.replaced.join(','), '/terminal');
    eq('pdh-idle', p.events.indexOf('pdh-idle') >= 0, true);
    eq('nichts gesendet außer dem einen Versuch', p.posts().length, 1);
    // erneuter Einstieg (dieselbe Seite neu geladen, derselbe Browser-Speicher): nichts von vorher ist übrig
    eq('nichts im Browser-Speicher', Object.keys(mem).join(','), '');
    const q = load({ idle: true, storage });
    eq('neu: Wo?', q.q(), 'Wo?');
    eq('neu: keine Anlage', q.api.state.infra || '', '');
    eq('neu: keine Kennung', q.api.state.once || '', '');
    await toPruefen(q);
    eq('neu: Kürzel-Feld leer', q.one('.tw-field input').value || '', '');
    eq('neu: kein Kürzel', q.api.state.name || '', '');
  },

  'H1 Rückkehr: ohne Berührung genau 10 Minuten nach dem Absenden, nicht nach dem Zeitlimit': async () => {
    const p = load({ idle: true });
    await toPruefen(p);
    p.post = () => new Promise(() => {}); // keine Antwort: nach 20 s „Keine Verbindung“
    const t0 = p.now;
    p.document.emit('pointerdown'); p.next().fire('click'); await tick();
    await p.advance(20000); await tick();
    eq('Keine Verbindung', p.note().indexOf('Keine Verbindung') === 0, true);
    await p.advance(t0 + 599999 - p.now);
    eq('kurz vor 10 Minuten: nicht zurück', p.replaced.length, 0);
    await p.advance(1);
    eq('10 Minuten: zurück', p.replaced.join(','), '/terminal');
  },

  'H1 Rückkehr: Ruhezeit 900 s – die Obergrenze verkürzt sie nicht': async () => {
    const p = load({ idle: true, before: (d, root) => { root.querySelector('body').dataset.idle = '900'; } });
    await toPruefen(p);
    p.post = () => new Promise(() => {});
    const t0 = p.now;
    p.document.emit('pointerdown'); p.next().fire('click'); await tick();
    await p.advance(20000); await tick();
    eq('Keine Verbindung', p.note().indexOf('Keine Verbindung') === 0, true);
    await p.advance(t0 + 880000 - p.now);
    eq('„Noch da?“ 20 s vorher', p.idleShown(), true);
    await p.advance(t0 + 899999 - p.now);
    eq('kurz vor 900 s: nicht zurück', p.replaced.length, 0);
    await p.advance(1);
    eq('900 s: zurück', p.replaced.join(','), '/terminal');
  },

  'H1 Rückkehr: „Weitermachen“ nach der Freigabe hält wieder an – zurück 10 Minuten danach': async () => {
    const p = load({ idle: true });
    await toPruefen(p);
    p.post = async () => { throw new Error('offline'); };
    const t0 = p.now;
    p.document.emit('pointerdown'); p.next().fire('click'); await tick(); await tick();
    await p.advance(t0 + 580000 - p.now);
    eq('„Noch da?“', p.idleShown(), true);
    p.document.emit('pointerdown'); await p.click('[data-tw-idle-ok]'); // Minute 9:40
    eq('wieder angehalten', p.body.dataset.idleHold, '1');
    await p.advance(t0 + 1179999 - p.now);
    eq('kurz vor 10 Minuten nach „Weitermachen“: nicht zurück', p.replaced.length, 0);
    await p.advance(1);
    eq('10 Minuten nach „Weitermachen“: zurück', p.replaced.join(','), '/terminal');
  },

  'H3 Foto: freie Plätze zuerst mit angenommenen Fotos': async () => {
    const p = load({ fault: 'pick', camera: true, canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await tick();
    await p.tap('Lager klemmt'); await p.advance(400);
    p.next().fire('click'); await tick(); await p.advance(400);
    await p.tap('Anlage steht');
    await p.advance(400);
    const pick = async files => { const f = p.one('input[type="file"]'); f.files = files; f.fire('change'); for (let i = 0; i < 4; i++) await tick(); };
    await pick([{ type: 'image/jpeg', name: 'a.jpg', size: 10 }, { type: 'image/jpeg', name: 'b.jpg', size: 11 }]);
    eq('zwei Fotos', p.all('.tw-photo').length, 2);
    p.win.createImageBitmap = () => Promise.reject(new Error('kein Bild'));
    const good = { type: 'image/jpeg', name: 'c.jpg', size: 12 };
    await pick([{ type: 'image/heic', name: 'x.heic', size: 10 }, good]);
    eq('ein Platz frei: das JPEG kommt hinein', p.all('.tw-photo').length, 3);
    eq('Hinweis zum HEIC', p.note(), 'Dieses Bildformat kann das Terminal nicht verarbeiten.');
    p.next().fire('click'); await tick(); await p.advance(400);
    p.next().fire('click'); await tick(); await tick();
    const sent = p.posts()[0].o.body.parts.filter(x => x[0] === 'files');
    eq('das JPEG gesendet', sent.length === 3 && sent[2][1] === good, true);
  },

  'J4 Foto: gemischte Auswahl bei einem freien Platz nennt Format und Höchstzahl': async () => {
    const p = load({ fault: 'pick', camera: true, canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await tick();
    await p.tap('Lager klemmt'); await p.advance(400);
    p.next().fire('click'); await tick(); await p.advance(400);
    await p.tap('Anlage steht');
    await p.advance(400);
    const pick = async files => { const f = p.one('input[type="file"]'); f.files = files; f.fire('change'); for (let i = 0; i < 4; i++) await tick(); };
    await pick([{ type: 'image/jpeg', name: 'a.jpg', size: 10 }, { type: 'image/jpeg', name: 'b.jpg', size: 11 }]);
    eq('zwei Fotos', p.all('.tw-photo').length, 2);
    p.win.createImageBitmap = () => Promise.reject(new Error('kein Bild'));
    await pick([{ type: 'application/pdf', name: 'x.pdf', size: 10 }, { type: 'image/jpeg', name: 'c.jpg', size: 12 }, { type: 'image/jpeg', name: 'd.jpg', size: 13 }]);
    eq('nur ein Foto übernommen', p.all('.tw-photo').length, 3);
    const n = p.note();
    eq('Hinweis nennt das Format', n.indexOf('Dieses Bildformat kann das Terminal nicht verarbeiten.') >= 0, true);
    eq('Hinweis nennt die Höchstzahl', n.indexOf('Höchstens 3 Fotos – die übrigen sind nicht übernommen.') >= 0, true);
  },

  'J1 Foto: zweite Auswahl, während die erste noch verarbeitet wird – nacheinander, nichts verloren': async () => {
    const p = load({ fault: 'pick', camera: true, canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await tick();
    await p.tap('Lager klemmt'); await p.advance(400);
    p.next().fire('click'); await tick(); await p.advance(400);
    await p.tap('Anlage steht');
    await p.advance(400);
    // a hängt beim Lesen, bis der Test es freigibt; alles andere kann der Browser nicht lesen → unverändert (JPEG, klein)
    let release;
    const hang = new Promise((res, rej) => { release = () => rej(new Error('kein Bild')); });
    p.win.createImageBitmap = f => (f.name === 'a.jpg' ? hang : Promise.reject(new Error('kein Bild')));
    const file = n => ({ type: 'image/jpeg', name: n + '.jpg', size: 10 });
    const a = file('a'), b = file('b'), c = file('c'), d = file('d');
    const f1 = p.one('input[type="file"]'); f1.files = [a, b]; f1.fire('change'); await tick();
    eq('erste Auswahl läuft', p.next().disabled, true);
    const f2 = p.one('input[type="file"]'); f2.files = [c, d]; f2.fire('change');
    for (let i = 0; i < 4; i++) await tick();
    eq('zweite wartet auf die erste', p.all('.tw-photo').length, 0);
    release();
    for (let i = 0; i < 6; i++) await tick();
    eq('höchstens drei Fotos', p.all('.tw-photo').length, 3);
    eq('Hinweis: mehr als drei', p.note(), 'Höchstens 3 Fotos – die übrigen sind nicht übernommen.');
    eq('Weiter frei', p.next().disabled, false);
    p.next().fire('click'); await tick(); await p.advance(400);
    p.next().fire('click'); await tick(); await tick();
    const sent = p.posts()[0].o.body.parts.filter(x => x[0] === 'files').map(x => x[1]);
    eq('in Auswahlreihenfolge, nichts doppelt', sent.map(x => x.name).join(','), 'a.jpg,b.jpg,c.jpg');
    eq('dieselben Fotos', sent[0] === a && sent[1] === b && sent[2] === c, true);
  },

  'H4 Foto: gegen ein gleich großes Foto getauscht zählt als geänderte Eingabe': async () => {
    const p = load({ fault: 'pick', camera: true, canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await tick();
    await p.tap('Lager klemmt'); await p.advance(400);
    p.next().fire('click'); await tick(); await p.advance(400);
    await p.tap('Anlage steht');
    await p.advance(400);
    const pick = async files => { const f = p.one('input[type="file"]'); f.files = files; f.fire('change'); for (let i = 0; i < 4; i++) await tick(); };
    await pick([{ type: 'image/jpeg', name: 'a.jpg', size: 10 }]);
    p.next().fire('click'); await tick(); await p.advance(400);
    eq('Prüfen', p.q(), 'Alles richtig?');
    p.post = async () => { throw new Error('offline'); }; // A gesendet, Antwort verloren
    p.next().fire('click'); await tick(); await tick();
    eq('Keine Verbindung', p.note().indexOf('Keine Verbindung') === 0, true);
    await p.click('[data-tw-back]');
    await p.advance(400);
    p.one('.tw-photo button').fire('click'); await tick(); // A entfernen
    await pick([{ type: 'image/jpeg', name: 'b.jpg', size: 10 }]); // B: gleicher Typ, gleiche Größe
    eq('ein Foto', p.all('.tw-photo').length, 1);
    p.next().fire('click'); await tick(); await p.advance(400);
    p.post = async () => resp(200, JSON.stringify({ ok: true, again: true, message: 'Störung gemeldet – danke.' }));
    p.next().fire('click'); await tick(); await tick();
    eq('neutraler Hinweis', p.text('[data-tw-donemsg]'), T_EARLIER_TEST);
  },

  'G6 Foto: Format, das das Terminal nicht verarbeiten kann, wird mit Hinweis abgelehnt': async () => {
    const toFoto = async opts => {
      const p = load(Object.assign({ fault: 'pick', camera: true, canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } }, opts || {}));
      await tick();
      await p.tap('Lager klemmt'); await p.advance(400);
      p.next().fire('click'); await tick(); await p.advance(400);
      await p.tap('Anlage steht');
      await p.advance(400);
      return p;
    };
    const pick = async (p, files) => { const f = p.one('input[type="file"]'); f.files = files; f.fire('change'); await tick(); await tick(); await tick(); };
    // HEIC: der Browser kann es nicht lesen, der Server nimmt es nicht an
    let p = await toFoto();
    p.win.createImageBitmap = () => Promise.reject(new Error('kein Bild'));
    await pick(p, [{ type: 'image/heic', name: 'a.heic', size: 10 }]);
    eq('HEIC: kein Foto', p.all('.tw-photo').length, 0);
    eq('HEIC: Hinweis', p.note(), 'Dieses Bildformat kann das Terminal nicht verarbeiten.');
    eq('HEIC: Weiter frei', p.next().disabled, false);
    // ohne MIME-Typ und ohne Verkleinern: abgelehnt, nicht still verloren
    p = await toFoto();
    await pick(p, [{ type: '', name: 'b', size: 10 }]);
    eq('ohne Typ: kein Foto', p.all('.tw-photo').length, 0);
    eq('ohne Typ: Hinweis', p.note(), 'Dieses Bildformat kann das Terminal nicht verarbeiten.');
    // PNG, das der Browser nicht verkleinern kann: der Server nimmt es an – unverändert senden, Name .png
    p = await toFoto();
    p.win.createImageBitmap = () => Promise.reject(new Error('kaputt'));
    const png = { type: 'image/png', name: 'c.png', size: 10 };
    await pick(p, [png]);
    eq('PNG übernommen', p.all('.tw-photo').length, 1);
    eq('PNG: kein Hinweis', p.note(), '');
    p.next().fire('click'); await tick(); await p.advance(400);
    p.next().fire('click'); await tick(); await tick();
    const sent = p.posts()[0].o.body.parts.filter(x => x[0] === 'files');
    eq('PNG gesendet', sent.length === 1 && sent[0][1] === png, true);
    eq('PNG Name', sent[0][2], 'foto1.png');
    // PNG über der Grenze je Foto (15 MiB), nicht verkleinerbar: Hinweis „zu groß“
    p = await toFoto();
    p.win.createImageBitmap = () => Promise.reject(new Error('kaputt'));
    await pick(p, [{ type: 'image/png', name: 'd.png', size: (15 << 20) + 1 }]);
    eq('zu groß: kein Foto', p.all('.tw-photo').length, 0);
    eq('zu groß: Hinweis', p.note(), 'Dieses Foto ist zu groß.');
    // eines gut, eines nicht: das gute bleibt, Hinweis zum anderen
    p = await toFoto();
    await pick(p, [{ type: 'image/jpeg', name: 'e.jpg', size: 10 }, { type: 'image/tiff', name: 'f.tif', size: 10 }]);
    eq('gemischt: ein Foto', p.all('.tw-photo').length, 1);
    eq('gemischt: Hinweis', p.note(), 'Dieses Bildformat kann das Terminal nicht verarbeiten.');
  },

  'G6/G7 Foto ohne MIME-Typ wird verkleinert; gesendet wird genau das Bild der Vorschau': async () => {
    const p = load({ fault: 'pick', camera: true, canMap: { [fx.ids.Wurzel]: { can: true, texts: FAULT_TEXTS } } });
    await tick();
    await p.tap('Lager klemmt'); await p.advance(400);
    p.next().fire('click'); await tick(); await p.advance(400);
    await p.tap('Anlage steht');
    await p.advance(400);
    const small = { type: 'image/jpeg', size: 1234, tag: 'verkleinert' };
    const shown = [];
    p.win.URL.createObjectURL = b => { shown.push(b); return 'blob:v' + shown.length; };
    p.win.createImageBitmap = async () => ({ width: 3200, height: 2400 });
    const orig = p.document.createElement.bind(p.document);
    p.document.createElement = tag => tag !== 'canvas' ? orig(tag) : {
      width: 0, height: 0, getContext: () => ({ drawImage() {} }), toBlob(cb, type) { cb(type === 'image/jpeg' ? small : null); },
    };
    const f = p.one('input[type="file"]');
    f.files = [{ type: '', name: 'IMG_0001', size: 9000000 }]; f.fire('change');
    await tick(); await tick(); await tick();
    eq('Vorschau', p.all('.tw-photo').length, 1);
    eq('Vorschau zeigt das verkleinerte Bild', shown[0] === small, true);
    p.next().fire('click'); await tick(); await p.advance(400);
    p.next().fire('click'); await tick(); await tick();
    const sent = p.posts()[0].o.body.parts.filter(x => x[0] === 'files');
    eq('gesendet: dasselbe Bild', sent.length === 1 && sent[0][1] === small, true);
    eq('Name nach Format', sent[0][2], 'foto1.jpg');
  },
};
Object.assign(cases, {
  'Lageplan: Kachel in der Liste, tippen, Unterebene, zurück, als Liste': async () => {
    const p = load({ site: sitePlans(false) });
    eq('beginnt mit der Liste', p.tiles().slice(0, 3).join('|'), 'Wurzel wählen|Lageplanauf dem Bild antippen|K01');
    await p.tap('Lageplan');
    eq('Plan da', !!p.one('.spt') + ' ' + p.tiles().length, 'true 0');
    eq('Tasten', side(p), 'Wurzel wählen|Ohne Fläche (12)|Als Liste|−|+|Ganz');
    eq('Zurück gesperrt', p.one('[data-tw-back]').disabled, true);
    // Anlage mit Unteranlagen ohne eigenen Plan: Kacheln
    await touch(p, .75, .5);
    eq('Ebene ohne Plan', p.tiles().join('|'), 'K03 wählen|L1|L2|Eine Ebene hoch|Als Liste');
    eq('Weg', p.text('[data-tw-sub]'), 'Wurzel › K03');
    await p.click('[data-tw-back]');
    eq('zurück auf dem Plan', !!p.one('.spt'), true);
    // ohne Fläche
    await press(p, 'Ohne Fläche (12)');
    eq('Rest', p.tile('K02') !== undefined && p.tile('K01') === undefined, true);
    eq('Rest: Hinweis', p.text('[data-tw-sub]'), 'Wurzel – ohne Fläche');
    await p.click('[data-tw-back]');
    eq('Rest zu', !!p.one('.spt'), true);
    // Tipp wählt und geht weiter; die Abfrage je Anlage wie in der Liste
    await touch(p, .25, .5);
    eq('gewählt', p.q() + ' ' + p.text('[data-tw-plant]') + ' ' + p.fetches.length, 'Alles richtig? K01 1');
    await touchless(p);
    await p.click('[data-tw-back]');
    eq('gewählte Fläche', p.all('polygon').map(x => x.getAttribute('class')).join('|'), 'sp-area is-sel|sp-area');
    await press(p, 'Als Liste');
    eq('Liste', p.tiles()[0] + ' ' + p.one('.spt'), 'Wurzel wählen null');
    await p.tap('Wurzel wählen');
    eq('Liste wählt wie bisher', p.q(), 'Alles richtig?');
  },

  'Lageplan zuerst, Plan darüber: nie höher, Doppeltipp zählt einmal': async () => {
    const p = load({ site: sitePlans(true) });
    eq('Plan darüber', p.text('[data-tw-sub]') + ' ' + side(p), 'Halle Als Liste|−|+|Ganz');
    eq('Zurück gesperrt', p.one('[data-tw-back]').disabled, true);
    await touch(p, .5, .5);
    eq('hinein', p.text('[data-tw-sub]') + ' ' + side(p), 'Halle › Wurzel Wurzel wählen|Ohne Fläche (12)|Eine Ebene hoch|Als Liste|−|+|Ganz');
    eq('Zurück frei', p.one('[data-tw-back]').disabled, false);
    await p.click('[data-tw-back]');
    eq('wieder oben', p.text('[data-tw-sub]'), 'Halle');
    await touch(p, .5, .5);
    p.canMap[fx.ids.K01] = { can: false };
    await touch(p, .25, .5);
    eq('ohne Recht: bleibt', p.q() + ' ' + p.note() + ' ' + !!p.one('.spt'), 'Wo? Keine Berechtigung für diese Anlage true');
    p.canMap[fx.ids.K01] = { can: true }; p.api.state.plant = {};
    p.hangPlant = true;
    await press(p, 'Wurzel wählen');
    eq('lädt', p.note() + ' ' + p.next().disabled, 'Lädt … true');
  },

  'Lageplan in der Zeiterfassung': async () => {
    const p = load({ site: sitePlans(false), noreg: true, data: { fn: 'zeit', person: 'Anna', ext: { canAct: true, people: [], items: [], activities: [], can: { start: true } } } });
    p.api.state.act = 'start'; p.api.state.ziel = 'plant'; step(p, 'anlage');
    eq('Liste zuerst', p.q() + ' ' + p.tiles().slice(0, 2).join('|'), 'An welcher Anlage? Wurzel wählen|Lageplanauf dem Bild antippen');
    await p.tap('Lageplan');
    await touch(p, .75, .5);
    eq('Unterebene', p.tiles().join('|'), 'K03 wählen|L1|L2|Eine Ebene hoch|Als Liste');
    await p.tap('Eine Ebene hoch');
    await touch(p, .25, .5);
    eq('gewählt', p.api.state.plantId + ' ' + p.api.state.plantName + ' ' + (p.q() !== 'An welcher Anlage?'), fx.ids.K01 + ' K01 true');
  },

  'Lageplan im Formular: wählbar ist nur, was die Liste anbietet; nochmal tippen löst': async () => {
    const p = load({ site: sitePlans(false), noreg: true, data: { fn: 'formular', person: 'Anna', ext: { forms: [], drafts: [] } } });
    p.api.state.tpl = { name: 'Prüfung', refs: [{ kind: 'asset', label: 'Anlage', options: [{ id: fx.ids.K01, label: 'K01' }] }] };
    step(p, 'bezug');
    await p.tap('Lageplan');
    eq('nur K01 mit Namen', p.all('.sp-tag').map(x => x.textContent).join('|') + ' ' + p.all('polygon').length + ' ' + side(p), 'K01 2 Als Liste|−|+|Ganz');
    await touch(p, .75, .5);
    eq('fremde Fläche: nichts', p.api.state.pick || '-', '-');
    await touch(p, .25, .5);
    eq('gewählt', p.api.state.pick.id + ' ' + p.text('[data-tw-sub]'), fx.ids.K01 + ' Gewählt: K01');
    await touch(p, .25, .5);
    eq('gelöst', p.api.state.pick + ' ' + p.all('polygon')[0].getAttribute('class'), 'null sp-area');
    // Feld „Anlage“ im Formular
    p.api.state.draft = { fields: [{ key: 'a', type: 'in.ref', label: 'Anlage', asset: true, options: [{ id: fx.ids.K01, label: 'K01' }] }, { key: 'b', type: 'in.check', label: 'Ja?' }] };
    p.api.state.v_a = fx.ids.K01;
    step(p, 'f:a');
    await touch(p, .25, .5);
    eq('Feld gelöst', JSON.stringify(p.api.state.v_a) + ' ' + p.q(), '"" Anlage');
  },

  'Lageplan: nur eine Unteranlage hat einen Plan, mehrere zur Auswahl': async () => {
    const box = [[0, 0], [1, 0], [1, 1], [0, 1]], root = fx.ids.Wurzel;
    const plan = (node, target) => ({ node, image: '/x', w: 1000, h: 500, areas: [{ target, points: box }] });
    let p = load({ site: { root, start: root, first: false, plans: [plan(fx.ids.K03, fx.ids.L1)] } });
    await p.tap('Lageplan');
    eq('gleich der Plan', !!p.one('.spt') + ' ' + p.text('[data-tw-sub]'), 'true Wurzel › K03');
    p = load({ site: { root, start: root, first: true, plans: [plan(fx.ids.K03, fx.ids.L1)] } });
    eq('auch am Anfang', !!p.one('.spt'), true);
    p = load({ site: { root, start: root, first: false, plans: [plan(fx.ids.K03, fx.ids.L1), plan(fx.ids.K02, fx.ids.K02)] } });
    await p.tap('Lageplan');
    eq('Auswahl', p.text('[data-tw-sub]') + ' ' + p.tiles().join('|'), 'Welcher Lageplan? K03|K02|Als Liste');
    eq('Zurück gesperrt', p.one('[data-tw-back]').disabled, true);
    await p.tap('K03');
    eq('geöffnet', !!p.one('.spt') + ' ' + p.text('[data-tw-sub]'), 'true Wurzel › K03');
    await p.click('[data-tw-back]'); await p.click('[data-tw-back]');
    eq('wieder die Auswahl', p.text('[data-tw-sub]'), 'Welcher Lageplan?');
    await p.tap('Als Liste');
    eq('Liste', p.tiles()[0], 'Wurzel wählen');
  },

  'Lageplan im Formular, mehrere Unterpläne: nur solche mit wählbarem Ziel': async () => {
    const box = [[0, 0], [1, 0], [1, 1], [0, 1]], root = fx.ids.Wurzel, i = fx.ids;
    const plan = (node, target) => ({ node, image: '/x', w: 1000, h: 500, areas: [{ target, points: box }] });
    const form = (first, ...ids) => {
      const p = load({ site: { root, start: root, first, plans: [plan(i.K03, i.L1), plan(i.K02, i.K02)] }, noreg: true, data: { fn: 'formular', person: 'Anna', ext: { forms: [], drafts: [] } } });
      p.api.state.tpl = { name: 'Prüfung', refs: [{ kind: 'asset', label: 'Anlage', options: ids.map(k => ({ id: i[k], label: k })) }] };
      step(p, 'bezug');
      return p;
    };
    for (const first of [false, true]) {
      let p = form(first, 'L1', 'K04');
      if (!first) await p.tap('Lageplan');
      eq('einer: gleich offen ' + first, !!p.one('.spt') + ' ' + p.text('[data-tw-sub]'), 'true Wurzel › K03');
      await press(p, 'Eine Ebene hoch');
      eq('darüber keine Auswahl ' + first, p.tiles().includes('Eine Ebene hoch'), false);
      p = form(first, 'L1', 'K02');
      if (!first) await p.tap('Lageplan');
      eq('beide: Auswahl ' + first, p.tiles().join('|'), 'K03|K02|Als Liste');
      p = form(first, 'K04');
      eq('keiner: Liste ohne Taste ' + first, p.tiles().join('|') + ' ' + p.one('.spt'), 'K04 null');
    }
  },

  'Lageplan ohne Skript: die Liste bleibt': async () => {
    const p = load({ site: sitePlans(true), nosite: true });
    eq('Liste', p.tiles()[0] + '|' + p.tiles()[1], 'Wurzel wählen|K01');
  },
});
// Pläne der Testanlage: K01 links, K03 rechts; oben = dazu ein Plan über der Terminal-Anlage
function sitePlans(top) {
  const box = (x, w) => [[x, 0], [x + w, 0], [x + w, 1], [x, 1]];
  const root = fx.ids.Wurzel;
  const plans = [{ node: root, image: '/r', w: 1000, h: 500, areas: [{ target: fx.ids.K01, points: box(0, .5) }, { target: fx.ids.K03, points: box(.5, .5) }] }];
  if (top) plans.push({ node: '', image: '/h', w: 1000, h: 500, areas: [{ target: root, points: box(0, 1) }] });
  return { root, start: top ? '' : root, top: top ? 'Halle' : undefined, first: top, plans };
}
const step = (p, key) => { p.api.state.step = key; p.api.render(); };
const side = p => p.all('.spt-side button').map(b => b.textContent).join('|');
async function press(p, label) { p.all('.spt-side button').find(b => b.textContent === label).fire('click'); await tick(); }
async function touch(p, x, y) {
  const w = p.one('.spt-world'), at = { pointerId: 1, clientX: x * 400, clientY: y * 200, button: 0 };
  w.fire('pointerdown', at); w.fire('pointerup', at); await tick();
}
const touchless = p => p.advance(400); // die Sperre nach dem Schritt abwarten
const T_EARLIER_TEST = 'Schon gespeichert – vielleicht mit einer früheren Eingabe. Bitte in der Liste nachsehen.';
const REASONS = [{ id: 'r1', name: 'Material fehlt' }, { id: 'r2', name: 'Wartung' }];
const BUTTONS = [{ id: 'b1', name: 'Formatwechsel', current: false }, { id: 'b2', name: 'Werkzeugwechsel', current: false }];

// Meldetexte der Testanlage und der Weg bis „Prüfen“ (Meldetext mit Art, Ergänzung „Welle“, Anlage steht)
const FAULT_TEXTS = [{ id: 't1', label: 'Lager klemmt', kind: 'mechanical' }, { id: 't2', label: 'Sonstiges', kind: '' }];
const dots = p => p.one('[data-tw-dots]').getAttribute('aria-label');
async function faultToPruefen(p) {
  await tick();
  await p.tap('Lager klemmt'); await p.advance(400);
  const t = p.one('.tw-field textarea'); t.value = 'Welle'; t.fire('input');
  p.next().fire('click'); await tick(); await p.advance(400);
  await p.tap('Anlage steht');
  eq('Prüfen erreicht', p.q(), 'Alles richtig?');
  await p.advance(400);
}

(async () => {
  for (const [k, f] of Object.entries(cases)) {
    name = k;
    try { await f(); } catch (e) { fails.push(k + ': ' + (e && e.stack || e)); }
  }
  if (fails.length) { console.error(fails.join('\n')); process.exit(1); }
  console.log('ok');
})();
