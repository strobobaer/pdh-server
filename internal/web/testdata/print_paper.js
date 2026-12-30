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
eq(rolled({ overflowX: 'auto', overflowY: 'auto' }, true, false, true), '||', 'Kachel der Startseite bleibt in ihrer Höhe');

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
process.exit(fails ? 1 : 0);
