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
  /* Kalibrierstelle: „Extern“ oder „Intern“ zeigt nur die passende Liste und schaltet die andere ab
     (sie wird nicht mitgeschickt). Ohne Skript bleiben beide sichtbar; der Server lehnt eine Wahl in
     der nicht eingestellten Liste ab. */
  function station(root) {
    var boxes = (root || document).querySelectorAll('[data-gauge-station]');
    for (var i = 0; i < boxes.length; i++) {
      (function (box) {
        var src = box.querySelector('select[name="calib_source"]');
        function show() {
          var parts = box.querySelectorAll('[data-station]');
          for (var k = 0; k < parts.length; k++) {
            var off = parts[k].getAttribute('data-station') !== src.value;
            parts[k].hidden = off;
            var sel = parts[k].querySelector('select');
            if (sel) { sel.disabled = off; }
          }
        }
        if (!box.dataset.gaugeBound) {
          box.dataset.gaugeBound = '1';
          src.addEventListener('change', show);
        }
        show();
      }(boxes[i]));
    }
  }
  function all(root) { init(root); station(root); }
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', function () { all(); });
  } else {
    all();
  }
  document.addEventListener('htmx:afterSwap', function (e) { all(e.target); });
})();
