// Reine Hilfsfunktionen des Terminal-Assistenten (TestTerminalWizardPureFunctions).
// Aufruf: node terminal_wizard_pure.js <terminal-wizard.js>
// Mit drittem Argument „reportSteps“ nur die Schritte des Meldens (TestTerminalWizardReportSteps).
'use strict';
const assert = require('assert');
const path = require('path');
const TW = require(path.resolve(process.argv[2]));
const fails = [];
const eq = (what, got, want) => { try { assert.deepStrictEqual(got, want); } catch (e) { fails.push(what + ': ' + JSON.stringify(got) + ' – erwartet: ' + JSON.stringify(want)); } };

// ---- Schritte des Meldens: TW.reportSteps(s, env) ----
{
  const texts = [{ id: 't1', label: 'Lager klemmt', kind: 'mechanical' }, { id: 't2', label: 'Sonstiges', kind: '' }];
  const st = (o) => Object.assign({ infra: 'a', plant: {}, textId: '' }, o);
  const multi = { pick: '', camera: false };
  eq('reportSteps ist eine Funktion', typeof TW.reportSteps, 'function');
  if (typeof TW.reportSteps === 'function') {
    eq('ohne Texte', TW.reportSteps(st({ plant: { a: { can: true, texts: [] } } }), multi), ['wo', 'text', 'art', 'zustand', 'pruefen']);
    eq('Anlage noch nicht geladen', TW.reportSteps(st({ infra: '' }), multi), ['wo', 'text', 'art', 'zustand', 'pruefen']);
    eq('Texte, noch keiner gewählt', TW.reportSteps(st({ plant: { a: { texts } } }), multi), ['wo', 'was', 'text', 'art', 'zustand', 'pruefen']);
    eq('Text mit Art „mechanical“: ohne art', TW.reportSteps(st({ plant: { a: { texts } }, textId: 't1' }), multi), ['wo', 'was', 'text', 'zustand', 'pruefen']);
    eq('Text ohne Art: mit art', TW.reportSteps(st({ plant: { a: { texts } }, textId: 't2' }), multi), ['wo', 'was', 'text', 'art', 'zustand', 'pruefen']);
    eq('Text einer anderen Anlage gilt nicht', TW.reportSteps(st({ plant: { a: { texts }, b: { texts: [] } }, infra: 'b', textId: 't1' }), multi), ['wo', 'text', 'art', 'zustand', 'pruefen']);
    eq('einzelne Anlage: ohne wo', TW.reportSteps(st({ plant: { a: { texts: [] } } }), { pick: 'a', camera: false }), ['text', 'art', 'zustand', 'pruefen']);
    eq('mit Kamera: foto vor pruefen', TW.reportSteps(st({ plant: { a: { texts } }, textId: 't1' }), { pick: '', camera: true }), ['wo', 'was', 'text', 'zustand', 'foto', 'pruefen']);
    eq('einzelne Anlage mit Kamera', TW.reportSteps(st({ plant: { a: { texts: [] } } }), { pick: 'a', camera: true }), ['text', 'art', 'zustand', 'foto', 'pruefen']);
  }
}
if (process.argv[3] === 'reportSteps') {
  if (fails.length) { console.error(fails.join('\n')); process.exit(1); }
  console.log('ok');
  process.exit(0);
}

// wie viele Tasten passen
eq('pageSize 768x270', TW.pageSize(768, 270, 220, 72, 12), { cols: 3, rows: 3, size: 9 });
eq('pageSize zu klein', TW.pageSize(100, 50, 220, 72, 12), { cols: 1, rows: 1, size: 1 });
eq('pageSize ohne Werte', TW.pageSize(undefined, undefined, 220, 72, 12), { cols: 1, rows: 1, size: 1 });

// blättern
const items = Array.from({ length: 14 }, (_, i) => 'a' + i);
eq('page 2', TW.page(items, 9, 1).items.length, 5);
eq('page 2 pages', TW.page(items, 9, 1).pages, 2);
eq('page n=7 begrenzt', TW.page(items, 9, 7).n, 1);
eq('page n<0', TW.page(items, 9, -3).n, 0);
eq('page leer', TW.page([], 9, 0), { items: [], n: 0, pages: 1 });

// Ebenen des Baums: Wurzel › Halle › Linie
const data = { root: 'r', rootName: 'Wurzel', nodes: [
  { id: 'r', name: 'Wurzel', parent: '' }, { id: 'h', name: 'Halle', parent: 'r' }, { id: 'l', name: 'Linie', parent: 'h' }, { id: 'x', name: 'Presse', parent: 'r' }] };
const top = TW.level(data, 'r');
eq('Wurzel here', top.here, { id: 'r', name: 'Wurzel' });
eq('Wurzel crumbs', top.crumbs, []);
eq('Wurzel items', top.items, [{ id: 'h', name: 'Halle', kids: true }, { id: 'x', name: 'Presse', kids: false }]);
const hall = TW.level(data, 'h');
eq('Halle crumbs', hall.crumbs, [{ id: 'r', name: 'Wurzel' }]);
eq('Halle items', hall.items, [{ id: 'l', name: 'Linie', kids: false }]);
eq('Linie crumbs', TW.level(data, 'l').crumbs, [{ id: 'r', name: 'Wurzel' }, { id: 'h', name: 'Halle' }]);
eq('unbekannter Knoten', TW.level(data, 'nix').here.id, 'r');

// Antworten
eq('offline', TW.reply(0, false).offline, true);
const r422 = TW.reply(422, true, { step: 'wo', error: 'x' });
eq('422 step', [r422.ok, r422.step, r422.text], [false, 'wo', 'x']);
eq('403 HTML', TW.reply(403, false, '<html>').text, 'Keine Berechtigung');
eq('404', TW.reply(404, false).text, 'Diese Funktion ist am Terminal gerade ausgeschaltet.');
eq('502', TW.reply(502, false, 'x').text, 'Das hat nicht geklappt – bitte nochmal versuchen.');
const ok = TW.reply(200, true, { ok: true, again: true, unclear: true, message: 'Danke' });
eq('ok', [ok.ok, ok.again, ok.unclear, ok.text], [true, true, true, 'Danke']);
eq('busy', TW.reply(409, true, { busy: true, step: 'pruefen', error: 'Wird noch gespeichert' }).busy, true);
eq('reload', TW.reply(409, true, { reload: true, error: 'a' }).reload, true);

// Leerlauf
eq('warnAt 120', TW.warnAt(120), 100);
eq('warnAt 30', TW.warnAt(30), 15);
eq('warnAt 40', TW.warnAt(40), 20);
eq('warnAt 0', TW.warnAt(0), 0);

// Einmal-Kennung
const o1 = TW.newOnce(require('crypto').webcrypto), o2 = TW.newOnce(require('crypto').webcrypto);
eq('once Form', /^[0-9a-f]{32}$/.test(o1) && /^[0-9a-f]{32}$/.test(o2), true);
eq('once verschieden', o1 !== o2, true);
eq('once ohne crypto', /^[0-9a-f]{32}$/.test(TW.newOnce(null)), true);

if (fails.length) { console.error(fails.join('\n')); process.exit(1); }
console.log('ok');
