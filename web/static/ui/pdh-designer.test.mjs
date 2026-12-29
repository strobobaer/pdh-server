// Logiktests des Designer-Kerns (ohne Browser): node --test web/static/ui/pdh-designer.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';

globalThis.__PDHDesignerTest = {};
await import('./pdh-designer.js');
const D = globalThis.__PDHDesignerTest;

const mk = (o) => D.createModel(Object.assign({ page: { w: 100, h: 50, unit: 'pct' }, fonts: { sans: { family: 'sans-serif' } } }, o));

test('Farben und Drehung werden geprüft', () => {
  assert.equal(D.validColor('#ABC'), '#abc');
  assert.equal(D.validColor('#12345678'), null);
  assert.equal(D.validColor('red'), null);
  assert.equal(D.validColor('url(x)'), null);
  // Schrift auf dem Blatt folgt dem Blatt, nicht der Oberfläche (dunkles Design)
  assert.equal(D.inkFor('#ffffff'), 'black');
  assert.equal(D.inkFor('#FFF'), 'black');
  assert.equal(D.inkFor('#102030'), 'white');
  assert.equal(D.inkFor(''), '');
  assert.equal(D.normRot(-90), 270);
  assert.equal(D.normRot(450), 90);
});

test('Raster und Einrasten an Hilfslinien', () => {
  assert.equal(D.snapGrid(7.4, 5), 5);
  assert.equal(D.snapGrid(7.6, 5), 10);
  assert.equal(D.snapGrid(7, 0), 7);
  assert.equal(D.snapCoord(10.4, [0, 10, 20], 1), 10);
  assert.equal(D.snapCoord(13, [0, 10, 20], 1), null);
  // Mitte der Box rastet an der Seitenmitte 50 ein, Hilfslinie vor Raster
  const r = D.snapMove({ x: 39.5, y: 3, w: 20, h: 10 }, [0, 50, 100], [0, 25, 50], 1, 5);
  assert.equal(r.dx, 0.5);
  assert.deepEqual(r.vx, [50]);
  assert.equal(r.dy, 2); // y: kein Ziel in Reichweite, also Raster 5 (3 -> 5)
});

test('Ausrichten und Verteilen', () => {
  const a = { id: 'a', x: 0, y: 0, w: 10, h: 10, rot: 0 };
  const b = { id: 'b', x: 30, y: 20, w: 20, h: 10, rot: 0 };
  const c = { id: 'c', x: 90, y: 5, w: 10, h: 10, rot: 0 };
  let d = D.alignDeltas([a, b, c], 'left');
  assert.equal(d.b.dx, -30);
  d = D.alignDeltas([a, b, c], 'right');
  assert.equal(d.a.dx, 90);
  d = D.alignDeltas([a, b, c], 'vcenter');
  assert.equal(d.a.dy, 10); // Auswahl reicht von y 0 bis 30, Mitte 15, Mitte von a 5
  d = D.distributeDeltas([a, b, c], 'h');
  // Spanne 100, Summe Breiten 40, Lücke 30: a 0, b 40, c 90
  assert.equal(d.b.dx, 10);
  assert.equal(d.c.dx, 0);
  assert.deepEqual(D.distributeDeltas([a, b], 'h'), {});
});

test('Größe ändern lässt die Gegenecke stehen, auch gedreht', () => {
  const r0 = { x: 10, y: 10, w: 20, h: 10, rot: 0 };
  const r1 = D.resizeRect(r0, 1, 1, 5, 5);
  assert.deepEqual([r1.x, r1.y, r1.w, r1.h], [10, 10, 25, 15]);
  const r2 = D.resizeRect(r0, -1, 0, -5, 0);
  assert.deepEqual([r2.x, r2.w, r2.h], [5, 25, 10]);
  const min = D.resizeRect(r0, 1, 0, -100, 0, { min: 1 });
  assert.equal(min.w, 1);
  // gedreht um 90 Grad: Gegenecke (links oben lokal) bleibt in Seitenkoordinaten stehen
  const rot = { x: 10, y: 10, w: 20, h: 10, rot: 90 };
  const corner = (r) => { const p = D.objBBox({ x: r.x, y: r.y, w: r.w, h: r.h, rot: 90 }); return p; };
  const before = D.objBBox(rot);
  const after = D.resizeRect(rot, 1, 0, 0, 10); // lokale x-Achse zeigt nach unten
  assert.equal(after.w, 30);
  const b2 = corner(after);
  assert.ok(Math.abs(b2.y - before.y) < 1e-9);
  // gleichbleibendes Seitenverhältnis
  const ar = D.resizeRect(r0, 1, 1, 10, 0, { keepAspect: true });
  assert.ok(Math.abs(ar.w / ar.h - 2) < 1e-9);
});

test('Ebenen', () => {
  const l = ['a', 'b', 'c', 'd'].map((id) => ({ id }));
  const ids = (x) => x.map((o) => o.id).join('');
  assert.equal(ids(D.reorder(l, ['b'], 'front')), 'acdb');
  assert.equal(ids(D.reorder(l, ['c'], 'back')), 'cabd');
  assert.equal(ids(D.reorder(l, ['b'], 'forward')), 'acbd');
  assert.equal(ids(D.reorder(l, ['b', 'c'], 'forward')), 'adbc');
  assert.equal(ids(D.reorder(l, ['d'], 'forward')), 'abcd');
  assert.equal(ids(D.reorder(l, ['c'], 'backward')), 'acbd');
  assert.equal(ids(D.reorder(l, ['a'], 'backward')), 'abcd');
});

test('Befehlsstapel hat eine Grenze und leert Wiederholen bei neuer Änderung', () => {
  const h = D.createHistory(3);
  let v = 0;
  const push = (to, label) => { const from = v; v = to; h.push({ label, undo: () => { v = from; }, redo: () => { v = to; } }); };
  push(1, 'a'); push(2, 'b'); push(3, 'c'); push(4, 'd');
  assert.equal(h.size(), 3);
  h.undo(); h.undo();
  assert.equal(v, 2);
  assert.ok(h.canRedo());
  h.redo();
  assert.equal(v, 3);
  h.undo();
  push(9, 'x');
  assert.ok(!h.canRedo());
  h.undo(); h.undo(); h.undo();
  assert.ok(!h.canUndo());
});

test('Modell: hinzufügen, ändern, rückgängig, wiederholen', () => {
  const m = mk();
  const t = m.add('text', { text: 'Hallo', x: 5, y: 5 });
  assert.ok(t.id && t.name.startsWith('Text'));
  m.update([t.id], { x: 20, style: { fg: '#ff0000', bg: 'red', size: 9, font: 'sans' } });
  const o = m.get(t.id);
  assert.equal(o.x, 20);
  assert.equal(o.style.fg, '#ff0000');
  assert.equal(o.style.bg, undefined); // ungültige Farbe wird verworfen
  assert.equal(o.style.font, 'sans');
  m.update([t.id], { style: { font: 'comic' } });
  assert.equal(m.get(t.id).style.font, undefined); // Schrift nicht in der Liste
  assert.equal(m.history.size(), 3);
  m.undo();
  m.undo();
  assert.equal(m.get(t.id).x, 5);
  m.redo();
  assert.equal(m.get(t.id).x, 20);
  m.undo(); m.undo();
  assert.equal(m.body().length, 0);
});

test('Modell: Text und Namen bleiben Text, Zahlen werden begrenzt', () => {
  const m = mk();
  const t = m.add('text', { text: '<img src=x onerror=alert(1)>', name: '<b>x</b>' });
  assert.equal(m.get(t.id).text, '<img src=x onerror=alert(1)>'); // Text bleibt Text (Ausgabe über textContent)
  m.update([t.id], { x: 'abc', w: -5, rot: 'x' });
  const o = m.get(t.id);
  assert.ok(Number.isFinite(o.x));
  assert.ok(o.w >= 0.5);
  assert.equal(o.rot, 0);
});

test('Drehen nur wo das Profil es erlaubt', () => {
  const a = mk({ rotate: false });
  const t = a.add('rect');
  a.update([t.id], { rot: 45 });
  assert.equal(a.get(t.id).rot, 0);
  const q = mk({ rotate: 'quarter' });
  const u = q.add('rect');
  q.update([u.id], { rot: 100 });
  assert.equal(q.get(u.id).rot, 90);
  const f = mk({ rotate: true });
  const v = f.add('rect');
  f.update([v.id], { rot: 45 });
  assert.equal(f.get(v.id).rot, 45);
});

test('Auswahl, Gruppen, Sperren, Kopieren, Löschen', () => {
  const m = mk();
  const a = m.add('rect'), b = m.add('rect'), c = m.add('rect');
  m.select([a.id, b.id]);
  assert.ok(m.group());
  m.select([a.id]);
  assert.deepEqual(m.selection().sort(), [a.id, b.id].sort()); // Gruppe wird mitgewählt
  m.ungroup();
  m.select([a.id]);
  assert.deepEqual(m.selection(), [a.id]);
  m.select([c.id]);
  m.toggleLocked();
  assert.equal(m.remove([c.id]), 0); // gesperrt: kein Löschen
  assert.equal(m.translate([c.id], 5, 5), 0);
  m.toggleLocked();
  m.select([a.id, b.id]);
  m.copy();
  const n0 = m.body().length;
  m.paste();
  assert.equal(m.body().length, n0 + 2);
  assert.equal(new Set(m.body().map((o) => o.id)).size, m.body().length);
  m.duplicate();
  assert.equal(m.body().length, n0 + 4);
  m.undo();
  assert.equal(m.body().length, n0 + 2);
});

test('Ebenen im Modell und Obergrenze', () => {
  const m = mk({ maxObjects: 3 });
  const a = m.add('rect'), b = m.add('rect'), c = m.add('rect');
  assert.equal(m.add('rect'), null);
  m.select([a.id]);
  m.order('front');
  assert.equal(m.body()[2].id, a.id);
  const ser = m.serialize();
  assert.deepEqual(ser.pages[0].body.map((o) => o.z), [0, 1, 2]);
  assert.equal(b && c ? true : false, true);
});

test('Laden ist tolerant: unbekannte Felder bleiben, Müll fliegt raus, Doppel-IDs werden behoben', () => {
  const m = mk();
  m.load({
    schema: 1, zukunft: { a: 1 },
    pages: [{ id: 'p1', futur: 'x', body: [
      { type: 'rect', id: 'o1', x: 1, y: 2, w: 10, h: 10, extra: [1, 2], __proto__: { evil: 1 } },
      { type: 'rect', id: 'o1', x: 3 },
      { type: 'gibtsnicht', id: 'o3', x: 4, w: 5, h: 5, kern: true },
      { type: 'Rect', id: 'o4' },
      'quatsch', null, 7
    ] }]
  });
  const body = m.body();
  assert.equal(body.length, 3);
  assert.equal(new Set(body.map((o) => o.id)).size, 3);
  assert.deepEqual(body[0].extra, [1, 2]);
  assert.equal(body[2].kern, true);
  const s = m.serialize();
  assert.deepEqual(s.zukunft, { a: 1 });
  assert.equal(s.pages[0].futur, 'x');
  assert.equal(({}).evil, undefined);
  // Hin und zurück ist stabil
  const m2 = mk();
  m2.load(JSON.stringify(s));
  assert.deepEqual(m2.serialize(), s);
});

test('Laden sortiert nach z und akzeptiert Textform', () => {
  const m = mk();
  m.load(JSON.stringify({ pages: [{ body: [
    { type: 'rect', id: 'b', z: 5 }, { type: 'rect', id: 'a', z: 1 }, { type: 'rect', id: 'c' }
  ] }] }));
  assert.deepEqual(m.body().map((o) => o.id), ['a', 'c', 'b']);
  m.load('kein json');
  assert.equal(m.body().length, 0);
});

test('Seiten und Hilfslinien', () => {
  const m = mk();
  m.add('rect');
  assert.ok(m.addPage());
  assert.equal(m.state.pages.length, 2);
  assert.equal(m.body().length, 0);
  m.addGuide('x', 50);
  assert.ok(!m.addGuide('z', 1));
  m.undo(); m.undo();
  assert.equal(m.state.pages.length, 1);
  assert.ok(!m.removePage());
});

test('Nur lesen ändert nichts', () => {
  const m = mk({ doc: { pages: [{ body: [{ type: 'rect', id: 'r1' }] }] }, readOnly: true });
  assert.equal(m.add('rect'), null);
  assert.equal(m.remove(['r1']), 0);
  assert.equal(m.update(['r1'], { x: 5 }), 0);
  assert.equal(m.undo(), false);
  assert.equal(m.body().length, 1);
});

test('Bildverweise nur gleiche Herkunft', () => {
  assert.equal(D.safeAssetURL('/uploads/a.png'), '/uploads/a.png');
  assert.equal(D.safeAssetURL('//evil.example/x.png'), '');
  assert.equal(D.safeAssetURL('https://evil.example/x.png'), '');
  assert.equal(D.safeAssetURL('javascript:alert(1)'), '');
  assert.equal(D.safeAssetURL('data:image/png;base64,AAAA'), 'data:image/png;base64,AAAA');
  assert.equal(D.safeAssetURL('data:text/html;base64,AAAA'), '');
});

test('von der Firmenvorlage gesperrt (fixed): nicht zu ändern, zu lösen oder zu löschen; Kopien sind frei', () => {
  const m = D.createModel({ doc: { pages: [{ body: [{ id: 'a', type: 'text', x: 1, y: 1, w: 10, h: 5, fixed: true, lock: true }] }] }, page: { w: 100, h: 100, unit: 'mm' } });
  assert.equal(m.body()[0].locked, true);
  m.select(['a']);
  m.update(['a'], { x: 9 });
  m.update(['a'], { locked: false });
  m.toggleLocked();
  assert.equal(m.remove(['a']), 0);
  assert.equal(m.body()[0].x, 1);
  assert.equal(m.body()[0].locked, true);
  m.duplicate();
  const c = m.body()[1];
  assert.equal(c.locked, false);
  assert.equal(c.fixed, undefined);
  assert.equal(c.lock, undefined);
});

// ── Zahlenfelder und Vorschau ────────────────────────────────────

function numberPage() {
  const on = { input: [], change: [] }, ids = {};
  const doc = {
    addEventListener: (k, f) => on[k].push(f),
    getElementById: (id) => ids[id] || null,
    createElement: () => {
      const n = { attrs: {}, classList: { contains: (c) => n.className === c }, setAttribute: (k, v) => { n.attrs[k] = v; }, remove: () => { delete ids[n.id]; } };
      return n;
    },
  };
  const input = (o) => {
    const i = { tagName: 'INPUT', type: 'number', min: '', max: '', validity: {}, attrs: {}, closest: () => null,
      getAttribute: (k) => i.attrs[k] || null, setAttribute: (k, v) => { i.attrs[k] = v; }, removeAttribute: (k) => { delete i.attrs[k]; },
      insertAdjacentElement: (where, n) => { ids[n.id] = n; }, ...o };
    return i;
  };
  const fire = (k, i) => { let stopped = false; on[k].forEach((f) => f({ target: i, stopImmediatePropagation: () => { stopped = true; } })); return stopped; };
  D.watchNumbers(doc);
  return { input, fire, notes: () => Object.values(ids).map((n) => n.textContent) };
}

test('ungültige Zahl: Hinweis am Feld, das Objekt erfährt nichts davon', () => {
  const p = numberPage();
  const i = p.input({ min: '4', max: '72', validity: { rangeOverflow: true } });
  assert.equal(p.fire('change', i), true);
  assert.deepEqual(p.notes(), ['Bitte eine Zahl von 4 bis 72 eingeben.']);
  assert.equal(i.attrs['aria-invalid'], 'true');
  p.fire('change', i); // noch einmal: kein zweiter Hinweis
  assert.equal(p.notes().length, 1);
  p.fire('input', i);
  assert.deepEqual(p.notes(), []);
  assert.equal(i.attrs['aria-invalid'], undefined);
  i.validity = {};
  assert.equal(p.fire('change', i), false);
});

test('Zahl: Text statt Zahl und leeres Pflichtfeld gelten nicht, krumme Schritte schon', () => {
  assert.equal(D.numberFault({ min: '', max: '', validity: { badInput: true } }), 'Bitte eine Zahl eingeben.');
  assert.equal(D.numberFault({ min: '0.5', max: '', validity: { valueMissing: true } }), 'Bitte eine Zahl ab 0,5 eingeben.');
  assert.equal(D.numberFault({ min: '1', max: '9', validity: { stepMismatch: true } }), '');
  assert.equal(D.numberFault({ min: '11.338582677165354', max: '72.7777', validity: { rangeUnderflow: true } }), 'Bitte eine Zahl von 11,34 bis 72,77 eingeben.');
});

test('Vorschau: jeder Klick mit eigener Kennung', () => {
  let n = 0;
  globalThis.pdhOnce = () => 'k' + (++n);
  try {
    const a = globalThis.PDHDesigner.lookHeaders(), b = globalThis.PDHDesigner.lookHeaders();
    assert.equal(a['Content-Type'], 'application/json');
    assert.notEqual(a['X-PDH-Once'], b['X-PDH-Once']);
  } finally { delete globalThis.pdhOnce; }
  assert.equal(globalThis.PDHDesigner.lookHeaders()['X-PDH-Once'], undefined);
});
