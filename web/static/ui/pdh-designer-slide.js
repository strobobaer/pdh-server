// Zeichenfläche der Folie (Gemeinsamer Designer, Profil Folie, Paket 1, 0.82.344).
// Die Seite /design/d/{id}/edit lädt den Kern (pdh-designer.js) und die gemeinsame Zeichenfunktion (pdh-slide-draw.js); dieses Skript
//   - übersetzt die Definition des Servers (document.Definition, Maße in mm, Schrift in pt) in das Format des Kerns und zurück,
//   - registriert die Objektarten der Folie (Text mit Absätzen, Uhr/Datum, unveränderte Fremdobjekte),
//   - baut Werkzeugleiste, Eigenschaften, Folienübersicht und das Speichern (neue Revision, sofort freigegeben).
// Alle Texte kommen über T() (Datenblock ds-t der Seite, sonst pdhT). Keine Vorlagen-Syntax in dieser Datei.
(function (G) {
  'use strict';

  var PT = 25.4 / 72;                 // 1 pt in mm
  var PAGE = { w: 320, h: 180, unit: 'mm' };
  var CLOCKS = ['time', 'time_s', 'date', 'date_long', 'weekday_date', 'datetime'];
  var PARAS = ['', 'p', 'h1', 'h2', 'li', 'ol'];
  var HEX = /^#[0-9a-f]{6}$/;
  var TYPES = ['stext', 'rect', 'line', 'image', 'clock', 'keep'];
  var CLOCK_LABELS = { time: 'Uhrzeit', time_s: 'Uhrzeit mit Sekunden', date: 'Datum', date_long: 'Datum ausgeschrieben', weekday_date: 'Wochentag und Datum', datetime: 'Datum und Uhrzeit' };

  function r2(v) { return Math.round(v * 100) / 100; }
  function own(o, k) { return Object.prototype.hasOwnProperty.call(o, k); }
  function copy(v) { return JSON.parse(JSON.stringify(v)); }
  function hex(c) { return typeof c === 'string' && HEX.test(c.toLowerCase()) ? c.toLowerCase() : ''; }
  var ALIGN_UP = { L: 'left', C: 'center', R: 'right' };
  var ALIGN_DOWN = { left: 'L', center: 'C', right: 'R' };

  // ---------- Server -> Kern ----------

  function kernStyle(st, isLine) {
    var s = {};
    st = st || {};
    if (st.size > 0) s.size = r2(st.size * PT);
    if (st.bold) s.bold = true;
    if (st.italic) s.italic = true;
    if (ALIGN_UP[st.align]) s.align = ALIGN_UP[st.align];
    if (hex(st.fg)) s.fg = hex(st.fg);
    if (hex(st.bg)) s.bg = hex(st.bg);
    if (st.font) s.font = st.font;
    if (st.line > 0) s.line = st.line;
    if (st.valign) s.valign = st.valign;
    if (st.border > 0) s.border = st.border;
    if (hex(st.border_color)) s.borderColor = hex(st.border_color);
    if (st.radius > 0) s.radius = st.radius;
    if (st.opacity > 0 && st.opacity < 100) s.opacity = st.opacity;
    if (isLine) { // Linie: Farbe und Stärke sind Randfarbe und Randbreite des Servers
      delete s.fg; delete s.bg; delete s.size;
      if (s.borderColor) s.fg = s.borderColor;
      delete s.borderColor;
      s.border = st.border > 0 ? st.border : 0.3;
    }
    return s;
  }

  function kernObject(e, i) {
    var o = { id: e.id || 'o' + (i + 1), name: e.name || '', x: e.x, y: e.y, w: e.w, h: e.h, locked: !!e.locked, hidden: !!e.hidden };
    switch (e.type) {
      case 'text':
        o.type = 'stext'; o.style = kernStyle(e.style);
        o.sruns = Array.isArray(e.runs) && e.runs.length ? copy(e.runs) : [{ text: e.text || '', para: 'p' }];
        return o;
      case 'box': o.type = 'rect'; o.style = kernStyle(e.style); return o;
      case 'line': o.type = 'line'; o.style = kernStyle(e.style, true); return o;
      case 'clock': o.type = 'clock'; o.style = kernStyle(e.style); o.format = e.field || 'time'; return o;
      case 'image':
        if (!e.field) { // Bild-Asset (oder noch keins gewählt); das Firmenlogo (Feld) bleibt unverändert
          o.type = 'image'; o.style = kernStyle(e.style); o.asset = e.asset || ''; o.alt = e.alt || ''; o.fit = e.fit || 'contain';
          return o;
        }
        break;
    }
    o.type = 'keep'; o.style = {}; o.srv = copy(e);
    return o;
  }

  // def: Definition des Servers; liefert das Dokument des Kerns samt Master-Angaben.
  function toKernDoc(def) {
    var m = (def.masters && def.masters[0]) || {};
    var pg = (def.pages && def.pages[0]) || {};
    var body = (pg.body || []).map(kernObject);
    var page = { id: 'p1', body: body };
    if (hex(m.bg)) page.bg = hex(m.bg);
    return { schema: 1, page: PAGE, pages: [page] };
  }

  // ---------- Kern -> Server ----------

  function serverStyle(s, isLine) {
    var st = {};
    s = s || {};
    if (isLine) {
      if (hex(s.fg)) st.border_color = hex(s.fg);
      st.border = s.border > 0 ? r2(s.border) : 0.3;
      return st;
    }
    if (s.size > 0) st.size = Math.round(s.size / PT * 10) / 10;
    if (s.bold) st.bold = true;
    if (s.italic) st.italic = true;
    if (ALIGN_DOWN[s.align]) st.align = ALIGN_DOWN[s.align];
    if (hex(s.fg)) st.fg = hex(s.fg);
    if (hex(s.bg)) st.bg = hex(s.bg);
    if (s.font) st.font = s.font;
    if (s.line > 0) st.line = s.line;
    if (s.valign === 'top' || s.valign === 'middle' || s.valign === 'bottom') st.valign = s.valign;
    if (s.border > 0) st.border = r2(s.border);
    if (hex(s.borderColor)) st.border_color = hex(s.borderColor);
    if (s.radius > 0) st.radius = r2(s.radius);
    if (s.opacity > 0 && s.opacity < 100) st.opacity = Math.round(s.opacity);
    return st;
  }

  function plainRun(r) { return (!r.para || r.para === 'p') && !r.b && !r.i && !r.u && !r.fg && !r.hl && !(r.size > 0); }

  function geom(o, e) {
    // Die Folie hat keine Ränder: Objekte bleiben in der Folie (der Server prüft x + b <= Breite).
    var w = Math.min(PAGE.w, Math.max(0, o.w)), h = Math.max(0, o.h);
    var x = Math.max(0, Math.min(PAGE.w - w, o.x)), y = Math.max(0, o.y);
    e.x = r2(x); e.y = r2(y); e.w = r2(w); e.h = r2(h);
  }

  function serverElement(o) {
    var e;
    if (o.type === 'keep') {
      e = copy(o.srv || { type: 'text' });
    } else {
      e = { type: '' };
    }
    if (o.id) e.id = o.id;
    if (o.name) e.name = o.name; else delete e.name;
    if (o.locked) e.locked = true; else delete e.locked;
    if (o.hidden) e.hidden = true; else delete e.hidden;
    geom(o, e);
    switch (o.type) {
      case 'stext': {
        e.type = 'text'; e.style = serverStyle(o.style);
        var runs = (o.sruns || []).filter(function (r) { return r && typeof r.text === 'string'; });
        if (runs.length === 1 && plainRun(runs[0])) { e.text = runs[0].text; delete e.runs; } else { e.runs = copy(runs); delete e.text; }
        break;
      }
      case 'rect': e.type = 'box'; e.style = serverStyle(o.style); break;
      case 'line': e.type = 'line'; e.style = serverStyle(o.style, true); break;
      case 'clock': e.type = 'clock'; e.field = CLOCKS.indexOf(o.format) >= 0 ? o.format : 'time'; e.style = serverStyle(o.style); break;
      case 'image':
        e.type = 'image'; e.style = serverStyle(o.style);
        if (o.asset) e.asset = o.asset; else delete e.asset;
        if (o.alt) e.alt = o.alt; else delete e.alt;
        e.fit = o.fit || 'contain';
        break;
    }
    return e;
  }

  // def: Ausgangsstand (alles außer Seitenkörper und Master-Farben bleibt); kern: serialize() des Kerns; master: {bg, fg, font}.
  function toDef(def, kern, master) {
    var out = copy(def);
    var pg = kern.pages && kern.pages[0] ? kern.pages[0] : { body: [] };
    out.pages[0].body = (pg.body || []).map(serverElement);
    var m = out.masters[0];
    master = master || {};
    var bg = hex(master.bg) || hex(pg.bg);
    if (bg) m.bg = bg; else delete m.bg;
    if (hex(master.fg)) m.fg = hex(master.fg); else delete m.fg;
    if (master.font) m.font = master.font; else delete m.font;
    return out;
  }

  // ---------- Kontrast (Hinweis, kein Zwang) ----------

  function lum(c) {
    c = hex(c);
    if (!c) return null;
    var v = [1, 3, 5].map(function (i) {
      var x = parseInt(c.substr(i, 2), 16) / 255;
      return x <= 0.03928 ? x / 12.92 : Math.pow((x + 0.055) / 1.055, 2.4);
    });
    return 0.2126 * v[0] + 0.7152 * v[1] + 0.0722 * v[2];
  }
  function contrast(a, b) {
    var la = lum(a), lb = lum(b);
    if (la == null || lb == null) return 21;
    var hi = Math.max(la, lb), lo = Math.min(la, lb);
    return (hi + 0.05) / (lo + 0.05);
  }

  var pure = { toKernDoc: toKernDoc, toDef: toDef, contrast: contrast, kernObject: kernObject, serverElement: serverElement, PT: PT, PAGE: PAGE };
  G.PDHSlideDesigner = pure;
  if (typeof module === 'object' && module && module.exports) module.exports = pure;

  // ---------- Oberfläche (nur auf der Seite der Zeichenfläche) ----------

  if (typeof document === 'undefined' || !document.getElementById('ds-boot')) return;

  var DST = {};
  try { DST = JSON.parse(document.getElementById('ds-t').textContent) || {}; } catch (e) { DST = {}; }
  var baseT = typeof G.pdhT === 'function' ? G.pdhT : function (k) { return k; };
  function T(k) { return own(DST, k) && DST[k] ? DST[k] : baseT(k); }
  G.pdhT = T; // der Kern übersetzt seine Beschriftungen über pdhT: unsere Texte gehören dazu
  var B = JSON.parse(document.getElementById('ds-boot').textContent);
  var D = G.pdhSlideDraw, K = G.PDHDesigner;
  if (!D || !K) return;

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }
  function btn(label, icon, fn, title) {
    var b = el('button', 'btn btn-small');
    b.type = 'button';
    if (icon) { var i = el('i', 'ti ' + icon); i.setAttribute('aria-hidden', 'true'); b.appendChild(i); b.appendChild(document.createTextNode(' ')); }
    b.appendChild(document.createTextNode(label));
    if (title) b.title = title;
    b.addEventListener('click', fn);
    return b;
  }
  function vars(t) { return String(t).replace(/\{([a-z_0-9.]+)\}/g, function (m, k) { return own(B.vars || {}, k) ? B.vars[k] : ''; }); }

  // Objektarten
  K.register('stext', {
    label: 'Text',
    defaults: function () { return { x: 24, y: 24, w: 140, h: 30, style: { size: r2(20 * PT) }, sruns: [{ text: T('Text'), para: 'p' }] }; },
    ownKeys: ['sruns'],
    sanitize: function (o, r) {
      var out = [];
      (Array.isArray(r.sruns) ? r.sruns : []).slice(0, 200).forEach(function (x) {
        if (!x || typeof x.text !== 'string') return;
        var n = { text: x.text.slice(0, 5000) };
        if (PARAS.indexOf(x.para) > 0) n.para = x.para;
        if (x.b === true) n.b = true;
        if (x.i === true) n.i = true;
        if (x.u === true) n.u = true;
        if (hex(x.fg)) n.fg = hex(x.fg);
        if (hex(x.hl)) n.hl = hex(x.hl);
        if (x.size > 0 && x.size <= 60) n.size = Math.round(x.size * 10) / 10;
        out.push(n);
      });
      o.sruns = out;
    },
    draw: function (e, o, ctx) {
      e.classList.add('pdh-d-text');
      e.style.whiteSpace = 'pre-wrap';
      e.style.overflowWrap = 'anywhere';
      ctx.applyTextStyle(e, o.style, ctx);
      ctx.applyBoxStyle(e, o.style, ctx);
      var runs = (o.sruns || []).map(function (r) {
        return { text: ctx.resolve(r.text), para: r.para, b: r.b, i: r.i, u: r.u, fg: r.fg, hl: r.hl, size: r.size ? r.size * PT / PAGE.w * 100 : 0 };
      });
      D.drawText({ runs: runs }, e);
    },
    props: [
      { key: 'style.size', kind: 'number', label: 'Schriftgröße (pt)', scale: PT, min: 4 },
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
  K.register('clock', {
    label: 'Uhr und Datum',
    defaults: function () { return { x: 220, y: 8, w: 92, h: 18, format: 'time', style: { size: r2(24 * PT), align: 'right' } }; },
    ownKeys: ['format'],
    sanitize: function (o, r) { o.format = CLOCKS.indexOf(r.format) >= 0 ? r.format : 'time'; },
    draw: function (e, o, ctx) {
      e.classList.add('pdh-d-text');
      ctx.applyTextStyle(e, o.style, ctx);
      ctx.applyBoxStyle(e, o.style, ctx);
      e.style.whiteSpace = 'nowrap';
      e.textContent = D.clockText(o.format);
    },
    props: [
      { key: 'format', kind: 'select', label: 'Anzeige', options: CLOCKS.map(function (c) { return { value: c, label: CLOCK_LABELS[c] }; }) },
      { key: 'style.size', kind: 'number', label: 'Schriftgröße (pt)', scale: PT, min: 4 },
      { key: 'style.bold', kind: 'bool', label: 'Fett' },
      { key: 'style.align', kind: 'select', label: 'Ausrichtung', options: [{ value: 'left', label: 'Links' }, { value: 'center', label: 'Zentriert' }, { value: 'right', label: 'Rechts' }] },
      { key: 'style.fg', kind: 'color', label: 'Textfarbe' },
      { key: 'style.font', kind: 'font', label: 'Schrift' }
    ]
  });
  K.register('keep', {
    label: 'Weiteres Objekt',
    defaults: function () { return { x: 0, y: 0, w: 40, h: 20, srv: { type: 'text', text: '' } }; },
    ownKeys: ['srv'],
    sanitize: function (o, r) { o.srv = r.srv && typeof r.srv === 'object' ? copy(r.srv) : { type: 'text' }; },
    draw: function (e, o, ctx) {
      e.classList.add('pdh-d-ph');
      var s = o.srv || {};
      e.setAttribute('data-ph', (s.type === 'image' ? T('Firmenlogo') : s.type === 'live' ? T('Daten der Folie') : T('Platzhalter')) + (s.field ? ': ' + s.field : ''));
    },
    props: []
  });

  var master = { bg: '', fg: '', font: '' };
  var m0 = (B.def.masters && B.def.masters[0]) || {};
  master.bg = hex(m0.bg) || '#000000'; master.fg = hex(m0.fg) || '#d0d0d0'; master.font = m0.font || 'system';

  var kdoc = toKernDoc(B.def);
  kdoc.pages[0].bg = master.bg;
  var canvas = document.getElementById('ds-canvas');
  var api = K.create(canvas, {
    doc: kdoc, page: PAGE, fonts: D.FONTS, types: TYPES, rotate: false, snap: true, step: 1,
    assetURL: function (id) { return '/design/assets/' + id; }, resolve: vars
  });
  function paintMaster() {
    canvas.style.color = master.fg;
    canvas.style.fontFamily = D.FONTS[master.font] || '';
  }
  paintMaster();

  var rev = B.rev, dirty = false, saving = false;
  var statusEl = document.getElementById('ds-status');
  var saveBtn = document.getElementById('ds-save');
  function say(msg, bad) { statusEl.textContent = msg || ''; statusEl.className = 'ds-status' + (bad ? ' ds-bad' : ''); }
  function setDirty(v) {
    dirty = v;
    saveBtn.disabled = saving || !v;
    if (v) say(T('Nicht gespeichert'));
  }
  setDirty(false);

  function currentDef() {
    var k = api.serialize();
    k.pages[0].bg = master.bg;
    return toDef(B.def, k, master);
  }

  function save(force) {
    if (saving) return;
    saving = true; saveBtn.disabled = true; say(T('Speichert …'));
    fetch(B.urls.save, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ rev: rev, force: !!force, def: currentDef() }) })
      .then(function (r) { return r.json().catch(function () { return {}; }).then(function (j) { return { s: r.status, j: j }; }); })
      .then(function (res) {
        saving = false;
        if (res.s === 200 && res.j.ok) {
          rev = res.j.rev; setDirty(false); say(T('Gespeichert – die Folie läuft jetzt in dieser Fassung auf den Bildschirmen.'));
          B.def = currentDef();
          refreshThumb();
        } else if (res.s === 409 && res.j.conflict) {
          saveBtn.disabled = false;
          if (G.confirm(T('Ein anderer hat die Folie inzwischen gespeichert. Trotzdem mit deinem Stand überschreiben?'))) { rev = res.j.rev; save(true); } else say(T('Nicht gespeichert'), true);
        } else {
          saveBtn.disabled = false;
          say((res.j && res.j.error) || T('Das Speichern ist fehlgeschlagen.'), true);
        }
      })
      .catch(function () { saving = false; saveBtn.disabled = false; say(T('Keine Verbindung zum Server.'), true); });
  }
  saveBtn.addEventListener('click', function () { save(false); });
  (G.pdhDirtyChecks = G.pdhDirtyChecks || []).push(function () { return dirty || saving; }); // Schoner: sperren statt abmelden
  G.addEventListener('beforeunload', function (ev) { if (dirty) { ev.preventDefault(); ev.returnValue = ''; } });
  document.addEventListener('keydown', function (ev) {
    if ((ev.ctrlKey || ev.metaKey) && (ev.key === 's' || ev.key === 'S')) { ev.preventDefault(); if (!saveBtn.disabled) save(false); }
  });

  // ---------- Werkzeugleiste ----------

  var tools = document.getElementById('ds-tools');
  function addObj(type, p) { var o = api.add(type, p); if (o) api.focus(o.id); return o; }
  function upload(file, cb) {
    var fd = new FormData();
    fd.append('file', file);
    say(T('Bild wird hochgeladen …'));
    fetch(B.urls.assets, { method: 'POST', credentials: 'same-origin', body: fd })
      .then(function (r) { return r.json().catch(function () { return {}; }).then(function (j) { return { ok: r.ok, j: j }; }); })
      .then(function (res) {
        if (res.ok && res.j.id) { say(''); cb(res.j.id); } else say((res.j && res.j.error) || T('Das Bild lässt sich nicht hochladen.'), true);
      })
      .catch(function () { say(T('Keine Verbindung zum Server.'), true); });
  }
  var fileIn = el('input'); fileIn.type = 'file'; fileIn.accept = 'image/png,image/jpeg,image/webp,image/gif'; fileIn.hidden = true;
  var fileCb = null;
  fileIn.addEventListener('change', function () { var f = fileIn.files && fileIn.files[0]; fileIn.value = ''; if (f && fileCb) upload(f, fileCb); });
  tools.appendChild(fileIn);
  function pickImage(cb) { fileCb = cb; fileIn.click(); }

  tools.appendChild(btn(T('Text'), 'ti-text-size', function () { addObj('stext'); }));
  tools.appendChild(btn(T('Bild'), 'ti-photo', function () { pickImage(function (id) { addObj('image', { asset: id, x: 24, y: 40, w: 100, h: 80 }); }); }));
  tools.appendChild(btn(T('Rechteck'), 'ti-square', function () { addObj('rect', { x: 24, y: 40, w: 80, h: 40, style: { bg: '#2f6fed' } }); }));
  tools.appendChild(btn(T('Linie'), 'ti-minus', function () { addObj('line', { style: { fg: master.fg, border: 0.6 } }); }));
  var clockSel = el('select', 'form-input ds-sel');
  clockSel.setAttribute('aria-label', T('Uhr oder Datum einfügen'));
  var o0 = el('option', null, T('Uhr/Datum …')); o0.value = ''; clockSel.appendChild(o0);
  CLOCKS.forEach(function (c) { var o = el('option', null, T(CLOCK_LABELS[c])); o.value = c; clockSel.appendChild(o); });
  clockSel.addEventListener('change', function () { if (clockSel.value) addObj('clock', { format: clockSel.value }); clockSel.value = ''; });
  tools.appendChild(clockSel);
  tools.appendChild(el('span', 'ds-sep'));
  tools.appendChild(btn(T('Rückgängig'), 'ti-arrow-back-up', function () { api.undo(); }));
  tools.appendChild(btn(T('Wiederholen'), 'ti-arrow-forward-up', function () { api.redo(); }));
  tools.appendChild(btn(T('Duplizieren'), 'ti-copy', function () { api.duplicate(); }));
  tools.appendChild(btn(T('Löschen'), 'ti-trash', function () { api.remove(); }));
  tools.appendChild(btn(T('Nach vorn'), 'ti-stack-front', function () { api.order('front'); }));
  tools.appendChild(btn(T('Nach hinten'), 'ti-stack-back', function () { api.order('back'); }));
  var alignSel = el('select', 'form-input ds-sel');
  alignSel.setAttribute('aria-label', T('Ausrichten'));
  var a0 = el('option', null, T('Ausrichten …')); a0.value = ''; alignSel.appendChild(a0);
  [['left', 'Links'], ['hcenter', 'Mitte waagrecht'], ['right', 'Rechts'], ['top', 'Oben'], ['vcenter', 'Mitte senkrecht'], ['bottom', 'Unten']].forEach(function (p) {
    var o = el('option', null, T(p[1])); o.value = p[0]; alignSel.appendChild(o);
  });
  alignSel.addEventListener('change', function () { if (alignSel.value) api.align(alignSel.value); alignSel.value = ''; });
  tools.appendChild(alignSel);
  tools.appendChild(btn(T('Ganze Folie'), 'ti-zoom-reset', function () { api.zoomFit(); }));

  // ---------- Eigenschaften ----------

  var panel = document.getElementById('ds-props');
  var typing = null;
  function fieldRow(label, input) {
    var row = el('label', 'ds-row');
    row.appendChild(el('span', 'ds-lab', label));
    row.appendChild(input);
    return row;
  }
  function getPath(o, key) { return key.split('.').reduce(function (a, k) { return a == null ? a : a[k]; }, o); }
  function patchFor(key, v) {
    var parts = key.split('.');
    if (parts.length === 1) { var p = {}; p[key] = v; return p; }
    var s = {}; s[parts[1]] = v;
    return { style: s };
  }
  function apply(id, key, v) { api.update([id], patchFor(key, v)); }
  function propInput(o, p) {
    var cur = getPath(o, p.key), inp;
    if (p.kind === 'bool') {
      inp = el('input'); inp.type = 'checkbox'; inp.checked = !!cur;
      inp.addEventListener('change', function () { apply(o.id, p.key, inp.checked ? true : null); });
    } else if (p.kind === 'select' || p.kind === 'font') {
      inp = el('select', 'form-input');
      if (p.kind === 'font') {
        var d0 = el('option', null, T('(wie die Folie)')); d0.value = ''; inp.appendChild(d0);
        (B.fonts || []).forEach(function (f) { var op = el('option', null, f.label); op.value = f.key; inp.appendChild(op); });
      } else {
        if (p.key.indexOf('style.') === 0) { var e0 = el('option', null, T('(Vorgabe)')); e0.value = ''; inp.appendChild(e0); }
        (p.options || []).forEach(function (op) { var x = el('option', null, op.label); x.value = op.value; inp.appendChild(x); });
      }
      inp.value = cur == null ? '' : cur;
      inp.addEventListener('change', function () { apply(o.id, p.key, inp.value === '' ? null : inp.value); });
    } else if (p.kind === 'color') {
      var wrap = el('span', 'ds-colorwrap');
      inp = el('input'); inp.type = 'color'; inp.value = hex(cur) || '#000000';
      var clear = btn(T('Keine'), null, function () { apply(o.id, p.key, null); render(); });
      inp.addEventListener('change', function () { apply(o.id, p.key, inp.value); });
      wrap.appendChild(inp); wrap.appendChild(clear);
      wrap.dataset.key = p.key;
      return wrap;
    } else if (p.kind === 'number') {
      inp = el('input', 'form-input'); inp.type = 'number'; inp.step = 'any';
      if (p.min != null) inp.min = p.min / (p.scale || 1);
      if (p.max != null) inp.max = p.max / (p.scale || 1);
      inp.value = cur == null || cur === '' ? '' : String(r2(cur / (p.scale || 1)));
      inp.addEventListener('change', function () {
        if (inp.value === '') { apply(o.id, p.key, null); return; }
        var v = Number(inp.value);
        if (isFinite(v)) apply(o.id, p.key, v * (p.scale || 1));
      });
    } else if (p.kind === 'asset') {
      var w2 = el('span', 'ds-colorwrap');
      w2.appendChild(btn(cur ? T('Anderes Bild …') : T('Bild wählen …'), 'ti-photo', function () { pickImage(function (id) { apply(o.id, 'asset', id); render(); }); }));
      if (cur) w2.appendChild(btn(T('Bild entfernen'), 'ti-x', function () { apply(o.id, 'asset', ''); render(); }));
      return w2;
    } else {
      inp = el('input', 'form-input'); inp.type = 'text'; inp.value = cur == null ? '' : cur;
      inp.addEventListener('change', function () { apply(o.id, p.key, inp.value); });
    }
    inp.dataset.key = p.key;
    return inp;
  }

  // Absatzzeilen des Textes
  function runsEditor(o) {
    var wrap = el('div', 'ds-runs');
    wrap.appendChild(el('div', 'ds-sub', T('Absätze')));
    var runs = copy(o.sruns || []);
    var timer = 0;
    function commit(redraw) { api.update([o.id], { sruns: copy(runs) }); if (redraw) render(); }
    function later() { clearTimeout(timer); timer = setTimeout(function () { commit(false); }, 350); }
    runs.forEach(function (r, i) {
      var row = el('div', 'ds-run');
      var kind = el('select', 'form-input');
      kind.setAttribute('aria-label', T('Absatzart'));
      [['', 'weiter im Absatz'], ['p', 'Absatz'], ['h1', 'Überschrift 1'], ['h2', 'Überschrift 2'], ['li', 'Aufzählung'], ['ol', 'Nummerierung']].forEach(function (a) {
        var op = el('option', null, T(a[1])); op.value = a[0]; kind.appendChild(op);
      });
      kind.value = r.para || '';
      kind.addEventListener('change', function () { if (kind.value) r.para = kind.value; else delete r.para; commit(false); });
      var txt = el('textarea', 'form-input ds-runtext'); txt.rows = 2; txt.value = r.text; txt.setAttribute('aria-label', T('Text'));
      txt.addEventListener('input', function () { r.text = txt.value; later(); });
      txt.addEventListener('blur', function () { clearTimeout(timer); if (o.sruns && o.sruns[i] && o.sruns[i].text !== r.text) commit(false); });
      var fmt = el('div', 'ds-runfmt');
      [['b', 'F', T('Fett')], ['i', 'K', T('Kursiv')], ['u', 'U', T('Unterstrichen')]].forEach(function (f) {
        var b = btn(f[1], null, function () { if (r[f[0]]) delete r[f[0]]; else r[f[0]] = true; commit(true); }, f[2]);
        b.setAttribute('aria-pressed', r[f[0]] ? 'true' : 'false');
        b.setAttribute('aria-label', f[2]);
        fmt.appendChild(b);
      });
      var size = el('input', 'form-input ds-runsize'); size.type = 'number'; size.min = 4; size.max = 200; size.step = 'any';
      size.placeholder = 'pt'; size.setAttribute('aria-label', T('Schriftgröße (pt)')); size.value = r.size ? r.size : '';
      size.addEventListener('change', function () { var v = Number(size.value); if (size.value !== '' && isFinite(v) && v >= 4) r.size = v; else delete r.size; commit(false); });
      var fg = el('input'); fg.type = 'color'; fg.value = hex(r.fg) || '#000000'; fg.setAttribute('aria-label', T('Textfarbe'));
      fg.addEventListener('change', function () { r.fg = fg.value; commit(false); });
      var hl = el('input'); hl.type = 'color'; hl.value = hex(r.hl) || '#ffff00'; hl.setAttribute('aria-label', T('Markierung'));
      hl.addEventListener('change', function () { r.hl = hl.value; commit(false); });
      var clr = btn(T('Farben zurücksetzen'), null, function () { delete r.fg; delete r.hl; commit(true); });
      var up = btn('↑', null, function () { if (i > 0) { runs.splice(i - 1, 0, runs.splice(i, 1)[0]); commit(true); } }, T('Nach oben'));
      var dn = btn('↓', null, function () { if (i < runs.length - 1) { runs.splice(i + 1, 0, runs.splice(i, 1)[0]); commit(true); } }, T('Nach unten'));
      var del = btn('✕', null, function () { runs.splice(i, 1); commit(true); }, T('Absatz löschen'));
      [up, dn, del].forEach(function (b) { b.setAttribute('aria-label', b.title); });
      row.appendChild(kind); row.appendChild(txt); row.appendChild(fmt); row.appendChild(size); row.appendChild(fg); row.appendChild(hl); row.appendChild(clr);
      var mv = el('div', 'ds-runmv'); mv.appendChild(up); mv.appendChild(dn); mv.appendChild(del); row.appendChild(mv);
      wrap.appendChild(row);
    });
    var tail = el('div', 'ds-runtail');
    tail.appendChild(btn(T('Absatz hinzufügen'), 'ti-plus', function () { runs.push({ text: '', para: 'p' }); commit(true); }));
    if (B.catalog && B.catalog.length) {
      var ph = el('select', 'form-input ds-sel');
      ph.setAttribute('aria-label', T('Platzhalter einfügen'));
      var p0 = el('option', null, T('Platzhalter einfügen …')); p0.value = ''; ph.appendChild(p0);
      B.catalog.forEach(function (c) { var op = el('option', null, c.label); op.value = c.key; ph.appendChild(op); });
      ph.addEventListener('change', function () {
        if (!ph.value) return;
        if (!runs.length) runs.push({ text: '', para: 'p' });
        runs[runs.length - 1].text += '{' + ph.value + '}';
        commit(true);
      });
      tail.appendChild(ph);
    }
    wrap.appendChild(tail);
    return wrap;
  }

  function pageProps() {
    panel.textContent = '';
    panel.appendChild(el('h3', 'ds-h', T('Folie')));
    var bg = el('input'); bg.type = 'color'; bg.value = master.bg;
    bg.addEventListener('change', function () { master.bg = bg.value; api.setPageBackground(master.bg); paintMaster(); setDirty(true); checkContrast(); });
    panel.appendChild(fieldRow(T('Hintergrund'), bg));
    var fg = el('input'); fg.type = 'color'; fg.value = master.fg;
    fg.addEventListener('change', function () { master.fg = fg.value; paintMaster(); setDirty(true); checkContrast(); });
    panel.appendChild(fieldRow(T('Schriftfarbe'), fg));
    var f = el('select', 'form-input');
    (B.fonts || []).forEach(function (x) { var op = el('option', null, x.label); op.value = x.key; f.appendChild(op); });
    f.value = master.font;
    f.addEventListener('change', function () { master.font = f.value; paintMaster(); setDirty(true); });
    panel.appendChild(fieldRow(T('Schrift'), f));
    panel.appendChild(el('p', 'ds-hint', T('Wähle ein Objekt auf der Fläche, um es zu bearbeiten. Mit Doppelklick oder Eingabetaste springst du zur Bearbeitung.')));
  }

  function render() {
    var ids = api.selection();
    if (typing) { clearTimeout(typing); typing = null; }
    if (ids.length !== 1) {
      if (!ids.length) { pageProps(); return; }
      panel.textContent = '';
      panel.appendChild(el('h3', 'ds-h', T('{n} Objekte gewählt').replace('{n}', ids.length)));
      return;
    }
    var o = api.get(ids[0]);
    if (!o) { pageProps(); return; }
    panel.textContent = '';
    panel.appendChild(el('h3', 'ds-h', T(o.type === 'stext' ? 'Text' : o.type === 'rect' ? 'Rechteck' : o.type === 'line' ? 'Linie' : o.type === 'image' ? 'Bild' : o.type === 'clock' ? 'Uhr und Datum' : 'Weiteres Objekt')));
    if (o.type === 'keep') panel.appendChild(el('p', 'ds-hint', T('Dieses Objekt lässt sich hier verschieben und in der Größe ändern; seinen Inhalt stellst du im alten Editor ein.')));
    if (o.type === 'stext') panel.appendChild(runsEditor(o));
    api.props(o.type).forEach(function (p) {
      if (p.key === 'rot') return;
      if (o.type === 'keep' && p.key.indexOf('style.') === 0) return;
      panel.appendChild(fieldRow(p.label, propInput(o, p)));
    });
  }

  // Zahlen der Geometrie nachführen, ohne das Feld zu überschreiben, in dem gerade getippt wird.
  function refreshValues() {
    var ids = api.selection();
    if (ids.length !== 1) return;
    var o = api.get(ids[0]);
    if (!o) return;
    panel.querySelectorAll('input[data-key]').forEach(function (inp) {
      if (inp === document.activeElement || inp.type === 'checkbox') return;
      var k = inp.dataset.key;
      if (k === 'x' || k === 'y' || k === 'w' || k === 'h') inp.value = String(r2(o[k]));
    });
  }

  // ---------- Hinweise (Kontrast) ----------

  var hints = document.getElementById('ds-hints');
  function checkContrast() {
    var k = api.serialize(), pg = k.pages[0], msgs = [];
    (pg.body || []).forEach(function (o) {
      if (o.hidden || (o.type !== 'stext' && o.type !== 'clock')) return;
      var fg = hex(o.style && o.style.fg) || master.fg;
      var bg = hex(o.style && o.style.bg) || master.bg;
      if (contrast(fg, bg) < 3) msgs.push(T('Geringer Kontrast: „{n}“ ist schwer zu lesen.').replace('{n}', o.name || T('Text')));
    });
    hints.textContent = '';
    msgs.slice(0, 5).forEach(function (m) { var li = el('li', null, m); hints.appendChild(li); });
    hints.hidden = !msgs.length;
  }

  api.on('select', function () { render(); });
  api.on('change', function (e) {
    if (e && (e.kind === 'commit' || e.kind === 'restore')) { setDirty(true); checkContrast(); refreshValues(); if (e.kind === 'restore') render(); }
  });
  render();
  checkContrast();

  // ---------- Folienübersicht ----------

  var list = document.getElementById('ds-slides');
  function thumb(row) {
    var box = el('div', 'ds-thumb');
    if (row.screen) {
      try { box.appendChild(D.draw(row.screen, { assetURL: function (id) { return '/design/assets/' + id; } })); } catch (e) { box.textContent = ''; }
    }
    return box;
  }
  var curThumb = null;
  (B.slides || []).forEach(function (row) {
    var li = el('li', 'ds-slide' + (row.current ? ' ds-cur' : ''));
    var a = el('a', 'ds-slidelink');
    a.href = B.urls.edit + row.doc + '/edit';
    if (row.current) a.setAttribute('aria-current', 'page');
    var tb = thumb(row);
    if (row.current) curThumb = tb;
    a.appendChild(tb);
    var cap = el('span', 'ds-cap', row.title || T('(ohne Titel)'));
    a.appendChild(cap);
    if (!row.active) a.appendChild(el('span', 'ds-off', T('aus')));
    li.appendChild(a);
    list.appendChild(li);
  });
  function refreshThumb() {
    if (!curThumb) return;
    var k = currentDef();
    var screen = { ratio: 16 / 9, bg: master.bg, fg: master.fg, font: master.font, objects: [] };
    k.pages[0].body.forEach(function (e) {
      if (e.hidden) return;
      var o = { type: e.type === 'text' ? 'text' : e.type, id: e.id, x: e.x / PAGE.w * 100, y: e.y / PAGE.h * 100, w: e.w / PAGE.w * 100, h: e.h / PAGE.h * 100 };
      var s = e.style || {};
      o.size = (s.size || 14) * PT / PAGE.w * 100; o.bold = !!s.bold; o.italic = !!s.italic;
      o.align = s.align === 'C' ? 'center' : s.align === 'R' ? 'right' : 'left';
      o.fg = s.fg; o.bg = s.bg; o.font = s.font; o.valign = s.valign; o.line = s.line; o.border_color = s.border_color; o.opacity = s.opacity;
      if (s.border) o.border = s.border / PAGE.w * 100;
      if (e.type === 'clock') o.format = e.field;
      if (e.type === 'text') {
        o.text = vars(e.text || '');
        if (e.runs) o.runs = e.runs.map(function (r) { return { text: vars(r.text), para: r.para, b: r.b, i: r.i, u: r.u, fg: r.fg, hl: r.hl, size: r.size ? r.size * PT / PAGE.w * 100 : 0 }; });
      }
      if (e.type === 'image') { o.asset = e.asset; o.fit = e.fit; o.alt = e.alt; }
      if (e.type === 'line' || e.type === 'box' || e.type === 'text' || e.type === 'clock' || (e.type === 'image' && e.asset)) screen.objects.push(o);
    });
    curThumb.textContent = '';
    curThumb.appendChild(D.draw(screen, { assetURL: function (id) { return '/design/assets/' + id; } }));
  }

  // Neue Folie aus einer Vorlage
  var nf = document.getElementById('ds-new');
  if (nf) {
    var tpl = nf.querySelector('select[name=template]');
    (B.templates || []).forEach(function (t) { var op = el('option', null, t.label); op.value = t.key; tpl.appendChild(op); });
  }
})(typeof window !== 'undefined' ? window : globalThis);
