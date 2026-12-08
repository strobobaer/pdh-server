/* Fotos vor dem Hochladen verkleinern (0.82.127).
   - Nur Fotos ab 1 MB: JPEG (an den Magic Bytes FF D8 FF erkannt) und HEIC/HEIF (ftyp heic/heix/mif1/hevc).
     Längste Kante höchstens 2560 px, JPEG mit Qualität 85 %, Ausrichtung (EXIF) beachtet, GPS und übrige
     Metadaten fallen weg. Maßgeblich ist der Inhalt, nicht Typ oder Endung: ein PNG namens .jpg bleibt ein PNG.
     PNG, GIF, WebP, SVG, PDF, andere Dokumente und kleine Fotos bleiben unverändert. Wird ein JPEG beim
     Neucodieren nicht kleiner, bleibt das Original – außer es trägt Metadaten (EXIF/GPS): dann gilt die
     neu codierte Fassung, damit der Standort wegfällt. HEIC wird immer nach JPEG gewandelt; kann der Browser
     es nicht lesen, geht das Original unverändert durch (der Server entscheidet).
   - Speicher: Abmessungen kommen aus dem JPEG-Kopf; der Browser dekodiert gleich in der Zielgröße
     (createImageBitmap mit resizeWidth/resizeHeight). Fotos über 50 Megapixel oder 40 MB gehen ohne
     Dekodieren als Original weiter.
   - Zu große Dateien (je Datei, zusammen) werden mit einer klaren Meldung ausgenommen.
   - Ein Fänger auf Dokumentebene (change, Erfassungsphase) wirkt auf jedes <input type=file>, dessen
     accept leer ist oder Bilder/PDF nennt. data-no-shrink: nie verkleinern (mit data-max-mb oder
     data-max-total wird die Grenze trotzdem geprüft). data-max-mb ändert die Grenze je Datei (20 MB),
     data-max-total die Gesamtgrenze (Felder mit uploadFiles: 60 MB, sonst 64 MB wie nginx).
   Grenzen und Texte kommen aus pdh-boot (upload, t). Keine Vorlagen-Syntax in dieser Datei. */
(function (win) {
  'use strict';
  var doc = win.document;
  var MB = 1048576;
  var boot = (win.PDH_BOOT && win.PDH_BOOT.upload) || {};
  var EDGE = boot.edge || 2560;
  var QUALITY = (boot.quality || 85) / 100;
  var SKIP = boot.skipBytes || MB;
  var MAXFILE = (boot.maxFileMB || 20) * MB;
  var MAXTOTAL = (boot.maxTotalMB || 60) * MB;
  var REQUEST = (boot.requestMB || 64) * MB; // was nginx je Anfrage durchlässt
  var MAX_PIXELS = 50e6; // darüber nicht dekodieren (Speicher)
  var MAX_DECODE_BYTES = 40 * MB;
  var HEAD_BYTES = 256 * 1024; // so weit wird der JPEG-Kopf (Abmessungen, EXIF) gelesen

  function T(s) { return typeof win.pdhT === 'function' ? win.pdhT(s) : s; }
  function fill(s, args) { var i = 0; return String(s).replace(/%s/g, function () { return args[i++]; }); }
  function mb(n) {
    var v = n / MB;
    try { return v.toLocaleString(win.PDH_LOCALE || 'de-DE', { minimumFractionDigits: 1, maximumFractionDigits: 1 }); }
    catch (e) { return v.toFixed(1); }
  }

  // --- Format am Inhalt erkennen ---------------------------------------------------------------
  function sniff(b) {
    if (b.length >= 3 && b[0] === 0xFF && b[1] === 0xD8 && b[2] === 0xFF) return 'jpeg';
    if (b.length >= 12 && b[4] === 0x66 && b[5] === 0x74 && b[6] === 0x79 && b[7] === 0x70) { // „ftyp“
      var brand = String.fromCharCode(b[8], b[9], b[10], b[11]);
      if (brand === 'heic' || brand === 'heix' || brand === 'mif1' || brand === 'hevc') return 'heic';
    }
    return 'other';
  }
  // Drehung (EXIF-Tag 0x0112) aus einem Exif-Block; 1 = keine
  function exifOrientation(b, t, end) {
    if (t + 8 > end || t + 8 > b.length) return 1;
    var le = b[t] === 0x49 && b[t + 1] === 0x49;
    if (!le && !(b[t] === 0x4D && b[t + 1] === 0x4D)) return 1;
    function u16(p) { return le ? b[p] | (b[p + 1] << 8) : (b[p] << 8) | b[p + 1]; }
    function u32(p) { return le ? (b[p] | (b[p + 1] << 8) | (b[p + 2] << 16) | (b[p + 3] << 24)) >>> 0 : ((b[p] << 24) | (b[p + 1] << 16) | (b[p + 2] << 8) | b[p + 3]) >>> 0; }
    var ifd = t + u32(t + 4);
    if (ifd + 2 > end || ifd + 2 > b.length) return 1;
    var n = u16(ifd);
    for (var i = 0; i < n; i++) {
      var e = ifd + 2 + i * 12;
      if (e + 12 > end || e + 12 > b.length) break;
      if (u16(e) === 0x0112) { var v = u16(e + 8); return v >= 1 && v <= 8 ? v : 1; }
    }
    return 1;
  }
  // Kopf eines JPEG lesen: Breite/Höhe (SOF), Drehung, Metadaten (Exif/XMP in APP1)
  function parseJpeg(b) {
    var o = { w: 0, h: 0, orient: 1, meta: false };
    var i = 2;
    while (i + 4 <= b.length) {
      if (b[i] !== 0xFF) { i++; continue; }
      var m = b[i + 1];
      if (m === 0xFF) { i++; continue; }
      if (m === 0xD8 || m === 0x01 || (m >= 0xD0 && m <= 0xD7)) { i += 2; continue; }
      if (m === 0xD9 || m === 0xDA) break; // Ende / Bilddaten: danach kommt kein Kopf mehr
      var len = (b[i + 2] << 8) | b[i + 3];
      if (len < 2) break;
      var s = i + 4;
      if (m === 0xE1) {
        o.meta = true;
        if (b[s] === 0x45 && b[s + 1] === 0x78 && b[s + 2] === 0x69 && b[s + 3] === 0x66) o.orient = exifOrientation(b, s + 6, i + 2 + len);
      }
      if (m >= 0xC0 && m <= 0xCF && m !== 0xC4 && m !== 0xC8 && m !== 0xCC) {
        o.h = (b[s + 1] << 8) | b[s + 2];
        o.w = (b[s + 3] << 8) | b[s + 4];
        break;
      }
      i += 2 + len;
    }
    return o;
  }
  // Kann es ein Foto sein, das Arbeit macht? (ohne Inhalt zu lesen: Größe und angegebener Typ)
  function candidate(f) {
    if (f.size < SKIP) return false;
    var t = String(f.type || '').toLowerCase();
    return !t || t === 'application/octet-stream' || /^image\//.test(t);
  }
  function readHead(f) {
    if (!f || typeof f.slice !== 'function') return Promise.reject(new Error('slice'));
    return f.slice(0, HEAD_BYTES).arrayBuffer().then(function (buf) { return new Uint8Array(buf); });
  }

  function decode(f, info) {
    if (typeof win.createImageBitmap !== 'function') return Promise.reject(new Error('createImageBitmap'));
    var plain = function () { return win.createImageBitmap(f, { imageOrientation: 'from-image' }).catch(function () { return win.createImageBitmap(f); }); };
    var s = info.w ? Math.min(1, EDGE / Math.max(info.w, info.h)) : 1;
    if (s >= 1) return plain();
    // gleich in der Zielgröße dekodieren (Maße nach der Drehung)
    var ow = info.orient >= 5 ? info.h : info.w, oh = info.orient >= 5 ? info.w : info.h;
    return win.createImageBitmap(f, { imageOrientation: 'from-image', resizeWidth: Math.max(1, Math.round(ow * s)),
      resizeHeight: Math.max(1, Math.round(oh * s)), resizeQuality: 'high' }).catch(plain);
  }

  // shrink: dekodieren, zeichnen, als JPEG kodieren; das Ergebnis ist die neue oder die alte Datei
  function shrink(f, fmt, info) {
    if (f.size > MAX_DECODE_BYTES || (info.w && info.h && info.w * info.h > MAX_PIXELS)) return Promise.resolve(f);
    var reduced = !!(info.w && Math.max(info.w, info.h) > EDGE);
    return decode(f, info).then(function (bmp) {
      var c;
      try { // das Bild wird in jedem Fall freigegeben, auch wenn die Leinwand einen Fehler wirft
        var s = Math.min(1, EDGE / Math.max(bmp.width, bmp.height));
        if (s < 1) reduced = true;
        c = doc.createElement('canvas');
        c.width = Math.max(1, Math.round(bmp.width * s));
        c.height = Math.max(1, Math.round(bmp.height * s));
        var g = c.getContext('2d');
        g.fillStyle = '#fff'; // JPEG kennt keinen durchsichtigen Grund
        g.fillRect(0, 0, c.width, c.height);
        g.drawImage(bmp, 0, 0, c.width, c.height);
      } finally {
        if (bmp && typeof bmp.close === 'function') bmp.close();
      }
      return new Promise(function (res) { c.toBlob(function (b) { c.width = c.height = 0; res(b); }, 'image/jpeg', QUALITY); });
    }).then(function (blob) {
      if (!blob) return f;
      // Original nur behalten, wenn es nicht größer wird, die Kantenlänge schon passt und kein Standort/EXIF drinsteckt
      if (fmt === 'jpeg' && blob.size >= f.size && !reduced && !info.meta) return f;
      var name = String(f.name || 'foto').replace(/\.[^.\/\\]*$/, '') + '.jpg';
      return new win.File([blob], name, { type: 'image/jpeg', lastModified: f.lastModified || Date.now() });
    });
  }

  // fit(file, noShrink): kleineres JPEG oder dieselbe Datei
  function fit(f, noShrink) {
    if (noShrink || !candidate(f)) return Promise.resolve(f);
    return readHead(f).then(function (b) {
      var fmt = sniff(b);
      if (fmt === 'other') return f; // PNG, WebP, GIF, PDF … auch mit falscher Endung
      return shrink(f, fmt, fmt === 'jpeg' ? parseJpeg(b) : { w: 0, h: 0, orient: 1, meta: false });
    }).catch(function () { return f; });
  }

  function tooBigFile(f, max) { return fill(T('Datei zu groß (%s MB) – höchstens %s MB je Datei.'), [mb(f.size), String(Math.round(max / MB))]); }
  function tooBigTotal(n, maxTotal) { return fill(T('Zusammen zu groß (%s MB) – höchstens %s MB auf einmal.'), [mb(n), String(Math.round(maxTotal / MB))]); }

  // needsWork(list, max, maxTotal, noShrink): lohnt sich Arbeit (prüfen, verkleinern oder ablehnen)?
  function needsWork(list, max, maxTotal, noShrink) {
    var total = 0;
    for (var i = 0; i < list.length; i++) {
      total += list[i].size;
      if ((!noShrink && candidate(list[i])) || list[i].size > max) return true;
    }
    return total > (maxTotal || MAXTOTAL);
  }

  // prepare(files, {maxFileMB, maxTotalMB, noShrink, cancel}) → Promise<{files, errors, shrunk}>
  // cancel(): true, sobald eine neuere Auswahl die Arbeit überholt hat – noch nicht begonnene Dateien entfallen
  function prepare(files, opts) {
    var list = Array.prototype.slice.call(files || []);
    var max = opts && opts.maxFileMB ? opts.maxFileMB * MB : MAXFILE;
    var maxTotal = opts && opts.maxTotalMB ? opts.maxTotalMB * MB : MAXTOTAL;
    var noShrink = !!(opts && opts.noShrink);
    var cancel = opts && typeof opts.cancel === 'function' ? opts.cancel : null;
    var out = [], errors = [], shrunk = 0, total = 0;
    var p = Promise.resolve();
    list.forEach(function (f) {
      p = p.then(function () { return cancel && cancel() ? null : fit(f, noShrink); }).then(function (g) {
        if (!g) return;
        if (g !== f) shrunk++;
        if (g.size > max) { errors.push(g.name + ': ' + tooBigFile(g, max)); return; }
        if (total + g.size > maxTotal) { errors.push(g.name + ': ' + tooBigTotal(total + g.size, maxTotal)); return; }
        total += g.size;
        out.push(g);
      });
    });
    return p.then(function () { return { files: out, errors: errors, shrunk: shrunk }; });
  }

  function ready(text) {
    if (typeof win.setGlobalStatus === 'function') win.setGlobalStatus('ok', text || T('Bereit'), 100, T('Keine Fehler'));
  }
  function report(r) {
    if (r.errors.length) {
      if (typeof win.showGlobalError === 'function') win.showGlobalError(r.errors[0], r.errors.join('\n'));
      else if (typeof win.alert === 'function') win.alert(r.errors.join('\n'));
    } else ready(r.shrunk ? T('Bilder verkleinert') : '');
  }
  // quiet: ohne vorherige „wird verkleinert“-Meldung nichts an der Statusleiste ändern
  function reportQuiet(r) {
    if (r.errors.length || r.shrunk) report(r);
  }

  // failText(status, names, res): übersetzter Satz für eine abgelehnte Antwort, mit den Dateinamen;
  // '' = kein Größenproblem. Kommt die 413 vom PDH (Kopfzeilen X-PDH-Max-File-MB / X-PDH-Max-Total-MB), nennt
  // der Satz die dort geltenden Grenzen; eine fremde 413 (nginx, Proxy) nennt keine Zahl, weil wir sie nicht kennen.
  function failText(status, names, res) {
    if (status !== 413) return '';
    var get = function (n) { return res && res.headers && typeof res.headers.get === 'function' ? res.headers.get(n) : null; };
    var f = get('X-PDH-Max-File-MB'), t = get('X-PDH-Max-Total-MB');
    var s = f && t
      ? fill(T('Die Datei ist zu groß für den Server – höchstens %s MB je Datei, zusammen höchstens %s MB.'), [f, t])
      : T('Die Datei ist für den Server zu groß. Bitte kleiner speichern oder den Administrator bitten, die Grenze zu erhöhen.');
    var n = Array.prototype.slice.call(names || []).map(function (x) { return x && x.name ? x.name : String(x); }).filter(Boolean);
    return n.length ? s + ' (' + n.join(', ') + ')' : s;
  }

  // skipped(res): Satz zu Dateien, die der Server wegen der Größe übersprungen hat (Kopfzeile X-PDH-Skipped); '' = keine
  function skipped(res) {
    var h = res && res.headers && typeof res.headers.get === 'function' ? res.headers.get('X-PDH-Skipped') : '';
    if (!h) return '';
    var names = h;
    try { names = decodeURIComponent(h.replace(/\+/g, ' ')); } catch (e) { names = h; }
    return fill(T('Nicht hochgeladen, weil zu groß: %s'), [names]);
  }

  function wanted(el) {
    var a = String(el.getAttribute('accept') || '').toLowerCase();
    return !a || /image\/|\.jpe?g|\.png|\.webp|\.pdf|application\/pdf/.test(a);
  }

  function idle() { ready(''); }

  // Gesamtgrenze je Feld: data-max-total; Felder, die über den Anhangsdienst hochladen (uploadFiles), 60 MB;
  // alle übrigen höchstens so viel, wie nginx durchlässt (64 MB)
  function totalFor(el) {
    var t = parseFloat(el.getAttribute('data-max-total'));
    if (t > 0) return t * MB;
    if (String(el.getAttribute('onchange') || '').indexOf('uploadFiles(') >= 0) return MAXTOTAL;
    return REQUEST;
  }

  function onChange(e) {
    var el = e.target;
    if (!el || el.tagName !== 'INPUT' || el.type !== 'file') return;
    if (el.pdhPrepared) { el.pdhPrepared = false; return; } // unser eigenes zweites change
    var gen = el.pdhGen = (el.pdhGen || 0) + 1; // jede neue Auswahl macht laufende Aufbereitungen dieses Feldes ungültig
    var was = el.pdhBusy; // eine überholte Aufbereitung hat die Statusleiste auf „wird verkleinert“ gestellt
    el.pdhBusy = false;
    var hasMax = parseFloat(el.getAttribute('data-max-mb')) > 0, hasTotal = parseFloat(el.getAttribute('data-max-total')) > 0;
    var noShrink = el.hasAttribute('data-no-shrink');
    // data-no-shrink: nie verkleinern; nur mit eigener Grenze (data-max-mb, data-max-total) wird sie trotzdem geprüft
    if (!wanted(el) || (noShrink && !hasMax && !hasTotal)) { if (was) idle(); return; }
    var list = Array.prototype.slice.call(el.files || []);
    if (!list.length) { if (was) idle(); return; }
    var max = hasMax ? parseFloat(el.getAttribute('data-max-mb')) * MB : MAXFILE;
    var maxTotal = totalFor(el);
    if (!needsWork(list, max, maxTotal, noShrink)) { if (was) idle(); return; }
    e.stopImmediatePropagation();
    el.pdhBusy = true; // das Absenden eines Formulars wartet, bis die Dateien fertig sind
    if (typeof win.setGlobalStatus === 'function') win.setGlobalStatus('busy', T('Bilder werden verkleinert …'), 40, '');
    prepare(list, { maxFileMB: max / MB, maxTotalMB: maxTotal / MB, noShrink: noShrink, cancel: function () { return el.pdhGen !== gen; } }).then(function (r) {
      if (el.pdhGen !== gen) return; // überholt
      el.pdhBusy = false;
      if (!r.files.length) { report(r); el.value = ''; return; }
      var applied = false;
      try {
        var dt = new win.DataTransfer();
        r.files.forEach(function (f) { dt.items.add(f); });
        el.files = dt.files;
        applied = true;
      } catch (err) { applied = false; }
      if (applied) report(r);
      else if (r.errors.length) { report(r); el.value = ''; return; } // ohne DataTransfer nichts Teilweises weitergeben
      else idle(); // nichts abgelehnt: die Originale gehen unverändert durch, ohne Erfolgsmeldung
      el.pdhPrepared = true;
      el.dispatchEvent(new win.Event('change', { bubbles: true }));
    });
  }

  // Ein Formular mit einem noch arbeitenden Dateifeld wird nicht abgeschickt (sonst gingen die Originale hoch)
  function onSubmit(e) {
    var f = e.target, els = f && f.querySelectorAll ? f.querySelectorAll('input[type=file]') : [];
    for (var i = 0; i < els.length; i++) {
      if (els[i].pdhBusy) {
        e.preventDefault();
        if (typeof win.setGlobalStatus === 'function') win.setGlobalStatus('busy', T('Bilder werden verkleinert …'), 40, '');
        return;
      }
    }
  }

  win.pdhImage = { fit: fit, prepare: prepare, report: reportQuiet, failText: failText, idle: idle, skipped: skipped, needsWork: needsWork, totalFor: totalFor, sniff: sniff, parseJpeg: parseJpeg };
  doc.addEventListener('change', onChange, true);
  doc.addEventListener('submit', onSubmit, true);
})(window);
