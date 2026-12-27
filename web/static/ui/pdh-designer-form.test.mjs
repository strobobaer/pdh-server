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
