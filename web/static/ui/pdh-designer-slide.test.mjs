// Logiktests der Folien-Umsetzung (ohne Browser): node --test web/static/ui/pdh-designer-slide.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const S = createRequire(import.meta.url)('./pdh-designer-slide.js');

const def = () => ({
  schema: 1, format: { size: 'A4', orientation: 'L', w: 320, h: 180 }, outputs: ['screen'],
  masters: [{ key: 'standard', margin: 0, header: [], footer: [], bg: '#000000', fg: '#d0d0d0', font: 'system' }],
  pages: [{ master: 'standard', body: [
    { type: 'text', id: 'titel', name: 'Titel', x: 16, y: 12, w: 288, h: 30, runs: [{ text: 'Titel', para: 'p', b: true }], style: { size: 36, align: 'C', valign: 'middle', fg: '#ffffff' } },
    { type: 'text', id: 'einfach', x: 16, y: 50, w: 100, h: 20, text: 'Hallo {title}', style: { size: 20 } },
    { type: 'box', id: 'kasten', x: 10, y: 80, w: 50, h: 20, style: { bg: '#2f6fed', border: 1, border_color: '#ffffff', radius: 2 } },
    { type: 'line', id: 'linie', x: 10, y: 110, w: 100, h: 0, style: { border: 0.6, border_color: '#ff0000' } },
    { type: 'image', id: 'bild', x: 170, y: 54, w: 136, h: 112, asset: '01a18200-0000-7000-8000-0000000000ab', fit: 'cover', alt: 'Bild' },
    { type: 'image', id: 'logo', x: 0, y: 0, w: 30, h: 10, field: 'logo' },
    { type: 'clock', id: 'uhr', x: 220, y: 8, w: 92, h: 18, field: 'time_s', style: { size: 24, align: 'R' } },
    { type: 'field', id: 'feld', x: 0, y: 120, w: 40, h: 8, text: 'Firma', field: 'company' },
  ] }],
});

test('Maße: pt wird mm, Linie nimmt Randfarbe und -breite als Farbe und Stärke', () => {
  const k = S.toKernDoc(def());
  const body = k.pages[0].body;
  const titel = body.find((o) => o.id === 'titel');
  assert.equal(titel.type, 'stext');
  assert.equal(titel.style.size, Math.round(36 * S.PT * 100) / 100);
  assert.equal(titel.style.align, 'center');
  const linie = body.find((o) => o.id === 'linie');
  assert.equal(linie.type, 'line');
  assert.equal(linie.style.fg, '#ff0000');
  assert.equal(linie.style.border, 0.6);
  assert.equal(body.find((o) => o.id === 'kasten').type, 'rect');
  assert.equal(body.find((o) => o.id === 'kasten').style.borderColor, '#ffffff');
  assert.equal(body.find((o) => o.id === 'uhr').format, 'time_s');
});

test('Fremde Objekte (Firmenlogo, Feld) bleiben unverändert erhalten', () => {
  const d = def();
  const k = S.toKernDoc(d);
  assert.equal(k.pages[0].body.find((o) => o.id === 'logo').type, 'keep');
  assert.equal(k.pages[0].body.find((o) => o.id === 'feld').type, 'keep');
  const out = S.toDef(d, k, { bg: '#000000', fg: '#d0d0d0', font: 'system' });
  assert.deepEqual(out.pages[0].body.find((o) => o.id === 'logo'), d.pages[0].body.find((o) => o.id === 'logo'));
  assert.deepEqual(out.pages[0].body.find((o) => o.id === 'feld'), d.pages[0].body.find((o) => o.id === 'feld'));
});

test('Hin und zurück ändert nichts Wesentliches', () => {
  const d = def();
  const out = S.toDef(d, S.toKernDoc(d), { bg: '#000000', fg: '#d0d0d0', font: 'system' });
  const get = (doc, id) => doc.pages[0].body.find((o) => o.id === id);
  // Einfacher Text bleibt ein einfacher Text (Platzhalter bleiben in text), gestalteter bleibt gestaltet.
  assert.equal(get(out, 'einfach').text, 'Hallo {title}');
  assert.equal(get(out, 'einfach').runs, undefined);
  assert.deepEqual(get(out, 'titel').runs, get(d, 'titel').runs);
  assert.equal(get(out, 'titel').style.size, 36);
  assert.equal(get(out, 'titel').style.align, 'C');
  assert.equal(get(out, 'titel').style.valign, 'middle');
  assert.equal(get(out, 'kasten').style.border_color, '#ffffff');
  assert.equal(get(out, 'kasten').style.border, 1);
  assert.equal(get(out, 'linie').style.border_color, '#ff0000');
  assert.equal(get(out, 'linie').style.border, 0.6);
  assert.equal(get(out, 'bild').asset, '01a18200-0000-7000-8000-0000000000ab');
  assert.equal(get(out, 'bild').fit, 'cover');
  assert.equal(get(out, 'uhr').field, 'time_s');
  assert.equal(get(out, 'uhr').style.align, 'R');
  assert.equal(out.masters[0].bg, '#000000');
});

test('Objekte werden in die Folie geschoben (der Server verlangt x + Breite <= Breite)', () => {
  const k = S.toKernDoc(def());
  const o = k.pages[0].body.find((x) => x.id === 'kasten');
  o.x = 300; o.y = -5; o.w = 50;
  const out = S.toDef(def(), k, {});
  const e = out.pages[0].body.find((x) => x.id === 'kasten');
  assert.ok(e.x + e.w <= 320 && e.x >= 0 && e.y >= 0);
});

test('Master: Hintergrund, Schriftfarbe und Schrift kommen aus den Master-Angaben', () => {
  const k = S.toKernDoc(def());
  const out = S.toDef(def(), k, { bg: '#112233', fg: '#ffeeaa', font: 'serif' });
  assert.equal(out.masters[0].bg, '#112233');
  assert.equal(out.masters[0].fg, '#ffeeaa');
  assert.equal(out.masters[0].font, 'serif');
});

test('Kontrast: Schwarz auf Weiß 21, Grau auf Grau kaum', () => {
  assert.ok(S.contrast('#000000', '#ffffff') > 20);
  assert.ok(S.contrast('#777777', '#808080') < 3);
  assert.equal(S.contrast('rot', '#ffffff'), 21); // ungültig: keine Warnung
});

test('Ein einziger schlichter Absatz wird wieder zu text, gestaltete bleiben runs', () => {
  const d = def();
  const k = S.toKernDoc(d);
  const o = k.pages[0].body.find((x) => x.id === 'einfach');
  o.sruns = [{ text: 'Neu', para: 'p' }];
  let e = S.toDef(d, k, {}).pages[0].body.find((x) => x.id === 'einfach');
  assert.equal(e.text, 'Neu'); assert.equal(e.runs, undefined);
  o.sruns = [{ text: 'Neu', para: 'li' }];
  e = S.toDef(d, k, {}).pages[0].body.find((x) => x.id === 'einfach');
  assert.equal(e.text, undefined); assert.equal(e.runs[0].para, 'li');
});
