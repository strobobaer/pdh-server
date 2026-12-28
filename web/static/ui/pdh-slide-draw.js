// Gemeinsame Zeichenfunktion der Folie (Gemeinsamer Designer, Entwurf 2.4 und 3.3): Vorschau im Designer und – ab Paket 1 –
// der Player (pdh-slides.js) zeichnen mit demselben Code, damit die Vorschau pixelgleich zur Wiedergabe ist.
//
//   window.pdhSlideDraw.draw(doc, opts) -> Element   doc = ScreenDoc des Servers (document/screen.go)
//   window.pdhSlideDraw.FONTS             Schlüssel -> Schriftliste (Systemschriften und mitgelieferte)
//
// opts.assetURL(id) -> Adresse eines Bild-Assets (Standard: /design/assets/<id>), opts.onObject(el, obj) je Objekt.
// Sicherheit: nur textContent und DOM-Methoden, nie HTML aus den Daten; Farben nur #rrggbb, Schriften nur aus der festen Liste,
// Zahlen werden begrenzt, Bild-Assets nur als UUID. Größen in cqw (Prozent der Breite der Folie).
(function () {
  'use strict';

  // Schlüssel wie FontKeys in internal/modules/document/profile.go und slideTextFonts in slide_text_style.go.
  var FONTS = {
    system: 'system-ui, -apple-system, "Segoe UI", Roboto, Helvetica, Arial, sans-serif',
    arial: 'Arial, Helvetica, "Liberation Sans", sans-serif',
    verdana: 'Verdana, Geneva, "DejaVu Sans", sans-serif',
    serif: 'Georgia, "Times New Roman", "Liberation Serif", serif',
    mono: 'ui-monospace, Consolas, "Courier New", "Liberation Mono", monospace',
    inter: '"PDH Inter", system-ui, sans-serif',
    roboto: '"PDH Roboto", system-ui, sans-serif'
  };
  var HEX = /^#[0-9a-f]{6}$/;
  var UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
  var FITS = { contain: 'contain', cover: 'cover', fill: 'fill' };

  function num(v, lo, hi, dflt) { v = Number(v); return isFinite(v) ? Math.max(lo, Math.min(hi, v)) : dflt; }
  function pct(v) { return num(v, -100, 200, 0) + '%'; }
  function color(c) { return typeof c === 'string' && HEX.test(c) ? c : ''; }
  function font(k) { return typeof k === 'string' && Object.prototype.hasOwnProperty.call(FONTS, k) ? FONTS[k] : ''; }
  // Importierte Schrift (Schlüssel aus design_fonts): Dateien kommen über dieselbe geprüfte Adresse wie die Bilder der Folie,
  // normal unter <Schlüssel>, fett unter <Schlüssel>-b. Geladen wird erst, wenn die Schrift auf der Seite vorkommt. Jede Folie
  // hat eine eigene Adresse: Geht die eine nicht (Folie inzwischen ausgeschaltet), gilt die der nächsten. Gehen
  // alle nicht, versucht es ein Zeitgeber nach einer halben Minute wieder (höchstens zehnmal) – auch auf einer Folie, die
  // stehen bleibt. Eine neue Adresse und jedes spätere Zeichnen versuchen es ebenfalls.
  var IMPORT_FONT = /^f[0-9a-f]{12}$/, RETRY_MS = 30000, RETRY_MAX = 10;
  var faces = {}; // <Schlüssel>[-b] -> { urls: {Adresse: Zeit des letzten Fehlers}, busy, ok, timer, retries }
  function loadFace(name, family, weight) {
    var f = faces[name], now = Date.now(), url = '';
    if (f.busy || f.ok) return;
    Object.keys(f.urls).forEach(function (u) { if (!url && (!f.urls[u] || now - f.urls[u] >= RETRY_MS)) url = u; });
    if (!url) { retryLater(f, name, family, weight); return; }
    var face;
    try {
      face = new FontFace(family, 'url("' + url + '")', { weight: weight, display: 'swap' });
      document.fonts.add(face);
    } catch (e) { f.urls[url] = now; retryLater(f, name, family, weight); return; } // dann gilt die Systemschrift
    f.busy = true;
    face.loaded.then(function () { f.busy = false; f.ok = true; }, function () {
      document.fonts.delete(face);
      f.busy = false;
      f.urls[url] = Date.now();
      loadFace(name, family, weight); // eine andere Folie kennt vielleicht eine gültige Adresse
    });
  }
  function retryLater(f, name, family, weight) {
    if (f.timer || f.retries >= RETRY_MAX) return;
    f.retries++;
    f.timer = setTimeout(function () { f.timer = 0; loadFace(name, family, weight); }, RETRY_MS + 100);
  }
  function addFont(k, assetURL) {
    if (typeof k !== 'string' || !IMPORT_FONT.test(k)) return font(k);
    var url = typeof assetURL === 'function' ? assetURL : defaultAssetURL;
    if (typeof FontFace === 'function' && document.fonts && document.fonts.add) {
      [['', '100 500'], ['-b', '600 900']].forEach(function (x) {
        var name = k + x[0], u = url(name);
        if (!faces[name]) faces[name] = { urls: {}, busy: false, ok: false, timer: 0, retries: 0 };
        if (!Object.prototype.hasOwnProperty.call(faces[name].urls, u)) faces[name].urls[u] = 0;
        loadFace(name, 'pdh-' + k, x[1]);
      });
    }
    FONTS[k] = '"pdh-' + k + '", system-ui, sans-serif';
    return FONTS[k];
  }
  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }
  function defaultAssetURL(id) { return '/design/assets/' + id; }

  // Textabschnitte (runs) zu Absätzen: ein Abschnitt mit „para“ beginnt einen Absatz dieser Art, ohne „para“ setzt er den
  // laufenden fort; ein Zeilenumbruch im Text beginnt einen neuen Absatz (Art p). Leere Absätze entstehen nicht.
  var PARA = { p: 1, h1: 1, h2: 1, li: 1, ol: 1 };
  function paragraphs(runs) {
    var out = [], cur = null;
    runs.forEach(function (r) {
      if (!r || typeof r !== 'object') return;
      var kind = typeof r.para === 'string' && PARA[r.para] ? r.para : '';
      var parts = String(r.text == null ? '' : r.text).split('\n');
      parts.forEach(function (part, i) {
        if (i > 0) cur = null;
        if (part === '') return;
        if (!cur || (i === 0 && kind)) { cur = { kind: kind || 'p', runs: [] }; out.push(cur); }
        cur.runs.push({ text: part, b: !!r.b, i: !!r.i, u: !!r.u, fg: color(r.fg), hl: color(r.hl), size: num(r.size, 0, 60, 0) });
      });
    });
    return out;
  }

  function drawText(o, n) {
    var paras = paragraphs(Array.isArray(o.runs) ? o.runs : []);
    var list = null;
    paras.forEach(function (p) {
      var host;
      if (p.kind === 'li' || p.kind === 'ol') {
        var tag = p.kind === 'ol' ? 'ol' : 'ul';
        if (!list || list.tagName.toLowerCase() !== tag) {
          list = el(tag, 'sd-list');
          list.style.margin = '0'; list.style.paddingLeft = '1.2em';
          n.appendChild(list);
        }
        host = el('li', 'sd-li');
        list.appendChild(host);
      } else {
        list = null;
        host = el('div', 'sd-' + p.kind);
        if (p.kind === 'h1') { host.style.fontSize = '1.6em'; host.style.fontWeight = '700'; }
        if (p.kind === 'h2') { host.style.fontSize = '1.3em'; host.style.fontWeight = '700'; }
        n.appendChild(host);
      }
      p.runs.forEach(function (r) {
        var s = el('span', 'sd-run', r.text);
        if (r.b) s.style.fontWeight = '700';
        if (r.i) s.style.fontStyle = 'italic';
        if (r.u) s.style.textDecoration = 'underline';
        if (r.fg) s.style.color = r.fg;
        if (r.hl) s.style.backgroundColor = r.hl;
        if (r.size) s.style.fontSize = r.size + 'cqw';
        host.appendChild(s);
      });
    });
  }

  // Uhr und Datum (Formate wie document.ClockFormats): rechnet mit der Ortszeit des Geräts und läuft mit, solange das Element
  // im Dokument steht.
  var CLOCKS = { time: 1, time_s: 1, date: 1, date_long: 1, weekday_date: 1, datetime: 1 };
  function two(v) { return (v < 10 ? '0' : '') + v; }
  function clockText(format, now) {
    var d = now || new Date(), lang = document.documentElement.lang || 'de';
    var hm = two(d.getHours()) + ':' + two(d.getMinutes());
    var dmy = two(d.getDate()) + '.' + two(d.getMonth() + 1) + '.' + d.getFullYear();
    try {
      switch (format) {
        case 'time': return hm;
        case 'time_s': return hm + ':' + two(d.getSeconds());
        case 'date': return dmy;
        case 'date_long': return d.toLocaleDateString(lang, { day: 'numeric', month: 'long', year: 'numeric' });
        case 'weekday_date': return d.toLocaleDateString(lang, { weekday: 'long', day: '2-digit', month: '2-digit', year: 'numeric' });
        case 'datetime': return dmy + ' ' + hm;
      }
    } catch (e) { /* unbekannte Sprache: Rückfall unten */ }
    return format === 'weekday_date' || format === 'date_long' ? dmy : hm;
  }
  var clocks = [], clockTimer = 0;
  function tickClocks() {
    clocks = clocks.filter(function (c) { return c.el.isConnected; });
    clocks.forEach(function (c) { var t = clockText(c.format); if (c.el.textContent !== t) c.el.textContent = t; });
    if (!clocks.length && clockTimer) { clearInterval(clockTimer); clockTimer = 0; }
  }
  function watchClock(n, format) {
    format = Object.prototype.hasOwnProperty.call(CLOCKS, format) ? format : 'time';
    n.textContent = clockText(format);
    clocks.push({ el: n, format: format });
    if (!clockTimer) clockTimer = setInterval(tickClocks, 1000);
  }

  // QR-Code aus dem Modulraster des Servers (ScreenQR: n und bits, 1 = dunkel). Ungültige Angaben ergeben nichts.
  function qrNode(q) {
    if (!q || typeof q !== 'object') return null;
    var n = Number(q.n), bits = typeof q.bits === 'string' ? q.bits : '';
    if (!(n >= 1 && n <= 200) || n !== Math.floor(n) || bits.length !== n * n || !/^[01]+$/.test(bits)) return null;
    var NS = 'http://www.w3.org/2000/svg';
    var svg = document.createElementNS(NS, 'svg');
    svg.setAttribute('viewBox', '0 0 ' + n + ' ' + n);
    svg.setAttribute('preserveAspectRatio', 'xMidYMid meet');
    svg.setAttribute('role', 'img');
    var d = [];
    for (var y = 0; y < n; y++) {
      var x = 0;
      while (x < n) {
        if (bits.charAt(y * n + x) !== '1') { x++; continue; }
        var x0 = x;
        while (x < n && bits.charAt(y * n + x) === '1') x++;
        d.push('M' + x0 + ' ' + y + 'h' + (x - x0) + 'v1h-' + (x - x0) + 'z');
      }
    }
    var p = document.createElementNS(NS, 'path');
    p.setAttribute('d', d.join(''));
    p.setAttribute('fill', 'black');
    svg.appendChild(p);
    return svg;
  }

  // Ein Messwert des Servers (slideValueJSON: label, text, unit, state, age) als Element. Der Zustand färbt nur die Zahl; Warnung
  // und Alarm tragen zusätzlich ein Zeichen (siehe CSS), die Farbe ist also nie der einzige Hinweis.
  var STATES = { ok: 1, warn: 1, crit: 1, stale: 1 };
  function drawValue(v) {
    v = v && typeof v === 'object' ? v : {};
    var state = typeof v.state === 'string' && Object.prototype.hasOwnProperty.call(STATES, v.state) ? v.state : 'ok';
    var box = el('div', 'sd-val sd-val-' + state);
    var cut = function (s, k) { return String(s == null ? '' : s).slice(0, k); };
    if (v.label) box.appendChild(el('div', 'sd-val-label', cut(v.label, 120)));
    var num = el('div', 'sd-val-num');
    num.appendChild(el('span', 'sd-val-text', cut(v.text, 40)));
    if (v.unit) num.appendChild(el('span', 'sd-val-unit', cut(v.unit, 30)));
    box.appendChild(num);
    if (v.age) box.appendChild(el('div', 'sd-val-age', cut(v.age, 40)));
    return box;
  }

  function draw(doc, opts) {
    opts = opts || {};
    var d = doc && typeof doc === 'object' ? doc : {};
    var assetURL = typeof opts.assetURL === 'function' ? opts.assetURL : defaultAssetURL;
    var box = el('div', 'sd-doc');
    var ratio = typeof d.ratio === 'number' && d.ratio > 0.5 && d.ratio < 4 ? d.ratio : 16 / 9;
    box.style.position = 'relative'; box.style.overflow = 'hidden'; box.style.containerType = 'inline-size';
    box.style.width = '100%'; box.style.aspectRatio = String(ratio);
    if (color(d.bg)) box.style.backgroundColor = color(d.bg);
    if (color(d.fg)) box.style.color = color(d.fg);
    addFont(d.font, assetURL);
    if (font(d.font)) box.style.fontFamily = font(d.font);
    if (typeof d.bg_asset === 'string' && UUID.test(d.bg_asset)) {
      box.style.backgroundImage = 'url("' + assetURL(d.bg_asset) + '")';
      box.style.backgroundSize = 'cover'; box.style.backgroundPosition = 'center';
    }
    (Array.isArray(d.objects) ? d.objects : []).forEach(function (o) {
      if (!o || typeof o !== 'object') return;
      var t = o.type === 'text' ? 'text' : o.type === 'clock' ? 'clock' : o.type === 'line' ? 'line' : o.type === 'box' ? 'box' : o.type === 'image' ? 'image' : o.type === 'qr' ? 'qr' : o.type === 'live' ? 'live' : o.type === 'value' ? 'value' : '';
      if (!t) return;
      var n;
      if (t === 'qr') {
        var qn = qrNode(o.qr);
        if (!qn) return;
        n = el('div', 'sd-o sd-qr');
        n.setAttribute('aria-label', typeof o.alt === 'string' ? o.alt.slice(0, 200) : '');
        n.appendChild(qn);
      } else if (t === 'live') {
        // Datenobjekt: Inhalt kommt vom Player (renderLive) oder vom Designer (placeholder); ohne beides bleibt das Feld leer
        n = el('div', 'sd-o sd-live');
        if (!(typeof opts.renderLive === 'function' && opts.renderLive(n, o)) && typeof opts.placeholder === 'function') opts.placeholder(n, o);
      } else if (t === 'value') {
        n = el('div', 'sd-o sd-value');
        if (!(typeof opts.renderValue === 'function' && opts.renderValue(n, o)) && typeof opts.placeholder === 'function') opts.placeholder(n, o);
      } else if (t === 'image') {
        if (typeof o.asset !== 'string' || !UUID.test(o.asset)) return; // Logo und Firmenbilder liefert weiter der Player
        n = el('img', 'sd-o sd-image');
        n.src = assetURL(o.asset);
        n.alt = typeof o.alt === 'string' ? o.alt.slice(0, 200) : '';
        n.style.objectFit = Object.prototype.hasOwnProperty.call(FITS, o.fit) ? FITS[o.fit] : 'contain';
      } else {
        n = el('div', 'sd-o sd-' + t);
        if (t === 'text' || t === 'clock') {
          var hasRuns = t === 'text' && Array.isArray(o.runs) && o.runs.length > 0;
          if (t === 'clock') watchClock(n, o.format);
          else if (hasRuns) drawText(o, n); else n.textContent = String(o.text || '');
          n.style.fontSize = num(o.size, 0.1, 59, 4) + 'cqw';
          addFont(o.font, assetURL);
          if (font(o.font)) n.style.fontFamily = font(o.font);
          if (o.bold) n.style.fontWeight = '700';
          if (o.italic) n.style.fontStyle = 'italic';
          n.style.textAlign = o.align === 'center' ? 'center' : o.align === 'right' ? 'right' : 'left';
          if (color(o.fg)) n.style.color = color(o.fg);
          if (o.valign === 'middle' || o.valign === 'bottom') {
            n.style.display = 'flex'; n.style.flexDirection = 'column';
            n.style.justifyContent = o.valign === 'middle' ? 'center' : 'flex-end';
          }
          n.style.whiteSpace = 'pre-wrap'; n.style.overflowWrap = 'anywhere';
        }
      }
      n.style.position = 'absolute'; n.style.boxSizing = 'border-box';
      n.style.left = pct(o.x); n.style.top = pct(o.y); n.style.width = pct(o.w);
      if (t !== 'line') n.style.height = pct(o.h);
      n.style.lineHeight = String(num(o.line, 0.5, 4, 1.15));
      if (color(o.bg)) n.style.backgroundColor = color(o.bg);
      var bw = num(o.border, 0, 20, 0), bc = color(o.border_color) || 'currentColor';
      if (t === 'line') n.style.borderTop = (bw || 0.3) + 'cqw solid ' + bc;
      else if (bw) n.style.border = bw + 'cqw solid ' + bc;
      if (o.radius) n.style.borderRadius = num(o.radius, 0, 50, 0) + 'cqw';
      if (o.opacity > 0 && o.opacity < 100) n.style.opacity = String(o.opacity / 100);
      if (typeof o.id === 'string' && /^[a-z0-9_-]{1,32}$/.test(o.id)) n.setAttribute('data-oid', o.id);
      if (typeof opts.onObject === 'function') opts.onObject(n, o);
      box.appendChild(n);
    });
    return box;
  }

  window.pdhSlideDraw = { draw: draw, drawValue: drawValue, qrNode: qrNode, FONTS: FONTS, addFont: addFont, paragraphs: paragraphs, drawText: drawText, clockText: clockText };
})();
