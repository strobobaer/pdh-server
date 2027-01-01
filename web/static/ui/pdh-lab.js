/* Labor (lab_plan.gohtml): Zeile im Merkmal-Formular des Prüfplans ergänzen (kopiert die letzte Zeile ohne Werte). */
(function () {
  'use strict';
  function init(root) {
    var btns = (root || document).querySelectorAll('[data-lab-add-row]');
    for (var i = 0; i < btns.length; i++) {
      var btn = btns[i];
      if (btn.dataset.labBound) { continue; }
      btn.dataset.labBound = '1';
      btn.addEventListener('click', function () {
        var body = document.querySelector('#lab-features tbody');
        if (!body || !body.rows.length) { return; }
        var clone = body.rows[body.rows.length - 1].cloneNode(true);
        var fields = clone.querySelectorAll('input');
        for (var j = 0; j < fields.length; j++) { fields[j].value = ''; }
        var dec = clone.querySelector('[name="f_dec"]');
        if (dec) { dec.value = '2'; }
        var sels = clone.querySelectorAll('select');
        for (var k = 0; k < sels.length; k++) { sels[k].selectedIndex = 0; }
        body.appendChild(clone);
        var first = clone.querySelector('input');
        if (first) { first.focus(); }
      });
    }
  }
  // Neuer Prüfauftrag: „Probe anfordern bei“ nur, wenn die Probe angefordert wird
  function mode() {
    var sel = document.querySelector('[data-lab-mode]');
    var box = document.querySelector('[data-lab-sample]');
    if (!sel || !box) { return; }
    var show = function () { box.hidden = sel.value !== 'ask'; };
    sel.addEventListener('change', show);
    show();
  }
  init();
  mode();
  document.addEventListener('htmx:afterSwap', function (e) { init(e.target); });
})();
