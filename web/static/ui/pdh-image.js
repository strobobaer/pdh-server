/* Fotos vor dem Hochladen verkleinern (0.82.127).
   - Nur Fotos (JPEG, HEIC/HEIF) ab 1 MB: längste Kante höchstens 2560 px, JPEG mit Qualität 85 %,
     Ausrichtung (EXIF) beachtet, GPS und übrige Metadaten fallen weg. PNG, GIF, WebP, SVG, PDF, andere
     Dokumente und kleine Fotos bleiben unverändert; ist das Ergebnis nicht kleiner, bleibt das Original.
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

  function T(s) { return typeof win.pdhT === 'function' ? win.pdhT(s) : s; }
  function fill(s, args) { var i = 0; return String(s).replace(/%s/g, function () { return args[i++]; }); }
  function mb(n) {
    var v = n / MB;
    try { return v.toLocaleString(win.PDH_LOCALE || 'de-DE', { minimumFractionDigits: 1, maximumFractionDigits: 1 }); }
    catch (e) { return v.toFixed(1); }
  }

  function kind(f) {
    var t = String(f.type || '').toLowerCase();
    if (!t || t === 'application/octet-stream') {
      var m = /\.([a-z0-9]+)$/i.exec(f.name || '');
      var ext = m ? m[1].toLowerCase() : '';
      t = ({ jpg: 'image/jpeg', jpeg: 'image/jpeg', heic: 'image/heic', heif: 'image/heif' })[ext] || t;
    }
    return t;
  }
  // Nur Fotos (JPEG, HEIC/HEIF) werden verkleinert; PNG, GIF, WebP, SVG und PDF bleiben, wie sie sind
  function shrinkable(f) { return /^image\/(jpeg|heic|heif)$/.test(kind(f)); }
  function wantsShrink(f) { return shrinkable(f) && f.size >= SKIP; }

  function decode(f) {
    if (typeof win.createImageBitmap !== 'function') return Promise.reject(new Error('createImageBitmap'));
    return win.createImageBitmap(f, { imageOrientation: 'from-image' }).catch(function () { return win.createImageBitmap(f); });
  }

  // fit(file): kleineres JPEG oder dieselbe Datei
  function fit(f, noShrink) {
    if (noShrink || !wantsShrink(f)) return Promise.resolve(f);
    var reduced = false;
    return decode(f).then(function (bmp) {
      var s = Math.min(1, EDGE / Math.max(bmp.width, bmp.height));
      reduced = s < 1;
      var c = doc.createElement('canvas');
      c.width = Math.max(1, Math.round(bmp.width * s));
      c.height = Math.max(1, Math.round(bmp.height * s));
      var g = c.getContext('2d');
      g.fillStyle = '#fff'; // JPEG kennt keinen durchsichtigen Grund
      g.fillRect(0, 0, c.width, c.height);
      g.drawImage(bmp, 0, 0, c.width, c.height);
      if (typeof bmp.close === 'function') bmp.close();
      return new Promise(function (res) { c.toBlob(function (b) { c.width = c.height = 0; res(b); }, 'image/jpeg', QUALITY); });
    }).then(function (blob) {
      // Original nur behalten, wenn es nicht größer wird und die Kantenlänge schon passt
      if (!blob || (blob.size >= f.size && !reduced)) return f;
      var name = String(f.name || 'foto').replace(/\.[^.\/\\]*$/, '') + '.jpg';
      return new win.File([blob], name, { type: 'image/jpeg', lastModified: f.lastModified || Date.now() });
    }).catch(function () { return f; });
  }

  function tooBigFile(f, max) { return fill(T('Datei zu groß (%s MB) – höchstens %s MB je Datei.'), [mb(f.size), String(Math.round(max / MB))]); }
  function tooBigTotal(n, maxTotal) { return fill(T('Zusammen zu groß (%s MB) – höchstens %s MB auf einmal.'), [mb(n), String(Math.round(maxTotal / MB))]); }

  // needsWork(list, max, maxTotal, noShrink): lohnt sich Arbeit (verkleinern oder ablehnen)?
  function needsWork(list, max, maxTotal, noShrink) {
    var total = 0;
    for (var i = 0; i < list.length; i++) {
      total += list[i].size;
      if ((!noShrink && wantsShrink(list[i])) || list[i].size > max) return true;
    }
    return total > (maxTotal || MAXTOTAL);
  }

  // prepare(files, {maxFileMB, maxTotalMB, noShrink}) → Promise<{files, errors, shrunk}>
  function prepare(files, opts) {
    var list = Array.prototype.slice.call(files || []);
    var max = opts && opts.maxFileMB ? opts.maxFileMB * MB : MAXFILE;
    var maxTotal = opts && opts.maxTotalMB ? opts.maxTotalMB * MB : MAXTOTAL;
    var noShrink = !!(opts && opts.noShrink);
    var out = [], errors = [], shrunk = 0, total = 0;
    var p = Promise.resolve();
    list.forEach(function (f) {
      p = p.then(function () { return fit(f, noShrink); }).then(function (g) {
        if (g !== f) shrunk++;
        if (g.size > max) { errors.push(g.name + ': ' + tooBigFile(g, max)); return; }
        if (total + g.size > maxTotal) { errors.push(g.name + ': ' + tooBigTotal(total + g.size, maxTotal)); return; }
        total += g.size;
        out.push(g);
      });
    });
    return p.then(function () { return { files: out, errors: errors, shrunk: shrunk }; });
  }

  function report(r) {
    if (r.errors.length) {
      if (typeof win.showGlobalError === 'function') win.showGlobalError(r.errors[0], r.errors.join('\n'));
      else if (typeof win.alert === 'function') win.alert(r.errors.join('\n'));
    } else if (typeof win.setGlobalStatus === 'function') {
      win.setGlobalStatus('ok', r.shrunk ? T('Bilder verkleinert') : 'Bereit', 100, 'Keine Fehler');
    }
  }
  // quiet: ohne vorherige „wird verkleinert“-Meldung nichts an der Statusleiste ändern
  function reportQuiet(r) {
    if (r.errors.length || r.shrunk) report(r);
  }

  // failText(status, names): übersetzter Satz für eine abgelehnte Antwort (auch von nginx), mit den Dateinamen;
  // '' = kein Größenproblem
  function failText(status, names) {
    if (status !== 413) return '';
    var s = fill(T('Die Datei ist zu groß für den Server – höchstens %s MB je Datei, zusammen höchstens %s MB.'),
      [String(Math.round(MAXFILE / MB)), String(Math.round(MAXTOTAL / MB))]);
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

  function idle() {
    if (typeof win.setGlobalStatus === 'function') win.setGlobalStatus('ok', 'Bereit', 100, 'Keine Fehler');
  }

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
    prepare(list, { maxFileMB: max / MB, maxTotalMB: maxTotal / MB, noShrink: noShrink }).then(function (r) {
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

  win.pdhImage = { fit: fit, prepare: prepare, report: reportQuiet, failText: failText, skipped: skipped, needsWork: needsWork, totalFor: totalFor };
  doc.addEventListener('change', onChange, true);
  doc.addEventListener('submit', onSubmit, true);
})(window);
