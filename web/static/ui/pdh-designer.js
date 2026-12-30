/* Gemeinsamer Designer – Kern (Paket 0).
 *
 * Ein Skript für Folien, Etiketten, Formulare und Protokolle (Entwurf 22.12.2026, Abschnitte 2.2, 2.4, 3.1).
 * Der Kern kennt kein Wissen über Zebra, PDF oder Bildschirm: er arbeitet auf einer Definition (JSON) und
 * ruft die Zeichner der Objekttypen (Registry).
 *
 * Aufbau
 *   createModel(opt)      Modell ohne Oberfläche: Objekte, Auswahl, Ausrichten, Ebenen, Gruppen, Rückgängig.
 *   renderPage(doc, i, target, opts)  gemeinsame Zeichenfunktion (Vorschau UND Player), keine Seiteneffekte
 *                         außer dem Füllen von target.
 *   create(container, options)       Oberfläche: Zeichenfläche, Zeiger/Tastatur/Berührung, Griffe, Zoom.
 *
 * Maße: x, y, w, h in der Einheit der Seite (profile.unit: "mm" oder "pct" = Prozent der Seitenbreite bzw. -höhe).
 * Schriftgröße (style.size) steht in derselben Einheit wie die Seitenbreite und wird als cqw gezeichnet; dadurch
 * ist die Wiedergabe in jeder Größe gleich.
 *
 * Sicherheit: nie HTML aus Daten bauen, Texte nur über textContent, Farben nur #rgb/#rrggbb, Schriften nur aus options.fonts,
 * Bilder nur über options.assetURL (gleiche Herkunft). Keine Vorlagen-Syntax (Werte über PDH_BOOT, Texte pdhT).
 */
(function () {
  'use strict';
  var G = typeof globalThis !== 'undefined' ? globalThis : window;

  var SCHEMA = 1;
  var MAX_OBJECTS = 500;
  var MAX_PAGES = 200;
  var MAX_TEXT = 20000;
  var BAD_KEYS = { '__proto__': 1, 'constructor': 1, 'prototype': 1 };
  var COLOR_RE = /^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6})$/;
  var ID_RE = /^[A-Za-z0-9_-]{1,40}$/;
  var TYPE_RE = /^[a-z][a-z0-9._-]{0,30}$/;
  var KNOWN = { type: 1, id: 1, name: 1, x: 1, y: 1, w: 1, h: 1, rot: 1, z: 1, locked: 1, fixed: 1, hidden: 1, group: 1, style: 1 };
  var ALIGNS = { left: 1, center: 1, right: 1, justify: 1 };
  var VALIGNS = { top: 1, middle: 1, bottom: 1 };
  var FITS = { contain: 1, cover: 1, fill: 1 };
  var PKINDS = { p: 1, h1: 1, h2: 1, li: 1 };

  /* ---------- Hilfen ---------- */

  function T(s, vars) {
    var r = s;
    if (typeof G.pdhT === 'function') {
      var t = G.pdhT(s);
      if (typeof t === 'string' && t) r = t;
    }
    if (vars) {
      r = r.replace(/\{(\w+)\}/g, function (m, k) { return vars[k] != null ? String(vars[k]) : m; });
    }
    return r;
  }
  function num(v, d) {
    if (typeof v === 'string' && v.trim() !== '') v = Number(v);
    return typeof v === 'number' && isFinite(v) ? v : d;
  }
  function clamp(v, a, b) { return v < a ? a : (v > b ? b : v); }
  function round(v, p) { var f = Math.pow(10, p == null ? 3 : p); return Math.round(v * f) / f; }
  function own(o, k) { return Object.prototype.hasOwnProperty.call(o, k); }
  function validColor(c) { return typeof c === 'string' && COLOR_RE.test(c) ? c.toLowerCase() : null; }
  // Schriftfarbe auf einem Blatt mit eigener Farbe: dunkel auf hell und umgekehrt – nie die der Oberfläche (dunkles Design).
  function inkFor(bg) {
    var c = validColor(bg); if (!c) return '';
    if (c.length === 4) c = '#' + c[1] + c[1] + c[2] + c[2] + c[3] + c[3];
    var v = parseInt(c.slice(1), 16);
    return ((v >> 16) * 299 + (v >> 8 & 255) * 587 + (v & 255) * 114) / 1000 >= 128 ? 'black' : 'white';
  }
  function validFont(k, fonts) { return typeof k === 'string' && fonts && own(fonts, k) ? k : null; }
  function validId(id) { return typeof id === 'string' && ID_RE.test(id); }
  function normRot(r) { r = num(r, 0) % 360; if (r < 0) r += 360; return round(r, 2); }

  /* Werte aus unbekannten Feldern: nur Zahlen, Texte, Wahrheitswerte, Listen und Objekte begrenzter Tiefe. */
  function cloneSafe(v, depth) {
    var t = typeof v;
    if (v === null || t === 'boolean') return v;
    if (t === 'number') return isFinite(v) ? v : undefined;
    if (t === 'string') return v.length > MAX_TEXT ? v.slice(0, MAX_TEXT) : v;
    if (depth > 6 || t !== 'object') return undefined;
    var out, i;
    if (Array.isArray(v)) {
      out = [];
      for (i = 0; i < v.length && i < 1000; i++) { var c = cloneSafe(v[i], depth + 1); if (c !== undefined) out.push(c); }
      return out;
    }
    out = {};
    var n = 0;
    for (var k in v) {
      if (!own(v, k) || BAD_KEYS[k]) continue;
      if (++n > 100) break;
      var cv = cloneSafe(v[k], depth + 1);
      if (cv !== undefined) out[k] = cv;
    }
    return out;
  }

  /* ---------- Geometrie (rein) ---------- */

  function rotPoint(px, py, cx, cy, deg) {
    var a = deg * Math.PI / 180, c = Math.cos(a), s = Math.sin(a), dx = px - cx, dy = py - cy;
    return { x: cx + dx * c - dy * s, y: cy + dx * s + dy * c };
  }
  /* Umgebendes, achsenparalleles Rechteck eines Objekts (mit Drehung). */
  function objBBox(o) {
    if (!o.rot) return { x: o.x, y: o.y, w: o.w, h: o.h };
    var cx = o.x + o.w / 2, cy = o.y + o.h / 2;
    var p = [rotPoint(o.x, o.y, cx, cy, o.rot), rotPoint(o.x + o.w, o.y, cx, cy, o.rot),
      rotPoint(o.x + o.w, o.y + o.h, cx, cy, o.rot), rotPoint(o.x, o.y + o.h, cx, cy, o.rot)];
    var x0 = Math.min(p[0].x, p[1].x, p[2].x, p[3].x), x1 = Math.max(p[0].x, p[1].x, p[2].x, p[3].x);
    var y0 = Math.min(p[0].y, p[1].y, p[2].y, p[3].y), y1 = Math.max(p[0].y, p[1].y, p[2].y, p[3].y);
    return { x: x0, y: y0, w: x1 - x0, h: y1 - y0 };
  }
  function unionBBox(list) {
    if (!list.length) return null;
    var x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
    list.forEach(function (o) {
      var b = objBBox(o);
      x0 = Math.min(x0, b.x); y0 = Math.min(y0, b.y); x1 = Math.max(x1, b.x + b.w); y1 = Math.max(y1, b.y + b.h);
    });
    return { x: x0, y: y0, w: x1 - x0, h: y1 - y0 };
  }
  function rectsIntersect(a, b) {
    return a.x <= b.x + b.w && b.x <= a.x + a.w && a.y <= b.y + b.h && b.y <= a.y + a.h;
  }

  /* Nächstes Ziel zu v innerhalb tol, sonst null. */
  function snapCoord(v, targets, tol) {
    var best = null, bd = tol + 1e-9;
    for (var i = 0; i < targets.length; i++) {
      var d = Math.abs(targets[i] - v);
      if (d < bd) { bd = d; best = targets[i]; }
    }
    return best;
  }
  function snapGrid(v, grid) { return grid > 0 ? Math.round(v / grid) * grid : v; }

  /* Verschieben mit Einrasten: Hilfslinien (tx, ty) haben Vorrang vor dem Raster.
     Liefert die Verschiebung und die getroffenen Linien (zum Anzeigen). */
  function snapMove(box, tx, ty, tol, grid) {
    var res = { dx: 0, dy: 0, vx: [], vy: [] };
    function axis(p0, len, targets, out) {
      var pts = [p0, p0 + len / 2, p0 + len], best = null, bd = tol + 1e-9, i, j;
      for (i = 0; i < pts.length; i++) {
        for (j = 0; j < targets.length; j++) {
          var d = Math.abs(targets[j] - pts[i]);
          if (d < bd) { bd = d; best = targets[j] - pts[i]; }
        }
      }
      var delta = 0;
      if (best !== null) {
        delta = best;
        for (i = 0; i < pts.length; i++) {
          for (j = 0; j < targets.length; j++) {
            if (Math.abs(pts[i] + delta - targets[j]) < 1e-6 && out.indexOf(targets[j]) < 0) out.push(targets[j]);
          }
        }
      } else if (grid > 0) {
        delta = snapGrid(p0, grid) - p0;
      }
      return delta;
    }
    res.dx = axis(box.x, box.w, tx || [], res.vx);
    res.dy = axis(box.y, box.h, ty || [], res.vy);
    return res;
  }

  /* Ausrichten: Verschiebungen je Objekt. ref = Bezugsrechteck (Auswahl oder Seite). */
  function alignDeltas(list, mode, ref) {
    var out = {};
    var r = ref || unionBBox(list);
    if (!r) return out;
    list.forEach(function (o) {
      var b = objBBox(o), dx = 0, dy = 0;
      if (mode === 'left') dx = r.x - b.x;
      else if (mode === 'hcenter') dx = r.x + r.w / 2 - (b.x + b.w / 2);
      else if (mode === 'right') dx = r.x + r.w - (b.x + b.w);
      else if (mode === 'top') dy = r.y - b.y;
      else if (mode === 'vcenter') dy = r.y + r.h / 2 - (b.y + b.h / 2);
      else if (mode === 'bottom') dy = r.y + r.h - (b.y + b.h);
      out[o.id] = { dx: dx, dy: dy };
    });
    return out;
  }
  /* Gleichmäßig verteilen (mindestens drei): gleiche Abstände zwischen den Rändern. */
  function distributeDeltas(list, axisName) {
    var out = {};
    if (list.length < 3) return out;
    var hor = axisName === 'h';
    var items = list.map(function (o) { return { o: o, b: objBBox(o) }; });
    items.sort(function (a, b) { return hor ? a.b.x - b.b.x : a.b.y - b.b.y; });
    var first = items[0].b, last = items[items.length - 1].b;
    var span = hor ? (last.x + last.w) - first.x : (last.y + last.h) - first.y;
    var sum = 0;
    items.forEach(function (it) { sum += hor ? it.b.w : it.b.h; });
    var gap = (span - sum) / (items.length - 1);
    var pos = hor ? first.x : first.y;
    items.forEach(function (it) {
      var cur = hor ? it.b.x : it.b.y, d = pos - cur;
      out[it.o.id] = hor ? { dx: d, dy: 0 } : { dx: 0, dy: d };
      pos += (hor ? it.b.w : it.b.h) + gap;
    });
    return out;
  }

  /* Größe ändern an einem Griff (hx, hy je -1, 0, 1) mit Verschiebung (dx, dy) in Seitenkoordinaten.
     Die gegenüberliegende Ecke (Kante) bleibt auch bei gedrehten Objekten stehen. */
  function resizeRect(r, hx, hy, dx, dy, opt) {
    opt = opt || {};
    var min = opt.min != null ? opt.min : 0.5;
    var th = (r.rot || 0) * Math.PI / 180, c = Math.cos(th), s = Math.sin(th);
    var ldx = dx * c + dy * s, ldy = -dx * s + dy * c;
    var w2 = hx ? Math.max(r.w + hx * ldx, min) : r.w;
    var h2 = hy ? Math.max(r.h + hy * ldy, min) : r.h;
    if (opt.keepAspect && hx && hy && r.w > 0 && r.h > 0) {
      var k = Math.max(w2 / r.w, h2 / r.h, min / r.w, min / r.h);
      w2 = r.w * k; h2 = r.h * k;
    }
    var cx = r.x + r.w / 2, cy = r.y + r.h / 2;
    var ax = -hx * r.w / 2, ay = -hy * r.h / 2;
    var awx = cx + ax * c - ay * s, awy = cy + ax * s + ay * c;
    var ax2 = -hx * w2 / 2, ay2 = -hy * h2 / 2;
    var cx2 = awx - (ax2 * c - ay2 * s), cy2 = awy - (ax2 * s + ay2 * c);
    return { x: cx2 - w2 / 2, y: cy2 - h2 / 2, w: w2, h: h2 };
  }

  /* Neue Reihenfolge (Ebenen): mode front | back | forward | backward. Rein, gibt neue Liste zurück. */
  function reorder(list, ids, mode) {
    var sel = {};
    ids.forEach(function (i) { sel[i] = true; });
    var out = list.slice(), i;
    if (mode === 'front') {
      return out.filter(function (o) { return !sel[o.id]; }).concat(out.filter(function (o) { return sel[o.id]; }));
    }
    if (mode === 'back') {
      return out.filter(function (o) { return sel[o.id]; }).concat(out.filter(function (o) { return !sel[o.id]; }));
    }
    if (mode === 'forward') {
      for (i = out.length - 2; i >= 0; i--) {
        if (sel[out[i].id] && !sel[out[i + 1].id]) { var a = out[i]; out[i] = out[i + 1]; out[i + 1] = a; }
      }
    } else if (mode === 'backward') {
      for (i = 1; i < out.length; i++) {
        if (sel[out[i].id] && !sel[out[i - 1].id]) { var b = out[i]; out[i] = out[i - 1]; out[i - 1] = b; }
      }
    }
    return out;
  }

  /* ---------- Rückgängig / Wiederholen (Befehlsstapel) ---------- */

  function createHistory(limit) {
    var undoS = [], redoS = [];
    limit = limit > 0 ? limit : 100;
    return {
      push: function (cmd) { undoS.push(cmd); if (undoS.length > limit) undoS.shift(); redoS.length = 0; },
      undo: function () { var c = undoS.pop(); if (!c) return null; c.undo(); redoS.push(c); return c; },
      redo: function () { var c = redoS.pop(); if (!c) return null; c.redo(); undoS.push(c); return c; },
      canUndo: function () { return undoS.length > 0; },
      canRedo: function () { return redoS.length > 0; },
      peekUndo: function () { return undoS.length ? undoS[undoS.length - 1].label : ''; },
      peekRedo: function () { return redoS.length ? redoS[redoS.length - 1].label : ''; },
      clear: function () { undoS.length = 0; redoS.length = 0; },
      size: function () { return undoS.length; }
    };
  }

  /* ---------- Objekttypen (Registry) ---------- */

  var REG = {};
  /* register(type, { label, defaults(profile) -> Felder, draw(el, obj, ctx), props: [...], sanitize(obj, raw, cx) }) */
  function register(type, def) {
    if (typeof type !== 'string' || !TYPE_RE.test(type) || !def || typeof def !== 'object') {
      throw new Error('PDHDesigner.register: ungültiger Typ');
    }
    REG[type] = def;
  }
  function types() { return Object.keys(REG); }

  /* Eigenschaften, die jedes Objekt hat (Beschriftungen als pdhT-Schlüssel, erst beim Abruf übersetzt). */
  var COMMON_PROPS = [
    { key: 'name', kind: 'text', label: 'Name' },
    { key: 'x', kind: 'number', label: 'Links' },
    { key: 'y', kind: 'number', label: 'Oben' },
    { key: 'w', kind: 'number', label: 'Breite', min: 0.5 },
    { key: 'h', kind: 'number', label: 'Höhe', min: 0.5 },
    { key: 'rot', kind: 'number', label: 'Drehung', min: 0, max: 359 },
    { key: 'style.opacity', kind: 'number', label: 'Transparenz', min: 0, max: 100 },
    { key: 'locked', kind: 'bool', label: 'Gesperrt' },
    { key: 'hidden', kind: 'bool', label: 'Ausgeblendet' }
  ];
  function props(type) {
    var def = REG[type];
    var all = COMMON_PROPS.concat(def && def.props ? def.props : []);
    return all.map(function (p) {
      var c = {};
      for (var k in p) if (own(p, k)) c[k] = p[k];
      c.label = T(p.label);
      if (p.options) c.options = p.options.map(function (o) { return { value: o.value, label: T(o.label) }; });
      return c;
    });
  }

  /* ---------- Normalisieren (tolerant gegen unbekannte Felder) ---------- */

  function normProfile(p) {
    p = p && typeof p === 'object' ? p : {};
    var w = num(p.w, 100), h = num(p.h, 56.25);
    return { w: clamp(w > 0 ? w : 100, 1, 100000), h: clamp(h > 0 ? h : 56.25, 1, 100000), unit: p.unit === 'mm' ? 'mm' : 'pct' };
  }

  function normStyle(s, cx, prev) {
    var out = {}, k;
    s = s && typeof s === 'object' && !Array.isArray(s) ? s : {};
    for (k in s) {
      if (own(s, k) && !BAD_KEYS[k]) {
        var cv = cloneSafe(s[k], 5);
        if (cv !== undefined && typeof cv !== 'object') out[k] = cv;
      }
    }
    function numK(key, a, b, int) {
      if (!own(s, key)) { delete out[key]; return; }
      var v = num(s[key], NaN);
      if (!isFinite(v) && prev && own(prev, key)) v = num(prev[key], NaN);
      if (isFinite(v)) out[key] = int ? Math.round(clamp(v, a, b)) : round(clamp(v, a, b), 3); else delete out[key];
    }
    function colK(key) {
      var c = own(s, key) ? validColor(s[key]) : null;
      if (c) out[key] = c; else delete out[key];
    }
    numK('size', 0.1, 10000); numK('line', 0.5, 4); numK('border', 0, 100); numK('radius', 0, 10000);
    numK('opacity', 0, 100, true);
    colK('fg'); colK('bg'); colK('borderColor');
    ['bold', 'italic'].forEach(function (key) { if (s[key] === true) out[key] = true; else delete out[key]; });
    if (own(s, 'align') && ALIGNS[s.align] === 1) out.align = s.align; else delete out.align;
    if (own(s, 'valign') && VALIGNS[s.valign] === 1) out.valign = s.valign; else delete out.valign;
    var f = own(s, 'font') ? validFont(s.font, cx.fonts) : null;
    if (f) out.font = f; else delete out.font;
    return out;
  }

  function normRuns(runs, cx) {
    if (!Array.isArray(runs)) return undefined;
    var out = [];
    for (var i = 0; i < runs.length && i < 200; i++) {
      var r = runs[i];
      if (!r || typeof r !== 'object' || typeof r.t !== 'string') continue;
      var n = { t: r.t.slice(0, MAX_TEXT) };
      if (r.b === true) n.b = true;
      if (r.i === true) n.i = true;
      var c = validColor(r.c);
      if (c) n.c = c;
      out.push(n);
    }
    return out;
  }

  /* r: Rohobjekt; prev: bisheriger Stand (Rückfall bei ungültigen Werten); liefert null bei Müll. */
  function normalizeObject(r, cx, prev) {
    if (!r || typeof r !== 'object' || Array.isArray(r)) return null;
    var type = typeof r.type === 'string' && TYPE_RE.test(r.type) ? r.type : (prev ? prev.type : null);
    if (!type) return null;
    var o = {}, k;
    for (k in r) {
      if (own(r, k) && !BAD_KEYS[k] && !KNOWN[k] && !(REG[type] && REG[type].ownKeys && REG[type].ownKeys.indexOf(k) >= 0)) {
        var cv = cloneSafe(r[k], 0);
        if (cv !== undefined) o[k] = cv;
      }
    }
    var def = REG[type];
    var d = def && def.defaults ? def.defaults(cx.profile) : {};
    function numOr(key, dflt) {
      var v = num(r[key], NaN);
      if (isFinite(v)) return v;
      if (prev) { v = num(prev[key], NaN); if (isFinite(v)) return v; }
      return dflt;
    }
    o.type = type;
    o.id = validId(r.id) ? r.id : (prev ? prev.id : '');
    o.name = typeof r.name === 'string' ? r.name.slice(0, 120) : (prev && typeof prev.name === 'string' ? prev.name : (typeof d.name === 'string' ? d.name : ''));
    o.x = round(clamp(numOr('x', d.x != null ? d.x : 0), -100000, 100000));
    o.y = round(clamp(numOr('y', d.y != null ? d.y : 0), -100000, 100000));
    o.w = round(clamp(numOr('w', d.w != null ? d.w : cx.profile.w * 0.2), cx.minSize, 100000));
    o.h = round(clamp(numOr('h', d.h != null ? d.h : cx.profile.h * 0.1), cx.minSize, 100000));
    o.rot = normRot(numOr('rot', 0));
    o.locked = r.locked === true;
    if (r.fixed === true) { o.fixed = true; o.locked = true; } // von der Firmenvorlage gesperrt: hier nie lösbar
    o.hidden = r.hidden === true;
    if (validId(r.group)) o.group = r.group;
    o.style = normStyle(r.style, cx, prev ? prev.style : null);
    if (def && def.sanitize) def.sanitize(o, r, cx);
    return o;
  }

  function uid(used, prefix) {
    for (var i = 0; i < 1000; i++) {
      var id = (prefix || 'o') + Math.random().toString(36).slice(2, 8);
      if (!used[id]) { used[id] = true; return id; }
    }
    throw new Error('Keine freie Kennung');
  }

  /* Rohdefinition → { page, pages, extra }. Unbekannte Felder bleiben erhalten (extra, je Seite, je Objekt). */
  function normalizeDoc(raw, cx) {
    if (typeof raw === 'string') { try { raw = JSON.parse(raw); } catch (e) { raw = null; } }
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) raw = {};
    var used = {};
    var src = Array.isArray(raw.pages) ? raw.pages : [{ body: Array.isArray(raw.body) ? raw.body : raw.objects }];
    var pages = [];
    var total = 0;
    for (var pi = 0; pi < src.length && pi < MAX_PAGES; pi++) {
      var sp = src[pi] && typeof src[pi] === 'object' ? src[pi] : {};
      var page = {};
      for (var pk in sp) {
        if (own(sp, pk) && !BAD_KEYS[pk] && pk !== 'id' && pk !== 'bg' && pk !== 'body' && pk !== 'objects' && pk !== 'guides') {
          var pv = cloneSafe(sp[pk], 0);
          if (pv !== undefined) page[pk] = pv;
        }
      }
      page.id = validId(sp.id) && !used[sp.id] ? sp.id : '';
      if (page.id) used[page.id] = true;
      var bg = validColor(sp.bg);
      if (bg) page.bg = bg;
      page.guides = [];
      if (Array.isArray(sp.guides)) {
        sp.guides.forEach(function (g) {
          if (g && (g.a === 'x' || g.a === 'y') && isFinite(num(g.p, NaN)) && page.guides.length < 100) page.guides.push({ a: g.a, p: round(num(g.p, 0)) });
        });
      }
      page.body = [];
      var body = Array.isArray(sp.body) ? sp.body : (Array.isArray(sp.objects) ? sp.objects : []);
      for (var i = 0; i < body.length; i++) {
        if (total >= cx.maxObjects) break;
        var o = normalizeObject(body[i], cx, null);
        if (!o) continue;
        if (o.id && used[o.id]) o.id = '';
        if (o.id) used[o.id] = true;
        page.body.push(o);
        total++;
      }
      pages.push(page);
    }
    if (!pages.length) pages.push({ id: '', guides: [], body: [] });
    pages.forEach(function (pg) {
      if (!pg.id) pg.id = uid(used, 'p');
      pg.body.forEach(function (o) { if (!o.id) o.id = uid(used, 'o'); });
      // z: Reihenfolge im Feld ist maßgebend, z (falls vorhanden) sortiert stabil davor
    });
    var extra = {};
    for (var k in raw) {
      if (own(raw, k) && !BAD_KEYS[k] && k !== 'schema' && k !== 'page' && k !== 'pages' && k !== 'body' && k !== 'objects') {
        var ev = cloneSafe(raw[k], 0);
        if (ev !== undefined) extra[k] = ev;
      }
    }
    return { pages: pages, extra: extra };
  }
  /* Seiten mit z-Angaben: stabil nach z sortieren (fehlendes z = Position). */
  function sortByZ(rawBody) {
    if (!Array.isArray(rawBody)) return rawBody;
    var hasZ = rawBody.some(function (o) { return o && typeof o === 'object' && isFinite(num(o.z, NaN)); });
    if (!hasZ) return rawBody;
    return rawBody.map(function (o, i) { return { o: o, i: i, z: o && typeof o === 'object' && isFinite(num(o.z, NaN)) ? num(o.z, 0) : i }; })
      .sort(function (a, b) { return a.z - b.z || a.i - b.i; }).map(function (e) { return e.o; });
  }

  /* ---------- Gemeinsame Zeichenfunktion ---------- */

  function el(tag, cls) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    return e;
  }
  function safeAssetURL(u) {
    if (typeof u !== 'string' || u.length > 2048) return '';
    if (/^\/(?!\/)/.test(u)) return u;
    if (/^blob:/.test(u)) return u;
    if (/^data:image\/(?:png|jpeg|gif|webp);base64,[A-Za-z0-9+\/=]+$/.test(u)) return u;
    return '';
  }

  /* Gemeinsame Textformatierung (Schrift, Farbe, Ausrichtung ...) – nur geprüfte Werte. */
  function applyTextStyle(e, st, ctx) {
    st = st || {};
    if (st.size != null) e.style.fontSize = ctx.len(st.size);
    if (st.bold) e.style.fontWeight = '700';
    if (st.italic) e.style.fontStyle = 'italic';
    if (st.align) e.style.textAlign = st.align;
    if (st.fg) e.style.color = st.fg;
    if (st.font && ctx.fonts && ctx.fonts[st.font]) {
      var fam = ctx.fonts[st.font];
      if (typeof fam === 'object') fam = fam.family;
      if (typeof fam === 'string' && !/[;{}<>\\]/.test(fam)) e.style.fontFamily = fam;
    }
    if (st.line != null) e.style.lineHeight = String(st.line);
    if (st.valign) {
      e.style.display = 'flex';
      e.style.flexDirection = 'column';
      e.style.justifyContent = st.valign === 'middle' ? 'center' : (st.valign === 'bottom' ? 'flex-end' : 'flex-start');
    }
  }
  function applyBoxStyle(e, st, ctx) {
    st = st || {};
    if (st.bg) e.style.backgroundColor = st.bg;
    if (st.border > 0 && st.borderColor) {
      e.style.borderStyle = 'solid';
      e.style.borderWidth = ctx.len(st.border);
      e.style.borderColor = st.borderColor;
    }
    if (st.radius > 0) e.style.borderRadius = ctx.len(st.radius);
  }

  function setGeom(e, o, prof) {
    e.style.left = (o.x / prof.w * 100) + '%';
    e.style.top = (o.y / prof.h * 100) + '%';
    e.style.width = (o.w / prof.w * 100) + '%';
    e.style.height = (o.h / prof.h * 100) + '%';
    e.style.transform = o.rot ? 'rotate(' + o.rot + 'deg)' : '';
  }

  /* renderPage: zeichnet Seite pageIndex von doc ({ page, pages }) in target. Vorschau und Player rufen
     dieselbe Funktion. opts: fonts, assetURL(id), resolve(text), editor, decorate(el, obj, index).
     Rückgabe: { page, map } (map: Objektkennung -> Element). */
  function renderPage(doc, pageIndex, target, opts) {
    opts = opts || {};
    var prof = normProfile(doc && doc.page);
    var pg = doc && doc.pages && doc.pages[pageIndex] ? doc.pages[pageIndex] : { body: [] };
    var ctx = {
      page: prof,
      fonts: opts.fonts || {},
      editor: !!opts.editor,
      len: function (v) { return (v / prof.w * 100) + 'cqw'; },
      asset: function (id) { return typeof opts.assetURL === 'function' ? safeAssetURL(opts.assetURL(id)) : ''; },
      resolve: function (t) { return typeof opts.resolve === 'function' ? String(opts.resolve(t)) : t; },
      applyTextStyle: applyTextStyle,
      applyBoxStyle: applyBoxStyle
    };
    target.textContent = '';
    var page = el('div', 'pdh-d-page');
    page.style.position = 'relative';
    page.style.overflow = 'hidden';
    page.style.width = '100%';
    page.style.aspectRatio = prof.w + ' / ' + prof.h;
    page.style.containerType = 'inline-size';
    if (validColor(pg.bg)) { page.style.backgroundColor = pg.bg; page.style.setProperty('--d-ink', inkFor(pg.bg)); }
    var map = {};
    var body = pg.body || [];
    for (var i = 0; i < body.length; i++) {
      var o = body[i];
      if (o.hidden && !ctx.editor) continue;
      var e = el('div', 'pdh-d-obj pdh-d-t-' + String(o.type).replace(/[^a-z0-9_-]/g, '-'));
      e.style.position = 'absolute';
      e.style.boxSizing = 'border-box';
      setGeom(e, o, prof);
      var op = o.style && o.style.opacity;
      if (op != null && op < 100) e.style.opacity = String(op / 100);
      if (o.hidden) e.classList.add('pdh-d-hid');
      var def = REG[o.type];
      if (def && def.draw) {
        try { def.draw(e, o, ctx); } catch (err) { e.classList.add('pdh-d-err'); }
      } else {
        e.classList.add('pdh-d-unknown');
        e.textContent = T('Unbekanntes Objekt');
      }
      if (opts.decorate) opts.decorate(e, o, i);
      map[o.id] = e;
      page.appendChild(e);
    }
    target.appendChild(page);
    return { page: page, map: map };
  }

  /* Öffentliche, eigenständige Zeichnung einer Definition (z. B. Player): normalisiert und zeichnet. */
  function render(docRaw, target, opts) {
    opts = opts || {};
    var prof = normProfile(opts.page || (docRaw && docRaw.page));
    var cx = { profile: prof, fonts: opts.fonts || {}, minSize: 0.5, maxObjects: MAX_OBJECTS };
    if (docRaw && typeof docRaw === 'object' && Array.isArray(docRaw.pages)) {
      docRaw = Object.assign({}, docRaw, { pages: docRaw.pages.map(function (p) { return p && typeof p === 'object' ? Object.assign({}, p, { body: sortByZ(p.body) }) : p; }) });
    }
    var nd = normalizeDoc(docRaw, cx);
    return renderPage({ page: prof, pages: nd.pages }, clamp(Math.floor(num(opts.pageIndex, 0)), 0, nd.pages.length - 1), target, opts);
  }

  /* ---------- Eingebaute Zeichner ---------- */

  function unitSize(p) { return p.unit === 'pct' ? 4 : round(p.w * 0.02, 2); }

  register('text', {
    label: 'Text',
    defaults: function (p) {
      return { x: p.w * 0.1, y: p.h * 0.1, w: p.w * 0.4, h: p.h * 0.15, text: T('Text'), style: { size: unitSize(p) } };
    },
    ownKeys: ['text', 'runs', 'p'],
    sanitize: function (o, r, cx) {
      o.text = typeof r.text === 'string' ? r.text.slice(0, MAX_TEXT) : '';
      var runs = normRuns(r.runs, cx);
      if (runs && runs.length) o.runs = runs;
      if (typeof r.p === 'string' && PKINDS[r.p]) o.p = r.p;
    },
    draw: function (e, o, ctx) {
      e.classList.add('pdh-d-text');
      e.style.whiteSpace = 'pre-wrap';
      e.style.overflow = 'hidden';
      e.style.overflowWrap = 'anywhere';
      ctx.applyTextStyle(e, o.style, ctx);
      ctx.applyBoxStyle(e, o.style, ctx);
      if (o.p === 'h1' || o.p === 'h2') e.style.fontWeight = '700';
      if (o.runs && o.runs.length) {
        o.runs.forEach(function (r) {
          var s = el('span');
          s.textContent = ctx.resolve(r.t);
          if (r.b) s.style.fontWeight = '700';
          if (r.i) s.style.fontStyle = 'italic';
          if (r.c) s.style.color = r.c;
          e.appendChild(s);
        });
      } else {
        e.textContent = (o.p === 'li' ? '• ' : '') + ctx.resolve(o.text || '');
      }
    },
    props: [
      { key: 'text', kind: 'textarea', label: 'Text' },
      { key: 'style.size', kind: 'number', label: 'Schriftgröße', min: 0.1 },
      { key: 'style.bold', kind: 'bool', label: 'Fett' },
      { key: 'style.italic', kind: 'bool', label: 'Kursiv' },
      { key: 'style.align', kind: 'select', label: 'Ausrichtung', options: [{ value: 'left', label: 'Links' }, { value: 'center', label: 'Zentriert' }, { value: 'right', label: 'Rechts' }] },
      { key: 'style.valign', kind: 'select', label: 'Senkrecht', options: [{ value: 'top', label: 'Oben' }, { value: 'middle', label: 'Mitte' }, { value: 'bottom', label: 'Unten' }] },
      { key: 'style.line', kind: 'number', label: 'Zeilenabstand', min: 0.5, max: 4 },
      { key: 'style.fg', kind: 'color', label: 'Textfarbe' },
      { key: 'style.bg', kind: 'color', label: 'Hintergrund' },
      { key: 'style.font', kind: 'font', label: 'Schrift' }
    ]
  });

  register('rect', {
    label: 'Rechteck',
    defaults: function (p) { return { x: p.w * 0.1, y: p.h * 0.1, w: p.w * 0.3, h: p.h * 0.2 }; },
    draw: function (e, o, ctx) { e.classList.add('pdh-d-rect'); ctx.applyBoxStyle(e, o.style, ctx); },
    props: [
      { key: 'style.bg', kind: 'color', label: 'Füllung' },
      { key: 'style.border', kind: 'number', label: 'Rand', min: 0, max: 100 },
      { key: 'style.borderColor', kind: 'color', label: 'Randfarbe' },
      { key: 'style.radius', kind: 'number', label: 'Ecken', min: 0 }
    ]
  });

  register('line', {
    label: 'Linie',
    defaults: function (p) { return { x: p.w * 0.1, y: p.h * 0.5, w: p.w * 0.4, h: p.unit === 'pct' ? 1 : 1, style: { border: 0.3 } }; },
    draw: function (e, o, ctx) {
      e.classList.add('pdh-d-line');
      var l = el('div');
      var t = o.style && o.style.border > 0 ? o.style.border : 0.3;
      l.style.position = 'absolute';
      l.style.left = '0';
      l.style.top = '50%';
      l.style.width = '100%';
      l.style.height = ctx.len(t);
      l.style.transform = 'translateY(-50%)';
      if (o.style && o.style.fg) l.style.backgroundColor = o.style.fg; else l.style.backgroundColor = 'currentColor';
      e.appendChild(l);
    },
    props: [
      { key: 'style.border', kind: 'number', label: 'Linienstärke', min: 0, max: 100 },
      { key: 'style.fg', kind: 'color', label: 'Farbe' }
    ]
  });

  register('image', {
    label: 'Bild',
    defaults: function (p) { return { x: p.w * 0.1, y: p.h * 0.1, w: p.w * 0.3, h: p.h * 0.3 }; },
    ownKeys: ['asset', 'alt', 'fit'],
    sanitize: function (o, r) {
      if (validId(r.asset)) o.asset = r.asset;
      o.alt = typeof r.alt === 'string' ? r.alt.slice(0, 300) : '';
      o.fit = FITS[r.fit] === 1 ? r.fit : 'contain';
    },
    draw: function (e, o, ctx) {
      e.classList.add('pdh-d-image');
      ctx.applyBoxStyle(e, o.style, ctx);
      e.style.overflow = 'hidden';
      var url = o.asset ? ctx.asset(o.asset) : '';
      if (url) {
        var im = el('img');
        im.alt = o.alt || '';
        im.draggable = false;
        im.src = url;
        im.style.width = '100%';
        im.style.height = '100%';
        im.style.objectFit = o.fit || 'contain';
        im.style.display = 'block';
        e.appendChild(im);
      } else {
        e.classList.add('pdh-d-ph');
        e.setAttribute('data-ph', T('Bild (noch kein Bild gewählt)'));
      }
    },
    props: [
      { key: 'asset', kind: 'asset', label: 'Bild' },
      { key: 'alt', kind: 'text', label: 'Alternativtext' },
      { key: 'fit', kind: 'select', label: 'Anpassung', options: [{ value: 'contain', label: 'Einpassen (ganz sichtbar)' }, { value: 'cover', label: 'Füllen' }, { value: 'fill', label: 'Strecken' }] },
      { key: 'style.border', kind: 'number', label: 'Rand', min: 0, max: 100 },
      { key: 'style.borderColor', kind: 'color', label: 'Randfarbe' },
      { key: 'style.radius', kind: 'number', label: 'Ecken', min: 0 }
    ]
  });

  /* ---------- Modell ---------- */

  var clipboard = null; // gemeinsam für alle Instanzen (Einfügen zwischen Seiten und Fenstern derselben Seite)

  function createModel(opt) {
    opt = opt || {};
    var profile = normProfile(opt.page);
    var cx = {
      profile: profile,
      fonts: opt.fonts || {},
      minSize: num(opt.minSize, 0.5),
      maxObjects: opt.maxObjects > 0 ? opt.maxObjects : MAX_OBJECTS
    };
    var allowTypes = Array.isArray(opt.types) ? opt.types : null;
    var readOnly = !!opt.readOnly;
    var rotMode = opt.rotate || false; // false | true | 'quarter'
    var history = createHistory(opt.historyLimit);
    var listeners = {};
    var m = { profile: profile, pages: [{ id: 'p1', guides: [], body: [] }], pageIndex: 0, selection: [], extra: {} };
    var snapCache = '';

    function on(name, fn) { (listeners[name] = listeners[name] || []).push(fn); return function () { off(name, fn); }; }
    function off(name, fn) { listeners[name] = (listeners[name] || []).filter(function (f) { return f !== fn; }); }
    function emit(name, data) {
      (listeners[name] || []).slice().forEach(function (f) { try { f(data); } catch (e) { if (G.console) G.console.error(e); } });
    }
    function snap() { return JSON.stringify(m.pages); }
    function body() { return m.pages[m.pageIndex].body; }
    function page() { return m.pages[m.pageIndex]; }
    function get(id) {
      for (var p = 0; p < m.pages.length; p++) {
        var b = m.pages[p].body;
        for (var i = 0; i < b.length; i++) if (b[i].id === id) return b[i];
      }
      return null;
    }
    function find(id) {
      var b = body();
      for (var i = 0; i < b.length; i++) if (b[i].id === id) return b[i];
      return null;
    }
    function usedIds() {
      var u = {};
      m.pages.forEach(function (p) { u[p.id] = true; p.body.forEach(function (o) { u[o.id] = true; if (o.group) u[o.group] = true; }); });
      return u;
    }
    function count() { var n = 0; m.pages.forEach(function (p) { n += p.body.length; }); return n; }
    function histState() {
      return { canUndo: history.canUndo(), canRedo: history.canRedo(), undoLabel: history.peekUndo(), redoLabel: history.peekRedo() };
    }
    function pruneSelection() {
      var keep = m.selection.filter(function (id) { return !!find(id); });
      var changed = keep.length !== m.selection.length;
      m.selection = keep;
      return changed;
    }
    function commit(label) {
      var after = snap();
      if (after === snapCache) return false;
      var before = snapCache;
      snapCache = after;
      history.push({
        label: label,
        undo: function () { restore(before); },
        redo: function () { restore(after); }
      });
      emit('change', { kind: 'commit', label: label });
      emit('history', histState());
      return true;
    }
    function restore(s) {
      m.pages = JSON.parse(s);
      snapCache = s;
      if (m.pageIndex >= m.pages.length) m.pageIndex = m.pages.length - 1;
      var ch = pruneSelection();
      emit('change', { kind: 'restore', label: '' });
      if (ch) emit('select', { ids: m.selection.slice() });
    }
    /* Laufende Änderung (Ziehen) verwerfen: zurück auf den letzten festgeschriebenen Stand. */
    function revert() {
      if (snap() !== snapCache) restore(snapCache);
    }
    function guard() { return !readOnly; }

    function groupOf(o) {
      return o.group ? body().filter(function (x) { return x.group === o.group; }) : [o];
    }
    function expand(ids) {
      var seen = {}, out = [];
      ids.forEach(function (id) {
        var o = find(id);
        if (!o) return;
        groupOf(o).forEach(function (g) { if (!seen[g.id]) { seen[g.id] = true; out.push(g.id); } });
      });
      return out;
    }
    function select(ids, mode) {
      ids = expand(Array.isArray(ids) ? ids : (ids ? [ids] : []));
      var cur = m.selection, next;
      if (mode === 'add') next = cur.concat(ids.filter(function (i) { return cur.indexOf(i) < 0; }));
      else if (mode === 'toggle') {
        var all = ids.length && ids.every(function (i) { return cur.indexOf(i) >= 0; });
        next = all ? cur.filter(function (i) { return ids.indexOf(i) < 0; }) : cur.concat(ids.filter(function (i) { return cur.indexOf(i) < 0; }));
      } else next = ids;
      if (next.length === cur.length && next.every(function (i, k) { return i === cur[k]; })) return;
      m.selection = next;
      emit('select', { ids: next.slice() });
    }
    function selected() { return m.selection.map(find).filter(Boolean); }
    function movable() { return selected().filter(function (o) { return !o.locked; }); }

    function defaultName(type) {
      var def = REG[type], n = 1;
      page().body.forEach(function (o) { if (o.type === type) n++; });
      return T(def && def.label ? def.label : type) + ' ' + n;
    }

    function add(type, p) {
      if (!guard() || !REG[type] || (allowTypes && allowTypes.indexOf(type) < 0) || count() >= cx.maxObjects) return null;
      var def = REG[type];
      var base = def.defaults ? def.defaults(profile) : {};
      var raw = Object.assign({}, base, p || {}, { type: type });
      if (base.style || (p && p.style)) raw.style = Object.assign({}, base.style || {}, (p && p.style) || {});
      var o = normalizeObject(raw, cx, null);
      if (!o) return null;
      o.id = uid(usedIds(), 'o');
      if (!o.name) o.name = defaultName(type);
      body().push(o);
      m.selection = [o.id];
      commit('Hinzufügen');
      emit('select', { ids: m.selection.slice() });
      return o;
    }
    function remove(ids) {
      if (!guard()) return 0;
      var set = {};
      expand(ids || m.selection).forEach(function (id) { var o = find(id); if (o && !o.locked) set[id] = true; });
      var n = Object.keys(set).length;
      if (!n) return 0;
      page().body = body().filter(function (o) { return !set[o.id]; });
      pruneSelection();
      commit('Löschen');
      emit('select', { ids: m.selection.slice() });
      return n;
    }
    /* patch: Felder des Objekts; patch.style wird eingemischt (null löscht den Eintrag). Alles wird neu geprüft. */
    function update(ids, patch, label) {
      var n = put(ids, patch);
      if (n) commit(label || 'Eigenschaft ändern');
      return n;
    }
    /* Mehrere Objekte verschieden ändern, als ein Schritt für „Rückgängig“. list: [[ID, patch], …] */
    function updateEach(list, label) {
      var n = 0;
      (list || []).forEach(function (x) { n += put([x[0]], x[1]); });
      if (n) commit(label || 'Eigenschaft ändern');
      return n;
    }
    function put(ids, patch) {
      if (!guard() || !patch) return 0;
      var n = 0;
      (ids || m.selection).forEach(function (id) {
        var o = find(id);
        if (!o || o.fixed) return;
        var keys = Object.keys(patch);
        // Gesperrte Objekte: nur Name, gesperrt, ausgeblendet ändern
        if (o.locked && keys.some(function (k) { return k !== 'locked' && k !== 'hidden' && k !== 'name'; })) return;
        if (rotMode === false && own(patch, 'rot')) { patch = Object.assign({}, patch); delete patch.rot; }
        var raw = Object.assign({}, o);
        keys.forEach(function (k) {
          if (BAD_KEYS[k] || k === 'id' || k === 'type') return;
          if (k === 'style') return;
          raw[k] = patch[k];
        });
        if (patch.style && typeof patch.style === 'object') {
          var st = Object.assign({}, o.style);
          Object.keys(patch.style).forEach(function (sk) {
            if (BAD_KEYS[sk]) return;
            if (patch.style[sk] === null || patch.style[sk] === '' || patch.style[sk] === false) delete st[sk]; else st[sk] = patch.style[sk];
          });
          raw.style = st;
        }
        if (rotMode === 'quarter' && own(raw, 'rot')) raw.rot = Math.round(normRot(raw.rot) / 90) * 90 % 360;
        var no = normalizeObject(raw, cx, o);
        if (!no) return;
        no.id = o.id;
        var b = body(), idx = b.indexOf(o);
        b[idx] = no;
        n++;
      });
      return n;
    }
    function translate(ids, dx, dy, label) {
      if (!guard()) return 0;
      var n = 0;
      (ids || m.selection).forEach(function (id) {
        var o = find(id);
        if (o && !o.locked) { o.x = round(o.x + dx); o.y = round(o.y + dy); n++; }
      });
      if (n) commit(label || 'Verschieben');
      return n;
    }
    function applyDeltas(map, label) {
      var n = 0;
      Object.keys(map).forEach(function (id) {
        var o = find(id), d = map[id];
        if (o && !o.locked && (d.dx || d.dy)) { o.x = round(o.x + d.dx); o.y = round(o.y + d.dy); n++; }
      });
      if (n) commit(label);
      return n;
    }
    function align(mode) {
      if (!guard()) return 0;
      var list = movable();
      if (!list.length) return 0;
      var ref = list.length === 1 ? { x: 0, y: 0, w: profile.w, h: profile.h } : null;
      return applyDeltas(alignDeltas(list, mode, ref), 'Ausrichten');
    }
    function distribute(axisName) {
      if (!guard()) return 0;
      return applyDeltas(distributeDeltas(movable(), axisName), 'Verteilen');
    }
    function sameSize(dim) {
      if (!guard()) return 0;
      var list = selected();
      if (list.length < 2) return 0;
      var ref = list[0], n = 0;
      list.slice(1).forEach(function (o) {
        if (o.locked) return;
        if (dim === 'w' || dim === 'both') o.w = ref.w;
        if (dim === 'h' || dim === 'both') o.h = ref.h;
        n++;
      });
      if (n) commit('Gleiche Größe');
      return n;
    }
    function order(mode) {
      if (!guard() || !m.selection.length) return false;
      var before = body().map(function (o) { return o.id; }).join();
      page().body = reorder(body(), m.selection, mode);
      if (body().map(function (o) { return o.id; }).join() === before) return false;
      commit('Ebene ändern');
      return true;
    }
    function group() {
      if (!guard() || m.selection.length < 2) return false;
      var gid = uid(usedIds(), 'g');
      selected().forEach(function (o) { o.group = gid; });
      commit('Gruppieren');
      return true;
    }
    function ungroup() {
      if (!guard()) return false;
      var n = 0;
      selected().forEach(function (o) { if (o.group) { delete o.group; n++; } });
      if (n) commit('Gruppierung aufheben');
      return n > 0;
    }
    function cloneObjects(list, offset) {
      var used = usedIds(), gmap = {}, out = [];
      list.forEach(function (src) {
        var o = JSON.parse(JSON.stringify(src));
        o = normalizeObject(o, cx, null);
        if (!o) return;
        o.id = uid(used, 'o');
        o.x = round(o.x + offset); o.y = round(o.y + offset);
        o.locked = false;
        delete o.fixed; delete o.lock; // eine Kopie ist nie gesperrt
        if (o.group) { gmap[o.group] = gmap[o.group] || uid(used, 'g'); o.group = gmap[o.group]; }
        out.push(o);
      });
      return out;
    }
    function copy() {
      var list = selected();
      if (!list.length) return false;
      clipboard = JSON.stringify(list);
      return true;
    }
    function insertClones(list, label) {
      var room = cx.maxObjects - count();
      if (room <= 0 || !list.length) return false;
      list = list.slice(0, room);
      list.forEach(function (o) { body().push(o); });
      m.selection = list.map(function (o) { return o.id; });
      commit(label);
      emit('select', { ids: m.selection.slice() });
      return true;
    }
    function pasteStep() { return profile.unit === 'mm' ? 5 : 2; }
    function paste() {
      if (!guard() || !clipboard) return false;
      var src;
      try { src = JSON.parse(clipboard); } catch (e) { return false; }
      if (!Array.isArray(src)) return false;
      return insertClones(cloneObjects(src, pasteStep()), 'Einfügen');
    }
    function duplicate() {
      if (!guard()) return false;
      var list = selected();
      if (!list.length) return false;
      return insertClones(cloneObjects(list, pasteStep()), 'Duplizieren');
    }
    function cut() { if (!copy()) return false; return remove() > 0; }
    function selectAll() {
      select(body().filter(function (o) { return !o.hidden; }).map(function (o) { return o.id; }));
    }
    function toggleFlag(flag) {
      if (!guard()) return 0;
      var list = selected().filter(function (o) { return !o.fixed; });
      if (!list.length) return 0;
      var val = !list.every(function (o) { return o[flag]; });
      list.forEach(function (o) { o[flag] = val; });
      commit(flag === 'locked' ? 'Sperren' : 'Ausblenden');
      return list.length;
    }

    /* Seiten */
    function setPage(i) {
      i = clamp(Math.floor(num(i, 0)), 0, m.pages.length - 1);
      if (i === m.pageIndex) return;
      m.pageIndex = i;
      m.selection = [];
      emit('page', { index: i });
      emit('select', { ids: [] });
      emit('change', { kind: 'page', label: '' });
    }
    function addPage() {
      if (!guard() || m.pages.length >= MAX_PAGES) return false;
      m.pages.splice(m.pageIndex + 1, 0, { id: uid(usedIds(), 'p'), guides: [], body: [] });
      m.pageIndex++;
      m.selection = [];
      commit('Seite hinzufügen');
      emit('page', { index: m.pageIndex });
      emit('select', { ids: [] });
      return true;
    }
    function removePage(i) {
      if (!guard() || m.pages.length < 2) return false;
      i = i == null ? m.pageIndex : i;
      if (i < 0 || i >= m.pages.length) return false;
      m.pages.splice(i, 1);
      m.pageIndex = Math.min(m.pageIndex, m.pages.length - 1);
      m.selection = [];
      commit('Seite entfernen');
      emit('page', { index: m.pageIndex });
      emit('select', { ids: [] });
      return true;
    }
    function setPageBackground(color) {
      if (!guard()) return false;
      var c = validColor(color);
      if (c) page().bg = c; else delete page().bg;
      return commit('Hintergrund');
    }
    function addGuide(a, p) {
      if (!guard() || (a !== 'x' && a !== 'y') || !isFinite(num(p, NaN)) || page().guides.length >= 100) return false;
      page().guides.push({ a: a, p: round(num(p, 0)) });
      return commit('Hilfslinie');
    }
    function removeGuide(i) {
      if (!guard() || !page().guides[i]) return false;
      page().guides.splice(i, 1);
      return commit('Hilfslinie');
    }

    function load(raw) {
      if (typeof raw === 'string') { try { raw = JSON.parse(raw); } catch (e) { raw = null; } }
      if (raw &&typeof raw === 'object' && !Array.isArray(raw) && Array.isArray(raw.pages)) {
        raw = Object.assign({}, raw, { pages: raw.pages.map(function (p) { return p && typeof p === 'object' ? Object.assign({}, p, { body: sortByZ(p.body || p.objects) }) : p; }) });
      }
      var nd = normalizeDoc(raw, cx);
      m.pages = nd.pages;
      m.extra = nd.extra;
      m.pageIndex = 0;
      m.selection = [];
      history.clear();
      snapCache = snap();
      emit('change', { kind: 'load', label: '' });
      emit('select', { ids: [] });
      emit('history', histState());
      return m;
    }
    function serialize() {
      var out = {};
      Object.keys(m.extra).forEach(function (k) { out[k] = JSON.parse(JSON.stringify(m.extra[k])); });
      out.schema = SCHEMA;
      out.page = { w: profile.w, h: profile.h, unit: profile.unit };
      out.pages = m.pages.map(function (p) {
        var q = {};
        Object.keys(p).forEach(function (k) { if (k !== 'body' && k !== 'guides') q[k] = JSON.parse(JSON.stringify(p[k])); });
        if (p.guides && p.guides.length) q.guides = JSON.parse(JSON.stringify(p.guides));
        q.body = p.body.map(function (o, i) { var c = JSON.parse(JSON.stringify(o)); c.z = i; return c; });
        return q;
      });
      return out;
    }
    function undo() {
      if (!guard()) return false;
      var c = history.undo();
      if (c) { emit('history', histState()); return c.label || true; }
      return false;
    }
    function redo() {
      if (!guard()) return false;
      var c = history.redo();
      if (c) { emit('history', histState()); return c.label || true; }
      return false;
    }

    load({});
    if (opt.doc) load(opt.doc);

    return {
      profile: profile, cx: cx, state: m, history: history,
      on: on, off: off, load: load, serialize: serialize,
      body: body, page: page, get: get, find: find, selected: selected,
      select: select, selectAll: selectAll, selection: function () { return m.selection.slice(); },
      add: add, remove: remove, update: update, updateEach: updateEach, translate: translate, align: align, distribute: distribute,
      sameSize: sameSize, order: order, group: group, ungroup: ungroup, copy: copy, cut: cut, paste: paste, duplicate: duplicate,
      toggleLocked: function () { return toggleFlag('locked'); }, toggleHidden: function () { return toggleFlag('hidden'); },
      setPage: setPage, addPage: addPage, removePage: removePage, setPageBackground: setPageBackground,
      addGuide: addGuide, removeGuide: removeGuide,
      commit: commit, revert: revert, undo: undo, redo: redo,
      histState: histState, expand: expand, readOnly: function () { return readOnly; },
      rotMode: function () { return rotMode; }, snapshot: snap, defaultName: defaultName
    };
  }

  /* ---------- Oberfläche ---------- */

  function create(container, options) {
    options = options || {};
    var model = createModel(options);
    var profile = model.profile;
    var readOnly = model.readOnly();
    var rotMode = model.rotMode();
    var fonts = options.fonts || {};
    var grid = num(options.grid, 0);
    var snapOn = options.snap !== false;
    var step = num(options.step, profile.unit === 'mm' ? 1 : 0.5);
    var zoom = 1;
    var drag = null;
    var pointers = {};
    var guidesShown = { vx: [], vy: [] };
    var destroyed = false;
    var focusId = null;
    var pageEl = null;
    var objEls = {};

    var root = el('div', 'pdh-d');
    root.setAttribute('role', 'group');
    root.setAttribute('aria-label', T('Designer'));
    var scroll = el('div', 'pdh-d-scroll');
    var stage = el('div', 'pdh-d-stage');
    var host = el('div', 'pdh-d-host');
    var ov = el('div', 'pdh-d-ov');
    var live = el('div', 'pdh-d-live');
    live.setAttribute('role', 'status');
    live.setAttribute('aria-live', 'polite');
    stage.appendChild(host);
    stage.appendChild(ov);
    scroll.appendChild(stage);
    root.appendChild(scroll);
    root.appendChild(live);
    container.textContent = '';
    container.appendChild(root);

    function announce(msg) { live.textContent = ''; live.textContent = msg; }
    function typeLabel(t) { var d = REG[t]; return T(d && d.label ? d.label : t); }

    /* --- Maße --- */
    function pageRect() { return pageEl ? pageEl.getBoundingClientRect() : { left: 0, top: 0, width: 1, height: 1 }; }
    function scale() { return pageRect().width / profile.w; }
    function toUnits(ev) {
      var r = pageRect();
      return { x: (ev.clientX - r.left) / r.width * profile.w, y: (ev.clientY - r.top) / r.height * profile.h };
    }
    function layout() {
      var pad = 16;
      var aw = Math.max(40, scroll.clientWidth - 2 * pad);
      var ah = scroll.clientHeight - 2 * pad;
      var fitW = ah > 40 ? Math.min(aw, ah * profile.w / profile.h) : aw;
      var w = Math.max(40, fitW * zoom);
      stage.style.width = Math.round(w) + 'px';
      stage.style.height = Math.round(w * profile.h / profile.w) + 'px';
      stage.style.margin = pad + 'px auto';
    }

    /* --- Zeichnen --- */
    function objLabel(o) {
      var s = T('{name}, {type}, Position {x} / {y}, Größe {w} × {h}', {
        name: o.name || typeLabel(o.type), type: typeLabel(o.type), x: round(o.x, 1), y: round(o.y, 1), w: round(o.w, 1), h: round(o.h, 1)
      });
      if (o.locked) s += ', ' + T('gesperrt');
      if (o.hidden) s += ', ' + T('ausgeblendet');
      return s;
    }
    function decorate(e, o, idx) {
      e.setAttribute('role', 'option');
      e.setAttribute('data-id', o.id);
      e.setAttribute('aria-label', objLabel(o));
      var sel = model.state.selection.indexOf(o.id) >= 0;
      e.setAttribute('aria-selected', sel ? 'true' : 'false');
      e.setAttribute('aria-posinset', String(idx + 1));
      e.setAttribute('aria-setsize', String(model.body().length));
      if (sel) e.classList.add('pdh-d-selected');
      if (o.locked) e.classList.add('pdh-d-locked');
      if (o.fixed) e.classList.add('pdh-d-fixed');
      e.tabIndex = -1;
    }
    function updateRoving() {
      var b = model.body(), target = model.state.selection[0] || (b[0] && b[0].id);
      Object.keys(objEls).forEach(function (id) { objEls[id].tabIndex = id === target ? 0 : -1; });
    }
    function render() {
      if (destroyed) return;
      var hadFocus = root.contains(document.activeElement);
      var res = renderPage({ page: profile, pages: model.state.pages }, model.state.pageIndex, host, {
        fonts: fonts, editor: true, assetURL: options.assetURL, resolve: options.resolve, decorate: decorate
      });
      pageEl = res.page;
      objEls = res.map;
      pageEl.setAttribute('role', 'listbox');
      pageEl.setAttribute('aria-multiselectable', 'true');
      pageEl.setAttribute('aria-label', T('Entwurfsfläche'));
      if (!model.body().length) pageEl.setAttribute('data-empty', T('Noch keine Objekte'));
      updateRoving();
      layout();
      drawOverlay();
      if (hadFocus) {
        var f = focusId && objEls[focusId] ? objEls[focusId] : null;
        if (f) f.focus({ preventScroll: true }); else if (!root.contains(document.activeElement)) pageEl.tabIndex = -1, pageEl.focus({ preventScroll: true });
      }
    }
    function refreshGeom(ids) {
      ids.forEach(function (id) {
        var o = model.find(id), e = objEls[id];
        if (o && e) setGeom(e, o, profile);
      });
      drawOverlay();
    }

    var HANDLES = [['nw', -1, -1], ['n', 0, -1], ['ne', 1, -1], ['e', 1, 0], ['se', 1, 1], ['s', 0, 1], ['sw', -1, 1], ['w', -1, 0]];
    function px(v) { return (v * scale()) + 'px'; }
    function placeBox(b, r, rot) {
      b.style.left = px(r.x); b.style.top = px(r.y); b.style.width = px(r.w); b.style.height = px(r.h);
      b.style.transform = rot ? 'rotate(' + rot + 'deg)' : '';
    }
    function drawOverlay() {
      ov.textContent = '';
      if (!pageEl) return;
      var pg = model.page();
      (pg.guides || []).forEach(function (g) { ov.appendChild(guideLine(g.a, g.p, 'pdh-d-guide')); });
      guidesShown.vx.forEach(function (p) { ov.appendChild(guideLine('x', p, 'pdh-d-snap')); });
      guidesShown.vy.forEach(function (p) { ov.appendChild(guideLine('y', p, 'pdh-d-snap')); });
      var sel = model.selected();
      sel.forEach(function (o) {
        var b = el('div', 'pdh-d-sel' + (o.locked ? ' pdh-d-sel-locked' : ''));
        placeBox(b, o, o.rot);
        ov.appendChild(b);
      });
      if (!sel.length || readOnly || drag && drag.type === 'marquee') return;
      var single = sel.length === 1;
      var box = single ? sel[0] : unionBBox(sel);
      var gb = el('div', 'pdh-d-hbox' + (single ? '' : ' pdh-d-hbox-multi'));
      placeBox(gb, box, single ? box.rot : 0);
      if (sel.every(function (o) { return o.locked; })) { ov.appendChild(gb); return; }
      HANDLES.forEach(function (h) {
        var d = el('div', 'pdh-d-h pdh-d-h-' + h[0]);
        d.setAttribute('data-handle', h[0]);
        d.style.left = ((h[1] + 1) * 50) + '%';
        d.style.top = ((h[2] + 1) * 50) + '%';
        gb.appendChild(d);
      });
      if (rotMode && single) {
        var rh = el('div', 'pdh-d-h pdh-d-h-rot');
        rh.setAttribute('data-handle', 'rot');
        rh.style.left = '50%';
        gb.appendChild(rh);
      }
      ov.appendChild(gb);
    }
    function guideLine(a, p, cls) {
      var g = el('div', cls + ' ' + cls + '-' + a);
      if (a === 'x') g.style.left = px(p); else g.style.top = px(p);
      return g;
    }

    /* --- Ereignisse nach außen --- */
    model.on('change', function (e) {
      render();
      emitOut('change', e);
    });
    model.on('select', function (e) {
      if (pageEl) {
        Object.keys(objEls).forEach(function (id) {
          var sel = e.ids.indexOf(id) >= 0;
          objEls[id].setAttribute('aria-selected', sel ? 'true' : 'false');
          objEls[id].classList.toggle('pdh-d-selected', sel);
        });
        updateRoving();
        drawOverlay();
      }
      announce(e.ids.length === 0 ? T('Keine Auswahl') : (e.ids.length === 1 ? objLabel(model.find(e.ids[0]) || { type: 'text', x: 0, y: 0, w: 0, h: 0 }) : T('{n} Objekte ausgewählt', { n: e.ids.length })));
      emitOut('select', e);
    });
    model.on('history', function (e) { emitOut('history', e); });
    model.on('page', function (e) { emitOut('page', e); });
    var outL = {};
    function emitOut(name, data) {
      (outL[name] || []).slice().forEach(function (f) { try { f(data); } catch (err) { if (G.console) G.console.error(err); } });
    }

    /* --- Zeiger --- */
    function isFormField(t) {
      return t && t.closest && t.closest('input,textarea,select,[contenteditable="true"]');
    }
    function targets(exclude) {
      var tx = [0, profile.w / 2, profile.w], ty = [0, profile.h / 2, profile.h];
      model.page().guides.forEach(function (g) { (g.a === 'x' ? tx : ty).push(g.p); });
      model.body().forEach(function (o) {
        if (exclude[o.id] || o.hidden) return;
        var b = objBBox(o);
        tx.push(b.x, b.x + b.w / 2, b.x + b.w);
        ty.push(b.y, b.y + b.h / 2, b.y + b.h);
      });
      return { x: tx, y: ty };
    }
    function tol() { return 6 / Math.max(scale(), 0.0001); }

    function onDown(ev) {
      if (readOnly && ev.target.closest && ev.target.closest('[data-handle]')) return;
      if (ev.pointerType === 'mouse' && ev.button !== 0) return;
      if (isFormField(ev.target)) return;
      pointers[ev.pointerId] = { x: ev.clientX, y: ev.clientY };
      try { stage.setPointerCapture(ev.pointerId); } catch (e) { /* ohne Zeigerbindung weiter */ }
      var ids = Object.keys(pointers);
      if (ids.length === 2) { startPinch(); return; }
      if (ids.length > 2) return;
      var hEl = ev.target.closest && ev.target.closest('[data-handle]');
      if (hEl && !readOnly) { startHandle(ev, hEl.getAttribute('data-handle')); ev.preventDefault(); return; }
      var oe = ev.target.closest && ev.target.closest('.pdh-d-obj');
      var id = oe ? oe.getAttribute('data-id') : null;
      var o = id ? model.find(id) : null;
      if (o) {
        var already = model.state.selection.indexOf(id) >= 0;
        if (ev.shiftKey) model.select([id], 'toggle');
        else if (!already) model.select([id]);
        focusId = id;
        if (objEls[id]) objEls[id].focus({ preventScroll: true });
        ev.preventDefault();
        var list = model.selected().filter(function (x) { return !x.locked; });
        if (!readOnly && list.length) {
          drag = { type: 'move', sx: ev.clientX, sy: ev.clientY, start: toUnits(ev), orig: {}, moved: false, id: id, already: already && !ev.shiftKey };
          list.forEach(function (x) { drag.orig[x.id] = { x: x.x, y: x.y }; });
          drag.box0 = unionBBox(list);
          drag.excl = {};
          list.forEach(function (x) { drag.excl[x.id] = true; });
        } else drag = { type: 'click', moved: false };
        return;
      }
      // leere Fläche
      if (ev.pointerType === 'touch') {
        drag = { type: 'pan', sx: ev.clientX, sy: ev.clientY, l: scroll.scrollLeft, t: scroll.scrollTop, moved: false };
      } else {
        drag = { type: 'marquee', sx: ev.clientX, sy: ev.clientY, start: toUnits(ev), add: ev.shiftKey, moved: false, base: ev.shiftKey ? model.selection() : [] };
        if (!ev.shiftKey) model.select([]);
        try { pageEl.focus({ preventScroll: true }); } catch (e) { /* ohne Fokus weiter */ }
      }
      ev.preventDefault();
    }
    function startHandle(ev, name) {
      var sel = model.selected().filter(function (o) { return !o.locked; });
      if (!sel.length) return;
      var orig = {};
      sel.forEach(function (o) { orig[o.id] = { x: o.x, y: o.y, w: o.w, h: o.h, rot: o.rot }; });
      if (name === 'rot') {
        var o = sel[0], b = pageRect();
        var cx = b.left + (o.x + o.w / 2) * scale(), cy = b.top + (o.y + o.h / 2) * scale();
        drag = { type: 'rotate', id: o.id, cx: cx, cy: cy, base: o.rot, a0: Math.atan2(ev.clientY - cy, ev.clientX - cx), moved: false };
        return;
      }
      var hh = HANDLES.filter(function (h) { return h[0] === name; })[0];
      if (!hh) return;
      drag = {
        type: 'resize', hx: hh[1], hy: hh[2], start: toUnits(ev), orig: orig, ids: sel.map(function (o) { return o.id; }),
        single: sel.length === 1, box0: sel.length === 1 ? { x: sel[0].x, y: sel[0].y, w: sel[0].w, h: sel[0].h, rot: sel[0].rot } : (function () { var u = unionBBox(sel); u.rot = 0; return u; })(),
        moved: false
      };
    }
    function startPinch() {
      if (drag && drag.moved) model.revert();
      drag = null;
      var ids = Object.keys(pointers), a = pointers[ids[0]], b = pointers[ids[1]];
      drag = { type: 'pinch', d0: Math.hypot(a.x - b.x, a.y - b.y) || 1, z0: zoom };
    }
    function onMove(ev) {
      if (pointers[ev.pointerId]) { pointers[ev.pointerId].x = ev.clientX; pointers[ev.pointerId].y = ev.clientY; }
      if (!drag) return;
      var ids, a, b;
      if (drag.type === 'pinch') {
        ids = Object.keys(pointers);
        if (ids.length < 2) return;
        a = pointers[ids[0]]; b = pointers[ids[1]];
        setZoom(drag.z0 * (Math.hypot(a.x - b.x, a.y - b.y) / drag.d0));
        return;
      }
      if (drag.type === 'click') return;
      var dxp = ev.clientX - drag.sx, dyp = ev.clientY - drag.sy;
      if (!drag.moved && drag.type !== 'rotate' && drag.type !== 'resize' && Math.hypot(dxp, dyp) < 3) return;
      drag.moved = true;
      var cur;
      if (drag.type === 'pan') {
        scroll.scrollLeft = drag.l - dxp; scroll.scrollTop = drag.t - dyp;
      } else if (drag.type === 'marquee') {
        drawMarquee(ev);
      } else if (drag.type === 'move') {
        cur = toUnits(ev);
        var dx = cur.x - drag.start.x, dy = cur.y - drag.start.y;
        if (ev.shiftKey) { if (Math.abs(dx) > Math.abs(dy)) dy = 0; else dx = 0; }
        guidesShown = { vx: [], vy: [] };
        if (snapOn && !ev.altKey) {
          var t = targets(drag.excl);
          var sn = snapMove({ x: drag.box0.x + dx, y: drag.box0.y + dy, w: drag.box0.w, h: drag.box0.h }, t.x, t.y, tol(), grid);
          dx += sn.dx; dy += sn.dy; guidesShown = { vx: sn.vx, vy: sn.vy };
        }
        Object.keys(drag.orig).forEach(function (id) {
          var o = model.find(id);
          if (o) { o.x = round(drag.orig[id].x + dx); o.y = round(drag.orig[id].y + dy); }
        });
        refreshGeom(Object.keys(drag.orig));
      } else if (drag.type === 'resize') {
        cur = toUnits(ev);
        var ddx = cur.x - drag.start.x, ddy = cur.y - drag.start.y;
        var keep = ev.shiftKey;
        var nr = resizeRect(drag.box0, drag.hx, drag.hy, ddx, ddy, { min: model.cx.minSize, keepAspect: keep });
        guidesShown = { vx: [], vy: [] };
        if (snapOn && !ev.altKey && !keep && !drag.box0.rot) {
          var tt = targets(Object.keys(drag.orig).reduce(function (m2, i) { m2[i] = true; return m2; }, {}));
          if (drag.hx === 1) { var sr = snapCoord(nr.x + nr.w, tt.x, tol()); if (sr !== null) { nr.w = Math.max(sr - nr.x, model.cx.minSize); guidesShown.vx.push(sr); } }
          if (drag.hx === -1) { var sl = snapCoord(nr.x, tt.x, tol()); if (sl !== null) { var rr = nr.x + nr.w; nr.x = sl; nr.w = Math.max(rr - sl, model.cx.minSize); guidesShown.vx.push(sl); } }
          if (drag.hy === 1) { var sb = snapCoord(nr.y + nr.h, tt.y, tol()); if (sb !== null) { nr.h = Math.max(sb - nr.y, model.cx.minSize); guidesShown.vy.push(sb); } }
          if (drag.hy === -1) { var st = snapCoord(nr.y, tt.y, tol()); if (st !== null) { var rb = nr.y + nr.h; nr.y = st; nr.h = Math.max(rb - st, model.cx.minSize); guidesShown.vy.push(st); } }
        }
        if (drag.single) {
          var o1 = model.find(drag.ids[0]);
          if (o1) { o1.x = round(nr.x); o1.y = round(nr.y); o1.w = round(nr.w); o1.h = round(nr.h); }
        } else {
          var sx = nr.w / drag.box0.w, sy = nr.h / drag.box0.h;
          drag.ids.forEach(function (id) {
            var o0 = drag.orig[id], o2 = model.find(id);
            if (!o2) return;
            var cxo = o0.x + o0.w / 2, cyo = o0.y + o0.h / 2;
            var ncx = nr.x + (cxo - drag.box0.x) * sx, ncy = nr.y + (cyo - drag.box0.y) * sy;
            o2.w = round(Math.max(o0.w * sx, model.cx.minSize)); o2.h = round(Math.max(o0.h * sy, model.cx.minSize));
            o2.x = round(ncx - o2.w / 2); o2.y = round(ncy - o2.h / 2);
          });
        }
        refreshGeom(drag.ids);
      } else if (drag.type === 'rotate') {
        var o3 = model.find(drag.id);
        if (!o3) return;
        var ang = Math.atan2(ev.clientY - drag.cy, ev.clientX - drag.cx);
        var deg = drag.base + (ang - drag.a0) * 180 / Math.PI;
        if (ev.shiftKey || rotMode === 'quarter') deg = Math.round(deg / (rotMode === 'quarter' ? 90 : 15)) * (rotMode === 'quarter' ? 90 : 15);
        o3.rot = normRot(deg);
        refreshGeom([o3.id]);
      }
    }
    var marqueeEl = null;
    function drawMarquee(ev) {
      var r = stage.getBoundingClientRect();
      var x0 = Math.min(drag.sx, ev.clientX), y0 = Math.min(drag.sy, ev.clientY);
      var w = Math.abs(ev.clientX - drag.sx), h = Math.abs(ev.clientY - drag.sy);
      if (!marqueeEl) { marqueeEl = el('div', 'pdh-d-marquee'); ov.appendChild(marqueeEl); }
      marqueeEl.style.left = (x0 - r.left) + 'px'; marqueeEl.style.top = (y0 - r.top) + 'px';
      marqueeEl.style.width = w + 'px'; marqueeEl.style.height = h + 'px';
      var cur = toUnits(ev), s0 = drag.start;
      var rect = { x: Math.min(s0.x, cur.x), y: Math.min(s0.y, cur.y), w: Math.abs(cur.x - s0.x), h: Math.abs(cur.y - s0.y) };
      var hit = model.body().filter(function (o) { return !o.hidden && rectsIntersect(rect, objBBox(o)); }).map(function (o) { return o.id; });
      var ids = drag.base.concat(hit.filter(function (i) { return drag.base.indexOf(i) < 0; }));
      model.select(ids);
    }
    function onUp(ev) {
      delete pointers[ev.pointerId];
      try { stage.releasePointerCapture(ev.pointerId); } catch (e) { /* schon frei */ }
      if (!drag) return;
      var d = drag;
      if (d.type === 'pinch') { if (Object.keys(pointers).length < 2) drag = null; return; }
      drag = null;
      marqueeEl = null;
      guidesShown = { vx: [], vy: [] };
      if (d.type === 'move') {
        if (d.moved) { model.commit('Verschieben'); announce(T('Verschoben')); }
        else if (d.already && model.state.selection.length > 1) model.select([d.id]);
      } else if (d.type === 'resize') {
        if (d.moved) { model.commit('Größe ändern'); announce(T('Größe geändert')); }
      } else if (d.type === 'rotate') {
        if (d.moved) { model.commit('Drehen'); announce(T('Gedreht')); }
      } else if (d.type === 'pan' && !d.moved) {
        model.select([]);
      } else if (d.type === 'marquee' && !d.moved && !d.add) {
        model.select([]);
      }
      drawOverlay();
    }
    function onCancel(ev) {
      delete pointers[ev.pointerId];
      if (drag && drag.moved && drag.type !== 'pan' && drag.type !== 'marquee' && drag.type !== 'pinch') model.revert();
      drag = null; marqueeEl = null; guidesShown = { vx: [], vy: [] };
      drawOverlay();
    }
    function onDbl(ev) {
      var oe = ev.target.closest && ev.target.closest('.pdh-d-obj');
      if (oe) emitOut('edit', { id: oe.getAttribute('data-id') });
    }

    /* --- Zoom --- */
    function setZoom(z) {
      zoom = clamp(z, 0.25, 8);
      layout();
      drawOverlay();
      emitOut('zoom', { zoom: zoom });
    }
    function onWheel(ev) {
      if (!ev.ctrlKey && !ev.metaKey) return;
      ev.preventDefault();
      setZoom(zoom * (ev.deltaY < 0 ? 1.1 : 1 / 1.1));
    }

    /* --- Tastatur --- */
    function moveFocusTo(delta) {
      var b = model.body();
      if (!b.length) return false;
      var cur = focusId ? b.findIndex(function (o) { return o.id === focusId; }) : -1;
      if (cur < 0 && model.state.selection[0]) cur = b.findIndex(function (o) { return o.id === model.state.selection[0]; });
      var nx = cur + delta;
      if (cur < 0) nx = delta > 0 ? 0 : b.length - 1;
      if (nx < 0 || nx >= b.length) return false;
      focusId = b[nx].id;
      model.select([focusId]);
      if (objEls[focusId]) objEls[focusId].focus({ preventScroll: true });
      return true;
    }
    function onKey(ev) {
      if (isFormField(ev.target)) return;
      var k = ev.key, ctrl = ev.ctrlKey || ev.metaKey, handled = true;
      var big = ev.shiftKey ? 10 : 1;
      var s = (grid > 0 ? grid : step) * big;
      if (ctrl && !ev.altKey) {
        var lk = k.length === 1 ? k.toLowerCase() : k;
        if (lk === 'z' && !ev.shiftKey) { var u = model.undo(); if (u) announce(T('Rückgängig') + ': ' + T(typeof u === 'string' ? u : '')); }
        else if (lk === 'y' || (lk === 'z' && ev.shiftKey)) { var r = model.redo(); if (r) announce(T('Wiederholt') + ': ' + T(typeof r === 'string' ? r : '')); }
        else if (lk === 'c') { if (model.copy()) announce(T('Kopiert')); }
        else if (lk === 'x') { if (model.cut()) announce(T('Ausgeschnitten')); }
        else if (lk === 'v') { if (model.paste()) announce(T('Eingefügt')); }
        else if (lk === 'd') { if (model.duplicate()) announce(T('Dupliziert')); }
        else if (lk === 'a') model.selectAll();
        else if (lk === 'g' && !ev.shiftKey) { if (model.group()) announce(T('Gruppiert')); }
        else if (lk === 'g' && ev.shiftKey) { if (model.ungroup()) announce(T('Gruppierung aufgehoben')); }
        else if (lk === ']') model.order(ev.shiftKey ? 'front' : 'forward');
        else if (lk === '[') model.order(ev.shiftKey ? 'back' : 'backward');
        else handled = false;
      } else if (k === 'ArrowLeft' || k === 'ArrowRight' || k === 'ArrowUp' || k === 'ArrowDown') {
        var dx = k === 'ArrowLeft' ? -s : (k === 'ArrowRight' ? s : 0);
        var dy = k === 'ArrowUp' ? -s : (k === 'ArrowDown' ? s : 0);
        if (!model.state.selection.length) handled = false;
        else if (ev.altKey) resizeKeys(dx, dy);
        else model.translate(null, dx, dy);
      } else if (k === 'Delete' || k === 'Backspace') {
        if (model.remove()) announce(T('Gelöscht'));
      } else if (k === 'Escape') {
        model.select([]);
      } else if (k === 'Enter') {
        if (model.state.selection.length === 1) emitOut('edit', { id: model.state.selection[0] }); else handled = false;
      } else if (k === 'Tab') {
        handled = moveFocusTo(ev.shiftKey ? -1 : 1);
      } else if (k === '+' || k === '=') setZoom(zoom * 1.2);
      else if (k === '-') setZoom(zoom / 1.2);
      else if (k === '0') setZoom(1);
      else handled = false;
      if (handled) { ev.preventDefault(); ev.stopPropagation(); }
    }
    function resizeKeys(dx, dy) {
      model.selected().forEach(function (o) {
        if (o.locked) return;
        model.update([o.id], { w: o.w + dx, h: o.h + dy }, 'Größe ändern');
      });
    }

    /* --- Verdrahten --- */
    stage.style.touchAction = 'none';
    stage.addEventListener('pointerdown', onDown);
    stage.addEventListener('pointermove', onMove);
    stage.addEventListener('pointerup', onUp);
    stage.addEventListener('pointercancel', onCancel);
    stage.addEventListener('dblclick', onDbl);
    scroll.addEventListener('wheel', onWheel, { passive: false });
    root.addEventListener('keydown', onKey);
    root.addEventListener('focusin', function (ev) {
      var oe = ev.target.closest && ev.target.closest('.pdh-d-obj');
      if (oe) focusId = oe.getAttribute('data-id');
    });
    var ro = null;
    if (typeof G.ResizeObserver === 'function') {
      ro = new G.ResizeObserver(function () { layout(); drawOverlay(); });
      ro.observe(scroll);
    }

    render();

    var api = {
      model: model,
      on: function (name, fn) { (outL[name] = outL[name] || []).push(fn); return function () { api.off(name, fn); }; },
      off: function (name, fn) { outL[name] = (outL[name] || []).filter(function (f) { return f !== fn; }); },
      load: function (raw) { model.load(raw); },
      serialize: function () { return model.serialize(); },
      serializeJSON: function () { return JSON.stringify(model.serialize()); },
      add: function (type, p) { return model.add(type, p); },
      remove: function (ids) { return model.remove(ids); },
      update: function (ids, patch) { return model.update(ids, patch); },
      updateEach: function (list, label) { return model.updateEach(list, label); },
      get: function (id) { return model.get(id); },
      select: function (ids, mode) { model.select(ids, mode); },
      selection: function () { return model.selection(); },
      selectAll: function () { model.selectAll(); },
      move: function (dx, dy) { return model.translate(null, dx, dy); },
      align: function (mode) { return model.align(mode); },
      distribute: function (a) { return model.distribute(a); },
      sameSize: function (d) { return model.sameSize(d); },
      order: function (mode) { return model.order(mode); },
      group: function () { return model.group(); },
      ungroup: function () { return model.ungroup(); },
      copy: function () { return model.copy(); },
      cut: function () { return model.cut(); },
      paste: function () { return model.paste(); },
      duplicate: function () { return model.duplicate(); },
      toggleLocked: function () { return model.toggleLocked(); },
      toggleHidden: function () { return model.toggleHidden(); },
      undo: function () { return model.undo(); },
      redo: function () { return model.redo(); },
      history: function () { return model.histState(); },
      setPage: function (i) { model.setPage(i); },
      addPage: function () { return model.addPage(); },
      removePage: function (i) { return model.removePage(i); },
      pageIndex: function () { return model.state.pageIndex; },
      pageCount: function () { return model.state.pages.length; },
      setPageBackground: function (c) { return model.setPageBackground(c); },
      addGuide: function (a, p) { return model.addGuide(a, p); },
      removeGuide: function (i) { return model.removeGuide(i); },
      zoom: function (z) { if (z === undefined) return zoom; setZoom(z); return zoom; },
      zoomFit: function () { setZoom(1); },
      setGrid: function (g) { grid = Math.max(0, num(g, 0)); },
      setSnap: function (on) { snapOn = !!on; },
      props: function (type) { return props(type || (model.selected()[0] && model.selected()[0].type)); },
      /* Liste von oben nach unten (Ebenenliste, Alternative zur Fläche) */
      objects: function () {
        return model.body().slice().reverse().map(function (o) {
          return { id: o.id, type: o.type, name: o.name, locked: !!o.locked, hidden: !!o.hidden, group: o.group || null, selected: model.state.selection.indexOf(o.id) >= 0 };
        });
      },
      focus: function (id) {
        var e = id && objEls[id] ? objEls[id] : pageEl;
        if (e) { e.tabIndex = e.tabIndex < 0 ? -1 : e.tabIndex; e.focus({ preventScroll: true }); }
      },
      refresh: function () { render(); },
      /* dieselbe Zeichenfunktion wie die Vorschau/der Player, z. B. für ein Vorschaufenster */
      renderTo: function (target, o2) {
        return renderPage({ page: profile, pages: model.state.pages }, model.state.pageIndex, target, Object.assign({ fonts: fonts, assetURL: options.assetURL, resolve: options.resolve }, o2 || {}));
      },
      destroy: function () {
        destroyed = true;
        if (ro) ro.disconnect();
        stage.removeEventListener('pointerdown', onDown);
        stage.removeEventListener('pointermove', onMove);
        stage.removeEventListener('pointerup', onUp);
        stage.removeEventListener('pointercancel', onCancel);
        stage.removeEventListener('dblclick', onDbl);
        scroll.removeEventListener('wheel', onWheel);
        root.removeEventListener('keydown', onKey);
        container.textContent = '';
        outL = {};
      }
    };
    return api;
  }

  // Kopfzeilen einer Vorschau: Sie ändert nichts, jeder Klick darf seine Antwort bekommen – mit eigener Kennung hält die
  // Doppel-Absende-Sperre (request_once.gohtml) den zweiten raschen Klick nicht für ein erneutes Speichern.
  function lookHeaders() {
    var h = { 'Content-Type': 'application/json' };
    if (typeof G.pdhOnce === 'function') h['X-PDH-Once'] = G.pdhOnce();
    return h;
  }

  /* ---------- Zahlenfelder der Eigenschaften ---------- */

  // Satz zu einer Zahl, die nicht gilt; '' = in Ordnung. Leer ist nur bei Pflichtfeldern (required) ein Fehler.
  function numberFault(i) {
    var v = i.validity || {};
    if (!v.badInput && !v.valueMissing && !v.rangeUnderflow && !v.rangeOverflow) return '';
    // gerundet nach innen: Die genannte Grenze gilt selbst noch
    function bound(s, round) { return s === '' ? '' : String(round(Number(s) * 100) / 100).replace('.', ','); }
    var o = { min: bound(i.min, function (n) { return Math.ceil(n - 1e-6); }), max: bound(i.max, function (n) { return Math.floor(n + 1e-6); }) };
    if (i.min !== '' && i.max !== '') return T('Bitte eine Zahl von {min} bis {max} eingeben.', o);
    if (i.min !== '') return T('Bitte eine Zahl ab {min} eingeben.', o);
    return T('Bitte eine Zahl eingeben.');
  }
  // Für alle Designer an einer Stelle, vor den Feldern selbst: Eine ungültige Zahl bleibt mit Hinweis stehen, das Objekt
  // behält seinen Wert – nicht still begrenzt oder auf die Vorgabe zurückgesetzt.
  function watchNumbers(doc) {
    function is(i) { return i && i.tagName === 'INPUT' && i.type === 'number'; }
    function clear(i) {
      var id = i.getAttribute('aria-describedby'), n = id && doc.getElementById(id);
      if (!n || !n.classList.contains('pdh-d-bad')) return;
      n.remove(); i.removeAttribute('aria-describedby'); i.removeAttribute('aria-invalid');
    }
    doc.addEventListener('input', function (e) { if (is(e.target)) clear(e.target); }, true);
    doc.addEventListener('change', function (e) {
      var i = e.target;
      if (!is(i)) return;
      clear(i);
      var why = numberFault(i);
      if (!why) return;
      e.stopImmediatePropagation();
      var n = doc.createElement('small');
      n.className = 'pdh-d-bad'; n.id = 'pdh-d-bad-' + (++badSeq); n.setAttribute('role', 'alert'); n.textContent = why;
      (i.closest('label') || i).insertAdjacentElement('afterend', n);
      i.setAttribute('aria-invalid', 'true'); i.setAttribute('aria-describedby', n.id);
    }, true);
  }
  var badSeq = 0;
  if (typeof document !== 'undefined' && document.addEventListener) watchNumbers(document);

  G.PDHDesigner = {
    version: 1,
    lookHeaders: lookHeaders,
    create: create,
    createModel: createModel,
    register: register,
    types: types,
    props: props,
    render: render,
    renderPage: renderPage,
    validColor: validColor
  };

  /* Nur für Tests: wird nur befüllt, wenn der Test vorher ein leeres Objekt anlegt. */
  if (G.__PDHDesignerTest && typeof G.__PDHDesignerTest === 'object') {
    Object.assign(G.__PDHDesignerTest, {
      clamp: clamp, round: round, validColor: validColor, inkFor: inkFor, normRot: normRot, cloneSafe: cloneSafe,
      objBBox: objBBox, unionBBox: unionBBox, rectsIntersect: rectsIntersect,
      snapCoord: snapCoord, snapGrid: snapGrid, snapMove: snapMove,
      alignDeltas: alignDeltas, distributeDeltas: distributeDeltas, resizeRect: resizeRect, reorder: reorder,
      createHistory: createHistory, createModel: createModel, normalizeDoc: normalizeDoc, normalizeObject: normalizeObject,
      safeAssetURL: safeAssetURL, numberFault: numberFault, watchNumbers: watchNumbers
    });
  }
})();
