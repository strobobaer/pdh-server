// KI-Vorschlag für Unteranlagen und Zuordnungsliste (mcp_syncmap.gohtml, 0.82.105): Wird eine
// neue Anlage abgewählt, entfallen ihre neuen Unteranlagen und alle Nummern, die sie brauchen –
// die Seite zeigt das sofort. Was wirklich geschieht, entscheidet der Server
// (syncMapPlan.choose); ohne Skript gilt dieselbe Regel.
(function () {
  'use strict';

  var form = document.querySelector('[data-kiz]');
  if (!form) return;

  // Zeile sperren oder freigeben; gesperrte und schon vorhandene Zeilen des Servers bleiben.
  function set(row, gone) {
    var box = row.querySelector('input[type="checkbox"][name]');
    var hint = row.querySelector('[data-kiz-gone]');
    if (box) box.disabled = gone;
    if (hint) hint.hidden = !(gone && box);
    row.classList.toggle('off', gone || !box && !row.querySelector('[data-kiz-there]'));
    return box;
  }

  function update() {
    var off = {}; // Platz der Anlage (ab 1) -> abgewählt; Elternknoten stehen vor ihren Unteranlagen
    form.querySelectorAll('[data-kiz-asset]').forEach(function (row) {
      var gone = !!off[row.getAttribute('data-kiz-parent')];
      var box = set(row, gone);
      off[Number(row.getAttribute('data-kiz-asset')) + 1] = gone || !!box && !box.checked;
    });
    form.querySelectorAll('[data-kiz-need]').forEach(function (row) {
      set(row, !!off[row.getAttribute('data-kiz-need')]);
    });
  }

  form.addEventListener('change', update);
  window.addEventListener('pageshow', update); // der Browser stellt Häkchen beim Zurückgehen wieder her
  update();
})();
