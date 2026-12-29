/* Rechtskataster (legal_register.gohtml, legal_apply.gohtml): „Neue Pflicht“ Schritt für Schritt, Anlagen filtern,
   an der Anlage leere Felder aus der gewählten Pflicht füllen. Ohne Skript bleibt alles bedienbar. */
(function () {
  'use strict';

  function wizard(form) {
    var steps = Array.prototype.slice.call(form.querySelectorAll('[data-lg-step]'));
    var back = form.querySelector('[data-lg-back]'), next = form.querySelector('[data-lg-next]');
    var save = form.querySelector('[data-lg-save]'), count = form.querySelector('[data-lg-count]');
    if (steps.length < 2 || !back || !next || !save) return;
    var at = 0;
    function show(i, focus) {
      at = Math.max(0, Math.min(steps.length - 1, i));
      steps.forEach(function (s, n) { s.hidden = n !== at; });
      back.hidden = at === 0;
      next.hidden = at === steps.length - 1;
      save.hidden = at !== steps.length - 1;
      if (count) count.textContent = count.getAttribute('data-word') + ' ' + (at + 1) + ' / ' + steps.length;
      if (focus) { var f = steps[at].querySelector('input,select,textarea'); if (f) f.focus(); }
    }
    // Ein ausgeblendetes Pflichtfeld kann der Browser nicht melden: vor „Weiter“ den Schritt prüfen.
    function valid(step) {
      return Array.prototype.every.call(step.querySelectorAll('input,select,textarea'), function (f) { return f.reportValidity(); });
    }
    next.addEventListener('click', function () { if (valid(steps[at])) show(at + 1, true); });
    back.addEventListener('click', function () { show(at - 1, true); });
    form.addEventListener('keydown', function (e) { // Eingabetaste: weiter statt abschicken
      if (e.key !== 'Enter' || at === steps.length - 1 || !e.target.matches('input')) return;
      e.preventDefault(); next.click();
    });
    // abgelehnt: gleich den Schritt mit dem beanstandeten Feld zeigen (data-field an der Meldung)
    var msg = document.querySelector('.rec-msg.err[data-field]'), first = 0;
    if (msg) steps.forEach(function (s, n) { if (s.querySelector('[name="' + msg.getAttribute('data-field') + '"]')) first = n; });
    show(first, true);
  }

  function applies(form) { // Begründung ist nur bei „gilt nicht für uns“ Pflicht
    var reason = form.querySelector('[name="grund"]');
    // Der Grund gehört zu „gilt nicht für uns“: Beim Wechsel verschwindet der alte, zurück kommt er wieder
    var old = reason && reason.value;
    function sync() {
      var c = form.querySelector('[name="gilt"]:checked'), no = !!c && c.value === 'no';
      if (!reason) return;
      if (form.hasAttribute('data-lg-was-no')) {
        if (!no && reason.value === old) reason.value = ''; else if (no && !reason.value) reason.value = old;
      }
      reason.required = no;
    }
    form.addEventListener('change', sync); sync();
  }

  // Vorschau „Anwenden“: Warnung und Bestätigung nur bei der Prüfpflicht zeigen, die gerade gewählt ist
  function longer(li) {
    var sel = li.querySelector('select'), notes = Array.prototype.slice.call(li.querySelectorAll('[data-lg-longer]'));
    function sync() {
      notes.forEach(function (n) {
        var on = n.getAttribute('data-lg-longer') === sel.value, box = n.querySelector('input');
        n.hidden = !on; box.required = on;
        if (!on) box.checked = false;
      });
    }
    if (sel && notes.length) { sel.addEventListener('change', sync); sync(); }
  }

  // Vorschrift: Der Link ist Pflicht, außer bei eigenen Auflagen; der Abstand ohne Eingabe hängt an der Prüfart
  function source(form) {
    var grp = form.querySelector('[name="grp"]'), link = form.querySelector('[name="url"]'), star = form.querySelector('[data-lg-star]');
    var mode = form.querySelector('[name="check_mode"]'), months = form.querySelector('[name="interval_months"]');
    function sync() {
      var must = !!grp && grp.value !== '' && grp.value !== form.getAttribute('data-lg-own');
      if (link) link.required = must;
      if (star) star.hidden = !!grp && grp.value === form.getAttribute('data-lg-own');
      if (mode && months) months.placeholder = mode.value === 'auto' ? '1' : '12';
    }
    form.addEventListener('change', sync); sync();
  }

  function find(input) {
    var list = Array.prototype.slice.call(document.querySelectorAll('[data-lg-plant]'));
    input.addEventListener('input', function () {
      var words = input.value.toLowerCase().split(/\s+/).filter(Boolean);
      list.forEach(function (li) {
        var text = li.getAttribute('data-lg-plant').toLowerCase(), box = li.querySelector('input');
        // Angekreuztes bleibt sichtbar, damit nichts Verborgenes mitgeht
        li.hidden = !(box && box.checked) && !words.every(function (w) { return text.indexOf(w) >= 0; });
      });
    });
    input.addEventListener('keydown', function (e) { if (e.key === 'Enter') e.preventDefault(); });
  }

  // Anlage › Prüfungen & Nachweise: Die gewählte Pflicht füllt leere Felder, beim Anlegen auch Turnus und Monatsende. Beim
  // Wechsel wird ersetzt oder geleert, was die vorige gefüllt hat; von Hand Eingegebenes (lgHand) bleibt.
  function fill(sel) {
    var o = sel.selectedOptions[0], form = sel.closest('form'), chosen = !!(o && o.value);
    if (!form) return;
    function set(f, value) { f.value = value; f.dataset.lgAuto = value; }
    ['title', 'basis', 'inspector'].forEach(function (k) {
      var f = form.querySelector('[name="' + k + '"]');
      if (!f || f.dataset.lgHand) return;
      if (!f.value.trim() || f.value === f.dataset.lgAuto) set(f, chosen && o.getAttribute('data-' + k) || '');
    });
    var months = form.querySelector('[name="interval_months"]');
    if (months && sel.hasAttribute('data-lg-new') && !months.dataset.lgHand) {
      // legt der Betrieb die Frist fest, bleibt das Feld leer und muss ausgefüllt werden
      months.required = true;
      set(months, chosen ? o.getAttribute('data-months') || '' : months.defaultValue);
    }
    var end = form.querySelector('[name="month_end"]');
    if (end && sel.hasAttribute('data-lg-new') && !end.dataset.lgHand) end.checked = chosen ? o.getAttribute('data-month-end') === '1' : end.defaultChecked;
  }
  // Nur Pflichten derselben Art stehen zur Wahl; eine schon gespeicherte Verknüpfung bleibt wählbar.
  function kinds(form) {
    var kind = form && form.querySelector('[name="kind"]'), sel = form && form.querySelector('select[data-lg-duty]');
    if (!kind || !sel) return;
    var lost = false;
    Array.prototype.forEach.call(sel.options, function (o) {
      var k = o.getAttribute('data-kind'), off = !!k && k !== kind.value && !o.defaultSelected;
      o.hidden = o.disabled = off;
      lost = lost || (off && o.value === sel.value);
    });
    if (lost) { sel.value = ''; fill(sel); }
  }
  document.addEventListener('input', function (e) {
    var f = e.target, form = f.closest && f.closest('form');
    if (form && f.dataset && form.querySelector('select[data-lg-duty]')) f.dataset.lgHand = String(f.value || '').trim() ? '1' : '';
  });
  document.addEventListener('change', function (e) {
    var t = e.target;
    if (!t.matches) return;
    if (t.matches('select[data-lg-duty]')) { fill(t); kinds(t.closest('form')); }
    else if (t.matches('select[name="kind"]')) kinds(t.closest('form'));
  });

  function start() {
    document.querySelectorAll('[data-lg-wizard]').forEach(wizard);
    document.querySelectorAll('[data-lg-applies]').forEach(applies);
    document.querySelectorAll('[data-lg-find]').forEach(find);
    document.querySelectorAll('.lg-preview li').forEach(longer);
    document.querySelectorAll('form[data-lg-own]').forEach(source);
    document.querySelectorAll('select[data-lg-duty]').forEach(function (s) { kinds(s.closest('form')); });
    document.querySelectorAll('[data-lg-history]').forEach(function (b) {
      b.hidden = false;
      b.addEventListener('click', function () { window.history.back(); });
    });
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start); else start();
})();
