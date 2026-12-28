// Logiktests der Formular-Umsetzung (ohne Browser): node --test web/static/ui/pdh-designer-form.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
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
