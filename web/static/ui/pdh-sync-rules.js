// Abgleich, Schritt „Ziel“: Reihenfolge der Regel-Liste (0.82.101).
// Die Regeln stehen in [data-sy-rules] als Karten [data-sy-rule="<N>"]; die
// Reihenfolge geht als Regelnummern in das versteckte Feld [data-sy-order]
// (r_order). Umordnen per Ziehen (Sortable, am Griff) oder mit den Tasten
// „nach oben“/„nach unten“ (auch per Tastatur erreichbar).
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

  function loadSortable(url, cb) {
    if (window.Sortable) { cb(); return; }
    var boot = window.PDH_BOOT || {};
    url = url || boot.sortableURL;
    if (!url) return;
    var s = document.querySelector('script[data-pdh-sortable]');
    if (!s) {
      s = document.createElement('script');
      s.src = url;
      s.setAttribute('data-pdh-sortable', '');
      document.head.appendChild(s);
    }
    s.addEventListener('load', function () { if (window.Sortable) cb(); });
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
    loadSortable(list.getAttribute('data-sortable'), function () {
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

  function start() {
    document.querySelectorAll('[data-sy-rules]').forEach(init);
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start);
  else start();
})();
