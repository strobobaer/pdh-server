// Karte „cloudflared“ (TestCloudflaredScriptStatus): pdh-cfd.js gegen eine kleine Attrappe der Seite.
// Aufruf: node cfd_dom.js <pdh-cfd.js>
'use strict';
const fs = require('fs'), code = fs.readFileSync(process.argv[2], 'utf8');
const fails = [];
const eq = (what, got, want) => { if (String(got) !== String(want)) fails.push(what + ': ' + got + ' – erwartet: ' + want); };

function card(attrs) {
  return { _a: attrs, getAttribute(k) { return k in this._a ? this._a[k] : null; } };
}
function load(first) {
  const p = { cur: first, said: [], on: {} };
  const document = {
    readyState: 'complete',
    querySelector: () => p.cur,
    addEventListener: (t, f) => { p.on[t] = f; },
  };
  const window = { setGlobalStatus: (...a) => p.said.push(a.slice(0, 2).join(':')) };
  new Function('window', 'document', code)(window, document);
  p.settle = el => { p.cur = el; p.on['htmx:afterSettle'](); };
  return p;
}

// Lauf: busy, dann das Ergebnis des letzten Laufs – einmal
let p = load(card({ 'data-cfd-state': 'laeuft', 'data-cfd-label': 'cloudflared: Einspielen' }));
eq('busy beim Laden', p.said.join('|'), 'busy:cloudflared: Einspielen');
p.settle(card({ 'data-cfd-state': 'laeuft', 'data-cfd-label': 'cloudflared: Prüfe Verbindungen' }));
const fin = card({ 'data-cfd-state': 'aktuell', 'data-cfd-last': 'Tunnel verbunden', 'data-cfd-last-kind': 'ok' });
p.settle(fin);
p.settle(fin); // zweiter Takt für dieselbe Karte meldet nichts mehr
eq('Verlauf', p.said.join('|'), 'busy:cloudflared: Einspielen|busy:cloudflared: Prüfe Verbindungen|ok:Tunnel verbunden');

// Fehler am Ende
p = load(card({ 'data-cfd-state': 'laeuft', 'data-cfd-label': 'x' }));
p.settle(card({ 'data-cfd-state': 'gestoert', 'data-cfd-last': 'gestört', 'data-cfd-last-kind': 'error' }));
eq('Fehler', p.said.slice(1).join('|'), 'error:gestört');

// Meldung einer Aktion ohne vorherigen Lauf
p = load(card({ 'data-cfd-state': 'aktuell' }));
eq('still beim Laden', p.said.length, 0);
p.settle(card({ 'data-cfd-state': 'aktuell', 'data-cfd-done': 'Geprüft.', 'data-cfd-kind': 'ok' }));
p.settle(card({ 'data-cfd-state': 'aktuell', 'data-cfd-done': 'Gerade erst geprüft', 'data-cfd-kind': 'warn' }));
eq('Meldungen', p.said.join('|'), 'ok:Geprüft.|warn:Gerade erst geprüft');

// ohne Karte: nichts
p = load(null);
p.settle(null);
eq('ohne Karte', p.said.length, 0);

if (fails.length) { console.error(fails.join('\n')); process.exit(1); }
