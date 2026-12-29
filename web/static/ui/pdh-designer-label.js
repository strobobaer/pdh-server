// Zeichenfläche des Etiketts (Gemeinsamer Designer, Profil Etikett, Paket 3, 0.82.353).
// Die Seite /design/d/{id}/edit lädt für Etiketten den Kern (pdh-designer.js); dieses Skript
//   - übersetzt die Elemente des Etiketten-Modells (Maße in mm, Schrift in pt) in Objekte des Kerns und zurück,
//   - registriert die Objektarten des Etiketts (Feld, Freitext, Linie, Kasten, Barcode, QR, Logo),
//   - baut Werkzeugleiste, Eigenschaften, Größenwahl, Feldliste, Druckervorschau und das Speichern.
// Alle Texte kommen über T() (Datenblock dl-t der Seite, sonst pdhT). Keine Vorlagen-Syntax in dieser Datei.
(function (G) {
  'use strict';

  var PT = 25.4 / 72;                 // 1 pt in mm
  var EXTRA = { xtext: 'ltext', line: 'lline', box: 'lbox', barcode: 'lbarcode' };
  var BACK = { ltext: 'xtext', lline: 'line', lbox: 'box', lbarcode: 'barcode' };
  var TYPES = ['lfield', 'ltext', 'lline', 'lbox', 'lbarcode', 'lqr', 'llogo'];
  var ID_RE = /^[a-z0-9_-]{1,32}$/;
  var MAX_EXTRAS = 40;
  var MAX_LINES = 8;                  // labelMaxLines auf dem Server

  function r2(v) { return Math.round(v * 100) / 100; }
  function own(o, k) { return Object.prototype.hasOwnProperty.call(o, k); }
  function copy(v) { return JSON.parse(JSON.stringify(v)); }
  function clamp(v, a, b) { return Math.max(a, Math.min(b, v)); }

  // ---------- Code 128 (wie label_barcode.go; der Go-Test vergleicht diese Tabelle) ----------

  var PATTERNS = [
    '212222', '222122', '222221', '121223', '121322', '131222', '122213', '122312', '132212', '221213',
    '221312', '231212', '112232', '122132', '122231', '113222', '123122', '123221', '223211', '221132',
    '221231', '213212', '223112', '312131', '311222', '321122', '321221', '312212', '322112', '322211',
    '212123', '212321', '232121', '111323', '131123', '131321', '112313', '132113', '132311', '211313',
    '231113', '231311', '112133', '112331', '132131', '113123', '113321', '133121', '313121', '211331',
    '231131', '213113', '213311', '213131', '311123', '311321', '331121', '312113', '312311', '332111',
    '314111', '221411', '431111', '111224', '111422', '121124', '121421', '141122', '141221', '112214',
    '112412', '122114', '122411', '142112', '142211', '241211', '221114', '413111', '241112', '134111',
    '111242', '121142', '121241', '114212', '124112', '124211', '411212', '421112', '421211', '212141',
    '214121', '412121', '111143', '111341', '131141', '114113', '114311', '411113', '411311', '113141',
    '114131', '311141', '411131', '211412', '211214', '211232', '2331112'
  ];

  // Breiten (Strich, Lücke, ...) in Modulen als Zeichenkette; null bei unzulässigem Text.
  function code128(s) {
    s = String(s == null ? '' : s);
    if (!s.length || s.length > 40) return null;
    var digits = s.length >= 4 && s.length % 2 === 0, i;
    for (i = 0; i < s.length; i++) {
      var c = s.charCodeAt(i);
      if (c < 32 || c > 126) return null;
      if (c < 48 || c > 57) digits = false;
    }
    var sym = [];
    if (digits) {
      sym.push(105);
      for (i = 0; i < s.length; i += 2) sym.push(Number(s.substr(i, 2)));
    } else {
      sym.push(104);
      for (i = 0; i < s.length; i++) sym.push(s.charCodeAt(i) - 32);
    }
    var sum = sym[0];
    for (i = 1; i < sym.length; i++) sum += i * sym[i];
    sym.push(sum % 103, 106);
    return sym.map(function (v) { return PATTERNS[v]; }).join('');
  }

  // ---------- Modell <-> Kern ----------

  function toKern(els, fields) {
    var labels = {};
    (fields || []).forEach(function (f) { labels[f.key] = f.label; });
    return (els || []).map(function (e, i) {
      var x = EXTRA[e.key];
      var type = x || (e.key === 'qr' ? 'lqr' : e.key === 'logo' ? 'llogo' : 'lfield');
      var o = {
        id: x ? (e.id || 'o' + (i + 1)) : 'f_' + e.key, type: type, name: x ? (e.name || '') : (labels[e.key] || e.key),
        x: e.x, y: e.y, w: e.w, h: e.h, rot: e.rot || 0, locked: false, hidden: !e.visible, style: {}
      };
      if (type === 'lfield' || type === 'ltext') {
        if (e.size > 0) o.style.size = r2(e.size * PT);
        if (e.bold) o.style.bold = true;
        if (e.align === 'center' || e.align === 'right') o.style.align = e.align;
        o.mono = !!e.mono; o.ul = !!e.line; o.lines = e.lines || 1; o.max = e.max || 0; o.prefix = e.prefix || ''; o.text = e.text || '';
        if (e.minsize > 0) o.min = e.minsize;
        if (type === 'lfield') o.fkey = e.key;
      } else if (type === 'lline' || type === 'lbox') {
        o.style.border = e.th > 0 ? e.th : 0.3;
      } else if (type === 'lbarcode') {
        o.src = e.src || ''; o.text = e.text || ''; o.hri = !!e.hri;
      }
      return o;
    });
  }

  function toElements(body) {
    return (body || []).map(function (o) {
      var st = o.style || {};
      var e = {
        key: '', x: r2(o.x), y: r2(o.y), w: r2(o.w), h: r2(o.h), size: st.size > 0 ? Math.round(st.size / PT * 10) / 10 : 0,
        bold: !!st.bold, mono: !!o.mono, align: st.align || 'left', max: o.max || 0, lines: o.lines || 1, line: !!o.ul,
        prefix: o.prefix || '', text: o.text || '', visible: !o.hidden
      };
      var rot = Math.round((o.rot || 0) / 90) * 90 % 360;
      if (o.type === 'lqr' || o.type === 'llogo') {
        e.key = o.type === 'lqr' ? 'qr' : 'logo';
        e.text = ''; e.prefix = ''; e.size = 0; e.rot = 0;
        return e;
      }
      if (rot) e.rot = rot;
      if (o.min > 0 && (o.type === 'lfield' || o.type === 'ltext')) e.minsize = Math.min(o.min, e.size || 8);
      if (o.type === 'lfield') { e.key = o.fkey || ''; return e; }
      e.key = BACK[o.type] || '';
      e.id = o.id; if (o.name) e.name = o.name;
      if (o.type === 'lline' || o.type === 'lbox') { e.th = st.border > 0 ? r2(st.border) : 0.3; e.text = ''; }
      if (o.type === 'lbarcode') { e.src = o.src || ''; e.hri = !!o.hri; e.size = 0; }
      if (o.type === 'ltext') e.size = e.size || 8;
      return e;
    }).filter(function (e) { return e.key; });
  }

  var FIT_WIDTHS = [
    [278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278, 556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278, 584, 584, 584, 556,
     1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778, 667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 278, 278, 278, 469, 556,
     333, 556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556, 556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584, 278,
     333, 556, 556, 556, 556, 260, 556, 333, 737, 370, 556, 584, 333, 737, 333, 400, 584, 333, 333, 333, 556, 537, 278, 333, 333, 365, 556, 834, 834, 834, 611, 667,
     667, 667, 667, 667, 667, 1000, 722, 667, 667, 667, 667, 278, 278, 278, 278, 722, 722, 778, 778, 778, 778, 778, 584, 778, 722, 722, 722, 722, 667, 667, 611, 556,
     556, 556, 556, 556, 556, 889, 500, 556, 556, 556, 556, 278, 278, 278, 278, 556, 556, 556, 556, 556, 556, 556, 584, 611, 556, 556, 556, 556, 500, 556, 500],
    [278, 333, 474, 556, 556, 889, 722, 238, 333, 333, 389, 584, 278, 333, 278, 278, 556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 333, 333, 584, 584, 584, 611,
     975, 722, 722, 722, 722, 667, 611, 778, 722, 278, 556, 722, 611, 833, 722, 778, 667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 333, 278, 333, 584, 556,
     333, 556, 611, 556, 611, 556, 333, 611, 611, 278, 278, 556, 278, 889, 611, 611, 611, 611, 389, 556, 333, 611, 556, 778, 556, 556, 500, 389, 280, 389, 584, 278,
     333, 556, 556, 556, 556, 280, 556, 333, 737, 370, 556, 584, 333, 737, 333, 400, 584, 333, 333, 333, 611, 556, 278, 333, 333, 365, 556, 834, 834, 834, 611, 722,
     722, 722, 722, 722, 722, 1000, 722, 667, 667, 667, 667, 278, 278, 278, 278, 722, 722, 778, 778, 778, 778, 778, 584, 778, 722, 722, 722, 722, 667, 667, 611, 556,
     556, 556, 556, 556, 556, 889, 556, 556, 556, 556, 556, 278, 278, 278, 278, 611, 611, 611, 611, 611, 611, 611, 584, 611, 611, 611, 611, 611, 556, 611, 556]
  ];

  // ---------- Text einpassen (wie label_fit.go; beide Tests lesen testdata/label_fit.json) ----------

  var FIT_BASE = {};
  'şsŞSșsȘSțtȚTţtŢTăaĂAğgĞGıiİIłlŁLčcČCćcšsŠSžzŽZőoűu'.replace(/(.)(.)/gu, function (_, a, b) { FIT_BASE[a] = b; return ''; });
  function fitCharW(c, bold, mono) {
    if (mono) return 600;
    var t = FIT_WIDTHS[bold ? 1 : 0], n = (FIT_BASE[c] || c).codePointAt(0);
    if (n >= 32 && n <= 126) return t[n - 32];
    if (n >= 160 && n <= 255) return t[n - 160 + 95];
    if ('–„“”€'.indexOf(c) >= 0) return 556;
    if ('‚‘’›'.indexOf(c) >= 0) return 334;
    if ('…—жшщюфмыњљџЖШЩЮФМЫЊЉЏ'.indexOf(c) >= 0) return 1000;
    return 750;
  }
  var FIT_NUMBERS = ['pn', 'num', 'no', 'ean', 'mpn', 'ip'];
  function fitMode(key) { return FIT_NUMBERS.indexOf(key) >= 0 ? 'number' : key === 'path' || key === 'infra' ? 'path' : 'words'; }
  function isDigit(c) { return /\p{Nd}/u.test(c || ''); }
  function breakBefore(r, i, mode) {
    var p = r[i - 1];
    if (r[i] === ' ') return false;
    if (p === ' ') return true;
    if (mode === 'words' && (p === '-' || p === '/')) return i >= 3 && r[i - 2] !== ' ' && !(isDigit(r[i - 2]) && isDigit(r[i]));
    if (mode === 'number') return p === '-' || p === '/' || p === '.' || p === '_';
    return p === '-' || p === '/';
  }
  function rtrim(s) { return s.replace(/ +$/, ''); }
  var VOWELS = 'aeiouyäöüáéíóúàèâêîôûăAEIOUYÄÖÜаеиоуАЕИОУıİ';
  function isLetter(c) { return /\p{L}/u.test(c || ''); }
  // Trennstelle langer Wörter bis zu fünf Zeichen nach vorn: neue Zeile mit Mitlaut vor Selbstlaut (wie labelSyllable).
  function syllable(r, from, at) {
    for (var i = at; i > at - 6 && i - from >= 3 && i + 1 < r.length; i--) {
      var c = r[i], n = r[i + 1], p = r[i - 1];
      if (VOWELS.indexOf(c) >= 0 || !isLetter(c) || !isLetter(p)) continue;
      if (VOWELS.indexOf(n) >= 0) {
        if ((c === 'h' && 'cCpPtT'.indexOf(p) >= 0) || (c === 'k' && p === 'c')) continue;
        if (i - from >= 6 && 'mnlrw'.indexOf(c) >= 0 && r.slice(i - 3, i).join('') === 'sch') return i - 3;
        return i;
      }
      if (((c === 'c' && n === 'h') || (c === 's' && n === 'c')) && i + 2 < r.length && p !== 's') return i;
    }
    return at;
  }
  // Bricht eine feste Zeile auf höchstens units Breite um; null = ein Wort passt nicht (nur ohne hard) oder nicht einmal ein Zeichen.
  function wrapFit(o, r, units, mode, hard) {
    var out = [], hyphen = fitCharW('-', o.bold, o.mono), i = 0;
    for (;;) {
      var w = 0, j = i, cut = 0, hy = i;
      while (j < r.length) {
        var c = fitCharW(r[j], o.bold, o.mono);
        if (w + c > units && r[j] !== ' ') break;
        w += c; j++;
        if (w + hyphen <= units) hy = j;
        if (j < r.length && breakBefore(r, j, mode)) cut = j;
      }
      if (j === r.length) { out.push(rtrim(r.slice(i).join(''))); return out; }
      if (cut > i) { out.push(rtrim(r.slice(i, cut).join(''))); i = cut; }
      else if (!hard) return null;
      else if (mode !== 'words') {
        if (j === i) return null;
        out.push(r.slice(i, j).join('')); i = j;
      } else {
        var end = j;
        while (end < r.length && r[end] !== ' ') end++;
        if (hy > end - 3 && end - 3 > i) hy = end - 3;
        if (hy <= i) return null;
        hy = syllable(r, i, hy);
        out.push(r.slice(i, hy).join('') + '-'); i = hy;
      }
      while (i < r.length && r[i] === ' ') i++;
    }
  }
  // o: { key, w, h (mm), size, min (pt), lines, line (Linie darunter), bold, mono } → { size, lines, cut }
  function fitText(o, t) {
    var LH = 1.05, STEP = 0.25, NUM = 3, mode = fitMode(o.key), segs = String(t).split('\n');
    var maxLines = segs.length > 1 ? Math.max(o.lines || 1, Math.min(segs.length, 4)) : (o.lines || 1);
    var h = o.h + 0.05, low = Math.min(o.min, o.size), i, n, l, size, hard;
    if (o.line) h -= 0.5;
    function rows(s) { return Math.min(maxLines, Math.floor(h / (s * PT * LH))); }
    function wrap(s, hd) {
      var out = [], units = (o.w - 0.1) / (s * PT) * 1000, k, x;
      for (k = 0; k < segs.length; k++) {
        x = wrapFit(o, Array.from(segs[k]), units, mode, hd);
        if (!x) return null;
        out = out.concat(x);
      }
      return out;
    }
    for (hard = 0; hard < 2; hard++) {
      for (i = 0; ; i++) {
        size = Math.max(low, o.size - i * STEP);
        n = rows(size);
        if (n > 0) { l = wrap(size, !!hard); if (l && l.length <= n) return { size: size, lines: l, cut: false }; }
        if (size <= low) break;
      }
    }
    if (mode === 'number') {
      for (size = low; size > NUM;) {
        size = Math.max(NUM, size - STEP);
        n = rows(size);
        if (n > 0) { l = wrap(size, true); if (l && l.length <= n) return { size: size, lines: l, cut: false }; }
      }
      low = Math.min(low, NUM);
    }
    if (rows(low) < 1) low = h / (PT * LH);
    n = Math.max(1, rows(low));
    var u = (o.w - 0.1) / (low * PT) * 1000, r;
    l = wrap(low, true);
    if (l && l.length <= n) return { size: low, lines: l, cut: false };
    if (!l) l = [String(t)];
    function fits(a) { return a.reduce(function (s, c) { return s + fitCharW(c, o.bold, o.mono); }, 0) + fitCharW('…', o.bold, o.mono) <= u; }
    if (mode === 'path') {
      l = l.slice(Math.max(0, l.length - n)); r = Array.from(l[0]);
      while (r.length && !fits(r)) r.shift();
      l[0] = '…' + r.join('').replace(/^ +/, '');
    } else {
      l = l.slice(0, n); r = Array.from(l[l.length - 1].replace(/[ \-–]+$/, ''));
      while (r.length && !fits(r)) r.pop();
      l[l.length - 1] = r.join('').replace(/[ \-–]+$/, '') + '…';
    }
    return { size: low, lines: l, cut: true };
  }

  // Größe wechseln: Elemente maßstäblich umrechnen (wie scaleLayout auf dem Server).
  function scaleElements(els, from, to) {
    var sx = to.w / from.w, sy = to.h / from.h, k = Math.min(sx, sy);
    return els.map(function (e) {
      var n = copy(e), cx, cy;
      n.x = r2(e.x * sx); n.w = r2(e.w * sx); n.y = r2(e.y * sy); n.h = r2(e.h * sy);
      if (e.rot === 90 || e.rot === 270) {
        cx = n.x + n.w / 2; cy = n.y + n.h / 2;
        n.w = r2(e.w * sy); n.h = r2(e.h * sx); n.x = r2(cx - n.w / 2); n.y = r2(cy - n.h / 2);
      }
      if (e.size > 0) n.size = clamp(Math.round(e.size * k * 10) / 10, 4, 40);
      if (e.minsize > 0) n.size = Math.max(n.size, n.minsize = Math.min(e.minsize, e.size)); // wie scaleLayout
      if (e.th > 0) n.th = Math.round(e.th * k * 10) / 10;
      return n;
    });
  }

  var pure = { code128: code128, PATTERNS: PATTERNS, toKern: toKern, toElements: toElements, scaleElements: scaleElements, fitText: fitText, PT: PT, TYPES: TYPES };
  G.PDHLabelDesigner = pure;
  if (typeof module === 'object' && module && module.exports) module.exports = pure;

  // ---------- Oberfläche (nur auf der Seite der Zeichenfläche) ----------

  if (typeof document === 'undefined' || !document.getElementById('dl-boot')) return;

  var DLT = {};
  try { DLT = JSON.parse(document.getElementById('dl-t').textContent) || {}; } catch (e) { DLT = {}; }
  var baseT = typeof G.pdhT === 'function' ? G.pdhT : function (k) { return k; };
  function T(k) { return own(DLT, k) && DLT[k] ? DLT[k] : baseT(k); }
  G.pdhT = T;
  var B = JSON.parse(document.getElementById('dl-boot').textContent);
  var K = G.PDHDesigner;
  if (!K) return;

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
  var NS = 'http://www.w3.org/2000/svg';

  function sampleOf(o) {
    var v = o.fkey === 'text' ? (o.text || '') : (own(B.sample || {}, o.fkey) ? B.sample[o.fkey] : (o.name || o.fkey));
    v = String(v == null ? '' : v);
    if (o.max > 0 && v.length > o.max) v = v.slice(0, o.max - 1) + '…';
    return (o.prefix || '') + v;
  }
  // Zeilen, die der Text belegen darf: die eingestellten, mindestens aber die festen Umbrüche (wie der Server: lineCount, höchstens 4).
  function effLines(o, txt) {
    var n = String(txt == null ? '' : txt).split('\n').length;
    return n > 1 ? Math.max(o.lines || 1, Math.min(n, 4)) : (o.lines || 1);
  }
  // Feld mit „kleinster Schrift“: genau die Zeilen und die Größe, mit denen auch gedruckt wird.
  function paintFit(e, o, ctx, txt) {
    var st = o.style || {}, f = fitText({ key: o.type === 'ltext' ? 'xtext' : o.fkey, w: o.w, h: o.h, size: Math.round((st.size || 0) / PT * 10) / 10,
      min: o.min, lines: o.lines, line: o.ul, bold: !!st.bold, mono: o.mono }, txt);
    var d = el('div', null, txt ? f.lines.join('\n') : '');
    e.style.overflow = 'visible';
    d.style.cssText = 'white-space:pre;line-height:1.05;font-size:' + ctx.len(f.size * PT);
    if (o.mono) d.style.fontFamily = "'Courier New',monospace";
    if (o.ul) { d.style.paddingBottom = ctx.len(0.2); d.style.borderBottom = ctx.len(0.3) + ' solid #000'; }
    e.appendChild(d);
  }
  function paintText(e, o, ctx, txt) {
    e.style.overflow = 'hidden';
    e.style.lineHeight = '1.12';
    e.style.color = '#000';
    e.style.background = '#fff';
    ctx.applyTextStyle(e, o.style, ctx);
    if (o.min > 0) { paintFit(e, o, ctx, txt); return; }
    if (o.mono) e.style.fontFamily = "'Courier New',monospace";
    if (o.ul) e.style.borderBottom = ctx.len(0.3) + ' solid #000';
    var lines = effLines(o, txt);
    if (lines > 1) {
      e.style.display = '-webkit-box'; e.style.webkitBoxOrient = 'vertical'; e.style.webkitLineClamp = String(lines); e.style.wordBreak = 'break-word';
      if (String(txt).indexOf('\n') >= 0) e.style.whiteSpace = 'pre-line'; // feste Zeilenumbrüche (Alt+Enter)
    } else {
      e.style.whiteSpace = 'nowrap'; e.style.textOverflow = 'ellipsis';
    }
    e.textContent = txt;
  }
  function bars(svg, widths, quiet) {
    var x = quiet, i, total = quiet * 2;
    for (i = 0; i < widths.length; i++) total += Number(widths[i]);
    svg.setAttribute('viewBox', '0 0 ' + total + ' 1');
    svg.setAttribute('preserveAspectRatio', 'none');
    svg.setAttribute('shape-rendering', 'crispEdges');
    for (i = 0; i < widths.length; i++) {
      var w = Number(widths[i]);
      if (i % 2 === 0) {
        var r = document.createElementNS(NS, 'rect');
        r.setAttribute('x', String(x)); r.setAttribute('y', '0'); r.setAttribute('width', String(w)); r.setAttribute('height', '1'); r.setAttribute('fill', '#000');
        svg.appendChild(r);
      }
      x += w;
    }
  }
  function sanitizeL(o, r) {
    var s = function (v, n) { return typeof v === 'string' ? v.replace(/[\u0000-\u001f]/g, ' ').slice(0, n) : ''; };
    // Freitext darf feste Zeilenumbrüche haben (Alt+Enter, höchstens 3); überall sonst bleibt es eine Zeile
    if ((o.type === 'ltext' || r.fkey === 'text') && typeof r.text === 'string' && /[\r\n]/.test(r.text)) {
      o.text = r.text.replace(/\r\n?/g, '\n').replace(/[\u0000-\u0009\u000b-\u001f]/g, ' ').split('\n').slice(0, 4).join('\n').slice(0, 120);
    } else o.text = s(r.text, 120);
    o.prefix = s(r.prefix, 30);
    o.mono = r.mono === true; o.ul = r.ul === true; o.hri = r.hri === true;
    o.lines = clamp(Math.round(Number(r.lines) || 1), 1, MAX_LINES); o.max = clamp(Math.round(Number(r.max) || 0), 0, 200);
    o.min = Number(r.min) > 0 ? clamp(Number(r.min), 3, 40) : 0;
    o.fkey = typeof r.fkey === 'string' && /^[a-z0-9_]{1,32}$/.test(r.fkey) ? r.fkey : '';
    o.src = typeof r.src === 'string' && /^[a-z0-9_]{1,32}$/.test(r.src) ? r.src : '';
  }
  var OWN = ['text', 'prefix', 'mono', 'ul', 'lines', 'min', 'max', 'fkey', 'src', 'hri'];

  K.register('lfield', {
    label: 'Feld', ownKeys: OWN, sanitize: sanitizeL,
    defaults: function () { return { x: 2, y: 2, w: 20, h: 4, style: { size: r2(8 * PT) } }; },
    draw: function (e, o, ctx) { paintText(e, o, ctx, sampleOf(o)); }
  });
  K.register('ltext', {
    label: 'Freitext', ownKeys: OWN, sanitize: sanitizeL,
    defaults: function () { return { x: 2, y: 2, w: 24, h: 4, text: T('Text'), style: { size: r2(8 * PT) } }; },
    draw: function (e, o, ctx) { paintText(e, o, ctx, (o.prefix || '') + (o.text || '')); }
  });
  K.register('lline', {
    label: 'Linie', ownKeys: OWN, sanitize: sanitizeL,
    defaults: function (p) { return { x: 2, y: p.h / 2, w: p.w - 4, h: 1, style: { border: 0.3 } }; },
    draw: function (e, o, ctx) {
      var l = el('div'), t = o.style && o.style.border > 0 ? o.style.border : 0.3;
      l.style.cssText = 'position:absolute;left:0;width:100%;top:50%;transform:translateY(-50%);background:#000;height:' + ctx.len(t);
      e.appendChild(l);
    }
  });
  K.register('lbox', {
    label: 'Kasten', ownKeys: OWN, sanitize: sanitizeL,
    defaults: function (p) { return { x: 1, y: 1, w: p.w - 2, h: p.h - 2, style: { border: 0.3 } }; },
    draw: function (e, o, ctx) {
      e.style.border = ctx.len(o.style && o.style.border > 0 ? o.style.border : 0.3) + ' solid #000';
    }
  });
  K.register('lbarcode', {
    label: 'Barcode', ownKeys: OWN, sanitize: sanitizeL,
    defaults: function (p) { return { x: 2, y: Math.max(1, p.h - 11), w: Math.max(10, p.w / 2), h: 9, text: '123456', hri: true, style: {} }; },
    draw: function (e, o, ctx) {
      var v = o.src ? (own(B.sample || {}, o.src) ? B.sample[o.src] : '') : o.text;
      var w = code128(v), hri = o.hri ? clamp(o.h * 0.25, 2, 4) : 0;
      e.style.background = '#fff'; e.style.display = 'flex'; e.style.flexDirection = 'column';
      if (!w) { e.classList.add('pdh-d-ph'); e.setAttribute('data-ph', T('Barcode: kein gültiger Text')); return; }
      var s = document.createElementNS(NS, 'svg');
      s.style.flex = '1 1 auto'; s.style.minHeight = '0'; s.style.width = '100%';
      bars(s, w.split(''), 10);
      e.appendChild(s);
      if (hri > 0) {
        var t = el('div', null, v);
        t.style.cssText = 'flex:0 0 auto;text-align:center;white-space:nowrap;overflow:hidden;color:#000;font-family:"Courier New",monospace;line-height:1;font-size:' + ctx.len(hri * 0.8) + ';height:' + ctx.len(hri);
        e.appendChild(t);
      }
    }
  });
  K.register('lqr', {
    label: 'QR-Code', ownKeys: OWN, sanitize: sanitizeL,
    defaults: function () { return { x: 2, y: 2, w: 20, h: 20, style: {} }; },
    draw: function (e) {
      e.style.background = '#fff';
      if (!B.qr || !B.qr.d) { e.classList.add('pdh-d-ph'); e.setAttribute('data-ph', T('QR-Code')); return; }
      var s = document.createElementNS(NS, 'svg'), p = document.createElementNS(NS, 'path');
      s.setAttribute('viewBox', '0 0 ' + B.qr.n + ' ' + B.qr.n); s.setAttribute('shape-rendering', 'crispEdges');
      s.style.cssText = 'width:100%;height:100%;display:block';
      p.setAttribute('d', String(B.qr.d).replace(/[^MhvzHVZ0-9 \-.]/g, '')); p.setAttribute('fill', '#000');
      s.appendChild(p); e.appendChild(s);
    }
  });
  K.register('llogo', {
    label: 'Logo', ownKeys: OWN, sanitize: sanitizeL,
    defaults: function () { return { x: 2, y: 2, w: 12, h: 4, style: {} }; },
    draw: function (e) {
      e.style.background = '#fff';
      if (typeof B.logo === 'string' && /^\/(?!\/)/.test(B.logo)) {
        var im = el('img'); im.src = B.logo; im.alt = ''; im.draggable = false;
        im.style.cssText = 'width:100%;height:100%;object-fit:contain;object-position:left top;display:block';
        e.appendChild(im);
      } else { e.classList.add('pdh-d-ph'); e.setAttribute('data-ph', T('Logo')); }
    }
  });

  // ---------- Fläche ----------

  var size = { key: B.size.key, w: B.size.w, h: B.size.h };
  var canvas = document.getElementById('dl-canvas');
  var api = null;
  var dirty = false, saving = false, version = B.version;
  var statusEl = document.getElementById('dl-status');
  var saveBtn = document.getElementById('dl-save');
  var nameIn = document.getElementById('dl-name');
  function say(msg, bad) { statusEl.textContent = msg || ''; statusEl.className = 'dl-status' + (bad ? ' dl-bad' : ''); }
  function setDirty(v) { dirty = v; saveBtn.disabled = saving || !v; if (v) say(T('Nicht gespeichert')); }

  function build(els) {
    if (api) api.destroy();
    var kdoc = { schema: 1, page: { w: size.w, h: size.h, unit: 'mm' }, pages: [{ id: 'p1', bg: '#ffffff', body: toKern(els, B.fields) }] };
    api = K.create(canvas, { doc: kdoc, page: { w: size.w, h: size.h, unit: 'mm' }, types: TYPES, rotate: 'quarter', snap: true, step: 0.1 });
    api.on('select', function () { render(); });
    api.on('change', function (e) {
      if (e && (e.kind === 'commit' || e.kind === 'restore')) { setDirty(true); refreshValues(); fieldList(); schedulePreview(); if (e.kind === 'restore') render(); }
    });
    render(); fieldList(); schedulePreview();
  }
  function currentElements() { return toElements(api.serialize().pages[0].body); }

  function save() {
    if (saving) return;
    saving = true; saveBtn.disabled = true; say(T('Speichert …'));
    var body = { version: version, name: nameIn.value, size: size.key, w: size.w, h: size.h, elements: currentElements() };
    fetch(B.urls.save, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
      .then(function (r) { return r.json().catch(function () { return {}; }).then(function (j) { return { s: r.status, j: j }; }); })
      .then(function (res) {
        saving = false;
        if (res.s === 200 && res.j.ok) { version = res.j.version; setDirty(false); say(T('Gespeichert – das Etikett druckt jetzt in dieser Fassung.')); }
        else { saveBtn.disabled = false; say((res.j && res.j.error) || T('Das Speichern ist fehlgeschlagen.'), true); }
      })
      .catch(function () { saving = false; saveBtn.disabled = false; say(T('Keine Verbindung zum Server.'), true); });
  }
  saveBtn.addEventListener('click', save);
  nameIn.addEventListener('input', function () { setDirty(true); });
  (G.pdhDirtyChecks = G.pdhDirtyChecks || []).push(function () { return dirty || saving; });
  G.addEventListener('beforeunload', function (ev) { if (dirty) { ev.preventDefault(); ev.returnValue = ''; } });
  document.addEventListener('keydown', function (ev) {
    if ((ev.ctrlKey || ev.metaKey) && (ev.key === 's' || ev.key === 'S')) { ev.preventDefault(); if (!saveBtn.disabled) save(); }
  });

  // ---------- Größe ----------

  var sizeSel = document.getElementById('dl-size'), wIn = document.getElementById('dl-w'), hIn = document.getElementById('dl-h');
  B.sizes.forEach(function (s) { var o = el('option', null, s.label); o.value = s.key; sizeSel.appendChild(o); });
  var oc = el('option', null, T('Eigene Größe')); oc.value = ''; sizeSel.appendChild(oc);
  sizeSel.value = B.sizes.some(function (s) { return s.key === size.key; }) ? size.key : '';
  wIn.value = size.w; hIn.value = size.h;
  function changeSize(ns) {
    var els = scaleElements(currentElements(), size, ns);
    size = ns; wIn.value = ns.w; hIn.value = ns.h;
    build(els); setDirty(true);
  }
  sizeSel.addEventListener('change', function () {
    var f = B.sizes.filter(function (s) { return s.key === sizeSel.value; })[0];
    if (f) changeSize({ key: f.key, w: f.w, h: f.h });
    else { sizeSel.value = ''; }
  });
  function customSize() {
    var lim = B.limits || { minW: 20, maxW: 210, minH: 10, maxH: 297 };
    var w = clamp(Number(wIn.value) || size.w, lim.minW, lim.maxW), h = clamp(Number(hIn.value) || size.h, lim.minH, lim.maxH);
    sizeSel.value = ''; changeSize({ key: '', w: r2(w), h: r2(h) });
  }
  wIn.addEventListener('change', customSize); hIn.addEventListener('change', customSize);

  // ---------- Werkzeuge ----------

  var tools = document.getElementById('dl-tools');
  function extras() { return api.serialize().pages[0].body.filter(function (o) { return !!BACK[o.type]; }).length; }
  function addObj(type, p) {
    if (extras() >= MAX_EXTRAS) { say(T('Mehr Zusatzelemente hat ein Etikett nicht.'), true); return null; }
    var o = api.add(type, p); if (o) api.focus(o.id);
    return o;
  }
  tools.appendChild(btn(T('Freitext'), 'ti-text-size', function () { addObj('ltext'); }));
  tools.appendChild(btn(T('Linie'), 'ti-minus', function () { addObj('lline'); }));
  tools.appendChild(btn(T('Kasten'), 'ti-square', function () { addObj('lbox'); }));
  tools.appendChild(btn(T('Barcode'), 'ti-barcode', function () { addObj('lbarcode'); }));
  tools.appendChild(el('span', 'dl-sep'));
  tools.appendChild(btn(T('Rückgängig'), 'ti-arrow-back-up', function () { api.undo(); }));
  tools.appendChild(btn(T('Wiederholen'), 'ti-arrow-forward-up', function () { api.redo(); }));
  tools.appendChild(btn(T('Duplizieren'), 'ti-copy', function () { var s = api.get(api.selection()[0]); if (s && BACK[s.type]) api.duplicate(); }));
  tools.appendChild(btn(T('Löschen'), 'ti-trash', function () { var s = api.get(api.selection()[0]); if (s && BACK[s.type]) api.remove(); else say(T('Felder lassen sich ausblenden, nicht löschen.')); }));
  tools.appendChild(btn(T('Nach vorn'), 'ti-stack-front', function () { api.order('front'); }));
  tools.appendChild(btn(T('Nach hinten'), 'ti-stack-back', function () { api.order('back'); }));
  tools.appendChild(btn(T('Ganzes Etikett'), 'ti-zoom-reset', function () { api.zoomFit(); }));

  // ---------- Eigenschaften ----------

  var panel = document.getElementById('dl-props');
  function fieldRow(label, input) {
    var row = el('label', 'dl-row');
    row.appendChild(el('span', 'dl-lab', label));
    row.appendChild(input);
    return row;
  }
  function inp(type, val, fn, attrs) {
    var i = el('input', type === 'checkbox' ? '' : 'form-input');
    i.type = type;
    if (type === 'checkbox') i.checked = !!val; else i.value = val == null ? '' : String(val);
    if (attrs) Object.keys(attrs).forEach(function (k) { i.setAttribute(k, attrs[k]); });
    i.addEventListener('change', function () { fn(type === 'checkbox' ? i.checked : i.value); });
    return i;
  }
  function sel(options, val, fn) {
    var s = el('select', 'form-input');
    options.forEach(function (o) { var x = el('option', null, o[1]); x.value = o[0]; s.appendChild(x); });
    s.value = val == null ? '' : String(val);
    s.addEventListener('change', function () { fn(s.value); });
    return s;
  }
  function numIn(o, key, min, max, step) {
    var i = inp('number', o[key], function (v) { var p = {}; var n = Number(v); if (!isFinite(n)) return; p[key] = clamp(n, min, max); api.update([o.id], p); }, { min: min, max: max, step: step || 'any' });
    i.dataset.key = key;
    return i;
  }
  function patch(o, p) { api.update([o.id], p); }
  function stylePatch(o, k, v) { var s = {}; s[k] = v; patch(o, { style: s }); }

  function pageProps() {
    panel.textContent = '';
    panel.appendChild(el('h3', 'dl-h', T('Etikett')));
    panel.appendChild(el('p', 'dl-hint', T('Wähle ein Objekt auf der Fläche, um es zu bearbeiten. Felder blendest du in der Liste links ein und aus.')));
  }
  var TITLES = { lfield: 'Feld', ltext: 'Freitext', lline: 'Linie', lbox: 'Kasten', lbarcode: 'Barcode', lqr: 'QR-Code', llogo: 'Logo' };
  var pdiBar = null;
  function render() {
    if (pdiBar) pdiBar.refresh();
    var ids = api.selection();
    if (ids.length !== 1) {
      if (!ids.length) { pageProps(); return; }
      panel.textContent = '';
      panel.appendChild(el('h3', 'dl-h', T('{n} Objekte gewählt').replace('{n}', ids.length)));
      return;
    }
    var o = api.get(ids[0]);
    if (!o) { pageProps(); return; }
    panel.textContent = '';
    panel.appendChild(el('h3', 'dl-h', T(TITLES[o.type] || 'Objekt') + (o.type === 'lfield' ? ': ' + o.name : '')));
    var extra = !!BACK[o.type], text = o.type === 'lfield' || o.type === 'ltext';
    if (extra) panel.appendChild(fieldRow(T('Name'), inp('text', o.name, function (v) { patch(o, { name: v.slice(0, 60) }); })));
    if (o.type === 'lfield') panel.appendChild(fieldRow(T('Sichtbar'), inp('checkbox', !o.hidden, function (v) { patch(o, { hidden: !v }); })));
    [['x', T('Links (mm)')], ['y', T('Oben (mm)')], ['w', T('Breite (mm)')], ['h', T('Höhe (mm)')]].forEach(function (p) {
      panel.appendChild(fieldRow(p[1], numIn(o, p[0], p[0] === 'w' || p[0] === 'h' ? 1 : 0, 300)));
    });
    if (o.type !== 'lqr' && o.type !== 'llogo') {
      panel.appendChild(fieldRow(T('Drehung'), sel([['0', '0°'], ['90', '90°'], ['180', '180°'], ['270', '270°']], String(o.rot || 0), function (v) { patch(o, { rot: Number(v) }); })));
    }
    if (text) {
      panel.appendChild(fieldRow(T('Schriftgröße (pt)'), inp('number', Math.round((o.style.size || 0) / PT * 10) / 10, function (v) { var n = clamp(Number(v) || 8, 4, 40); stylePatch(o, 'size', r2(n * PT)); }, { min: 4, max: 40, step: 0.5 })));
      panel.appendChild(fieldRow(T('Fett'), inp('checkbox', o.style.bold, function (v) { stylePatch(o, 'bold', v ? true : null); })));
      panel.appendChild(fieldRow(T('Festbreite'), inp('checkbox', o.mono, function (v) { patch(o, { mono: v }); })));
      panel.appendChild(fieldRow(T('Ausrichtung'), sel([['left', T('Links')], ['center', T('Zentriert')], ['right', T('Rechts')]], o.style.align || 'left', function (v) { stylePatch(o, 'align', v === 'left' ? null : v); })));
      panel.appendChild(fieldRow(T('Zeilen (1–8)'), inp('number', o.lines, function (v) { patch(o, { lines: clamp(Math.round(Number(v) || 1), 1, MAX_LINES) }); }, { min: 1, max: MAX_LINES })));
      panel.appendChild(fieldRow(T('Verkleinern bis (pt, 0 = aus)'), inp('number', o.min || 0, function (v) { var n = Number(v) || 0; patch(o, { min: n > 0 ? clamp(n, 3, 40) : 0 }); }, { min: 0, max: 40, step: 0.5, title: T('Passt der Text nicht, bricht er um, wird bis zu dieser Größe kleiner und erst dann mit „…“ gekürzt. Nummern werden nie gekürzt.') })));
      panel.appendChild(fieldRow(T('Höchstens Zeichen (0 = egal)'), inp('number', o.max, function (v) { patch(o, { max: clamp(Math.round(Number(v) || 0), 0, 200) }); }, { min: 0, max: 200 })));
      panel.appendChild(fieldRow(T('Vorsatz'), inp('text', o.prefix, function (v) { patch(o, { prefix: v.slice(0, 30) }); })));
      panel.appendChild(fieldRow(T('Linie darunter'), inp('checkbox', o.ul, function (v) { patch(o, { ul: v }); })));
      if (o.type === 'ltext' || o.fkey === 'text') {
        // Freitext: Enter bestätigt, Alt+Enter macht eine neue Zeile (höchstens 3 Umbrüche)
        var tf = G.PDHNl ? G.PDHNl.field({ value: o.text, maxBreaks: 3, maxLen: 120, label: T('Text'), onChange: function (v) { patch(o, { text: v }); } })
          : inp('text', o.text, function (v) { patch(o, { text: v.slice(0, 120) }); });
        tf.dataset.key = 'text';
        panel.appendChild(fieldRow(T('Text'), tf));
      }
    }
    if (o.type === 'lline' || o.type === 'lbox') {
      panel.appendChild(fieldRow(T('Strichstärke (mm)'), inp('number', o.style.border || 0.3, function (v) { stylePatch(o, 'border', clamp(Number(v) || 0.3, 0.1, 5)); }, { min: 0.1, max: 5, step: 0.1 })));
    }
    if (o.type === 'lbarcode') {
      var opts = [['', T('Fester Text')]];
      (B.fields || []).forEach(function (f) { if (f.key !== 'qr' && f.key !== 'logo') opts.push([f.key, f.label]); });
      panel.appendChild(fieldRow(T('Inhalt'), sel(opts, o.src, function (v) { patch(o, { src: v }); render(); })));
      if (!o.src) panel.appendChild(fieldRow(T('Text'), inp('text', o.text, function (v) { patch(o, { text: v.replace(/[^\x20-\x7e]/g, '').slice(0, 40) }); })));
      panel.appendChild(fieldRow(T('Klartext darunter'), inp('checkbox', o.hri, function (v) { patch(o, { hri: v }); })));
      panel.appendChild(el('p', 'dl-hint', T('Code 128: nur Zeichen ohne Umlaute, höchstens 40.')));
    }
  }
  function refreshValues() {
    var ids = api.selection();
    if (ids.length !== 1) return;
    var o = api.get(ids[0]);
    if (!o) return;
    panel.querySelectorAll('input[data-key]').forEach(function (i) {
      if (i === document.activeElement) return;
      i.value = String(r2(o[i.dataset.key]));
    });
  }

  // ---------- Feldliste ----------

  var listEl = document.getElementById('dl-fields');
  function fieldList() {
    listEl.textContent = '';
    api.serialize().pages[0].body.forEach(function (o) {
      if (o.type === 'lline' || o.type === 'lbox' || o.type === 'ltext' || o.type === 'lbarcode') return;
      var li = el('li', 'dl-field'), c = el('input'), lab = el('label', null, ' ' + o.name);
      c.type = 'checkbox'; c.checked = !o.hidden; c.id = 'dlf-' + o.id; lab.htmlFor = c.id;
      c.addEventListener('change', function () { api.update([o.id], { hidden: !c.checked }); });
      var b = btn(T('Wählen'), null, function () { api.select([o.id]); api.focus(o.id); });
      li.appendChild(c); li.appendChild(lab); li.appendChild(b);
      listEl.appendChild(li);
    });
    var xs = api.serialize().pages[0].body.filter(function (o) { return !!BACK[o.type]; });
    if (xs.length) {
      var h = el('li', 'dl-field dl-sub', T('Zusatzelemente'));
      listEl.appendChild(h);
      xs.forEach(function (o) {
        var li = el('li', 'dl-field');
        li.appendChild(btn((o.name || T(TITLES[o.type])), null, function () { api.select([o.id]); api.focus(o.id); }));
        listEl.appendChild(li);
      });
    }
  }

  // ---------- Druckervorschau ----------

  var prevEl = document.getElementById('dl-preview'), prevTimer = null, prevSeq = 0;
  function schedulePreview() { clearTimeout(prevTimer); prevTimer = setTimeout(loadPreview, 600); }
  function loadPreview() {
    var seq = ++prevSeq;
    fetch(B.urls.preview, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ size: size.key, w: size.w, h: size.h, elements: currentElements() }) })
      .then(function (r) { return r.json().catch(function () { return {}; }).then(function (j) { return { ok: r.ok, j: j }; }); })
      .then(function (res) {
        if (seq !== prevSeq) return;
        prevEl.textContent = '';
        if (!res.ok || !Array.isArray(res.j.profiles)) { prevEl.appendChild(el('p', 'dl-hint', (res.j && res.j.error) || T('Die Vorschau lässt sich nicht laden.'))); return; }
        res.j.profiles.forEach(function (p) {
          var d = el('details', 'dl-prof');
          var s = el('summary', null, p.label + (p.dots ? ' – ' + p.dots : ''));
          if (p.hints && p.hints.length) { var w = el('span', 'dl-warn', ' ⚠ ' + p.hints.length); s.appendChild(w); }
          d.appendChild(s);
          if (p.hints && p.hints.length) {
            var ul = el('ul', 'dl-hints');
            p.hints.forEach(function (h) { ul.appendChild(el('li', null, h)); });
            d.appendChild(ul);
          } else d.appendChild(el('p', 'dl-hint', T('Keine Auffälligkeiten.')));
          if (p.code) { var ta = el('textarea', 'form-input dl-code'); ta.readOnly = true; ta.rows = 6; ta.value = p.code; d.appendChild(ta); }
          prevEl.appendChild(d);
        });
      })
      .catch(function () { if (seq === prevSeq) { prevEl.textContent = ''; prevEl.appendChild(el('p', 'dl-hint', T('Keine Verbindung zum Server.'))); } });
  }

  // ---------- Menü- und Knopfleiste (pdh-designer-insert.js) ----------

  (function () {
    var PI = G.PDHInsert, host = document.getElementById('pdi-bar');
    if (!PI || !host) return;
    var PX = PI.T, ins = B.insert || {};
    function selObj() { var ids = api ? api.selection() : []; return ids.length === 1 ? api.get(ids[0]) : null; }
    function textObj() { var o = selObj(); return o && (o.type === 'lfield' || o.type === 'ltext') ? o : null; }
    function item(label, ic, fn) { return { label: label, icon: ic, fn: fn }; }
    // Ein Feld des Etiketts „einfügen“ heißt: es sichtbar machen und wählen (die Felder der Art sind fest).
    function showField(key) {
      var o = api.serialize().pages[0].body.filter(function (x) { return x.type === 'lfield' && x.fkey === key; })[0];
      if (!o) return null;
      var was = !o.hidden;
      if (!was) api.update([o.id], { hidden: false });
      api.select([o.id]); api.focus(o.id);
      return was;
    }
    function showItem(key, label, ic) { return item(label, ic, function () { var w = showField(key); if (w !== null) say(PX(w ? '{name} steht schon auf dem Etikett.' : '{name} ist jetzt auf dem Etikett sichtbar.').replace('{name}', label)); }); }
    function insertItems() {
      var it = [item(PX('Freitext'), 'ti-text-size', function () { addObj('ltext'); }), item(PX('Linie'), 'ti-minus', function () { addObj('lline'); }),
        item(PX('Kasten'), 'ti-square', function () { addObj('lbox'); }), item(PX('Barcode'), 'ti-barcode', function () { addObj('lbarcode'); })];
      (B.fields || []).forEach(function (f) {
        if (f.key === 'logo') it.push(showItem('logo', PX('Logo'), 'ti-photo'));
        if (f.key === 'qr') it.push(showItem('qr', PX('QR-Code'), 'ti-qrcode'));
      });
      return it;
    }
    var aligns = [['left', 'Links'], ['hcenter', 'Mitte waagrecht'], ['right', 'Rechts'], ['top', 'Oben'], ['vcenter', 'Mitte senkrecht'], ['bottom', 'Unten']];
    function previewNow() {
      loadPreview();
      prevEl.scrollIntoView({ block: 'nearest' });
      var d = prevEl.querySelector('details'); if (d) d.open = true;
    }
    pdiBar = PI.mount(host, {
      selected: textObj,
      say: function (m) { say(m); },
      menus: [
        { label: PX('Datei'), items: [item(PX('Speichern'), 'ti-device-floppy', function () { if (!saveBtn.disabled) save(); }), item(PX('Vorschau'), 'ti-eye', previewNow)] },
        { label: PX('Bearbeiten'), items: [
          item(PX('Rückgängig'), 'ti-arrow-back-up', function () { api.undo(); }), item(PX('Wiederholen'), 'ti-arrow-forward-up', function () { api.redo(); }),
          item(PX('Duplizieren'), 'ti-copy', function () { var s = selObj(); if (s && BACK[s.type]) api.duplicate(); }),
          item(PX('Löschen'), 'ti-trash', function () { var s = selObj(); if (s && BACK[s.type]) api.remove(); else say(T('Felder lassen sich ausblenden, nicht löschen.')); }),
          { sep: true }, item(PX('Nach vorn'), 'ti-stack-front', function () { api.order('front'); }), item(PX('Nach hinten'), 'ti-stack-back', function () { api.order('back'); }), { sep: true }
        ].concat(aligns.map(function (a) { return item(PX('Ausrichten') + ': ' + PX(a[1]), 'ti-layout-align-' + (a[0] === 'hcenter' ? 'center' : a[0] === 'vcenter' ? 'middle' : a[0]), function () { api.align(a[0]); }); })) },
        { label: PX('Einfügen'), items: insertItems },
        { label: PX('Ansicht'), items: [item(PX('Ganze Seite'), 'ti-zoom-reset', function () { api.zoomFit(); })] }
      ],
      vars: {
        fields: ins.fields || [],
        pick: function (f) {
          var w = showField(f.key);
          if (w === null) return '';
          return PX(w ? '{name} steht schon auf dem Etikett.' : '{name} ist jetzt auf dem Etikett sichtbar.').replace('{name}', f.label);
        }
      },
      ai: ins.ai ? { ok: !!ins.ai.ok, why: ins.ai.why, url: ins.ai.url, fields: ins.fields || [], types: ins.types || [], apply: function (items) {
        var n = 0;
        items.forEach(function (x) {
          var o = null;
          if (x.type === 'text') o = addObj('ltext', { text: x.text });
          else if (x.type === 'field') { if (showField(x.field) !== null) n++; return; }
          else if (x.type === 'line') o = addObj('lline');
          else if (x.type === 'box') o = addObj('lbox');
          else if (x.type === 'barcode') o = addObj('lbarcode', { src: x.field });
          if (o) n++;
        });
        return PX('{n} Objekte aus dem KI-Vorschlag angelegt.').replace('{n}', n);
      } } : null,
      fonts: {
        size: { min: 4, max: 40, step: 0.5, get: function (o) { return Math.round((o.style.size || 0) / PT * 10) / 10 || ''; }, set: function (n) { var o = textObj(); if (o) stylePatch(o, 'size', r2(clamp(n, 4, 40) * PT)); } },
        bold: { get: function (o) { return !!o.style.bold; }, set: function (v) { var o = textObj(); if (o) stylePatch(o, 'bold', v ? true : null); } },
        align: { get: function (o) { return o.style.align || 'left'; }, set: function (v) { var o = textObj(); if (o) stylePatch(o, 'align', v === 'left' ? null : v); } }
      },
      preview: previewNow
    });
  })();
  build(B.elements);
})(typeof window !== 'undefined' ? window : globalThis);
