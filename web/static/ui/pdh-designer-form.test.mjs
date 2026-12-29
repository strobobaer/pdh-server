// Logiktests der Formular-Umsetzung (ohne Browser): node --test web/static/ui/pdh-designer-form.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';

const F = createRequire(import.meta.url)('./pdh-designer-form.js');

test('neue Schlüsselkennung: Grundname, bei Belegung nummeriert (wie document.NewInput)', () => {
  assert.equal(F.newKey('in.text', {}), 'text');
  assert.equal(F.newKey('in.text', { text: true }), 'text_2');
  assert.equal(F.newKey('in.text', { text: true, text_2: true }), 'text_3');
  assert.equal(F.newKey('in.sign', {}), 'unterschrift');
  assert.equal(F.newKey('in.ref', {}), 'bezug');
  assert.ok(F.KEY_RE.test(F.newKey('in.choice', { auswahl: true })));
});

test('neues Eingabeobjekt: Vorgaben je Art', () => {
  const labels = { 'in.choice': 'Auswahl', 'in.photo': 'Foto' };
  assert.deepEqual(F.newInput('in.choice', {}, labels), { key: 'auswahl', label: 'Auswahl', options: ['Ja', 'Nein'] });
  assert.equal(F.newInput('in.photo', {}, labels).max_photos, 1);
  assert.equal(F.newInput('in.ref', {}, {}).ref, 'asset');
});

test('Vorgabehöhe wie docInputHeight', () => {
  assert.equal(F.inputHeight('in.text', { multiline: true }), 22);
  assert.equal(F.inputHeight('in.text', {}), 11);
  assert.equal(F.inputHeight('in.check', {}), 8);
  assert.equal(F.inputHeight('in.choice', { options: ['a', 'b', 'c'] }), 22);
  assert.equal(F.inputHeight('in.choice', { options: [] }), 12);
  assert.equal(F.inputHeight('in.photo', {}), 32);
  assert.equal(F.inputHeight('in.sign', {}), 24);
  assert.equal(F.inputHeight('in.date', {}), 11);
});

test('Fläche wächst in Seitenhöhen', () => {
  assert.equal(F.extFor([], 200), 1);
  assert.equal(F.extFor([{ y: 10, h: 190 }], 200), 1);
  assert.equal(F.extFor([{ y: 10, h: 191 }], 200), 2);
  assert.equal(F.extFor([{ y: 390, h: 20 }], 200), 3);
});

test('Reihenfolge folgt der Lage nur, wenn sich etwas bewegt hat oder oben etwas dazukam', () => {
  const orig = { a: { x: 0, y: 0 }, b: { x: 0, y: 20 } };
  assert.equal(F.geomChanged(orig, [{ id: 'a', x: 0, y: 0 }, { id: 'b', x: 0, y: 20 }]), false);
  assert.equal(F.geomChanged(orig, [{ id: 'a', x: 0, y: 0 }, { id: 'b', x: 0, y: 20 }, { id: 'n', x: 0, y: 40 }]), false, 'neues Feld unten');
  assert.equal(F.geomChanged(orig, [{ id: 'a', x: 0, y: 0 }, { id: 'b', x: 0, y: 20 }, { id: 'n', x: 0, y: 5 }]), true, 'neues Feld oben');
  assert.equal(F.geomChanged(orig, [{ id: 'a', x: 0, y: 0 }, { id: 'b', x: 3, y: 20 }]), true, 'verschoben');
});

test('Objekt für den Server ohne Namen, Drehung, Ausblenden, Gruppe', () => {
  const w = F.toWire({ id: 'x', type: 'in.text', name: 'Text 1', x: 1, y: 2, w: 3, h: 4, rot: 0, locked: false, hidden: false, group: 'g', style: {}, input: { key: 'k', label: 'L' } });
  assert.deepEqual(Object.keys(w).sort(), ['h', 'id', 'input', 'style', 'type', 'w', 'x', 'y']);
  assert.equal(F.toWire({ id: 'y', type: 'box', locked: true, x: 0, y: 0, w: 1, h: 1 }).locked, true);
});

test('Spalten: Text und Liste ineinander', () => {
  const cols = F.parseColumns('a|Titel A|30|right\n\nb|Titel B|20|');
  assert.deepEqual(cols, [{ key: 'a', title: 'Titel A', w: 30, align: 'right' }, { key: 'b', title: 'Titel B', w: 20, align: '' }]);
  assert.equal(F.columnsText(cols), 'a|Titel A|30|right\nb|Titel B|20|');
});

test('Wiederholbereich: nur ganz darin liegende Objekte gehören dazu (wie protocol.RepeatOf)', () => {
  const f = { type: 'repeat', x: 0, y: 10, w: 80, h: 20 };
  const inside = { type: 'text', x: 2, y: 11, w: 40, h: 5 };
  const half = { type: 'text', x: 2, y: 28, w: 40, h: 5 };
  const table = { type: 'table', x: 2, y: 11, w: 40, h: 5 };
  assert.equal(F.repeatOwner([f, inside], inside), f);
  assert.equal(F.repeatOwner([f, half], half), null);
  assert.equal(F.repeatOwner([f, table], table), null);
});

test('zweite Seite schaltet „Alle Seiten drucken“ ein, weitere lassen die Wahl', () => {
  assert.equal(F.allPagesAfterAdd(1, false), true);
  assert.equal(F.allPagesAfterAdd(2, false), false);
  assert.equal(F.allPagesAfterAdd(3, true), true);
});

test('die Fläche nimmt bei Dokumenten den Wiederholbereich an', () => {
  assert.ok(F.docTypes().includes('repeat'));
});

test('Objekt in voller Breite beginnt am linken Rand (Text und Linie lagen sonst außerhalb der Seite)', () => {
  assert.deepEqual(F.leftAligned({ w: 180, h: 1 }), { w: 180, h: 1, x: 0 });
  assert.deepEqual(F.leftAligned({ w: 180, x: 12 }), { w: 180, x: 12 });
  assert.deepEqual(F.leftAligned({}), {});
});

test('Seitenbedingungen nach dem Entfernen: die neue erste Seite hat keine', () => {
  assert.deepEqual(F.dropWhen(['', 'parts', 'notes'], 1), ['', 'notes']);
  assert.deepEqual(F.dropWhen(['', 'parts'], 0), ['']);
});

test('Gruppierung: ohne Gruppe keine Summe, neue Quelle räumt beides', () => {
  assert.deepEqual(F.groupPatch('group_by', 'infra'), { group_by: 'infra' });
  assert.deepEqual(F.groupPatch('group_by', ''), { group_by: undefined, group_sum: undefined });
  assert.deepEqual(F.groupPatch('source', 'parts'), { source: 'parts', group_by: undefined, group_sum: undefined });
});

test('zusätzliche Objektarten: im Formular Kennzahl, Historie, Dokumentenkopf; Seitenzahl und Datum auch im Inhalt', () => {
  assert.deepEqual(F.extraTools('fill', 'body', true), ['kpi', 'history', 'docheader', 'pagenumber', 'date']);
  assert.deepEqual(F.extraTools('doc', 'body', true), ['pagenumber', 'date']);
  assert.deepEqual(F.extraTools('fill', 'body', false), ['history', 'docheader', 'pagenumber', 'date']);
  assert.deepEqual(F.extraTools('fill', 'header', true), [], 'Kopf und Fuß haben Seitenzahl und Datum schon');
});

test('„Nur wenn“ und „Ohne Inhalt weglassen“ bei Texten und Tabellen, nicht bei Eingabeobjekten', () => {
  assert.deepEqual(F.condProps('fill', 'text'), ['when', 'hide_empty']);
  assert.deepEqual(F.condProps('fill', 'table'), ['when', 'hide_empty']);
  assert.deepEqual(F.condProps('doc', 'kpi'), ['when', 'hide_empty']);
  assert.deepEqual(F.condProps('fill', 'in.text'), []);
});

test('Seite kopieren: hinter dem Original, neue Schlüsselkennungen, ohne Objektkennungen, Original unverändert', () => {
  const state = {
    pages: [[{ id: 'a', type: 'text', x: 0, y: 0 }, { id: 'b', type: 'in.text', x: 0, y: 10, input: { key: 'text', label: 'Name' } },
      { id: 'c', type: 'in.text', x: 0, y: 30, input: { key: 'bemerkung', label: 'Mehr', show_if: { key: 'text', op: 'set' } } }], [{ id: 'z', type: 'line' }]],
    ext: [2], when: ['', 'subject']
  };
  const before = JSON.stringify(state);
  const got = F.copyPage(state, 0, { text: true, bemerkung: true });
  assert.equal(JSON.stringify(state), before, 'Original unverändert');
  assert.equal(got.pages.length, 3);
  assert.deepEqual(got.pages[0], state.pages[0]);
  assert.deepEqual(got.pages[2], state.pages[1], 'die folgende Seite rückt nach hinten');
  const c = got.pages[1];
  assert.ok(c.every((o) => !('id' in o)), 'keine Kennungen');
  assert.equal(c[1].input.key, 'text_2');
  assert.equal(c[1].input.label, 'Name');
  assert.equal(c[2].input.key, 'text_3', 'belegt ist auch die eben vergebene');
  assert.equal(c[2].input.show_if.key, 'text_2', 'die Bedingung folgt der Kopie');
  assert.deepEqual(got.ext, [2, 2, undefined]);
  assert.deepEqual(got.when, ['', '', 'subject']);
  assert.deepEqual(F.copyPage(state, 1, {}).when, ['', 'subject', 'subject']);
});

test('Zur Prüfung: nie mit ungespeicherten Änderungen oder während des Speicherns', () => {
  for (const [dirty, saving] of [[true, false], [false, true], [true, true]]) {
    assert.deepEqual(F.submitStep(dirty, saving, 'd1', 2), { msg: 'Bitte zuerst speichern.' });
  }
  assert.deepEqual(F.submitStep(false, false, 'd1', 2), { url: '/documents/d1/revisions/2/submit?back=design' });
});

test('unveränderte Objekte gehen wörtlich zurück, geänderte und neue in der Fassung der Fläche', () => {
  const orig = [{ id: 'e1', type: 'text', x: 0, style: { size: 3.5278, x: 1 } }, { id: 'e2', type: 'line', x: 1 }];
  const loaded = [{ id: 'e1', type: 'text', x: 0, style: { size: 3.53 }, name: 'Text 1', z: 0 }, { id: 'e2', type: 'line', x: 1, z: 1 }];
  const now = [{ id: 'e2', type: 'line', x: 5, z: 0 }, { id: 'e1', type: 'text', x: 0, style: { size: 3.53 }, name: 'Text 1', z: 1 }, { id: 'n1', type: 'box', x: 2, z: 2 }];
  const out = F.keepOriginals(orig, loaded, now);
  assert.deepEqual(out[1], orig[0]);
  assert.equal(out[0].x, 5);
  assert.equal(out[2].id, 'n1');
  assert.notEqual(out[1], orig[0], 'eine Kopie, nicht dasselbe Objekt');
});

// Öffnen im Kern, Ebenen ändern, speichern (Server: Reihenfolge der Liste, z = 0 fällt weg), wieder öffnen.
globalThis.__PDHDesignerTest = {};
await import('./pdh-designer.js');
const D = globalThis.__PDHDesignerTest;
const openAs = (list) => D.createModel({ page: { w: 210, h: 297, unit: 'mm' }, doc: { page: { w: 210, h: 297, unit: 'mm' }, pages: [{ id: 'p1', body: list }] } });
const ids = (l) => l.map((o) => o.id).join('');
function relayer(list, ops, fixed, reflow) {
  const m = openAs(F.markFixed(list, fixed));
  const loaded = m.serialize().pages[0].body;
  ops(m);
  const now = m.serialize().pages[0].body;
  let out = F.keepOriginals(list, loaded, now);
  out = F.withLayers(out, out, fixed);
  if (reflow) out = F.withLayers(F.sortLikeServer(out), F.layerOrder(out), fixed);
  const stored = JSON.parse(JSON.stringify(out)).map((o) => { if (!o.z) delete o.z; return o; });
  return { now: ids(now), again: ids(openAs(stored).serialize().pages[0].body), stored };
}
const box = (id, y, z, more) => Object.assign({ id, type: 'box', x: 0, y, w: 10, h: 5, style: {} }, z ? { z } : {}, more);

test('Ebenen: eine reine Änderung der Reihenfolge bleibt nach dem Neuladen', () => {
  for (const zs of [[0, 0, 0, 0], [0, 1, 2, 3], [0, 0, 7, 0], [4, 5, 6, 7], [-3, -1, 0, 2]]) {
    for (const reflow of [false, true]) {
      for (const [who, mode] of [['a', 'front'], ['d', 'back'], ['b', 'forward'], ['c', 'back'], ['b', 'front']]) {
        const list = [box('a', 30, zs[0]), box('b', 20, zs[1]), box('c', 10, zs[2]), box('d', 0, zs[3])];
        const r = relayer(list, (m) => { m.select([who]); m.order(mode); }, {}, reflow);
        assert.equal(r.again, r.now, `${zs} ${who} ${mode} reflow=${reflow}`);
      }
    }
  }
});

test('Ebenen: Unberührtes und Gesperrtes bleibt wörtlich', () => {
  const list = [box('a', 0), box('b', 10, 0, { lock: true }), box('c', 20), box('d', 30)];
  const same = relayer(list, () => {}, {}, false);
  assert.deepEqual(same.stored, list, 'ohne Änderung');
  const r = relayer(list, (m) => { m.select(['a']); m.order('front'); }, {}, false);
  assert.equal(r.again, 'bcda');
  assert.deepEqual(r.stored.find((o) => o.id === 'b'), list[1], 'gesperrt: kein neues z');
  assert.ok(r.stored.filter((o) => 'z' in o).length <= 1, 'nur das bewegte Objekt');
  const f = relayer([box('a', 0), box('b', 10, 5), box('c', 20)], (m) => { m.select(['a']); m.order('front'); }, { b: true }, false);
  assert.equal(f.stored.find((o) => o.id === 'b').z, 5, 'von der Firmenvorlage gesperrt: z bleibt');
});

test('Kopie der Kopie einer Gestaltung verweist auf die gespeicherte Vorlage', () => {
  assert.equal(F.copySource({ key: 'standard' }), 'standard');
  assert.equal(F.copySource({ key: 'master-2', from: 'standard' }), 'standard');
});

test('Ableitung: vor einer Seite mit gesperrten Objekten kommt keine dazu und keine weg', () => {
  const pages = [[{ id: 'a' }], [{ id: 'b', lock: true }], [{ id: 'c' }]];
  assert.equal(F.pinnedFrom(pages, 0, {}), true, 'Seite 1 entfernen');
  assert.equal(F.pinnedFrom(pages, 1, {}), true, 'Seite 2 entfernen, Seite 1 kopieren');
  assert.equal(F.pinnedFrom(pages, 2, {}), false, 'Seite 3 entfernen, Seite 2 kopieren');
  assert.equal(F.pinnedFrom(pages, 2, { c: true }), true);
  assert.equal(F.pinnedFrom(pages, 3, {}), false);
});

test('gesperrte Objekte: die Fläche bekommt die Markierung, der Server nie', () => {
  const list = [{ id: 'a' }, { id: 'b', locked: false }];
  const marked = F.markFixed(list, { a: true });
  assert.equal(marked[0].fixed, true);
  assert.equal(marked[0].locked, true);
  assert.equal(marked[1].fixed, undefined);
  assert.equal(list[0].fixed, undefined, 'der Ausgang bleibt unverändert');
  assert.equal(F.toWire(marked[0]).fixed, undefined);
});

test('Name einer neuen Seitengestaltung ist frei', () => {
  assert.equal(F.newMasterKey([{ key: 'standard' }]), 'master-2');
  assert.equal(F.newMasterKey([{ key: 'standard' }, { key: 'master-2' }]), 'master-3');
  assert.equal(F.newMasterKey([{ key: 'master-2' }]), 'master-3');
});

test('Seite kopieren in einer Ableitung: die Kopie ist nicht gesperrt', () => {
  const st = { pages: [[{ id: 'a', type: 'text', lock: true, locked: true, fixed: true }]], ext: [1], when: [''] };
  const out = F.copyPage(st, 0, {}, true);
  assert.deepEqual(out.pages[1], [{ type: 'text' }]);
  assert.equal(F.copyPage(st, 0, {}).pages[1][0].lock, true, 'die Firmenvorlage behält ihre Sperren');
});

test('Ebenen: ein freies Objekt bleibt unter dem nächsten festen, auch wenn es in der Liste dahinter steht', () => {
  const F_ = { A: 1, C: 1, E: 1 };
  const o = (id, z) => (z ? { id, z } : { id });
  const by = { A: o('A', 1), B: o('B'), C: o('C', 2), D: o('D'), E: o('E', 4) };
  const want = ['A', 'B', 'C', 'D', 'E'].map((k) => by[k]);
  const list = ['D', 'A', 'C', 'E', 'B'].map((k) => by[k]);
  const out = F.withLayers(list, want, F_);
  assert.deepEqual(F.layerOrder(out).map((x) => x.id), ['A', 'B', 'C', 'D', 'E']);
  assert.deepEqual(out.filter((x) => F_[x.id]).map((x) => x.z), [1, 2, 4]);
});

// ---------- Format umstellen (Paket 4) ----------

const CASES = JSON.parse(readFileSync(new URL('../../../internal/modules/document/testdata/reformat.json', import.meta.url), 'utf8'));

test('Format umstellen: dieselben Beispiele wie document.reformatList', () => {
  assert.ok(CASES.length >= 4);
  for (const c of CASES) assert.deepEqual(F.reformatList(c.in, c.from, c.to), c.out, c.name);
});

const hoch = () => ({
  masters: [{ key: 'standard', margin: 15, headerH: 10, footerH: 5, header: [{ id: 'h', type: 'text', x: 0, y: 0, w: 180, h: 5 }], footer: [] }],
  pages: [[{ id: 'a', type: 'text', x: 0, y: 0, w: 180, h: 5, z: 4 }, { id: 'b', type: 'text', x: 90, y: 0, w: 90, h: 5 }], []], pm: ['standard', 'standard']
});

test('Format umstellen: hoch nach quer rechnet Seiten, Kopf und Fuß um', () => {
  const st = hoch(), out = F.reformatState(st, 210, 297, {}, false);
  assert.deepEqual(out.pages[0], [{ id: 'a', type: 'text', x: 0, y: 0, w: 267, h: 5, z: 4 }, { id: 'b', type: 'text', x: 133.5, y: 0, w: 133.5, h: 5 }]);
  assert.equal(out.masters[0].header[0].w, 267);
  assert.equal(out.pages.length, 2);
  assert.equal(st.pages[0][0].w, 180, 'der Ausgang bleibt unverändert');
});

test('Format umstellen in einer Ableitung: Gesperrtes bleibt wörtlich, und passt es nicht, bleibt das Format', () => {
  const st = hoch();
  const quer = F.reformatState(st, 210, 297, { a: true }, true);
  assert.deepEqual(quer.pages[0][0], st.pages[0][0]);
  assert.equal(quer.pages[0][1].x, 133.5);
  assert.deepEqual(quer.masters[0].header, st.masters[0].header, 'gesperrter Kopf');
  const wide = { masters: [{ key: 'standard', margin: 15, header: [], footer: [] }], pages: [[{ id: 'a', type: 'text', x: 0, y: 0, w: 250, h: 5 }]], pm: ['standard'] };
  assert.equal(F.reformatState(wide, 297, 210, { a: true }, false), null);
  assert.ok(F.reformatState(wide, 297, 210, {}, false));
  wide.pages = [[]]; wide.masters[0].header = [{ id: 'k', type: 'text', x: 0, y: 0, w: 250, h: 5 }];
  assert.equal(F.reformatState(wide, 297, 210, {}, true), null, 'gesperrter Kopf passt nicht');
});

test('Format umstellen in einer Ableitung: Gesperrtes muss auch in der Höhe passen', () => {
  const st = (type) => ({ masters: [{ key: 'standard', margin: 15, headerH: 10, footerH: 5, header: [], footer: [] }], pages: [[{ id: 'a', type, x: 0, y: 0, w: 100, h: 180 }]], pm: ['standard'] });
  assert.equal(F.reformatState(st('box'), 210, 297, { a: true }, false, 210), null);
  assert.ok(F.reformatState(st('box'), 210, 297, {}, false, 210), 'frei: lässt sich nachrücken');
  assert.ok(F.reformatState(st('table'), 210, 297, { a: true }, false, 210), 'eine Tabelle bricht um');
  assert.ok(F.reformatState(st('box'), 297, 210, { a: true }, false, 297), 'hoch ist Platz');
  const kopf = st('table'); kopf.masters[0].headerH = 120; kopf.masters[0].footerH = 80;
  assert.equal(F.reformatState(kopf, 210, 297, {}, true, 210), null, 'gesperrter Kopf und Fuß');
  assert.ok(F.reformatState(kopf, 210, 297, {}, false, 210));
  const voll = st('box'); voll.masters[0].headerH = 110; voll.masters[0].footerH = 80;
  assert.equal(F.reformatState(voll, 210, 297, { a: true }, false, 210), null, 'neben Kopf und Fuß bleibt nichts');
});

test('Format hin und zurück: Unverändertes hat wieder genau seine alten Maße', () => {
  const st = { masters: [{ key: 'standard', margin: 15, header: [{ id: 'h', type: 'text', x: 7.77, y: 0, w: 33.33, h: 5 }], footer: [] }],
    pages: [[{ id: 'a', type: 'text', x: 10.01, y: 0, w: 55.55, h: 5 }, { id: 'b', type: 'text', x: 20.02, y: 9, w: 44.44, h: 5 },
      { id: 't', type: 'table', x: 0, y: 20, w: 179.99, h: 20, columns: [{ key: 'k', w: 33.33 }, { key: 'l', w: 0 }] }]], pm: ['standard'] };
  const quer = F.reformatState(st, 210, 297, {}, false, 210);
  const memo = F.formatMemo('a4p', st, quer);
  const now = JSON.parse(JSON.stringify(quer));
  now.pages[0][0].text = 'neu'; // Inhalt geändert, Lage nicht
  now.pages[0][1].x += 5;
  const plain = F.reformatState({ ...now, pm: ['standard'] }, 297, 210, {}, false, 297);
  assert.notEqual(plain.pages[0][0].x, 10.01, 'ohne Merker bleibt ein Rest');
  const back = F.formatBack(memo, now, plain);
  assert.deepEqual(back.pages[0][0], { ...st.pages[0][0], text: 'neu' });
  assert.deepEqual(back.pages[0][2], st.pages[0][2]);
  assert.deepEqual(back.masters[0].header, st.masters[0].header);
  assert.equal(back.pages[0][1].x, plain.pages[0][1].x, 'Verschobenes bleibt umgerechnet');
});

test('Format umstellen: ein gesperrter Wiederholbereich hält auch seine freien Objekte', () => {
  const list = [{ id: 'r', type: 'repeat', x: 0, y: 0, w: 80, h: 20, cols: 2, gap: 5 }, { id: 'k', type: 'text', x: 1, y: 1, w: 78, h: 5 }, { id: 'n', type: 'text', x: 0, y: 30, w: 180, h: 5 }];
  const out = F.reformatList(list, 180, 267, { r: true });
  assert.deepEqual(out.slice(0, 2), list.slice(0, 2));
  assert.equal(out[2].w, 267);
  assert.deepEqual(F.reformatList(list, 180, 267, { k: true }).slice(0, 2), list.slice(0, 2));
});

test('Format umstellen ordnet die Objekte beim Speichern nicht um', () => {
  const st = hoch(), orig = { a: { x: 0, y: 0 }, b: { x: 90, y: 0 } };
  st.pages[0].reverse(); // die gespeicherte Reihenfolge folgt nicht der Lage
  const out = F.reformatState(st, 210, 297, {}, false);
  assert.equal(F.geomChanged(orig, out.pages[0]), true);
  assert.equal(F.geomChanged(F.movedOrigin(orig, st.pages, out.pages), out.pages[0]), false);
  orig.b.x = 50; // vorher schon von Hand verschoben
  assert.equal(F.geomChanged(F.movedOrigin(orig, st.pages, out.pages), out.pages[0]), true);
});

test('Freigeben: nur gespeichert, mit dem gesehenen Stand', () => {
  for (const [dirty, saving] of [[true, false], [false, true]]) {
    assert.deepEqual(F.releaseStep(dirty, saving, 'd1', 2, 'abc'), { msg: 'Bitte zuerst speichern.' });
  }
  assert.deepEqual(F.releaseStep(false, false, 'd1', 2, 'abc'), { url: '/documents/d1/revisions/2/submit-release', fields: { back: 'design', stand: 'abc' } });
});

test('Objektliste: Feldnamen statt nur „Feld“, Gleiches nummeriert', () => {
  const type = (t) => ({ field: 'Feld', text: 'Text', table: 'Tabelle', line: 'Linie', 'in.text': 'Text' })[t];
  const name = (list, key) => ({ fields: { due: 'Fällig am' }, tables: { actions: 'Maßnahmen' } })[list][key] || key;
  assert.deepEqual(F.outlineNames([
    { type: 'field', field: 'due' }, { type: 'field', field: 'due' }, { type: 'field', field: 'unbekannt' }, { type: 'field' },
    { type: 'table', source: 'actions' }, { type: 'line' }, { type: 'line' }, { type: 'text', text: 'Ein  langer Text, der gekürzt wird' }, { type: 'in.text', input: { label: 'Bemerkung' } },
    { type: 'text', text: '{due}' }, { type: 'text', text: 'Bis {due} ({x})' }
  ], type, name), ['Feld: Fällig am (1)', 'Feld: Fällig am (2)', 'Feld: unbekannt', 'Feld', 'Tabelle: Maßnahmen', 'Linie (1)', 'Linie (2)', 'Text: Ein langer Text, der gek…', 'Text: Bemerkung', 'Text: {Fällig am}', 'Text: Bis {Fällig am} ({x})']);
});
