// Angemeldet scannen (Anlagenseite /a/<id>?scan=1): Kommentar, Fertigmelden oder neue Meldung.
// Gehandelt wird über die Sitzung der Person (Kommentar: POST /work/<art>/<id>/feed, Fertigmelden: Abschluss-
// Assistent pdhComplete, kurze Meldung: POST /a/<anlage>/report). Die Texte kommen als data-t-* aus der Seite.
(function () {
  'use strict';
  var root = document.getElementById('scan-pick');
  if (!root) return;
  var asset = root.getAttribute('data-asset');
  var sel = null; // gewählter Vorgang (Schaltfläche)
  function q(s) { return root.querySelector(s); }
  function all(s) { return Array.prototype.slice.call(root.querySelectorAll(s)); }
  function t(k) { return root.getAttribute('data-t-' + k) || ''; }
  var msg = q('[data-scan-msg]');
  function say(text, bad) {
    msg.textContent = text;
    msg.className = 'ai-scan-msg' + (bad ? ' err' : '');
    msg.hidden = !text;
  }
  function mode(m) {
    all('[data-scan-panel]').forEach(function (p) { p.hidden = p.getAttribute('data-scan-panel') !== m; });
    say('');
    if (m === 'comment') {
      var items = all('[data-scan-item]');
      if (items.length === 1) pick(items[0]); // genau eine Meldung: schon gewählt
    }
  }
  function pick(b) {
    sel = b;
    all('[data-scan-item]').forEach(function (x) { x.setAttribute('aria-checked', x === b ? 'true' : 'false'); });
    var form = q('.ai-scan-form');
    if (form) form.hidden = false;
    var canC = b.getAttribute('data-comment') === '1', canF = b.getAttribute('data-finish') === '1';
    var add = q('[data-scan-add]'), fin = q('[data-scan-finish]'), note = q('[data-scan-finish-note]');
    if (add) add.hidden = !canC;
    if (fin) fin.hidden = !canF;
    if (note) note.hidden = canF;
    say('');
  }
  function text() { var e = document.getElementById('scan-text'); return e ? e.value.trim() : ''; }
  function busy(el, on) { if (el) el.disabled = !!on; }

  root.addEventListener('click', function (ev) {
    var el = ev.target.closest('[data-scan-mode],[data-scan-item],[data-scan-add],[data-scan-finish]');
    if (!el || !root.contains(el)) return;
    if (el.hasAttribute('data-scan-mode')) { mode(el.getAttribute('data-scan-mode')); return; }
    if (el.hasAttribute('data-scan-item')) { pick(el); return; }
    if (!sel) return;
    var kind = sel.getAttribute('data-kind'), id = sel.getAttribute('data-id');
    if (el.hasAttribute('data-scan-add')) {
      var tx = text();
      if (tx.length < 3) { say(t('short'), true); return; }
      busy(el, true);
      var body = new URLSearchParams();
      body.set('art', 'comment');
      body.set('text', tx);
      fetch('/work/' + kind + '/' + id + '/feed', { method: 'POST', credentials: 'same-origin', body: body })
        .then(function (r) {
          busy(el, false);
          if (r.ok) { document.getElementById('scan-text').value = ''; say(t('sent'), false); return; }
          say(r.status === 403 ? t('denied') : t('fail'), true);
        })
        .catch(function () { busy(el, false); say(t('fail'), true); });
      return;
    }
    if (el.hasAttribute('data-scan-finish')) {
      if (typeof window.pdhComplete !== 'function') { say(t('fail'), true); return; }
      window.pdhComplete(kind, id, function () { location.reload(); }, { comment: text() });
    }
  });

  var form = q('[data-scan-short]');
  if (form) {
    form.addEventListener('submit', function (ev) {
      ev.preventDefault();
      var f = form.elements;
      var pickv = function (n) { var c = form.querySelector('input[name="' + n + '"]:checked'); return c ? c.value : ''; };
      var tx = (f.text.value || '').trim();
      if (tx.length < 3) { say(t('short'), true); return; }
      var btn = q('[data-scan-report]');
      busy(btn, true);
      fetch('/a/' + asset + '/report', {
        method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ type: pickv('type'), text: tx, kind: pickv('kind'), state: pickv('state') })
      }).then(function (r) {
        busy(btn, false);
        if (r.ok) { f.text.value = ''; say(t('sent'), false); setTimeout(function () { location.reload(); }, 1200); return; }
        say(r.status === 403 ? t('denied') : t('fail'), true);
      }).catch(function () { busy(btn, false); say(t('fail'), true); });
    });
  }
})();
