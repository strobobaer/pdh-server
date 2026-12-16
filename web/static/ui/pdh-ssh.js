// Karte „SSH-Zugang über Cloudflare“ (widgets/ssh_card.gohtml): kopiert die fertigen Zeilen für den Client, meldet das
// Ergebnis in der Statusleiste, liest den Zustand in der Live-Region #ssh-live vor, schaltet „Freischalten“ erst mit dem
// Haken frei und zeigt die zweite Bestätigung nur bei „bis ich ausschalte“. Alle Texte kommen aus den data-Attributen
// der Karte. Das Skript führt nie einen Befehl aus, es kopiert nur Text.
(function () {
  'use strict';
  var lastLive = '', focusId = null;

  function say(kind, msg) {
    if (!msg || typeof window.setGlobalStatus !== 'function') return;
    if (kind === 'error') window.setGlobalStatus('error', msg, null, msg);
    else window.setGlobalStatus(kind === 'warn' ? 'warn' : 'ok', msg);
  }

  function live(msg) {
    var l = document.getElementById('ssh-live');
    if (!l || !msg || msg === lastLive) return;
    lastLive = msg;
    l.textContent = msg;
  }

  function restoreFocus(el) {
    if (focusId === null || el._sshFocused) return;
    el._sshFocused = true;
    var t = el.querySelector('[data-ssh-id="' + focusId + '"]');
    if (!t || t.offsetParent === null) t = el;
    focusId = null;
    if (t && typeof t.focus === 'function') t.focus();
  }

  // Haken „freischalten“ → Knopf; „bis ich ausschalte“ → zweite Bestätigung.
  function wire(el) {
    var form = el.querySelector('[data-ssh-form]');
    if (!form) return;
    var on = form.querySelector('[data-ssh-on]'), go = form.querySelector('[data-ssh-go]');
    var dur = form.querySelector('[data-ssh-dur]'), row = form.querySelector('[data-ssh-unl]');
    var conf = form.querySelector('[data-ssh-unl-box]');
    function sync() {
      var unl = dur && dur.value === 'unbegrenzt';
      if (row) row.hidden = !unl;
      if (go && on) go.disabled = !on.checked || (unl && conf && !conf.checked);
    }
    [on, dur, conf].forEach(function (x) { if (x && !x._sshWired) { x._sshWired = true; x.addEventListener('change', sync); } });
    sync();
  }

  function ssh() {
    var el = document.querySelector('[data-ssh-card]');
    if (!el) return;
    live(el.getAttribute('data-ssh-done') || el.getAttribute('data-ssh-text'));
    restoreFocus(el);
    wire(el);
    if (el._sshSaid) return; // diese Karte hat schon gemeldet (htmx:afterSettle kommt auch für andere Bausteine)
    var done = el.getAttribute('data-ssh-done');
    if (done) {
      el._sshSaid = true;
      say(el.getAttribute('data-ssh-kind') || 'ok', done);
    }
  }

  function remember() {
    var a = document.activeElement;
    var card = a && a.closest ? a.closest('[data-ssh-card]') : null;
    focusId = card ? (a.getAttribute('data-ssh-id') || null) : null; // nur eine Taste mit Kennung kommt zurück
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

  document.addEventListener('click', function (e) {
    var t = e.target && e.target.closest ? e.target.closest('[data-ssh-copy]') : null;
    if (!t) return;
    e.preventDefault();
    var pre = t.parentNode && t.parentNode.querySelector('[data-ssh-cmd]');
    if (!pre) return;
    copyText(pre.textContent, function (ok) {
      var card = t.closest('[data-ssh-card]');
      say(ok ? 'ok' : 'warn', card ? card.getAttribute(ok ? 'data-ssh-copied' : 'data-ssh-copyfail') : '');
    });
  });

  // Erstes Laden fehlgeschlagen: der Grund steht im Platzhalter.
  function failed(e) {
    var d = e && e.detail, elt = d && d.elt;
    if (!elt || !elt.hasAttribute || !elt.hasAttribute('data-ssh-ph')) return;
    var x = d.xhr, msg = '';
    if (x && typeof window.pdhErrText === 'function') {
      msg = window.pdhErrText(x.status, x.getResponseHeader('Content-Type'), x.responseText, x.getResponseHeader('X-PDH-Error'));
    }
    elt.textContent = msg || elt.getAttribute('data-ssh-fail') || '';
  }

  document.addEventListener('htmx:beforeSwap', remember);
  document.addEventListener('htmx:afterSettle', ssh);
  document.addEventListener('htmx:responseError', failed);
  document.addEventListener('htmx:sendError', failed);
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', ssh);
  else ssh();
})();
