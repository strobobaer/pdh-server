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
  };
  w.Event = class Event { constructor(t, o) { this.type = t; this.bubbles = !!(o && o.bubbles); this.stopped = false; } stopImmediatePropagation() { this.stopped = true; } };
  w.DataTransfer = class DataTransfer { constructor() { const arr = []; this.files = arr; this.items = { add: f => arr.push(f) }; } };
  w.createImageBitmap = async f => { if (f.broken) throw new Error('kaputt'); return { width: f.w, height: f.h, close() {} }; };
  const listeners = [];
  w.document = {
    addEventListener(t, fn, cap) { listeners.push({ t, fn, cap }); },
    createElement() {
      const c = { width: 0, height: 0, ops: [], getContext() { return { set fillStyle(v) { c.ops.push('fill:' + v); }, fillRect() { c.ops.push('rect'); }, drawImage(b, x, y, ww, hh) { c.ops.push('draw:' + ww + 'x' + hh); } }; },
        toBlob(cb, type, q) { c.dims = c.width + 'x' + c.height; c.type = type; c.q = q; cb({ size: w.bigBlob ? 99 * MB : Math.round(c.width * c.height * 0.2) }); } };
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
const mk = (name, type, size, wd, ht) => { const f = new (makeWin().File)([{ size }], name, { type }); f.w = wd; f.h = ht; return f; };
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
  // PNG: weißer Grund vor dem Zeichnen, Name .jpg
  w = load(path);
  r = await w.pdhImage.prepare([mk('shot.png', 'image/png', 3 * MB, 3000, 2000)]);
  assert.deepStrictEqual(w.canvases[0].ops.slice(0, 2), ['fill:#fff', 'rect']);
  assert.strictEqual(r.files[0].name, 'shot.jpg');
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
  assert.ok(/höchstens 20 MB je Datei, zusammen höchstens 60 MB/.test(w.pdhImage.failText(413)));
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
  w = load(path); w.bigBlob = true;
  r = await w.pdhImage.prepare([mk('k.jpg', 'image/jpeg', 2 * MB, 3000, 2000)]);
  assert.strictEqual(r.shrunk, 1);
  console.log('ok');
})().catch(e => { console.error(e); process.exit(1); });
