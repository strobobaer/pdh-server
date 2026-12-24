// Verwaltungsbaum ordnen (ui_tree_order.gohtml): Ziehen mit der Maus. Ohne Maus (Handy, Tastatur) gehen die Knöpfe der Seite. Keine Vorlagen-Syntax.
(function () {
  'use strict';
  var move = document.querySelector('[data-to-move]');
  if (!move) return;
  var drag = '', over = null;
  function isGroup(k) { return k.indexOf('g:') === 0; }
  function mark(el) {
    if (over) over.classList.remove('to-over');
    over = el;
    if (over) over.classList.add('to-over');
  }
  // Ziel unter dem Zeiger: eine Zeile (davor einfügen), bei Blättern auch die Gruppenzeile oder
  // die leere Fläche der Gruppe (ans Ende); eine Gruppe nur vor eine Gruppe.
  function targetOf(el) {
    var box = el && el.closest ? el.closest('[data-to-group]') : null;
    if (!box || !drag) return null;
    var head = box.querySelector('.to-head');
    if (isGroup(drag)) {
      return box.getAttribute('data-to-group') === drag ? null : { el: head, group: '', before: box.getAttribute('data-to-group') };
    }
    var row = el.closest('.to-leaf');
    var key = row ? row.getAttribute('data-to-item') : '';
    if (key === drag) return null;
    return { el: row || head, group: box.getAttribute('data-to-group'), before: key };
  }

  document.addEventListener('dragstart', function (e) {
    var row = e.target && e.target.closest ? e.target.closest('[data-to-item]') : null;
    if (!row) return;
    drag = row.getAttribute('data-to-item');
    e.dataTransfer.effectAllowed = 'move';
    e.dataTransfer.setData('text/plain', drag);
  });
  document.addEventListener('dragover', function (e) {
    var t = targetOf(e.target);
    mark(t ? t.el : null);
    if (t) e.preventDefault();
  });
  document.addEventListener('drop', function (e) {
    var t = targetOf(e.target);
    mark(null);
    if (!t) return;
    e.preventDefault();
    move.elements.item.value = drag;
    move.elements.group.value = t.group;
    move.elements.before.value = t.before;
    move.submit();
  });
  document.addEventListener('dragend', function () { drag = ''; mark(null); });
})();
