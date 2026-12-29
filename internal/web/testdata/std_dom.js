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
  if (opts.into !== undefined) group.attrs['data-std-into'] = opts.into;
  const btn = (key, why, clip) => el({ 'data-std': key, 'data-why-idle': why, 'data-std-clip': clip || '', title: key, 'aria-label': key, 'data-why-right': 'kein Recht' });
  const buttons = { save: btn('save', 'nichts zu speichern'), copy: btn('copy', 'erst markieren'), paste: btn('paste', 'erst kopieren', opts.kind || 'infrastructure'),
    cut: btn('cut', 'erst markieren'), mark: btn('mark', 'erst markieren') };
  const created = [];
  // „Neu“ je Reiter (areaNewTabs): offener Reiter und Taste mit Arg „tabs:{…}“
  const pane = { name: opts.pane || '' };
  const span = el({}); span.textContent = '';
  const newBtn = el({ 'data-std': 'new', 'data-ribbon-arg': opts.tabs || '', title: 'Neu', 'aria-label': 'Neu' }, { querySelector(s) { return s === 'span' ? span : null; } });
  const doc = {
    readyState: 'complete', visibilityState: 'visible', listeners: {}, body: el({}),
    addEventListener(n, f) { (this.listeners[n] = this.listeners[n] || []).push(f); },
    getElementById(id) { return (opts.cards || {})[id] || null; },
    querySelector(s) {
      if (s === '.ribbon-group[data-std-group]') return opts.noGroup ? null : group;
      if (s === '.ribbon [data-ribbon-action="std-save"]') return opts.noGroup && !opts.ribbonSave ? null : buttons.save;
      if (s === 'dialog[open]') return null;
      if (s === '.rec-pane.active[data-pane]') return pane.name ? el({ 'data-pane': pane.name }) : null;
      return null;
    },
    querySelectorAll(s) {
      if (s.indexOf('[data-why-idle]') >= 0) return Object.values(buttons);
      if (s.indexOf('data-ribbon-arg^="tabs:"') >= 0) return opts.tabs ? [newBtn] : [];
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
    pdhTreeDrop: (id, target) => { calls.drop.push([id, target]); return opts.dropErr ? Promise.reject(new Error(opts.dropErr)) : Promise.resolve(opts.dropOK !== false); },
    confirm: () => true,
    on: {}, addEventListener(n, f) { (this.on[n] = this.on[n] || []).push(f); },
    setInterval() { return 1; },
    setTimeout(f, ms) { if (!ms) f(); return 1; },
    pdhRememberNote() {},
  };
  const ctx = {
    window: win, document: doc, console, Promise, Object, JSON, String, Set, Array,
    sessionStorage: { getItem: (k) => (k in store ? store[k] : null), setItem: (k, v) => { store[k] = v; }, removeItem: (k) => { delete store[k]; } },
    location: { reload() { calls.reload = true; }, set href(v) { calls.href = v; }, get href() { return calls.href; } },
    setInterval() { return 1; }, performance: { getEntriesByType: () => [{ type: opts.nav || 'navigate' }] },
    DOMParser: class { parseFromString(html) { const n = el({ 'data-fresh': 'x' }); n.innerHTML = html; return { querySelectorAll: () => [n] }; } },
  };
  ctx.window.location = ctx.location;
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync(process.argv[3], 'utf8'), ctx); // pdh-save.js
  vm.runInContext(fs.readFileSync(process.argv[2], 'utf8'), ctx);
  return { win, store, status, calls, buttons, group, created, doc, pane, newBtn, span };
}

// Reiter wechseln wie recTab (pdh-viewer.js): Ereignis pdh:rectab
function switchPane(t, name) {
  t.pane.name = name;
  (t.doc.listeners['pdh:rectab'] || []).forEach((f) => f({ detail: { tab: name } }));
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

  // Verschieben nicht bestätigt (Fehler des Servers oder abgebrochen): die Ablage bleibt, bei Fehler nennt die Statusleiste den Grund
  t = build({ sel: 'ziel', dropErr: 'Keine Berechtigung für das Ziel' });
  t.store['pdh.clip'] = JSON.stringify({ mode: 'cut', kind: 'infrastructure', id: 'quelle', label: 'Q', parent: '' });
  t.win.pdhStd.run('paste', '', t.buttons.paste);
  await new Promise((r) => setTimeout(r, 5));
  assert.ok('pdh.clip' in t.store, 'Ablage bleibt nach Fehler');
  assert.deepStrictEqual(t.status[t.status.length - 1], ['error', 'Keine Berechtigung für das Ziel']);
  t = build({ sel: 'ziel', dropOK: false });
  t.store['pdh.clip'] = JSON.stringify({ mode: 'cut', kind: 'infrastructure', id: 'quelle', label: 'Q', parent: '' });
  t.win.pdhStd.run('paste', '', t.buttons.paste);
  await new Promise((r) => setTimeout(r, 5));
  assert.ok('pdh.clip' in t.store, 'Ablage bleibt, wenn nicht bestätigt');

  // Einfügen je Art der Ablage: der Server nennt, wohin was darf (data-std-into)
  const clipOf = (mode) => JSON.stringify({ mode, kind: 'infrastructure', id: 'q', label: '', parent: '' });
  t = build({ sel: 'ziel', into: 'copy' });
  t.store['pdh.clip'] = clipOf('cut');
  t.win.pdhStd.refresh();
  assert.strictEqual(t.buttons.paste.attrs['aria-disabled'], 'true', 'Verschieben nicht erlaubt: Einfügen grau');
  assert.strictEqual(t.buttons.paste.attrs.title, 'kein Recht', 'Grund ist der Rechte-Grund');
  t.win.pdhStd.run('paste', '', t.buttons.paste);
  assert.strictEqual(t.calls.drop.length, 0, 'ohne Recht wird nichts gesendet');
  assert.strictEqual(t.status[t.status.length - 1][0], 'error');
  t.store['pdh.clip'] = clipOf('copy');
  t.win.pdhStd.refresh();
  assert.ok(!t.buttons.paste.attrs['aria-disabled'], 'Kopieren erlaubt: Einfügen frei');
  t = build({ sel: '', into: '-' });
  t.store['pdh.clip'] = clipOf('copy');
  t.win.pdhStd.refresh();
  assert.strictEqual(t.buttons.paste.attrs['aria-disabled'], 'true', 'ganz oben nicht erlaubt');

  // Markierter Knoten im Baum: Rechte je Zeile (data-std-can)
  const pickNode = (t, can) => {
    const row = el({});
    const node = el({ 'data-tree-node': 'k1', 'data-tree-name': 'K', 'data-tree-parent': '', 'data-std-can': can }, { querySelector(s) { return s === '[data-tree-row]' ? row : null; } });
    const root = el({ 'data-std-pick': 'infrastructure' });
    const target = el({}, { closest(s) { return s.indexOf('data-std-pick') >= 0 ? root : (s === '[data-tree-node]' ? node : null); } });
    t.doc.listeners.click.forEach((f) => f({ target }));
    return row;
  };
  t = build({ sel: '' });
  t.store['pdh.clip'] = clipOf('cut');
  let row = pickNode(t, '-');
  assert.strictEqual(row.attrs['aria-current'], 'true', 'Auswahl auch für Vorlesegeräte');
  assert.strictEqual(t.buttons.cut.attrs['aria-disabled'], 'true', 'Ausschneiden grau ohne Recht am Knoten');
  assert.strictEqual(t.buttons.mark.attrs['aria-disabled'], 'true', 'Vormerken grau ohne Recht am Knoten');
  assert.strictEqual(t.buttons.paste.attrs['aria-disabled'], 'true', 'Einfügen grau ohne Recht am Ziel');
  assert.ok(!t.buttons.copy.attrs['aria-disabled'], 'Kopieren merkt nur – frei');
  t.win.pdhStd.run('mark', 'infrastructure', t.buttons.mark);
  assert.strictEqual(t.calls.post.length, 0, 'Vormerken ohne Recht sendet nichts');
  t = build({ sel: '' });
  t.store['pdh.clip'] = clipOf('cut');
  pickNode(t, 'cut mark into');
  assert.ok(!t.buttons.cut.attrs['aria-disabled'] && !t.buttons.mark.attrs['aria-disabled'] && !t.buttons.paste.attrs['aria-disabled'], 'mit Recht alles frei');

  // Dialog der Löschvormerkung: Beschriftung am Feld, Rolle und Titel
  t = build({ sel: 'n1', name: 'Halle', reason: 'x', onDialog(d) {
    assert.strictEqual(d.attrs.role, 'dialog');
    assert.strictEqual(d.attrs['aria-labelledby'], 'std-mark-title');
    const form = d.children[0];
    const lab = form.children.find((c) => c.tag === 'label'), ta = form.children.find((c) => c.tag === 'textarea');
    assert.ok(lab.htmlFor && lab.htmlFor === ta.id, 'Label gehört zum Textfeld');
    d.close('cancel');
  } });
  t.win.pdhStd.run('mark', 'infrastructure');
  await new Promise((r) => setTimeout(r, 5));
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
  const formEl = (extra) => el({}, Object.assign({ tagName: 'FORM', hasAttribute(n) { return n in this.attrs; }, querySelectorAll() { return []; } }, extra));
  const form = formEl({ requestSubmit() { submitted = true; } });
  const card = el({}, { querySelector(s) { return s === 'form' ? form : null; } });
  t = build({ sel: '', cards: { 'new-card': card } });
  t.win.pdhStd.register({ cards: ['new-card'] });
  assert.ok(!t.buttons.save.attrs['aria-disabled'], 'Speichern frei bei offener Karte');
  t.win.pdhStd.run('save');
  assert.ok(submitted, 'Formular der Karte gesendet');

  // mehrere geänderte Formulare (auch mit Feld außerhalb, form="…"): alle werden gespeichert, das letzte mit Seitenwechsel
  const sent = [];
  const rec = (id) => {
    const f = formEl({ requestSubmit() { sent.push(id); if (this._pdhVia) this._pdhVia(true, ''); }, querySelector(s) { return s === '.rec-actbar, .rec-actbtn' ? {} : null; } });
    return f;
  };
  const a = rec('a'), b = rec('b');
  t = build({ sel: '' });
  t.doc.querySelectorAll = ((orig) => (s) => (s === '[data-rec-dirty="1"]' ? [a, b].filter((f) => f.attrs['data-rec-dirty'] === '1') : orig.call(t.doc, s)))(t.doc.querySelectorAll);
  t.doc.listeners.input.forEach((f) => f({ target: { closest: () => a } }));
  t.doc.listeners.input.forEach((f) => f({ target: { form: b, closest: () => null } }));
  { // zurückgetippt: das Formular gilt wieder als unverändert
    const field = { name: 'title', type: 'text', tagName: 'INPUT', value: 'alt' }, f = rec('z');
    f.elements = [field]; field.form = f; field.closest = () => f;
    t.doc.listeners.focusin.forEach((x) => x({ target: field }));
    field.value = 'altx'; t.doc.listeners.input.forEach((x) => x({ target: field }));
    assert.strictEqual(f.attrs['data-rec-dirty'], '1', 'geändert');
    field.value = 'alt'; t.doc.listeners.input.forEach((x) => x({ target: field }));
    assert.ok(!('data-rec-dirty' in f.attrs), 'zurückgetippt');
    // abgelehnt: der alte Stand gilt weiter; gespeichert: der gesendete ist der neue
    const type = (v) => { field.value = v; t.doc.listeners.input.forEach((x) => x({ target: field })); };
    const std = t.win.pdhStd, dirty = () => f.attrs['data-rec-dirty'] === '1';
    f.attrs['hx-post'] = '/x'; f.hasAttribute = (n) => n in f.attrs;
    const go = () => t.doc.listeners['htmx:beforeRequest'].forEach((x) => x({ detail: { elt: f, requestConfig: { elt: f, verb: 'post' } } }));
    t.doc.listeners.focusin.forEach((x) => x({ target: field }));
    type(''); go(); type('alt');
    assert.ok(dirty(), 'Antwort steht aus: nichts verwerfen');
    std.settled(f, false);
    assert.ok(!dirty(), 'abgelehnt und zurückgetippt');
    type('neu'); go(); type('neuer'); std.settled(f, true);
    assert.ok(dirty(), 'weitergetippt');
    type('alt'); assert.ok(dirty(), 'der alte Wert ist jetzt eine Änderung');
    type('neu'); assert.ok(!dirty(), 'der gespeicherte Wert nicht');
    type('x'); go(); std.settled(f, false, true); type('neu');
    assert.ok(dirty(), 'Antwort blieb aus: auch der alte Wert ist zu speichern');
  }
  assert.strictEqual(b.attrs['data-rec-dirty'], '1', 'Feld außerhalb zählt');
  t.win.pdhStd.run('save');
  await new Promise((r) => setTimeout(r, 5));
  assert.deepStrictEqual(sent, ['a', 'b'], 'beide Formulare gespeichert');

  // ein abgelehntes oder gesperrtes Formular hält die übrigen nicht auf; danach wechselt die Seite nicht,
  // damit die abgelehnten Eingaben stehen bleiben
  const tried = [];
  const c = formEl({ requestSubmit() { tried.push('c'); if (this._pdhVia) this._pdhVia(false, 'Nein'); }, querySelector(s) { return s === '.rec-actbar, .rec-actbtn' ? {} : null; } });
  const d = formEl({ requestSubmit() { tried.push('d:' + (this._pdhVia ? 'ohne Wechsel' : 'Wechsel')); if (this._pdhVia) this._pdhVia(true, ''); }, querySelector(s) { return s === '.rec-actbar, .rec-actbtn' ? {} : null; } });
  t = build({ sel: '' });
  t.doc.querySelectorAll = ((orig) => (s) => (s === '[data-rec-dirty="1"]' ? [c, d].filter((f) => f.attrs['data-rec-dirty'] === '1') : orig.call(t.doc, s)))(t.doc.querySelectorAll);
  t.doc.listeners.input.forEach((f) => f({ target: { closest: () => c } }));
  t.doc.listeners.input.forEach((f) => f({ target: { closest: () => d } }));
  t.win.pdhStd.run('save');
  await new Promise((r) => setTimeout(r, 5));
  assert.deepStrictEqual(tried, ['c', 'd:ohne Wechsel'], 'auch das zweite Formular gespeichert');
  assert.strictEqual(t.status[t.status.length - 1][0], 'error');
  assert.ok(/Nein/.test(t.status[t.status.length - 1][1]), 'Grund genannt');

  // „Neu“ je Reiter (M365, Schulungen): Ziel und Beschriftung folgen dem offenen Reiter,
  // ein Reiter ohne Anlegen graut die Taste mit Grund, nach dem Zurückwechseln wieder frei
  const tabs = 'tabs:' + JSON.stringify({ templates: { t: 'show:m3-new', l: 'Neue Vorlage' },
    signatures: { t: '/m365?tab=signatures&sig=new', l: 'Neue Signatur' }, settings: { w: 'Hier nicht' } });
  t = build({ sel: '', pane: 'templates', tabs });
  assert.strictEqual(t.span.textContent, 'Neue Vorlage', 'Beschriftung beim Laden');
  t.win.pdhStd.run('new', tabs, t.newBtn);
  assert.deepStrictEqual(t.calls.run[t.calls.run.length - 1], ['show', 'm3-new'], 'Formular des Reiters');
  switchPane(t, 'signatures');
  assert.strictEqual(t.span.textContent, 'Neue Signatur', 'Beschriftung folgt dem Reiter');
  assert.ok(!t.newBtn.attrs['aria-disabled'], 'frei im Reiter Signaturen');
  t.win.pdhStd.run('new', tabs, t.newBtn);
  assert.strictEqual(t.calls.href, '/m365?tab=signatures&sig=new', 'Verweis im Reiter Signaturen');
  switchPane(t, 'settings');
  assert.strictEqual(t.newBtn.attrs['aria-disabled'], 'true', 'grau, wo nichts angelegt wird');
  assert.strictEqual(t.newBtn.attrs.title, 'Hier nicht', 'Grund im Tooltip');
  const nRun = t.calls.run.length;
  t.win.pdhStd.run('new', tabs, t.newBtn);
  assert.strictEqual(t.calls.run.length, nRun, 'grau: nichts geöffnet');
  assert.deepStrictEqual(t.status[t.status.length - 1], ['error', 'Hier nicht']);
  switchPane(t, 'templates');
  assert.ok(!t.newBtn.attrs['aria-disabled'], 'wieder frei');
  assert.strictEqual(t.newBtn.attrs.title, 'Neue Vorlage', 'Tooltip wieder die Beschriftung');
  // „*“ gilt für alle übrigen Reiter; fremde Adressen werden nie geöffnet
  const star = 'tabs:' + JSON.stringify({ topics: { t: 'show:trn-topic-new', l: 'Neue Schulung' }, '*': { t: 'show:trn-new', l: 'Neuer Nachweis' } });
  t = build({ sel: '', pane: 'archive', tabs: star });
  assert.strictEqual(t.span.textContent, 'Neuer Nachweis');
  t.win.pdhStd.run('new', star, t.newBtn);
  assert.deepStrictEqual(t.calls.run[t.calls.run.length - 1], ['show', 'trn-new']);
  const bad = 'tabs:' + JSON.stringify({ '*': { t: '//fremd.example/x', l: 'X' } });
  t = build({ sel: '', pane: 'a', tabs: bad });
  t.win.pdhStd.run('new', bad, t.newBtn);
  assert.strictEqual(t.calls.href, '', 'fremde Adresse nicht geöffnet');
  // Formular nur aus Häkchen: erst mit data-band-save merkt sich „Speichern“ die Änderung
  t = build({ sel: 'n1' });
  for (const band of [false, true]) {
    const attrs = band ? { 'hx-post': '/x', 'data-band-save': '' } : { 'hx-post': '/x' };
    const form = el(attrs, { tagName: 'FORM', hasAttribute(n) { return n in this.attrs; } });
    const box = { form: form, closest: () => form };
    (t.doc.listeners.change || []).forEach((f) => f({ target: box }));
    assert.strictEqual(form.attrs['data-rec-dirty'], band ? '1' : undefined, 'data-band-save ' + band);
  }
  // Vorgangs-Detailseite: keine Standardgruppe, „Speichern“ steht in der Gruppe „Bearbeiten“ (Wartung #md-edit)
  // Dort zählen nur ausdrücklich markierte Formulare (data-band-save): „Speichern“ beendet, bucht und legt nie an
  for (const [ribbonSave, marked] of [[true, true], [true, false], [false, true]]) {
    t = build({ noGroup: true, ribbonSave });
    const attrs = { method: 'post', 'hx-post': '/x' };
    if (marked) attrs['data-band-save'] = '';
    const form = el(attrs, { tagName: 'FORM', hasAttribute(n) { return n in this.attrs; }, querySelector(s) { return s.indexOf('select, textarea') === 0 ? {} : null; } });
    (t.doc.listeners.input || []).forEach((f) => f({ target: { form, closest: () => form } }));
    assert.strictEqual(form.attrs['data-rec-dirty'], ribbonSave && marked ? '1' : undefined, 'ohne Standardgruppe: ' + ribbonSave + ', markiert: ' + marked);
  }
  // mit dem eigenen Knopf gespeichert (hx-post): nicht mehr „geändert“; bei Ablehnung oder weiterem Tippen bleibt es so
  for (const c of [{ want: undefined }, { fail: true, want: '1' }, { typed: true, want: '1' }]) {
    t = build({ sel: 'n1' });
    const form = el({ 'hx-post': '/x', 'data-band-save': '' }, { tagName: 'FORM', elements: [], hasAttribute(n) { return n in this.attrs; } });
    const type = () => t.doc.listeners.input.forEach((f) => f({ target: { form, closest: () => form } }));
    const ev = (n, ok) => (t.doc.listeners[n] || []).forEach((f) => f({ detail: { elt: form, requestConfig: { elt: form, verb: 'post' }, successful: ok, xhr: { getResponseHeader: () => '', responseText: '' } } }));
    type();
    ev('htmx:beforeRequest');
    if (c.typed) type();
    ev('htmx:afterRequest', !c.fail);
    assert.strictEqual(form.attrs['data-rec-dirty'], c.want, 'nach dem Speichern: ' + JSON.stringify(c));
  }
  // Nachladen nach dem Speichern: nur die letzte Antwort zählt, und nur auf derselben Adresse
  for (const moved of [false, true]) {
    t = build({ sel: 'n1' });
    const leaf = el({ 'data-fresh': 'x' }, { hasAttribute(n) { return n in this.attrs; }, contains: () => false, innerHTML: 'alt' });
    const [q, qa] = [t.doc.querySelector, t.doc.querySelectorAll];
    t.doc.querySelector = (s) => (s.indexOf('[data-fresh]') >= 0 ? leaf : q.call(t.doc, s));
    t.doc.querySelectorAll = (s) => (s.indexOf('[data-fresh]') >= 0 ? [leaf] : qa.call(t.doc, s));
    const answers = [];
    t.win.fetch = () => new Promise((ok) => answers.push((html) => ok({ ok: true, text: () => Promise.resolve(html) })));
    const form = el({ 'hx-post': '/x', 'data-band-save': '' }, { tagName: 'FORM', elements: [], hasAttribute(n) { return n in this.attrs; }, querySelector: () => ({}) });
    const ev = (n) => (t.doc.listeners[n] || []).forEach((f) => f({ detail: { elt: form, requestConfig: { elt: form, verb: 'post' }, successful: true, xhr: { getResponseHeader: () => '', responseText: '' } } }));
    for (let i = 0; i < 2; i++) { ev('htmx:beforeRequest'); ev('htmx:afterRequest'); }
    assert.strictEqual(answers.length, 2, 'zweimal nachgeladen');
    if (moved) t.calls.href = '/andere';
    answers[1]('neu'); await new Promise((r) => setTimeout(r, 5));
    answers[0]('veraltet'); await new Promise((r) => setTimeout(r, 5));
    assert.strictEqual(leaf.innerHTML, moved ? 'alt' : 'neu', 'Antworten in falscher Reihenfolge, andere Adresse: ' + moved);
  }
  // Vorgangs-Detailseite ohne Standardgruppe: „Speichern“/„Abbrechen“ (rec-save, rec-cancel) sind grau, bis etwas geändert ist
  {
    t = build({ noGroup: true, ribbonSave: true });
    let changed = [];
    const rs = el({ 'data-ribbon-action': 'std-save', 'data-why-idle': 'Keine Änderung', title: 'x', 'aria-label': 'x' });
    const rc = el({ 'data-ribbon-action': 'std-cancel', 'data-why-idle': 'Keine Änderung', title: 'x', 'aria-label': 'x' });
    const qa = t.doc.querySelectorAll;
    t.doc.querySelectorAll = (s) => (s.indexOf('[data-ribbon-action="std-save"][data-why-idle]') >= 0 ? [rs, rc] : s === '[data-rec-dirty="1"]' ? changed : qa.call(t.doc, s));
    t.win.pdhStd.refresh();
    assert.strictEqual(rs.attrs['aria-disabled'], 'true', 'Speichern ohne Änderung grau');
    assert.strictEqual(rc.attrs['aria-disabled'], 'true', 'Abbrechen ohne Änderung grau');
    changed = [el({ 'data-rec-dirty': '1' })];
    t.win.pdhStd.refresh();
    assert.ok(!rs.attrs['aria-disabled'] && !rc.attrs['aria-disabled'], 'mit Änderung frei');
    changed = [];
    t.win.pdhStd.refresh();
    assert.strictEqual(rs.attrs['aria-disabled'], 'true', 'nach dem Speichern wieder grau');
  }
  // Abgelehnt: „Speichern“ bleibt aktiv – das Merkmal fällt erst nach dem Speichern
  {
    t = build({ noGroup: true, ribbonSave: true });
    let clicked = 0;
    const row = el({ 'data-rec-dirty': '1' }, { tagName: 'DIV', querySelector: () => ({ click() { clicked++; } }) });
    const plain = el({ 'data-rec-dirty': '1', method: 'post', action: '/x' }, { tagName: 'FORM', elements: [], hasAttribute(n) { return n in this.attrs; }, checkValidity: () => true, sent: 0, requestSubmit() { this.sent++; (t.win.on.submit || []).forEach((f) => f({ target: this, defaultPrevented: false, preventDefault() {} })); } });
    let list = [row];
    t.doc.querySelectorAll = ((orig) => (s) => (s === '[data-rec-dirty="1"]' ? list.filter((f) => f.attrs['data-rec-dirty'] === '1') : orig.call(t.doc, s)))(t.doc.querySelectorAll);
    t.win.pdhStd.run('save');
    assert.strictEqual(clicked, 1, 'Zeile gespeichert');
    assert.strictEqual(row.attrs['data-rec-dirty'], '1', 'Zeile: Merkmal bleibt bis zum Erfolg');
    list = [plain];
    t.win.pdhStd.run('save');
    await new Promise((r) => setTimeout(r, 5));
    assert.strictEqual(plain.sent, 1, 'Formular gesendet');
    assert.strictEqual(plain.attrs['data-rec-dirty'], '1', 'Formular: Merkmal bleibt, bis die Seite wechselt');
    t.win.pdhStd.run('save');
    await new Promise((r) => setTimeout(r, 5));
    assert.strictEqual(plain.sent, 1, 'unterwegs: kein zweites Absenden');
  }
  // Neu geladen: Der Browser hat Eingaben wiederhergestellt (ohne Ereignis) – das Formular gilt als geändert
  for (const c of [
    { nav: 'reload', f: { name: 'a', tagName: 'INPUT', type: 'text', value: 'neu', defaultValue: 'alt' }, want: '1' },
    { nav: 'reload', f: { name: 'a', tagName: 'INPUT', type: 'text', value: 'alt', defaultValue: 'alt' } },
    { nav: 'reload', f: { name: 'a', tagName: 'INPUT', type: 'checkbox', value: '1', checked: true, defaultChecked: false }, want: '1' },
    { nav: 'back_forward', f: { name: 'a', tagName: 'SELECT', value: 'b', selectedIndex: 1, options: [{ defaultSelected: true, selected: false }, { defaultSelected: false, selected: true }] }, want: '1' },
    { nav: 'reload', f: { name: 'a', tagName: 'SELECT', value: 'a', selectedIndex: 0, options: [{ defaultSelected: false, selected: true }, { defaultSelected: false, selected: false }] } },
    { nav: 'navigate', f: { name: 'a', tagName: 'INPUT', type: 'text', value: 'neu', defaultValue: 'alt' } },
  ]) {
    t = build({ nav: c.nav });
    const form = el({ method: 'post', 'data-band-save': '' }, { tagName: 'FORM', elements: [c.f], hasAttribute(n) { return n in this.attrs; } });
    t.doc.querySelectorAll = ((orig) => (s) => (s === 'form, .rec-edit' ? [form] : orig.call(t.doc, s)))(t.doc.querySelectorAll);
    (t.win.on.pageshow || []).forEach((f) => f({ persisted: false }));
    assert.strictEqual(form.attrs['data-rec-dirty'], c.want, 'wiederhergestellt: ' + JSON.stringify(c));
  }
  console.log('ok');
})().catch((e) => { console.error(e); process.exit(1); });
