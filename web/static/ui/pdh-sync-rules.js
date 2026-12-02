// Abgleich, Schritt „Ziel“: Reihenfolge der Regel-Liste (0.82.101).
// Die Regeln stehen in [data-sy-rules] als Karten [data-sy-rule="<N>"]; die
// Reihenfolge geht als Regelnummern in das versteckte Feld [data-sy-order]
// (r_order). Umordnen per Ziehen (Sortable, am Griff) oder mit den Tasten
// „nach oben“/„nach unten“ (auch per Tastatur erreichbar).
// Dazu (Ziel und Felder): Fortschritt von „Auf alle bisherigen Importe
// anwenden“ in der Statusleiste (Karte [data-sy-retro], siehe retro()).
(function () {
  'use strict';

  function order(list) {
    var form = list.closest('form');
    var field = form && form.querySelector('[data-sy-order]');
    if (!field) return;
    var nums = [];
    list.querySelectorAll(':scope > [data-sy-rule]').forEach(function (c) {
      nums.push(c.getAttribute('data-sy-rule'));
    });
    field.value = nums.join(',');
  }

  function move(card, dir) {
    var list = card.parentNode;
    if (dir < 0 && card.previousElementSibling) {
      list.insertBefore(card, card.previousElementSibling);
    } else if (dir > 0 && card.nextElementSibling) {
      list.insertBefore(card.nextElementSibling, card);
    } else {
      return;
    }
    order(list);
    var btn = card.querySelector(dir < 0 ? '[data-sy-up]' : '[data-sy-down]');
    if (btn) btn.focus();
  }

  function init(list) {
    if (list.getAttribute('data-sy-ready')) return;
    list.setAttribute('data-sy-ready', '1');
    list.addEventListener('click', function (e) {
      var up = e.target.closest('[data-sy-up]');
      var down = e.target.closest('[data-sy-down]');
      var btn = up || down;
      if (!btn) return;
      var card = btn.closest('[data-sy-rule]');
      if (card) move(card, up ? -1 : 1);
    });
    window.pdhLoadSortable(list.getAttribute('data-sortable'), function () {
      window.Sortable.create(list, {
        handle: '[data-sy-grip]',
        draggable: '[data-sy-rule]',
        animation: 150,
        ghostClass: 'sy-rcard-ghost',
        onEnd: function () { order(list); }
      });
    });
    order(list);
  }

  // „Auf alle bisherigen Importe anwenden“: die Karte [data-sy-retro] meldet
  // Zustand (data-retro-state), Fortschritt in Prozent (data-retro-progress)
  // und die Texte (data-retro-label, data-retro-done); läuft der Auftrag, zeigt
  // die Statusleiste den echten Fortschritt (pdhStatusProgress), danach das
  // Ergebnis bzw. bei „failed“ den Fehler. Die Karte lädt sich per htmx alle 2 s neu.
  var retroBusy = false;
  function retro() {
    var el = document.querySelector('[data-sy-retro]');
    if (!el) return;
    var state = el.getAttribute('data-retro-state');
    var pct = Number(el.getAttribute('data-retro-progress')) || 0;
    if (state === 'running') {
      if (!retroBusy && typeof window.setGlobalStatus === 'function') {
        window.setGlobalStatus('busy', el.getAttribute('data-retro-label') || '', pct);
        if (typeof window.pdhStatusStopCreep === 'function') window.pdhStatusStopCreep();
      }
      retroBusy = true;
      if (typeof window.pdhStatusProgress === 'function') window.pdhStatusProgress(pct);
    } else if (retroBusy) {
      retroBusy = false;
      if (typeof window.setGlobalStatus === 'function') {
        // Fehlgeschlagen (data-retro-state="failed"): als Fehler, nicht als „fertig“.
        var msg = el.getAttribute('data-retro-done') || '';
        if (state === 'failed') window.setGlobalStatus('error', msg, null, msg);
        else window.setGlobalStatus('ok', msg);
      }
    }
  }

  function start() {
    document.querySelectorAll('[data-sy-rules]').forEach(init);
    retro();
  }
  document.addEventListener('htmx:afterSettle', retro);
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start);
  else start();
})();
