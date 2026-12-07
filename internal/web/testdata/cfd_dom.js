// Karte „cloudflared“ (TestCloudflaredScriptStatus): pdh-cfd.js gegen eine kleine Attrappe der Seite.
// Aufruf: node cfd_dom.js <pdh-cfd.js>
'use strict';
const fs = require('fs'), code = fs.readFileSync(process.argv[2], 'utf8');
const fails = [];
const eq = (what, got, want) => { if (String(got) !== String(want)) fails.push(what + ': ' + got + ' – erwartet: ' + want); };

function card(attrs, kids) {
  const el = { _a: attrs, kids: kids || {}, focused: 0,
    getAttribute(k) { return k in this._a ? this._a[k] : null; },
    hasAttribute(k) { return k in this._a; },
    querySelector(sel) { const m = /data-cfd-id="([^"]*)"/.exec(sel); return m ? this.kids[m[1]] || null : null; },
    focus() { this.focused++; } };
  return el;
}
function btn(id, card, visible) {
  return { _a: { 'data-cfd-id': id }, offsetParent: visible === false ? null : {}, focused: 0, getAttribute(k) { return this._a[k] || null; },
    closest: () => card, focus() { this.focused++; } };
}
function load(first) {
  const p = { cur: first, said: [], on: {}, liveEl: { textContent: '' }, active: null };
  const document = {
    readyState: 'complete',
    get activeElement() { return p.active; },
    querySelector: () => p.cur,
    getElementById: id => id === 'cfd-live' ? p.liveEl : null,
    addEventListener: (t, f) => { (p.on[t] = p.on[t] || []).push(f); },
  };
  const window = { setGlobalStatus: (...a) => p.said.push(a.slice(0, 2).join(':')),
    pdhErrText: (status, type, text, head) => head ? decodeURIComponent(head) : '' };
  new Function('window', 'document', code)(window, document);
  p.fire = (t, e) => (p.on[t] || []).forEach(f => f(e));
  p.settle = el => { p.fire('htmx:beforeSwap', {}); p.cur = el; p.fire('htmx:afterSettle', {}); };
  return p;
}

// Lauf: busy, dann das Ergebnis des letzten Laufs – einmal
let p = load(card({ 'data-cfd-state': 'laeuft', 'data-cfd-label': 'cloudflared: Einspielen' }));
eq('busy beim Laden', p.said.join('|'), 'busy:cloudflared: Einspielen');
p.settle(card({ 'data-cfd-state': 'laeuft', 'data-cfd-label': 'cloudflared: Prüfe Verbindungen' }));
const fin = card({ 'data-cfd-state': 'aktuell', 'data-cfd-last': 'Tunnel verbunden', 'data-cfd-last-kind': 'ok' });
p.settle(fin);
p.settle(fin);
eq('Verlauf', p.said.join('|'), 'busy:cloudflared: Einspielen|busy:cloudflared: Prüfe Verbindungen|ok:Tunnel verbunden');

// Fehler am Ende
p = load(card({ 'data-cfd-state': 'laeuft', 'data-cfd-label': 'x' }));
p.settle(card({ 'data-cfd-state': 'gestoert', 'data-cfd-last': 'gestört', 'data-cfd-last-kind': 'error' }));
eq('Fehler', p.said.slice(1).join('|'), 'error:gestört');

// W1: Stand fällt mitten im Auftrag aus – „arbeitet“ bleibt, bis es wirklich vorbei ist
p = load(card({ 'data-cfd-state': 'laeuft', 'data-cfd-label': 'x' }));
p.settle(card({ 'data-cfd-state': 'agent-weg', 'data-cfd-poll': '', 'data-cfd-text': 'Stand gerade nicht lesbar', 'data-cfd-state-kind': 'warn' }));
eq('nur busy, nicht geräumt', p.said.join('|'), 'busy:x');
p.settle(card({ 'data-cfd-state': 'aktuell', 'data-cfd-text': 'aktuell', 'data-cfd-state-kind': 'ok' }));
eq('Ende ohne Lauf und ohne Meldung räumt', p.said.join('|'), 'busy:x|ok:aktuell');
// Ende ohne Lauf, Zustand ist ein Fehler: Fehler statt „arbeitet“
p = load(card({ 'data-cfd-state': 'laeuft', 'data-cfd-label': 'x' }));
p.settle(card({ 'data-cfd-state': 'agent-weg', 'data-cfd-text': 'Der Update-Agent antwortet nicht.', 'data-cfd-state-kind': 'warn' }));
eq('Agent weg am Ende', p.said.join('|'), 'busy:x|warn:Der Update-Agent antwortet nicht.');

// Meldung einer Aktion ohne vorherigen Lauf
p = load(card({ 'data-cfd-state': 'aktuell' }));
eq('still beim Laden', p.said.length, 0);
p.settle(card({ 'data-cfd-state': 'aktuell', 'data-cfd-done': 'Geprüft.', 'data-cfd-kind': 'ok' }));
p.settle(card({ 'data-cfd-state': 'aktuell', 'data-cfd-done': 'Gerade erst geprüft', 'data-cfd-kind': 'warn' }));
eq('Meldungen', p.said.join('|'), 'ok:Geprüft.|warn:Gerade erst geprüft');

// K4: Live-Region außerhalb, Text je Austausch
eq('Live-Region', p.liveEl.textContent, 'Gerade erst geprüft');

// K4: Fokus kehrt auf dieselbe Taste zurück, sonst auf die Karte
p = load(card({ 'data-cfd-state': 'aktuell' }));
const old = card({ 'data-cfd-state': 'aktuell' });
p.active = btn('check', old);
let neu = card({ 'data-cfd-state': 'aktuell' }, {});
neu.kids.check = btn('check', neu);
p.settle(neu);
eq('Fokus auf gleiche Taste', neu.kids.check.focused + '/' + neu.focused, '1/0');
p.active = btn('install', old);
neu = card({ 'data-cfd-state': 'aktuell' }, { install: btn('install', null, false) });
p.settle(neu);
eq('Taste verborgen: Karte', neu.kids.install.focused + '/' + neu.focused, '0/1');
p.active = { closest: () => null, getAttribute: () => null }; // Fokus außerhalb der Karte
neu = card({ 'data-cfd-state': 'aktuell' });
p.settle(neu);
eq('Fokus außerhalb bleibt', neu.focused, 0);
// Nachprüfung: Fokus in der Karte auf einem Element ohne data-cfd-id (z. B. „Anleitung“ aufklappen) springt nicht
p.active = { closest: () => old, getAttribute: () => null };
neu = card({ 'data-cfd-state': 'aktuell' }, { install: btn('install', null) });
p.settle(neu);
eq('Fokus auf Element ohne Kennung bleibt', neu.focused + '/' + neu.kids.install.focused, '0/0');

// K5: erstes Laden fehlgeschlagen → Grund im Platzhalter
p = load(null);
const ph = { _a: { 'data-cfd-ph': '', 'data-cfd-fail': 'Die Karte konnte nicht geladen werden.' }, textContent: 'wird geladen',
  hasAttribute(k) { return k in this._a; }, getAttribute(k) { return this._a[k]; } };
p.fire('htmx:responseError', { detail: { elt: ph, xhr: { status: 403, getResponseHeader: k => k === 'X-PDH-Error' ? encodeURIComponent('Keine Berechtigung') : null, responseText: '' } } });
eq('Platzhalter Grund', ph.textContent, 'Keine Berechtigung');
ph.textContent = 'wird geladen';
p.fire('htmx:responseError', { detail: { elt: ph, xhr: { status: 500, getResponseHeader: () => null, responseText: '' } } });
eq('Platzhalter ohne Grund', ph.textContent, 'Die Karte konnte nicht geladen werden.');
const other = { hasAttribute: () => false };
p.fire('htmx:responseError', { detail: { elt: other, xhr: { status: 500 } } });

// ohne Karte: nichts
p = load(null);
p.settle(null);
eq('ohne Karte', p.said.length, 0);

if (fails.length) { console.error(fails.join('\n')); process.exit(1); }
