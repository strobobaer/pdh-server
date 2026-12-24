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
// ---- Foto-Schritt: TW.photoStep(hasApi, camera, ua), TW.uaOf(navigator) ----
{
  eq('photoStep ist eine Funktion', typeof TW.photoStep, 'function');
  eq('uaOf ist eine Funktion', typeof TW.uaOf, 'function');
  if (typeof TW.photoStep === 'function' && typeof TW.uaOf === 'function') {
    const U = {
      android: 'Mozilla/5.0 (Linux; Android 14; SM-S911B) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Mobile Safari/537.36',
      tablet: 'Mozilla/5.0 (Linux; Android 13; SM-X700) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36',
      iphone: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1',
      ipad: 'Mozilla/5.0 (iPad; CPU OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1',
      ipados: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15',
      linux: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36',
      windows: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36',
    };
    const ua = (agent, o) => Object.assign({ agent, mobile: false, touch: 0 }, o);
    const rows = [
      // [Name, Schnittstelle da, Kamera gemeldet, ua, erwartet]
      ['Kamera gemeldet (Linux-Kiosk)', true, true, ua(U.linux), true],
      ['Kamera gemeldet, keine Angaben zum Gerät', true, true, undefined, true],
      ['Schnittstelle meldet keine Kamera, Handy', true, false, ua(U.android, { mobile: true }), false],
      ['Schnittstelle meldet keine Kamera, iPhone', true, false, ua(U.iphone), false],
      ['keine Schnittstelle, Android-Handy (mobile)', false, false, ua(U.android, { mobile: true }), true],
      ['keine Schnittstelle, Android-Handy nur am User-Agent', false, false, ua(U.android), true],
      ['keine Schnittstelle, Android-Tablet (mobile false, ohne „Mobile“)', false, false, ua(U.tablet), true],
      ['keine Schnittstelle, iPhone', false, false, ua(U.iphone), true],
      ['keine Schnittstelle, iPad', false, false, ua(U.ipad), true],
      ['keine Schnittstelle, iPadOS als Mac mit Berührung', false, false, ua(U.ipados, { touch: 5 }), true],
      ['keine Schnittstelle, Mac ohne Berührung', false, false, ua(U.ipados), false],
      ['keine Schnittstelle, Mac mit einem Berührungspunkt', false, false, ua(U.ipados, { touch: 1 }), false],
      ['keine Schnittstelle, Linux/X11 (fest montiertes Terminal)', false, false, ua(U.linux), false],
      ['keine Schnittstelle, Linux mit Touch-Bildschirm', false, false, ua(U.linux, { touch: 10 }), false],
      ['keine Schnittstelle, Windows-Kiosk', false, false, ua(U.windows), false],
      ['keine Schnittstelle, keine Angaben', false, false, undefined, false],
      ['keine Schnittstelle, „Kamera gemeldet“ gilt nicht', false, true, ua(U.linux), false],
    ];
    rows.forEach(r => eq('photoStep: ' + r[0], TW.photoStep(r[1], r[2], r[3]), r[4]));
    eq('uaOf: alles da', TW.uaOf({ userAgentData: { mobile: true }, userAgent: 'x', maxTouchPoints: 5 }), { mobile: true, agent: 'x', touch: 5 });
    eq('uaOf: ohne userAgentData', TW.uaOf({ userAgent: 'y' }), { mobile: false, agent: 'y', touch: 0 });
    eq('uaOf: nur mobile === true zählt', TW.uaOf({ userAgentData: { mobile: 'ja' }, userAgent: '' }).mobile, false);
    eq('uaOf: ohne Navigator', TW.uaOf(undefined), { mobile: false, agent: '', touch: 0 });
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
eq('413 ohne JSON (Proxy)', TW.reply(413, false, '<html>').text, 'Die Fotos sind zu groß – bitte weniger oder kleinere Fotos senden.');
eq('413 mit JSON ohne Text', TW.reply(413, true, { step: 'foto' }).text, 'Die Fotos sind zu groß – bitte weniger oder kleinere Fotos senden.');
eq('413 mit Text vom Server', TW.reply(413, true, { step: 'foto', error: 'Eigener Text' }).text, 'Eigener Text');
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

// Nachtragen (Aufgabe 7): die Dauern, die nicht über den Beginn hinausreichen
const DUR = [{ value: '5', label: '5 min' }, { value: '10', label: '10 min' }, { value: '15', label: '15 min' }, { value: '30', label: '30 min' }, { value: '120', label: '2 h' }];
const vals = l => l.map(c => c.value);
eq('durFor ist eine Funktion', typeof TW.durFor, 'function');
if (typeof TW.durFor === 'function') {
  eq('durFor ago 15', vals(TW.durFor(DUR, '15')), ['5', '10', '15']);
  eq('durFor ago 30 (Zahl)', vals(TW.durFor(DUR, 30)), ['5', '10', '15', '30']);
  eq('durFor ago 240', vals(TW.durFor(DUR, '240')), ['5', '10', '15', '30', '120']);
  eq('durFor ago 5', vals(TW.durFor(DUR, '5')), ['5']);
  eq('durFor ohne Liste', TW.durFor(null, '15'), []);
  eq('durFor unbekannter Beginn: nichts', TW.durFor(DUR, ''), []);
}
// Schritte des Rüstens: nur mit „Nachtragen“ kommen die Schritte des Nachtragens dazu
eq('setupSteps ohne Nachtragen', TW.setupSteps({}, { pick: 'a' }), ['taste']);
eq('setupSteps mit Baum', TW.setupSteps({}, { pick: '' }), ['wo', 'taste']);
eq('setupSteps Nachtragen', TW.setupSteps({ rMode: 'add' }, { pick: 'a' }), ['taste', 'nachtaste', 'beginn', 'dauer', 'pruefen']);
eq('setupSteps Nachtragen mit Baum', TW.setupSteps({ rMode: 'add' }, { pick: '' }), ['wo', 'taste', 'nachtaste', 'beginn', 'dauer', 'pruefen']);

// ---- Formular: Schritte, Anzeige in „Prüfen“, fehlende Pflichtfelder ----
{
  const f = (key, type, o) => Object.assign({ key, type, label: key.toUpperCase(), required: false, hidden: false }, o);
  const fields = [f('name', 'in.text', { required: true }), f('grund', 'in.text', { required: true, hidden: true }),
    f('sig', 'in.sign', { required: true }), f('ok', 'in.choice', { required: true, options: [{ id: 'Ja', label: 'Ja' }] }), f('foto', 'in.photo', { required: true, photos: [] })];
  eq('formSteps ohne Auswahl', TW.formSteps({}), ['formular']);
  eq('formSteps mit Vorlage', TW.formSteps({ tpl: {} }), ['formular', 'bezug']);
  eq('formSteps: versteckte fehlen, Unterschrift nach „Prüfen“', TW.formSteps({ draft: { fields } }), ['formular', 'f:name', 'f:ok', 'f:foto', 'pruefen', 's:sig']);
  eq('formDraftSub kurz', TW.formDraftSub({ when: '24.12.2026 06:03', ref: 'PDHAnlage060322087736' }), 'Entwurf 24.12. 06:03 · PDHAnlage06032208…');
  eq('formShow Datum', TW.formShow(f('d', 'in.date'), '2026-12-24'), '24.12.2026');
  eq('formShow Zahl mit Einheit', TW.formShow(f('n', 'in.number', { unit: 'kg' }), '12,5'), '12,5 kg');
  eq('formShow Auswahl', TW.formShow(fields[3], 'Ja'), 'Ja');
  eq('formShow Haken aus', TW.formShow(f('c', 'in.check'), ''), 'Nein');
  eq('formMissing', TW.formMissing(fields, (k) => ({ name: 'Anna' }[k] || '')), ['OK', 'FOTO']);
}

if (fails.length) { console.error(fails.join('\n')); process.exit(1); }
console.log('ok');
