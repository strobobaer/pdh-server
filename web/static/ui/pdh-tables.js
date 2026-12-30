// Tabellen teilen sich, wenn sie nicht in ihre Breite passen (neuer Rahmen; Aussehen in pdh-tables.css).
// Passt eine Tabelle, bleibt sie, wie sie ist. Passt sie nicht (halbes Fenster, große Schrift, Handy), steht je Eintrag oben
// der Titel über die volle Breite, darunter die übrigen Felder mit ihrem Spaltennamen in Spalten, die umbrechen.
// Gemessen wird immer die ungeteilte Tabelle gegen den Platz, den sie wirklich hat – nie gegen die Breite des Geräts.
// Es bleiben dieselben Zeilen und Zellen (nur Klassen und data-sp-*): Klicks, Auswahl, Sortieren und htmx laufen weiter.
// Nicht geteilt werden Raster (OFF), Tabellen mit verbundenen Zeilen und breite Tabellen ohne Kopfzeile (bis drei Spalten: die
// Zellen stehen dann untereinander). Ausnehmen: data-split="off";
// Titelspalte festlegen: data-split-title an der Überschrift.
(function () {
  'use strict';
  var W = window, D = document;
  // Schichtplan, Planer, Kalender, Jahresplan, Rechte- und Schulungsmatrix, Labormatrix, Inhalt von Dokumenten
  var OFF = '.sg-grid,.pl-grid,.mt-cal,.mt-year,.cal-grid,.pm,.tm,.lab-matrix,.ms-tab,[data-split="off"]';
  var AREA = '[contenteditable="true"],.pp-doc,[data-split-area="off"]';
  var SORT = 'a,button,input,select,[onclick],[data-sort]';
  var LONG = 80, WORDS = null;
  function T(s) { return typeof W.pdhT === 'function' ? W.pdhT(s) : s; }
  function clean(s) { return (s || '').replace(/[▲▼△▽↑↓⇅↕]/g, '').replace(/\s+/g, ' ').trim(); }

  function said(el) { return el ? clean(el.getAttribute('aria-label') || el.getAttribute('title')) : ''; }

  // Titelspalte: festgelegt, sonst nach der Überschrift, sonst die Spalte mit dem meisten Text.
  // heads: Überschriften je Spalte; fixed: festgelegte Spalte oder -1; length: mittlere Textlänge je Spalte (-1 = Bedienung)
  function pick(heads, fixed, length, words) {
    if (fixed >= 0) return fixed;
    var low = heads.map(function (h) { return clean(h).toLowerCase(); }), i, k;
    for (i = 0; i < words.length; i++) {
      k = low.indexOf(words[i]);
      if (k >= 0 && !(length[k] < 0)) return k;
    }
    for (i = 0; i < words.length; i++) {
      for (k = 0; k < low.length; k++) if (low[k].split(/[^\p{L}]+/u).indexOf(words[i]) >= 0 && !(length[k] < 0)) return k;
    }
    var best = 0;
    for (k = 1; k < length.length; k++) if (length[k] > length[best]) best = k;
    return best;
  }
  // Was eine Zelle ist: sel = Auswahlkästchen, title, acts = Bedienung ohne Spaltenname, wide = braucht die ganze Breite,
  // empty = nichts darin, '' = Feld
  function kind(c) {
    if (c.pick && !c.text && !c.head) return 'sel';
    if (c.title) return 'title';
    if (!c.text && !c.content) return 'empty';
    if (c.controls && !c.head) return 'acts';
    return c.text.length > LONG || c.controls > 2 ? 'wide' : '';
  }
  // Steht der rechte Rand über? box: Kästen um die Tabelle, von innen nach außen; scroll = wie weit sie schon gerollt sind
  function over(right, boxes) {
    var rolled = 0;
    return boxes.some(function (b) { rolled += b.scroll; return right + rolled > b.right + 1.5; });
  }
  // Wie ein Kasten nachgibt, in dem etwas übersteht: wrap = Reihe bricht um, one = Raster einspaltig, in = darf schmaler werden
  function fitHow(cs) {
    if (/grid/.test(cs.display)) return 'one';
    if (/flex/.test(cs.display)) return /^row/.test(cs.flexDirection) ? 'wrap' : 'in';
    return /^(table|inline$|contents|none)/.test(cs.display) ? '' : 'in';
  }
  if (W.__PDHTablesTest) { W.__PDHTablesTest.fitHow = fitHow; W.__PDHTablesTest.pick = pick; W.__PDHTablesTest.kind = kind; W.__PDHTablesTest.over = over; return; }

  function headRow(t) {
    if (t.tHead && t.tHead.rows.length) return t.tHead.rows[t.tHead.rows.length - 1];
    var r = t.rows[0];
    return r && r.cells.length > 1 && Array.prototype.every.call(r.cells, function (c) { return c.tagName === 'TH'; }) ? r : null;
  }
  function usable(t) {
    if (t.matches(OFF) || t.closest(AREA)) return false;
    var h = headRow(t), n = h ? h.cells.length : 0;
    if (!h) Array.prototype.forEach.call(t.rows, function (x) { n = Math.max(n, x.cells.length); });
    return n > 1 && (!!h || n <= 3) && !t.querySelector(':scope>tbody>tr>[rowspan]:not([rowspan="1"])');
  }
  function columns(row) {
    var out = [];
    Array.prototype.forEach.call(row.cells, function (c) { for (var i = 0; i < (c.colSpan || 1); i++) out.push(c); });
    return out;
  }
  function eachCell(row, fn) {
    var at = 0;
    Array.prototype.forEach.call(row.cells, function (c) { fn(c, at); at += c.colSpan || 1; });
  }
  function set(el, name, v) { if (v === null) { if (el.hasAttribute(name)) el.removeAttribute(name); } else if (el.getAttribute(name) !== v) el.setAttribute(name, v); }
  function role(el, v) { if (!el.hasAttribute('role')) el.setAttribute('role', v); } // als Kästen verlöre die Tabelle sonst ihre Bedeutung für Vorleseprogramme

  // Spaltennamen und Arten der Zellen eintragen
  function mark(t) {
    var head = headRow(t);
    if (!head) { // ohne Spaltennamen: die erste Zelle oben, die anderen darunter
      role(t, 'table');
      Array.prototype.forEach.call(t.rows, function (r) { role(r, 'row'); Array.prototype.forEach.call(r.cells, function (c, i) { role(c, 'cell'); set(c, 'data-sp-k', i ? 'full' : 'title'); }); });
      return;
    }
    var cols = columns(head), names = cols.map(function (c) { return clean(c.textContent) || said(c); });
    var heads = cols.map(function (c) { return clean(c.textContent); }), rows = [], length = heads.map(function () { return 0; }), n = 0;
    Array.prototype.forEach.call(t.tBodies, function (b) { Array.prototype.forEach.call(b.rows, function (r) { if (r !== head) rows.push(r); }); });
    if (t.tFoot) rows.push.apply(rows, t.tFoot.rows);
    if (t.__spTitle === undefined || t.__spCols !== heads.length) {
      rows.slice(0, 20).forEach(function (r) {
        if (r.cells.length < 2) return;
        n++;
        eachCell(r, function (c, i) { if (i < length.length && length[i] >= 0) length[i] = c.querySelector('input:not([type=hidden]),select,textarea') ? -1 : length[i] + clean(c.textContent).length; });
      });
      if (!WORDS) WORDS = [T('Titel'), T('Bezeichnung'), T('Beschreibung'), T('Name'), T('Betreff'), T('Thema'), T('Artikel'), T('Teil'), T('Gerät')].map(function (w) { return w.toLowerCase(); });
      t.__spTitle = pick(heads, cols.findIndex(function (c) { return c.hasAttribute('data-split-title'); }), length, WORDS);
      if (n) t.__spCols = heads.length; // ohne Zeilen beim nächsten Mal neu wählen
    }
    role(t, 'table');
    role(head, 'row'); set(head, 'data-sp-head', '');
    var sorts = false;
    cols.forEach(function (c) {
      role(c, 'columnheader');
      var on = c.matches(SORT) || !!c.querySelector(SORT) || c.hasAttribute('hx-get');
      set(c, 'data-sp-k', on ? 'sort' : null);
      set(c, 'data-sp-l', on && !clean(c.textContent) ? said(c) || said(c.querySelector('[aria-label],[title]')) || null : null); // nur ein Kästchen: „alle“ dazuschreiben
      if (on && clean(c.textContent)) sorts = true;
    });
    set(head, 'data-sp-l', sorts ? T('Sortieren') : null);
    rows.forEach(function (r) {
      role(r, 'row');
      var sel = false;
      eachCell(r, function (c, i) {
        role(c, 'cell');
        if (c.colSpan > 1 && c.colSpan >= cols.length - 1) { set(c, 'data-sp-k', 'full'); set(c, 'data-sp-l', null); return; }
        var ctl = c.querySelectorAll('a.btn,button,input:not([type=hidden]):not([hidden]),select,textarea');
        var k = kind({
          pick: ctl.length === 1 && /^(checkbox|radio)$/.test(ctl[0].type || ''), text: clean(c.textContent), head: heads[i] || '', title: i === t.__spTitle,
          content: !!c.querySelector('img,svg,canvas,i,input:not([type=hidden]),select,textarea,progress,meter') || c.matches('[onclick],[hx-get],[contenteditable],[data-edit]'), controls: ctl.length
        });
        if (k === 'sel') sel = true;
        set(c, 'data-sp-k', k || null);
        set(c, 'data-sp-l', k === 'title' || k === 'sel' ? null : names[i] || null);
      });
      set(r, 'data-sp-sel', sel ? '' : null);
    });
  }

  function inner(el) { // rechte Innenkante in Bildschirmpunkten, die Seite kann vergrößert sein
    var cs = getComputedStyle(el), r = el.getBoundingClientRect(), k = el.offsetWidth ? r.width / el.offsetWidth : 0;
    return k && { right: r.left + (el.clientLeft + el.clientWidth - (parseFloat(cs.paddingRight) || 0)) * k, scroll: el.scrollLeft * k, fixed: cs.position === 'fixed' };
  }
  function tooWide(t) {
    if (!t.offsetWidth) return null; // nicht zu sehen: später messen
    var r = t.getBoundingClientRect(), k = r.width / t.offsetWidth, boxes = [];
    var self = t.scrollLeft; t.scrollLeft = 0;
    var right = r.left + Math.max(t.offsetWidth, t.scrollWidth) * k;
    t.scrollLeft = self;
    for (var el = t.parentElement; el; el = el.parentElement) {
      var b = inner(el);
      if (b) boxes.push(b);
      if (b && b.fixed || el === D.body || el.matches('.main,dialog')) break;
    }
    return over(right, boxes);
  }

  // Was neben den Tabellen nicht passt (Filterzeilen, Formulare, Kacheln), bricht um: Nur wenn ein Kasten der Seite überläuft,
  // bekommt der Weg zu dem, was übersteht, data-fit (fitHow).
  // Was in einem eigenen Kasten rollt (Reiterleisten, Raster, Quelltext), bleibt.
  var BOX = '.main,.wt-main,.dw-body,.lb-scroll,dialog[open]', fits = new Set();
  function unfit() { fits.forEach(function (e) { e.removeAttribute('data-fit'); }); fits.clear(); }
  function fitBox(box) {
    for (var round = 0; round < 6; round++) {
      if (!box.clientWidth || box.scrollWidth <= box.clientWidth + 1 || getComputedStyle(box).overflowX === 'visible') return;
      var r = box.getBoundingClientRect(), k = r.width / box.offsetWidth, edge = r.left + (box.clientLeft + box.clientWidth) * k + 1 - box.scrollLeft * k;
      var marks = new Map(); // erst alles messen, dann schreiben
      look(box);
      var changed = false;
      marks.forEach(function (how, x) {
        var had = x.getAttribute('data-fit');
        if (had === how || had && how === 'in') return;
        x.setAttribute('data-fit', how); fits.add(x); changed = true;
      });
      if (!changed) return;
    }
    // Nur den Zweigen nachgehen, die überstehen (das Handbuch hat zehntausende Elemente). Rückgabe: rechtester Rand der Kinder
    function look(e) {
      var far = -Infinity;
      for (var c = e.firstElementChild; c; c = c.nextElementSibling) {
        var q = c.getBoundingClientRect(), wide = q.right > edge;
        if (!wide && q.width && q.left + c.scrollWidth * k <= edge) { far = Math.max(far, q.right); continue; }
        var cs = getComputedStyle(c), how = fitHow(cs);
        if (how) far = Math.max(far, q.right); // steht ein langes Wort im Fließtext über, gibt der Kasten darum nach
        if (cs.display === 'none' || !wide && cs.overflowX !== 'visible') continue;
        var kids = cs.overflowX !== 'visible' || cs.position === 'fixed' || c.tagName === 'svg' || c.matches(OFF) ? -Infinity : look(c);
        if (!q.width || !how) continue;
        if (how !== 'in' && !(kids > Math.min(edge, inner(c).right + 1))) how = 'in';
        if (how !== 'in' || wide || kids <= edge) marks.set(c, how);
      }
      return far;
    }
  }
  function fit() { D.querySelectorAll(BOX).forEach(fitBox); }

  var known = new Set(), seen = W.ResizeObserver ? new WeakMap() : null, raf = 0, queued = new Set(), all = false, still = false;
  var ro = seen && new ResizeObserver(function (list) {
    var hit = false;
    list.forEach(function (e) {
      var w = Math.round(e.target.clientWidth);
      if (seen.get(e.target) === w) return; // nur die Höhe: das macht das Teilen selbst
      seen.set(e.target, w); hit = true;
    });
    if (hit) queue(true);
  });
  function watch(el) { if (ro && el && !seen.has(el)) { seen.set(el, Math.round(el.clientWidth)); ro.observe(el); } }
  function noted(el) { if (seen && el) seen.set(el, Math.round(el.clientWidth)); }
  function split(t, on) { if (t.classList.contains('pdh-split') !== on) t.classList.toggle('pdh-split', on); }

  function run() {
    raf = 0;
    if (still) return;
    var fresh = all;
    if (all) D.querySelectorAll('table').forEach(function (t) { queued.add(t); });
    all = false;
    known.forEach(function (t) { if (!t.isConnected) known.delete(t); });
    var list = [];
    queued.forEach(function (t) {
      if (!t.isConnected) return;
      if (!usable(t)) { split(t, false); return; }
      if (!known.has(t)) { known.add(t); watch(t.parentElement); watch(t.closest('.wt-main')); watch(t.closest('.main,dialog')); }
      list.push(t);
    });
    queued.clear();
    if (fresh || list.length) unfit(); // kommt nur etwas dazu, genügt es, das Neue anzusehen
    if (!list.length) { fit(); return; }
    // alle erst ungeteilt messen, dann gemeinsam teilen; eine Rollstelle der Seite bleibt, wo sie ist
    var was = list.map(function (t) { return t.classList.contains('pdh-split'); }), roll = [];
    list.forEach(function (t, i) {
      if (!was[i]) return;
      for (var el = t.parentElement; el; el = el.parentElement) if (el.scrollTop && !roll.some(function (r) { return r[0] === el; })) roll.push([el, el.scrollTop]);
      split(t, false);
    });
    var wide = list.map(tooWide);
    function put(t, i) {
      var on = wide[i] === null ? was[i] : wide[i];
      if (on) mark(t);
      split(t, on);
    }
    list.forEach(put);
    // Der Rollbalken, den eine geteilte (höhere) Tabelle bringt, nimmt den anderen etwas Breite
    if (wide.indexOf(true) >= 0) list.forEach(function (t, i) { if (wide[i] === false && tooWide(t)) { wide[i] = true; put(t, i); } });
    fit();
    known.forEach(function (t) { [t.parentElement, t.closest('.wt-main'), t.closest('.main,dialog')].forEach(noted); }); // die eigene Wirkung löst nichts Neues aus
    roll.forEach(function (r) { if (r[0].scrollTop !== r[1]) r[0].scrollTop = r[1]; });
    mo.takeRecords();
  }
  function queue(every) { if (every) all = true; if (!raf) raf = requestAnimationFrame(run); }

  var mo = new MutationObserver(function (list) {
    var hit = false;
    list.forEach(function (m) {
      var el = m.target.nodeType === 1 ? m.target : m.target.parentElement;
      if (!el) return;
      if (m.type === 'attributes' && !/^(TH|TD|TABLE)$/.test(el.tagName)) return; // Spalte ein- oder ausgeblendet
      var t = el.closest('table');
      for (; t; t = t.parentElement && t.parentElement.closest('table')) { queued.add(t); hit = true; }
      if (m.type === 'childList') m.addedNodes.forEach(function (n) {
        if (n.nodeType !== 1) return;
        if (el.closest(BOX)) hit = true;
        if (n.tagName === 'TABLE') { queued.add(n); hit = true; }
        n.querySelectorAll('table').forEach(function (x) { queued.add(x); hit = true; });
      });
    });
    if (hit) queue(false);
  });
  function init() {
    mo.observe(D.body, { childList: true, subtree: true, characterData: true, attributes: true, attributeFilter: ['class', 'hidden'] });
    // Größe, Zeilenhöhe, Schrift und Stil stehen an <html>
    var look = '';
    new MutationObserver(function () {
      var h = D.documentElement, now = [h.dataset.style, h.style.getPropertyValue('--row-scale'), h.style.getPropertyValue('--ui-scale'), h.style.getPropertyValue('--font')].join('|');
      if (now !== look) { look = now; queue(true); }
    }).observe(D.documentElement, { attributes: true, attributeFilter: ['style', 'data-style'] });
    if (D.fonts) { D.fonts.ready.then(function () { queue(true); }); D.fonts.addEventListener('loadingdone', function () { queue(true); }); }
    W.addEventListener('resize', function () { queue(true); });
    // Auf dem Papier steht die ganze Tabelle; Druckvorschau und Druck richten sie selbst ein (pdh-print.js)
    W.addEventListener('beforeprint', function () { still = true; known.forEach(function (t) { split(t, false); }); unfit(); }, true);
    W.addEventListener('afterprint', function () { still = false; all = true; run(); });
    D.querySelectorAll('.main,.wt-main').forEach(watch);
    all = true; run();
  }
  if (D.readyState === 'loading') D.addEventListener('DOMContentLoaded', init); else init();
})();
