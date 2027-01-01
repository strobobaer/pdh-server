// Vorgangs-Assistent (TestTerminalWizardVorgScript): reine Teile von TW.defs.vorgaenge / wartung.
// Aufruf: node terminal_wizard_vorg.js <terminal-wizard.js>
'use strict';
const assert = require('assert');
const path = require('path');
const TW = require(path.resolve(process.argv[2]));
const fails = [];
const eq = (what, got, want) => { try { assert.deepStrictEqual(got, want); } catch (e) { fails.push(what + ': ' + JSON.stringify(got) + ' – erwartet: ' + JSON.stringify(want)); } };

const it = (o) => Object.assign({ sel: 'fault:f1', type: 'fault', id: 'f1', title: 'Pumpe', path: 'A', group: 'open', status: 'Offen', people: [], mine: false, canAct: true, canDone: true }, o);
const vorg = {
  kinds: [{ type: 'fault', label: 'Störung', plural: 'Störungen' }, { type: 'ticket', label: 'Ticket', plural: 'Tickets' }, { type: 'task', label: 'Aufgabe', plural: 'Aufgaben' }],
  items: [it({}), it({ sel: 'ticket:t1', type: 'ticket', id: 't1', mine: true }), it({ sel: 'task:a1', type: 'task', id: 'a1', group: 'work' })],
  people: [{ id: 'p1', name: 'Anna' }], readOnly: false,
};
eq('Reiter: Meine zuerst', TW.vorgTabs(vorg).map(t => t.id), ['mine', 'fault', 'ticket', 'task']);
eq('Reiter ohne eigene', TW.vorgTabs(Object.assign({}, vorg, { items: [it({})] })).map(t => t.id), ['fault', 'ticket', 'task']);
eq('eine Art: kein Reiter', TW.vorgTabs({ kinds: [vorg.kinds[0]], items: [it({})] }), []);
eq('Liste Meine', TW.vorgItems(vorg, 'mine').map(x => x.sel), ['ticket:t1']);
eq('Liste Art', TW.vorgItems(vorg, 'task').map(x => x.sel), ['task:a1']);
eq('eine Art: alle', TW.vorgItems({ kinds: [vorg.kinds[0]], items: vorg.items }, 'x').length, 3);
eq('finden', TW.vorgFind(vorg, 'task:a1').id, 'a1');
eq('nicht gefunden', TW.vorgFind(vorg, 'task:zz'), null);
eq('Aktionen offen', TW.vorgActs(it({}), vorg).map(a => a.id + (a.on ? '+' : '-')), ['start+', 'ergaenzen+']);
eq('Aktionen wartend: kein Fertig melden', TW.vorgActs(it({ group: 'wait' }), vorg).map(a => a.id), ['start', 'ergaenzen']);
eq('Aktionen in Arbeit', TW.vorgActs(it({ group: 'work' }), vorg).map(a => a.id), ['warten', 'beenden', 'ergaenzen']);
eq('Checkliste: Unterbrechen statt Warten', TW.vorgActs(it({ group: 'work', check: true }), vorg).map(a => a.id + '/' + (a.label || '')), ['unterbrechen/', 'beenden/Checkliste', 'ergaenzen/']);
eq('wartend: Weiter arbeiten', TW.vorgActs(it({ group: 'wait' }), vorg)[0].label, 'Weiter arbeiten');
eq('nur Ansicht: alles aus', TW.vorgActs(it({}), Object.assign({}, vorg, { readOnly: true })).map(a => a.on), [false, false]);
eq('ohne Recht: aus', TW.vorgActs(it({ group: 'work', canAct: false, canDone: false }), vorg).map(a => a.on), [false, false, false]);

for (const fn of ['vorgaenge', 'wartung']) {
  const d = TW.defs[fn];
  eq(fn + ' angemeldet', !!d, true);
  eq(fn + ' ohne Leseroute', d.read, false);
  const env = (card) => ({ card, pick: '' });
  eq('Schritte Warten', d.steps({ act: 'warten' }, env(false)), ['vorgang', 'aktion', 'wieder']);
  eq('Schritte Starten (immer Person)', d.steps({ act: 'start' }, env(true)), ['vorgang', 'aktion', 'personen']);
  eq('Schritte Fertig ohne Karte', d.steps({ act: 'beenden' }, env(false)), ['vorgang', 'aktion', 'personen']);
  eq('Schritte Fertig mit Karte', d.steps({ act: 'beenden' }, env(true)), ['vorgang', 'aktion']);
  eq('Schritte Unterbrechen', [d.steps({ act: 'unterbrechen' }, env(false)), d.steps({ act: 'unterbrechen' }, env(true))], [['vorgang', 'aktion', 'personen'], ['vorgang', 'aktion']]);
  eq('Senden Unterbrechen', [d.submit({ act: 'unterbrechen', sel: 'maintenance:m1', who: 'p1', person: '' }).url, d.submit({ act: 'unterbrechen', sel: 'maintenance:m1', who: 'p1', person: '' }).fields], ['/terminal/vorgaenge/unterbrechen', [['type', 'maintenance'], ['id', 'm1'], ['who', 'p1']]]);
  eq('Schritte Ergänzen ohne Karte', d.steps({ act: 'ergaenzen' }, env(false)), ['vorgang', 'aktion', 'text', 'personen']);
  eq('Schritte Ergänzen mit Karte', d.steps({ act: 'ergaenzen' }, env(true)), ['vorgang', 'aktion', 'text']);
  eq('Schritte ohne Wahl', d.steps({ act: '' }, env(false)), ['vorgang', 'aktion']);
  eq('Prüfung Vorgang fehlt', d.check.vorgang({ sel: 'x:y' }, { vorg }) !== '', true);
  eq('Prüfung Vorgang da', d.check.vorgang({ sel: 'fault:f1' }, { vorg }), '');
  eq('Prüfung Aktion fehlt', d.check.aktion({ act: '' }) !== '', true);
  eq('Prüfung Text leer', d.check.text({ text: '  ' }) !== '', true);
  eq('Prüfung Start ohne Person', d.check.personen({ act: 'start', ppl: [] }) !== '', true);
  eq('Prüfung Start mit Person', d.check.personen({ act: 'start', ppl: ['p1'] }), '');
  eq('Prüfung Ergänzen ohne Person', d.check.personen({ act: 'ergaenzen' }) !== '', true);
  eq('Abschlusstaste', [d.finish({ act: 'start' }), d.finish({ act: 'warten' }), d.finish({ act: 'beenden' }), d.finish({ act: 'ergaenzen' })], ['Starten', 'Wartet', 'Fertig melden', 'Ergänzen']);
  const sub = d.submit({ act: 'start', sel: 'fault:f1', ppl: ['p1', 'p2'], person: '' });
  eq('Senden Start', [sub.url, sub.fields], ['/terminal/vorgaenge/start', [['type', 'fault'], ['id', 'f1'], ['people', 'p1'], ['people', 'p2']]]);
  eq('Senden Warten', d.submit({ act: 'warten', sel: 'task:a1' }).fields, [['type', 'task'], ['id', 'a1'], ['wait', '1w']]);
  eq('Senden Ergänzen ohne Karte', d.submit({ act: 'ergaenzen', sel: 'ticket:t1', text: ' Teil bestellt ', who: 'p1', person: '' }).fields, [['type', 'ticket'], ['id', 't1'], ['who', 'p1'], ['text', 'Teil bestellt']]);
  eq('Senden Fertig mit Karte: ohne who', d.submit({ act: 'beenden', sel: 'fault:f1', who: 'p1', person: 'Anna' }).fields, [['type', 'fault'], ['id', 'f1']]);
  eq('Kennung wechselt mit Aktion und Vorgang', d.submit({ act: 'warten', sel: 'a:1' }).sig !== d.submit({ act: 'warten', sel: 'a:2' }).sig, true);
  // Antwort „Fertig melden“: Token führt in den Abschluss-Assistenten, kein „Danke“
  const calls = [];
  const u = { data: { home: '/terminal/info' }, hold: (x) => calls.push(['hold', x]), hasComplete: () => true, complete: (...a) => calls.push(a), go: (x) => calls.push(['go', x]), note: (x) => calls.push(['note', x]) };
  eq('Token wird übernommen', d.after({ raw: { ok: true, token: 'T', who: 'W', type: 'fault', id: 'f1', pre: ['x'] } }, u, {}), true);
  eq('Leerlauf angehalten', calls[0], ['hold', true]);
  const c = calls[1];
  eq('Abschluss-Assistent gerufen', [c[0], c[1], c[3].token, c[3].who, c[3].pre], ['fault', 'f1', 'T', 'W', ['x']]);
  c[3].onCancel();
  eq('Abbrechen löst den Leerlauf', calls[2], ['hold', false]);
  c[2]();
  eq('danach zur Startseite', [calls[3], calls[4]], [['hold', false], ['go', '/terminal/info']]);
  const st = { vAt: 5, pplSet: true, ppl: ['p1'], who: 'p1' };
  d.onReload(st);
  eq('Neuladen: Liste veraltet', st.vAt, 0);
  d.onPerson(st);
  eq('Kartenwechsel: Vorwahl weg', [st.pplSet, st.ppl, st.who], [false, [], '']);
  eq('Adressen je Aktion', ['start', 'warten', 'beenden', 'ergaenzen'].map(a => d.submit({ act: a, sel: 'fault:f1' }).url), ['/terminal/vorgaenge/start', '/terminal/vorgaenge/warten', '/terminal/vorgaenge/beenden', '/terminal/vorgaenge/ergaenzen']);
  eq('ohne Token: Standardweg', d.after({ raw: { ok: true } }, u, {}), false);
  eq('ohne Abschluss-Assistent: Hinweis statt Danke', d.after({ raw: { token: 'T' } }, Object.assign({}, u, { hasComplete: () => false }), {}), true);
}
if (fails.length) { console.error(fails.join('\n')); process.exit(1); }
console.log('ok');
