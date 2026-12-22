// Kleine Attrappe des DOM für Skripttests (stocktake_dom.js, book_dom.js): HTML der echten Vorlagen
// einlesen, Selektoren, Ereignisse, Fokus – nur so viel, wie die Skripte der Lagerseiten brauchen.
'use strict';
const dom = { doc: null }; // doc: Wurzel der geladenen Seite, activeElement = Fokus
const VOID = new Set(['input', 'br', 'img']);
const decode = s => s.replace(/&#(\d+);/g, (_, n) => String.fromCharCode(+n)).replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"').replace(/&amp;/g, '&');
const kebab = k => 'data-' + k.replace(/[A-Z]/g, c => '-' + c.toLowerCase());
class Node {
  constructor(tag) {
    this.tag = tag; this.attrs = {}; this.kids = []; this.parent = null; this.on = {}; this.inert = false; this.style = {};
    if (tag === 'template') this.content = new Node('#content');
    this.dataset = new Proxy(this, { get: (n, k) => n.attrs[kebab(k)], set: (n, k, v) => { n.attrs[kebab(k)] = String(v); return true; }, deleteProperty: (n, k) => { delete n.attrs[kebab(k)]; return true; } });
    const cls = () => new Set((this.attrs.class || '').split(/\s+/).filter(Boolean)), put = s => { this.attrs.class = [...s].join(' '); };
    this.classList = { add: c => { const s = cls(); s.add(c); put(s); }, remove: c => { const s = cls(); s.delete(c); put(s); }, contains: c => cls().has(c), toggle: (c, on) => { const s = cls(); if (on) s.add(c); else s.delete(c); put(s); } };
  }
  get children() { return this.kids.filter(k => k.text === undefined); }
  get rows() { return this.walk([]).filter(n => n.tag === 'tr'); }
  get tagName() { return this.tag.toUpperCase(); }
  get id() { return this.attrs.id; } set id(v) { this.attrs.id = v; }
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
  replaceChildren(...ns) { this.kids.forEach(k => { k.parent = null; }); this.kids = []; ns.forEach(n => this.appendChild(n)); }
  appendChild(n) { n.parent = this; this.kids.push(n); return n; }
  detach() { if (this.parent) { this.parent.kids.splice(this.parent.kids.indexOf(this), 1); this.parent = null; } }
  remove() { this.detach(); }
  after(n) { n.detach(); n.parent = this.parent; this.parent.kids.splice(this.parent.kids.indexOf(this) + 1, 0, n); }
  replaceWith(...ns) { ns.forEach(n => { if (n.detach) n.detach(); }); const p = this.parent; p.kids.splice(p.kids.indexOf(this), 1, ...ns); ns.forEach(n => { n.parent = p; }); this.parent = null; }
  contains(n) { for (; n; n = n.parent) if (n === this) return true; return false; }
  walk(out) { this.kids.forEach(k => { if (k.text === undefined) { out.push(k); k.walk(out); } }); return out; }
  matches(sel) { return sel.split(',').some(x => this.matches1(x)); }
  matches1(sel) {
    const chain = sel.trim().split(/\s+/), one = (n, s) => {
      const m = /^([a-z0-9]*)((?:[.#][\w-]+|\[[^\]]+\]|:checked)*)$/i.exec(s);
      if (!m) throw new Error('Selektor: ' + s);
      return (!m[1] || n.tag === m[1]) && (m[2].match(/[.#][\w-]+|\[[^\]]+\]|:checked/g) || []).every(p => {
        if (p === ':checked') return 'checked' in n.attrs;
        if (p[0] === '.') return n.classList.contains(p.slice(1));
        if (p[0] === '#') return n.attrs.id === p.slice(1);
        const a = /^\[([\w-]+)(?:(~?)="([^"]*)")?\]$/.exec(p);
        return a[1] in n.attrs && (a[3] === undefined || (a[2] ? n.attrs[a[1]].split(/\s+/).includes(a[3]) : n.attrs[a[1]] === a[3]));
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
  focus() { dom.doc.activeElement = this; this.fire('focusin'); }
  select() {} scrollIntoView() {}
  click() { this.fire('click'); }
}
function parse(html, root) {
  let cur = root;
  const re = /<!--[\s\S]*?-->|<(\/?)([a-z0-9]+)((?:\s+[\w-]+(?:="[^"]*"|='[^']*')?)*)\s*\/?>|[^<]+/gi;
  for (let m; (m = re.exec(html));) {
    if (!m[2]) { if (m[0][0] !== '<') cur.kids.push({ text: decode(m[0]), parent: cur }); continue; }
    const tag = m[2].toLowerCase();
    if (m[1]) { while (cur.tag !== tag) { cur = cur.parent; if (!cur) throw new Error('HTML: </' + tag + '> ohne Anfang'); } cur = cur.parent; continue; }
    const n = new Node(tag);
    (m[3].match(/[\w-]+(?:="[^"]*"|='[^']*')?/g) || []).forEach(a => { const i = a.indexOf('='); n.attrs[i < 0 ? a : a.slice(0, i)] = i < 0 ? '' : decode(a.slice(i + 2, -1)); });
    cur.appendChild(n);
    if (!VOID.has(tag)) cur = n;
  }
}

dom.Node = Node;
// open: Seite laden; liefert die Wurzel und ein document für das Skript
dom.open = page => {
  const body = dom.doc = new Node('body');
  parse(page, body);
  body.activeElement = body;
  return { body, document: { documentElement: new Node('html'), body, getElementById: id => body.walk([]).find(n => n.attrs.id === id) || null, querySelector: s => body.querySelector(s), createElement: t => new Node(t), get activeElement() { return body.activeElement; } } };
};
dom.tick = async () => { for (let i = 0; i < 6; i++) await new Promise(r => setTimeout(r, 0)); };
module.exports = dom;
