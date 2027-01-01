// Prüft, was pdh-print.js vor dem Druck weglässt und als Filter nennt, mit gespielten Browser-Teilen: node print_paper.js <skript>.
const src = require('fs').readFileSync(process.argv[2], 'utf8');
let fails = 0;
const eq = (a, b, m) => { if (a !== b) { console.error('FEHLER ' + m + ': ' + a + ' != ' + b); fails++; } };

class El {
  constructor(tag, attrs, more) { this.tagName = tag; this.attrs = attrs || {}; this.children = []; this.textContent = ''; Object.assign(this, more); }
  hasAttribute(n) { return n in this.attrs; }
  getAttribute(n) { return n in this.attrs ? this.attrs[n] : null; }
  setAttribute(n, v) { this.attrs[n] = v; }
  removeAttribute(n) { delete this.attrs[n]; }
  matches(s) { if (s.startsWith('textarea,input')) return this.tagName === 'TEXTAREA' || (this.tagName === 'INPUT' && this.type !== 'checkbox'); return s.split(',').some((x) => { const m = /^\[([\w-]+)\]$/.exec(x.trim()); return m && m[1] in this.attrs; }); }
  closest() { return null; }
  querySelector() { return null; }
  querySelectorAll() { return []; }
  getClientRects() { return this.hidden ? [] : [1]; }
}
const input = (type, value, attrs, now) => new El('INPUT', attrs, { type, name: 'feld', value: now === undefined ? value : now, defaultValue: value });
const check = (on, attrs, now) => new El('INPUT', attrs, { type: 'checkbox', name: 'haken', value: '1', checked: now === undefined ? on : now, defaultChecked: on });
const select = (opts, attrs) => { // opts: [Wert, vom Server gewählt]
  const options = opts.map(([value, d], index) => ({ value, text: value || 'Bitte wählen …', index, defaultSelected: !!d }));
  const i = Math.max(0, options.findIndex((x) => x.defaultSelected));
  return new El('SELECT', attrs, { type: 'select-one', name: 'wahl', options, selectedOptions: [options[i]], value: options[i].value });
};
const text = () => new El('TEXTAREA', {}, { type: 'textarea', name: 'text', value: '', defaultValue: '' });

function print(forms, search, links, marks) {
  const on = {}, out = {};
  const main = new El('MAIN');
  main.querySelector = () => ({ after: (p) => { out.line = p.textContent; } });
  main.querySelectorAll = (s) => (s === 'form' ? forms : s.startsWith('a.active') ? links || [] : s === '[data-pp-filter]' ? marks || [] : s === 'form[hx-post$="/people"]' ? forms.filter((f) => f.hasAttribute('hx-post')) : []);
  const W = { location: { search: search || '', pathname: '/liste' }, addEventListener: (n, f) => { on[n] = f; }, pdhT: (s) => s };
  const D = { readyState: 'complete', getElementById: () => null, querySelector: (s) => (s === '.frame-main,.main' ? main : null), querySelectorAll: () => [], createElement: (t) => new El(t), createTreeWalker: () => ({ nextNode: () => false }) };
  new Function('window', 'document', 'navigator', src)(W, D, { userAgent: '' });
  on.beforeprint();
  return out.line || '';
}
const form = (els, attrs, more) => { els.forEach((e, i) => { if (i) e.name += i; }); return new El('FORM', attrs || { method: 'post' }, { elements: els, method: (attrs || {}).method || 'post', ...more }); };
const printed = (els) => { const f = form(els); print([f]); return !f.hasAttribute('data-pp-off'); };

eq(printed([input('date', ''), text()]), false, 'leeres Formular');
for (const [type, v] of [['date', '1980-05-17'], ['time', '07:00'], ['datetime-local', '2026-12-01T08:00'], ['number', '14'], ['number', '0'], ['text', 'x'], ['color', '#112233']]) {
  eq(printed([input(type, v), text()]), true, 'gespeichert, einzige Angabe: ' + type + ' ' + v);
  eq(printed([input(type, v, { 'data-pp-default': '' }), text()]), false, 'nur Vorgabewert: ' + type);
}
eq(printed([input('date', '2026-12-29', { 'data-pp-default': '' }, '2027-01-02'), text()]), true, 'Vorgabewert geändert');
eq(printed([check(true), text()]), true, 'gesetztes Häkchen');
eq(printed([check(false), text()]), false, 'kein Häkchen');
eq(printed([check(true, { 'data-pp-default': '' }), text()]), false, 'Häkchen als Vorgabe');
eq(printed([select([['a', true], ['b']]), text()]), true, 'gespeicherte erste Auswahl');
eq(printed([select([['a'], ['b']]), text()]), false, 'Auswahl ohne Angabe');
eq(printed([select([['a', true], ['b']], { 'data-pp-default': '' }), text()]), false, 'Auswahl als Vorgabe');

const get = (els, more) => form(els, { method: 'get' }, more);
const named = (e, n) => { e.name = n; e.attrs['aria-label'] = n; return e; };
eq(print([get([named(input('search', 'Pumpe'), 'Suche')])]), 'Filter: Suche: Pumpe', 'angewandter Filter');
eq(print([get([named(input('search', '', {}, 'nur getippt'), 'Suche')])]), '', 'getippt, nicht angewandt');
eq(print([get([named(input('search', 'Pumpe', {}, 'Motor'), 'Suche')])]), 'Filter: Suche: Pumpe', 'getippt über angewandtem');
const closed = new El('DETAILS'), folded = get([named(input('search', 'Pumpe'), 'Suche')], { hidden: true });
eq(print([folded]), '', 'in einem anderen Reiter');
folded.closest = (s) => (/details/.test(s) ? closed : null);
eq(print([folded]), 'Filter: Suche: Pumpe', 'zugeklappt');
const link = (href, t) => { const [p, q] = href.split('?'); return new El('A', {}, { pathname: p, search: '?' + q, textContent: t, cloneNode() { return this; } }); };
eq(print([], '?role=admin', [link('/liste?role=admin', 'Administrator')]), 'Filter: Administrator', 'Filter über Link');
eq(print([], '', [link('/liste?role=admin', 'Administrator')]), '', 'Link ohne Filter in der Adresse');
eq(print([], '?tab=x', [link('/liste?tab=x', 'Reiter')]), '', 'Reiter ist kein Filter');
const sorted = link('/liste?chip=open&sort=due', 'Termin');
eq(print([], '?chip=open&sort=due', [sorted]), 'Filter: Termin', 'Gegenprobe: derselbe Link außerhalb eines Spaltenkopfs');
sorted.closest = (s) => (/th\[aria-sort\]/.test(s) ? sorted : null);
eq(print([], '?chip=open&sort=due', [sorted]), '', 'sortierte Spalte ist kein Filter');
eq(print([], '?type=server', [], [new El('SPAN', { 'data-pp-filter': 'Kategorie: Server' })]), 'Filter: Kategorie: Server', 'Filter nur in der Adresse');

// Kalender: 17 Filterfelder, alle mit Werten – trotzdem Bedienung
const many = get(Array.from({ length: 17 }, (_, i) => named(check(true), 'Art ' + i)));
print([many]);
eq(many.hasAttribute('data-pp-off'), true, 'großer Filter');
const big = form(Array.from({ length: 17 }, () => input('text', '')));
print([big]);
eq(big.hasAttribute('data-pp-off'), false, 'großes Formular zum Ausfüllen bleibt');

// Zuständigkeit: nur gesetzte Felder; TreeWalker des Browsers gibt es hier nicht, das Feld hat sonst keinen Text
global.NodeFilter = { SHOW_ELEMENT: 1, SHOW_TEXT: 4, FILTER_REJECT: 2, FILTER_ACCEPT: 1 };
const group = (value) => new El('DIV', {}, { querySelectorAll: (q) => (q === 'select' ? [{ value }] : []) });
const people = (...vals) => { const g = vals.map(group), f = form([input('text', 'x')], { method: 'post', 'hx-post': '/records/project/1/people' }, { querySelectorAll: (q) => (q === '.form-group' ? g : []) }); print([f]); return [f, ...g].map((e) => (e.hasAttribute('data-pp-off') ? 'weg' : 'da')).join(' '); };
eq(people('', '__keep__'), 'weg weg weg', 'niemand zuständig');
eq(people('', 'gruppe-1'), 'da weg da', 'nur die Gruppe gesetzt');

// Rollende Kästen mit Tabelle zeigen auf dem Papier alles; andere und bloße Zellen bleiben, wie sie sind
function rolled(css, wider, low, tile) {
  const set = {}, box = new El('DIV', {}, { scrollWidth: wider ? 900 : 300, clientWidth: 300, scrollHeight: 900, clientHeight: low ? 0 : 300, style: { setProperty: (n, v, p) => { set[n] = v + ' ' + p; } } });
  const body = new El('BODY'), table = new El('TABLE');
  table.closest = (q) => (tile && q === '.dw' ? box : null);
  table.parentElement = box; box.parentElement = body;
  const W = { location: { search: '', pathname: '/' }, addEventListener() {}, pdhT: (s) => s };
  new Function('window', 'document', 'navigator', src)(W, { readyState: 'complete', querySelector: () => null, querySelectorAll: () => [] }, { userAgent: '' });
  W.pdhPrint.unroll({ body, defaultView: { getComputedStyle: () => css }, querySelectorAll: () => [table] });
  return [set.overflow, set['max-height'], set.height].join('|');
}
const full = 'visible important|none important|auto important';
eq(rolled({ overflowX: 'auto', overflowY: 'visible' }), full, 'overflow-x:auto');
eq(rolled({ overflowX: 'scroll', overflowY: 'auto' }), full, 'overflow:scroll');
eq(rolled({ overflowX: 'visible', overflowY: 'auto' }), full, 'nur nach unten gerollt');
eq(rolled({ overflowX: 'hidden', overflowY: 'hidden' }, true), full, 'abgeschnittene Karte');
eq(rolled({ overflowX: 'visible', overflowY: 'visible' }), '||', 'nichts gerollt');
eq(rolled({ overflowX: 'hidden', overflowY: 'hidden' }, true, true), '||', 'zugeklappt bleibt zu');
eq(rolled({ overflowX: 'auto', overflowY: 'auto' }, true, false, true), '||', 'Kachel der Startseite: eigene Regel (tiles)');

// Meldungen: nachladen, auch ein zweites Mal; fehlen sie, steht das auf dem Blatt statt „werden geladen…“
function messages(answers, other) { // answers: je Anfrage true = kommt an; other: Meldung einer anderen Stelle währenddessen
  let now = [], sent = 0, state = 'ok';
  const sub = { textContent: 'Meldungen werden geladen…', matches: (s) => s === '.rec-sub' };
  const el = { children: [sub], firstElementChild: sub, classList: { contains: () => false }, getClientRects: () => [1], getAttribute: () => '/work/ticket/1/feed?view=msgs' };
  const ask = () => { if (answers[sent++]) { el.children = [1, 2]; el.firstElementChild = null; } };
  const W = { location: { search: '', pathname: '/' }, addEventListener() {}, pdhT: (s) => s, setTimeout: (f) => now.push(f), setGlobalStatus: (s) => { state = s; }, htmx: { trigger() { if (other) state = other; }, ajax: (m, u, o) => { if (m === 'GET' && o.target === el) ask(); } } };
  const D = { readyState: 'complete', getElementById: () => ({ classList: { contains: (c) => c === state } }), querySelector: (s) => (s === '.pp-dlg' ? {} : null), querySelectorAll: (s) => (s.startsWith('.rec-msgs') ? [el] : []) };
  new Function('window', 'document', 'navigator', src)(W, D, { userAgent: '' });
  W.pdhPrint.page();
  for (let i = 0; now.length && i < 100; i++) now.shift()();
  return (el.children.length > 1 ? 'da' : sub.textContent) + '|' + state;
}
eq(messages([true]), 'da|ok', 'Meldungen nachgeladen');
eq(messages([false]), 'Die Meldungen fehlen hier: Sie ließen sich nicht laden.|ok', 'Meldungen fehlen');
eq(messages([true], 'error'), 'da|error', 'Fehlermeldung bleibt stehen');
// Bedienung in einer eigenen Tabellenzeile („Neue Messstelle“) geht samt Zeile weg, ein Knopf als Inhalt einer Zelle bleibt
function lone(tag, colSpan, attrs, more, field) { // more/field: weiterer Text bzw. Feld in einer anderen Zelle der Zeile
  const row = new El('TR', {}, { textContent: ' Neue Messstelle ' + (more || ''), querySelector: () => field || null }), table = { tHead: null }, cell = new El('TD', {}, { colSpan, cellIndex: 0, textContent: ' Neue Messstelle ', parentElement: row });
  cell.closest = () => table;
  const b = new El(tag, attrs, { textContent: 'Neue Messstelle', closest: () => cell });
  const main = new El('MAIN');
  main.querySelectorAll = (s) => (s.startsWith('td .btn') ? [b] : []);
  const on = {};
  new Function('window', 'document', 'navigator', src)({ location: { search: '', pathname: '/' }, addEventListener: (n, f) => { on[n] = f; }, pdhT: (s) => s }, { readyState: 'complete', querySelector: (s) => (s === '.frame-main,.main' ? main : null), querySelectorAll: () => [] }, { userAgent: '' });
  on.beforeprint();
  return (row.hasAttribute('data-pp-off') ? 'weg' : 'da') + (b.hasAttribute('data-pp-text') ? ' Text' : '');
}
eq(lone('BUTTON', 12), 'weg', 'Zeile „Neue …“');
eq(lone('BUTTON', 2, {}, '42,5 kWh'), 'da Text', 'Messwert in einer anderen Zelle');
eq(lone('BUTTON', 2, {}, '', new El('INPUT')), 'da Text', 'Eingabe in einer anderen Zelle');
eq(lone('BUTTON', 1), 'da Text', 'Knopf als Inhalt der Zelle');
eq(lone('A', 12), 'da Text', 'Verweis über die ganze Zeile');
eq(lone('BUTTON', 12, { 'aria-expanded': 'true' }), 'da Text', 'Überschrift einer Gruppe');

// Zeitstrahl, Board und schmale Kacheln: verkleinern, bis alles hineinpasst; geht das nicht, wird es gesagt
function scaled(need, css, grow) {
  const el = new El('DIV', {}, { clientWidth: 800, clientHeight: 100, style: {} });
  el.matches = () => false;
  Object.defineProperty(el, 'clientWidth', { get: () => 800 / (el.style.zoom || 1) });
  Object.defineProperty(el, 'scrollWidth', { get: () => Math.max(need, el.clientWidth) });
  const W = { location: { search: '', pathname: '/' }, addEventListener() {}, pdhT: (s) => s };
  new Function('window', 'document', 'navigator', src)(W, { readyState: 'complete', querySelector: () => null, querySelectorAll: () => [] }, { userAgent: '' });
  const page = { querySelectorAll: () => [el] }, doc = { body: page, querySelector: () => page, defaultView: { getComputedStyle: () => ({ overflowX: css }) } };
  const cut = W.pdhPrint.fit(doc);
  return [el.style.zoom || '', cut].join('|');
}
eq(scaled(910, 'auto'), '0.877|false', 'Board');
eq(scaled(2400, 'auto'), '0.400|true', 'zu breit, auch verkleinert');
eq(scaled(700, 'auto'), '|false', 'passt');
eq(scaled(910, 'hidden'), '|false', 'gekürzter Text bleibt');

// Kachel mit abgeschnittenen Zeilen wächst samt Reihe des Rasters, eine andere bleibt
function tile(need, again) {
  const st = () => { const s = {}; return { s, setProperty: (n, v) => { s[n] = v; } }; };
  const grid = new El('DIV', {}, { style: st() }), dw = new El('DIV', {}, { style: st(), parentElement: grid }), body = new El('DIV', {}, { style: st(), parentElement: dw, clientHeight: 300, scrollHeight: 300 });
  const list = new El('DIV', {}, { style: st(), parentElement: body, clientHeight: 250, scrollHeight: need });
  body.matches = (s) => s === '.dw-body'; list.matches = () => false;
  dw.querySelectorAll = () => [body, list];
  const W = { location: { search: '', pathname: '/' }, addEventListener() {}, pdhT: (s) => s };
  new Function('window', 'document', 'navigator', src)(W, { readyState: 'complete', querySelector: () => null, querySelectorAll: () => [] }, { userAgent: '' });
  const boxes = [grid, dw, body, list], doc = { querySelectorAll: (s) => (s === '.dw' ? [dw] : boxes.filter((e) => e.hasAttribute('data-pp-tile'))), defaultView: { getComputedStyle: () => ({ overflowY: 'auto' }) } };
  list.attrs.style = 'top:1px'; grid.attrs.style = 'gap:2px';
  if (again) { // zwei Kacheln im selben Raster: Die zweite merkt sich nicht schon den geänderten Stand
    grid.style.setProperty = (n, v) => { grid.attrs.style = n + ':' + v; };
    doc.querySelectorAll = (s) => (s === '.dw' ? [dw, dw] : boxes.filter((e) => e.hasAttribute('data-pp-tile')));
  }
  W.pdhPrint.tiles(doc);
  if (again) { list.attrs.style = 'geöffnet'; W.pdhPrint.untile(doc); return [grid.attrs.style, 'data-pp-tile' in grid.attrs, 'data-pp-tile' in list.attrs].join('|'); }
  return [list.style.s.overflow, body.style.s.height, dw.style.s.overflow, grid.style.s['grid-auto-rows']].join('|');
}
eq(tile(900), 'visible|auto|visible|minmax(88px,auto)', 'Kachel mit mehr Zeilen als Platz');
eq(tile(900, true), 'gap:2px|false|false', 'Kachel vor dem nächsten Messen wieder wie am Schirm');
eq(tile(250), '|||', 'Kachel, in der alles Platz hat');
process.exit(fails ? 1 : 0);
