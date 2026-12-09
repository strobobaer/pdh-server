/* Messmittel (gauges.go): „+“ neben der Messmittelart – blendet das Feld für eine neue Art ein.
   Die Art legt der Server beim Speichern an (Recht gauges.edit); ohne Skript bleibt das Feld sichtbar. */
(function () {
  'use strict';
  function init(root) {
    var btns = (root || document).querySelectorAll('[data-gauge-kind-add]');
    for (var i = 0; i < btns.length; i++) {
      var btn = btns[i];
      if (btn.dataset.gaugeBound) { continue; }
      btn.dataset.gaugeBound = '1';
      var box = document.getElementById(btn.getAttribute('data-gauge-kind-add'));
      if (!box) { continue; }
      if (!box.querySelector('input').value) { box.hidden = true; }
      btn.addEventListener('click', function (b, bx) {
        return function () {
          bx.hidden = !bx.hidden;
          b.setAttribute('aria-expanded', bx.hidden ? 'false' : 'true');
          if (!bx.hidden) { bx.querySelector('input').focus(); }
        };
      }(btn, box));
    }
  }
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', function () { init(); });
  } else {
    init();
  }
  document.addEventListener('htmx:afterSwap', function (e) { init(e.target); });
})();
