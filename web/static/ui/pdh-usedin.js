/* Teileseite, Reiter „Verwendung“, Karte „Verwendet in“: Anlagen wählen, an denen das Teil gebraucht wird.
   Der Anlagenbaum-Auswähler (infra-tree-picker, verstecktes Feld mit #pu-pick-id) meldet jede Wahl
   mit „change“; die Anlage wandert als neue Zeile in die Liste [data-usedin-new] (Menge mit 1
   vorbelegt, freiwillig, Einbauort frei) und der Auswähler ist für die nächste Anlage frei. Schon
   eingetragene oder doppelt gewählte Anlagen kommen nicht noch einmal hinein. Gespeichert wird alles
   mit einem Knopf (POST /inventory/<id>/used-in). Fremde Texte nur als textContent. */
(function () {
  'use strict';
  var T = function (k) { return typeof window.pdhT === 'function' ? window.pdhT(k) : k; };

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  function taken(form, id) {
    var found = false;
    form.querySelectorAll('[data-dev],[data-usedin-new] input[name="add_infra"]').forEach(function (n) {
      if ((n.getAttribute('data-dev') || n.value) === id) found = true;
    });
    return found;
  }

  function addRow(form, id, label, unit) {
    var list = form.querySelector('[data-usedin-new]');
    var row = el('div', 'rec-row');
    row.style.cssText = 'display:flex;gap:8px;align-items:center;flex-wrap:wrap';
    var h = el('input'); h.type = 'hidden'; h.name = 'add_infra'; h.value = id;
    var name = el('span', null, label); name.style.cssText = 'flex:1 1 220px';
    var qty = el('input', 'form-input'); qty.name = 'add_qty'; qty.value = '1'; qty.maxLength = 14;
    qty.setAttribute('inputmode', 'decimal'); qty.style.cssText = 'flex:0 0 90px';
    qty.placeholder = T('Menge (freiwillig)'); qty.setAttribute('aria-label', T('Menge'));
    var u = el('span', null, unit || '');
    var pos = el('input', 'form-input'); pos.name = 'add_pos'; pos.maxLength = 200; pos.style.cssText = 'flex:1 1 140px';
    pos.placeholder = T('Einbauort'); pos.setAttribute('aria-label', T('Einbauort'));
    var rm = el('button', 'btn btn-icon'); rm.type = 'button';
    rm.title = T('Entfernen'); rm.setAttribute('aria-label', T('Entfernen'));
    rm.appendChild(el('i', 'ti ti-x'));
    rm.addEventListener('click', function () { row.remove(); });
    [h, name, qty, u, pos, rm].forEach(function (n) { row.appendChild(n); });
    list.appendChild(row);
  }

  document.addEventListener('change', function (e) {
    var pick = e.target;
    if (!pick || pick.id !== 'pu-pick-id') return;
    var form = pick.closest('form');
    var id = pick.value;
    if (!form || !id) return;
    var lab = document.getElementById('pu-pick-label');
    var label = lab ? lab.textContent.trim() : id;
    var hint = form.querySelector('[data-usedin-hint]');
    if (taken(form, id)) {
      if (hint) hint.textContent = T('Diese Anlage steht schon in der Liste.');
    } else {
      if (hint) hint.textContent = '';
      addRow(form, id, label, form.getAttribute('data-unit'));
    }
    var root = pick.closest('.infra-picker-widget');
    var p = root && root.querySelector('[data-infra-picker]');
    if (p && typeof window.clearInfraPicker === 'function') window.clearInfraPicker(p);
  });
})();
