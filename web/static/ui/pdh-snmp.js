/* SNMP-Zugangsprofile (widgets/snmp.gohtml): Das Formular zeigt nur die Felder der gewählten Art und die passenden
   Warnhinweise. Ausgeblendete Felder sind abgeschaltet – sie werden weder gesendet noch vom Browser verlangt.
   Der Server zeichnet den Anfangszustand genauso und prüft selbst. */
(function () {
  'use strict';
  if (window.pdhSnmpForm) return; // die Karte bringt das Skript bei jedem Neuzeichnen wieder mit

  function each(root, sel, fn) { Array.prototype.forEach.call(root.querySelectorAll(sel), fn); }
  function has(el, attr, key) { return (' ' + el.getAttribute(attr) + ' ').indexOf(' ' + key + ' ') >= 0; }

  function apply(f) {
    var mode = f.querySelector('select[name="mode"]');
    if (!mode) return;
    each(f, '[data-snmp-for]', function (g) {
      var on = has(g, 'data-snmp-for', mode.value);
      g.hidden = !on;
      each(g, 'input,select', function (i) { i.disabled = !on; });
    });
    each(f, '[data-snmp-warn]', function (w) { w.hidden = !has(w, 'data-snmp-warn', mode.value); });
    each(f, '[data-snmp-proto]', function (w) {
      var s = f.querySelector('select[name="' + w.getAttribute('data-snmp-proto') + '"]');
      w.hidden = !s || s.disabled || s.value !== w.getAttribute('data-snmp-value');
    });
  }
  function formOf(t) { return t && t.closest ? t.closest('form.snmp-form') : null; }

  document.addEventListener('change', function (e) {
    var f = formOf(e.target);
    if (f && e.target.tagName === 'SELECT') apply(f);
  });
  // „Verwerfen“ setzt das Formular zurück; die alten Werte stehen erst nach dem Ereignis drin
  document.addEventListener('reset', function (e) {
    var f = formOf(e.target);
    if (f) setTimeout(function () { apply(f); }, 0);
  });
  // Der Browser kann nach dem Neuladen eine andere Auswahl wiederherstellen als gezeichnet
  function all() { each(document, 'form.snmp-form', apply); }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', all); else all();
  window.addEventListener('pageshow', all);
  window.pdhSnmpForm = apply;
})();
