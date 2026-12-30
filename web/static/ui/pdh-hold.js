// Gedrückt halten zählt weiter: Knöpfe mit data-hold (Größe und Zeilenhöhe im Benutzermenü, Größe im Leitstand).
// Ein Klick wirkt wie bisher einmal. Bleibt der Finger, die Maustaste oder die Leertaste liegen, wiederholt sich der Klick
// immer schneller; das Loslassen zählt dann nicht noch einmal. Der Knopf darf dabei wandern (die ganze Seite wächst mit).
(function () {
  'use strict';
  var FIRST = 400, SLOW = 90, FAST = 20;
  var btn = null, timer = 0, count = 0, swallow = null;
  function pace(n) { return Math.max(FAST, SLOW - n * 5); }
  function tick() {
    if (!btn || !btn.isConnected || btn.disabled) { stop(); return; }
    count++;
    btn.click();
    timer = setTimeout(tick, pace(count)); // erst nach getaner Arbeit neu stellen: ein langsames Gerät staut nichts auf
  }
  function start(b) {
    stop();
    btn = b; count = 0;
    timer = setTimeout(tick, FIRST);
  }
  function stop() {
    clearTimeout(timer);
    if (btn && count) { // der Klick, den der Browser beim Loslassen schickt, gehört noch zum Halten
      var b = swallow = btn;
      setTimeout(function () { if (swallow === b) swallow = null; }, 80);
    }
    btn = null; count = 0;
  }
  function find(t) { return t && t.closest ? t.closest('button[data-hold]') : null; }
  document.addEventListener('pointerdown', function (e) {
    var b = find(e.target);
    if (!b || e.button > 0) return;
    swallow = null;
    try { b.setPointerCapture(e.pointerId); } catch (x) { /* ohne Zeiger */ }
    start(b);
  });
  ['pointerup', 'pointercancel'].forEach(function (n) { document.addEventListener(n, stop); });
  window.addEventListener('blur', stop);
  document.addEventListener('visibilitychange', function () { if (document.hidden) stop(); });
  document.addEventListener('contextmenu', function (e) { if (btn && find(e.target)) e.preventDefault(); }); // langes Tippen am Handy
  document.addEventListener('keydown', function (e) { // Enter wiederholt der Browser selbst, die Leertaste nicht
    var b = find(e.target);
    if (b && e.key === ' ' && !e.repeat) start(b);
  });
  document.addEventListener('keyup', function (e) { if (e.key === ' ') stop(); });
  document.addEventListener('focusout', function (e) { if (btn && e.target === btn) stop(); });
  document.addEventListener('click', function (e) {
    if (swallow && e.isTrusted !== false && find(e.target) === swallow) { swallow = null; e.preventDefault(); e.stopImmediatePropagation(); }
  }, true);
})();
