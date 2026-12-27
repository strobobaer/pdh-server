/* Protokolle, Liste: Auswahl schaltet „Drucken“, „Freigeben“ und „Senden“ im
   Menüband (Aktion proto-bulk, pdh-frame.js) und auf der Seite frei. Die Texte
   der Hinweise stehen als data-Attribute am Formular #proto-form. */
(function () {
  'use strict';
  function form() { return document.getElementById('proto-form'); }
  function selected(f) { return Array.prototype.slice.call(f.querySelectorAll('input[name="id"]:checked')); }
  function why(f, what, sel) {
    if (!sel.length) return f.getAttribute('data-why-none');
    if (what === 'release' && !sel.some(function (c) { return c.hasAttribute('data-release'); })) return f.getAttribute('data-why-release');
    if (what === 'send' && !sel.some(function (c) { return c.hasAttribute('data-send'); })) return f.getAttribute('data-why-send');
    return '';
  }
  function update() {
    var f = form();
    if (!f) return;
    var sel = selected(f);
    ['print', 'release', 'send'].forEach(function (what) {
      var reason = why(f, what, sel);
      var list = document.querySelectorAll('[data-ribbon-action="proto-bulk"][data-ribbon-arg="' + what + '"], [data-proto-act="' + what + '"]');
      Array.prototype.forEach.call(list, function (b) {
        b.disabled = !!reason;
        b.title = reason || b.getAttribute('aria-label') || b.textContent.trim();
      });
    });
    var n = document.getElementById('proto-count');
    if (n) n.textContent = sel.length ? String(sel.length) : '0';
    var all = f.querySelector('[data-proto-all]');
    if (all) {
      var total = f.querySelectorAll('input[name="id"]').length;
      all.checked = total > 0 && sel.length === total;
      all.indeterminate = sel.length > 0 && sel.length < total;
    }
    var box = document.getElementById('proto-recipients');
    if (box && why(f, 'send', sel)) box.hidden = true;
  }
  // Rückfrage im PDH-Fenster (pdh-dialog.js); ohne das Fenster (Logiktests) fragt der Browser
  function ask(q) { return window.pdhConfirm ? window.pdhConfirm(q) : Promise.resolve(window.confirm(q)); }
  function picked(f) { return selected(f).map(function (c) { return c.value; }).join(','); }
  // asked: Formular und Auswahl, nach denen gefragt wurde
  function bulk(what, asked) {
    var f = form();
    if (asked && (f !== asked.form || picked(f) !== asked.ids)) {
      if (window.setGlobalStatus) window.setGlobalStatus('error', window.pdhT ? window.pdhT('Nicht ausgeführt') : 'Nicht ausgeführt');
      return;
    }
    var reason = f && why(f, what, selected(f));
    if (!f || reason) {
      // bestätigt, aber inzwischen nicht mehr möglich: nicht still verschlucken
      if (asked && window.setGlobalStatus) window.setGlobalStatus('error', (window.pdhT ? window.pdhT('Nicht ausgeführt') : 'Nicht ausgeführt') + (reason ? ': ' + reason : ''));
      return;
    }
    if (what === 'release' && !asked) {
      var now = { form: f, ids: picked(f) };
      ask(f.getAttribute('data-confirm-release')).then(function (ok) { if (ok) bulk(what, now); });
      return;
    }
    if (what === 'send') {
      var box = document.getElementById('proto-recipients');
      if (box && box.hidden) {
        box.hidden = false;
        box.scrollIntoView({ block: 'nearest' });
        var first = box.querySelector('select, input');
        if (first) first.focus();
        return;
      }
    }
    f.querySelector('input[name="action"]').value = what;
    f.submit();
  }
  window.pdhProtocol = { bulk: bulk };

  document.addEventListener('change', function (e) {
    var f = form();
    if (!f || !f.contains(e.target)) return;
    if (e.target.hasAttribute('data-proto-all')) {
      Array.prototype.forEach.call(f.querySelectorAll('input[name="id"]'), function (c) { c.checked = e.target.checked; });
    }
    update();
  });
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-proto-act]');
    if (b && !b.disabled) bulk(b.getAttribute('data-proto-act'));
  });
  // Enter im Empfängerfeld heißt „Senden“, nie eine zufällige andere Aktion
  document.addEventListener('keydown', function (e) {
    var f = form();
    if (f && e.key === 'Enter' && f.contains(e.target) && e.target.name === 'addresses') { e.preventDefault(); bulk('send'); }
  });
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', update);
  else update();
  window.addEventListener('pageshow', update);
})();
