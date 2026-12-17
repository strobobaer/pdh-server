// pdh-raster.js mit gespielten Browser-Teilen (TestRasterScript*): node raster_dom.js <skript> <fälle.json>
// Ausgabe: JSON mit den gepackten Fällen (Vergleich mit rasterPack in Go) und „ok“ für den Ablauf.
'use strict';
const fs = require('fs');
const vm = require('vm');
const [script, casesFile] = process.argv.slice(2);
const input = JSON.parse(fs.readFileSync(casesFile, 'utf8'));

function Style() { this.m = {}; }
Style.prototype.setProperty = function (k, v) { this.m[k] = String(v); };
Style.prototype.removeProperty = function (k) { delete this.m[k]; };
Style.prototype.getPropertyValue = function (k) { return this.m[k] || ''; };
Style.prototype.text = function () { return Object.keys(this.m).map(k => k + ':' + this.m[k]).join(';'); };
Style.prototype.parse = function (s) {
  this.m = {};
  String(s || '').split(';').forEach(p => { const i = p.indexOf(':'); if (i > 0) this.m[p.slice(0, i).trim()] = p.slice(i + 1).trim(); });
};

function El(tag) {
  this.tagName = String(tag).toUpperCase(); this.attrs = {}; this.children = []; this.listeners = {};
  this.style = new Style(); this.className = ''; this.hidden = false; this.textContent = ''; this.parent = null; this.disabled = false;
  const el = this;
  this.classList = {
    add(c) { if (!this.contains(c)) el.className = (el.className ? el.className + ' ' : '') + c; },
    remove(c) { el.className = el.className.split(/\s+/).filter(x => x && x !== c).join(' '); },
    contains(c) { return el.className.split(/\s+/).indexOf(c) >= 0; },
    toggle(c, on) { if (on === undefined) on = !this.contains(c); if (on) this.add(c); else this.remove(c); return on; },
  };
}
El.prototype.setAttribute = function (k, v) { if (k === 'style') this.style.parse(v); else this.attrs[k] = String(v); };
El.prototype.getAttribute = function (k) {
  if (k === 'style') { const t = this.style.text(); return t ? t : null; }
  return k in this.attrs ? this.attrs[k] : null;
};
El.prototype.removeAttribute = function (k) { if (k === 'style') this.style.m = {}; else delete this.attrs[k]; };
El.prototype.hasAttribute = function (k) { return k in this.attrs; };
El.prototype.appendChild = function (c) { c.parent = this; this.children.push(c); return c; };
El.prototype.remove = function () { if (this.parent) this.parent.children = this.parent.children.filter(c => c !== this); this.parent = null; };
El.prototype.addEventListener = function (t, f) { (this.listeners[t] = this.listeners[t] || []).push(f); };
El.prototype.removeEventListener = function (t, f) { this.listeners[t] = (this.listeners[t] || []).filter(x => x !== f); };
El.prototype.fire = function (t, ev) { (this.listeners[t] || []).forEach(f => f(ev)); };
El.prototype.focus = function () { doc.activeElement = this; };
El.prototype.closest = function () { return null; };
El.prototype.querySelector = function (sel) {
  const cls = sel.charAt(0) === '.' ? sel.slice(1) : null;
  const walk = (n) => { for (const c of n.children) { if (cls && c.classList.contains(cls)) return c; const r = walk(c); if (r) return r; } return null; };
  return walk(this);
};
Object.defineProperty(El.prototype, 'innerHTML', { set() {}, get() { return ''; } });

const wt = new El('div');
wt.className = 'wt';
const root = new El('html'); // documentElement (html.pdh-raster-edit)
const blocks = input.dom; // Bausteine mit data-block, Kinder von .wt
blocks.forEach(k => { const b = new El(k === 'tree' ? 'aside' : 'div'); b.setAttribute('data-block', k); wt.appendChild(b); });
const toggles = input.toggles.map(k => { const b = new El('button'); b.setAttribute('data-ribbon-action', 'raster-toggle'); b.setAttribute('data-ribbon-arg', k); return b; });
const bootEl = { textContent: JSON.stringify(input.boot) };
const doc = {
  activeElement: null,
  documentElement: root,
  querySelector(sel) { return sel === '.wt' ? wt : null; },
  getElementById(id) { return id === 'pdh-raster' ? bootEl : null; },
  createElement(t) { return new El(t); },
  querySelectorAll(sel) { return sel.indexOf('raster-toggle') >= 0 ? toggles : []; },
};
const steps = [], posts = [], statuses = [];
let editOpts = null, reloads = 0;
// wie pdh-edit.js: begin/active/dirty/current/step/undo/commit/cancel/save (save beendet die Bearbeitung)
const pdhEdit = {
  begin(o) { editOpts = o; steps.length = 0; },
  active() { return !!editOpts; },
  dirty() { return steps.length > 0; },
  current() { return editOpts; },
  step(label, undo) { if (editOpts) steps.push({ label, undo }); },
  undo() { const s = steps.pop(); if (s) s.undo(); },
  commit() { steps.length = 0; },
  cancel() { while (steps.length) steps.pop().undo(); const o = editOpts; editOpts = null; if (o && o.discard) o.discard(); },
  save() { const o = editOpts; return Promise.resolve(o.save()).then(ok => { if (ok !== false) { editOpts = null; steps.length = 0; } return ok !== false; }); },
};
// Medienabfrage (max-width:1023px) zum Umschalten im Test
const mq = { matches: false, fns: [], addEventListener(t, f) { this.fns.push(f); }, fire() { this.fns.forEach(f => f({ matches: this.matches })); } };
const ctx = {
  document: doc, console, JSON, Promise, String, Math, parseInt, parseFloat,
  window: null, sessionStorage: { setItem() {} }, location: { reload() { reloads++; } },
  getComputedStyle() { return { paddingLeft: '0', paddingRight: '0', paddingTop: '0', columnGap: '0', rowGap: '0', gridTemplateRows: '100px', getPropertyValue() { return '6'; } }; },
  fetch(url, o) { posts.push({ url, body: JSON.parse(o.body) }); return Promise.resolve({ ok: true, status: 200, json() { return Promise.resolve({ success: true }); } }); },
};
ctx.window = ctx;
ctx.pdhEdit = pdhEdit;
ctx.confirm = () => true; // ohne document.body fragt ask() über window.confirm
ctx.matchMedia = () => mq;
ctx.setGlobalStatus = (k, m) => { statuses.push([k, m]); };
vm.createContext(ctx);
vm.runInContext(fs.readFileSync(script, 'utf8'), ctx);
const api = ctx.pdhRaster;
if (!api) throw new Error('pdhRaster fehlt');

function check(c, msg) { if (!c) throw new Error(msg); }
const out = { packed: input.cases.map(c => api._pack(c.list, c.first)) };

(async () => {
  const v = (k) => wt.style.getPropertyValue(k);
  const handle = (k) => wt.children.find(c => c.getAttribute('data-rh') === k);
  const editing = () => wt.classList.contains('wt-redit') && root.classList.contains('pdh-raster-edit');
  check(!wt.classList.contains('wt-raster'), 'vor der Bearbeitung kein Raster (Grundanordnung)');

  // Einstellseite: pdh-settings.js hält schon beim Laden eine Bearbeitung ohne Schritte offen.
  // Sie sperrt das Anordnen nicht und gilt nach dem Verwerfen wieder.
  const sett = { name: 'Einstellungen', discard() {} };
  pdhEdit.begin(sett);
  check(pdhEdit.active() === true && !pdhEdit.dirty(), 'Einstellseite: leere Bearbeitung erwartet');
  api.edit();
  check(editing(), 'Einstellseite: Anordnen startet nicht');
  check(editOpts !== sett, 'Anordnen muss eine eigene Bearbeitung haben');
  await api.cancel();
  check(!editing() && wt.className === 'wt' && editOpts === sett, 'Einstellseite: Bearbeitung nicht zurückgegeben');
  // ungespeicherte Schritte sperren dagegen
  pdhEdit.step('Eingabe geändert', () => {});
  api.edit();
  check(!editing(), 'mit ungespeicherten Schritten darf das Anordnen nicht starten');
  steps.length = 0; editOpts = null;

  // gleiche Anordnung wie die Vorgabe: zurücksetzen statt speichern (Band: raster-save, danach neu laden)
  api.edit();
  check(editing(), 'Anordnen für „ohne Änderung“');
  await api.save();
  check(posts.length === 1 && posts[0].body.reset === true && reloads === 1, 'ohne Änderung: reset erwartet ' + JSON.stringify(posts));
  check(!editing() && !handle('tree') && editOpts === null, 'nach dem Speichern: Anordnen beendet');

  // Firmenvorgabe gleich der Grundanordnung (ohne Firmenvorgabe): nichts senden, Hinweis
  statuses.length = 0;
  const fr = await api.firm();
  check(fr === false && posts.length === 1 && statuses.length === 1, 'Firmenvorgabe = Grundanordnung: ' + JSON.stringify(posts));

  api.edit();
  check(wt.classList.contains('wt-raster') && editing(), 'Bearbeitung: Klassen fehlen');
  check(handle('tree') && handle('detail') && handle('kennzahlen') && handle('schnellstart'), 'Griffe fehlen');
  check(wt.children.filter(c => c.getAttribute('data-block')).every(c => c.hasAttribute('inert')), 'Inhalt nicht gesperrt');
  check(v('--rb-tree-c') === '1 / span 3', 'Baum Grundlage: ' + v('--rb-tree-c'));
  check(handle('kennzahlen').hidden === true && !wt.classList.contains('wt-rextra'), 'Kennzahlen sollten ausgeblendet sein');
  // Tastatur: Umschalt+Pfeil rechts macht den Baum breiter – der Inhalt weicht
  handle('tree').fire('keydown', { key: 'ArrowRight', shiftKey: true, preventDefault() {} });
  check(v('--rb-tree-c') === '1 / span 4', 'Breite per Tastatur: ' + v('--rb-tree-c'));
  check(steps.length === 1, 'ein Schritt erwartet');
  pdhEdit.undo();
  check(v('--rb-tree-c') === '1 / span 3', 'Rückgängig: ' + v('--rb-tree-c'));
  // Inhalt lässt sich nicht ausblenden
  handle('detail').fire('keydown', { key: 'Delete', preventDefault() {} });
  check(!wt.classList.contains('wt-rno-detail') && steps.length === 0, 'Inhalt ausgeblendet');
  // Kennzahlen einblenden (Handy: untereinander, wt-rextra) und per Entf wieder ausblenden
  api.toggle('kennzahlen');
  check(!wt.classList.contains('wt-rno-kennzahlen') && v('--rb-kennzahlen-c') !== '' && wt.classList.contains('wt-rextra'), 'Kennzahlen nicht eingeblendet');
  check(toggles[1].classList.contains('on'), 'Menüeintrag nicht als gewählt markiert');
  handle('kennzahlen').fire('keydown', { key: 'Delete', preventDefault() {} });
  check(wt.classList.contains('wt-rno-kennzahlen') && steps.length === 2 && !wt.classList.contains('wt-rextra'), 'Kennzahlen nicht ausgeblendet');
  // Schnellstart einblenden
  api.toggle('schnellstart');
  check(!wt.classList.contains('wt-rno-schnellstart') && toggles[2].classList.contains('on') && wt.classList.contains('wt-rextra'), 'Schnellstart nicht eingeblendet');
  // Verwerfen: alle Schritte zurück, Griffe weg, Klassen wie vorher
  const before = 'wt wt-raster';
  await api.cancel();
  check(!editing() && !handle('tree') && wt.children.every(c => !c.hasAttribute('inert')) && editOpts === null, 'Verwerfen: ' + wt.className);
  check(wt.className.indexOf(before) === 0 && !wt.classList.contains('wt-redit') && wt.classList.contains('wt-rno-schnellstart'), 'Verwerfen: Klassen ' + wt.className);

  // noch einmal: Baum ausblenden, Schnellstart ein, speichern – die Anordnung geht an den Server
  api.edit();
  api.toggle('schnellstart');
  handle('tree').fire('keydown', { key: 'Delete', preventDefault() {} });
  check(wt.classList.contains('wt-rno-tree'), 'Baum nicht ausgeblendet');
  const ok = await api.save();
  check(ok === true && posts.length === 2 && posts[1].url === input.boot.saveURL && reloads === 2, 'Speichern: ' + JSON.stringify(posts));
  check(Array.isArray(posts[1].body.blocks) && posts[1].body.blocks.find(b => b.key === 'tree').hidden === true, 'Baum ausgeblendet gespeichert');
  check(posts[1].body.blocks.find(b => b.key === 'schnellstart').hidden === false, 'Schnellstart eingeblendet gespeichert');
  check(!editing() && wt.classList.contains('wt-rno-tree') && wt.classList.contains('wt-rextra'), 'gespeicherte Anordnung bleibt stehen: ' + wt.className);

  // Fenster wird beim Anordnen schmaler als 1024 px: Anordnen endet, Schritte verworfen, Hinweis
  const saved = wt.className;
  api.edit();
  check(editing(), 'Anordnen vor dem Verkleinern');
  handle('detail').fire('keydown', { key: 'ArrowDown', shiftKey: true, preventDefault() {} });
  check(steps.length === 1, 'Schritt vor dem Verkleinern');
  statuses.length = 0;
  mq.matches = true; mq.fire();
  check(!editing() && wt.className === saved && steps.length === 0 && editOpts === null && !handle('detail'), 'schmaler: Anordnen nicht beendet ' + wt.className);
  check(statuses.length === 1 && statuses[0][0] === 'warn' && /1024/.test(statuses[0][1]), 'schmaler: Hinweis ' + JSON.stringify(statuses));
  api.edit();
  check(!editing(), 'schmaler: Anordnen darf nicht starten');
  mq.matches = false;
  out.ok = true;
  console.log(JSON.stringify(out));
})().catch(e => { console.error(e.stack || e); process.exit(1); });
