// Zeiterfassung, HMI und Schichtplan im Assistenten (TestTerminalWizardZeitScript): reine Teile von TW.defs.zeit/hmi/schichtplan.
// Aufruf: node terminal_wizard_zeit.js <terminal-wizard.js>
'use strict';
const assert = require('assert');
const path = require('path');
const TW = require(path.resolve(process.argv[2]));
const fails = [];
const eq = (what, got, want) => { try { assert.deepStrictEqual(got, want); } catch (e) { fails.push(what + ': ' + JSON.stringify(got) + ' – erwartet: ' + JSON.stringify(want)); } };

const people = [{ id: 'p1', name: 'Anna' }, { id: 'p2', name: 'Ben' }];
const ext = (o) => Object.assign({ canAct: true, needCard: false, people, items: [{ sel: 'fault:f1', label: 'Störung', title: 'Pumpe', path: 'A' }], activities: [], can: {} }, o || {});
const env = (card, e) => ({ card, pick: '', data: { ext: e || ext(), nodes: [], root: 'r' } });
const z = TW.defs.zeit;
eq('zeit angemeldet, ohne Leseroute', [!!z, z.read], [true, false]);
eq('ohne Karte: Person zuerst', z.steps({}, env(false)), ['wer', 'was']);
eq('mit Karte: gleich Buchung', z.steps({}, env(true)), ['was']);
eq('nur_karte ohne Karte', z.steps({}, env(false, ext({ needCard: true }))), ['karte']);
eq('ohne Gerät', z.steps({}, env(false, ext({ canAct: false }))), ['karte']);
eq('Status', z.steps({ status: true }, env(false)), ['status']);
eq('Nachfrage zuerst', z.steps({ act: 'weiter' }, env(true)), ['weiter']);
eq('Arbeit ohne Karte: Mitarbeit', z.steps({ act: 'start', ziel: 'vorgang' }, env(false)), ['wer', 'was', 'mitarbeit', 'woran', 'vorgang', 'pruefen']);
eq('Arbeit mit Karte', z.steps({ act: 'start', ziel: 'vorgang' }, env(true)), ['was', 'woran', 'vorgang', 'pruefen']);
eq('Anlage ohne Katalog', z.steps({ act: 'start', ziel: 'plant' }, env(true)), ['was', 'woran', 'anlage', 'notiz', 'pruefen']);
const cat = ext({ activities: [{ label: 'Alle', items: [{ id: 'a1', name: 'Reparatur' }] }] });
eq('Anlage mit Katalog', z.steps({ act: 'start', ziel: 'plant' }, env(true, cat)), ['was', 'woran', 'anlage', 'taetigkeit', 'notiz', 'pruefen']);
eq('Vorgang ohne Tätigkeit', z.steps({ act: 'start', ziel: 'vorgang' }, env(true, cat)).indexOf('taetigkeit'), -1);
eq('IT-Gerät', z.steps({ act: 'start', ziel: 'it_asset' }, env(true)), ['was', 'woran', 'asset', 'notiz', 'pruefen']);
eq('Sonstiges', z.steps({ act: 'start', ziel: 'other' }, env(true)), ['was', 'woran', 'freitext', 'pruefen']);
eq('Beenden mit Karte', z.steps({ act: 'stop' }, env(true)), ['was', 'pruefen']);
eq('Beenden ohne Karte mehrere', z.steps({ act: 'stop' }, env(false)), ['wer', 'was', 'mitarbeit', 'pruefen']);
eq('eine Person: keine Mitarbeit', z.steps({ act: 'start', ziel: 'other' }, env(false, ext({ people: [people[0]] }))).indexOf('mitarbeit'), -1);

const e1 = env(false);
eq('Buchen ohne Karte', z.submit({ act: 'gehen', wer: 'p1' }, e1.data).fields, [['kind', 'gehen'], ['who', 'p1']]);
eq('Buchen mit Karte: ohne who', z.submit({ act: 'kommen', wer: 'p1', person: 'Anna' }, e1.data).fields, [['kind', 'kommen']]);
eq('Buchen Adresse', z.submit({ act: 'pause_ende', wer: 'p1' }, e1.data).url, '/terminal/zeit/buchen');
eq('Beenden mehrere', z.submit({ act: 'stop', mit: ['p1', 'p2'] }, e1.data).fields, [['who', 'p1'], ['who', 'p2']]);
eq('Beenden Adresse', z.submit({ act: 'stop', mit: ['p1'] }, e1.data).url, '/terminal/zeit/arbeit/stop');
const st = z.submit({ act: 'start', ziel: 'vorgang', sel: 'fault:f1', mit: ['p1', 'p2'] }, e1.data);
eq('Start Vorgang', [st.url, st.fields], ['/terminal/zeit/arbeit/start', [['sel', 'fault:f1'], ['who', 'p1'], ['who', 'p2']]]);
eq('Start Anlage mit Notiz und Tätigkeit', z.submit({ act: 'start', ziel: 'plant', plantId: 'pl', text: ' Test ', activity: 'a1', person: 'Anna' }, e1.data).fields, [['type', 'plant'], ['id', 'pl'], ['text', 'Test'], ['activity_id', 'a1']]);
eq('Start Sonstiges', z.submit({ act: 'start', ziel: 'other', text: 'Aufräumen', mit: ['p1'] }, e1.data).fields, [['type', 'other'], ['id', ''], ['who', 'p1'], ['text', 'Aufräumen']]);
eq('Start IT-Gerät', z.submit({ act: 'start', ziel: 'it_asset', assetId: 'as', person: 'Anna' }, e1.data).fields, [['type', 'it_asset'], ['id', 'as']]);
eq('Kennung wechselt mit Buchung', z.submit({ act: 'gehen', wer: 'p1' }, e1.data).sig !== z.submit({ act: 'kommen', wer: 'p1' }, e1.data).sig, true);
eq('Antwort Übernehmen', z.submit({ act: 'weiter', wJti: 'j', wAnswer: 'uebernehmen', wSel: 'fault:f1', wWho: 'p2' }, e1.data).fields, [['jti', 'j'], ['antwort', 'uebernehmen'], ['sel', 'fault:f1'], ['who', 'p2']]);
eq('Antwort Niemand', z.submit({ act: 'weiter', wJti: 'j', wAnswer: 'niemand' }, e1.data).fields, [['jti', 'j'], ['antwort', 'niemand']]);
eq('Antwort Adresse', z.submit({ act: 'weiter', wJti: 'j', wAnswer: 'niemand' }, e1.data).url, '/terminal/zeit/weiter');
eq('Prüfung Person', [z.check.wer({}, e1.data) !== '', z.check.wer({ wer: 'p1' }, { ext: ext({ personId: 'p1' }) })], [true, '']);
eq('Prüfung Sonstiges leer', z.check.freitext({ text: ' ' }) !== '', true);
eq('Prüfung Mitarbeit leer', z.check.mitarbeit({ mit: [] }) !== '', true);
eq('Abschlusstasten', [z.finish({ act: 'start' }), z.finish({ act: 'stop' }), z.finish({ act: 'gehen' })], ['Starten', 'Beenden', 'Buchen']);
eq('Anfang mit offener Nachfrage', z.begin({}, env(true, ext({ ask: { jti: 'j' } }))), 'weiter');
eq('Anfang ohne Nachfrage', z.begin({}, env(true)), '');
eq('Anfang: übersprungene Nachfrage', z.begin({ askSkip: true }, env(true, ext({ ask: { jti: 'j' } }))), '');
eq('Kürzen der Namen', TW.zeitCut(['a', 'b', 'c'], 2), 'a, b … und 1 weitere');

// Nachfrage nach Gehen: JSON-Antwort mit offener Nachfrage führt in den Schritt „weiter“
const calls = [];
const u = { data: { ext: {} }, s: {}, note: (t) => calls.push(['note', t]), redraw: () => calls.push(['redraw']), finish: (r) => calls.push(['finish', r.text]),
  fetchJSON: () => Promise.resolve({ status: 200, json: ext({ ask: { items: [{ sel: 'fault:f1' }], jti: 'j' } }) }) };
const s2 = { act: 'gehen', wer: 'p1' };
eq('Nach Gehen: eigener Weg', z.after({ text: 'Gehen gebucht.' }, u, s2), true);
eq('Nach Kommen: Standardweg', z.after({ text: 'x' }, u, { act: 'kommen' }), false);

// HMI
const h = TW.defs.hmi;
const hm = (items) => ({ card: false, data: { ext: { items } } });
const it = (c) => ({ id: 'h' + (c ? 'c' : 'v'), name: 'X', control: c, view: '/v', ctl: '/c' });
eq('HMI: zwei', h.steps({}, hm([it(false), { id: 'h2', control: false }])), ['hmi']);
eq('HMI: zwei, gewähltes mit Bedienen', h.steps({ hmi: 'hc' }, hm([it(true), { id: 'h2', control: false }])), ['hmi', 'modus']);
eq('HMI: eines mit Bedienen', h.steps({}, hm([it(true)])), ['modus']);
eq('HMI: eines nur Ansehen', h.steps({}, hm([it(false)])), ['hmi']);
eq('HMI: keines', h.steps({}, hm([])), ['hmi']);
eq('HMI: Anfang bei einem', h.begin({}, hm([it(true)])), 'modus');
eq('HMI: Anfang bei zwei', h.begin({}, hm([it(true), it(false)])), '');
eq('HMI: Wahl prüfen', [h.check.hmi({ hmi: 'x' }, hm([it(true)]).data).length > 0, h.check.hmi({ hmi: 'hc' }, hm([it(true)]).data)], [true, '']);

// Schichtplan
eq('Plan: Spalten', [TW.planCols(1000), TW.planCols(400)], [7, 3]);
eq('Plan: Zeilen', [TW.planRows(540, 54), TW.planRows(10, 54), TW.planRows(0, 54)], [10, 1, 1]);
eq('Plan: ein Schritt', TW.defs.schichtplan.steps(), ['plan']);

if (fails.length) { console.error(fails.join('\n')); process.exit(1); }
// Weg: Arbeit beginnen, Mitarbeit B, Zurück, Kommen – die Einzelbuchung gilt A, nie B
{
  const s = { wer: 'p1', mit: ['p1', 'p2'], act: 'start' };
  z.enter.was(s);
  eq('Zurück nach „was“ setzt die Mitarbeit zurück', s.mit, ['p1']);
  s.act = 'kommen'; s.mit = ['p2'];
  eq('Einzelbuchung nimmt immer die gewählte Person', z.submit(s, e1.data).fields, [['kind', 'kommen'], ['who', 'p1']]);
}
console.log('ok');
