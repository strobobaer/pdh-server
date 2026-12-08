// Verhalten von pdh-image.js mit gespielten Browser-Teilen (Aufruf: node image_dom.js <pdh-image.js>).
'use strict';
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');
const MB = 1048576;
// Felder aus der vm-Welt haben andere Array-Prototypen: nach Inhalt vergleichen
assert.deepStrictEqual = (a, b, m) => assert.strictEqual(JSON.stringify(a), JSON.stringify(b), m);

function makeWin() {
  const w = { PDH_BOOT: { upload: { edge: 2560, quality: 85, skipBytes: MB, maxFileMB: 20, maxTotalMB: 60 } }, PDH_LOCALE: 'de-DE' };
  w.pdhT = s => s;
  w.statuses = []; w.errors = [];
  w.setGlobalStatus = (k, t) => w.statuses.push(k + ':' + t);
  w.showGlobalError = (m, d) => w.errors.push(m + '|' + d);
  w.canvases = [];
  w.bigBlob = false; // toBlob liefert ein größeres Ergebnis als das Original
  w.File = class File {
    constructor(parts, name, o) { this.size = parts.reduce((n, p) => n + (p.size || 0), 0); this.name = name; this.type = (o && o.type) || ''; this.lastModified = (o && o.lastModified) || 1; }
    // die ersten Bytes (head) – daran erkennt pdh-image.js das Format
    slice(a, b) { const h = this.head || new Uint8Array(0); return { arrayBuffer: async () => h.slice(a, b).buffer }; }
  };
  w.bitmapOpts = []; w.closed = 0; w.canvasFails = false;
  w.Event = class Event { constructor(t, o) { this.type = t; this.bubbles = !!(o && o.bubbles); this.stopped = false; } stopImmediatePropagation() { this.stopped = true; } };
  w.DataTransfer = class DataTransfer { constructor() { const arr = []; this.files = arr; this.items = { add: f => arr.push(f) }; } };
  // gibt die Zielgröße zurück, wenn resizeWidth/resizeHeight verlangt sind (wie der Browser)
  w.createImageBitmap = async (f, o) => {
    if (f.broken) throw new Error('kaputt');
    if (w.failResize && o && o.resizeWidth) { w.bitmapOpts.push(o); throw new Error('Verkleinern beim Dekodieren nicht möglich'); }
    w.bitmapOpts.push(o || null);
    const rs = o && o.resizeWidth;
    return { width: rs ? o.resizeWidth : f.w, height: rs ? o.resizeHeight : f.h, close() { w.closed++; } };
  };
  const listeners = [];
  w.document = {
    addEventListener(t, fn, cap) { listeners.push({ t, fn, cap }); },
    createElement() {
      const c = { width: 0, height: 0, ops: [], getContext() { if (w.canvasFails) throw new Error('Leinwand'); return { set fillStyle(v) { c.ops.push('fill:' + v); }, fillRect() { c.ops.push('rect'); }, drawImage(b, x, y, ww, hh) { c.ops.push('draw:' + ww + 'x' + hh); } }; },
        toBlob(cb, type, q) { c.dims = c.width + 'x' + c.height; c.type = type; c.q = q; cb({ size: w.bigBlob ? (w.blobSize || 99 * MB) : Math.round(c.width * c.height * 0.2) }); } };
      w.canvases.push(c); return c;
    },
  };
  w.submit = form => { const ev = { target: form, prevented: false, preventDefault() { this.prevented = true; } }; for (const l of listeners) if (l.t === 'submit') l.fn(ev); return ev.prevented; };
  // ein <input type=file>, das change an die Dokument-Fänger und danach an seine eigenen Handler gibt
  w.input = function (attrs, files) {
    const el = { tagName: 'INPUT', type: 'file', files, handlers: [], value: 'x', attrs: attrs || {}, calls: [],
      getAttribute(n) { return n in this.attrs ? String(this.attrs[n]) : null; },
      hasAttribute(n) { return n in this.attrs; },
      addEventListener(t, fn) { this.handlers.push(fn); },
      dispatchEvent(ev) {
        ev.target = el;
        for (const l of listeners) if (l.t === 'change' && l.cap) { l.fn(ev); if (ev.stopped) return true; }
        for (const h of el.handlers) h(ev);
        return true;
      } };
    el.handlers.push(() => el.calls.push([...el.files].map(f => f.name)));
    return el;
  };
  w.window = w;
  return w;
}
function load(path) {
  const w = makeWin();
  vm.runInNewContext(fs.readFileSync(path, 'utf8'), w);
  return w;
}
// JPEG-Kopf mit Abmessungen (SOF0), auf Wunsch mit Exif (Drehung orient)
function jpegHead(wd, ht, o) {
  const out = [0xFF, 0xD8];
  if (o && (o.exif || o.orient)) {
    const orient = o.orient || 1;
    // TIFF (Little Endian): Kopf, 1 Eintrag Orientation
    const tiff = [0x49, 0x49, 0x2A, 0, 8, 0, 0, 0, 1, 0, 0x12, 0x01, 3, 0, 1, 0, 0, 0, orient, 0, 0, 0, 0, 0, 0, 0];
    const body = [0x45, 0x78, 0x69, 0x66, 0, 0, ...tiff];
    out.push(0xFF, 0xE1, (body.length + 2) >> 8, (body.length + 2) & 255, ...body);
  }
  out.push(0xFF, 0xC0, 0, 11, 8, ht >> 8, ht & 255, wd >> 8, wd & 255, 1, 1, 0x11, 0);
  out.push(0xFF, 0xDA);
  return Uint8Array.from(out);
}
const bytes = (...a) => Uint8Array.from(a.flatMap(x => typeof x === 'string' ? [...x].map(c => c.charCodeAt(0)) : [x]));
// HEIC-Kopf: ftyp, dann (mit Abmessungen) meta → iprp → ipco → ispe (+ irot); o.noDims = ohne meta
const u32 = n => [(n >>> 24) & 255, (n >>> 16) & 255, (n >>> 8) & 255, n & 255];
const box = (type, ...parts) => { const p = parts.flat(); return [...u32(8 + p.length), ...[...type].map(c => c.charCodeAt(0)), ...p]; };
function heicHead(wd, ht, o) {
  const compat = o.compat || [];
  const ftyp = box('ftyp', [...(o.brand || 'heic')].map(c => c.charCodeAt(0)), [0, 0, 0, 0], ...compat.map(c => [...c].map(x => x.charCodeAt(0))));
  if (o.noDims || !wd) return Uint8Array.from(ftyp);
  // Eigenschaften (1-basiert): 1 Vorschau-ispe, 2 Vorschau-irot (Bild 2), 3 ispe des Hauptbilds (Bild 1), 4 irot des Hauptbilds
  const props = [box('ispe', [0, 0, 0, 0], u32(160), u32(120)), box('irot', [o.thumbIrot ? 1 : 0]), box('ispe', [0, 0, 0, 0], u32(wd), u32(ht))];
  const main = [3];
  if (o.irot) { props.push(box('irot', [o.irot])); main.push(4); }
  const ent = (id, list) => [0, id, list.length, ...list];
  const ipma = box('ipma', [0, 0, 0, 0], u32(2), ent(2, [1, 2]), ent(1, main));
  const pitm = box('pitm', [0, 0, 0, 0], [0, o.primary || 1]);
  const iprp = o.noIpma ? box('iprp', box('ipco', ...props)) : box('iprp', box('ipco', ...props), ipma);
  const meta = box('meta', [0, 0, 0, 0], pitm, iprp);
  return Uint8Array.from([...ftyp, ...meta]);
}
const mk = (name, type, size, wd, ht, o) => {
  const f = new (makeWin().File)([{ size }], name, { type }); f.w = wd; f.h = ht; o = o || {};
  const ext = ((/\.([a-z0-9]+)$/i.exec(name) || [])[1] || '').toLowerCase();
  let magic = o.magic;
  if (!magic) magic = type === 'image/jpeg' || (!type && /^jpe?g$/.test(ext)) ? 'jpeg' : type === 'image/png' || ext === 'png' ? 'png'
    : type === 'image/heic' ? 'heic' : type === 'application/pdf' ? 'pdf' : 'other';
  f.head = magic === 'jpeg' ? jpegHead(wd || 1, ht || 1, o) : magic === 'png' ? bytes(0x89, 'PNG', 13, 10, 26, 10)
    : magic === 'heic' ? heicHead(wd, ht, o) : magic === 'pdf' ? bytes('%PDF-1.7') : bytes('????????');
  return f;
};
const tick = () => new Promise(r => setImmediate(r));

(async () => {
  const path = process.argv[2];

  // --- prepare ---
  let w = load(path);
  let big = mk('IMG_1.jpeg', 'image/jpeg', 6 * MB, 4000, 3000);
  let small = mk('klein.jpg', 'image/jpeg', 500 * 1024, 4000, 3000);
  let pdf = mk('plan.pdf', 'application/pdf', 5 * MB);
  let gif = mk('a.gif', 'image/gif', 3 * MB, 100, 100);
  let r = await w.pdhImage.prepare([big, small, pdf, gif]);
  assert.deepStrictEqual(r.errors, []);
  assert.strictEqual(r.files.length, 4);
  assert.strictEqual(r.files[0].name, 'IMG_1.jpg', 'Endung wird jpg');
  assert.strictEqual(r.files[0].type, 'image/jpeg');
  assert.ok(r.files[0].size < big.size, 'kleiner');
  assert.strictEqual(r.files[1], small, 'unter 1 MB unverändert');
  assert.strictEqual(r.files[2], pdf, 'PDF unverändert');
  assert.strictEqual(r.files[3], gif, 'GIF unverändert');
  assert.strictEqual(r.shrunk, 1);
  let c = w.canvases[0];
  assert.strictEqual(c.dims, '2560x1920', 'längste Kante 2560');
  assert.strictEqual(c.type, 'image/jpeg'); assert.strictEqual(c.q, 0.85);
  assert.strictEqual(w.canvases.length, 1, 'nur das große Bild wird gezeichnet');

  // Hochformat
  w = load(path);
  r = await w.pdhImage.prepare([mk('h.jpg', 'image/jpeg', 4 * MB, 3000, 4000)]);
  assert.strictEqual(w.canvases[0].dims, '1920x2560');
  // schon kleiner als 2560: nicht vergrößern
  w = load(path);
  await w.pdhImage.prepare([mk('m.jpg', 'image/jpeg', 2 * MB, 2000, 1000)]);
  assert.strictEqual(w.canvases[0].dims, '2000x1000');
  // PNG, WebP, GIF, SVG: nie umgewandelt (kein Bild gezeichnet), auch nicht groß
  w = load(path);
  const png = mk('shot.png', 'image/png', 3 * MB, 3000, 2000), webp = mk('s.webp', 'image/webp', 3 * MB, 3000, 2000), svg = mk('a.svg', 'image/svg+xml', 3 * MB);
  r = await w.pdhImage.prepare([png, webp, svg]);
  assert.strictEqual(r.files[0], png); assert.strictEqual(r.files[1], webp); assert.strictEqual(r.files[2], svg);
  assert.strictEqual(r.shrunk, 0); assert.strictEqual(w.canvases.length, 0);
  // PNG ohne Typ, nur an der Endung: ebenfalls unverändert
  r = await w.pdhImage.prepare([mk('x.PNG', '', 3 * MB, 3000, 2000)]);
  assert.strictEqual(r.shrunk, 0);
  // HEIC, das der Browser dekodiert: wie JPEG
  r = await w.pdhImage.prepare([mk('IMG_9.HEIC', 'image/heic', 5 * MB, 4032, 3024)]);
  assert.strictEqual(r.shrunk, 1); assert.strictEqual(r.files[0].name, 'IMG_9.jpg');
  // Typ fehlt: nach Endung erkannt
  w = load(path);
  r = await w.pdhImage.prepare([mk('IMG.JPG', '', 3 * MB, 3000, 2000)]);
  assert.strictEqual(r.shrunk, 1);
  // Ergebnis nicht kleiner: Original bleibt
  w = load(path); w.bigBlob = true;
  let orig = mk('g.jpg', 'image/jpeg', 2 * MB, 2000, 1000);
  r = await w.pdhImage.prepare([orig]);
  assert.strictEqual(r.files[0], orig); assert.strictEqual(r.shrunk, 0);
  // nicht lesbar: Original; aber über der Grenze trotzdem abgelehnt
  w = load(path);
  let bad = mk('b.jpg', 'image/jpeg', 3 * MB, 1, 1); bad.broken = true;
  let bad2 = mk('c.jpg', 'image/jpeg', 21 * MB, 1, 1); bad2.broken = true;
  r = await w.pdhImage.prepare([bad, bad2]);
  assert.deepStrictEqual(r.files, [bad]);
  assert.strictEqual(r.errors.length, 1);

  // --- Grenzen und Meldungen ---
  w = load(path);
  let huge = mk('film.pdf', 'application/pdf', 8.4 * MB * 3, 0, 0); // 25,2 MB
  r = await w.pdhImage.prepare([huge, pdf]);
  assert.deepStrictEqual(r.files, [pdf]);
  assert.strictEqual(r.errors.length, 1);
  assert.ok(/film\.pdf: Datei zu groß \(25,2 MB\) – höchstens 20 MB je Datei\./.test(r.errors[0]), r.errors[0]);
  // eigene Grenze je Feld
  r = await w.pdhImage.prepare([mk('x.pdf', 'application/pdf', 6 * MB)], { maxFileMB: 5 });
  assert.strictEqual(r.files.length, 0); assert.ok(/höchstens 5 MB/.test(r.errors[0]));
  // zusammen
  r = await w.pdhImage.prepare([1, 2, 3, 4].map(i => mk('d' + i + '.pdf', 'application/pdf', 18 * MB)));
  assert.strictEqual(r.files.length, 3); assert.strictEqual(r.errors.length, 1);
  assert.ok(/Zusammen zu groß .* höchstens 60 MB auf einmal/.test(r.errors[0]), r.errors[0]);
  // failText
  // 413 vom PDH nennt die Grenzen aus der Antwort, eine fremde (nginx) keine Zahl
  const pdhRes = { headers: { get: n => ({ 'X-PDH-Max-File-MB': '20', 'X-PDH-Max-Total-MB': '60' })[n] || null } };
  assert.ok(/höchstens 20 MB je Datei, zusammen höchstens 60 MB/.test(w.pdhImage.failText(413, [], pdhRes)));
  const foreign = w.pdhImage.failText(413, ['a.jpg'], { headers: { get: () => null } });
  assert.ok(/für den Server zu groß/.test(foreign) && !/\d MB/.test(foreign) && /a\.jpg/.test(foreign), foreign);
  assert.ok(/für den Server zu groß/.test(w.pdhImage.failText(413)));
  assert.strictEqual(w.pdhImage.failText(500), '');
  // report
  w.pdhImage.report({ files: [], errors: ['a: zu groß'], shrunk: 0 });
  assert.strictEqual(w.errors.length, 1);

  // --- Fänger ---
  // großes Foto: erst nach dem Verkleinern ein change mit den neuen Dateien
  w = load(path);
  let el = w.input({ accept: 'image/*' }, [mk('f.jpg', 'image/jpeg', 6 * MB, 4000, 3000), mk('p.pdf', 'application/pdf', MB)]);
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  assert.deepStrictEqual(el.calls, [], 'Handler wartet auf das Verkleinern');
  await tick(); await tick();
  assert.deepStrictEqual(el.calls, [['f.jpg', 'p.pdf']].map(a => a), 'Handler genau einmal, mit den verkleinerten Dateien');
  assert.ok(el.files[0].size < 6 * MB);
  assert.ok(w.statuses.some(s => /Bilder verkleinert/.test(s)));
  // weitere Änderung später läuft wieder durch den Fänger
  el.files = [mk('g.jpg', 'image/jpeg', 6 * MB, 4000, 3000)];
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  await tick(); await tick();
  assert.strictEqual(el.calls.length, 2);
  // kleine Datei und PDF: sofort, ohne Verzögerung
  w = load(path);
  el = w.input({ accept: 'image/*,.pdf' }, [mk('k.jpg', 'image/jpeg', 100 * 1024, 100, 100)]);
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  assert.strictEqual(el.calls.length, 1, 'kleine Dateien gehen synchron durch');
  // data-no-shrink und fremde accept-Liste: unberührt
  el = w.input({ accept: 'image/*', 'data-no-shrink': '' }, [mk('f.jpg', 'image/jpeg', 6 * MB, 4000, 3000)]);
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  assert.strictEqual(el.calls.length, 1); assert.strictEqual(el.files[0].size, 6 * MB);
  el = w.input({ accept: '.zip' }, [mk('b.zip', 'application/zip', 30 * MB)]);
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  assert.strictEqual(el.calls.length, 1);
  // alles zu groß: Meldung, Feld leer, kein change
  el = w.input({}, [mk('riesig.pdf', 'application/pdf', 30 * MB)]);
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  await tick(); await tick();
  assert.strictEqual(el.calls.length, 0); assert.strictEqual(el.value, '');
  assert.ok(w.errors.some(e => /riesig\.pdf: Datei zu groß \(30,0 MB\)/.test(e)), w.errors.join('\n'));
  // data-max-mb am Feld
  el = w.input({ 'data-max-mb': '5' }, [mk('s.pdf', 'application/pdf', 6 * MB)]);
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  await tick(); await tick();
  assert.strictEqual(el.calls.length, 0);
  // ein zu großes neben einem guten: das gute geht weiter
  el = w.input({}, [mk('riesig.pdf', 'application/pdf', 30 * MB), mk('ok.pdf', 'application/pdf', MB)]);
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  await tick(); await tick();
  assert.deepStrictEqual(el.calls, [['ok.pdf']]);
  // Wettlauf: erst großes Foto, gleich danach eine kleine Datei – nur die jüngste Auswahl zählt
  w = load(path);
  el = w.input({ accept: 'image/*' }, [mk('alt.jpg', 'image/jpeg', 6 * MB, 4000, 3000)]);
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  el.files = [mk('neu.jpg', 'image/jpeg', 100 * 1024, 100, 100)];
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  await tick(); await tick(); await tick();
  assert.deepStrictEqual(el.calls, [['neu.jpg']], 'die alte Aufbereitung darf die neue Auswahl nicht überschreiben');
  // Absenden während der Aufbereitung wird angehalten, danach geht es
  w = load(path);
  el = w.input({ accept: 'image/*' }, [mk('f.jpg', 'image/jpeg', 6 * MB, 4000, 3000)]);
  const form = { querySelectorAll: () => [el] };
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  assert.strictEqual(w.submit(form), true, 'Absenden während des Verkleinerns angehalten');
  await tick(); await tick();
  assert.strictEqual(w.submit(form), false, 'danach erlaubt');
  // zu große Kantenlänge bleibt nicht unverändert, auch wenn das Ergebnis nicht kleiner ist
  w = load(path); w.bigBlob = true; w.blobSize = 3 * MB;
  r = await w.pdhImage.prepare([mk('k.jpg', 'image/jpeg', 2 * MB, 3000, 2000)]);
  assert.strictEqual(r.shrunk, 1);

  // --- Korrekturrunde 2 ---
  const pdfs = n => [...Array(n)].map((_, i) => mk('d' + i + '.pdf', 'application/pdf', 18 * MB));
  // Gesamtgrenze je Feld: data-max-total-mb (Anhangsdienst 60), sonst 63 (nginx 64 minus Rumpf)
  w = load(path);
  el = w.input({ 'data-max-total-mb': '60' }, pdfs(4));
  el.dispatchEvent(new w.Event('change', { bubbles: true })); await tick(); await tick();
  assert.ok(w.errors.some(e => /höchstens 60 MB auf einmal/.test(e)), w.errors.join('\n'));
  w = load(path);
  el = w.input({}, pdfs(4)); // 72 MB, Feld ohne Anhangsdienst: 63 MB
  el.dispatchEvent(new w.Event('change', { bubbles: true })); await tick(); await tick();
  assert.ok(w.errors.some(e => /höchstens 63 MB auf einmal/.test(e)), w.errors.join('\n'));
  assert.deepStrictEqual(el.calls, [['d0.pdf', 'd1.pdf', 'd2.pdf']]);
  w = load(path);
  el = w.input({ 'data-max-total-mb': '100' }, pdfs(4)); // erlaubt: ein eigener Server nimmt mehr
  el.dispatchEvent(new w.Event('change', { bubbles: true })); await tick(); await tick();
  assert.strictEqual(el.calls.length, 1, 'geht nach der Inhaltsprüfung durch');
  assert.strictEqual(w.pdhImage.totalFor(w.input({}, [])), 63 * MB);
  // normales Formular: die Dateien der anderen Dateifelder zählen mit
  const fa = w.input({}, [mk('a.pdf', 'application/pdf', 30 * MB)]), fb = w.input({}, [mk('b.pdf', 'application/pdf', 1 * MB)]);
  const frm = { querySelectorAll: () => [fa, fb] }; fa.form = frm; fb.form = frm;
  assert.strictEqual(w.pdhImage.totalFor(fb), 33 * MB, 'Rest des Formulars nach dem anderen Feld');
  // genau 60 MB zusammen: erlaubt
  w = load(path);
  const three = () => [1, 2, 3].map(i => mk('p' + i + '.pdf', 'application/pdf', 20 * MB));
  el = w.input({ 'data-max-total-mb': '60' }, three());
  el.dispatchEvent(new w.Event('change', { bubbles: true })); await tick(); await tick();
  assert.strictEqual(el.calls.length, 1);

  // data-no-shrink + eigene Grenze: nicht verkleinert, aber geprüft; ohne Grenze unberührt
  w = load(path);
  el = w.input({ accept: 'image/*', 'data-no-shrink': '', 'data-max-mb': '8' }, [mk('wand.jpg', 'image/jpeg', 6 * MB, 3840, 2160)]);
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  assert.strictEqual(el.calls.length, 1, '6 MB unter der Grenze: unverändert durch'); assert.strictEqual(el.files[0].size, 6 * MB);
  assert.strictEqual(w.canvases.length, 0);
  el = w.input({ accept: 'image/*', 'data-no-shrink': '', 'data-max-mb': '5' }, [mk('wand.jpg', 'image/jpeg', 6 * MB, 3840, 2160)]);
  el.dispatchEvent(new w.Event('change', { bubbles: true })); await tick(); await tick();
  assert.strictEqual(el.calls.length, 0); assert.strictEqual(el.value, '');
  assert.ok(w.errors.some(e => /höchstens 5 MB/.test(e)));
  assert.strictEqual(w.canvases.length, 0, 'auch dann nicht gezeichnet');

  // failText mit Dateinamen
  w = load(path);
  assert.ok(/für den Server zu groß.*a\.jpg, b\.pdf/.test(w.pdhImage.failText(413, [{ name: 'a.jpg' }, 'b.pdf'])), w.pdhImage.failText(413, ['a.jpg', 'b.pdf']));

  // ohne DataTransfer: Original durchreichen, keine Erfolgsmeldung
  w = load(path); delete w.DataTransfer;
  const orig6 = mk('f.jpg', 'image/jpeg', 6 * MB, 4000, 3000);
  el = w.input({ accept: 'image/*' }, [orig6]);
  el.dispatchEvent(new w.Event('change', { bubbles: true })); await tick(); await tick();
  assert.strictEqual(el.calls.length, 1); assert.strictEqual(el.files[0], orig6, 'Original weitergegeben');
  assert.ok(!w.statuses.some(s => /Bilder verkleinert/.test(s)), 'keine Erfolgsmeldung');
  assert.strictEqual(w.statuses[w.statuses.length - 1], 'ok:Bereit', 'Statusleiste zurückgesetzt');
  // ohne DataTransfer, aber eine Datei abgelehnt: Meldung und leeres Feld
  el = w.input({}, [mk('riesig.pdf', 'application/pdf', 30 * MB), mk('ok.pdf', 'application/pdf', MB)]);
  el.dispatchEvent(new w.Event('change', { bubbles: true })); await tick(); await tick();
  assert.strictEqual(el.calls.length, 0); assert.strictEqual(el.value, '');
  assert.ok(w.errors.some(e => /riesig\.pdf/.test(e)));

  // überholte Aufbereitung: Statusleiste wird aufgeräumt (neue Auswahl ohne Arbeit / leer)
  w = load(path);
  el = w.input({ accept: 'image/*' }, [mk('alt.jpg', 'image/jpeg', 6 * MB, 4000, 3000)]);
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  el.files = [mk('neu.jpg', 'image/jpeg', 100 * 1024, 100, 100)];
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  assert.strictEqual(w.statuses[w.statuses.length - 1], 'ok:Bereit', 'nach neuer Auswahl ohne Arbeit nicht mehr „wird verkleinert“');
  await tick(); await tick(); await tick();
  w = load(path);
  el = w.input({ accept: 'image/*' }, [mk('alt.jpg', 'image/jpeg', 6 * MB, 4000, 3000)]);
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  el.files = [];
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  assert.strictEqual(w.statuses[w.statuses.length - 1], 'ok:Bereit', 'auch bei leerer Auswahl');

  // --- Korrekturrunde 3 ---
  // Format am Inhalt: PNG mit Endung .jpg und Typ image/jpeg bleibt ein PNG; JPEG-Inhalt unter anderem Namen wird verkleinert
  w = load(path);
  const fakeJpg = mk('foto.jpg', 'image/jpeg', 5 * MB, 4000, 3000, { magic: 'png' });
  r = await w.pdhImage.prepare([fakeJpg]);
  assert.strictEqual(r.files[0], fakeJpg); assert.strictEqual(r.shrunk, 0); assert.strictEqual(w.canvases.length, 0);
  r = await w.pdhImage.prepare([mk('shot.png', 'image/png', 5 * MB, 4000, 3000, { magic: 'jpeg' })]);
  assert.strictEqual(r.shrunk, 1, 'JPEG-Inhalt zählt, auch mit falscher Endung'); assert.strictEqual(r.files[0].name, 'shot.jpg');
  // HEIC-Marken: heic, heix, hevc, heim, heis ja (Haupt- oder verträgliche Marke); mif1 allein und avif nein
  for (const brand of ['heic', 'heix', 'hevc', 'heim', 'heis']) {
    w = load(path);
    r = await w.pdhImage.prepare([mk('a.heic', 'image/heic', 4 * MB, 4000, 3000, { brand })]);
    assert.strictEqual(r.shrunk, 1, brand);
  }
  w = load(path);
  r = await w.pdhImage.prepare([mk('a.avif', 'image/avif', 4 * MB, 4000, 3000, { magic: 'heic', brand: 'avif' })]);
  assert.strictEqual(r.shrunk, 0, 'avif bleibt');
  // Browser kann HEIC nicht lesen: Original geht durch
  w = load(path);
  const heic = mk('a.heic', 'image/heic', 4 * MB, 4000, 3000); heic.broken = true;
  r = await w.pdhImage.prepare([heic]);
  assert.strictEqual(r.files[0], heic); assert.strictEqual(r.shrunk, 0);

  // Dekodieren in Zielgröße: Maße aus dem JPEG-Kopf, bei Drehung (Exif 6) vertauscht
  w = load(path);
  await w.pdhImage.prepare([mk('q.jpg', 'image/jpeg', 6 * MB, 4000, 3000)]);
  const o1 = w.bitmapOpts[0];
  assert.ok(o1 && o1.resizeWidth === 2560 && o1.resizeHeight === 1920 && o1.resizeQuality === 'high' && o1.imageOrientation === 'from-image', JSON.stringify(o1));
  w = load(path);
  await w.pdhImage.prepare([mk('h.jpg', 'image/jpeg', 6 * MB, 4000, 3000, { orient: 6 })]);
  const o2 = w.bitmapOpts[0];
  assert.ok(o2.resizeWidth === 1920 && o2.resizeHeight === 2560, 'Drehung vertauscht Breite und Höhe: ' + JSON.stringify(o2));
  // schon klein genug: nicht verkleinert dekodiert
  w = load(path);
  await w.pdhImage.prepare([mk('k.jpg', 'image/jpeg', 2 * MB, 2000, 1000)]);
  assert.ok(!w.bitmapOpts[0].resizeWidth);
  // über 50 Megapixel: Original ohne Dekodieren
  w = load(path);
  const mp = mk('pano.jpg', 'image/jpeg', 12 * MB, 9000, 6000);
  r = await w.pdhImage.prepare([mp]);
  assert.strictEqual(r.files[0], mp); assert.strictEqual(w.bitmapOpts.length, 0); assert.strictEqual(w.canvases.length, 0);
  // Bild wird freigegeben, auch wenn die Leinwand scheitert (Original bleibt)
  w = load(path); w.canvasFails = true;
  const cf = mk('c.jpg', 'image/jpeg', 6 * MB, 4000, 3000);
  r = await w.pdhImage.prepare([cf]);
  assert.strictEqual(r.files[0], cf); assert.strictEqual(w.closed, 1, 'bitmap.close() im finally');

  // Metadaten: wird die neue Fassung nicht kleiner, zählt sie trotzdem, wenn das Original Exif/GPS trägt
  w = load(path); w.bigBlob = true; w.blobSize = 3 * MB;
  const withExif = mk('e.jpg', 'image/jpeg', 2 * MB, 2000, 1000, { exif: true });
  r = await w.pdhImage.prepare([withExif]);
  assert.strictEqual(r.shrunk, 1, 'mit Exif: neu codierte Fassung'); assert.notStrictEqual(r.files[0], withExif);
  w = load(path); w.bigBlob = true;
  const noExif = mk('n.jpg', 'image/jpeg', 2 * MB, 2000, 1000);
  r = await w.pdhImage.prepare([noExif]);
  assert.strictEqual(r.files[0], noExif, 'ohne Exif: Original');

  // eine neue Auswahl bricht noch nicht begonnene Dateien der alten ab
  w = load(path);
  const files3 = [1, 2, 3].map(i => mk('p' + i + '.jpg', 'image/jpeg', 6 * MB, 4000, 3000));
  r = await w.pdhImage.prepare(files3, { cancel: () => w.canvases.length >= 1 }); // nach der ersten Datei überholt
  assert.strictEqual(w.canvases.length, 1, 'nur die begonnene Datei wurde bearbeitet');
  // über den Fänger: neue Auswahl, solange die alte noch arbeitet
  w = load(path);
  el = w.input({ accept: 'image/*' }, [1, 2, 3].map(i => mk('a' + i + '.jpg', 'image/jpeg', 6 * MB, 4000, 3000)));
  el.dispatchEvent(new w.Event('change', { bubbles: true }));
  el.files = [mk('neu.pdf', 'application/pdf', 100)];
  el.dispatchEvent(new w.Event('change', { bubbles: true })); // synchron: die alte Aufbereitung hat noch nichts gezeichnet
  await tick(); await tick(); await tick(); await tick();
  assert.strictEqual(w.canvases.length, 0, 'die überholte Aufbereitung zeichnet nichts mehr');

  // Statusleiste: „Bereit“ und „Keine Fehler“ laufen über pdhT
  w = load(path); w.pdhT = s => '[' + s + ']';
  el = w.input({ accept: 'image/*' }, [mk('f.jpg', 'image/jpeg', 6 * MB, 4000, 3000)]);
  el.dispatchEvent(new w.Event('change', { bubbles: true })); await tick(); await tick(); await tick();
  assert.ok(w.statuses.some(s => s === 'ok:[Bilder verkleinert]'), w.statuses.join('|'));

  // --- Korrekturrunde 4 ---
  // HEIF: mif1 allein reicht nicht; als verträgliche Marke zählt heic
  w = load(path);
  const mif = mk('a.heic', 'image/heic', 4 * MB, 4000, 3000, { brand: 'mif1' });
  r = await w.pdhImage.prepare([mif]);
  assert.strictEqual(r.files[0], mif, 'mif1 allein bleibt');
  r = await w.pdhImage.prepare([mk('b.heic', 'image/heic', 4 * MB, 4000, 3000, { brand: 'mif1', compat: ['mif1', 'heic'] })]);
  assert.strictEqual(r.shrunk, 1, 'heic unter den verträglichen Marken');
  r = await w.pdhImage.prepare([mk('c.heic', 'image/heic', 4 * MB, 4000, 3000, { brand: 'mif1', compat: ['avif', 'miaf'] })]);
  assert.strictEqual(r.shrunk, 0);
  // Inhaltsprüfung unabhängig vom Typ: JPEG mit application/pdf wird verkleinert; ab 40 MB nicht geprüft
  w = load(path);
  r = await w.pdhImage.prepare([mk('scan.pdf', 'application/pdf', 6 * MB, 4000, 3000, { magic: 'jpeg' })]);
  assert.strictEqual(r.shrunk, 1, 'JPEG-Inhalt trotz Typ pdf'); assert.strictEqual(r.files[0].name, 'scan.jpg');
  r = await w.pdhImage.prepare([mk('x.bin', 'application/octet-stream', 6 * MB, 4000, 3000, { magic: 'jpeg' })]);
  assert.strictEqual(r.shrunk, 1);
  // Speicher ohne bekannte Abmessungen: nie dekodieren, egal wie klein die Datei ist (Original geht durch)
  w = load(path);
  const h14 = mk('k.heic', 'image/heic', 14 * MB, 4000, 3000, { noDims: true });
  r = await w.pdhImage.prepare([h14]); assert.strictEqual(r.files[0], h14); assert.strictEqual(w.bitmapOpts.length, 0, 'HEIC ohne ispe: nicht dekodiert');
  // JPEG ohne lesbare Maße (SOF nicht im Kopf): ebenso
  const noSof = (n) => { const f = mk('n.jpg', 'image/jpeg', n * MB, 4000, 3000); f.head = Uint8Array.from([0xFF, 0xD8, 0xFF, 0xDA]); return f; };
  const ns10 = noSof(10); r = await w.pdhImage.prepare([ns10, noSof(16)]); assert.strictEqual(r.files[0], ns10); assert.strictEqual(w.bitmapOpts.length, 0);
  // HEIC mit ispe: Maße gelesen (das größte Bild zählt, nicht die Vorschau), in Zielgröße dekodiert
  w = load(path);
  r = await w.pdhImage.prepare([mk('i.heic', 'image/heic', 14 * MB, 4000, 3000)]);
  assert.strictEqual(r.shrunk, 1); const oh = w.bitmapOpts[0];
  assert.ok(oh.resizeWidth === 2560 && oh.resizeHeight === 1920, 'Zielgröße aus ispe: ' + JSON.stringify(oh));
  assert.deepStrictEqual(w.pdhImage.parseHeif(mk('p.heic', 'image/heic', MB, 4000, 3000).head), { w: 4000, h: 3000, orient: 1, meta: false });
  // irot 90°: Breite und Höhe vertauscht
  w = load(path);
  await w.pdhImage.prepare([mk('r.heic', 'image/heic', 6 * MB, 4000, 3000, { irot: 1 })]);
  const oi = w.bitmapOpts[0]; assert.ok(oi.resizeWidth === 1920 && oi.resizeHeight === 2560, JSON.stringify(oi));
  // HEIC über 50 MP laut ispe: Original ohne Dekodieren
  w = load(path);
  const hbig = mk('b.heic', 'image/heic', 12 * MB, 9000, 6000);
  r = await w.pdhImage.prepare([hbig]); assert.strictEqual(r.files[0], hbig); assert.strictEqual(w.bitmapOpts.length, 0);
  // Verkleinern beim Dekodieren scheitert: Original, kein zweiter, voller Versuch
  w = load(path); w.failResize = true;
  const fr = mk('r.jpg', 'image/jpeg', 6 * MB, 8000, 6000);
  r = await w.pdhImage.prepare([fr]);
  assert.strictEqual(r.files[0], fr); assert.strictEqual(w.bitmapOpts.length, 1, 'nur der Versuch in Zielgröße');
  // über 50 MP mit Metadaten: Original
  w = load(path);
  const mpx = mk('pano.jpg', 'image/jpeg', 12 * MB, 9000, 6000, { exif: true });
  r = await w.pdhImage.prepare([mpx]); assert.strictEqual(r.files[0], mpx); assert.strictEqual(w.bitmapOpts.length, 0);

  // „Bereit“ überschreibt keine Größen- oder Verkleinert-Meldung
  w = load(path);
  w.pdhImage.report({ files: [], errors: ['a: zu groß'], shrunk: 0 }); w.statuses.length = 0;
  w.pdhImage.idle(); assert.deepStrictEqual(w.statuses, [], 'nach einer Größenmeldung kein „Bereit“');
  w = load(path);
  w.pdhImage.report({ files: [], errors: [], shrunk: 1 }); w.statuses.length = 0;
  w.pdhImage.idle(); assert.deepStrictEqual(w.statuses, [], 'nach „Bilder verkleinert“ kein „Bereit“');
  await w.pdhImage.prepare([]); w.pdhImage.idle(); assert.strictEqual(w.statuses[w.statuses.length - 1], 'ok:Bereit', 'neue Arbeit hebt die Sperre auf');

  // Fehler in der Aufbereitung: Feld frei (kein pdhBusy), Original geht durch
  w = load(path);
  w.showGlobalError = () => { throw new Error('Meldung scheitert'); };
  el = w.input({}, [mk('riesig.pdf', 'application/pdf', 30 * MB)]);
  const form4 = { querySelectorAll: () => [el] };
  el.dispatchEvent(new w.Event('change', { bubbles: true })); await tick(); await tick(); await tick();
  assert.strictEqual(w.submit(form4), false, 'Absenden nicht mehr angehalten');
  assert.deepStrictEqual(el.calls, [['riesig.pdf']], 'Original durchgereicht');

  // begin(): alte Antwort leert eine neuere Auswahl nicht
  w = load(path);
  el = w.input({ accept: '.pdf' }, [mk('a.pdf', 'application/pdf', 10)]);
  el.dispatchEvent(new w.Event('change', { bubbles: true })); // pdhGen = 1
  const tok = w.pdhImage.begin(el);
  assert.deepStrictEqual(tok.sent.map(f => f.name), ['a.pdf']);
  el.files = [mk('b.pdf', 'application/pdf', 10)]; el.value = 'neu';
  el.dispatchEvent(new w.Event('change', { bubbles: true })); // neue Auswahl
  assert.strictEqual(tok.current(), false); tok.clear(); assert.strictEqual(el.value, 'neu');
  const tok2 = w.pdhImage.begin(el); const tok3 = w.pdhImage.begin(el);
  assert.strictEqual(tok2.current(), false, 'neuere Anfrage überholt'); tok3.clear(); assert.strictEqual(el.value, '');
  // --- Korrekturrunde 5 ---
  // Die gewandelte Datei überschreitet eine Grenze, die das Original einhält: das Original wird tatsächlich weitergegeben
  w = load(path); w.bigBlob = true; // Ergebnis 99 MB
  const exifOrig = mk('gps.jpg', 'image/jpeg', 2 * MB, 2000, 1000, { exif: true });
  el = w.input({ accept: 'image/*' }, [exifOrig]);
  el.dispatchEvent(new w.Event('change', { bubbles: true })); await tick(); await tick(); await tick();
  assert.strictEqual(el.calls.length, 1); assert.strictEqual(el.files[0], exifOrig, 'das Original geht an das Feld weiter');
  r = await w.pdhImage.prepare([exifOrig]); assert.strictEqual(r.files[0], exifOrig); assert.strictEqual(r.shrunk, 0); assert.deepStrictEqual(r.errors, []);
  // Original zu groß, gewandelte Datei passt: die gewandelte gilt
  w = load(path);
  r = await w.pdhImage.prepare([mk('riesig.jpg', 'image/jpeg', 25 * MB, 4000, 3000)]);
  assert.strictEqual(r.shrunk, 1); assert.deepStrictEqual(r.errors, []);
  // Restbudget 0 ist ein gültiger Wert
  w = load(path);
  assert.strictEqual(w.pdhImage.needsWork([mk('x.pdf', 'application/pdf', 2 * MB)], 20 * MB, 0), true, 'nichts mehr frei: Arbeit nötig');
  r = await w.pdhImage.prepare([mk('x.pdf', 'application/pdf', 2 * MB)], { maxTotalMB: 0 });
  assert.strictEqual(r.files.length, 0); assert.ok(/Zusammen zu groß/.test(r.errors[0]), r.errors[0]);
  const fx = w.input({}, [mk('a.pdf', 'application/pdf', 63 * MB)]), fy = w.input({}, [mk('b.pdf', 'application/pdf', 2 * MB)]);
  const frm0 = { querySelectorAll: () => [fx, fy] }; fx.form = frm0; fy.form = frm0;
  assert.strictEqual(w.pdhImage.totalFor(fy), 0);
  fy.dispatchEvent(new w.Event('change', { bubbles: true })); await tick(); await tick();
  assert.strictEqual(fy.calls.length, 0, 'bei Restbudget 0 geht nichts durch'); assert.ok(w.errors.some(e => /Zusammen zu groß/.test(e)), w.errors.join('\n'));
  // letzte Prüfung vor dem Absenden: die Summe aller Dateien des Formulars
  w = load(path);
  const sa = w.input({}, [mk('a.pdf', 'application/pdf', 40 * MB)]), sb = w.input({}, [mk('b.pdf', 'application/pdf', 30 * MB)]);
  assert.strictEqual(w.submit({ querySelectorAll: () => [sa, sb] }), true, 'zusammen 70 MB: nicht absenden');
  assert.ok(w.errors.some(e => /Zusammen zu groß \(70,0 MB\) – höchstens 63 MB/.test(e)), w.errors.join('\n'));
  const sc = w.input({}, [mk('c.pdf', 'application/pdf', 40 * MB)]), sd = w.input({}, [mk('d.pdf', 'application/pdf', 20 * MB)]);
  assert.strictEqual(w.submit({ querySelectorAll: () => [sc, sd] }), false, '60 MB: erlaubt');
  // checkForm für native Absender (form.submit() löst kein submit-Ereignis aus)
  w = load(path);
  const formOf = (...els) => ({ querySelectorAll: () => els });
  assert.strictEqual(w.pdhImage.checkForm(formOf(w.input({ 'data-max-mb': '8' }, [mk('a.jpg', 'image/jpeg', 9 * MB, 100, 100)]))), false, 'Einzelgrenze');
  assert.ok(w.errors.some(e => /höchstens 8 MB je Datei/.test(e)), w.errors.join('\n'));
  assert.strictEqual(w.pdhImage.checkForm(formOf(w.input({ 'data-max-total-mb': '60' }, [mk('a.pdf', 'application/pdf', 61 * MB)]))), false, 'Gesamtgrenze 60');
  assert.strictEqual(w.pdhImage.checkForm(formOf(w.input({ 'data-max-mb': '8' }, [mk('a.jpg', 'image/jpeg', 7 * MB, 100, 100)]))), true);
  assert.strictEqual(w.pdhImage.checkForm(formOf(w.input({}, [mk('a.pdf', 'application/pdf', 63 * MB)]))), true, 'Vorgabe 63');
  assert.strictEqual(w.pdhImage.checkForm(formOf(w.input({}, [mk('a.pdf', 'application/pdf', 64 * MB)]))), false);
  assert.strictEqual(w.pdhImage.checkForm(formOf(w.input({ accept: '.zip' }, [mk('sicherung.zip', 'application/zip', 100 * MB)]))), true, 'andere Dateiarten ohne eigene Grenze bleiben unberührt');
  const busy = w.input({}, []); busy.pdhBusy = true;
  assert.strictEqual(w.pdhImage.checkForm(formOf(busy)), false, 'Feld arbeitet noch');

  // --- Korrekturrunde 6 ---
  // HEIC: nur Eigenschaften des Hauptbilds (pitm/ipma). Die Vorschau hat eine eigene Drehung, das Hauptbild keine
  w = load(path);
  await w.pdhImage.prepare([mk('t.heic', 'image/heic', 6 * MB, 4000, 3000, { thumbIrot: true })]);
  const ot = w.bitmapOpts[0]; assert.ok(ot.resizeWidth === 2560 && ot.resizeHeight === 1920, 'Drehung der Vorschau zählt nicht: ' + JSON.stringify(ot));
  assert.deepStrictEqual(w.pdhImage.parseHeif(mk('t.heic', 'image/heic', MB, 4000, 3000, { thumbIrot: true }).head), { w: 4000, h: 3000, orient: 1, meta: false });
  // Hauptbild mit eigener Drehung: vertauscht
  assert.strictEqual(w.pdhImage.parseHeif(mk('t.heic', 'image/heic', MB, 4000, 3000, { irot: 1, thumbIrot: true }).head).orient, 6);
  // Zuordnung nicht eindeutig (kein ipma, oder Hauptbild unbekannt): Maße unbekannt, Original geht durch
  for (const o of [{ noIpma: true }, { primary: 7 }]) {
    w = load(path);
    const un = mk('u.heic', 'image/heic', 6 * MB, 4000, 3000, o);
    r = await w.pdhImage.prepare([un]);
    assert.strictEqual(r.files[0], un, JSON.stringify(o)); assert.strictEqual(w.bitmapOpts.length, 0);
  }
  // Meldung zur Gesamtgrenze nennt die beteiligten Dateien (bis zu 10)
  w = load(path);
  r = await w.pdhImage.prepare([1, 2, 3, 4].map(i => mk('d' + i + '.pdf', 'application/pdf', 18 * MB)));
  assert.ok(/Zusammen zu groß .*höchstens 60 MB auf einmal\. \(d1\.pdf, d2\.pdf, d3\.pdf, d4\.pdf\)/.test(r.errors[0]), r.errors[0]);
  const many = [...Array(14)].map((_, i) => mk('n' + (i + 1) + '.pdf', 'application/pdf', 5 * MB));
  r = await w.pdhImage.prepare(many);
  assert.ok(/\(n1\.pdf, n2\.pdf, n3\.pdf, n4\.pdf, n5\.pdf, n6\.pdf, n7\.pdf, n8\.pdf, n9\.pdf, n10\.pdf, …\)/.test(r.errors[0]), r.errors[0]);
  w = load(path);
  const q1 = w.input({}, [mk('x.pdf', 'application/pdf', 40 * MB)]), q2 = w.input({}, [mk('y.pdf', 'application/pdf', 30 * MB)]);
  w.submit({ querySelectorAll: () => [q1, q2] });
  assert.ok(w.errors.some(e => /\(x\.pdf, y\.pdf\)/.test(e)), w.errors.join('\n'));
  console.log('ok');
})().catch(e => { console.error(e); process.exit(1); });
