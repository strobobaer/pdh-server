// Verhalten von pdh-stocktake.js gegen eine kleine Attrappe des DOM (TestStocktakeScriptBehaviour).
// Aufruf: node stocktake_dom.js <pdh-stocktake.js> <fixtures.json>. Das HTML stammt aus den echten Vorlagen.
'use strict';
const fs = require('fs');
const script = fs.readFileSync(process.argv[2], 'utf8');
const fx = JSON.parse(fs.readFileSync(process.argv[3], 'utf8'));

// ── DOM ──
const VOID = new Set(['input', 'br', 'img']);
const decode = s => s.replace(/&#(\d+);/g, (_, n) => String.fromCharCode(+n)).replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"').replace(/&amp;/g, '&');
const kebab = k => 'data-' + k.replace(/[A-Z]/g, c => '-' + c.toLowerCase());
let doc = null;
class Node {
  constructor(tag) {
    this.tag = tag; this.attrs = {}; this.kids = []; this.parent = null; this.on = {}; this.inert = false;
    if (tag === 'template') this.content = new Node('#content');
    this.dataset = new Proxy(this, { get: (n, k) => n.attrs[kebab(k)], set: (n, k, v) => { n.attrs[kebab(k)] = String(v); return true; }, deleteProperty: (n, k) => { delete n.attrs[kebab(k)]; return true; } });
    const cls = () => new Set((this.attrs.class || '').split(/\s+/).filter(Boolean)), put = s => { this.attrs.class = [...s].join(' '); };
    this.classList = { add: c => { const s = cls(); s.add(c); put(s); }, remove: c => { const s = cls(); s.delete(c); put(s); }, contains: c => cls().has(c), toggle: (c, on) => { const s = cls(); if (on) s.add(c); else s.delete(c); put(s); } };
  }
  get id() { return this.attrs.id; }
  get className() { return this.attrs.class || ''; } set className(v) { this.attrs.class = v; }
  get title() { return this.attrs.title || ''; } set title(v) { this.attrs.title = v; }
  get hidden() { return 'hidden' in this.attrs; } set hidden(v) { if (v) this.attrs.hidden = ''; else delete this.attrs.hidden; }
  get value() { return this._v === undefined ? this.attrs.value || '' : this._v; } set value(v) { this._v = String(v); }
  getAttribute(k) { return k in this.attrs ? this.attrs[k] : null; }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  removeAttribute(k) { delete this.attrs[k]; }
  get textContent() { return this.kids.map(k => (k.text !== undefined ? k.text : k.textContent)).join(''); }
  set textContent(v) { this.kids.forEach(k => { k.parent = null; }); this.kids = v === '' ? [] : [{ text: String(v), parent: this }]; }
  set innerHTML(v) { const to = this.content || this; to.kids = []; parse(v, to); }
  set outerHTML(v) { const box = new Node('#box'); parse(v, box); this.replaceWith(...box.kids); }
  appendChild(n) { n.parent = this; this.kids.push(n); return n; }
  detach() { if (this.parent) { this.parent.kids.splice(this.parent.kids.indexOf(this), 1); this.parent = null; } }
  after(n) { n.detach(); n.parent = this.parent; this.parent.kids.splice(this.parent.kids.indexOf(this) + 1, 0, n); }
  replaceWith(...ns) { ns.forEach(n => { if (n.detach) n.detach(); }); const p = this.parent; p.kids.splice(p.kids.indexOf(this), 1, ...ns); ns.forEach(n => { n.parent = p; }); this.parent = null; }
  contains(n) { for (; n; n = n.parent) if (n === this) return true; return false; }
  walk(out) { this.kids.forEach(k => { if (k.text === undefined) { out.push(k); k.walk(out); } }); return out; }
  matches(sel) {
    const chain = sel.trim().split(/\s+/), one = (n, s) => {
      const m = /^([a-z0-9]*)((?:[.#][\w-]+|\[[^\]]+\])*)$/i.exec(s);
      if (!m) throw new Error('Selektor: ' + s);
      return (!m[1] || n.tag === m[1]) && (m[2].match(/[.#][\w-]+|\[[^\]]+\]/g) || []).every(p => {
        if (p[0] === '.') return n.classList.contains(p.slice(1));
        if (p[0] === '#') return n.attrs.id === p.slice(1);
        const a = /^\[([\w-]+)(?:="([^"]*)")?\]$/.exec(p);
        return a[1] in n.attrs && (a[2] === undefined || n.attrs[a[1]] === a[2]);
      });
    };
    if (!one(this, chain.pop())) return false;
    let n = this.parent;
    while (chain.length) { const s = chain.pop(); while (n && !(n.attrs && one(n, s))) n = n.parent; if (!n) return false; n = n.parent; }
    return true;
  }
  querySelectorAll(sel) { return this.walk([]).filter(n => n.matches(sel)); }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  closest(sel) { for (let n = this; n && n.attrs; n = n.parent) if (n.matches(sel)) return n; return null; }
  addEventListener(t, f) { (this.on[t] = this.on[t] || []).push(f); }
  fire(type, extra) { const e = Object.assign({ type, target: this, preventDefault() { this.prevented = true; }, stopPropagation() {} }, extra); for (let n = this; n; n = n.parent) (n.on && n.on[type] || []).forEach(f => f(e)); return e; }
  focus() { doc.activeElement = this; this.fire('focusin'); }
  select() {} scrollIntoView() {}
  click() { this.fire('click'); }
}
function parse(html, root) {
  let cur = root;
  const re = /<!--[\s\S]*?-->|<(\/?)([a-z0-9]+)((?:\s+[\w-]+(?:="[^"]*")?)*)\s*\/?>|[^<]+/gi;
  for (let m; (m = re.exec(html));) {
    if (!m[2]) { if (m[0][0] !== '<') cur.kids.push({ text: decode(m[0]), parent: cur }); continue; }
    const tag = m[2].toLowerCase();
    if (m[1]) { while (cur.tag !== tag) { cur = cur.parent; if (!cur) throw new Error('HTML: </' + tag + '> ohne Anfang'); } cur = cur.parent; continue; }
    const n = new Node(tag);
    (m[3].match(/[\w-]+(?:="[^"]*")?/g) || []).forEach(a => { const i = a.indexOf('='); n.attrs[i < 0 ? a : a.slice(0, i)] = i < 0 ? '' : decode(a.slice(i + 2, -1)); });
    cur.appendChild(n);
    if (!VOID.has(tag)) cur = n;
  }
}

// ── Seite laden ──
const tick = async () => { for (let i = 0; i < 6; i++) await new Promise(r => setTimeout(r, 0)); };
function load(page) {
  const p = { log: [], calls: [], confirm: true, location: { href: 'start' }, win: {} };
  doc = new Node('body');
  parse(page, doc);
  doc.activeElement = doc;
  const body = doc;
  p.document = { getElementById: id => body.walk([]).find(n => n.attrs.id === id) || null, querySelector: s => body.querySelector(s), createElement: t => new Node(t), get activeElement() { return body.activeElement; } };
  const window = { setGlobalStatus: (k, m) => p.log.push(k + ': ' + m), confirm: m => { p.log.push('confirm: ' + m); if (p.onConfirm) p.onConfirm(); return p.confirm; }, addEventListener: (t, f) => { p.win[t] = f; } };
  // jede Anfrage wartet auf ihre Antwort: answer(status, objekt oder text, contentType)
  const fetch = (url, opt) => new Promise((ok, no) => {
    p.calls.push({ path: url.replace(/^\/inventory\/stocktake\/[^/?]+/, ''), body: opt && opt.body ? JSON.parse(opt.body) : null, net: () => { no(new Error('net')); return tick(); },
      answer: (status, b, type) => { const text = typeof b === 'string' ? b : JSON.stringify(b); ok({ ok: status < 400, status, url, redirected: false, headers: { get: () => type || 'application/json' }, text: async () => text, json: async () => JSON.parse(text) }); return tick(); } });
  });
  new Function('window', 'document', 'location', 'fetch', script)(window, p.document, p.location, fetch);
  p.st = window.pdhStocktake;
  p.$ = id => p.document.getElementById(id);
  p.row = id => body.querySelector('tr[data-id="' + id + '"]');
  p.qty = id => p.row(id).querySelector('.st-qty');
  p.type = (id, v) => { p.qty(id).value = v; p.qty(id).fire('input'); };
  p.scan = code => { p.$('st-find').value = code; p.$('st-find').fire('keydown', { key: 'Enter' }); return tick(); };
  p.diff = id => { const d = p.row(id).querySelector('.st-diff'); return d.textContent + ' ' + d.className.replace(/mb-num|st-diff/g, '').trim(); };
  p.last = () => p.calls[p.calls.length - 1];
  p.paths = () => p.calls.map(c => c.path.replace(/^\/inventory\/book\/part.*/, '/part')).join(' ');
  p.dirty = () => { const e = { preventDefault() { this.p = true; } }; p.win.beforeunload(e); return !!e.p; };
  return p;
}
const reply = (list, extra) => Object.assign({ html: fx.lists[list], band: '<div class="ribbon-group" data-neu="1"><button>neu</button></div>', book: true, why: '', row: '' }, extra);
const PART = { results: [{ id: 'p9', number: 'NEU', name: 'Neues Teil' }] };

const fails = [];
let name = '';
const eq = (what, got, want) => { if (String(got) !== String(want)) fails.push(name + ', ' + what + ': ' + got + ' – erwartet: ' + want); };
const has = (what, got, want) => { if (!String(got).includes(want)) fails.push(name + ', ' + what + ': ' + got + ' – ohne: ' + want); };

const cases = {
  'negatives Soll': async () => {
    const p = load(fx.pages.negativ);
    eq('Ist 2', p.diff('r1'), '+5 warn');
    p.type('r1', '0'); eq('Ist 0', p.diff('r1'), '+3 warn');
    p.type('r1', '-3'); has('Eingabe mit Minus', p.row('r1').querySelector('.mb-w').textContent, 'gültige Menge');
    p.type('r1', '2'); p.$('st-book').click(); await p.last().answer(200, reply('negativ'));
    has('Nachfrage', p.log, '1 Korrektur');
  },
  'buchen, während gespeichert wird getippt': async () => {
    const p = load(fx.pages.zwei);
    p.type('r1', '4'); p.$('st-book').click(); await tick();
    p.type('r2', '1');
    await p.last().answer(200, reply('zwei4'));
    eq('nicht gebucht', p.paths(), '/counts');
    eq('Eingabe', p.qty('r2').value, '1'); eq('keine Nachfrage', p.log.some(x => x.startsWith('confirm')), false);
    has('Meldung', p.log[p.log.length - 1], 'warn: '); eq('Verlassen fragt noch', p.dirty(), true);
    // noch einmal: speichert die zweite Zeile, fragt, bucht
    p.$('st-book').click(); await tick();
    eq('gesendet', JSON.stringify(p.last().body.items.map(i => [i.id, i.qty])), '[["r2","1"]]');
    await p.last().answer(200, reply('zwei41'));
    eq('gebucht', p.paths(), '/counts /counts /book');
  },
  'buchen, Eingabe kommt während der Nachfrage dazu': async () => {
    const p = load(fx.pages.zwei);
    p.onConfirm = () => p.type('r2', '1');
    p.$('st-book').click(); await p.last().answer(200, reply('zwei'));
    eq('nicht gebucht', p.paths(), '?zeilen=1'); eq('Eingabe', p.qty('r2').value, '1'); eq('frei', p.$('st').inert, false);
  },
  'während des Buchens gesperrt, nach einem Fehler frei': async () => {
    const p = load(fx.pages.zwei);
    p.$('st-book').click(); await p.last().answer(200, reply('zwei'));
    eq('Sperre', p.$('st').inert, true);
    p.st.save(); p.st.book(); p.st.cancel(); p.st.scan(); await tick();
    eq('nur eine Buchung', p.paths(), '?zeilen=1 /book'); eq('keine zweite Nachfrage', p.log.filter(x => x.startsWith('confirm')).length, 1);
    await p.last().answer(400, { error: 'geht nicht' });
    eq('frei', p.$('st').inert, false); has('Meldung', p.$('st-error').textContent, 'geht nicht');
    p.type('r2', '1'); eq('Verlassen fragt', p.dirty(), true);
    p.st.save(); await tick(); eq('speichert wieder', p.paths(), '?zeilen=1 /book /counts'); await p.last().answer(200, reply('zwei'));
    p.type('r2', '5'); p.$('st-book').click(); await p.last().answer(200, reply('zwei')); await p.last().answer(200, { url: '/fertig' });
    eq('weiter', p.location.href, '/fertig'); eq('bleibt gesperrt', p.$('st').inert, true);
  },
  'abbrechen': async () => {
    const p = load(fx.pages.zwei);
    p.type('r1', '4'); p.st.save(); await tick(); p.type('r2', '1');
    p.st.cancel(); await tick();
    has('Nachfrage nennt offene Eingaben', p.log, 'Nicht gespeicherte Eingaben gehen verloren');
    eq('wartet auf das Speichern', p.paths(), '/counts'); eq('Sperre', p.$('st').inert, true);
    await p.last().answer(200, reply('zwei4')); eq('dann abgebrochen', p.paths(), '/counts /cancel');
    await p.last().net(); eq('frei', p.$('st').inert, false); eq('Eingabe', p.qty('r2').value, '1'); eq('Verlassen fragt', p.dirty(), true);
  },
  'zuordnen, Konflikt, neu laden, weiter scannen': async () => {
    const p = load(fx.pages.leer);
    p.type('r1', '2'); p.row('r1').querySelector('[data-st="assign"]').click(); eq('Zuordnung offen', p.$('st-assign').hidden, false);
    await p.scan('NEU'); await p.last().answer(200, PART);
    eq('gesendet', JSON.stringify(p.last().body), JSON.stringify({ items: [{ id: 'r1', seen: '', seen_qty: '', part: 'p9', qty: '2' }] }));
    await p.last().answer(409, { error: 'geändert', row: 'r1', reload: true });
    p.$('st-error').querySelector('[data-st="reload"]').click(); await p.last().answer(200, reply('leerFremd'));
    eq('Zuordnung beendet', p.$('st-assign').hidden, true); has('Hinweis', p.$('st-hits').textContent, 'Zuordnung'); has('eigene Eingabe genannt', p.row('r1').textContent, 'Nicht übernommen');
    await p.scan('B'); eq('Scan springt', p.row('r2').classList.contains('st-on'), true); eq('Fokus', doc.activeElement === p.qty('r2'), true);
    eq('keine weitere Anfrage', p.paths(), '/part /counts ?zeilen=1');
  },
  'zuordnen, ein normales Speichern ersetzt die Zeile': async () => {
    const p = load(fx.pages.leer);
    p.type('r2', '5'); p.row('r1').querySelector('[data-st="assign"]').click(); p.st.save(); await p.last().answer(200, reply('leerFremd'));
    eq('Zuordnung beendet', p.$('st-assign').hidden, true); await p.scan('B'); eq('Scan springt', p.row('r2').classList.contains('st-on'), true);
  },
  'Treffer zu einer inzwischen ersetzten Zeile': async () => {
    const p = load(fx.pages.zweimal);
    await p.scan('A'); const b = p.$('st-hits').querySelectorAll('button'); eq('zwei Orte', b.length, 2);
    p.type('r2', '3'); p.st.save(); await p.last().answer(200, reply('zweimalFremd'));
    b[0].click(); eq('kein Sprung auf die fremde Zeile', p.row('r1').classList.contains('st-on'), false); has('neues Angebot', p.$('st-hits').textContent, 'steht hier nicht in der Zählliste');
  },
  'ergänzen, während gespeichert wird': async () => {
    const p = load(fx.pages.zwei);
    p.type('r1', '4'); p.st.save(); await tick();
    await p.scan('NEU'); const save = p.calls[0]; await p.last().answer(200, PART);
    const b = p.$('st-hits').querySelector('button'); b.click(); b.click(); await tick();
    has('Angebot bleibt', p.$('st-hits').textContent, 'NEU'); eq('wartet', p.paths(), '/counts /part');
    await save.answer(200, reply('zwei4')); eq('danach einmal ergänzt', p.paths(), '/counts /part /items'); eq('Teil', p.last().body.part, 'p9');
    await p.last().answer(200, reply('zwei4')); eq('nur einmal', p.paths(), '/counts /part /items');
  },
  'ergänzen, das laufende Speichern scheitert': async () => {
    const p = load(fx.pages.zwei);
    p.type('r1', '4'); p.st.save(); await tick(); await p.scan('NEU'); const save = p.calls[0]; await p.last().answer(200, PART);
    p.$('st-hits').querySelector('button').click(); await save.answer(409, { error: 'geändert', row: 'r1', reload: true });
    eq('nicht ergänzt', p.paths(), '/counts /part'); has('Meldung bleibt', p.$('st-error').textContent, 'geändert'); eq('sichtbar', p.$('st-error').hidden, false);
    has('Angebot bleibt', p.$('st-hits').textContent, 'NEU'); p.$('st-hits').querySelector('button').click(); await tick(); eq('geht danach', p.paths(), '/counts /part /items');
  },
  'ergänzen, während zum Buchen gespeichert wird': async () => {
    const p = load(fx.pages.zwei);
    await p.scan('NEU'); await p.last().answer(200, PART); p.st.book(); await tick(); const save = p.last();
    p.$('st-hits').querySelector('button').click(); await save.answer(200, reply('zwei'));
    eq('ergänzt statt gebucht', p.paths(), '/part ?zeilen=1 /items'); eq('keine Nachfrage', p.log.some(x => x.startsWith('confirm')), false);
  },
  'Menüband nur bei Änderung neu': async () => {
    const p = load(fx.pages.zwei), g = () => p.document.querySelector('.ribbon-panel[data-ribbon-page] .ribbon-group'), old = g();
    g().querySelector('button').focus(); p.st.save(); await p.last().answer(200, reply('zwei'));
    eq('gleich geblieben', g() === old, true); eq('Fokus bleibt', doc.activeElement === old.querySelector('button'), true);
    p.st.save(); await p.last().answer(200, reply('zwei', { book: false, why: 'Recht fehlt' })); eq('getauscht', g() === old, false); eq('Fokus im neuen Knopf', g().contains(doc.activeElement), true);
    const second = g(); p.st.save(); await p.last().answer(200, reply('zwei', { book: false, why: 'Recht fehlt' })); eq('danach wieder gleich', g() === second, true);
  },
  'Antwort ohne JSON': async () => {
    const p = load(fx.pages.zwei);
    p.type('r1', '4'); p.st.save(); await p.last().answer(413, '<html><h1>Request Entity Too Large</h1></html>', 'text/html');
    has('Statuscode', p.$('st-error').textContent, '413'); eq('ohne Rohtext', /Entity|</.test(p.$('st-error').textContent), false); eq('Eingabe', p.qty('r1').value, '4');
    p.st.save(); await p.last().answer(409, 'Änderungen bitte am aktiven Server.', 'text/plain; charset=utf-8'); has('Klartext des PDH', p.$('st-error').textContent, 'am aktiven Server');
    p.st.save(); await p.last().answer(200, '<html>Anmeldung</html>', 'text/html'); has('200 ohne JSON', p.$('st-error').textContent, '200');
  },
};
process.on('unhandledRejection', e => { fails.push(name + ': ' + (e && e.stack || e)); });
(async () => {
  for (name of Object.keys(cases)) {
    try { await cases[name](); await tick(); } catch (e) { fails.push(name + ': ' + String(e && e.stack || e).split('\n').slice(0, 2).join(' ')); }
  }
  if (fails.length) { console.error(fails.join('\n')); process.exit(1); }
})();
