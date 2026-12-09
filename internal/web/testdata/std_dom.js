// Prüft pdh-std.js (Standardtasten, 0.82.145) mit einem kleinen nachgebauten Dokument.
// Aufruf: node std_dom.js <pdh-std.js>
'use strict';
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');

function el(attrs, extra) {
  const e = Object.assign({
    attrs: Object.assign({}, attrs), cls: new Set(), style: {}, offsetParent: {}, children: [], listeners: {},
    getAttribute(n) { return n in this.attrs ? this.attrs[n] : null; },
    setAttribute(n, v) { this.attrs[n] = String(v); },
    removeAttribute(n) { delete this.attrs[n]; },
    classList: null,
    appendChild(c) { this.children.push(c); return c; },
    addEventListener(n, f) { (this.listeners[n] = this.listeners[n] || []).push(f); },
    querySelector() { return null; },
    remove() {},
    closest() { return null; },
  }, extra || {});
  e.classList = { add: (c) => e.cls.add(c), remove: (c) => e.cls.delete(c), contains: (c) => e.cls.has(c) };
  return e;
}

function build(opts) {
  const store = {};
  const status = [];
  const calls = { drop: [], copyTo: [], post: [], run: [], href: '' };
  const group = el({ 'data-std-group': '', 'data-std-kind': opts.kind || 'infrastructure', 'data-std-sel': opts.sel || '', 'data-std-name': opts.name || '' });
  const btn = (key, why, clip) => el({ 'data-std': key, 'data-why-idle': why, 'data-std-clip': clip || '', title: key, 'aria-label': key });
  const buttons = { save: btn('save', 'nichts zu speichern'), copy: btn('copy', 'erst markieren'), paste: btn('paste', 'erst kopieren', opts.kind || 'infrastructure'),
    cut: btn('cut', 'erst markieren'), mark: btn('mark', 'erst markieren') };
  const created = [];
  const doc = {
    readyState: 'complete', visibilityState: 'visible', listeners: {}, body: el({}),
    addEventListener(n, f) { (this.listeners[n] = this.listeners[n] || []).push(f); },
    getElementById(id) { return (opts.cards || {})[id] || null; },
    querySelector(s) {
      if (s === '.ribbon-group[data-std-group]') return group;
      if (s === 'dialog[open]') return null;
      return null;
    },
    querySelectorAll(s) {
      if (s.indexOf('[data-why-idle]') >= 0) return Object.values(buttons);
      return [];
    },
    createElement(tag) {
      const e = el({}, {
        tag, returnValue: '',
        close(v) { this.returnValue = v; (this.listeners.close || []).forEach((f) => f()); },
        showModal() { if (opts.reason === undefined) this.close('cancel'); else { opts.onDialog && opts.onDialog(this); } },
        focus() {},
      });
      created.push(e);
      return e;
    },
  };
  const win = {
    pdhT: (k) => k,
    document: doc,
    setGlobalStatus: (k, m) => status.push([k, m]),
    pdhFrame: {
      run: (k, a) => calls.run.push([k, a]),
      formPost: (u, o) => { calls.post.push([u, o]); return Promise.resolve(); },
    },
    pdhTreeDrop: (id, target) => { calls.drop.push([id, target]); return Promise.resolve(opts.dropOK !== false); },
    confirm: () => true,
    addEventListener() {},
    setInterval() { return 1; },
    setTimeout() { return 1; },
    pdhRememberNote() {},
  };
  const ctx = {
    window: win, document: doc, console, Promise, Object, JSON, String, Set, Array,
    sessionStorage: { getItem: (k) => (k in store ? store[k] : null), setItem: (k, v) => { store[k] = v; }, removeItem: (k) => { delete store[k]; } },
    location: { reload() { calls.reload = true; }, set href(v) { calls.href = v; }, get href() { return calls.href; } },
    setInterval() { return 1; },
  };
  ctx.window.location = ctx.location;
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync(process.argv[2], 'utf8'), ctx);
  return { win, store, status, calls, buttons, group, created, doc };
}

(async () => {
  // Zwischenablage: nur Art, Kennung, Name, Eltern – nie Inhalte; ohne Auswahl grau mit Grund
  let t = build({ sel: 'n1', name: 'Halle 1' });
  t.win.pdhStd.refresh();
  assert.ok(!t.buttons.copy.attrs['aria-disabled'], 'Kopieren frei mit Auswahl');
  assert.strictEqual(t.buttons.paste.attrs['aria-disabled'], 'true', 'Einfügen grau ohne Ablage');
  assert.strictEqual(t.buttons.paste.attrs.title, 'erst kopieren', 'Grund im Tooltip');
  t.win.pdhStd.run('copy');
  const clip = JSON.parse(t.store['pdh.clip']);
  assert.deepStrictEqual(Object.keys(clip).sort(), ['id', 'kind', 'label', 'mode', 'parent'], 'Ablage ohne Inhalte');
  assert.strictEqual(clip.mode, 'copy');
  assert.ok(!t.buttons.paste.attrs['aria-disabled'], 'Einfügen frei nach Kopieren');
  t.win.pdhStd.run('cut');
  assert.strictEqual(JSON.parse(t.store['pdh.clip']).mode, 'cut', 'Ausschneiden überschreibt');

  // Einfügen nach Ausschneiden: gleiche Route wie das Ziehen, danach leer
  t = build({ sel: 'ziel', name: 'Ziel' });
  t.store['pdh.clip'] = JSON.stringify({ mode: 'cut', kind: 'infrastructure', id: 'quelle', label: 'Q', parent: '' });
  t.win.pdhStd.run('paste', '', t.buttons.paste);
  assert.deepStrictEqual(t.calls.drop, [['quelle', 'ziel']], 'Verschieben über pdhTreeDrop');
  await new Promise((r) => setTimeout(r, 5));
  assert.ok(!('pdh.clip' in t.store), 'Ablage nach dem Verschieben leer');

  // Einfügen nach Kopieren: Seite kopiert, andere Art wird ignoriert
  t = build({ sel: 'ziel' });
  let got = null;
  t.win.pdhStd.register({ copyTo: (c, target) => { got = [c.id, target]; } });
  t.store['pdh.clip'] = JSON.stringify({ mode: 'copy', kind: 'storage', id: 'x', label: '', parent: '' });
  t.win.pdhStd.run('paste', '', t.buttons.paste);
  assert.strictEqual(got, null, 'fremde Art wird nicht eingefügt');
  t.store['pdh.clip'] = JSON.stringify({ mode: 'copy', kind: 'infrastructure', id: 'q', label: '', parent: '' });
  t.win.pdhStd.run('paste', '', t.buttons.paste);
  assert.deepStrictEqual(got, ['q', 'ziel']);

  // Ohne Auswahl: Kopieren und Vormerken melden einen Fehler, nichts wird gesendet
  t = build({ sel: '' });
  t.win.pdhStd.run('copy');
  t.win.pdhStd.run('mark', 'infrastructure');
  assert.strictEqual(t.status.length, 2);
  assert.ok(t.status.every((s) => s[0] === 'error'));
  assert.strictEqual(t.calls.post.length, 0);
  assert.strictEqual(t.buttons.mark.attrs['aria-disabled'], 'true', 'Vormerken grau ohne Auswahl');

  // Vormerken braucht einen Grund: Abbruch sendet nichts, mit Grund geht action=mark an die Zustandsroute
  t = build({ sel: 'n1', name: 'Halle' });
  t.win.pdhStd.run('mark', 'infrastructure');
  await new Promise((r) => setTimeout(r, 5));
  assert.strictEqual(t.calls.post.length, 0, 'Abbruch: nichts gesendet');
  t = build({ sel: 'n1', name: 'Halle', reason: 'Defekt', onDialog(d) {
    const form = d.children[0];
    const ta = form.children.find((c) => c.tag === 'textarea');
    ta.value = '   ';
    const submit = form.listeners.submit[0];
    submit({ preventDefault() {} });
    assert.ok(!d.returnValue, 'leerer Grund schließt nicht');
    ta.value = 'Defekt';
    submit({ preventDefault() {} });
  } });
  t.win.pdhStd.run('mark', 'infrastructure');
  await new Promise((r) => setTimeout(r, 5));
  assert.strictEqual(JSON.stringify(t.calls.post), JSON.stringify([['/records/state/infrastructure/n1', { action: 'mark', reason: 'Defekt' }]]));

  // Speichern ohne Änderung: Hinweis statt Absenden; mit offener Karte geht das Formular der Karte
  t = build({ sel: '' });
  t.win.pdhStd.run('save');
  assert.strictEqual(t.status[0][1], 'Keine Änderung zu speichern.');
  let submitted = false;
  const form = el({}, { requestSubmit() { submitted = true; } });
  const card = el({}, { querySelector(s) { return s === 'form' ? form : null; } });
  t = build({ sel: '', cards: { 'new-card': card } });
  t.win.pdhStd.register({ cards: ['new-card'] });
  assert.ok(!t.buttons.save.attrs['aria-disabled'], 'Speichern frei bei offener Karte');
  t.win.pdhStd.run('save');
  assert.ok(submitted, 'Formular der Karte gesendet');
  console.log('ok');
})().catch((e) => { console.error(e); process.exit(1); });
