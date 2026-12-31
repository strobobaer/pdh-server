// Zeichenfläche des Etiketts (Gemeinsamer Designer, Profil Etikett, Paket 3, 0.82.353).
// Die Seite /design/d/{id}/edit lädt für Etiketten den Kern (pdh-designer.js); dieses Skript
//   - übersetzt die Elemente des Etiketten-Modells (Maße in mm, Schrift in pt) in Objekte des Kerns und zurück,
//   - registriert die Objektarten des Etiketts (Feld, Freitext, Linie, Kasten, Barcode, QR, Logo),
//   - baut Werkzeugleiste, Eigenschaften, Größenwahl, Feldliste, Druckervorschau und das Speichern.
// Alle Texte kommen über T() (Datenblock dl-t der Seite, sonst pdhT). Keine Vorlagen-Syntax in dieser Datei.
(function (G) {
  'use strict';

  var PT = 25.4 / 72;                 // 1 pt in mm
  var EXTRA = { xtext: 'ltext', line: 'lline', box: 'lbox', barcode: 'lbarcode', image: 'image' };
  var BACK = { ltext: 'xtext', lline: 'line', lbox: 'box', lbarcode: 'barcode', image: 'image' };
  var TYPES = ['lfield', 'ltext', 'lline', 'lbox', 'lbarcode', 'lqr', 'llogo', 'image'];
  var ID_RE = /^[a-z0-9_-]{1,32}$/;
  var MAX_EXTRAS = 40;
  var MAX_LINES = 8;                  // labelMaxLines auf dem Server

  function mmOfPt(v) { return Math.round(v * PT * 1e5) / 1e5; }        // Schrift im Kern in mm, genau genug für 1/100 pt
  function ptOfMm(v) { return Math.round((v || 0) / PT * 100) / 100; }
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
        if (e.size > 0) o.style.size = mmOfPt(e.size);
        if (e.bold) o.style.bold = true;
        if (e.align === 'center' || e.align === 'right') o.style.align = e.align;
        o.mono = !!e.mono; o.ul = !!e.line; o.lines = e.lines || 1; o.max = e.max || 0; o.prefix = e.prefix || ''; o.text = e.text || '';
        if (e.minsize > 0) o.min = e.minsize;
        if (type === 'lfield') o.fkey = e.key;
      } else if (type === 'lline' || type === 'lbox') {
        o.style.border = e.th > 0 ? e.th : 0.3;
      } else if (type === 'lbarcode') {
        o.src = e.src || ''; o.text = e.text || ''; o.hri = !!e.hri;
      } else if (type === 'image') {
        if (e.asset) { o.asset = e.asset; o.style.bg = '#ffffff'; } // gedruckt wird das Bild auf Weiß
        o.fit = e.fit || 'contain';
      }
      return o;
    });
  }

  function toElements(body) {
    return (body || []).map(function (o) {
      var st = o.style || {};
      var e = {
        key: '', x: r2(o.x), y: r2(o.y), w: r2(o.w), h: r2(o.h), size: st.size > 0 ? ptOfMm(st.size) : 0,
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
      if (o.type === 'image') { e.size = 0; e.text = ''; if (o.asset) e.asset = o.asset; if (o.fit === 'cover' || o.fit === 'fill') e.fit = o.fit; }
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
    if (fitJoins(c)) return 278;
    if ('…—жшщюфмыњљџЖШЩЮФМЫЊЉЏ'.indexOf(c) >= 0) return 1000;
    return 750;
  }
  // Zeichen, die zum sichtbaren Zeichen davor gehören (Akzent, Verbinder, Hautton, Flaggenkennung).
  function fitJoins(c) {
    var n = c.codePointAt(0);
    return /\p{M}/u.test(c) || n === 0x200D || (n >= 0x1F3FB && n <= 0x1F3FF) || (n >= 0xE0020 && n <= 0xE007F);
  }
  // Sichtbare Zeichen, je als Liste ihrer Codepunkte; hinter einem Verbinder gehört nur ein Bildzeichen dazu.
  function fitGlyphs(t) {
    var r = Array.from(t), out = [], i = 0, j;
    function flag(k) { var n = k < r.length ? r[k].codePointAt(0) : 0; return n >= 0x1F1E6 && n <= 0x1F1FF; }
    while (i < r.length) {
      j = i + 1;
      if (flag(i) && flag(j)) j++;
      while (j < r.length && (fitJoins(r[j]) || (r[j - 1] === '\u200D' && r[j].codePointAt(0) >= 0x2600))) j++;
      out.push(r.slice(i, j)); i = j;
    }
    return out;
  }
  var FIT_NUMBERS = ['pn', 'num', 'no', 'ean', 'mpn', 'ip'], FIT_QTY = ['min', 'qty', 'lead'];
  function fitMode(key) { return FIT_NUMBERS.indexOf(key) >= 0 ? 'number' : FIT_QTY.indexOf(key) >= 0 ? 'qty' : key === 'path' || key === 'infra' ? 'path' : 'words'; }
  function isDigit(c) { return /\p{Nd}/u.test(c || ''); }
  // Eine feste Zeile, einmal zerlegt und vermessen (wie fitSeg): g sichtbare Zeichen, c Grundzeichen, w Breite bis vor Zeichen i,
  // inn = Inneres einer Zahl, end = Wortende, code = Wort mit Ziffern.
  function FitSeg(t, mode, bold, mono) {
    var g = fitGlyphs(t), n = g.length, i, j, k, digits;
    this.g = g; this.c = []; this.w = [0]; this.inn = []; this.end = []; this.code = [];
    for (i = 0; i < n; i++) {
      this.c.push(g[i][0]); this.inn.push(false);
      this.w.push(this.w[i] + g[i].reduce(function (s, c) { return s + fitCharW(c, bold, mono); }, 0));
    }
    this.inn.push(false);
    for (i = 0; i < n; i = Math.max(j, i + 1)) {
      for (j = i, digits = false; j < n && this.c[j] !== ' '; j++) digits = digits || this.digit(j);
      for (k = i; k < j; k++) { this.end[k] = j; this.code[k] = digits; }
    }
    for (i = 0; i < n; i++) {
      if (!this.digit(i)) continue;
      j = this.numberEnd(i, mode);
      this.inn[i] = this.signed(i, mode);
      for (k = i + 1; k < j; k++) this.inn[k] = true;
      i = j - 1;
    }
  }
  FitSeg.prototype = {
    digit: function (i) { return i >= 0 && i < this.c.length && isDigit(this.c[i]); },
    sign: function (i) { return i < this.c.length && '+-−–±'.indexOf(this.c[i]) >= 0 && this.digit(i + 1); },
    signed: function (i, mode) {
      if (mode === 'number' || i === 0 || !this.sign(i - 1)) return false;
      return i === 1 || ' \u00A0\u202F(:=<>'.indexOf(this.c[i - 2]) >= 0;
    },
    numberEnd: function (i, mode) {
      for (var run = i; ; i++) {
        while (this.digit(i)) i++;
        if (mode === 'number' || !this.digit(i + 1)) return i;
        var c = this.c[i];
        if (!(c === '.' || c === ',' || (c === '/' && mode !== 'path') || (mode === 'qty' && (c === ' ' || c === '\u00A0' || c === '\u202F') &&
          i - run <= 3 && this.digit(i + 2) && this.digit(i + 3) && !this.digit(i + 4)))) return i;
        run = i + 1;
      }
    },
    str: function (a, b) { return this.g.slice(a, b).map(function (x) { return x.join(''); }).join(''); },
    breakBefore: function (i, mode) {
      var p = this.c[i - 1];
      if (this.inn[i] || this.c[i] === ' ') return false;
      if (p === ' ') return true;
      if (mode !== 'number' && this.sign(i)) return false;
      if ((mode === 'words' || mode === 'qty') && (p === '-' || p === '/')) return i >= 3 && this.c[i - 2] !== ' ' && !(this.digit(i - 2) && this.digit(i));
      if (mode === 'number') return p === '-' || p === '/' || p === '.' || p === '_';
      return p === '-' || p === '/';
    },
    // Hängt Druckzeilen ab Zeichen i an out an, höchstens bis limit; Antwort -1 = alles untergebracht, sonst das erste fehlende Zeichen.
    wrap: function (out, i, units, hyphen, mode, level, limit) {
      var n = this.c.length, j, cut, hy, to, dash, e, most;
      units += EPS;
      while (out.length < limit) {
        j = i; cut = 0; hy = i;
        while (j < n && (this.c[j] === ' ' || this.w[j + 1] - this.w[i] <= units)) {
          j++;
          if (this.w[j] - this.w[i] + hyphen <= units) hy = j;
          if (j < n && this.breakBefore(j, mode)) cut = j;
        }
        if (j === n) { out.push({ s: this, a: i, b: n, hyphen: false }); return -1; }
        to = cut; dash = false;
        if (cut <= i) {
          if (level === SOFT) return i;
          if (level === SPLIT) to = j;
          else if (mode === 'number' || mode === 'path' || this.code[j]) { for (to = j; to > i && (this.inn[to] || (mode !== 'number' && this.sign(to)));) to--; }
          else {
            most = Math.min(hy, this.end[j] - 1);
            e = this.end[j] - 3;
            if (hy > e && e > i) hy = e;
            to = hy;
            if (hy > i) { to = syllable(this.c, i, hy, most); dash = true; }
          }
        }
        if (to <= i) return i;
        out.push({ s: this, a: i, b: to, hyphen: dash });
        for (i = to; i < n && this.c[i] === ' ';) i++;
      }
      return i;
    }
  };
  var SOFT = 0, HARD = 1, SPLIT = 2, EPS = 1e-6;
  function lineText(l) { return rtrim(l.s.str(l.a, l.b)) + (l.hyphen ? '-' : ''); }
  function rtrim(s) { return s.replace(/ +$/, ''); }
  var VOWELS = 'aeiouyäöüáéíóúàèâêîôûăAEIOUYÄÖÜаеиоуАЕИОУıİ';
  function isLetter(c) { return /\p{L}/u.test(c || ''); }
  // Trennstelle langer Wörter bis zu fünf Zeichen nach vorn: neue Zeile mit Mitlaut vor Selbstlaut (wie labelSyllable).
  // „sch“, „ch“ und „ck“ bleiben zusammen, groß wie klein (wie labelGroupAt und labelKeepGroup); most: bis dahin passt die Zeile.
  function groupAt(r, i) {
    var groups = ['sch', 'ch', 'ck'];
    for (var k = 0; k < groups.length; k++) {
      var g = groups[k];
      for (var d = 1; d < g.length; d++) {
        var a = i - d;
        if (a >= 0 && a + g.length <= r.length && r.slice(a, a + g.length).join('').toLowerCase() === g) return [a, a + g.length];
      }
    }
    return null;
  }
  function keepGroup(r, from, at, most) {
    var g = groupAt(r, at);
    if (g && g[0] > from) return g[0];
    return g && g[1] <= most ? g[1] : at;
  }
  function syllable(r, from, at, most) {
    for (var i = at; i > at - 6 && i - from >= 3 && i + 1 < r.length; i--) {
      var c = r[i].toLowerCase(), n = r[i + 1].toLowerCase(), p = r[i - 1].toLowerCase();
      if (groupAt(r, i) || VOWELS.indexOf(r[i]) >= 0 || !isLetter(r[i]) || !isLetter(r[i - 1])) continue;
      if (VOWELS.indexOf(r[i + 1]) >= 0) {
        if (c === 'h' && (p === 'p' || p === 't')) continue;
        if ('mnlrw'.indexOf(c) >= 0 && r.slice(i - 3, i).join('').toLowerCase() === 'sch') {
          if (i - from >= 6) return i - 3;
          if (i - from === 3) continue; // „Sch-“ allein in einer Zeile
        }
        return i;
      }
      if (((c === 'c' && n === 'h') || (c === 's' && n === 'c')) && i + 2 < r.length && p !== 's') return i;
    }
    return keepGroup(r, from, at, most);
  }
  // o: { key, w, h (mm), size, min (pt), lines, line (Linie darunter), bold, mono } → { size, lines, cut }; rechnet wie labelElement.fit
  function fitText(o, t) {
    var LH = 1.05, STEP = 0.25, mode = fitMode(o.key), parts = String(t).split('\n');
    var segs = parts.map(function (p) { return new FitSeg(p, mode, o.bold, o.mono); });
    var maxLines = parts.length > 1 ? Math.max(o.lines || 1, Math.min(parts.length, 4)) : (o.lines || 1);
    var h = o.h + 0.05, low = Math.max(1, Math.min(o.min, o.size)), floor = Math.min(low, 3);
    var hyphen = fitCharW('-', o.bold, o.mono), dots = fitCharW('…', o.bold, o.mono), space = fitCharW(' ', o.bold, o.mono);
    if (o.line) h -= 0.5;
    function rows(s) { return Math.min(maxLines, Math.trunc(Math.max(0, h / (s * PT * LH) + EPS))); }
    function units(s) { return (o.w - 0.1) / (s * PT) * 1000; }
    function wrap(list, from, s, level, n) {
      var out = [], ok = true, k;
      for (k = 0; k < list.length && ok; k++) { ok = list[k].wrap(out, from, units(s), hyphen, mode, level, n) < 0; from = 0; }
      return { l: out, ok: ok };
    }
    function done(s, l, cut) { return { size: s, lines: l.map(lineText), cut: cut }; }
    var levels = mode === 'number' ? [SOFT, HARD, SPLIT] : [SOFT, HARD], hard = levels[levels.length - 1], i, k, size, x;
    for (k = 0; k < levels.length; k++) {
      for (i = 0; ; i++) {
        size = Math.max(low, o.size - i * STEP);
        x = wrap(segs, 0, size, levels[k], rows(size));
        if (x.ok) return done(size, x.l, false);
        if (size <= low) break;
      }
    }
    if (mode === 'number') {
      for (size = low; size > floor;) {
        size = Math.max(floor, size - STEP);
        x = wrap(segs, 0, size, hard, rows(size));
        if (x.ok) return done(size, x.l, false);
      }
      low = floor;
    }
    var flat = false;
    if (rows(low) < 1) { low = Math.max(floor, h / (PT * LH)); flat = rows(low) < 1; }
    var n = Math.max(1, rows(low));
    x = wrap(segs, 0, low, hard, n);
    if (x.ok) return done(low, x.l, flat);
    var room = units(low) + EPS;
    function none() { return { size: Math.max(floor, Math.min(low, (o.w - 0.1) * 1000 / (dots * PT))), lines: ['…'], cut: true }; }
    function cutEnd(list, from) {
      var l = wrap(list, from, low, HARD, n).l, last = l[l.length - 1], s, end = '…', w, f;
      if (!last) return { f: none(), last: null };
      for (s = last.s; last.b > last.a; last.b--) {
        if (s.inn[last.b] || ' -–'.indexOf(s.c[last.b - 1]) >= 0) continue;
        w = dots; end = '…';
        if (s.digit(last.b - 1)) { w += space; end = ' …'; }
        if (s.w[last.b] - s.w[last.a] + w <= room) break;
      }
      if (last.b === last.a) { end = '…'; if (l.length === 1) return { f: none(), last: last }; }
      f = done(low, l.slice(0, -1), true);
      f.lines.push(s.str(last.a, last.b) + end);
      return { f: f, last: last };
    }
    if (mode === 'path') {
      var l = [], first, start = '…', w, f;
      segs.forEach(function (s) {
        for (var i = 0; i >= 0;) {
          i = s.wrap(l, i, units(low), hyphen, mode, HARD, Infinity);
          if (i >= 0) { l.length = 0; for (i++; s.inn[i];) i++; }
        }
      });
      l = l.slice(Math.max(0, l.length - n)); first = l[0];
      for (; first.a < first.b; first.a++) {
        if (first.s.inn[first.a] || first.s.c[first.a] === ' ' || (first.s.sign(first.a) && !first.s.inn[first.a + 1])) continue;
        w = dots; start = '…';
        if (first.s.digit(first.a) || first.s.inn[first.a + 1]) { w += space; start = '… '; }
        if (first.s.w[first.b] - first.s.w[first.a] + w <= room) break;
      }
      if (first.a === first.b) { start = '…'; if (l.length === 1) return none(); }
      f = done(low, l, true);
      f.lines[0] = start + f.lines[0];
      return f;
    }
    if (mode === 'qty') {
      for (k = 0; k < segs.length; k++) {
        var q = segs[k], p = 0, e, c;
        while (p < q.c.length && !q.digit(p)) p++;
        if (p === q.c.length) continue;
        e = q.numberEnd(p, mode);
        if (q.inn[p]) p--;
        var whole = function (last) { return !!last && (segs.indexOf(last.s) > k || (last.s === q && last.b >= e)); };
        c = cutEnd(segs, 0);
        if (whole(c.last)) return c.f;
        x = wrap(segs.slice(k), p, low, HARD, n);
        if (x.ok) return done(low, x.l, true);
        c = cutEnd(segs.slice(k), p);
        if (whole(c.last)) return c.f;
        for (size = low; ; size = Math.max(floor, size - STEP)) {
          if (q.w[e] - q.w[p] <= units(size) + EPS) return done(size, [{ s: q, a: p, b: e, hyphen: false }], true);
          if (size <= floor) return none();
        }
      }
    }
    return cutEnd(segs, 0).f;
  }
  // Auf höchstens n Zeichen samt „…“ kürzen, nie in einer Zahl (wie labelClip).
  function clipText(t, key, n) {
    var s = new FitSeg(t, fitMode(key), false, false);
    if (s.c.length <= n) return t;
    for (var k = n - 1; k > 0; k--) {
      if (s.inn[k]) continue;
      if (!s.digit(k - 1)) return s.str(0, k) + '…';
      if (k + 2 <= n) return s.str(0, k) + ' …';
    }
    return '…';
  }

  // Größte Schrift in pt: auf ganzen Blättern (ab A5) mehr als auf Etiketten (wie labelMaxPt auf dem Server).
  function maxPt(s) { return Math.min(s.w, s.h) >= 148 ? 72 : 40; }
  // Das eingepasste Bild, zu dem Element e gehört: es selbst oder das, auf dem seine Mitte liegt (wie imageUnder auf dem Server).
  function imageUnder(els, e) {
    if (e.key === 'image') return e.fit === 'cover' || e.fit === 'fill' ? null : e;
    var x = e.x + e.w / 2, y = e.y + e.h / 2;
    return els.filter(function (m) { return m.key === 'image' && m.visible !== false && m.fit !== 'cover' && m.fit !== 'fill' && x >= m.x && x <= m.x + m.w && y >= m.y && y <= m.y + m.h; })[0] || null;
  }
  // Wo ein Bild mit dem Seitenverhältnis ratio (Breite durch Höhe, 0 = noch keines) in seiner Fläche wirklich liegt.
  function shownRect(b, ratio, fit) {
    var w = b.w, h = b.h;
    if (ratio > 0 && fit !== 'fill') {
      if ((fit === 'cover') === (b.w / b.h < ratio)) w = h * ratio; else h = w / ratio;
    }
    return { x: b.x + (b.w - w) / 2, y: b.y + (b.h - h) / 2, w: w, h: h };
  }
  // QR-Code und Kasten bleiben an derselben Stelle des sichtbaren Bilds: neue Lagen von from nach to (area = Bildfläche).
  // Die Größe hängt nur an der kürzeren Seite des sichtbaren Bilds, nicht am Weg dorthin: Kommt das alte Bild wieder, kommt auch die alte
  // Größe wieder. Größer als auf der leeren Fläche werden sie nie, und beschneidet „Füllen“ ihre Stelle, rücken sie an deren Rand – ein
  // QR-Code verschwindet nie vom Blatt. memo merkt sich dafür je Objekt jede Lage (seen) samt ihrer
  // Ausgangslage (rec). Gesucht wird die Lage, in der es gerade liegt: So passt die Ausgangslage auch nach „Rückgängig“ und „Wiederholen“.
  // tagFrom/tagTo nennen das Bild samt Anpassung davor und danach; damit findet smallNow den Hinweis nach „Rückgängig“ wieder.
  function followImage(body, from, to, area, memo, tagFrom, tagTo) {
    memo = memo || {};
    function short(r) { return Math.min(r.w, r.h); }
    function same(a, b) { return ['x', 'y', 'w', 'h'].every(function (d) { return Math.abs(a[d] - b[d]) <= 0.02; }); }
    Object.keys(memo).forEach(function (id) { memo[id].small = null; });
    return body.filter(function (o) {
      var k = memo[o.id] || { seen: [] }, m = k.seen[k.seen.length - 1];
      var hit = k.seen.filter(function (e) { return same(e.at, o) && same(e.on, from); }).pop();
      if (hit) { k.rec = hit.rec; return true; }
      var x = o.x + o.w / 2, y = o.y + o.h / 2;
      if (!(o.type === 'lqr' || o.type === 'lbox') || x < from.x || x > from.x + from.w || y < from.y || y > from.y + from.h) return false;
      memo[o.id] = k;
      k.rec = { cx: (x - from.x) / from.w, cy: (y - from.y) / from.h, w: o.w, h: o.h, side: short(from),
        most: m && Math.abs(m.at.w - o.w) > 0.02 ? Math.max(m.rec.most, o.w) : o.w * Math.max(1, short(area) / short(from)) }; // von Hand geändert: nicht hochrechnen
      k.seen.push({ rec: k.rec, on: from, at: { x: o.x, y: o.y, w: o.w, h: o.h }, tag: tagFrom });
      return true;
    }).map(function (o) {
      var k = memo[o.id], r = k.rec, full = r.most / r.w;
      var s = Math.min(short(to) / r.side, full, area.w / r.w, area.h / r.h), w = r.w * s, h = r.h * s;
      var x = clamp(to.x + r.cx * to.w - w / 2, area.x, area.x + area.w - w), y = clamp(to.y + r.cy * to.h - h / 2, area.y, area.y + area.h - h);
      k.at = { id: o.id, x: r2(x), y: r2(y), w: r2(w), h: r2(h) };
      k.small = o.type === 'lqr' && !o.hidden && s < 0.6 * full ? { mm: Math.round(Math.min(w, h)), full: Math.round(Math.min(r.w, r.h) * full) } : null;
      k.seen.push({ rec: r, on: to, at: k.at, tag: tagTo, small: k.small });
      return o;
    }).filter(function (o) { return !same(memo[o.id].at, o); }).map(function (o) { return copy(memo[o.id].at); });
  }
  // Der QR-Code, der auf diesem Bild viel kleiner ist als auf der leeren Fläche: { mm, full }, sonst null.
  function smallQR(memo) { return Object.keys(memo).map(function (id) { return memo[id].small; }).filter(Boolean)[0] || null; }
  // Dasselbe für den heutigen Stand der Fläche, ohne dass sich etwas geändert hat (nach „Rückgängig“ und „Wiederholen“).
  function smallNow(body, memo, tag) {
    var out = null;
    body.forEach(function (o) {
      var k = !o.hidden && memo[o.id];
      var hit = k && k.seen.filter(function (e) { return e.tag === tag && ['x', 'y', 'w', 'h'].every(function (d) { return Math.abs(e.at[d] - o[d]) <= 0.02; }); }).pop();
      out = out || hit && hit.small || null;
    });
    return out;
  }
  // Änderungen an einem Bild (Bild, Anpassung) der Reihe nach, obwohl die Maße erst laden: Kommt währenddessen eine neue dazu, gelten beide
  // zusammen, die spätere vor der früheren, und nur die jüngste Anfrage wird angewendet. get liefert das Objekt, ratio(asset, cb) das
  // Seitenverhältnis, apply(cur, p, before, after) ändert.
  function imageChanges(get, ratio, apply) {
    var open = {};
    return function change(id, p) {
      var o = get(id), job = { p: Object.assign({}, open[id] && open[id].p, p) };
      if (!o) { delete open[id]; return; }
      open[id] = job;
      var asset = o.asset || '';
      ratio(asset, function (before) {
        ratio(own(job.p, 'asset') ? job.p.asset : asset, function (after) {
          if (open[id] !== job) return;
          var cur = get(id);
          if (cur && (cur.asset || '') !== asset) { change(id, {}); return; } // inzwischen z. B. rückgängig gemacht: neu messen
          delete open[id];
          if (cur) apply(cur, job.p, before, after);
        });
      });
    };
  }
  // Größe wechseln: Elemente maßstäblich umrechnen (wie scaleLayout auf dem Server).
  function scaleElements(els, from, to) {
    var sx = to.w / from.w, sy = to.h / from.h, k = Math.min(sx, sy);
    return els.map(function (e) {
      var n = copy(e), cx, cy, m = imageUnder(els, e);
      n.x = r2(e.x * sx); n.w = r2(e.w * sx); n.y = r2(e.y * sy); n.h = r2(e.h * sy);
      if (m) { // auf einem eingepassten Bild: mit dem Bild
        n.w = r2(e.w * k); n.h = r2(e.h * k);
        n.x = r2((m.x + m.w / 2) * sx + (e.x - m.x - m.w / 2) * k); n.y = r2((m.y + m.h / 2) * sy + (e.y - m.y - m.h / 2) * k);
      } else if (e.rot === 90 || e.rot === 270) {
        cx = n.x + n.w / 2; cy = n.y + n.h / 2;
        n.w = r2(e.w * sy); n.h = r2(e.h * sx); n.x = r2(cx - n.w / 2); n.y = r2(cy - n.h / 2);
      }
      if (e.size > 0) n.size = clamp(Math.round(e.size * k * 10) / 10, 4, maxPt(to));
      if (e.minsize > 0) n.size = Math.max(n.size, n.minsize = Math.min(e.minsize, e.size)); // wie scaleLayout
      if (e.th > 0) n.th = Math.round(e.th * k * 10) / 10;
      return n;
    });
  }

  var pure = { code128: code128, PATTERNS: PATTERNS, toKern: toKern, toElements: toElements, scaleElements: scaleElements, shownRect: shownRect, followImage: followImage, smallQR: smallQR, smallNow: smallNow, imageChanges: imageChanges, fitText: fitText, clipText: clipText, maxPt: maxPt, PT: PT, TYPES: TYPES };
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
    if (o.max > 0 && o.min > 0) v = clipText(v, o.type === 'ltext' ? 'xtext' : o.fkey, o.max);
    else if (o.max > 0 && Array.from(v).length > o.max) v = Array.from(v).slice(0, o.max - 1).join('') + '…';
    return (o.prefix || '') + v;
  }
  // Zeilen, die der Text belegen darf: die eingestellten, mindestens aber die festen Umbrüche (wie der Server: lineCount, höchstens 4).
  function effLines(o, txt) {
    var n = String(txt == null ? '' : txt).split('\n').length;
    return n > 1 ? Math.max(o.lines || 1, Math.min(n, 4)) : (o.lines || 1);
  }
  // Feld mit „kleinster Schrift“: genau die Zeilen und die Größe, mit denen auch gedruckt wird.
  function paintFit(e, o, ctx, txt) {
    var st = o.style || {}, f = fitText({ key: o.type === 'ltext' ? 'xtext' : o.fkey, w: o.w, h: o.h, size: ptOfMm(st.size),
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
    defaults: function () { return { x: 2, y: 2, w: 20, h: 4, style: { size: mmOfPt(8) } }; },
    draw: function (e, o, ctx) { paintText(e, o, ctx, sampleOf(o)); }
  });
  K.register('ltext', {
    label: 'Freitext', ownKeys: OWN, sanitize: sanitizeL,
    defaults: function () { return { x: 2, y: 2, w: 24, h: 4, text: T('Text'), style: { size: mmOfPt(8) } }; },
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
  function say(msg, bad) { statusEl.textContent = statusEl.title = msg || ''; statusEl.scrollTop = 0; statusEl.className = 'dl-status' + (bad ? ' dl-bad' : ''); }
  function setDirty(v) { dirty = v; saveBtn.disabled = saving || !v; if (v) say(T('Nicht gespeichert')); }

  function build(els) {
    if (api) api.destroy();
    var kdoc = { schema: 1, page: { w: size.w, h: size.h, unit: 'mm' }, pages: [{ id: 'p1', bg: '#ffffff', body: toKern(els, B.fields) }] };
    api = K.create(canvas, { doc: kdoc, page: { w: size.w, h: size.h, unit: 'mm' }, types: TYPES, rotate: 'quarter', snap: true, step: 0.1,
      assetURL: function (id) { return '/design/assets/' + encodeURIComponent(id); } });
    api.on('select', function () { render(); });
    api.on('change', function (e) {
      if (e && (e.kind === 'commit' || e.kind === 'restore')) { setDirty(true); refreshValues(); fieldList(); schedulePreview(); if (e.kind === 'restore') { render(); saySmall(smallRestored()); } }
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
    [wIn, hIn].forEach(function (i) { i.dispatchEvent(new Event('input', { bubbles: true })); }); // Hinweis einer verworfenen Zahl weg
    build(els); setDirty(true);
  }
  sizeSel.addEventListener('change', function () {
    var f = B.sizes.filter(function (s) { return s.key === sizeSel.value; })[0];
    if (f) changeSize({ key: f.key, w: f.w, h: f.h });
    else { sizeSel.value = ''; }
  });
  // Was nicht gilt, meldet pdh-designer.js am Feld (watchNumbers) und hält das Ereignis an; das Etikett behält seine Größe
  var lim = B.limits || { minW: 20, maxW: 297, minH: 10, maxH: 420 };
  [[wIn, lim.minW, lim.maxW], [hIn, lim.minH, lim.maxH]].forEach(function (x) { x[0].min = x[1]; x[0].max = x[2]; x[0].required = true; });
  function sizeOK(i) { var v = i.validity || {}; return !(v.badInput || v.valueMissing || v.rangeUnderflow || v.rangeOverflow); }
  function customSize() {
    if (!sizeOK(wIn) || !sizeOK(hIn)) return; // das andere Feld wartet noch auf eine gültige Zahl
    sizeSel.value = ''; changeSize({ key: '', w: r2(Number(wIn.value)), h: r2(Number(hIn.value)) });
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
  // Eigenes Bild: vorhandenes aussuchen oder hochladen (wie bei den Folien, design_images.go)
  var fileIn = el('input'), fileCb = null;
  fileIn.type = 'file'; fileIn.accept = 'image/png,image/jpeg,image/webp,image/gif'; fileIn.hidden = true;
  fileIn.addEventListener('change', function () { var f = fileIn.files && fileIn.files[0]; fileIn.value = ''; if (f && fileCb) upload(f, fileCb); });
  tools.appendChild(fileIn);
  function upload(file, cb) {
    var fd = new FormData();
    fd.append('file', file);
    say(T('Bild wird hochgeladen …'));
    fetch(B.urls.assets, { method: 'POST', credentials: 'same-origin', body: fd })
      .then(function (r) { return r.text().then(function (t) { var j = {}; try { j = JSON.parse(t); } catch (e) { j.error = t.trim(); } return { ok: r.ok, j: j }; }); })
      .then(function (res) { if (res.ok && res.j.id) { say(''); cb(res.j.id); } else say(res.j.error || T('Das Bild lässt sich nicht hochladen.'), true); })
      .catch(function () { say(T('Keine Verbindung zum Server.'), true); });
  }
  function chooseImage(cb) {
    var ins = B.insert || {};
    function pick() { fileCb = cb; fileIn.click(); }
    if (!G.PDHImage || !ins.imagesUrl || !ins.imageUseUrl) { pick(); return; }
    G.PDHImage.open({ listUrl: ins.imagesUrl, useUrl: ins.imageUseUrl, onPick: cb, onUpload: pick, onError: function (m) { say(m, true); } });
  }
  // Seitenverhältnis eines Bilds; 0, wenn es keines gibt oder es sich nicht laden lässt.
  function ratioOf(id, cb) {
    if (!id) { cb(0); return; }
    var im = new Image();
    im.onload = function () { cb(im.naturalHeight ? im.naturalWidth / im.naturalHeight : 0); };
    im.onerror = function () { cb(0); };
    im.src = '/design/assets/' + encodeURIComponent(id);
  }
  // Bild oder Anpassung wechseln oder das Bild entfernen: QR-Code und Kasten wandern mit dem sichtbaren Bild, alles in einem Schritt.
  var follow = {}; // Ausgangslagen je Bild (followImage)
  function imageTag(asset, fit) { return (asset || '') + '|' + (fit || 'contain'); }
  function smallRestored() {
    var body = api.serialize().pages[0].body;
    return body.filter(function (o) { return o.type === 'image' && follow[o.id]; }).map(function (o) { return smallNow(body, follow[o.id], imageTag(o.asset, o.fit)); }).filter(Boolean)[0];
  }
  function saySmall(small) {
    if (small) say(T('Auf diesem Bild ist der QR-Code nur noch {n} mm groß statt {m} mm. Ein Bild in der Form der Bildfläche oder „Füllen“ gibt ihm mehr Platz.').replace('{n}', small.mm).replace('{m}', small.full), true);
  }
  var imageChange = imageChanges(function (id) { return api.get(id); }, ratioOf, function (cur, p, before, after) {
    var memo = follow[cur.id] = follow[cur.id] || {};
    var moves = followImage(api.serialize().pages[0].body, shownRect(cur, before, cur.fit), shownRect(cur, after, p.fit || cur.fit), cur, memo,
      imageTag(cur.asset, cur.fit), imageTag(own(p, 'asset') ? p.asset : cur.asset, p.fit || cur.fit));
    api.updateEach([[cur.id, p]].concat(moves.map(function (m) { return [m.id, { x: m.x, y: m.y, w: m.w, h: m.h }]; })), own(p, 'asset') ? 'Bild' : 'Anpassung');
    render();
    saySmall(after > 0 && smallQR(memo));
  });
  function changeImage(o, p) { imageChange(o.id, p); }
  function setImage(o) { chooseImage(function (id) { changeImage(o, { asset: id, style: { bg: '#ffffff' } }); }); }
  // Gibt es schon eine leere Bildfläche (Aushang), kommt das Bild dorthin.
  function addImage() {
    var free = api.serialize().pages[0].body.filter(function (o) { return o.type === 'image' && !o.asset; })[0];
    if (free) { api.select([free.id]); setImage(free); return; }
    chooseImage(function (id) { addObj('image', { asset: id, fit: 'contain', x: 2, y: 2, w: r2(size.w * 0.4), h: r2(size.h * 0.4), style: { bg: '#ffffff' } }); });
  }
  if (B.images) tools.appendChild(btn(T('Bild'), 'ti-photo', addImage, T('Bild auswählen')));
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
    i.dataset.key = key; i.required = true; // leer wäre 0
    return i;
  }
  function patch(o, p) { api.update([o.id], p); }
  function stylePatch(o, k, v) { var s = {}; s[k] = v; patch(o, { style: s }); }

  function pageProps() {
    panel.textContent = '';
    panel.appendChild(el('h3', 'dl-h', T('Etikett')));
    panel.appendChild(el('p', 'dl-hint', T('Wähle ein Objekt auf der Fläche, um es zu bearbeiten. Felder blendest du in der Liste links ein und aus.')));
  }
  var TITLES = { lfield: 'Feld', ltext: 'Freitext', lline: 'Linie', lbox: 'Kasten', lbarcode: 'Barcode', lqr: 'QR-Code', llogo: 'Logo', image: 'Bild' };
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
    if (o.type === 'image') {
      panel.appendChild(btn(T('Bild auswählen'), 'ti-photo', function () { setImage(o); }));
      if (o.asset) panel.appendChild(btn(T('Bild entfernen'), 'ti-photo-off', function () { changeImage(o, { asset: null, style: { bg: null } }); }));
      panel.appendChild(fieldRow(T('Anpassung'), sel([['contain', T('Einpassen (ganz sichtbar)')], ['cover', T('Füllen')], ['fill', T('Strecken')]], o.fit || 'contain', function (v) { changeImage(o, { fit: v }); })));
      panel.appendChild(el('p', 'dl-hint', T('Das Bild drucken dieses Gerät, Netzwerkdrucker und die PDF-Datei, Zebra und DYMO nicht.')));
    }
    [['x', T('Links (mm)')], ['y', T('Oben (mm)')], ['w', T('Breite (mm)')], ['h', T('Höhe (mm)')]].forEach(function (p) {
      panel.appendChild(fieldRow(p[1], numIn(o, p[0], p[0] === 'w' || p[0] === 'h' ? 1 : 0, 420)));
    });
    if (o.type !== 'lqr' && o.type !== 'llogo') {
      panel.appendChild(fieldRow(T('Drehung'), sel([['0', '0°'], ['90', '90°'], ['180', '180°'], ['270', '270°']], String(o.rot || 0), function (v) { patch(o, { rot: Number(v) }); })));
    }
    if (text) {
      panel.appendChild(fieldRow(T('Schriftgröße (pt)'), inp('number', ptOfMm(o.style.size), function (v) { var n = clamp(Number(v) || 8, 4, maxPt(size)); stylePatch(o, 'size', mmOfPt(n)); }, { min: 4, max: maxPt(size), step: 0.5 })));
      panel.appendChild(fieldRow(T('Fett'), inp('checkbox', o.style.bold, function (v) { stylePatch(o, 'bold', v ? true : null); })));
      panel.appendChild(fieldRow(T('Festbreite'), inp('checkbox', o.mono, function (v) { patch(o, { mono: v }); })));
      panel.appendChild(fieldRow(T('Ausrichtung'), sel([['left', T('Links')], ['center', T('Zentriert')], ['right', T('Rechts')]], o.style.align || 'left', function (v) { stylePatch(o, 'align', v === 'left' ? null : v); })));
      panel.appendChild(fieldRow(T('Zeilen (1–8)'), inp('number', o.lines, function (v) { patch(o, { lines: clamp(Math.round(Number(v) || 1), 1, MAX_LINES) }); }, { min: 1, max: MAX_LINES })));
      panel.appendChild(fieldRow(T('Verkleinern bis (pt, 0 = aus)'), inp('number', o.min || 0, function (v) { var n = Number(v) || 0; patch(o, { min: n > 0 ? clamp(n, 3, 40) : 0 }); }, { min: 0, max: 40, step: 0.5, title: T('Passt der Text nicht, bricht er um, wird bis zu dieser Größe kleiner und erst dann mit „…“ gekürzt, nie mitten in einer Zahl.') })));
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
      if (o.type === 'lline' || o.type === 'lbox' || o.type === 'ltext' || o.type === 'lbarcode' || o.type === 'image') return;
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
    fetch(B.urls.preview, { method: 'POST', credentials: 'same-origin', headers: K.lookHeaders(),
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
      if (B.images) it.push(item(PX('Bild'), 'ti-photo', addImage));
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
        size: { min: 4, max: 72, step: 0.5, get: function (o) { return ptOfMm(o.style.size) || ''; }, set: function (n) { var o = textObj(); if (o) stylePatch(o, 'size', mmOfPt(clamp(n, 4, maxPt(size)))); } },
        bold: { get: function (o) { return !!o.style.bold; }, set: function (v) { var o = textObj(); if (o) stylePatch(o, 'bold', v ? true : null); } },
        align: { get: function (o) { return o.style.align || 'left'; }, set: function (v) { var o = textObj(); if (o) stylePatch(o, 'align', v === 'left' ? null : v); } }
      },
      preview: previewNow
    });
  })();
  build(B.elements);
})(typeof window !== 'undefined' ? window : globalThis);
