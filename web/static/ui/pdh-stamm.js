// Stammseiten im Rastermodus (raster_layout.go, rasterStammDefs): Der Inhalt einer Stammseite mit
// Reiterleiste und Haken (pdh-pins.js) besteht aus drei Teilen, die im Raster einzeln verschoben und
// in der Größe geändert werden: Kopfbereich (Seitenkopf, Meldungen, Reiterleiste), Info (alle mit
// Haken angezeigten Reiter, .rec-pin-col) und Allgemein (der geöffnete Reiter, .rec-panes > .rec-pane).
// Dieses Skript fasst den Kopf in einen Behälter (.wt-sb, data-block="kopf"), der ohne Raster
// unsichtbar bleibt (display:contents), und schaltet die Klasse wt-split, sobald .wt das Raster trägt.
// Alles Aussehen steht in worktree.css. Ohne Reiterleiste und Flächen (Liste ohne gewählten Eintrag)
// tut das Skript nichts: der Inhalt füllt dann das Rechteck der drei Bausteine.
//
// Ist die Info leer (kein Reiter angehakt) und wird nicht angeordnet, nimmt Allgemein die Spalten der
// Info dazu (--rbx-allgemein-c), damit keine leere Fläche bleibt.
(function () {
  'use strict';
  var wt = document.querySelector('.wt');
  if (!wt || wt.__pdhStamm) return;
  var main = wt.querySelector(':scope > .wt-main');
  if (!main) return;
  wt.__pdhStamm = true;

  var SKIP = /^(STYLE|SCRIPT|LINK|TEMPLATE)$/;

  function kids(el) { return [].slice.call(el.children); }

  // Kopf: alles vor den Flächen (außer Knöpfe des Rahmens und unsichtbare Technik) in einen Behälter
  function build() {
    var panes = main.querySelector(':scope > .rec-panes');
    var bar = main.querySelector(':scope > .rec-tabs');
    if (!panes || !bar) return false;
    var head = main.querySelector(':scope > .wt-sb[data-block="kopf"]');
    if (!head) {
      head = document.createElement('div');
      head.className = 'wt-sb wt-sb-kopf';
      head.setAttribute('data-block', 'kopf');
      main.insertBefore(head, panes);
    }
    kids(main).forEach(function (n) {
      if (n === head || n === panes || n.classList.contains('wt-unfold') || n.classList.contains('wt-back') || SKIP.test(n.tagName)) return;
      if (n.compareDocumentPosition(panes) & Node.DOCUMENT_POSITION_FOLLOWING) head.appendChild(n); // nur was vor den Flächen steht
    });
    panes.setAttribute('data-block', 'panes');
    return true;
  }

  function parse(v) {
    var m = /^\s*(\d+)\s*\/\s*span\s*(\d+)\s*$/.exec(v || '');
    return m ? { a: +m[1], n: +m[2] } : null;
  }
  function css(name) { return parse(wt.style.getPropertyValue(name)); }

  // Info leer → Allgemein nimmt die Spalten der Info mit, wenn beide in einer Zeile liegen
  function fit() {
    wt.style.removeProperty('--rbx-allgemein-c');
    if (!wt.classList.contains('wt-split') || wt.classList.contains('wt-redit') || wt.classList.contains('wt-rno-info')) return;
    var col = wt.querySelector('.rec-pin-col');
    if (col && col.children.length) return;
    var ic = css('--rb-info-c'), ir = css('--rb-info-r'), ac = css('--rb-allgemein-c'), ar = css('--rb-allgemein-r');
    if (!ic || !ir || !ac || !ar) return;
    if (!(ir.a < ar.a + ar.n && ar.a < ir.a + ir.n)) return; // übereinander: nichts zu tun
    var from = Math.min(ic.a, ac.a), to = Math.max(ic.a + ic.n, ac.a + ac.n);
    wt.style.setProperty('--rbx-allgemein-c', from + ' / span ' + (to - from));
  }

  var queued = false;
  function later() {
    if (queued) return;
    queued = true;
    (window.requestAnimationFrame || window.setTimeout)(function () { queued = false; sync(); });
  }
  var wasRaster = null;
  function sync() {
    var raster = wt.classList.contains('wt-raster');
    var on = raster && !!main.querySelector(':scope > .wt-sb[data-block="kopf"]');
    wt.classList.toggle('wt-split', on);
    if (raster !== wasRaster) { // im Raster gibt es keine Andockfläche der Übersicht (pdh-pins.js)
      var first = wasRaster === null;
      wasRaster = raster;
      if (!first && window.pdhPins && typeof window.pdhPins.relayout === 'function') window.pdhPins.relayout();
    }
    fit();
  }

  function start() {
    var ok = build();
    if (!ok) return;
    sync();
    if (typeof MutationObserver === 'function') {
      new MutationObserver(later).observe(wt, { attributes: true, attributeFilter: ['class', 'style'] });
      var panes = main.querySelector(':scope > .rec-panes');
      if (panes) new MutationObserver(later).observe(panes, { childList: true, subtree: true, attributes: true, attributeFilter: ['class'] });
    }
    document.addEventListener('pdh:rectab', later);
    document.addEventListener('pdh:raster', later);
  }

  // Neuer Inhalt (z. B. nach dem Wechsel des Eintrags ohne neue Seite): Kopf neu fassen
  if (typeof MutationObserver === 'function') {
    var swapped = false;
    new MutationObserver(function () {
      if (swapped || main.querySelector(':scope > .wt-sb[data-block="kopf"]')) return;
      if (build()) { swapped = true; sync(); }
    }).observe(main, { childList: true });
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start); else start();
})();
