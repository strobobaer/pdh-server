// Verhalten von pdh-tree.js gegen die Attrappe des DOM (TestTreeJSExpandAll, TestTreeFilterFindsLine2).
// Aufruf: node tree_dom.js <pdh-tree.js> <fixtures.json> <fall>. Das HTML stammt aus der echten Vorlage
// widgets/work_tree.gohtml. Die Attrappe aus script_dom.js bekommt hier eine Selektor-Auswertung
// mit :scope, :not(), Kindkombinator (>) und Attributwerten, wie sie das Skript braucht.
'use strict';
const fs = require('fs');
const script = fs.readFileSync(process.argv[2], 'utf8');
const fx = JSON.parse(fs.readFileSync(process.argv[3], 'utf8'));
const which = process.argv[4];
const dom = require('./script_dom.js');
const Node = dom.Node;

// ── Selektoren ──
function splitTop(s, sep) {
  const out = []; let depth = 0, q = false, cur = '';
  for (const ch of s) {
    if (ch === '"') q = !q;
    if (!q && (ch === '(' || ch === '[')) depth++;
    if (!q && (ch === ')' || ch === ']')) depth--;
    if (!q && depth === 0 && ch === sep) { out.push(cur); cur = ''; } else cur += ch;
  }
  out.push(cur);
  return out;
}
function parseCompound(s) {
  const c = { tag: '', cls: [], id: '', attrs: [], nots: [], scope: false };
  let rest = s;
  const m0 = /^[a-z][a-z0-9]*/i.exec(rest);
  if (m0) { c.tag = m0[0].toLowerCase(); rest = rest.slice(m0[0].length); }
  while (rest) {
    let m;
    if ((m = /^\.([\w-]+)/.exec(rest))) c.cls.push(m[1]);
    else if ((m = /^#([\w-]+)/.exec(rest))) c.id = m[1];
    else if ((m = /^\[([\w-]+)(?:=(?:"([^"]*)"|([^\]]*)))?\]/.exec(rest))) c.attrs.push([m[1], m[2] !== undefined ? m[2] : m[3]]);
    else if ((m = /^:scope/.exec(rest))) c.scope = true;
    else if ((m = /^:not\(([^)]*)\)/.exec(rest))) c.nots.push(parseCompound(m[1]));
    else throw new Error('Selektor: ' + s);
    rest = rest.slice(m[0].length);
  }
  return c;
}
function parseSel(sel) {
  return splitTop(sel, ',').map(alt => {
    const parts = []; let comb = ' ';
    let cur = '', depth = 0, q = false;
    const flush = () => { if (cur) { parts.push([comb, parseCompound(cur)]); cur = ''; comb = ' '; } };
    for (const ch of alt.trim()) {
      if (ch === '"') q = !q;
      if (!q && (ch === '(' || ch === '[')) depth++;
      if (!q && (ch === ')' || ch === ']')) depth--;
      if (!q && depth === 0 && /\s/.test(ch)) { flush(); continue; }
      if (!q && depth === 0 && ch === '>') { flush(); comb = '>'; continue; }
      cur += ch;
    }
    flush();
    return parts;
  });
}
function matchCompound(n, c, scope) {
  if (!n.attrs) return false;
  if (c.scope && n !== scope) return false;
  if (c.tag && n.tag !== c.tag) return false;
  if (c.id && n.attrs.id !== c.id) return false;
  if (!c.cls.every(k => n.classList.contains(k))) return false;
  if (!c.attrs.every(([k, v]) => k in n.attrs && (v === undefined || n.attrs[k] === v))) return false;
  return !c.nots.some(x => matchCompound(n, x, scope));
}
function matchChain(n, parts, i, scope) {
  if (!matchCompound(n, parts[i][1], scope)) return false;
  if (i === 0) return true;
  const comb = parts[i][0];
  if (comb === '>') return !!n.parent && matchChain(n.parent, parts, i - 1, scope);
  for (let a = n.parent; a && a.attrs; a = a.parent) if (matchChain(a, parts, i - 1, scope)) return true;
  return false;
}
const cache = new Map();
const alts = sel => { if (!cache.has(sel)) cache.set(sel, parseSel(sel)); return cache.get(sel); };
const test = (n, sel, scope) => alts(sel).some(p => matchChain(n, p, p.length - 1, scope));
Node.prototype.matches = function (sel) { return test(this, sel, undefined); };
Node.prototype.querySelectorAll = function (sel) { return this.walk([]).filter(n => test(n, sel, this)); };
Object.defineProperty(Node.prototype, 'tabIndex', {
  get() { return +(this.attrs.tabindex || 0); }, set(v) { this.attrs.tabindex = String(v); },
});
Node.prototype.getBoundingClientRect = function () { return { top: 0, bottom: 100, width: 300, height: 20 }; };
Node.prototype.getClientRects = function () { return [1]; };
Object.defineProperty(Node.prototype, 'parentElement', { get() { return this.parent && this.parent.attrs ? this.parent : null; } });
Node.prototype.hasAttribute = function (k) { return k in this.attrs; };
Node.prototype.insertAdjacentElement = function () {};

// ── Seite laden ──
function load(store = {}, page = 'page') {
  const { body, document } = dom.open(fx[page]);

  const mk = () => ({ getItem: k => (k in store ? store[k] : null), setItem: (k, v) => { store[k] = String(v); }, removeItem: k => { delete store[k]; } });
  const window = { sessionStorage: mk(), localStorage: mk(), addEventListener() {}, setTimeout: (f, ms) => setTimeout(f, ms), pdhT: k => k };
  document.addEventListener = () => {};
  const location = { href: 'http://pdh.test/faults/f1?chip=open' };
  const history = { state: null, replaceState() {} };
  new Function('window', 'document', 'location', 'history', 'fetch', script)(window, document, location, history, () => new Promise(() => {}));
  return { window, body, document, store, $: s => body.querySelector(s), all: s => body.querySelectorAll(s) };
}

const fails = [];
let name = '';
const eq = (what, got, want) => { if (JSON.stringify(got) !== JSON.stringify(want)) fails.push(name + ', ' + what + ': ' + JSON.stringify(got) + ' – erwartet: ' + JSON.stringify(want)); };

const cases = {
  expand() {
    name = 'alles auf- und zuklappen';
    const p = load();
    const exp = () => p.all('[role="treeitem"][aria-expanded]').map(li => li.getAttribute('aria-expanded'));
    eq('beim Einstieg nur der Pfad zur Auswahl offen', exp(), ['true', 'true', 'false']);
    p.$('[data-wt-expand="all"]').click();
    p.$('[data-wt-expand="none"]').click();
    const ids = p.all('[role="treeitem"][aria-expanded]').map(li => li.getAttribute('data-wt-node')).sort();
    eq('alle zugeklappt', p.all('[role="treeitem"][aria-expanded]').map(li => li.getAttribute('aria-expanded')), ids.map(() => 'false'));
    const act = p.document.activeElement;
    eq('Fokus bleibt im Baum', !!act && !!p.$('.wt-root').contains(act) && act.matches('[role="treeitem"]'), true);
    eq('Fokus auf sichtbarer Zeile (oberste Ebene)', act && act.getAttribute('aria-level'), '1');
    eq('genau ein Tabstopp', p.all('[role="treeitem"][tabindex="0"]').length, 1);
    p.$('[data-wt-expand="all"]').click();
    eq('alle aufgeklappt', p.all('[role="treeitem"][aria-expanded]').map(li => li.getAttribute('aria-expanded')), ids.map(() => 'true'));
    eq('neu geladen: wieder nur der Pfad zur Auswahl', load(p.store).all('[role="treeitem"][aria-expanded="true"]').length, 2);
    eq('Fokus bleibt im Baum nach Aufklappen', !!p.$('.wt-root').contains(p.document.activeElement), true);
  },
  branch() {
    name = 'nur ein Ast';
    const open = p => p.all('[role="treeitem"][aria-expanded="true"]').map(li => li.getAttribute('data-wt-node')).sort();
    const toggle = (p, id) => p.$('[data-wt-node="' + id + '"]').querySelector(':scope > .wt-row [data-wt-toggle]').click();
    const p = load({ pdh_wt_fault_open: '["h1","h2"]', pdh_wt_page: 'fault' });
    eq('Einstieg: nur die Hauptgruppen, Gemerktes zählt nicht', open(p), []);
    toggle(p, 'h1'); eq('Hauptgruppe auf', open(p), ['h1']);
    toggle(p, 'i1'); eq('Unterknoten auf: Eltern bleiben', open(p), ['h1', 'i1']);
    toggle(p, 'i2'); eq('Geschwister schließt', open(p), ['h1', 'i2']);
    toggle(p, 'h2'); eq('anderer Ast schließt ganz', open(p), ['h2']);
    toggle(p, 'h2'); eq('zuklappen', open(p), []);
    toggle(p, 'h1'); toggle(p, 'i1'); toggle(p, 'h1'); eq('Zuklappen schließt auch darunter', open(p), []);
    p.$('[data-wt-expand="all"]').click(); eq('Alle aufklappen', open(p), ['h1', 'h2', 'i1', 'i2', 'i3']);
    toggle(p, 'i3'); toggle(p, 'i3'); eq('danach gilt wieder die Regel', open(p), ['h2', 'i3']);

    eq('gewähltes Blatt: sein Weg', open(load({}, 'leaf')), ['h1', 'i2']);
    eq('gewählter Knoten: sein Weg', open(load({}, 'node')), ['h1', 'i1']);
    eq('Blatt an zwei Orten: erster Ort', open(load({}, 'multi')), ['h1', 'i1']);
    eq('Blatt an zwei Orten: zuletzt angeklickter', open(load({ pdh_wt_fault_at: 'i3' }, 'multi')), ['h2', 'i3']);
    const m = load({}, 'multi');
    toggle(m, 'h2'); toggle(m, 'i3');
    m.$('[data-wt-node="i3"] .wt-leaf a').click();
    eq('Klick auf ein Blatt merkt den Ort', m.store.pdh_wt_fault_at, 'i3');

    const f = load({}, 'leaf');
    const filt = f.$('[data-wt-filter]');
    const type = q => { filt.value = q; filt.fire('input'); };
    type('blatt'); eq('Filter: alle Treffer offen', open(f), ['h1', 'h2', 'i1', 'i2', 'i3']);
    type(''); eq('Filter geleert: wieder der gewählte Weg', open(f), ['h1', 'i2']);
    type('blatt'); toggle(f, 'i3'); eq('beim Filtern schließt nichts Fremdes', open(f), ['h1', 'h2', 'i1', 'i2']);
    toggle(f, 'i3'); type(''); eq('beim Filtern geöffnet: danach nur dieser Weg', open(f), ['h2', 'i3']);

    const s = load({}, 'search');
    eq('Suche vom Server: alle Treffer offen', open(s), ['h1', 'h2', 'i1', 'i2', 'i3']);
    const sf = s.$('[data-wt-filter]');
    sf.value = ''; sf.fire('input');
    eq('Suche geleert: nur Hauptgruppen', open(s), []);

    const l = load();
    l.window.pdhWorkOpenRow('c');
    eq('in der Liste gewählt: Weg des Blatts', open(l), ['h2', 'i3']);

    const r = load();
    r.window.pdhTreeReveal(r.$('[data-wt-node="i3"]'));
    eq('nach dem Verschieben: Weg zum Knoten', open(r), ['h2', 'i3']);
  },
  filter() {
    name = 'Filter';
    const p = load();
    const filt = p.$('[data-wt-filter]');
    const vis = () => p.all('.wt-leaf').filter(li => !li.hidden).map(li => li.getAttribute('data-wt-leaf')).sort();
    const type = q => { filt.value = q; filt.fire('input'); };
    type('hoch'); eq('Priorität „hoch“', vis(), ['f1']);
    type('anna'); eq('zweite Zeile: Zuständig', vis(), ['f1']);
    type('überfällig'); eq('zweite Zeile: überfällig', vis(), ['f2']);
    type('in bearbeitung'); eq('Status', vis(), ['f1']);
    type('hochpresse'); eq('Titel und Priorität getrennt', vis(), []);
    type(''); eq('ohne Filter alle', vis(), ['f1', 'f2', 'f3']);
  },
};

try {
  if (!cases[which]) throw new Error('unbekannter Fall: ' + which);
  cases[which]();
} catch (e) { fails.push((name || which) + ': ' + (e && e.stack || e)); }
if (fails.length) { console.error(fails.join('\n')); process.exit(1); }
console.log('ok ' + which);
