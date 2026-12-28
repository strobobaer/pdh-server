// Logiktests der Menü- und Knopfleiste (ohne Browser): node --test web/static/ui/pdh-designer-insert.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { readFileSync } from 'node:fs';

const P = createRequire(import.meta.url)('./pdh-designer-insert.js');

const fields = [
  { key: 'infra', label: 'Anlage', sample: 'Presse 3', group: 'Inhalt' },
  { key: 'today', label: 'Heutiges Datum', sample: '01.02.2027', group: 'Allgemein' },
  { key: 'doc_number', label: 'Formblatt-Nr.', sample: '', group: 'Allgemein' },
];

test('Gruppen behalten die Reihenfolge des ersten Auftretens', () => {
  const g = P.groups(fields);
  assert.deepEqual(g.map((x) => x.name), ['Inhalt', 'Allgemein']);
  assert.deepEqual(g[1].items.map((x) => x.key), ['today', 'doc_number']);
  assert.deepEqual(P.groups([]), []);
});

test('Suche: Beschriftung, Schlüssel und Beispielwert, alle Wörter', () => {
  assert.equal(P.filter(fields, '').length, 3);
  assert.deepEqual(P.filter(fields, 'ANLAGE').map((f) => f.key), ['infra']);
  assert.deepEqual(P.filter(fields, 'doc_n').map((f) => f.key), ['doc_number']);
  assert.deepEqual(P.filter(fields, 'presse 3').map((f) => f.key), ['infra']);
  assert.deepEqual(P.filter(fields, 'anlage datum'), []);
});

test('Einfügen an der Schreibmarke, über der Auswahl und am Ende', () => {
  assert.deepEqual(P.insertText('Anlage: ', 8, 8, '{infra}'), { value: 'Anlage: {infra}', caret: 15 });
  assert.deepEqual(P.insertText('abcdef', 2, 4, 'X'), { value: 'abXef', caret: 3 });
  assert.deepEqual(P.insertText('ab', null, null, 'X'), { value: 'abX', caret: 3 });
  assert.deepEqual(P.insertText('ab', 4, 1, 'X'), { value: 'aX', caret: 2 });
  assert.equal(P.insertText('', 0, 0, '{a}').value, '{a}');
  assert.equal(P.token('infra'), '{infra}');
});

test('Vorschläge der KI: nur Katalog und erlaubte Arten, kein HTML', () => {
  const types = ['text', 'field', 'line', 'box'];
  const ok = P.safeItems([
    { type: 'text', text: 'Anlage: {infra}' },
    { type: 'field', field: 'today', text: 'Datum' },
    { type: 'line' },
    { type: 'box' },
  ], fields, types);
  assert.equal(ok.length, 4);
  const bad = P.safeItems([
    { type: 'text', text: '<script>x</script>' },
    { type: 'text', text: 'Fremd {geheim}' },
    { type: 'field', field: 'geheim' },
    { type: 'barcode', field: 'infra' },
    { type: 'image' },
    null,
  ], fields, types);
  assert.deepEqual(bad, []);
  const many = Array.from({ length: 30 }, () => ({ type: 'line' }));
  assert.equal(P.safeItems(many, fields, types).length, 12);
});

test('Beschreibung des Vorschlags nennt Beschriftungen statt Schlüssel', () => {
  const T = (k) => k;
  const labels = { infra: 'Anlage' };
  assert.equal(P.describeItem({ type: 'text', text: 'Für {infra}' }, labels, T), 'Text: Für {Anlage}');
  assert.equal(P.describeItem({ type: 'field', field: 'infra', text: 'A' }, labels, T), 'Feld: A {Anlage}');
  assert.equal(P.describeItem({ type: 'line' }, labels, T), 'Linie');
  assert.equal(P.describeItem({ type: 'barcode', field: 'infra' }, labels, T), 'Barcode: Anlage');
});

// Menüband: dock() hängt die Leisten in die Plätze um; ohne Band (klassischer Rahmen) bleibt alles stehen.
function fakeEl(id) {
  const e = { id, children: [], hidden: false, parent: null };
  e.appendChild = (c) => { if (c.parent) c.parent.children = c.parent.children.filter((x) => x !== c); c.parent = e; e.children.push(c); return c; };
  return e;
}
function fakeDoc(withRibbon) {
  const bar = fakeEl('pdi-bar'), r1 = fakeEl('row1'), r2 = fakeEl('row2'), tools = fakeEl('dl-tools');
  bar.appendChild(r1); bar.appendChild(r2);
  const slots = { menus: fakeEl('menus'), insert: fakeEl('insert'), tools: fakeEl('tools') };
  const ids = { 'pdi-bar': bar, 'dl-tools': tools };
  return {
    bar, r1, r2, tools, slots,
    querySelector: (s) => (s === '.ribbon' && withRibbon ? { querySelector: (q) => slots[/data-design-slot="(\w+)"/.exec(q)[1]] } : null),
    getElementById: (i) => ids[i] || null
  };
}
test('dock hängt Menüs, Einfügen und Werkzeuge in die Plätze des Bands', () => {
  const d = fakeDoc(true);
  assert.equal(P.dock(d), true);
  assert.deepEqual(d.slots.menus.children, [d.r1]);
  assert.deepEqual(d.slots.insert.children, [d.r2]);
  assert.deepEqual(d.slots.tools.children, [d.tools]);
  assert.equal(d.bar.hidden, true);
});
test('dock ohne Menüband ändert nichts', () => {
  const d = fakeDoc(false);
  assert.equal(P.dock(d), false);
  assert.equal(d.bar.children.length, 2);
  assert.equal(d.bar.hidden, false);
});
// ---------- Leiste ohne Auswahl ----------
// Beim Öffnen ist nichts gewählt. Geprüft wird mit den echten Schriftangaben beider Designer aus ihrem Quelltext.

class Node {
  constructor(tag) { this.tag = tag; this.children = []; this.attrs = {}; this.classList = { add() {}, remove() {}, contains: () => false }; this.style = {}; this.listeners = {}; }
  appendChild(c) { this.children.push(c); c.parentNode = this; return c; }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return k in this.attrs ? this.attrs[k] : null; }
  addEventListener(k, f) { this.listeners[k] = f; }
  all(tag) { return this.children.flatMap((c) => [...(c.tag === tag ? [c] : []), ...(c.all ? c.all(tag) : [])]); }
}

function fontsOf(file) {
  const src = readFileSync(new URL(file, import.meta.url), 'utf8').replace(/\r\n/g, '\n');
  const a = src.indexOf('\n      fonts: {'), b = src.indexOf('\n      },', a);
  assert.ok(a > 0 && b > a, file);
  const names = ['PX', 'B', 'PT', 'r2', 'clamp', 'sty', 'styleObj', 'stylePatch', 'fontOptions'];
  const body = src.slice(a, b).replace('fonts:', 'return') + '\n}';
  return new Function(...names, body)((s) => s, { fonts: [{ key: 'inter', label: 'Inter' }] }, 1, Math.round, (n) => n, () => {}, () => null, () => {},
    () => [['', 'Standard'], ['inter', 'Inter']]);
}

for (const [name, file] of [['Formular', './pdh-designer-form.js'], ['Folie', './pdh-designer-slide.js']]) {
  test('Leiste baut sich ohne Auswahl auf: ' + name, () => {
    const before = globalThis.document;
    globalThis.document = { createElement: (t) => new Node(t), createTextNode: (t) => new Node('#' + t), addEventListener() {} };
    try {
      let sel = null;
      const host = new Node('div');
      const bar = P.mount(host, { menus: [], fonts: fontsOf(file), selected: () => sel });
      const family = host.all('select')[0];
      assert.equal(family.value, '');
      assert.equal(family.disabled, true);
      sel = { style: { font: 'inter', size: 10 } };
      bar.refresh();
      assert.equal(family.value, 'inter');
      assert.equal(family.disabled, false);
      sel = null;
      bar.refresh();
      assert.equal(family.value, '');
    } finally { globalThis.document = before; }
  });
}
