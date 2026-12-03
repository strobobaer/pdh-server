// Verhalten von pdh-book.js auf „Umbuchen“ und „Material buchen“ (TestBookScriptBehaviour).
// Aufruf: node book_dom.js <pdh-book.js> <fixtures.json>. Das HTML stammt aus den echten Vorlagen.
'use strict';
const fs = require('fs');
const script = fs.readFileSync(process.argv[2], 'utf8');
const dom = require('./script_dom.js'), tick = dom.tick;
const fx = JSON.parse(fs.readFileSync(process.argv[3], 'utf8')); // Seiten und ein Teil mit Bestand 0,3

function load(page, store) {
  const p = { log: [], store: store || {} }, { body, document } = dom.open(fx[page]);
  const window = { setGlobalStatus: (k, m) => p.log.push(k + ': ' + m), confirm: () => true };
  const sessionStorage = { getItem: k => (k in p.store ? p.store[k] : null), setItem: (k, v) => { p.store[k] = String(v); }, removeItem: k => { delete p.store[k]; } };
  const fetch = async () => ({ ok: true, json: async () => ({ results: [fx.part] }) }); // Scan und Bestand neu laden
  const sel = id => document.getElementById(id), from = sel('mb-from'), to = sel('mb-to');
  if (from) [from, to].forEach(x => { const o = x.querySelector('option[selected]'); x.value = o ? o.attrs.value : ''; });
  const notes = body.querySelector('textarea[name="notes"]'); // Wert eines Textfelds = sein Inhalt
  notes.value = notes.textContent;
  new Function('window', 'document', 'location', 'fetch', 'sessionStorage', script)(window, document, { href: '' }, fetch, sessionStorage);
  p.notes = notes;
  p.warn = () => body.querySelectorAll('#mb-rows .mb-w').map(w => w.className.replace('mb-w', '').trim() + ': ' + w.textContent);
  p.qty = (i, v) => { const q = body.querySelectorAll('#mb-rows .mb-qty')[i]; q.value = v; q.fire('input'); };
  p.scan = () => { sel('mb-find').value = 'x'; sel('mb-find').fire('keydown', { key: 'Enter' }); return tick(); };
  p.submit = () => sel('mb-form').fire('submit').prevented === true;
  return p;
}
const fails = [];
let name = '';
const eq = (what, got, want) => { if (String(got) !== String(want)) fails.push(name + ', ' + what + ': ' + got + ' – erwartet: ' + want); };
const LONG = 'д'.repeat(400);

const cases = {
  // 0,1 + 0,2 bei Bestand 0,3: nicht sperren, aber mehr als vorhanden bleibt gesperrt
  'Dezimalmengen': async () => {
    for (const page of ['umbuchen', 'entnahme']) {
      const p = load(page); await p.scan(); await p.scan();
      p.qty(0, '0,1'); p.qty(1, '0,2'); eq(page + ' genau der Bestand', p.warn(), 'warn: Lagerort wird leer,warn: Lagerort wird leer');
      p.qty(1, '0,201'); eq(page + ' zu viel', p.warn()[1], 'err: nicht genug Bestand (vorhanden: 0,3)');
    }
  },
  // die Weiterleitung nach einem Fehler trägt nur den Anfang der Notiz – der Browser kennt sie ganz
  'lange Notiz nach einem Fehler': async () => {
    const p = load('umbuchen'); await p.scan(); await p.scan();
    p.qty(0, '0,1'); p.qty(1, '0,2'); p.notes.value = LONG + '\nEnde'; eq('abgeschickt', p.submit(), false);
    eq('wieder ganz da', load('umbuchenFehler', p.store).notes.value, LONG + '\nEnde');
    const q = load('umbuchen', p.store); eq('nach einer Buchung leer', q.notes.value, ''); eq('nicht mehr gemerkt', Object.keys(p.store), 'pdh_transfer_rows');
  },
  'andere Notiz vom Server bleibt': async () => {
    const p = load('umbuchenFehler', { pdh_transfer_rows: '[]', pdh_transfer_rows_notes: 'ganz andere Notiz' });
    eq('Notiz', p.notes.value.slice(0, 3), 'ддд'); eq('Länge', p.notes.value.length, 301);
  },
};
process.on('unhandledRejection', e => { fails.push(name + ': ' + (e && e.stack || e)); });
(async () => {
  for (name of Object.keys(cases)) {
    try { await cases[name](); await tick(); } catch (e) { fails.push(name + ': ' + String(e && e.stack || e).split('\n').slice(0, 3).join(' ')); }
  }
  if (fails.length) console.error(fails.join('\n'));
  process.exit(fails.length ? 1 : 0);
})();
