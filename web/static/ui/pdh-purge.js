// Importe verwalten (sync_imports.go): Zahl zum Bestätigen mitführen, Löschen erst mit Grund und
// richtiger Zahl freigeben. Keine eigenen Texte – alles Sichtbare kommt aus der Seite.
(function () {
  'use strict';
  function wire(form) {
    if (form.dataset.purgeWired) return;
    form.dataset.purgeWired = '1';
    var base = parseInt(form.getAttribute('data-purge-base'), 10) || 0;
    var confirm = form.querySelector('[data-purge-confirm]');
    var reason = form.querySelector('[data-purge-reason]');
    var submit = form.querySelector('[data-purge-submit]');
    var shown = form.querySelector('[data-purge-expected]');
    function expected() {
      return base + form.querySelectorAll('[data-purge-tick]:checked').length;
    }
    function update() {
      var n = expected();
      if (shown) shown.textContent = String(n);
      var ok = n > 0 && confirm && confirm.value.trim() === String(n) && reason && reason.value.trim() !== '';
      if (submit) submit.disabled = !ok;
    }
    form.addEventListener('input', update);
    form.addEventListener('change', update);
    update();
  }
  function scan(root) {
    (root || document).querySelectorAll('[data-purge-form]').forEach(wire);
  }
  document.addEventListener('DOMContentLoaded', function () { scan(); });
  document.addEventListener('htmx:afterSwap', function (e) { scan(e.target); });
  scan();
})();
