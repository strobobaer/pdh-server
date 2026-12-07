// Karte „cloudflared auf diesem Server“ (widgets/cloudflared_card.gohtml): meldet den Auftrag und das
// Ergebnis in der Statusleiste und liest den Zustand in der dauerhaften Live-Region #cfd-live vor. Alle Texte
// kommen aus den data-Attributen der Karte (keine eigenen Texte).
// [data-cfd-state="laeuft"] → „arbeitet“ mit data-cfd-label; fällt die Abfrage währenddessen aus
// (data-cfd-poll), bleibt es dabei. Endet der Auftrag, wird „arbeitet“ immer geräumt: mit dem Ergebnis des
// letzten Laufs (data-cfd-last/-last-kind), der Meldung einer Aktion (data-cfd-done) oder dem Zustandstext
// (data-cfd-text). Nach dem Austausch kommt der Fokus auf dieselbe Taste (data-cfd-id) zurück, sonst auf die Karte.
(function () {
  'use strict';
  var busy = false, lastLive = '', focusId = null;

  function say(kind, msg) {
    if (!msg || typeof window.setGlobalStatus !== 'function') return;
    if (kind === 'error') window.setGlobalStatus('error', msg, null, msg);
    else window.setGlobalStatus(kind === 'warn' ? 'warn' : 'ok', msg);
  }

  function live(msg) {
    var l = document.getElementById('cfd-live');
    if (!l || !msg || msg === lastLive) return;
    lastLive = msg;
    l.textContent = msg;
  }

  function restoreFocus(el) {
    if (focusId === null || el._cfdFocused) return;
    el._cfdFocused = true;
    var t = el.querySelector('[data-cfd-id="' + focusId + '"]');
    if (!t || t.offsetParent === null) t = el;
    focusId = null;
    if (t && typeof t.focus === 'function') t.focus();
  }

  function cfd() {
    var el = document.querySelector('[data-cfd-card]');
    if (!el) return;
    live(el.getAttribute('data-cfd-done') || el.getAttribute('data-cfd-text'));
    restoreFocus(el);
    if (typeof window.setGlobalStatus !== 'function') return;
    if (el.getAttribute('data-cfd-state') === 'laeuft') {
      busy = true;
      window.setGlobalStatus('busy', el.getAttribute('data-cfd-label') || '');
      if (typeof window.pdhStatusStopCreep === 'function') window.pdhStatusStopCreep();
      return;
    }
    if (busy && el.hasAttribute('data-cfd-poll')) return; // Stand gerade nicht lesbar: weiter abfragen
    if (el._cfdSaid) return; // diese Karte hat schon gemeldet (htmx:afterSettle kommt auch für andere Bausteine)
    var done = el.getAttribute('data-cfd-done');
    if (busy) {
      busy = false;
      el._cfdSaid = true;
      var kind = el.getAttribute('data-cfd-last-kind') || el.getAttribute('data-cfd-kind') || el.getAttribute('data-cfd-state-kind') || 'ok';
      say(kind, el.getAttribute('data-cfd-last') || done || el.getAttribute('data-cfd-text') || ' ');
    } else if (done) {
      el._cfdSaid = true;
      say(el.getAttribute('data-cfd-kind') || 'ok', done);
    }
  }

  // Vor dem Austausch merken, welche Taste den Fokus hatte.
  function remember() {
    var a = document.activeElement;
    var card = a && a.closest ? a.closest('[data-cfd-card]') : null;
    focusId = card ? (a.getAttribute('data-cfd-id') || null) : null; // nur eine Taste mit Kennung kommt zurück
  }

  // Erstes Laden fehlgeschlagen: der Grund steht im Platzhalter.
  function failed(e) {
    var d = e && e.detail, elt = d && d.elt;
    if (!elt || !elt.hasAttribute || !elt.hasAttribute('data-cfd-ph')) return;
    var x = d.xhr, msg = '';
    if (x && typeof window.pdhErrText === 'function') {
      msg = window.pdhErrText(x.status, x.getResponseHeader('Content-Type'), x.responseText, x.getResponseHeader('X-PDH-Error'));
    }
    elt.textContent = msg || elt.getAttribute('data-cfd-fail') || '';
  }

  document.addEventListener('htmx:beforeSwap', remember);
  document.addEventListener('htmx:afterSettle', cfd);
  document.addEventListener('htmx:responseError', failed);
  document.addEventListener('htmx:sendError', failed);
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', cfd);
  else cfd();
})();
