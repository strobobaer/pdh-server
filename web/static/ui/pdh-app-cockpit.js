// Startbildschirm der PDH-App gestalten (app_cockpit.gohtml): Kacheln mit den Pfeilen ordnen, Vorschau nachführen.
// Die Reihenfolge der Zeilen ist die Reihenfolge der gesendeten Werte.
(function () {
  'use strict';
  var form = document.getElementById('app-cockpit');
  if (!form) return;
  var list = form.querySelector('[data-ac-list]'), preview = form.querySelector('[data-ac-preview]');

  function draw() {
    preview.textContent = '';
    var rows = list.children;
    Array.prototype.forEach.call(rows, function (row, i) {
      var on = row.querySelector('input').checked;
      row.toggleAttribute('data-off', !on);
      row.querySelector('[data-ac-up]').disabled = i === 0;
      row.querySelector('[data-ac-down]').disabled = i === rows.length - 1;
      if (!on) return;
      var tile = document.createElement('div'), icon = document.createElement('i');
      tile.className = 'ac-tile';
      icon.className = 'ti ' + row.getAttribute('data-icon');
      tile.appendChild(icon);
      tile.appendChild(document.createTextNode(row.getAttribute('data-label')));
      preview.appendChild(tile);
    });
  }

  list.addEventListener('click', function (e) {
    var up = e.target.closest('[data-ac-up]'), btn = up || e.target.closest('[data-ac-down]');
    if (!btn) return;
    var row = btn.closest('li'), other = up ? row.previousElementSibling : row.nextElementSibling;
    if (!other) return;
    list.insertBefore(row, up ? other : other.nextElementSibling);
    draw();
    (btn.disabled ? row.querySelector(up ? '[data-ac-down]' : '[data-ac-up]') : btn).focus();
  });
  list.addEventListener('change', draw);
  list.querySelectorAll('.ac-move').forEach(function (m) { m.hidden = false; });
  draw();
})();
