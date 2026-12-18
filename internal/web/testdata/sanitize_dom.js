// Prüft web/static/ui/pdh-sanitize.js mit einem kleinen nachgebauten DOM (kein jsdom nötig).
// Aufruf: node sanitize_dom.js <pfad zu pdh-sanitize.js>
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');

class Node_ {
  constructor(type, name, value) { this.nodeType = type; this.nodeName = name; this.tagName = type === 1 ? name.toUpperCase() : undefined; this.nodeValue = value; this.childNodes = []; this.attrs = {}; }
  appendChild(c) { this.childNodes.push(c); return c; }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : null; }
}
const doc = {
  createElement: n => new Node_(1, n),
  createTextNode: t => new Node_(3, '#text', t),
  createDocumentFragment: () => new Node_(11, '#fragment')
};
const el = (n, attrs, ...kids) => { const e = new Node_(1, n); Object.assign(e.attrs, attrs || {}); kids.forEach(k => e.appendChild(typeof k === 'string' ? doc.createTextNode(k) : k)); return e; };
const txt = t => doc.createTextNode(t);

const ctx = {globalThis: null};
ctx.globalThis = ctx;
vm.createContext(ctx);
vm.runInContext(fs.readFileSync(process.argv[2], 'utf8'), ctx);
const sanitize = ctx.pdhSanitizeTree;
assert.strictEqual(typeof sanitize, 'function');

function html(n) {
  if (n.nodeType === 3) return n.nodeValue;
  const a = Object.keys(n.attrs).sort().map(k => ` ${k}="${n.attrs[k]}"`).join('');
  const inner = n.childNodes.map(html).join('');
  return n.nodeType === 11 ? inner : `<${n.nodeName}${a}>${inner}</${n.nodeName}>`;
}
const run = (...kids) => html(sanitize(el('body', null, ...kids), doc));

// Skripte, Ereignisse, Stile fallen weg
assert.strictEqual(run(el('script', null, 'alert(1)'), el('p', {onclick: 'x()', style: 'color:red', class: 'a'}, 'Hallo')), '<p>Hallo</p>');
assert.strictEqual(run(el('iframe', {src: 'https://x'}), el('object'), el('embed'), el('svg', null, el('script', null, 'x'))), '');
// unbekannte Tags werden ausgepackt, ihr Text bleibt
assert.strictEqual(run(el('font', {color: 'red'}, 'Text')), 'Text');
// Links: nur http, https, mailto, Anker
assert.strictEqual(run(el('a', {href: 'javascript:alert(1)'}, 'x')), '<a rel="noopener noreferrer" target="_blank">x</a>');
assert.strictEqual(run(el('a', {href: ' JaVa\tScRiPt:alert(1)'}, 'x')), '<a rel="noopener noreferrer" target="_blank">x</a>');
assert.strictEqual(run(el('a', {href: 'data:text/html,<script>1</script>'}, 'x')), '<a rel="noopener noreferrer" target="_blank">x</a>');
assert.strictEqual(run(el('a', {href: 'https://example.org/a?b=1'}, 'x')), '<a href="https://example.org/a?b=1" rel="noopener noreferrer" target="_blank">x</a>');
assert.strictEqual(run(el('a', {href: '#kap1'}, 'x')), '<a href="#kap1" rel="noopener noreferrer" target="_blank">x</a>');
// Bilder: nur data:image/ und blob:
assert.strictEqual(run(el('img', {src: 'https://evil.example/pixel.png'})), '');
assert.strictEqual(run(el('img', {src: 'javascript:alert(1)'})), '');
assert.strictEqual(run(el('img', {src: 'data:image/svg+xml;base64,PHN2Zz4='})), '');
assert.strictEqual(run(el('img', {src: 'data:image/png;base64,iVBORw0KGgo=', alt: 'Bild', onerror: 'x()'})), '<img alt="Bild" src="data:image/png;base64,iVBORw0KGgo="></img>');
assert.strictEqual(run(el('img', {src: 'blob:https://pdh.example/abc'})), '<img src="blob:https://pdh.example/abc"></img>');
// Tabellen behalten colspan/rowspan, aber keine Zeilen-ID und data-Attribute
assert.strictEqual(run(el('table', {id: 't', 'data-t': 'x'}, el('tr', null, el('td', {colspan: '2', 'data-v': '1', onmouseover: 'x()'}, 'A')))),
  '<table><tr><td colspan="2">A</td></tr></table>');
assert.strictEqual(run(el('td', {colspan: 'abc'}, 'A')), '<td>A</td>');
// Kommentare und Formulare fallen weg
const c = new Node_(8, '#comment', 'x');
assert.strictEqual(run(c, el('form', {action: '/x'}, el('input'))), '');
// Text bleibt Text (keine Markup-Neuinterpretation)
assert.strictEqual(run(txt('<script>alert(1)</script>')), '<script>alert(1)</script>');
console.log('ok');
