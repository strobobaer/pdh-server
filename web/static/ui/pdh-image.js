/* Fotos vor dem Hochladen verkleinern (0.82.127).
   - Bilder (JPEG, PNG, WebP) ab 1 MB: längste Kante höchstens 2560 px, JPEG mit Qualität 85 %,
     Ausrichtung (EXIF) beachtet, GPS und übrige Metadaten fallen weg. PDF, andere Dokumente, GIF/SVG
     und kleine Bilder bleiben unverändert; ist das Ergebnis nicht kleiner, bleibt das Original.
   - Zu große Dateien (je Datei, zusammen) werden mit einer klaren Meldung ausgenommen.
   - Ein Fänger auf Dokumentebene (change, Erfassungsphase) wirkt auf jedes <input type=file>, dessen
     accept leer ist oder Bilder/PDF nennt, außer mit data-no-shrink. Mit data-max-mb weicht die Grenze
     je Datei von den 20 MB ab.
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
      t = ({ jpg: 'image/jpeg', jpeg: 'image/jpeg', png: 'image/png', webp: 'image/webp' })[ext] || t;
    }
    return t;
  }
  function shrinkable(f) { return /^image\/(jpeg|png|webp)$/.test(kind(f)); }
  function wantsShrink(f) { return shrinkable(f) && f.size >= SKIP; }

  function decode(f) {
    if (typeof win.createImageBitmap !== 'function') return Promise.reject(new Error('createImageBitmap'));
    return win.createImageBitmap(f, { imageOrientation: 'from-image' }).catch(function () { return win.createImageBitmap(f); });
  }

  // fit(file): kleineres JPEG oder dieselbe Datei
  function fit(f) {
    if (!wantsShrink(f)) return Promise.resolve(f);
    return decode(f).then(function (bmp) {
      var s = Math.min(1, EDGE / Math.max(bmp.width, bmp.height));
      var c = doc.createElement('canvas');
      c.width = Math.max(1, Math.round(bmp.width * s));
      c.height = Math.max(1, Math.round(bmp.height * s));
      var g = c.getContext('2d');
      g.fillStyle = '#fff'; // JPEG kennt keinen durchsichtigen Grund
      g.fillRect(0, 0, c.width, c.height);
      g.drawImage(bmp, 0, 0, c.width, c.height);
      if (typeof bmp.close === 'function') bmp.close();
      return new Promise(function (res) { c.toBlob(res, 'image/jpeg', QUALITY); });
    }).then(function (blob) {
      if (!blob || blob.size >= f.size) return f;
      var name = String(f.name || 'foto').replace(/\.[^.\/\\]*$/, '') + '.jpg';
      return new win.File([blob], name, { type: 'image/jpeg', lastModified: f.lastModified || Date.now() });
    }).catch(function () { return f; });
  }

  function tooBigFile(f, max) { return fill(T('Datei zu groß (%s MB) – höchstens %s MB je Datei.'), [mb(f.size), String(Math.round(max / MB))]); }
  function tooBigTotal(n) { return fill(T('Zusammen zu groß (%s MB) – höchstens %s MB auf einmal.'), [mb(n), String(Math.round(MAXTOTAL / MB))]); }

  // needsWork(list, max): lohnt sich Arbeit (verkleinern oder ablehnen)?
  function needsWork(list, max) {
    var total = 0;
    for (var i = 0; i < list.length; i++) {
      total += list[i].size;
      if (wantsShrink(list[i]) || list[i].size > max) return true;
    }
    return total > MAXTOTAL;
  }

  // prepare(files, {maxFileMB}) → Promise<{files, errors, shrunk}>
  function prepare(files, opts) {
    var list = Array.prototype.slice.call(files || []);
    var max = opts && opts.maxFileMB ? opts.maxFileMB * MB : MAXFILE;
    var out = [], errors = [], shrunk = 0, total = 0;
    var p = Promise.resolve();
    list.forEach(function (f) {
      p = p.then(function () { return fit(f); }).then(function (g) {
        if (g !== f) shrunk++;
        if (g.size > max) { errors.push(g.name + ': ' + tooBigFile(g, max)); return; }
        if (total + g.size > MAXTOTAL) { errors.push(g.name + ': ' + tooBigTotal(total + g.size)); return; }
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

  // failText(status, bodyText): Satz für eine abgelehnte Antwort; '' = kein Größenproblem
  function failText(status) {
    if (status !== 413) return '';
    return fill(T('Die Datei ist zu groß für den Server – höchstens %s MB je Datei, zusammen höchstens %s MB.'),
      [String(Math.round(MAXFILE / MB)), String(Math.round(MAXTOTAL / MB))]);
  }

  function wanted(el) {
    var a = String(el.getAttribute('accept') || '').toLowerCase();
    return !a || /image\/|\.jpe?g|\.png|\.webp|\.pdf|application\/pdf/.test(a);
  }

  function onChange(e) {
    var el = e.target;
    if (!el || el.tagName !== 'INPUT' || el.type !== 'file') return;
    if (el.pdhPrepared) { el.pdhPrepared = false; return; } // unser eigenes zweites change
    if (el.hasAttribute('data-no-shrink') || !wanted(el)) return;
    var list = Array.prototype.slice.call(el.files || []);
    if (!list.length) return;
    var max = parseFloat(el.getAttribute('data-max-mb')) > 0 ? parseFloat(el.getAttribute('data-max-mb')) * MB : MAXFILE;
    if (!needsWork(list, max)) return;
    e.stopImmediatePropagation();
    if (typeof win.setGlobalStatus === 'function') win.setGlobalStatus('busy', T('Bilder werden verkleinert …'), 40, '');
    prepare(list, { maxFileMB: max / MB }).then(function (r) {
      report(r);
      if (!r.files.length) { el.value = ''; return; }
      try {
        var dt = new win.DataTransfer();
        r.files.forEach(function (f) { dt.items.add(f); });
        el.files = dt.files;
      } catch (err) {
        // Browser ohne DataTransfer: Auswahl lieber unverändert weitergeben als verlieren
      }
      el.pdhPrepared = true;
      el.dispatchEvent(new win.Event('change', { bubbles: true }));
    });
  }

  win.pdhImage = { fit: fit, prepare: prepare, report: reportQuiet, failText: failText, needsWork: needsWork };
  doc.addEventListener('change', onChange, true);
})(window);
