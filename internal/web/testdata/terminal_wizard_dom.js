// Verhalten von terminal-wizard.js (TestTerminalWizardScriptBehaviour).
// Aufruf: node terminal_wizard_dom.js <terminal-wizard.js> <fixtures.json>. Das HTML stammt aus der echten Vorlage
// (Modus assistent); Größen, Zeitgeber und Netz sind nachgebildet. Testfunktion „probe“: Schritte wo → pruefen.
'use strict';
const fs = require('fs');
const script = fs.readFileSync(process.argv[2], 'utf8');
const fx = JSON.parse(fs.readFileSync(process.argv[3], 'utf8'));
const dom = require('./script_dom.js'), tick = dom.tick;

// Erweiterungen der Attrappe: style.setProperty und die Größe des Rasters (clientWidth/clientHeight)
const T = { gw: 776, gh: 270 }; // freie Fläche für die Tasten bei 800 × 480
Object.defineProperty(dom.Node.prototype, 'style', {
  configurable: true,
  get() { if (!this._st) this._st = { props: {}, setProperty(k, v) { this.props[k] = String(v); } }; return this._st; },
  set() {},
});
Object.defineProperty(dom.Node.prototype, 'clientWidth', { configurable: true, get() { return this.classList.contains('tw-grid') ? T.gw : 0; } });
Object.defineProperty(dom.Node.prototype, 'clientHeight', { configurable: true, get() { return this.classList.contains('tw-grid') ? T.gh : 0; } });

const resp = (status, text) => ({ ok: status < 400, status, text: async () => text });

function load(opts) {
  opts = opts || {};
  const { body: root, document } = dom.open(fx.page);
  const body = root.querySelector('body');
  document.body = body;
  const p = { body, document, root, fetches: [], replaced: [], reloaded: 0, timers: [], now: 0, canMap: {}, post: async () => resp(200, '{"ok":true}') };
  const on = {};
  document.addEventListener = (t, f) => { (on[t] = on[t] || []).push(f); };
  document.emit = (t, detail) => (on[t] || []).forEach(f => f({ type: t, detail, target: document }));
  const win = {
    location: { replace: u => p.replaced.push(u), reload: () => { p.reloaded++; } },
    innerHeight: 480, crypto: require('crypto').webcrypto,
    visualViewport: { height: 480, on: {}, addEventListener(t, f) { this.on[t] = f; } },
    addEventListener() {},
    FormData: class { constructor() { this.parts = []; } append(k, v) { this.parts.push([k, v]); } },
    setTimeout(f, ms) { const t = { f, at: p.now + ms, off: false }; p.timers.push(t); return t; },
    clearTimeout(t) { if (t) t.off = true; },
    fetch: async (url, o) => {
      p.fetches.push({ url, o });
      if (/\/anlage\?/.test(url)) {
        const id = decodeURIComponent(url.split('infra=')[1]);
        return resp(200, JSON.stringify(id in p.canMap ? p.canMap[id] : { can: true }));
      }
      return p.post(url, o);
    },
  };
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
  TW.register('probe', {
    read: true,
    steps: (s, env) => (env.pick ? ['pruefen'] : ['wo', 'pruefen']),
    submit: s => ({ url: '/terminal/assistent/probe', fields: [['infra', s.infra], ['name', s.name || '']], files: [] }),
  });
  p.api = TW.start(document, win);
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
const toPruefen = async p => { await p.tap('K01'); eq('Prüfen erreicht', p.q(), 'Alles richtig?'); };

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
};

(async () => {
  for (const [k, f] of Object.entries(cases)) {
    name = k;
    try { await f(); } catch (e) { fails.push(k + ': ' + (e && e.stack || e)); }
  }
  if (fails.length) { console.error(fails.join('\n')); process.exit(1); }
  console.log('ok');
})();
