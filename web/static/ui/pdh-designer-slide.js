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
  var TYPES = ['stext', 'rect', 'line', 'image', 'clock', 'live', 'value', 'qr', 'keep'];
  var VALUE_SRC = ['meter', 'measure', 'mapping'];
  var UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
  var MAX_QR = 500;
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

  // Formatvorlage: vollständiger Satz der Textangaben. Was die Vorlage nicht nennt, geht auf „wie die Folie“ zurück (null).
  var STYLE_KEYS = ['size', 'bold', 'italic', 'align', 'fg', 'bg', 'font', 'line', 'valign'];
  function textStylePatch(st) {
    var s = kernStyle(st), out = {};
    STYLE_KEYS.forEach(function (k) { out[k] = own(s, k) ? s[k] : null; });
    return out;
  }

  function kernObject(e, i) {
    var o = { id: e.id || 'o' + (i + 1), name: e.name || '', x: e.x, y: e.y, w: e.w, h: e.h, locked: !!e.locked, hidden: !!e.hidden };
    switch (e.type) {
      case 'live': // Datenobjekt (Paket 2): Einstellungen wie bei einer Datenfolie
        if (e.live && typeof e.live === 'object') { o.type = 'live'; o.style = {}; o.live = copy(e.live); return o; }
        break;
      case 'value': // Messwert
        if (e.value && typeof e.value === 'object') { o.type = 'value'; o.style = kernStyle(e.style); o.value = copy(e.value); return o; }
        break;
      case 'qr': o.type = 'qr'; o.style = kernStyle(e.style); o.text = e.text || ''; return o;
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
      case 'live': e.type = 'live'; e.live = copy(o.live || {}); e.style = serverStyle(o.style); break;
      case 'value': e.type = 'value'; e.value = copy(o.value || {}); e.style = serverStyle(o.style); break;
      case 'qr': e.type = 'qr'; e.text = String(o.text || ''); e.style = serverStyle(o.style); break;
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

  // Grenzen eines Zahlenfelds: min und max stehen in der angezeigten Einheit (Schriftgrößen in pt), nur der Wert wird
  // mit scale umgerechnet.
  function numberBounds(p) { return { min: p.min == null ? '' : String(p.min), max: p.max == null ? '' : String(p.max) }; }

  var pure = { numberBounds: numberBounds, toKernDoc: toKernDoc, toDef: toDef, contrast: contrast, textStylePatch: textStylePatch, kernObject: kernObject, serverElement: serverElement, PT: PT, PAGE: PAGE };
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
  (B.fonts || []).forEach(function (f) { if (!f.css) D.addFont(f.key); }); // importierte Schriften kommen vom PDH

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

  // ---------- Datenobjekte (Paket 2, 0.82.350) ----------
  // Live-Objekte (Vorgangsliste, Statistik, Plan, Aufgaben, Projektband), Messwert und QR-Code. Hier steht nur Ort, Größe und
  // Einstellung; die Daten holt der Server beim Anzeigen mit den Rechten des Betrachters (slides.json). Die Vorschau lädt sie
  // mit den Rechten des Gestaltenden (B.urls.preview). Der Browser entscheidet nichts über Rechte.

  var preview = { lives: {}, values: {} };   // Daten der Vorschau je Objektkennung
  var NAMES = {};                            // gewählte Quellen und Anlagen: Kennung -> Name (nur Anzeige)
  var LIVE_LABEL = {};
  (B.liveKinds || []).forEach(function (k) { LIVE_LABEL[k.key] = k.label; });
  function isStats(k) { return /^stats_/.test(k); }
  function isPlan(k) { return /^plan_/.test(k); }
  function liveDefaults(kind) {
    var l = { kind: kind };
    if (kind === 'vorgaenge') { l.show_faults = true; l.show_tickets = true; }
    else if (isStats(kind)) l.stats_days = 7;
    else if (isPlan(kind)) l.plan_range = 'today';
    else if (kind === 'tasks') l.task_range = 'week';
    else if (kind === 'projects_year') l.year_mode = 'current';
    return l;
  }
  var ENUM = {
    plan_range: { today: 'Heute', week: 'Diese Woche', next_week: 'Nächste Woche', days: 'Nächste N Tage' },
    task_range: { week: 'Bis Ende dieser Woche', '2w': '2 Wochen', '4w': '4 Wochen', '8w': '8 Wochen', '12w': '12 Wochen', date: 'Bis zu einem Datum' },
    year_mode: { current: 'Aktuelles Jahr', next: 'Nächstes Jahr', rolling: 'Ab heute 12 Monate' },
    stats_days: { 7: '7 Tage (je Tag)', 30: 'Letzte 5 Wochen (je Woche)' }
  };
  function cleanIds(a) { return (Array.isArray(a) ? a : []).filter(function (x) { return typeof x === 'string' && UUID.test(x); }).slice(0, 200); }
  function sanitizeLive(r) {
    var l = { kind: typeof r.kind === 'string' && LIVE_LABEL[r.kind] ? r.kind : 'vorgaenge' };
    if (typeof r.title === 'string' && r.title) l.title = r.title.slice(0, 120);
    var ii = cleanIds(r.infra_ids); if (ii.length) l.infra_ids = ii;
    var dd = cleanIds(r.department_ids); if (dd.length) l.department_ids = dd;
    if (r.show_faults === true) l.show_faults = true;
    if (r.show_tickets === true) l.show_tickets = true;
    if (r.stats_days === 7 || r.stats_days === 30) l.stats_days = r.stats_days;
    if (own(ENUM.plan_range, r.plan_range)) l.plan_range = r.plan_range;
    if (r.plan_days >= 1 && r.plan_days <= 31) l.plan_days = Math.round(r.plan_days);
    if (own(ENUM.task_range, r.task_range)) l.task_range = r.task_range;
    if (typeof r.task_until === 'string' && /^\d{4}-\d{2}-\d{2}$/.test(r.task_until)) l.task_until = r.task_until;
    if (own(ENUM.year_mode, r.year_mode)) l.year_mode = r.year_mode;
    if (r.only_active === true) l.only_active = true;
    if (typeof r.shift_plan_id === 'string' && UUID.test(r.shift_plan_id)) l.shift_plan_id = r.shift_plan_id;
    return l;
  }
  function num(v) { return typeof v === 'number' && isFinite(v) ? v : null; }
  function sanitizeValue(r) {
    var v = { src: VALUE_SRC.indexOf(r.src) >= 0 ? r.src : 'meter' };
    if (typeof r.ref === 'string' && UUID.test(r.ref)) v.ref = r.ref;
    if (typeof r.field === 'string' && UUID.test(r.field)) v.field = r.field;
    if (typeof r.label === 'string' && r.label) v.label = r.label.slice(0, 80);
    if (typeof r.unit === 'string' && r.unit) v.unit = r.unit.slice(0, 20);
    if (r.decimals >= 1 && r.decimals <= 6) v.decimals = Math.round(r.decimals);
    if (num(r.warn) != null) v.warn = r.warn;
    if (num(r.crit) != null) v.crit = r.crit;
    if (r.dir === 'above' || r.dir === 'below') v.dir = r.dir;
    if (r.stale_min >= 1 && r.stale_min <= 10080) v.stale_min = Math.round(r.stale_min);
    return v;
  }
  var DATA_PROPS = [];
  function placeholderFor(e, text) { e.classList.add('pdh-d-ph'); e.setAttribute('data-ph', text); }

  K.register('live', {
    label: 'Daten',
    defaults: function () { return { x: 12, y: 30, w: 296, h: 130, style: {}, live: liveDefaults('vorgaenge') }; },
    ownKeys: ['live'],
    sanitize: function (o, r) { o.live = sanitizeLive(r.live && typeof r.live === 'object' ? r.live : {}); },
    draw: function (e, o) {
      var pv = own(preview.lives, o.id) ? preview.lives[o.id] : null;
      var body = pv && G.pdhSlides && G.pdhSlides.drawLive ? G.pdhSlides.drawLive(pv) : null;
      if (body) { e.classList.add('sd-live'); e.appendChild(body); return; }
      placeholderFor(e, (LIVE_LABEL[o.live && o.live.kind] || T('Daten der Folie')) + (o.live && o.live.title ? ': ' + o.live.title : ''));
    },
    props: DATA_PROPS
  });
  K.register('value', {
    label: 'Messwert',
    defaults: function () { return { x: 24, y: 40, w: 90, h: 50, style: {}, value: { src: 'meter', decimals: 1 } }; },
    ownKeys: ['value'],
    sanitize: function (o, r) { o.value = sanitizeValue(r.value && typeof r.value === 'object' ? r.value : {}); },
    draw: function (e, o, ctx) {
      ctx.applyBoxStyle(e, o.style, ctx);
      var pv = own(preview.values, o.id) ? preview.values[o.id] : null;
      if (pv) { e.classList.add('sd-value'); e.appendChild(D.drawValue(pv)); return; }
      placeholderFor(e, (o.value && o.value.label) || T('Messwert'));
    },
    props: [
      { key: 'style.bg', kind: 'color', label: 'Hintergrund' },
      { key: 'style.radius', kind: 'number', label: 'Eckenradius (mm)', min: 0, max: 50 }
    ]
  });
  K.register('qr', {
    label: 'QR-Code',
    defaults: function () { return { x: 24, y: 40, w: 50, h: 50, style: {}, text: '' }; },
    ownKeys: ['text'],
    sanitize: function (o, r) { o.text = typeof r.text === 'string' ? r.text.slice(0, MAX_QR) : ''; },
    draw: function (e, o, ctx) {
      ctx.applyBoxStyle(e, o.style, ctx);
      e.classList.add('sd-qr');
      var NS = 'http://www.w3.org/2000/svg', s = document.createElementNS(NS, 'svg');
      s.setAttribute('viewBox', '0 0 21 21'); s.setAttribute('role', 'img'); s.setAttribute('aria-label', T('QR-Code'));
      // Bild des Platzhalters: drei Suchquadrate; der echte Code entsteht beim Anzeigen aus dem Text
      [[0, 0], [14, 0], [0, 14]].forEach(function (c) {
        var r1 = document.createElementNS(NS, 'path');
        r1.setAttribute('d', 'M' + c[0] + ' ' + c[1] + 'h7v7h-7z M' + (c[0] + 1) + ' ' + (c[1] + 1) + 'v5h5v-5z M' + (c[0] + 2) + ' ' + (c[1] + 2) + 'h3v3h-3z');
        r1.setAttribute('fill', 'black'); r1.setAttribute('fill-rule', 'evenodd');
        s.appendChild(r1);
      });
      var dots = document.createElementNS(NS, 'path');
      dots.setAttribute('d', 'M9 0h2v2h-2z M12 3h2v2h-2z M9 6h3v2h-3z M0 9h2v2h-2z M3 9h3v2h-3z M8 9h2v3h-2z M12 9h4v2h-4z M18 9h3v3h-3z M9 14h3v2h-3z M14 14h2v3h-2z M17 17h4v2h-4z M9 18h2v3h-2z');
      dots.setAttribute('fill', 'black');
      s.appendChild(dots);
      e.appendChild(s);
    },
    props: [
      { key: 'text', kind: 'text', label: 'Text oder Adresse im QR-Code' },
      { key: 'style.bg', kind: 'color', label: 'Hintergrund' }
    ]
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
    canvas.style.setProperty('--d-fg', master.fg); // Textfarbe der Folie; „.pdh-d“ setzt sonst die der Oberfläche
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
          rev = res.j.rev; setDirty(false);
          say(res.j.saverRevoked ? T('Gespeichert. Die Freigabe für den Bildschirmschoner ist zurückgenommen, weil die Daten der Folie geändert sind – wer sie freigeben darf, schaltet sie in der Folienliste wieder frei.') : B.active === false ? T('Gespeichert. Die Folie ist ausgeschaltet und läuft auf keinem Bildschirm – einschalten kannst du sie in der Folienliste.')
            : T('Gespeichert – die Folie läuft jetzt in dieser Fassung auf den Bildschirmen.'));
          if (res.j.saverRevoked) B.saverOn = false;
          B.def = currentDef();
          refreshThumb();
        } else if (res.s === 409 && res.j.conflict) {
          saveBtn.disabled = false;
          // Rückfrage im PDH-Fenster; ohne das Fenster (Logiktests) fragt der Browser
          var q = T('Ein anderer hat die Folie inzwischen gespeichert. Trotzdem mit deinem Stand überschreiben?');
          (G.pdhConfirm ? G.pdhConfirm(q) : Promise.resolve(G.confirm(q))).then(function (ok) { if (ok) { rev = res.j.rev; save(true); } else say(T('Nicht gespeichert'), true); });
        } else {
          saveBtn.disabled = false;
          say((res.j && res.j.error) || T('Das Speichern ist fehlgeschlagen.'), true);
        }
      })
      .catch(function () { saving = false; saveBtn.disabled = false; say(T('Keine Verbindung zum Server.'), true); });
  }
  saveBtn.addEventListener('click', function () { save(false); });
  // Designpaket: die gespeicherte Fassung als Datei (design_import.go)
  function exportPack() {
    if (dirty || saving) { say(T('Bitte erst speichern. Heruntergeladen wird die gespeicherte Fassung.'), true); return; }
    var broken = function () { say(T('Das Herunterladen ist fehlgeschlagen. Bitte versuche es noch einmal.'), true); };
    fetch(B.urls.export + '?check=1', { credentials: 'same-origin' })
      .then(function (r) { if (!r.ok) throw new Error(r.status); return r.json(); })
      .then(function (j) {
        if (!j.dropped) return true;
        var q = T('Im Designpaket werden Objekte dieser Folie fehlen (Anzahl: {n}): Sie sind ausgeblendet oder zeigen Daten, die du nicht sehen darfst. Trotzdem herunterladen?').replace('{n}', j.dropped);
        return G.pdhConfirm({ text: q, ok: T('Herunterladen') });
      })
      .then(function (ok) { if (ok) G.location.assign(B.urls.export); }, broken);
  }
  if (G.location && /[?&]note=import(&|$)/.test(G.location.search || '')) say(T('Die Folie ist übernommen und noch ausgeschaltet. Prüfe sie und schalte sie dann in der Folienliste ein.'));
  if (G.location && /[?&]note=(neu|kopie)(&|$)/.test(G.location.search || '')) say(T('Die Folie ist noch ausgeschaltet. Gestalte und speichere sie und schalte sie dann in der Folienliste ein.'));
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
  // Bild auswählen: vorhandene Bilder (Firmenlogos, Bilder anderer Dokumente, Anhänge) oder neu hochladen (PDHImage, design_images.go)
  function chooseImage(cb) {
    var ins = B.insert || {};
    if (!G.PDHImage || !ins.imagesUrl || !ins.imageUseUrl) { pickImage(cb); return; }
    G.PDHImage.open({ listUrl: ins.imagesUrl, useUrl: ins.imageUseUrl, onPick: cb, onUpload: function () { pickImage(cb); }, onError: function (m) { say(m, true); } });
  }

  tools.appendChild(btn(T('Text'), 'ti-text-size', function () { addObj('stext'); }));
  tools.appendChild(btn(T('Bild'), 'ti-photo', function () { chooseImage(function (id) { addObj('image', { asset: id, x: 24, y: 40, w: 100, h: 80 }); }); }, T('Bild auswählen')));
  var BOX_BG = '#2f6fed';
  tools.appendChild(btn(T('Rechteck'), 'ti-square', function () { addObj('rect', { x: 24, y: 40, w: 80, h: 40, style: { bg: BOX_BG } }); }));
  tools.appendChild(btn(T('Linie'), 'ti-minus', function () { addObj('line', { style: { fg: master.fg, border: 0.6 } }); }));
  var clockSel = el('select', 'form-input ds-sel');
  clockSel.setAttribute('aria-label', T('Uhr oder Datum einfügen'));
  var o0 = el('option', null, T('Uhr/Datum …')); o0.value = ''; clockSel.appendChild(o0);
  CLOCKS.forEach(function (c) { var o = el('option', null, T(CLOCK_LABELS[c])); o.value = c; clockSel.appendChild(o); });
  clockSel.addEventListener('change', function () { if (clockSel.value) addObj('clock', { format: clockSel.value }); clockSel.value = ''; });
  tools.appendChild(clockSel);
  // Datenobjekte einfügen: Live-Arten, Messwert, QR-Code (höchstens B.maxData Objekte mit Daten je Folie)
  function dataCount() { return api.serialize().pages[0].body.filter(function (o) { return o.type === 'live' || o.type === 'value'; }).length; }
  var dataSel = el('select', 'form-input ds-sel');
  dataSel.setAttribute('aria-label', T('Daten oder QR-Code einfügen'));
  var d0 = el('option', null, T('Daten …')); d0.value = ''; dataSel.appendChild(d0);
  (B.liveKinds || []).forEach(function (k) { var op = el('option', null, k.label); op.value = 'live:' + k.key; dataSel.appendChild(op); });
  var dv = el('option', null, T('Messwert')); dv.value = 'value'; dataSel.appendChild(dv);
  var dq = el('option', null, T('QR-Code')); dq.value = 'qr'; dataSel.appendChild(dq);
  dataSel.addEventListener('change', function () {
    var v = dataSel.value; dataSel.value = '';
    if (!v) return;
    if (v !== 'qr' && dataCount() >= (B.maxData || 12)) { say(T('Mehr Datenobjekte hat eine Folie nicht.'), true); return; }
    if (v.indexOf('live:') === 0) addObj('live', { live: liveDefaults(v.slice(5)) });
    else if (v === 'value') addObj('value');
    else addObj('qr', { text: T('Bitte hier die Adresse eintragen') });
  });
  tools.appendChild(dataSel);
  // Bausteine: kleine Gruppen von Objekten, die man oft braucht
  var BLOCKS = [
    ['Titelzeile', function () {
      addObj('stext', { x: 12, y: 8, w: 250, h: 22, style: { size: r2(32 * PT), bold: true }, sruns: [{ text: T('Überschrift'), para: 'p' }] });
      addObj('line', { x: 12, y: 32, w: 296, h: 1, style: { fg: master.fg, border: 0.6 } });
    }],
    ['Firmenfuß', function () {
      addObj('stext', { x: 12, y: 168, w: 296, h: 8, style: { size: r2(12 * PT), align: 'center' }, sruns: [{ text: '{company_line}', para: 'p' }] });
    }],
    ['Kontaktblock', function () {
      addObj('stext', { x: 12, y: 120, w: 140, h: 40, style: { size: r2(16 * PT) }, sruns: [{ text: T('Ansprechpartner'), para: 'h2' }, { text: T('Name, Telefon, E-Mail'), para: 'p' }] });
    }],
    ['Hinweisbox', function () {
      addObj('rect', { x: 12, y: 120, w: 296, h: 40, style: { bg: BOX_BG, radius: 2 } });
      addObj('stext', { x: 16, y: 124, w: 288, h: 32, style: { size: r2(20 * PT), valign: 'middle', fg: master.fg }, sruns: [{ text: T('Hinweis'), para: 'p' }] });
    }],
    ['Uhr-Ecke', function () { addObj('clock', { format: 'time' }); }],
    ['Information mit QR-Code', function () {
      addObj('stext', { x: 12, y: 40, w: 190, h: 100, style: { size: r2(22 * PT) }, sruns: [{ text: T('Mehr Informationen'), para: 'h1' }, { text: T('Bitte den Code scannen.'), para: 'p' }] });
      addObj('qr', { x: 222, y: 50, w: 70, h: 70, text: T('Bitte hier die Adresse eintragen') });
    }]
  ];
  var blockSel = el('select', 'form-input ds-sel');
  blockSel.setAttribute('aria-label', T('Baustein einfügen'));
  var b0 = el('option', null, T('Baustein …')); b0.value = ''; blockSel.appendChild(b0);
  BLOCKS.forEach(function (b, i) { var op = el('option', null, T(b[0])); op.value = String(i); blockSel.appendChild(op); });
  // Importierte Bausteine (design_import.go): der Server legt ihre Bilder an dieser Folie an und liefert die Objekte
  var libBlocks = B.blocks || [];
  if (libBlocks.length) {
    var bg = el('optgroup'); bg.label = T('Importiert');
    libBlocks.forEach(function (b) { var op = el('option', null, b.name); op.value = 'lib:' + b.id; bg.appendChild(op); });
    blockSel.appendChild(bg);
  }
  function addLibBlock(id) {
    fetch(B.urls.block, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body: 'id=' + encodeURIComponent(id) })
      .then(function (r) { return r.json().catch(function () { return {}; }).then(function (j) { return { ok: r.ok, j: j }; }); })
      .then(function (res) {
        if (!res.ok || !Array.isArray(res.j.elements)) { say((res.j && res.j.error) || T('Der Baustein lässt sich nicht einsetzen.'), true); return; }
        res.j.elements.forEach(function (e, i) { var o = kernObject(e, i); delete o.id; addObj(o.type, o); });
      })
      .catch(function () { say(T('Keine Verbindung zum Server.'), true); });
  }
  blockSel.addEventListener('change', function () {
    var i = blockSel.value; blockSel.value = '';
    if (i.indexOf('lib:') === 0) addLibBlock(i.slice(4)); else if (i !== '') BLOCKS[Number(i)][1]();
  });
  tools.appendChild(blockSel);
  // Importierte Formatvorlagen auf die gewählten Texte anwenden
  if ((B.styles || []).length) {
    var styleSel = el('select', 'form-input ds-sel');
    styleSel.setAttribute('aria-label', T('Formatvorlage anwenden'));
    var s0 = el('option', null, T('Formatvorlage …')); s0.value = ''; styleSel.appendChild(s0);
    B.styles.forEach(function (x, i) { var op = el('option', null, x.name); op.value = String(i); styleSel.appendChild(op); });
    styleSel.addEventListener('change', function () {
      var i = styleSel.value; styleSel.value = '';
      if (i === '') return;
      var ids = api.selection().filter(function (id) { var o = api.get(id); return o && (o.type === 'stext' || o.type === 'clock' || o.type === 'value') && !o.locked; });
      if (!ids.length) { say(T('Wähle zuerst einen Text auf der Fläche.'), true); return; }
      api.update(ids, { style: textStylePatch(B.styles[Number(i)].style) });
    });
    tools.appendChild(styleSel);
  }
  tools.appendChild(btn(T('Echte Daten zeigen'), 'ti-refresh', function () { loadPreview(); }, T('Zeigt Datenobjekte mit den Werten, die du selbst sehen darfst')));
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
      inp = el('input', 'form-input'); inp.type = 'number'; inp.step = 'any'; inp.required = /^[xywh]$/.test(p.key);
      var lim = numberBounds(p);
      inp.min = lim.min; inp.max = lim.max;
      inp.value = cur == null || cur === '' ? '' : String(r2(cur / (p.scale || 1)));
      inp.addEventListener('change', function () {
        if (inp.value === '') { apply(o.id, p.key, null); return; }
        var v = Number(inp.value);
        if (isFinite(v)) apply(o.id, p.key, v * (p.scale || 1));
      });
    } else if (p.kind === 'asset') {
      var w2 = el('span', 'ds-colorwrap');
      w2.appendChild(btn(cur ? T('Anderes Bild …') : T('Bild wählen …'), 'ti-photo', function () { chooseImage(function (id) { apply(o.id, 'asset', id); render(); }); }));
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
    wrap.appendChild(tail);
    return wrap;
  }

  // ---------- Datenobjekte: Auswahl und Einstellungen ----------

  // Suchfeld mit Trefferliste (GET B.urls.pick). what: infra | dept | meter | measure | mapping; extra: weitere Abfrage-Teile.
  function picker(what, extra, onPick, placeholder) {
    var wrap = el('div', 'ds-pick');
    var inp = el('input', 'form-input'); inp.type = 'search'; inp.placeholder = placeholder || T('Suchen …'); inp.setAttribute('aria-label', placeholder || T('Suchen …'));
    var ul = el('ul', 'ds-pick-list'); ul.hidden = true;
    var timer = 0, seq = 0;
    function run() {
      var my = ++seq;
      fetch(B.urls.pick + '?what=' + what + '&q=' + encodeURIComponent(inp.value) + (extra || ''), { credentials: 'same-origin' })
        .then(function (r) { return r.ok ? r.json() : { items: [] }; })
        .then(function (j) {
          if (my !== seq) return;
          ul.textContent = '';
          (j.items || []).forEach(function (it) {
            var li = el('li'); var b = el('button', 'ds-pick-item'); b.type = 'button';
            b.appendChild(el('span', 'ds-pick-name', it.label + (it.unit ? ' (' + it.unit + ')' : '')));
            if (it.sub) b.appendChild(el('small', 'ds-pick-sub', it.sub));
            b.addEventListener('click', function () { NAMES[it.id] = it.label; ul.hidden = true; inp.value = ''; onPick(it); });
            li.appendChild(b); ul.appendChild(li);
          });
          if (!ul.children.length) ul.appendChild(el('li', 'ds-pick-none', T('Nichts gefunden – oder du darfst es nicht sehen.')));
          ul.hidden = false;
        })
        .catch(function () { ul.hidden = true; });
    }
    inp.addEventListener('input', function () { clearTimeout(timer); timer = setTimeout(run, 250); });
    inp.addEventListener('focus', run);
    wrap.appendChild(inp); wrap.appendChild(ul);
    return wrap;
  }
  // Namen schon gewählter Anlagen/Abteilungen nachladen (nur sichtbare kommen zurück).
  function loadNames(what, ids, done) {
    var miss = ids.filter(function (i) { return !own(NAMES, i); });
    if (!miss.length) { done(); return; }
    fetch(B.urls.pick + '?what=' + what + '&ids=' + encodeURIComponent(miss.join(',')), { credentials: 'same-origin' })
      .then(function (r) { return r.ok ? r.json() : { items: [] }; })
      .then(function (j) { (j.items || []).forEach(function (it) { NAMES[it.id] = it.label; }); done(); })
      .catch(function () { done(); });
  }
  function chips(what, ids, onChange) {
    var box = el('div', 'ds-chips');
    function paint() {
      box.textContent = '';
      ids.forEach(function (id, i) {
        var c = el('span', 'ds-chip');
        c.appendChild(document.createTextNode(own(NAMES, id) ? NAMES[id] : T('(nicht sichtbar)')));
        var x = btn('✕', null, function () { ids.splice(i, 1); onChange(); paint(); }, T('Entfernen'));
        x.setAttribute('aria-label', T('Entfernen'));
        c.appendChild(x); box.appendChild(c);
      });
      if (!ids.length) box.appendChild(el('span', 'ds-hint', what === 'dept' ? T('alle Abteilungen') : T('alle Anlagen')));
    }
    paint();
    loadNames(what, ids, paint);
    box.add = function (id) { if (ids.indexOf(id) < 0 && ids.length < 50) { ids.push(id); onChange(); paint(); } };
    return box;
  }
  function selectOf(options, cur, onChange, label) {
    var s = el('select', 'form-input');
    if (label) s.setAttribute('aria-label', label);
    options.forEach(function (op) { var x = el('option', null, op[1]); x.value = op[0]; s.appendChild(x); });
    s.value = String(cur);
    s.addEventListener('change', function () { onChange(s.value); });
    return s;
  }
  function enumOptions(map) { return Object.keys(map).map(function (k) { return [k, T(map[k])]; }); }
  function checkbox(cur, onChange) {
    var c = el('input'); c.type = 'checkbox'; c.checked = !!cur;
    c.addEventListener('change', function () { onChange(c.checked); });
    return c;
  }

  function liveEditor(o) {
    var L = copy(o.live || liveDefaults('vorgaenge'));
    var wrap = el('div', 'ds-data');
    function commit(redraw) { delete preview.lives[o.id]; api.update([o.id], { live: copy(L) }); if (redraw) render(); }
    wrap.appendChild(fieldRow(T('Art'), selectOf((B.liveKinds || []).map(function (k) { return [k.key, k.label]; }), L.kind, function (v) {
      var t = L.title; L = liveDefaults(v); if (t) L.title = t; commit(true);
    })));
    var ti = el('input', 'form-input'); ti.type = 'text'; ti.maxLength = 120; ti.value = L.title || '';
    ti.addEventListener('change', function () { if (ti.value) L.title = ti.value; else delete L.title; commit(false); });
    wrap.appendChild(fieldRow(T('Überschrift (leer = Standard)'), ti));
    var k = L.kind;
    if (k === 'vorgaenge') {
      wrap.appendChild(fieldRow(T('Störungen zeigen'), checkbox(L.show_faults, function (v) { L.show_faults = v; commit(false); })));
      wrap.appendChild(fieldRow(T('Tickets zeigen'), checkbox(L.show_tickets, function (v) { L.show_tickets = v; commit(false); })));
    }
    if (isStats(k)) wrap.appendChild(fieldRow(T('Zeitraum'), selectOf(enumOptions(ENUM.stats_days), L.stats_days || 7, function (v) { L.stats_days = Number(v); commit(false); })));
    if (k === 'vorgaenge' || isStats(k)) {
      L.infra_ids = L.infra_ids || [];
      var ic = chips('infra', L.infra_ids, function () { if (!L.infra_ids.length) delete L.infra_ids; commit(false); });
      var ip = picker('infra', '', function (it) { ic.add(it.id); }, T('Anlage suchen …'));
      var row = el('div', 'ds-row ds-rowcol'); row.appendChild(el('span', 'ds-lab', T('Anlagen (samt Unteranlagen)'))); row.appendChild(ic); row.appendChild(ip);
      wrap.appendChild(row);
    }
    if (isPlan(k)) {
      wrap.appendChild(fieldRow(T('Zeitraum'), selectOf(enumOptions(ENUM.plan_range), L.plan_range || 'today', function (v) { L.plan_range = v; commit(true); })));
      if (L.plan_range === 'days') {
        var pd = el('input', 'form-input'); pd.type = 'number'; pd.min = 1; pd.max = 31; pd.value = L.plan_days || 7;
        pd.addEventListener('change', function () { L.plan_days = Number(pd.value) || 7; commit(false); });
        wrap.appendChild(fieldRow(T('Anzahl Tage (1 bis 31)'), pd));
      }
    }
    if (k === 'tasks') {
      wrap.appendChild(fieldRow(T('Zeitraum'), selectOf(enumOptions(ENUM.task_range), L.task_range || 'week', function (v) { L.task_range = v; commit(true); })));
      if (L.task_range === 'date') {
        var td = el('input', 'form-input'); td.type = 'date'; td.value = L.task_until || '';
        td.addEventListener('change', function () { if (td.value) L.task_until = td.value; else delete L.task_until; commit(false); });
        wrap.appendChild(fieldRow(T('Letzter Fälligkeitstag'), td));
      }
    }
    if (k === 'projects_year') {
      wrap.appendChild(fieldRow(T('Jahresband'), selectOf(enumOptions(ENUM.year_mode), L.year_mode || 'current', function (v) { L.year_mode = v; commit(false); })));
      wrap.appendChild(fieldRow(T('Nur aktive Projekte'), checkbox(L.only_active, function (v) { if (v) L.only_active = true; else delete L.only_active; commit(false); })));
    }
    if (isPlan(k) || k === 'tasks' || k === 'projects_year') {
      L.department_ids = L.department_ids || [];
      var dc = chips('dept', L.department_ids, function () { if (!L.department_ids.length) delete L.department_ids; commit(false); });
      var dp = picker('dept', '', function (it) { dc.add(it.id); }, T('Abteilung suchen …'));
      var drow = el('div', 'ds-row ds-rowcol'); drow.appendChild(el('span', 'ds-lab', T('Abteilungen'))); drow.appendChild(dc); drow.appendChild(dp);
      wrap.appendChild(drow);
    }
    wrap.appendChild(el('p', 'ds-hint', T('Was jemand sieht, hängt von seinen Rechten ab: Die Folie zeigt nur Daten, die der Betrachter selbst sehen darf. Vorgänge in diesem Feld sind nicht antippbar.')));
    return wrap;
  }

  function valueEditor(o) {
    var V = copy(o.value || { src: 'meter' });
    var wrap = el('div', 'ds-data');
    function commit(redraw) { delete preview.values[o.id]; api.update([o.id], { value: copy(V) }); if (redraw) render(); }
    wrap.appendChild(fieldRow(T('Quelle'), selectOf((B.valueSources || []).map(function (s) { return [s.key, s.label]; }), V.src, function (v) {
      V = { src: v, label: V.label, unit: V.unit, decimals: V.decimals }; commit(true);
    })));
    var chosen = el('div', 'ds-chosen');
    var nm = V.ref && own(NAMES, V.ref) ? NAMES[V.ref] : '';
    if (V.src === 'measure' && V.field && own(NAMES, V.field)) nm += (nm ? ' – ' : '') + NAMES[V.field];
    chosen.textContent = (V.ref ? (nm || T('Quelle gewählt')) : T('Noch keine Quelle gewählt'));
    wrap.appendChild(fieldRow(T('Gewählt'), chosen));
    if (V.src === 'meter') {
      wrap.appendChild(picker('meter', '', function (it) { V.ref = it.id; delete V.field; if (it.unit && !V.unit) V.unit = it.unit; commit(true); }, T('Messstelle suchen …')));
    } else if (V.src === 'mapping') {
      wrap.appendChild(picker('mapping', '', function (it) { V.ref = it.id; delete V.field; commit(true); }, T('Zuordnung suchen …')));
    } else {
      wrap.appendChild(picker('infra', '', function (it) { V.ref = it.id; delete V.field; commit(true); }, T('Anlage suchen …')));
      if (V.ref) wrap.appendChild(picker('measure', '&infra=' + encodeURIComponent(V.ref), function (it) { V.field = it.id; if (it.unit && !V.unit) V.unit = it.unit; commit(true); }, T('Messgröße suchen …')));
    }
    function text(label, key, max) {
      var i = el('input', 'form-input'); i.type = 'text'; i.maxLength = max; i.value = V[key] || '';
      i.addEventListener('change', function () { if (i.value) V[key] = i.value; else delete V[key]; commit(false); });
      return fieldRow(label, i);
    }
    function numField(label, key, min, max, step) {
      var i = el('input', 'form-input'); i.type = 'number'; i.step = step || 'any'; if (min != null) i.min = min; if (max != null) i.max = max;
      i.value = V[key] == null ? '' : V[key];
      i.addEventListener('change', function () { var n = Number(i.value); if (i.value !== '' && isFinite(n)) V[key] = n; else delete V[key]; commit(false); });
      return fieldRow(label, i);
    }
    wrap.appendChild(text(T('Beschriftung (leer = Name der Quelle)'), 'label', 80));
    wrap.appendChild(text(T('Einheit (leer = Einheit der Quelle)'), 'unit', 20));
    wrap.appendChild(numField(T('Nachkommastellen (0 bis 6)'), 'decimals', 0, 6, 1));
    wrap.appendChild(numField(T('Warnung ab Wert'), 'warn'));
    wrap.appendChild(numField(T('Alarm ab Wert'), 'crit'));
    wrap.appendChild(fieldRow(T('Schwelle gilt'), selectOf([['above', T('ab dem Wert aufwärts')], ['below', T('bis zum Wert abwärts')]], V.dir || 'above', function (v) { V.dir = v; commit(false); })));
    wrap.appendChild(numField(T('Veraltet nach (Minuten, 0 = nie)'), 'stale_min', 0, 10080, 1));
    wrap.appendChild(el('p', 'ds-hint', T('Der Wert erscheint nur bei Betrachtern, die die Quelle sehen dürfen (Recht an der Abteilung der Anlage).')));
    return wrap;
  }

  // Vorschau mit echten Daten: Rechte des Gestaltenden (POST B.urls.preview), nur für diese Sitzung.
  function loadPreview() {
    if (!dataCount()) { say(T('In dieser Folie gibt es keine Objekte mit Daten aus dem PDH.')); return; }
    say(T('Daten werden geladen …'));
    fetch(B.urls.preview, { method: 'POST', credentials: 'same-origin', headers: K.lookHeaders(), body: JSON.stringify({ rev: rev, def: currentDef() }) })
      .then(function (r) { return r.json().catch(function () { return {}; }).then(function (j) { return { ok: r.ok, j: j }; }); })
      .then(function (res) {
        if (!res.ok) { say((res.j && res.j.error) || T('Die Daten lassen sich nicht laden.'), true); return; }
        preview = { lives: res.j.lives || {}, values: res.j.values || {} };
        api.refresh();
        say(dirty ? T('Nicht gespeichert') : '');
      })
      .catch(function () { say(T('Keine Verbindung zum Server.'), true); });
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

  var pdiBar = null;
  function render() {
    if (pdiBar) pdiBar.refresh();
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
    panel.appendChild(el('h3', 'ds-h', T(o.type === 'stext' ? 'Text' : o.type === 'rect' ? 'Rechteck' : o.type === 'line' ? 'Linie' : o.type === 'image' ? 'Bild' : o.type === 'clock' ? 'Uhr und Datum' : o.type === 'live' ? 'Daten' : o.type === 'value' ? 'Messwert' : o.type === 'qr' ? 'QR-Code' : 'Weiteres Objekt')));
    if (o.type === 'live') panel.appendChild(liveEditor(o));
    if (o.type === 'value') panel.appendChild(valueEditor(o));
    if (o.type === 'keep') panel.appendChild(el('p', 'ds-hint', T('Dieses Objekt lässt sich hier verschieben und in der Größe ändern; seinen Inhalt stellst du im alten Editor ein.')));
    if (o.type === 'stext') panel.appendChild(runsEditor(o));
    api.props(o.type).forEach(function (p) {
      if (p.key === 'rot') return;
      if (o.type === 'keep' && p.key.indexOf('style.') === 0) return;
      if (o.type === 'live') return;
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
    if (dataCount() > 0 && B.saverOn && !B.canRelease) msgs.push(T('Ändern sich Datenobjekte, nimmt das Speichern die Freigabe für den Bildschirmschoner zurück: Dir fehlt das Recht, sie zu erteilen.'));
    else if (dataCount() > 0) msgs.push(T('Diese Folie zeigt Daten: Der Bildschirmschoner zeigt sie nur innerhalb der Abteilung seines Profils und nur, wenn die Folie dafür freigegeben ist.'));
    hints.textContent = '';
    msgs.slice(0, 6).forEach(function (m) { var li = el('li', null, m); hints.appendChild(li); });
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

  // ---------- Menü- und Knopfleiste (pdh-designer-insert.js) ----------

  (function () {
    var PI = G.PDHInsert, host = document.getElementById('pdi-bar');
    if (!PI || !host) return;
    var PX = PI.T, ins = B.insert || {};
    function selObj() { var ids = api.selection(); return ids.length === 1 ? api.get(ids[0]) : null; }
    function textObj() { var o = selObj(); return o && (o.type === 'stext' || o.type === 'clock') ? o : null; }
    function item(label, ic, fn) { return { label: label, icon: ic, fn: fn }; }
    function sty(k, v) { var o = textObj(); if (o) { var s = {}; s[k] = v; api.update([o.id], { style: s }); } }
    var lastTA = null;
    panel.addEventListener('focusin', function (e) { if (e.target && e.target.tagName === 'TEXTAREA') lastTA = e.target; });
    function addImage(asset, bg) {
      var o = bg ? addObj('image', { asset: asset, x: 0, y: 0, w: PAGE.w, h: PAGE.h, name: PX('Hintergrund') }) : addObj('image', { asset: asset, x: 24, y: 40, w: 100, h: 80 });
      if (o && bg) api.order('back');
      return o;
    }
    function brandItems() {
      var out = [];
      (ins.images || []).forEach(function (s) {
        [false, true].forEach(function (bg) {
          out.push(item(PX('Bild aus dem PDH') + ': ' + s.label + (bg ? ' – ' + PX('Als Hintergrund') : ''), 'ti-photo', function () {
            PI.brandImage(ins.brandUrl, s.key).then(function (j) { addImage(j.id, bg); }).catch(function (e) { say((e && e.message) || PX('Das Bild lässt sich nicht holen.'), true); });
          }));
        });
      });
      return out;
    }
    function insertItems() {
      return [item(PX('Textfeld'), 'ti-text-size', function () { addObj('stext'); }),
        item(PX('Bild auswählen …'), 'ti-photo', function () { chooseImage(function (id) { addImage(id, false); }); }),
        item(PX('Bild auswählen …') + ' – ' + PX('Als Hintergrund'), 'ti-photo', function () { chooseImage(function (id) { addImage(id, true); }); }),
        item(PX('Bild hochladen …'), 'ti-photo', function () { pickImage(function (id) { addImage(id, false); }); }),
        item(PX('Bild hochladen …') + ' – ' + PX('Als Hintergrund'), 'ti-photo', function () { pickImage(function (id) { addImage(id, true); }); })
      ].concat(brandItems(), [item(PX('Rechteck'), 'ti-square', function () { addObj('rect', { x: 24, y: 40, w: 80, h: 40, style: { bg: BOX_BG } }); }),
        item(PX('Linie'), 'ti-minus', function () { addObj('line', { style: { fg: master.fg, border: 0.6 } }); })]);
    }
    var aligns = [['left', 'Links'], ['hcenter', 'Mitte waagrecht'], ['right', 'Rechts'], ['top', 'Oben'], ['vcenter', 'Mitte senkrecht'], ['bottom', 'Unten']];
    pdiBar = PI.mount(host, {
      selected: textObj,
      say: function (m) { say(m); },
      menus: [
        { label: PX('Datei'), items: [item(PX('Speichern'), 'ti-device-floppy', function () { if (!saveBtn.disabled) save(); }), item(PX('Vorschau'), 'ti-eye', function () { loadPreview(); }),
          item(PX('Als Designpaket herunterladen'), 'ti-file-export', exportPack)] },
        { label: PX('Bearbeiten'), items: [
          item(PX('Rückgängig'), 'ti-arrow-back-up', function () { api.undo(); }), item(PX('Wiederholen'), 'ti-arrow-forward-up', function () { api.redo(); }),
          item(PX('Duplizieren'), 'ti-copy', function () { api.duplicate(); }), item(PX('Löschen'), 'ti-trash', function () { api.remove(); }),
          { sep: true }, item(PX('Nach vorn'), 'ti-stack-front', function () { api.order('front'); }), item(PX('Nach hinten'), 'ti-stack-back', function () { api.order('back'); }), { sep: true }
        ].concat(aligns.map(function (a) { return item(PX('Ausrichten') + ': ' + PX(a[1]), 'ti-layout-align-' + (a[0] === 'hcenter' ? 'center' : a[0] === 'vcenter' ? 'middle' : a[0]), function () { api.align(a[0]); }); })) },
        { label: PX('Einfügen'), items: insertItems },
        { label: PX('Ansicht'), items: [item(PX('Ganze Seite'), 'ti-zoom-reset', function () { api.zoomFit(); })] }
      ],
      vars: {
        fields: ins.fields || [],
        pick: function (f) {
          var tok = PI.token(f.key), o = selObj();
          if (o && o.type === 'stext') {
            if (lastTA && panel.contains(lastTA)) {
              var r = PI.insertText(lastTA.value, lastTA.selectionStart, lastTA.selectionEnd, tok);
              lastTA.value = r.value; lastTA.dispatchEvent(new Event('input', { bubbles: true }));
              try { lastTA.focus(); lastTA.setSelectionRange(r.caret, r.caret); } catch (e) { /* Schreibmarke nur Komfort */ }
            } else {
              var runs = copy(o.sruns || []);
              if (!runs.length) runs.push({ text: '', para: 'p' });
              runs[runs.length - 1].text += tok;
              api.update([o.id], { sruns: runs }); render();
            }
            return PX('{name} steht jetzt im Text.').replace('{name}', f.label);
          }
          var n = addObj('stext', { sruns: [{ text: tok, para: 'p' }] });
          return n ? PX('{name} liegt als neues Textfeld auf der Fläche.').replace('{name}', f.label) : '';
        }
      },
      ai: ins.ai ? { ok: !!ins.ai.ok, why: ins.ai.why, url: ins.ai.url, fields: ins.fields || [], types: ins.types || [], apply: function (items) {
        var n = 0, y = 12;
        items.forEach(function (x) {
          var o = null;
          if (x.type === 'text') { o = addObj('stext', { x: 12, y: y, w: 296, h: 16, sruns: [{ text: x.text, para: 'p' }] }); y += 18; }
          else if (x.type === 'line') { o = addObj('line', { x: 12, y: y, w: 296, h: 1, style: { fg: master.fg, border: 0.6 } }); y += 4; }
          else if (x.type === 'box') { o = addObj('rect', { x: 12, y: y, w: 296, h: 24, style: { bg: BOX_BG } }); y += 26; }
          if (o) n++;
        });
        return PX('{n} Objekte aus dem KI-Vorschlag angelegt.').replace('{n}', n);
      } } : null,
      fonts: {
        family: { options: [['', PX('Schriftart')]].concat((B.fonts || []).map(function (f) { return [f.key, f.label]; })), get: function (o) { return o.style.font || ''; }, set: function (v) { sty('font', v || null); } },
        size: { min: 4, max: 200, step: 0.5, get: function (o) { return Math.round((o.style.size || 0) / PT * 10) / 10 || ''; }, set: function (n) { sty('size', r2(n * PT)); } },
        bold: { get: function (o) { return !!o.style.bold; }, set: function (v) { sty('bold', v ? true : null); } },
        italic: { get: function (o) { return !!o.style.italic; }, set: function (v) { sty('italic', v ? true : null); } },
        align: { get: function (o) { return o.style.align || 'left'; }, set: function (v) { sty('align', v); } },
        color: { get: function (o) { return o.style.fg || ''; }, set: function (v) { sty('fg', v); } }
      },
      preview: function () { loadPreview(); }
    });
  })();
  // Neue Folie aus einer Vorlage
  var nf = document.getElementById('ds-new');
  if (nf) {
    var tpl = nf.querySelector('select[name=template]');
    (B.templates || []).forEach(function (t) { var op = el('option', null, t.label); op.value = t.key; tpl.appendChild(op); });
  }
})(typeof window !== 'undefined' ? window : globalThis);
