// Karte „Zusatzdienste und Updates“ (widgets/service_update_card.gohtml): kopiert die fertigen Befehle zum
// Aktualisieren von Hand, meldet das Ergebnis von „Jetzt prüfen“ in der Statusleiste und liest den Zustand in der
// dauerhaften Live-Region #svu-live vor. Alle Texte kommen aus den data-Attributen der Karte. Das Skript führt nie einen Befehl aus, es kopiert nur Text.
(function () {
  'use strict';
  var lastLive = '', focusId = null;

  function say(kind, msg) {
    if (!msg || typeof window.setGlobalStatus !== 'function') return;
    if (kind === 'error') window.setGlobalStatus('error', msg, null, msg);
    else window.setGlobalStatus(kind === 'warn' ? 'warn' : 'ok', msg);
  }

  function live(msg) {
    var l = document.getElementById('svu-live');
    if (!l || !msg || msg === lastLive) return;
    lastLive = msg;
    l.textContent = msg;
  }

  function restoreFocus(el) {
    if (focusId === null || el._svuFocused) return;
    el._svuFocused = true;
    var t = el.querySelector('[data-svu-id="' + focusId + '"]');
    if (!t || t.offsetParent === null) t = el;
    focusId = null;
    if (t && typeof t.focus === 'function') t.focus();
  }

  function svu() {
    var el = document.querySelector('[data-svu-card]');
    if (!el) return;
    live(el.getAttribute('data-svu-done') || el.getAttribute('data-svu-text'));
    restoreFocus(el);
    if (el._svuSaid) return; // diese Karte hat schon gemeldet (htmx:afterSettle kommt auch für andere Bausteine)
    var done = el.getAttribute('data-svu-done');
    if (done) {
      el._svuSaid = true;
      say(el.getAttribute('data-svu-kind') || 'ok', done);
    }
  }

  // Vor dem Austausch merken, welche Taste den Fokus hatte.
  function remember() {
    var a = document.activeElement;
    var card = a && a.closest ? a.closest('[data-svu-card]') : null;
    focusId = card ? (a.getAttribute('data-svu-id') || null) : null; // nur eine Taste mit Kennung kommt zurück
  }

  // Text in die Zwischenablage: Clipboard-Schnittstelle, sonst markieren und kopieren.
  function copyText(text, done) {
    function fallback() {
      var ta = document.createElement('textarea');
      ta.value = text;
      ta.setAttribute('readonly', '');
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      var ok = false;
      try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
      document.body.removeChild(ta);
      done(ok);
    }
    if (navigator.clipboard && navigator.clipboard.writeText && window.isSecureContext) {
      navigator.clipboard.writeText(text).then(function () { done(true); }, fallback);
    } else {
      fallback();
    }
  }

  function copied(card, ok) {
    say(ok ? 'ok' : 'warn', card ? card.getAttribute(ok ? 'data-svu-copied' : 'data-svu-copyfail') : '');
  }

  document.addEventListener('click', function (e) {
    var t = e.target && e.target.closest ? e.target.closest('[data-svu-copy],[data-svu-copy-all]') : null;
    if (!t) return;
    e.preventDefault();
    if (t.hasAttribute('data-svu-copy')) {
      var pre = t.parentNode && t.parentNode.querySelector('[data-svu-cmd]');
      if (pre) copyText(pre.textContent, function (ok) { copied(t.closest('[data-svu-card]'), ok); });
      return;
    }
    var how = t.closest('[data-svu-how]');
    if (!how) return;
    var lines = [];
    how.querySelectorAll('[data-svu-cmd]:not([data-svu-optional])').forEach(function (p) { lines.push(p.textContent); });
    if (lines.length) copyText(lines.join('\n'), function (ok) { copied(t.closest('[data-svu-card]'), ok); });
  });

  document.addEventListener('htmx:beforeSwap', remember);
  document.addEventListener('htmx:afterSettle', svu);
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', svu);
  else svu();
})();
