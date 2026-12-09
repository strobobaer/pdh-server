// Karte „Zusatzdienste und Updates“ (widgets/service_update_card.gohtml): meldet den Auftrag und das Ergebnis in
// der Statusleiste und liest den Zustand in der dauerhaften Live-Region #svu-live vor. Alle Texte kommen aus den
// data-Attributen der Karte (keine eigenen Texte). Aufbau wie pdh-cfd.js.
// [data-svu-state="laeuft"] → „arbeitet“ mit data-svu-label; fällt die Abfrage währenddessen aus (data-svu-poll),
// bleibt es dabei. Endet der Auftrag, wird „arbeitet“ immer geräumt: mit dem Ergebnis des letzten Laufs
// (data-svu-last/-last-kind), der Meldung einer Aktion (data-svu-done) oder dem Zustandstext (data-svu-text).
(function () {
  'use strict';
  var busy = false, lastLive = '', focusId = null;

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
    if (typeof window.setGlobalStatus !== 'function') return;
    if (el.getAttribute('data-svu-state') === 'laeuft') {
      busy = true;
      window.setGlobalStatus('busy', el.getAttribute('data-svu-label') || '');
      if (typeof window.pdhStatusStopCreep === 'function') window.pdhStatusStopCreep();
      return;
    }
    if (busy && el.hasAttribute('data-svu-poll')) return; // Stand gerade nicht lesbar: weiter abfragen
    if (el._svuSaid) return; // diese Karte hat schon gemeldet (htmx:afterSettle kommt auch für andere Bausteine)
    var done = el.getAttribute('data-svu-done');
    if (busy) {
      busy = false;
      el._svuSaid = true;
      var kind = el.getAttribute('data-svu-last-kind') || el.getAttribute('data-svu-kind') || el.getAttribute('data-svu-state-kind') || 'ok';
      say(kind, el.getAttribute('data-svu-last') || done || el.getAttribute('data-svu-text') || ' ');
    } else if (done) {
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

  // Erstes Laden fehlgeschlagen: der Grund steht im Platzhalter.
  function failed(e) {
    var d = e && e.detail, elt = d && d.elt;
    if (!elt || !elt.hasAttribute || !elt.hasAttribute('data-svu-ph')) return;
    var x = d.xhr, msg = '';
    if (x && typeof window.pdhErrText === 'function') {
      msg = window.pdhErrText(x.status, x.getResponseHeader('Content-Type'), x.responseText, x.getResponseHeader('X-PDH-Error'));
    }
    elt.textContent = msg || elt.getAttribute('data-svu-fail') || '';
  }

  document.addEventListener('htmx:beforeSwap', remember);
  document.addEventListener('htmx:afterSettle', svu);
  document.addEventListener('htmx:responseError', failed);
  document.addEventListener('htmx:sendError', failed);
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', svu);
  else svu();
})();
