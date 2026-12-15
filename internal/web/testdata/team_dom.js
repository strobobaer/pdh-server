// pdh-team.js mit gespielten Browser-Teilen: Fremde nur mit Haken, Gewählte und Gespeicherte bleiben.
'use strict';
const assert = require('assert');
const fs = require('fs');

class El {
  constructor(tag, attrs = {}, kids = []) {
    this.tagName = tag.toUpperCase(); this.nodeType = 1; this.attrs = attrs; this.children = []; this.parentNode = null;
    this.hidden = 'hidden' in attrs; this.checked = false; this.disabled = false; this.dataset = {};
    this.selected = false; this.defaultSelected = false;
    kids.forEach((k) => this.insertBefore(k, null));
  }
  get value() {
    if (this.tagName !== 'SELECT') return this.attrs.value || '';
    const o = this.querySelectorAll('option').find((x) => x.selected);
    return o ? o.value : '';
  }
  set value(v) { this.querySelectorAll('option').forEach((o) => { o.selected = o.value === v; }); }
  get nextSibling() { if (!this.parentNode) return null; return this.parentNode.children[this.parentNode.children.indexOf(this) + 1] || null; }
  insertBefore(n, next) {
    if (n.parentNode) n.parentNode.removeChild(n);
    const i = next ? this.children.indexOf(next) : -1;
    if (i < 0) this.children.push(n); else this.children.splice(i, 0, n);
    n.parentNode = this;
  }
  removeChild(n) { this.children.splice(this.children.indexOf(n), 1); n.parentNode = null; }
  hasAttribute(a) { return a in this.attrs; }
  matches(sel) {
    const m = /^([a-z]*)\[([a-z-]+)\]$/.exec(sel) || /^([a-z]+)$/.exec(sel);
    return (!m[1] || this.tagName === m[1].toUpperCase()) && (!m[2] || m[2] in this.attrs);
  }
  closest(sel) { for (let n = this; n && n.matches; n = n.parentNode) if (n.matches(sel)) return n; return null; }
  querySelectorAll(sel) {
    const out = [];
    const walk = (n) => n.children.forEach((c) => { if (c.matches(sel)) out.push(c); walk(c); });
    walk(this);
    return out;
  }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
}

const opt = (value, other) => new El('option', other ? { value, 'data-other': '' } : { value });
function scope(options) {
  const sel = new El('select', { 'data-team-select': '' }, options);
  const box = new El('input', { 'data-team-all': '' });
  const none = new El('small', { 'data-team-none': '', hidden: '' });
  const label = new El('label', { 'data-team-box': '', hidden: '' }, [box, none]);
  const root = new El('div', { 'data-team-scope': '' }, [sel, label]);
  return { root, sel, box, label, none, ids: () => sel.querySelectorAll('option').map((o) => o.value).join(',') };
}

// gespeicherte fremde Person „x“, fremde Person „y“, Instandhalter „a“ und „b“
const saved = opt('x', true);
saved.selected = saved.defaultSelected = true;
const one = scope([opt(''), opt('a'), saved, opt('y', true), opt('b')]);
const empty = scope([opt(''), opt('p', true), opt('q', true)]);
const listeners = {};
const body = new El('body', {}, [one.root, empty.root]);
global.window = {};
global.document = { readyState: 'complete', body, querySelectorAll: (s) => body.querySelectorAll(s), addEventListener: (t, f) => { listeners[t] = f; } };
eval(fs.readFileSync(process.argv[2], 'utf8'));
const check = (box, on) => { box.checked = on; listeners.change({ target: box }); };

assert.strictEqual(one.ids(), ',a,x,b', 'gewählte fremde Person bleibt, andere Fremde fehlen');
assert.strictEqual(one.sel.value, 'x');
assert.strictEqual(one.label.hidden, false, 'Haken sichtbar');
check(one.box, true);
assert.strictEqual(one.ids(), ',a,x,y,b', 'mit Haken alle in alter Reihenfolge');
one.sel.value = 'y';
check(one.box, false);
assert.strictEqual(one.ids(), ',a,x,y,b', 'neu gewählte und gespeicherte bleiben');
one.sel.value = 'a';
check(one.box, false);
assert.strictEqual(one.ids(), ',a,x,b', 'abgewählte Fremde verschwindet, gespeicherte bleibt');

// Niemand passt: alle zeigen, Haken gesetzt und gesperrt, mit Hinweis
assert.strictEqual(empty.ids(), ',p,q');
assert.ok(empty.box.checked && empty.box.disabled && !empty.none.hidden, 'Hinweis „niemand“');

// Wert per Skript setzen, auch wenn die Person ausgeblendet ist
window.pdhTeam.set(one.sel, 'y');
assert.strictEqual(one.sel.value, 'y');
