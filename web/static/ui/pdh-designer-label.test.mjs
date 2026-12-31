// Logiktests der Etiketten-Umsetzung (ohne Browser): node --test web/static/ui/pdh-designer-label.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const L = createRequire(import.meta.url)('./pdh-designer-label.js');

const els = () => [
  { key: 'qr', x: 1.5, y: 1.5, w: 26, h: 26, size: 0, bold: false, mono: false, align: 'left', max: 0, lines: 1, line: false, prefix: '', text: '', visible: true },
  { key: 'loc', x: 30, y: 1.5, w: 28, h: 4.4, size: 11, bold: true, mono: false, align: 'center', max: 12, lines: 1, line: true, prefix: 'Platz ', text: '', visible: true, rot: 90 },
  { key: 'ean', x: 30, y: 10, w: 28, h: 4, size: 6, bold: false, mono: true, align: 'left', max: 0, lines: 2, line: false, prefix: '', text: '', visible: false },
  { key: 'box', id: 'k1', name: 'Rahmen', x: 1, y: 1, w: 60, h: 27, size: 0, bold: false, mono: false, align: 'left', max: 0, lines: 1, line: false, prefix: '', text: '', visible: true, th: 0.5 },
  { key: 'barcode', id: 'b1', x: 30, y: 18, w: 30, h: 9, size: 0, bold: false, mono: false, align: 'left', max: 0, lines: 1, line: false, prefix: '', text: '12345678', visible: true, src: 'pn', hri: true },
  { key: 'xtext', id: 't1', x: 2, y: 20, w: 20, h: 4, size: 8, bold: false, mono: false, align: 'right', max: 0, lines: 1, line: false, prefix: '', text: 'Neu', visible: true, rot: 270 },
];

test('Code 128: Muster summieren auf 11 (Stopp 13), Beispiel von Hand gerechnet', () => {
  L.PATTERNS.forEach((p, v) => {
    const sum = [...p].reduce((a, c) => a + Number(c), 0);
    assert.equal(sum, v === 106 ? 13 : 11, 'Muster ' + v);
  });
  assert.equal(new Set(L.PATTERNS).size, 107);
  // Start B (104), „A“ (33), Prüfzeichen (104 + 33) mod 103 = 34, Stopp
  assert.equal(L.code128('A'), '211214' + '111323' + '131123' + '2331112');
  // Ziffern gerader Länge: Zeichensatz C
  assert.equal(L.code128('1234').slice(0, 6), '211232');
  assert.equal(L.code128(''), null);
  assert.equal(L.code128('Ä'), null);
  assert.equal(L.code128('x'.repeat(41)), null);
});

test('Hin und zurück: Felder, Drehung, Zusatzelemente bleiben gleich', () => {
  const fields = [{ key: 'loc', label: 'Lagerplatz' }, { key: 'ean', label: 'EAN' }];
  const k = L.toKern(els(), fields);
  assert.equal(k[1].type, 'lfield');
  assert.equal(k[1].id, 'f_loc');
  assert.equal(k[1].name, 'Lagerplatz');
  assert.equal(k[1].rot, 90);
  assert.ok(Math.abs(k[1].style.size - 11 * L.PT) < 0.01);
  assert.equal(k[2].hidden, true);
  assert.equal(k[3].type, 'lbox');
  assert.equal(k[3].style.border, 0.5);
  assert.equal(k[4].type, 'lbarcode');
  const back = L.toElements(k);
  const want = els();
  want[0].rot = undefined;
  assert.equal(back.length, want.length);
  back.forEach((e, i) => {
    const w = want[i];
    assert.equal(e.key, w.key);
    assert.equal(e.visible, w.visible);
    assert.equal(e.x, w.x);
    assert.equal(e.rot || 0, w.rot || 0);
    assert.equal(e.prefix, w.prefix);
    assert.equal(e.max, w.max);
    assert.equal(e.size, w.size);
    assert.equal(!!e.line, !!w.line);
    assert.equal(e.id, w.id);
    assert.equal(e.th, w.th);
    assert.equal(e.src, w.src);
    assert.equal(!!e.hri, !!w.hri);
  });
});

test('Größe wechseln: gedrehte Elemente tauschen die Achsen, Schrift folgt dem kleineren Faktor', () => {
  const out = L.scaleElements(els(), { w: 62, h: 29 }, { w: 100, h: 50 });
  const sx = 100 / 62, sy = 50 / 29;
  const loc = out[1];
  assert.ok(Math.abs(loc.w - 28 * sy) < 0.05, 'Länge des gedrehten Feldes folgt y: ' + loc.w);
  assert.ok(Math.abs(loc.h - 4.4 * sx) < 0.05);
  assert.ok(Math.abs(loc.size - Math.round(11 * Math.min(sx, sy) * 10) / 10) < 0.01);
  assert.equal(out[0].rot, undefined);
});

test('Bild: Kennung und Anpassung überleben Hin und zurück, ohne Bild bleibt die Fläche leer', () => {
  const id = '01900000-0000-7000-8000-000000000001';
  const base = { key: 'image', x: 0, y: 0, w: 210, h: 297, visible: true };
  const k = L.toKern([{ ...base, id: 'a', asset: id, fit: 'cover' }, { ...base, id: 'b' }], []);
  assert.equal(k[0].type, 'image');
  assert.equal(k[0].asset, id);
  assert.equal(k[1].asset, undefined);
  const back = L.toElements(k);
  assert.deepEqual([back[0].key, back[0].asset, back[0].fit], ['image', id, 'cover']);
  assert.deepEqual([back[1].key, back[1].asset, back[1].fit], ['image', undefined, undefined]);
});

test('Größte Schrift: auf ganzen Blättern 72 pt, auf Etiketten 40 pt (wie labelMaxPt)', () => {
  assert.equal(L.maxPt({ w: 148, h: 210 }), 72);
  assert.equal(L.maxPt({ w: 105, h: 148 }), 40);
  const big = [{ key: 'name', x: 0, y: 0, w: 100, h: 20, size: 36, visible: true }];
  assert.equal(L.scaleElements(big, { w: 210, h: 297 }, { w: 297, h: 420 })[0].size, 50.9);
});

test('Eingepasstes Bild: der QR-Code bleibt auf dem Schild, auch in anderer Blattform (wie scaleLayout)', async () => {
  const { readFile } = await import('node:fs/promises');
  const cases = JSON.parse(await readFile(new URL('../../../internal/web/testdata/label_image_scale.json', import.meta.url), 'utf8'));
  for (const c of cases) {
    const [w, h] = c.from, [x, y, qw, qh] = c.qr;
    const out = L.scaleElements([{ key: 'image', id: 'b', fit: c.fit, x: 0, y: 0, w, h, visible: true }, { key: 'qr', x, y, w: qw, h: qh, visible: true }], { w, h }, { w: c.to[0], h: c.to[1] });
    [c.image, c.want].forEach((want, i) => ['x', 'y', 'w', 'h'].forEach((k, j) => assert.ok(Math.abs(out[i][k] - want[j]) < 0.021, c.name + ' ' + out[i].key + '.' + k + ': ' + out[i][k])));
  }
});

test('Anderes Bild oder andere Anpassung: der QR-Code bleibt an derselben Stelle des sichtbaren Bilds', () => {
  const box = { x: 0, y: 0, w: 210, h: 297 };
  assert.deepEqual(L.shownRect(box, 1, 'contain'), { x: 0, y: 43.5, w: 210, h: 210 });
  assert.deepEqual(L.shownRect(box, 1, 'cover'), { x: -43.5, y: 0, w: 297, h: 297 });
  assert.deepEqual(L.shownRect(box, 1, 'fill'), box);
  assert.deepEqual(L.shownRect(box, 0, 'contain'), box); // noch kein Bild
  const on = [{ id: 'q', type: 'lqr', x: 105, y: 148.5, w: 42, h: 42 }, { id: 't', type: 'lfield', x: 8, y: 150, w: 100, h: 7 }, { id: 'u', type: 'lbox', x: 0, y: 290, w: 10, h: 5 }];
  // vorher füllte das Bild die Seite, jetzt ist es quadratisch: Mitte bei 0,6 / 0,5707, Größe nach der kürzeren Seite (bleibt 210)
  assert.deepEqual(L.followImage(on.slice(0, 2), box, L.shownRect(box, 1, 'contain'), box), [{ id: 'q', x: 105, y: 142.35, w: 42, h: 42 }]);
  assert.deepEqual(L.followImage(on, box, box, box), []);
  // „Füllen“ mit breitem Bild: Der QR-Code bliebe außerhalb des Blatts, er muss ganz in der Fläche liegen
  const wide = L.followImage([{ id: 'q', type: 'lqr', x: 150, y: 140, w: 17, h: 17 }], L.shownRect(box, 1600 / 600, 'contain'), L.shownRect(box, 1600 / 600, 'cover'), box)[0];
  assert.ok(wide.x >= 0 && wide.y >= 0 && wide.x + wide.w <= 210 && wide.y + wide.h <= 297, JSON.stringify(wide));
  assert.equal(wide.w, wide.h);
});

test('Bildtausch: Mit dem alten Bild kommt auch die alte Größe des QR-Codes wieder, Umwege summieren sich nicht', () => {
  const box = { x: 0, y: 0, w: 210, h: 297 }, a4 = 877 / 1241, quer = 2.85;
  const start = { id: 'q', type: 'lqr', x: 119.7, y: 110.1, w: 75.4, h: 75.4 };
  const go = (steps, reload) => {
    let q = { ...start }, memo = {}, from = box, small = null;
    for (const [ratio, fit] of steps) {
      if (reload) memo = {};
      const to = L.shownRect(box, ratio, fit);
      const m = L.followImage([q], from, to, box, memo)[0];
      if (m) q = { ...q, ...m };
      from = to; small = L.smallQR(memo);
    }
    return { q, small };
  };
  const near = (a, b) => ['x', 'y', 'w', 'h'].forEach((d) => assert.ok(Math.abs(a[d] - b[d]) < 0.12, d + ': ' + JSON.stringify(a)));
  const once = go([[a4, 'contain'], [quer, 'contain']]);
  assert.ok(once.q.w > 20 && once.q.w < 40, 'auf dem Querbild: ' + once.q.w);
  assert.deepEqual(once.small, { mm: Math.round(once.q.w), full: 75 });
  // zurück, auch nach mehreren Fehlgriffen und nach dem erneuten Öffnen der Seite
  for (const reload of [false, true]) {
    const back = go([[a4, 'contain'], [quer, 'contain'], [3.5, 'contain'], [quer, 'contain'], [a4, 'contain']], reload);
    near(back.q, start);
    assert.equal(back.small, null);
  }
  // „Füllen“ rückt den QR-Code an den Rand; „Einpassen“ holt ihn zurück. Nie größer als auf der leeren Fläche.
  const cover = go([[quer, 'contain'], [quer, 'cover']]);
  assert.ok(cover.q.w <= 75.5 && cover.q.x + cover.q.w <= 210.01, JSON.stringify(cover.q));
  near(go([[quer, 'contain'], [quer, 'cover'], [quer, 'contain'], [0, 'contain']]).q, start);
  // von Hand verschoben: Das gilt als neue Ausgangslage
  const memo = {}, to = L.shownRect(box, quer, 'contain');
  const m = L.followImage([start], box, to, box, memo)[0];
  const moved = L.followImage([{ ...start, ...m, x: 5 }], to, box, box, memo)[0];
  assert.ok(moved.x < 5.1 && Math.abs(moved.w - 75.4) < 0.1, JSON.stringify(moved));
  // von Hand vergrößert: wächst danach nicht über die frühere Größe hinaus
  const again = {};
  L.followImage([start], box, to, box, again);
  const big = L.followImage([{ ...start, ...m, w: 50, h: 50 }], to, box, box, again)[0];
  assert.ok(Math.abs(big.w - 75.4) < 0.1, JSON.stringify(big));
});

test('Bildtausch: Nach „Rückgängig“ gilt die Ausgangslage zum wiederhergestellten Stand', () => {
  const box = { x: 0, y: 0, w: 210, h: 297 }, pano = 2.85, memo = {};
  const [fit, cover, fill] = ['contain', 'cover', 'fill'].map((f) => L.shownRect(box, pano, f));
  const q0 = { id: 'q', type: 'lqr', x: 5, y: 140, w: 17, h: 17 };
  const step = (q, from, to, m) => ({ ...q, ...L.followImage([q], from, to, box, m)[0] });
  const inCover = step(q0, fit, cover, memo); // geklemmt am linken Rand
  assert.equal(inCover.x, 0);
  step(inCover, cover, fit, memo); // „Einpassen“, danach rückgängig: wieder inCover
  const direct = step(q0, fit, fill, {});
  assert.deepEqual(step(inCover, cover, fill, memo), direct);
  // ganz zurück und über eine Handverschiebung hinweg zurück
  assert.deepEqual(step(q0, fit, fill, memo), direct);
  const hand = { ...inCover, x: 100 };
  step(hand, cover, fit, memo);
  assert.deepEqual(step(inCover, cover, fill, memo), direct);
  // Hinweis nur für den heutigen Stand: Objekt nicht mehr da
  step(q0, fit, L.shownRect(box, 12, 'contain'), memo);
  assert.ok(L.smallQR(memo));
  L.followImage([], fit, cover, box, memo);
  assert.equal(L.smallQR(memo), null);
});

test('Bildtausch: Der Hinweis auf den kleinen QR-Code gilt auch nach „Rückgängig“ und „Wiederholen“', () => {
  const box = { x: 0, y: 0, w: 210, h: 297 }, memo = {}, start = { id: 'q', type: 'lqr', x: 119.7, y: 110.1, w: 75.4, h: 75.4 };
  const pano = L.shownRect(box, 2.85, 'contain'), a4 = L.shownRect(box, 877 / 1241, 'contain');
  const small = { ...start, ...L.followImage([start], box, pano, box, memo, '|contain', 'pano|contain')[0] };
  const hint = L.smallQR(memo);
  assert.ok(hint && hint.mm < 40);
  L.followImage([small], pano, a4, box, memo, 'pano|contain', 'a4|contain');
  assert.equal(L.smallQR(memo), null);
  assert.deepEqual(L.smallNow([small], memo, 'pano|contain'), hint); // rückgängig: wieder klein
  assert.equal(L.smallNow([start], memo, '|contain'), null); // ganz zurück
  assert.equal(L.smallNow([{ ...small, x: small.x + 5 }], memo, 'pano|contain'), null); // von Hand verschoben
  assert.equal(L.smallNow([{ ...small, hidden: true }], memo, 'pano|contain'), null);
});

test('Bildtausch: Schnelle Änderungen hintereinander – die ältere Anfrage überholt die jüngere nicht', () => {
  const img = { id: 'b', asset: 'alt', fit: 'contain' }, wait = [], done = [];
  const change = L.imageChanges(() => img, (asset, cb) => wait.push([asset, cb]), (cur, p, before, after) => { done.push([p, before, after]); Object.assign(img, p); });
  const answer = (i, v) => wait.splice(i, 1)[0][1](v);
  change('b', { fit: 'cover' });
  change('b', { fit: 'fill' });
  answer(1, 2); answer(1, 2); // die jüngere wird zuerst fertig
  answer(0, 2); answer(0, 2);
  assert.deepEqual(done, [[{ fit: 'fill' }, 2, 2]]);
  assert.equal(wait.length, 0);
  // ein eben gewähltes Bild geht durch die nächste Anpassung nicht verloren
  change('b', { asset: 'neu' });
  change('b', { fit: 'contain' });
  assert.deepEqual(wait.map((w) => w[0]), ['alt', 'alt']);
  answer(0, 2); answer(0, 2); assert.deepEqual(wait.map((w) => w[0]), ['neu', 'neu']);
  answer(0, 3); answer(0, 3);
  assert.deepEqual(done[1], [{ asset: 'neu', fit: 'contain' }, 2, 3]);
  assert.equal(done.length, 2);
  // währenddessen das Bild rückgängig gemacht: mit dem Verhältnis des wirklichen Bilds
  change('b', { fit: 'cover' });
  img.asset = 'alt';
  answer(0, 3); answer(0, 3);
  assert.equal(done.length, 2);
  answer(0, 2); answer(0, 2);
  assert.deepEqual(done[2], [{ fit: 'cover' }, 2, 2]);
});

test('Pfeiltasten bewegen Etikettenobjekte in Schritten von 0,1 mm', async () => {
  const { readFileSync } = await import('node:fs');
  const src = readFileSync(new URL('./pdh-designer-label.js', import.meta.url), 'utf8');
  assert.match(src, /K\.create\([^\n]*step: 0\.1[ ,}]/);
});

test('Text einpassen: gleicher Umbruch und gleiche Größe wie im Druck (label_fit.go)', async () => {
  const { readFile } = await import('node:fs/promises');
  const cases = JSON.parse(await readFile(new URL('../../../internal/web/testdata/label_fit.json', import.meta.url), 'utf8'));
  assert.ok(cases.length >= 20);
  for (const c of cases) {
    const f = L.fitText(c, c.text);
    assert.deepEqual(f.lines, c.want.lines, c.name);
    assert.ok(Math.abs(f.size - c.want.size) < 0.001, c.name);
    assert.equal(f.cut, c.want.cut, c.name);
  }
});

test('Kleinste Schrift übersteht Hin und Zurück und das Umrechnen', () => {
  const list = els();
  list[1].minsize = 7; list[5].minsize = 6; list[5].lines = 3;
  const back = L.toElements(L.toKern(list, []));
  assert.equal(back[1].minsize, 7);
  assert.equal(back[5].minsize, 6);
  assert.equal(back[5].lines, 3);
  assert.ok(!('minsize' in back[2]));
  const half = L.scaleElements(list, { w: 62, h: 29 }, { w: 31, h: 14.5 });
  assert.equal(half[1].size, 7);
  assert.equal(half[1].minsize, 7);
});
