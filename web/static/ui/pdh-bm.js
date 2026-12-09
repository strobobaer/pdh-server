/* Betriebsmittelausgabe im Kiosk-Stil (0.82.140, bm.gohtml, pdh-bm.css). Nur Verbesserungen: ohne dieses
   Skript arbeiten alle Schritte mit Formularen (Mengen tippen, „Weiter“, „Buchen“). Mit Skript: Antippen
   einer Kachel legt 1 in den Korb, „–/+“ ändern die Menge, der Korb zählt mit, das Suchfeld filtert (Scanner:
   Enter wählt den einzigen Treffer), die Ausgabestelle wird je Gerät vorbelegt (nie von selbst gewählt), die
   Bestätigung springt nach 8 Sekunden zurück, Esc (außerhalb von Feldern) geht einen Schritt zurück,
   angekreuzte Abholungen stehen in der Zusammenfassung. */
(function () {
  'use strict';
  var root = document.getElementById('bmk');
  if (!root) return;
  var KEY = 'pdh-bm-stelle';

  function num(s) {
    var f = parseFloat(String(s || '').replace(',', '.'));
    return isFinite(f) && f > 0 ? f : 0;
  }
  function fmt(f) {
    return String(Math.round(f * 1000) / 1000).replace('.', ',');
  }

  // Ausgabestelle merken (nur Schritt 1, nur wenn die Adresse keine nennt)
  var sel = root.querySelector('[data-bmk-stelle]');
  if (sel) {
    try {
      var stored = localStorage.getItem(KEY);
      if (!sel.value && stored && Array.prototype.some.call(sel.options, function (o) { return o.value === stored; })) {
        sel.value = stored; // nur vorbelegen, nie von selbst absenden (der Benutzer bestätigt mit „Übernehmen“)
        var ap = root.querySelector('[data-bmk-apply]');
        if (ap) ap.hidden = false;
      }
    } catch (e) { /* kein Speicher: egal */ }
    sel.addEventListener('change', function () {
      try { localStorage.setItem(KEY, sel.value); } catch (e) { /* egal */ }
    });
  }

  var form = root.querySelector('[data-bmk-form]');
  if (form) {
    var tiles = Array.prototype.slice.call(form.querySelectorAll('[data-bmk-tile]'));
    var countEl = form.querySelector('[data-bmk-count]');
    var hidden = form.querySelectorAll('input[type=hidden][name^="q_"]').length;
    var update = function () {
      var n = hidden;
      tiles.forEach(function (t) {
        var inp = t.querySelector('input.bmk-in');
        var on = !!inp && !inp.disabled && num(inp.value) > 0;
        t.classList.toggle('has', on);
        if (on) n++;
      });
      if (countEl) countEl.textContent = String(n);
    };
    var bump = function (t, d) {
      var inp = t.querySelector('input.bmk-in');
      if (!inp || inp.disabled) return;
      var max = num(inp.getAttribute('data-max'));
      var v = num(inp.value) + d;
      if (v < 0) v = 0;
      if (d > 0 && max && v > max && t.closest('form').querySelector('[name^="r_"]')) v = max; // Rückgabe: höchstens die offene Menge
      inp.value = v > 0 ? fmt(v) : '';
      update();
    };
    tiles.forEach(function (t) {
      Array.prototype.forEach.call(t.querySelectorAll('.bmk-step'), function (b) { b.hidden = false; });
      var main = t.querySelector('.bmk-tile-main');
      if (main) main.addEventListener('click', function (e) { e.preventDefault(); bump(t, 1); });
      var inc = t.querySelector('[data-bmk-inc]'), dec = t.querySelector('[data-bmk-dec]');
      if (inc) inc.addEventListener('click', function () { bump(t, 1); });
      if (dec) dec.addEventListener('click', function () { bump(t, -1); });
      var inp = t.querySelector('input.bmk-in');
      if (inp) inp.addEventListener('input', update);
    });
    update();

    var search = form.querySelector('[data-bmk-search]');
    if (search) {
      var visible = function () {
        return tiles.filter(function (t) { return !t.hidden; });
      };
      search.addEventListener('input', function () {
        var q = search.value.trim().toLowerCase();
        tiles.forEach(function (t) {
          t.hidden = q !== '' && (t.getAttribute('data-name') || '').toLowerCase().indexOf(q) < 0;
        });
      });
      search.addEventListener('keydown', function (e) {
        if (e.key !== 'Enter') return;
        var v = visible();
        if (v.length === 1 && search.value.trim() !== '') { // Scanner oder eindeutige Suche: in den Korb, Feld leeren
          e.preventDefault();
          bump(v[0], 1);
          search.value = '';
          tiles.forEach(function (t) { t.hidden = false; });
        }
      });
    }
  }

  // Bestätigung: nach 8 Sekunden zurück zu Schritt 1
  var done = root.querySelector('[data-bmk-done]');
  if (done) {
    setTimeout(function () { window.location.href = done.getAttribute('data-next') || '/bm'; }, 8000);
  }

  // Abholungen (Schritt 3): angekreuzte Reservierungen stehen in der Zusammenfassung
  var sumList = root.querySelector('.bmk-sum ul');
  Array.prototype.forEach.call(root.querySelectorAll('.bmk-pick input[type=checkbox]'), function (cb) {
    var li = null;
    var sync = function () {
      if (cb.checked && !li && sumList) {
        li = document.createElement('li');
        li.textContent = cb.parentNode.textContent.replace(/\s+/g, ' ').trim();
        sumList.appendChild(li);
      } else if (!cb.checked && li) {
        li.remove();
        li = null;
      }
    };
    cb.addEventListener('change', sync);
    sync();
  });

  // Abbrechen leert den Korb nach Rückfrage
  var cancel = root.querySelector('[data-bmk-cancel]');
  if (cancel) {
    cancel.addEventListener('click', function (e) {
      if (!window.confirm(cancel.getAttribute('data-confirm') || '')) e.preventDefault();
    });
  }

  // Esc = einen Schritt zurück (nicht in einem Auswahlfeld)
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Escape' || e.defaultPrevented) return;
    var a = e.target && e.target.tagName;
    if (a === 'SELECT' || a === 'INPUT' || a === 'TEXTAREA') return; // Esc in einem Feld gehört dem Feld
    var back = root.querySelector('[data-bmk-back]');
    if (back) window.location.href = back.getAttribute('href');
  });
})();
